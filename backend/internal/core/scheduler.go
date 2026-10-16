package core

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/drivers"
	"scada/internal/store"
)

// Scheduler switches nodes that are in AUTO mode according to weekly schedules.
// Several schedules of one node are OR-ed. Commands are sent on edges
// (window start / end) and when a node is switched to auto.
type Scheduler struct {
	hub *Hub
	log *slog.Logger
	loc *time.Location

	mu      sync.Mutex
	byNode  map[string][]store.Schedule
	desired map[string]bool
}

func NewScheduler(h *Hub, log *slog.Logger, loc *time.Location) *Scheduler {
	s := &Scheduler{hub: h, log: log, loc: loc, byNode: map[string][]store.Schedule{}, desired: map[string]bool{}}
	h.OnAutoEnabled = s.Enforce
	return s
}

func (s *Scheduler) Reload(ctx context.Context) error {
	all, err := s.hub.Store.Schedules(ctx, "")
	if err != nil {
		return err
	}
	by := map[string][]store.Schedule{}
	for _, x := range all {
		by[x.NodeID] = append(by[x.NodeID], x)
	}
	// Editing, disabling or deleting a schedule must not switch anything by itself: take the new
	// state as the baseline, so devices are switched only at window boundaries in time.
	// (Before: disabling an active schedule looked like "window ended" and turned the device off.)
	now := time.Now().In(s.loc)
	s.mu.Lock()
	s.byNode = by
	for id, list := range by {
		s.desired[id] = Active(list, now)
	}
	s.mu.Unlock()
	return nil
}

func (s *Scheduler) Run(ctx context.Context) {
	if err := s.Reload(ctx); err != nil {
		s.log.Error("schedules", "err", err)
	}
	// initial desired states: no commands at startup, only remember
	now := time.Now().In(s.loc)
	s.mu.Lock()
	for id, list := range s.byNode {
		s.desired[id] = Active(list, now)
	}
	s.mu.Unlock()

	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context) {
	now := time.Now().In(s.loc)
	type job struct {
		id string
		on bool
	}
	var jobs []job
	s.mu.Lock()
	for id, list := range s.byNode {
		want := Active(list, now)
		prev, known := s.desired[id]
		s.desired[id] = want
		if known && prev != want {
			jobs = append(jobs, job{id, want})
		}
	}
	for id := range s.desired {
		if _, ok := s.byNode[id]; !ok {
			delete(s.desired, id)
		}
	}
	s.mu.Unlock()
	for _, j := range jobs {
		s.apply(ctx, j.id, j.on, "расписание")
	}
}

// Enforce brings freshly auto-switched nodes to the state their schedule wants now.
func (s *Scheduler) Enforce(ids []string) {
	now := time.Now().In(s.loc)
	for _, id := range ids {
		s.mu.Lock()
		list := s.byNode[id]
		s.mu.Unlock()
		if len(list) == 0 {
			continue
		}
		s.apply(context.Background(), id, Active(list, now), "переход в автомат")
	}
}

func (s *Scheduler) apply(ctx context.Context, id string, on bool, why string) {
	n := s.hub.P().Nodes[id]
	if n == nil || !s.hub.IsAuto(id) {
		return
	}
	want := map[bool]string{true: "включить", false: "выключить"}[on]
	if !s.hub.ControlEnabled(n.Segment) { // say so: a silently skipped schedule looks like a broken one
		s.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "schedule", Source: "schedule", NodeID: id, Location: n.Location,
			Message: fmt.Sprintf("%s: расписание (%s) не выполнено — раздел в режиме «только наблюдение»", n.Name, want)})
		return
	}
	action := map[bool]string{true: "on", false: "off"}[on]
	switch n.Kind {
	case "cover":
		action = map[bool]string{true: "open", false: "close"}[on]
	case "action":
		action = map[bool]string{true: "up", false: "down"}[on]
	}
	if st, ok := s.hub.State(id); ok && ((on && st.Value == "on") || (!on && st.Value == "off")) {
		return // already there
	}
	err := s.hub.Command(ctx, Actor{User: "scheduler", Role: "operator", Source: "schedule"}, id, drivers.Command{Action: action})
	if err != nil {
		s.log.Warn("schedule command failed", "node", id, "why", why, "err", err)
		s.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "schedule", Source: "schedule", NodeID: id, Location: n.Location,
			Message: fmt.Sprintf("%s: расписание (%s) не выполнено — %v", n.Name, want, err)})
	}
}

// Active: is any enabled schedule window open at t? days bitmask Mon=1 … Sun=64.
func Active(list []store.Schedule, t time.Time) bool {
	for _, x := range list {
		if x.Enabled && inWindow(x, t) {
			return true
		}
	}
	return false
}

func dayBit(t time.Time) int { return 1 << ((int(t.Weekday()) + 6) % 7) }

func inWindow(x store.Schedule, t time.Time) bool {
	on, err1 := parseHM(x.OnTime)
	off, err2 := parseHM(x.OffTime)
	if err1 != nil || err2 != nil || on == off {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	today := x.Days&dayBit(t) != 0
	if on < off {
		return today && m >= on && m < off
	}
	// crosses midnight: evening part belongs to today, morning part to yesterday's schedule
	yesterday := x.Days&dayBit(t.AddDate(0, 0, -1)) != 0
	return (today && m >= on) || (yesterday && m < off)
}

func parseHM(s string) (int, error) {
	p := strings.Split(s, ":")
	if len(p) != 2 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	h, err := strconv.Atoi(p[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("bad hour %q", s)
	}
	m, err := strconv.Atoi(p[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("bad minute %q", s)
	}
	return h*60 + m, nil
}

func ValidHM(s string) bool { _, err := parseHM(s); return err == nil }
