package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// HomeAssistant keeps one WebSocket connection per HA instance:
// initial get_states, then state_changed events; services are called on the same socket.
type HomeAssistant struct {
	name, url, token string
	log              *slog.Logger

	mu      sync.Mutex
	refs    map[string]bool
	conn    *websocket.Conn
	nextID  atomic.Int64
	pending map[int64]chan wsResult
	resync  chan struct{}

	// battery of a watched entity's device (Zigbee sensors, thermostatic heads): attribute "battery" of its updates
	battOf  map[string]string   // watched entity -> battery sensor of the same HA device
	battFor map[string][]string // battery sensor -> watched entities
	battVal map[string]float64  // battery sensor -> level, %
	last    map[string]haState  // watched entity -> last state (re-sent when the battery changes)
}

// Resync re-sends current states of watched entities (new devices added at runtime).
func (h *HomeAssistant) Resync() {
	select {
	case h.resync <- struct{}{}:
	default:
	}
}

var haKind = map[string]string{"light": "light", "switch": "relay", "input_boolean": "relay", "cover": "cover",
	"climate": "climate", "fan": "fan", "sensor": "sensor", "binary_sensor": "sensor", "input_select": "select", "select": "select"}

// Browse lists entities that can become SCADA devices.
func (h *HomeAssistant) Browse(ctx context.Context) ([]Entity, error) {
	res, err := h.call(ctx, map[string]any{"type": "get_states"})
	if err != nil {
		return nil, err
	}
	var states []haState
	if err := json.Unmarshal(res, &states); err != nil {
		return nil, err
	}
	var out []Entity
	for _, s := range states {
		domain := strings.SplitN(s.EntityID, ".", 2)[0]
		kind, ok := haKind[domain]
		if !ok {
			continue
		}
		name, _ := s.Attributes["friendly_name"].(string)
		if dc, _ := s.Attributes["device_class"].(string); domain == "sensor" && dc != "" && dc != "temperature" && dc != "humidity" && dc != "illuminance" {
			continue // room climate + illuminance sensors are useful for scenarios
		}
		if dc, _ := s.Attributes["device_class"].(string); domain == "binary_sensor" && dc != "" &&
			dc != "motion" && dc != "occupancy" && dc != "presence" && dc != "door" && dc != "window" && dc != "opening" {
			continue // motion / presence / doors only
		}
		out = append(out, Entity{Ref: s.EntityID, Name: name, State: s.State, Kind: kind, Group: domain})
		if mn, ok := toFloat(s.Attributes["min_temp"]); ok && domain == "climate" && mn < 10 { // a radiator head, not an AC
			out = append(out, Entity{Ref: "trv:" + s.EntityID, Name: name + " — как клапан", State: s.State, Kind: "valve", Group: "термоголовки"})
		}
	}
	return out, nil
}

