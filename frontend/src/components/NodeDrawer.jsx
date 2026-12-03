import React, { useEffect, useState } from "react";
import { api, daysLabel, DAYS, PRESETS } from "../api.js";
import { can, canSys, coolBan, COOL_BAN_MSG, displayName, SYSTEMS_RU, useStore } from "../store.jsx";
import ModeSwitch from "./ModeSwitch.jsx";
import Glyph, { VALVE_ICONS, isOnState, isTrv, nodeIcon, readOnlyKind, stateRU, trvRange } from "./Glyph.jsx";
import { VfdResetButton, vfdResetNode } from "./ServiceTools.jsx";

const KIND_RU = { light: "Освещение", relay: "Реле", fan: "Вентилятор", valve: "Клапан", vent: "Вентиляция",
  cover: "Штора", action: "Привод (команды)", climate: "Кондиционер", sensor: "Датчик" };

function fmt(ts) {
  if (!ts || ts.startsWith("0001")) return "—";
  return new Date(ts).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function SpeedSlider({ st, disabled, onSet }) {
  const cur = Number(st?.attrs?.speed ?? 0);
  const [v, setV] = useState(cur);
  useEffect(() => setV(cur), [cur]);
  return (
    <div style={{ display: "grid", gap: 6 }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <span className="muted">Мощность</span>
        <b>{v}%{st?.attrs?.freq != null ? <span className="muted" style={{ fontWeight: 400 }}> · {st.attrs.freq} Гц</span> : null}</b>
      </div>
      <input type="range" min="0" max="100" step="5" value={v} disabled={disabled} style={{ width: "100%" }}
        onChange={(e) => setV(Number(e.target.value))}
        onPointerUp={() => v !== cur && onSet(v)} onKeyUp={() => v !== cur && onSet(v)} />
      <div className="row">{[25, 50, 75, 100].map((p) => <button key={p} disabled={disabled} onClick={() => { setV(p); onSet(p); }}>{p}%</button>)}</div>
    </div>
  );
}

// dimmer (HA light with brightness / white temperature): brightness 1–100 %, warmth in K (warm ← → cold)
const isDimmer = (node, st) => node.kind === "light" && node.ref?.startsWith("light.") &&
  (st?.attrs?.brightness != null || (st?.attrs?.supported_color_modes || []).some((m) => m !== "onoff"));

function DimmerControls({ st, disabled, onSet }) {
  const a = st?.attrs || {};
  const bri = a.brightness != null ? Math.max(1, Math.round(a.brightness / 2.55)) : null;
  const ctOK = (a.supported_color_modes || []).some((m) => m === "color_temp");
  const kMin = a.min_color_temp_kelvin || 2700, kMax = a.max_color_temp_kelvin || 6500;
  const [b, setB] = useState(bri ?? 50);
  const [k, setK] = useState(a.color_temp_kelvin ?? Math.round((kMin + kMax) / 2));
  useEffect(() => { if (bri != null) setB(bri); }, [bri]);
  useEffect(() => { if (a.color_temp_kelvin != null) setK(a.color_temp_kelvin); }, [a.color_temp_kelvin]);
  const word = k < 3300 ? "тёплый" : k < 4800 ? "нейтральный" : "холодный";
  const clampK = (v) => Math.max(kMin, Math.min(kMax, v));
  return (
    <div style={{ display: "grid", gap: 12 }}>
      <div style={{ display: "grid", gap: 6 }}>
        <div className="row" style={{ justifyContent: "space-between" }}><span className="muted">Яркость</span><b>{b}%</b></div>
        <input type="range" min="1" max="100" step="1" value={b} disabled={disabled} className="dim-range bri"
          onChange={(e) => setB(Number(e.target.value))} onPointerUp={() => b !== bri && onSet("set_brightness", b)} onKeyUp={() => b !== bri && onSet("set_brightness", b)} />
        <div className="row">{[10, 25, 50, 75, 100].map((p) => <button key={p} disabled={disabled} onClick={() => { setB(p); onSet("set_brightness", p); }}>{p}%</button>)}</div>
      </div>
      {ctOK && (
        <div style={{ display: "grid", gap: 6 }}>
          <div className="row" style={{ justifyContent: "space-between" }}><span className="muted">Теплота света</span><b>{word} · {k} K</b></div>
          <input type="range" min={kMin} max={kMax} step="50" value={k} disabled={disabled} className="dim-range ct"
            onChange={(e) => setK(Number(e.target.value))} onPointerUp={() => k !== a.color_temp_kelvin && onSet("set_color_temp", k)} onKeyUp={() => k !== a.color_temp_kelvin && onSet("set_color_temp", k)} />
          <div className="row">{[["Тёплый", 2700], ["Нейтральный", 4000], ["Холодный", 6000]].map(([t, v]) =>
            <button key={t} disabled={disabled} onClick={() => { setK(clampK(v)); onSet("set_color_temp", clampK(v)); }}>{t}</button>)}</div>
        </div>
      )}
    </div>
  );
}

// a lamp mixed from a warm and a cold line (two relays). Its own ВКЛ / ВЫКЛ and warmth:
// Тёплый (warm line) / Нейтральный (both lines — also the brightest) / Холодный (cold line). The state lives in the relays.
const TINTS = [["warm", "Тёплый", true, false], ["neutral", "Нейтральный · ярче", true, true], ["cold", "Холодный", false, true]];

function TintControl({ seg, tint, powered }) {
  const { nodes, states, modes, control, user, act } = useStore();
  const w = `${seg}.${tint.warm}`, c = `${seg}.${tint.cold}`;
  const sw = states[w], sc = states[c];
  if (!nodes[w] || !nodes[c]) return <div className="hint" style={{ marginTop: 0 }}>«{tint.name}»: реле не найдены в SCADA.</div>;
  const avail = sw?.available && sc?.available;
  const wOn = sw?.value === "on", cOn = sc?.value === "on";
  const on = wOn || cOn;
  const cur = !avail ? null : TINTS.find(([, , a, b]) => a === wOn && b === cOn)?.[0];
  const ok = avail && can(user, "user") && canSys(user, nodes[w].system) && control[nodes[w].segment] && !modes[w] && !modes[c];
  const set = async (a, b) => {
    if (wOn && !a) await act.command(w, "off"); // off first: no moment with the wrong line lit
    if (cOn && !b) await act.command(c, "off");
    if (!wOn && a) await act.command(w, "on");
    if (!cOn && b) await act.command(c, "on");
  };
  return (
    <div className="linked-dimmer">
      <div className="row" style={{ justifyContent: "space-between" }}>
        <b>{tint.name}</b>
        <span className="muted">{!avail ? "нет связи с реле" : on ? "ВКЛ · " + (TINTS.find((t) => t[0] === cur)?.[1] || "") : "ВЫКЛ"}</span>
      </div>
      <div className="row">
        <button className={on ? "on" : ""} disabled={!ok || on} onClick={() => set(true, true)} title="Включает обе линии (нейтральный, ярче)">ВКЛ</button>
        <button className={!on && avail ? "danger" : ""} disabled={!ok || !on} onClick={() => set(false, false)}>ВЫКЛ</button>
      </div>
      <div style={{ display: "grid", gap: 6 }}>
        <span className="muted">Теплота света</span>
        <div className="row" style={{ flexWrap: "wrap" }}>
          {TINTS.map(([k, t, a, b]) => (
            <button key={k} className={(cur === k ? "primary " : "") + "tint-" + k} disabled={!ok || cur === k} onClick={() => set(a, b)}>{t}</button>
          ))}
        </div>
        <span className="muted" style={{ fontSize: 12 }}>Плавной яркости у цилиндров нет: «Нейтральный» — обе линии сразу, это и самый яркий режим.</span>
      </div>
      {!powered && on && <div className="hint" style={{ marginTop: 0 }}>Общее питание «Цилиндры» выключено (кнопка ВКЛ выше).</div>}
    </div>
  );
}

// a dimmer powered through this line («Цилиндры» → «Подсветка колонны»): its controls right in the line's card
function LinkedDimmer({ id, powered }) {
  const { nodes, states, modes, control, user, act } = useStore();
  const n = nodes[id], st = states[id];
  if (!n) return <div className="hint" style={{ marginTop: 0 }}>Диммер «{id}» не найден в SCADA.</div>;
  const ok = st?.available && can(user, "user") && canSys(user, n.system) && control[n.segment] && !modes[id];
  return (
    <div className="linked-dimmer">
      <div className="row" style={{ justifyContent: "space-between" }}>
        <b>{n.name}</b>
        <span className="muted">{stateRU(n.kind, st, n)}</span>
      </div>
      {!st?.available ? (
        <div className="hint" style={{ marginTop: 0 }}>{powered
          ? "Диммер выходит на связь после включения питания — обычно до минуты (Zigbee2MQTT может отметить его не сразу)."
          : "Включите «питание» (кнопка ВКЛ выше) — диммер питается через эту линию."}</div>
      ) : (
        <>
          <div className="row">
            <button className={st.value === "on" ? "on" : ""} disabled={!ok} onClick={() => act.command(id, "on")}>ВКЛ</button>
            <button disabled={!ok} onClick={() => act.command(id, "off")}>ВЫКЛ</button>
          </div>
          <DimmerControls st={st} disabled={!ok} onSet={(a, v) => act.command(id, a, v)} />
          {modes[id] && <div className="hint" style={{ marginTop: 0 }}>Диммер в режиме «Авто» — для ручной регулировки переключите его в «Ручной» (его карточка).</div>}
        </>
      )}
    </div>
  );
}

// VFD behind the Modbus bridge: "vfd:<base>/<slave>" -> fault reset node of that bridge
function vfdOf(node) {
  if (!node.ref?.startsWith("vfd:")) return null;
  const k = node.ref.slice(4), i = k.lastIndexOf("/");
  return { base: k.slice(0, i), slave: k.slice(i + 1) };
}

// cooling-capable modes of a unit (its own «авто» and «осушение» can cool too)
const COOL_MODES = ["cool", "heat_cool", "auto", "dry"];
function Controls({ node, st, disabled }) {
  const { act, nodes, season, automations, toast } = useStore();
  const c = (a, v) => act.command(node.full_id, a, v);
  const on = isOnState(node.kind, st?.value);
  switch (node.kind) {
    case "sensor": return null;
    case "power": return <div className="muted">Контроль питания: фаза с автомата → катушка промежуточного реле → его контакт на входе S1/S2
      Zigbee-реле. Реле само ничего не включает: «питание есть» — контакт замкнут (автомат включён), «нет питания» — разомкнут.</div>;
    case "cover":
      return <div className="row"><button disabled={disabled} onClick={() => c("open")}>▲ Открыть</button>
        <button disabled={disabled} onClick={() => c("stop")}>■ Стоп</button>
        <button disabled={disabled} onClick={() => c("close")}>▼ Закрыть</button></div>;
    case "action": {
      // portieres slide sideways: «открыть / закрыть» instead of the roller blinds' «вверх / вниз»
      const portiere = /портьер/i.test(node.name);
      const labels = portiere
        ? { up: "◀▶ Открыть", stop: "■ Стоп", down: "▶◀ Закрыть", reset: "⟲ Сброс аварии" }
        : { up: "▲ Вверх", stop: "■ Стоп", down: "▼ Вниз", reset: "⟲ Сброс аварии" };
      return <div className="row">{["up", "stop", "down", "reset"].filter((a) => node.actions?.[a]).map((a) =>
        <button key={a} className={a === "reset" ? "danger" : ""} disabled={disabled}
          onClick={() => (a !== "reset" || confirm("Сбросить аварию частотных преобразователей?")) && c(a)}>
          {labels[a]}</button>)}</div>;
    }
    case "climate": {
      const t = st?.attrs?.temperature;
      const ban = coolBan(season, node.full_id);
      // the one setpoint people see: the section's scenario «Кондиционер по датчику»; the unit's own one is not shown
      const scen = (automations || []).find((a) => a.type === "ac" && (a.outputs?.climate || []).includes(node.full_id));
      const mode = (m) => (ban?.active && COOL_MODES.includes(m) ? toast(COOL_BAN_MSG, "error") : c("set_hvac_mode", m));
      return <div style={{ display: "grid", gap: 10 }}>
        <div className="row" style={{ flexWrap: "wrap" }}>
          <button className={on ? "on" : ""} disabled={disabled} onClick={() => c("on")}>ВКЛ</button>
          <button className={!on ? "danger" : ""} disabled={disabled} onClick={() => c("off")}>ВЫКЛ</button>
          {(st?.attrs?.hvac_modes || []).filter((m) => m !== "off").map((m) =>
            <button key={m} className={(st?.value === m ? "primary" : "") + (ban?.active && COOL_MODES.includes(m) ? " banned" : "")} disabled={disabled}
              title={ban?.active && COOL_MODES.includes(m) ? COOL_BAN_MSG : undefined}
              onClick={() => mode(m)}>{ban?.active && COOL_MODES.includes(m) ? "🔒 " : ""}{stateRU("climate", { value: m, available: true })}</button>)}
        </div>
        {ban && <div className={"ac-ban" + (ban.active ? " on" : "")}>{ban.text}{ban.active ? ". «ВКЛ» включает нагрев." : ""}</div>}
        {scen ? (
          <div className="muted" style={{ fontSize: 12 }}>
            Уставка <b style={{ color: "var(--text)" }}>{scen.params?.setpoint ?? 23}°</b> — меняется на схеме раздела, в карточке «{scen.name}».
            Её держат и «Авто», и ручное включение.
          </div>
        ) : (
          <div className="row">
            <span className="muted">Уставка</span>
            <button disabled={disabled || t == null} onClick={() => c("set_temperature", Number(t) - 0.5)}>−</button>
            <b style={{ minWidth: 60, textAlign: "center" }}>{t != null ? `${t}°` : "—"}</b>
            <button disabled={disabled || t == null} onClick={() => c("set_temperature", Number(t) + 0.5)}>+</button>
          </div>
        )}
        <SeasonBlock node={node} />
      </div>;
    }
    case "preset":
      return <div className="row">
        <button className={on ? "primary" : ""} disabled={disabled || on} onClick={() => c("on")}>
          {on ? "Выбрана" : "Выбрать"} · {parseFloat(node.option) || node.option}{node.unit ? ` ${node.unit}` : ""}
        </button>
        <span className="muted" style={{ fontSize: 12 }}>частота уходит на оба ПЧ</span>
      </div>;
    case "vent":
      return <div className="row">
        <button className={on ? "on" : ""} disabled={disabled} onClick={() => c("on")}>▶ Пуск</button>
        <button className={!on && st?.value === "off" ? "danger" : ""} disabled={disabled} onClick={() => c("off")}>■ Стоп</button>
        {node.speed && <SpeedSlider node={node} st={st} disabled={disabled} onSet={(v) => c("set_speed", v)} />}
      </div>;
    case "select": {
      const opts = node.actions ? Object.keys(node.actions) : (st?.attrs?.options || []);
      return <div className="row">{opts.map((o) => (
        <button key={o} className={st?.value === o ? "primary" : ""} disabled={disabled} onClick={() => c("select", o)}>
          {node.unit && !isNaN(parseFloat(o)) ? `${parseFloat(o)} ${node.unit}` : o}
        </button>))}</div>;
    }
    default: {
      if (isTrv(node)) {
        const r = trvRange(st);
        return <div style={{ display: "grid", gap: 10 }}>
          <div className="row">
            <button className={on ? "on" : ""} disabled={disabled} onClick={() => c("on")} title={`уставка ${r.clamp(30)}°`}>Открыть</button>
            <button className={!on && st?.value === "off" ? "danger" : ""} disabled={disabled} onClick={() => c("off")} title={`уставка ${r.clamp(5)}°`}>Закрыть</button>
          </div>
          <div className="row">
            <span className="muted">Уставка</span>
            <button disabled={disabled || r.sp == null || r.sp <= r.min} onClick={() => c("set_temperature", r.clamp(r.sp - r.step))}>−</button>
            <b style={{ minWidth: 60, textAlign: "center" }}>{r.sp != null ? `${r.sp}°` : "—"}</b>
            <button disabled={disabled || r.sp == null || r.sp >= r.max} onClick={() => c("set_temperature", r.clamp(r.sp + r.step))}>+</button>
            <span className="muted" style={{ fontSize: 12 }}>диапазон {r.min}…{r.max}°, шаг {r.step}</span>
          </div>
          {st?.attrs?.current_temperature != null && <div className="muted">У радиатора: {st.attrs.current_temperature}°</div>}
          <div className="muted" style={{ fontSize: 12 }}>В «Авто» термоголовкой управляет сценарий зоны: открывает (уставка {r.clamp(30)}°) или закрывает ({r.clamp(5)}°) по датчику помещения.</div>
        </div>;
      }
      const vfd = node.kind === "fan" ? vfdOf(node) : null;
      return <div style={{ display: "grid", gap: 12 }}>
        {vfd && st?.attrs?.vfd_fault && <div className="err">Авария ПЧ{st.attrs.fault_code ? ` — код ${st.attrs.fault_code}` : ""}. Нажмите «Сброс аварий ПЧ»; при пуске SCADA сбрасывает аварию сама (до 2 попыток).</div>}
        <div className="row">
          <button className={on ? "on" : ""} disabled={disabled} onClick={() => c("on")}>ВКЛ</button>
          <button className={!on && st?.value === "off" ? "danger" : ""} disabled={disabled} onClick={() => c("off")}>ВЫКЛ</button>
        </div>
        {node.speed && <SpeedSlider node={node} st={st} disabled={disabled} onSet={(v) => c("set_speed", v)} />}
        {isDimmer(node, st) && <DimmerControls st={st} disabled={disabled} onSet={(a, v) => c(a, v)} />}
        {(node.tints?.length > 0 || node.dimmers?.length > 0) && <div className="muted" style={{ marginTop: 4 }}>Сверху — общее питание; ниже — каждый светильник отдельно</div>}
        {(node.tints || []).map((t) => <TintControl key={t.name} seg={node.segment} tint={t} powered={on} />)}
        {(node.dimmers || []).map((d) => <LinkedDimmer key={d} id={`${node.segment}.${d}`} powered={on} />)}
        {node.kind === "light" && node.ref?.startsWith("light.") && st?.available && !isDimmer(node, st) &&
          <div className="hint" style={{ marginTop: 0 }}>Home Assistant не сообщает яркость/теплоту этого света (атрибуты: {Object.keys(st.attrs || {}).join(", ") || "нет"}).</div>}
        {node.kind === "light" && node.ref?.startsWith("light.") && !st?.available &&
          <div className="hint" style={{ marginTop: 0 }}>Диммер не отвечает. Если он питается через другую линию (например, «Цилиндры») — сначала включите её.</div>}
        {vfd && <div><VfdResetButton node={vfdResetNode(nodes, vfd.base, vfd.slave)} /></div>}
      </div>;
    }
  }
}

function Schedules({ node, disabled }) {
  const { schedulesVersion, toast } = useStore();
  const [list, setList] = useState([]);
  const [form, setForm] = useState({ days: 31, on_time: "08:00", off_time: "20:00", enabled: true });
  const load = () => api(`/api/schedules?node=${encodeURIComponent(node.full_id)}`).then((l) => setList(l || [])).catch(() => {});
  useEffect(() => { load(); }, [node.full_id, schedulesVersion]);

  const save = async (x) => {
    try { await api(x.id ? `/api/schedules/${x.id}` : "/api/schedules", { method: x.id ? "PUT" : "POST", body: { ...x, node_id: node.full_id } }); load(); }
    catch (e) { toast(e.message, "error"); }
  };
  const del = async (id) => {
    if (!confirm("Удалить расписание?")) return;
    try { await api(`/api/schedules/${id}`, { method: "DELETE" }); load(); } catch (e) { toast(e.message, "error"); }
  };
  const onWord = node.kind === "cover" ? ["открыть", "закрыть"] : node.kind === "action" ? ["вверх", "вниз"] : ["вкл", "выкл"];

  return (
    <div className="section">
      <h3>Расписание (работает в режиме «Авто»)</h3>
      {list.length === 0 && <div className="hint" style={{ marginTop: 0, marginBottom: 8 }}>Расписаний нет</div>}
      {list.map((x) => (
        <div key={x.id} className={"sched" + (x.enabled ? "" : " off")}>
          <b style={{ minWidth: 92 }}>{daysLabel(x.days)}</b>
          <span className="mono">{onWord[0]} {x.on_time} → {onWord[1]} {x.off_time}</span>
          <span className="grow" style={{ flex: 1 }} />
          <button className="ghost" disabled={disabled} onClick={() => save({ ...x, enabled: !x.enabled })}>{x.enabled ? "Откл." : "Вкл."}</button>
          <button className="ghost" disabled={disabled} onClick={() => del(x.id)}>✕</button>
        </div>
      ))}
      {!disabled && (
        <div style={{ display: "grid", gap: 8, marginTop: 10 }}>
          <div className="daypick">
            {Object.entries(PRESETS).map(([k, v]) => (
              <button key={k} className={form.days === v ? "sel" : ""} onClick={() => setForm({ ...form, days: v })}>{k}</button>
            ))}
          </div>
          <div className="daypick">
            {DAYS.map((d, i) => (
              <button key={d} className={form.days & (1 << i) ? "sel" : ""} onClick={() => setForm({ ...form, days: form.days ^ (1 << i) })}>{d}</button>
            ))}
          </div>
          <div className="row">
            <span className="muted">{onWord[0]}</span><input type="time" value={form.on_time} onChange={(e) => setForm({ ...form, on_time: e.target.value })} />
            <span className="muted">{onWord[1]}</span><input type="time" value={form.off_time} onChange={(e) => setForm({ ...form, off_time: e.target.value })} />
            <button className="primary" disabled={!form.days} onClick={() => save(form)}>Добавить</button>
          </div>
          <div className="hint" style={{ marginTop: 0 }}>Если время выключения меньше включения — интервал переходит через полночь.</div>
        </div>
      )}
    </div>
  );
}

// personal name of the device — visible only to this user
function MyAlias({ node }) {
  const { user, act } = useStore();
  const cur = user.prefs?.aliases?.[node.full_id] || "";
  const [v, setV] = useState(cur);
  useEffect(() => setV(cur), [node.full_id, cur]);
  const save = (name) => act.savePrefs({ ...user.prefs, aliases: { ...(user.prefs?.aliases || {}), [node.full_id]: name } });
  return (
    <div className="section">
      <h3>Моё название</h3>
      <div className="row">
        <input value={v} placeholder={node.name} maxLength={40} onChange={(e) => setV(e.target.value)} style={{ flex: 1 }} />
        <button disabled={v.trim() === cur} onClick={() => save(v.trim())}>Сохранить</button>
        {cur && <button className="ghost" onClick={() => { setV(""); save(""); }}>Сбросить</button>}
      </div>
      <div className="hint">Видно только вам. В журнале и у других пользователей — «{node.name}».</div>
    </div>
  );
}

// «Блокировать охлаждение во время отопительного сезона» — refused from any source, even in «Ручной»;
// a unit found cooling (wall remote) is switched off by the SCADA.
function SeasonBlock({ node }) {
  const { act, season, user } = useStore();
  const on = (season?.params?.block || []).includes(node.full_id);
  const admin = can(user, "admin");
  return (
    <label className="row" style={{ gap: 8, alignItems: "flex-start" }}
      title={admin ? "Даже в ручном режиме кондиционер нельзя будет включить на охлаждение, пока идёт отопление; включённый с пульта или из HA — SCADA выключит"
        : "Меняет администратор"}>
      <input type="checkbox" checked={on} disabled={!season || !admin} onChange={(e) => act.seasonBlock(node.full_id, e.target.checked)} style={{ marginTop: 3 }} />
      <span>Блокировать охлаждение во время отопительного сезона
        <span className="muted" style={{ display: "block", fontSize: 12 }}>
          {season ? <>Сейчас: <b>{season.active ? "отопление идёт" : "отопления нет"}</b> — {season.reason}.</> : "Нет данных об отопительном сезоне."}
        </span>
      </span>
    </label>
  );
}

function AdminDevice({ node, onClose }) {
  const { act, plant, nodes } = useStore();
  const [name, setName] = useState(node.name);
  const [zone, setZone] = useState(node.zone || "");
  useEffect(() => { setName(node.name); setZone(node.zone || ""); }, [node.full_id]);
  const zones = [...new Set(Object.values(nodes).filter((n) => n.segment === node.segment && n.zone).map((n) => n.zone))];
  const dirty = name.trim() !== node.name || zone.trim() !== (node.zone || "");
  return (
    <div className="section">
      <h3>Устройство (администратор)</h3>
      <div style={{ display: "grid", gap: 8 }}>
        <div className="row">
          <span className="muted" style={{ width: 80 }}>Название</span>
          <input value={name} onChange={(e) => setName(e.target.value)} style={{ flex: 1 }} />
        </div>
        <div className="row">
          <span className="muted" style={{ width: 80 }}>Зона</span>
          <input list={"zones-" + node.segment} value={zone} placeholder="без зоны" onChange={(e) => setZone(e.target.value)} style={{ flex: 1 }} />
          <datalist id={"zones-" + node.segment}>{zones.map((z) => <option key={z} value={z} />)}</datalist>
        </div>
        {node.kind === "valve" && (
          <div className="row">
            <span className="muted" style={{ width: 80 }}>Иконка</span>
            {VALVE_ICONS.map(([k, t]) => (
              <button key={k} className={"icon-pick" + (nodeIcon(node) === k ? " sel" : "")} title={t}
                onClick={() => nodeIcon(node) !== k && act.updateDevice(node.full_id, { name: node.name, zone: node.zone || "", icon: k })}>
                <svg viewBox="-20 -20 40 40" width="34" height="34"><Glyph kind="valve" icon={k} /></svg>
                <span>{t}</span>
              </button>
            ))}
          </div>
        )}
        <div className="row">
          <button className="primary" disabled={!dirty || !name.trim()} onClick={() => act.updateDevice(node.full_id, { name: name.trim(), zone: zone.trim() })}>Сохранить</button>
          <button onClick={() => act.updateDevice(node.full_id, { name: node.name, zone: node.zone || "", hidden: !node.hidden })}>
            {node.hidden ? "Показать" : "Скрыть"}
          </button>
          <button className="danger" onClick={async () => {
            if (confirm(`Удалить «${node.name}» из SCADA?\nИстория сохранится, устройство можно восстановить в «Настройки → Устройства».`)
              && await act.deleteDevice(node.full_id)) onClose();
          }}>Удалить</button>
        </div>
        <div className="hint" style={{ marginTop: 0 }}>
          «Скрыть» — устройство пропадает со схемы и из бота, не опрашивается на аварии и не считается в наработке; видно в режиме «Изменить расположение».
          Источник в контроллере не меняется.
        </div>
      </div>
    </div>
  );
}

export default function NodeDrawer({ id, onClose }) {
  const { nodes, states, modes, control, user, act, journal, plant } = useStore();
  const [events, setEvents] = useState([]);
  const node = nodes[id];
  useEffect(() => {
    const onKey = (e) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  useEffect(() => {
    api(`/api/journal?node=${encodeURIComponent(id)}&limit=15`).then((l) => setEvents(l || [])).catch(() => {});
  }, [id, journal.length]);
  if (!node) return null;

  const st = states[id];
  const auto = !!modes[id];
  const unlocked = !!control[node.segment];
  const sysOK = canSys(user, node.system);  // per-system rights inside the location
  const isOp = can(user, "operator") && sysOK; // modes, schedules
  const canCmd = can(user, "user") && sysOK;   // switching
  const segName = plant.floors.flatMap((f) => f.locations).flatMap((l) => l.segments).find((s) => s.full_id === node.segment)?.name;
  const presetOverride = node.kind === "preset" && isOp;
  const cmdDisabled = !canCmd || !unlocked || (auto && !presetOverride) || !st?.available;
  let why = "";
  if (!sysOK) why = `Нет прав на управление системой «${SYSTEMS_RU[node.system] || node.system}».`;
  else if (!canCmd) why = "Недостаточно прав (роль «наблюдатель»).";
  else if (!unlocked) why = "Управление этим сегментом заблокировано администратором.";
  else if (auto && !presetOverride) why = "Узел в режиме «Авто» — для ручного управления переключите в «Ручной».";
  else if (!st?.available) why = "Нет связи с устройством.";

  return (
    <>
      <div className="drawer-bg" onClick={onClose} />
      <aside className="drawer" role="dialog" aria-label={node.name}>
        <div className="row" style={{ justifyContent: "space-between" }}>
          <div>
            <div className="muted" style={{ fontSize: 12 }}>{KIND_RU[node.kind] || node.kind} · {segName}{node.zone ? ` · ${node.zone}` : ""}</div>
            <h2>{displayName(user, node)}</h2>
            {displayName(user, node) !== node.name && <div className="muted" style={{ fontSize: 12 }}>в системе: {node.name}</div>}
          </div>
          <button className="ghost" onClick={onClose} aria-label="Закрыть">✕</button>
        </div>

        <div className="kv">
          <span>Состояние</span><span className="big-state">{stateRU(node.kind, st, node)}</span>
          {st?.attrs?.current_temperature != null && <><span>Температура</span><span>{st.attrs.current_temperature}°</span></>}
          {st?.attrs?.freq != null && <><span>{st?.attrs?.set_freq != null ? "Частота (факт)" : "Частота"}</span><span>{st.attrs.freq} Гц</span></>}
          {st?.attrs?.set_freq != null && <><span>Частота (задание)</span><span>{st.attrs.set_freq} Гц</span></>}
          {st?.attrs?.vfd_fault != null && <><span>Состояние ПЧ</span><span>{st.attrs.vfd_fault ? <b style={{ color: "var(--red)" }}>АВАРИЯ{st.attrs.fault_code ? ` (код ${st.attrs.fault_code})` : ""}</b> : st.attrs.vfd_warning ? "предупреждение" : "исправен"}</span></>}
          {st?.attrs?.mode && <><span>Режим контроллера</span><span>{st.attrs.mode}</span></>}
          <span>Изменено</span><span>{fmt(st?.changed)}</span>
          <span>Источник</span><span className="mono">{node.driver} · {node.ref || Object.values(node.actions || {})[0]}</span>
          <span>Управление</span><span>{unlocked ? <span className="badge unlock">разрешено</span> : <span className="badge lock">заблокировано</span>}</span>
        </div>

        {!readOnlyKind(node.kind) && (
          <div className="section">
            <div className="row" style={{ justifyContent: "space-between", marginBottom: 12 }}>
              <h3 style={{ margin: 0 }}>Режим узла</h3>
              <ModeSwitch value={auto} disabled={!isOp} onChange={(v) => act.nodeMode(id, v)} />
            </div>
            <Controls node={node} st={st} disabled={cmdDisabled} />
            {why && <div className="hint">{why}</div>}
          </div>
        )}

        <MyAlias node={node} />

        {!readOnlyKind(node.kind) && isOp && <Schedules node={node} disabled={!isOp} />}

        {can(user, "admin") && <AdminDevice node={node} onClose={onClose} />}

        <div className="section">
          <h3>События узла</h3>
          {events.length === 0 && <div className="hint" style={{ marginTop: 0 }}>Нет записей</div>}
          {events.map((e) => (
            <div key={e.id} style={{ fontSize: 12, padding: "4px 0", borderBottom: "1px solid var(--border)" }}>
              <span className="muted mono">{fmt(e.ts)}</span> {e.username && <b>{e.username}</b>} {e.message}
            </div>
          ))}
        </div>
      </aside>
    </>
  );
}
