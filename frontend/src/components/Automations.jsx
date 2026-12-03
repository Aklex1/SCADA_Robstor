// Automation scenarios: location cards, generic editor (built from the type catalogue), admin page.
import React, { useEffect, useMemo, useRef, useState } from "react";
import { api, daysLabel, DAYS, PRESETS } from "../api.js";
import { can, canSys, coolBan, displayName, useStore } from "../store.jsx";
import ModeSwitch, { aggregateMode } from "./ModeSwitch.jsx";

const STREET = "_street";
const fmtT = (v) => (v == null ? "—" : `${Number(v).toFixed(1)}°`);
const outIds = (a) => Object.values(a.outputs || {}).flat();

// ---------------------------------------------------------------- small widgets

export function Modal({ title, onClose, children, wide }) {
  useEffect(() => {
    const k = (e) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", k);
    return () => window.removeEventListener("keydown", k);
  }, [onClose]);
  return (
    <>
      <div className="drawer-bg" onClick={onClose} />
      <div className="modal" role="dialog" aria-label={title} style={wide ? { width: "min(1100px, calc(100vw - 24px))" } : undefined}>
        <div className="row" style={{ justifyContent: "space-between", marginBottom: 12 }}>
          <h2>{title}</h2>
          <button className="ghost" onClick={onClose} aria-label="Закрыть">✕</button>
        </div>
        {children}
      </div>
    </>
  );
}

// −/+ with local value; saves once, 1 s after the last press (one journal entry per change).
export function Stepper({ value, onChange, step = 0.5, disabled, unit = "°" }) {
  const [v, setV] = useState(Number(value));
  const timer = useRef(null);
  const pending = timer.current != null;
  useEffect(() => { if (!pending) setV(Number(value)); }, [value, pending]);
  useEffect(() => () => clearTimeout(timer.current), []);
  const bump = (d) => {
    const nv = +(v + d).toFixed(1);
    setV(nv);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => { timer.current = null; if (nv !== Number(value)) onChange(nv); }, 1000);
  };
  return (
    <div className={"stepper" + (pending ? " pending" : "")}>
      <button disabled={disabled} onClick={() => bump(-step)} aria-label="Меньше">−</button>
      <b>{Number(v).toFixed(1)}{unit}</b>
      <button disabled={disabled} onClick={() => bump(step)} aria-label="Больше">+</button>
    </div>
  );
}

// ---------------------------------------------------------------- location cards

// battery of the zone's temperature sensor and of its thermostatic heads (attribute "battery", %)
const BATT_LOW = 20;
function batteryInfo(a, nodes, states) {
  const list = [];
  const sensor = a.inputs?.temp || a.inputs?.value;
  if (sensor && nodes[sensor]) list.push({ n: nodes[sensor], trv: false });
  for (const id of a.outputs?.valves || []) if (nodes[id]) list.push({ n: nodes[id], trv: (nodes[id].ref || "").includes("trv:") });
  return list.map((x) => ({ ...x, b: states[x.n.full_id]?.attrs?.battery })).filter((x) => typeof x.b === "number");
}

// other sensors in the zone of a heating scenario's temperature sensor (humidity…): shown on its card, not on the scheme
export function zoneSensors(a, nodes) {
  const t = nodes[a.inputs?.temp];
  if (!t?.zone) return [];
  return Object.values(nodes).filter((n) => n.segment === t.segment && n.zone === t.zone && n.kind === "sensor" && !n.hidden && n.full_id !== t.full_id);
}

function ZoneSensors({ a }) {
  const { nodes, states } = useStore();
  const list = zoneSensors(a, nodes).map((n) => {
    const v = Number(states[n.full_id]?.value);
    if (!Number.isFinite(v)) return null;
    const what = /влажн|humid/i.test(n.name + n.ref) ? "влажность" : n.name;
    return `${what} ${n.unit === "%" ? Math.round(v) : v.toFixed(1)}${n.unit === "%" ? " %" : n.unit ? " " + n.unit : ""}`;
  }).filter(Boolean);
  return list.length ? <span className="muted" style={{ fontSize: 12 }}>{list.join(" · ")}</span> : null;
}

