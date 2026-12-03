package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
)

const cafeVentYAML = `
street_temperature: {driver: "ha:cafe", ref: sensor.t_out}
floors:
  - id: "1"
    name: "1 этаж"
    locations:
      - id: cafe
        name: Кофейня Robstor
        segments:
          - id: vent
            name: Вентиляция
            system: ventilation
            control: true
            nodes:
              - {id: vent_main, name: "Пуск / Стоп", kind: vent, driver: "ha:cafe", ref: input_boolean.ventiliatsiia}
              - {id: speed_1, name: Скорость 1, kind: preset, level: 1, driver: "ha:cafe", ref: input_select.pch_frequency, option: "15.00", unit: Гц}
              - {id: speed_2, name: Скорость 2, kind: preset, level: 2, driver: "ha:cafe", ref: input_select.pch_frequency, option: "30.00", unit: Гц}
              - {id: speed_3, name: Скорость 3, kind: preset, level: 3, driver: "ha:cafe", ref: input_select.pch_frequency, option: "40.00", unit: Гц}
              - {id: speed_4, name: Скорость 4, kind: preset, level: 4, driver: "ha:cafe", ref: input_select.pch_frequency, option: "50.00", unit: Гц}
`

type sentCmd struct {
	ref    string
	action string
	value  any
}

type fakeCafeDriver struct {
	cmds []sentCmd
	hub  *Hub
}

func (f *fakeCafeDriver) Name() string                                           { return "ha:cafe" }
func (f *fakeCafeDriver) Watch([]string)                                         {}
func (f *fakeCafeDriver) Run(context.Context, drivers.Sink, func(bool))          {}
func (f *fakeCafeDriver) Command(_ context.Context, t drivers.Target, c drivers.Command) error {
	f.cmds = append(f.cmds, sentCmd{ref: t.Ref, action: c.Action, value: c.Value})
	// Mirror the command into Hub state like a real driver would.
	now := time.Now()
	f.hub.mu.Lock()
	defer f.hub.mu.Unlock()
	if t.Ref == "input_boolean.ventiliatsiia" {
		f.hub.states["cafe.vent.vent_main"] = &NodeState{Value: c.Action, Available: true, Updated: now, Changed: now}
	}
	if t.Ref == "input_select.pch_frequency" && c.Action == "select" {
		opt := c.Value.(string)
		for _, id := range []string{"cafe.vent.speed_1", "cafe.vent.speed_2", "cafe.vent.speed_3", "cafe.vent.speed_4"} {
			n := f.hub.P().Nodes[id]
			v := "off"
			if n.Option == opt {
				v = "on"
			}
			f.hub.states[id] = &NodeState{Value: v, Available: true, Updated: now, Changed: now}
		}
	}
	return nil
}

