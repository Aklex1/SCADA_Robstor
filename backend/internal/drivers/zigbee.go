package drivers

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Zigbee service window (pairing) for a JetHub running Zigbee2MQTT:
// open/close permit join, watch devices joining, rename a device to the name SCADA expects.

type ZigbeeDevice struct {
	IEEE        string       `json:"ieee"`
	Name        string       `json:"name"`
	Type        string       `json:"type"`
	Model       string       `json:"model"`
	Vendor      string       `json:"vendor"`
	Description string       `json:"description"`
	Interviewed bool         `json:"interviewed"`
	Supported   bool         `json:"supported"`
	Failed      bool         `json:"interview_failed,omitempty"` // interview failed: remove and pair again
	Props       []ZigbeeProp `json:"props"`                      // what the device reports / switches («свободная конфигурация»)
}

// ZigbeeProp: one property of a device that can become a SCADA node (ref z2m:<name>/<property>).
type ZigbeeProp struct {
	Property string `json:"property"`
	Kind     string `json:"kind"` // suggested: relay (switchable state) | sensor
	Unit     string `json:"unit,omitempty"`
	Settable bool   `json:"settable"`
	Ref      string `json:"ref,omitempty"`   // SCADA ref when it is not z2m:<name>/<property> (Home Assistant: the entity id)
	Title    string `json:"title,omitempty"` // human name of the property (Home Assistant entity name)
}

// service properties of every device: not offered as SCADA nodes
var zbSkip = map[string]bool{"linkquality": true, "update": true, "update_available": true, "power_on_behavior": true, "child_lock": true,
	"indicator_mode": true, "switch_type": true, "identify": true, "effect": true, "color_options": true, "backlight_mode": true}

func zigbeeProps(ex []z2mExpose) []ZigbeeProp {
	var out []ZigbeeProp
	seen := map[string]bool{}
	var walk func([]z2mExpose)
	walk = func(list []z2mExpose) {
		for _, e := range list {
			if e.Type == "climate" { // thermostatic radiator head: a valve for SCADA (open = setpoint 30, close = 5)
				for _, f := range e.Features {
					if strings.HasSuffix(f.Property, "heating_setpoint") && f.Access&2 != 0 && !seen["trv:"+f.Property] {
						seen["trv:"+f.Property] = true
						out = append(out, ZigbeeProp{Property: "trv:" + f.Property, Kind: "trv", Unit: "°C", Settable: true, Title: "термоголовка (как клапан)"})
						break
					}
				}
			}
			if len(e.Features) > 0 {
				walk(e.Features)
				continue
			}
			if e.Property == "" || seen[e.Property] || zbSkip[e.Property] {
				continue
			}
			seen[e.Property] = true
			p := ZigbeeProp{Property: e.Property, Unit: e.Unit, Settable: e.Access&2 != 0, Kind: "sensor"}
			if e.Type == "binary" && p.Settable && (e.Property == "state" || strings.HasPrefix(e.Property, "state_")) {
				p.Kind = "relay"
			} else if e.Type != "numeric" && e.Type != "binary" {
				continue // enums, text, composites without features: configuration, not states
			}
			out = append(out, p)
		}
	}
	walk(ex)
	return out
}

type ZigbeeEvent struct {
	At      time.Time `json:"at"`
	Type    string    `json:"type"` // device_joined | device_interview | device_announce | device_leave
	IEEE    string    `json:"ieee"`
	Name    string    `json:"name"`
	Status  string    `json:"status,omitempty"`
	Message string    `json:"message"`
}

type ZigbeeStatus struct {
	Bridge    string         `json:"bridge"` // online | offline | "" (no Zigbee2MQTT seen)
	Version   string         `json:"version,omitempty"`
	Coord     string         `json:"coordinator,omitempty"`
	PermitEnd *time.Time     `json:"permit_end,omitempty"` // pairing open until
	Devices   []ZigbeeDevice `json:"devices"`
	Events    []ZigbeeEvent  `json:"events"`
}

type zigbeeTracker struct {
	bridge    string
	version   string
	coord     string
	permitEnd time.Time
	events    []ZigbeeEvent
	backupCh  chan string                 // waiting ExportConfig: bridge/response/backup
	waiters   map[string]chan z2mResponse // bridge requests waiting for their response, by transaction
	txn       int
}

// z2mResponse: zigbee2mqtt/bridge/response/<request> {"status":"ok"|"error","error":"…","transaction":"…"}
type z2mResponse struct {
	Status      string `json:"status"`
	Error       string `json:"error"`
	Transaction string `json:"transaction"`
}

// ErrZ2MNoReply: the broker took the request but Zigbee2MQTT never saw it — typically the MQTT user may not publish there.
var ErrZ2MNoReply = errors.New("Zigbee2MQTT не ответил на запрос. Скорее всего, у пользователя MQTT этого контроллера нет прав на публикацию " +
	"в zigbee2mqtt/bridge/request/# (ACL брокера) — брокер молча отбрасывает такие сообщения")

