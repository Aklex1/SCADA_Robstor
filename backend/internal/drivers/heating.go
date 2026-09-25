package drivers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Heating = JetHub 172.16.55.82 over its MQTT broker:
//   - heating bridge (Modbus relays + Zigbee sensors):  refs "<loc>/temperature", "<loc>/fan", "<loc>/valve_<id>"
//   - any other Modbus relay on the bus via the bridge:  refs "_raw/<address>"  (added with AddRaw)
//   - Zigbee2MQTT devices of this JetHub:               refs "z2m:<friendly_name>/<property>" (state, temperature…)
type Heating struct {
	name            string // "heating" (JetHub 55.82) or e.g. "kitchen_zb" (kitchen JetHub Zigbee)
	bridge          bool   // SCADA heating/Modbus bridge runs on this JetHub (online via heating/bridge/status)
	url, user, pass string
	log             *slog.Logger

	mu      sync.Mutex
	client  mqtt.Client
	avail   map[string]bool   // ref -> relay availability
	state   map[string]string // ref -> last relay state
	cache   map[string]string // topic -> last payload (for Resync / Browse)
	sink    Sink
	online  func(bool)
	devices []z2mDevice
}

type z2mDevice struct {
	Name string `json:"friendly_name"`
	IEEE string `json:"ieee_address"`
	Type string `json:"type"`
	Def  *struct {
		Model       string `json:"model"`
		Description string `json:"description"`
		Exposes     []struct {
			Type     string `json:"type"`
			Property string `json:"property"`
			Features []struct {
				Property string `json:"property"`
			} `json:"features"`
		} `json:"exposes"`
	} `json:"definition"`
}

func NewHeating(url, user, pass string, log *slog.Logger) *Heating {
	return NewJetHubMQTT("heating", url, user, pass, true, log)
}

// NewJetHubMQTT: same driver for any JetHub broker (Zigbee2MQTT + optional heating bridge).
func NewJetHubMQTT(name, url, user, pass string, bridge bool, log *slog.Logger) *Heating {
	return &Heating{name: name, bridge: bridge, url: url, user: user, pass: pass, log: log.With("driver", name),
		avail: map[string]bool{}, state: map[string]string{}, cache: map[string]string{}}
}

func (h *Heating) Name() string        { return h.name }
func (h *Heating) Watch(refs []string) {}

func (h *Heating) Run(ctx context.Context, sink Sink, online func(bool)) {
	h.mu.Lock()
	h.sink, h.online = sink, online
	h.mu.Unlock()
	opts := mqtt.NewClientOptions().
		AddBroker(h.url).
		SetClientID(fmt.Sprintf("scada-%d", time.Now().UnixNano()%100000)).
		SetUsername(h.user).SetPassword(h.pass).
		SetAutoReconnect(true).SetConnectRetry(true).SetConnectRetryInterval(5 * time.Second).
		SetKeepAlive(30 * time.Second).SetOrderMatters(false)

	opts.SetOnConnectHandler(func(c mqtt.Client) {
		h.log.Info("connected")
		if !h.bridge { // no SCADA bridge here: online = connected to the broker
			online(true)
		}
		c.Subscribe("heating/#", 1, func(_ mqtt.Client, m mqtt.Message) { h.onMessage(m.Topic(), string(m.Payload()), true) })
		c.Subscribe("zigbee2mqtt/#", 0, func(_ mqtt.Client, m mqtt.Message) { h.onMessage(m.Topic(), string(m.Payload()), true) })
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		h.log.Warn("connection lost", "err", err)
		online(false)
	})

	c := mqtt.NewClient(opts)
	h.mu.Lock()
	h.client = c
	h.mu.Unlock()
	c.Connect()
	<-ctx.Done()
	c.Disconnect(500)
}

