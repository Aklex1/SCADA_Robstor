// Personal interface: first-login wizard / "Мой интерфейс" (locations or devices, favorites),
// favorites bar, "Мои приборы" page. Stored per user (prefs), never affects other users.
import React, { useMemo, useState } from "react";
import { can, canSys, displayName, useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";
import SegmentPlan from "./SegmentPlan.jsx";
import NodeDrawer from "./NodeDrawer.jsx";

export function allLocations(plant) {
  return plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name, floorId: f.id })));
}

export function MyInterfaceModal({ onClose, first }) {
  const { user, plant, act } = useStore();
  const prefs = user.prefs || {};
  const locs = allLocations(plant);
  const isUser = user.role === "user";
  const [sel, setSel] = useState(() => new Set(prefs.locations?.length ? prefs.locations : locs.map((l) => l.id)));
  const [fav, setFav] = useState(() => new Set(prefs.favorites || []));
  const [devs, setDevs] = useState(() => new Set(prefs.devices || []));
  const [q, setQ] = useState("");

  const toggle = (set, setter, id) => { const n = new Set(set); n.has(id) ? n.delete(id) : n.add(id); setter(n); };
  // devices a user may pick, grouped by location · section (search applied)
  const groups = useMemo(() => locs.flatMap((l) => l.segments.map((s) => ({
    key: s.full_id, title: `${l.name} · ${s.name}`,
    nodes: (s.nodes || []).filter((n) => !n.hidden && n.kind !== "sensor" && n.kind !== "power" && canSys(user, n.system) &&
      (!q || (n.name + displayName(user, n)).toLowerCase().includes(q.toLowerCase()))),
  }))).filter((g) => g.nodes.length), [locs, q, user]);
  const setMany = (ids, on) => { const n = new Set(devs); ids.forEach((id) => (on ? n.add(id) : n.delete(id))); setDevs(n); };
  const allIds = groups.flatMap((g) => g.nodes.map((n) => n.full_id));
  const save = async () => {
    const ok = await act.savePrefs({ ...prefs, onboarded: true, locations: [...sel], favorites: [...fav].filter((id) => sel.has(id)), devices: [...devs] });
    if (ok) onClose();
  };

  return (
    <Modal title={first ? "Добро пожаловать! Настройте свой интерфейс" : "Мой интерфейс"} onClose={first ? () => {} : onClose} wide>
      {!isUser ? (
        <div style={{ display: "grid", gap: 10 }}>
          <div className="hint" style={{ marginTop: 0 }}>
            Отметьте локации, которыми вы управляете — они будут вкладками. ★ — избранное: показывается вверху сразу после входа.
            Потом всё можно поменять: меню «Мой интерфейс» (нажмите на своё имя справа вверху).
          </div>
          {plant.floors.map((f) => (
            <div key={f.id}>
              <div className="ent-group" style={{ position: "static", borderRadius: 8 }}>{f.name}</div>
              {f.locations.map((l) => (
                <label key={l.id} className="pick">
                  <input type="checkbox" checked={sel.has(l.id)} onChange={() => toggle(sel, setSel, l.id)} />
                  <span style={{ flex: 1 }}>{l.name}</span>
                  <button className={"ghost star" + (fav.has(l.id) ? " on" : "")} disabled={!sel.has(l.id)}
                    title="Избранное" onClick={(e) => { e.preventDefault(); toggle(fav, setFav, l.id); }}>{fav.has(l.id) ? "★" : "☆"}</button>
                </label>
              ))}
            </div>
          ))}
        </div>
      ) : (
        <div style={{ display: "grid", gap: 10 }}>
          <div className="hint" style={{ marginTop: 0 }}>
            Выберите приборы, которыми будете пользоваться — они появятся на странице «Мои приборы».
            Своё название прибору можно дать в его карточке (оно видно только вам).
          </div>
          <div className="row" style={{ gap: 8 }}>
            <input placeholder="Поиск" value={q} onChange={(e) => setQ(e.target.value)} style={{ flex: 1 }} />
            <button onClick={() => setMany(allIds, true)}>☑ Выбрать все{q ? " найденные" : ""}</button>
            <button onClick={() => setMany(allIds, false)}>Снять все</button>
          </div>
          <div className="pick-list" style={{ maxHeight: "55vh" }}>
            {groups.map((g) => {
              const ids = g.nodes.map((n) => n.full_id);
              const on = ids.filter((id) => devs.has(id)).length;
              return (
                <div key={g.key}>
                  <label className="ent-group pick-group">
                    <input type="checkbox" checked={on === ids.length} ref={(el) => { if (el) el.indeterminate = on > 0 && on < ids.length; }}
                      onChange={() => setMany(ids, on !== ids.length)} />
                    <span style={{ flex: 1 }}>{g.title}</span>
                    <span className="muted" style={{ fontSize: 12 }}>{on ? `${on} из ${ids.length}` : "отметить все"}</span>
                  </label>
                  {g.nodes.map((n) => (
                    <label key={n.full_id} className="pick">
                      <input type="checkbox" checked={devs.has(n.full_id)} onChange={() => toggle(devs, setDevs, n.full_id)} />
                      {displayName(user, n)}{n.zone ? <span className="muted"> · {n.zone}</span> : null}
                    </label>
                  ))}
                </div>
              );
            })}
          </div>
          <div className="muted" style={{ fontSize: 12 }}>выбрано: {devs.size}</div>
        </div>
      )}
      <div className="row" style={{ marginTop: 14 }}>
        <button className="primary" disabled={!isUser && sel.size === 0} onClick={save}>Сохранить</button>
        {!first && <button onClick={onClose}>Отмена</button>}
      </div>
    </Modal>
  );
}

