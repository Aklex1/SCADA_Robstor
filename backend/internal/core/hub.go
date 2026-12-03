// Package core holds live plant state and enforces control rules:
// segment control locks, auto/manual modes, journaling of every command.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
	"scada/internal/store"
)

const StreetID = "_street"

var (
	ErrUnknownNode = errors.New("неизвестный узел")
	ErrReadOnly    = errors.New("узел только для чтения")
	ErrLocked      = errors.New("управление сегментом заблокировано")
	ErrAutoMode    = errors.New("узел в автоматическом режиме — переведите в ручной")
	ErrOffline     = errors.New("нет связи с контроллером")
)

type NodeState struct {
	Value     string         `json:"value"`
	Num       *float64       `json:"num,omitempty"`
	Attrs     map[string]any `json:"attrs,omitempty"`
	Available bool           `json:"available"`
	Updated   time.Time      `json:"updated"`
	Changed   time.Time      `json:"changed"`
}

type Event struct {
	Type string `json:"type"` // state | mode | control | alarm | journal | driver | schedule
	Data any    `json:"data"`
}

type Actor struct {
	User   string
	Role   string
	Source string // ui | schedule | auto | system
	// Unlocked: may switch even in a «только наблюдение» section (Telegram full-access people)
	Unlocked bool
}

type Hub struct {
	plant atomic.Pointer[config.Plant] // immutable snapshot, swapped by SetPlant
	Store *store.Store
	log   *slog.Logger

	mu           sync.RWMutex
	manualAt     map[string]time.Time // last successful command by a person (ui/telegram/voice) per node
	states       map[string]*NodeState
	modes        map[string]bool // node -> auto
	control      map[string]bool // segment full id -> control enabled
	drivers      map[string]drivers.Driver
	driverOnline map[string]bool
	driverSince  map[string]time.Time
	driverLost   map[string]time.Time // controller connection lost at (cleared when back)
	byRef        map[string][]string  // "driver|ref" -> node ids
	composite    map[string][]string  // "driver|ref" -> composite node ids (state_refs)
	refVals      map[string]string    // last value of composite member refs
	sinks        map[string]drivers.Sink
	runCtx       context.Context
	cancels      map[string]context.CancelFunc
	titles       map[string]string

	subsMu sync.Mutex
	subs   map[chan Event]struct{}

	rtMu     sync.Mutex
	rtStarts map[string]int
	rtLast   time.Time

	OnAutoEnabled func(nodeIDs []string) // scheduler hook
	// CommandGuard may refuse or rewrite a command (heating-season cooling interlock)
	CommandGuard func(n *config.Node, c *drivers.Command) error
	CoolBlocked  func(nodeID string) bool // cooling of the unit is forbidden right now
	// ACSetpoint: the setpoint shown on the section (scenario «Кондиционер по датчику») — a unit switched on
	// by a person gets it too, so the unit's own setpoint never drifts away from what people see
	ACSetpoint func(nodeID string) (float64, bool)
	// Telegram: a message from the bot to a whitelisted chat (scenario «Напоминание в Telegram»)
	Telegram func(ctx context.Context, chat, topic int64, text, offNode string) error
	// OnDriver: a controller connection went up / down (title for people; lostAt = when it went down)
	OnDriver func(name, title string, online bool, lostAt time.Time)
}

func NewHub(p *config.Plant, st *store.Store, log *slog.Logger) *Hub {
	h := &Hub{Store: st, log: log,
		states: map[string]*NodeState{}, modes: map[string]bool{}, control: map[string]bool{},
		drivers: map[string]drivers.Driver{}, driverOnline: map[string]bool{}, driverSince: map[string]time.Time{}, driverLost: map[string]time.Time{},
		subs: map[chan Event]struct{}{}, rtStarts: map[string]int{}, rtLast: time.Now(),
		refVals: map[string]string{}, sinks: map[string]drivers.Sink{},
		cancels: map[string]context.CancelFunc{}, titles: map[string]string{}}
	h.mu.Lock()
	h.installLocked(p)
	h.mu.Unlock()
	return h
}

