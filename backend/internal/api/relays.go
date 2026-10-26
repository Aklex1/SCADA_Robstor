package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"scada/internal/drivers"
	"scada/internal/store"
)

// RS-485 relays behind a Modbus controller (converter): address read/set (one relay on the line), scan,
// test switching, and the converter's list of READY relays (setting "relays:<controller>"). A ready relay is
// placed into a section / zone like any controller device: «+ устройство» → controller → device
// (POST /api/devices, driver = controller, ref "coil:<addr>").

type readyRelay struct {
	Address int    `json:"address"`
	Kind    string `json:"kind"` // fan | valve | relay
	Name    string `json:"name"`
}

func (a *API) readyRelays(ctx context.Context, driver string) []readyRelay {
	var list []readyRelay
	_, _ = a.Store.GetSetting(ctx, "relays:"+driver, &list)
	sort.Slice(list, func(i, j int) bool { return list[i].Address < list[j].Address })
	return list
}

// relayEntities: the ready relays as devices of the controller (the «add device» pickers).
func (a *API) relayEntities(ctx context.Context, driver string) []drivers.Entity {
	out := []drivers.Entity{}
	for _, r := range a.readyRelays(ctx, driver) {
		out = append(out, drivers.Entity{Ref: "coil:" + strconv.Itoa(r.Address), Name: r.Name, Kind: r.Kind,
			State: "адрес " + strconv.Itoa(r.Address), Group: "Реле RS-485"})
	}
	return out
}

type relayCtl interface {
	Rtu() bool
	RelayTest(slave int, op string) (string, error)
	RelayScan(to int) ([]map[string]any, error)
	RelayReadAddress() (int, error)
	RelaySetAddress(addr int) error
}

func (a *API) relays(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("driver")
	m, ok := a.Hub.Driver(name).(relayCtl)
	if !ok {
		fail(w, 404, "контроллер не Modbus или отключён")
		return
	}
	var req struct {
		Op      string `json:"op"` // read_address | set_address | scan | test | ready_add | ready_del
		Address int    `json:"address"`
		To      int    `json:"to"`
		Action  string `json:"action"` // test: read | on | off
		Kind    string `json:"kind"`   // ready_add
		Name    string `json:"name"`
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	journal := func(msg string) {
		a.Hub.Journal(r.Context(), store.JournalEntry{Category: "config", Username: actor(r).User, Source: "ui",
			Message: "RS-485 реле " + a.Hub.DriverTitle(name) + ": " + msg})
	}
	switch req.Op {
	case "read_address":
		addr, err := m.RelayReadAddress()
		if err != nil {
			fail(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"address": addr})
	case "set_address":
		if err := m.RelaySetAddress(req.Address); err != nil {
			fail(w, 502, err.Error())
			return
		}
		journal(fmt.Sprintf("адрес реле изменён на %d", req.Address))
		addr, err := m.RelayReadAddress() // check
		if err != nil {
			writeJSON(w, 200, map[string]any{"address": nil, "warning": "адрес отправлен, проверка не ответила: " + err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"address": addr})
	case "scan":
		list, err := m.RelayScan(req.To)
		if err != nil && len(list) == 0 {
			fail(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"found": list})
	case "test":
		if req.Action != "read" && req.Action != "on" && req.Action != "off" {
			fail(w, 400, "действие: read | on | off")
			return
		}
		st, err := m.RelayTest(req.Address, req.Action)
		if err != nil {
			fail(w, 502, fmt.Sprintf("адрес %d: %v", req.Address, err))
			return
		}
		if req.Action != "read" {
			journal(fmt.Sprintf("тест адреса %d: %s", req.Address, req.Action))
		}
		writeJSON(w, 200, map[string]any{"state": st})
	case "ready_add", "ready_del":
		list := a.readyRelays(r.Context(), name)
		ref := "coil:" + strconv.Itoa(req.Address)
		var keep []readyRelay
		for _, x := range list {
			if x.Address != req.Address {
				keep = append(keep, x)
			}
		}
		if req.Op == "ready_add" {
			req.Name = strings.TrimSpace(req.Name)
			if req.Address < 1 || req.Address > 247 || req.Name == "" || (req.Kind != "fan" && req.Kind != "valve" && req.Kind != "relay") {
				fail(w, 400, "нужны адрес 1…247, тип и название")
				return
			}
			if len(keep) != len(list) {
				fail(w, 409, fmt.Sprintf("адрес %d уже в списке готовых", req.Address))
				return
			}
			keep = append(keep, readyRelay{req.Address, req.Kind, req.Name})
			journal(fmt.Sprintf("в список готовых: адрес %d «%s»", req.Address, req.Name))
		} else {
			for _, n := range a.Hub.P().Nodes {
				if n.Driver == name && n.Ref == ref {
					fail(w, 409, fmt.Sprintf("реле используется: «%s» — сначала уберите прибор из раздела", n.Name))
					return
				}
			}
			journal(fmt.Sprintf("удалено из списка готовых: адрес %d", req.Address))
		}
		if keep == nil {
			keep = []readyRelay{}
		}
		if err := a.Store.SetSetting(r.Context(), "relays:"+name, keep, actor(r).User); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ready": keep})
	default:
		fail(w, 400, "неизвестная операция")
	}
}

func (a *API) relaysInfo(w http.ResponseWriter, r *http.Request) {
	m, ok := a.Hub.Driver(r.PathValue("driver")).(relayCtl)
	if !ok {
		fail(w, 404, "контроллер не Modbus или отключён")
		return
	}
	writeJSON(w, 200, map[string]any{"rtu": m.Rtu(), "ready": a.readyRelays(r.Context(), r.PathValue("driver"))})
}
