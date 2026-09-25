package core

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"scada/internal/config"
)

// Building structure editing (admin): floors, locations inside floors, segments inside locations.
// Stored as config.StructOverride; the plant snapshot is rebuilt and swapped (no restart).
// Containers can be deleted only when empty (devices moved or deleted first).

var Systems = map[string]string{"lighting": "Освещение", "heating": "Отопление", "hvac": "Климат",
	"ventilation": "Вентиляция", "curtains": "Шторы", "equipment": "Оборудование"}

var idRe = regexp.MustCompile(`[^a-z0-9_]+`)

// translit keeps ids readable for Cyrillic names.
var translit = strings.NewReplacer("а", "a", "б", "b", "в", "v", "г", "g", "д", "d", "е", "e", "ё", "e", "ж", "zh", "з", "z",
	"и", "i", "й", "y", "к", "k", "л", "l", "м", "m", "н", "n", "о", "o", "п", "p", "р", "r", "с", "s", "т", "t", "у", "u",
	"ф", "f", "х", "h", "ц", "c", "ч", "ch", "ш", "sh", "щ", "sch", "ъ", "", "ы", "y", "ь", "", "э", "e", "ю", "yu", "я", "ya", " ", "_")

func slug(name string) string {
	s := idRe.ReplaceAllString(translit.Replace(strings.ToLower(strings.TrimSpace(name))), "_")
	s = strings.Trim(s, "_")
	if len(s) > 24 {
		s = s[:24]
	}
	if s == "" {
		s = "x" + strconv.FormatInt(time.Now().UnixMilli()%1e8, 36)
	}
	return s
}

// current effective override of an existing structure item (for rename/move/sort/delete)
func (d *Devices) structOf(p *config.Plant, kind, id string) (config.StructOverride, bool) {
	saved, _ := d.hub.Store.Structure(context.Background())
	src := "yaml"
	for _, o := range saved {
		if o.Kind == kind && o.ID == id {
			src = o.Source
		}
	}
	switch kind {
	case "floor":
		for _, f := range p.Floors {
			if f.ID == id {
				return config.StructOverride{Kind: kind, ID: id, Source: src, Name: f.Name, Sort: f.Sort}, true
			}
		}
	case "location":
		if l := p.Locations[id]; l != nil {
			return config.StructOverride{Kind: kind, ID: id, Source: src, Parent: l.Floor, Name: l.Name, Sort: l.Sort}, true
		}
	case "segment":
		if s := p.Segments[id]; s != nil {
			return config.StructOverride{Kind: kind, ID: id, Source: src, Parent: s.Location, Name: s.Name, System: s.System, Sort: s.Sort}, true
		}
	}
	return config.StructOverride{}, false
}

type StructSpec struct {
	Kind   string `json:"kind"`
	Parent string `json:"parent"`
	Name   string `json:"name"`
	System string `json:"system"`
	ID     string `json:"id"` // optional for new floors (e.g. "2")
}

func (d *Devices) AddStructure(ctx context.Context, a Actor, s StructSpec) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		return "", fmt.Errorf("%w: нужно название", ErrBadRequest)
	}
	o := config.StructOverride{Kind: s.Kind, Source: "user", Name: s.Name}
	switch s.Kind {
	case "floor":
		o.ID = strings.TrimSpace(s.ID)
		if o.ID == "" {
			o.ID = slug(s.Name)
		}
		o.ID = idRe.ReplaceAllString(strings.ToLower(o.ID), "_")
		for _, f := range p.Floors {
			if f.ID == o.ID {
				return "", fmt.Errorf("этаж с ID «%s» уже есть", o.ID)
			}
			o.Sort = max(o.Sort, f.Sort+10)
		}
	case "location":
		var fl *config.Floor
		for _, f := range p.Floors {
			if f.ID == s.Parent {
				fl = f
			}
		}
		if fl == nil {
			return "", fmt.Errorf("%w: этаж", ErrBadRequest)
		}
		o.Parent = fl.ID
		o.ID = slug(s.Name)
		for base, i := o.ID, 2; p.Locations[o.ID] != nil; i++ {
			o.ID = fmt.Sprintf("%s_%d", base, i)
		}
		for _, l := range fl.Locations {
			o.Sort = max(o.Sort, l.Sort+10)
		}
	case "segment":
		l := p.Locations[s.Parent]
		if l == nil {
			return "", fmt.Errorf("%w: локация", ErrBadRequest)
		}
		if _, ok := Systems[s.System]; !ok {
			return "", fmt.Errorf("%w: система", ErrBadRequest)
		}
		o.Parent, o.System = l.ID, s.System
		seg := slug(s.Name)
		o.ID = l.ID + "." + seg
		for i := 2; p.Segments[o.ID] != nil; i++ {
			o.ID = fmt.Sprintf("%s.%s_%d", l.ID, seg, i)
		}
		for _, x := range l.Segments {
			o.Sort = max(o.Sort, x.Sort+10)
		}
	default:
		return "", ErrBadRequest
	}
	if o.Sort == 0 {
		o.Sort = 10
	}
	if err := d.hub.Store.SaveStructure(ctx, o, a.User); err != nil {
		return "", err
	}
	if err := d.rebuild(ctx); err != nil {
		return "", err
	}
	d.journal(ctx, a, map[bool]string{true: o.ID, false: o.Parent}[s.Kind == "location"], "",
		fmt.Sprintf("добавлен %s «%s»", map[string]string{"floor": "этаж", "location": "локация", "segment": "сегмент"}[s.Kind], s.Name))
	return o.ID, nil
}

