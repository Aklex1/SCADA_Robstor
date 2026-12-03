package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
	"scada/internal/store"
)

// Automation engine: user-configurable scenarios.
//
//   A scenario = type + inputs (sensor nodes or the street temperature)
//                     + outputs (any devices) + params + optional working window.
//
// Scenarios only command outputs that are in AUTO mode and in segments where
// control is unlocked. One device can belong to one enabled scenario only.

type Window struct {
	Days int    `json:"days"` // Mon=1 … Sun=64; 0 = no window (always)
	From string `json:"from"` // HH:MM
	To   string `json:"to"`   // HH:MM (may be < From: crosses midnight)
}

type Automation struct {
	ID       int64               `json:"id"`
	Type     string              `json:"type"`
	Name     string              `json:"name"`
	Location string              `json:"location"`
	Enabled  bool                `json:"enabled"`
	Inputs   map[string]string   `json:"inputs"`
	Outputs  map[string][]string `json:"outputs"`
	Params   map[string]any      `json:"params"`
	Window   *Window             `json:"window,omitempty"`
}

type AutoStatus struct {
	Value   *float64 `json:"value"`
	SP      *float64 `json:"sp,omitempty"`
	Action  string   `json:"action"`
	Warning string   `json:"warning,omitempty"`
}

// ---------------------------------------------------------------- type catalogue (drives the UI forms)

type RoleDef struct {
	Role     string   `json:"role"`
	Title    string   `json:"title"`
	Kinds    []string `json:"kinds"` // allowed node kinds; "street" = outdoor temperature
	Multi    bool     `json:"multi"`
	Optional bool     `json:"optional"`
}

type Opt struct {
	Value string `json:"value"`
	Title string `json:"title"`
}

type ParamDef struct {
	Key      string  `json:"key"`
	Title    string  `json:"title"`
	Unit     string  `json:"unit,omitempty"`
	Kind     string  `json:"kind"` // number | select | levels
	Default  any     `json:"default"`
	Min      float64 `json:"min,omitempty"`
	Max      float64 `json:"max,omitempty"`
	Step     float64 `json:"step,omitempty"`
	Options  []Opt   `json:"options,omitempty"`
	Operator bool    `json:"operator,omitempty"` // editable by operators on the location card
	Hint     string  `json:"hint,omitempty"`
}

