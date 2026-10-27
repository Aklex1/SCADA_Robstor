package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/config"
	"scada/internal/store"
)

// Devices: admin registry on top of plant.yaml. Every change is stored as an
// override, the plant snapshot is rebuilt and swapped in the hub (no restart).
type Devices struct {
	hub  *Hub
	path string
	mu   sync.Mutex // serializes edits
}

func NewDevices(h *Hub, plantPath string) *Devices { return &Devices{hub: h, path: plantPath} }

var validKinds = map[string]bool{"light": true, "relay": true, "fan": true, "valve": true, "vent": true,
	"cover": true, "climate": true, "sensor": true, "select": true, "action": true, "power": true}

var ErrBadRequest = errors.New("неверные параметры")

var validIcons = map[string]bool{"": true, "radiator": true, "trv": true, "floor": true}

// Load builds the initial snapshot (plant.yaml + overrides from the DB).
func (d *Devices) Load(ctx context.Context) (*config.Plant, error) {
	ovs, err := d.hub.Store.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	st, err := d.hub.Store.Structure(ctx)
	if err != nil {
		return nil, err
	}
	p, err := config.BuildWith(d.path, ovs, st)
	if err != nil {
		return nil, err
	}
	// controllers of segments chosen in the UI (ITP: Home Assistant or a Modbus TCP gateway)
	raw, err := d.hub.Store.SettingsWithPrefix(ctx, deviceSettingPrefix)
	if err == nil {
		for k, v := range raw {
			var b config.DeviceSpec
			if json.Unmarshal(v, &b) == nil {
				_ = config.ApplyDeviceBinding(p, strings.TrimPrefix(k, deviceSettingPrefix), b)
			}
		}
	}
	return p, nil
}

const deviceSettingPrefix = "device:"

// SetDeviceBinding: where the regulator of a segment is read from; the plant is rebuilt at once.
func (d *Devices) SetDeviceBinding(ctx context.Context, a Actor, segment string, b config.DeviceSpec) error {
	probe, err := d.Load(ctx)
	if err != nil {
		return err
	}
	if err := config.ApplyDeviceBinding(probe, segment, b); err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if err := d.hub.Store.SetSetting(ctx, deviceSettingPrefix+segment, b, a.User); err != nil {
		return err
	}
	return d.rebuild(ctx)
}

func (d *Devices) rebuild(ctx context.Context) error {
	p, err := d.Load(ctx)
	if err != nil {
		return err
	}
	d.hub.SetPlant(p)
	return nil
}

// override for an existing node reflecting its current effective settings
func overrideOf(n *config.Node) config.Override {
	return config.Override{FullID: n.FullID, Source: n.Source, Segment: n.Segment, Zone: n.Zone, Name: n.Name,
		Kind: n.Kind, Driver: n.Driver, Ref: n.Ref, Actions: n.Actions, Speed: n.Speed, Unit: n.Unit,
		Hidden: n.Hidden, Sort: n.Sort, Runtime: boolp(!n.NoRuntime), Alarm: n.Alarm, Icon: n.Icon}
}

func boolp(b bool) *bool { return &b }

func (d *Devices) journal(ctx context.Context, a Actor, loc, id, msg string) {
	d.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Location: loc, NodeID: id, Message: "Устройства: " + msg})
}

type DeviceSpec struct {
	Segment string            `json:"segment"`
	Zone    string            `json:"zone"`
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Driver  string            `json:"driver"`
	Ref     string            `json:"ref"`
	Actions map[string]string `json:"actions"`
	Speed   bool              `json:"speed"`
	Unit    string            `json:"unit"`
	Alarm   *config.AlarmSpec `json:"alarm"`
	Runtime *bool             `json:"runtime"`
	Hidden  *bool             `json:"hidden"`
	Icon    *string           `json:"icon"`
}

