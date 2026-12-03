// Package api exposes REST + WebSocket for the React frontend.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"scada/internal/auth"
	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
	"scada/internal/telegram"
)

type API struct {
	Season      *core.Season
	Hub         *core.Hub
	Alarms      *core.Alarms
	Scheduler   *core.Scheduler
	Auto        *core.Engine
	Bot         *telegram.Bot
	Devices     *core.Devices
	Ctrls       *core.Controllers
	CtrlBackups *core.CtrlBackups
	Auth        *auth.Auth
	Store       *store.Store
	Log         *slog.Logger
	WebDir      string
	TZ          *time.Location
}

func (a *API) Handler() http.Handler {
	pub := http.NewServeMux()
	pub.HandleFunc("POST /api/login", a.login)
	pub.HandleFunc("GET /api/health", a.health)
	pub.HandleFunc("GET /api/tgrelay/next", a.relayNext) // key in X-Relay-Key
	pub.HandleFunc("POST /api/tgrelay/result", a.relayResult)

	priv := http.NewServeMux()
	priv.HandleFunc("GET /api/me", a.me)
	priv.HandleFunc("GET /api/plant", a.plant)
	priv.HandleFunc("GET /api/snapshot", a.snapshot)
	priv.HandleFunc("GET /api/ws", a.ws)
	priv.HandleFunc("POST /api/nodes/{id}/command", a.need(auth.User, a.command))
	priv.HandleFunc("GET /api/widget/tree", a.need(auth.User, a.widgetTree))
	priv.HandleFunc("POST /api/widget/switch", a.need(auth.User, a.widgetSwitch))
	priv.HandleFunc("POST /api/widget/heartbeat", a.need(auth.User, a.widgetHeartbeat))
	priv.HandleFunc("PUT /api/nodes/{id}/mode", a.need(auth.Operator, a.nodeMode))
	priv.HandleFunc("PUT /api/segments/{id}/mode", a.need(auth.Operator, a.segmentMode))
	priv.HandleFunc("PUT /api/modes", a.need(auth.Operator, a.groupMode))
	priv.HandleFunc("PUT /api/locations/{id}/mode", a.need(auth.Operator, a.locationMode))
	priv.HandleFunc("PUT /api/segments/{id}/control", a.need(auth.Admin, a.segmentControl))
	priv.HandleFunc("GET /api/nodes/{id}/history", a.history)
	priv.HandleFunc("GET /api/charts/{location}", a.charts)
	priv.HandleFunc("GET /api/analytics/{location}", a.need(auth.Operator, a.analyticsCSV))
	priv.HandleFunc("GET /api/decisions/{location}", a.need(auth.Operator, a.decisions))
	priv.HandleFunc("GET /api/schedules", a.listSchedules)
	priv.HandleFunc("POST /api/schedules", a.need(auth.Operator, a.saveSchedule))
	priv.HandleFunc("PUT /api/schedules/{id}", a.need(auth.Operator, a.saveSchedule))
	priv.HandleFunc("DELETE /api/schedules/{id}", a.need(auth.Operator, a.deleteSchedule))
	priv.HandleFunc("GET /api/alarms", a.listAlarms)
	priv.HandleFunc("POST /api/alarms/{id}/ack", a.need(auth.Operator, a.ackAlarm))
	priv.HandleFunc("POST /api/alarms/ack-all", a.need(auth.Operator, a.ackAll))
	priv.HandleFunc("GET /api/journal", a.journal)
	priv.HandleFunc("GET /api/runtime", a.runtime)
	priv.HandleFunc("GET /api/users", a.need(auth.Admin, a.listUsers))
	priv.HandleFunc("POST /api/users", a.need(auth.Admin, a.saveUser))
	priv.HandleFunc("PUT /api/users/{id}", a.need(auth.Admin, a.saveUser))
	priv.HandleFunc("DELETE /api/users/{id}", a.need(auth.Admin, a.deleteUser))
	priv.HandleFunc("POST /api/users/{id}/unlock", a.need(auth.Admin, a.unlockUser))
	priv.HandleFunc("GET /api/logins", a.need(auth.Admin, a.logins))
	priv.HandleFunc("GET /api/security", a.securityGet)
	priv.HandleFunc("PUT /api/security", a.need(auth.Admin, a.securitySave))
	priv.HandleFunc("POST /api/me/password", a.changePassword)
	priv.HandleFunc("PUT /api/me/prefs", a.savePrefs)
	priv.HandleFunc("GET /api/devices", a.need(auth.Admin, a.devicesList))
	priv.HandleFunc("POST /api/devices", a.need(auth.Admin, a.deviceAdd))
	priv.HandleFunc("POST /api/devices/move", a.need(auth.Admin, a.deviceMove))
	priv.HandleFunc("PUT /api/devices/{id}", a.need(auth.Admin, a.deviceUpdate))
	priv.HandleFunc("DELETE /api/devices/{id}", a.need(auth.Admin, a.deviceDelete))
	priv.HandleFunc("POST /api/devices/{id}/restore", a.need(auth.Admin, a.deviceRestore))
	priv.HandleFunc("POST /api/structure", a.need(auth.Admin, a.structureAdd))
	priv.HandleFunc("PUT /api/structure/{kind}/{id}", a.need(auth.Admin, a.structureUpdate))
	priv.HandleFunc("DELETE /api/structure/{kind}/{id}", a.need(auth.Admin, a.structureDelete))
	priv.HandleFunc("GET /api/controllers", a.need(auth.Admin, a.controllersList))
	priv.HandleFunc("POST /api/controllers/test", a.need(auth.Admin, a.controllerTest))
	priv.HandleFunc("POST /api/controllers", a.need(auth.Admin, a.controllerSave))
	priv.HandleFunc("PUT /api/controllers/{id}", a.need(auth.Admin, a.controllerSave))
	priv.HandleFunc("DELETE /api/controllers/{id}", a.need(auth.Admin, a.controllerDelete))
	priv.HandleFunc("GET /api/controllers/{id}/ssh", a.need(auth.Admin, a.sshGet))
	priv.HandleFunc("POST /api/controllers/{id}/ssh", a.need(auth.Admin, a.sshInstall))
	priv.HandleFunc("GET /api/controllers/{id}/backups", a.need(auth.Admin, a.backupSets))
	priv.HandleFunc("POST /api/controllers/{id}/replace/probe", a.need(auth.Admin, a.replaceProbe))
	priv.HandleFunc("POST /api/controllers/{id}/replace", a.need(auth.Admin, a.replaceStart))
	priv.HandleFunc("GET /api/controllers/{id}/replace", a.need(auth.Admin, a.replaceStatus))
	priv.HandleFunc("GET /api/voice", a.voiceGet)
	priv.HandleFunc("PUT /api/voice", a.need(auth.Admin, a.voiceSave))
	priv.HandleFunc("POST /api/voice/command", a.voiceCommand)
	priv.HandleFunc("POST /api/voice/tts", a.voiceTTS)
	priv.HandleFunc("GET /api/season", a.seasonGet)
	priv.HandleFunc("PUT /api/season", a.need(auth.Admin, a.seasonSave))
	priv.HandleFunc("PUT /api/season/block/{node}", a.need(auth.Admin, a.seasonBlock))
	priv.HandleFunc("GET /api/voice/jokes", a.need(auth.Admin, a.voiceJokesGet))
	priv.HandleFunc("PUT /api/voice/jokes", a.need(auth.Admin, a.voiceJokesSave))
	priv.HandleFunc("POST /api/itp/{segment}/write", a.need(auth.Operator, a.itpWrite))
	priv.HandleFunc("GET /api/itp/{segment}/source", a.need(auth.Admin, a.itpSource))
	priv.HandleFunc("PUT /api/itp/{segment}/source", a.need(auth.Admin, a.itpSourceSave))
	priv.HandleFunc("GET /api/voice/names", a.need(auth.Admin, a.voiceNamesGet))
	priv.HandleFunc("PUT /api/voice/names", a.need(auth.Admin, a.voiceNamesSave))
	priv.HandleFunc("GET /api/voice/summary", a.need(auth.Admin, a.voiceSummary))
	priv.HandleFunc("GET /api/controller-backups", a.need(auth.Admin, a.ctrlBackupList))
	priv.HandleFunc("PUT /api/controller-backups/{id}", a.need(auth.Admin, a.ctrlBackupSave))
	priv.HandleFunc("POST /api/controller-backups/{id}/run", a.need(auth.Admin, a.ctrlBackupRun))
	priv.HandleFunc("GET /api/zigbee/{driver}", a.need(auth.Admin, a.zigbeeGet))
	priv.HandleFunc("GET /api/modbus/{driver}", a.need(auth.Admin, a.modbusGet))
	priv.HandleFunc("POST /api/modbus/{driver}/test", a.need(auth.Admin, a.modbusTest))
	priv.HandleFunc("GET /api/relays/{driver}", a.need(auth.Admin, a.relaysInfo))
	priv.HandleFunc("POST /api/relays/{driver}", a.need(auth.Admin, a.relays))
	priv.HandleFunc("POST /api/zigbee/{driver}/permit", a.need(auth.Admin, a.zigbeePermit))
	priv.HandleFunc("POST /api/zigbee/{driver}/rename", a.need(auth.Admin, a.zigbeeRename))
	priv.HandleFunc("POST /api/zigbee/{driver}/free", a.need(auth.Admin, a.zigbeeFree))
	priv.HandleFunc("GET /api/sources", a.need(auth.Admin, a.sources))
	priv.HandleFunc("GET /api/sources/{driver}", a.need(auth.Admin, a.sourceEntities))
	priv.HandleFunc("PUT /api/layouts/{segment}", a.need(auth.Admin, a.setLayout))
	priv.HandleFunc("GET /api/kitchen/{path...}", a.kitchenProxy)
	priv.HandleFunc("POST /api/kitchen/{path...}", a.kitchenProxy)
	priv.HandleFunc("GET /api/automations", a.automations)
	priv.HandleFunc("GET /api/automation-types", a.automationTypes)
	priv.HandleFunc("POST /api/automations", a.need(auth.Admin, a.automationSave))
	priv.HandleFunc("PUT /api/automations/{id}", a.need(auth.Admin, a.automationSave))
	priv.HandleFunc("PATCH /api/automations/{id}/params", a.need(auth.Operator, a.automationParams))
	priv.HandleFunc("PUT /api/automations/{id}/window", a.need(auth.Operator, a.automationWindow))
	priv.HandleFunc("DELETE /api/automations/{id}", a.need(auth.Admin, a.automationDelete))
	priv.HandleFunc("POST /api/heating-zones", a.need(auth.Admin, a.heatingZone))
	priv.HandleFunc("GET /api/telegram", a.need(auth.Admin, a.tgGet))
	priv.HandleFunc("GET /api/telegram/relay-key", a.need(auth.Admin, a.relayKey))
	priv.HandleFunc("PUT /api/telegram", a.need(auth.Admin, a.tgSave))
	priv.HandleFunc("POST /api/telegram/users", a.need(auth.Admin, a.tgSaveUser))
	priv.HandleFunc("PUT /api/telegram/users/{chat}", a.need(auth.Admin, a.tgSaveUser))
	priv.HandleFunc("DELETE /api/telegram/users/{chat}", a.need(auth.Admin, a.tgDeleteUser))
	priv.HandleFunc("POST /api/telegram/users/{chat}/test", a.need(auth.Admin, a.tgTest))
	priv.HandleFunc("POST /api/telegram/driver-test", a.need(auth.Admin, a.tgDriverTest))

	root := http.NewServeMux()
	root.Handle("/api/login", pub)
	root.Handle("/api/health", pub)
	root.Handle("/api/tgrelay/", pub) // the Telegram relay agent: own key, no session
	root.Handle("/api/", a.Auth.Middleware(a.session(priv)))
	root.HandleFunc("/", a.static)
	return a.logRequests(root)
}

