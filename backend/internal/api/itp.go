package api

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"scada/internal/config"
	"scada/internal/drivers"
	"scada/internal/store"
)

// ITP dispatching (view "itp"): OWEN TRM1032M-X2 heat-point regulator behind a Home Assistant modbus hub.
// Reading = HA modbus sensors (sensor.itp_*, refs of the segment nodes). Writing = modbus.write_register
// through HA, only the registers listed below and only within their ranges. Settings of a circuit are
// indexed: register 526 selects the circuit (1…3), then 527…566 address that circuit.

const trmCircuitReg = 526

// command bits: word 527 / 528 of the selected circuit (the regulator clears them itself)
var trmCommands = map[string]struct {
	reg  int
	bit  uint
	text string
}{
	"reset":         {527, 0, "сброс аварий"},
	"start":         {527, 1, "пуск"},
	"stop":          {527, 2, "стоп"},
	"holiday_on":    {527, 3, "экономия «Выходные» вкл"},
	"holiday_off":   {527, 4, "экономия «Выходные» выкл"},
	"night_on":      {527, 5, "экономия «Ночь» вкл"},
	"night_off":     {527, 6, "экономия «Ночь» выкл"},
	"day_on":        {527, 7, "экономия «День» вкл"},
	"day_off":       {527, 8, "экономия «День» выкл"},
	"heat_on":       {527, 9, "натоп вкл"},
	"heat_off":      {527, 10, "натоп выкл"},
	"summer_on":     {527, 11, "режим «Лето» вкл"},
	"summer_off":    {527, 12, "режим «Лето» выкл"},
	"season_manual": {527, 13, "смена сезона вручную"},
	"season_auto":   {527, 14, "смена сезона автоматически"},
	"restart_on":    {528, 0, "перезапуск насосов вкл"},
	"restart_off":   {528, 1, "перезапуск насосов выкл"},
	"autotune_on":   {528, 8, "автонастройка вкл"},
	"autotune_off":  {528, 9, "автонастройка выкл"},
}

// writable parameters of the selected circuit
var trmParams = map[string]struct {
	reg      int
	float    bool
	min, max float64
	text     string
}{
	"sp":             {530, false, 0, 200, "уставка, °C"},
	"hyst":           {531, true, 0, 20, "зона нечувствительности, °C"},
	"kp":             {533, true, 0.1, 999, "ПИД Кп"},
	"ti":             {535, false, 0, 999, "ПИД Ти, с"},
	"td":             {536, false, 0, 999, "ПИД Тд, с"},
	"alarm_t":        {537, false, 0, 200, "уставка сигнализации, °C"},
	"av_valve":       {538, false, 0, 100, "КЗР при аварии, %"},
	"stop_valve":     {539, false, 0, 100, "КЗР в режиме «Стоп», %"},
	"x1":             {540, true, -100, 100, "график т.1 — наружный воздух, °C"},
	"x2":             {542, true, -100, 100, "график т.2 — наружный воздух, °C"},
	"x3":             {544, true, -100, 100, "график т.3 — наружный воздух, °C"},
	"x4":             {546, true, -100, 100, "график т.4 — наружный воздух, °C"},
	"y1":             {548, false, 0, 200, "график т.1 — подача, °C"},
	"y2":             {549, false, 0, 200, "график т.2 — подача, °C"},
	"y3":             {550, false, 0, 200, "график т.3 — подача, °C"},
	"y4":             {551, false, 0, 200, "график т.4 — подача, °C"},
	"offset":         {552, true, -20, 20, "смещение графика, °C"},
	"pump1":          {554, false, 0, 2, "насос 1 (0 откл, 1 основной, 2 резерв)"},
	"pump2":          {555, false, 0, 2, "насос 2 (0 откл, 1 основной, 2 резерв)"},
	"min_time":       {556, false, 0, 240, "мин. время работы насоса"},
	"pump_change":    {557, false, 1, 240, "период смены насосов"},
	"holiday_offset": {558, false, -40, 0, "сдвиг уставки в выходные, °C"},
	"night_offset":   {559, false, -40, 0, "сдвиг уставки ночью, °C"},
	"heat_time":      {560, false, 0, 60, "длительность натопа, мин"},
	"heat_offset":    {561, false, 0, 40, "сдвиг уставки при натопе, °C"},
	"day_offset":     {562, false, -40, 0, "сдвиг уставки днём, °C"},
	"season_sp":      {563, false, -40, 40, "уставка смены сезона, °C"},
	"prior_mode":     {564, false, 0, 3, "режим приоритета"},
	"prior_sp":       {565, false, 0, 200, "уставка приоритета, °C"},
	"prior_t":        {566, false, 2, 60, "время активации приоритета"},
}

