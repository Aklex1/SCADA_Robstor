package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"scada/internal/auth"
)

// Natural Russian voices for the assistant, synthesized on the SCADA server by Piper (free, offline,
// github.com/rhasspy/piper; voices from huggingface.co/rhasspy/piper-voices). The browser asks SCADA
// for the audio; the device's own voices remain the fallback. One piper process per voice+rate stays
// loaded (model load ≈1.5 s, a phrase ≈0.2 s); repeated short phrases are cached in memory.
//   PIPER_DIR (default .tools/piper): piper/piper.exe + voices/<id>.onnx(.json)

type piperVoice struct {
	ID      string `json:"id"`
	File    string `json:"-"`
	Name    string `json:"name"`
	Gender  string `json:"gender"`
	Engine  string `json:"engine"` // piper | vosk
	Speaker int    `json:"-"`      // vosk: speaker id in the multi-voice model
}

var piperVoices = []piperVoice{
	{"irina", "ru_RU-irina-medium", "Ирина", "female", "piper", 0},
	{"denis", "ru_RU-denis-medium", "Денис", "male", "piper", 0},
	{"dmitri", "ru_RU-dmitri-medium", "Дмитрий", "male", "piper", 0},
}

// Vosk TTS (alphacephei, VITS + BERT prosody, Apache-2.0): more natural Russian, 5 voices in one model.
//
//	VOSK_DIR (default .tools/vosk): vosk_worker.py + vosk-model-tts-ru-*/ ; python: .tools/voskvenv
var voskVoices = []piperVoice{
	{"vosk0", "", "Vosk: женский 1", "female", "vosk", 0},
	{"vosk1", "", "Vosk: женский 2", "female", "vosk", 1},
	{"vosk2", "", "Vosk: женский 3", "female", "vosk", 2},
	{"vosk3", "", "Vosk: мужской 1", "male", "vosk", 3},
	{"vosk4", "", "Vosk: мужской 2", "male", "vosk", 4},
}

func voskDir() string {
	if d := os.Getenv("VOSK_DIR"); d != "" {
		return d
	}
	return filepath.Join(".tools", "vosk")
}

func voskPython() string {
	if p := os.Getenv("VOSK_PYTHON"); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(filepath.Dir(voskDir()), "voskvenv", "Scripts", "python.exe")
	}
	return filepath.Join(filepath.Dir(voskDir()), "voskvenv", "bin", "python")
}

// voskModel: the newest vosk-model-tts-ru-* folder.
func voskModel() string {
	m, _ := filepath.Glob(filepath.Join(voskDir(), "vosk-model-tts-ru-*"))
	best := ""
	for _, x := range m {
		if fileExists(filepath.Join(x, "model.onnx")) && x > best {
			best = x
		}
	}
	return best
}

func piperDir() string {
	if d := os.Getenv("PIPER_DIR"); d != "" {
		return d
	}
	return filepath.Join(".tools", "piper")
}