// P returns the current plant snapshot. Never mutate it.
func (h *Hub) P() *config.Plant { return h.plant.Load() }

// installLocked indexes a snapshot. Caller holds h.mu.
func (h *Hub) installLocked(p *config.Plant) {
	h.byRef = map[string][]string{}
	h.composite = map[string][]string{}
	for id, n := range p.Nodes {
		if n.Ref != "" && n.Kind != "action" { // action nodes (script buttons, «сброс аварий») are commands, not states
			h.byRef[n.Driver+"|"+n.Ref] = append(h.byRef[n.Driver+"|"+n.Ref], id)
		}
		for _, r := range n.StateRefs {
			h.composite[n.Driver+"|"+r] = append(h.composite[n.Driver+"|"+r], id)
		}
		if _, ok := h.states[id]; !ok {
			st := &NodeState{Value: "unknown"}
			if n.Kind == "action" {
				st = &NodeState{Value: "ready", Available: true}
			}
			h.states[id] = st
		}
	}
	for id := range h.states {
		if _, ok := p.Nodes[id]; !ok && id != StreetID {
			delete(h.states, id)
		}
	}
	if s := p.StreetTemperature; s != nil {
		h.byRef[s.Driver+"|"+s.Ref] = append(h.byRef[s.Driver+"|"+s.Ref], StreetID)
		if _, ok := h.states[StreetID]; !ok {
			h.states[StreetID] = &NodeState{Value: "unknown"}
		}
	}
	for id, s := range p.Segments {
		if _, ok := h.control[id]; !ok {
			h.control[id] = s.Control
		}
	}
	h.plant.Store(p)
}

// SetPlant swaps in a new snapshot (devices added/moved/hidden in the UI) without restart:
// indices are rebuilt, drivers get new refs to watch and replay current values.
func (h *Hub) SetPlant(p *config.Plant) {
	h.mu.Lock()
	h.installLocked(p)
	ds := make([]drivers.Driver, 0, len(h.drivers))
	for _, d := range h.drivers {
		ds = append(ds, d)
	}
	h.mu.Unlock()
	for _, d := range ds {
		d.Watch(h.refsFor(d.Name()))
		if r, ok := d.(drivers.Resyncer); ok {
			r.Resync()
		}
	}
	h.Publish(Event{Type: "plant", Data: map[string]any{"nodes": len(p.Nodes)}})
}

func (h *Hub) refsFor(driver string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var refs []string
	for _, m := range []map[string][]string{h.byRef, h.composite} {
		for key := range m {
			if strings.HasPrefix(key, driver+"|") {
				refs = append(refs, strings.TrimPrefix(key, driver+"|"))
			}
		}
	}
	return refs
}

// LoadPersisted restores modes and control locks from the database.
func (h *Hub) LoadPersisted(ctx context.Context) error {
	modes, err := h.Store.Modes(ctx)
	if err != nil {
		return err
	}
	locks, err := h.Store.SettingsWithPrefix(ctx, "control:")
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, auto := range modes {
		if _, ok := h.P().Nodes[id]; ok {
			h.modes[id] = auto
		}
	}
	for k, raw := range locks {
		var on bool
		if json.Unmarshal(raw, &on) == nil {
			if _, ok := h.control[strings.TrimPrefix(k, "control:")]; ok {
				h.control[strings.TrimPrefix(k, "control:")] = on
			}
		}
	}
	return nil
}

func (h *Hub) AddDriver(d drivers.Driver) {
	d.Watch(h.refsFor(d.Name()))
	h.mu.Lock()
	h.drivers[d.Name()] = d
	h.driverSince[d.Name()] = time.Now()
	started := h.runCtx != nil
	h.mu.Unlock()
	if started {
		h.startDriver(d)
	}
}

