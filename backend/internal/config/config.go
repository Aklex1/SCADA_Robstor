// Package config loads the plant model (config/plant.yaml) and runtime settings (env).
package config

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type Plant struct {
	StreetTemperature *NodeRef `yaml:"street_temperature" json:"street_temperature"`
	Floors            []*Floor `yaml:"floors" json:"floors"`

	Nodes     map[string]*Node     `yaml:"-" json:"-"` // full id -> node
	Segments  map[string]*Segment  `yaml:"-" json:"-"` // "<loc>.<seg>" -> segment
	Locations map[string]*Location `yaml:"-" json:"-"`
}

type NodeRef struct {
	Driver string `yaml:"driver" json:"driver"`
	Ref    string `yaml:"ref" json:"ref"`
}

type Floor struct {
	ID        string      `yaml:"id" json:"id"`
	Name      string      `yaml:"name" json:"name"`
	Locations []*Location `yaml:"locations" json:"locations"`
	Sort      int         `yaml:"-" json:"sort"`
	Deleted   bool        `yaml:"-" json:"-"`
}

type Location struct {
	ID       string     `yaml:"id" json:"id"`
	Name     string     `yaml:"name" json:"name"`
	Floor    string     `yaml:"-" json:"floor"`
	Segments []*Segment `yaml:"segments" json:"segments"`
	Sort     int        `yaml:"-" json:"sort"`
	Deleted  bool       `yaml:"-" json:"-"`
}

type Segment struct {
	ID        string      `yaml:"id" json:"id"`
	FullID    string      `yaml:"-" json:"full_id"`
	Name      string      `yaml:"name" json:"name"`
	System    string      `yaml:"system" json:"system"`
	Control   bool        `yaml:"control" json:"control_default"`
	Regulator string      `yaml:"regulator" json:"regulator,omitempty"`
	View      string      `yaml:"view" json:"view,omitempty"`     // "windows": curtains drawn as a facade (upper row RT, lower row R)
	Plans     []RoomPlan  `yaml:"plans" json:"plans,omitempty"`   // room schemes: desks + lamps (like the HA floor plan)
	Device    *DeviceSpec `yaml:"device" json:"device,omitempty"` // a controller managed as a whole (view "itp": OWEN TRM1032M)
	Location  string      `yaml:"-" json:"location"`
	Nodes     []*Node     `yaml:"nodes" json:"nodes"`
	Covers    *CoverSpec  `yaml:"covers" json:"-"`
	Zones     []HeatZone  `yaml:"zones" json:"-"`
	Sort      int         `yaml:"-" json:"sort"`
	Deleted   bool        `yaml:"-" json:"-"`
}

type CoverSpec struct {
	Driver string            `yaml:"driver"`
	Groups map[string][2]int `yaml:"groups"`
}

// DeviceSpec: a Modbus controller behind a Home Assistant modbus hub. Values are read by HA sensors
// (refs of the segment nodes), settings are written by modbus.write_register through HA.
type DeviceSpec struct {
	Type   string `yaml:"type" json:"type"`               // trm1032m
	Source string `yaml:"source" json:"source,omitempty"` // ha (default): HA modbus sensors | modbus: a SCADA «modbus» controller polls it
	Driver string `yaml:"driver" json:"driver"`           // ha:cafe | id of a modbus controller
	Hub    string `yaml:"hub" json:"hub"`                 // HA modbus hub name (source ha)
	Slave  int    `yaml:"slave" json:"slave"`
	Offset int    `yaml:"offset" json:"offset,omitempty"` // added to every register address (an intermediate controller with its own map)
}

