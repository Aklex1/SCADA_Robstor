package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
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
				{Key: "any_mode", Title: "Форсировать вентиляцию при включении гриля в любом режиме", Kind: "bool", Default: false, Operator: true,
					Hint: "Вкл — срабатывает и в «Ручном»: после режима вентиляторы вернутся к прежней скорости. Выкл — только в «Авто»."},
			}},
		TypeDef{Type: "vent_temp", Title: "Вентиляция по графику и уличной температуре",
			Description: "В рабочем окне (дни и время) включает вентиляцию, когда на улице холоднее уставки (T ≤ порога), и выключает при потеплении до порога + гистерезис. При запуске выставляет минимальную скорость; во время работы администратор может вручную поднять скорость (30–40–50 Гц) — автоматика не перебьёт выбор до следующего запуска. Вне рабочего окна (ночью) вентиляция всегда выключена.",
			Inputs:      []RoleDef{{Role: "temp", Title: "Датчик температуры (улица)", Kinds: tempKinds}},
			Outputs: []RoleDef{
				{Role: "vent", Title: "Вентиляция (Пуск / Стоп)", Kinds: []string{"vent", "fan", "relay"}, Multi: true},
				{Role: "min_speed", Title: "Минимальная скорость (при холодной улице)", Kinds: []string{"preset"}, Optional: true},
			},
			Params: []ParamDef{
				{Key: "setpoint", Title: "Порог запуска (T улицы ≤)", Unit: "°C", Kind: "number", Default: -10.0, Step: 0.5, Min: -40, Max: 40, Operator: true,
					Hint: "Если T улицы ≤ порога — включается на минимальной скорости"},
				{Key: "hyst", Title: "Гистерезис выключения (+)", Unit: "°C", Kind: "number", Default: 1.0, Step: 0.5, Min: 0, Max: 10,
					Hint: "Выключается при потеплении до порога + гистерезис"},
				{Key: "min_time", Title: "Мин. время между переключениями", Unit: "мин", Kind: "number", Default: 5.0, Step: 1, Min: 0, Max: 60},
				{Key: "sensor_timeout", Title: "Таймаут датчика", Unit: "мин", Kind: "number", Default: 60.0, Step: 5,
					Hint: "Если нет данных датчика дольше таймаута — состояние не меняется"},
			}},
	)
}

// boostState per boost scenario (engine memory; a restart during an active boost restarts it if the signal is on).
type boostState struct {
	prev     bool // last trigger state (edge detection)
	until    time.Time
	start    time.Time
	yielded  bool // a person switched the fans by hand during the boost: it gave way until the next trigger
	saved map[string]fanSnap // fans that were in "Ручной" at the start: restored after the boost
}

type fanSnap struct {
	on    bool
	speed float64 // -1 = unknown
}

func boolParam(p map[string]any, k string) bool {
	switch v := p[k].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1" || v == "on"
	case float64:
		return v != 0
	}
	return false
}

// canCommandAny: like canCommand, but in forced mode also for nodes in "Ручной" (control must still be allowed).
func (e *Engine) canCommandAny(id string, force bool) (NodeState, bool) {
	if !force {
		_, st, ok := e.canCommand(id)
		return st, ok
	}
	n := e.hub.P().Nodes[id]
	if n == nil || !e.hub.ControlEnabled(n.Segment) {
		return NodeState{}, false
	}
	st, _ := e.hub.State(id)
	return st, st.Available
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
	e.ensureFanAny(ctx, id, speed, why, false)
}

