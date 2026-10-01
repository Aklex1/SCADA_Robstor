package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"scada/internal/auth"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
)

// Voice assistant «Робин». Global switch (admin «Настройки») + per-user permission (users.voice).
// The browser recognizes speech and speaks the answer; here the phrase is parsed, rights are
// checked and the command is executed with the user's own rights (source "voice").

type voiceSettings struct {
	Enabled bool `json:"enabled"`
}

func (a *API) voiceCfg(ctx context.Context) voiceSettings {
	var v voiceSettings
	_, _ = a.Store.GetSetting(ctx, "voice", &v)
	return v
}

func (a *API) voiceGet(w http.ResponseWriter, r *http.Request) {
	sc := a.scopeOf(r)
	cfg := a.voiceCfg(r.Context())
	writeJSON(w, 200, map[string]any{"enabled": cfg.Enabled, "allowed": cfg.Enabled && sc.user.Voice && sc.user.Role != auth.Viewer,
		"user_voice": sc.user.Voice, "name": core.VoiceName})
}

func (a *API) voiceSave(w http.ResponseWriter, r *http.Request) {
	var v voiceSettings
	if decode(r, &v) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	if err := a.Store.SetSetting(r.Context(), "voice", v, actor(r).User); err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: map[bool]string{true: "Голосовой помощник «Робин» включён", false: "Голосовой помощник «Робин» выключен"}[v.Enabled]})
	writeJSON(w, 200, v)
}

type voiceReply struct {
	OK     bool             `json:"ok"`
	Say    string           `json:"say"`
	Intent core.VoiceIntent `json:"intent"`
	Done   []string         `json:"done,omitempty"`
}

func (a *API) voiceCommand(w http.ResponseWriter, r *http.Request) {
	var req struct{ Text string }
	if decode(r, &req) != nil || len(req.Text) > 300 {
		fail(w, 400, "неверный запрос")
		return
	}
	sc := a.scopeOf(r)
	if !a.voiceCfg(r.Context()).Enabled {
		fail(w, 403, "голосовое управление выключено администратором")
		return
	}
	if !sc.user.Voice || sc.user.Role == auth.Viewer {
		fail(w, 403, "голосовое управление для вас не включено — обратитесь к администратору")
		return
	}
	p := a.Hub.P()
	aliases := sc.user.Prefs.Aliases
	visible := func(loc string) bool {
		if !sc.loc(loc) {
			return false
		}
		if len(sc.user.Prefs.Locations) > 0 && sc.user.Role != auth.Tablet { // the user's chosen tabs first
			for _, l := range sc.user.Prefs.Locations {
				if l == loc {
					return true
				}
			}
			return false
		}
		return true
	}
	nodes := core.VoiceNodes(p, visible, func(id string) string { return aliases[id] })
	if sc.user.Role == auth.User { // a regular user addresses only "Мои приборы"
		own := map[string]bool{}
		for _, id := range sc.user.Prefs.Devices {
			own[id] = true
		}
		var mine []core.VoiceNode
		for _, n := range nodes {
			if own[n.ID] {
				mine = append(mine, n)
			}
		}
		nodes = mine
	}
	in := core.ParseVoice(req.Text, nodes)
	rep := voiceReply{Intent: in}
	name := func(id string) string {
		if al := aliases[id]; al != "" {
			return al
		}
		if n := p.Nodes[id]; n != nil {
			return n.Name
		}
		return id
	}
	switch {
	case in.Action == "help":
		rep.OK, rep.Say = true, "Скажите, например: «Робин, включи свет в переговорной», «выключи весь свет в офисе», «открой штору один», "+
			"«поставь приток на семьдесят процентов», «какая температура в ресторане», «что включено на кухне»."
	case in.Action == "unknown":
		rep.Say = "Команда не распознана. Скажите «Робин, что ты умеешь» — будет подсказка."
	case len(in.Ambiguous) > 0:
		var names []string
		for i, id := range in.Ambiguous {
			if i == 5 {
				names = append(names, "…")
				break
			}
			names = append(names, name(id))
		}
		rep.Say = "Уточните, какой: " + strings.Join(names, ", ") + "?"
	case len(in.Targets) == 0:
		rep.Say = "Такой прибор не найден среди доступных вам."
	case in.Action == "query_temp":
		var parts []string
		for _, id := range in.Targets {
			if st, ok := a.Hub.State(id); ok && st.Num != nil {
				label := name(id)
				if n := p.Nodes[id]; n != nil && n.Zone != "" {
					label = n.Zone
				}
				parts = append(parts, fmt.Sprintf("%s %.1f°", label, *st.Num))
			}
		}
		if len(parts) == 0 {
			rep.Say = "Нет данных о температуре."
		} else {
			rep.OK, rep.Say = true, strings.Join(parts, "; ")
		}
	case in.Action == "query_on":
		var on []string
		for _, id := range in.Targets {
			n := p.Nodes[id]
			if n == nil || n.ReadOnly() {
				continue
			}
			if st, ok := a.Hub.State(id); ok && (st.Value == "on" || st.Value == "open") {
				on = append(on, name(id))
			}
		}
		switch {
		case len(on) == 0:
			rep.OK, rep.Say = true, "Ничего не включено."
		case len(on) <= 8:
			rep.OK, rep.Say = true, fmt.Sprintf("Включено %d: %s.", len(on), strings.Join(on, ", "))
		default:
			rep.OK, rep.Say = true, fmt.Sprintf("Включено %d: %s и другие.", len(on), strings.Join(on[:8], ", "))
		}
	default:
		rep = a.voiceExecute(r, sc, in, name)
	}
	if rep.Say != "" {
		a.Hub.Journal(r.Context(), store.JournalEntry{Category: "command", Username: actor(r).User, Source: "voice",
			Message: fmt.Sprintf("Робин: «%s» → %s", strings.TrimSpace(req.Text), rep.Say)})
	}
	writeJSON(w, 200, rep)
}

