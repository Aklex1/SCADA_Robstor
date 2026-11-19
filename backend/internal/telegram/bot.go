// Package telegram: SCADA bot. Whitelisted chats (admin UI) get a step-by-step menu:
// location -> system (Освещение / Отопление / Шторы …) -> device -> action.
// Commands go through core.Hub with the same rules as the UI (locks, auto mode, journal).
package telegram

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
)

type Config struct {
	Enabled           bool   `json:"enabled"`
	Token             string `json:"token"`
	NotifyMinSeverity string `json:"notify_min_severity"`
	AdminContact      string `json:"admin_contact"` // shown to chats that are not whitelisted
	// Proxy for the bot only (http://host:port): when the server itself can't reach api.telegram.org
	Proxy string `json:"proxy"`
	// controller connection lost / restored → this chat («ChatID» or «ChatID:тема», e.g. -1003815487269:33)
	DriverChat string `json:"driver_chat"`
	// full access from any whitelisted chat: every location, switching even in «Авто» (the device goes to «Ручной»)
	SuperUsers []string `json:"super_users"`
}

const defaultAdminContact = "@Alex_mlr_dev"

type Bot struct {
	driverDown map[string]bool // controllers whose loss was reported (guarded by mu)
	hub        *core.Hub
	st         *store.Store
	log        *slog.Logger
	cl         *http.Client
	relay      *relay

	mu       sync.Mutex
	cfg      Config
	username string
	lastErr  string
	running  bool
	restart  chan struct{}
}

func New(hub *core.Hub, st *store.Store, log *slog.Logger) *Bot {
	// HTTPS only, TLS ≥ 1.2 with full certificate verification (system CA store).
	// Proxy from HTTPS_PROXY is allowed: TLS stays end-to-end to api.telegram.org (CONNECT tunnel).
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	b := &Bot{hub: hub, st: st, log: log.With("module", "telegram"), relay: newRelay(),
		restart: make(chan struct{}, 1), cfg: Config{NotifyMinSeverity: "major"}}
	b.cl = &http.Client{Timeout: 70 * time.Second, Transport: botTransport{b: b, direct: tr}}
	// the bot's own proxy from the settings wins; otherwise HTTPS_PROXY of the environment
	tr.Proxy = func(r *http.Request) (*url.URL, error) {
		if p := strings.TrimSpace(b.Config().Proxy); p != "" && p != RelayMode {
			return url.Parse(p)
		}
		return http.ProxyFromEnvironment(r)
	}
	return b
}

func (b *Bot) Config() Config { b.mu.Lock(); defer b.mu.Unlock(); return b.cfg }

func (b *Bot) SetConfig(ctx context.Context, c Config, user string) error {
	if c.Enabled && c.Token == "" {
		return fmt.Errorf("укажите токен бота")
	}
	if err := b.st.SetSetting(ctx, "telegram", c, user); err != nil {
		return err
	}
	b.mu.Lock()
	b.cfg = c
	b.mu.Unlock()
	select {
	case b.restart <- struct{}{}:
	default:
	}
	return nil
}

func (b *Bot) Status() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return map[string]any{"running": b.running, "username": b.username, "error": b.lastErr}
}

func (b *Bot) Run(ctx context.Context) {
	var c Config
	if ok, _ := b.st.GetSetting(ctx, "telegram", &c); ok {
		if c.NotifyMinSeverity == "" {
			c.NotifyMinSeverity = "major"
		}
		// 2026-10-14: controller connection alerts → the topic 33 of the group «Холодильник на кухне» (once; editable in the settings)
		var superSeeded bool
		if found, _ := b.st.GetSetting(ctx, "seed:2026-10-15:super-users", &superSeeded); !found {
			if len(c.SuperUsers) == 0 {
				c.SuperUsers = []string{"alex_mlr_dev", "paveval"}
				_ = b.st.SetSetting(ctx, "telegram", c, "system")
			}
			_ = b.st.SetSetting(ctx, "seed:2026-10-15:super-users", true, "system")
		}
		var seeded bool
		if found, _ := b.st.GetSetting(ctx, "seed:2026-10-14:driver-chat", &seeded); !found {
			if c.DriverChat == "" {
				c.DriverChat = "-1003815487269:33"
				_ = b.st.SetSetting(ctx, "telegram", c, "system")
			}
			_ = b.st.SetSetting(ctx, "seed:2026-10-14:driver-chat", true, "system")
		}
		b.mu.Lock()
		b.cfg = c
		b.mu.Unlock()
	}
	for ctx.Err() == nil {
		cfg := b.Config()
		if !cfg.Enabled || cfg.Token == "" {
			b.setRunning(false, "", "")
			select {
			case <-ctx.Done():
				return
			case <-b.restart:
			}
			continue
		}
		pctx, cancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-b.restart:
				cancel()
			case <-pctx.Done():
			}
		}()
		b.poll(pctx, cfg.Token)
		cancel()
		if ctx.Err() == nil {
			time.Sleep(3 * time.Second)
		}
	}
}

