package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"scada/internal/auth"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
	"scada/internal/telegram"
)

// ---------------------------------------------------------------- automations

func (a *API) automations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, filterAutos(a.Auto.Info(), a.scopeOf(r)))
}

func filterAutos(list []core.AutoInfo, sc scope) []core.AutoInfo {
	if sc.all {
		return list
	}
	out := []core.AutoInfo{}
	for _, x := range list {
		if sc.locs[x.Location] {
			out = append(out, x)
		}
	}
	return out
}

// savePrefs: personal interface (chosen locations/devices, favorites, aliases) — own account only.
func (a *API) savePrefs(w http.ResponseWriter, r *http.Request) {
	var p store.UserPrefs
	if decode(r, &p) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	sc := a.scopeOf(r)
	plant := a.Hub.P()
	keep := func(ids []string, ok func(string) bool) []string {
		out := []string{}
		for _, id := range ids {
			if ok(id) {
				out = append(out, id)
			}
		}
		return out
	}
	locOK := func(id string) bool { return plant.Locations[id] != nil && sc.loc(id) }
	p.Locations = keep(p.Locations, locOK)
	p.Favorites = keep(p.Favorites, locOK)
	p.Devices = keep(p.Devices, func(id string) bool { return sc.ctl(plant, id) })
	p.AlarmWatch = keep(p.AlarmWatch, func(id string) bool { return plant.Nodes[id] != nil && sc.node(plant, id) })
	aliases := map[string]string{}
	for id, name := range p.Aliases {
		if name = strings.TrimSpace(name); name != "" && len([]rune(name)) <= 40 && plant.Nodes[id] != nil {
			aliases[id] = name
		}
	}
	p.Aliases = aliases
	if err := a.Store.SavePrefs(r.Context(), sc.user.ID, p); err != nil {
		fail(w, 500, err.Error())
		return
	}
	invalidateScope(sc.user.ID)
	writeJSON(w, 200, p)
}

func (a *API) automationTypes(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, core.Types) }

func autoErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrUnknownNode):
		fail(w, 404, "сценарий не найден")
	default:
		fail(w, 400, err.Error())
	}
}

