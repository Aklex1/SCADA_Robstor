// Admin: building structure — floors → locations → segments (add / rename / move / reorder / delete empty).
import React, { useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";

function useOps() {
  const { toast } = useStore();
  const call = async (method, path, body, ok) => {
    try { await api(path, { method, body }); if (ok) toast(ok); return true; }
    catch (e) { toast(e.message, "error"); return false; }
  };
  return {
    add: (body) => call("POST", "/api/structure", body, "Добавлено"),
    update: (kind, id, body) => call("PUT", `/api/structure/${kind}/${encodeURIComponent(id)}`, body),
    del: (kind, id) => call("DELETE", `/api/structure/${kind}/${encodeURIComponent(id)}`, undefined, "Удалено"),
  };
}

function Ctl({ kind, item, first, last, extra }) {
  const ops = useOps();
  const rename = () => {
    const v = prompt("Новое название", item.name);
    if (v && v.trim() && v.trim() !== item.name) ops.update(kind, kind === "segment" ? item.full_id : item.id, { name: v.trim() });
  };
  const id = kind === "segment" ? item.full_id : item.id;
  return (
    <span className="row" style={{ gap: 4 }}>
      {extra}
      <button className="ghost" title="Выше" disabled={first} onClick={() => ops.update(kind, id, { dir: -1 })}>▲</button>
      <button className="ghost" title="Ниже" disabled={last} onClick={() => ops.update(kind, id, { dir: 1 })}>▼</button>
      <button onClick={rename}>Переименовать</button>
      <button className="danger" onClick={() => confirm(`Удалить «${item.name}»? Удалить можно только пустой элемент.`) && ops.del(kind, id)}>Удалить</button>
    </span>
  );
}

function AddInline({ label, onAdd, withSystem, systems }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [sys, setSys] = useState("lighting");
  if (!open) return <button className="ghost add-btn" onClick={() => setOpen(true)}>+ {label}</button>;
  return (
    <span className="row" style={{ gap: 6 }}>
      <input autoFocus placeholder="Название" value={name} onChange={(e) => setName(e.target.value)}
        onKeyDown={(e) => e.key === "Enter" && name.trim() && onAdd(name.trim(), sys).then((ok) => ok && (setOpen(false), setName("")))} />
      {withSystem && <select value={sys} onChange={(e) => setSys(e.target.value)}>{Object.entries(systems).map(([k, v]) => <option key={k} value={k}>{v}</option>)}</select>}
      <button className="primary" disabled={!name.trim()} onClick={() => onAdd(name.trim(), sys).then((ok) => ok && (setOpen(false), setName("")))}>Добавить</button>
      <button onClick={() => setOpen(false)}>Отмена</button>
    </span>
  );
}

export default function StructurePage() {
  const { plant } = useStore();
  const ops = useOps();
  const systems = plant.systems || {};
  const floors = plant.floors;
  const count = (l) => l.segments.reduce((a, s) => a + (s.nodes?.length || 0), 0);

  return (
    <>
      <div className="page-head">
        <div><h1>Структура</h1>
          <div className="subtitle">Этажи → локации (вкладки) → сегменты (карточки на схеме). Устройства добавляются в сегменты в разделе «Устройства».</div></div>
        <AddInline label="Этаж" onAdd={(name) => ops.add({ kind: "floor", name })} />
      </div>

      {floors.map((f, fi) => (
        <section key={f.id} className="card struct-floor">
          <div className="struct-row">
            <h2>{f.name}</h2><span className="muted mono">{f.id}</span>
            <span className="grow" style={{ flex: 1 }} />
            <Ctl kind="floor" item={f} first={fi === 0} last={fi === floors.length - 1} />
          </div>

          {f.locations.map((l, li) => (
            <div key={l.id} className="struct-loc">
              <div className="struct-row">
                <b>{l.name}</b><span className="muted" style={{ fontSize: 12 }}>{l.segments.length} сегм. · {count(l)} устр.</span>
                <span className="grow" style={{ flex: 1 }} />
                <Ctl kind="location" item={l} first={li === 0} last={li === f.locations.length - 1} extra={
                  floors.length > 1 && (
                    <select value={f.id} title="Перенести на этаж" onChange={(e) => ops.update("location", l.id, { parent: e.target.value })}>
                      {floors.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
                    </select>
                  )} />
              </div>
              {l.segments.map((s, si) => (
                <div key={s.full_id} className="struct-seg">
                  <span>{s.name}</span>
                  <span className="muted" style={{ fontSize: 12 }}>{s.nodes?.length || 0} устр.</span>
                  <span className="grow" style={{ flex: 1 }} />
                  <Ctl kind="segment" item={s} first={si === 0} last={si === l.segments.length - 1} extra={
                    <select value={s.system} title="Система" onChange={(e) => ops.update("segment", s.full_id, { system: e.target.value })}>
                      {Object.entries(systems).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
                    </select>} />
                </div>
              ))}
              <div className="struct-seg add">
                <AddInline label="Сегмент" withSystem systems={systems} onAdd={(name, system) => ops.add({ kind: "segment", parent: l.id, name, system })} />
              </div>
            </div>
          ))}
          <div className="struct-loc add">
            <AddInline label="Локация" onAdd={(name) => ops.add({ kind: "location", parent: f.id, name })} />
          </div>
        </section>
      ))}
      <div className="hint">
        Удалить можно только пустой элемент: сначала перенесите устройства (в «Изменить расположение» или «Устройства») или удалите их.
        Новые сегменты создаются с «только наблюдение» — управление разрешает администратор на схеме.
      </div>
    </>
  );
}