// startDriver runs a driver with its own cancel (controllers can be removed/replaced at runtime).
func (h *Hub) startDriver(d drivers.Driver) {
	h.mu.Lock()
	ctx, cancel := context.WithCancel(h.runCtx)
	if old := h.cancels[d.Name()]; old != nil {
		old()
	}
	h.cancels[d.Name()] = cancel
	h.mu.Unlock()
	name := d.Name()
	go d.Run(ctx, func(u drivers.Update) {
		if h.Driver(name) == d { // ignore late updates of a replaced driver
			h.apply(name, u)
		}
	}, func(on bool) {
		if h.Driver(name) == d {
			h.setDriverOnline(name, on)
		}
	})
}

// RemoveDriver stops a controller; its devices become unavailable.
func (h *Hub) RemoveDriver(name string) {
	h.mu.Lock()
	if c := h.cancels[name]; c != nil {
		c()
	}
	delete(h.cancels, name)
	delete(h.drivers, name)
	delete(h.driverOnline, name)
	delete(h.driverSince, name)
	var ids []string
	for id, n := range h.P().Nodes {
		if n.Driver == name {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.setState(id, drivers.Update{Value: "unavailable"})
	}
	h.Publish(Event{Type: "driver", Data: map[string]any{"name": name, "online": false, "removed": true}})
}

func (h *Hub) SetDriverTitle(name, title string) {
	h.mu.Lock()
	h.titles[name] = title
	h.mu.Unlock()
}

func (h *Hub) DriverTitle(name string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if t := h.titles[name]; t != "" {
		return t
	}
	return name
}

func (h *Hub) DriverTitles() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := map[string]string{}
	for k, v := range h.titles {
		out[k] = v
	}
	return out
}

func (h *Hub) Driver(name string) drivers.Driver {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.drivers[name]
}

func (h *Hub) Start(ctx context.Context) {
	h.mu.Lock()
	h.runCtx = ctx
	ds := make([]drivers.Driver, 0, len(h.drivers))
	for _, d := range h.drivers {
		ds = append(ds, d)
	}
	h.mu.Unlock()
	for _, d := range ds {
		h.startDriver(d)
	}
	go h.runtimeLoop(ctx)
}

// ---------------------------------------------------------------- pub/sub

func (h *Hub) Subscribe() chan Event {
	ch := make(chan Event, 512)
	h.subsMu.Lock()
	h.subs[ch] = struct{}{}
	h.subsMu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(ch chan Event) {
	h.subsMu.Lock()
	delete(h.subs, ch)
	h.subsMu.Unlock()
}

func (h *Hub) Publish(e Event) {
	h.subsMu.Lock()
	defer h.subsMu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default: // slow client: drop, it will resync on reconnect
		}
	}
}

// ---------------------------------------------------------------- state

func (h *Hub) apply(driver string, u drivers.Update) {
	key := driver + "|" + u.Ref
	h.mu.Lock()
	cids := h.composite[key]
	ids := h.byRef[key]
	if len(cids) > 0 {
		h.refVals[key] = u.Value
	}
	h.mu.Unlock()
	p := h.P()
	if len(cids) > 0 {
		for _, id := range cids {
			n := p.Nodes[id]
			if n == nil {
				continue
			}
			parts := make([]string, len(n.StateRefs))
			avail := true
			h.mu.RLock()
			for i, r := range n.StateRefs {
				parts[i] = h.refVals[driver+"|"+r]
				if parts[i] == "" || parts[i] == "unavailable" {
					avail = false
				}
			}
			h.mu.RUnlock()
			v, ok := n.StateMap[strings.Join(parts, ",")]
			if !ok {
				v = "нестандартно"
			}
			if !avail {
				v = "unavailable"
			}
			h.setState(id, drivers.Update{Ref: u.Ref, Value: v, Available: avail, Attrs: map[string]any{"relays": strings.Join(parts, ",")}})
		}
	}
	for _, id := range ids {
		if n := p.Nodes[id]; n != nil && n.Kind == "preset" { // on = the selector is at this button's option
			pu := u
			if u.Available && u.Value != "unavailable" {
				pu.Value = map[bool]string{true: "on", false: "off"}[optEq(u.Value, n.Option)]
			}
			pu.Num = nil
			h.setState(id, pu)
			continue
		}
		if n := p.Nodes[id]; n != nil && n.Invert {
			iu := u
			switch strings.ToLower(u.Value) {
			case "on":
				iu.Value = "off"
			case "off":
				iu.Value = "on"
			}
			h.setState(id, iu)
			continue
		}
		h.setState(id, u)
	}
}