// Add creates a user device.
func (d *Devices) Add(ctx context.Context, a Actor, s DeviceSpec) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	seg := p.Segments[s.Segment]
	if seg == nil {
		return "", fmt.Errorf("%w: сегмент", ErrBadRequest)
	}
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" || !validKinds[s.Kind] || d.hub.Driver(s.Driver) == nil {
		return "", fmt.Errorf("%w: нужны название, тип и источник", ErrBadRequest)
	}
	if s.Ref == "" && len(s.Actions) == 0 {
		return "", fmt.Errorf("%w: не выбрано устройство источника", ErrBadRequest)
	}
	for _, n := range p.Nodes {
		if n.Driver == s.Driver && n.Ref == s.Ref && s.Ref != "" && s.Kind != "sensor" {
			return "", fmt.Errorf("это устройство уже есть в SCADA: %s", n.Name)
		}
	}
	// Modbus relay on the JetHub bus: ask the bridge to start polling it
	if addr, ok := strings.CutPrefix(s.Ref, "_raw/"); ok {
		n, err := strconv.Atoi(addr)
		if err != nil || n < 1 || n > 247 {
			return "", fmt.Errorf("%w: адрес Modbus 1…247", ErrBadRequest)
		}
		type rawAdder interface{ AddRaw(int) error }
		if ra, ok := d.hub.Driver(s.Driver).(rawAdder); ok {
			if err := ra.AddRaw(n); err != nil {
				return "", err
			}
		}
	}
	maxSort := 0
	for _, n := range seg.Nodes {
		if n.Sort > maxSort {
			maxSort = n.Sort
		}
	}
	id := s.Segment + ".u" + strconv.FormatInt(time.Now().UnixMilli()%1e10, 36)
	o := config.Override{FullID: id, Source: "user", Segment: s.Segment, Zone: strings.TrimSpace(s.Zone), Name: s.Name,
		Kind: s.Kind, Driver: s.Driver, Ref: s.Ref, Actions: s.Actions, Speed: s.Speed, Unit: s.Unit, Alarm: s.Alarm,
		Runtime: s.Runtime, Sort: maxSort + 10}
	if s.Icon != nil && *s.Icon != "" && validIcons[*s.Icon] {
		o.Icon = *s.Icon
	}
	if err := d.hub.Store.SaveOverride(ctx, o, a.User); err != nil {
		return "", err
	}
	if err := d.rebuild(ctx); err != nil {
		return "", err
	}
	d.journal(ctx, a, seg.Location, id, fmt.Sprintf("добавлено «%s» (%s, %s %s) в «%s»", s.Name, s.Kind, s.Driver, s.Ref, seg.Name))
	return id, nil
}

// Update edits name / zone / segment / alarm / runtime / hidden of any device.
func (d *Devices) Update(ctx context.Context, a Actor, id string, s DeviceSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	n := p.Nodes[id]
	if n == nil {
		return ErrUnknownNode
	}
	o := overrideOf(n)
	var changes []string
	if v := strings.TrimSpace(s.Name); v != "" && v != n.Name {
		o.Name = v
		changes = append(changes, "название «"+v+"»")
	}
	if s.Segment != "" && s.Segment != n.Segment {
		if err := d.checkMove(p, n, s.Segment); err != nil {
			return err
		}
		o.Segment = s.Segment
		changes = append(changes, "сегмент «"+p.Segments[s.Segment].Name+"»")
	}
	if strings.TrimSpace(s.Zone) != n.Zone {
		o.Zone = strings.TrimSpace(s.Zone)
		changes = append(changes, "зона «"+o.Zone+"»")
	}
	if n.Source == "user" && s.Kind != "" && validKinds[s.Kind] && s.Kind != n.Kind {
		o.Kind = s.Kind
		changes = append(changes, "тип "+s.Kind)
	}
	if s.Alarm != nil {
		o.Alarm = s.Alarm
		changes = append(changes, "аварийное правило")
	}
	if s.Runtime != nil {
		o.Runtime = s.Runtime
	}
	if s.Icon != nil && *s.Icon != n.Icon && validIcons[*s.Icon] {
		o.Icon = *s.Icon
		if o.Icon == "" {
			o.Icon = "auto"
		}
		changes = append(changes, "иконка "+map[string]string{"": "по типу", "radiator": "радиатор", "trv": "термоголовка", "floor": "тёплый пол"}[*s.Icon])
	}
	if s.Hidden != nil && *s.Hidden != n.Hidden {
		o.Hidden = *s.Hidden
		changes = append(changes, map[bool]string{true: "скрыто", false: "показано"}[o.Hidden])
	}
	if len(changes) == 0 && s.Runtime == nil {
		return nil
	}
	if err := d.hub.Store.SaveOverride(ctx, o, a.User); err != nil {
		return err
	}
	if err := d.rebuild(ctx); err != nil {
		return err
	}
	d.journal(ctx, a, n.Location, id, fmt.Sprintf("«%s»: %s", n.Name, strings.Join(changes, ", ")))
	return nil
}

