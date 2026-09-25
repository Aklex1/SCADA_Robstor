package core

import (
	"context"
	"fmt"
	"time"

	"scada/internal/drivers"
	"scada/internal/store"
)

// Kitchen ventilation scenarios (moved here from the old kitchen panel fan_web.py):
//   vent_schedule — in the work window the VFD fans run at the set speed, outside it they stop;
//   boost         — "режим гриля": a signal (grill power) turns the fans to full speed for N minutes,
//                   opens/closes valves, then gives control back (valves "after" are opened again).
// A boost temporarily overrides fans of other scenarios; it acts only when its fans are in "Авто".

func init() {
	Types = append(Types,
		TypeDef{Type: "vent_schedule", Title: "Вентиляция по расписанию (скорость ПЧ)",
			Description: "Приток и вытяжка с частотными преобразователями. В окне работы (дни и время) вентиляторы работают с заданной скоростью, вне окна — остановлены. Во время «Режима гриля» уступает ему управление.",
			Inputs:      []RoleDef{},
			Outputs: []RoleDef{{Role: "inlet", Title: "Приток", Kinds: []string{"fan"}, Optional: true},
				{Role: "outlet", Title: "Вытяжка", Kinds: []string{"fan"}, Optional: true}},
			Params: []ParamDef{
				{Key: "inlet_speed", Title: "Скорость притока", Unit: "%", Kind: "number", Default: 100.0, Step: 5, Min: 10, Max: 100, Operator: true},
				{Key: "outlet_speed", Title: "Скорость вытяжки", Unit: "%", Kind: "number", Default: 100.0, Step: 5, Min: 10, Max: 100, Operator: true},
			}},
		TypeDef{Type: "boost", Title: "Режим гриля (форсаж вентиляции по сигналу)",
			Description: "Когда сигнал включается (например, питание гриля), вентиляторы на заданное время переходят на полную скорость, клапаны переключаются. Режим заканчивается, когда сигнал выключится или выйдет время: клапаны «после режима» открываются, вентиляцией снова управляет расписание. Работает, только если вентиляторы в режиме «Авто».",
			Inputs:      []RoleDef{{Role: "trigger", Title: "Сигнал (включение гриля)", Kinds: []string{"power", "relay", "light", "fan", "valve", "vent", "sensor"}}},
			Outputs: []RoleDef{{Role: "fans", Title: "Вентиляторы (форсаж)", Kinds: []string{"fan"}, Multi: true},
				{Role: "open", Title: "Открыть на время режима", Kinds: onoffKinds, Multi: true, Optional: true},
				{Role: "close", Title: "Закрыть на время режима", Kinds: onoffKinds, Multi: true, Optional: true},
				{Role: "after_open", Title: "Открыть после режима", Kinds: onoffKinds, Multi: true, Optional: true}},
			Params: []ParamDef{
				{Key: "speed", Title: "Скорость вентиляторов в режиме", Unit: "%", Kind: "number", Default: 100.0, Step: 5, Min: 10, Max: 100, Operator: true},
				{Key: "minutes", Title: "Длительность режима", Unit: "мин", Kind: "number", Default: 60.0, Step: 5, Min: 1, Max: 480, Operator: true},
			}},
	)
}

// boostState per boost scenario (engine memory; a restart during an active boost restarts it if the signal is on).
type boostState struct {
	prev  bool // last trigger state (edge detection)
	until time.Time
}

// overridden: a fan currently driven by an active boost (other scenarios leave it alone).
func (e *Engine) overridden(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for aid, b := range e.boosts {
		if b.until.IsZero() {
			continue
		}
		if a := e.getLocked(aid); a != nil {
			for _, x := range a.Outputs["fans"] {
				if x == id {
					return true
				}
			}
		}
	}
	return false
}

func (e *Engine) getLocked(id int64) *Automation {
	for _, a := range e.list {
		if a.ID == id {
			return a
		}
	}
	return nil
}