func piperExe() string {
	if p := filepath.Join(piperDir(), "piper", "piper.exe"); fileExists(p) {
		return p
	}
	return filepath.Join(piperDir(), "piper", "piper")
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// Remote TTS (Linux server in Docker): TTS_URL=http://tts:5002 — the «tts» container (Piper + Vosk) lists its
// voices at GET /voices and speaks at POST /synth {voice, rate, text} -> audio/wav. Without TTS_URL the voices
// installed next to SCADA are used (Windows: .tools/piper, .tools/vosk).
func ttsURL() string { return strings.TrimRight(os.Getenv("TTS_URL"), "/") }

var remoteVoices struct {
	sync.Mutex
	at   time.Time
	list []piperVoice
}

func remoteVoiceList() []piperVoice {
	remoteVoices.Lock()
	defer remoteVoices.Unlock()
	if time.Since(remoteVoices.at) < 30*time.Second {
		return remoteVoices.list
	}
	remoteVoices.at = time.Now()
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(ttsURL() + "/voices")
	if err != nil {
		return remoteVoices.list
	}
	defer resp.Body.Close()
	var list []piperVoice
	if json.NewDecoder(resp.Body).Decode(&list) == nil {
		remoteVoices.list = list
	}
	return remoteVoices.list
}

func remoteSay(voiceID string, rate float64, text string) ([]byte, error) {
	key := fmt.Sprintf("remote|%s|%.2f|%s", voiceID, rate, text)
	if b, ok := ttsCache.get(key); ok {
		return b, nil
	}
	body, _ := json.Marshal(map[string]any{"voice": voiceID, "rate": rate, "text": text})
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Post(ttsURL()+"/synth", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("синтез речи недоступен: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("синтез речи: %s", strings.TrimSpace(string(b)))
	}
	if len([]rune(text)) <= 200 {
		ttsCache.put(key, b)
	}
	return b, nil
}

// installedVoices: the voices whose model files are present (Vosk first: more natural).
func installedVoices() []piperVoice {
	if ttsURL() != "" {
		return remoteVoiceList()
	}
	var out []piperVoice
	if voskModel() != "" && fileExists(voskPython()) && fileExists(filepath.Join(voskDir(), "vosk_worker.py")) {
		out = append(out, voskVoices...)
	}
	if !fileExists(piperExe()) {
		return out
	}
	for _, v := range piperVoices {
		if fileExists(filepath.Join(piperDir(), "voices", v.File+".onnx")) && fileExists(filepath.Join(piperDir(), "voices", v.File+".onnx.json")) {
			out = append(out, v)
		}
	}
	return out
}

func voiceInstalled(id string) bool {
	for _, v := range installedVoices() {
		if v.ID == id {
			return true
		}
	}
	return false
}

// defaultServerVoice: the first installed voice of the gender.
func defaultServerVoice(gender string) string {
	for _, v := range installedVoices() {
		if v.Gender == gender {
			return v.ID
		}
	}
	return ""
}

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

var ttsCache ttsMemo

// piperWorker: a loaded piper process; a line on stdin -> a wav file in dir, its path on stdout.
type piperWorker struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
	dir  string
	used time.Time
}

var piperPool = struct {
	sync.Mutex
	m map[string]*piperWorker
}{m: map[string]*piperWorker{}}

func startPiper(v piperVoice, rate float64) (*piperWorker, error) {
	dir, err := os.MkdirTemp("", "scada-tts-")
	if err != nil {
		return nil, err
	}
	model := filepath.Join(piperDir(), "voices", v.File+".onnx")
	cmd := exec.Command(piperExe(), "-m", model, "--output_dir", dir, "--length_scale", strconv.FormatFloat(1/rate, 'f', 2, 64),
		"--sentence_silence", "0.15", "-q")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &piperWorker{cmd: cmd, in: in, out: bufio.NewReader(out), dir: dir}, nil
}

func (w *piperWorker) close() {
	_ = w.in.Close()
	_ = w.cmd.Process.Kill()
	_, _ = w.cmd.Process.Wait()
	_ = os.RemoveAll(w.dir)
}

func (w *piperWorker) say(text string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.used = time.Now()
	line := strings.Join(strings.Fields(text), " ") // one phrase = one line
	if _, err := io.WriteString(w.in, line+"\n"); err != nil {
		return nil, err
	}
	type res struct {
		path string
		err  error
	}
	ch := make(chan res, 1)
	go func() { p, err := w.out.ReadString('\n'); ch <- res{strings.TrimSpace(p), err} }()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		defer os.Remove(r.path)
		return os.ReadFile(r.path)
	case <-time.After(20 * time.Second):
		return nil, fmt.Errorf("piper: нет ответа")
	}
}

func piperSay(voiceID string, rate float64, text string) ([]byte, error) {
	if ttsURL() != "" {
		return remoteSay(voiceID, rate, text)
	}
	var v piperVoice
	for _, x := range installedVoices() {
		if x.ID == voiceID {
			v = x
		}
	}
	if v.ID == "" {
		return nil, fmt.Errorf("голос %q не установлен на сервере", voiceID)
	}
	if v.Engine == "vosk" {
		return voskSay(v, rate, text)
	}
	key := fmt.Sprintf("%s|%.2f", v.ID, rate)
	if b, ok := ttsCache.get(key + "|" + text); ok {
		return b, nil
	}
	piperPool.Lock()
	w := piperPool.m[key]
	if w == nil {
		var err error
		if w, err = startPiper(v, rate); err != nil {
			piperPool.Unlock()
			return nil, err
		}
		piperPool.m[key] = w
	}
	// unload voices nobody used for 30 min (each holds ~100 MB)
	for k, o := range piperPool.m {
		if k != key && !o.used.IsZero() && time.Since(o.used) > 30*time.Minute {
			o.close()
			delete(piperPool.m, k)
		}
	}
	piperPool.Unlock()
	b, err := w.say(text)
	if err != nil { // a dead process: restart next time
		piperPool.Lock()
		if piperPool.m[key] == w {
			delete(piperPool.m, key)
		}
		piperPool.Unlock()
		w.close()
		return nil, err
	}
	if len([]rune(text)) <= 200 {
		ttsCache.put(key+"|"+text, b)
	}
	return b, nil
}

// voiceTTS: POST {text, voice?} -> audio/wav. voice (admin preview only) overrides the configured one.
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
	voice := cfg.SVoice
	if req.Voice != "" && sc.user.Role == auth.Admin && voiceInstalled(req.Voice) {
		voice = req.Voice
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() { b, err := piperSay(voice, cfg.Rate, req.Text); ch <- res{b, err} }()
	select {
	case x := <-ch:
		if x.err != nil {
			a.Log.Warn("voice tts", "err", x.err)
			fail(w, 502, x.err.Error())
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(x.b)
	case <-ctx.Done():
		fail(w, 504, "синтез речи не успел")
	}
}

// voskWorker: one python process with the model loaded (all 5 voices, any rate).
type voskWorker struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
	dir string
}