type TypeDef struct {
	Type        string     `json:"type"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Inputs      []RoleDef  `json:"inputs"` // never nil in JSON (see init: the UI maps over it)
	Outputs     []RoleDef  `json:"outputs"`
	Params      []ParamDef `json:"params"`
}

var tempKinds = []string{"sensor", "street", "climate"}
var onoffKinds = []string{"light", "relay", "fan", "valve", "vent"}

var Types = []TypeDef{
	{Type: "heating_zone", Title: "Отопление зоны (радиаторы + вентилятор)",
		Description: "Ниже «старта» — открыть клапаны и включить вентилятор. Выше «отсечки» вентилятор выключается раньше уставки (меньше шума), снова включается только ниже «повторного пуска». Выше «закрытия» — клапаны закрываются. Нет данных датчика дольше таймаута — всё выключается.",
		Inputs:      []RoleDef{{Role: "temp", Title: "Датчик температуры помещения", Kinds: tempKinds}},
		Outputs: []RoleDef{{Role: "valves", Title: "Клапаны радиаторов", Kinds: onoffKinds, Multi: true, Optional: true},
			{Role: "fan", Title: "Тепловентилятор(ы)", Kinds: onoffKinds, Multi: true, Optional: true}},
		Params: []ParamDef{
			{Key: "setpoint", Title: "Уставка", Unit: "°C", Kind: "number", Default: 21.0, Min: 10, Max: 30, Step: 0.5, Operator: true},
			{Key: "heat_on", Title: "Старт нагрева (клапаны + вентилятор)", Unit: "°C от уставки", Kind: "number", Default: -0.5, Step: 0.1},
			{Key: "fan_off", Title: "Отсечка вентилятора", Unit: "°C от уставки", Kind: "number", Default: -0.3, Step: 0.1},
			{Key: "fan_reon", Title: "Повторный пуск вентилятора", Unit: "°C от уставки", Kind: "number", Default: -0.8, Step: 0.1},
			{Key: "valves_off", Title: "Закрытие клапанов", Unit: "°C от уставки", Kind: "number", Default: 0.3, Step: 0.1},
			{Key: "fan_min", Title: "Мин. работа/пауза вентилятора", Unit: "мин", Kind: "number", Default: 5.0, Step: 1},
			{Key: "valve_min", Title: "Мин. интервал клапанов", Unit: "мин", Kind: "number", Default: 3.0, Step: 1},
			{Key: "sensor_timeout", Title: "Таймаут датчика", Unit: "мин", Kind: "number", Default: 60.0, Step: 5},
		}},
	{Type: "ac", Title: "Кондиционер по датчику",
		Description: "Охлаждение включается при T ≥ уставка + гистерезис и выключается при T ≤ уставка; нагрев — при T ≤ уставка − полоса, выключается при T ≥ уставка. Уставка передаётся и в сам кондиционер. Устройства «автоматика HA» на время работы сценария выключаются, чтобы не было двойного управления.",
		Inputs:      []RoleDef{{Role: "temp", Title: "Датчик температуры помещения", Kinds: tempKinds}},
		Outputs: []RoleDef{{Role: "climate", Title: "Кондиционер", Kinds: []string{"climate"}},
			{Role: "ha_auto", Title: "Автоматика HA для отключения", Kinds: []string{"relay"}, Multi: true, Optional: true}},
		Params: []ParamDef{
			{Key: "setpoint", Title: "Уставка", Unit: "°C", Kind: "number", Default: 23.0, Min: 16, Max: 30, Step: 0.5, Operator: true},
			{Key: "mode", Title: "Режим", Kind: "select", Default: "auto", Operator: true,
				Options: []Opt{{"auto", "авто (охл./нагрев)"}, {"cool", "только охлаждение"}, {"heat", "только нагрев"}, {"off", "выключен"}}},
			{Key: "hyst", Title: "Охлаждение от уставки +", Unit: "°C", Kind: "number", Default: 1.0, Step: 0.1},
			{Key: "heat_band", Title: "Нагрев от уставки −", Unit: "°C", Kind: "number", Default: 3.0, Step: 0.1},
			{Key: "min_run", Title: "Мин. время работы", Unit: "мин", Kind: "number", Default: 5.0, Step: 1},
			{Key: "sensor_timeout", Title: "Таймаут датчика", Unit: "мин", Kind: "number", Default: 30.0, Step: 5},
		}},
	{Type: "steps", Title: "Ступени по температуре (завеса и т.п.)",
		Description: "Чем холоднее — тем выше ступень: при T ≤ порога включается соответствующая ступень. При потеплении ступень снижается только когда T поднимется выше порога на гистерезис. Выход — устройство со ступенями (выбор) или обычное вкл/выкл (любая ступень = ВКЛ).",
		Inputs:      []RoleDef{{Role: "temp", Title: "Датчик температуры (например, T улицы)", Kinds: tempKinds}},
		Outputs:     []RoleDef{{Role: "target", Title: "Устройство", Kinds: append([]string{"select"}, onoffKinds...)}},
		Params: []ParamDef{
			{Key: "levels", Title: "Ступени", Kind: "levels", Default: []any{
				map[string]any{"option": "Мин", "at": -4.0}, map[string]any{"option": "Сред", "at": -12.0}, map[string]any{"option": "Макс", "at": -20.0}},
				Hint: "ступень включается при T ≤ значения; пороги по убыванию"},
			{Key: "off_option", Title: "Значение «выключено»", Kind: "text", Default: "Выкл"},
			{Key: "hyst", Title: "Гистерезис", Unit: "°C", Kind: "number", Default: 1.0, Step: 0.5},
			{Key: "step_min", Title: "Мин. время между переключениями", Unit: "мин", Kind: "number", Default: 5.0, Step: 1},
			{Key: "sensor_timeout", Title: "Таймаут датчика", Unit: "мин", Kind: "number", Default: 30.0, Step: 5},
		}},
	{Type: "lighting", Title: "Освещение (группа ламп)",
		Description: "Включает группу ламп, когда выполнены условия: окно работы (дни и время), тёмное время суток (закат → восход со смещением), освещённость ниже порога, есть движение. Переключает только при смене условий — ручное включение настенным выключателем не «перебивается». «Погасить в» — в это время каждый день выключает всё, что осталось включённым (забытый свет).",
		Inputs: []RoleDef{{Role: "lux", Title: "Датчик освещённости", Kinds: []string{"sensor"}, Optional: true},
			{Role: "motion", Title: "Датчик движения / присутствия", Kinds: []string{"sensor"}, Optional: true}},
		Outputs: []RoleDef{{Role: "lights", Title: "Лампы / линии", Kinds: []string{"light", "relay"}, Multi: true}},
		Params: []ParamDef{
			{Key: "when", Title: "Когда включать", Kind: "select", Default: "window",
				Options: []Opt{{"window", "в окне работы (или всегда, если окна нет)"}, {"dark", "в тёмное время (закат → восход)"},
					{"window_dark", "в окне работы и только когда темно"}}},
			{Key: "sunset_offset", Title: "Смещение от заката", Unit: "мин (+ позже)", Kind: "number", Default: 0.0, Step: 5},
			{Key: "sunrise_offset", Title: "Смещение от восхода", Unit: "мин (+ позже)", Kind: "number", Default: 0.0, Step: 5},
			{Key: "lux_on", Title: "Включать при освещённости ниже", Unit: "лк", Kind: "number", Default: 50.0, Step: 5, Hint: "если выбран датчик освещённости"},
			{Key: "lux_off", Title: "Выключать при освещённости выше", Unit: "лк", Kind: "number", Default: 120.0, Step: 5},
			{Key: "motion_timeout", Title: "Выключить после последнего движения через", Unit: "мин", Kind: "number", Default: 10.0, Step: 1, Hint: "если выбран датчик движения"},
			{Key: "off_at", Title: "Погасить в (конец дня)", Kind: "text", Default: "", Hint: "ЧЧ:ММ, пусто — не использовать"},
		}},
	{Type: "threshold", Title: "Порог (вкл/выкл по значению датчика)",
		Description: "Универсальный сценарий: включить устройства, когда значение датчика выше (или ниже) порога, и выключить, когда вернётся за порог выключения. Например: вытяжка при влажности > 70 %, обогреватель при T < 15 °C.",
		Inputs:      []RoleDef{{Role: "value", Title: "Датчик", Kinds: tempKinds}},
		Outputs: []RoleDef{{Role: "targets", Title: "Устройства", Kinds: onoffKinds, Multi: true},
			{Role: "speed", Title: "Скорость при включении", Kinds: []string{"preset"}, Optional: true}},
		Params: []ParamDef{
			{Key: "direction", Title: "Включать, когда значение", Kind: "select", Default: "below",
				Options: []Opt{{"below", "ниже порога"}, {"above", "выше порога"}}},
			{Key: "on_at", Title: "Порог включения", Kind: "number", Default: 18.0, Step: 0.5, Operator: true},
			{Key: "off_at", Title: "Порог выключения", Kind: "number", Default: 19.0, Step: 0.5},
			{Key: "min_time", Title: "Мин. время между переключениями", Unit: "мин", Kind: "number", Default: 3.0, Step: 1},
			{Key: "sensor_timeout", Title: "Таймаут датчика", Unit: "мин", Kind: "number", Default: 30.0, Step: 5},
		}},
}

func typeDef(t string) *TypeDef {
	for i := range Types {
		if Types[i].Type == t {
			return &Types[i]
		}
	}
	return nil
}

// ---------------------------------------------------------------- engine

type Engine struct {
	hub *Hub
	log *slog.Logger
	loc *time.Location

	mu       sync.Mutex
	list     []*Automation
	status   map[int64]AutoStatus
	switched map[string]time.Time // node -> last switching BY THE ENGINE
	kick     chan struct{}

	// lighting: edge detection, motion memory, end-of-day
	started    time.Time
	lastTick   time.Time
	lightWant  map[int64]bool
	lastMotion map[int64]time.Time
	notified   map[int64]time.Time // tg_notify: last reminder per scenario
	logMarks   map[int64]logMark   // decision log: last signature and time per scenario
	logPruned  time.Time
	boosts     map[int64]*boostState // "режим гриля"
	Lat, Lon   float64
}

func NewEngine(h *Hub, log *slog.Logger, loc *time.Location) *Engine {
	return &Engine{hub: h, log: log.With("module", "automation"), loc: loc,
		status: map[int64]AutoStatus{}, switched: map[string]time.Time{}, kick: make(chan struct{}, 1),
		started: time.Now(), lightWant: map[int64]bool{}, lastMotion: map[int64]time.Time{}, boosts: map[int64]*boostState{},
		notified: map[int64]time.Time{},
		Lat:      53.7156, Lon: 91.4292} // Abakan; override via SITE_LAT / SITE_LON
}

// wire: hooks of the hub that need the scenarios
func (e *Engine) Wire() { e.hub.ACSetpoint = e.ACSetpoint }

var ErrAutomation = errors.New("сценарий")

// ACSetpoint: setpoint of the «Кондиционер по датчику» scenario that drives the unit.
func (e *Engine) ACSetpoint(nodeID string) (float64, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, a := range e.list {
		if a.Type == "ac" && slices.Contains(a.Outputs["climate"], nodeID) {
			return num(a.Params, "setpoint", 23), true
		}
	}
	return 0, false
}

func (e *Engine) load(ctx context.Context) error {
	rows, err := e.hub.Store.Automations(ctx)
	if err != nil {
		return err
	}
	var list []*Automation
	for _, r := range rows {
		var a Automation
		if json.Unmarshal(r.Spec, &a) == nil {
			a.ID = r.ID
			list = append(list, &a)
		}
	}
	e.mu.Lock()
	e.list = list
	e.mu.Unlock()
	return nil
}

func (e *Engine) Run(ctx context.Context) {
	if n, err := e.hub.Store.CountAutomations(ctx); err == nil && n == 0 {
		e.migrate(ctx)
	}
	e.seedKitchenExhaust(ctx)
	e.seedKitchenTopics(ctx)
	e.seedKitchenControllers(ctx)
	e.seedCafeVent(ctx)
	if err := e.load(ctx); err != nil {
		e.log.Error("load", "err", err)
	}
	select { // let drivers deliver first states
	case <-ctx.Done():
		return
	case <-time.After(15 * time.Second):
	}
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		e.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-e.kick:
		}
	}
}

func (e *Engine) Kick() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

type AutoInfo struct {
	Automation
	Status AutoStatus `json:"status"`
}

func (e *Engine) Info() []AutoInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]AutoInfo, 0, len(e.list))
	for _, a := range e.list {
		out = append(out, AutoInfo{Automation: *a, Status: e.status[a.ID]})
	}
	return out
}

// linkedSetpoint: the scenarios that share the room setpoint with a — «Отопление зоны» and «Кондиционер по датчику»
// on the same temperature sensor (radiators heat to it in the heating season, air conditioners cool to it).
func (e *Engine) linkedSetpoint(a *Automation) []*Automation {
	t := a.Inputs["temp"]
	if t == "" || (a.Type != "ac" && a.Type != "heating_zone") {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []*Automation
	for _, x := range e.list {
		if x.ID != a.ID && (x.Type == "ac" || x.Type == "heating_zone") && x.Inputs["temp"] == t {
			c := *x
			out = append(out, &c)
		}
	}
	return out
}

func (e *Engine) get(id int64) *Automation {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, a := range e.list {
		if a.ID == id {
			c := *a
			return &c
		}
	}
	return nil
}

// ---------------------------------------------------------------- CRUD

func (e *Engine) validate(a *Automation) error {
	td := typeDef(a.Type)
	if td == nil {
		return fmt.Errorf("%w: неизвестный тип", ErrAutomation)
	}
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return fmt.Errorf("%w: нужно название", ErrAutomation)
	}
	p := e.hub.P()
	if p.Locations[a.Location] == nil {
		return fmt.Errorf("%w: локация", ErrAutomation)
	}
	kindOK := func(id string, kinds []string) bool {
		k := "street"
		if id != StreetID {
			n := p.Nodes[id]
			if n == nil {
				return false
			}
			k = n.Kind
		}
		for _, x := range kinds {
			if x == k {
				return true
			}
		}
		return false
	}
	for _, r := range td.Inputs {
		id := a.Inputs[r.Role]
		if id == "" && !r.Optional {
			return fmt.Errorf("%w: не выбран вход «%s»", ErrAutomation, r.Title)
		}
		if id != "" && !kindOK(id, r.Kinds) {
			return fmt.Errorf("%w: «%s» — неподходящее устройство", ErrAutomation, r.Title)
		}
	}
	total := 0
	for _, r := range td.Outputs {
		ids := a.Outputs[r.Role]
		if len(ids) == 0 && !r.Optional {
			return fmt.Errorf("%w: не выбран выход «%s»", ErrAutomation, r.Title)
		}
		if len(ids) > 1 && !r.Multi {
			return fmt.Errorf("%w: «%s» — только одно устройство", ErrAutomation, r.Title)
		}
		for _, id := range ids {
			if !kindOK(id, r.Kinds) {
				return fmt.Errorf("%w: «%s» — неподходящее устройство %s", ErrAutomation, r.Title, id)
			}
		}
		total += len(ids)
	}
	if total == 0 {
		return fmt.Errorf("%w: выберите хотя бы одно управляемое устройство", ErrAutomation)
	}
	if a.Params == nil {
		a.Params = map[string]any{}
	}
	for _, pd := range td.Params { // fill defaults
		if _, ok := a.Params[pd.Key]; !ok {
			a.Params[pd.Key] = pd.Default
		}
		if pd.Kind == "number" && (pd.Min != 0 || pd.Max != 0) {
			v := num(a.Params, pd.Key, 0)
			if v < pd.Min || v > pd.Max {
				return fmt.Errorf("%w: «%s» %.0f…%.0f", ErrAutomation, pd.Title, pd.Min, pd.Max)
			}
		}
	}
	if v := str(a.Params, "off_at", ""); a.Type == "lighting" && v != "" && !ValidHM(v) {
		return fmt.Errorf("%w: «Погасить в» — время ЧЧ:ММ или пусто", ErrAutomation)
	}
	if a.Window != nil && a.Window.Days != 0 && (!ValidHM(a.Window.From) || !ValidHM(a.Window.To) || a.Window.From == a.Window.To) {
		return fmt.Errorf("%w: окно работы — время ЧЧ:ММ, начало ≠ конец", ErrAutomation)
	}
	// one enabled scenario per device
	if a.Enabled {
		e.mu.Lock()
		defer e.mu.Unlock()
		for _, other := range e.list {
			if other.ID == a.ID || !other.Enabled || a.Type == "boost" || other.Type == "boost" { // a boost overrides temporarily
				continue
			}
			for _, ids := range a.Outputs {
				for _, id := range ids {
					if containsOut(other, id) {
						return fmt.Errorf("%w: «%s» уже управляется сценарием «%s»", ErrAutomation, nodeName(p, id), other.Name)
					}
				}
			}
		}
	}
	return nil
}

func containsOut(a *Automation, id string) bool {
	for _, ids := range a.Outputs {
		for _, x := range ids {
			if x == id {
				return true
			}
		}
	}
	return false
}

func nodeName(p *config.Plant, id string) string {
	if id == StreetID {
		return "T улицы"
	}
	if n := p.Nodes[id]; n != nil {
		return n.Name
	}
	return id
}

func (e *Engine) journal(ctx context.Context, a Actor, loc, msg string, data any) {
	raw, _ := json.Marshal(data)
	e.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Location: loc, Message: "Автоматизация: " + msg, Data: raw})
}

func (e *Engine) Save(ctx context.Context, actor Actor, a Automation) (int64, error) {
	if err := e.validate(&a); err != nil {
		return 0, err
	}
	var err error
	verb := "изменён"
	if a.ID == 0 {
		a.ID, err = e.hub.Store.InsertAutomation(ctx, a, actor.User)
		verb = "создан"
	} else {
		if e.get(a.ID) == nil {
			return 0, ErrUnknownNode
		}
		err = e.hub.Store.UpdateAutomation(ctx, a.ID, a, actor.User)
	}
	if err != nil {
		return 0, err
	}
	if err := e.load(ctx); err != nil {
		return 0, err
	}
	e.mu.Lock()
	delete(e.lightWant, a.ID) // edited lighting scenario applies at the next tick
	e.mu.Unlock()
	e.journal(ctx, actor, a.Location, fmt.Sprintf("сценарий «%s» %s%s", a.Name, verb, map[bool]string{true: "", false: " (выключен)"}[a.Enabled]), a)
	e.hub.Publish(Event{Type: "automations", Data: e.Info()})
	e.Kick()
	return a.ID, nil
}

// PatchParams: operator-level change of parameters marked Operator (setpoint, mode…).
func (e *Engine) PatchParams(ctx context.Context, actor Actor, id int64, params map[string]any, adminAll bool) error {
	a := e.get(id)
	if a == nil {
		return ErrUnknownNode
	}
	td := typeDef(a.Type)
	allowed := map[string]bool{}
	for _, pd := range td.Params {
		if pd.Operator || adminAll {
			allowed[pd.Key] = true
		}
	}
	var parts []string
	np := map[string]any{}
	for k, v := range a.Params {
		np[k] = v
	}
	for k, v := range params {
		if !allowed[k] {
			return fmt.Errorf("%w: параметр «%s» меняет только администратор", ErrAutomation, k)
		}
		np[k] = v
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	a.Params = np
	if err := e.validate(a); err != nil {
		return err
	}
	if err := e.hub.Store.UpdateAutomation(ctx, id, a, actor.User); err != nil {
		return err
	}
	if sp, ok := params["setpoint"]; ok {
		for _, x := range e.linkedSetpoint(a) { // one setpoint per room: heating (radiators) and cooling (air conditioners)
			c := *x
			c.Params = map[string]any{}
			for k, v := range x.Params {
				c.Params[k] = v
			}
			c.Params["setpoint"] = sp
			if err := e.hub.Store.UpdateAutomation(ctx, c.ID, &c, actor.User); err != nil {
				return err
			}
			parts = append(parts, fmt.Sprintf("уставка «%s»=%v", c.Name, sp))
		}
	}
	if err := e.load(ctx); err != nil {
		return err
	}
	sort.Strings(parts)
	e.journal(ctx, actor, a.Location, fmt.Sprintf("«%s»: %s", a.Name, strings.Join(parts, ", ")), params)
	e.Kick()
	return nil
}

// PatchWindow: operator/admin update of the working schedule (days + from/to).
func (e *Engine) PatchWindow(ctx context.Context, actor Actor, id int64, win *Window) error {
	a := e.get(id)
	if a == nil {
		return ErrUnknownNode
	}
	if win != nil && win.Days == 0 {
		win = nil
	}
	a.Window = win
	if err := e.validate(a); err != nil {
		return err
	}
	if err := e.hub.Store.UpdateAutomation(ctx, id, a, actor.User); err != nil {
		return err
	}
	if err := e.load(ctx); err != nil {
		return err
	}
	msg := fmt.Sprintf("«%s»: график работы отключён", a.Name)
	if win != nil {
		msg = fmt.Sprintf("«%s»: график работы %s–%s (дни %d)", a.Name, win.From, win.To, win.Days)
	}
	e.journal(ctx, actor, a.Location, msg, win)
	e.hub.Publish(Event{Type: "automations", Data: e.Info()})
	e.Kick()
	return nil
}

func (e *Engine) Delete(ctx context.Context, actor Actor, id int64) error {
	a := e.get(id)
	if a == nil {
		return ErrUnknownNode
	}
	if err := e.hub.Store.DeleteAutomation(ctx, id); err != nil {
		return err
	}
	if err := e.load(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.status, id)
	e.mu.Unlock()
	e.journal(ctx, actor, a.Location, fmt.Sprintf("сценарий «%s» удалён", a.Name), a)
	e.hub.Publish(Event{Type: "automations", Data: e.Info()})
	return nil
}

// ---------------------------------------------------------------- evaluation

func (e *Engine) tick(ctx context.Context) {
	e.mu.Lock()
	list := make([]*Automation, len(e.list))
	copy(list, e.list)
	e.mu.Unlock()
	now := time.Now().In(e.loc)
	status := map[int64]AutoStatus{}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Type == "boost" && list[j].Type != "boost" }) // overrides first
	for _, a := range list {
		var st AutoStatus
		switch {
		case !a.Enabled:
			st = e.observe(a)
			st.Action = "сценарий выключен"
		case a.Type == "lighting": // handles its window itself (edge-triggered)
			st = e.runLighting(ctx, a, now)
		case a.Type == "boost": // signal-driven, no work window
			st = e.runBoost(ctx, a, now)
		case a.Window != nil && a.Window.Days != 0 && !inWindow(store.Schedule{Enabled: true, Days: a.Window.Days, OnTime: a.Window.From, OffTime: a.Window.To}, now):
			st = e.observe(a)
			st.Action = "вне окна работы — выключено"
			e.allOff(ctx, a)
		default:
			switch a.Type {
			case "heating_zone":
				st = e.runHeating(ctx, a)
			case "ac":
				st = e.runAC(ctx, a)
			case "steps":
				st = e.runSteps(ctx, a)
			case "threshold":
				st = e.runThreshold(ctx, a)
			case "vent_schedule":
				st = e.runVentSchedule(ctx, a)
			case "vent_temp":
				st = e.runVentTemp(ctx, a)
			case "tg_notify":
				st = e.runTgNotify(ctx, a, now)
			}
		}
		st.Warning = strings.TrimPrefix(strings.Join(append([]string{st.Warning}, e.notes(a)...), "; "), "; ")
		status[a.ID] = st
	}
	e.mu.Lock()
	e.status = status
	e.lastTick = now
	e.mu.Unlock()
	e.hub.Publish(Event{Type: "automations", Data: e.Info()})
	e.logDecisions(ctx, list, status, now)
}

// ---- lighting

func (e *Engine) runLighting(ctx context.Context, a *Automation, now time.Time) AutoStatus {
	pr := a.Params
	st := AutoStatus{}
	lights := a.Outputs["lights"]
	var reasons []string
	want := true

	// window (days + time)
	inWin := true
	if a.Window != nil && a.Window.Days != 0 {
		inWin = inWindow(store.Schedule{Enabled: true, Days: a.Window.Days, OnTime: a.Window.From, OffTime: a.Window.To}, now)
	}
	when := str(pr, "when", "window")
	if when == "window" || when == "window_dark" {
		if !inWin {
			want = false
			reasons = append(reasons, "вне окна работы")
		}
	}
	// darkness
	rise, set, ok := SunTimes(now, e.Lat, e.Lon)
	if ok && (when == "dark" || when == "window_dark") {
		on := set.Add(time.Duration(num(pr, "sunset_offset", 0)) * time.Minute)
		off := rise.Add(time.Duration(num(pr, "sunrise_offset", 0)) * time.Minute)
		dark := now.After(on) || now.Before(off)
		if !dark {
			want = false
			reasons = append(reasons, "светло (закат "+on.Format("15:04")+")")
		} else {
			reasons = append(reasons, "темно (восход "+off.Format("15:04")+")")
		}
	}
	// illuminance with hysteresis
	if id := a.Inputs["lux"]; id != "" {
		s, _ := e.hub.State(id)
		if s.Available && s.Num != nil {
			v := *s.Num
			st.Value = &v
			e.mu.Lock()
			prev := e.lightWant[a.ID]
			e.mu.Unlock()
			limit := num(pr, "lux_on", 50)
			if prev { // already on: keep until clearly bright
				limit = num(pr, "lux_off", 120)
			}
			if v >= limit {
				want = false
				reasons = append(reasons, fmt.Sprintf("достаточно света %.0f лк", v))
			}
		} else {
			reasons = append(reasons, "нет данных освещённости — не учитывается")
		}
	}
	// motion / presence
	if id := a.Inputs["motion"]; id != "" {
		s, _ := e.hub.State(id)
		active := s.Available && (s.Value == "on" || s.Value == "true" || s.Value == "detected" || (s.Num != nil && *s.Num > 0))
		e.mu.Lock()
		if active {
			e.lastMotion[a.ID] = now
		}
		last := e.lastMotion[a.ID]
		e.mu.Unlock()
		timeout := time.Duration(num(pr, "motion_timeout", 10)) * time.Minute
		if last.IsZero() || now.Sub(last) > timeout {
			want = false
			reasons = append(reasons, "нет движения")
		} else if !active {
			reasons = append(reasons, fmt.Sprintf("движение %.0f мин назад", now.Sub(last).Minutes()))
		} else {
			reasons = append(reasons, "есть движение")
		}
	}

	// edge-triggered: act only when the wanted state changes (wall switches are not overridden)
	e.mu.Lock()
	prev, known := e.lightWant[a.ID]
	e.lightWant[a.ID] = want
	lastTick := e.lastTick
	e.mu.Unlock()
	act := (known && prev != want) || (!known && time.Since(e.started) > time.Minute) // new/edited scenario applies at once
	if act {
		for _, id := range lights {
			e.switchOnOff(ctx, id, want, 0, true, "освещение: "+strings.Join(reasons, ", "))
		}
	}
	// end of day: switch off whatever is still on
	if offAt := str(pr, "off_at", ""); ValidHM(offAt) && !lastTick.IsZero() {
		h, m := 0, 0
		fmt.Sscanf(offAt, "%d:%d", &h, &m)
		t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
		if lastTick.Before(t) && !now.Before(t) {
			for _, id := range lights {
				e.switchOnOff(ctx, id, false, 0, true, "конец дня "+offAt)
			}
			e.mu.Lock()
			e.lightWant[a.ID] = false
			e.mu.Unlock()
		}
	}
	on := 0
	for _, id := range lights {
		if s, _ := e.hub.State(id); s.Value == "on" {
			on++
		}
	}
	st.Action = fmt.Sprintf("%s · вкл %d из %d", map[bool]string{true: "условия: включить", false: "условия: выключить"}[want], on, len(lights))
	st.Warning = strings.Join(reasons, ", ")
	return st
}

// observe fills the input value/setpoint without acting.
func (e *Engine) observe(a *Automation) AutoStatus {
	var st AutoStatus
	for _, id := range a.Inputs {
		if s, ok := e.hub.State(id); ok && s.Num != nil {
			v := *s.Num
			st.Value = &v
		}
	}
	if sp, ok := a.Params["setpoint"]; ok {
		v := toF(sp)
		st.SP = &v
	}
	return st
}

// notes: why the scenario can't act (manual mode, locks, offline outputs)
func (e *Engine) notes(a *Automation) []string {
	p := e.hub.P()
	var offline, manual, locked []string
	all := 0
	for role, ids := range a.Outputs {
		// vent_temp speed presets are deliberately left in Manual so an administrator can raise speed (30/40/50 Hz)
		presetFree := a.Type == "vent_temp" && (role == "min_speed" || role == "normal_speed")
		for _, id := range ids {
			n := p.Nodes[id]
			if n == nil {
				offline = append(offline, id+" (удалено)")
				continue
			}
			if !presetFree {
				all++
			}
			s, _ := e.hub.State(id)
			if !s.Available {
				offline = append(offline, n.Name)
			} else if !e.hub.IsAuto(id) && !presetFree {
				manual = append(manual, n.Name)
			}
			if !e.hub.ControlEnabled(n.Segment) {
				locked = append(locked, n.Name)
			}
		}
	}
	var out []string
	if len(offline) > 0 {
		out = append(out, "нет связи: "+strings.Join(offline, ", "))
	}
	if all > 0 && len(manual) == all {
		out = append(out, "устройства в ручном режиме — сценарий не управляет")
	} else if len(manual) > 0 {
		out = append(out, "в ручном: "+strings.Join(manual, ", "))
	}
	if len(locked) > 0 {
		out = append(out, "управление заблокировано: "+strings.Join(locked, ", "))
	}
	for _, id := range a.Inputs {
		if id != StreetID && p.Nodes[id] == nil {
			out = append(out, "датчик удалён — выберите другой")
		}
	}
	return out
}

func (e *Engine) input(a *Automation, role string, timeoutMin float64) (float64, bool) {
	id := a.Inputs[role]
	s, ok := e.hub.State(id)
	if !ok || !s.Available || s.Num == nil || ageMin(s.Updated) > timeoutMin {
		return 0, false
	}
	return *s.Num, true
}

func (e *Engine) lastSwitch(id string) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.switched[id]
}

func (e *Engine) markSwitched(id string) {
	e.mu.Lock()
	e.switched[id] = time.Now()
	e.mu.Unlock()
}

// pauseLeft: minimum on/off time, counted from the engine's own last switching of the node,
// void if someone else switched it since.
func (e *Engine) pauseLeft(id string, st NodeState, minMin float64) float64 {
	ls := e.lastSwitch(id)
	if st.Changed.After(ls.Add(5 * time.Second)) {
		ls = time.Time{}
	}
	return minMin - ageMin(ls)
}

func (e *Engine) canCommand(id string) (*config.Node, NodeState, bool) {
	n := e.hub.P().Nodes[id]
	if n == nil || !e.hub.IsAuto(id) || !e.hub.ControlEnabled(n.Segment) {
		return nil, NodeState{}, false
	}
	st, _ := e.hub.State(id)
	return n, st, st.Available
}

func (e *Engine) command(ctx context.Context, id string, c drivers.Command, why string) bool {
	err := e.hub.Command(ctx, Actor{User: "автоматизация", Role: "operator", Source: "auto"}, id, c)
	if err != nil {
		e.log.Warn("command", "node", id, "err", err)
		return false
	}
	e.log.Info("automation", "node", id, "action", c.Action, "value", c.Value, "why", why)
	e.markSwitched(id)
	return true
}

func (e *Engine) switchOnOff(ctx context.Context, id string, on bool, minMin float64, force bool, why string) {
	_, st, ok := e.canCommand(id)
	if !ok || (on && st.Value == "on") || (!on && st.Value == "off") {
		return
	}
	if !force && e.pauseLeft(id, st, minMin) > 0 {
		return
	}
	e.command(ctx, id, drivers.Command{Action: map[bool]string{true: "on", false: "off"}[on]}, why)
}

func (e *Engine) allOff(ctx context.Context, a *Automation) {
	p := e.hub.P()
	for _, ids := range a.Outputs {
		for _, id := range ids {
			n := p.Nodes[id]
			if n == nil {
				continue
			}
			if e.overridden(id) { // driven by an active "режим гриля"
				continue
			}
			switch n.Kind {
			case "climate":
				if _, st, ok := e.canCommand(id); ok && st.Value != "off" {
					e.command(ctx, id, drivers.Command{Action: "off"}, "вне окна")
				}
			case "preset": // a speed button cannot be "switched off" — the unit itself is
				continue
			case "select":
				def := ""
				if a.Type == "steps" {
					def = "Выкл" // the steps scenario's own default (runSteps)
				}
				if off := str(a.Params, "off_option", def); off != "" {
					if _, st, ok := e.canCommand(id); ok && st.Value != off {
						e.command(ctx, id, drivers.Command{Action: "select", Value: off}, "вне окна")
					}
				}
			default:
				if a.Type == "ac" { // HA auto booleans are not "outputs to switch off"
					continue
				}
				e.switchOnOff(ctx, id, false, 0, true, "вне окна")
			}
		}
	}
}

// ---- heating zone

func (e *Engine) runHeating(ctx context.Context, a *Automation) AutoStatus {
	pr := a.Params
	sp := num(pr, "setpoint", 21)
	st := AutoStatus{SP: &sp}
	valves, fans := a.Outputs["valves"], a.Outputs["fan"]
	t, ok := e.input(a, "temp", num(pr, "sensor_timeout", 60))
	if s, _ := e.hub.State(a.Inputs["temp"]); s.Num != nil {
		v := *s.Num
		st.Value = &v
	}
	if !ok {
		for _, id := range append(append([]string{}, valves...), fans...) {
			e.switchOnOff(ctx, id, false, 0, true, "нет данных датчика")
		}
		st.Action, st.Warning = "авария датчика", "нет данных датчика — клапаны и вентилятор выключены"
		return st
	}
	valvesOn := false
	for _, id := range valves {
		if s, _ := e.hub.State(id); s.Value == "on" {
			valvesOn = true
		}
	}
	wantValves := ""
	switch {
	case len(valves) == 0:
	case t <= sp+num(pr, "heat_on", -0.5):
		wantValves = "on"
	case t >= sp+num(pr, "valves_off", 0.3):
		wantValves = "off"
	}
	wantFan := ""
	switch {
	case t >= sp+num(pr, "fan_off", -0.3):
		wantFan = "off"
	case len(valves) == 0 && t <= sp+num(pr, "heat_on", -0.5):
		wantFan = "on"
	case len(valves) > 0 && !valvesOn && t <= sp+num(pr, "heat_on", -0.5): // new cycle: boost
		wantFan = "on"
	case t <= sp+num(pr, "fan_reon", -0.8):
		wantFan = "on"
	}
	why := fmt.Sprintf("T=%.1f SP=%.1f", t, sp)
	if wantValves != "" {
		for _, id := range valves {
			e.switchOnOff(ctx, id, wantValves == "on", num(pr, "valve_min", 3), false, why)
		}
	}
	if wantFan != "" {
		for _, id := range fans {
			e.switchOnOff(ctx, id, wantFan == "on", num(pr, "fan_min", 5), false, why)
			if s, _ := e.hub.State(id); s.Available && s.Value != wantFan && e.hub.IsAuto(id) {
				if left := e.pauseLeft(id, s, num(pr, "fan_min", 5)); left > 0 {
					st.Warning = fmt.Sprintf("вентилятор — через %.0f мин (мин. время)", left+0.5)
				}
			}
		}
	}
	fanOn, vOn := false, false
	for _, id := range fans {
		if s, _ := e.hub.State(id); s.Value == "on" {
			fanOn = true
		}
	}
	for _, id := range valves {
		if s, _ := e.hub.State(id); s.Value == "on" {
			vOn = true
		}
	}
	switch {
	case fanOn && vOn:
		st.Action = "нагрев: клапаны + вентилятор"
	case fanOn:
		st.Action = "нагрев вентилятором"
	case vOn:
		st.Action = "нагрев радиаторами"
	default:
		st.Action = "ожидание"
	}
	return st
}

// ---- air conditioner

func (e *Engine) runAC(ctx context.Context, a *Automation) AutoStatus {
	pr := a.Params
	sp := num(pr, "setpoint", 23)
	st := AutoStatus{SP: &sp}
	acID := first(a.Outputs["climate"])
	if s, _ := e.hub.State(a.Inputs["temp"]); s.Num != nil {
		v := *s.Num
		st.Value = &v
	}
	_, ac, ok := e.canCommand(acID)
	if !ok {
		st.Action = "не управляется"
		// manual mode: still one setpoint — a running unit follows the section's setpoint
		if s, found := e.hub.State(acID); found && s.Available && s.Value != "off" && e.hub.ControlEnabled(e.hub.P().Nodes[acID].Segment) {
			if tt, has := s.Attrs["temperature"].(float64); has && tt != sp {
				if e.hub.Command(ctx, Actor{User: "автоматизация", Role: "operator", Source: "auto"}, acID, drivers.Command{Action: "set_temperature", Value: sp}) == nil {
					e.log.Info("ac setpoint synced (manual mode)", "node", acID, "sp", sp)
				}
			}
		}
		return st
	}
	for _, id := range a.Outputs["ha_auto"] { // hand over from HA automation
		if s, ok := e.hub.State(id); ok && s.Value == "on" {
			if err := e.hub.Command(ctx, Actor{User: "автоматизация", Role: "operator", Source: "auto"}, id, drivers.Command{Action: "off"}); err == nil {
				e.log.Info("HA auto switched off, SCADA regulates", "node", id)
			}
		}
	}
	mode := str(pr, "mode", "auto")
	if e.hub.CoolBlocked != nil && e.hub.CoolBlocked(acID) { // heating season: this unit may only heat (shown on the card)
		switch mode {
		case "cool":
			mode = "off"
		case "auto":
			mode = "heat"
		}
	}
	t, fresh := e.input(a, "temp", num(pr, "sensor_timeout", 30))
	cur, want := ac.Value, ac.Value
	switch {
	case mode == "off":
		want = "off"
	case !fresh:
		want, st.Warning = "off", "нет данных датчика — кондиционер выключен"
	default:
		switch cur {
		case "cool":
			if t <= sp {
				want = "off"
			}
		case "heat":
			if t >= sp {
				want = "off"
			}
		default:
			switch {
			case (mode == "auto" || mode == "cool") && t >= sp+num(pr, "hyst", 1):
				want = "cool"
			case (mode == "auto" || mode == "heat") && t <= sp-num(pr, "heat_band", 3):
				want = "heat"
			default:
				want = "off"
			}
		}
		if (mode == "cool" && want == "heat") || (mode == "heat" && want == "cool") {
			want = "off"
		}
	}
	if want != cur && (cur == "off" || !fresh || mode == "off" || e.pauseLeft(acID, ac, num(pr, "min_run", 5)) <= 0) {
		if want == "off" {
			e.command(ctx, acID, drivers.Command{Action: "off"}, "авто")
		} else if e.command(ctx, acID, drivers.Command{Action: "set_hvac_mode", Value: want}, "авто") {
			e.command(ctx, acID, drivers.Command{Action: "set_temperature", Value: sp}, "уставка")
		}
		cur = want
	} else if cur != "off" {
		if tt, ok := ac.Attrs["temperature"].(float64); ok && tt != sp {
			e.command(ctx, acID, drivers.Command{Action: "set_temperature", Value: sp}, "синхронизация уставки")
		}
	}
	st.Action = map[string]string{"cool": "охлаждение", "heat": "нагрев", "off": "ожидание"}[cur]
	if st.Action == "" {
		st.Action = cur
	}
	return st
}

// ---- steps by temperature

type level struct {
	Option string  `json:"option"`
	At     float64 `json:"at"`
}

func levels(pr map[string]any) []level {
	raw, _ := json.Marshal(pr["levels"])
	var ls []level
	_ = json.Unmarshal(raw, &ls)
	sort.Slice(ls, func(i, j int) bool { return ls[i].At > ls[j].At }) // warmest threshold first
	return ls
}

func (e *Engine) runSteps(ctx context.Context, a *Automation) AutoStatus {
	pr := a.Params
	st := e.observe(a)
	ls := levels(pr)
	off := str(pr, "off_option", "Выкл")
	id := first(a.Outputs["target"])
	n, cur, ok := e.canCommand(id)
	if n == nil {
		st.Action = "не управляется"
		if s, found := e.hub.State(id); found {
			st.Action = s.Value
		}
		return st
	}
	st.Action = cur.Value
	if !ok {
		return st
	}
	t, fresh := e.input(a, "temp", num(pr, "sensor_timeout", 30))
	if !fresh {
		st.Warning = "нет данных датчика — ступень не меняется"
		return st
	}
	// current level index (0 = off)
	curIdx := -1
	if n.Kind == "select" {
		if cur.Value == off {
			curIdx = 0
		}
		for i, l := range ls {
			if l.Option == cur.Value {
				curIdx = i + 1
			}
		}
	} else if cur.Value == "on" {
		curIdx = len(ls) // any "on" counts as the top level for relays
	} else if cur.Value == "off" {
		curIdx = 0
	}
	want := 0
	for i, l := range ls {
		if t <= l.At {
			want = i + 1
		}
	}
	if curIdx > want { // warming: step down only past threshold + hysteresis
		relaxed := 0
		for i, l := range ls {
			if t <= l.At+num(pr, "hyst", 1) {
				relaxed = i + 1
			}
		}
		want = relaxed
		if n.Kind != "select" && want > 0 {
			want = curIdx
		}
	}
	if curIdx >= 0 && want == curIdx || (n.Kind != "select" && (want > 0) == (curIdx > 0) && curIdx >= 0) {
		return st
	}
	if left := e.pauseLeft(id, cur, num(pr, "step_min", 5)); left > 0 {
		st.Warning = fmt.Sprintf("переключение через %.0f мин (мин. время)", left+0.5)
		return st
	}
	var c drivers.Command
	if n.Kind == "select" {
		opt := off
		if want > 0 {
			opt = ls[want-1].Option
		}
		c = drivers.Command{Action: "select", Value: opt}
		st.Action = opt
	} else {
		c = drivers.Command{Action: map[bool]string{true: "on", false: "off"}[want > 0]}
		st.Action = c.Action
	}
	e.command(ctx, id, c, fmt.Sprintf("T=%.1f", t))
	return st
}

// ---- generic threshold

func (e *Engine) runThreshold(ctx context.Context, a *Automation) AutoStatus {
	pr := a.Params
	st := AutoStatus{}
	onAt := num(pr, "on_at", 18)
	st.SP = &onAt
	if s, _ := e.hub.State(a.Inputs["value"]); s.Num != nil {
		v := *s.Num
		st.Value = &v
	}
	v, fresh := e.input(a, "value", num(pr, "sensor_timeout", 30))
	if !fresh {
		st.Action, st.Warning = "ожидание", "нет данных датчика — состояние не меняется"
		return st
	}
	want := ""
	offAt := num(pr, "off_at", onAt+1)
	if str(pr, "direction", "below") == "above" {
		if v >= onAt {
			want = "on"
		} else if v <= offAt {
			want = "off"
		}
	} else {
		if v <= onAt {
			want = "on"
		} else if v >= offAt {
			want = "off"
		}
	}
	// speed preset (e.g. VFD frequency) is selected while the scenario wants the unit on
	if want == "on" {
		for _, id := range a.Outputs["speed"] {
			if _, s, ok := e.canCommand(id); ok && s.Value != "on" {
				e.command(ctx, id, drivers.Command{Action: "on"}, fmt.Sprintf("значение %.1f", v))
			}
		}
	}
	anyOn := false
	for _, id := range a.Outputs["targets"] {
		if want != "" {
			e.switchOnOff(ctx, id, want == "on", num(pr, "min_time", 3), false, fmt.Sprintf("значение %.1f", v))
		}
		if s, _ := e.hub.State(id); s.Value == "on" {
			anyOn = true
		}
	}
	st.Action = map[bool]string{true: "включено", false: "выключено"}[anyOn]
	return st
}

// ---------------------------------------------------------------- helpers

func num(p map[string]any, k string, def float64) float64 {
	if v, ok := p[k]; ok {
		return toF(v)
	}
	return def
}

func toF(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		var f float64
		fmt.Sscan(x, &f)
		return f
	}
	return 0
}

func str(p map[string]any, k, def string) string {
	if v, ok := p[k].(string); ok && v != "" {
		return v
	}
	return def
}

func first(ids []string) string {
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

func ageMin(t time.Time) float64 {
	if t.IsZero() {
		return 1e9
	}
	return time.Since(t).Minutes()
}

// ---------------------------------------------------------------- migration from the fixed regulators

func (e *Engine) migrate(ctx context.Context) {
	p := e.hub.P()
	sys := Actor{User: "system", Source: "system"}
	var legacyHeat struct {
		FanMin        float64 `json:"fan_min_minutes"`
		ValveMin      float64 `json:"valve_min_minutes"`
		SensorTimeout float64 `json:"sensor_timeout_minutes"`
		Zones         map[string]map[string]float64
	}
	_, _ = e.hub.Store.GetSetting(ctx, "reg:heating", &legacyHeat)
	var legacyAC struct {
		MinRun        float64 `json:"min_run_minutes"`
		SensorTimeout float64 `json:"sensor_timeout_minutes"`
		Units         map[string]map[string]any
	}
	_, _ = e.hub.Store.GetSetting(ctx, "reg:cafe_ac", &legacyAC)
	var legacyCur map[string]float64
	_, _ = e.hub.Store.GetSetting(ctx, "reg:curtain", &legacyCur)
	modes, _ := e.hub.Store.Modes(ctx)
	_ = modes

	or := func(v, def float64) float64 {
		if v == 0 {
			return def
		}
		return v
	}
	count := 0
	for _, seg := range p.Segments {
		switch seg.Regulator {
		case "heating":
			for _, z := range seg.Zones {
				zp := legacyHeat.Zones[z.ID]
				a := Automation{Type: "heating_zone", Name: "Отопление " + z.Name, Location: seg.Location, Enabled: true,
					Inputs:  map[string]string{"temp": seg.FullID + "." + z.ID + "_t"},
					Outputs: map[string][]string{"fan": {seg.FullID + "." + z.ID + "_fan"}},
					Params: map[string]any{"setpoint": or(zp["setpoint"], 21), "heat_on": or(zp["heat_on"], -0.5),
						"fan_off":  or(zp["fan_off"], map[bool]float64{true: -0.1, false: -0.3}[len(z.Valves) == 0]),
						"fan_reon": or(zp["fan_reon"], -0.8), "valves_off": or(zp["valves_off"], 0.3),
						"fan_min": or(legacyHeat.FanMin, 5), "valve_min": or(legacyHeat.ValveMin, 3), "sensor_timeout": or(legacyHeat.SensorTimeout, 60)}}
				for _, v := range z.Valves {
					a.Outputs["valves"] = append(a.Outputs["valves"], fmt.Sprintf("%s.%s_v%d", seg.FullID, z.ID, v))
				}
				if _, err := e.hub.Store.InsertAutomation(ctx, a, "system"); err == nil {
					count++
				}
			}
		case "cafe_ac":
			for _, unit := range []struct{ id, sensor, ha string }{{"ac_left", "t1", "ha_auto_left"}, {"ac_right", "t2", "ha_auto_right"}} {
				if p.Nodes[seg.FullID+"."+unit.id] == nil {
					continue
				}
				u := legacyAC.Units[unit.id]
				sensor := unit.sensor
				if s, ok := u["sensor"].(string); ok && s != "" {
					sensor = s
				}
				mode := "auto"
				if m, ok := u["mode"].(string); ok && m != "" {
					mode = m
				}
				a := Automation{Type: "ac", Name: p.Nodes[seg.FullID+"."+unit.id].Name, Location: seg.Location, Enabled: true,
					Inputs:  map[string]string{"temp": seg.FullID + "." + sensor},
					Outputs: map[string][]string{"climate": {seg.FullID + "." + unit.id}},
					Params: map[string]any{"setpoint": or(toF(u["setpoint"]), 23), "mode": mode, "hyst": or(toF(u["hyst"]), 1),
						"heat_band": or(toF(u["heat_band"]), 3), "min_run": or(legacyAC.MinRun, 5), "sensor_timeout": or(legacyAC.SensorTimeout, 30)}}
				if p.Nodes[seg.FullID+"."+unit.ha] != nil {
					a.Outputs["ha_auto"] = []string{seg.FullID + "." + unit.ha}
				}
				if _, err := e.hub.Store.InsertAutomation(ctx, a, "system"); err == nil {
					count++
				}
			}
		case "curtain":
			for _, n := range seg.Nodes {
				if n.Kind != "select" {
					continue
				}
				a := Automation{Type: "steps", Name: n.Name, Location: seg.Location, Enabled: true,
					Inputs:  map[string]string{"temp": StreetID},
					Outputs: map[string][]string{"target": {n.FullID}},
					Params: map[string]any{"levels": []level{{"Мин", or(legacyCur["min"], -4)}, {"Сред", or(legacyCur["mid"], -12)}, {"Макс", or(legacyCur["max"], -20)}},
						"off_option": "Выкл", "hyst": or(legacyCur["hyst"], 1), "step_min": or(legacyCur["step_minutes"], 5), "sensor_timeout": or(legacyCur["sensor_timeout_minutes"], 30)}}
				if _, err := e.hub.Store.InsertAutomation(ctx, a, "system"); err == nil {
					count++
				}
			}
		}
	}
	if count > 0 {
		e.journal(ctx, sys, "", fmt.Sprintf("перенесено %d сценариев из встроенных регуляторов (отопление, кондиционеры, завеса)", count), nil)
		e.log.Info("migrated regulators to automations", "count", count)
	}
}