// ---------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (a *API) need(role string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := auth.FromContext(r.Context())
		if c == nil || !auth.Allows(c.Role, role) {
			fail(w, http.StatusForbidden, "недостаточно прав")
			return
		}
		h(w, r)
	}
}

func actor(r *http.Request) core.Actor {
	c := auth.FromContext(r.Context())
	return core.Actor{User: c.Name, Role: c.Role, Source: "ui"}
}

func decode(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws" { // needs the raw writer for Hijack
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(rw, r)
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/ws" {
			a.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "code", rw.code, "ms", time.Since(start).Milliseconds())
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }

// Hijacker passthrough for WebSocket upgrade.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func cmdError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrUnknownNode):
		fail(w, 404, err.Error())
	case errors.Is(err, core.ErrLocked), errors.Is(err, core.ErrAutoMode), errors.Is(err, core.ErrReadOnly):
		fail(w, 409, err.Error())
	case errors.Is(err, core.ErrOffline):
		fail(w, 503, err.Error())
	default:
		fail(w, 502, err.Error())
	}
}

// ---------------------------------------------------------------- auth

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username, Password, Pin string
		Widget                  bool // desktop widget: long-lived token limited to the widget API
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	ctx, ip := r.Context(), clientIP(r)
	name := strings.TrimSpace(req.Username)
	rec := store.LoginRecord{Username: name, IP: ip, UserAgent: r.UserAgent()}
	deny := func(code int, reason, msg string) {
		rec.Reason = reason
		a.Store.LogLogin(ctx, rec)
		a.Hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "auth", Username: name, Source: "ui",
			Message: "Неудачная попытка входа с " + ip + " (" + reason + ")"})
		time.Sleep(700 * time.Millisecond) // slow down brute force
		fail(w, code, msg)
	}
	const generic = "неверный логин или пароль"
	u, err := a.Store.UserByName(ctx, name)
	if err != nil {
		deny(401, "нет такого пользователя", generic)
		return
	}
	if !u.Active {
		deny(401, "учётная запись отключена", generic)
		return
	}
	if u.Locked() {
		deny(423, "учётная запись заблокирована", "Учётная запись заблокирована до "+u.LockedUntil.In(time.Local).Format("15:04")+
			" после неверных попыток входа. Досрочно разблокирует администратор.")
		return
	}
	if u.LockedUntil != nil { // the previous lock expired — count anew
		_ = a.Store.Unlock(ctx, u.ID)
	}
	cred, kind := req.Password, "пароль"
	if u.Role == auth.Tablet {
		cred, kind = req.Pin, "PIN"
		if cred == "" {
			cred = req.Password
		}
	}
	if cred == "" || !auth.Check(u.Hash, cred) {
		sec := a.security(ctx)
		until, ferr := a.Store.LoginFailed(ctx, u.ID, sec.MaxFailed, time.Duration(sec.LockMin)*time.Minute)
		if ferr != nil {
			a.Log.Error("login: failed counter", "err", ferr)
		}
		if until != nil {
			a.Hub.Journal(ctx, store.JournalEntry{Level: "error", Category: "auth", Username: u.Username, Source: "system",
				Message: fmt.Sprintf("Учётная запись %s заблокирована на %d мин: %d неверных попыток (последняя с %s)", u.Username, sec.LockMin, sec.MaxFailed, ip)})
			deny(423, "неверный "+kind+", блокировка", fmt.Sprintf("Неверный %s. Учётная запись заблокирована на %d мин.", kind, sec.LockMin))
			return
		}
		msg := generic
		if u.Role == auth.Tablet {
			msg = "неверный PIN"
		}
		deny(401, "неверный "+kind, msg)
		return
	}
	issue, what := a.Auth.Issue, "Вход в систему с "
	if req.Widget {
		issue, what = a.Auth.IssueWidget, "Подключён виджет рабочего стола с "
	}
	tok, exp, err := issue(u.ID, u.Username, u.Role)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Store.TouchLogin(ctx, u.ID)
	invalidateScope(u.ID)
	rec.OK = true
	a.Store.LogLogin(ctx, rec)
	a.Hub.Journal(ctx, store.JournalEntry{Category: "auth", Username: u.Username, Source: "ui", Message: what + ip})
	writeJSON(w, 200, map[string]any{"token": tok, "expires": exp, "user": u})
}

