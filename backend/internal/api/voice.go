package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"scada/internal/auth"
	"scada/internal/core"
	"scada/internal/drivers"
	"scada/internal/store"
)

// Voice assistant (default «Искра»). Global switch, name and voice in admin «Настройки» + per-user
// permission (users.voice). The browser recognizes speech and speaks the answer; here the phrase is
// parsed, rights are checked and the command is executed with the user's own rights (source "voice").

type voiceSettings struct {
	Enabled bool    `json:"enabled"`
	Name    string  `json:"name"`   // assistant's name = the wake word
	Gender  string  `json:"gender"` // female | male — voice and grammar of the answers
	Voice   string  `json:"voice"`  // preferred browser voice name (e.g. "Microsoft Svetlana Online"); "" = best of the gender
	Rate    float64 `json:"rate"`   // speech rate 0.7…1.3
	// TTS: "server" (Piper neural voices synthesized by SCADA, voicetts.go) or "browser" (the device's own voices)
	TTS    string `json:"tts"`
	SVoice string `json:"svoice"` // server voice id: irina | denis | dmitri
}

func (a *API) voiceCfg(ctx context.Context) voiceSettings {
	v := voiceSettings{Name: core.VoiceName, Gender: "female", Rate: 1}
	_, _ = a.Store.GetSetting(ctx, "voice", &v)
	if strings.TrimSpace(v.Name) == "" {
		v.Name = core.VoiceName
	}
	if v.Gender != "male" {
		v.Gender = "female"
	}
	if v.Rate < 0.7 || v.Rate > 1.3 {
		v.Rate = 1
	}
	if v.TTS != "browser" {
		v.TTS = "server"
	}
	if !voiceInstalled(v.SVoice) {
		v.SVoice = defaultServerVoice(v.Gender)
	}
	return v
}

// gw: the word in the assistant's grammatical gender («включила» / «включил»).
func gw(cfg voiceSettings, female, male string) string {
	if cfg.Gender == "male" {
		return male
	}
	return female
}

func (a *API) voiceGet(w http.ResponseWriter, r *http.Request) {
	sc := a.scopeOf(r)
	cfg := a.voiceCfg(r.Context())
	if cfg.Enabled && cfg.TTS == "server" && cfg.SVoice != "" { // load the voice and the usual phrases before the first command
		go func() {
			for _, t := range []string{"Слушаю", "Одну секунду, сверяю данные", "Одну секунду, собираю сводку"} {
				_, _ = piperSay(cfg.SVoice, cfg.Rate, t)
			}
		}()
	}
	writeJSON(w, 200, map[string]any{"enabled": cfg.Enabled, "allowed": cfg.Enabled && sc.user.Voice && sc.user.Role != auth.Viewer,
		"user_voice": sc.user.Voice, "name": cfg.Name, "gender": cfg.Gender, "voice": cfg.Voice, "rate": cfg.Rate,
		"tts": map[bool]string{true: "server", false: "browser"}[cfg.TTS == "server" && cfg.SVoice != ""], "svoice": cfg.SVoice,
		"tts_choice": cfg.TTS, "server_voices": installedVoices(),
		"tts_health": func() any { // asked only for admins (the settings card)
			if sc.user.Role != auth.Admin {
				return nil
			}
			return ttsHealth()
		}(),
		"summary": sc.user.Role == auth.Admin})
}

func (a *API) voiceSave(w http.ResponseWriter, r *http.Request) {
	v := a.voiceCfg(r.Context())
	if decode(r, &v) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if n := []rune(v.Name); len(n) < 2 || len(n) > 20 || !nameRe.MatchString(v.Name) {
		fail(w, 400, "имя помощника: 2…20 букв")
		return
	}
	if v.Gender != "male" {
		v.Gender = "female"
	}
	if len(v.Voice) > 120 {
		v.Voice = ""
	}
	if v.Rate < 0.7 || v.Rate > 1.3 {
		v.Rate = 1
	}
	if v.TTS != "browser" {
		v.TTS = "server"
	}
	if !voiceInstalled(v.SVoice) {
		v.SVoice = defaultServerVoice(v.Gender)
	}
	if err := a.Store.SetSetting(r.Context(), "voice", v, actor(r).User); err != nil {
		fail(w, 500, err.Error())
		return
	}
	go a.WarmVoice(context.Background()) // a newly chosen server voice loads right away
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("Голосовой помощник «%s» %s, голос: %s %s", v.Name, map[bool]string{true: "включён", false: "выключен"}[v.Enabled],
			map[string]string{"female": "женский", "male": "мужской"}[v.Gender], v.Voice)})
	writeJSON(w, 200, v)
}