func (e *Engine) ensureFanAny(ctx context.Context, id string, speed float64, why string, force bool) {
	st, ok := e.canCommandAny(id, force)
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
	prev, until, start := b.prev, b.until, b.start
	if !on {
		b.yielded = false
	}
	yielded := b.yielded
	e.mu.Unlock()

	anyMode := boolParam(a.Params, "any_mode") // also in "Ручной"
	fansAuto := len(a.Outputs["fans"]) > 0
	for _, id := range a.Outputs["fans"] {
		if !e.hub.IsAuto(id) {
			fansAuto = false
		}
	}
	active := !until.IsZero()
	switch {
	case on && !prev && !active && (fansAuto || anyMode): // signal rising edge
		until = now.Add(time.Duration(num(a.Params, "minutes", 60) * float64(time.Minute)))
		active, start = true, now
		saved := map[string]fanSnap{}
		for _, id := range a.Outputs["fans"] { // remember manual fans to give them back as they were
			if !e.hub.IsAuto(id) {
				st, _ := e.hub.State(id)
				sn := fanSnap{on: st.Value == "on", speed: -1}
				if v, ok := st.Attrs["speed"]; ok {
					sn.speed = toF(v)
				}
				saved[id] = sn
			}
		}
		e.mu.Lock()
		b.saved = saved
		e.mu.Unlock()
		e.log.Info("boost start", "scenario", a.Name, "until", until.Format("15:04"), "any_mode", anyMode)
	case active && !on:
		until, active = time.Time{}, false
		e.endBoost(ctx, a, "сигнал выключен")
	case active && now.After(until):
		until, active = time.Time{}, false
		e.endBoost(ctx, a, "время вышло")
	case active && manualSince(e.hub, a.Outputs["fans"], start):
		// a person switched the supply/exhaust by hand: the boost gives way (fans stay as set) until the grill
		// is switched off and on again
		until, active, yielded = time.Time{}, false, true
		e.mu.Lock()
		b.saved = nil
		e.mu.Unlock()
		e.log.Info("boost yielded to manual control", "scenario", a.Name)
		e.hub.Journal(ctx, store.JournalEntry{Level: "info", Category: "command", Username: "автоматизация", Source: "auto", Location: a.Location,
			Message: a.Name + ": вентиляция переключена вручную — форсирование отменено до следующего включения гриля"})
	}
	e.mu.Lock()
	b.prev, b.until, b.start, b.yielded = on, until, start, yielded
	e.mu.Unlock()

	if active {
		why := "режим гриля"
		for _, id := range a.Outputs["fans"] {
			e.ensureFanAny(ctx, id, num(a.Params, "speed", 100), why, anyMode)
		}
		for _, id := range a.Outputs["open"] {
			e.valveAny(ctx, id, true, why, anyMode)
		}
		for _, id := range a.Outputs["close"] {
			e.valveAny(ctx, id, false, why, anyMode)
		}
		st.Action = "режим гриля до " + until.In(e.loc).Format("15:04")
		return st
	}
	switch {
	case yielded:
		st.Action = "отменён вручную до следующего включения гриля"
	case !fansAuto && !anyMode:
		st.Action = "ожидание (вентиляторы не в «Авто»)"
	case on:
		st.Action = "сигнал включён, режим завершён"
	default:
		st.Action = "ожидание сигнала"
	}
	return st
}

// valveAny: open/close a valve; in forced mode also when it is in "Ручной".
func (e *Engine) valveAny(ctx context.Context, id string, on bool, why string, force bool) {
	if !force {
		e.switchOnOff(ctx, id, on, 0, true, why)
		return
	}
	st, ok := e.canCommandAny(id, true)
	if !ok || (on && st.Value == "on") || (!on && st.Value == "off") {
		return
	}
	e.command(ctx, id, drivers.Command{Action: map[bool]string{true: "on", false: "off"}[on]}, why)
}

func (e *Engine) endBoost(ctx context.Context, a *Automation, why string) {
	e.log.Info("boost end", "scenario", a.Name, "why", why)
	anyMode := boolParam(a.Params, "any_mode")
	e.mu.Lock()
	var saved map[string]fanSnap
	if b := e.boosts[a.ID]; b != nil {
		saved, b.saved = b.saved, nil
	}
	e.mu.Unlock()
	for id, sn := range saved { // fans that were in "Ручной": back to their speed and on/off state
		if e.hub.IsAuto(id) {
			continue // switched to "Авто" meanwhile: the schedule takes over
		}
		st, ok := e.canCommandAny(id, true)
		if !ok {
			continue
		}
		if sn.speed >= 0 {
			if cur, has := st.Attrs["speed"]; !has || int(toF(cur)+0.5) != int(sn.speed+0.5) {
				e.command(ctx, id, drivers.Command{Action: "set_speed", Value: sn.speed}, "после режима гриля")
			}
		}
		if (st.Value == "on") != sn.on {
			e.command(ctx, id, drivers.Command{Action: map[bool]string{true: "on", false: "off"}[sn.on]}, "после режима гриля")
		}
	}
	for _, id := range a.Outputs["after_open"] {
		e.valveAny(ctx, id, true, "после режима гриля", anyMode)
	}
	e.hub.Journal(ctx, store.JournalEntry{Category: "command", Username: "автоматизация", Source: "auto", Location: a.Location,
		Message: "«" + a.Name + "» завершён: " + why})
}

