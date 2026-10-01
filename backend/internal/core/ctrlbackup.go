package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"scada/internal/drivers"
	"scada/internal/store"
)

// Scheduled backup of full controller configurations (Home Assistant: automations, scripts, scenes,
// dashboards, helpers, registries; JetHub: Zigbee2MQTT archive + bridge configs).
// Per controller (admin, «Контроллеры»): on/off and period in days. Files: <dir>/<controller>/<date_time>/.

type CtrlBackupCfg struct {
	Enabled bool `json:"enabled"`
	Days    int  `json:"days"` // period, 1…90
	Full    bool `json:"full"` // Home Assistant: also the native full archive (needed to replace a failed HA)
}

type CtrlBackupStatus struct {
	At    *time.Time `json:"at,omitempty"`
	OK    bool       `json:"ok"`
	Error string     `json:"error,omitempty"`
	Dir   string     `json:"dir,omitempty"`
	Files int        `json:"files"`
	Bytes int64      `json:"bytes"`
	Note  string     `json:"note,omitempty"` // warnings of a partial export
}

type CtrlBackupInfo struct {
	ID        string           `json:"id"`
	Supported bool             `json:"supported"`
	Native    bool             `json:"native"` // can make a native full archive (Home Assistant)
	Config    CtrlBackupCfg    `json:"config"`
	Status    CtrlBackupStatus `json:"status"`
	Next      *time.Time       `json:"next,omitempty"`
	Running   bool             `json:"running"`
}

type CtrlBackups struct {
	hub   *Hub
	ctrls *Controllers // SSH part of JetHub backups
	dir   string
	keep  int
	log   *slog.Logger

	mu      sync.Mutex
	running map[string]bool
}

func NewCtrlBackups(h *Hub, ctrls *Controllers, dir string, log *slog.Logger) *CtrlBackups {
	return &CtrlBackups{hub: h, ctrls: ctrls, dir: dir, keep: 10, log: log.With("module", "ctrl-backup"), running: map[string]bool{}}
}

const ctrlBackupKey = "ctrlbackup:"

func (b *CtrlBackups) cfg(ctx context.Context, id string) (CtrlBackupCfg, CtrlBackupStatus) {
	var v struct {
		CtrlBackupCfg
		Status CtrlBackupStatus `json:"status"`
	}
	v.Days, v.Full = 7, true
	_, _ = b.hub.Store.GetSetting(ctx, ctrlBackupKey+id, &v)
	if v.Days <= 0 {
		v.Days = 7
	}
	return v.CtrlBackupCfg, v.Status
}

func (b *CtrlBackups) save(ctx context.Context, id string, c CtrlBackupCfg, st CtrlBackupStatus, user string) error {
	return b.hub.Store.SetSetting(ctx, ctrlBackupKey+id, struct {
		CtrlBackupCfg
		Status CtrlBackupStatus `json:"status"`
	}{c, st}, user)
}

func (b *CtrlBackups) List(ctx context.Context) ([]CtrlBackupInfo, error) {
	ctrls, err := b.hub.Store.Controllers(ctx)
	if err != nil {
		return nil, err
	}
	var out []CtrlBackupInfo
	for _, c := range ctrls {
		cfg, st := b.cfg(ctx, c.ID)
		_, ok := b.hub.Driver(c.ID).(drivers.ConfigExporter)
		_, native := b.hub.Driver(c.ID).(drivers.NativeBackuper)
		i := CtrlBackupInfo{ID: c.ID, Supported: ok, Native: native, Config: cfg, Status: st}
		if cfg.Enabled && c.Enabled {
			n := time.Now()
			if st.At != nil {
				n = st.At.Add(time.Duration(cfg.Days) * 24 * time.Hour)
			}
			i.Next = &n
		}
		b.mu.Lock()
		i.Running = b.running[c.ID]
		b.mu.Unlock()
		out = append(out, i)
	}
	return out, nil
}

func (b *CtrlBackups) Configure(ctx context.Context, a Actor, id string, c CtrlBackupCfg) error {
	if c.Days < 1 || c.Days > 90 {
		return fmt.Errorf("%w: период 1…90 дней", ErrBadRequest)
	}
	if _, ok := b.hub.Driver(id).(drivers.ConfigExporter); !ok && c.Enabled {
		return fmt.Errorf("%w: этот контроллер не поддерживает выгрузку конфигурации", ErrBadRequest)
	}
	_, st := b.cfg(ctx, id)
	if err := b.save(ctx, id, c, st, a.User); err != nil {
		return err
	}
	msg := "выключен"
	if c.Enabled {
		msg = fmt.Sprintf("каждые %d дн.", c.Days)
	}
	b.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: "Бэкап конфигурации «" + b.hub.DriverTitle(id) + "»: " + msg})
	return nil
}