// session: every private request re-checks the account (cached ~5 s). Disabled or locked users
// and tokens issued before the last password change are rejected; a user who must change the
// password can do only that.
func (a *API) session(next http.Handler) http.Handler {
	allowed := map[string]bool{"/api/me": true, "/api/me/password": true, "/api/security": true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := auth.FromContext(r.Context())
		u := a.scopeOf(r).user
		if u.ID == 0 || !u.Active || u.Locked() {
			fail(w, 401, "требуется вход")
			return
		}
		if u.PwSetAt != nil && c.IssuedAt != nil && c.IssuedAt.Time.Before(u.PwSetAt.Truncate(time.Second)) {
			fail(w, 401, "сессия завершена: пароль изменён")
			return
		}
		if c.Scope == "widget" && !widgetAllowed(r) {
			fail(w, 403, "токен виджета: доступно только управление из виджета")
			return
		}
		if u.MustChange && !allowed[r.URL.Path] {
			fail(w, 403, "нужно сменить пароль")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP: the TCP peer address; a client-supplied X-Forwarded-For is only shown next to it
// (it can be forged, so it never replaces the real address in the login log).
func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		h = r.RemoteAddr
	}
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		h += " (XFF " + strings.TrimSpace(strings.Split(f, ",")[0]) + ")"
	}
	return h
}