// manualSince: a person commanded one of the nodes after t.
func manualSince(h *Hub, ids []string, t time.Time) bool {
	for _, id := range ids {
		if m := h.ManualAt(id); !t.IsZero() && m.After(t) {
			return true
		}
	}
	return false
}

// runVentTemp: scheduled ventilation triggered when outdoor temperature drops to/below setpoint.
// Inside the working window:
//   - when T <= setpoint: selects min_speed (e.g. 15 Hz) BEFORE turning stopped ventilation units ON;
//     once running, speed is never overwritten so an administrator can raise it (30/40/50 Hz) freely;
//   - when T >= setpoint + hyst: turns ventilation OFF (respecting min_time).
// Outside the working window (night): Engine.tick calls allOff(), stopping ventilation immediately.
func (e *Engine) runVentTemp(ctx context.Context, a *Automation) AutoStatus {
	pr := a.Params
	sp := num(pr, "setpoint", -10)
	hyst := num(pr, "hyst", 1)
	minMin := num(pr, "min_time", 5)
	st := AutoStatus{SP: &sp}
	if s, _ := e.hub.State(a.Inputs["temp"]); s.Num != nil {
		v := *s.Num
		st.Value = &v
	}

	vents := a.Outputs["vent"]
	minSpeed := first(a.Outputs["min_speed"])

	t, fresh := e.input(a, "temp", num(pr, "sensor_timeout", 60))
	if !fresh {
		st.Warning = "нет данных датчика — состояние не меняется"
		running := 0
		for _, id := range vents {
			if s, _ := e.hub.State(id); s.Value == "on" {
				running++
			}
		}
		if running > 0 {
			if curSpeed := e.activePresetLabel(vents); curSpeed != "" {
				st.Action = fmt.Sprintf("работает · %s", curSpeed)
			} else {
				st.Action = "работает"
			}
		} else {
			st.Action = "ожидание"
		}
		return st
	}

	want := ""
	switch {
	case t <= sp:
		want = "on"
	case t >= sp+hyst:
		want = "off"
	}

	needStart := false
	if want == "on" {
		for _, id := range vents {
			if _, s, ok := e.canCommand(id); ok && s.Value != "on" && e.pauseLeft(id, s, minMin) <= 0 {
				needStart = true
			}
		}
		if needStart {
			why := fmt.Sprintf("T=%.1f° ≤ %.1f° (мин. скорость)", t, sp)
			// Set startup min speed first (allowed even when preset buttons stay in Manual for admin overrides).
			if minSpeed != "" {
				if ps, ok := e.canCommandAny(minSpeed, true); ok && ps.Value != "on" {
					e.command(ctx, minSpeed, drivers.Command{Action: "on"}, why)
				}
			}
		}
		why := fmt.Sprintf("T=%.1f° ≤ %.1f°", t, sp)
		for _, id := range vents {
			e.switchOnOff(ctx, id, true, minMin, false, why)
			if n := e.hub.P().Nodes[id]; n != nil && e.hub.IsAuto(id) && e.hub.ControlEnabled(n.Segment) {
				if s, _ := e.hub.State(id); s.Available && s.Value != "on" {
					if left := e.pauseLeft(id, s, minMin); left > 0 {
						st.Warning = fmt.Sprintf("переключение через %.0f мин (мин. время)", left+0.5)
					}
				}
			}
		}
	} else if want == "off" {
		why := fmt.Sprintf("T=%.1f° ≥ %.1f°", t, sp+hyst)
		for _, id := range vents {
			e.switchOnOff(ctx, id, false, minMin, false, why)
			if n := e.hub.P().Nodes[id]; n != nil && e.hub.IsAuto(id) && e.hub.ControlEnabled(n.Segment) {
				if s, _ := e.hub.State(id); s.Available && s.Value != "off" {
					if left := e.pauseLeft(id, s, minMin); left > 0 {
						st.Warning = fmt.Sprintf("переключение через %.0f мин (мин. время)", left+0.5)
					}
				}
			}
		}
	}

	running := 0
	for _, id := range vents {
		if s, _ := e.hub.State(id); s.Value == "on" {
			running++
		}
	}

	curSpeed := e.activePresetLabel(vents)
	switch {
	case running > 0 && curSpeed != "":
		if minSpeed != "" {
			if ms, _ := e.hub.State(minSpeed); ms.Available && ms.Value != "on" {
				st.Action = fmt.Sprintf("работает · %s (поднята вручную)", curSpeed)
				return st
			}
		}
		st.Action = fmt.Sprintf("работает · %s", curSpeed)
	case running > 0:
		st.Action = "работает"
	case needStart:
		st.Action = "запуск…"
	default:
		st.Action = fmt.Sprintf("ожидание (запуск при T ≤ %.1f°)", sp)
	}
	return st
}