type voiceReply struct {
	OK     bool             `json:"ok"`
	Say    string           `json:"say"`
	Intent core.VoiceIntent `json:"intent"`
	Done   []string         `json:"done,omitempty"`
	// Confirm: the assistant asked «да или нет?» — the client listens for the answer without the name
	Confirm bool `json:"confirm,omitempty"`
	// Options: answers as buttons («Офис» / «Ресторан», devices with the same name)
	Options []voiceOption `json:"options,omitempty"`
}

type voiceOption struct {
	Label string `json:"label"`
	Text  string `json:"text"` // the command sent when pressed
}

// verbFor: the spoken verb of an action for a button command.
func verbFor(in core.VoiceIntent) string {
	switch in.Action {
	case "on":
		return "включи"
	case "off":
		return "выключи"
	case "open":
		return "открой"
	case "close":
		return "закрой"
	case "stop":
		return "останови"
	}
	return ""
}

func (a *API) voiceCommand(w http.ResponseWriter, r *http.Request) {
	var req struct{ Text string }
	if decode(r, &req) != nil || len(req.Text) > 300 {
		fail(w, 400, "неверный запрос")
		return
	}
	sc := a.scopeOf(r)
	cfg := a.voiceCfg(r.Context())
	if !cfg.Enabled {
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
	nodes := core.VoiceNodes(p, visible, func(id string) string { return aliases[id] }, a.voiceNames(r.Context()))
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
	in := core.ParseVoice(req.Text, nodes, core.WakeForms(cfg.Name))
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
		rep.OK, rep.Say = true, "Скажите, например: «"+cfg.Name+", включи свет в переговорной», «выключи весь свет в офисе», «открой штору один», "+
			"«поставь приток на семьдесят процентов», «какая температура в ресторане», «что включено на кухне», «какая температура на улице». Если "+gw(cfg, "ошиблась", "ошибся")+" — скажите «отмени последнюю команду»."
	case in.Action == "unknown":
		rep.Say = "Команда не распозналась, повторите, пожалуйста."
	case in.Action == "joke":
		rep.OK, rep.Say = true, a.nextJoke(r.Context(), actor(r).User)
	case in.Action == "undo":
		voicePending.take(actor(r).User)
		rep = a.voiceUndoLast(r, sc, cfg, name)
	case in.Action == "yes":
		if pend, ok := voicePending.take(actor(r).User); ok {
			rep = a.voiceExecute(r, sc, cfg, pend, name)
		} else {
			rep.Say = "Подтверждать нечего — скажите команду ещё раз."
		}
	case in.Action == "no":
		if _, ok := voicePending.take(actor(r).User); ok {
			rep.OK, rep.Say = true, "Хорошо, ничего не делаю."
		} else {
			rep.OK, rep.Say = true, "Хорошо."
		}
	case in.AskLocation:
		seen := map[string]bool{}
		var locs []string
		for _, id := range in.Ambiguous {
			if l := p.Locations[p.Nodes[id].Location]; l != nil && !seen[l.ID] {
				seen[l.ID] = true
				locs = append(locs, "«"+l.Name+"»")
				rep.Options = append(rep.Options, voiceOption{Label: l.Name, Text: in.Text + " в " + l.Name})
			}
		}
		rep.Say = "Уточните, где: " + strings.Join(locs, " или ") + "? Например: «открой шторы в офисе»."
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
		if v := verbFor(in); v != "" {
			for i, id := range in.Ambiguous {
				if i == 8 {
					break
				}
				label, where := name(id), ""
				if n := p.Nodes[id]; n != nil && p.Locations[n.Location] != nil {
					where = " в " + p.Locations[n.Location].Name
					if n.Zone != "" {
						label += " (" + n.Zone + ")"
					}
				}
				rep.Options = append(rep.Options, voiceOption{Label: label, Text: v + " " + name(id) + where})
			}
		}
	case in.Action == "query_temp" && len(in.Targets) == 0:
		if in.Location != "" {
			rep.Say = "В локации «" + p.Locations[in.Location].Name + "» нет датчиков температуры."
		} else {
			rep.Say = "Локация не найдена. Скажите, например: «какая температура в кофейне» или «на улице»."
		}
	case len(in.Targets) == 0:
		rep.Say = gw(cfg, "Не нашла", "Не нашёл") + " такой прибор среди доступных вам. Повторите, пожалуйста."
	case in.Action == "query_temp":
		var parts []string
		for _, id := range in.Targets {
			st, ok := a.Hub.State(id)
			if !ok || st.Num == nil {
				continue
			}
			label := name(id)
			if id == core.StreetID {
				label = "На улице"
			} else if n := p.Nodes[id]; n != nil && n.Zone != "" && len(in.Targets) > 1 {
				label = n.Zone
			}
			parts = append(parts, label+" "+spokenTemp(*st.Num))
		}
		if len(parts) == 0 {
			rep.Say = "Датчики температуры сейчас не отвечают."
		} else {
			rep.OK, rep.Say = true, strings.Join(parts, "; ")+"."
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
	case (len(in.Targets) > massConfirm || in.Unsure) && controlAction[in.Action]:
		// mass command: ask first, execute on «да» (within 30 s)
		voicePending.put(actor(r).User, in)
		// ask by the section / location name, without listing the devices
		verb := map[string]string{"on": "Включить", "off": "Выключить", "open": "Открыть", "close": "Закрыть", "stop": "Остановить",
			"set_speed": fmt.Sprintf("Поставить скорость %.0f%% —", in.Value), "set_temperature": fmt.Sprintf("Поставить %.0f градусов —", in.Value)}[in.Action]
		what := fmt.Sprintf("%d %s", len(in.Targets), devicesWord(len(in.Targets)))
		zone, oneZone := "", true // all of them curtains of one zone: «шторы в зоне «Разработчики»»
		for i, id := range in.Targets {
			n := p.Nodes[id]
			if n == nil || (n.Kind != "cover" && n.Kind != "action" && n.Kind != "light") || n.Zone == "" || (i > 0 && (n.Zone != zone || (n.Kind == "light") != (p.Nodes[in.Targets[0]].Kind == "light"))) {
				oneZone = false
				break
			}
			zone = n.Zone
		}
		switch {
		case oneZone && zone != "" && p.Nodes[in.Targets[0]].Kind == "light":
			what = "весь свет в зоне «" + zone + "»"
		case oneZone && zone != "":
			what = "шторы в зоне «" + zone + "»"
		case p.Segments[in.Segment] != nil:
			what = "раздел «" + p.Segments[in.Segment].Name + "»"
		case in.Location != "" && p.Locations[in.Location] != nil:
			what = "все приборы в локации «" + p.Locations[in.Location].Name + "»"
			lights, curtains := true, true
			zones := map[string]bool{}
			for _, id := range in.Targets {
				n := p.Nodes[id]
				if n == nil || n.Kind != "light" {
					lights = false
				}
				if n == nil || (n.Kind != "cover" && n.Kind != "action") {
					curtains = false
				} else {
					zones[n.Zone] = true
				}
			}
			switch {
			case lights:
				what = "весь свет в локации «" + p.Locations[in.Location].Name + "»"
			case curtains && len(zones) == 1 && !zones[""]:
				for z := range zones {
					what = "шторы в зоне «" + z + "»"
				}
			case curtains:
				what = "все шторы в локации «" + p.Locations[in.Location].Name + "»"
			}
		}
		rep.OK, rep.Confirm = true, true
		rep.Say = verb + " " + what + "? Подтверждаете?" // no «да»/«нет» in it: the answer is accepted even while she talks
	default:
		voicePending.take(actor(r).User)
		rep = a.voiceExecute(r, sc, cfg, in, name)
	}
	if rep.Say != "" {
		a.Hub.Journal(r.Context(), store.JournalEntry{Category: "command", Username: actor(r).User, Source: "voice",
			Message: fmt.Sprintf("%s: «%s» → %s", cfg.Name, strings.TrimSpace(req.Text), rep.Say)})
	}
	writeJSON(w, 200, rep)
}

func (a *API) voiceExecute(r *http.Request, sc scope, cfg voiceSettings, in core.VoiceIntent, name func(string) string) voiceReply {
	rep := voiceReply{Intent: in}
	p := a.Hub.P()
	act := actor(r)
	act.Source = "voice"
	var done, failed, already []string
	var undo []undoItem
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
		// already in the wanted state: say so instead of sending the command
		if st, ok := a.Hub.State(id); ok && st.Available {
			v := strings.ToLower(st.Value)
			isOn := v == "on" || v == "open" || v == "opening" || (n.Kind == "climate" && v != "off" && v != "")
			isOff := v == "off" || v == "closed" || v == "closing"
			if ((cmd.Action == "on" || cmd.Action == "open") && isOn) || ((cmd.Action == "off" || cmd.Action == "close") && isOff) {
				already = append(already, alreadyPhrase(n.Kind, name(id), cmd.Action))
				continue
			}
		}
		prev, hadPrev := a.Hub.State(id)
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
		if hadPrev {
			if back, ok := undoCommand(n.Kind, prev); ok {
				undo = append(undo, undoItem{ID: id, Cmd: back})
			}
		}
	}
	if len(undo) > 0 { // «Искра, отмени последнюю команду» puts these back
		voiceUndo.Lock()
		voiceUndo.m[act.User] = undoRecord{At: time.Now(), Text: in.Text, Items: undo}
		voiceUndo.Unlock()
	}
	// short answers without device names: «Готово.»
	rep.Done = done
	switch {
	case len(done) == 0 && len(failed) == 0 && len(already) == 1:
		rep.OK, rep.Say = true, already[0]+"."
	case len(done) == 0 && len(failed) == 0 && len(already) > 1:
		rep.OK, rep.Say = true, "Уже "+map[string]string{"on": "включено", "off": "выключено", "open": "открыто", "close": "закрыто"}[in.Action]+"."
		if rep.Say == "Уже ." {
			rep.Say = "Уже сделано."
		}
	case len(done)+len(already) > 0 && len(failed) == 0:
		rep.OK, rep.Say = true, "Готово."
	case len(done) > 0:
		rep.OK = true
		rep.Say = fmt.Sprintf("Готово, но %d %s не %s: %s.", len(failed), devicesWord(len(failed)),
			map[bool]string{true: "ответил", false: "ответили"}[len(failed) == 1], why)
	default:
		rep.Say = "Не получилось: " + why + "."
	}
	return rep
}

