package drivers

import (
	"encoding/json"
	"testing"
)

func TestZigbeeProps(t *testing.T) {
	// 2-gang relay with power metering + a temperature/humidity sensor (Zigbee2MQTT definitions, shortened)
	raw := `[{"type":"switch","features":[{"type":"binary","property":"state_l1","access":7}]},
	{"type":"switch","features":[{"type":"binary","property":"state_l2","access":7}]},
	{"type":"numeric","property":"power","unit":"W","access":5},
	{"type":"enum","property":"power_on_behavior","access":7},
	{"type":"numeric","property":"temperature","unit":"°C","access":1},
	{"type":"binary","property":"contact","access":1},
	{"type":"numeric","property":"linkquality","access":1}]`
	var ex []z2mExpose
	if err := json.Unmarshal([]byte(raw), &ex); err != nil {
		t.Fatal(err)
	}
	got := map[string]ZigbeeProp{}
	for _, p := range zigbeeProps(ex) {
		got[p.Property] = p
	}
	want := map[string]string{"state_l1": "relay", "state_l2": "relay", "power": "sensor", "temperature": "sensor", "contact": "sensor"}
	if len(got) != len(want) {
		t.Fatalf("props %v", got)
	}
	for p, k := range want {
		if got[p].Kind != k {
			t.Errorf("%s: kind %q, want %q", p, got[p].Kind, k)
		}
	}
	if got["temperature"].Unit != "°C" || !got["state_l1"].Settable || got["contact"].Settable {
		t.Errorf("unit/settable: %+v", got)
	}
}