func (h *Hub) setState(id string, u drivers.Update) {
	now := time.Now()
	h.mu.Lock()
	st := h.states[id]
	if st == nil { // node removed by a plant swap meanwhile
		h.mu.Unlock()
		return
	}
	prev := *st
	changed := st.Value != u.Value || !numEq(st.Num, u.Num) || st.Available != u.Available
	st.Value, st.Num, st.Available, st.Updated = u.Value, u.Num, u.Available, now
	attrsChanged := false
	if u.Attrs != nil {
		attrsChanged = !reflect.DeepEqual(st.Attrs, u.Attrs)
		st.Attrs = u.Attrs
	}
	// Changed = time of a real transition between known values. The first value after
	// start-up or after a link loss is not a transition: otherwise regulators' minimum
	// on/off times would block every relay for minutes after each SCADA restart.
	realValue := func(v string) bool { return v != "unknown" && v != "unavailable" && v != "" }
	if changed && st.Value != prev.Value && realValue(prev.Value) && realValue(u.Value) {
		st.Changed = now
	}
	snap := *st
	h.mu.Unlock()

	if !changed {
		if attrsChanged { // e.g. a dimmer's brightness / white temperature: show it, nothing to log
			h.Publish(Event{Type: "state", Data: map[string]any{"id": id, "state": snap}})
		}
		return
	}
	if n := h.P().Nodes[id]; n != nil && isOn(n.Kind, u.Value) && !isOn(n.Kind, prev.Value) && prev.Value != "unknown" {
		h.rtMu.Lock()
		h.rtStarts[id]++
		h.rtMu.Unlock()
	}
	if h.Store != nil {
		h.Store.LogState(now, id, u.Value, u.Num)
	}
	if n := h.P().Nodes[id]; n != nil && len(n.Dimmers) > 0 && u.Value == "on" && prev.Value != "on" {
		go h.wakeDimmers(id) // the line powering dimmers went on: get them seen at once
	}
	h.Publish(Event{Type: "state", Data: map[string]any{"id": id, "state": snap}})
}