// RoomPlan: a room scheme drawn by the UI in SCADA style (copied 1:1 from the HA floor plans).
// Coordinates are in the plan's own units (View = x, y, w, h of the visible part).
type RoomPlan struct {
	Title     string                `yaml:"title" json:"title"`
	View      [4]float64            `yaml:"view" json:"view"`
	Windows   []PlanWindow          `yaml:"windows" json:"windows,omitempty"`
	Desks     [][4]float64          `yaml:"desks" json:"desks,omitempty"`
	Seams     [][4]float64          `yaml:"seams" json:"seams,omitempty"` // lines between desks: x1, y1, x2, y2
	Seats     [][2]float64          `yaml:"seats" json:"seats,omitempty"`
	Furniture [][4]float64          `yaml:"furniture" json:"furniture,omitempty"`
	Green     [][4]float64          `yaml:"green" json:"green,omitempty"`
	Rounds    [][3]float64          `yaml:"rounds" json:"rounds,omitempty"` // round furniture: cx, cy, r (armchairs, tables)
	Labels    []PlanLabel           `yaml:"labels" json:"labels,omitempty"`
	Lamps     map[string][4]float64 `yaml:"lamps" json:"lamps"`               // node id in this segment -> light x, y, w, h
	Shapes    map[string]string     `yaml:"shapes" json:"shapes,omitempty"`   // lamp look: bar (default) | cloud | dots
	Outline   [][2]float64          `yaml:"outline" json:"outline,omitempty"` // room contour (polygon); default = the view rectangle
}

type PlanWindow struct {
	Rect   [4]float64 `yaml:"rect" json:"rect"`
	Street string     `yaml:"street" json:"street,omitempty"`
}

type PlanLabel struct {
	Text string     `yaml:"text" json:"text"`
	At   [2]float64 `yaml:"at" json:"at"`
}

type HeatZone struct {
	ID     string `yaml:"id"`
	Name   string `yaml:"name"`
	Fan    int    `yaml:"fan"`
	Valves []int  `yaml:"valves"`
}

type AlarmSpec struct {
	When     string   `yaml:"when" json:"when"`         // state value that raises the alarm; "offline" = the device dropped off
	Above    *float64 `yaml:"above" json:"above"`       // numeric high limit
	Below    *float64 `yaml:"below" json:"below"`       // numeric low limit
	Severity string   `yaml:"severity" json:"severity"` // info | warning | major | critical
	Message  string   `yaml:"message" json:"message"`
	DelaySec int      `yaml:"delay_sec" json:"delay_sec"` // condition must hold this long
}

type Node struct {
	ID      string            `yaml:"id" json:"id"`
	FullID  string            `yaml:"-" json:"full_id"`
	Name    string            `yaml:"name" json:"name"`
	Kind    string            `yaml:"kind" json:"kind"`
	Driver  string            `yaml:"driver" json:"driver"`
	Ref     string            `yaml:"ref" json:"ref"`
	Actions map[string]string `yaml:"actions" json:"actions,omitempty"`
	Alarm   *AlarmSpec        `yaml:"alarm" json:"alarm,omitempty"`
	Zone    string            `yaml:"zone" json:"zone,omitempty"`
	Speed   bool              `yaml:"speed" json:"speed,omitempty"` // fan with 0..100 % speed
	// Dimmers powered through this line (ids in the same section): their brightness / warmth are shown in its card
	Dimmers []string `yaml:"dimmers" json:"dimmers,omitempty"`
	// Lamps with a warm and a cold line on two relays (ids in the same section): «Тёплый / Нейтральный / Холодный / Выкл» in this card
	Tints []Tint `yaml:"tints" json:"tints,omitempty"`
	// Invert: an on/off signal wired the other way round (e.g. a monitor on the NC contact of the intermediate relay)
	Invert bool `yaml:"invert" json:"invert,omitempty"`
	// Z2M: Zigbee2MQTT friendly name of a device seen through Home Assistant (to ask it for its state)
	Z2M string `yaml:"z2m" json:"z2m,omitempty"`
	// Icon: the scheme icon when the kind has variants (valve: radiator | trv | floor); empty = by kind
	Icon string `yaml:"icon" json:"icon,omitempty"`
	Unit string `yaml:"unit" json:"unit,omitempty"`
	// kind "preset": a button that selects Option on the selector Ref (e.g. VFD frequency); Level = 1..4 for the icon
	Option string `yaml:"option" json:"option,omitempty"`
	Level  int    `yaml:"level" json:"level,omitempty"`
	// Composite state: value is looked up in StateMap by the comma-joined states of StateRefs.
	StateRefs []string          `yaml:"state_refs" json:"-"`
	StateMap  map[string]string `yaml:"state_map" json:"-"`
	Location  string            `yaml:"-" json:"location"`
	Segment   string            `yaml:"-" json:"segment"`
	System    string            `yaml:"-" json:"system"`

	Source    string `yaml:"-" json:"source"` // yaml | user
	Sort      int    `yaml:"-" json:"sort"`
	Hidden    bool   `yaml:"hidden" json:"hidden,omitempty"` // yaml: service nodes driven from another card (not on the scheme)
	NoRuntime bool   `yaml:"-" json:"no_runtime,omitempty"`
	Deleted   bool   `yaml:"-" json:"-"`
	target    string // segment from override
}

