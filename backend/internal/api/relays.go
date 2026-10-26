package api

import (
	"fmt"
	"net/http"

	"scada/internal/store"
)

// RS-485 relays behind a Modbus controller (converter): address read/set (one relay on the line), scan,
// test switching. Adding a relay as a device goes through POST /api/devices (driver = controller, ref "coil:<addr>").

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
		Op      string `json:"op"` // read_address | set_address | scan | test
		Address int    `json:"address"`
		To      int    `json:"to"`
		Action  string `json:"action"` // test: read | on | off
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
	writeJSON(w, 200, map[string]any{"rtu": m.Rtu()})
}
