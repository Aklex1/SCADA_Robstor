package api

import (
	"net/http"

	"scada/internal/core"
)

// Heating season and the per-unit «блокировать охлаждение во время отопительного сезона».

func (a *API) seasonGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Season.Status())
}

func (a *API) seasonSave(w http.ResponseWriter, r *http.Request) {
	var p core.SeasonParams
	if decode(r, &p) != nil {
		fail(w, 400, "неверные параметры")
		return
	}
	if err := a.Season.SaveParams(r.Context(), actor(r), p); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, a.Season.Status())
}

func (a *API) seasonBlock(w http.ResponseWriter, r *http.Request) {
	var b struct {
		On bool `json:"on"`
	}
	if decode(r, &b) != nil {
		fail(w, 400, "неверные параметры")
		return
	}
	if err := a.Season.SetBlock(r.Context(), actor(r), r.PathValue("node"), b.On); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, a.Season.Status())
}
