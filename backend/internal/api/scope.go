package api

import (
	"net/http"
	"sync"
	"time"

	"scada/internal/auth"
	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/store"
)

// scope: which locations the requesting user may see and control.
// admin / building_admin: everything; location_admin / user / viewer: users.locations.
type scope struct {
	role string
	all  bool
	locs map[string]bool
	sys  map[string]bool // control rights by system; empty = all systems
	user store.User
}

func (s scope) loc(l string) bool { return s.all || s.locs[l] }

// sysOK: may the user control devices of this system (lighting, heating…)?
func (s scope) sysOK(system string) bool { return len(s.sys) == 0 || s.sys[system] }

// ctl: node is in scope AND its system is allowed for control.
func (s scope) ctl(p *config.Plant, id string) bool {
	n := p.Nodes[id]
	return n != nil && s.node(p, id) && s.sysOK(n.System)
}

func (s scope) node(p *config.Plant, id string) bool {
	if s.all {
		return true
	}
	if id == core.StreetID {
		return true
	}
	n := p.Nodes[id]
	return n != nil && s.locs[n.Location]
}

type scopeCache struct {
	mu sync.Mutex
	m  map[int64]cachedScope
}

type cachedScope struct {
	s  scope
	at time.Time
}

var scopes = scopeCache{m: map[int64]cachedScope{}}

func (a *API) scopeOf(r *http.Request) scope {
	c := auth.FromContext(r.Context())
	scopes.mu.Lock()
	if x, ok := scopes.m[c.UID]; ok && time.Since(x.at) < 5*time.Second {
		scopes.mu.Unlock()
		return x.s
	}
	scopes.mu.Unlock()
	s := scope{role: c.Role, all: !auth.Scoped(c.Role), locs: map[string]bool{}, sys: map[string]bool{}}
	if u, err := a.Store.UserByID(r.Context(), c.UID); err == nil {
		s.user, s.role, s.all = u, u.Role, !auth.Scoped(u.Role)
		for _, l := range u.Locations {
			s.locs[l] = true
		}
		if u.Role != auth.Admin {
			for _, x := range u.Systems {
				s.sys[x] = true
			}
		}
	}
	scopes.mu.Lock()
	scopes.m[c.UID] = cachedScope{s, time.Now()}
	scopes.mu.Unlock()
	return s
}

func invalidateScope(uid int64) {
	scopes.mu.Lock()
	delete(scopes.m, uid)
	scopes.mu.Unlock()
}

// filterPlant returns floors with only the locations in scope (JSON view for scoped roles).
func filterPlant(p *config.Plant, s scope) []*config.Floor {
	if s.all {
		return p.Floors
	}
	var out []*config.Floor
	for _, f := range p.Floors {
		cp := *f
		cp.Locations = nil
		for _, l := range f.Locations {
			if s.locs[l.ID] {
				cp.Locations = append(cp.Locations, l)
			}
		}
		if len(cp.Locations) > 0 {
			out = append(out, &cp)
		}
	}
	return out
}

func filterSnapshot(p *config.Plant, snap core.Snapshot, s scope) core.Snapshot {
	if s.all {
		return snap
	}
	out := core.Snapshot{States: map[string]core.NodeState{}, Modes: map[string]bool{}, Control: map[string]bool{}, Drivers: snap.Drivers}
	for id, st := range snap.States {
		if s.node(p, id) {
			out.States[id] = st
		}
	}
	for id, m := range snap.Modes {
		if s.node(p, id) {
			out.Modes[id] = m
		}
	}
	for id, c := range snap.Control {
		if seg := p.Segments[id]; seg != nil && s.locs[seg.Location] {
			out.Control[id] = c
		}
	}
	return out
}

// eventVisible filters WebSocket events for scoped users.
func eventVisible(p *config.Plant, e core.Event, s scope) bool {
	if s.all {
		return true
	}
	switch d := e.Data.(type) {
	case map[string]any:
		if id, ok := d["id"].(string); ok && e.Type == "state" {
			return s.node(p, id)
		}
		if seg, ok := d["segment"].(string); ok && (e.Type == "control" || e.Type == "layout") {
			sg := p.Segments[seg]
			return sg != nil && s.locs[sg.Location]
		}
	case store.JournalEntry:
		return s.locs[d.Location]
	case store.Alarm:
		return d.Location != "" && s.locs[d.Location]
	}
	return true
}
