package drivers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Native Home Assistant backup (HA OS / Supervised, HA 2025.1+): full archive with integrations,
// devices, credentials and add-ons (Zigbee2MQTT, Mosquitto…), without the history database.
// Created in HA, downloaded into the SCADA backup and deleted from HA (its disk is small).

type NativeBackuper interface {
	NativeBackup(ctx context.Context, w io.Writer) (name string, err error)
}

func (h *HomeAssistant) NativeBackup(ctx context.Context, w io.Writer) (string, error) {
	name := "ROBSTOR SCADA " + time.Now().Format("2006-01-02 15:04")
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err := h.call(cctx, map[string]any{"type": "backup/generate", "agent_ids": []string{"hassio.local"},
		"include_homeassistant": true, "include_all_addons": true, "include_database": false, "name": name})
	cancel()
	if err != nil {
		return "", fmt.Errorf("HA backup/generate: %w", err)
	}
	// wait until the archive appears
	id := ""
	deadline := time.Now().Add(30 * time.Minute)
	for id == "" {
		if time.Now().After(deadline) {
			return "", fmt.Errorf("HA не создал архив за 30 мин")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(10 * time.Second):
		}
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		r, err := h.call(cctx, map[string]any{"type": "backup/info"})
		cancel()
		if err != nil {
			continue // HA may be busy while backing up
		}
		var info struct {
			Backups []struct {
				ID   string `json:"backup_id"`
				Name string `json:"name"`
			} `json:"backups"`
		}
		if json.Unmarshal(r, &info) == nil {
			for _, b := range info.Backups {
				if b.Name == name {
					id = b.ID
				}
			}
		}
	}
	// download
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url+"/api/backup/download/"+id+"?agent_id=hassio.local", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	res, err := (&http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 60 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("скачивание архива HA: HTTP %d", res.StatusCode)
	}
	if _, err := io.Copy(w, res.Body); err != nil {
		return "", err
	}
	// free HA's disk
	cctx, cancel = context.WithTimeout(ctx, 30*time.Second)
	_, _ = h.call(cctx, map[string]any{"type": "backup/delete", "backup_id": id})
	cancel()
	return name, nil
}
