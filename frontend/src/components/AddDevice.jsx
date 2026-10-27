// «+ устройство» in a section (edit mode): a tree — controller first, then its devices (ready RS-485 relays of a
// converter, Zigbee / Home Assistant entities …). The chosen device goes into this section and zone.
import React, { useEffect, useMemo, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";

const KINDS = [["light", "Свет"], ["relay", "Реле"], ["fan", "Тепловентилятор / вентилятор"], ["valve", "Клапан / радиатор"], ["vent", "Вентиляция"],
  ["cover", "Штора"], ["climate", "Кондиционер"], ["sensor", "Датчик"], ["select", "Выбор (скорость)"]];

export default function AddDevice({ segment, onClose }) {
  const { toast } = useStore();
  const [sources, setSources] = useState(null);
  const [src, setSrc] = useState("");
  const [ents, setEnts] = useState(null);
  const [q, setQ] = useState("");
  const [pick, setPick] = useState(null);
  const [name, setName] = useState("");
  const [kind, setKind] = useState("relay");
  const [zone, setZone] = useState("");
  const [busy, setBusy] = useState(false);
  const zones = [...new Set((segment.nodes || []).map((n) => n.zone).filter(Boolean))];

  useEffect(() => { api("/api/sources").then((l) => setSources(l.filter((s) => s.browse))).catch((e) => { toast(e.message, "error"); setSources([]); }); }, []);
  useEffect(() => {
    setEnts(null); setPick(null); setQ("");
    if (src) api(`/api/sources/${encodeURIComponent(src)}`).then(setEnts).catch((e) => { toast(e.message, "error"); setEnts([]); });
  }, [src]);

  const list = useMemo(() => (ents || []).filter((e) => !q || (e.name + " " + e.ref).toLowerCase().includes(q.toLowerCase())), [ents, q]);
  const groups = [...new Set(list.map((e) => e.group || ""))];
  const source = sources?.find((s) => s.driver === src);
  const choose = (e) => { setPick(e); setName(e.name || e.ref); setKind(e.kind || "relay"); };

  const submit = async () => {
    setBusy(true);
    try {
      await api("/api/devices", { method: "POST", body: { segment: segment.full_id, zone: zone.trim(), name: name.trim(), kind, driver: src, ref: pick.ref } });
      toast(`Добавлено в «${segment.name}»: ${name.trim()}`);
      setPick(null); setName("");
      api(`/api/sources/${encodeURIComponent(src)}`).then(setEnts).catch(() => {});
    } catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };

  return (
    <Modal title={`Добавить устройство — ${segment.name}`} onClose={onClose} wide>
      <div className="add-tree">
        <div className="add-col">
          <div className="muted add-col-h">1. Контроллер</div>
          {!sources && <div className="muted">Загрузка…</div>}
          {sources?.map((s) => (
            <button key={s.driver} className={"ent" + (src === s.driver ? " sel" : "")} disabled={!s.online} onClick={() => setSrc(s.driver)}>
              <span className={"dot" + (s.online ? "" : " bad")} /> {s.title}{s.online ? "" : " (нет связи)"}
            </button>
          ))}
        </div>
        <div className="add-col">
          <div className="muted add-col-h">2. Устройство {source ? `· ${source.title}` : ""}</div>
          {!src && <div className="muted">Выберите контроллер слева</div>}
          {src && !ents && <div className="muted">Загружаю список устройств…</div>}
          {ents && <input placeholder="Поиск по названию / ID" value={q} onChange={(e) => setQ(e.target.value)} style={{ marginBottom: 6 }} />}
          {ents && list.length === 0 && <div className="muted">{ents.length ? "Ничего не найдено" : "У контроллера нет готовых устройств (для конвертера RS-485 — добавьте реле в «Контроллеры» → «RS-485 реле»)"}</div>}
          <div className="add-list">
            {groups.map((g) => (
              <div key={g}>
                {g && <div className="ent-group">{g}</div>}
                {list.filter((e) => (e.group || "") === g).slice(0, 300).map((e) => (
                  <button key={e.ref} className={"ent" + (pick?.ref === e.ref ? " sel" : "") + (e.used_by ? " used" : "")} disabled={!!e.used_by}
                    title={e.used_by ? `уже в SCADA: ${e.used_by}` : e.ref} onClick={() => choose(e)}>
                    <span>{e.name || e.ref}</span>
                    <span className="muted" style={{ fontSize: 11 }}>{e.used_by ? `✓ ${e.used_by}` : e.state}</span>
                  </button>
                ))}
              </div>
            ))}
          </div>
        </div>
      </div>
      {pick && (
        <div className="row" style={{ gap: 8, flexWrap: "wrap", marginTop: 12 }}>
          <b>3.</b>
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="Название" style={{ minWidth: 220 }} />
          <select value={kind} onChange={(e) => setKind(e.target.value)}>{KINDS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select>
          <input list="add-zones" placeholder="Зона, например «Переговорная»" value={zone} onChange={(e) => setZone(e.target.value)} style={{ width: 230 }} />
          <datalist id="add-zones">{zones.map((z) => <option key={z} value={z} />)}</datalist>
          <button className="primary" disabled={busy || !name.trim()} onClick={submit}>Добавить в «{segment.name}»</button>
        </div>
      )}
    </Modal>
  );
}

// Zones of a heating section without a «Отопление зоны» scenario (UI-built sections): pick the zone's temperature
// sensor and the setpoint → the scenario is created with all fans / valves of the zone (then follows the zone).
const isTemp = (n) => (n.kind === "sensor" && ((n.unit || "").includes("°") || (n.ref || "").includes("temperature") || /_t$/.test(n.id) || /температур/i.test(n.name))) || n.kind === "climate";

export function HeatZonesTodo({ segment, location }) {
  const { automations, nodes, toast } = useStore();
  const [pick, setPick] = useState({});
  const segNodes = (segment.nodes || []).filter((n) => !n.hidden);
  const zones = [...new Set(segNodes.filter((n) => (n.kind === "fan" || n.kind === "valve") && n.zone).map((n) => n.zone))];
  const covered = new Set();
  for (const a of automations.filter((x) => x.type === "heating_zone")) {
    for (const id of [a.inputs?.temp, ...Object.values(a.outputs || {}).flat()]) {
      const n = nodes[id];
      if (n && n.segment === segment.full_id && n.zone) covered.add(n.zone);
    }
  }
  const todo = zones.filter((z) => !covered.has(z));
  if (!todo.length) return null;
  const sensors = location.segments.flatMap((s) => (s.nodes || []).filter(isTemp).map((n) => ({ ...n, segName: s.name })));
  const setup = async (zone) => {
    const p = pick[zone] || {};
    const sensor = p.sensor || sensors.find((n) => n.zone === zone)?.full_id;
    try {
      await api("/api/heating-zones", { method: "POST", body: { segment: segment.full_id, zone, sensor, setpoint: Number(p.sp || 21) } });
      toast(`Зона «${zone}»: автоматика настроена`);
    } catch (e) { toast(e.message, "error"); }
  };
  return (
    <div className="zone-todo">
      {todo.map((z) => {
        const p = pick[z] || {};
        const def = sensors.find((n) => n.zone === z)?.full_id || "";
        return (
          <div key={z} className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <span>Зона <b>«{z}»</b>: автоматика не настроена.</span>
            {sensors.length ? <>
              <select value={p.sensor ?? def} onChange={(e) => setPick({ ...pick, [z]: { ...p, sensor: e.target.value } })}>
                <option value="">— датчик температуры —</option>
                {sensors.map((n) => <option key={n.full_id} value={n.full_id}>{n.name}{n.zone ? ` · ${n.zone}` : ""} ({n.segName})</option>)}
              </select>
              <label className="row" style={{ gap: 4 }}>уставка
                <input type="number" min={10} max={30} step={0.5} value={p.sp ?? 21} style={{ width: 70 }}
                  onChange={(e) => setPick({ ...pick, [z]: { ...p, sp: e.target.value } })} /> °C</label>
              <button className="primary" disabled={!(p.sensor ?? def)} onClick={() => setup(z)}>Включить автоматику</button>
            </> : <span className="muted">В локации нет датчика температуры: добавьте его в эту зону — «Изменить расположение» → «+ устройство» (Zigbee / Home Assistant).</span>}
          </div>
        );
      })}
    </div>
  );
}