// UpdateStructure: rename, change system (segment), move location to another floor, reorder (dir = -1 up / +1 down).
func (d *Devices) UpdateStructure(ctx context.Context, a Actor, kind, id string, s StructSpec, dir int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	o, ok := d.structOf(p, kind, id)
	if !ok {
		return ErrUnknownNode
	}
	var changes []string
	if v := strings.TrimSpace(s.Name); v != "" && v != o.Name {
		o.Name = v
		changes = append(changes, "название «"+v+"»")
	}
	if kind == "segment" && s.System != "" && s.System != o.System {
		if _, ok := Systems[s.System]; !ok {
			return fmt.Errorf("%w: система", ErrBadRequest)
		}
		o.System = s.System
		changes = append(changes, "система "+Systems[s.System])
	}
	if kind == "location" && s.Parent != "" && s.Parent != o.Parent {
		found := false
		for _, f := range p.Floors {
			found = found || f.ID == s.Parent
		}
		if !found {
			return fmt.Errorf("%w: этаж", ErrBadRequest)
		}
		o.Parent = s.Parent
		o.Sort = 10000 // at the end of the new floor
		changes = append(changes, "перенесена на этаж "+s.Parent)
	}
	var save []config.StructOverride
	if dir != 0 { // move by dir positions among siblings (±1 = swap with the neighbour; drag & drop = any)
		sib := d.siblings(p, kind, o.Parent)
		for i, x := range sib {
			if x.ID == id {
				j := min(max(i+dir, 0), len(sib)-1)
				if j == i {
					return nil
				}
				moved := sib[i]
				rest := append(append([]config.StructOverride{}, sib[:i]...), sib[i+1:]...)
				sib = append(append(append([]config.StructOverride{}, rest[:j]...), moved), rest[j:]...)
				for k := range sib { // normalize order
					sib[k].Sort = (k + 1) * 10
					if sib[k].ID == id {
						sib[k].Name, sib[k].System, sib[k].Parent = o.Name, o.System, o.Parent
					}
					save = append(save, sib[k])
				}
				changes = append(changes, fmt.Sprintf("позиция %d", j+1))
				break
			}
		}
	} else {
		save = append(save, o)
	}
	if len(changes) == 0 {
		return nil
	}
	for _, x := range save {
		if err := d.hub.Store.SaveStructure(ctx, x, a.User); err != nil {
			return err
		}
	}
	if err := d.rebuild(ctx); err != nil {
		return err
	}
	d.journal(ctx, a, "", "", fmt.Sprintf("%s «%s»: %s", map[string]string{"floor": "этаж", "location": "локация", "segment": "сегмент"}[kind],
		o.Name, strings.Join(changes, ", ")))
	return nil
}

func (d *Devices) siblings(p *config.Plant, kind, parent string) []config.StructOverride {
	var out []config.StructOverride
	switch kind {
	case "floor":
		for _, f := range p.Floors {
			o, _ := d.structOf(p, "floor", f.ID)
			out = append(out, o)
		}
	case "location":
		for _, f := range p.Floors {
			if f.ID == parent {
				for _, l := range f.Locations {
					o, _ := d.structOf(p, "location", l.ID)
					out = append(out, o)
				}
			}
		}
	case "segment":
		if l := p.Locations[parent]; l != nil {
			for _, s := range l.Segments {
				o, _ := d.structOf(p, "segment", s.FullID)
				out = append(out, o)
			}
		}
	}
	return out
}

// DeleteStructure removes an EMPTY floor / location / segment.
func (d *Devices) DeleteStructure(ctx context.Context, a Actor, kind, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.hub.P()
	o, ok := d.structOf(p, kind, id)
	if !ok {
		return ErrUnknownNode
	}
	count := 0
	switch kind {
	case "floor":
		for _, f := range p.Floors {
			if f.ID == id {
				count = len(f.Locations)
			}
		}
		if count > 0 {
			return fmt.Errorf("на этаже есть локации (%d) — сначала удалите или перенесите их", count)
		}
		if len(p.Floors) == 1 {
			return fmt.Errorf("нельзя удалить единственный этаж")
		}
	case "location":
		for _, s := range p.Locations[id].Segments {
			count += len(s.Nodes)
		}
		if count > 0 {
			return fmt.Errorf("в локации есть устройства (%d) — сначала перенесите или удалите их", count)
		}
		if len(p.Locations[id].Segments) > 0 {
			return fmt.Errorf("в локации есть сегменты — сначала удалите их")
		}
	case "segment":
		if n := len(p.Segments[id].Nodes); n > 0 {
			return fmt.Errorf("в сегменте есть устройства (%d) — сначала перенесите или удалите их", n)
		}
	}
	o.Deleted = true
	if err := d.hub.Store.SaveStructure(ctx, o, a.User); err != nil {
		return err
	}
	if err := d.rebuild(ctx); err != nil {
		return err
	}
	d.journal(ctx, a, "", "", fmt.Sprintf("удалён %s «%s»", map[string]string{"floor": "этаж", "location": "локация", "segment": "сегмент"}[kind], o.Name))
	return nil
}
