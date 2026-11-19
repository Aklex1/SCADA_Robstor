package drivers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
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
//   - VFDs behind the Modbus RS-485 bridge:              refs "vfd:<base>/<slave>" (e.g. vfd:kitchen/modbus/10);
//     fault reset of several VFDs: action node with ref "vfd:<base>/<slave>,<slave>"
type Heating struct {
	name            string // "heating" (JetHub 55.82) or e.g. "kitchen_zb" (kitchen JetHub Zigbee)
	bridge          bool   // SCADA heating/Modbus bridge runs on this JetHub (online via heating/bridge/status)
	url, user, pass string
	log             *slog.Logger

	mu sync.Mutex
	// modbusQ: Modbus bridge messages are handled by one goroutine in arrival order — MQTT handlers run
	// concurrently, and a VFD state computed earlier must not reach the hub after a newer one
	modbusQ chan [3]string       // base, rest, payload
	watched []string             // refs SCADA shows (z2m relays without a known state are asked for it)
	asked   map[string]time.Time // last /get per ref
	client  mqtt.Client
	avail   map[string]bool   // ref -> relay availability
	state   map[string]string // ref -> last relay state
	cache   map[string]string // topic -> last payload (for Resync / Browse)
	sink    Sink
	online  func(bool)
	devices []z2mDevice
	vfds    map[string]*vfdState       // "<base>/<slave>" -> last registers
	bridges map[string]bool            // "<base>" -> modbus bridge online
	zb      zigbeeTracker              // Zigbee2MQTT bridge state / pairing (service window)
	tests   map[string]json.RawMessage // "<base>" -> last RS-485 line test result
	// Zigbee devices that just restarted (device_announce = powered up, or availability offline -> online):
	// their reported state may not match reality yet (a ZBMINIR2 in «following» mode reacts to contact
	// changes only, so after a power cut it stays OFF with the contact closed). Sent as attribute "rejoined".
	rejoin map[string]time.Time // friendly name -> when
	devOn  map[string]bool      // friendly name -> last availability seen live
}

// VEDA VF-51 over Modbus RTU (manual ch.8, table 8-7.2):
// 0x2000 set frequency x100 (R/W), 0x2001 command (WRITE ONLY: 1 start, 5 stop, 7 fault reset),
// 0x2002 status (R: b0 running, b4 fault, b6 warning), 0x2003 fault code (R),
// 0x2101 output frequency x100 (R, C00.01), 0x2102 output current (R, C00.02).
const (
	vfdRegFreq    = 0x2000
	vfdRegCmd     = 0x2001
	vfdRegStatus  = 0x2002
	vfdRegFault   = 0x2003
	vfdRegOutFreq = 0x2101
	vfdRegCurrent = 0x2102
	vfdStart      = 1
	vfdStop       = 5
	vfdReset      = 7
	vfdMaxHz      = 50.0 // 100 % = 50 Hz
)

type vfdState struct {
	freq, status, fault, outFreq, current int // -1 = not read yet
	online                                bool
	startFailed                           bool // did not start after 2 fault resets (cleared when running)
}

// z2mExpose: a capability of a Zigbee2MQTT device; composite ones (switch, light…) carry Features.
// Access bits: 1 = published, 2 = settable, 4 = gettable.
type z2mExpose struct {
	Type     string      `json:"type"`
	Name     string      `json:"name"`
	Property string      `json:"property"`
	Unit     string      `json:"unit"`
	Access   int         `json:"access"`
	Features []z2mExpose `json:"features"`
	ValueMin *float64    `json:"value_min"`
	ValueMax *float64    `json:"value_max"`
	Step     *float64    `json:"value_step"`
}

type z2mDevice struct {
	Name           string `json:"friendly_name"`
	IEEE           string `json:"ieee_address"`
	Type           string `json:"type"`
	Interviewed    bool   `json:"interview_completed"`
	InterviewState string `json:"interview_state"` // Z2M 2.x: PENDING | IN_PROGRESS | SUCCESSFUL | FAILED
	Supported      bool   `json:"supported"`
	Def            *struct {
		Model       string      `json:"model"`
		Vendor      string      `json:"vendor"`
		Description string      `json:"description"`
		Exposes     []z2mExpose `json:"exposes"`
	} `json:"definition"`
}

func NewHeating(url, user, pass string, log *slog.Logger) *Heating {
	return NewJetHubMQTT("heating", url, user, pass, true, log)
}