// Tint: one lamp whose white is mixed from a warm and a cold line.
type Tint struct {
	Name string `yaml:"name" json:"name"`
	Warm string `yaml:"warm" json:"warm"`
	Cold string `yaml:"cold" json:"cold"`
}

// ReadOnly: nothing to switch — sensors and "power" monitors (value = the device is powered / on the network).
func (n *Node) ReadOnly() bool { return n.Kind == "sensor" || n.Kind == "power" }

// Switchable kinds are counted for runtime (наработка) and can be scheduled.
func (n *Node) Switchable() bool {
	switch n.Kind {
	case "light", "relay", "fan", "valve", "vent", "climate", "cover", "action", "select":
		return true
	}
	return false
}

// LoadPlant reads plant.yaml without admin overrides (see Build).
func LoadPlant(path string) (*Plant, error) { return Build(path, nil) }

// Override is an admin change stored in the database on top of plant.yaml:
// a YAML node (Source "yaml") can be renamed, moved, re-ordered, hidden or deleted;
// a user node (Source "user") is added entirely from the UI.
type Override struct {
	FullID  string            `json:"full_id"`
	Source  string            `json:"source"`
	Segment string            `json:"segment"` // target segment full id
	Zone    string            `json:"zone"`
	Name    string            `json:"name"`
	Kind    string            `json:"kind"`
	Driver  string            `json:"driver"`
	Ref     string            `json:"ref"`
	Actions map[string]string `json:"actions,omitempty"`
	Speed   bool              `json:"speed,omitempty"`
	Unit    string            `json:"unit,omitempty"`
	Icon    string            `json:"icon,omitempty"` // "auto" = back to the kind's icon
	Alarm   *AlarmSpec        `json:"alarm,omitempty"`
	Runtime *bool             `json:"runtime,omitempty"`
	Hidden  bool              `json:"hidden"`
	Deleted bool              `json:"deleted"`
	Sort    int               `json:"sort"`
}

// StructOverride: admin change of the building structure on top of plant.yaml.
// Kind floor | location | segment. Parent: floor id for a location, location id for a segment.
// YAML items can be renamed, re-ordered, moved (location → other floor) or deleted (when empty);
// user items are added entirely from the UI.
type StructOverride struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"` // floor id, location id, or segment full id "<loc>.<seg>"
	Source  string `json:"source"`
	Parent  string `json:"parent,omitempty"`
	Name    string `json:"name"`
	System  string `json:"system,omitempty"` // segments
	Sort    int    `json:"sort"`
	Deleted bool   `json:"deleted,omitempty"`
}

// Build = plant.yaml + device overrides (structure overrides: BuildWith).
func Build(path string, overrides []Override) (*Plant, error) {
	return BuildWith(path, overrides, nil)
}

