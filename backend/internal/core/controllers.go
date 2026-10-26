package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
	"scada/internal/secret"
	"scada/internal/store"
)

// Controllers: field controllers (drivers) managed from the UI. The controller id is the
// driver name used in device refs, so existing devices keep working after migration.
//
//	ha            Home Assistant (URL + long-lived token)             id "ha:<slug>"
//	jethub_mqtt   JetHub MQTT broker: Zigbee2MQTT (+ SCADA Modbus bridge if "bridge")
//	kitchen_vent  JetHub ventilation web app (HTTP API :5000)
type Controllers struct {
	hub  *Hub
	box  *secret.Box
	log  *slog.Logger
	devs *Devices
	auto *Engine
	mu   sync.Mutex
}

var ControllerTypes = []map[string]string{
	{"type": "ha", "title": "Home Assistant", "url_hint": "http://172.16.50.XX:8123", "secret": "Долгосрочный токен (профиль → Безопасность)"},
	{"type": "jethub_mqtt", "title": "JetHome / JetHub — MQTT (Zigbee2MQTT, Modbus-мост SCADA)", "url_hint": "tcp://172.16.55.XX:1883", "secret": "Пароль MQTT (если есть)"},
	{"type": "kitchen_vent", "title": "JetHub — веб-приложение вентиляции", "url_hint": "http://172.16.55.XX:5000", "secret": ""},
	{"type": "modbus", "title": "Modbus — шлюз RS-485/Ethernet (регистры, реле) или промежуточный контроллер", "url_hint": "tcp://IP:502 (Modbus TCP) или rtu+tcp://IP:8899 (RTU через TCP, реле); ?poll=5&timeout=0.5", "secret": ""},
}

var ErrController = errors.New("контроллер")

func NewControllers(h *Hub, box *secret.Box, devs *Devices, log *slog.Logger) *Controllers {
	return &Controllers{hub: h, box: box, devs: devs, log: log.With("module", "controllers")}
}

func (c *Controllers) SetEngine(e *Engine) { c.auto = e }

func (c *Controllers) build(s store.Controller, plain string) (drivers.Driver, error) {
	switch s.Type {
	case "ha":
		if !strings.HasPrefix(s.ID, "ha:") {
			return nil, fmt.Errorf("%w: id Home Assistant должен начинаться с ha:", ErrController)
		}
		if plain == "" {
			return nil, fmt.Errorf("%w: нужен токен Home Assistant", ErrController)
		}
		return drivers.NewHomeAssistant(strings.TrimPrefix(s.ID, "ha:"), s.URL, plain, c.log), nil
	case "jethub_mqtt":
		return drivers.NewJetHubMQTT(s.ID, s.URL, s.Username, plain, s.Bridge, c.log), nil
	case "kitchen_vent":
		return drivers.NewKitchenNamed(s.ID, s.URL, c.log), nil
	case "modbus":
		d, err := drivers.NewModbus(s.ID, s.URL, c.log)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrController, err)
		}
		return d, nil
	}
	return nil, fmt.Errorf("%w: неизвестный тип %q", ErrController, s.Type)
}

// Load starts all enabled controllers from the DB; on first start migrates them from secrets.env.
func (c *Controllers) Load(ctx context.Context, env config.Env) error {
	list, err := c.hub.Store.Controllers(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		if err := c.migrate(ctx, env); err != nil {
			return err
		}
		if list, err = c.hub.Store.Controllers(ctx); err != nil {
			return err
		}
	}
	for _, s := range list {
		c.hub.SetDriverTitle(s.ID, s.Title)
		if !s.Enabled {
			continue
		}
		plain, err := c.box.Open(s.Secret)
		if err != nil {
			c.log.Error("decrypt", "controller", s.ID, "err", err)
			continue
		}
		d, err := c.build(s, plain)
		if err != nil {
			c.log.Error("controller", "id", s.ID, "err", err)
			continue
		}
		c.hub.AddDriver(d)
	}
	return nil
}