var voskW struct {
	sync.Mutex
	w       *voskWorker
	loading bool
}

func startVosk() (*voskWorker, error) {
	dir, err := os.MkdirTemp("", "scada-vosk-")
	if err != nil {
		return nil, err
	}
	script, _ := filepath.Abs(filepath.Join(voskDir(), "vosk_worker.py"))
	model, _ := filepath.Abs(voskModel())
	cmd := exec.Command(voskPython(), script, model)
	cmd.Env = append(os.Environ(), "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	w := &voskWorker{cmd: cmd, in: in, out: bufio.NewReader(out), dir: dir}
	line, err := w.read(5 * time.Minute) // the model loads ~2 min on first start
	if err != nil || line != "ready" {
		w.close()
		return nil, fmt.Errorf("vosk не запустился: %v %s", err, line)
	}
	return w, nil
}

func (w *voskWorker) read(timeout time.Duration) (string, error) {
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() { s, err := w.out.ReadString('\n'); ch <- res{strings.TrimSpace(s), err} }()
	select {
	case r := <-ch:
		return r.s, r.err
	case <-time.After(timeout):
		return "", fmt.Errorf("vosk: нет ответа")
	}
}

func (w *voskWorker) close() {
	_ = w.in.Close()
	_ = w.cmd.Process.Kill()
	_, _ = w.cmd.Process.Wait()
	_ = os.RemoveAll(w.dir)
}

func voskSay(v piperVoice, rate float64, text string) ([]byte, error) {
	key := fmt.Sprintf("%s|%.2f|%s", v.ID, rate, text)
	if b, ok := ttsCache.get(key); ok {
		return b, nil
	}
	// the model loads in the background; meanwhile the browser voice speaks (the request fails fast)
	voskW.Lock()
	w := voskW.w
	if w == nil {
		if !voskW.loading {
			voskW.loading = true
			go func() {
				nw, err := startVosk()
				voskW.Lock()
				voskW.w, voskW.loading = nw, false
				voskW.Unlock()
				if err != nil {
					slog.Warn("vosk tts", "err", err)
				}
			}()
		}
		voskW.Unlock()
		return nil, fmt.Errorf("голос Vosk загружается (около 2 минут после запуска SCADA)")
	}
	voskW.Unlock()
	w.mu.Lock()
	out := filepath.Join(w.dir, fmt.Sprintf("%d.wav", time.Now().UnixNano()))
	req, _ := json.Marshal(map[string]any{"text": text, "speaker": v.Speaker, "rate": rate, "out": out})
	_, err := w.in.Write(append(req, '\n'))
	line := ""
	if err == nil {
		line, err = w.read(30 * time.Second)
	}
	w.mu.Unlock()
	if err != nil { // a dead process: restart next time
		voskW.Lock()
		if voskW.w == w {
			voskW.w = nil
		}
		voskW.Unlock()
		w.close()
		return nil, err
	}
	if line != "ok" {
		return nil, fmt.Errorf("vosk: %s", line)
	}
	defer os.Remove(out)
	b, err := os.ReadFile(out)
	if err == nil && len([]rune(text)) <= 200 {
		ttsCache.put(key, b)
	}
	return b, err
}

// WarmVoice: load the configured server voice at SCADA start and pre-synthesize the usual phrases.
func (a *API) WarmVoice(ctx context.Context) {
	cfg := a.voiceCfg(ctx)
	if !cfg.Enabled || cfg.TTS != "server" || cfg.SVoice == "" {
		return
	}
	for i := 0; i < 40; i++ { // Vosk answers «загружается» until the model is in memory
		if _, err := piperSay(cfg.SVoice, cfg.Rate, "Слушаю"); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
	for _, t := range []string{"Одну секунду, сверяю данные", "Одну секунду, собираю сводку", "Готово.", "Хорошо, ничего не делаю."} {
		_, _ = piperSay(cfg.SVoice, cfg.Rate, t)
	}
	a.Log.Info("voice ready", "voice", cfg.SVoice)
}

// ttsHealth: state of the remote speech service (admin card): what is downloading / loading / failed.
func ttsHealth() map[string]any {
	if ttsURL() == "" {
		return nil
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(ttsURL() + "/health")
	if err != nil {
		return map[string]any{"error": "сервис голосов недоступен: " + err.Error()}
	}
	defer resp.Body.Close()
	var m map[string]any
	if json.NewDecoder(resp.Body).Decode(&m) != nil {
		return map[string]any{"error": "сервис голосов: неверный ответ"}
	}
	return m
}