func (a *API) me(w http.ResponseWriter, r *http.Request) {
	c := auth.FromContext(r.Context())
	u, err := a.Store.UserByName(r.Context(), c.Name)
	if err != nil {
		fail(w, 401, "пользователь не найден")
		return
	}
	writeJSON(w, 200, u)
}

func (a *API) changePassword(w http.ResponseWriter, r *http.Request) {
	var req struct{ Old, New string }
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	c := auth.FromContext(r.Context())
	u, err := a.Store.UserByName(r.Context(), c.Name)
	if err == nil && u.Role == auth.Tablet {
		fail(w, 403, "PIN планшета меняет администратор")
		return
	}
	if err != nil || !auth.Check(u.Hash, req.Old) {
		fail(w, 403, "текущий пароль неверен")
		return
	}
	if req.New == req.Old {
		fail(w, 400, "новый пароль должен отличаться от текущего")
		return
	}
	hash, err := auth.Hash(req.New)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := a.Store.SetOwnPassword(r.Context(), u.ID, hash); err != nil {
		fail(w, 500, err.Error())
		return
	}
	invalidateScope(u.ID)
	a.Hub.Journal(r.Context(), store.JournalEntry{Category: "auth", Username: u.Username, Source: "ui", Message: "Смена пароля с " + clientIP(r)})
	// other sessions of this user end (their token is older than the new password); this one gets a fresh token
	tok, exp, err := a.Auth.Issue(u.ID, u.Username, u.Role)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": tok, "expires": exp})
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	dbOK := a.Store.DB.Ping(ctx) == nil
	on, since := a.Hub.DriverStatus()
	code := 200
	if !dbOK {
		code = 503
	}
	writeJSON(w, code, map[string]any{"db": dbOK, "drivers": on, "since": since, "time": time.Now(), "web": a.webBundle()})
}

