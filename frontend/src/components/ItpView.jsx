// ITP dispatching (segment view "itp"): OWEN TRM1032M-X2 heat-point regulator (3 circuits).
// Status bar, a mimic per circuit (valve, pumps, PDS, temperature vs setpoint, mode, commands),
// active alarms in plain words, circuit settings (setpoint, PID, heating curve, pumps, economy, season,
// priority, protection) and I/O diagnostics. Readings: HA modbus sensors; writes: /api/itp/<seg>/write.
import React, { useEffect, useMemo, useState } from "react";
import { api } from "../api.js";
import { can, canSys, useStore } from "../store.jsx";
import ItpHelp from "./ItpHelp.jsx";

const MODES = ["Стоп", "Тест", "Работа", "Авария", "Лето", "Автонастройка", "Экономия", "Натоп", "Био", "Приоритет", "Блок"];
const MODE_TONE = { 0: "muted", 2: "ok", 3: "bad", 4: "info", 6: "info", 7: "warn", 9: "warn", 10: "bad", 1: "warn", 5: "warn", 8: "info" };
const SCHEMES = ["Откл", "Прямой", "ГВС", "Смесительный"];
const PUMP_ST = ["Откл", "Основной", "Резерв"];
const PRIOR = ["Откл", "По сети", "Высокий", "Низкий"];
const bit = (w, b) => w != null && ((w >> b) & 1) === 1;

// alarm bits: [register node, bit, text]
const ALARMS = [
  ["av1", 0, "Контур 1: авария контура"], ["av1", 1, "Контур 1: сигнализация по температуре"], ["av1", 2, "Контур 1: неисправен датчик температуры"],
  ["av1", 3, "Контур 1: перегрев"], ["av1", 4, "Контур 1: авария насоса №1"], ["av1", 5, "Контур 1: авария насоса №2"], ["av1", 6, "Контур 1: реле перепада давления (PDS)"],
  ["av1", 7, "Контур 2: авария контура"], ["av1", 8, "Контур 2: сигнализация по температуре"], ["av1", 9, "Контур 2: неисправен датчик температуры"],
  ["av1", 10, "Контур 2: перегрев"], ["av1", 11, "Контур 2: авария насоса №1"], ["av1", 12, "Контур 2: авария насоса №2"], ["av1", 13, "Контур 2: реле перепада давления (PDS)"],
  ["av2", 0, "Контур 3: авария контура"], ["av2", 1, "Контур 3: сигнализация по температуре"], ["av2", 2, "Контур 3: неисправен датчик температуры"],
  ["av2", 3, "Контур 3: перегрев"], ["av2", 4, "Контур 3: авария насоса №1"], ["av2", 5, "Контур 3: авария насоса №2"], ["av2", 6, "Контур 3: реле перепада давления (PDS)"],
  ["av2", 7, "Неисправен датчик наружного воздуха"], ["av2", 8, "Нет связи с модулем расширения ПРМ-1"],
  ["av2", 9, "Контур 1: нет доступных циркуляционных насосов"], ["av2", 10, "Контур 2: нет доступных циркуляционных насосов"], ["av2", 11, "Контур 3: нет доступных циркуляционных насосов"],
  ["av2", 12, "Потеряна связь с ведомым устройством 1"], ["av2", 13, "Потеряна связь с ведомым устройством 2"],
  ["av2", 14, "Потеряна связь с ведомым устройством 3"], ["av2", 15, "Потеряна связь с ведомым устройством 4"],
];

// per circuit: where its signals are
const CIRCUITS = [
  { n: 1, title: "Контур 1", t: "c1_t", sp: "c1_sp", mode: "c1_mode", kzr: "c1_kzr", pump1: ["do", 0], pump2: ["prm", 8], pds: ["di", 0], start: ["di", 4], av: ["av1", 0, 6], open: ["do", 4], close: ["do", 3] },
  { n: 2, title: "Контур 2", t: "c2_t", sp: "c2_sp", mode: "c2_mode", kzr: "c2_kzr", pump1: ["do", 1], pump2: ["prm", 9], pds: ["di", 1], start: ["di", 5], av: ["av1", 7, 13], open: ["do", 6], close: ["do", 5] },
  { n: 3, title: "Контур 3 · ГВС / ПК", t: "c3_t", sp: "c3_sp", mode: "c3_mode", kzr: null, pump1: ["do", 2], pump2: ["prm", 10], pds: ["di", 2], start: ["di", 6], av: ["av2", 0, 6] },
];

