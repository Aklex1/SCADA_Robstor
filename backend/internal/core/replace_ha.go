package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"scada/internal/store"
)

// Replacement of a failed Home Assistant: a new controller with a fresh Home Assistant OS (onboarding
// not done yet) gets the native full archive from the SCADA backup via the onboarding restore API
// (/api/onboarding/backup/upload + /restore, HA 2025.1+). After the restore it has the old users and
// tokens, so SCADA just switches to the new address.

const haArchive = "ha_full_backup.tar"

var haHTTP = &http.Client{Transport: &http.Transport{Proxy: nil}}

type HAProbe struct {
	Onboarded  bool   `json:"onboarded"`   // already set up — restore from the onboarding screen is not possible
	RestoreAPI bool   `json:"restore_api"` // /api/onboarding/backup/* available
	State      string `json:"state,omitempty"`
}

func haBase(ip string) string { return "http://" + net.JoinHostPort(ip, "8123") }

func (c *Controllers) probeHA(ctx context.Context, ip string) (*HAProbe, bool) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, haBase(ip)+"/api/onboarding", nil)
	res, err := haHTTP.Do(req)
	if err != nil {
		return nil, false
	}
	var steps []struct {
		Step string `json:"step"`
		Done bool   `json:"done"`
	}
	derr := json.NewDecoder(res.Body).Decode(&steps)
	res.Body.Close()
	// "fresh" only when HA explicitly says the user step is not done; anything else = already set up
	p := &HAProbe{Onboarded: true}
	if res.StatusCode == 200 && derr == nil {
		for _, s := range steps {
			if s.Step == "user" && !s.Done {
				p.Onboarded = false
			}
		}
	}
	req, _ = http.NewRequestWithContext(cctx, http.MethodGet, haBase(ip)+"/api/onboarding/backup/info", nil)
	if res, err := haHTTP.Do(req); err == nil {
		var info struct {
			State string `json:"state"`
		}
		if res.StatusCode == 200 && json.NewDecoder(res.Body).Decode(&info) == nil {
			p.RestoreAPI, p.State = true, info.State
		}
		res.Body.Close()
	}
	return p, true
}

func (c *Controllers) startReplaceHA(ctx context.Context, a Actor, b *CtrlBackups, rec store.Controller, req ReplaceRequest) (*ReplaceJob, error) {
	path := filepath.Join(b.backupDir(rec.ID), req.Backup, haArchive)
	if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
		return nil, fmt.Errorf("%w: в копии %s нет полного архива Home Assistant", ErrBadRequest, req.Backup)
	}
	jobsMu.Lock()
	if j := jobs[rec.ID]; j != nil && j.Snapshot().Running {
		jobsMu.Unlock()
		return nil, errors.New("замена уже выполняется")
	}
	j := &ReplaceJob{ID: rec.ID, IP: req.IP, Started: time.Now(), Running: true}
	for _, n := range []string{"Проверка нового Home Assistant", "Загрузка архива", "Запуск восстановления", "Восстановление и перезапуск HA", "Переключение SCADA на новый адрес"} {
		j.Steps = append(j.Steps, ReplaceStep{Name: n, Status: "wait"})
	}
	jobs[rec.ID] = j
	jobsMu.Unlock()
	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Замена контроллера «%s»: новый Home Assistant %s, копия %s", rec.Title, req.IP, req.Backup)})
	go c.runReplaceHA(a, rec, path, req, j)
	return j, nil
}

