package core

import (
	"errors"
	"testing"

	"scada/internal/config"
	"scada/internal/drivers"
)

func TestSeasonGuard(t *testing.T) {
	s := &Season{p: SeasonParams{Block: []string{"cafe.climate.ac_right"}}, st: SeasonStatus{Active: true}}
	ac := &config.Node{FullID: "cafe.climate.ac_right", Kind: "climate"}
	other := &config.Node{FullID: "cafe.climate.ac_left", Kind: "climate"}

	for _, m := range []string{"cool", "heat_cool", "dry"} {
		c := drivers.Command{Action: "set_hvac_mode", Value: m}
		if err := s.guard(ac, &c); !errors.Is(err, ErrCoolBlocked) {
			t.Errorf("%s: want ErrCoolBlocked, got %v", m, err)
		}
	}
	for _, m := range []string{"heat", "fan_only"} {
		c := drivers.Command{Action: "set_hvac_mode", Value: m}
		if err := s.guard(ac, &c); err != nil {
			t.Errorf("%s must pass: %v", m, err)
		}
	}
	c := drivers.Command{Action: "on"}
	if err := s.guard(ac, &c); err != nil || c.Action != "set_hvac_mode" || c.Value != "heat" {
		t.Errorf("«on» must become heat, got %+v %v", c, err)
	}
	c = drivers.Command{Action: "set_hvac_mode", Value: "cool"}
	if err := s.guard(other, &c); err != nil {
		t.Errorf("unit without the checkbox must cool: %v", err)
	}
	s.st.Active = false
	if err := s.guard(ac, &c); err != nil {
		t.Errorf("out of season the unit must cool: %v", err)
	}
}
