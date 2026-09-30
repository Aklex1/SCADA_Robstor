package api

import (
	"errors"
	"net/http"
	"strings"

	"scada/internal/core"
	"scada/internal/store"
)

// SSH access of SCADA to a JetHub + replacement of a failed controller (admin).
// Passwords arrive only in request bodies, are used once and never stored or logged.

func (a *API) sshGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	pub, err := a.Ctrls.SSHPublicKey(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	host, ok, err := a.Ctrls.SSHStatus(r.Context(), id)
	res := map[string]any{"host": host, "ok": ok, "public_key": pub}
	if err != nil {
		res["error"] = err.Error()
	}
	writeJSON(w, 200, res)
}

func (a *API) sshInstall(w http.ResponseWriter, r *http.Request) {
	var req struct{ Password string }
	if decode(r, &req) != nil || req.Password == "" {
		fail(w, 400, "нужен пароль root контроллера")
		return
	}
	host, _, _ := a.Ctrls.SSHStatus(r.Context(), r.PathValue("id"))
	if host == "" {
		fail(w, 404, "контроллер не найден")
		return
	}
	if err := a.Ctrls.InstallKey(r.Context(), host, req.Password); err != nil {
		fail(w, 400, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: "SSH-ключ SCADA установлен на контроллер «" + a.Hub.DriverTitle(r.PathValue("id")) + "» (" + host + ")"})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) backupSets(w http.ResponseWriter, r *http.Request) {
	if a.CtrlBackups == nil {
		writeJSON(w, 200, []core.BackupSet{})
		return
	}
	writeJSON(w, 200, a.CtrlBackups.Backups(r.PathValue("id")))
}

func replaceErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrBadRequest):
		fail(w, 400, err.Error())
	case errors.Is(err, core.ErrUnknownNode):
		fail(w, 404, "контроллер не найден")
	default:
		fail(w, 409, err.Error())
	}
}

func (a *API) replaceProbe(w http.ResponseWriter, r *http.Request) {
	var req core.ProbeRequest
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	res, err := a.Ctrls.Probe(r.Context(), a.CtrlBackups, r.PathValue("id"), req)
	if err != nil {
		replaceErr(w, err)
		return
	}
	if res.SSH == "password_installed" {
		a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
			Message: "SSH-ключ SCADA установлен на новый контроллер " + res.IP + " (замена «" + a.Hub.DriverTitle(r.PathValue("id")) + "»)"})
	}
	writeJSON(w, 200, res)
}

func (a *API) replaceStart(w http.ResponseWriter, r *http.Request) {
	var req core.ReplaceRequest
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	req.IP = strings.TrimSpace(req.IP)
	j, err := a.Ctrls.StartReplace(r.Context(), actor(r), a.CtrlBackups, r.PathValue("id"), req)
	if err != nil {
		replaceErr(w, err)
		return
	}
	writeJSON(w, 200, j.Snapshot())
}

func (a *API) replaceStatus(w http.ResponseWriter, r *http.Request) {
	j := a.Ctrls.ReplaceJob(r.PathValue("id"))
	if j == nil {
		writeJSON(w, 200, nil)
		return
	}
	writeJSON(w, 200, j.Snapshot())
}