// z2mRequest publishes zigbee2mqtt/bridge/request/<req> and waits for Zigbee2MQTT's response (matched by transaction).
func (h *Heating) z2mRequest(req string, body map[string]any, timeout time.Duration) error {
	h.mu.Lock()
	if h.zb.waiters == nil {
		h.zb.waiters = map[string]chan z2mResponse{}
	}
	h.zb.txn++
	tx := fmt.Sprintf("scada-%d-%d", time.Now().UnixMilli()%100000, h.zb.txn)
	ch := make(chan z2mResponse, 1)
	h.zb.waiters[tx] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.zb.waiters, tx)
		h.mu.Unlock()
	}()
	body["transaction"] = tx
	b, _ := json.Marshal(body)
	if err := h.publish("zigbee2mqtt/bridge/request/"+req, string(b)); err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.Status != "ok" {
			return fmt.Errorf("Zigbee2MQTT: %s", strings.TrimSpace(r.Error+" ("+r.Status+")"))
		}
		return nil
	case <-time.After(timeout):
		return ErrZ2MNoReply
	}
}

// z2mBridge handles zigbee2mqtt/bridge/* topics (caller holds nothing; takes mu).
func (h *Heating) z2mBridge(sub, payload string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	z := &h.zb
	if strings.HasPrefix(sub, "response/") && sub != "response/backup" {
		var r z2mResponse
		if json.Unmarshal([]byte(payload), &r) == nil && r.Transaction != "" {
			if ch := z.waiters[r.Transaction]; ch != nil {
				select {
				case ch <- r:
				default:
				}
			}
		}
		return
	}
	switch sub {
	case "response/backup":
		if z.backupCh != nil {
			select {
			case z.backupCh <- payload:
			default:
			}
		}
	case "state":
		var m struct{ State string }
		if json.Unmarshal([]byte(payload), &m) == nil && m.State != "" {
			z.bridge = m.State
		} else {
			z.bridge = strings.Trim(payload, `" `)
		}
	case "info":
		var m struct {
			Version     string `json:"version"`
			PermitJoin  bool   `json:"permit_join"`
			PermitEnd   int64  `json:"permit_join_end"` // ms epoch (Z2M 2.x)
			Coordinator struct {
				Type string `json:"type"`
				Meta struct {
					Revision any `json:"revision"`
				} `json:"meta"`
			} `json:"coordinator"`
		}
		if json.Unmarshal([]byte(payload), &m) != nil {
			return
		}
		z.version = m.Version
		z.coord = strings.TrimSpace(m.Coordinator.Type + " " + fmt.Sprint(m.Coordinator.Meta.Revision))
		switch {
		case !m.PermitJoin:
			z.permitEnd = time.Time{}
		case m.PermitEnd > 0:
			z.permitEnd = time.UnixMilli(m.PermitEnd)
		case z.permitEnd.IsZero():
			z.permitEnd = time.Now().Add(254 * time.Second)
		}
	case "event":
		var m struct {
			Type string `json:"type"`
			Data struct {
				IEEE   string `json:"ieee_address"`
				Name   string `json:"friendly_name"`
				Status string `json:"status"`
				Def    *struct {
					Model  string `json:"model"`
					Vendor string `json:"vendor"`
				} `json:"definition"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(payload), &m) != nil {
			return
		}
		ev := ZigbeeEvent{At: time.Now(), Type: m.Type, IEEE: m.Data.IEEE, Name: m.Data.Name, Status: m.Data.Status}
		switch m.Type {
		case "device_joined":
			ev.Message = "Устройство подключилось к сети"
		case "device_interview":
			ev.Message = map[string]string{"started": "Опрос устройства…", "successful": "Опрос завершён — устройство готово",
				"failed": "Опрос не удался — повторите сопряжение"}[m.Data.Status]
			if m.Data.Def != nil {
				ev.Message += " (" + m.Data.Def.Vendor + " " + m.Data.Def.Model + ")"
			}
		case "device_announce":
			ev.Message = "Устройство на связи"
		case "device_leave":
			ev.Message = "Устройство покинуло сеть"
		default:
			return
		}
		z.events = append(z.events, ev)
		if len(z.events) > 50 {
			z.events = z.events[len(z.events)-50:]
		}
	}
}

func (h *Heating) ZigbeeStatus() ZigbeeStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := ZigbeeStatus{Bridge: h.zb.bridge, Version: h.zb.version, Coord: h.zb.coord, Devices: []ZigbeeDevice{},
		Events: append([]ZigbeeEvent{}, h.zb.events...)}
	if !h.zb.permitEnd.IsZero() && time.Now().Before(h.zb.permitEnd) {
		t := h.zb.permitEnd
		st.PermitEnd = &t
	}
	for _, d := range h.devices {
		if d.Type == "Coordinator" {
			continue
		}
		zd := ZigbeeDevice{IEEE: d.IEEE, Name: d.Name, Type: d.Type, Interviewed: d.Interviewed, Supported: d.Supported,
			Failed: strings.EqualFold(d.InterviewState, "FAILED")}
		if d.Def != nil {
			zd.Model, zd.Vendor, zd.Description = d.Def.Model, d.Def.Vendor, d.Def.Description
			zd.Props = zigbeeProps(d.Def.Exposes)
		}
		st.Devices = append(st.Devices, zd)
	}
	return st
}

// PermitJoin opens (seconds > 0, max 254) or closes (0) pairing on the whole Zigbee network.
func (h *Heating) PermitJoin(seconds int) error {
	if seconds < 0 || seconds > 254 {
		return fmt.Errorf("время сопряжения 0…254 с")
	}
	if err := h.z2mRequest("permit_join", map[string]any{"time": seconds}, 6*time.Second); err != nil {
		return err
	}
	h.mu.Lock()
	if seconds == 0 {
		h.zb.permitEnd = time.Time{}
	} else {
		h.zb.permitEnd = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	h.mu.Unlock()
	return nil
}

var z2mNameRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{2,40}$`)

// RenameZigbee gives a device (by IEEE address) the friendly name SCADA refers to (z2m:<name>/…).
func (h *Heating) RenameZigbee(ieee, name string) error {
	if !z2mNameRe.MatchString(name) {
		return fmt.Errorf("имя: латиница, цифры, _ и -, 2…40 символов")
	}
	h.mu.Lock()
	found := false
	for _, d := range h.devices {
		if d.Name == name && d.IEEE != ieee {
			h.mu.Unlock()
			return fmt.Errorf("имя %q уже занято устройством %s", name, d.IEEE)
		}
		found = found || d.IEEE == ieee
	}
	h.mu.Unlock()
	if !found {
		return fmt.Errorf("устройство %s не найдено в сети", ieee)
	}
	return h.z2mRequest("device/rename", map[string]any{"from": ieee, "to": name, "homeassistant_rename": false}, 6*time.Second)
}

// ---------------------------------------------------------------- RS-485 line test (Modbus bridge)

type ModbusSlave struct {
	Slave  int      `json:"slave"`
	Online bool     `json:"online"`
	Freq   *float64 `json:"freq,omitempty"`   // actual output frequency, Hz
	Status *int     `json:"status,omitempty"` // 0x2002 bits
	Fault  *int     `json:"fault,omitempty"`  // 0x2003 fault code
}

type ModbusBridge struct {
	Base   string          `json:"base"`
	Online bool            `json:"online"`
	Slaves []ModbusSlave   `json:"slaves"`
	Test   json.RawMessage `json:"test,omitempty"` // last line test result (from the bridge)
}

func (h *Heating) ModbusBridges() []ModbusBridge {
	h.mu.Lock()
	defer h.mu.Unlock()
	bases := map[string]bool{}
	for b := range h.bridges {
		bases[b] = true
	}
	for b := range h.tests {
		bases[b] = true
	}
	var out []ModbusBridge
	for b := range bases {
		mb := ModbusBridge{Base: b, Online: h.bridges[b], Test: h.tests[b], Slaves: []ModbusSlave{}}
		for k, v := range h.vfds {
			if !strings.HasPrefix(k, b+"/") {
				continue
			}
			sl, _ := strconv.Atoi(k[len(b)+1:])
			s := ModbusSlave{Slave: sl, Online: v.online}
			if v.outFreq >= 0 {
				f := float64(v.outFreq) / 100
				s.Freq = &f
			}
			if v.status >= 0 {
				st := v.status
				s.Status = &st
			}
			if v.fault >= 0 {
				f := v.fault
				s.Fault = &f
			}
			mb.Slaves = append(mb.Slaves, s)
		}
		sort.Slice(mb.Slaves, func(i, j int) bool { return mb.Slaves[i].Slave < mb.Slaves[j].Slave })
		out = append(out, mb)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Base < out[j].Base })
	return out
}

// ModbusTest asks the bridge to probe the RS-485 line (slaves, optional address scan, all ports).
func (h *Heating) ModbusTest(base string, slaves []int, scanTo int, allPorts bool) error {
	if !strings.HasSuffix(base, "/modbus") || strings.ContainsAny(base, "#+ ") {
		return fmt.Errorf("неверный мост %q", base)
	}
	b, _ := json.Marshal(map[string]any{"slaves": slaves, "scan_to": scanTo, "all_ports": allPorts})
	return h.publish(base+"/bridge/test/set", string(b))
}