// BuildWith = plant.yaml + structure overrides + device overrides. Always produces a fresh,
// fully indexed snapshot: the running system swaps whole snapshots, nothing is mutated in place.
func BuildWith(path string, overrides []Override, structure []StructOverride) (*Plant, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &Plant{}
	if err := yaml.Unmarshal(b, p); err != nil {
		return nil, fmt.Errorf("plant.yaml: %w", err)
	}
	applyStructure(p, structure)
	segs := map[string]*Segment{}
	for _, f := range p.Floors {
		for _, l := range f.Locations {
			l.Floor = f.ID
			for _, s := range l.Segments {
				s.Location = l.ID
				s.FullID = l.ID + "." + s.ID
				expandCovers(s)
				expandHeating(s)
				segs[s.FullID] = s
				for i, n := range s.Nodes {
					n.FullID = s.FullID + "." + n.ID
					n.Source = "yaml"
					n.Sort = (i + 1) * 10
				}
			}
		}
	}

	// apply overrides
	byID := map[string]*Node{}
	for _, s := range segs {
		for _, n := range s.Nodes {
			byID[n.FullID] = n
		}
	}
	for _, o := range overrides {
		n := byID[o.FullID]
		if o.Source == "yaml" && n == nil {
			continue // node removed from plant.yaml
		}
		if o.Source == "user" {
			if n != nil {
				continue // id clash with YAML
			}
			n = &Node{FullID: o.FullID, ID: o.FullID[strings.LastIndex(o.FullID, ".")+1:], Source: "user",
				Kind: o.Kind, Driver: o.Driver, Ref: o.Ref, Actions: o.Actions, Speed: o.Speed, Unit: o.Unit}
			byID[o.FullID] = n
		}
		if o.Deleted {
			n.Deleted = true
			continue
		}
		if o.Name != "" {
			n.Name = o.Name
		}
		if o.Kind != "" && o.Source == "user" {
			n.Kind = o.Kind
		}
		n.Zone, n.Hidden, n.Sort = o.Zone, o.Hidden, o.Sort
		if o.Icon != "" {
			n.Icon = strings.TrimPrefix(o.Icon, "auto")
		}
		if o.Alarm != nil {
			n.Alarm = o.Alarm
			if o.Alarm.Severity == "" && o.Alarm.When == "" && o.Alarm.Above == nil && o.Alarm.Below == nil {
				n.Alarm = nil // explicit "no alarm"
			}
		}
		n.NoRuntime = o.Runtime != nil && !*o.Runtime
		n.target = o.Segment
	}
	// re-home nodes into their (possibly new) segments, drop deleted, sort
	for _, s := range segs {
		s.Nodes = nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := byID[id]
		if n.Deleted {
			continue
		}
		home := n.FullID[:strings.LastIndex(n.FullID, ".")]
		if n.target != "" && segs[n.target] != nil {
			home = n.target
		}
		s := segs[home]
		if s == nil {
			continue // segment no longer exists
		}
		s.Nodes = append(s.Nodes, n)
	}
	for _, s := range segs {
		sort.SliceStable(s.Nodes, func(i, j int) bool { return s.Nodes[i].Sort < s.Nodes[j].Sort })
	}
	noNilLists(p)
	return p, p.index()
}

// noNilLists: empty containers go to the UI as [] (a new location without sections was sent as null — black screen).
func noNilLists(p *Plant) {
	for _, f := range p.Floors {
		if f.Locations == nil {
			f.Locations = []*Location{}
		}
		for _, l := range f.Locations {
			if l.Segments == nil {
				l.Segments = []*Segment{}
			}
			for _, s := range l.Segments {
				if s.Nodes == nil {
					s.Nodes = []*Node{}
				}
			}
		}
	}
}