// optEq compares selector options, numerically when both are numbers ("15.00" == "15").
func optEq(a, b string) bool {
	x, e1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	y, e2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if e1 == nil && e2 == nil {
		return x == y
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

func numEq(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func isOn(kind, v string) bool {
	switch kind {
	case "light", "relay", "fan", "valve", "vent", "preset", "power":
		return v == "on"
	case "climate":
		return v != "off" && v != "unavailable" && v != "unknown" && v != ""
	case "select": // multi-speed units (air curtain)
		return v == "Мин" || v == "Сред" || v == "Макс"
	}
	return false
}

func (h *Hub) setDriverOnline(name string, on bool) {
	h.mu.Lock()
	if _, ok := h.drivers[name]; !ok || h.driverOnline[name] == on {
		h.mu.Unlock()
		return
	}
	var was time.Time
	if on {
		was = h.driverLost[name] // a real loss of an established connection (not the first connect)
		delete(h.driverLost, name)
	} else if h.driverOnline[name] {
		h.driverLost[name] = time.Now()
	}
	h.driverOnline[name] = on
	h.driverSince[name] = time.Now()
	var actions []string // script buttons have no state of their own: available = their controller is online
	for id, n := range h.P().Nodes {
		if n.Kind == "action" && n.Driver == name {
			actions = append(actions, id)
		}
	}
	h.mu.Unlock()
	for _, id := range actions {
		if on {
			h.setState(id, drivers.Update{Value: "ready", Available: true})
		} else {
			h.setState(id, drivers.Update{Value: "unavailable"})
		}
	}
	h.log.Info("driver", "name", name, "online", on)
	h.Publish(Event{Type: "driver", Data: map[string]any{"name": name, "online": on}})
	if h.OnDriver != nil && (!on || !was.IsZero()) { // the first connect after a start is not news
		lost := was
		if !on {
			lost = time.Now()
		}
		go h.OnDriver(name, h.DriverTitle(name), on, lost)
	}
	// every break of a controller connection goes to the journal (short reboots never become alarms);
	// used by the voice «Сводка 24 часа»
	if on && !was.IsZero() {
		gap := time.Since(was).Round(time.Second)
		h.Journal(context.Background(), store.JournalEntry{Level: "warning", Category: "system", Source: "system", NodeID: "driver:" + name,
			Message: fmt.Sprintf("Контроллер «%s»: связь восстановлена, перерыв %s (с %s)", h.DriverTitle(name), ruDuration(gap), was.Format("15:04"))})
	}
}

func ruDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d с", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d мин", int(d.Minutes()))
	}
	return fmt.Sprintf("%d ч %d мин", int(d.Hours()), int(d.Minutes())%60)
}

type Snapshot struct {
	States  map[string]NodeState `json:"states"`
	Modes   map[string]bool      `json:"modes"`
	Control map[string]bool      `json:"control"`
	Drivers map[string]bool      `json:"drivers"`
}

func (h *Hub) Snapshot() Snapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s := Snapshot{States: map[string]NodeState{}, Modes: map[string]bool{}, Control: map[string]bool{}, Drivers: map[string]bool{}}
	for id, st := range h.states {
		s.States[id] = *st
	}
	for id := range h.P().Nodes {
		s.Modes[id] = h.modes[id]
	}
	for id, c := range h.control {
		s.Control[id] = c
	}
	for name := range h.drivers {
		s.Drivers[name] = h.driverOnline[name]
	}
	return s
}

func (h *Hub) State(id string) (NodeState, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	st, ok := h.states[id]
	if !ok {
		return NodeState{}, false
	}
	return *st, true
}

func (h *Hub) IsAuto(id string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.modes[id]
}

func (h *Hub) ControlEnabled(segment string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.control[segment]
}

func (h *Hub) DriverStatus() (map[string]bool, map[string]time.Time) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	on, since := map[string]bool{}, map[string]time.Time{}
	for n := range h.drivers {
		on[n], since[n] = h.driverOnline[n], h.driverSince[n]
	}
	return on, since
}

// ---------------------------------------------------------------- commands