type wsResult struct {
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func NewHomeAssistant(name, url, token string, log *slog.Logger) *HomeAssistant {
	return &HomeAssistant{name: name, url: strings.TrimRight(url, "/"), token: token,
		log: log.With("driver", "ha:"+name), refs: map[string]bool{}, pending: map[int64]chan wsResult{}, resync: make(chan struct{}, 1),
		battOf: map[string]string{}, battFor: map[string][]string{}, battVal: map[string]float64{}, last: map[string]haState{}}
}

func (h *HomeAssistant) Name() string { return "ha:" + h.name }

// Heartbeat writes sensor.scada_heartbeat (REST /api/states: a state only, HA config is not touched),
// so an HA automation can warn when SCADA stops updating it.
func (h *HomeAssistant) Heartbeat(ctx context.Context, at time.Time) error {
	body, _ := json.Marshal(map[string]any{"state": at.Format(time.RFC3339), "attributes": map[string]any{
		"friendly_name": "SCADA: сигнал жизни", "device_class": "timestamp", "icon": "mdi:heart-pulse"}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url+"/api/states/sensor.scada_heartbeat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

func (h *HomeAssistant) Watch(refs []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range refs {
		h.refs[r] = true
	}
}

func (h *HomeAssistant) Run(ctx context.Context, sink Sink, online func(bool)) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := h.session(ctx, sink, online)
		online(false)
		h.markAllUnavailable(sink)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		h.log.Warn("disconnected, reconnecting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (h *HomeAssistant) markAllUnavailable(sink Sink) {
	h.mu.Lock()
	refs := make([]string, 0, len(h.refs))
	for r := range h.refs {
		refs = append(refs, r)
	}
	h.mu.Unlock()
	for _, r := range refs {
		sink(Update{Ref: r, Value: "unavailable", Available: false})
	}
}

func (h *HomeAssistant) session(ctx context.Context, sink Sink, online func(bool)) error {
	wsURL := strings.Replace(strings.Replace(h.url, "https://", "wss://", 1), "http://", "ws://", 1) + "/api/websocket"
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	// direct connection: controllers are on the LAN, never via HTTP(S)_PROXY
	conn, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{Proxy: nil}},
	})
	cancel()
	if err != nil {
		return err
	}
	conn.SetReadLimit(64 << 20) // get_states can be several MB
	defer conn.CloseNow()

	// auth handshake
	var msg map[string]any
	if err := readJSON(ctx, conn, &msg); err != nil || msg["type"] != "auth_required" {
		return fmt.Errorf("handshake: %v %v", err, msg["type"])
	}
	if err := writeJSON(ctx, conn, map[string]any{"type": "auth", "access_token": h.token}); err != nil {
		return err
	}
	if err := readJSON(ctx, conn, &msg); err != nil {
		return err
	}
	if msg["type"] != "auth_ok" {
		return fmt.Errorf("auth failed: %v", msg["type"])
	}

	h.mu.Lock()
	h.conn = conn
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.conn = nil
		for id, ch := range h.pending {
			close(ch)
			delete(h.pending, id)
		}
		h.mu.Unlock()
	}()

	readErr := make(chan error, 1)
	events := make(chan json.RawMessage, 1024)
	go func() { readErr <- h.reader(ctx, conn, events) }()

	// subscribe first, then snapshot: no event is lost between the two
	if _, err := h.call(ctx, map[string]any{"type": "subscribe_events", "event_type": "state_changed"}); err != nil {
		return err
	}
	res, err := h.call(ctx, map[string]any{"type": "get_states"})
	if err != nil {
		return err
	}
	var states []haState
	if err := json.Unmarshal(res, &states); err != nil {
		return err
	}
	h.batteries(ctx, states)
	seen := map[string]bool{}
	for _, s := range states {
		if h.watched(s.EntityID) {
			seen[s.EntityID] = true
			h.emit(sink, &s)
		}
	}
	h.mu.Lock()
	for r := range h.refs {
		if !seen[strings.TrimPrefix(r, "trv:")] {
			h.log.Warn("entity not found in HA", "entity", r)
		}
	}
	h.mu.Unlock()
	online(true)
	h.log.Info("connected", "entities", len(states), "watched", len(seen))

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case raw := <-events:
			var ev struct {
				Data struct {
					EntityID string   `json:"entity_id"`
					NewState *haState `json:"new_state"`
				} `json:"data"`
			}
			if json.Unmarshal(raw, &ev) == nil && ev.Data.NewState != nil && (h.watched(ev.Data.EntityID) || h.isBattery(ev.Data.EntityID)) {
				h.emit(sink, ev.Data.NewState)
			}
		case <-h.resync:
			rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			res, err := h.call(rctx, map[string]any{"type": "get_states"})
			cancel()
			if err == nil {
				var list []haState
				if json.Unmarshal(res, &list) == nil {
					h.batteries(ctx, list)
					for _, s := range list {
						if h.watched(s.EntityID) {
							h.emit(sink, &s)
						}
					}
				}
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, err := h.call(pctx, map[string]any{"type": "ping"})
			cancel()
			if err != nil {
				return fmt.Errorf("ping: %w", err)
			}
		}
	}
}

func (h *HomeAssistant) isBattery(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.battFor[id]
	return ok
}