// settings of the selected circuit: [node suffix, op, label, unit, options?]
const SETTINGS = [
  ["Регулирование", [["sp", "sp", "Уставка", "°C"], ["hyst", "hyst", "Зона нечувствительности", "°C"], ["kp", "kp", "ПИД: Кп", ""], ["ti", "ti", "ПИД: Ти", "с"], ["td", "td", "ПИД: Тд", "с"]]],
  ["Насосы", [["pump1", "pump1", "Насос 1", "", PUMP_ST], ["pump2", "pump2", "Насос 2", "", PUMP_ST], ["min_time", "min_time", "Мин. время работы", ""], ["pump_change", "pump_change", "Период смены насосов", ""]]],
  ["Экономия", [["night_offset", "night_offset", "Сдвиг ночью", "°C"], ["day_offset", "day_offset", "Сдвиг днём", "°C"], ["holiday_offset", "holiday_offset", "Сдвиг в выходные", "°C"], ["heat_time", "heat_time", "Длительность натопа", "мин"], ["heat_offset", "heat_offset", "Сдвиг при натопе", "°C"]]],
  ["Сезон и приоритет", [["season_sp", "season_sp", "Уставка смены сезона (наружн.)", "°C"], ["prior_mode", "prior_mode", "Режим приоритета", "", PRIOR], ["prior_sp", "prior_sp", "Уставка приоритета", "°C"], ["prior_t", "prior_t", "Время активации приоритета", ""]]],
  ["Защита", [["alarm_t", "alarm_t", "Уставка сигнализации", "°C"], ["av_valve", "av_valve", "КЗР при аварии", "%"], ["stop_valve", "stop_valve", "КЗР в режиме «Стоп»", "%"]]],
];

function fmt(v, d = 1) { return v == null || Number.isNaN(v) ? "—" : Number(v).toFixed(d).replace(/\.0+$/, ""); }

function Pump({ x, y, on, fault, label }) {
  return (
    <g transform={`translate(${x} ${y})`} className={"itp-pump" + (on ? " on" : "") + (fault ? " fault" : "")}>
      <circle r="17" />
      <g className="itp-impeller"><path d="M0 -11 L5 0 L0 11 L-5 0 Z" /><path d="M-11 0 L0 5 L11 0 L0 -5 Z" /></g>
      <text y="33" textAnchor="middle">{label}</text>
    </g>
  );
}

function Mimic({ c, v }) {
  const kzr = c.kzr ? v.num(c.kzr) : null;
  const pct = kzr == null ? null : Math.round((kzr <= 1.0001 ? kzr * 100 : kzr));
  const p1 = v.bit(...c.pump1), p2 = v.bit(...c.pump2);
  const flow = p1 || p2;
  const pumpFault = (k) => v.bit("av" + (c.n < 3 ? "1" : "2"), (c.n === 2 ? 7 : 0) + 3 + k);
  return (
    <svg className="itp-mimic" viewBox="0 0 460 120" role="img" aria-label={c.title}>
      <line className={"itp-pipe hot" + (flow ? " flow" : "")} x1="10" y1="40" x2="450" y2="40" />
      <line className={"itp-pipe cold" + (flow ? " flow" : "")} x1="450" y1="92" x2="10" y2="92" />
      <text className="itp-label" x="10" y="30">подача</text>
      <text className="itp-label" x="10" y="112">обратка</text>
      {c.kzr && (
        <g transform="translate(110 40)" className="itp-valve">
          <path d="M-14 -10 L0 0 L-14 10 Z M14 -10 L0 0 L14 10 Z" />
          <line x1="0" y1="0" x2="0" y2="-16" /><rect x="-8" y="-24" width="16" height="8" rx="2" />
          <text y="-30" textAnchor="middle">КЗР {pct == null ? "—" : pct + "%"}</text>
          {(v.bit(...c.open) || v.bit(...c.close)) && <text y="26" textAnchor="middle" className="itp-label">{v.bit(...c.open) ? "▲ открывает" : "▼ закрывает"}</text>}
        </g>
      )}
      <Pump x={215} y={40} on={p1} fault={pumpFault(1)} label="Н1" />
      <Pump x={265} y={40} on={p2} fault={pumpFault(2)} label="Н2" />
      <g transform="translate(330 66)" className={"itp-pds" + (v.bit(...c.pds) ? " on" : "")}>
        <rect x="-16" y="-10" width="32" height="20" rx="4" /><text textAnchor="middle" y="4">ΔP</text>
      </g>
      <g transform="translate(405 40)" className="itp-tsensor">
        <circle r="5" /><text x="0" y="-12" textAnchor="middle">{fmt(v.num(c.t))}°</text>
      </g>
    </svg>
  );
}

