package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"scada/internal/store"
)

// tg_notify — «Напоминание в Telegram»: while a device is on (inside the work window, e.g. 20:00–08:00),
// a message goes to the chosen Telegram chats every N minutes. Nothing is switched.

func init() {
	Types = append(Types, TypeDef{Type: "tg_notify", Title: "Напоминание в Telegram (прибор включён)",
		Description: "Пока прибор включён в окне работы сценария (например с 20:00 до 08:00), бот пишет в выбранные чаты каждые N минут. " +
			"Чаты — ChatID через запятую (группа: отрицательное число; тема группы — «ChatID:номер темы»; чат должен быть в списке бота). " +
			"Если у чата есть право управления, под сообщением кнопка «⏻ Выключить» (сработает в ручном режиме прибора). В тексте: {name} — прибор, {time} — время, {for} — сколько включён.",
		Inputs:  []RoleDef{{Role: "device", Title: "Прибор", Kinds: []string{"light", "relay", "fan", "valve", "vent", "climate", "power"}}},
		Outputs: []RoleDef{},
		Params: []ParamDef{
			{Key: "every_min", Title: "Интервал", Unit: "мин", Kind: "number", Default: 30.0, Step: 5, Min: 5, Max: 720, Operator: true},
			{Key: "chats", Title: "Чаты Telegram (ChatID через запятую)", Kind: "text", Default: ""},
			{Key: "message", Title: "Текст", Kind: "text", Default: "⚠️ {name} всё ещё включена ({time}, работает {for}). Не забудьте выключить."},
		}})
}

func ruFor(d time.Duration) string {
	if d < time.Minute {
		return "меньше минуты"
	}
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h == 0 {
		return fmt.Sprintf("%d мин", m)
	}
	return fmt.Sprintf("%d ч %d мин", h, m)
}

func (e *Engine) runTgNotify(ctx context.Context, a *Automation, now time.Time) AutoStatus {
	st := AutoStatus{}
	id := a.Inputs["device"]
	n := e.hub.P().Nodes[id]
	s, _ := e.hub.State(id)
	if n == nil {
		st.Warning = "прибор не выбран"
		return st
	}
	if !s.Available {
		st.Action = "нет связи с прибором"
		return st
	}
	if !isOn(n.Kind, s.Value) {
		e.mu.Lock()
		delete(e.notified, a.ID) // switched off: the next switching on is reported at once
		e.mu.Unlock()
		st.Action = "выключен — напоминаний нет"
		return st
	}
	every := time.Duration(num(a.Params, "every_min", 30) * float64(time.Minute))
	e.mu.Lock()
	last := e.notified[a.ID]
	e.mu.Unlock()
	if !last.IsZero() && now.Sub(last) < every {
		st.Action = "включён · следующее напоминание в " + last.Add(every).In(e.loc).Format("15:04")
		return st
	}
	type dest struct{ chat, topic int64 }
	var chats []dest
	for _, c := range strings.FieldsFunc(str(a.Params, "chats", ""), func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		ch, tp, _ := strings.Cut(c, ":")
		v, err := strconv.ParseInt(ch, 10, 64)
		if err != nil {
			continue
		}
		t := int64(-1) // the chat's own topic
		if tp != "" {
			if x, err := strconv.ParseInt(tp, 10, 64); err == nil {
				t = x
			}
		}
		chats = append(chats, dest{v, t})
	}
	if len(chats) == 0 || e.hub.Telegram == nil {
		st.Warning = "не заданы чаты Telegram"
		return st
	}
	on := s.Changed
	if on.IsZero() {
		on = s.Updated
	}
	text := strings.NewReplacer("{name}", n.Name, "{time}", now.In(e.loc).Format("15:04"), "{for}", ruFor(now.Sub(on))).
		Replace(str(a.Params, "message", "⚠️ {name} всё ещё включена ({time})."))
	sent, failed := 0, ""
	for _, c := range chats {
		if err := e.hub.Telegram(ctx, c.chat, c.topic, text, id); err != nil {
			failed = err.Error()
			continue
		}
		sent++
	}
	e.mu.Lock()
	e.notified[a.ID] = now // also after a failure: no retry storm, next try after the interval
	e.mu.Unlock()
	if failed != "" {
		st.Warning = "Telegram: " + failed
		e.hub.journal(ctx, store.JournalEntry{Level: "warning", Category: "system", Source: "auto", NodeID: id, Location: n.Location,
			Message: fmt.Sprintf("Напоминание «%s»: не отправлено — %s", a.Name, failed)})
	}
	st.Action = fmt.Sprintf("включён · напоминание отправлено в %s (чатов: %d)", now.In(e.loc).Format("15:04"), sent)
	return st
}

