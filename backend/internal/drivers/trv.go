package drivers

// Thermostatic radiator heads (Zigbee TRV) used by SCADA as valves: «open» = setpoint 30 °C, «close» = 5 °C;
// the zone scenario regulates by the room sensor, the head only opens or closes. A head counts as open when
// its setpoint is above the middle (someone may also turn it by hand).
const (
	trvOpen  = 30.0
	trvClose = 5.0
)

func trvSetpoint(on bool) float64 {
	if on {
		return trvOpen
	}
	return trvClose
}

func trvUpdate(ref string, sp float64, local any) Update {
	v := "off"
	if sp >= (trvOpen+trvClose)/2 {
		v = "on"
	}
	attrs := map[string]any{"temperature": sp}
	if t, ok := toFloat(local); ok {
		attrs["current_temperature"] = t
	}
	return Update{Ref: ref, Value: v, Available: true, Attrs: attrs}
}