func (a *API) voiceExecute(r *http.Request, sc scope, in core.VoiceIntent, name func(string) string) voiceReply {
	rep := voiceReply{Intent: in}
	p := a.Hub.P()
	act := actor(r)
	act.Source = "voice"
	var done, failed []string
	why := ""
	for _, id := range in.Targets {
		n := p.Nodes[id]
		if n == nil {
			continue
		}
		if !sc.ctl(p, id) {
			failed = append(failed, name(id))
			why = "нет прав на управление"
			continue
		}
		var cmd drivers.Command
		switch in.Action {
		case "on", "open":
			switch n.Kind {
			case "cover":
				cmd.Action = "open"
			case "action":
				cmd.Action = "up"
			default:
				cmd.Action = "on"
			}
		case "off", "close":
			switch n.Kind {
			case "cover":
				cmd.Action = "close"
			case "action":
				cmd.Action = "down"
			default:
				cmd.Action = "off"
			}
		case "stop":
			switch n.Kind {
			case "cover", "action":
				cmd.Action = "stop"
			default:
				cmd.Action = "off"
			}
		case "set_speed":
			if !n.Speed {
				failed = append(failed, name(id))
				why = "у прибора нет регулировки скорости"
				continue
			}
			cmd = drivers.Command{Action: "set_speed", Value: in.Value}
		case "set_temperature":
			if n.Kind != "climate" {
				failed = append(failed, name(id))
				why = "это не кондиционер"
				continue
			}
			cmd = drivers.Command{Action: "set_temperature", Value: in.Value}
		}
		if n.ReadOnly() {
			failed = append(failed, name(id))
			why = "прибор только для контроля"
			continue
		}
		if err := a.Hub.Command(r.Context(), act, id, cmd); err != nil {
			failed = append(failed, name(id))
			switch {
			case errors.Is(err, core.ErrAutoMode):
				why = "прибор в режиме «Авто»"
			case errors.Is(err, core.ErrLocked):
				why = "управление заблокировано администратором"
			case errors.Is(err, core.ErrOffline):
				why = "нет связи с прибором"
			default:
				why = err.Error()
			}
			continue
		}
		done = append(done, name(id))
	}
	verb := map[string]string{"on": "Включено", "off": "Выключено", "open": "Открывается", "close": "Закрывается", "stop": "Остановлено",
		"set_speed": fmt.Sprintf("Скорость %.0f%%", in.Value), "set_temperature": fmt.Sprintf("Уставка %.1f°", in.Value)}[in.Action]
	rep.Done = done
	switch {
	case len(done) > 0 && len(failed) == 0:
		rep.OK = true
		if len(done) <= 4 {
			rep.Say = verb + ": " + strings.Join(done, ", ") + "."
		} else {
			rep.Say = fmt.Sprintf("%s: %d приборов.", verb, len(done))
		}
	case len(done) > 0:
		rep.OK = true
		rep.Say = fmt.Sprintf("%s: %d. Не получилось: %s — %s.", verb, len(done), strings.Join(failed, ", "), why)
	default:
		rep.Say = "Не получилось: " + why + "."
	}
	return rep
}
