package config

import "fmt"

// OWEN TRM1032M-X2 register map (manual, 13.2 «Карта регистров») for the nodes of an ITP segment:
// node id -> function (3 holding / 4 input), address, type. Used when the regulator is polled by a SCADA
// «modbus» controller (Modbus TCP gateway / intermediate controller) instead of Home Assistant.
type mbReg struct {
	fn, addr int
	typ      string
}

var trm1032mMap = map[string]mbReg{
	"t_out": {4, 514, "f32w"}, "c1_t": {4, 512, "i16"}, "c2_t": {4, 513, "i16"}, "c3_t": {4, 516, "i16"},
	"c1_sp": {4, 523, "i16"}, "c2_sp": {4, 524, "i16"}, "c3_sp": {4, 525, "i16"},
	"c1_kzr": {4, 2560, "f32w"}, "c2_kzr": {4, 2562, "f32w"},
	"c1_mode": {4, 520, "u16"}, "c2_mode": {4, 521, "u16"}, "c3_mode": {4, 522, "u16"},
	"do": {4, 0, "u16"}, "di": {4, 256, "u16"}, "prm": {4, 517, "u16"}, "av1": {4, 518, "u16"}, "av2": {4, 519, "u16"},
	"conf_circuit": {3, 526, "u16"}, "conf_scheme": {3, 529, "u16"}, "conf_sp": {3, 530, "i16"}, "conf_hyst": {3, 531, "f32w"},
	"conf_kp": {3, 533, "f32w"}, "conf_ti": {3, 535, "u16"}, "conf_td": {3, 536, "u16"}, "conf_alarm_t": {3, 537, "i16"},
	"conf_av_valve": {3, 538, "u16"}, "conf_stop_valve": {3, 539, "u16"},
	"conf_x1": {3, 540, "f32w"}, "conf_x2": {3, 542, "f32w"}, "conf_x3": {3, 544, "f32w"}, "conf_x4": {3, 546, "f32w"},
	"conf_y1": {3, 548, "i16"}, "conf_y2": {3, 549, "i16"}, "conf_y3": {3, 550, "i16"}, "conf_y4": {3, 551, "i16"},
	"conf_offset": {3, 552, "f32w"}, "conf_pump1": {3, 554, "u16"}, "conf_pump2": {3, 555, "u16"}, "conf_min_time": {3, 556, "u16"},
	"conf_pump_change": {3, 557, "u16"}, "conf_holiday_offset": {3, 558, "i16"}, "conf_night_offset": {3, 559, "i16"},
	"conf_heat_time": {3, 560, "u16"}, "conf_heat_offset": {3, 561, "i16"}, "conf_day_offset": {3, 562, "i16"},
	"conf_season_sp": {3, 563, "i16"}, "conf_prior_mode": {3, 564, "u16"}, "conf_prior_sp": {3, 565, "i16"}, "conf_prior_t": {3, 566, "u16"},
}

// ApplyDeviceBinding: the ITP source chosen in the UI (setting "device:<segment>") replaces the plant.yaml one.
// Source modbus: every node of the segment is read by that controller at its register (+offset).
// Source ha: nodes keep their HA sensor refs, only the HA controller / hub / slave may change.
func ApplyDeviceBinding(p *Plant, segment string, b DeviceSpec) error {
	s := p.Segments[segment]
	if s == nil || s.Device == nil {
		return fmt.Errorf("раздел %s без регулятора", segment)
	}
	b.Type = s.Device.Type
	if b.Source != "modbus" {
		b.Source = "ha"
	}
	for _, n := range s.Nodes {
		switch b.Source {
		case "modbus":
			r, ok := trm1032mMap[n.ID]
			if !ok {
				continue
			}
			n.Driver = b.Driver
			n.Ref = fmt.Sprintf("mb:%d:%d:%d:%s", b.Slave, r.fn, r.addr+b.Offset, r.typ)
		default:
			if n.Driver == s.Device.Driver {
				n.Driver = b.Driver
			}
		}
	}
	s.Device = &b
	return nil
}
