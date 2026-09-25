package core

import (
	"testing"
	"time"
)

// Abakan (UTC+7), 2026-09-25: solar noon ≈ 12:46 (lon 91.43° → +54 min, equation of time −8 min),
// day length ≈ 12 h near the equinox → sunrise ≈ 06:45, sunset ≈ 18:46.
func TestSunTimesAbakan(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Krasnoyarsk")
	rise, set, ok := SunTimes(time.Date(2026, 9, 25, 10, 0, 0, 0, loc), 53.7156, 91.4292)
	if !ok {
		t.Fatal("no sun times")
	}
	want := func(name string, got time.Time, h, m int) {
		exp := time.Date(2026, 9, 25, h, m, 0, 0, loc)
		if d := got.Sub(exp); d > 6*time.Minute || d < -6*time.Minute {
			t.Errorf("%s = %s, want ≈ %s", name, got.Format("15:04"), exp.Format("15:04"))
		}
	}
	want("sunrise", rise, 6, 45)
	want("sunset", set, 18, 46)
	// winter solstice: short day (~7 h 30 m)
	r2, s2, _ := SunTimes(time.Date(2026, 12, 21, 10, 0, 0, 0, loc), 53.7156, 91.4292)
	if l := s2.Sub(r2); l < 7*time.Hour || l > 8*time.Hour {
		t.Errorf("winter day length = %s", l)
	}
}