// batteries: the battery sensor (device_class battery, %) of each watched entity's HA device.
func (h *HomeAssistant) batteries(ctx context.Context, states []haState) {
	res, err := h.call(ctx, map[string]any{"type": "config/entity_registry/list"})
	if err != nil {
		return
	}
	var ents []haEntity
	if json.Unmarshal(res, &ents) != nil {
		return
	}
	isBatt := map[string]bool{}
	for _, s := range states {
		if dc, _ := s.Attributes["device_class"].(string); dc == "battery" && strings.HasPrefix(s.EntityID, "sensor.") {
			isBatt[s.EntityID] = true
		}
	}
	byDev := map[string]string{}
	for _, e := range ents {
		if e.DeviceID != "" && isBatt[e.EntityID] && e.DisabledBy == nil {
			byDev[e.DeviceID] = e.EntityID
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.battOf, h.battFor = map[string]string{}, map[string][]string{}
	for _, e := range ents {
		b := byDev[e.DeviceID]
		if e.DeviceID == "" || b == "" || !(h.refs[e.EntityID] || h.refs["trv:"+e.EntityID]) {
			continue
		}
		h.battOf[e.EntityID] = b
		h.battFor[b] = append(h.battFor[b], e.EntityID)
	}
	for _, s := range states { // initial levels
		if _, ok := h.battFor[s.EntityID]; ok {
			if v := parseNum(s.State); v != nil {
				h.battVal[s.EntityID] = *v
			}
		}
	}
}

func (h *HomeAssistant) watched(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refs[id] || h.refs["trv:"+id]
}

// emit: the entity's update, and the «valve» view of a thermostatic head (ref "trv:<climate entity>").
func (h *HomeAssistant) emit(sink Sink, s *haState) {
	h.mu.Lock()
	plain, trv := h.refs[s.EntityID], h.refs["trv:"+s.EntityID]
	var deps []haState
	if list, ok := h.battFor[s.EntityID]; ok { // a battery sensor: store the level, re-send its device's entities
		if v := parseNum(s.State); v != nil {
			h.battVal[s.EntityID] = *v
		} else {
			delete(h.battVal, s.EntityID)
		}
		for _, id := range list {
			if l, ok := h.last[id]; ok && id != s.EntityID {
				deps = append(deps, l)
			}
		}
	}
	batt, hasBatt := h.battVal[h.battOf[s.EntityID]]
	if plain || trv {
		h.last[s.EntityID] = *s
	}
	h.mu.Unlock()
	for i := range deps {
		h.emit(sink, &deps[i])
	}
	if plain {
		u := s.update()
		if hasBatt {
			u.Attrs["battery"] = batt
		}
		sink(u)
	}
	if trv {
		sp, ok := toFloat(s.Attributes["temperature"])
		var r trvRange
		r.min, _ = toFloat(s.Attributes["min_temp"])
		r.max, _ = toFloat(s.Attributes["max_temp"])
		r.step, _ = toFloat(s.Attributes["target_temp_step"])
		u := trvUpdate("trv:"+s.EntityID, sp, s.Attributes["current_temperature"], r)
		if !ok || s.State == "unavailable" {
			u.Value, u.Available = "unavailable", false
		} else if s.State == "off" {
			u.Value = "off"
		}
		if hasBatt {
			u.Attrs["battery"] = batt
		}
		sink(u)
	}
}

func (h *HomeAssistant) reader(ctx context.Context, conn *websocket.Conn, events chan<- json.RawMessage) error {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var m struct {
			ID    int64           `json:"id"`
			Type  string          `json:"type"`
			Event json.RawMessage `json:"event"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "event":
			select {
			case events <- m.Event:
			default:
				h.log.Warn("event queue full")
			}
		case "result", "pong":
			var r wsResult
			_ = json.Unmarshal(data, &r)
			if m.Type == "pong" {
				r.Success = true
			}
			h.mu.Lock()
			ch := h.pending[m.ID]
			delete(h.pending, m.ID)
			h.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		}
	}
}

func (h *HomeAssistant) call(ctx context.Context, msg map[string]any) (json.RawMessage, error) {
	h.mu.Lock()
	conn := h.conn
	if conn == nil {
		h.mu.Unlock()
		return nil, fmt.Errorf("%s: not connected", h.Name())
	}
	id := h.nextID.Add(1)
	ch := make(chan wsResult, 1)
	h.pending[id] = ch
	h.mu.Unlock()

	msg["id"] = id
	if err := writeJSON(ctx, conn, msg); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
		return nil, ctx.Err()
	case r, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%s: connection lost", h.Name())
		}
		if !r.Success {
			if r.Error != nil {
				return nil, fmt.Errorf("%s: %s", r.Error.Code, r.Error.Message)
			}
			return nil, fmt.Errorf("call failed")
		}
		return r.Result, nil
	}
}

// CallService: any HA service (e.g. modbus.write_register for the ITP regulator).
func (h *HomeAssistant) CallService(ctx context.Context, domain, service string, data map[string]any) error {
	_, err := h.call(ctx, map[string]any{"type": "call_service", "domain": domain, "service": service, "service_data": data})
	return err
}

func (h *HomeAssistant) Command(ctx context.Context, t Target, c Command) error {
	if climate, ok := strings.CutPrefix(t.Ref, "trv:"); ok { // thermostatic head as a valve
		data := map[string]any{"entity_id": climate}
		switch c.Action {
		case "on", "off":
			data["temperature"] = trvSetpoint(c.Action == "on")
		case "set_temperature":
			v, ok := toFloat(c.Value)
			if !ok {
				return fmt.Errorf("термоголовка: нужна температура")
			}
			data["temperature"] = v
		default:
			return fmt.Errorf("термоголовка: команда %q не поддерживается", c.Action)
		}
		if v, _ := toFloat(data["temperature"]); v > trvClose {
			data["hvac_mode"] = "heat"
		}
		_, err := h.call(ctx, map[string]any{"type": "call_service", "domain": "climate", "service": "set_temperature", "service_data": data})
		if err != nil && c.Action == "on" { // a head without the «heat» mode
			delete(data, "hvac_mode")
			_, err = h.call(ctx, map[string]any{"type": "call_service", "domain": "climate", "service": "set_temperature", "service_data": data})
		}
		return err
	}
	entity := t.Ref
	domain := strings.SplitN(entity, ".", 2)[0]
	var service string
	data := map[string]any{}

	switch t.Kind {
	case "action":
		script := t.Actions[c.Action]
		if script == "" {
			return fmt.Errorf("action %q not defined", c.Action)
		}
		entity, domain, service = script, "script", "turn_on"
	case "select":
		opt := fmt.Sprint(c.Value)
		if c.Action != "select" || c.Value == nil {
			return fmt.Errorf("select: нужен вариант")
		}
		if script := t.Actions[opt]; script != "" { // multi-speed unit driven by scripts
			entity, domain, service = script, "script", "turn_on"
		} else {
			service, data["option"] = "select_option", opt
		}
	case "cover":
		service = map[string]string{"open": "open_cover", "close": "close_cover", "stop": "stop_cover", "on": "open_cover", "off": "close_cover"}[c.Action]
	case "climate":
		switch c.Action {
		case "on", "off":
			service = "turn_" + c.Action
		case "set_temperature":
			v, ok := toFloat(c.Value)
			if !ok {
				return fmt.Errorf("temperature required")
			}
			service, data["temperature"] = "set_temperature", v
		case "set_hvac_mode":
			service, data["hvac_mode"] = "set_hvac_mode", c.Value
		}
	case "light":
		switch c.Action {
		case "on", "off":
			service = "turn_" + c.Action
		case "toggle":
			service = "toggle"
		case "set_brightness", "set_color_temp": // dimmer (HA light): brightness %, white temperature K
			v, ok := toFloat(c.Value)
			if !ok || domain != "light" {
				return fmt.Errorf("%s: нужен диммер (light.*) и значение", c.Action)
			}
			service = "turn_on"
			if c.Action == "set_brightness" {
				data["brightness_pct"] = int(math.Max(1, math.Min(100, math.Round(v))))
			} else {
				data["color_temp_kelvin"] = int(math.Round(v))
			}
		}
	default: // relay, fan, valve, vent: switch / input_boolean / fan
		switch c.Action {
		case "on", "off":
			service = "turn_" + c.Action
		case "toggle":
			service = "toggle"
		}
	}
	if service == "" {
		return fmt.Errorf("unsupported action %q for %s", c.Action, t.Kind)
	}
	data["entity_id"] = entity
	_, err := h.call(ctx, map[string]any{"type": "call_service", "domain": domain, "service": service, "service_data": data})
	return err
}

type haState struct {
	EntityID   string         `json:"entity_id"`
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
}

func (s *haState) update() Update {
	u := Update{Ref: s.EntityID, Value: s.State, Attrs: map[string]any{}, Available: s.State != "unavailable"}
	domain := strings.SplitN(s.EntityID, ".", 2)[0]
	switch domain {
	case "sensor", "input_number", "number":
		u.Num = parseNum(s.State)
	case "climate":
		if v, ok := toFloat(s.Attributes["current_temperature"]); ok {
			u.Num = &v
		}
	}
	for _, k := range []string{"unit_of_measurement", "friendly_name", "temperature", "current_temperature", "options",
		"hvac_modes", "min_temp", "max_temp", "current_position", "brightness", "hvac_action", "fan_mode",
		"color_temp_kelvin", "min_color_temp_kelvin", "max_color_temp_kelvin", "supported_color_modes"} {
		if v, ok := s.Attributes[k]; ok {
			u.Attrs[k] = v
		}
	}
	return u
}

func readJSON(ctx context.Context, c *websocket.Conn, v any) error {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, data, err := c.Read(rctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSON(ctx context.Context, c *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}