function Curve({ x, y, offset, tout }) {
  const pts = x.map((xi, i) => [xi, (y[i] ?? 0) + (offset || 0)]).filter((p) => p[0] != null && p[1] != null);
  if (pts.length < 2) return null;
  const W = 300, H = 140, P = 26;
  const xs = pts.map((p) => p[0]), ys = pts.map((p) => p[1]);
  const x0 = Math.min(...xs, tout ?? Infinity) - 2, x1 = Math.max(...xs, tout ?? -Infinity) + 2;
  const y0 = Math.min(...ys) - 5, y1 = Math.max(...ys) + 5;
  const sx = (v) => P + ((v - x0) / (x1 - x0 || 1)) * (W - P * 1.4), sy = (v) => H - P + 4 - ((v - y0) / (y1 - y0 || 1)) * (H - P * 1.5);
  const sorted = [...pts].sort((a, b) => a[0] - b[0]);
  let cur = null;
  if (tout != null) {
    for (let i = 0; i + 1 < sorted.length; i++) {
      const [ax, ay] = sorted[i], [bx, by] = sorted[i + 1];
      if (tout >= ax && tout <= bx) cur = ay + ((by - ay) * (tout - ax)) / (bx - ax || 1);
    }
    if (cur == null) cur = tout < sorted[0][0] ? sorted[0][1] : sorted[sorted.length - 1][1];
  }
  return (
    <svg className="itp-curve" viewBox={`0 0 ${W} ${H}`}>
      <line className="itp-axis" x1={P} y1={H - P + 4} x2={W - 8} y2={H - P + 4} /><line className="itp-axis" x1={P} y1={8} x2={P} y2={H - P + 4} />
      <text className="itp-label" x={W - 8} y={H - 6} textAnchor="end">наружный воздух, °C</text>
      <text className="itp-label" x={4} y={14}>подача</text>
      <polyline className="itp-line" points={sorted.map((p) => `${sx(p[0])},${sy(p[1])}`).join(" ")} />
      {sorted.map((p, i) => <g key={i}><circle className="itp-pt" cx={sx(p[0])} cy={sy(p[1])} r="3.5" /><text className="itp-label" x={sx(p[0])} y={sy(p[1]) - 7} textAnchor="middle">{fmt(p[1], 0)}</text></g>)}
      {cur != null && <g><line className="itp-now" x1={sx(tout)} x2={sx(tout)} y1={8} y2={H - P + 4} /><circle className="itp-nowpt" cx={sx(tout)} cy={sy(cur)} r="5" />
        <text className="itp-label" x={sx(tout) + 6} y={sy(cur) + 14}>сейчас {fmt(tout)}° → {fmt(cur, 0)}°</text></g>}
    </svg>
  );
}

