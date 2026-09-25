// Admin: device registry — add from controllers (HA / JetHub Zigbee / JetHub Modbus), hide, rename, delete, restore.
import React, { useEffect, useMemo, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";

const KINDS = [["light", "Свет"], ["relay", "Реле"], ["fan", "Вентилятор"], ["valve", "Клапан / радиатор"], ["vent", "Вентиляция"],
  ["cover", "Штора"], ["climate", "Кондиционер"], ["sensor", "Датчик"], ["select", "Выбор (скорость)"]];
const KIND_RU = Object.fromEntries(KINDS);

const ALARMS = [
  ["none", "без аварии"],
  ["off_crit", "критическая, если ВЫКЛ (пропало питание)"],
  ["off_warn", "предупреждение, если ВЫКЛ"],
  ["on_warn", "предупреждение, если ВКЛ"],
  ["below", "ниже значения"],
  ["above", "выше значения"],
];

function alarmSpec(kind, limit, name) {
  switch (kind) {
    case "off_crit": return { when: "off", severity: "critical", message: "Пропало питание / выключено" };
    case "off_warn": return { when: "off", severity: "warning", message: "Выключено" };
    case "on_warn": return { when: "on", severity: "warning", message: "Включено" };
    case "below": return { below: Number(limit), severity: "major", message: `Значение ниже ${limit}`, delay_sec: 300 };
    case "above": return { above: Number(limit), severity: "major", message: `Значение выше ${limit}`, delay_sec: 300 };
    default: return null;
  }
}

function AddWizard({ onDone }) {
  const { plant, toast } = useStore();
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const [loc, setLoc] = useState(locs[0]?.id);
  const location = locs.find((l) => l.id === loc);
  const [seg, setSeg] = useState("");
  const [zone, setZone] = useState("");
  const [sources, setSources] = useState([]);
  const [src, setSrc] = useState("");
  const [ents, setEnts] = useState(null);
  const [q, setQ] = useState("");
  const [pick, setPick] = useState(null);
  const [raw, setRaw] = useState("");
  const [name, setName] = useState("");
  const [kind, setKind] = useState("light");
  const [alarm, setAlarm] = useState("none");
  const [limit, setLimit] = useState("");
  const [runtime, setRuntime] = useState(true);
  const [busy, setBusy] = useState(false);

  useEffect(() => { api("/api/sources").then(setSources).catch((e) => toast(e.message, "error")); }, []);
  useEffect(() => { setSeg(location?.segments[0]?.full_id || ""); }, [loc]);
  useEffect(() => {
    setEnts(null); setPick(null);
    if (src) api(`/api/sources/${encodeURIComponent(src)}`).then(setEnts).catch((e) => { toast(e.message, "error"); setEnts([]); });
  }, [src]);

  const segment = location?.segments.find((s) => s.full_id === seg);
  const zones = [...new Set((segment?.nodes || []).map((n) => n.zone).filter(Boolean))];
  const source = sources.find((s) => s.driver === src);
  const list = useMemo(() => (ents || []).filter((e) =>
    !q || (e.name + " " + e.ref).toLowerCase().includes(q.toLowerCase())), [ents, q]);
  const groups = [...new Set(list.map((e) => e.group))];

  const choose = (e) => { setPick(e); setRaw(""); setName(e.name || e.ref); setKind(e.kind || "relay"); };
  const ref = raw ? `_raw/${raw}` : pick?.ref;

  const submit = async () => {
    setBusy(true);
    try {
      await api("/api/devices", { method: "POST", body: {
        segment: seg, zone, name, kind, driver: src, ref, alarm: alarmSpec(alarm, limit, name), runtime } });
      toast(`Добавлено: ${name}`);
      setPick(null); setRaw(""); setName("");
      onDone();
    } catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };

  return (
    <section className="card" style={{ display: "grid", gap: 14, marginBottom: 18 }}>
      <h2>Добавить устройство</h2>

      <div className="wiz-step"><b>1. Где</b>
        <div className="row">
          <select value={loc} onChange={(e) => setLoc(e.target.value)}>
            {locs.map((l) => <option key={l.id} value={l.id}>{l.floorName} · {l.name}</option>)}
          </select>
          <select value={seg} onChange={(e) => setSeg(e.target.value)}>
            {location?.segments.map((s) => <option key={s.full_id} value={s.full_id}>{s.name}</option>)}
          </select>
          <input list="wiz-zones" placeholder="Зона (необязательно)" value={zone} onChange={(e) => setZone(e.target.value)} />
          <datalist id="wiz-zones">{zones.map((z) => <option key={z} value={z} />)}</datalist>
        </div>
      </div>

      <div className="wiz-step"><b>2. Откуда</b>
        <div className="row">
          <select value={src} onChange={(e) => setSrc(e.target.value)}>
            <option value="">— выберите контроллер —</option>
            {sources.map((s) => <option key={s.driver} value={s.driver} disabled={!s.online}>{s.title}{s.online ? "" : " (нет связи)"}</option>)}
          </select>
          {ents && <input placeholder="Поиск по названию / ID" value={q} onChange={(e) => setQ(e.target.value)} style={{ minWidth: 240 }} />}
        </div>
        {source?.raw_relay && (
          <div className="row">
            <span className="muted">Modbus-реле на шине RS-485 этого JetHub по адресу:</span>
            <input type="number" min="1" max="247" placeholder="адрес" value={raw} style={{ width: 90 }}
              onChange={(e) => { setRaw(e.target.value); setPick(null); if (!name) setName(`Реле ${e.target.value}`); setKind("relay"); }} />
            <span className="hint" style={{ margin: 0 }}>реле должно уже иметь этот адрес (заводской — 1); мост начнёт его опрашивать</span>
          </div>
        )}
        {src && !ents && <div className="muted">Загружаю список устройств контроллера…</div>}
        {ents && (
          <div className="ent-list">
            {list.length === 0 && <div className="muted" style={{ padding: 10 }}>Ничего не найдено</div>}
            {groups.map((g) => (
              <div key={g}>
                <div className="ent-group">{g}</div>
                {list.filter((e) => e.group === g).slice(0, 300).map((e) => (
                  <button key={e.ref} className={"ent" + (pick?.ref === e.ref ? " sel" : "") + (e.used_by ? " used" : "")} onClick={() => choose(e)}>
                    <span className="ent-name">{e.name || e.ref}</span>
                    <span className="mono muted">{e.ref}</span>
                    <span className="ent-state">{e.state}</span>
                    {e.used_by && <span className="badge lock">уже в SCADA: {e.used_by}</span>}
                  </button>
                ))}
              </div>
            ))}
          </div>
        )}
      </div>

      {(pick || raw) && (
        <div className="wiz-step"><b>3. Как показывать</b>
          <div className="row">
            <input placeholder="Название" value={name} onChange={(e) => setName(e.target.value)} style={{ minWidth: 220 }} />
            <select value={kind} onChange={(e) => setKind(e.target.value)}>{KINDS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select>
            <select value={alarm} onChange={(e) => setAlarm(e.target.value)}>{ALARMS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select>
            {(alarm === "below" || alarm === "above") && <input type="number" placeholder="значение" value={limit} onChange={(e) => setLimit(e.target.value)} style={{ width: 90 }} />}
            <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={runtime} onChange={(e) => setRuntime(e.target.checked)} />учитывать наработку</label>
          </div>
          <div className="row">
            <button className="primary" disabled={busy || !name.trim() || !seg || !ref} onClick={submit}>{busy ? "Добавляю…" : "Добавить в SCADA"}</button>
            <span className="hint" style={{ margin: 0 }}>Появится сразу на схеме «{segment?.name}» и в боте. Управление — по правилам сегмента (блокировка, Авто/Ручной).</span>
          </div>
        </div>
      )}
    </section>
  );
}

export default function DevicesPage() {
  const { plant, toast, act } = useStore();
  const [data, setData] = useState(null);
  const [q, setQ] = useState("");
  const [showHidden, setShowHidden] = useState(true);
  const load = () => api("/api/devices").then(setData).catch((e) => toast(e.message, "error"));
  useEffect(() => { load(); }, [plant]);
  const locs = plant.floors.flatMap((f) => f.locations);
  const segName = (id) => locs.flatMap((l) => l.segments).find((s) => s.full_id === id)?.name || id;
  const locName = (id) => locs.find((l) => l.id === id)?.name || id;
  const nodes = (data?.nodes || []).filter((n) => (showHidden || !n.hidden) &&
    (!q || (n.name + " " + n.ref + " " + n.full_id).toLowerCase().includes(q.toLowerCase())));

  const restore = async (id) => {
    try { await api(`/api/devices/${encodeURIComponent(id)}/restore`, { method: "POST" }); toast("Восстановлено"); load(); }
    catch (e) { toast(e.message, "error"); }
  };

  return (
    <>
      <div className="page-head"><div><h1>Устройства</h1>
        <div className="subtitle">Добавление из контроллеров, скрытие, переименование, удаление. Расположение на схеме — кнопкой «Изменить расположение» в локации.</div></div></div>

      <AddWizard onDone={load} />

      <section className="card" style={{ padding: 0, overflow: "auto" }}>
        <div className="row" style={{ padding: 14 }}>
          <h2 style={{ marginRight: "auto" }}>Все устройства ({data?.nodes?.length ?? "…"})</h2>
          <input placeholder="Поиск" value={q} onChange={(e) => setQ(e.target.value)} />
          <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={showHidden} onChange={(e) => setShowHidden(e.target.checked)} />показывать скрытые</label>
        </div>
        <table>
          <thead><tr><th>Локация / сегмент</th><th>Название</th><th>Тип</th><th>Источник</th><th>Статус</th><th /></tr></thead>
          <tbody>
            {nodes.map((n) => (
              <tr key={n.full_id} style={n.hidden ? { opacity: 0.55 } : undefined}>
                <td>{locName(n.location)} · <span className="muted">{segName(n.segment)}{n.zone ? ` · ${n.zone}` : ""}</span></td>
                <td><b>{n.name}</b>{n.source === "user" && <span className="badge auto" style={{ marginLeft: 6 }}>добавлено</span>}</td>
                <td>{KIND_RU[n.kind] || n.kind}</td>
                <td className="mono muted">{n.driver} · {n.ref || "скрипты"}</td>
                <td>{n.hidden ? "скрыто" : "на схеме"}</td>
                <td className="row">
                  <button onClick={() => act.updateDevice(n.full_id, { name: n.name, zone: n.zone || "", hidden: !n.hidden }).then(load)}>{n.hidden ? "Показать" : "Скрыть"}</button>
                  <button onClick={async () => { const v = prompt("Новое название", n.name); if (v && v.trim()) { await act.updateDevice(n.full_id, { name: v.trim(), zone: n.zone || "" }); load(); } }}>Переименовать</button>
                  <button className="danger" onClick={async () => { if (confirm(`Удалить «${n.name}»? Историю можно будет восстановить.`) && await act.deleteDevice(n.full_id)) load(); }}>Удалить</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>

      {data?.deleted?.length > 0 && (
        <section className="card" style={{ marginTop: 18, padding: 0, overflow: "auto" }}>
          <div style={{ padding: 14 }}><h2>Удалённые</h2></div>
          <table>
            <thead><tr><th>Название</th><th>ID</th><th /></tr></thead>
            <tbody>
              {data.deleted.map((o) => (
                <tr key={o.full_id}><td>{o.name || o.full_id}</td><td className="mono muted">{o.full_id}</td>
                  <td><button onClick={() => restore(o.full_id)}>Восстановить</button></td></tr>
              ))}
            </tbody>
          </table>
        </section>
      )}
    </>
  );
}
