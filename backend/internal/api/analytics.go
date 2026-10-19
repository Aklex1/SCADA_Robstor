package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"scada/internal/core"
	"scada/internal/store"
)

// Analysis export of a location for a period (CSV for Excel, «;»-separated, UTF-8 with BOM): every state change
// of its devices and sensors, the street, the ITP supply, and the decisions of its scenarios (auto_log).

func (a *API) analyticsCSV(w http.ResponseWriter, r *http.Request) {
	locID := r.PathValue("location")
	sc, p := a.scopeOf(r), a.Hub.P()
	loc := p.Locations[locID]
	if loc == nil || !sc.loc(locID) {
		fail(w, 404, "локация не найдена")
		return
	}
	to := time.Now()
	from := to.Add(-24 * time.Hour)
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("from")); err == nil {
		from = v
	}
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("to")); err == nil {
		to = v
	}
	if !from.Before(to) || to.Sub(from) > 93*24*time.Hour {
		fail(w, 400, "период выгрузки: до 93 дней")
		return
	}

	type meta struct{ name, zone, kind, segment string }
	nodes := map[string]meta{}
	var ids []string
	for _, s := range loc.Segments {
		for _, n := range s.Nodes {
			if sc.node(p, n.FullID) && n.Kind != "action" {
				nodes[n.FullID] = meta{n.Name, n.Zone, n.Kind, s.Name}
				ids = append(ids, n.FullID)
			}
		}
	}
	if p.StreetTemperature != nil {
		nodes[core.StreetID] = meta{"Улица", "", "sensor", "внешнее"}
		ids = append(ids, core.StreetID)
	}
	for _, s := range p.Segments { // ITP supply: the heating-season sign
		if s.Device != nil && s.Device.Type == "trm1032m" {
			for _, n := range s.Nodes {
				if strings.HasSuffix(n.ID, "_t") || strings.HasSuffix(n.ID, "_sp") {
					nodes[n.FullID] = meta{"ИТП: " + n.Name, "", "sensor", "ИТП"}
					ids = append(ids, n.FullID)
				}
			}
		}
	}
	states, err := a.Store.StateLog(r.Context(), ids, from, to)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	decisions, err := a.Store.AutoLog(r.Context(), locID, from, to)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}

	type row struct {
		ts                                   time.Time
		kind, id, name, zone, section, value string
		num                                  string
		detail                               string
	}
	var rows []row
	for _, s := range states {
		m := nodes[s.NodeID]
		num := ""
		if s.Num != nil {
			num = strings.Replace(strconv.FormatFloat(*s.Num, 'f', -1, 64), ".", ",", 1)
		}
		rows = append(rows, row{s.TS, "состояние", s.NodeID, m.name, m.zone, m.segment, s.Value, num, m.kind})
	}
	for _, d := range decisions {
		var dec struct {
			Value    *float64       `json:"value"`
			SP       *float64       `json:"sp"`
			Action   string         `json:"action"`
			Warning  string         `json:"warning"`
			Enabled  bool           `json:"enabled"`
			InputAge map[string]int `json:"input_age_s"`
			Outputs  map[string][]struct {
				Name, Value string
				Auto        bool
			} `json:"outputs"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(d.Data, &dec)
		num := ""
		if dec.Value != nil {
			num = strings.Replace(strconv.FormatFloat(*dec.Value, 'f', 2, 64), ".", ",", 1)
		}
		var parts []string
		if dec.SP != nil {
			parts = append(parts, fmt.Sprintf("уставка=%g", *dec.SP))
		}
		if !dec.Enabled {
			parts = append(parts, "сценарий выключен")
		}
		if dec.Warning != "" {
			parts = append(parts, "предупреждение="+dec.Warning)
		}
		roles := make([]string, 0, len(dec.Outputs))
		for role := range dec.Outputs {
			roles = append(roles, role)
		}
		sort.Strings(roles)
		for _, role := range roles {
			var o []string
			for _, x := range dec.Outputs[role] {
				o = append(o, fmt.Sprintf("%s=%s%s", x.Name, x.Value, map[bool]string{true: "(А)", false: "(Р)"}[x.Auto]))
			}
			parts = append(parts, role+": "+strings.Join(o, ", "))
		}
		for k, v := range dec.InputAge {
			parts = append(parts, fmt.Sprintf("возраст %s=%d с", k, v))
		}
		pk := make([]string, 0, len(dec.Params))
		for k := range dec.Params {
			pk = append(pk, k)
		}
		sort.Strings(pk)
		var pp []string
		for _, k := range pk {
			pp = append(pp, fmt.Sprintf("%s=%v", k, dec.Params[k]))
		}
		parts = append(parts, "параметры: "+strings.Join(pp, ", "))
		rows = append(rows, row{d.TS, "решение сценария", "auto:" + strconv.FormatInt(d.AutoID, 10), d.Name, "", d.Type, dec.Action, num, strings.Join(parts, "; ")})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].ts.Before(rows[j].ts) })

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="scada-%s-%s.csv"`, locID, from.In(a.TZ).Format("2006-01-02")))
	_, _ = w.Write([]byte("\xEF\xBB\xBF")) // BOM: Excel opens UTF-8 correctly
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	_ = cw.Write([]string{"время", "запись", "id", "название", "зона", "раздел / тип", "значение", "число", "подробности"})
	for _, x := range rows {
		_ = cw.Write([]string{x.ts.In(a.TZ).Format("2006-01-02 15:04:05"), x.kind, x.id, x.name, x.zone, x.section, x.value, x.num, x.detail})
	}
	cw.Flush()
}

// decisions: the scenario decision log of a location for the period (charts window, «Решения регулятора»).
func (a *API) decisions(w http.ResponseWriter, r *http.Request) {
	locID := r.PathValue("location")
	sc, p := a.scopeOf(r), a.Hub.P()
	if p.Locations[locID] == nil || !sc.loc(locID) {
		fail(w, 404, "локация не найдена")
		return
	}
	to := time.Now()
	from := to.Add(-24 * time.Hour)
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("from")); err == nil {
		from = v
	}
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("to")); err == nil {
		to = v
	}
	if !from.Before(to) || to.Sub(from) > 93*24*time.Hour {
		fail(w, 400, "период: до 93 дней")
		return
	}
	rows, err := a.Store.AutoLog(r.Context(), locID, from, to)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if rows == nil {
		rows = []store.AutoLogRow{}
	}
	writeJSON(w, 200, rows)
}