func (c *Controllers) migrate(ctx context.Context, env config.Env) error {
	type m struct {
		id, typ, title, url, user, sec string
		bridge                         bool
	}
	var list []m
	for _, x := range []struct{ key, title string }{{"RESTORAN", "Home Assistant — ресторан"}, {"OFFICE", "Home Assistant — офис"},
		{"RECEPTION", "Home Assistant — ресепшен"}, {"CAFE", "Home Assistant — кофейня"}} {
		if u := env.Get("HA_"+x.key+"_URL", ""); u != "" {
			list = append(list, m{"ha:" + strings.ToLower(x.key), "ha", x.title, u, "", env.Get("HA_"+x.key+"_TOKEN", ""), false})
		}
	}
	if u := env.Get("HEATING_MQTT_URL", ""); u != "" {
		list = append(list, m{"heating", "jethub_mqtt", "JetHub отопления 172.16.55.82 (Modbus + Zigbee)", u,
			env.Get("HEATING_MQTT_USER", ""), env.Get("HEATING_MQTT_PASS", ""), true})
	}
	if u := env.Get("KITCHEN_MQTT_URL", ""); u != "" {
		list = append(list, m{"kitchen_zb", "jethub_mqtt", "JetHub кухни 172.16.55.135 — Zigbee", u,
			env.Get("KITCHEN_MQTT_USER", ""), env.Get("KITCHEN_MQTT_PASS", ""), false})
	}
	if u := env.Get("KITCHEN_VENT_URL", ""); u != "" {
		list = append(list, m{"kitchen", "kitchen_vent", "JetHub кухни 172.16.55.135 — вентиляция", u, "", "", false})
	}
	for _, x := range list {
		sealed, err := c.box.Seal(x.sec)
		if err != nil {
			return err
		}
		if err := c.hub.Store.SaveController(ctx, store.Controller{ID: x.id, Type: x.typ, Title: x.title, URL: x.url,
			Username: x.user, Secret: sealed, Bridge: x.bridge, Enabled: true}, "system"); err != nil {
			return err
		}
	}
	if len(list) > 0 {
		c.hub.Journal(ctx, store.JournalEntry{Category: "config", Source: "system",
			Message: fmt.Sprintf("Контроллеры: перенесено %d из secrets.env в базу (секреты зашифрованы)", len(list))})
	}
	return nil
}

// ---------------------------------------------------------------- listing

type ControllerInfo struct {
	store.Controller
	SecretMasked string   `json:"secret_masked"`
	HasSecret    bool     `json:"has_secret"`
	Online       bool     `json:"online"`
	Since        string   `json:"since"`
	Devices      int      `json:"devices"`
	Automations  []string `json:"automations"`
}

func (c *Controllers) List(ctx context.Context) ([]ControllerInfo, error) {
	list, err := c.hub.Store.Controllers(ctx)
	if err != nil {
		return nil, err
	}
	on, since := c.hub.DriverStatus()
	out := make([]ControllerInfo, 0, len(list))
	for _, s := range list {
		ci := ControllerInfo{Controller: s, Online: on[s.ID], HasSecret: s.Secret != ""}
		if plain, err := c.box.Open(s.Secret); err == nil && plain != "" {
			ci.SecretMasked = secret.Mask(plain)
		}
		if t, ok := since[s.ID]; ok {
			ci.Since = t.Format(time.RFC3339)
		}
		ci.Devices, ci.Automations = c.usage(s.ID)
		out = append(out, ci)
	}
	return out, nil
}

func (c *Controllers) usage(id string) (int, []string) {
	p := c.hub.P()
	n := 0
	used := map[string]bool{}
	for nid, node := range p.Nodes {
		if node.Driver == id {
			n++
			used[nid] = true
		}
	}
	var autos []string
	if c.auto != nil {
		for _, a := range c.auto.Info() {
			hit := false
			for _, v := range a.Inputs {
				hit = hit || used[v]
			}
			for _, ids := range a.Outputs {
				for _, v := range ids {
					hit = hit || used[v]
				}
			}
			if hit {
				autos = append(autos, a.Name)
			}
		}
	}
	sort.Strings(autos)
	return n, autos
}

// ---------------------------------------------------------------- edit

type ControllerSpec struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Secret   string `json:"secret"` // plain; empty on update = keep
	Bridge   bool   `json:"bridge"`
	Enabled  bool   `json:"enabled"`
}

var slugRe = regexp.MustCompile(`[^a-z0-9_]+`)

func (c *Controllers) newID(s ControllerSpec) string {
	base := slugRe.ReplaceAllString(strings.ToLower(s.Title), "_")
	base = strings.Trim(base, "_")
	if base == "" {
		base = "c" + strconv.FormatInt(time.Now().Unix()%1e7, 36)
	}
	if s.Type == "ha" {
		base = "ha:" + base
	}
	id := base
	for i := 2; c.hub.Driver(id) != nil || c.exists(id); i++ {
		id = fmt.Sprintf("%s_%d", base, i)
	}
	return id
}

func (c *Controllers) exists(id string) bool {
	list, _ := c.hub.Store.Controllers(context.Background())
	for _, x := range list {
		if x.ID == id {
			return true
		}
	}
	return false
}

func (c *Controllers) find(ctx context.Context, id string) (store.Controller, bool) {
	list, _ := c.hub.Store.Controllers(ctx)
	for _, x := range list {
		if x.ID == id {
			return x, true
		}
	}
	return store.Controller{}, false
}