var bundleRe = regexp.MustCompile(`assets/index-[A-Za-z0-9_-]+\.js`)

// webBundle: file name of the current UI bundle (open pages reload themselves when it changes).
func (a *API) webBundle() string {
	if a.WebDir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(a.WebDir, "index.html"))
	if err != nil {
		return ""
	}
	return bundleRe.FindString(string(b))
}

// ---------------------------------------------------------------- plant / state

func (a *API) plant(w http.ResponseWriter, r *http.Request) {
	p := a.Hub.P()
	sc := a.scopeOf(r)
	writeJSON(w, 200, map[string]any{"floors": filterPlant(p, sc), "scoped": !sc.all, "street": p.StreetTemperature != nil, "layouts": a.Devices.Layouts(r.Context()),
		"controllers": a.Hub.DriverTitles(), "systems": core.Systems})
}

func (a *API) snapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, filterSnapshot(a.Hub.P(), a.Hub.Snapshot(), a.scopeOf(r)))
}

func (a *API) ws(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	sub := a.Hub.Subscribe()
	defer a.Hub.Unsubscribe(sub)

	send := func(v any) error {
		b, _ := json.Marshal(v)
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}
	sc := a.scopeOf(r)
	if send(core.Event{Type: "snapshot", Data: filterSnapshot(a.Hub.P(), a.Hub.Snapshot(), sc)}) != nil {
		return
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-sub:
			if !sc.all {
				if !eventVisible(a.Hub.P(), e, sc) {
					continue
				}
				if list, ok := e.Data.([]core.AutoInfo); ok {
					e.Data = filterAutos(list, sc)
				}
			}
			if send(e) != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (a *API) command(w http.ResponseWriter, r *http.Request) {
	var c drivers.Command
	if decode(r, &c) != nil || c.Action == "" {
		fail(w, 400, "нужно поле action")
		return
	}
	if sc, p := a.scopeOf(r), a.Hub.P(); !sc.node(p, r.PathValue("id")) {
		fail(w, 403, "устройство вне вашей зоны ответственности")
		return
	} else if !sc.ctl(p, r.PathValue("id")) {
		fail(w, 403, sysDenied(p.Nodes[r.PathValue("id")].System))
		return
	}
	if err := a.Hub.Command(r.Context(), actor(r), r.PathValue("id"), c); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) nodeMode(w http.ResponseWriter, r *http.Request) {
	var req struct{ Auto bool }
	if decode(r, &req) != nil {
		fail(w, 400, "нужно поле auto")
		return
	}
	id := r.PathValue("id")
	n := a.Hub.P().Nodes[id]
	if n == nil {
		fail(w, 404, core.ErrUnknownNode.Error())
		return
	}
	if sc := a.scopeOf(r); !sc.loc(n.Location) {
		fail(w, 403, "устройство вне вашей зоны ответственности")
		return
	} else if !sc.sysOK(n.System) {
		fail(w, 403, sysDenied(n.System))
		return
	}
	if err := a.Hub.SetModes(r.Context(), actor(r), []string{id}, req.Auto, n.Name); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) segmentMode(w http.ResponseWriter, r *http.Request) {
	var req struct{ Auto bool }
	if decode(r, &req) != nil {
		fail(w, 400, "нужно поле auto")
		return
	}
	s := a.Hub.P().Segments[r.PathValue("id")]
	if s == nil {
		fail(w, 404, "неизвестный сегмент")
		return
	}
	if sc := a.scopeOf(r); !sc.loc(s.Location) {
		fail(w, 403, "сегмент вне вашей зоны ответственности")
		return
	} else if !sc.sysOK(s.System) {
		fail(w, 403, sysDenied(s.System))
		return
	}
	ids := nodeIDs([]*config.Segment{s})
	if err := a.Hub.SetModes(r.Context(), actor(r), ids, req.Auto, "сегмент «"+s.Name+"»"); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) locationMode(w http.ResponseWriter, r *http.Request) {
	var req struct{ Auto bool }
	if decode(r, &req) != nil {
		fail(w, 400, "нужно поле auto")
		return
	}
	l := a.Hub.P().Locations[r.PathValue("id")]
	if l == nil {
		fail(w, 404, "неизвестная локация")
		return
	}
	sc := a.scopeOf(r)
	if !sc.loc(l.ID) {
		fail(w, 403, "локация вне вашей зоны ответственности")
		return
	}
	var segs []*config.Segment // only the systems this user may control
	for _, s := range l.Segments {
		if sc.sysOK(s.System) {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		fail(w, 403, "нет прав на управление системами этой локации")
		return
	}
	if err := a.Hub.SetModes(r.Context(), actor(r), nodeIDs(segs), req.Auto, "локация «"+l.Name+"»"); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func sysDenied(system string) string {
	name := core.Systems[system]
	if name == "" {
		name = system
	}
	return "нет прав на управление системой «" + name + "»"
}

func nodeIDs(segs []*config.Segment) []string {
	var ids []string
	for _, s := range segs {
		for _, n := range s.Nodes {
			if !n.ReadOnly() {
				ids = append(ids, n.FullID)
			}
		}
	}
	return ids
}

func (a *API) segmentControl(w http.ResponseWriter, r *http.Request) {
	var req struct{ Enabled bool }
	if decode(r, &req) != nil {
		fail(w, 400, "нужно поле enabled")
		return
	}
	if err := a.Hub.SetControl(r.Context(), actor(r), r.PathValue("id"), req.Enabled); err != nil {
		cmdError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) history(w http.ResponseWriter, r *http.Request) {
	to := time.Now()
	from := to.Add(-24 * time.Hour)
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("from")); err == nil {
		from = v
	}
	if v, err := time.Parse(time.RFC3339, r.URL.Query().Get("to")); err == nil {
		to = v
	}
	pts, err := a.Store.History(r.Context(), r.PathValue("id"), from, to, 0)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, pts)
}

// ---------------------------------------------------------------- schedules

func (a *API) listSchedules(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.Schedules(r.Context(), r.URL.Query().Get("node"))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, list)
}

var dayNames = []string{"Пн", "Вт", "Ср", "Чт", "Пт", "Сб", "Вс"}

func daysRU(mask int) string {
	switch mask {
	case 127:
		return "ежедневно"
	case 31:
		return "будни"
	case 96:
		return "выходные"
	}
	var p []string
	for i, d := range dayNames {
		if mask&(1<<i) != 0 {
			p = append(p, d)
		}
	}
	return strings.Join(p, ",")
}

func (a *API) saveSchedule(w http.ResponseWriter, r *http.Request) {
	var x store.Schedule
	if decode(r, &x) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if id := r.PathValue("id"); id != "" {
		x.ID, _ = strconv.ParseInt(id, 10, 64)
	}
	n := a.Hub.P().Nodes[x.NodeID]
	if n == nil || n.ReadOnly() {
		fail(w, 400, "неизвестный или неуправляемый узел")
		return
	}
	if sc := a.scopeOf(r); !sc.loc(n.Location) {
		fail(w, 403, "устройство вне вашей зоны ответственности")
		return
	} else if !sc.sysOK(n.System) {
		fail(w, 403, sysDenied(n.System))
		return
	}
	if x.Days <= 0 || x.Days > 127 || !core.ValidHM(x.OnTime) || !core.ValidHM(x.OffTime) || x.OnTime == x.OffTime {
		fail(w, 400, "проверьте дни и время (ЧЧ:ММ, начало ≠ конец)")
		return
	}
	x.CreatedBy = actor(r).User
	saved, err := a.Store.SaveSchedule(r.Context(), x)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	_ = a.Scheduler.Reload(r.Context())
	a.Hub.Journal(r.Context(), store.JournalEntry{Category: "schedule", Username: x.CreatedBy, Source: "ui", NodeID: n.FullID, Location: n.Location,
		Message: "Расписание " + n.Name + ": " + daysRU(x.Days) + " " + x.OnTime + "–" + x.OffTime + map[bool]string{true: "", false: " (выкл.)"}[x.Enabled]})
	a.Hub.Publish(core.Event{Type: "schedule", Data: saved})
	writeJSON(w, 200, saved)
}

func (a *API) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if all, err := a.Store.Schedules(r.Context(), ""); err == nil {
		sc, p := a.scopeOf(r), a.Hub.P()
		for _, x := range all {
			if x.ID == id && p.Nodes[x.NodeID] != nil && !sc.ctl(p, x.NodeID) {
				fail(w, 403, "расписание вне вашей зоны ответственности")
				return
			}
		}
	}
	x, err := a.Store.DeleteSchedule(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "не найдено")
		return
	} else if err != nil {
		fail(w, 500, err.Error())
		return
	}
	_ = a.Scheduler.Reload(r.Context())
	n := a.Hub.P().Nodes[x.NodeID]
	name, loc := x.NodeID, ""
	if n != nil {
		name, loc = n.Name, n.Location
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Category: "schedule", Username: actor(r).User, Source: "ui", NodeID: x.NodeID, Location: loc,
		Message: "Удалено расписание " + name + ": " + daysRU(x.Days) + " " + x.OnTime + "–" + x.OffTime})
	a.Hub.Publish(core.Event{Type: "schedule", Data: map[string]any{"deleted": id, "node_id": x.NodeID}})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- alarms / journal / runtime