var nameRe = regexp.MustCompile(`^[\p{L}][\p{L}\- ]*$`)

// voiceSummary (admin): spoken report of the last 24 h — serious alarms, controller connection
// breaks (incl. short reboots) and SCADA restarts.
func (a *API) voiceSummary(w http.ResponseWriter, r *http.Request) {
	cfg := a.voiceCfg(r.Context())
	since := time.Now().Add(-24 * time.Hour)
	alarms, err := a.Store.AlarmsSince(r.Context(), since)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	hm := func(t time.Time) string { return spokenTime(t.In(a.TZ)) }
	var lines []string
	crit, major := 0, 0
	for _, al := range alarms {
		if al.Severity != "critical" && al.Severity != "major" {
			continue
		}
		if strings.HasPrefix(al.Code, "driver:") { // told below from the journal (with the duration)
			continue
		}
		if al.Severity == "critical" {
			crit++
		} else {
			major++
		}
		l := hm(al.RaisedAt) + " — " + strings.TrimSuffix(al.Message, ".")
		switch {
		case al.ClearedAt != nil:
			l += ", устранено " + hm(*al.ClearedAt)
		default:
			l += ", авария ещё активна"
		}
		if al.AckedAt == nil {
			l += ", не квитировано"
		}
		lines = append(lines, l)
	}
	journal, _ := a.Store.ListJournal(r.Context(), store.JournalFilter{Category: "system", Limit: 500})
	restarts, breaks := 0, 0
	for i := len(journal) - 1; i >= 0; i-- {
		e := journal[i]
		if e.TS.Before(since) {
			continue
		}
		switch {
		case strings.Contains(e.Message, "связь восстановлена"):
			breaks++
			msg := strings.Replace(e.Message, "Контроллер ", "контроллер ", 1)
			lines = append(lines, hm(e.TS)+" — "+msg)
		case e.Message == "SCADA запущена":
			restarts++
		}
	}
	var say []string
	if len(lines) == 0 {
		say = append(say, "За последние сутки серьёзных аварий и перерывов связи с контроллерами не было.")
	} else {
		head := "Сводка за сутки."
		if crit > 0 {
			head += fmt.Sprintf(" Критических аварий: %d.", crit)
		}
		if major > 0 {
			head += fmt.Sprintf(" Серьёзных: %d.", major)
		}
		if breaks > 0 {
			head += fmt.Sprintf(" Перерывов связи с контроллерами: %d.", breaks)
		}
		say = append(say, head)
		if len(lines) > 12 {
			say = append(say, strings.Join(lines[len(lines)-12:], ". ")+". И ещё "+fmt.Sprint(len(lines)-12)+" событий в журнале.")
		} else {
			say = append(say, strings.Join(lines, ". ")+".")
		}
	}
	if restarts > 1 {
		say = append(say, fmt.Sprintf("SCADA перезапускалась %d раз — это обновления или перезагрузки сервера.", restarts))
	}
	open, _ := a.Store.OpenAlarms(r.Context())
	unacked := 0
	for _, al := range open {
		if al.AckedAt == nil {
			unacked++
		}
	}
	if unacked > 0 {
		say = append(say, fmt.Sprintf("Сейчас не квитировано аварий: %d.", unacked))
	}
	writeJSON(w, 200, map[string]any{"say": strings.Join(say, " "), "lines": lines, "name": cfg.Name})
}