// Test connects with the given settings (without saving) and waits up to 12 s for "online".
func (c *Controllers) Test(ctx context.Context, s ControllerSpec) (bool, string) {
	plain := s.Secret
	if plain == "" && s.ID != "" { // editing: reuse the stored secret
		if old, ok := c.find(ctx, s.ID); ok {
			plain, _ = c.box.Open(old.Secret)
		}
	}
	id := s.ID
	if id == "" || (s.Type == "ha" && !strings.HasPrefix(id, "ha:")) {
		id = map[bool]string{true: "ha:test", false: "test"}[s.Type == "ha"]
	}
	d, err := c.build(store.Controller{ID: id, Type: s.Type, URL: strings.TrimSpace(s.URL), Username: s.Username, Bridge: s.Bridge}, plain)
	if err != nil {
		return false, err.Error()
	}
	tctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	online := make(chan bool, 4)
	updates := 0
	var mu sync.Mutex
	go d.Run(tctx, func(drivers.Update) { mu.Lock(); updates++; mu.Unlock() }, func(on bool) {
		select {
		case online <- on:
		default:
		}
	})
	for {
		select {
		case <-tctx.Done():
			if s.Type == "jethub_mqtt" && s.Bridge {
				return false, "нет ответа моста SCADA (heating/bridge/status) — проверьте адрес, логин и что мост запущен"
			}
			return false, "нет связи за 12 с — проверьте адрес, порт и учётные данные"
		case on := <-online:
			if !on {
				continue
			}
			if b, ok := d.(drivers.Browser); ok {
				time.Sleep(1500 * time.Millisecond) // collect retained topics / states
				if list, err := b.Browse(tctx); err == nil {
					return true, fmt.Sprintf("связь есть, доступно устройств: %d", len(list))
				}
			}
			return true, "связь есть"
		}
	}
}

func (c *Controllers) Save(ctx context.Context, a Actor, s ControllerSpec) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s.Title, s.URL = strings.TrimSpace(s.Title), strings.TrimSpace(s.URL)
	if s.Title == "" || s.URL == "" {
		return "", fmt.Errorf("%w: нужны название и адрес", ErrController)
	}
	isNew := s.ID == ""
	var old store.Controller
	if !isNew {
		var ok bool
		if old, ok = c.find(ctx, s.ID); !ok {
			return "", ErrUnknownNode
		}
		s.Type = old.Type // type of an existing controller is fixed (device refs depend on it)
	} else {
		s.ID = c.newID(s)
	}
	sealed := old.Secret
	if s.Secret != "" {
		var err error
		if sealed, err = c.box.Seal(s.Secret); err != nil {
			return "", err
		}
	}
	rec := store.Controller{ID: s.ID, Type: s.Type, Title: s.Title, URL: s.URL, Username: s.Username, Secret: sealed, Bridge: s.Bridge, Enabled: s.Enabled}
	plain, err := c.box.Open(sealed)
	if err != nil {
		return "", err
	}
	d, err := c.build(rec, plain)
	if err != nil {
		return "", err
	}
	if err := c.hub.Store.SaveController(ctx, rec, a.User); err != nil {
		return "", err
	}
	c.hub.SetDriverTitle(rec.ID, rec.Title)
	c.hub.RemoveDriver(rec.ID) // restart with new settings
	if rec.Enabled {
		c.hub.AddDriver(d)
	}
	verb := "изменён"
	if isNew {
		verb = "добавлен"
	}
	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Контроллер «%s» (%s, %s) %s%s", rec.Title, rec.Type, rec.URL, verb,
			map[bool]string{true: "", false: ", отключён"}[rec.Enabled])})
	c.hub.Publish(Event{Type: "controllers", Data: map[string]string{"id": rec.ID}})
	return rec.ID, nil
}

// Delete removes a controller. Devices bound to it must be deleted too (withDevices) —
// they are soft-deleted and can be restored if the controller is added back with the same id.
func (c *Controllers) Delete(ctx context.Context, a Actor, id string, withDevices bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.find(ctx, id)
	if !ok {
		return ErrUnknownNode
	}
	n, autos := c.usage(id)
	if n > 0 && !withDevices {
		return fmt.Errorf("%w: к контроллеру привязано устройств: %d (сценарии: %s) — подтвердите удаление вместе с устройствами",
			ErrController, n, strings.Join(autos, ", "))
	}
	if n > 0 {
		var ids []string
		for nid, node := range c.hub.P().Nodes {
			if node.Driver == id {
				ids = append(ids, nid)
			}
		}
		for _, nid := range ids {
			if err := c.devs.Delete(ctx, a, nid, true); err != nil {
				return err
			}
		}
	}
	c.hub.RemoveDriver(id)
	if err := c.hub.Store.DeleteController(ctx, id); err != nil {
		return err
	}
	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Контроллер «%s» удалён (устройств удалено: %d)", rec.Title, n)})
	c.hub.Publish(Event{Type: "controllers", Data: map[string]string{"id": id, "deleted": "1"}})
	return nil
}

// HasBridge reports whether a controller supports adding Modbus relays by bus address.
func (c *Controllers) HasBridge(id string) bool {
	type bridger interface{ HasBridge() bool }
	b, ok := c.hub.Driver(id).(bridger)
	return ok && b.HasBridge()
}
