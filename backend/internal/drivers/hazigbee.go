package drivers

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Zigbee service window for a Home Assistant with the Zigbee2MQTT add-on (the same window as on a JetHub):
//   - devices: HA device registry entries of Zigbee2MQTT (identifier "zigbee2mqtt_0x…"), their entities = properties;
//   - pairing: the add-on's switch «…_bridge_permit_join» (Zigbee2MQTT opens it for 254 s);
//   - naming: zigbee2mqtt/bridge/request/device/rename through the HA service mqtt.publish (HA entity ids stay as
//     they are — SCADA devices keep working) + the HA device name.
// A property's SCADA ref is the HA entity id.

const haPermitDefault = 254 * time.Second

type haZigbee struct {
	mu        sync.Mutex
	permitEnd time.Time
}

var haZb sync.Map // driver name -> *haZigbee (pairing timer: Zigbee2MQTT does not report it to HA)

func (h *HomeAssistant) zb() *haZigbee {
	v, _ := haZb.LoadOrStore(h.Name(), &haZigbee{})
	return v.(*haZigbee)
}

type haDevice struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	NameByUser  string     `json:"name_by_user"`
	Model       string     `json:"model"`
	Vendor      string     `json:"manufacturer"`
	Identifiers [][]string `json:"identifiers"`
	DisabledBy  *string    `json:"disabled_by"`
}

type haEntity struct {
	EntityID   string  `json:"entity_id"`
	DeviceID   string  `json:"device_id"`
	DisabledBy *string `json:"disabled_by"`
	HiddenBy   *string `json:"hidden_by"`
	Category   *string `json:"entity_category"`
}

func (h *HomeAssistant) states(ctx context.Context) (map[string]haState, error) {
	res, err := h.call(ctx, map[string]any{"type": "get_states"})
	if err != nil {
		return nil, err
	}
	var list []haState
	if err := json.Unmarshal(res, &list); err != nil {
		return nil, err
	}
	out := make(map[string]haState, len(list))
	for _, s := range list {
		out[s.EntityID] = s
	}
	return out, nil
}

// permitEntity: the add-on's «permit join» switch (switch.zigbee2mqtt_bridge_permit_join).
func permitEntity(st map[string]haState) string {
	for id := range st {
		if strings.HasPrefix(id, "switch.") && strings.Contains(id, "bridge_permit_join") {
			return id
		}
	}
	return ""
}