func (h *Hub) Command(ctx context.Context, a Actor, nodeID string, c drivers.Command) error {
	n := h.P().Nodes[nodeID]
	if n == nil {
		return ErrUnknownNode
	}
	if n.ReadOnly() {
		return ErrReadOnly
	}
	// the interlock may switch a unit off even in a «только наблюдение» segment
	if !h.ControlEnabled(n.Segment) && !a.Unlocked && !(a.Source == "interlock" && c.Action == "off") {
		return ErrLocked
	}
	if (a.Source == "ui" || a.Source == "telegram" || a.Source == "voice" || a.Source == "widget") && h.IsAuto(nodeID) {
		// Administrators/operators may raise ventilation speed presets (30/40/50 Hz) even while in Auto.
		if !(n.Kind == "preset" && isOperatorRole(a.Role)) {
			return ErrAutoMode
		}
	}
	if h.CommandGuard != nil {
		if err := h.CommandGuard(n, &c); err != nil {
			h.journal(ctx, store.JournalEntry{Level: "warning", Category: "command", Username: a.User, Source: a.Source, NodeID: nodeID,
				Location: n.Location, Message: fmt.Sprintf("%s: %s (%v) — отклонено: %v", n.Name, actionRU(c.Action), c.Value, err)})
			return err
		}
	}
	h.mu.RLock()
	d := h.drivers[n.Driver]
	online := h.driverOnline[n.Driver]
	h.mu.RUnlock()
	if d == nil || !online {
		h.journal(ctx, store.JournalEntry{Level: "error", Category: "command", Username: a.User, Source: a.Source, NodeID: nodeID,
			Location: n.Location, Message: fmt.Sprintf("%s: %s — отклонено, нет связи с %s", n.Name, actionRU(c.Action), n.Driver)})
		return ErrOffline
	}
	t := drivers.Target{Kind: n.Kind, Ref: n.Ref, Actions: n.Actions}
	if n.Kind == "preset" { // speed button: "on" selects its option (e.g. VFD frequency) on the shared selector
		if c.Action != "on" {
			return fmt.Errorf("%w: скорость выбирается другой кнопкой скорости", ErrReadOnly)
		}
		t.Kind, c = "select", drivers.Command{Action: "select", Value: n.Option}
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := d.Command(cctx, t, c)
	people := a.Source == "ui" || a.Source == "telegram" || a.Source == "voice" || a.Source == "widget"
	if err == nil && people && n.Kind == "climate" && h.ACSetpoint != nil &&
		(c.Action == "on" || (c.Action == "set_hvac_mode" && fmt.Sprint(c.Value) != "off")) {
		if sp, ok := h.ACSetpoint(nodeID); ok {
			if e := d.Command(cctx, t, drivers.Command{Action: "set_temperature", Value: sp}); e == nil {
				defer func() {
					h.journal(ctx, store.JournalEntry{Category: "command", Source: a.Source, Username: a.User, NodeID: nodeID, Location: n.Location,
						Message: fmt.Sprintf("%s: уставка %g° (как в разделе)", n.Name, sp)})
				}()
			}
		}
	}
	cancel()

	data, _ := json.Marshal(c)
	e := store.JournalEntry{Category: "command", Username: a.User, Source: a.Source, NodeID: nodeID, Location: n.Location, Data: data,
		Message: fmt.Sprintf("%s: %s", n.Name, actionRU(c.Action))}
	if c.Value != nil {
		e.Message += fmt.Sprintf(" (%v)", c.Value)
	}
	if err != nil {
		e.Level = "error"
		e.Message += " — ошибка: " + err.Error()
	} else if a.Source == "ui" || a.Source == "telegram" || a.Source == "voice" || a.Source == "widget" {
		h.mu.Lock()
		if h.manualAt == nil {
			h.manualAt = map[string]time.Time{}
		}
		h.manualAt[nodeID] = time.Now()
		h.mu.Unlock()
	}
	h.journal(ctx, e)
	return err
}

// ManualAt: when a person last commanded the node (zero if never since start).
func (h *Hub) ManualAt(nodeID string) time.Time {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.manualAt[nodeID]
}

func isOperatorRole(role string) bool {
	return role == "admin" || role == "building_admin" || role == "location_admin" || role == "operator"
}

func actionRU(a string) string {
	if s, ok := map[string]string{"on": "включить", "off": "выключить", "toggle": "переключить", "open": "открыть",
		"close": "закрыть", "stop": "стоп", "up": "вверх", "down": "вниз", "set_temperature": "уставка",
		"set_hvac_mode": "режим", "set_speed": "скорость", "select": "выбрать", "set_brightness": "яркость, %",
		"set_color_temp": "теплота, K"}[a]; ok {
		return s
	}
	return a
}

// SetModes switches nodes between auto (true) and manual (false).
func (h *Hub) SetModes(ctx context.Context, a Actor, ids []string, auto bool, scope string) error {
	var valid []string
	for _, id := range ids {
		if n := h.P().Nodes[id]; n != nil && !n.ReadOnly() {
			valid = append(valid, id)
		}
	}
	if len(valid) == 0 {
		return ErrUnknownNode
	}
	if err := h.Store.SetModes(ctx, valid, auto, a.User); err != nil {
		return err
	}
	h.mu.Lock()
	for _, id := range valid {
		h.modes[id] = auto
	}
	h.mu.Unlock()
	mode := "ручной"
	if auto {
		mode = "автомат"
	}
	h.journal(ctx, store.JournalEntry{Category: "mode", Username: a.User, Source: a.Source, Location: h.P().Nodes[valid[0]].Location,
		NodeID:  map[bool]string{true: valid[0], false: ""}[len(valid) == 1],
		Message: fmt.Sprintf("Режим «%s»: %s (%d узл.)", mode, scope, len(valid))})
	h.Publish(Event{Type: "mode", Data: map[string]any{"ids": valid, "auto": auto}})
	if auto && h.OnAutoEnabled != nil {
		go h.OnAutoEnabled(valid)
	}
	return nil
}

func (h *Hub) SetControl(ctx context.Context, a Actor, segment string, enabled bool) error {
	s := h.P().Segments[segment]
	if s == nil {
		return ErrUnknownNode
	}
	if err := h.Store.SetSetting(ctx, "control:"+segment, enabled, a.User); err != nil {
		return err
	}
	h.mu.Lock()
	h.control[segment] = enabled
	h.mu.Unlock()
	state := "заблокировано"
	if enabled {
		state = "разрешено"
	}
	h.journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source, Location: s.Location,
		Message: fmt.Sprintf("Управление сегментом «%s / %s»: %s", h.P().Locations[s.Location].Name, s.Name, state)})
	h.Publish(Event{Type: "control", Data: map[string]any{"segment": segment, "enabled": enabled}})
	return nil
}

