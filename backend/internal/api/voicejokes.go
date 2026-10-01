package api

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"

	"scada/internal/store"
)

// Easter egg «Искра, пошути»: short office jokes (written for ROBSTOR SCADA). Each user hears them
// in a shuffled order without repeats until the list is over.

var voiceJokes = []string{
	"Умный офис — это когда свет выключается сам, а работа — нет.",
	"Я не сплю, я в режиме энергосбережения. Как и половина офиса после обеда.",
	"Говорят, понедельник — день тяжёлый. Проверила журнал: тяжелее всего в понедельник включается кофемашина.",
	"Инженер не опаздывает. Он просто синхронизирует время с сервером.",
	"Совещание — это когда десять человек ждут, пока один найдёт кнопку «включить звук».",
	"Я могу закрыть шторы, включить свет и проверить температуру. А вот дедлайн перенести не могу, извините.",
	"Самая надёжная система резервирования — это бухгалтер, у которого всё записано в тетрадке.",
	"В офисе два типа людей: одним всегда жарко, другим всегда холодно. А кондиционер — один.",
	"Если всё работает, значит, кто-то забыл записать это в журнал аварий.",
	"Кофе — это не напиток. Это топливо для проекта.",
	"Пятница — единственный день, когда скорость работы растёт к вечеру.",
	"Перезагрузка решает девяносто процентов проблем. Остальные десять — повторная перезагрузка.",
	"Хорошая новость: все датчики в норме. Плохая новость: датчика мотивации у нас нет.",
	"Проектировщик не спорит. Он просто выпускает ревизию номер два.",
	"Я знаю, сколько градусов в каждой комнате. Но сколько осталось до отпуска — посчитайте сами.",
	"Тишина в офисе бывает в двух случаях: обед или кто-то сказал «а давайте созвонимся».",
	"Лучший способ проверить, работает ли сигнализация, — испечь пиццу в микроволновке.",
	"Я бы рассказала шутку про Wi-Fi, но она до вас не дойдёт.",
	"Архитекторы рисуют красиво, инженеры считают точно, а я просто включаю им свет.",
	"Задача на пять минут — это единица измерения, равная примерно одному рабочему дню.",
	"Если лампа не включается, проверьте три вещи: питание, автомат и не сказали ли вы «Искра» шёпотом.",
	"Чем ближе дедлайн, тем быстрее печатают клавиатуры. Проверено датчиками шума.",
	"Отпуск — это когда умный дом скучает по вам больше, чем начальник.",
	"Я не обижаюсь, когда меня не слушают. Я просто записываю это в журнал.",
	"Оптимист видит стакан наполовину полным, пессимист — наполовину пустым, а инженер — что стакан в два раза больше нужного.",
	"Вентиляция работает на второй скорости. Сотрудники — на первой, но очень стараются.",
	"Принтер чувствует страх. Особенно перед важной встречей.",
	"Если вам кажется, что в офисе холодно, — это не вам кажется, это кондиционер у окна.",
	"Мой любимый вид спорта — включать весь свет в офисе одной фразой.",
	"Обед — это единственное совещание, на которое никто не опаздывает.",
}

var jokeQueue = struct {
	sync.Mutex
	m map[string][]int
}{m: map[string][]int{}}

// own jokes added by the admin («Настройки» → «Голосовой помощник» → «Свои шутки»), one per line
const voiceJokesSetting = "voice:jokes"

func (a *API) allJokes(ctx context.Context) []string {
	var own string
	_, _ = a.Store.GetSetting(ctx, voiceJokesSetting, &own)
	out := append([]string{}, voiceJokes...)
	for _, l := range strings.Split(own, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (a *API) nextJoke(ctx context.Context, user string) string {
	all := a.allJokes(ctx)
	jokeQueue.Lock()
	defer jokeQueue.Unlock()
	q := jokeQueue.m[user]
	if len(q) == 0 || q[0] >= len(all) {
		q = rand.Perm(len(all))
	}
	j := all[q[0]]
	jokeQueue.m[user] = q[1:]
	return j
}

func (a *API) voiceJokesGet(w http.ResponseWriter, r *http.Request) {
	var own string
	_, _ = a.Store.GetSetting(r.Context(), voiceJokesSetting, &own)
	writeJSON(w, 200, map[string]any{"own": own, "builtin": len(voiceJokes)})
}

func (a *API) voiceJokesSave(w http.ResponseWriter, r *http.Request) {
	var req struct{ Own string }
	if decode(r, &req) != nil || len(req.Own) > 200000 {
		fail(w, 400, "неверный запрос")
		return
	}
	n := 0
	for _, l := range strings.Split(req.Own, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	if err := a.Store.SetSetting(r.Context(), voiceJokesSetting, req.Own, actor(r).User); err != nil {
		fail(w, 500, err.Error())
		return
	}
	jokeQueue.Lock()
	jokeQueue.m = map[string][]int{}
	jokeQueue.Unlock()
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "info", Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("Голосовой помощник: свои шутки (%d)", n)})
	writeJSON(w, 200, map[string]any{"own": req.Own, "count": n})
}