func (a *API) listAlarms(w http.ResponseWriter, r *http.Request) {
	var list []store.Alarm
	var err error
	if r.URL.Query().Get("history") != "" {
		list, err = a.Store.AlarmHistory(r.Context(), 500)
	} else {
		list, err = a.Store.OpenAlarms(r.Context())
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if sc := a.scopeOf(r); !sc.all {
		f := []store.Alarm{}
		for _, x := range list {
			if sc.locs[x.Location] {
				f = append(f, x)
			}
		}
		list = f
	}
	writeJSON(w, 200, list)
}

func (a *API) ackAlarm(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if sc := a.scopeOf(r); !sc.all {
		open, _ := a.Store.OpenAlarms(r.Context())
		for _, x := range open {
			if x.ID == id && !sc.locs[x.Location] {
				fail(w, 403, "авария вне вашей зоны ответственности")
				return
			}
		}
	}
	al, err := a.Alarms.Ack(r.Context(), actor(r), id)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "уже квитировано или не найдено")
		return
	} else if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, al)
}

func (a *API) ackAll(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.OpenAlarms(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	n := 0
	sc := a.scopeOf(r)
	for _, x := range list {
		if x.AckedAt == nil && sc.loc(x.Location) {
			if _, err := a.Alarms.Ack(r.Context(), actor(r), x.ID); err == nil {
				n++
			}
		}
	}
	writeJSON(w, 200, map[string]int{"acked": n})
}

func (a *API) journal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.JournalFilter{Category: q.Get("category"), NodeID: q.Get("node"), Location: q.Get("location"), Level: q.Get("level"), Search: q.Get("q")}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	if sc := a.scopeOf(r); !sc.all && !sc.locs[f.Location] {
		if len(sc.user.Locations) == 0 {
			writeJSON(w, 200, []store.JournalEntry{})
			return
		}
		f.Location = sc.user.Locations[0] // scoped users see their own locations only
	}
	f.BeforeID, _ = strconv.ParseInt(q.Get("before"), 10, 64)
	list, err := a.Store.ListJournal(r.Context(), f)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) runtime(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	to := time.Now().In(a.TZ)
	from := to.AddDate(0, 0, -30)
	if v, err := time.ParseInLocation("2006-01-02", q.Get("from"), a.TZ); err == nil {
		from = v
	}
	if v, err := time.ParseInLocation("2006-01-02", q.Get("to"), a.TZ); err == nil {
		to = v
	}
	loc := q.Get("location")
	if sc := a.scopeOf(r); !sc.all && !sc.locs[loc] {
		loc = "-"
		if len(sc.user.Locations) > 0 {
			loc = sc.user.Locations[0]
		}
	}
	rows, err := a.Store.Runtime(r.Context(), from, to, q.Get("group"), loc, q.Get("system"))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	since := ""
	if d, err := a.Store.RuntimeSince(r.Context()); err == nil && d != nil {
		since = d.Format("2006-01-02")
	}
	writeJSON(w, 200, map[string]any{"from": from.Format("2006-01-02"), "to": to.Format("2006-01-02"), "since": since, "rows": rows})
}