// seedKitchenControllers: 2026-10-14 — in the kitchen group only @Alex_mlr_dev and @Paveval may switch through the bot.
func (e *Engine) seedKitchenControllers(ctx context.Context) {
	const key = "seed:2026-10-14:kitchen-controllers"
	var done bool
	if found, _ := e.hub.Store.GetSetting(ctx, key, &done); found {
		return
	}
	if u, ok, err := e.hub.Store.TgUser(ctx, -1003815487269); err == nil && ok {
		u.Controllers = []string{"alex_mlr_dev", "paveval"}
		if _, err := e.hub.Store.SaveTgUser(ctx, u); err != nil {
			e.log.Error("seed kitchen controllers", "err", err)
			return
		}
	}
	_ = e.hub.Store.SetSetting(ctx, key, true, "system")
}

// seedKitchenTopics: 2026-10-14 — everything about the kitchen to the topic 37 of the group, with the right
// to switch from the bot (the «⏻ Выключить» button of the exhaust reminder; manual mode only), kitchen alarms there too.
func (e *Engine) seedKitchenTopics(ctx context.Context) {
	const key = "seed:2026-10-14:kitchen-topic-37"
	const chat = -1003815487269
	var done bool
	if found, _ := e.hub.Store.GetSetting(ctx, key, &done); found {
		return
	}
	if u, ok, err := e.hub.Store.TgUser(ctx, chat); err == nil && ok {
		u.Topic, u.CanControl, u.Notify = 37, true, true
		if _, err := e.hub.Store.SaveTgUser(ctx, u); err != nil {
			e.log.Error("seed kitchen topic", "err", err)
			return
		}
	}
	rows, _ := e.hub.Store.Automations(ctx)
	for _, r := range rows {
		var a Automation
		if json.Unmarshal(r.Spec, &a) != nil || a.Type != "tg_notify" || a.Inputs["device"] != "kitchen.vent.outlet" {
			continue
		}
		if a.Params == nil {
			a.Params = map[string]any{}
		}
		a.Params["chats"] = "-1003815487269:37"
		_ = e.hub.Store.UpdateAutomation(ctx, r.ID, a, "system")
	}
	_ = e.hub.Store.SetSetting(ctx, key, true, "system")
	e.log.Info("seeded: kitchen → topic 37")
}

// seedKitchenExhaust: 2026-10-14 request — kitchen exhaust on after 20:00 → the group «Холодильник на кухне» every 30 min.
// Created once (the admin edits it in «Автоматизация» afterwards).
func (e *Engine) seedKitchenExhaust(ctx context.Context) {
	const key = "seed:2026-10-14:kitchen-exhaust-tg"
	const chat = -1003815487269
	var done bool
	if found, _ := e.hub.Store.GetSetting(ctx, key, &done); found {
		return
	}
	if e.hub.P().Nodes["kitchen.vent.outlet"] == nil {
		return
	}
	if _, ok, err := e.hub.Store.TgUser(ctx, chat); err == nil && !ok {
		_, _ = e.hub.Store.SaveTgUser(ctx, store.TgUser{ChatID: chat, Name: "Холодильник на кухне", Locations: []string{"kitchen"}, Active: true})
	}
	a := Automation{Type: "tg_notify", Name: "Вытяжка кухни после 20:00 → Telegram", Location: "kitchen", Enabled: true,
		Inputs:  map[string]string{"device": "kitchen.vent.outlet"},
		Outputs: map[string][]string{},
		Params: map[string]any{"every_min": 30.0, "chats": strconv.FormatInt(chat, 10),
			"message": "⚠️ Вытяжка кухни всё ещё включена ({time}, работает {for}). Не забудьте выключить."},
		Window: &Window{Days: 127, From: "20:00", To: "08:00"}}
	if _, err := e.hub.Store.InsertAutomation(ctx, a, "system"); err != nil {
		e.log.Error("seed kitchen exhaust reminder", "err", err)
		return
	}
	_ = e.hub.Store.SetSetting(ctx, key, true, "system")
	e.log.Info("seeded: kitchen exhaust reminder to Telegram")
}