func newCafeVentTest(t *testing.T) (*Hub, *Engine, *fakeCafeDriver) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "plant.yaml")
	if err := os.WriteFile(p, []byte(cafeVentYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	plant, err := config.LoadPlant(p)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := NewHub(plant, nil, log)
	drv := &fakeCafeDriver{hub: h}
	now := time.Now()
	h.mu.Lock()
	h.drivers["ha:cafe"] = drv
	h.driverOnline["ha:cafe"] = true
	h.control["cafe.vent"] = true
	h.modes["cafe.vent.vent_main"] = true
	h.states["cafe.vent.vent_main"] = &NodeState{Value: "off", Available: true, Updated: now, Changed: now}
	h.states["cafe.vent.speed_1"] = &NodeState{Value: "off", Available: true, Updated: now, Changed: now}
	h.states["cafe.vent.speed_2"] = &NodeState{Value: "off", Available: true, Updated: now, Changed: now}
	h.states["cafe.vent.speed_3"] = &NodeState{Value: "on", Available: true, Updated: now, Changed: now} // left at 40 Hz from yesterday
	h.states["cafe.vent.speed_4"] = &NodeState{Value: "off", Available: true, Updated: now, Changed: now}
	h.mu.Unlock()
	e := NewEngine(h, log, time.UTC)
	return h, e, drv
}

func setStreetTemp(h *Hub, temp float64) {
	now := time.Now()
	v := temp
	h.mu.Lock()
	h.states[StreetID] = &NodeState{Value: "ok", Num: &v, Available: true, Updated: now, Changed: now}
	h.mu.Unlock()
}

func TestVentTempStartsOnlyAtOrBelowSetpoint(t *testing.T) {
	h, e, drv := newCafeVentTest(t)
	ctx := context.Background()
	a := &Automation{
		ID:       1,
		Type:     "vent_temp",
		Name:     "Вентиляция 1 этаж",
		Location: "cafe",
		Enabled:  true,
		Inputs:   map[string]string{"temp": StreetID},
		Outputs: map[string][]string{
			"vent":      {"cafe.vent.vent_main"},
			"min_speed": {"cafe.vent.speed_1"},
		},
		Params: map[string]any{"setpoint": -10.0, "hyst": 1.0, "min_time": 0.0, "sensor_timeout": 60.0},
		Window: &Window{Days: 127, From: "08:00", To: "22:00"},
	}

	// 1. Warmer than setpoint (-7.7 °C > -10.0 °C): must stay OFF and send no commands.
	setStreetTemp(h, -7.7)
	st := e.runVentTemp(ctx, a)
	if len(drv.cmds) != 0 {
		t.Fatalf("must not start at -7.7 °C (above -10.0 °C), got %+v", drv.cmds)
	}
	if !strings.Contains(st.Action, "ожидание") {
		t.Fatalf("expected waiting status at -7.7 °C, got %q", st.Action)
	}

	// 2. Drops to -10.0 °C (<= setpoint): must select 15 Hz FIRST, then turn vent ON.
	setStreetTemp(h, -10.0)
	st = e.runVentTemp(ctx, a)
	if len(drv.cmds) != 2 {
		t.Fatalf("expected 2 commands (speed then on), got %+v", drv.cmds)
	}
	if drv.cmds[0].ref != "input_select.pch_frequency" || drv.cmds[0].value != "15.00" {
		t.Fatalf("first command must select 15.00 Hz, got %+v", drv.cmds[0])
	}
	if drv.cmds[1].ref != "input_boolean.ventiliatsiia" || drv.cmds[1].action != "on" {
		t.Fatalf("second command must start ventilation, got %+v", drv.cmds[1])
	}
	if st.Action != "работает · 15 Гц" {
		t.Fatalf("unexpected status after cold start: %q", st.Action)
	}
	if notes := e.notes(a); len(notes) != 0 {
		t.Fatalf("expected no manual-mode warnings for preset, got %v", notes)
	}

	// 3. Administrator raises speed to 40 Hz (even if preset node is in Auto).
	h.mu.Lock()
	h.modes["cafe.vent.speed_3"] = true
	h.mu.Unlock()
	if err := h.Command(ctx, Actor{User: "u1", Role: "user", Source: "ui"}, "cafe.vent.speed_3", drivers.Command{Action: "on"}); !errors.Is(err, ErrAutoMode) {
		t.Fatalf("regular user must be blocked on Auto preset, got %v", err)
	}
	if err := h.Command(ctx, Actor{User: "admin", Role: "admin", Source: "ui"}, "cafe.vent.speed_3", drivers.Command{Action: "on"}); err != nil {
		t.Fatalf("admin must be able to raise speed preset in Auto, got %v", err)
	}

	// 4. Next tick at -12 °C: automation must NOT reset speed back to 15 Hz.
	drv.cmds = nil
	setStreetTemp(h, -12.0)
	st = e.runVentTemp(ctx, a)
	if len(drv.cmds) != 0 {
		t.Fatalf("must not override manually raised speed while running, got %+v", drv.cmds)
	}
	if !strings.Contains(st.Action, "40 Гц") || !strings.Contains(st.Action, "вручную") {
		t.Fatalf("expected status to reflect manual 40 Hz, got %q", st.Action)
	}

	// 5. Hysteresis band (-9.5 °C, between -10 and -9): keeps running, no flapping.
	drv.cmds = nil
	setStreetTemp(h, -9.5)
	st = e.runVentTemp(ctx, a)
	if len(drv.cmds) != 0 {
		t.Fatalf("must stay running in hysteresis band, got %+v", drv.cmds)
	}

	// 6. Warms above setpoint + hyst (-8.5 °C >= -9.0 °C): turns ventilation OFF.
	drv.cmds = nil
	setStreetTemp(h, -8.5)
	st = e.runVentTemp(ctx, a)
	if len(drv.cmds) != 1 || drv.cmds[0].ref != "input_boolean.ventiliatsiia" || drv.cmds[0].action != "off" {
		t.Fatalf("must turn off vent_main when warmed above setpoint+hyst, got %+v", drv.cmds)
	}
	if !strings.Contains(st.Action, "ожидание") {
		t.Fatalf("expected waiting status after turn off, got %q", st.Action)
	}

	// 7. Cools back down to -11 °C: resets speed back to 15 Hz and turns ON.
	drv.cmds = nil
	setStreetTemp(h, -11.0)
	st = e.runVentTemp(ctx, a)
	if len(drv.cmds) != 2 || drv.cmds[0].value != "15.00" || drv.cmds[1].action != "on" {
		t.Fatalf("restart at -11 °C must reset to 15.00 Hz and start, got %+v", drv.cmds)
	}
	if st.Action != "работает · 15 Гц" {
		t.Fatalf("unexpected status on restart: %q", st.Action)
	}

	// 8. Night (outside window): allOff stops vent_main even at -11 °C.
	drv.cmds = nil
	e.allOff(ctx, a)
	if len(drv.cmds) != 1 || drv.cmds[0].ref != "input_boolean.ventiliatsiia" || drv.cmds[0].action != "off" {
		t.Fatalf("night shutoff must only turn off vent_main, got %+v", drv.cmds)
	}
}