// activePresetLabel returns the formatted label of the active speed preset in the same segment (e.g. "15 Гц").
func (e *Engine) activePresetLabel(vents []string) string {
	p := e.hub.P()
	for _, id := range vents {
		n := p.Nodes[id]
		if n == nil {
			continue
		}
		seg := p.Segments[n.Segment]
		if seg == nil {
			continue
		}
		for _, x := range seg.Nodes {
			if x.Kind != "preset" {
				continue
			}
			if s, ok := e.hub.State(x.FullID); ok && s.Value == "on" {
				opt := x.Option
				if f, err := strconv.ParseFloat(opt, 64); err == nil {
					opt = strconv.FormatFloat(f, 'f', -1, 64)
				}
				if x.Unit != "" {
					return opt + " " + x.Unit
				}
				return opt
			}
		}
	}
	return ""
}

// seedCafeVent creates the 1st-floor (cafe) ventilation scenario once on first run after upgrade,
// unless an admin has already created a scenario targeting cafe.vent.vent_main.
func (e *Engine) seedCafeVent(ctx context.Context) {
	const key = "seed:2026-12-03:cafe-vent-temp"
	var done bool
	if found, _ := e.hub.Store.GetSetting(ctx, key, &done); found {
		return
	}
	p := e.hub.P()
	if p.Nodes["cafe.vent.vent_main"] == nil {
		return
	}
	if rows, err := e.hub.Store.Automations(ctx); err == nil {
		for _, r := range rows {
			var existing Automation
			if json.Unmarshal(r.Spec, &existing) == nil && containsOut(&existing, "cafe.vent.vent_main") {
				_ = e.hub.Store.SetSetting(ctx, key, true, "system")
				return
			}
		}
	}
	outs := map[string][]string{"vent": {"cafe.vent.vent_main"}}
	if p.Nodes["cafe.vent.speed_1"] != nil {
		outs["min_speed"] = []string{"cafe.vent.speed_1"}
	}
	a := Automation{
		Type:     "vent_temp",
		Name:     "Вентиляция 1 этаж",
		Location: "cafe",
		Enabled:  true,
		Inputs:   map[string]string{"temp": StreetID},
		Outputs:  outs,
		Params:   map[string]any{"setpoint": -10.0, "hyst": 1.0, "min_time": 5.0, "sensor_timeout": 60.0},
		Window:   &Window{Days: 127, From: "08:00", To: "22:00"},
	}
	if _, err := e.hub.Store.InsertAutomation(ctx, a, "system"); err != nil {
		e.log.Error("seed cafe vent", "err", err)
		return
	}
	_ = e.hub.Store.SetSetting(ctx, key, true, "system")
	e.log.Info("seeded: cafe ventilation scenario")
}