// spokenTime: «в 2 часа ночи», «в 17:36».
func spokenTime(t time.Time) string {
	h, m := t.Hour(), t.Minute()
	day := ""
	if now := time.Now().In(t.Location()); t.YearDay() != now.YearDay() {
		day = "вчера "
	}
	if m == 0 {
		part := map[bool]string{true: "ночи", false: "дня"}[h < 6]
		if h >= 6 && h < 12 {
			part = "утра"
		} else if h >= 18 {
			part = "вечера"
		}
		hh := h % 12
		if hh == 0 {
			hh = 12
		}
		return fmt.Sprintf("%sв %d %s %s", day, hh, map[bool]string{true: "час", false: map[bool]string{true: "часа", false: "часов"}[hh >= 2 && hh <= 4]}[hh == 1], part)
	}
	return fmt.Sprintf("%sв %d:%02d", day, h, m)
}

// alreadyPhrase: «Свет «Икром» уже включён», «Штора «Лаунж 1» уже открыта».
func alreadyPhrase(kind, name, action string) string {
	noun, fem := map[string]string{"light": "Свет", "fan": "Вентилятор", "vent": "Вентиляция", "valve": "Клапан", "relay": "Прибор",
		"cover": "Штора", "climate": "Кондиционер", "select": "Прибор", "preset": "Скорость"}[kind], false
	if noun == "" {
		noun = "Прибор"
	}
	if kind == "cover" || kind == "vent" || kind == "preset" {
		fem = true
	}
	state := map[string][2]string{"on": {"включён", "включена"}, "off": {"выключен", "выключена"},
		"open": {"открыт", "открыта"}, "close": {"закрыт", "закрыта"}}[action]
	w := state[0]
	if fem {
		w = state[1]
	}
	return noun + " «" + name + "» уже " + w
}

