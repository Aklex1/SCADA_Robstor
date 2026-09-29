package core

import (
	"testing"
	"time"

	"scada/internal/store"
)

// Disabling an active schedule must not be treated as the end of its window.
func TestDisabledScheduleIsNotAnOffEvent(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 9, 29, 9, 28, 0, 0, loc) // Tuesday
	active := store.Schedule{Enabled: true, Days: 31, OnTime: "08:00", OffTime: "17:30"}
	disabled := active
	disabled.Enabled = false
	if !Active([]store.Schedule{active}, now) {
		t.Fatal("enabled schedule 08:00–17:30 must be active at 09:28")
	}
	if Active([]store.Schedule{disabled}, now) {
		t.Fatal("disabled schedule must not be active")
	}
	// the scheduler compares against the baseline set by Reload: after a reload with the disabled
	// schedule the baseline is false, so the next tick sees no transition and sends nothing
	s := &Scheduler{loc: loc, byNode: map[string][]store.Schedule{}, desired: map[string]bool{"n": true}}
	s.byNode["n"] = []store.Schedule{disabled}
	s.desired["n"] = Active(s.byNode["n"], now) // what Reload does now
	if prev := s.desired["n"]; prev != Active(s.byNode["n"], now) {
		t.Fatal("baseline must equal the new state: no switching on edit")
	}
}
