package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"scada/internal/config"
	"scada/internal/core"
)

// Temperature charts of a location: every temperature sensor (and the street), averaged per time bucket,
// with the periods when heating / air conditioning worked underneath.

type chartSeries struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Zone   string `json:"zone,omitempty"`
	Street bool   `json:"street,omitempty"`
	Points any    `json:"points"`
}

type chartActivity struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Kind      string      `json:"kind"`
	Zone      string      `json:"zone,omitempty"`
	Intervals [][3]string `json:"intervals"` // from, to, state (RFC3339)
}

func isTempSensor(n *config.Node) bool {
	if n.Kind != "sensor" || n.Hidden {
		return false
	}
	u := strings.ToLower(n.Unit)
	return strings.Contains(u, "°") || strings.Contains(strings.ToLower(n.Ref), "temperature") || strings.HasSuffix(n.ID, "_t") ||
		strings.Contains(strings.ToLower(n.Name), "температур")
}

// working: a state that means «heats / cools / blows»
func working(kind, v string) bool {
	switch kind {
	case "climate":
		return v != "off" && v != "unavailable" && v != "unknown" && v != ""
	case "cover":
		return v == "open"
	}
	return v == "on"
}

func (a *API) charts(w http.ResponseWriter, r *http.Request) {
	locID := r.PathValue("location")
	sc, p := a.scopeOf(r), a.Hub.P()
	loc := p.Locations[locID]
	if loc == nil || !sc.loc(locID) {
		fail(w, 404, "локация не найдена")
		return
	}
	to := time.Now()
	from := to.Add(-24 * time.Hour)
	q := r.URL.Query()
	if v, err := time.Parse(time.RFC3339, q.Get("from")); err == nil {
		from = v
	}
	if v, err := time.Parse(time.RFC3339, q.Get("to")); err == nil {
		to = v
	}
	if !from.Before(to) || to.Sub(from) > 400*24*time.Hour {
		fail(w, 400, "период: от 1 минуты до 400 дней")
		return
	}
	points, _ := strconv.Atoi(q.Get("points"))
	if points < 10 || points > 1000 {
		points = 300
	}
	bucket := max(60, int(to.Sub(from).Seconds())/points)

	var ids []string
	series := []chartSeries{}
	activity := []chartActivity{}
	for _, s := range loc.Segments {
		heat := s.System == "heating" || s.System == "hvac"
		for _, n := range s.Nodes {
			if !sc.node(p, n.FullID) {
				continue
			}
			if isTempSensor(n) {
				ids = append(ids, n.FullID)
				series = append(series, chartSeries{ID: n.FullID, Name: n.Name, Zone: n.Zone})
			} else if heat && !n.Hidden && (n.Kind == "fan" || n.Kind == "valve" || n.Kind == "relay" || n.Kind == "climate") {
				activity = append(activity, chartActivity{ID: n.FullID, Name: n.Name, Kind: n.Kind, Zone: n.Zone, Intervals: [][3]string{}})
			}
		}
	}
	if p.StreetTemperature != nil {
		ids = append(ids, core.StreetID)
		series = append(series, chartSeries{ID: core.StreetID, Name: "Улица", Street: true})
	}
	data, err := a.Store.Buckets(r.Context(), ids, from, to, bucket)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	for i := range series {
		series[i].Points = data[series[i].ID]
		if series[i].Points == nil {
			series[i].Points = []any{}
		}
	}
	for i := range activity {
		ch, err := a.Store.Changes(r.Context(), activity[i].ID, from, to)
		if err != nil {
			continue
		}
		var start time.Time
		state := ""
		for _, c := range ch {
			on := working(activity[i].Kind, c.Value)
			if on && start.IsZero() {
				start, state = c.TS, c.Value
			} else if !on && !start.IsZero() {
				activity[i].Intervals = append(activity[i].Intervals, [3]string{start.Format(time.RFC3339), c.TS.Format(time.RFC3339), state})
				start = time.Time{}
			}
		}
		if !start.IsZero() {
			activity[i].Intervals = append(activity[i].Intervals, [3]string{start.Format(time.RFC3339), to.Format(time.RFC3339), state})
		}
	}
	writeJSON(w, 200, map[string]any{"location": loc.Name, "from": from, "to": to, "bucket_sec": bucket, "series": series, "activity": activity})
}
