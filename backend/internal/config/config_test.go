package config

import (
	"os"
	"path/filepath"
	"testing"
)

const testYAML = `
floors:
  - id: "16"
    name: "16"
    locations:
      - id: office
        name: Офис
        segments:
          - id: light
            name: Свет
            system: lighting
            nodes:
              - {id: a, name: A, kind: light, driver: "ha:x", ref: switch.a}
              - {id: b, name: B, kind: light, driver: "ha:x", ref: switch.b}
              - {id: c, name: C, kind: light, driver: "ha:x", ref: switch.c}
          - id: extra
            name: Доп
            system: lighting
            nodes:
              - {id: d, name: D, kind: light, driver: "ha:x", ref: switch.d}
`

func write(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "plant.yaml")
	if err := os.WriteFile(p, []byte(testYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func names(s *Segment) (out []string) {
	for _, n := range s.Nodes {
		out = append(out, n.Name)
	}
	return
}

func TestBuildOverrides(t *testing.T) {
	path := write(t)
	p, err := Build(path, []Override{
		{FullID: "office.light.c", Source: "yaml", Segment: "office.light", Name: "C", Sort: 5},                // reorder: first
		{FullID: "office.light.b", Source: "yaml", Segment: "office.extra", Name: "B2", Zone: "Z", Sort: 1},    // move + rename + zone
		{FullID: "office.light.a", Source: "yaml", Segment: "office.light", Name: "A", Hidden: true, Sort: 10}, // hide
		{FullID: "office.extra.d", Source: "yaml", Deleted: true},                                              // delete
		{FullID: "office.extra.u1", Source: "user", Segment: "office.extra", Name: "New", Kind: "relay", Driver: "heating", Ref: "_raw/23", Sort: 20},
		{FullID: "office.gone.x", Source: "yaml", Name: "ghost"}, // override of a node no longer in YAML: ignored
	})
	if err != nil {
		t.Fatal(err)
	}
	light, extra := p.Segments["office.light"], p.Segments["office.extra"]
	if got := names(light); len(got) != 2 || got[0] != "C" || got[1] != "A" {
		t.Fatalf("light order = %v", got)
	}
	if !p.Nodes["office.light.a"].Hidden {
		t.Fatal("A must be hidden")
	}
	if got := names(extra); len(got) != 2 || got[0] != "B2" || got[1] != "New" {
		t.Fatalf("extra = %v", got)
	}
	b := p.Nodes["office.light.b"]
	if b.Segment != "office.extra" || b.Zone != "Z" || b.System != "lighting" {
		t.Fatalf("moved node: %+v", b)
	}
	if _, ok := p.Nodes["office.extra.d"]; ok {
		t.Fatal("D must be deleted")
	}
	if u := p.Nodes["office.extra.u1"]; u == nil || u.Kind != "relay" || u.Ref != "_raw/23" || u.Source != "user" {
		t.Fatalf("user node: %+v", u)
	}
}

func TestStructureOverrides(t *testing.T) {
	path := write(t)
	p, err := BuildWith(path,
		[]Override{{FullID: "hall.lamps.u1", Source: "user", Segment: "hall.lamps", Name: "Лампа", Kind: "light", Driver: "ha:x", Ref: "switch.z", Sort: 10}},
		[]StructOverride{
			{Kind: "floor", ID: "1", Source: "user", Name: "1 этаж", Sort: 5},                   // new floor, first
			{Kind: "location", ID: "hall", Source: "user", Parent: "1", Name: "Холл", Sort: 10}, // new location on it
			{Kind: "segment", ID: "hall.lamps", Source: "user", Parent: "hall", Name: "Свет", System: "lighting", Sort: 10},
			{Kind: "location", ID: "office", Source: "yaml", Parent: "16", Name: "Офис 2", Sort: 10}, // rename
			{Kind: "segment", ID: "office.extra", Source: "yaml", Parent: "office", Name: "Доп", Deleted: true},
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Floors) != 2 || p.Floors[0].ID != "1" || p.Floors[0].Locations[0].Name != "Холл" {
		t.Fatalf("floors: %+v", p.Floors[0])
	}
	if p.Locations["office"].Name != "Офис 2" {
		t.Fatal("rename")
	}
	if p.Segments["office.extra"] != nil {
		t.Fatal("segment must be deleted")
	}
	if n := p.Nodes["hall.lamps.u1"]; n == nil || n.Location != "hall" || n.System != "lighting" {
		t.Fatalf("device in new segment: %+v", n)
	}
	// move location to another floor
	p2, _ := BuildWith(path, nil, []StructOverride{{Kind: "floor", ID: "1", Source: "user", Name: "1", Sort: 5},
		{Kind: "location", ID: "office", Source: "yaml", Parent: "1", Name: "Офис", Sort: 10}})
	if p2.Locations["office"].Floor != "1" || len(p2.Floors[1].Locations) != 0 {
		t.Fatal("move location")
	}
}

func TestBuildWithoutOverridesKeepsYAMLOrder(t *testing.T) {
	p, err := Build(write(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(p.Segments["office.light"]); len(got) != 3 || got[0] != "A" || got[2] != "C" {
		t.Fatalf("order = %v", got)
	}
}
