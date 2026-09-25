package api

import (
	"errors"
	"net/http"

	"scada/internal/core"
)

// Backups of full controller configurations (admin, «Контроллеры»).

func (a *API) ctrlBackupList(w http.ResponseWriter, r *http.Request) {
	if a.CtrlBackups == nil {
		writeJSON(w, 200, []core.CtrlBackupInfo{})
		return
	}
	list, err := a.CtrlBackups.List(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) ctrlBackupSave(w http.ResponseWriter, r *http.Request) {
	var c core.CtrlBackupCfg
	if decode(r, &c) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := a.CtrlBackups.Configure(r.Context(), actor(r), r.PathValue("id"), c); err != nil {
		code := 500
		if errors.Is(err, core.ErrBadRequest) {
			code = 400
		}
		fail(w, code, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) ctrlBackupRun(w http.ResponseWriter, r *http.Request) {
	st, err := a.CtrlBackups.Run(r.Context(), actor(r), r.PathValue("id"))
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, st)
}