// favorite locations: quick links on top of every page
export function FavoritesBar({ go, current }) {
  const { user, plant } = useStore();
  const fav = user?.prefs?.favorites || [];
  if (!fav.length || user.role === "user") return null;
  const locs = allLocations(plant);
  return (
    <div className="favbar" data-tour="favbar">
      <span className="muted">★</span>
      {fav.map((id) => locs.find((l) => l.id === id)).filter(Boolean).map((l) => (
        <button key={l.id} className={"fav" + (current === l.id ? " active" : "")} onClick={() => go(`${l.floorId}/${l.id}`)}>
          {l.name}<span className="muted"> · {l.floorName}</span>
        </button>
      ))}
    </div>
  );
}

// category of a device on «Мои приборы»: lamps, curtains, climate, ventilation, the rest
const CATEGORIES = [
  { id: "light", title: "Освещение", system: "lighting", test: (n) => n.system === "lighting" || n.kind === "light" },
  { id: "curtains", title: "Шторы", system: "curtains", test: (n) => n.system === "curtains" || n.kind === "cover" },
  { id: "climate", title: "Климат и отопление", system: "hvac", test: (n) => n.system === "heating" || n.system === "hvac" || n.kind === "climate" },
  { id: "vent", title: "Вентиляция", system: "ventilation", test: (n) => n.system === "ventilation" || ["fan", "vent", "preset"].includes(n.kind) },
  { id: "other", title: "Прочее", system: "", test: () => true },
];

// "Мои приборы" — chosen devices of a regular user, by category (lamps, curtains…), within a category by location
export function MyDevicesPage({ onEdit }) {
  const { user, nodes, plant } = useStore();
  const [sel, setSel] = useState(null);
  const locs = allLocations(plant);
  const sections = useMemo(() => {
    const mine = (user.prefs?.devices || []).map((id) => nodes[id]).filter(Boolean)
      .map((n) => ({ ...n, zone: locs.find((l) => l.id === n.location)?.name || "" }));
    const used = new Set();
    return CATEGORIES.map((c) => {
      const list = mine.filter((n) => !used.has(n.full_id) && c.test(n));
      list.forEach((n) => used.add(n.full_id));
      return { full_id: "_mine_" + c.id, name: c.title, system: c.system, nodes: list };
    }).filter((s) => s.nodes.length);
  }, [user.prefs, nodes, plant]);

  return (
    <>
      <div className="page-head">
        <div data-tour="mine"><h1>Мои приборы</h1><div className="subtitle">Нажмите на прибор, чтобы включить или выключить. Список меняется в «Мой интерфейс».</div></div>
        <button data-tour="pick" onClick={onEdit}>Выбрать приборы</button>
      </div>
      {sections.length ? sections.map((s) => (
        <section key={s.full_id} className="card" style={{ marginBottom: 14 }}>
          <h2 style={{ marginBottom: 8 }}>{s.name} <span className="muted" style={{ fontSize: 13, fontWeight: 400 }}>{s.nodes.length}</span></h2>
          <SegmentPlan segment={s} onSelect={setSel} selected={sel} />
        </section>
      )) : (
        <div className="card stub">Приборы не выбраны. <button className="primary" onClick={onEdit}>Выбрать</button></div>
      )}
      {sel && <NodeDrawer id={sel} onClose={() => setSel(null)} />}
    </>
  );
}

export function visibleLocations(user, floor) {
  const chosen = user?.prefs?.locations || [];
  if (!chosen.length || can(user, "admin")) return floor.locations;
  return floor.locations.filter((l) => chosen.includes(l.id));
}