function Battery({ a }) {
  const { nodes, states, user } = useStore();
  const list = batteryInfo(a, nodes, states).map((x) => ({ ...x, name: displayName(user, x.n) }));
  if (!list.length) return null;
  const low = list.filter((x) => x.b < BATT_LOW);
  return (
    <div className="batt">
      <span className="muted">🔋 {list.map((x) => `${x.trv ? x.name : "датчик"} ${Math.round(x.b)} %`).join(" · ")}</span>
      {low.map((x) => (
        <span key={x.n.full_id} className="batt-low">
          {x.trv ? `Зарядите аккумуляторы термоголовки «${x.name}» (${Math.round(x.b)} %)`
            : `Замените батарейку датчика температуры «${x.name}» (${Math.round(x.b)} %)`}
        </span>
      ))}
    </div>
  );
}

function Card({ a, td }) {
  const { user, modes, act, nodes, season } = useStore();
  const ban = a.type === "ac" ? (a.outputs?.climate || []).map((id) => coolBan(season, id)).find(Boolean) : null;
  const ids = outIds(a).filter((id) => nodes[id] && nodes[id].kind !== "sensor" && nodes[id].kind !== "power");
  const isOp = can(user, "operator") && ids.every((id) => canSys(user, nodes[id].system));
  const modeIds = a.type === "ac" ? (a.outputs.climate || [])
    : a.type === "vent_temp" ? (a.outputs.vent || [])
    : ids;
  const mode = aggregateMode(modeIds, modes);
  const st = a.status || {};
  const opParams = (td?.params || []).filter((p) => p.operator);
  const set = (k, v) => act.autoParams(a.id, { [k]: v });
  const warn = st.warning && !st.warning.startsWith("вентилятор — через") && !st.warning.startsWith("переключение через");
  const level = a.type === "steps" ? (a.params.levels || []).map((l) => `${l.option} ≤ ${l.at}°`).join(" · ") : null;

  return (
    <div className={"reg-zone heat" + (warn ? " warn" : "") + (a.enabled ? "" : " off")}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <b>{a.name}</b>
        <span className="big-t" title={nodes[a.inputs.temp || a.inputs.value || a.inputs.lux]?.name || (a.inputs.temp === STREET ? "T улицы" : "")}>
          {a.type === "lighting" ? (st.value != null ? `${Math.round(st.value)} лк` : "") : fmtT(st.value)}
        </span>
      </div>
      {opParams.map((p) => p.kind === "number" ? (
        <div key={p.key} className="row" style={{ justifyContent: "space-between" }}>
          <span className="muted">{p.key === "setpoint" ? "Уставка" : p.title}</span>
          <Stepper value={a.params[p.key] ?? p.default} step={p.step || 0.5} unit={p.unit === "°C" || p.key === "setpoint" ? "°" : ""}
            disabled={!isOp} onChange={(v) => set(p.key, v)} />
        </div>
      ) : p.kind === "bool" ? (
        <label key={p.key} className="row toggle-row" style={{ justifyContent: "space-between", gap: 10 }} title={p.hint || ""}>
          <span className="muted">{p.title}</span>
          <input type="checkbox" className="toggle" checked={!!(a.params[p.key] ?? p.default)} disabled={!isOp}
            onChange={(e) => set(p.key, e.target.checked)} />
        </label>
      ) : p.kind === "select" ? (
        <div key={p.key} className="row" style={{ justifyContent: "space-between" }}>
          <span className="muted">{p.title}</span>
          <select value={a.params[p.key] ?? p.default} disabled={!isOp} onChange={(e) => set(p.key, e.target.value)}>
            {p.options.map((o) => <option key={o.value} value={o.value}>{o.title}</option>)}
          </select>
        </div>
      ) : null)}
      {level && <div className="muted" style={{ fontSize: 12 }}>{level}</div>}
      {a.window?.days ? <div className="muted" style={{ fontSize: 12 }}>График: {daysLabel(a.window.days)} · {a.window.from}–{a.window.to}</div> : null}
      <div className="row" style={{ justifyContent: "space-between" }}>
        <ModeSwitch small value={mode} disabled={!isOp || !modeIds.length} onChange={(v) => act.groupMode(modeIds, v, `сценарий «${a.name}»`)} />
        <span className="muted" style={{ textAlign: "right" }}>{a.enabled ? (st.action || "—") : "сценарий выключен"}</span>
      </div>
      {st.warning && <span className="muted" style={{ fontSize: 12 }}>{st.warning}</span>}
      {ban && <span className={"ac-ban" + (ban.active ? " on" : "")}>{ban.text}</span>}
      {a.type === "heating_zone" && <ZoneSensors a={a} />}
      {(a.type === "heating_zone" || a.type === "ac") && <Battery a={a} />}
    </div>
  );
}

