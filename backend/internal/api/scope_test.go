package api

import (
	"testing"

	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/store"
)

func testPlant() *config.Plant {
	n1 := &config.Node{FullID: "office.l.a", Location: "office", Segment: "office.l"}
	n2 := &config.Node{FullID: "cafe.l.b", Location: "cafe", Segment: "cafe.l"}
	office := &config.Location{ID: "office", Segments: []*config.Segment{{FullID: "office.l", Location: "office", Nodes: []*config.Node{n1}}}}
	cafe := &config.Location{ID: "cafe", Segments: []*config.Segment{{FullID: "cafe.l", Location: "cafe", Nodes: []*config.Node{n2}}}}
	return &config.Plant{
		Floors:    []*config.Floor{{ID: "16", Locations: []*config.Location{office}}, {ID: "1", Locations: []*config.Location{cafe}}},
		Nodes:     map[string]*config.Node{n1.FullID: n1, n2.FullID: n2},
		Locations: map[string]*config.Location{"office": office, "cafe": cafe},
		Segments:  map[string]*config.Segment{"office.l": office.Segments[0], "cafe.l": cafe.Segments[0]},
	}
}

func TestScopeFilters(t *testing.T) {
	p := testPlant()
	sc := scope{role: "user", locs: map[string]bool{"office": true}}
	if !sc.node(p, "office.l.a") || sc.node(p, "cafe.l.b") {
		t.Fatal("node scope")
	}
	fl := filterPlant(p, sc)
	if len(fl) != 1 || fl[0].ID != "16" || len(p.Floors[1].Locations) != 1 {
		t.Fatal("filterPlant must hide other floors and not mutate the snapshot")
	}
	snap := core.Snapshot{States: map[string]core.NodeState{"office.l.a": {}, "cafe.l.b": {}}, Modes: map[string]bool{}, Control: map[string]bool{"office.l": true, "cafe.l": true}}
	f := filterSnapshot(p, snap, sc)
	if _, ok := f.States["cafe.l.b"]; ok || len(f.Control) != 1 {
		t.Fatal("snapshot leak")
	}
	if eventVisible(p, core.Event{Type: "state", Data: map[string]any{"id": "cafe.l.b"}}, sc) {
		t.Fatal("state event leak")
	}
	if eventVisible(p, core.Event{Type: "alarm", Data: store.Alarm{Location: "cafe"}}, sc) {
		t.Fatal("alarm leak")
	}
	if !eventVisible(p, core.Event{Type: "journal", Data: store.JournalEntry{Location: "office"}}, sc) {
		t.Fatal("own journal must be visible")
	}
	admin := scope{role: "building_admin", all: true}
	if !admin.node(p, "cafe.l.b") || len(filterPlant(p, admin)) != 2 {
		t.Fatal("building admin sees all")
	}
}
