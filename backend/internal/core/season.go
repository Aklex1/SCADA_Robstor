package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
	"scada/internal/store"
)

// Heating season: «отопление идёт» by the ITP supply temperature (fallback — street temperature),
// and the interlock «блокировать охлаждение во время отопительного сезона» for chosen air conditioners:
// cooling commands from any source are refused, and a unit found cooling (remote control, HA) is switched off.

const seasonKey = "heating:season"

// the last decision survives restarts: right after a start the sensors are not in yet
const seasonStateKey = "heating:season_state"

type seasonSaved struct {
	Active bool      `json:"active"`
	Since  time.Time `json:"since"`
}

var ErrCoolBlocked = errors.New("Установлен запрет охлаждения во время работы отопления. Начало отопительного сезона — на вкладке ИТП")

// cooling-capable modes: «авто» and «осушение» of the unit can cool too
var coolModes = []string{"cool", "heat_cool", "auto", "dry"}

type SeasonParams struct {
	Mode        string   `json:"mode"`         // auto | on | off (forced by the admin)
	Source      string   `json:"source"`       // node: ITP supply temperature
	OnAbove     float64  `json:"on_above"`     // supply ≥ → heating
	OffBelow    float64  `json:"off_below"`    // supply ≤ → no heating
	DelayMin    float64  `json:"delay_min"`    // the condition must hold so long
	StreetBelow float64  `json:"street_below"` // fallback when the supply is unknown: street < → heating
	Block       []string `json:"block"`        // air conditioners with the interlock
}

type SeasonStatus struct {
	Active bool         `json:"active"`
	Reason string       `json:"reason"`
	Since  time.Time    `json:"since"`
	Supply *float64     `json:"supply,omitempty"`
	Street *float64     `json:"street,omitempty"`
	Params SeasonParams `json:"params"`
}

type Season struct {
	hub *Hub
	log *slog.Logger

	mu       sync.RWMutex
	p        SeasonParams
	st       SeasonStatus
	init     bool
	pending  time.Time // since when the opposite condition holds
	lastKick map[string]time.Time
	started  time.Time
}

func NewSeason(h *Hub, log *slog.Logger) *Season {
	s := &Season{hub: h, log: log, lastKick: map[string]time.Time{}, started: time.Now()}
	h.CommandGuard = s.guard
	h.CoolBlocked = s.coolBlocked
	return s
}

func (s *Season) defaults(p SeasonParams) SeasonParams {
	if p.Mode == "" {
		p.Mode = "auto"
	}
	if p.OnAbove == 0 {
		p.OnAbove = 40
	}
	if p.OffBelow == 0 {
		p.OffBelow = 30
	}
	if p.DelayMin == 0 {
		p.DelayMin = 15
	}
	if p.StreetBelow == 0 {
		p.StreetBelow = 8
	}
	if p.Source == "" { // first heating circuit supply of the ITP regulator
		for _, seg := range s.hub.P().Segments {
			if seg.Device != nil && seg.Device.Type == "trm1032m" {
				if n := s.hub.P().Nodes[seg.FullID+".c1_t"]; n != nil {
					p.Source = n.FullID
				}
			}
		}
	}
	return p
}

func (s *Season) load(ctx context.Context) {
	var p SeasonParams
	_, _ = s.hub.Store.GetSetting(ctx, seasonKey, &p)
	var saved seasonSaved
	found, _ := s.hub.Store.GetSetting(ctx, seasonStateKey, &saved)
	s.mu.Lock()
	s.p = s.defaults(p)
	if found {
		s.st.Active, s.st.Since = saved.Active, saved.Since
		s.st.Reason = "сохранённое состояние (ждём данные после запуска)"
	}
	s.mu.Unlock()
}

func (s *Season) Run(ctx context.Context) {
	s.load(ctx)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Season) Status() SeasonStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.st
	st.Params = s.p
	st.Params.Block = slices.Clone(s.p.Block)
	return st
}

func (s *Season) Blocked(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Contains(s.p.Block, id)
}

