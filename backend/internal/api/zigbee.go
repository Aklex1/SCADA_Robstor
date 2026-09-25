package api

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"scada/internal/drivers"
	"scada/internal/store"
)

// Zigbee service window (admin): pairing on a JetHub's Zigbee2MQTT and naming the joined devices.

type zigbeeCtl interface {
	ZigbeeStatus() drivers.ZigbeeStatus
	PermitJoin(seconds int) error
	RenameZigbee(ieee, name string) error
}

// expected Zigbee names: nodes of this driver with refs "z2m:<name>/<prop>"
type zbExpected struct {
	Name     string `json:"name"`
	Node     string `json:"node"`
	Title    string `json:"title"`
	Location string `json:"location"`
}

func (a *API) zigbeeOf(w http.ResponseWriter, r *http.Request) (zigbeeCtl, string, bool) {
	name := r.PathValue("driver")
	z, ok := a.Hub.Driver(name).(zigbeeCtl)
	if !ok {
		fail(w, 404, "у этого контроллера нет Zigbee2MQTT")
		return nil, name, false
	}
	return z, name, true
}

func (a *API) zigbeeGet(w http.ResponseWriter, r *http.Request) {
	z, name, ok := a.zigbeeOf(w, r)
	if !ok {
		return
	}
	var exp []zbExpected
	seen := map[string]bool{}
	p := a.Hub.P()
	ids := make([]string, 0, len(p.Nodes))
	for id := range p.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := p.Nodes[id]
		if n.Driver != name || !strings.HasPrefix(n.Ref, "z2m:") {
			continue
		}
		dev := strings.TrimPrefix(n.Ref, "z2m:")
		if i := strings.LastIndex(dev, "/"); i > 0 {
			dev = dev[:i]
		}
		if seen[dev] {
			continue
		}
		seen[dev] = true
		loc := ""
		if l := p.Locations[n.Location]; l != nil {
			loc = l.Name
		}
		exp = append(exp, zbExpected{Name: dev, Node: n.FullID, Title: n.Name, Location: loc})
	}
	writeJSON(w, 200, map[string]any{"driver": name, "title": a.Hub.DriverTitle(name), "status": z.ZigbeeStatus(), "expected": exp})
}

func (a *API) zigbeePermit(w http.ResponseWriter, r *http.Request) {
	z, name, ok := a.zigbeeOf(w, r)
	if !ok {
		return
	}
	var req struct{ Seconds int }
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := z.PermitJoin(req.Seconds); err != nil {
		fail(w, 502, err.Error())
		return
	}
	msg := "Zigbee " + a.Hub.DriverTitle(name) + ": сопряжение закрыто"
	if req.Seconds > 0 {
		msg = "Zigbee " + a.Hub.DriverTitle(name) + ": открыто сопряжение на " + strconv.Itoa(req.Seconds) + " с"
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui", Message: msg})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) zigbeeRename(w http.ResponseWriter, r *http.Request) {
	z, name, ok := a.zigbeeOf(w, r)
	if !ok {
		return
	}
	var req struct{ IEEE, Name string }
	if decode(r, &req) != nil || req.IEEE == "" {
		fail(w, 400, "нужны ieee и name")
		return
	}
	if err := z.RenameZigbee(strings.TrimSpace(req.IEEE), strings.TrimSpace(req.Name)); err != nil {
		fail(w, 400, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: "Zigbee " + a.Hub.DriverTitle(name) + ": устройство " + req.IEEE + " названо «" + req.Name + "»"})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- RS-485 line test

type modbusCtl interface {
	ModbusBridges() []drivers.ModbusBridge
	ModbusTest(base string, slaves []int, scanTo int, allPorts bool) error
}

func (a *API) modbusGet(w http.ResponseWriter, r *http.Request) {
	m, ok := a.Hub.Driver(r.PathValue("driver")).(modbusCtl)
	if !ok {
		fail(w, 404, "у этого контроллера нет моста RS-485")
		return
	}
	writeJSON(w, 200, map[string]any{"bridges": m.ModbusBridges()})
}

func (a *API) modbusTest(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("driver")
	m, ok := a.Hub.Driver(name).(modbusCtl)
	if !ok {
		fail(w, 404, "у этого контроллера нет моста RS-485")
		return
	}
	var req struct {
		Base     string `json:"base"`
		Slaves   []int  `json:"slaves"`
		ScanTo   int    `json:"scan_to"`
		AllPorts bool   `json:"all_ports"`
	}
	if decode(r, &req) != nil || len(req.Slaves) > 32 || req.ScanTo < 0 || req.ScanTo > 247 {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := m.ModbusTest(req.Base, req.Slaves, req.ScanTo, req.AllPorts); err != nil {
		fail(w, 502, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Category: "config", Username: actor(r).User, Source: "ui",
		Message: "RS-485 " + a.Hub.DriverTitle(name) + ": тест линии"})
	writeJSON(w, 200, map[string]bool{"ok": true})
}