func (c *Controllers) runReplaceHA(a Actor, rec store.Controller, archive string, req ReplaceRequest, j *ReplaceJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Minute)
	defer cancel()
	base := haBase(req.IP)
	fail := func(i int, err error) {
		j.step(i, "fail", err.Error())
		j.logf("ОШИБКА: %v", err)
		now := time.Now()
		j.mu.Lock()
		j.Running, j.Error, j.Finished = false, err.Error(), &now
		j.mu.Unlock()
		c.hub.Journal(ctx, store.JournalEntry{Level: "error", Category: "config", Username: a.User, Source: a.Source,
			Message: fmt.Sprintf("Замена контроллера «%s» прервана: %v", rec.Title, err)})
	}

	// 0 — fresh HA with the onboarding restore API
	j.step(0, "run", "")
	p, ok := c.probeHA(ctx, req.IP)
	switch {
	case !ok:
		fail(0, fmt.Errorf("Home Assistant на %s не отвечает (порт 8123)", req.IP))
		return
	case p.Onboarded:
		fail(0, errors.New("этот Home Assistant уже настроен — восстановление возможно только на чистой установке (до создания пользователя)"))
		return
	case !p.RestoreAPI:
		fail(0, errors.New("в этой версии HA нет восстановления из архива на экране первой настройки (нужен Home Assistant OS 2025.1+)"))
		return
	}
	j.step(0, "ok", "чистая установка")

	// 1 — upload (streamed multipart)
	j.step(1, "run", "")
	fi, _ := os.Stat(archive)
	j.logf("Загрузка архива %.1f МБ…", float64(fi.Size())/1024/1024)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		f, err := os.Open(archive)
		if err != nil {
			pw.CloseWithError(err)
			return
		}
		defer f.Close()
		part, err := mw.CreateFormFile("file", filepath.Base(archive))
		if err == nil {
			_, err = io.Copy(part, f)
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	upReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/onboarding/backup/upload?agent_id=hassio.local", pr)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := haHTTP.Do(upReq)
	if err != nil {
		fail(1, err)
		return
	}
	var up struct {
		BackupID string `json:"backup_id"`
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || json.Unmarshal(body, &up) != nil || up.BackupID == "" {
		fail(1, fmt.Errorf("загрузка: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	j.step(1, "ok", up.BackupID)

	// 2 — restore (all add-ons of the archive unless switched off)
	j.step(2, "run", "")
	addons := []string{}
	if req.Zigbee { // for HA the "zigbee" flag means "restore add-ons"
		if r, err := haHTTP.Get(base + "/api/onboarding/backup/info"); err == nil {
			var info struct {
				Backups []struct {
					ID     string `json:"backup_id"`
					Addons []struct {
						Slug string `json:"slug"`
						Name string `json:"name"`
					} `json:"addons"`
				} `json:"backups"`
			}
			_ = json.NewDecoder(r.Body).Decode(&info)
			r.Body.Close()
			for _, bk := range info.Backups {
				if bk.ID == up.BackupID {
					for _, ad := range bk.Addons {
						addons = append(addons, ad.Slug)
						j.logf("Дополнение: %s", ad.Name)
					}
				}
			}
		}
	}
	rb, _ := json.Marshal(map[string]any{"backup_id": up.BackupID, "agent_id": "hassio.local", "password": nil,
		"restore_addons": addons, "restore_database": false, "restore_folders": []string{}})
	rr, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/onboarding/backup/restore", strings.NewReader(string(rb)))
	rr.Header.Set("Content-Type", "application/json")
	res, err = haHTTP.Do(rr)
	if err != nil {
		fail(2, err)
		return
	}
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode >= 300 {
		fail(2, fmt.Errorf("восстановление: HTTP %d %s", res.StatusCode, strings.TrimSpace(string(body))))
		return
	}
	j.step(2, "ok", fmt.Sprintf("дополнений: %d", len(addons)))

	// 3 — wait: HA restores and restarts; then the old token must work again
	j.step(3, "run", "")
	sealed := rec.Secret
	token, err := c.box.Open(sealed)
	if err != nil {
		fail(3, err)
		return
	}
	j.logf("HA восстанавливает архив и перезапускается (обычно 5–20 минут)…")
	deadline := time.Now().Add(60 * time.Minute)
	for {
		if time.Now().After(deadline) {
			fail(3, errors.New("HA не поднялся с восстановленными данными за 60 минут — проверьте его веб-интерфейс"))
			return
		}
		time.Sleep(20 * time.Second)
		q, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/", nil)
		q.Header.Set("Authorization", "Bearer "+token)
		if r, err := haHTTP.Do(q); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				break
			}
		}
	}
	j.step(3, "ok", "")

	// 4 — switch SCADA
	j.step(4, "run", "")
	if !req.SwitchURL {
		j.step(4, "skip", "адрес в SCADA не меняли")
	} else {
		newURL := strings.Replace(rec.URL, hostOf(rec.URL), req.IP, 1)
		if _, err := c.Save(ctx, a, ControllerSpec{ID: rec.ID, Title: rec.Title, URL: newURL, Username: rec.Username, Bridge: rec.Bridge, Enabled: true}); err != nil {
			fail(4, err)
			return
		}
		online := false
		for i := 0; i < 30 && !online; i++ {
			time.Sleep(3 * time.Second)
			on, _ := c.hub.DriverStatus()
			online = on[rec.ID]
		}
		if !online {
			fail(4, fmt.Errorf("SCADA переключена на %s, но связи нет", newURL))
			return
		}
		j.step(4, "ok", newURL)
	}
	now := time.Now()
	j.mu.Lock()
	j.Running, j.OK, j.Finished = false, true, &now
	j.mu.Unlock()
	j.logf("Готово. Home Assistant восстановлен; Zigbee/Modbus-устройства подключаются в течение нескольких минут.")
	c.hub.Journal(ctx, store.JournalEntry{Level: "warning", Category: "config", Username: a.User, Source: a.Source,
		Message: fmt.Sprintf("Контроллер «%s» заменён: Home Assistant %s", rec.Title, req.IP)})
}