func (h *HomeAssistant) ZigbeeStatus() ZigbeeStatus {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out := ZigbeeStatus{Devices: []ZigbeeDevice{}, Events: []ZigbeeEvent{}}
	st, err := h.states(ctx)
	if err != nil {
		out.Bridge = "нет связи с Home Assistant"
		return out
	}
	pe := permitEntity(st)
	if pe == "" {
		return out // no Zigbee2MQTT in this HA
	}
	out.Bridge = "online"
	if st[pe].State == "unavailable" {
		out.Bridge = "offline"
	}
	for id, s := range st {
		if strings.HasPrefix(id, "sensor.") && strings.HasSuffix(id, "bridge_version") {
			out.Version = s.State
		}
	}
	z := h.zb()
	z.mu.Lock()
	switch {
	case st[pe].State != "on":
		z.permitEnd = time.Time{}
	case z.permitEnd.IsZero() || time.Now().After(z.permitEnd): // opened elsewhere (HA, Z2M frontend)
		z.permitEnd = time.Now().Add(haPermitDefault)
	}
	if !z.permitEnd.IsZero() {
		t := z.permitEnd
		out.PermitEnd = &t
	}
	z.mu.Unlock()

	var devs []haDevice
	var ents []haEntity
	if res, err := h.call(ctx, map[string]any{"type": "config/device_registry/list"}); err == nil {
		_ = json.Unmarshal(res, &devs)
	}
	if res, err := h.call(ctx, map[string]any{"type": "config/entity_registry/list"}); err == nil {
		_ = json.Unmarshal(res, &ents)
	}
	byDev := map[string][]haEntity{}
	for _, e := range ents {
		if e.DeviceID != "" && e.DisabledBy == nil {
			byDev[e.DeviceID] = append(byDev[e.DeviceID], e)
		}
	}
	for _, d := range devs {
		ieee := ""
		for _, id := range d.Identifiers {
			if len(id) == 2 && id[0] == "mqtt" && strings.HasPrefix(id[1], "zigbee2mqtt_0x") {
				ieee = strings.TrimPrefix(id[1], "zigbee2mqtt_")
			}
		}
		if ieee == "" || d.DisabledBy != nil {
			continue
		}
		name := d.Name // Zigbee2MQTT friendly name (from discovery)
		zd := ZigbeeDevice{IEEE: ieee, Name: name, Model: d.Model, Vendor: d.Vendor, Description: d.NameByUser,
			Interviewed: true, Supported: true, Type: "EndDevice", Props: []ZigbeeProp{}}
		list := byDev[d.ID]
		sort.Slice(list, func(i, j int) bool { return list[i].EntityID < list[j].EntityID })
		for _, e := range list {
			if e.Category != nil || e.HiddenBy != nil {
				continue // configuration / diagnostic entities
			}
			domain := strings.SplitN(e.EntityID, ".", 2)[0]
			p := ZigbeeProp{Property: e.EntityID, Ref: e.EntityID}
			switch domain {
			case "switch", "light", "fan":
				p.Kind, p.Settable = "relay", true
			case "climate": // thermostatic radiator head: a valve for SCADA
				p.Kind, p.Settable, p.Ref = "trv", true, "trv:"+e.EntityID
			case "sensor", "binary_sensor":
				p.Kind = "sensor"
			default:
				continue
			}
			if s, ok := st[e.EntityID]; ok {
				p.Unit, _ = s.Attributes["unit_of_measurement"].(string)
				if fn, _ := s.Attributes["friendly_name"].(string); fn != "" {
					p.Title = fn
				}
			}
			if p.Kind == "trv" {
				p.Title += " — термоголовка (как клапан)"
			}
			zd.Props = append(zd.Props, p)
		}
		out.Devices = append(out.Devices, zd)
	}
	sort.Slice(out.Devices, func(i, j int) bool { return out.Devices[i].Name < out.Devices[j].Name })
	return out
}

func (h *HomeAssistant) PermitJoin(seconds int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := h.states(ctx)
	if err != nil {
		return err
	}
	pe := permitEntity(st)
	if pe == "" {
		return fmt.Errorf("в этом Home Assistant нет Zigbee2MQTT (переключателя permit_join)")
	}
	svc := "turn_off"
	if seconds > 0 {
		svc = "turn_on"
	}
	if err := h.CallService(ctx, "switch", svc, map[string]any{"entity_id": pe}); err != nil {
		return err
	}
	z := h.zb()
	z.mu.Lock()
	z.permitEnd = time.Time{}
	if seconds > 0 {
		z.permitEnd = time.Now().Add(haPermitDefault) // the switch always opens for Zigbee2MQTT's default time
	}
	z.mu.Unlock()
	return nil
}

func (h *HomeAssistant) RenameZigbee(ieee, name string) error {
	if !z2mNameRe.MatchString(name) {
		return fmt.Errorf("имя: латиница, цифры, _ и -, 2…40 символов")
	}
	var dev *ZigbeeDevice
	for _, d := range h.ZigbeeStatus().Devices {
		if d.Name == name && d.IEEE != ieee {
			return fmt.Errorf("имя %q уже занято устройством %s", name, d.IEEE)
		}
		if d.IEEE == ieee {
			dev = &d
		}
	}
	if dev == nil {
		return fmt.Errorf("устройство %s не найдено в сети", ieee)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{"from": ieee, "to": name, "homeassistant_rename": false})
	return h.CallService(ctx, "mqtt", "publish", map[string]any{"topic": "zigbee2mqtt/bridge/request/device/rename", "payload": string(payload)})
}
