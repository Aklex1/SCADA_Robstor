package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Relay: the bot's requests to api.telegram.org go through an agent that connects OUT to this server
// (tgproxy -relay on the automation PC) — for networks where the server can neither reach Telegram nor the PC.
// The agent long-polls RelayNext for a request, performs it and posts the response to RelayResult.
// Enabled by the bot setting «Прокси для Telegram» = "relay".

const RelayMode = "relay"

type RelayJob struct {
	ID          string `json:"id"`
	Method      string `json:"method"`
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
}

type RelayResult struct {
	ID          string `json:"id"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Body        []byte `json:"body"`
	Error       string `json:"error"`
}

type relay struct {
	jobs    chan *RelayJob
	mu      sync.Mutex
	waiting map[string]chan RelayResult
	seen    atomic.Int64 // unix time of the agent's last poll
	seq     atomic.Int64
}

func newRelay() *relay {
	return &relay{jobs: make(chan *RelayJob, 64), waiting: map[string]chan RelayResult{}}
}

// AgentSeen: when the agent polled last (zero = never since start).
func (r *relay) AgentSeen() time.Time {
	if s := r.seen.Load(); s > 0 {
		return time.Unix(s, 0)
	}
	return time.Time{}
}

func (r *relay) RoundTrip(req *http.Request) (*http.Response, error) {
	if time.Since(r.AgentSeen()) > 90*time.Second {
		return nil, errors.New("посредник Telegram на ПК (tgproxy -relay) не подключён к серверу")
	}
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = b
	}
	id := strconv.FormatInt(r.seq.Add(1), 10)
	j := &RelayJob{ID: id, Method: req.Method, URL: req.URL.String(), ContentType: req.Header.Get("Content-Type"), Body: body}
	done := make(chan RelayResult, 1)
	r.mu.Lock()
	r.waiting[id] = done
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.waiting, id)
		r.mu.Unlock()
	}()
	ctx := req.Context()
	select {
	case r.jobs <- j:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case res := <-done:
		if res.Error != "" {
			return nil, errors.New("посредник: " + res.Error)
		}
		h := http.Header{}
		if res.ContentType != "" {
			h.Set("Content-Type", res.ContentType)
		}
		return &http.Response{StatusCode: res.Status, Status: fmt.Sprintf("%d %s", res.Status, http.StatusText(res.Status)),
			Header: h, Body: io.NopCloser(bytes.NewReader(res.Body)), ContentLength: int64(len(res.Body)), Request: req,
			Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Next: the agent's long poll — a request to perform, or nil after wait.
func (r *relay) Next(ctx context.Context, wait time.Duration) *RelayJob {
	r.seen.Store(time.Now().Unix())
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case j := <-r.jobs:
			r.mu.Lock()
			_, alive := r.waiting[j.ID]
			r.mu.Unlock()
			if alive { // the bot may have given up on it meanwhile
				return j
			}
		case <-t.C:
			r.seen.Store(time.Now().Unix())
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

func (r *relay) Result(res RelayResult) {
	r.seen.Store(time.Now().Unix())
	r.mu.Lock()
	ch := r.waiting[res.ID]
	r.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

func newRelayKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// RelayKey: the agent's shared secret (setting "telegram:relay_key", created on first use).
func (b *Bot) RelayKey(ctx context.Context) (string, error) {
	var k string
	if ok, err := b.st.GetSetting(ctx, "telegram:relay_key", &k); err != nil {
		return "", err
	} else if ok && k != "" {
		return k, nil
	}
	k = newRelayKey()
	return k, b.st.SetSetting(ctx, "telegram:relay_key", k, "system")
}

func (b *Bot) RelayNext(ctx context.Context, wait time.Duration) *RelayJob {
	return b.relay.Next(ctx, wait)
}
func (b *Bot) RelayResult(res RelayResult) { b.relay.Result(res) }
func (b *Bot) RelayAgentSeen() time.Time   { return b.relay.AgentSeen() }

// botTransport: through the relay agent when the setting says "relay", else directly / via the HTTP proxy.
type botTransport struct {
	b      *Bot
	direct http.RoundTripper
}

func (t botTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.b.Config().Proxy == RelayMode {
		return t.b.relay.RoundTrip(req)
	}
	return t.direct.RoundTrip(req)
}