// NewJetHubMQTT: same driver for any JetHub broker (Zigbee2MQTT + optional heating bridge).
func NewJetHubMQTT(name, url, user, pass string, bridge bool, log *slog.Logger) *Heating {
	h := &Heating{name: name, bridge: bridge, url: url, user: user, pass: pass, log: log.With("driver", name),
		avail: map[string]bool{}, state: map[string]string{}, cache: map[string]string{}, vfds: map[string]*vfdState{}, bridges: map[string]bool{}, tests: map[string]json.RawMessage{}, asked: map[string]time.Time{}, rejoin: map[string]time.Time{}, devOn: map[string]bool{}}
	h.modbusQ = make(chan [3]string, 4096)
	go func() {
		for m := range h.modbusQ {
			h.mu.Lock()
			sink := h.sink
			h.mu.Unlock()
			if sink != nil {
				h.onModbus(m[0], m[1], m[2], sink)
			}
		}
	}()
	return h
}

func (h *Heating) Name() string { return h.name }
func (h *Heating) Watch(refs []string) {
	h.mu.Lock()
	h.watched = refs
	h.mu.Unlock()
	go h.askMissing()
}

// askMissing: a Zigbee relay reports its state only on change — one added to SCADA (or after a restart of
// Zigbee2MQTT) would stay «нет связи» until switched. Ask such relays once: zigbee2mqtt/<dev>/get {"state":""}.
func (h *Heating) askMissing() {
	time.Sleep(3 * time.Second) // let the retained / cached messages arrive first
	h.mu.Lock()
	ask := map[string]map[string]string{}
	for _, r := range h.watched {
		name, ok := strings.CutPrefix(r, "z2m:")
		i := strings.LastIndex(name, "/")
		if !ok || i <= 0 {
			continue
		}
		dev, prop := name[:i], name[i+1:]
		if prop != "state" && !strings.HasPrefix(prop, "state_") {
			continue // sensors sleep: a /get would not be answered
		}
		if raw, has := h.cache["zigbee2mqtt/"+dev]; has && strings.Contains(raw, `"`+prop+`"`) {
			continue
		}
		if time.Since(h.asked[r]) < 10*time.Minute {
			continue
		}
		if ask[dev] == nil {
			ask[dev] = map[string]string{}
		}
		ask[dev][prop] = ""
	}
	h.mu.Unlock()
	for dev, body := range ask {
		b, _ := json.Marshal(body)
		if err := h.publish("zigbee2mqtt/"+dev+"/get", string(b)); err != nil {
			h.log.Debug("z2m get", "device", dev, "err", err)
			continue // not connected yet: asked again on connect
		}
		h.mu.Lock()
		for prop := range body {
			h.asked["z2m:"+dev+"/"+prop] = time.Now()
		}
		h.mu.Unlock()
	}
}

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
		// one SUBSCRIBE for all topics, confirmed by the broker: three separate unconfirmed ones lost
		// «+/modbus/#» now and then — the kitchen VFDs then stayed «нет связи» until the next reconnect
		go func() {
			topics := map[string]byte{"heating/#": 1, "zigbee2mqtt/#": 0, "+/modbus/#": 0}
			cb := func(_ mqtt.Client, m mqtt.Message) { h.onMessage(m.Topic(), string(m.Payload()), true) }
			for try := 1; try <= 5 && c.IsConnectionOpen(); try++ {
				tok := c.SubscribeMultiple(topics, cb)
				if tok.WaitTimeout(10*time.Second) && tok.Error() == nil {
					return
				}
				h.log.Warn("subscribe failed, retrying", "try", try, "err", tok.Error())
				time.Sleep(2 * time.Second)
			}
		}()
		go h.askMissing()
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
	if store && !strings.HasPrefix(topic, "zigbee2mqtt/bridge/response/") { // responses (e.g. backup zip) are not state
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
	if i := strings.Index(topic, "/modbus/"); i > 0 && !strings.HasPrefix(topic, "heating/") {
		h.modbusQ <- [3]string{topic[:i+len("/modbus")], topic[i+len("/modbus/"):], payload}
		return
	}
	p := strings.Split(strings.TrimPrefix(topic, "heating/"), "/")
	switch {
	case len(p) == 2 && p[0] == "bridge" && p[1] == "status":
		online(payload == "online")
	case len(p) == 2 && (p[1] == "temperature" || p[1] == "humidity"):
		attrs := map[string]any{"unit_of_measurement": map[string]string{"temperature": "°C", "humidity": "%"}[p[1]]}
		h.mu.Lock()
		b, hasB := h.cache["heating/"+p[0]+"/battery"]
		h.mu.Unlock()
		if v := parseNum(b); hasB && v != nil {
			attrs["battery"] = *v // battery of the zone's Zigbee sensor (bridge: heating/<loc>/battery)
		}
		sink(Update{Ref: p[0] + "/" + p[1], Value: payload, Num: parseNum(payload), Available: true, Attrs: attrs})
	case len(p) == 2 && p[1] == "battery" && store: // re-send the temperature with the new battery level
		h.mu.Lock()
		t, has := h.cache["heating/"+p[0]+"/temperature"]
		h.mu.Unlock()
		if has {
			h.onMessage("heating/"+p[0]+"/temperature", t, false)
		}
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
	if sub, ok := strings.CutPrefix(rest, "bridge/"); ok {
		h.z2mBridge(sub, payload)
		if sub == "event" { // a device announced itself = it has just powered up: re-emit its state with the mark
			var ev struct {
				Type string `json:"type"`
				Data struct {
					Name   string `json:"friendly_name"`
					Status string `json:"status"`
				} `json:"data"`
			}
			// device_announce: powered up; device_interview started: re-interviewed (e.g. rebooted after an OTA update)
			ok := json.Unmarshal([]byte(payload), &ev) == nil
			restarted := ev.Type == "device_announce" || (ev.Type == "device_interview" && ev.Data.Status == "started")
			if ok && restarted && ev.Data.Name != "" {
				h.mu.Lock()
				h.rejoin[ev.Data.Name] = time.Now()
				last, has := h.cache["zigbee2mqtt/"+ev.Data.Name]
				h.mu.Unlock()
				if has {
					h.onZ2M(ev.Data.Name, last, sink)
				}
			}
		}
		return
	}
	if strings.HasSuffix(rest, "/set") || strings.HasSuffix(rest, "/get") {
		return
	}
	if name, ok := strings.CutSuffix(rest, "/availability"); ok {
		on := payload == "online" || strings.Contains(payload, `"online"`)
		h.mu.Lock()
		if was, seen := h.devOn[name]; seen && !was && on {
			h.rejoin[name] = time.Now() // was offline while SCADA watched: restarted
		}
		h.devOn[name] = on
		h.mu.Unlock()
		// power monitor: a relay fed from the monitored line — on the network = powered
		sink(Update{Ref: "z2m:" + name + "/@power", Value: map[bool]string{true: "on", false: "off"}[on], Available: true})
		if on { // back online: show its last known state at once
			h.mu.Lock()
			last, has := h.cache["zigbee2mqtt/"+name]
			h.mu.Unlock()
			if has {
				h.onZ2M(name, last, sink)
			}
			return
		}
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
	batt, hasBatt := m["battery"].(float64) // battery-powered device: every property carries the level
	h.mu.Lock()
	rejoined := h.rejoin[rest]
	h.mu.Unlock()
	for k, v := range m {
		ref := "z2m:" + rest + "/" + k
		switch x := v.(type) {
		case string:
			u := Update{Ref: ref, Value: strings.ToLower(x), Available: true}
			if !rejoined.IsZero() {
				u.Attrs = map[string]any{"rejoined": float64(rejoined.Unix())}
			}
			sink(u)
		case float64:
			if strings.HasSuffix(k, "heating_setpoint") { // thermostatic head used as a valve
				u := trvUpdate("z2m:"+rest+"/trv:"+k, x, m["local_temperature"], h.trvRange(rest, k))
				if hasBatt {
					u.Attrs["battery"] = batt
				}
				sink(u)
			}
			s := strconv.FormatFloat(x, 'f', -1, 64)
			attrs := map[string]any{"unit_of_measurement": map[string]string{"temperature": "°C", "humidity": "%", "battery": "%",
				"illuminance": "лк", "illuminance_lux": "лк"}[k]}
			if hasBatt {
				attrs["battery"] = batt
			}
			sink(Update{Ref: ref, Value: s, Num: &x, Available: true, Attrs: attrs})
		case bool:
			sink(Update{Ref: ref, Value: map[bool]string{true: "on", false: "off"}[x], Available: true})
		}
	}
}

// onModbus: <base>/bridge/state, <base>/<slave>/online, <base>/<slave>/<reg> from modbus_mqtt_bridge.py.
func (h *Heating) onModbus(base, rest, payload string, sink Sink) {
	p := strings.Split(rest, "/")
	h.mu.Lock()
	var changed []string
	switch {
	case len(p) == 3 && p[0] == "bridge" && p[1] == "test" && p[2] == "result":
		h.tests[base] = json.RawMessage(payload)
	case len(p) == 2 && p[0] == "bridge" && p[1] == "state":
		h.bridges[base] = payload == "online"
		for k := range h.vfds {
			if strings.HasPrefix(k, base+"/") {
				changed = append(changed, k)
			}
		}
	case len(p) == 2 && p[1] == "online":
		v := h.vfd(base + "/" + p[0])
		v.online = payload == "true"
		changed = append(changed, base+"/"+p[0])
	case len(p) == 2:
		reg, err1 := strconv.Atoi(p[1])
		val, err2 := strconv.Atoi(strings.TrimSpace(payload))
		if err1 != nil || err2 != nil {
			break
		}
		v := h.vfd(base + "/" + p[0])
		switch reg {
		case vfdRegFreq:
			v.freq = val
		case vfdRegStatus:
			v.status = val
			if val&1 != 0 {
				v.startFailed = false
			}
		case vfdRegFault:
			v.fault = val
		case vfdRegOutFreq:
			v.outFreq = val
		case vfdRegCurrent:
			v.current = val
		}
		changed = append(changed, base+"/"+p[0])
	}
	ups := make([]Update, 0, len(changed))
	for _, k := range changed {
		ups = append(ups, h.vfdUpdate(k, h.bridges[base]))
	}
	h.mu.Unlock()
	for _, u := range ups {
		sink(u)
	}
}

func (h *Heating) vfd(key string) *vfdState {
	v := h.vfds[key]
	if v == nil {
		v = &vfdState{freq: -1, status: -1, fault: -1, outFreq: -1, current: -1}
		h.vfds[key] = v
	}
	return v
}

// vfdUpdate: state of a VFD as a fan with speed (caller holds mu).
func (h *Heating) vfdUpdate(key string, bridgeOn bool) Update {
	v := h.vfds[key]
	ref := "vfd:" + key
	if v == nil || !v.online || !bridgeOn || v.status < 0 {
		return Update{Ref: ref, Value: "unavailable"}
	}
	val := "off"
	if v.status&1 != 0 { // bit 0: running
		val = "on"
	}
	attrs := map[string]any{"status": v.status, "vfd_fault": v.status&0x10 != 0, "vfd_warning": v.status&0x40 != 0, "start_failed": v.startFailed}
	if v.fault > 0 {
		attrs["fault_code"] = v.fault
	}
	if v.freq >= 0 { // set point -> speed % (slider)
		attrs["set_freq"] = float64(v.freq) / 100
		attrs["speed"] = int(float64(v.freq)/100/vfdMaxHz*100 + 0.5)
	}
	if v.outFreq >= 0 { // actual output frequency
		attrs["freq"] = float64(v.outFreq) / 100
	}
	return Update{Ref: ref, Value: val, Available: true, Attrs: attrs}
}

// vfdCommand: on / off / set_speed (%) / reset for "vfd:<base>/<slave>[,<slave>…]".
func (h *Heating) vfdCommand(ref string, c Command) error {
	key := strings.TrimPrefix(ref, "vfd:")
	i := strings.LastIndex(key, "/")
	base, slaves := key[:i], strings.Split(key[i+1:], ",")
	set := func(slave string, reg, val int) error {
		return h.publish(fmt.Sprintf("%s/%s/%d/set", base, slave, reg), strconv.Itoa(val))
	}
	for _, sl := range slaves {
		var err error
		switch c.Action {
		case "on":
			h.mu.Lock()
			v := h.vfd(base + "/" + sl)
			freq := v.freq
			h.mu.Unlock()
			if err = set(sl, vfdRegCmd, vfdStart); err == nil && freq <= 0 { // never start at 0 Hz
				err = set(sl, vfdRegFreq, int(vfdMaxHz*100))
			}
			if err == nil {
				go h.vfdStartWatch(base, sl, set)
			}
		case "off":
			err = set(sl, vfdRegCmd, vfdStop)
		case "reset":
			err = set(sl, vfdRegCmd, vfdReset)
		case "set_speed":
			pct, ok := toFloat(c.Value)
			if !ok || pct < 0 || pct > 100 {
				return fmt.Errorf("скорость 0…100 %%")
			}
			err = set(sl, vfdRegFreq, int(pct*vfdMaxHz+0.5)) // % * 0.5 Hz * 100
		default:
			return fmt.Errorf("ПЧ: неизвестная команда %q", c.Action)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// vfdStartWatch: if the VFD did not start (no running bit / no output frequency) or is in fault
// some seconds after "start", send "fault reset" (0x2001 = 7, manual table 8-7.2) and start again (max 2 tries).
func (h *Heating) vfdStartWatch(base, slave string, set func(string, int, int) error) {
	key := base + "/" + slave
	for try := 1; try <= 2; try++ {
		time.Sleep(15 * time.Second)
		h.mu.Lock()
		v := h.vfds[key]
		ok := v != nil && v.online && v.status >= 0 && v.status&1 != 0 && v.status&0x10 == 0 && v.outFreq > 0
		fault, status, out := 0, -1, -1
		if v != nil {
			fault, status, out = v.fault, v.status, v.outFreq
		}
		h.mu.Unlock()
		if ok {
			return
		}
		if v == nil || !v.online {
			h.log.Warn("vfd not answering after start", "vfd", key)
			return
		}
		h.log.Warn("vfd did not start — fault reset and restart", "vfd", key, "try", try, "status", status, "fault_code", fault, "out_freq", out)
		if set(slave, vfdRegCmd, vfdReset) != nil {
			return
		}
		time.Sleep(2 * time.Second)
		if set(slave, vfdRegCmd, vfdStart) != nil {
			return
		}
	}
	h.log.Error("vfd still not running after 2 fault resets", "vfd", key)
	h.mu.Lock()
	if v := h.vfds[key]; v != nil {
		v.startFailed = true
	}
	u := h.vfdUpdate(key, h.bridges[base])
	sink := h.sink
	h.mu.Unlock()
	if sink != nil {
		sink(u) // -> alarm «ПЧ не запустился»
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
	for k := range h.vfds {
		sl := k[strings.LastIndex(k, "/")+1:]
		out = append(out, Entity{Ref: "vfd:" + k, Name: "ПЧ Modbus адрес " + sl + " (" + k + ")", Kind: "fan", Group: "ПЧ (Modbus RS-485 через мост)"})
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
	if strings.HasPrefix(t.Ref, "vfd:") {
		return h.vfdCommand(t.Ref, c)
	}
	if i := strings.Index(t.Ref, "/trv:"); strings.HasPrefix(t.Ref, "z2m:") && i > 0 {
		return h.trvCommand(t.Ref[len("z2m:"):i], t.Ref[i+len("/trv:"):], c)
	}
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

// trvRange: the setpoint range of a head from its Zigbee2MQTT definition.
func (h *Heating) trvRange(dev, prop string) trvRange {
	h.mu.Lock()
	defer h.mu.Unlock()
	var r trvRange
	var walk func([]z2mExpose)
	walk = func(list []z2mExpose) {
		for _, e := range list {
			if e.Property == prop && e.ValueMin != nil && e.ValueMax != nil {
				r.min, r.max = *e.ValueMin, *e.ValueMax
				if e.Step != nil {
					r.step = *e.Step
				}
			}
			walk(e.Features)
		}
	}
	for _, d := range h.devices {
		if d.Name == dev && d.Def != nil {
			walk(d.Def.Exposes)
		}
	}
	return r
}

// trvCommand: a thermostatic head — open / close (setpoint 30 / 5) or an exact setpoint (within its range).
func (h *Heating) trvCommand(dev, sp string, c Command) error {
	var v float64
	switch c.Action {
	case "on", "off":
		v = trvSetpoint(c.Action == "on")
	case "set_temperature":
		x, ok := toFloat(c.Value)
		if !ok {
			return fmt.Errorf("термоголовка: нужна температура")
		}
		v = x
	default:
		return fmt.Errorf("термоголовка: команда %q не поддерживается", c.Action)
	}
	if r := h.trvRange(dev, sp); r.max > r.min {
		v = math.Max(r.min, math.Min(r.max, v))
	}
	set := map[string]any{sp: v}
	h.mu.Lock()
	last := h.cache["zigbee2mqtt/"+dev]
	h.mu.Unlock()
	var st map[string]any
	if v > trvClose && json.Unmarshal([]byte(last), &st) == nil && st["system_mode"] == "off" {
		set["system_mode"] = "heat"
	}
	b, _ := json.Marshal(set)
	return h.publish("zigbee2mqtt/"+dev+"/set", string(b))
}
