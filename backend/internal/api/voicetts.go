package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/auth"
)

// Natural Russian voices for the assistant: Yandex SpeechKit (neural TTS). The browser asks SCADA
// for the audio, SCADA calls SpeechKit with the sealed API key (the key never reaches the browser).
// Short repeated phrases («Слушаю», «Одну секунду…») are cached in memory.

const yandexKeySetting = "voice:yandex_key" // sealed

var yandexVoices = map[string]bool{"alena": true, "jane": true, "omazh": true, "filipp": true, "ermil": true, "zahar": true, "madirus": true}

type ttsMemo struct {
	mu   sync.Mutex
	m    map[string][]byte
	keys []string
}

func (c *ttsMemo) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.m[k]
	return b, ok
}

func (c *ttsMemo) put(k string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string][]byte{}
	}
	if _, ok := c.m[k]; ok {
		return
	}
	if len(c.keys) >= 200 {
		delete(c.m, c.keys[0])
		c.keys = c.keys[1:]
	}
	c.m[k] = b
	c.keys = append(c.keys, k)
}

func (c *ttsMemo) reset() {
	c.mu.Lock()
	c.m, c.keys = nil, nil
	c.mu.Unlock()
}

var ttsCache ttsMemo

// voiceTTS: POST {text, voice?} -> audio/mpeg. voice (admin preview only) overrides the configured one.
func (a *API) voiceTTS(w http.ResponseWriter, r *http.Request) {
	var req struct{ Text, Voice string }
	if decode(r, &req) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || len([]rune(req.Text)) > 1000 {
		fail(w, 400, "текст 1…1000 символов")
		return
	}
	sc := a.scopeOf(r)
	cfg := a.voiceCfg(r.Context())
	if sc.user.Role != auth.Admin && !(cfg.Enabled && sc.user.Voice && sc.user.Role != auth.Viewer) {
		fail(w, 403, "голосовой помощник недоступен")
		return
	}
	voice := cfg.YVoice
	if req.Voice != "" && sc.user.Role == auth.Admin && yandexVoices[req.Voice] {
		voice = req.Voice
	}
	audio, err := a.yandexTTS(r.Context(), req.Text, voice, cfg.Rate)
	if err != nil {
		a.Log.Warn("voice tts", "err", err)
		fail(w, 502, err.Error())
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(audio)
}

func (a *API) yandexTTS(ctx context.Context, text, voice string, rate float64) ([]byte, error) {
	key := fmt.Sprintf("%s|%.2f|%s", voice, rate, text)
	if b, ok := ttsCache.get(key); ok {
		return b, nil
	}
	var sealed string
	if ok, _ := a.Store.GetSetting(ctx, yandexKeySetting, &sealed); !ok || sealed == "" {
		return nil, fmt.Errorf("не задан API-ключ Yandex SpeechKit")
	}
	apiKey, err := a.Box.Open(sealed)
	if err != nil {
		return nil, err
	}
	form := url.Values{"text": {text}, "lang": {"ru-RU"}, "voice": {voice}, "format": {"mp3"},
		"speed": {strconv.FormatFloat(rate, 'f', 2, 64)}}
	if voice == "alena" || voice == "jane" || voice == "ermil" {
		form.Set("emotion", "good")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://tts.api.cloud.yandex.net/speech/v1/tts:synthesize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Api-Key "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SpeechKit недоступен: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("SpeechKit %d: %s", resp.StatusCode, msg)
	}
	ttsCache.put(key, body)
	return body, nil
}