// SaveParams: thresholds / forced mode (the block list is kept).
func (s *Season) SaveParams(ctx context.Context, a Actor, p SeasonParams) error {
	if p.Mode != "auto" && p.Mode != "on" && p.Mode != "off" {
		return errors.New("режим: auto, on или off")
	}
	if p.OnAbove <= p.OffBelow {
		return errors.New("порог «отопление идёт» должен быть выше порога «отопления нет»")
	}
	if p.DelayMin < 1 || p.DelayMin > 240 {
		return errors.New("задержка 1…240 мин")
	}
	if p.Source != "" && s.hub.P().Nodes[p.Source] == nil {
		return errors.New("неизвестный датчик подачи")
	}
	s.mu.Lock()
	p.Block = s.p.Block
	s.p = s.defaults(p)
	saved := s.p
	s.mu.Unlock()
	if err := s.hub.Store.SetSetting(ctx, seasonKey, saved, a.User); err != nil {
		return err
	}
	s.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Отопительный сезон: режим %s, подача ≥ %g °C — идёт, ≤ %g °C — нет, задержка %g мин, без данных — улица < %g °C",
			map[string]string{"auto": "авто", "on": "принудительно «идёт»", "off": "принудительно «нет»"}[saved.Mode], saved.OnAbove, saved.OffBelow, saved.DelayMin, saved.StreetBelow)})
	s.tick(ctx)
	return nil
}

// SetBlock: the checkbox of an air conditioner.
func (s *Season) SetBlock(ctx context.Context, a Actor, id string, on bool) error {
	n := s.hub.P().Nodes[id]
	if n == nil || n.Kind != "climate" {
		return errors.New("блокировку охлаждения можно задать только кондиционеру")
	}
	s.mu.Lock()
	s.p.Block = slices.DeleteFunc(s.p.Block, func(x string) bool { return x == id })
	if on {
		s.p.Block = append(s.p.Block, id)
	}
	saved := s.p
	s.mu.Unlock()
	if err := s.hub.Store.SetSetting(ctx, seasonKey, saved, a.User); err != nil {
		return err
	}
	s.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source, NodeID: id, Location: n.Location,
		Message: fmt.Sprintf("%s: блокировка охлаждения в отопительный сезон %s", n.Name, map[bool]string{true: "включена", false: "выключена"}[on])})
	s.hub.Publish(Event{Type: "season", Data: s.Status()})
	s.tick(ctx)
	return nil
}

// reading: a numeric value we can trust now. Home Assistant reports a sensor only when its value changes,
// so a steady supply temperature may be hours old — what matters is that the sensor is available and its
// controller is online (HA marks a failed Modbus sensor unavailable; a lost controller is seen by the driver).
func (s *Season) reading(id string) (float64, bool) {
	st, ok := s.hub.State(id)
	if !ok || !st.Available || st.Num == nil {
		return 0, false
	}
	driver := ""
	if n := s.hub.P().Nodes[id]; n != nil {
		driver = n.Driver
	} else if id == StreetID && s.hub.P().StreetTemperature != nil {
		driver = s.hub.P().StreetTemperature.Driver
	}
	if driver != "" {
		if on, _ := s.hub.DriverStatus(); !on[driver] {
			return 0, false
		}
	}
	return *st.Num, true
}