// Run exports one controller now (also used by the scheduler).
func (b *CtrlBackups) Run(ctx context.Context, a Actor, id string) (CtrlBackupStatus, error) {
	ex, ok := b.hub.Driver(id).(drivers.ConfigExporter)
	if !ok {
		return CtrlBackupStatus{}, fmt.Errorf("%w: этот контроллер не поддерживает выгрузку конфигурации", ErrBadRequest)
	}
	b.mu.Lock()
	if b.running[id] {
		b.mu.Unlock()
		return CtrlBackupStatus{}, errors.New("бэкап уже выполняется")
	}
	b.running[id] = true
	b.mu.Unlock()
	defer func() { b.mu.Lock(); delete(b.running, id); b.mu.Unlock() }()

	now := time.Now()
	st := CtrlBackupStatus{At: &now}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	files, err := ex.ExportConfig(cctx)
	cancel()
	if err == nil && b.ctrls != nil { // JetHub: application files over SSH (needed to rebuild a failed controller)
		extra, ferr := b.ctrls.JetHubFiles(ctx, id)
		switch {
		case errors.Is(ferr, errNotJetHub):
		case ferr != nil:
			w := "файлы контроллера не сохранены: " + ferr.Error()
			if errors.Is(ferr, ErrNoSSHKey) {
				w = "файлы приложений и конфигурация не сохранены: нет SSH-доступа SCADA (Контроллеры → SSH)"
			}
			files["_warnings.txt"] = append(files["_warnings.txt"], []byte(w+"\n")...)
		default:
			for k, v := range extra {
				files[k] = v
			}
		}
	}
	if err == nil {
		st.Dir = filepath.Join(b.dir, safeDir(id), now.Format("2006-01-02_1504"))
		err = writeFiles(st.Dir, files, &st)
		if cfg, _ := b.cfg(ctx, id); err == nil && cfg.Full {
			if nb, ok := b.hub.Driver(id).(drivers.NativeBackuper); ok {
				if nerr := b.nativeArchive(ctx, nb, st.Dir, &st); nerr != nil {
					files["_warnings.txt"] = append(files["_warnings.txt"], []byte("полный архив HA не сохранён: "+nerr.Error()+"\n")...)
					_ = os.WriteFile(filepath.Join(st.Dir, "_warnings.txt"), files["_warnings.txt"], 0o600)
				}
			}
		}
		if w, ok := files["_warnings.txt"]; ok {
			st.Note = strings.TrimSpace(string(w))
			if len(st.Note) > 500 {
				st.Note = st.Note[:500] + "…"
			}
		}
	}
	title := b.hub.DriverTitle(id)
	if err != nil {
		st.Error = err.Error()
		b.log.Error("controller backup failed", "controller", id, "err", err)
		b.hub.Journal(ctx, store.JournalEntry{Level: "error", Category: "system", Username: a.User, Source: a.Source,
			Message: "Бэкап конфигурации «" + title + "» НЕ выполнен: " + err.Error()})
	} else {
		st.OK = true
		b.log.Info("controller backup done", "controller", id, "dir", st.Dir, "files", st.Files)
		b.hub.Journal(ctx, store.JournalEntry{Category: "system", Username: a.User, Source: a.Source,
			Message: fmt.Sprintf("Бэкап конфигурации «%s»: %d файлов, %.1f КБ → %s", title, st.Files, float64(st.Bytes)/1024, st.Dir)})
		b.prune(id)
	}
	cfg, _ := b.cfg(ctx, id)
	_ = b.save(ctx, id, cfg, st, a.User)
	return st, err
}

func writeFiles(dir string, files map[string][]byte, st *CtrlBackupStatus) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, safeDir(n)), files[n], 0o600); err != nil {
			return err
		}
		st.Files++
		st.Bytes += int64(len(files[n]))
	}
	return nil
}

func safeDir(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, s)
}

// nativeArchive: the HA full archive into dir/ha_full_backup.tar (streamed to disk).
func (b *CtrlBackups) nativeArchive(ctx context.Context, nb drivers.NativeBackuper, dir string, st *CtrlBackupStatus) error {
	path := filepath.Join(dir, "ha_full_backup.tar")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	_, err = nb.NativeBackup(cctx, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return err
	}
	if fi, err := os.Stat(path); err == nil {
		st.Files++
		st.Bytes += fi.Size()
	}
	return nil
}

// prune keeps the newest `keep` copies of a controller.
func (b *CtrlBackups) prune(id string) {
	root := filepath.Join(b.dir, safeDir(id))
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var dirs []string
	for _, e := range ents {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	for len(dirs) > b.keep {
		_ = os.RemoveAll(filepath.Join(root, dirs[0]))
		dirs = dirs[1:]
	}
	// full HA archives are big: keep them only in the 2 newest copies
	n := 0
	for i := len(dirs) - 1; i >= 0; i-- {
		p := filepath.Join(root, dirs[i], "ha_full_backup.tar")
		if _, err := os.Stat(p); err == nil {
			if n++; n > 2 {
				_ = os.Remove(p)
			}
		}
	}
}

// RunScheduler: every 30 min runs the controllers whose period has passed.
func (b *CtrlBackups) RunScheduler(ctx context.Context) {
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	select { // let drivers connect first
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	for {
		list, err := b.List(ctx)
		if err == nil {
			for _, i := range list {
				if i.Supported && i.Next != nil && !time.Now().Before(*i.Next) {
					_, _ = b.Run(ctx, Actor{User: "система", Source: "system"}, i.ID)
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