// ensureFan: fan on at speed % (speed first, so the VFD never starts at a stale frequency).
func (e *Engine) ensureFan(ctx context.Context, id string, speed float64, why string) {
	_, st, ok := e.canCommand(id)
	if !ok {
		return
	}
	if cur, has := st.Attrs["speed"]; !has || int(toF(cur)+0.5) != int(speed+0.5) {
		e.command(ctx, id, drivers.Command{Action: "set_speed", Value: speed}, why)
	}
	if st.Value != "on" {
		e.command(ctx, id, drivers.Command{Action: "on"}, why)
	}
}

func (e *Engine) runVentSchedule(ctx context.Context, a *Automation) AutoStatus {
	st := AutoStatus{}
	running, boosted := 0, 0
	for role, key := range map[string]string{"inlet": "inlet_speed", "outlet": "outlet_speed"} {
		for _, id := range a.Outputs[role] {
			if e.overridden(id) {
				boosted++
				continue
			}
			e.ensureFan(ctx, id, num(a.Params, key, 100), "расписание")
			if s, _ := e.hub.State(id); s.Value == "on" {
				running++
			}
		}
	}
	switch {
	case boosted > 0:
		st.Action = "управляет «Режим гриля»"
	case running > 0:
		st.Action = fmt.Sprintf("работает: приток %.0f %%, вытяжка %.0f %%", num(a.Params, "inlet_speed", 100), num(a.Params, "outlet_speed", 100))
	default:
		st.Action = "включение…"
	}
	return st
}

func (e *Engine) runBoost(ctx context.Context, a *Automation, now time.Time) AutoStatus {
	st := AutoStatus{}
	trig, _ := e.hub.State(a.Inputs["trigger"])
	on := trig.Available && (trig.Value == "on" || trig.Value == "open")
	e.mu.Lock()
	b := e.boosts[a.ID]
	if b == nil {
		b = &boostState{}
		e.boosts[a.ID] = b
	}
	prev, until := b.prev, b.until
	e.mu.Unlock()

	fansAuto := len(a.Outputs["fans"]) > 0
	for _, id := range a.Outputs["fans"] {
		if !e.hub.IsAuto(id) {
			fansAuto = false
		}
	}
	active := !until.IsZero()
	switch {
	case on && !prev && !active && fansAuto: // signal rising edge
		until = now.Add(time.Duration(num(a.Params, "minutes", 60) * float64(time.Minute)))
		active = true
		e.log.Info("boost start", "scenario", a.Name, "until", until.Format("15:04"))
	case active && !on:
		until, active = time.Time{}, false
		e.endBoost(ctx, a, "сигнал выключен")
	case active && now.After(until):
		until, active = time.Time{}, false
		e.endBoost(ctx, a, "время вышло")
	}
	e.mu.Lock()
	b.prev, b.until = on, until
	e.mu.Unlock()

	if active {
		why := "режим гриля"
		for _, id := range a.Outputs["fans"] {
			e.ensureFan(ctx, id, num(a.Params, "speed", 100), why)
		}
		for _, id := range a.Outputs["open"] {
			e.switchOnOff(ctx, id, true, 0, true, why)
		}
		for _, id := range a.Outputs["close"] {
			e.switchOnOff(ctx, id, false, 0, true, why)
		}
		st.Action = "режим гриля до " + until.In(e.loc).Format("15:04")
		return st
	}
	switch {
	case !fansAuto:
		st.Action = "ожидание (вентиляторы не в «Авто»)"
	case on:
		st.Action = "сигнал включён, режим завершён"
	default:
		st.Action = "ожидание сигнала"
	}
	return st
}

func (e *Engine) endBoost(ctx context.Context, a *Automation, why string) {
	e.log.Info("boost end", "scenario", a.Name, "why", why)
	for _, id := range a.Outputs["after_open"] {
		e.switchOnOff(ctx, id, true, 0, true, "после режима гриля")
	}
	e.hub.Journal(ctx, store.JournalEntry{Category: "command", Username: "автоматизация", Source: "auto", Location: a.Location,
		Message: "«" + a.Name + "» завершён: " + why})
}