// spokenTemp: whole degrees with the right word form («21 градус», «22 градуса», «минус 5 градусов») — reads naturally.
func spokenTemp(v float64) string {
	n := int(math.Round(v))
	a := n
	if a < 0 {
		a = -a
	}
	w := "градусов"
	switch {
	case a%100 >= 11 && a%100 <= 14:
	case a%10 == 1:
		w = "градус"
	case a%10 >= 2 && a%10 <= 4:
		w = "градуса"
	}
	if n < 0 {
		return fmt.Sprintf("минус %d %s", a, w)
	}
	return fmt.Sprintf("%d %s", n, w)
}

// Undo of the last voice command: before executing, every switched device's previous state is
// remembered (per user, 30 min); «Искра, отмени последнюю команду» sends it back.
type undoItem struct {
	ID  string
	Cmd drivers.Command
}

type undoRecord struct {
	At    time.Time
	Text  string
	Items []undoItem
}

var voiceUndo = struct {
	sync.Mutex
	m map[string]undoRecord
}{m: map[string]undoRecord{}}

const undoTTL = 30 * time.Minute

// undoCommand: the command that returns a device to the state st.
func undoCommand(kind string, st core.NodeState) (drivers.Command, bool) {
	if !st.Available {
		return drivers.Command{}, false
	}
	v := strings.ToLower(st.Value)
	switch kind {
	case "cover":
		switch v {
		case "open", "opening":
			return drivers.Command{Action: "open"}, true
		case "closed", "closing":
			return drivers.Command{Action: "close"}, true
		}
		return drivers.Command{}, false
	case "climate":
		if v == "off" {
			return drivers.Command{Action: "off"}, true
		}
		if t, ok := st.Attrs["temperature"].(float64); ok {
			return drivers.Command{Action: "set_temperature", Value: t}, true
		}
		return drivers.Command{Action: "on"}, true
	case "fan":
		if v == "off" {
			return drivers.Command{Action: "off"}, true
		}
		if st.Num != nil && *st.Num > 0 {
			return drivers.Command{Action: "set_speed", Value: *st.Num}, true
		}
	}
	switch v {
	case "on":
		return drivers.Command{Action: "on"}, true
	case "off":
		return drivers.Command{Action: "off"}, true
	}
	return drivers.Command{}, false
}