func (s *Season) tick(ctx context.Context) {
	s.mu.Lock()
	p := s.p
	prev := s.st
	want, reason := prev.Active, prev.Reason
	immediate := !s.init // the first decision from real data applies at once
	waiting := false     // no data to decide on: keep the state, the first real decision is still to come
	var supply, street *float64
	if v, ok := s.reading(p.Source); ok && p.Source != "" {
		supply = &v
	}
	if v, ok := s.reading(StreetID); ok {
		street = &v
	}
	switch {
	case p.Mode == "on":
		want, reason, immediate = true, "задано вручную: отопление идёт", true
	case p.Mode == "off":
		want, reason, immediate = false, "задано вручную: отопления нет", true
	case supply != nil:
		switch {
		case *supply >= p.OnAbove:
			want, reason = true, fmt.Sprintf("подача ИТП %.0f °C ≥ %g °C", *supply, p.OnAbove)
		case *supply <= p.OffBelow:
			want, reason = false, fmt.Sprintf("подача ИТП %.0f °C ≤ %g °C", *supply, p.OffBelow)
		default:
			reason = fmt.Sprintf("подача ИТП %.0f °C — между порогами, без изменений", *supply)
		}
	case p.Source != "" && time.Since(s.started) < 2*time.Minute:
		// just started: the ITP supply has not come in yet — do not decide by the street meanwhile
		reason, waiting = "запуск: ждём данные ИТП, действует сохранённое состояние", true
	case street != nil:
		switch {
		case *street < p.StreetBelow:
			want, reason = true, fmt.Sprintf("нет данных ИТП; улица %.0f °C < %g °C", *street, p.StreetBelow)
		case *street > p.StreetBelow+1:
			want, reason = false, fmt.Sprintf("нет данных ИТП; улица %.0f °C", *street)
		default:
			reason = fmt.Sprintf("нет данных ИТП; улица %.0f °C — у порога, без изменений", *street)
		}
	default:
		reason, waiting = "нет данных ни ИТП, ни уличной температуры — без изменений", true
	}
	changed := false
	if waiting {
		want = prev.Active
	}
	if want == prev.Active {
		s.pending = time.Time{}
	} else if immediate {
		changed = true
	} else if s.pending.IsZero() {
		s.pending = time.Now()
	} else if time.Since(s.pending) >= time.Duration(p.DelayMin*float64(time.Minute)) {
		changed = true
	}
	if changed {
		s.st.Active, s.st.Since, s.pending = want, time.Now(), time.Time{}
	}
	s.st.Reason, s.st.Supply, s.st.Street = reason, supply, street
	if !s.pending.IsZero() {
		s.st.Reason += fmt.Sprintf(" (смена через %d мин)", int(p.DelayMin-time.Since(s.pending).Minutes()+0.99))
	}
	if !waiting {
		s.init = true
	}
	active, block := s.st.Active, slices.Clone(p.Block)
	since := s.st.Since
	s.mu.Unlock()

	if changed {
		_ = s.hub.Store.SetSetting(ctx, seasonStateKey, seasonSaved{Active: want, Since: since}, "system")
		msg := map[bool]string{true: "Отопительный сезон: отопление идёт — ", false: "Отопительный сезон: отопления нет — "}[want] + reason
		if len(block) > 0 {
			msg += map[bool]string{true: "; охлаждение заблокировано у кондиционеров с этой настройкой (" + fmt.Sprint(len(block)) + ")",
				false: "; блокировка охлаждения снята"}[want]
		}
		s.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "system", Source: "system", Message: msg})
		s.log.Info("heating season", "active", want, "reason", reason)
	}
	s.hub.Publish(Event{Type: "season", Data: s.Status()})
	if active {
		s.enforce(ctx, block)
	}
}

// enforce: a blocked unit found cooling (wall remote, HA, before the season began) is switched off.
func (s *Season) enforce(ctx context.Context, block []string) {
	for _, id := range block {
		st, ok := s.hub.State(id)
		if !ok || !st.Available || !slices.Contains(coolModes, st.Value) {
			continue
		}
		s.mu.Lock()
		recent := time.Since(s.lastKick[id]) < 2*time.Minute
		if !recent {
			s.lastKick[id] = time.Now()
		}
		s.mu.Unlock()
		if recent {
			continue
		}
		n := s.hub.P().Nodes[id]
		if n == nil {
			continue
		}
		err := s.hub.Command(ctx, Actor{User: "блокировка охлаждения", Role: "operator", Source: "interlock"}, id, drivers.Command{Action: "off"})
		lvl, msg := "warning", fmt.Sprintf("%s: работал в режиме «%s» в отопительный сезон — выключен (блокировка охлаждения)", n.Name, st.Value)
		if err != nil {
			lvl, msg = "error", fmt.Sprintf("%s: работает в режиме «%s» в отопительный сезон, выключить не удалось: %v", n.Name, st.Value, err)
		}
		s.hub.journal(ctx, store.JournalEntry{Level: lvl, Category: "command", Source: "interlock", NodeID: id, Location: n.Location, Message: msg})
	}
}

// guard: called by Hub.Command for every command. A blocked unit in the season can heat, ventilate, be switched off;
// «включить» becomes «нагрев» (the unit would resume its last mode, possibly cooling).
func (s *Season) guard(n *config.Node, c *drivers.Command) error {
	if n.Kind != "climate" || !s.Blocked(n.FullID) {
		return nil
	}
	s.mu.RLock()
	active := s.st.Active
	s.mu.RUnlock()
	if !active {
		return nil
	}
	switch c.Action {
	case "set_hvac_mode":
		if slices.Contains(coolModes, strings.ToLower(fmt.Sprint(c.Value))) {
			return ErrCoolBlocked
		}
	case "on", "toggle":
		*c = drivers.Command{Action: "set_hvac_mode", Value: "heat"}
	}
	return nil
}

func (s *Season) coolBlocked(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st.Active && slices.Contains(s.p.Block, id)
}

// MarshalJSON keeps nil slices as [] for the UI.
func (p SeasonParams) MarshalJSON() ([]byte, error) {
	type plain SeasonParams
	if p.Block == nil {
		p.Block = []string{}
	}
	return json.Marshal(plain(p))
}
