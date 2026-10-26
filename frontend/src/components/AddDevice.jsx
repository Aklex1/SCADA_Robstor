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