// applyStructure edits floors / locations / segments of the raw YAML plant (before expansion).
func applyStructure(p *Plant, list []StructOverride) {
	if len(list) == 0 {
		for i, f := range p.Floors {
			f.Sort = (i + 1) * 10
			for j, l := range f.Locations {
				l.Sort = (j + 1) * 10
				for k, s := range l.Segments {
					s.Sort = (k + 1) * 10
				}
			}
		}
		return
	}
	// default order = YAML order
	for i, f := range p.Floors {
		f.Sort = (i + 1) * 10
		for j, l := range f.Locations {
			l.Sort = (j + 1) * 10
			for k, s := range l.Segments {
				s.Sort = (k + 1) * 10
			}
		}
	}
	floorByID := func(id string) *Floor {
		for _, f := range p.Floors {
			if f.ID == id {
				return f
			}
		}
		return nil
	}
	locByID := func(id string) (*Location, *Floor) {
		for _, f := range p.Floors {
			for _, l := range f.Locations {
				if l.ID == id {
					return l, f
				}
			}
		}
		return nil, nil
	}
	// floors first, then locations, then segments
	for _, kind := range []string{"floor", "location", "segment"} {
		for _, o := range list {
			if o.Kind != kind {
				continue
			}
			switch kind {
			case "floor":
				f := floorByID(o.ID)
				if f == nil && o.Source == "user" && !o.Deleted {
					f = &Floor{ID: o.ID}
					p.Floors = append(p.Floors, f)
				}
				if f == nil {
					continue
				}
				if o.Name != "" {
					f.Name = o.Name
				}
				f.Sort, f.Deleted = o.Sort, o.Deleted
			case "location":
				l, from := locByID(o.ID)
				if l == nil && o.Source == "user" && !o.Deleted {
					l = &Location{ID: o.ID}
				} else if l != nil && from != nil && o.Parent != "" && o.Parent != from.ID {
					// move to another floor
					for i, x := range from.Locations {
						if x == l {
							from.Locations = append(from.Locations[:i], from.Locations[i+1:]...)
							break
						}
					}
					from = nil
				}
				if l == nil {
					continue
				}
				if from == nil {
					to := floorByID(o.Parent)
					if to == nil {
						continue
					}
					to.Locations = append(to.Locations, l)
				}
				if o.Name != "" {
					l.Name = o.Name
				}
				l.Sort, l.Deleted = o.Sort, o.Deleted
			case "segment":
				locID := o.Parent
				if locID == "" {
					locID = o.ID[:max(0, strings.Index(o.ID, "."))]
				}
				l, _ := locByID(locID)
				if l == nil {
					continue
				}
				segID := strings.TrimPrefix(o.ID, locID+".")
				var s *Segment
				for _, x := range l.Segments {
					if x.ID == segID {
						s = x
					}
				}
				if s == nil && o.Source == "user" && !o.Deleted {
					s = &Segment{ID: segID, System: o.System}
					l.Segments = append(l.Segments, s)
				}
				if s == nil {
					continue
				}
				if o.Name != "" {
					s.Name = o.Name
				}
				if o.System != "" {
					s.System = o.System
				}
				s.Sort, s.Deleted = o.Sort, o.Deleted
			}
		}
	}
	// drop deleted, sort
	var floors []*Floor
	for _, f := range p.Floors {
		if f.Deleted {
			continue
		}
		var locs []*Location
		for _, l := range f.Locations {
			if l.Deleted {
				continue
			}
			var segs []*Segment
			for _, s := range l.Segments {
				if !s.Deleted {
					segs = append(segs, s)
				}
			}
			sort.SliceStable(segs, func(i, j int) bool { return segs[i].Sort < segs[j].Sort })
			l.Segments = segs
			locs = append(locs, l)
		}
		sort.SliceStable(locs, func(i, j int) bool { return locs[i].Sort < locs[j].Sort })
		f.Locations = locs
		floors = append(floors, f)
	}
	sort.SliceStable(floors, func(i, j int) bool { return floors[i].Sort < floors[j].Sort })
	p.Floors = floors
}