// ---------------------------------------------------------------- users

func (a *API) listUsers(w http.ResponseWriter, r *http.Request) {
	list, err := a.Store.Users(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, list)
}

func (a *API) saveUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username, FullName, Role, Password, Pin string
		Active                                  *bool
		MustChange                              *bool `json:"must_change_pw"`
		Voice                                   bool  `json:"voice"`
		Locations, Systems                      []string
	}
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if !auth.ValidRole(req.Role) {
		fail(w, 400, "неизвестная роль")
		return
	}
	u := store.User{Username: strings.TrimSpace(req.Username), FullName: req.FullName, Role: req.Role, Active: req.Active == nil || *req.Active,
		Locations: req.Locations, Systems: []string{}, Voice: req.Voice}
	for _, l := range u.Locations {
		if a.Hub.P().Locations[l] == nil {
			fail(w, 400, "неизвестная локация "+l)
			return
		}
	}
	if u.Role != auth.Admin {
		for _, x := range req.Systems {
			if core.Systems[x] == "" {
				fail(w, 400, "неизвестная система "+x)
				return
			}
			u.Systems = append(u.Systems, x)
		}
	}
	if auth.Scoped(u.Role) && len(u.Locations) == 0 {
		fail(w, 400, "для этой роли выберите хотя бы одну локацию")
		return
	}
	if u.Role == auth.Tablet && len(u.Locations) != 1 {
		fail(w, 400, "планшет привязывается ровно к одной локации")
		return
	}
	me := actor(r)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var err error
	secret := req.Password
	if u.Role == auth.Tablet {
		secret = req.Pin
		if secret != "" {
			if u.Hash, err = auth.HashPIN(secret); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	} else if secret != "" {
		if u.Hash, err = auth.Hash(secret); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	u.CreatedBy = me.User
	if u.Hash != "" {
		u.PwSetBy = me.User
		// a password set by an admin for someone else must be changed at the first login
		self := id != 0 && id == auth.FromContext(r.Context()).UID
		u.MustChange = u.Role != auth.Tablet && !self && (req.MustChange == nil || *req.MustChange)
	}
	var saved store.User
	if id != 0 {
		u.ID = id
		saved, err = a.Store.UpdateUser(r.Context(), u)
	} else {
		if u.Username == "" || u.Hash == "" {
			msg := "нужны логин и пароль"
			if u.Role == auth.Tablet {
				msg = "нужны логин и PIN"
			}
			fail(w, 400, msg)
			return
		}
		saved, err = a.Store.CreateUser(r.Context(), u)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	invalidateScope(saved.ID)
	msg := "Пользователь " + saved.Username + ": роль " + saved.Role
	if len(saved.Locations) > 0 {
		msg += ", локации: " + strings.Join(saved.Locations, ",")
	}
	if len(saved.Systems) > 0 {
		msg += ", системы: " + strings.Join(saved.Systems, ",")
	}
	if !saved.Active {
		msg += ", отключён"
	}
	if saved.Voice {
		msg += ", голосовое управление"
	}
	if secret != "" {
		if u.Role == auth.Tablet {
			msg += ", PIN задал " + me.User
		} else {
			msg += ", пароль задал " + me.User
		}
		if saved.MustChange {
			msg += " (смена при первом входе)"
		}
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: me.User, Source: "ui", Message: msg})
	writeJSON(w, 200, saved)
}

func (a *API) unlockUser(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	u, err := a.Store.UserByID(r.Context(), id)
	if err != nil {
		fail(w, 404, "пользователь не найден")
		return
	}
	if err := a.Store.Unlock(r.Context(), id); err != nil {
		fail(w, 500, err.Error())
		return
	}
	invalidateScope(id)
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "auth", Username: actor(r).User, Source: "ui",
		Message: "Разблокирована учётная запись " + u.Username})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) logins(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 300
	}
	list, err := a.Store.Logins(r.Context(), q.Get("user"), q.Get("ip"), q.Get("failed") == "1", limit)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, list)
}

