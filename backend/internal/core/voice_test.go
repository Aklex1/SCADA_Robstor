package core

import "testing"

func vn() []VoiceNode {
	return []VoiceNode{
		{ID: "office.light.l1", Name: "Линия 1", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "office.light.l10", Name: "Линия 10", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "office.light.zerkalo", Name: "Зеркало", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "office.devs.d13", Name: "Икром", Alias: "Мой свет", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "restoran.light.peregovornaia", Name: "Переговорная", Location: "restoran", LocationName: "Ресторан", Kind: "light", System: "lighting"},
		{ID: "kitchen.vent.inlet", Name: "Приток", Location: "kitchen", LocationName: "Кухня", Kind: "fan", System: "ventilation"},
		{ID: "restoran.heating.scene_t", Name: "Температура", Zone: "Сцена", Location: "restoran", LocationName: "Ресторан", Kind: "sensor", System: "heating", Unit: "°C"},
		{ID: "office.devs.d14", Name: "Александр", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting", Segment: "office.light_devs", SegmentName: "Освещение разработчики"},
		{ID: "office.devs.d15", Name: "Никита", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting", Segment: "office.light_devs", SegmentName: "Освещение разработчики"},
		{ID: "cafe.light.circle", Name: "Круг", Location: "cafe", LocationName: "Кофейня Robstor", LocAlias: "кафе, первый этаж", Kind: "light", System: "lighting", Segment: "cafe.light", SegmentName: "Освещение"},
		{ID: "office.light.cloud_l", Name: "Облако левое", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "office.light.cloud_r", Name: "Облако правое", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting"},
		{ID: "office.devs.d16", Name: "Антон", Location: "office", LocationName: "Офис", Kind: "light", System: "lighting", Segment: "office.light_devs", SegmentName: "Освещение разработчики"},
		{ID: "office.blinds.b1", Name: "Штора 1", Zone: "Lounge", Location: "office", LocationName: "Офис", Kind: "action", System: "curtains"},
	}
}

func TestParseVoice(t *testing.T) {
	cases := []struct {
		text, action string
		targets      []string
		value        float64
		ambiguous    int
	}{
		{"Искра, включи линию 1", "on", []string{"office.light.l1"}, 0, 0},
		{"выключи линию 10", "off", []string{"office.light.l10"}, 0, 0},
		{"Искра выключи свет в переговорной", "off", []string{"restoran.light.peregovornaia"}, 0, 0},
		{"включи мой свет", "on", []string{"office.devs.d13"}, 0, 0},
		{"Искра включи и кром", "on", []string{"office.devs.d13"}, 0, 0},
		{"выключи лампу икрам", "off", []string{"office.devs.d13"}, 0, 0},
		{"поставь приток на 70 процентов", "set_speed", []string{"kitchen.vent.inlet"}, 70, 0},
		{"выключи весь свет в офисе", "off", []string{"office.light.l1", "office.light.l10", "office.light.zerkalo", "office.devs.d13", "office.devs.d14", "office.devs.d15", "office.light.cloud_l", "office.light.cloud_r", "office.devs.d16"}, 0, 0},
		{"какая температура в ресторане", "query_temp", []string{"restoran.heating.scene_t"}, 0, 0},
		{"включи линию", "on", nil, 0, 0}, // no number: nothing (numbered devices need their number)
		{"открой штору 1", "open", []string{"office.blinds.b1"}, 0, 0},
		{"что ты умеешь", "help", nil, 0, 0},
		{"Искра что ты можешь", "help", nil, 0, 0},
		{"Искра какие команды", "help", nil, 0, 0},
		{"Искра отмени последнюю команду", "undo", nil, 0, 0},
		{"верни как было", "undo", nil, 0, 0},
		{"отмена", "undo", nil, 0, 0},
		{"Искра да", "yes", nil, 0, 0},
		{"Искра пошути", "joke", nil, 0, 0},
		{"расскажи анекдот", "joke", nil, 0, 0},
		{"Включи лампы Александр и Антон", "on", []string{"office.devs.d14", "office.devs.d16"}, 0, 0},
		{"выключи Икром, Никиту и зеркало", "off", []string{"office.devs.d13", "office.devs.d15", "office.light.zerkalo"}, 0, 0},
		{"включи линию 1 и линию 10", "on", []string{"office.light.l1", "office.light.l10"}, 0, 0},
		{"включи облака", "on", []string{"office.light.cloud_l", "office.light.cloud_r"}, 0, 0},
		{"включи облако левое", "on", []string{"office.light.cloud_l"}, 0, 0},
		{"Включи освещение разработчики все лампы", "on", []string{"office.devs.d14", "office.devs.d15", "office.devs.d16"}, 0, 0},
		{"включи просвещение разработчики", "on", []string{"office.devs.d14", "office.devs.d15", "office.devs.d16"}, 0, 0},
		{"выключи пожалуйста свет у разработчиков сейчас", "off", []string{"office.devs.d14", "office.devs.d15", "office.devs.d16"}, 0, 0},
		{"выключи разработчиков", "off", []string{"office.devs.d14", "office.devs.d15", "office.devs.d16"}, 0, 0},
		{"включи Александра", "on", []string{"office.devs.d14"}, 0, 0},
		{"выключи свет в кафе", "off", []string{"cafe.light.circle"}, 0, 0},
		{"да выполняй", "yes", nil, 0, 0},
		{"нет", "no", nil, 0, 0},
		{"не надо", "no", nil, 0, 0},
	}
	for _, c := range cases {
		in := ParseVoice(c.text, vn(), append(WakeForms("Искра"), WakeForms("Робин")...))
		if in.Action != c.action {
			t.Errorf("%q: action %s, want %s", c.text, in.Action, c.action)
			continue
		}
		if c.value != 0 && in.Value != c.value {
			t.Errorf("%q: value %v", c.text, in.Value)
		}
		if len(in.Targets) != len(c.targets) {
			t.Errorf("%q: targets %v, want %v (ambiguous %v)", c.text, in.Targets, c.targets, in.Ambiguous)
			continue
		}
		for i := range c.targets {
			if in.Targets[i] != c.targets[i] {
				t.Errorf("%q: targets %v, want %v", c.text, in.Targets, c.targets)
			}
		}
	}
}

func TestWakeForms(t *testing.T) {
	in := ParseVoice("Искру прошу выключи линию 10", vn(), WakeForms("Искра"))
	if in.Action != "off" || len(in.Targets) != 1 {
		t.Fatalf("%+v", in)
	}
	if f := WakeForms("Робин"); f[0] != "робин" || f[1] != "робина" {
		t.Fatalf("%v", f)
	}
}

func TestStreetTemp(t *testing.T) {
	for _, s := range []string{"Искра какая температура на улице", "сколько градусов на улице"} {
		in := ParseVoice(s, vn(), WakeForms("Искра"))
		if in.Action != "query_temp" || len(in.Targets) != 1 || in.Targets[0] != StreetID {
			t.Errorf("%q: %+v", s, in)
		}
	}
}