func (a *API) voiceUndoLast(r *http.Request, sc scope, cfg voiceSettings, name func(string) string) voiceReply {
	act := actor(r)
	act.Source = "voice"
	voiceUndo.Lock()
	rec, ok := voiceUndo.m[act.User]
	delete(voiceUndo.m, act.User)
	voiceUndo.Unlock()
	rep := voiceReply{Intent: core.VoiceIntent{Action: "undo"}}
	if !ok || time.Since(rec.At) > undoTTL {
		rep.Say = "Нечего отменять: за последние полчаса голосовых команд не было."
		return rep
	}
	p := a.Hub.P()
	var done, failed []string
	for _, it := range rec.Items {
		if p.Nodes[it.ID] == nil || !sc.ctl(p, it.ID) {
			failed = append(failed, name(it.ID))
			continue
		}
		if err := a.Hub.Command(r.Context(), act, it.ID, it.Cmd); err != nil {
			failed = append(failed, name(it.ID))
			continue
		}
		done = append(done, name(it.ID))
	}
	// no device names: just what happened
	switch {
	case len(failed) == 0:
		rep.OK, rep.Say = true, gw(cfg, "Отменила", "Отменил")+" последнюю команду, всё как было."
	case len(done) > 0:
		rep.OK, rep.Say = true, gw(cfg, "Отменила", "Отменил")+fmt.Sprintf(" последнюю команду, но %d %s не ответили.", len(failed), devicesWord(len(failed)))
	default:
		rep.Say = "Не получилось отменить: приборы не отвечают."
	}
	rep.Done = done
	return rep
}

// Mass commands (more than massConfirm devices) wait for «да» — one wrong phrase must not switch
// off a whole floor. The pending command lives 30 s per user.
const massConfirm = 5

var controlAction = map[string]bool{"on": true, "off": true, "open": true, "close": true, "stop": true, "set_speed": true, "set_temperature": true}

type pendingVoice struct {
	at time.Time
	in core.VoiceIntent
}

type pendingStore struct {
	sync.Mutex
	m map[string]pendingVoice
}

var voicePending = &pendingStore{m: map[string]pendingVoice{}}

func (p *pendingStore) put(user string, in core.VoiceIntent) {
	p.Lock()
	p.m[user] = pendingVoice{time.Now(), in}
	p.Unlock()
}

func (p *pendingStore) take(user string) (core.VoiceIntent, bool) {
	p.Lock()
	defer p.Unlock()
	x, ok := p.m[user]
	delete(p.m, user)
	return x.in, ok && time.Since(x.at) < 30*time.Second
}

// devicesWord: «прибор / прибора / приборов» for n.
func devicesWord(n int) string {
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return "приборов"
	case n%10 == 1:
		return "прибор"
	case n%10 >= 2 && n%10 <= 4:
		return "прибора"
	}
	return "приборов"
}

// Other names of locations and sections for the voice (admin): {"cafe": "кафе, первый этаж",
// "office.light_devs": "разработчики"}. Current names from «Структура» always work too.
const voiceNamesSetting = "voice:names"

func (a *API) voiceNames(ctx context.Context) map[string]string {
	m := map[string]string{}
	_, _ = a.Store.GetSetting(ctx, voiceNamesSetting, &m)
	return m
}

func (a *API) voiceNamesGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.voiceNames(r.Context()))
}

func (a *API) voiceNamesSave(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if decode(r, &in) != nil {
		fail(w, 400, "неверный запрос")
		return
	}
	p := a.Hub.P()
	out := map[string]string{}
	for id, v := range in {
		v = strings.Join(strings.Fields(v), " ")
		if v == "" || (p.Locations[id] == nil && p.Segments[id] == nil) {
			continue
		}
		if len([]rune(v)) > 200 {
			fail(w, 400, "слишком длинный список названий")
			return
		}
		out[id] = v
	}
	if err := a.Store.SetSetting(r.Context(), voiceNamesSetting, out, actor(r).User); err != nil {
		fail(w, 500, err.Error())
		return
	}
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "info", Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("Голосовой помощник: другие названия локаций и разделов (%d)", len(out))})
	writeJSON(w, 200, out)
}
