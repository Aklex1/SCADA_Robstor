package drivers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ConfigExporter: a controller whose full configuration can be saved into the SCADA backup
// (files: name -> content). Used by the scheduled "backup of controller configs".
type ConfigExporter interface {
	ExportConfig(ctx context.Context) (map[string][]byte, error)
}

func pretty(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}

func prettyRaw(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	return pretty(v)
}

// ---------------------------------------------------------------- Home Assistant

func (h *HomeAssistant) rest(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	res, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	return b, nil
}

// ExportConfig: everything configured through the HA UI/API — automations, scripts, scenes,
// dashboards, helpers, device/entity/area registries, core config and a states snapshot.
// (YAML files edited by hand on the HA host are not reachable through the API.)
func (h *HomeAssistant) ExportConfig(ctx context.Context) (map[string][]byte, error) {
	files := map[string][]byte{}
	var errs []string
	note := func(what string, err error) {
		if err != nil {
			errs = append(errs, what+": "+err.Error())
		}
	}

	if b, err := h.rest(ctx, "/api/config"); err == nil {
		files["core_config.json"] = prettyRaw(b)
	} else {
		return nil, fmt.Errorf("Home Assistant недоступен: %w", err)
	}
	states, err := h.rest(ctx, "/api/states")
	note("states", err)
	var ents []struct {
		EntityID string         `json:"entity_id"`
		Attrs    map[string]any `json:"attributes"`
	}
	if err == nil {
		files["states.json"] = prettyRaw(states)
		_ = json.Unmarshal(states, &ents)
	}

	// automations / scripts / scenes: full editable config of each
	type item struct {
		Entity string          `json:"entity_id"`
		ID     string          `json:"id"`
		Config json.RawMessage `json:"config"`
		Source string          `json:"source,omitempty"` // "yaml": defined in HA YAML files, text not available via API
	}
	collect := func(domain, kind string, idOf func(eid string, attrs map[string]any) string) {
		var out []item
		for _, e := range ents {
			if !strings.HasPrefix(e.EntityID, domain+".") {
				continue
			}
			id := idOf(e.EntityID, e.Attrs)
			if id == "" {
				out = append(out, item{Entity: e.EntityID, Source: "yaml"}) // defined in YAML without id — not editable via API
				continue
			}
			b, err := h.rest(ctx, "/api/config/"+kind+"/config/"+id)
			if err != nil {
				if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 400") {
					out = append(out, item{Entity: e.EntityID, ID: id, Source: "yaml"}) // YAML / package: not in the UI storage
				} else {
					note(e.EntityID, err)
				}
				continue
			}
			out = append(out, item{Entity: e.EntityID, ID: id, Config: b})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Entity < out[j].Entity })
		files[domain+"s.json"] = pretty(out)
	}
	attrID := func(_ string, a map[string]any) string {
		if v, ok := a["id"]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	collect("automation", "automation", attrID)
	collect("script", "script", func(eid string, _ map[string]any) string { return strings.TrimPrefix(eid, "script.") })
	collect("scene", "scene", attrID)

	// websocket lists
	ws := func(file string, msg map[string]any) json.RawMessage {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		r, err := h.call(cctx, msg)
		if err != nil {
			note(file, err)
			return nil
		}
		if file != "" {
			files[file] = prettyRaw(r)
		}
		return r
	}
	ws("registry_entities.json", map[string]any{"type": "config/entity_registry/list"})
	ws("registry_devices.json", map[string]any{"type": "config/device_registry/list"})
	ws("registry_areas.json", map[string]any{"type": "config/area_registry/list"})
	helpers := map[string]json.RawMessage{}
	for _, d := range []string{"input_boolean", "input_number", "input_select", "input_text", "input_datetime", "input_button", "counter", "timer", "schedule"} {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if r, err := h.call(cctx, map[string]any{"type": d + "/list"}); err == nil {
			helpers[d] = r
		}
		cancel()
	}
	files["helpers.json"] = pretty(helpers)

	// dashboards (storage mode); the default one has url_path null
	dash := []map[string]any{{"url_path": nil, "title": "Обзор (по умолчанию)"}}
	if r := ws("dashboards.json", map[string]any{"type": "lovelace/dashboards/list"}); r != nil {
		var list []map[string]any
		if json.Unmarshal(r, &list) == nil {
			dash = append(dash, list...)
		}
	}
	for _, d := range dash {
		name := "default"
		if p, ok := d["url_path"].(string); ok && p != "" {
			name = p
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		r, err := h.call(cctx, map[string]any{"type": "lovelace/config", "url_path": d["url_path"]})
		cancel()
		if err == nil {
			files["lovelace_"+safeName(name)+".json"] = prettyRaw(r)
		} else if !strings.Contains(err.Error(), "config_not_found") {
			note("lovelace "+name, err)
		}
	}
	if len(errs) > 0 {
		files["_warnings.txt"] = []byte(strings.Join(errs, "\n") + "\n")
	}
	return files, nil
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

// ---------------------------------------------------------------- JetHub (Zigbee2MQTT + bridges)

// ExportConfig: Zigbee2MQTT backup archive (configuration.yaml with network keys, coordinator backup,
// device database), bridge info/devices, and the Modbus bridge config if the bridge publishes it.
func (h *Heating) ExportConfig(ctx context.Context) (map[string][]byte, error) {
	files := map[string][]byte{}
	h.mu.Lock()
	for topic, payload := range h.cache {
		switch {
		case topic == "zigbee2mqtt/bridge/info":
			files["zigbee2mqtt_bridge_info.json"] = prettyRaw([]byte(payload))
		case topic == "zigbee2mqtt/bridge/devices":
			files["zigbee2mqtt_devices.json"] = prettyRaw([]byte(payload))
		case strings.HasSuffix(topic, "/modbus/bridge/config"):
			files[safeName(strings.TrimSuffix(topic, "/bridge/config"))+"_bridge_config.json"] = prettyRaw([]byte(payload))
		}
	}
	hasZ2M := h.zb.bridge != ""
	h.mu.Unlock()

	if hasZ2M {
		zip, err := h.z2mBackup(ctx)
		if err != nil {
			files["_warnings.txt"] = []byte("zigbee2mqtt backup: " + err.Error() + "\n")
		} else {
			files["zigbee2mqtt_data.zip"] = zip
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("нет данных: контроллер не на связи или на нём нет Zigbee2MQTT/моста")
	}
	return files, nil
}

// z2mBackup: bridge/request/backup -> bridge/response/backup {"data":{"zip":"<base64>"},"status":"ok"}
func (h *Heating) z2mBackup(ctx context.Context) ([]byte, error) {
	ch := make(chan string, 1)
	h.mu.Lock()
	h.zb.backupCh = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.zb.backupCh = nil
		h.mu.Unlock()
	}()
	if err := h.publish("zigbee2mqtt/bridge/request/backup", "{}"); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		return nil, fmt.Errorf("нет ответа Zigbee2MQTT")
	case payload := <-ch:
		var r struct {
			Status string `json:"status"`
			Error  string `json:"error"`
			Data   struct {
				Zip string `json:"zip"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(payload), &r); err != nil {
			return nil, err
		}
		if r.Status != "ok" {
			return nil, fmt.Errorf("zigbee2mqtt: %s", r.Error)
		}
		return base64.StdEncoding.DecodeString(r.Data.Zip)
	}
}