// Delete: devices are soft-deleted (history kept, can be restored).
func (d *Devices) Delete(ctx context.Context, a Actor, id string, deleted bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var o config.Override
	var name, loc string
	if n := d.hub.P().Nodes[id]; n != nil {
		o, name, loc = overrideOf(n), n.Name, n.Location
	} else {
		ovs, err := d.hub.Store.Overrides(ctx)
		if err != nil {
			return err
		}
		for _, x := range ovs {
			if x.FullID == id {
				o, name = x, x.Name
			}
		}
		if o.FullID == "" {
			return ErrUnknownNode
		}
	}
	o.Deleted = deleted
	if err := d.hub.Store.SaveOverride(ctx, o, a.User); err != nil {
		return err
	}
	if err := d.rebuild(ctx); err != nil {
		return err
	}
	d.journal(ctx, a, loc, id, fmt.Sprintf("«%s» %s", name, map[bool]string{true: "удалено", false: "восстановлено"}[deleted]))
	return nil
}

func (d *Devices) Deleted(ctx context.Context) ([]config.Override, error) {
	ovs, err := d.hub.Store.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	var out []config.Override
	for _, o := range ovs {
		if o.Deleted {
			out = append(out, o)
		}
	}
	return out, nil
}

func (d *Devices) checkMove(p *config.Plant, n *config.Node, target string) error {
	to := p.Segments[target]
	from := p.Segments[n.Segment]
	if to == nil {
		return fmt.Errorf("%w: сегмент", ErrBadRequest)
	}
	if to.Location != n.Location {
		return fmt.Errorf("перемещать можно только внутри локации")
	}
	_ = from // automations bind devices by id: moving between segments is safe
	return nil
}

// Move places a device into segment/zone before another device (or at the end) and renumbers the zone.
func (d *Devices) Move(ctx context.Context, a Actor, id, segment, zone, before string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	n := p.Nodes[id]
	if n == nil {
		return ErrUnknownNode
	}
	if segment == "" {
		segment = n.Segment
	}
	if segment != n.Segment {
		if err := d.checkMove(p, n, segment); err != nil {
			return err
		}
	}
	seg := p.Segments[segment]
	// ordered list of the target segment without the moved node
	var list []*config.Node
	for _, x := range seg.Nodes {
		if x.FullID != id {
			list = append(list, x)
		}
	}
	pos := len(list)
	if before != "" {
		for i, x := range list {
			if x.FullID == before {
				pos = i
				break
			}
		}
	} else { // end of the zone: after the last node of that zone
		for i, x := range list {
			if x.Zone == zone {
				pos = i + 1
			}
		}
	}
	moved := *n
	moved.Zone, moved.Segment = zone, segment
	list = append(list[:pos], append([]*config.Node{&moved}, list[pos:]...)...)
	for i, x := range list {
		o := overrideOf(x)
		o.Sort = (i + 1) * 10
		if x.FullID == id {
			o.Segment, o.Zone = segment, zone
		}
		if o.Sort == x.Sort && x.FullID != id {
			continue // unchanged
		}
		if err := d.hub.Store.SaveOverride(ctx, o, a.User); err != nil {
			return err
		}
	}
	if err := d.rebuild(ctx); err != nil {
		return err
	}
	where := seg.Name
	if zone != "" {
		where += " / " + zone
	}
	d.journal(ctx, a, n.Location, id, fmt.Sprintf("«%s» перемещено: %s", n.Name, where))
	return nil
}

// ---------------------------------------------------------------- layouts

type Layout struct {
	Size   string `json:"size"`   // s | m | l
	Preset string `json:"preset"` // auto | compact | rows | columns
}

func (d *Devices) Layouts(ctx context.Context) map[string]Layout {
	out := map[string]Layout{}
	raw, err := d.hub.Store.SettingsWithPrefix(ctx, "layout:")
	if err != nil {
		return out
	}
	for k, v := range raw {
		var l Layout
		if json.Unmarshal(v, &l) == nil {
			out[strings.TrimPrefix(k, "layout:")] = l
		}
	}
	return out
}

func (d *Devices) SetLayout(ctx context.Context, a Actor, segment string, l Layout) error {
	seg := d.hub.P().Segments[segment]
	if seg == nil {
		return ErrUnknownNode
	}
	if !map[string]bool{"s": true, "m": true, "l": true}[l.Size] || !map[string]bool{"auto": true, "compact": true, "rows": true, "columns": true}[l.Preset] {
		return ErrBadRequest
	}
	if err := d.hub.Store.SetSetting(ctx, "layout:"+segment, l, a.User); err != nil {
		return err
	}
	d.hub.Publish(Event{Type: "layout", Data: map[string]any{"segment": segment, "layout": l}})
	return nil
}
