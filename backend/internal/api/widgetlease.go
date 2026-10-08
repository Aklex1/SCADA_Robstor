package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"scada/internal/auth"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
)

// Widget lease: a desktop widget with «выкл. при сне» cards reports every minute. If it falls silent
// (the PC slept without network, froze, lost the cable) the SCADA switches those cards off itself.
// A widget closed via «Выход» says goodbye and nothing is switched off.

type widgetLease struct {
	User, Role string
	PC         string
	Title      string   // card titles for the journal
	Nodes      []string // devices to switch off, rights checked when reported
	Location   string
	Seen       time.Time
	TTL        time.Duration
}

var leases = struct {
	sync.Mutex
	m map[string]*widgetLease // widget instance id -> lease
}{m: map[string]*widgetLease{}}

// widgetHeartbeat: {id, pc, ttl_min, picks:[{segment, zone, title}]}; empty picks or {"bye":true} = no lease.
func (a *API) widgetHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     string `json:"id"`
		PC     string `json:"pc"`
		TTLMin int    `json:"ttl_min"`
		Bye    bool   `json:"bye"`
		Picks  []struct {
			Segment string `json:"segment"`
			Zone    string `json:"zone"`
			Title   string `json:"title"`
		} `json:"picks"`
	}
	if decode(r, &req) != nil || len(req.ID) < 8 || len(req.ID) > 64 {
		fail(w, 400, "неверный запрос")
		return
	}
	c := auth.FromContext(r.Context())
	key := c.Name + "|" + req.ID
	if req.Bye || len(req.Picks) == 0 {
		leases.Lock()
		delete(leases.m, key)
		leases.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	ttl := time.Duration(min(max(req.TTLMin, 2), 30)) * time.Minute
	sc, p := a.scopeOf(r), a.Hub.P()
	l := &widgetLease{User: c.Name, Role: c.Role, PC: strings.TrimSpace(req.PC), Seen: time.Now(), TTL: ttl}
	var titles []string
	for _, pk := range req.Picks {
		s := p.Segments[pk.Segment]
		if s == nil || !sc.loc(s.Location) {
			continue
		}
		l.Location = s.Location
		titles = append(titles, strings.TrimSpace(pk.Title))
		for _, n := range s.Nodes {
			if !n.Hidden && slices.Contains(widgetKinds, n.Kind) && (pk.Zone == "" || n.Zone == pk.Zone) && sc.node(p, n.FullID) && sc.ctl(p, n.FullID) {
				l.Nodes = append(l.Nodes, n.FullID)
			}
		}
	}
	l.Title = strings.Join(titles, ", ")
	leases.Lock()
	leases.m[key] = l
	leases.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "ttl_min": int(ttl.Minutes()), "devices": len(l.Nodes)})
}

// RunWidgetLeases: switch off the cards of widgets that fell silent.
func (a *API) RunWidgetLeases(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var dead []*widgetLease
		leases.Lock()
		for k, l := range leases.m {
			if time.Since(l.Seen) > l.TTL {
				dead = append(dead, l)
				delete(leases.m, k)
			}
		}
		leases.Unlock()
		for _, l := range dead {
			a.leaseExpired(ctx, l)
		}
	}
}

func (a *API) leaseExpired(ctx context.Context, l *widgetLease) {
	act := core.Actor{User: l.User, Role: l.Role, Source: "widget"}
	p := a.Hub.P()
	done, failed := 0, 0
	for _, id := range l.Nodes {
		n := p.Nodes[id]
		if n == nil {
			continue
		}
		st, _ := a.Hub.State(id)
		if !nodeOn(n.Kind, st.Value) {
			continue
		}
		c := drivers.Command{Action: "off"}
		if n.Kind == "cover" {
			c.Action = "close"
		}
		if err := a.Hub.Command(ctx, act, id, c); err != nil {
			failed++
			continue
		}
		done++
	}
	pc := l.PC
	if pc == "" {
		pc = "?"
	}
	msg := fmt.Sprintf("Виджет на ПК %s (%s) не на связи %d мин — «%s»: выключено %d", pc, l.User, int(l.TTL.Minutes()), l.Title, done)
	if failed > 0 {
		msg += fmt.Sprintf(", не удалось %d (подробности выше)", failed)
	}
	if done == 0 && failed == 0 {
		msg += " (всё уже было выключено)"
	}
	a.Hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "command", Username: l.User, Source: "widget", Location: l.Location, Message: msg})
}