func (b *Bot) setRunning(on bool, user, errText string) {
	b.mu.Lock()
	b.running, b.username, b.lastErr = on, user, errText
	b.mu.Unlock()
}

// ---------------------------------------------------------------- Bot API

func (b *Bot) call(ctx context.Context, token, method string, req any, out any) error {
	body, _ := json.Marshal(req)
	r, _ := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+token+"/"+method, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	resp, err := b.cl.Do(r)
	if err != nil { // the URL carries the token: never let it into logs and the UI
		return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), token, "<token>"))
	}
	defer resp.Body.Close()
	var env struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return err
	}
	if !env.OK {
		return fmt.Errorf("telegram %s: %s", method, env.Description)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

type tgFrom struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// isSuper: the sender is one of the bot's full-access people (Telegram username or numeric id).
func (b *Bot) isSuper(from tgFrom) bool {
	name, id := strings.ToLower(from.Username), strconv.FormatInt(from.ID, 10)
	for _, s := range b.Config().SuperUsers {
		s = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
		if s != "" && ((name != "" && s == name) || s == id) {
			return true
		}
	}
	return false
}

// mayControl: a group chat may name the people allowed to switch (Controllers); a private chat is the person itself.
func mayControl(u store.TgUser, from tgFrom) bool {
	if !u.CanControl {
		return false
	}
	if len(u.Controllers) == 0 {
		return true
	}
	name, id := strings.ToLower(from.Username), strconv.FormatInt(from.ID, 10)
	for _, c := range u.Controllers {
		if (name != "" && c == name) || c == id {
			return true
		}
	}
	return false
}

type update struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		MessageID int64 `json:"message_id"`
		Thread    int64 `json:"message_thread_id"`
		Chat      struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		From tgFrom `json:"from"`
		Text string `json:"text"`
	} `json:"message"`
	Callback *struct {
		ID      string `json:"id"`
		Data    string `json:"data"`
		From    tgFrom `json:"from"`
		Message struct {
			MessageID int64 `json:"message_id"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

func (b *Bot) poll(ctx context.Context, token string) {
	var me struct {
		Username string `json:"username"`
	}
	if err := b.call(ctx, token, "getMe", map[string]any{}, &me); err != nil {
		b.log.Warn("getMe", "err", err)
		b.setRunning(false, "", err.Error())
		return
	}
	_ = b.call(ctx, token, "setMyCommands", map[string]any{"commands": []map[string]string{
		{"command": "start", "description": "Меню управления"}, {"command": "alarms", "description": "Активные аварии"}}}, nil)
	b.setRunning(true, me.Username, "")
	b.log.Info("bot started", "username", me.Username)

	var offset int64
	for ctx.Err() == nil {
		var ups []update
		err := b.call(ctx, token, "getUpdates", map[string]any{"offset": offset, "timeout": 50,
			"allowed_updates": []string{"message", "callback_query"}}, &ups)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			b.setRunning(true, me.Username, err.Error())
			time.Sleep(5 * time.Second)
			continue
		}
		b.mu.Lock()
		b.lastErr = "" // a passing error (e.g. the old instance's poll right after a restart) is over
		b.mu.Unlock()
		for _, u := range ups {
			offset = u.UpdateID + 1
			b.handle(ctx, token, u)
		}
	}
}

// ---------------------------------------------------------------- screens

type btn struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type screen struct {
	text   string
	kb     [][]btn
	thread int64 // forum topic of a new message (0 = «Общее»)
}

var sysTitle = map[string]string{"lighting": "💡 Освещение", "heating": "🔥 Отопление", "curtains": "🪟 Шторы",
	"hvac": "❄️ Климат", "ventilation": "🌀 Вентиляция", "equipment": "⚙️ Оборудование"}
var sysOrder = []string{"lighting", "heating", "hvac", "ventilation", "curtains", "equipment"}

func (b *Bot) handle(ctx context.Context, token string, u update) {
	var chat, msgID int64
	var data, cbID string
	if u.Message != nil {
		chat, data = u.Message.Chat.ID, strings.TrimSpace(u.Message.Text)
	} else if u.Callback != nil {
		chat, msgID, data, cbID = u.Callback.Message.Chat.ID, u.Callback.Message.MessageID, u.Callback.Data, u.Callback.ID
	} else {
		return
	}
	var from tgFrom
	if u.Message != nil {
		from = u.Message.From
	} else {
		from = u.Callback.From
	}
	user, ok, err := b.st.TgUser(ctx, chat)
	if err != nil {
		b.log.Error("tg user", "err", err)
		return
	}
	if !ok && b.isSuper(from) { // a full-access person may use the bot from any chat, e.g. a private one
		user, ok = store.TgUser{ChatID: chat, Name: "@" + from.Username, Active: true}, true
	}
	if !ok {
		if u.Message != nil {
			contact := b.Config().AdminContact
			if contact == "" {
				contact = defaultAdminContact
			}
			b.send(ctx, token, chat, 0, screen{text: fmt.Sprintf(
				"Ваш ChatID: <code>%d</code>\n\nНапишите администратору для добавления нового пользователя: %s", chat, esc(contact))})
		}
		if cbID != "" {
			_ = b.call(ctx, token, "answerCallbackQuery", map[string]any{"callback_query_id": cbID, "text": "Нет доступа"}, nil)
		}
		return
	}
	b.st.TouchTgUser(ctx, chat)
	if b.isSuper(from) {
		user.Super, user.CanControl, user.Controllers = true, true, nil
		user.Locations = user.Locations[:0:0]
		for id := range b.hub.P().Locations {
			user.Locations = append(user.Locations, id)
		}
	}

	var sc screen
	alert := ""
	switch {
	case data == "/start" || data == "/menu" || data == "M":
		sc = b.root(user)
		msgID = map[bool]int64{true: 0, false: msgID}[u.Message != nil]
	case data == "/alarms" || data == "A":
		sc = b.alarms(ctx, user)
		msgID = map[bool]int64{true: 0, false: msgID}[u.Message != nil]
	case strings.HasPrefix(data, "l:"):
		sc = b.location(user, data[2:])
	case strings.HasPrefix(data, "s:"):
		p := strings.Split(data, ":")
		page := 0
		if len(p) > 3 {
			page, _ = strconv.Atoi(p[3])
		}
		if len(p) >= 3 {
			sc = b.system(user, p[1], p[2], page)
		}
	case strings.HasPrefix(data, "n:"):
		sc = b.node(user, data[2:], "")
	case strings.HasPrefix(data, "c:"):
		p := strings.SplitN(data, ":", 4) // c:<node key>:<action>[:<value>]
		if len(p) < 3 {
			break
		}
		idx := p[1]
		var val any
		if len(p) == 4 {
			if f, err := strconv.ParseFloat(p[3], 64); err == nil && p[2] != "select" {
				val = f
			} else {
				val = p[3]
			}
		}
		res := ""
		if !mayControl(user, from) {
			res = "Управлять из этой группы могут только: @" + strings.Join(user.Controllers, ", @")
			if len(user.Controllers) == 0 {
				res = "Нет прав на управление"
			}
		} else {
			res = b.command(ctx, user, idx, p[2], val)
		}
		if res != "" {
			alert = res
		}
		time.Sleep(700 * time.Millisecond) // let the new state arrive
		sc = b.node(user, idx, map[bool]string{true: "✅ Команда отправлена", false: ""}[res == ""])
	default:
		sc = b.root(user)
		msgID = 0
	}
	if u.Message != nil { // a command typed in a forum topic: answer there
		sc.thread = u.Message.Thread
	}
	if cbID != "" {
		req := map[string]any{"callback_query_id": cbID}
		if alert != "" {
			req["text"], req["show_alert"] = alert, true
		}
		_ = b.call(ctx, token, "answerCallbackQuery", req, nil)
	}
	b.send(ctx, token, chat, msgID, sc)
}

// SendText: a plain message to a chat (admin «Тест» in the settings) — into the chat's own topic.
func (b *Bot) SendText(ctx context.Context, chat int64, text string) error {
	topic := int64(0)
	if u, ok, _ := b.st.TgUser(ctx, chat); ok {
		topic = u.Topic
	}
	return b.SendTopic(ctx, chat, topic, text)
}

// Notice: a scenario message (topic < 0 = the chat's own topic); offNode != "" adds «⏻ Выключить …» —
// pressed in the chat, it switches the device off by the chat's rights (manual mode, «Управление» of the chat).
func (b *Bot) Notice(ctx context.Context, chat, topic int64, text, offNode string) error {
	cfg := b.Config()
	if !cfg.Enabled || cfg.Token == "" {
		return fmt.Errorf("бот выключен или не задан токен")
	}
	u, ok, err := b.st.TgUser(ctx, chat)
	if err != nil || !ok {
		return fmt.Errorf("чат %d не в списке разрешённых", chat)
	}
	if topic < 0 {
		topic = u.Topic
	}
	sc := screen{text: text, thread: topic}
	if n := b.hub.P().Nodes[offNode]; n != nil && u.CanControl {
		sc.kb = [][]btn{{{Text: "⏻ Выключить: " + n.Name, Data: "c:" + nodeKey(n.FullID) + ":off"}}}
	}
	req := map[string]any{"chat_id": chat, "text": sc.text, "parse_mode": "HTML"}
	if topic > 0 {
		req["message_thread_id"] = topic
	}
	if sc.kb != nil {
		req["reply_markup"] = map[string]any{"inline_keyboard": sc.kb}
	}
	return b.call(ctx, cfg.Token, "sendMessage", req, nil)
}

// SendTopic: to a topic of a forum group (topic 0 = «Общее»).
func (b *Bot) SendTopic(ctx context.Context, chat, topic int64, text string) error {
	cfg := b.Config()
	if !cfg.Enabled || cfg.Token == "" {
		return fmt.Errorf("бот выключен или не задан токен")
	}
	if _, ok, err := b.st.TgUser(ctx, chat); err != nil || !ok {
		return fmt.Errorf("чат %d не в списке разрешённых", chat)
	}
	req := map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML"}
	if topic > 0 {
		req["message_thread_id"] = topic
	}
	return b.call(ctx, cfg.Token, "sendMessage", req, nil)
}

// ParseChat: «-1003815487269» or «-1003815487269:33» (chat and forum topic).
func ParseChat(s string) (chat, topic int64, err error) {
	s = strings.TrimSpace(s)
	c, t, _ := strings.Cut(s, ":")
	if chat, err = strconv.ParseInt(strings.TrimSpace(c), 10, 64); err != nil {
		return 0, 0, fmt.Errorf("чат: число, для темы — «ChatID:номер темы»")
	}
	if t != "" {
		if topic, err = strconv.ParseInt(strings.TrimSpace(t), 10, 64); err != nil || topic < 0 {
			return 0, 0, fmt.Errorf("номер темы — число")
		}
	}
	return chat, topic, nil
}

// DriverChanged: controller connection lost (reported if still down after a minute) / restored (if the loss was reported).
func (b *Bot) DriverChanged(name, title string, online bool, lostAt time.Time) {
	spec := strings.TrimSpace(b.Config().DriverChat)
	if spec == "" {
		return
	}
	chat, topic, err := ParseChat(spec)
	if err != nil {
		return
	}
	ctx := context.Background()
	b.mu.Lock()
	if b.driverDown == nil {
		b.driverDown = map[string]bool{}
	}
	b.mu.Unlock()
	if !online {
		time.Sleep(time.Minute)
		if on, _ := b.hub.DriverStatus(); on[name] {
			return // a short break: not news
		}
		b.mu.Lock()
		b.driverDown[name] = true
		b.mu.Unlock()
		msg := fmt.Sprintf("🔴 <b>Нет связи с контроллером</b> «%s» (с %s)", esc(title), lostAt.Format("15:04"))
		if err := b.SendTopic(ctx, chat, topic, msg); err != nil {
			b.log.Warn("driver alert", "err", err)
		}
		return
	}
	b.mu.Lock()
	reported := b.driverDown[name]
	delete(b.driverDown, name)
	b.mu.Unlock()
	if !reported {
		return
	}
	gap := time.Since(lostAt).Round(time.Minute)
	msg := fmt.Sprintf("🟢 Связь с контроллером «%s» восстановлена (перерыв %s, с %s)", esc(title), ruDur(gap), lostAt.Format("15:04"))
	if err := b.SendTopic(ctx, chat, topic, msg); err != nil {
		b.log.Warn("driver alert", "err", err)
	}
}

func ruDur(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d мин", max(1, int(d.Minutes())))
	}
	return fmt.Sprintf("%d ч %d мин", int(d.Hours()), int(d.Minutes())%60)
}

func (b *Bot) send(ctx context.Context, token string, chat, msgID int64, sc screen) error {
	req := map[string]any{"chat_id": chat, "text": sc.text, "parse_mode": "HTML"}
	if sc.thread > 0 && msgID == 0 {
		req["message_thread_id"] = sc.thread
	}
	if sc.kb != nil {
		req["reply_markup"] = map[string]any{"inline_keyboard": sc.kb}
	}
	method := "sendMessage"
	if msgID != 0 {
		method, req["message_id"] = "editMessageText", msgID
	}
	if err := b.call(ctx, token, method, req, nil); err != nil && !strings.Contains(err.Error(), "not modified") {
		b.log.Warn("send", "err", err)
		return err
	}
	return nil
}

// deliver: an alarm message must not be lost while Telegram is unreachable (relay agent on the PC down, network
// outage): retried every 30 s for up to 3 h. Telegram's own refusals ("telegram sendMessage: …") are not retried.
func (b *Bot) deliver(what string, f func() error) {
	go func() {
		for try := 0; try < 360; try++ {
			err := f()
			if err == nil {
				if try > 0 {
					b.log.Info("telegram: delivered after retries", "what", what, "tries", try+1)
				}
				return
			}
			if strings.HasPrefix(err.Error(), "telegram ") || strings.Contains(err.Error(), "не в списке") {
				return
			}
			time.Sleep(30 * time.Second)
		}
		b.log.Warn("telegram: not delivered in 3 h", "what", what)
	}()
}

func (b *Bot) allowed(u store.TgUser, loc string) bool {
	for _, l := range u.Locations {
		if l == loc {
			return true
		}
	}
	return false
}

func (b *Bot) userLocations(u store.TgUser) []*config.Location {
	var out []*config.Location
	for _, f := range b.hub.P().Floors {
		for _, l := range f.Locations {
			if b.allowed(u, l.ID) {
				out = append(out, l)
			}
		}
	}
	return out
}

func (b *Bot) root(u store.TgUser) screen {
	locs := b.userLocations(u)
	if len(locs) == 1 {
		return b.location(u, locs[0].ID)
	}
	sc := screen{text: fmt.Sprintf("🏢 <b>SCADA</b>\n%s, выберите локацию:", esc(u.Name))}
	for _, l := range locs {
		sc.kb = append(sc.kb, []btn{{Text: "📍 " + l.Name, Data: "l:" + l.ID}})
	}
	sc.kb = append(sc.kb, []btn{{Text: "⚠ Аварии", Data: "A"}})
	if len(locs) == 0 {
		sc.text = "Вам не назначено ни одной локации. Обратитесь к администратору."
	}
	return sc
}

func (b *Bot) location(u store.TgUser, locID string) screen {
	l := b.hub.P().Locations[locID]
	if l == nil || !b.allowed(u, locID) {
		return b.root(u)
	}
	systems := map[string]bool{}
	for _, s := range l.Segments {
		systems[s.System] = true
	}
	sc := screen{text: fmt.Sprintf("📍 <b>%s</b>\nВыберите систему:", esc(l.Name))}
	var row []btn
	for _, sys := range sysOrder {
		if !systems[sys] {
			continue
		}
		row = append(row, btn{Text: sysTitle[sys], Data: "s:" + locID + ":" + sys})
		if len(row) == 2 {
			sc.kb, row = append(sc.kb, row), nil
		}
	}
	if row != nil {
		sc.kb = append(sc.kb, row)
	}
	nav := []btn{{Text: "⚠ Аварии", Data: "A"}}
	if len(u.Locations) > 1 {
		nav = append([]btn{{Text: "⬅ Локации", Data: "M"}}, nav...)
	}
	sc.kb = append(sc.kb, nav)
	return sc
}

const pageSize = 10

func (b *Bot) system(u store.TgUser, locID, sys string, page int) screen {
	l := b.hub.P().Locations[locID]
	if l == nil || !b.allowed(u, locID) {
		return b.root(u)
	}
	var nodes []*config.Node
	for _, s := range l.Segments {
		if s.System == sys {
			for _, n := range s.Nodes {
				if !n.Hidden {
					nodes = append(nodes, n)
				}
			}
		}
	}
	sc := screen{text: fmt.Sprintf("📍 %s → <b>%s</b>", esc(l.Name), sysTitle[sys])}
	// sensors as text lines (temperatures), devices as buttons
	var devices []*config.Node
	for _, n := range nodes {
		if n.Kind == "sensor" {
			st, _ := b.hub.State(n.FullID)
			zone := n.Zone
			if zone == "" {
				zone = n.Name
			}
			sc.text += fmt.Sprintf("\n🌡 %s: <b>%s</b>", esc(zone), stateText(n, st))
		} else {
			devices = append(devices, n)
		}
	}
	pages := (len(devices) + pageSize - 1) / pageSize
	if page >= pages {
		page = 0
	}
	from, to := page*pageSize, min((page+1)*pageSize, len(devices))
	var row []btn
	for _, n := range devices[from:to] {
		st, _ := b.hub.State(n.FullID)
		label := n.Name
		if n.Zone != "" && sys != "curtains" {
			label = n.Zone + " · " + n.Name
		}
		row = append(row, btn{Text: fmt.Sprintf("%s %s", icon(n, st), trim(label, 26)), Data: "n:" + nodeKey(n.FullID)})
		if len(row) == 2 {
			sc.kb, row = append(sc.kb, row), nil
		}
	}
	if row != nil {
		sc.kb = append(sc.kb, row)
	}
	if pages > 1 {
		var nav []btn
		if page > 0 {
			nav = append(nav, btn{Text: "◀", Data: fmt.Sprintf("s:%s:%s:%d", locID, sys, page-1)})
		}
		nav = append(nav, btn{Text: fmt.Sprintf("%d / %d", page+1, pages), Data: fmt.Sprintf("s:%s:%s:%d", locID, sys, page)})
		if page < pages-1 {
			nav = append(nav, btn{Text: "▶", Data: fmt.Sprintf("s:%s:%s:%d", locID, sys, page+1)})
		}
		sc.kb = append(sc.kb, nav)
	}
	sc.kb = append(sc.kb, []btn{{Text: "⬅ Назад", Data: "l:" + locID}, {Text: "🔄", Data: fmt.Sprintf("s:%s:%s:%d", locID, sys, page)}})
	return sc
}

func (b *Bot) node(u store.TgUser, idx string, note string) screen {
	n := b.nodeByKey(idx)
	if n == nil {
		return b.root(u)
	}
	if !b.allowed(u, n.Location) {
		return b.root(u)
	}
	st, _ := b.hub.State(n.FullID)
	auto := b.hub.IsAuto(n.FullID)
	unlocked := b.hub.ControlEnabled(n.Segment)
	loc := b.hub.P().Locations[n.Location]

	text := fmt.Sprintf("%s <b>%s</b>\n📍 %s", icon(n, st), esc(n.Name), esc(loc.Name))
	if n.Zone != "" {
		text += " · " + esc(n.Zone)
	}
	text += fmt.Sprintf("\nСостояние: <b>%s</b>", stateText(n, st))
	if t, ok := st.Attrs["temperature"]; ok && n.Kind == "climate" {
		text += fmt.Sprintf("\nУставка: %v°", t)
	}
	if n.Kind != "sensor" {
		text += "\nРежим: " + map[bool]string{true: "🅰 автомат", false: "✋ ручной"}[auto]
	}
	var kb [][]btn
	c := func(label, action string) btn { return btn{Text: label, Data: fmt.Sprintf("c:%s:%s", idx, action)} }
	cv := func(label, action string, v any) btn {
		return btn{Text: label, Data: fmt.Sprintf("c:%s:%s:%v", idx, action, v)}
	}
	switch {
	case n.Kind == "sensor":
	case !u.CanControl:
		text += "\n\n👁 Только просмотр"
	case !unlocked && !u.Super:
		text += "\n\n🔒 Управление этим сегментом заблокировано в SCADA"
	case auto && !u.Super:
		text += "\n\n🅰 Узел в автомате — управление из SCADA (переведите в ручной режим)"
	default:
		if !unlocked {
			text += "\n\n🔒 Раздел «только наблюдение» в SCADA — управляете по полному доступу"
		}
		if auto {
			text += "\n\n🅰 Узел в автомате: команда переведёт его в «Ручной» (полный доступ)"
		}
		switch n.Kind {
		case "cover":
			kb = append(kb, []btn{c("▲ Открыть", "open"), c("■ Стоп", "stop"), c("▼ Закрыть", "close")})
		case "action":
			var row []btn
			for _, a := range []struct{ k, t string }{{"up", "▲ Вверх"}, {"stop", "■ Стоп"}, {"down", "▼ Вниз"}} {
				if n.Actions[a.k] != "" {
					row = append(row, c(a.t, a.k))
				}
			}
			kb = append(kb, row)
		case "select":
			var opts []string
			if len(n.Actions) > 0 {
				for _, o := range []string{"Выкл", "Мин", "Сред", "Макс"} {
					if n.Actions[o] != "" {
						opts = append(opts, o)
					}
				}
			} else if raw, ok := st.Attrs["options"].([]any); ok {
				for _, o := range raw {
					opts = append(opts, fmt.Sprint(o))
				}
			}
			var row []btn
			for _, o := range opts {
				row = append(row, cv(o, "select", o))
			}
			kb = append(kb, row)
		case "climate":
			kb = append(kb, []btn{c("✅ Включить", "on"), c("⛔ Выключить", "off")})
			if t, ok := st.Attrs["temperature"].(float64); ok {
				kb = append(kb, []btn{cv("− 0.5°", "set_temperature", t-0.5), cv("+ 0.5°", "set_temperature", t+0.5)})
			}
		default:
			kb = append(kb, []btn{c("✅ Включить", "on"), c("⛔ Выключить", "off")})
			if n.Speed {
				kb = append(kb, []btn{cv("25%", "set_speed", 25), cv("50%", "set_speed", 50), cv("75%", "set_speed", 75), cv("100%", "set_speed", 100)})
			}
		}
	}
	if note != "" {
		text += "\n\n" + note
	}
	kb = append(kb, []btn{{Text: "⬅ Назад", Data: "s:" + n.Location + ":" + n.System}, {Text: "🔄", Data: "n:" + idx}, {Text: "🏠", Data: "M"}})
	return screen{text: text, kb: kb}
}

func (b *Bot) command(ctx context.Context, u store.TgUser, idx string, action string, val any) string {
	n := b.nodeByKey(idx)
	if n == nil {
		return "Неизвестный прибор"
	}
	if !b.allowed(u, n.Location) || !u.CanControl {
		return "Нет прав на управление"
	}
	if u.Super && b.hub.IsAuto(n.FullID) { // full access: take the device out of «Авто», so a scenario doesn't undo the command
		if err := b.hub.SetModes(ctx, core.Actor{User: "tg:" + u.Name, Role: "operator", Source: "telegram"}, []string{n.FullID}, false, n.Name); err != nil {
			return "Ошибка: " + err.Error()
		}
	}
	err := b.hub.Command(ctx, core.Actor{User: "tg:" + u.Name, Role: "operator", Source: "telegram", Unlocked: u.Super}, n.FullID, drivers.Command{Action: action, Value: val})
	if err != nil {
		return "Ошибка: " + err.Error()
	}
	return ""
}

func (b *Bot) alarms(ctx context.Context, u store.TgUser) screen {
	list, _ := b.st.OpenAlarms(ctx)
	text := "⚠ <b>Активные аварии</b>"
	count := 0
	for _, a := range list {
		if a.ClearedAt != nil || (a.Location != "" && !b.allowed(u, a.Location)) {
			continue
		}
		count++
		text += fmt.Sprintf("\n%s %s <i>(%s)</i>", sevIcon(a.Severity), esc(a.Message), a.RaisedAt.Local().Format("02.01 15:04"))
	}
	if count == 0 {
		text += "\nНет активных аварий ✅"
	}
	return screen{text: text, kb: [][]btn{{{Text: "🔄", Data: "A"}, {Text: "🏠 Меню", Data: "M"}}}}
}

// Notify implements core.Notifier: alarms go to whitelisted chats of that location.
func (b *Bot) Notify(ctx context.Context, a store.Alarm, cleared bool) {
	cfg := b.Config()
	if !cfg.Enabled || cfg.Token == "" {
		return
	}
	if strings.HasPrefix(a.Code, "battery:") {
		// low batteries: always, to the service chat / topic (with the controller connection messages)
		if chat, topic, err := ParseChat(strings.TrimSpace(cfg.DriverChat)); cfg.DriverChat != "" && err == nil {
			text := "🪫 <b>Низкий заряд</b>\n" + esc(a.Message)
			if cleared {
				text = "🔋 Заряд в норме\n" + esc(a.Message)
			}
			b.deliver("battery "+a.Code, func() error { return b.SendTopic(context.Background(), chat, topic, text) })
		}
		return
	}
	// «power not confirmed after a restart» is a warning, but somebody has to go and check: always sent
	if sevRank[a.Severity] < sevRank[cfg.NotifyMinSeverity] && !strings.HasPrefix(a.Code, "unconfirmed:") {
		return
	}
	users, err := b.st.TgUsers(ctx)
	if err != nil {
		return
	}
	text := fmt.Sprintf("%s <b>АВАРИЯ</b> (%s)\n%s\n%s", sevIcon(a.Severity), a.Severity, esc(a.Message), a.RaisedAt.Local().Format("02.01 15:04:05"))
	if cleared {
		text = "✅ <b>Норма</b>\n" + esc(a.Message)
	}
	for _, u := range users {
		if !u.Active || !u.Notify || (a.Location != "" && !b.allowed(u, a.Location)) {
			continue
		}
		sc := screen{text: text, kb: [][]btn{{{Text: "⚠ Аварии", Data: "A"}}}, thread: u.Topic}
		chat := u.ChatID
		b.deliver("alarm "+a.Code, func() error { return b.send(context.Background(), b.Config().Token, chat, 0, sc) })
	}
}

// ---------------------------------------------------------------- formatting

var sevRank = map[string]int{"info": 0, "warning": 1, "major": 2, "critical": 3}

func sevIcon(s string) string {
	return map[string]string{"critical": "🔴", "major": "🟠", "warning": "🟡", "info": "🔵"}[s]
}

func esc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func trim(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func stateText(n *config.Node, st core.NodeState) string {
	if !st.Available || st.Value == "unavailable" {
		return "нет связи"
	}
	if n.Kind == "sensor" && st.Num != nil {
		return fmt.Sprintf("%.1f°", *st.Num)
	}
	if n.Speed && st.Value == "on" {
		if s, ok := st.Attrs["speed"]; ok && s != nil {
			return fmt.Sprintf("ВКЛ %v%%", deref(s))
		}
	}
	m := map[string]string{"on": "ВКЛ", "off": "ВЫКЛ", "open": "открыто", "closed": "закрыто", "opening": "открывается",
		"closing": "закрывается", "cool": "охлаждение", "heat": "нагрев", "ready": "готов", "unknown": "нет данных"}
	if v, ok := m[st.Value]; ok {
		return v
	}
	if n.Unit != "" {
		return st.Value + " " + n.Unit
	}
	return st.Value
}

func deref(v any) any {
	if p, ok := v.(*float64); ok && p != nil {
		return *p
	}
	return v
}

func icon(n *config.Node, st core.NodeState) string {
	if !st.Available || st.Value == "unavailable" {
		return "❌"
	}
	on := st.Value == "on" || st.Value == "open" || st.Value == "cool" || st.Value == "heat" ||
		st.Value == "Мин" || st.Value == "Сред" || st.Value == "Макс"
	switch n.Kind {
	case "light":
		return map[bool]string{true: "💡", false: "⚫"}[on]
	case "cover", "action":
		return "🪟"
	case "climate":
		return map[bool]string{true: "❄️", false: "⚫"}[on]
	case "sensor":
		return "🌡"
	}
	return map[bool]string{true: "🟢", false: "⚪"}[on]
}

// nodeKey: short stable key of a device for callback data (survives device list changes).
func nodeKey(id string) string {
	h := fnv.New32a()
	h.Write([]byte(id))
	return strconv.FormatUint(uint64(h.Sum32()), 36)
}

func (b *Bot) nodeByKey(k string) *config.Node {
	for id, n := range b.hub.P().Nodes {
		if nodeKey(id) == k && !n.Hidden {
			return n
		}
	}
	return nil
}
