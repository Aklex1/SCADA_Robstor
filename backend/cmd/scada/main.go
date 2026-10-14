// SCADA backend: polls field controllers, exposes REST/WebSocket API, serves the React UI.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"scada/internal/api"
	"scada/internal/auth"
	"scada/internal/config"
	"scada/internal/core"
	"scada/internal/notify"
	"scada/internal/secret"
	"scada/internal/store"
	"scada/internal/telegram"
)

func main() {
	envFiles := flag.String("env", "secrets.env,.env", "comma-separated env files")
	flag.Parse()
	env := config.LoadEnv(strings.Split(*envFiles, ",")...)

	level := slog.LevelInfo
	if env.Get("LOG_LEVEL", "info") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	tz, err := time.LoadLocation(env.Get("TZ", "Asia/Krasnoyarsk"))
	if err != nil {
		log.Error("timezone", "err", err)
		os.Exit(1)
	}
	time.Local = tz

	plant, err := config.LoadPlant(env.Get("PLANT_CONFIG", "config/plant.yaml"))
	if err != nil {
		log.Error("plant config", "err", err)
		os.Exit(1)
	}
	log.Info("plant loaded", "floors", len(plant.Floors), "locations", len(plant.Locations), "nodes", len(plant.Nodes))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, env.Get("DATABASE_URL", "postgres://scada:scada@localhost:5432/scada?sslmode=disable"), log)
	if err != nil {
		log.Error("store", "err", err)
		os.Exit(1)
	}

	// JWT secret: env, or generated once and kept in the database
	jwtSecret := env.Get("JWT_SECRET", "")
	if jwtSecret == "" {
		if ok, _ := st.GetSetting(ctx, "jwt_secret", &jwtSecret); !ok || jwtSecret == "" {
			jwtSecret = auth.RandomSecret(32)
			_ = st.SetSetting(ctx, "jwt_secret", jwtSecret, "system")
		}
	}
	au := auth.New(jwtSecret, 12*time.Hour)
	bootstrapAdmin(ctx, st, env, log)

	hub := core.NewHub(plant, st, log)
	devs := core.NewDevices(hub, env.Get("PLANT_CONFIG", "config/plant.yaml"))
	if p, err := devs.Load(ctx); err != nil {
		log.Error("devices overlay", "err", err)
	} else {
		hub.SetPlant(p)
		log.Info("devices overlay applied", "nodes", len(p.Nodes))
	}
	if err := hub.LoadPersisted(ctx); err != nil {
		log.Error("load modes", "err", err)
	}
	// controllers (drivers) live in the DB; secrets encrypted with SCADA_SECRET_KEY or the key file
	box, created, err := secret.Open(env.Get("SCADA_SECRET_KEY", ""), env.Get("SECRET_KEY_FILE", "secret.key"))
	if err != nil {
		log.Error("secret key", "err", err)
		os.Exit(1)
	}
	if created {
		log.Warn("=== new encryption key created: back it up together with the database ===", "file", env.Get("SECRET_KEY_FILE", "secret.key"))
	}
	ctrls := core.NewControllers(hub, box, devs, log)
	if err := ctrls.Load(ctx, env); err != nil {
		log.Error("controllers", "err", err)
	}

	var notifiers []core.Notifier
	if tok, chat := env.Get("TELEGRAM_BOT_TOKEN", ""), env.Get("TELEGRAM_CHAT_ID", ""); tok != "" && chat != "" {
		notifiers = append(notifiers, &notify.Telegram{Token: tok, ChatID: chat, MinSeverity: env.Get("TELEGRAM_MIN_SEVERITY", "major"), Log: log})
		log.Info("telegram notifications enabled")
	}
	bot := telegram.New(hub, st, log)
	hub.Telegram = bot.Notice
	hub.OnDriver = bot.DriverChanged
	notifiers = append(notifiers, bot)
	alarms := core.NewAlarms(hub, log, notifiers...)
	sched := core.NewScheduler(hub, log, tz)
	auto := core.NewEngine(hub, log, tz)
	season := core.NewSeason(hub, log)
	auto.Wire()
	ctrls.SetEngine(auto)
	if lat, lon := env.Get("SITE_LAT", ""), env.Get("SITE_LON", ""); lat != "" && lon != "" { // sunrise/sunset for lighting
		fmt.Sscan(lat, &auto.Lat)
		fmt.Sscan(lon, &auto.Lon)
	}

	hub.Start(ctx)
	go alarms.Run(ctx)
	go sched.Run(ctx)
	go auto.Run(ctx)
	go season.Run(ctx)
	go bot.Run(ctx)
	go core.RunHeartbeat(ctx, hub, time.Minute, log)
	ctrlBackupDir := env.Get("CONTROLLER_BACKUP_DIR", "")
	if ctrlBackupDir == "" {
		base := env.Get("BACKUP_DIR", "backups")
		if base == "off" {
			base = "backups"
		}
		ctrlBackupDir = filepath.Join(base, "controllers")
	}
	ctrlBackups := core.NewCtrlBackups(hub, ctrls, ctrlBackupDir, log)
	go ctrlBackups.RunScheduler(ctx)
	if dir := env.Get("BACKUP_DIR", "backups"); dir != "off" {
		keep, hour := 14, 3
		fmt.Sscan(env.Get("BACKUP_KEEP_DAYS", "14"), &keep)
		fmt.Sscan(env.Get("BACKUP_HOUR", "3"), &hour)
		key := ""
		if env.Get("SCADA_SECRET_KEY", "") == "" {
			key = env.Get("SECRET_KEY_FILE", "secret.key")
		}
		go core.RunBackups(ctx, hub, core.BackupConfig{Dir: dir, PgDump: env.Get("PG_DUMP", "pg_dump"), DSN: env.Get("DATABASE_URL", "postgres://scada:scada@localhost:5432/scada?sslmode=disable"),
			KeyFile: key, Keep: keep, Hour: hour}, tz, log)
	}
	hub.Journal(ctx, store.JournalEntry{Category: "system", Source: "system", Message: "SCADA запущена"})

	apiSrv := &api.API{Hub: hub, Season: season, Alarms: alarms, Scheduler: sched, Auto: auto, Bot: bot, Devices: devs, Ctrls: ctrls, CtrlBackups: ctrlBackups, Auth: au, Store: st, Log: log,
		WebDir: env.Get("WEB_DIR", "web"), TZ: tz}
	go apiSrv.RunWidgetLeases(ctx) // widgets that fell silent: their «выкл. при сне» cards are switched off
	go apiSrv.WarmVoice(ctx)       // the Vosk voice loads ~2 min: start right away, not on the first phrase
	srv := &http.Server{
		Addr:              env.Get("LISTEN", ":8090"),
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// HTTPS for the LAN (secure context: microphone for the voice assistant). HTTPS_LISTEN=off disables.
	if addr := env.Get("HTTPS_LISTEN", ":8443"); addr != "off" {
		if cert, err := tlsCert(env.Get("TLS_DIR", "tls"), log); err != nil {
			log.Error("https certificate", "err", err)
		} else {
			tsrv := &http.Server{Addr: addr, Handler: srv.Handler, ReadHeaderTimeout: 10 * time.Second,
				TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
			go func() {
				log.Info("listening https", "addr", addr)
				if err := tsrv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
					log.Error("https", "err", err)
				}
			}()
			defer tsrv.Close()
		}
	}
	go func() {
		log.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http", "err", err)
			stop()
		}
	}()
	<-ctx.Done()
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	hub.Journal(sctx, store.JournalEntry{Category: "system", Source: "system", Message: "SCADA остановлена"})
}

// bootstrapAdmin creates the first admin when the users table is empty.
func bootstrapAdmin(ctx context.Context, st *store.Store, env config.Env, log *slog.Logger) {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return
	}
	user := env.Get("ADMIN_USER", "admin")
	pw := env.Get("ADMIN_PASSWORD", "")
	generated := pw == ""
	if generated {
		pw = auth.RandomSecret(6)
	}
	h, err := auth.Hash(pw)
	if err != nil {
		log.Error("admin password", "err", err)
		return
	}
	if _, err := st.CreateUser(ctx, store.User{Username: user, FullName: "Администратор", Role: auth.Admin, Active: true, Hash: h,
		CreatedBy: "system", PwSetBy: "system"}); err != nil {
		log.Error("create admin", "err", err)
		return
	}
	if generated {
		log.Warn("=== FIRST START: admin created ===", "user", user, "password", pw)
	} else {
		log.Info("admin created from ADMIN_USER/ADMIN_PASSWORD", "user", user)
	}
}