// Resync replays the last payload of every topic (new devices get their value at once).
func (h *Heating) Resync() {
	h.mu.Lock()
	topics := make(map[string]string, len(h.cache))
	for t, p := range h.cache {
		topics[t] = p
	}
	h.mu.Unlock()
	for t, p := range topics {
		h.onMessage(t, p, false)
	}
}

func (h *Heating) onMessage(topic, payload string, store bool) {
	h.mu.Lock()
	if store {
		h.cache[topic] = payload
	}
	sink, online := h.sink, h.online
	h.mu.Unlock()
	if sink == nil {
		return
	}
	if strings.HasPrefix(topic, "zigbee2mqtt/") {
		h.onZ2M(strings.TrimPrefix(topic, "zigbee2mqtt/"), payload, sink)
		return
	}
	p := strings.Split(strings.TrimPrefix(topic, "heating/"), "/")
	switch {
	case len(p) == 2 && p[0] == "bridge" && p[1] == "status":
		online(payload == "online")
	case len(p) == 2 && (p[1] == "temperature" || p[1] == "humidity"):
		sink(Update{Ref: p[0] + "/" + p[1], Value: payload, Num: parseNum(payload), Available: true,
			Attrs: map[string]any{"unit_of_measurement": map[string]string{"temperature": "°C", "humidity": "%"}[p[1]]}})
	case len(p) == 3 && p[2] == "state" && p[1] != "valves":
		ref := p[0] + "/" + p[1]
		h.mu.Lock()
		h.state[ref] = strings.ToLower(payload)
		av, known := h.avail[ref]
		h.mu.Unlock()
		sink(Update{Ref: ref, Value: strings.ToLower(payload), Available: !known || av})
	case len(p) == 3 && p[2] == "availability":
		ref := p[0] + "/" + p[1]
		h.mu.Lock()
		h.avail[ref] = payload == "online"
		st := h.state[ref]
		h.mu.Unlock()
		if st == "" {
			st = "unknown"
		}
		if payload != "online" {
			st = "unavailable"
		}
		sink(Update{Ref: ref, Value: st, Available: payload == "online"})
	}
}

func (h *Heating) onZ2M(rest, payload string, sink Sink) {
	if rest == "bridge/devices" {
		var devs []z2mDevice
		if json.Unmarshal([]byte(payload), &devs) == nil {
			h.mu.Lock()
			h.devices = devs
			h.mu.Unlock()
		}
		return
	}
	if strings.HasPrefix(rest, "bridge/") || strings.HasSuffix(rest, "/set") || strings.HasSuffix(rest, "/get") {
		return
	}
	if name, ok := strings.CutSuffix(rest, "/availability"); ok {
		on := payload == "online" || strings.Contains(payload, `"online"`)
		if !on {
			for _, prop := range []string{"state", "temperature", "humidity", "state_l1", "state_l2", "state_l3"} {
				sink(Update{Ref: "z2m:" + name + "/" + prop, Value: "unavailable"})
			}
		}
		return
	}
	var m map[string]any
	if json.Unmarshal([]byte(payload), &m) != nil {
		return
	}
	for k, v := range m {
		ref := "z2m:" + rest + "/" + k
		switch x := v.(type) {
		case string:
			sink(Update{Ref: ref, Value: strings.ToLower(x), Available: true})
		case float64:
			s := strconv.FormatFloat(x, 'f', -1, 64)
			sink(Update{Ref: ref, Value: s, Num: &x, Available: true,
				Attrs: map[string]any{"unit_of_measurement": map[string]string{"temperature": "°C", "humidity": "%", "battery": "%",
					"illuminance": "лк", "illuminance_lux": "лк"}[k]}})
		case bool:
			sink(Update{Ref: ref, Value: map[bool]string{true: "on", false: "off"}[x], Available: true})
		}
	}
}