// scenarios whose (first) output device lives in this segment
export function segmentAutomations(automations, nodes, segment) {
  return automations.filter((a) => {
    const first = outIds(a).find((id) => nodes[id]);
    return first && nodes[first].segment === segment.full_id;
  });
}

export function AutomationCards({ segment }) {
  const { automations, autoTypes, nodes } = useStore();
  const list = segmentAutomations(automations, nodes, segment);
  if (!list.length) return null;
  return (
    <div className="reg">
      <div className="reg-zones">
        {list.map((a) => <Card key={a.id} a={a} td={autoTypes.find((t) => t.type === a.type)} />)}
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- pickers

function useNodeOptions(kinds) {
  const { plant, nodes } = useStore();
  return useMemo(() => {
    const out = [];
    if (kinds.includes("street")) out.push({ id: STREET, label: "T улицы (ОВЕН)", group: "Общие" });
    for (const f of plant.floors) for (const l of f.locations) for (const s of l.segments)
      for (const n of s.nodes || []) if (kinds.includes(n.kind))
        out.push({ id: n.full_id, label: n.name + (n.zone ? ` (${n.zone})` : "") + (n.hidden ? " · скрыт" : ""), group: `${l.name} / ${s.name}`, loc: l.id });
    return out;
  }, [plant, nodes, kinds.join()]);
}

function SinglePicker({ role, value, onChange, disabled }) {
  const opts = useNodeOptions(role.kinds);
  const groups = [...new Set(opts.map((o) => o.group))];
  return (
    <select value={value || ""} disabled={disabled} onChange={(e) => onChange(e.target.value)} style={{ minWidth: 260 }}>
      <option value="">{role.optional ? "— не используется —" : "— выберите —"}</option>
      {groups.map((g) => <optgroup key={g} label={g}>{opts.filter((o) => o.group === g).map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}</optgroup>)}
    </select>
  );
}

function MultiPicker({ role, value, onChange, disabled, location }) {
  const opts = useNodeOptions(role.kinds);
  const [q, setQ] = useState("");
  const [all, setAll] = useState(false);
  const sel = new Set(value || []);
  const shown = opts.filter((o) => (all || !location || o.loc === location || sel.has(o.id)) &&
    (!q || (o.label + o.group).toLowerCase().includes(q.toLowerCase())));
  const groups = [...new Set(shown.map((o) => o.group))];
  return (
    <div style={{ display: "grid", gap: 6 }}>
      <div className="row">
        <input placeholder="Поиск" value={q} onChange={(e) => setQ(e.target.value)} />
        <label className="row" style={{ gap: 6, fontSize: 12 }}><input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />все локации</label>
        <span className="muted" style={{ fontSize: 12 }}>выбрано: {sel.size}</span>
      </div>
      <div className="pick-list">
        {groups.map((g) => (
          <div key={g}>
            <div className="ent-group">{g}</div>
            {shown.filter((o) => o.group === g).map((o) => (
              <label key={o.id} className="pick">
                <input type="checkbox" disabled={disabled} checked={sel.has(o.id)}
                  onChange={(e) => onChange(e.target.checked ? [...sel, o.id] : [...sel].filter((x) => x !== o.id))} />
                {o.label}
              </label>
            ))}
          </div>
        ))}
        {!shown.length && <div className="muted" style={{ padding: 8 }}>Нет подходящих устройств</div>}
      </div>
    </div>
  );
}

function LevelsEditor({ value, onChange, disabled }) {
  const rows = Array.isArray(value) ? value : [];
  const set = (i, k, v) => onChange(rows.map((r, j) => (j === i ? { ...r, [k]: v } : r)));
  return (
    <div style={{ display: "grid", gap: 6 }}>
      {rows.map((r, i) => (
        <div key={i} className="row">
          <span className="muted" style={{ width: 70 }}>ступень {i + 1}</span>
          <input value={r.option} disabled={disabled} style={{ width: 110 }} onChange={(e) => set(i, "option", e.target.value)} placeholder="значение" />
          <span className="muted">при T ≤</span>
          <input type="number" step="0.5" value={r.at} disabled={disabled} style={{ width: 80 }} onChange={(e) => set(i, "at", Number(e.target.value))} />
          <span className="muted">°C</span>
          {!disabled && <button className="ghost" onClick={() => onChange(rows.filter((_, j) => j !== i))}>✕</button>}
        </div>
      ))}
      {!disabled && <button style={{ justifySelf: "start" }} onClick={() => onChange([...rows, { option: "", at: (rows.at(-1)?.at ?? 0) - 5 }])}>+ ступень</button>}
    </div>
  );
}

// ---------------------------------------------------------------- editor

export function AutomationEditor({ initial, onClose }) {
  const { autoTypes, plant, nodes, toast, user } = useStore();
  const isAdmin = can(user, "admin");
  const [a, setA] = useState(() => JSON.parse(JSON.stringify(initial)));
  const [busy, setBusy] = useState(false);
  const td = autoTypes.find((t) => t.type === a.type);
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const set = (k, v) => setA({ ...a, [k]: v });
  const setIn = (role, v) => setA({ ...a, inputs: { ...a.inputs, [role]: v } });
  const setOut = (role, v) => setA({ ...a, outputs: { ...a.outputs, [role]: v } });
  const setP = (k, v) => setA({ ...a, params: { ...a.params, [k]: v } });
  const win = a.window && a.window.days ? a.window : null;
  const ids = outIds(a).filter((id) => nodes[id] && nodes[id].kind !== "sensor" && nodes[id].kind !== "power");
  const canOpEdit = !isAdmin && !!a.id && can(user, "operator") && ids.every((id) => canSys(user, nodes[id].system));
  const canEditWin = isAdmin || canOpEdit;

  const save = async () => {
    setBusy(true);
    try {
      if (isAdmin) {
        const body = { ...a, params: Object.fromEntries(Object.entries(a.params || {})) };
        await api(a.id ? `/api/automations/${a.id}` : "/api/automations", { method: a.id ? "PUT" : "POST", body });
        toast("Сценарий сохранён");
      } else if (canOpEdit) {
        const opPatch = {};
        for (const p of (td?.params || [])) {
          if (p.operator && a.params?.[p.key] !== initial.params?.[p.key]) opPatch[p.key] = a.params?.[p.key];
        }
        if (Object.keys(opPatch).length) {
          await api(`/api/automations/${a.id}/params`, { method: "PATCH", body: opPatch });
        }
        if (JSON.stringify(a.window || null) !== JSON.stringify(initial.window || null)) {
          await api(`/api/automations/${a.id}/window`, { method: "PUT", body: { window: a.window || null } });
        }
        toast("Настройки сохранены");
      }
      onClose();
    } catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };
  const del = async () => {
    if (!confirm(`Удалить сценарий «${a.name}»? Устройства останутся в текущем состоянии.`)) return;
    try { await api(`/api/automations/${a.id}`, { method: "DELETE" }); toast("Удалено"); onClose(); }
    catch (e) { toast(e.message, "error"); }
  };

  if (!td) return <div className="muted">Неизвестный тип сценария</div>;
  const d = !isAdmin;
  return (
    <div className="auto-editor">
      <div className="hint" style={{ marginTop: 0 }}>{td.description}</div>

      <div className="form-grid">
        <label>Название<input value={a.name} disabled={d} onChange={(e) => set("name", e.target.value)} /></label>
        <label>Локация
          <select value={a.location} disabled={d} onChange={(e) => set("location", e.target.value)}>
            {locs.map((l) => <option key={l.id} value={l.id}>{l.floorName} · {l.name}</option>)}
          </select>
        </label>
        <label className="row" style={{ gap: 8, alignSelf: "end" }}>
          <input type="checkbox" checked={!!a.enabled} disabled={d} onChange={(e) => set("enabled", e.target.checked)} />сценарий включён
        </label>
      </div>

      <h3>Входы</h3>
      {(td.inputs || []).map((r) => (
        <div key={r.role} className="row"><span className="field-title">{r.title}</span>
          <SinglePicker role={r} value={a.inputs?.[r.role]} disabled={d} onChange={(v) => setIn(r.role, v)} />
        </div>
      ))}

      <h3>Управляемые устройства</h3>
      {(td.outputs || []).map((r) => (
        <div key={r.role} style={{ display: "grid", gap: 6, marginBottom: 8 }}>
          <span className="field-title">{r.title}{r.optional ? " (необязательно)" : ""}</span>
          {r.multi
            ? <MultiPicker role={r} value={a.outputs?.[r.role]} disabled={d} location={a.location} onChange={(v) => setOut(r.role, v)} />
            : <SinglePicker role={r} value={a.outputs?.[r.role]?.[0]} disabled={d} onChange={(v) => setOut(r.role, v ? [v] : [])} />}
        </div>
      ))}

      <h3>Параметры</h3>
      <div className="form-grid">
        {(td.params || []).map((p) => {
          const pDis = !isAdmin && !(canOpEdit && p.operator);
          return (
          <label key={p.key} style={p.kind === "levels" ? { gridColumn: "1 / -1" } : undefined}>
            {p.title}{p.unit ? `, ${p.unit}` : ""}
            {p.kind === "number" && <input type="number" step={p.step || 0.1} value={a.params?.[p.key] ?? p.default}
              disabled={pDis} onChange={(e) => setP(p.key, e.target.value === "" ? p.default : Number(e.target.value))} />}
            {p.kind === "text" && <input value={a.params?.[p.key] ?? p.default} disabled={d} onChange={(e) => setP(p.key, e.target.value)} />}
            {p.kind === "bool" && <input type="checkbox" className="toggle" checked={!!(a.params?.[p.key] ?? p.default)}
              disabled={pDis} onChange={(e) => setP(p.key, e.target.checked)} />}
            {p.kind === "select" && (
              <select value={a.params?.[p.key] ?? p.default} disabled={pDis} onChange={(e) => setP(p.key, e.target.value)}>
                {p.options.map((o) => <option key={o.value} value={o.value}>{o.title}</option>)}
              </select>)}
            {p.kind === "levels" && <LevelsEditor value={a.params?.[p.key] ?? p.default} disabled={d} onChange={(v) => setP(p.key, v)} />}
            {p.hint && <span className="muted" style={{ fontSize: 11 }}>{p.hint}</span>}
          </label>
          );
        })}
      </div>

      <h3>Окно работы (график)</h3>
      <label className="row" style={{ gap: 8 }}>
        <input type="checkbox" checked={!!win} disabled={!canEditWin}
          onChange={(e) => set("window", e.target.checked ? { days: 127, from: "08:00", to: "22:00" } : null)} />
        работать только по расписанию (вне окна / ночью устройства сценария выключаются)
      </label>
      {win && (
        <div style={{ display: "grid", gap: 8 }}>
          <div className="daypick">
            {Object.entries(PRESETS).map(([k, v]) => <button key={k} className={win.days === v ? "sel" : ""} disabled={!canEditWin} onClick={() => set("window", { ...win, days: v })}>{k}</button>)}
            {DAYS.map((dd, i) => <button key={dd} className={win.days & (1 << i) ? "sel" : ""} disabled={!canEditWin} onClick={() => set("window", { ...win, days: win.days ^ (1 << i) })}>{dd}</button>)}
          </div>
          <div className="row">
            <span className="muted">с</span><input type="time" value={win.from} disabled={!canEditWin} onChange={(e) => set("window", { ...win, from: e.target.value })} />
            <span className="muted">до</span><input type="time" value={win.to} disabled={!canEditWin} onChange={(e) => set("window", { ...win, to: e.target.value })} />
          </div>
        </div>
      )}

      <div className="row" style={{ marginTop: 14 }}>
        {canEditWin && <button className="primary" disabled={busy} onClick={save}>{busy ? "Сохраняю…" : "Сохранить"}</button>}
        <button onClick={onClose}>{canEditWin ? "Отмена" : "Закрыть"}</button>
        <span className="grow" style={{ flex: 1 }} />
        {isAdmin && a.id && <button className="danger" onClick={del}>Удалить сценарий</button>}
      </div>
      <div className="hint">Сценарий управляет только устройствами в режиме «Авто» и в сегментах с разрешённым управлением. Одно устройство может входить только в один включённый сценарий.</div>
    </div>
  );
}

// ---------------------------------------------------------------- segment "Настройки" modal

export function SegmentAutomationsModal({ segment, onClose }) {
  const { automations, nodes } = useStore();
  const list = segmentAutomations(automations, nodes, segment);
  const [edit, setEdit] = useState(list[0]?.id ?? null);
  const cur = list.find((a) => a.id === edit);
  return (
    <Modal title={`${segment.name} — сценарии автоматизации`} onClose={onClose} wide>
      {list.length > 1 && (
        <div className="daypick" style={{ marginBottom: 12 }}>
          {list.map((a) => <button key={a.id} className={a.id === edit ? "sel" : ""} onClick={() => setEdit(a.id)}>{a.name}</button>)}
        </div>
      )}
      {cur ? <AutomationEditor key={cur.id} initial={cur} onClose={onClose} /> : <div className="muted">В этом сегменте нет сценариев. Создайте их в разделе «Автоматизация».</div>}
    </Modal>
  );
}

// ---------------------------------------------------------------- admin page

export function AutomationsPage() {
  const { automations, autoTypes, plant, nodes, user } = useStore();
  const [edit, setEdit] = useState(null);
  const [newType, setNewType] = useState("");
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const typeTitle = (t) => autoTypes.find((x) => x.type === t)?.title || t;
  const nodeName = (id) => (id === STREET ? "T улицы" : nodes[id]?.name || `${id} (удалено)`);

  const create = () => {
    const td = autoTypes.find((t) => t.type === newType);
    if (!td) return;
    setEdit({ id: 0, type: td.type, name: "", location: locs[0]?.id, enabled: false, inputs: {}, outputs: {},
      window: td.type === "vent_temp" ? { days: 127, from: "08:00", to: "22:00" } : null,
      params: Object.fromEntries((td.params || []).map((p) => [p.key, p.default])) });
  };

  return (
    <>
      <div className="page-head">
        <div><h1>Автоматизация</h1>
          <div className="subtitle">Сценарии: датчики → условия → устройства. Работают только для устройств в режиме «Авто».</div></div>
        {can(user, "admin") && (
          <div className="row">
            <select value={newType} onChange={(e) => setNewType(e.target.value)}>
              <option value="">— тип нового сценария —</option>
              {autoTypes.map((t) => <option key={t.type} value={t.type}>{t.title}</option>)}
            </select>
            <button className="primary" disabled={!newType} onClick={create}>+ Создать</button>
          </div>
        )}
      </div>

      {locs.map((l) => {
        const list = automations.filter((a) => a.location === l.id);
        if (!list.length) return null;
        return (
          <section key={l.id} className="card" style={{ marginBottom: 16, padding: 0, overflow: "auto" }}>
            <div style={{ padding: "12px 14px" }}><h2>{l.floorName} · {l.name}</h2></div>
            <table>
              <thead><tr><th>Сценарий</th><th>Тип</th><th>Датчик</th><th>Устройства</th><th>Сейчас</th><th /></tr></thead>
              <tbody>
                {list.map((a) => (
                  <tr key={a.id} style={a.enabled ? undefined : { opacity: 0.55 }}>
                    <td><b>{a.name}</b>{!a.enabled && <span className="badge lock" style={{ marginLeft: 6 }}>выключен</span>}
                      {a.window?.days ? <div className="muted" style={{ fontSize: 12 }}>окно {a.window.from}–{a.window.to}</div> : null}</td>
                    <td className="muted">{typeTitle(a.type)}</td>
                    <td>{Object.values(a.inputs || {}).map(nodeName).join(", ")} <b>{a.status?.value != null ? `${a.status.value.toFixed(1)}` : ""}</b></td>
                    <td className="muted" style={{ maxWidth: 320 }}>{outIds(a).map(nodeName).join(", ")}</td>
                    <td>{a.status?.action}{a.status?.warning && <div className="muted" style={{ fontSize: 12 }}>{a.status.warning}</div>}</td>
                    <td><button onClick={() => setEdit(a)}>{can(user, "admin") ? "Изменить" : "Открыть"}</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
        );
      })}
      {!automations.length && <div className="card stub">Сценариев пока нет</div>}

      {edit && (
        <Modal title={edit.id ? `Сценарий «${edit.name}»` : `Новый сценарий — ${typeTitle(edit.type)}`} onClose={() => setEdit(null)} wide>
          <AutomationEditor initial={edit} onClose={() => setEdit(null)} />
        </Modal>
      )}
    </>
  );
}