func (a *API) automationSave(w http.ResponseWriter, r *http.Request) {
	var x core.Automation
	if decode(r, &x) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if id := r.PathValue("id"); id != "" {
		x.ID, _ = strconv.ParseInt(id, 10, 64)
	} else {
		x.ID = 0
	}
	id, err := a.Auto.Save(r.Context(), actor(r), x)
	if err != nil {
		autoErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": id})
}

func (a *API) automationParams(w http.ResponseWriter, r *http.Request) {
	var p map[string]any
	if decode(r, &p) != nil || len(p) == 0 {
		fail(w, 400, "нужны параметры")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	c := auth.FromContext(r.Context())
	sc, plant := a.scopeOf(r), a.Hub.P()
	for _, x := range a.Auto.Info() {
		if x.ID != id {
			continue
		}
		if !sc.loc(x.Location) {
			fail(w, 403, "сценарий вне вашей зоны ответственности")
			return
		}
		for _, ids := range x.Outputs {
			for _, nid := range ids {
				if n := plant.Nodes[nid]; n != nil && !sc.sysOK(n.System) {
					fail(w, 403, sysDenied(n.System))
					return
				}
			}
		}
	}
	if err := a.Auto.PatchParams(r.Context(), actor(r), id, p, auth.Allows(c.Role, auth.Admin)); err != nil {
		autoErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) automationWindow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Window *core.Window `json:"window"`
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sc, plant := a.scopeOf(r), a.Hub.P()
	for _, x := range a.Auto.Info() {
		if x.ID != id {
			continue
		}
		if !sc.loc(x.Location) {
			fail(w, 403, "сценарий вне вашей зоны ответственности")
			return
		}
		for _, ids := range x.Outputs {
			for _, nid := range ids {
				if n := plant.Nodes[nid]; n != nil && !sc.sysOK(n.System) {
					fail(w, 403, sysDenied(n.System))
					return
				}
			}
		}
	}
	if err := a.Auto.PatchWindow(r.Context(), actor(r), id, req.Window); err != nil {
		autoErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) automationDelete(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := a.Auto.Delete(r.Context(), actor(r), id); err != nil {
		autoErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// groupMode switches an arbitrary group of nodes (e.g. one heating zone: fan + valves).
func (a *API) groupMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs   []string `json:"ids"`
		Auto  bool     `json:"auto"`
		Scope string   `json:"scope"`
	}
	if decode(r, &req) != nil || len(req.IDs) == 0 || len(req.IDs) > 500 {
		fail(w, 400, "нужны ids и auto")
		return
	}
	sc, p := a.scopeOf(r), a.Hub.P()
	for _, id := range req.IDs {
		if !sc.node(p, id) {
			fail(w, 403, "устройство вне вашей зоны ответственности")
			return
		}
		if n := p.Nodes[id]; n != nil && !sc.sysOK(n.System) {
			fail(w, 403, sysDenied(n.System))
			return
		}
	}
	scope := strings.TrimSpace(req.Scope)
	if scope == "" || len(scope) > 80 {
		scope = "группа узлов"
	}
	if err := a.Hub.SetModes(r.Context(), actor(r), req.IDs, req.Auto, scope); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- kitchen controller settings

// read: anyone; write: role from the table; every write is journaled.
var kitchenGet = map[string]bool{"settings": true, "get_schedule": true, "controller_time": true, "jethome_diag": true}
var kitchenPost = map[string]struct{ role, what string }{
	"add_schedule":        {auth.Operator, "добавлено расписание"},
	"remove_schedule":     {auth.Operator, "удалено расписание"},
	"reset_fault":         {auth.Operator, "сброс аварии ПЧ"},
	"settings":            {auth.Admin, "изменены настройки"},
	"controller_time":     {auth.Admin, "установлено время контроллера"},
	"controller_time/ntp": {auth.Admin, "синхронизация времени NTP"},
}

func (a *API) kitchenProxy(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	k, ok := a.Hub.Driver("kitchen").(*drivers.Kitchen)
	if !ok {
		fail(w, 503, "кухонный контроллер не настроен")
		return
	}
	var body []byte
	if r.Method == http.MethodGet {
		if !kitchenGet[path] {
			fail(w, 404, "неизвестный путь")
			return
		}
	} else {
		rule, ok := kitchenPost[path]
		if !ok {
			fail(w, 404, "неизвестный путь")
			return
		}
		if c := auth.FromContext(r.Context()); !auth.Allows(c.Role, rule.role) || !a.scopeOf(r).loc("kitchen") || !a.scopeOf(r).sysOK("ventilation") {
			fail(w, 403, "недостаточно прав")
			return
		}
		body, _ = io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if len(body) > 0 && !json.Valid(body) {
			fail(w, 400, "неверный JSON")
			return
		}
		if len(body) == 0 {
			body = []byte("{}")
		}
	}
	out, code, err := k.Proxy(r.Context(), r.Method, path, body)
	if err != nil {
		fail(w, 502, "кухня: "+err.Error())
		return
	}
	if r.Method == http.MethodPost {
		lvl := "info"
		if code >= 300 {
			lvl = "error"
		}
		a.Hub.Journal(r.Context(), store.JournalEntry{Level: lvl, Category: "config", Username: actor(r).User, Source: "ui",
			Location: "kitchen", Data: body, Message: "Кухня: " + kitchenPost[path].what + map[bool]string{true: "", false: " — ошибка " + strconv.Itoa(code)}[code < 300]})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(out)
}

// ---------------------------------------------------------------- telegram

// tgDriverTest: a test message to the «Связь с контроллерами» chat / topic.
func (a *API) tgDriverTest(w http.ResponseWriter, r *http.Request) {
	spec := a.Bot.Config().DriverChat
	chat, topic, err := telegram.ParseChat(spec)
	if spec == "" || err != nil {
		fail(w, 400, "не задан чат «Связь с контроллерами»")
		return
	}
	if err := a.Bot.SendTopic(r.Context(), chat, topic, "🧪 Тест: здесь будут сообщения о потере и восстановлении связи с контроллерами SCADA"); err != nil {
		fail(w, 502, "Telegram: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// tgTest: a test message to one chat of the whitelist (e.g. a group added to the bot).
func (a *API) tgTest(w http.ResponseWriter, r *http.Request) {
	chat, err := strconv.ParseInt(r.PathValue("chat"), 10, 64)
	var req struct {
		Text  string `json:"text"`
		Topic int64  `json:"topic"` // a topic of the group (0 = the chat's own)
	}
	if err != nil || decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = "🧪 Тестовое сообщение ROBSTOR SCADA"
	}
	send := func() error { return a.Bot.SendText(r.Context(), chat, text) }
	if req.Topic > 0 {
		send = func() error { return a.Bot.SendTopic(r.Context(), chat, req.Topic, html.EscapeString(text)) }
	}
	if err := send(); err != nil {
		fail(w, 502, "Telegram: "+err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("Telegram: тестовое сообщение в чат %d", chat)})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) tgGet(w http.ResponseWriter, r *http.Request) {
	cfg := a.Bot.Config()
	users, err := a.Store.TgUsers(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	masked := ""
	if cfg.Token != "" {
		masked = cfg.Token[:min(6, len(cfg.Token))] + "…" + cfg.Token[max(0, len(cfg.Token)-4):]
	}
	writeJSON(w, 200, map[string]any{"enabled": cfg.Enabled, "token_masked": masked, "has_token": cfg.Token != "",
		"notify_min_severity": cfg.NotifyMinSeverity, "admin_contact": cfg.AdminContact, "proxy": cfg.Proxy, "driver_chat": cfg.DriverChat, "super_users": cfg.SuperUsers, "status": a.Bot.Status(), "users": users,
		"relay_seen": a.Bot.RelayAgentSeen()})
}

func (a *API) tgSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled           *bool    `json:"enabled"` // nil = keep current
		Token             *string  `json:"token"`   // nil or "" = keep current
		NotifyMinSeverity string   `json:"notify_min_severity"`
		AdminContact      *string  `json:"admin_contact"`
		Proxy             *string  `json:"proxy"`
		DriverChat        *string  `json:"driver_chat"`
		SuperUsers        []string `json:"super_users"`
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	cfg := a.Bot.Config()
	if req.Enabled != nil {
		cfg.Enabled = *req.Enabled
	}
	if req.Token != nil && strings.TrimSpace(*req.Token) != "" {
		cfg.Token = strings.TrimSpace(*req.Token)
	}
	if req.NotifyMinSeverity != "" {
		cfg.NotifyMinSeverity = req.NotifyMinSeverity
	}
	if req.AdminContact != nil {
		cfg.AdminContact = strings.TrimSpace(*req.AdminContact)
	}
	if req.Proxy != nil {
		p := strings.TrimSpace(*req.Proxy)
		if u, err := url.Parse(p); p != "" && p != telegram.RelayMode && (err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") || u.Host == "") {
			fail(w, 400, "прокси: адрес вида http://192.168.126.242:3129 или relay (посредник tgproxy -relay на ПК)")
			return
		}
		cfg.Proxy = p
	}
	if req.DriverChat != nil {
		v := strings.TrimSpace(*req.DriverChat)
		if v != "" {
			if _, _, err := telegram.ParseChat(v); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
		cfg.DriverChat = v
	}
	if req.SuperUsers != nil {
		var su []string
		for _, s := range req.SuperUsers {
			if s = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@")); s != "" {
				su = append(su, s)
			}
		}
		cfg.SuperUsers = su
	}
	if err := a.Bot.SetConfig(r.Context(), cfg, actor(r).User); err != nil {
		fail(w, 400, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: map[bool]string{true: "Telegram-бот включён", false: "Telegram-бот выключен"}[cfg.Enabled]})
	writeJSON(w, 200, map[string]any{"ok": true, "status": a.Bot.Status()})
}

func (a *API) tgSaveUser(w http.ResponseWriter, r *http.Request) {
	var u store.TgUser
	if decode(r, &u) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if c := r.PathValue("chat"); c != "" {
		u.ChatID, _ = strconv.ParseInt(c, 10, 64)
	}
	if u.ChatID == 0 {
		fail(w, 400, "нужен chat id")
		return
	}
	for _, l := range u.Locations {
		if a.Hub.P().Locations[l] == nil {
			fail(w, 400, "неизвестная локация "+l)
			return
		}
	}
	saved, err := a.Store.SaveTgUser(r.Context(), u)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: "Telegram: доступ для " + saved.Name + " (chat " + strconv.FormatInt(saved.ChatID, 10) + "), локации: " + strings.Join(saved.Locations, ", ") +
			map[bool]string{true: ", управление", false: ", только просмотр"}[saved.CanControl]})
	writeJSON(w, 200, saved)
}

func (a *API) tgDeleteUser(w http.ResponseWriter, r *http.Request) {
	chat, _ := strconv.ParseInt(r.PathValue("chat"), 10, 64)
	if err := a.Store.DeleteTgUser(r.Context(), chat); err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: "Telegram: удалён доступ chat " + r.PathValue("chat")})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- Telegram relay agent (tgproxy -relay on a PC that reaches Telegram and connects out to this server)

func (a *API) relayAuth(w http.ResponseWriter, r *http.Request) bool {
	k, err := a.Bot.RelayKey(r.Context())
	got := r.Header.Get("X-Relay-Key")
	if err != nil || k == "" || subtle.ConstantTimeCompare([]byte(got), []byte(k)) != 1 {
		fail(w, 401, "ключ посредника")
		return false
	}
	return true
}

func (a *API) relayNext(w http.ResponseWriter, r *http.Request) {
	if !a.relayAuth(w, r) {
		return
	}
	if j := a.Bot.RelayNext(r.Context(), 25*time.Second); j != nil {
		writeJSON(w, 200, j)
		return
	}
	w.WriteHeader(204)
}

func (a *API) relayResult(w http.ResponseWriter, r *http.Request) {
	if !a.relayAuth(w, r) {
		return
	}
	var res telegram.RelayResult
	if decode(r, &res) != nil || res.ID == "" {
		fail(w, 400, "неверный запрос")
		return
	}
	a.Bot.RelayResult(res)
	w.WriteHeader(204)
}

// relayKey: for the admin setting up the agent on the PC.
func (a *API) relayKey(w http.ResponseWriter, r *http.Request) {
	k, err := a.Bot.RelayKey(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"key": k})
}