func (a *API) itpWrite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Circuit int
		Op      string
		Value   *float64
	}
	if decode(r, &req) != nil || req.Circuit < 1 || req.Circuit > 3 {
		fail(w, 400, "неверный запрос: контур 1…3")
		return
	}
	p := a.Hub.P()
	seg := p.Segments[r.PathValue("segment")]
	if seg == nil || seg.Device == nil || seg.Device.Type != "trm1032m" {
		fail(w, 404, "регулятор ИТП не найден")
		return
	}
	sc := a.scopeOf(r)
	if len(seg.Nodes) == 0 || !sc.ctl(p, seg.Nodes[0].FullID) {
		fail(w, 403, "нет прав на управление ИТП")
		return
	}
	if !a.Hub.ControlEnabled(seg.FullID) {
		fail(w, 403, "управление ИТП заблокировано (только наблюдение)")
		return
	}
	dev := seg.Device
	var writeRegs func(ctx context.Context, reg int, vals []uint16) error
	refreshNow := func(ctx context.Context) {}
	switch drv := a.Hub.Driver(dev.Driver).(type) {
	case *drivers.Modbus: // SCADA polls the regulator itself through a Modbus TCP gateway
		writeRegs = func(ctx context.Context, reg int, vals []uint16) error {
			return drv.WriteRegisters(ctx, dev.Slave, reg+dev.Offset, vals)
		}
		refreshNow = func(context.Context) { drv.PollNow() }
	case *drivers.HomeAssistant:
		writeRegs = func(ctx context.Context, reg int, vals []uint16) error {
			var v any = int(vals[0])
			if len(vals) > 1 {
				l := make([]int, len(vals))
				for i, x := range vals {
					l[i] = int(x)
				}
				v = l
			}
			return drv.CallService(ctx, "modbus", "write_register", map[string]any{"hub": dev.Hub, "slave": dev.Slave, "address": reg + dev.Offset, "value": v})
		}
		refreshNow = func(ctx context.Context) {
			refresh := []string{}
			for _, n := range seg.Nodes {
				if strings.HasPrefix(n.Ref, "sensor.itp_") {
					refresh = append(refresh, n.Ref)
				}
			}
			if len(refresh) > 0 {
				_ = drv.CallService(ctx, "homeassistant", "update_entity", map[string]any{"entity_id": refresh})
			}
		}
	default:
		fail(w, 503, "нет связи с контроллером "+dev.Driver)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	what := ""
	var regs []uint16
	reg := 0
	switch {
	case req.Op == "select": // only select the circuit whose settings are shown
		what = "выбран для настройки"
	case trmCommands[req.Op].reg != 0:
		c := trmCommands[req.Op]
		reg, regs, what = c.reg, []uint16{1 << c.bit}, c.text
	case trmParams[req.Op].reg != 0:
		prm := trmParams[req.Op]
		if req.Value == nil || math.IsNaN(*req.Value) || *req.Value < prm.min || *req.Value > prm.max {
			fail(w, 400, fmt.Sprintf("%s: допустимо %g…%g", prm.text, prm.min, prm.max))
			return
		}
		v := *req.Value
		reg, what = prm.reg, fmt.Sprintf("%s = %g", prm.text, v)
		if prm.float { // float32, words swapped (as the regulator sends them)
			b := make([]byte, 4)
			binary.BigEndian.PutUint32(b, math.Float32bits(float32(v)))
			regs = []uint16{binary.BigEndian.Uint16(b[2:]), binary.BigEndian.Uint16(b[:2])}
		} else {
			regs = []uint16{uint16(int16(math.Round(v)))}
		}
	default:
		fail(w, 400, "неизвестная операция")
		return
	}
	// select the circuit, then write the parameter / command of that circuit
	err := writeRegs(ctx, trmCircuitReg, []uint16{uint16(req.Circuit)})
	if err == nil && reg != 0 {
		err = writeRegs(ctx, reg, regs)
	}
	refreshNow(ctx) // the readings at once (settings of the selected circuit, modes, setpoints)
	level, msg := "warning", fmt.Sprintf("ИТП, контур %d: %s", req.Circuit, what)
	if err != nil {
		level, msg = "error", msg+" — ошибка: "+err.Error()
	}
	if req.Op != "select" || err != nil {
		a.Hub.Journal(r.Context(), store.JournalEntry{Level: level, Category: "command", Username: actor(r).User, Source: "ui",
			Location: seg.Location, Message: msg})
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			fail(w, 504, "регулятор не ответил")
			return
		}
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- source (admin)

// itpSource: where the regulator is read from, and what can be chosen.
func (a *API) itpSource(w http.ResponseWriter, r *http.Request) {
	seg := a.Hub.P().Segments[r.PathValue("segment")]
	if seg == nil || seg.Device == nil {
		fail(w, 404, "регулятор не найден")
		return
	}
	list, err := a.Ctrls.List(r.Context())
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	type opt struct {
		ID, Title, Type, URL string
		Online               bool
	}
	var ctrls []opt
	for _, c := range list {
		if c.Type == "ha" || c.Type == "modbus" {
			ctrls = append(ctrls, opt{c.ID, c.Title, c.Type, c.URL, c.Online})
		}
	}
	writeJSON(w, 200, map[string]any{"device": seg.Device, "controllers": ctrls})
}

func (a *API) itpSourceSave(w http.ResponseWriter, r *http.Request) {
	var b config.DeviceSpec
	if decode(r, &b) != nil || b.Slave < 1 || b.Slave > 247 || b.Offset < -60000 || b.Offset > 60000 {
		fail(w, 400, "адрес устройства 1…247")
		return
	}
	seg := r.PathValue("segment")
	ctrls, _ := a.Ctrls.List(r.Context())
	typ := ""
	for _, c := range ctrls {
		if c.ID == b.Driver {
			typ = c.Type
		}
	}
	switch {
	case typ == "ha":
		b.Source = "ha"
		if strings.TrimSpace(b.Hub) == "" {
			fail(w, 400, "укажите имя шины Modbus в Home Assistant (например my_modbus_hub_2)")
			return
		}
	case typ == "modbus":
		b.Source, b.Hub = "modbus", ""
	default:
		fail(w, 400, "выберите контроллер: Home Assistant или Modbus TCP (добавляется в «Контроллеры»)")
		return
	}
	if err := a.Devices.SetDeviceBinding(r.Context(), actor(r), seg, b); err != nil {
		fail(w, 400, err.Error())
		return
	}
	src := map[string]string{"ha": "Home Assistant " + b.Driver + ", шина " + b.Hub, "modbus": "Modbus TCP " + b.Driver}[b.Source]
	a.Hub.Journal(r.Context(), store.JournalEntry{Level: "warning", Category: "config", Username: actor(r).User, Source: "ui",
		Message: fmt.Sprintf("ИТП: источник данных — %s, адрес устройства %d, смещение регистров %d", src, b.Slave, b.Offset)})
	writeJSON(w, 200, map[string]any{"ok": true})
}
