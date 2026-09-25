// Package notify sends alarm notifications to external channels.
package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"scada/internal/store"
)

// Telegram posts alarms to a chat via Bot API. Enabled when TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID are set.
// MinSeverity filters noise: info < warning < major < critical.
type Telegram struct {
	Token, ChatID, MinSeverity string
	Log                        *slog.Logger
	client                     *http.Client
}

var rank = map[string]int{"info": 0, "warning": 1, "major": 2, "critical": 3}

func (t *Telegram) Notify(ctx context.Context, a store.Alarm, cleared bool) {
	if rank[a.Severity] < rank[t.MinSeverity] {
		return
	}
	if t.client == nil {
		t.client = &http.Client{Timeout: 15 * time.Second}
	}
	icon := map[string]string{"critical": "🔴", "major": "🟠", "warning": "🟡", "info": "🔵"}[a.Severity]
	text := fmt.Sprintf("%s SCADA — %s\n%s\n%s", icon, strings.ToUpper(a.Severity), a.Message, a.RaisedAt.Local().Format("02.01 15:04:05"))
	if cleared {
		text = fmt.Sprintf("✅ SCADA — норма\n%s", a.Message)
	}
	form := url.Values{"chat_id": {t.ChatID}, "text": {text}}
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.telegram.org/bot"+t.Token+"/sendMessage", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		t.Log.Warn("telegram", "err", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Log.Warn("telegram", "status", resp.StatusCode)
	}
}