export default function ItpView({ segment }) {
  const { states, user, control, toast, season } = useStore();
  const [sel, setSel] = useState(null); // circuit whose settings are open
  const [busy, setBusy] = useState(false);
  const [showIO, setShowIO] = useState(false);
  const [showHelp, setShowHelp] = useState(false);
  const [showSrc, setShowSrc] = useState(false);
  const id = (k) => `${segment.full_id}.${k}`;
  const v = useMemo(() => ({
    st: (k) => states[id(k)],
    num: (k) => { const s = states[id(k)]; return s?.available && s.num != null ? Number(s.num) : null; },
    word: (k) => { const s = states[id(k)]; return s?.available && s.num != null ? Math.round(Number(s.num)) : null; },
  }), [states, segment.full_id]);
  v.bit = (k, b) => bit(v.word(k), b);
  const online = v.st("do")?.available;
  const canCtl = can(user, "operator") && canSys(user, segment.system) && control[segment.full_id];
  const write = async (circuit, op, value, confirmText) => {
    if (confirmText && !confirm(confirmText)) return false;
    setBusy(true);
    try { await api(`/api/itp/${segment.full_id}/write`, { method: "POST", body: { circuit, op, value } }); if (op !== "select") toast("Отправлено в регулятор"); return true; }
    catch (e) { toast(e.message, "error"); return false; }
    finally { setBusy(false); }
  };
  const activeAlarms = ALARMS.filter(([k, b]) => v.bit(k, b));
  const genAlarm = v.bit("do", 7) || v.bit("do", 9) || activeAlarms.length > 0;
  const confCircuit = v.word("conf_circuit");
  const confReady = sel != null && confCircuit === sel;

  useEffect(() => { if (sel != null && canCtl) write(sel, "select"); }, [sel]); // show the settings of this circuit

  const cmd = (c, op, label) => (
    <button className="ghost small-btn" disabled={!canCtl || busy || !online}
      onClick={() => write(c.n, op, null, `${c.title}: ${label}?`)}>{label}</button>
  );

  return (
    <div className="itp">
      <div className="itp-status">
        <span className={"itp-chip " + (online ? "ok" : "bad")}>{online ? "● связь с ТРМ1032М" : "● нет связи с регулятором"}</span>
        <span className={"itp-chip " + (genAlarm ? "bad blink" : "ok")}>{genAlarm ? `▲ авария (${activeAlarms.length || 1})` : "✓ аварий нет"}</span>
        <span className="itp-chip">наружный воздух <b>{fmt(v.num("t_out"))}°C</b></span>
        <span className="itp-chip">сезон: <b>{v.word("di") == null ? "—" : v.bit("di", 3) ? "Лето" : "Зима"}</b> <span className="muted">(вход DI4)</span></span>
        {season && <span className={"itp-chip " + (season.active ? "ok" : "")} title={"Признак SCADA для запрета охлаждения кондиционеров: " + season.reason}>
          отопление: <b>{season.active ? "идёт" : "нет"}</b>{season.since && !season.since.startsWith("0001") ? <span className="muted"> с {new Date(season.since).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" })}</span> : null}
          {season.supply != null && <span className="muted"> · подача {Math.round(season.supply)}°</span>}
        </span>}
        <span style={{ flex: 1 }} />
        {can(user, "admin") && <button className={"small-btn " + (showSrc ? "primary" : "ghost")} onClick={() => setShowSrc(!showSrc)}>⚙ Источник данных</button>}
        <button className={"small-btn " + (showHelp ? "primary" : "ghost")} onClick={() => setShowHelp(!showHelp)}>❓ Справка</button>
        {!canCtl && <span className="muted" style={{ fontSize: 12 }}>управление: {control[segment.full_id] ? "нужны права оператора" : "раздел «только наблюдение» — разрешите управление в шапке раздела"}</span>}
        {genAlarm && <button className="danger small-btn" disabled={!canCtl || busy} onClick={async () => {
          if (!confirm("Сбросить аварии во всех контурах ИТП?")) return;
          for (const c of CIRCUITS) await write(c.n, "reset");
        }}>⟲ Сбросить аварии</button>}
      </div>

      {showSrc && <ItpSource segment={segment} onClose={() => setShowSrc(false)} />}
      {showHelp && <div className="itp-settings"><ItpHelp /></div>}

      {activeAlarms.length > 0 && (
        <div className="itp-alarms">
          {activeAlarms.map(([k, b, t]) => <div key={k + b}>▲ {t}</div>)}
        </div>
      )}

      <div className="itp-grid">
        {CIRCUITS.map((c) => {
          const mode = v.word(c.mode);
          const t = v.num(c.t), sp = v.num(c.sp);
          const dev = t != null && sp != null ? t - sp : null;
          const [ak, a0, a1] = c.av;
          const cAlarm = [...Array(a1 - a0 + 1)].some((_, i) => v.bit(ak, a0 + i));
          return (
            <div key={c.n} className={"itp-card" + (cAlarm ? " alarm" : "")}>
              <div className="itp-card-head">
                <b>{c.title}</b>
                <span className={"itp-mode " + (MODE_TONE[mode] || "muted")}>{mode == null ? "—" : MODES[mode] || mode}</span>
                <span className="muted" style={{ fontSize: 12 }}>старт: {v.word("di") == null ? "—" : v.bit(...c.start) ? "вход замкнут" : "вход разомкнут"}</span>
              </div>
              <div className="itp-values">
                <div><span className="muted">факт</span><b className="itp-big">{fmt(t)}°</b></div>
                <div><span className="muted">уставка</span><b className="itp-big">{fmt(sp)}°</b></div>
                <div><span className="muted">отклонение</span><b className={"itp-big " + (dev == null ? "" : Math.abs(dev) > 5 ? "bad" : Math.abs(dev) > 2 ? "warn" : "ok")}>{dev == null ? "—" : (dev > 0 ? "+" : "") + fmt(dev)}°</b></div>
              </div>
              <Mimic c={c} v={v} />
              <div className="itp-cmds">
                {cmd(c, "start", "▶ Пуск")}{cmd(c, "stop", "■ Стоп")}{cmd(c, "reset", "⟲ Сброс аварий")}
                {cmd(c, "night_on", "☾ Ночь вкл")}{cmd(c, "night_off", "☾ Ночь выкл")}
                {cmd(c, "holiday_on", "Выходные вкл")}{cmd(c, "holiday_off", "Выходные выкл")}
                {cmd(c, "heat_on", "🔥 Натоп")}{cmd(c, "summer_on", "☀ Лето вкл")}{cmd(c, "summer_off", "☀ Лето выкл")}
                <button className={"small-btn " + (sel === c.n ? "primary" : "ghost")} onClick={() => setSel(sel === c.n ? null : c.n)}>⚙ Настройки</button>
              </div>
            </div>
          );
        })}
      </div>

      {sel != null && (
        <div className="itp-settings">
          <div className="row" style={{ justifyContent: "space-between" }}>
            <b>Настройки: {CIRCUITS[sel - 1].title}{confReady && v.word("conf_scheme") != null ? ` · тип: ${SCHEMES[v.word("conf_scheme")] || v.word("conf_scheme")}` : ""}</b>
            <button className="ghost small-btn" onClick={() => setSel(null)}>✕</button>
          </div>
          {!canCtl ? <div className="muted">Просмотр и изменение настроек — оператору при разрешённом управлении: регулятор отдаёт настройки выбранного контура.</div>
            : !confReady ? <div className="muted">Загрузка настроек контура из регулятора…</div> : (
              <>
                <div className="itp-curvebox">
                  <div>
                    <div className="itp-sub">Температурный график</div>
                    <Curve x={["x1", "x2", "x3", "x4"].map((k) => v.num("conf_" + k))} y={["y1", "y2", "y3", "y4"].map((k) => v.num("conf_" + k))} offset={v.num("conf_offset")} tout={v.num("t_out")} />
                  </div>
                  <div className="itp-curvegrid">
                    <span /><span className="muted">наружн., °C</span><span className="muted">подача, °C</span>
                    {[1, 2, 3, 4].map((i) => (
                      <React.Fragment key={i}>
                        <span className="muted">т.{i}</span>
                        <Field v={v.num("conf_x" + i)} onSave={(x) => write(sel, "x" + i, x, `График т.${i}: наружный воздух ${x}°C?`)} disabled={busy} />
                        <Field v={v.num("conf_y" + i)} onSave={(x) => write(sel, "y" + i, x, `График т.${i}: подача ${x}°C?`)} disabled={busy} />
                      </React.Fragment>
                    ))}
                    <span className="muted">смещение</span>
                    <Field v={v.num("conf_offset")} onSave={(x) => write(sel, "offset", x, `Смещение графика ${x}°C?`)} disabled={busy} />
                    <span />
                  </div>
                </div>
                <div className="itp-setgrid">
                  {SETTINGS.map(([group, items]) => (
                    <div key={group} className="itp-group">
                      <div className="itp-sub">{group}</div>
                      {items.map(([k, op, label, unit, opts]) => (
                        <label key={k} className="itp-field">
                          <span>{label}{unit ? `, ${unit}` : ""}</span>
                          {opts ? (
                            <select value={v.word("conf_" + k) ?? ""} disabled={busy}
                              onChange={(e) => write(sel, op, Number(e.target.value), `${label}: ${opts[Number(e.target.value)]}?`)}>
                              {opts.map((o, i) => <option key={i} value={i}>{o}</option>)}
                            </select>
                          ) : <Field v={v.num("conf_" + k)} disabled={busy} onSave={(x) => write(sel, op, x, `${label}: ${x}${unit ? " " + unit : ""}?`)} />}
                        </label>
                      ))}
                    </div>
                  ))}
                  <div className="itp-group">
                    <div className="itp-sub">Сервис</div>
                    <div className="itp-cmds">
                      {cmd(CIRCUITS[sel - 1], "season_auto", "Сезон: авто")}{cmd(CIRCUITS[sel - 1], "season_manual", "Сезон: вручную")}
                      {cmd(CIRCUITS[sel - 1], "restart_on", "Перезапуск насосов вкл")}{cmd(CIRCUITS[sel - 1], "restart_off", "выкл")}
                      {cmd(CIRCUITS[sel - 1], "autotune_on", "Автонастройка ПИД")}{cmd(CIRCUITS[sel - 1], "heat_off", "Натоп выкл")}
                      {cmd(CIRCUITS[sel - 1], "day_on", "Экономия «День» вкл")}{cmd(CIRCUITS[sel - 1], "day_off", "выкл")}
                    </div>
                  </div>
                </div>
              </>
            )}
        </div>
      )}

      <div className="itp-io">
        <button className="ghost small-btn" onClick={() => setShowIO(!showIO)}>{showIO ? "▾" : "▸"} Диагностика входов и выходов</button>
        {showIO && (
          <div className="itp-iogrid">
            {[["Выходы DO (регулятор)", "do", ["Насос 1 конт.1", "Насос 1 конт.2", "Загрузочный насос ГВС/ПК", "КЗР1 закрыть", "КЗР1 открыть", "КЗР2 закрыть", "КЗР2 открыть", "Общая авария", "Лампа «Работа»", "Лампа «Авария»"]],
              ["Входы DI (регулятор)", "di", ["PDS конт.1", "PDS конт.2", "PDS загрузочных", "Зима/Лето", "Старт конт.1", "Старт конт.2", "Старт ГВС/ПК", "Сброс аварии"]],
              ["ПРМ-1: входы", "prm", ["Функц. вход 1", "Функц. вход 2", "Функц. вход 3", "Реле темп. коллектора", "DI5", "DI6", "DI7", "DI8"]],
              ["ПРМ-1: выходы", "prm", ["Насос 2 конт.1", "Насос 2 конт.2", "Насос 2 ГВС", "Авария конт.2", "Авария конт.3", "Авария насосов конт.1", "Авария насосов конт.2", "Авария насосов ГВС"], 8]].map(([title, k, names, off = 0]) => (
              <div key={title}><div className="itp-sub">{title}</div>
                {names.map((nm, i) => <div key={i} className="itp-io-row"><i className={v.word(k) == null ? "na" : v.bit(k, off + i) ? "on" : ""} />{nm}</div>)}
              </div>
            ))}
            <div><div className="itp-sub">Аналоговые</div>
              <div className="itp-io-row">AI1 конт.1: {fmt(v.num("c1_t"))}°C</div><div className="itp-io-row">AI2 конт.2: {fmt(v.num("c2_t"))}°C</div>
              <div className="itp-io-row">AI3 наружн.: {fmt(v.num("t_out"))}°C</div><div className="itp-io-row">AI4 конт.3: {fmt(v.num("c3_t"))}°C</div>
              <div className="itp-io-row">AO1 КЗР1: {fmt(v.num("c1_kzr"), 2)}</div><div className="itp-io-row">AO2 КЗР2: {fmt(v.num("c2_kzr"), 2)}</div>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

// a number cell: edit and press Enter / «✓» to write
function Field({ v, onSave, disabled }) {
  const [val, setVal] = useState("");
  const [edit, setEdit] = useState(false);
  useEffect(() => { if (!edit) setVal(v == null ? "" : String(Math.round(v * 100) / 100)); }, [v, edit]);
  const save = async () => { const x = Number(String(val).replace(",", ".")); if (!Number.isFinite(x)) return; if (await onSave(x)) setEdit(false); };
  return (
    <span className="itp-num">
      <input value={val} disabled={disabled} inputMode="decimal" onFocus={() => setEdit(true)} onChange={(e) => setVal(e.target.value)}
        onKeyDown={(e) => { if (e.key === "Enter") save(); if (e.key === "Escape") setEdit(false); }} />
      {edit && <button className="primary small-btn" disabled={disabled} onClick={save}>✓</button>}
    </span>
  );
}

// admin: where the regulator is read from — Home Assistant (its modbus hub) or a SCADA «Modbus TCP» controller
// (an RS-485/Ethernet converter or an intermediate controller), the device address and a register offset.
function ItpSource({ segment, onClose }) {
  const { toast } = useStore();
  const [d, setD] = useState(null);
  const [f, setF] = useState(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api(`/api/itp/${segment.full_id}/source`).then((r) => {
      setD(r);
      setF({ driver: r.device.driver, hub: r.device.hub || "", slave: r.device.slave || 1, offset: r.device.offset || 0 });
    }).catch((e) => toast(e.message, "error"));
  }, []);
  if (!d || !f) return <div className="itp-settings muted">Загрузка…</div>;
  const ctrl = (d.controllers || []).find((c) => c.ID === f.driver);
  const save = async () => {
    if (!confirm("Сменить источник данных ИТП? Показания и команды пойдут через выбранный контроллер.")) return;
    setBusy(true);
    try { await api(`/api/itp/${segment.full_id}/source`, { method: "PUT", body: { ...f, slave: Number(f.slave), offset: Number(f.offset) } }); toast("Сохранено, источник переключён"); onClose(); }
    catch (e) { toast(e.message, "error"); }
    finally { setBusy(false); }
  };
  return (
    <div className="itp-settings">
      <div className="row" style={{ justifyContent: "space-between" }}><b>Источник данных ИТП</b><button className="ghost small-btn" onClick={onClose}>✕</button></div>
      <div className="form-grid">
        <label>Контроллер
          <select value={f.driver} onChange={(e) => setF({ ...f, driver: e.target.value })}>
            {(d.controllers || []).map((c) => <option key={c.ID} value={c.ID}>{c.Type === "ha" ? "Home Assistant" : "Modbus TCP"} — {c.Title} {c.Online ? "" : "(нет связи)"}</option>)}
          </select></label>
        {ctrl?.Type === "ha" && <label>Шина Modbus в HA<input value={f.hub} onChange={(e) => setF({ ...f, hub: e.target.value })} placeholder="my_modbus_hub_2" /></label>}
        <label>Адрес регулятора (slave)<input type="number" min="1" max="247" value={f.slave} onChange={(e) => setF({ ...f, slave: e.target.value })} /></label>
        <label>Смещение адресов регистров<input type="number" value={f.offset} onChange={(e) => setF({ ...f, offset: e.target.value })} /></label>
      </div>
      <ul className="muted" style={{ fontSize: 12, margin: 0, paddingLeft: 18 }}>
        <li><b>Home Assistant</b> — HA читает ТРМ своей шиной Modbus (сенсоры sensor.itp_*), SCADA пишет уставки через modbus.write_register.</li>
        <li><b>Modbus TCP</b> — SCADA сама опрашивает регулятор по сети: преобразователь RS-485 ↔ Ethernet (адрес <code>tcp://IP:502</code>,
          для «прозрачных» — <code>rtu+tcp://IP:порт</code>) или промежуточный контроллер, который отдаёт данные ОВЕН как Modbus TCP-сервер.
          Такой контроллер добавляется в <b>Контроллеры → Добавить → Modbus TCP</b>, затем выбирается здесь.</li>
        <li><b>Смещение</b> — если промежуточный контроллер раскладывает регистры ТРМ со сдвигом (например, +1000), укажите его; 0 — адреса как в ТРМ.</li>
        <li>Сейчас: {d.device.source === "modbus" ? "Modbus TCP" : "Home Assistant"} {d.device.driver}{d.device.hub ? ", шина " + d.device.hub : ""}, адрес {d.device.slave}{d.device.offset ? ", смещение " + d.device.offset : ""}.</li>
      </ul>
      <div className="row"><button className="primary" disabled={busy} onClick={save}>Сохранить и переключить</button><button onClick={onClose}>Отмена</button></div>
    </div>
  );
}
