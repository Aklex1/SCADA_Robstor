package api

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"scada/internal/auth"
	"scada/internal/core"
	"scada/internal/drivers"
)

// Windows desktop widget: locations → sections → zones the user may control, and «включить / выключить всё»
// for a chosen section or zone. The widget logs in with {"widget": true} and gets a token limited to these calls.

func widgetAllowed(r *http.Request) bool {
	p := r.URL.Path
	return (r.Method == "GET" && (p == "/api/me" || p == "/api/widget/tree")) ||
		(r.Method == "POST" && (p == "/api/widget/switch" || p == "/api/widget/heartbeat" || (strings.HasPrefix(p, "/api/nodes/") && strings.HasSuffix(p, "/command"))))
}

// switchable by the widget: on/off devices and curtains (open/close); command buttons are left out
var widgetKinds = []string{"light", "relay", "fan", "valve", "vent", "climate", "cover"}

type wNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Zone      string `json:"zone"`
	On        bool   `json:"on"`
	Value     string `json:"value"`
	Available bool   `json:"available"`
	Auto      bool   `json:"auto"`
	CanSwitch bool   `json:"can_switch"` // the user's rights + section unlocked
}

type wSegment struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Unlocked bool     `json:"unlocked"`
	Zones    []string `json:"zones"`
	Nodes    []wNode  `json:"nodes"`
}

type wLocation struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Floor    string     `json:"floor"`
	Segments []wSegment `json:"segments"`
}

func nodeOn(kind, value string) bool {
	switch kind {
	case "cover":
		return value == "open" || value == "opening"
	case "climate":
		return value != "off" && value != "unknown" && value != "unavailable" && value != ""
	}
	return value == "on"
}

func (a *API) widgetTree(w http.ResponseWriter, r *http.Request) {
	sc, p := a.scopeOf(r), a.Hub.P()
	user := auth.Allows(auth.FromContext(r.Context()).Role, auth.User)
	out := []wLocation{}
	for _, f := range p.Floors {
		for _, l := range f.Locations {
			if !sc.loc(l.ID) {
				continue
			}
			loc := wLocation{ID: l.ID, Name: l.Name, Floor: f.Name}
			for _, s := range l.Segments {
				seg := wSegment{ID: s.FullID, Name: s.Name, Unlocked: a.Hub.ControlEnabled(s.FullID), Zones: []string{}, Nodes: []wNode{}}
				zones := map[string]bool{}
				for _, n := range s.Nodes {
					if n.Hidden || !slices.Contains(widgetKinds, n.Kind) || !sc.node(p, n.FullID) {
						continue
					}
					st, _ := a.Hub.State(n.FullID)
					seg.Nodes = append(seg.Nodes, wNode{ID: n.FullID, Name: n.Name, Kind: n.Kind, Zone: n.Zone, Value: st.Value,
						On: nodeOn(n.Kind, st.Value), Available: st.Available, Auto: a.Hub.IsAuto(n.FullID),
						CanSwitch: user && sc.ctl(p, n.FullID) && seg.Unlocked})
					if n.Zone != "" {
						zones[n.Zone] = true
					}
				}
				if len(seg.Nodes) == 0 {
					continue
				}
				for z := range zones {
					seg.Zones = append(seg.Zones, z)
				}
				sort.Strings(seg.Zones)
				loc.Segments = append(loc.Segments, seg)
			}
			if len(loc.Segments) > 0 {
				out = append(out, loc)
			}
		}
	}
	writeJSON(w, 200, out)
}

// widgetSwitch: {segment, zone ("" = the whole section), on} — every device of the section / zone the user may switch.
func (a *API) widgetSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Segment string `json:"segment"`
		Zone    string `json:"zone"`
		On      bool   `json:"on"`
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	sc, p := a.scopeOf(r), a.Hub.P()
	s := p.Segments[req.Segment]
	if s == nil || !sc.loc(s.Location) {
		fail(w, 404, "раздел не найден")
		return
	}
	type skip struct {
		Name   string `json:"name"`
		Reason string `json:"reason"`
	}
	done, skipped := 0, []skip{}
	act := actor(r)
	act.Source = "widget"
	for _, n := range s.Nodes {
		if n.Hidden || !slices.Contains(widgetKinds, n.Kind) || (req.Zone != "" && n.Zone != req.Zone) || !sc.node(p, n.FullID) {
			continue
		}
		st, _ := a.Hub.State(n.FullID)
		if nodeOn(n.Kind, st.Value) == req.On && st.Available {
			continue // already there
		}
		if !sc.ctl(p, n.FullID) {
			skipped = append(skipped, skip{n.Name, sysDenied(n.System)})
			continue
		}
		c := drivers.Command{Action: map[bool]string{true: "on", false: "off"}[req.On]}
		if n.Kind == "cover" {
			c.Action = map[bool]string{true: "open", false: "close"}[req.On]
		}
		if err := a.Hub.Command(r.Context(), act, n.FullID, c); err != nil {
			reason := err.Error()
			if errors.Is(err, core.ErrAutoMode) {
				reason = "в режиме «Авто»"
			}
			skipped = append(skipped, skip{n.Name, reason})
			continue
		}
		done++
	}
	writeJSON(w, 200, map[string]any{"done": done, "skipped": skipped})
}