// Browse: mapped heating relays, raw relays and Zigbee devices of this JetHub.
func (h *Heating) Browse(ctx context.Context) ([]Entity, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Entity
	for topic, payload := range h.cache {
		p := strings.Split(strings.TrimPrefix(topic, "heating/"), "/")
		if len(p) == 3 && p[2] == "state" && p[1] != "valves" {
			ref := p[0] + "/" + p[1]
			group := "Modbus-реле (отопление)"
			name := ref
			if p[0] == "_raw" {
				group, name = "Modbus-реле (добавленные)", "Реле адрес "+p[1]
			}
			out = append(out, Entity{Ref: ref, Name: name, State: strings.ToLower(payload), Kind: "relay", Group: group})
		}
		if len(p) == 2 && p[1] == "temperature" {
			out = append(out, Entity{Ref: p[0] + "/temperature", Name: p[0] + " — температура", State: payload, Kind: "sensor", Group: "Zigbee-датчики (отопление)"})
		}
	}
	for _, d := range h.devices {
		if d.Type == "Coordinator" || d.Def == nil {
			continue
		}
		props := map[string]bool{}
		for _, e := range d.Def.Exposes {
			if e.Property != "" {
				props[e.Property] = true
			}
			for _, f := range e.Features {
				if f.Property != "" {
					props[f.Property] = true
				}
			}
		}
		for prop := range props {
			kind := ""
			switch {
			case prop == "state" || strings.HasPrefix(prop, "state_"):
				kind = "relay"
			case prop == "temperature" || prop == "humidity" || prop == "illuminance" || prop == "illuminance_lux" ||
				prop == "occupancy" || prop == "presence" || prop == "contact":
				kind = "sensor"
			}
			if kind == "" {
				continue
			}
			ref := "z2m:" + d.Name + "/" + prop
			var st string
			if raw, ok := h.cache["zigbee2mqtt/"+d.Name]; ok {
				var m map[string]any
				if json.Unmarshal([]byte(raw), &m) == nil && m[prop] != nil {
					st = fmt.Sprint(m[prop])
				}
			}
			out = append(out, Entity{Ref: ref, Name: d.Name + " · " + prop + " (" + d.Def.Model + ")", State: st, Kind: kind, Group: "Zigbee (Zigbee2MQTT JetHub)"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Group+out[i].Ref < out[j].Group+out[j].Ref })
	return out, nil
}

// HasBridge: the SCADA Modbus bridge runs on this JetHub (relays can be added by bus address).
func (h *Heating) HasBridge() bool { return h.bridge }

// AddRaw asks the JetHub bridge to start polling a Modbus relay address.
func (h *Heating) AddRaw(addr int) error {
	if !h.bridge {
		return fmt.Errorf("на этом JetHub нет моста Modbus SCADA")
	}
	b, _ := json.Marshal(map[string]int{"add": addr})
	return h.publish("heating/_admin/raw/set", string(b))
}

func (h *Heating) publish(topic, payload string) error {
	h.mu.Lock()
	cl := h.client
	h.mu.Unlock()
	if cl == nil || !cl.IsConnectionOpen() {
		return fmt.Errorf("heating: MQTT не подключён")
	}
	tok := cl.Publish(topic, 1, false, payload)
	if !tok.WaitTimeout(5 * time.Second) {
		return fmt.Errorf("heating: publish timeout")
	}
	return tok.Error()
}

func (h *Heating) Command(ctx context.Context, t Target, c Command) error {
	var on bool
	switch c.Action {
	case "on":
		on = true
	case "off":
	default:
		return fmt.Errorf("unsupported action %q", c.Action)
	}
	if name, ok := strings.CutPrefix(t.Ref, "z2m:"); ok { // Zigbee2MQTT: <friendly>/<state property>
		i := strings.LastIndex(name, "/")
		dev, prop := name[:i], name[i+1:]
		b, _ := json.Marshal(map[string]string{prop: map[bool]string{true: "ON", false: "OFF"}[on]})
		return h.publish("zigbee2mqtt/"+dev+"/set", string(b))
	}
	return h.publish("heating/"+t.Ref+"/set", map[bool]string{true: "ON", false: "OFF"}[on])
}
