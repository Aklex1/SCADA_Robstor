package core

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"scada/internal/store"
)

// ---------------------------------------------------------------- daily backups

// BackupConfig: pg_dump of the whole database + a copy of the secret key (without it the
// controller tokens in the dump cannot be decrypted) into Dir/<date>/, keeping Keep days.
type BackupConfig struct {
	Dir     string // e.g. C:\SCADA\backups
	PgDump  string // path to pg_dump(.exe)
	DSN     string // DATABASE_URL
	KeyFile string // secret.key ("" = key from env, nothing to copy)
	Keep    int    // days to keep
	Hour    int    // local hour after which the daily backup runs
}

func RunBackups(ctx context.Context, h *Hub, cfg BackupConfig, tz *time.Location, log *slog.Logger) {
	log = log.With("module", "backup")
	if cfg.Keep <= 0 {
		cfg.Keep = 14
	}
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		now := time.Now().In(tz)
		day := now.Format("2006-01-02")
		dir := filepath.Join(cfg.Dir, day)
		if now.Hour() >= cfg.Hour && !exists(filepath.Join(dir, "scada.dump")) {
			if err := backup(ctx, cfg, dir); err != nil {
				log.Error("backup failed", "err", err)
				h.Journal(ctx, store.JournalEntry{Level: "error", Category: "system", Source: "system", Message: "Резервная копия НЕ создана: " + err.Error()})
			} else {
				log.Info("backup done", "dir", dir)
				h.Journal(ctx, store.JournalEntry{Category: "system", Source: "system", Message: "Резервная копия создана: " + dir})
				prune(cfg.Dir, cfg.Keep, log)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func backup(ctx context.Context, cfg BackupConfig, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "scada.dump.part")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, cfg.PgDump, "--format=custom", "--no-owner", "--file="+tmp, "--dbname="+cfg.DSN)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("pg_dump: %v %s", err, strings.TrimSpace(string(out)))
	}
	if cfg.KeyFile != "" && exists(cfg.KeyFile) {
		if err := copyFile(cfg.KeyFile, filepath.Join(dir, "secret.key")); err != nil {
			return fmt.Errorf("secret.key: %w", err)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte(restoreHelp), 0o600)
	return os.Rename(tmp, filepath.Join(dir, "scada.dump")) // the dump appears only when complete
}

const restoreHelp = `Резервная копия ROBSTOR SCADA
scada.dump  — база PostgreSQL (pg_dump, формат custom)
secret.key  — ключ шифрования паролей и токенов контроллеров (без него они не расшифруются)

Восстановление (SCADA остановлена):
  pg_restore --clean --if-exists --no-owner --dbname=postgres://scada:scada@localhost:5432/scada scada.dump
  скопировать secret.key в папку SCADA (C:\SCADA\secret.key или ./data/secret.key в Docker)
`

func prune(root string, keep int, log *slog.Logger) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var days []string
	for _, e := range ents {
		if _, err := time.Parse("2006-01-02", e.Name()); e.IsDir() && err == nil {
			days = append(days, e.Name())
		}
	}
	sort.Strings(days)
	for len(days) > keep {
		if err := os.RemoveAll(filepath.Join(root, days[0])); err == nil {
			log.Info("old backup removed", "day", days[0])
		}
		days = days[1:]
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ---------------------------------------------------------------- heartbeat ("я жив")

// Heartbeater: a driver that can publish SCADA's heartbeat to its controller
// (Home Assistant: sensor.scada_heartbeat), so the controller can alert when SCADA goes silent.
type Heartbeater interface {
	Heartbeat(ctx context.Context, at time.Time) error
}

func RunHeartbeat(ctx context.Context, h *Hub, every time.Duration, log *slog.Logger) {
	log = log.With("module", "heartbeat")
	failing := map[string]bool{}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		on, _ := h.DriverStatus()
		for name := range on {
			hb, ok := h.Driver(name).(Heartbeater)
			if !ok {
				continue
			}
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := hb.Heartbeat(cctx, time.Now())
			cancel()
			if (err != nil) != failing[name] {
				failing[name] = err != nil
				if err != nil {
					log.Warn("heartbeat failed", "driver", name, "err", err)
				} else {
					log.Info("heartbeat ok", "driver", name)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
