package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
	ID     string `json:"id"`
	File   string `json:"-"`
	Name   string `json:"name"`
	Gender string `json:"gender"`
}

var piperVoices = []piperVoice{
	{"irina", "ru_RU-irina-medium", "Ирина", "female"},
	{"denis", "ru_RU-denis-medium", "Денис", "male"},
	{"dmitri", "ru_RU-dmitri-medium", "Дмитрий", "male"},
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

// installedVoices: the voices whose model files are present.
func installedVoices() []piperVoice {
	var out []piperVoice
	if !fileExists(piperExe()) {
		return nil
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
	var v piperVoice
	for _, x := range installedVoices() {
		if x.ID == voiceID {
			v = x
		}
	}
	if v.ID == "" {
		return nil, fmt.Errorf("голос %q не установлен на сервере", voiceID)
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