func (p *Plant) index() error {
	p.Nodes = map[string]*Node{}
	p.Segments = map[string]*Segment{}
	p.Locations = map[string]*Location{}
	for _, f := range p.Floors {
		for _, l := range f.Locations {
			if _, dup := p.Locations[l.ID]; dup {
				return fmt.Errorf("duplicate location %s", l.ID)
			}
			p.Locations[l.ID] = l
			for _, s := range l.Segments {
				p.Segments[s.FullID] = s
				for _, n := range s.Nodes {
					n.Location, n.Segment, n.System = l.ID, s.FullID, s.System
					if _, dup := p.Nodes[n.FullID]; dup {
						return fmt.Errorf("duplicate node %s", n.FullID)
					}
					if n.Driver == "" || n.Kind == "" {
						return fmt.Errorf("node %s: driver and kind are required", n.FullID)
					}
					p.Nodes[n.FullID] = n
				}
			}
		}
	}
	return nil
}

// Active: visible nodes only (hidden nodes are neither shown, polled for alarms nor counted).
func (n *Node) Active() bool { return !n.Hidden }

func expandCovers(s *Segment) {
	if s.Covers == nil {
		return
	}
	// stable order: by first index
	type g struct {
		name     string
		from, to int
	}
	var gs []g
	for name, r := range s.Covers.Groups {
		gs = append(gs, g{name, r[0], r[1]})
	}
	for i := 0; i < len(gs); i++ {
		for j := i + 1; j < len(gs); j++ {
			if gs[j].from < gs[i].from {
				gs[i], gs[j] = gs[j], gs[i]
			}
		}
	}
	for _, gr := range gs {
		for i := gr.from; i <= gr.to; i++ {
			// RT = upper row of the window, R = lower row; the codes stay in the ids (and in voice: «закрой RT6»)
			s.Nodes = append(s.Nodes,
				&Node{ID: fmt.Sprintf("rt%d", i), Name: fmt.Sprintf("Верх %d", i), Kind: "cover", Driver: s.Covers.Driver, Ref: fmt.Sprintf("cover.rt%d", i), Zone: gr.name},
				&Node{ID: fmt.Sprintf("r%d", i), Name: fmt.Sprintf("Низ %d", i), Kind: "cover", Driver: s.Covers.Driver, Ref: fmt.Sprintf("cover.r%d", i), Zone: gr.name},
			)
		}
	}
}

func expandHeating(s *Segment) {
	for _, z := range s.Zones {
		s.Nodes = append(s.Nodes,
			&Node{ID: z.ID + "_t", Name: "Температура", Kind: "sensor", Driver: "heating", Ref: z.ID + "/temperature", Zone: z.Name,
				Alarm: &AlarmSpec{Below: ptr(14), Severity: "major", Message: "Низкая температура в помещении", DelaySec: 600}},
			&Node{ID: z.ID + "_fan", Name: fmt.Sprintf("Тепловентилятор ID%d", z.Fan), Kind: "fan", Driver: "heating", Ref: z.ID + "/fan", Zone: z.Name},
		)
		for _, v := range z.Valves {
			s.Nodes = append(s.Nodes, &Node{ID: fmt.Sprintf("%s_v%d", z.ID, v), Name: fmt.Sprintf("Клапан ID%d", v), Kind: "valve", Driver: "heating", Ref: fmt.Sprintf("%s/valve_%d", z.ID, v), Zone: z.Name})
		}
	}
}

func ptr(f float64) *float64 { return &f }

// ---------------------------------------------------------------- env

type Env map[string]string

// LoadEnv reads KEY=VALUE files (later files override) and then the process environment.
func LoadEnv(files ...string) Env {
	e := Env{}
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
				continue
			}
			i := strings.Index(line, "=")
			e[strings.TrimSpace(line[:i])] = strings.Trim(strings.TrimSpace(line[i+1:]), `"`)
		}
		fh.Close()
	}
	for _, kv := range os.Environ() {
		if i := strings.Index(kv, "="); i > 0 {
			e[kv[:i]] = kv[i+1:]
		}
	}
	return e
}

func (e Env) Get(k, def string) string {
	if v, ok := e[k]; ok && v != "" {
		return v
	}
	return def
}
