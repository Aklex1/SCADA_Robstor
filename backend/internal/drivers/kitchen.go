package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Kitchen polls the kitchen ventilation web app (JetHome 172.16.55.135:5000).
// Refs: ventilation, inlet, outlet, klapan_grille, klapan_parik, grille_power, morozilka_power.
type Kitchen struct {
	name string
	base string
	log  *slog.Logger
	http *http.Client
}

func NewKitchen(base string, log *slog.Logger) *Kitchen { return NewKitchenNamed("kitchen", base, log) }

// NewKitchenNamed: another JetHub running the same ventilation web app.
func NewKitchenNamed(name, base string, log *slog.Logger) *Kitchen {
	// explicit transport without proxy: controllers are on the local network
	tr := &http.Transport{Proxy: nil, MaxIdleConns: 4, IdleConnTimeout: 60 * time.Second}
	return &Kitchen{name: name, base: strings.TrimRight(base, "/"), log: log.With("driver", name),
		http: &http.Client{Timeout: 8 * time.Second, Transport: tr}}
}

func (k *Kitchen) Name() string        { return k.name }
func (k *Kitchen) Watch(refs []string) {}

var kitchenRefs = []string{"ventilation", "inlet", "outlet", "manual_mode", "klapan_grille", "klapan_parik", "grille_power", "morozilka_power"}

type kitchenStatus struct {
	Mode          string `json:"mode"`
	Manual        bool   `json:"manual_control_enabled"`
	VentilationOn bool   `json:"ventilation_on"`
	InletPercent  *int   `json:"active_inlet_percent"`
	OutletPercent *int   `json:"active_outlet_percent"`
	JethomeReach  bool   `json:"jethome_reachable"`
	GrilleBoost   bool   `json:"grille_boost_active"`
	Inlet, Outlet struct {
		On    bool     `json:"on"`
		Speed *float64 `json:"speed"`
		Freq  *float64 `json:"actual_freq"`
	}
	MQTT map[string]struct {
		State string `json:"state"`
	} `json:"mqtt"`
}

func (k *Kitchen) Run(ctx context.Context, sink Sink, online func(bool)) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	failures := 0
	for {
		st, err := k.status(ctx)
		if err != nil {
			failures++
			if failures == 3 { // ~15 s without answers
				k.log.Warn("unreachable", "err", err)
				online(false)
				for _, r := range kitchenRefs {
					sink(Update{Ref: r, Value: "unavailable"})
				}
			}
		} else {
			failures = 0
			online(true)
			onoff := func(b bool) string {
				if b {
					return "on"
				}
				return "off"
			}
			sink(Update{Ref: "ventilation", Value: onoff(st.VentilationOn), Available: true,
				Attrs: map[string]any{"mode": st.Mode, "manual": st.Manual, "grille_boost": st.GrilleBoost}})
			sink(Update{Ref: "inlet", Value: onoff(st.Inlet.On), Num: st.Inlet.Speed, Available: true,
				Attrs: map[string]any{"speed": st.Inlet.Speed, "freq": st.Inlet.Freq, "unit_of_measurement": "%"}})
			sink(Update{Ref: "outlet", Value: onoff(st.Outlet.On), Num: st.Outlet.Speed, Available: true,
				Attrs: map[string]any{"speed": st.Outlet.Speed, "freq": st.Outlet.Freq, "unit_of_measurement": "%"}})
			sink(Update{Ref: "manual_mode", Value: onoff(st.Manual), Available: true, Attrs: map[string]any{"mode": st.Mode}})
			for _, r := range kitchenRefs[4:] {
				m, ok := st.MQTT[r]
				if !ok || m.State == "" {
					sink(Update{Ref: r, Value: "unavailable"})
					continue
				}
				sink(Update{Ref: r, Value: strings.ToLower(m.State), Available: st.JethomeReach})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (k *Kitchen) status(ctx context.Context) (*kitchenStatus, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", k.base+"/api/get_status", nil)
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var st kitchenStatus
	return &st, json.NewDecoder(resp.Body).Decode(&st)
}

func (k *Kitchen) post(ctx context.Context, path string, body any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", k.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("kitchen %s: HTTP %d %s", path, resp.StatusCode, msg)
	}
	return nil
}

// Proxy forwards a settings/schedule request to the kitchen app (paths are whitelisted by the API).
func (k *Kitchen) Proxy(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, _ := http.NewRequestWithContext(ctx, method, k.base+"/api/"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return b, resp.StatusCode, err
}

func (k *Kitchen) Command(ctx context.Context, t Target, c Command) error {
	on := c.Action == "on"
	if c.Action != "on" && c.Action != "off" && c.Action != "set_speed" {
		return fmt.Errorf("unsupported action %q", c.Action)
	}
	switch t.Ref {
	case "manual_mode":
		return k.post(ctx, "/api/set_manual", map[string]any{"enabled": on})
	case "ventilation":
		return k.post(ctx, "/api/set_ventilation", map[string]any{"on": on})
	case "inlet", "outlet":
		speed := 0.0
		if c.Action == "set_speed" {
			v, ok := toFloat(c.Value)
			if !ok {
				return fmt.Errorf("speed required")
			}
			speed = v
		} else if on {
			speed = 100
		}
		return k.post(ctx, "/api/set_fan", map[string]any{"fan": t.Ref, "speed": speed})
	default:
		return k.post(ctx, "/api/valve", map[string]any{"device": t.Ref, "on": on})
	}
}
