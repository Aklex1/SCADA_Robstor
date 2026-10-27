package api

import (
	"errors"
	"net/http"
	"sort"

	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/drivers"
)

func devErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrUnknownNode):
		fail(w, 404, "устройство не найдено")
	case errors.Is(err, core.ErrBadRequest):
		fail(w, 400, err.Error())
	default:
		fail(w, 400, err.Error())
	}
}

// all devices incl. hidden, plus deleted ones (for restore)
func (a *API) devicesList(w http.ResponseWriter, r *http.Request) {
	p := a.Hub.P()
	nodes := make([]*config.Node, 0, len(p.Nodes))
	for _, n := range p.Nodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Segment != nodes[j].Segment {
			return nodes[i].Segment < nodes[j].Segment
		}
		return nodes[i].Sort < nodes[j].Sort
	})
	deleted, err := a.Devices.Deleted(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": nodes, "deleted": deleted})
}

func (a *API) deviceAdd(w http.ResponseWriter, r *http.Request) {
	var s core.DeviceSpec
	if decode(r, &s) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	id, err := a.Devices.Add(r.Context(), actor(r), s)
	if err != nil {
		devErr(w, err)
		return
	}
	a.syncZones(r)
	writeJSON(w, 200, map[string]string{"id": id})
}

func (a *API) deviceUpdate(w http.ResponseWriter, r *http.Request) {
	var s core.DeviceSpec
	if decode(r, &s) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := a.Devices.Update(r.Context(), actor(r), r.PathValue("id"), s); err != nil {
		devErr(w, err)
		return
	}
	a.syncZones(r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) deviceDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.Devices.Delete(r.Context(), actor(r), r.PathValue("id"), true); err != nil {
		devErr(w, err)
		return
	}
	a.syncZones(r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) deviceRestore(w http.ResponseWriter, r *http.Request) {
	if err := a.Devices.Delete(r.Context(), actor(r), r.PathValue("id"), false); err != nil {
		devErr(w, err)
		return
	}
	a.syncZones(r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) deviceMove(w http.ResponseWriter, r *http.Request) {
	var req struct{ ID, Segment, Zone, Before string }
	if decode(r, &req) != nil || req.ID == "" {
		fail(w, 400, "нужен id")
		return
	}
	if err := a.Devices.Move(r.Context(), actor(r), req.ID, req.Segment, req.Zone, req.Before); err != nil {
		devErr(w, err)
		return
	}
	a.syncZones(r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) sources(w http.ResponseWriter, r *http.Request) {
	on, _ := a.Hub.DriverStatus()
	type src struct {
		Driver   string `json:"driver"`
		Title    string `json:"title"`
		Online   bool   `json:"online"`
		Browse   bool   `json:"browse"`
		RawRelay bool   `json:"raw_relay"` // can add a Modbus relay by bus address
	}
	var out []src
	for name, online := range on {
		_, browse := a.Hub.Driver(name).(drivers.Browser)
		if _, relays := a.Hub.Driver(name).(relayCtl); relays {
			browse = true // the converter's ready RS-485 relays
		}
		out = append(out, src{Driver: name, Title: a.Hub.DriverTitle(name), Online: online, Browse: browse, RawRelay: a.Ctrls.HasBridge(name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	writeJSON(w, 200, out)
}

func (a *API) sourceEntities(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("driver")
	var list []drivers.Entity
	if _, ok := a.Hub.Driver(name).(relayCtl); ok {
		list = a.relayEntities(r.Context(), name)
	} else {
		b, ok := a.Hub.Driver(name).(drivers.Browser)
		if !ok {
			fail(w, 404, "источник не поддерживает список устройств")
			return
		}
		var err error
		if list, err = b.Browse(r.Context()); err != nil {
			fail(w, 502, err.Error())
			return
		}
	}
	used := map[string]string{}
	for _, n := range a.Hub.P().Nodes {
		if n.Driver == name && n.Ref != "" {
			used[n.Ref] = n.Name
		}
	}
	type row struct {
		drivers.Entity
		UsedBy string `json:"used_by,omitempty"`
	}
	out := make([]row, 0, len(list))
	for _, e := range list {
		out = append(out, row{Entity: e, UsedBy: used[e.Ref]})
	}
	writeJSON(w, 200, out)
}

func (a *API) setLayout(w http.ResponseWriter, r *http.Request) {
	var l core.Layout
	if decode(r, &l) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := a.Devices.SetLayout(r.Context(), actor(r), r.PathValue("segment"), l); err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- controllers

func (a *API) controllersList(w http.ResponseWriter, r *http.Request) {
	list, err := a.Ctrls.List(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"controllers": list, "types": core.ControllerTypes})
}

func (a *API) controllerTest(w http.ResponseWriter, r *http.Request) {
	var s core.ControllerSpec
	if decode(r, &s) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	ok, msg := a.Ctrls.Test(r.Context(), s)
	writeJSON(w, 200, map[string]any{"ok": ok, "message": msg})
}

func (a *API) controllerSave(w http.ResponseWriter, r *http.Request) {
	var s core.ControllerSpec
	if decode(r, &s) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	s.ID = r.PathValue("id")
	id, err := a.Ctrls.Save(r.Context(), actor(r), s)
	if err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"id": id})
}

func (a *API) controllerDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.Ctrls.Delete(r.Context(), actor(r), r.PathValue("id"), r.URL.Query().Get("devices") == "delete"); err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- building structure

func (a *API) structureAdd(w http.ResponseWriter, r *http.Request) {
	var s core.StructSpec
	if decode(r, &s) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	id, err := a.Devices.AddStructure(r.Context(), actor(r), s)
	if err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"id": id})
}

func (a *API) structureUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		core.StructSpec
		Dir int `json:"dir"`
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := a.Devices.UpdateStructure(r.Context(), actor(r), r.PathValue("kind"), r.PathValue("id"), req.StructSpec, req.Dir); err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) structureDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.Devices.DeleteStructure(r.Context(), actor(r), r.PathValue("kind"), r.PathValue("id")); err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// syncZones: the zone heating scenarios of UI-built sections follow the devices of their zones.
func (a *API) syncZones(r *http.Request) {
	if a.Auto != nil {
		a.Auto.SyncHeatingZones(r.Context(), actor(r))
	}
}

// heatingZone: POST /api/heating-zones {segment, zone, sensor, setpoint} — the zone's «Отопление зоны» scenario.
func (a *API) heatingZone(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Segment, Zone, Sensor string
		Setpoint              float64
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	id, err := a.Auto.HeatingZoneSetup(r.Context(), actor(r), req.Segment, req.Zone, req.Sensor, req.Setpoint)
	if err != nil {
		devErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": id})
}