func (h *Hub) journal(ctx context.Context, e store.JournalEntry) {
	if h.Store == nil {
		return
	}
	saved, err := h.Store.Journal(context.WithoutCancel(ctx), e)
	if err != nil {
		h.log.Error("journal", "err", err)
		return
	}
	h.Publish(Event{Type: "journal", Data: saved})
}

// Journal is exported for other packages (auth, alarms, scheduler).
func (h *Hub) Journal(ctx context.Context, e store.JournalEntry) { h.journal(ctx, e) }

// ---------------------------------------------------------------- runtime (наработка)

func (h *Hub) runtimeLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			h.flushRuntime(time.Now())
			return
		case now := <-t.C:
			h.flushRuntime(now)
		}
	}
}

func (h *Hub) flushRuntime(now time.Time) {
	h.rtMu.Lock()
	elapsed := now.Sub(h.rtLast)
	h.rtLast = now
	starts := h.rtStarts
	h.rtStarts = map[string]int{}
	h.rtMu.Unlock()
	if elapsed > 3*time.Minute { // clock jump / suspended process: do not invent hours
		elapsed = time.Minute
	}
	var deltas []store.RuntimeDelta
	h.mu.RLock()
	for id, n := range h.P().Nodes {
		st := h.states[id]
		if n.NoRuntime || n.Hidden || st == nil {
			continue
		}
		on := isOn(n.Kind, st.Value)
		if !on && starts[id] == 0 {
			continue
		}
		d := store.RuntimeDelta{NodeID: id, Location: n.Location, System: n.System, Kind: n.Kind, Starts: starts[id]}
		if on {
			d.Seconds = int64(elapsed.Seconds())
		}
		deltas = append(deltas, d)
	}
	h.mu.RUnlock()
	if len(deltas) == 0 || h.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := h.Store.AddRuntime(ctx, now, deltas); err != nil {
		h.log.Error("runtime", "err", err)
	}
}
