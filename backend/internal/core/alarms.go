package core

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"scada/internal/store"
)

// Notifier delivers alarm notifications outside the SCADA (Telegram, e-mail...).
type Notifier interface {
	Notify(ctx context.Context, a store.Alarm, cleared bool)
}

// Alarms evaluates alarm conditions every few seconds:
//   - driver:<name>   controller connection lost > 60 s              (major)
//   - offline:<node>  node unavailable > 5 min while controller is up (warning)
//   - rule:<node>     node rule from plant.yaml (value / above / below)
type Alarms struct {
	hub       *Hub
	log       *slog.Logger
	notifiers []Notifier

	mu      sync.Mutex
	active  map[string]store.Alarm // code -> open (uncleared) alarm
	pending map[string]time.Time   // code -> condition first seen
}

const (
	driverDelay  = 60 * time.Second
	offlineDelay = 5 * time.Minute
)

func NewAlarms(h *Hub, log *slog.Logger, n ...Notifier) *Alarms {
	return &Alarms{hub: h, log: log, notifiers: n, active: map[string]store.Alarm{}, pending: map[string]time.Time{}}
}

func (a *Alarms) Run(ctx context.Context) {
	open, err := a.hub.Store.OpenAlarms(ctx)
	if err != nil {
		a.log.Error("load alarms", "err", err)
	}
	for _, x := range open {
		if x.ClearedAt == nil {
			a.active[x.Code] = x
		}
	}
	// let drivers connect before judging them
	select {
	case <-ctx.Done():
		return
	case <-time.After(20 * time.Second):
	}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		a.evaluate(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type cond struct {
	code, severity, node, location, message string
	delay                                   time.Duration
}

func (a *Alarms) evaluate(ctx context.Context) {
	now := time.Now()
	online, _ := a.hub.DriverStatus()
	snap := a.hub.Snapshot()
	var conds []cond

	for name, on := range online {
		if !on {
			conds = append(conds, cond{code: "driver:" + name, severity: "major", delay: driverDelay,
				message: fmt.Sprintf("Нет связи с контроллером %s", a.hub.DriverTitle(name))})
		}
	}
	for id, n := range a.hub.P().Nodes {
		if n.Hidden {
			continue // hidden devices are not supervised
		}
		st := snap.States[id]
		if !online[n.Driver] {
			continue // covered by the driver alarm
		}
		if r := n.Alarm; r != nil && strings.EqualFold(r.When, "offline") && !st.Available && st.Value != "unknown" {
			// the device itself is the signal (e.g. a relay powered from the freezer breaker drops off the network)
			sev, msg := r.Severity, r.Message
			if sev == "" {
				sev = "critical"
			}
			if msg == "" {
				msg = "пропала связь"
			}
			conds = append(conds, cond{code: "rule:" + id, severity: sev, node: id, location: n.Location,
				delay: time.Duration(r.DelaySec) * time.Second, message: fmt.Sprintf("%s: %s", n.Name, msg)})
			continue
		}
		if !st.Available && st.Value != "unknown" {
			conds = append(conds, cond{code: "offline:" + id, severity: "warning", node: id, location: n.Location, delay: offlineDelay,
				message: fmt.Sprintf("%s: нет связи с устройством", n.Name)})
			continue
		}
		// VFDs behind the Modbus bridge: fault bit / code, and "did not start after 2 fault resets"
		if st.Available {
			if f, _ := st.Attrs["vfd_fault"].(bool); f {
				code := ""
				if c, ok := st.Attrs["fault_code"]; ok && fmt.Sprint(c) != "0" {
					code = fmt.Sprintf(" (код неисправности %v)", c)
				}
				conds = append(conds, cond{code: "vfd:" + id, severity: "major", node: id, location: n.Location, delay: 5 * time.Second,
					message: fmt.Sprintf("%s: авария частотного преобразователя%s", n.Name, code)})
			}
			if sf, _ := st.Attrs["start_failed"].(bool); sf {
				conds = append(conds, cond{code: "vfdstart:" + id, severity: "major", node: id, location: n.Location,
					message: fmt.Sprintf("%s: ПЧ не запустился после 2 сбросов аварии — нужна проверка на месте", n.Name)})
			}
		}
		if st.Available {
			if c, ok := batteryCond(id, n.Name, n.Kind, n.Ref, n.Location, st.Attrs["battery"], a.isActive("battery:"+id)); ok {
				conds = append(conds, c)
			}
		}
		r := n.Alarm
		if r == nil || !st.Available {
			continue
		}
		hit := false
		detail := ""
		if r.When != "" && strings.EqualFold(st.Value, r.When) {
			hit = true
		}
		if st.Num != nil && r.Above != nil && *st.Num > *r.Above {
			hit, detail = true, fmt.Sprintf(" (%.1f > %.1f)", *st.Num, *r.Above)
		}
		if st.Num != nil && r.Below != nil && *st.Num < *r.Below {
			hit, detail = true, fmt.Sprintf(" (%.1f < %.1f)", *st.Num, *r.Below)
		}
		if hit && n.Kind == "power" && strings.EqualFold(r.When, "off") {
			// the power monitor has just restarted (power cut / lost network): its «off» may be stale — not a
			// critical alarm but a request to check on site (still sent to Telegram)
			if rj, ok := st.Attrs["rejoined"].(float64); ok && rj > 0 {
				back := time.Unix(int64(rj), 0)
				if st.Changed.IsZero() || st.Changed.Before(back.Add(unconfirmedWindow)) {
					conds = append(conds, cond{code: "unconfirmed:" + id, severity: "warning", node: id, location: n.Location,
						delay:   time.Duration(r.DelaySec) * time.Second,
						message: fmt.Sprintf("%s: питание не подтверждено — датчик перезапускался (пропадало питание или связь), проверьте на месте", n.Name)})
					continue
				}
			}
		}
		if hit {
			msg := r.Message
			if msg == "" {
				msg = "Аварийное состояние"
			}
			sev := r.Severity
			if sev == "" {
				sev = "major"
			}
			conds = append(conds, cond{code: "rule:" + id, severity: sev, node: id, location: n.Location,
				delay: time.Duration(r.DelaySec) * time.Second, message: fmt.Sprintf("%s: %s%s", n.Name, msg, detail)})
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	present := map[string]bool{}
	for _, c := range conds {
		present[c.code] = true
		if _, ok := a.active[c.code]; ok {
			continue
		}
		first, ok := a.pending[c.code]
		if !ok {
			a.pending[c.code] = now
			first = now
		}
		if now.Sub(first) < c.delay {
			continue
		}
		delete(a.pending, c.code)
		al, err := a.hub.Store.RaiseAlarm(ctx, store.Alarm{Code: c.code, Severity: c.severity, NodeID: c.node, Location: c.location, Message: c.message})
		if err != nil {
			a.log.Error("raise alarm", "err", err)
			continue
		}
		a.active[c.code] = al
		a.log.Warn("ALARM", "code", c.code, "severity", c.severity, "msg", c.message)
		a.hub.Journal(ctx, store.JournalEntry{Level: levelFor(c.severity), Category: "alarm", Source: "system", NodeID: c.node,
			Location: c.location, Message: "АВАРИЯ: " + c.message})
		a.hub.Publish(Event{Type: "alarm", Data: al})
		a.notify(al, false)
	}
	for code := range a.pending {
		if !present[code] {
			delete(a.pending, code)
		}
	}
	for code, al := range a.active {
		if present[code] {
			continue
		}
		cleared, err := a.hub.Store.ClearAlarm(ctx, al.ID)
		if err != nil {
			a.log.Error("clear alarm", "err", err)
			continue
		}
		delete(a.active, code)
		a.hub.Journal(ctx, store.JournalEntry{Category: "alarm", Source: "system", NodeID: al.NodeID, Location: al.Location,
			Message: "Норма: " + al.Message})
		a.hub.Publish(Event{Type: "alarm", Data: cleared})
		a.notify(cleared, true)
	}
}

func (a *Alarms) Ack(ctx context.Context, actor Actor, id int64) (store.Alarm, error) {
	al, err := a.hub.Store.AckAlarm(ctx, id, actor.User)
	if err != nil {
		return al, err
	}
	a.hub.Journal(ctx, store.JournalEntry{Category: "alarm", Username: actor.User, Source: actor.Source, NodeID: al.NodeID,
		Location: al.Location, Message: "Квитировано: " + al.Message})
	a.hub.Publish(Event{Type: "alarm", Data: al})
	return al, nil
}

func (a *Alarms) notify(al store.Alarm, cleared bool) {
	for _, n := range a.notifiers {
		go n.Notify(context.Background(), al, cleared)
	}
}

// Battery of Zigbee temperature sensors and thermostatic heads (attribute "battery", %): an alarm below
// BatteryLow, cleared once the battery is above BatteryOK (replaced / charged), so a level wobbling around
// the threshold does not flap. Sent to Telegram whatever the notification level of the bot.
// a power monitor reporting «off» within this time after its restart: unconfirmed, not critical
const unconfirmedWindow = 15 * time.Minute

const (
	BatteryLow = 15.0
	BatteryOK  = 20.0
)

func batteryCond(id, name, kind, ref, loc string, v any, active bool) (cond, bool) {
	var b float64
	switch x := v.(type) {
	case float64:
		b = x
	case int:
		b = float64(x)
	case *float64:
		if x == nil {
			return cond{}, false
		}
		b = *x
	default:
		return cond{}, false
	}
	if b >= BatteryOK || (!active && b >= BatteryLow) {
		return cond{}, false
	}
	msg := fmt.Sprintf("%s: батарейка датчика %.0f %% — замените батарейку", name, b)
	if kind == "valve" || strings.Contains(ref, "trv:") {
		msg = fmt.Sprintf("%s: заряд термоголовки %.0f %% — зарядите аккумуляторы", name, b)
	}
	return cond{code: "battery:" + id, severity: "warning", node: id, location: loc, delay: 10 * time.Minute, message: msg}, true
}

func (a *Alarms) isActive(code string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.active[code]
	return ok
}

func levelFor(sev string) string {
	if sev == "critical" || sev == "major" {
		return "error"
	}
	return "warning"
}