// ---------------------------------------------------------------- login security settings

type Security struct {
	IdleMin   int `json:"idle_min"`   // auto logout after inactivity (0 = off); never for tablets
	MaxFailed int `json:"max_failed"` // wrong passwords before the lockout
	LockMin   int `json:"lock_min"`   // lockout duration
}

func (a *API) security(ctx context.Context) Security {
	s := Security{IdleMin: 30, MaxFailed: 5, LockMin: 15}
	_, _ = a.Store.GetSetting(ctx, "security", &s)
	return s
}

func (a *API) securityGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.security(r.Context()))
}

func (a *API) securitySave(w http.ResponseWriter, r *http.Request) {
	var s Security
	if decode(r, &s) != nil || s.IdleMin < 0 || s.IdleMin > 720 || s.MaxFailed < 3 || s.MaxFailed > 20 || s.LockMin < 1 || s.LockMin > 1440 {
		fail(w, 400, "выход: 0–720 мин, попыток: 3–20, блокировка: 1–1440 мин")
		return
	}
	if err := a.Store.SetSetting(r.Context(), "security", s, actor(r).User); err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("Безопасность входа: выход после %d мин бездействия, блокировка после %d попыток на %d мин", s.IdleMin, s.MaxFailed, s.LockMin)})
	writeJSON(w, 200, s)
}

func (a *API) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if c := auth.FromContext(r.Context()); c.UID == id {
		fail(w, 400, "нельзя удалить себя")
		return
	}
	if err := a.Store.DeleteUser(r.Context(), id); err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: "Удалён пользователь #" + strconv.FormatInt(id, 10)})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- static SPA

func (a *API) static(w http.ResponseWriter, r *http.Request) {
	if a.WebDir == "" {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(a.WebDir, filepath.Clean("/"+r.URL.Path))
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
		if strings.Contains(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFile(w, r, p)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(a.WebDir, "index.html"))
}
