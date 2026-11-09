package core

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"scada/internal/config"
)

// Heating zones of sections built in the UI (no yaml regulator): one «Отопление зоны» scenario per zone, like the
// restaurant. The scenario is created by the admin with the zone's temperature sensor; afterwards its outputs follow
// the zone — fans / valves added to, moved into or removed from the zone are picked up by SyncHeatingZones.

func zoneOutputs(seg *config.Segment, zone string) (fans, valves []string) {
	for _, n := range seg.Nodes {
		if n.Zone != zone || n.Deleted {
			continue
		}
		switch n.Kind {
		case "fan":
			fans = append(fans, n.FullID)
		case "valve":
			valves = append(valves, n.FullID)
		}
	}
	sort.Strings(fans)
	sort.Strings(valves)
	return
}

// zoneOf: the zone of a heating scenario inside the section (by its outputs, else by its sensor).
func zoneOf(p *config.Plant, seg *config.Segment, a *Automation) (string, bool) {
	for _, ids := range a.Outputs {
		for _, id := range ids {
			if n := p.Nodes[id]; n != nil && n.Segment == seg.FullID && n.Zone != "" {
				return n.Zone, true
			}
		}
	}
	if n := p.Nodes[a.Inputs["temp"]]; n != nil && n.Segment == seg.FullID && n.Zone != "" {
		return n.Zone, true
	}
	return "", false
}

// HeatingZoneSetup creates (or rebinds) the scenario of a zone: sensor + all fans / valves of the zone.
func (e *Engine) HeatingZoneSetup(ctx context.Context, actor Actor, segment, zone, sensor string, setpoint float64) (int64, error) {
	p := e.hub.P()
	seg := p.Segments[segment]
	zone = strings.TrimSpace(zone)
	if seg == nil || seg.System != "heating" || zone == "" {
		return 0, fmt.Errorf("%w: нужен раздел «Отопление» и зона", ErrBadRequest)
	}
	if n := p.Nodes[sensor]; n == nil || (n.Kind != "sensor" && n.Kind != "climate") {
		return 0, fmt.Errorf("%w: выберите датчик температуры", ErrBadRequest)
	}
	if setpoint < 10 || setpoint > 30 {
		setpoint = 21
	}
	fans, valves := zoneOutputs(seg, zone)
	if len(fans)+len(valves) == 0 {
		return 0, fmt.Errorf("%w: в зоне «%s» нет тепловентиляторов и клапанов", ErrBadRequest, zone)
	}
	timeout := 60.0
	if strings.HasPrefix(p.Nodes[sensor].Driver, "ha:") {
		// Home Assistant sends a state only when the value changes (a steady room = hours without updates);
		// a lost Zigbee sensor turns «unavailable» there, so a long timeout is safe
		timeout = 720
	}
	a := Automation{Type: "heating_zone", Name: "Отопление " + zone, Location: seg.Location, Enabled: true,
		Inputs:  map[string]string{"temp": sensor},
		Outputs: map[string][]string{"fan": fans, "valves": valves},
		Params: map[string]any{"setpoint": setpoint, "heat_on": -0.5, "fan_off": map[bool]float64{true: -0.1, false: -0.3}[len(valves) == 0],
			"fan_reon": -0.8, "valves_off": 0.3, "fan_min": 5.0, "valve_min": 3.0, "sensor_timeout": timeout}}
	e.mu.Lock()
	for _, x := range e.list {
		if x.Type == "heating_zone" {
			if z, ok := zoneOf(p, seg, x); ok && z == zone {
				a.ID, a.Name, a.Enabled, a.Window = x.ID, x.Name, x.Enabled, x.Window
				for k, v := range x.Params { // keep the tuned parameters, only the setpoint is the new one
					if k != "setpoint" {
						a.Params[k] = v
					}
				}
			}
		}
	}
	e.mu.Unlock()
	return e.Save(ctx, actor, a)
}

// SyncHeatingZones: outputs of the zone scenarios of UI-built heating sections follow the devices of their zones.
func (e *Engine) SyncHeatingZones(ctx context.Context, actor Actor) {
	p := e.hub.P()
	e.mu.Lock()
	list := make([]Automation, 0, len(e.list))
	for _, a := range e.list {
		if a.Type == "heating_zone" {
			list = append(list, *a)
		}
	}
	e.mu.Unlock()
	for _, a := range list {
		for _, seg := range p.Segments {
			if seg.System != "heating" || seg.Regulator != "" {
				continue // yaml regulators (the restaurant) keep their own bindings
			}
			zone, ok := zoneOf(p, seg, &a)
			if !ok {
				continue
			}
			fans, valves := zoneOutputs(seg, zone)
			if slices.Equal(fans, sorted(a.Outputs["fan"])) && slices.Equal(valves, sorted(a.Outputs["valves"])) {
				break
			}
			if len(fans)+len(valves) == 0 {
				break // the zone was emptied: keep the scenario as it is (the admin decides)
			}
			a.Outputs = map[string][]string{"fan": fans, "valves": valves}
			if _, err := e.Save(ctx, actor, a); err != nil {
				e.hub.log.Warn("heating zone sync", "auto", a.ID, "err", err)
			}
			break
		}
	}
}

func sorted(l []string) []string {
	c := slices.Clone(l)
	sort.Strings(c)
	return c
}
