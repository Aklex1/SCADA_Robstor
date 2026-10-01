package core

import (
	"testing"

	"scada/internal/config"
)

func TestZZReal(t *testing.T) {
	p, _ := config.LoadPlant("../../../config/plant.yaml")
	for _, l := range p.Locations {
		for _, s := range l.Segments {
			if s.FullID == "office.light_devs" {
				s.Name = "Освещение разработчики"
			}
		}
	}
	ns := VoiceNodes(p, func(string) bool { return true }, func(string) string { return "" }, nil)
	for _, s := range []string{"освещение разработчики включи", "Освещение разработчики включи", "Искра освещение разработчики включи", "включи освещение разработчики"} {
		in := ParseVoice(s, ns, WakeForms("Искра"))
		t.Logf("%s -> %s seg=%s n=%d amb=%d unsure=%v", s, in.Action, in.Segment, len(in.Targets), len(in.Ambiguous), in.Unsure)
	}
}
