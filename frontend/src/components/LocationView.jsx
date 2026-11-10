import React, { useCallback, useEffect, useRef, useState } from "react";
import { can, canSys, displayName, groupTargets, lightsToOff, useStore } from "../store.jsx";
import AddDevice, { HeatZonesTodo } from "./AddDevice.jsx";
import { api } from "../api.js";
import ModeSwitch, { aggregateMode } from "./ModeSwitch.jsx";
import SegmentPlan from "./SegmentPlan.jsx";
import WindowWall from "./WindowWall.jsx";
import RoomPlan from "./RoomPlan.jsx";
import ItpView from "./ItpView.jsx";
import NodeDrawer from "./NodeDrawer.jsx";
import { SectionDecor } from "./Decor.jsx";
import { AutomationCards, SegmentAutomationsModal, segmentAutomations, zoneSensors } from "./Automations.jsx";
import { isOnState } from "./Glyph.jsx";
import TempCharts, { hasTempSensors } from "./TempCharts.jsx";


const PRESETS = [["auto", "Авто"], ["compact", "Плотно"], ["rows", "Зоны строками"], ["columns", "Зоны в 2 колонки"]];

function controllable(seg) {
  return (seg.nodes || []).filter((n) => n.kind !== "sensor" && n.kind !== "power" && !n.hidden).map((n) => n.full_id);
}

// Drag & drop of devices inside a location (edit mode). The ghost follows the pointer;
// the drop target is found under the pointer via data-seg / data-zone / data-node.
function useDrag(onDrop) {
  const [dragging, setDragging] = useState(null);
  const [hover, setHover] = useState(null);
  const dropped = useRef(0);
  const hoverRef = useRef(null);

  const target = (x, y) => {
    const el = document.elementFromPoint(x, y)?.closest("[data-seg]");
    if (!el) return null;
    return { seg: el.dataset.seg, zone: el.dataset.zone || "", before: el.dataset.node || "" };
  };

  const start = useCallback((node, x, y) => {
    if (navigator.vibrate) try { navigator.vibrate(30); } catch {}
    setDragging({ id: node.full_id, name: node.name, seg: node.segment, x, y });
    const move = (e) => {
      e.preventDefault();
      setDragging((d) => d && { ...d, x: e.clientX, y: e.clientY });
      const t = target(e.clientX, e.clientY);
      hoverRef.current = t;
      setHover(t);
    };
    const end = (cancel) => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("keydown", key);
      const t = hoverRef.current;
      setDragging(null); setHover(null); hoverRef.current = null;
      dropped.current = Date.now();
      if (!cancel && t && t.before !== node.full_id) onDrop(node, t);
    };
    const up = () => end(false);
    const key = (e) => e.key === "Escape" && end(true);
    window.addEventListener("pointermove", move, { passive: false });
    window.addEventListener("pointerup", up);
    window.addEventListener("keydown", key);
  }, [onDrop]);

  return { dragging, hover, start, justDropped: () => Date.now() - dropped.current < 300 };
}

export default function LocationView({ location, extra }) {
  const { modes, control, states, drivers, user, act, layouts, toast, automations, nodes, plant } = useStore();
  const [sel, setSel] = useState(null);
  const [settingsFor, setSettingsFor] = useState(null);
  const [charts, setCharts] = useState(false);
  const [editing, setEditing] = useState(false);
  const [addTo, setAddTo] = useState(null); // section for «+ устройство»
  // segment (section) reorder in edit mode: drag the ⠿ handle onto another section, or ◀ ▶
  const [segDrag, setSegDrag] = useState(null);
  const [segOver, setSegOver] = useState(null);
  const moveSeg = async (id, dir) => {
    if (!dir) return;
    try { await api(`/api/structure/segment/${encodeURIComponent(id)}`, { method: "PUT", body: { dir } }); }
    catch (e) { toast(e.message, "error"); }
  };
  const dropSeg = (targetId) => {
    const ids = location.segments.map((x) => x.full_id);
    if (segDrag && targetId !== segDrag) moveSeg(segDrag, ids.indexOf(targetId) - ids.indexOf(segDrag));
    setSegDrag(null); setSegOver(null);
  };
  const isOp = can(user, "operator");
  const isAdmin = can(user, "admin");
  const allIds = location.segments.flatMap(controllable);
  const locMode = aggregateMode(allIds, modes);
  const drv = [...new Set(location.segments.flatMap((s) => (s.nodes || []).map((n) => n.driver)))];

  const onDrop = useCallback((node, t) => {
    const seg = location.segments.find((s) => s.full_id === t.seg);
    if (!seg) return;
    act.moveNode(node.full_id, t.seg, t.zone, t.before);
  }, [location, act, toast]);
  const drag = useDrag(onDrop);

  useEffect(() => { if (!isAdmin) setEditing(false); }, [isAdmin]);

  return (
    <>
      <div className="page-head">
        <div>
          <h1>{location.name}</h1>
          <div className="subtitle row" style={{ gap: 14 }}>
            {drv.map((d) => (
              <span key={d} className="row" style={{ gap: 6 }}><span className={"dot" + (drivers[d] ? "" : " bad")} />{plant.controllers?.[d] || d}</span>
            ))}
          </div>
        </div>
        <div className="row">
          {!editing && hasTempSensors(location) && <button onClick={() => setCharts(true)} title="Графики температуры за выбранный период">📈 Температура</button>}
          {isAdmin && (
            <button className={editing ? "primary" : ""} onClick={() => setEditing(!editing)}>
              {editing ? "Готово" : "Изменить расположение"}
            </button>
          )}
          {!editing && (() => {
            const off = lightsToOff(location.segments.flatMap((sg) => sg.nodes || []), { states, modes, control, user });
            return off.length > 0 && (
              <button className="ghost" title="Выключить все включённые лампы локации (кроме приборов в «Авто»)"
                onClick={() => confirm(`Выключить весь свет в «${location.name}» (${off.length})?`) && off.forEach((id) => act.command(id, "off"))}>
                ⏻ Выключить весь свет ({off.length})
              </button>
            );
          })()}
          {!editing && <>
            <span className="muted">Все узлы локации:</span>
            <ModeSwitch value={locMode} disabled={!isOp} onChange={(v) => {
              if (confirm(`Перевести ВСЕ узлы «${location.name}» в режим «${v ? "Авто" : "Ручной"}»?`)) act.locationMode(location.id, v);
            }} />
          </>}
        </div>
      </div>

      {editing && (
        <div className="edit-hint">
          Режим расположения: перетащите устройство мышью или удерживайте палец на планшете, затем перенесите
          в другую зону / сегмент или между устройствами. Нажмите на устройство — переименовать, скрыть или удалить.
          Для каждого сегмента выберите размер иконок и раскладку. Секцию целиком можно перетащить за значок ⠿ у заголовка на место другой секции (или кнопками ◀ ▶). Esc — отменить перетаскивание.
        </div>
      )}

      <div className="segments">
        {location.segments.map((seg, si) => {
          const ids = controllable(seg);
          const on = (seg.nodes || []).filter((n) => !n.hidden && isOnState(n.kind, states[n.full_id]?.value)).length;
          const unlocked = !!control[seg.full_id];
          const lay = layouts[seg.full_id] || { size: "m", preset: "auto" };
          const visible = (seg.nodes || []).filter((n) => !n.hidden).length;
          return (
            <section key={seg.full_id} className={"card" + (editing ? " card-edit" : "") + (segOver === seg.full_id && segDrag !== seg.full_id ? " seg-drop" : "") + (segDrag === seg.full_id ? " seg-dragging" : "")}
              onDragOver={editing && segDrag ? (e) => { e.preventDefault(); setSegOver(seg.full_id); } : undefined}
              onDragLeave={editing && segDrag ? () => setSegOver((o) => (o === seg.full_id ? null : o)) : undefined}
              onDrop={editing && segDrag ? (e) => { e.preventDefault(); dropSeg(seg.full_id); } : undefined}
              style={visible > 14 || (editing && seg.nodes?.length > 14) ? { gridColumn: "1 / -1" } : undefined}>
              {!editing && <SectionDecor index={si} />}
              <div className="seg-head">
                {editing && (
                  <span className="seg-grip" draggable title="Перетащите секцию на место другой"
                    onDragStart={(e) => { setSegDrag(seg.full_id); e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", seg.full_id);
                      const card = e.currentTarget.closest("section"); if (card) e.dataTransfer.setDragImage(card, 20, 20); }}
                    onDragEnd={() => { setSegDrag(null); setSegOver(null); }}>⠿</span>
                )}
                <h2>{seg.name}</h2>
                {!editing && segmentAutomations(automations, nodes, seg).length > 0 && <button onClick={() => setSettingsFor(seg.full_id)}>Настройки</button>}
                <span className="muted" style={{ fontSize: 12 }}>{visible} узл.{on ? ` · вкл: ${on}` : ""}</span>
                <span className="grow" />
                {editing ? (
                  <div className="row" style={{ gap: 6 }}>
                    {isAdmin && <button className="primary" onClick={() => setAddTo(seg)} title="Добавить устройство контроллера в этот раздел">+ устройство</button>}
                    <div className="am" title="Порядок секций">
                      <button onClick={() => moveSeg(seg.full_id, -1)} aria-label="Переместить раньше">◀</button>
                      <button onClick={() => moveSeg(seg.full_id, 1)} aria-label="Переместить дальше">▶</button>
                    </div>
                    <div className="am" title="Размер иконок">
                      {[["s", "S"], ["m", "M"], ["l", "L"]].map(([k, t]) => (
                        <button key={k} className={lay.size === k ? "sel-auto" : ""} onClick={() => act.setLayout(seg.full_id, { ...lay, size: k })}>{t}</button>
                      ))}
                    </div>
                    <select value={lay.preset} onChange={(e) => act.setLayout(seg.full_id, { ...lay, preset: e.target.value })} title="Раскладка">
                      {PRESETS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}
                    </select>
                  </div>
                ) : <>
                  {isAdmin ? (
                    <button className={"badge " + (unlocked ? "unlock" : "lock")} style={{ cursor: "pointer" }}
                      title="Разрешить / запретить управление из SCADA"
                      onClick={() => confirm(`${unlocked ? "Заблокировать" : "Разрешить"} управление «${seg.name}» из SCADA?`) && act.segmentControl(seg.full_id, !unlocked)}>
                      {unlocked ? "🔓 управление разрешено" : "🔒 только наблюдение"}
                    </button>
                  ) : (
                    <span className={"badge " + (unlocked ? "unlock" : "lock")}>{unlocked ? "управление" : "наблюдение"}</span>
                  )}
                  {!editing && (() => {
                    const ctx = { states, modes, control, user };
                    const on = groupTargets(seg.nodes || [], "on", ctx), off = groupTargets(seg.nodes || [], "off", ctx);
                    const cover = (seg.nodes || []).some((n) => n.kind === "cover");
                    const cmd = (n, want) => (n.kind === "cover" ? (want === "on" ? "open" : "close") : want);
                    const run = (ids, want) => ids.forEach((id) => act.command(id, cmd(nodes[id], want)));
                    return <>
                      {on.length > 0 && <button className="ghost small-btn" title={`Включить всё выключенное в «${seg.name}» (ручной режим)`}
                        onClick={() => (on.length < 6 || confirm(`${cover ? "Открыть" : "Включить"} ${on.length} устр. в «${seg.name}»?`)) && run(on, "on")}>
                        {cover ? "▲ открыть все" : "⏻ вкл все"} ({on.length})</button>}
                      {off.length > 0 && <button className="ghost small-btn" title={`Выключить всё включённое в «${seg.name}» (ручной режим)`}
                        onClick={() => run(off, "off")}>{cover ? "▼ закрыть все" : "⭘ выкл все"} ({off.length})</button>}
                    </>;
                  })()}
                  {ids.length > 0 && <ModeSwitch small value={aggregateMode(ids, modes)} disabled={!isOp || !canSys(user, seg.system)} onChange={(v) => act.segmentMode(seg.full_id, v)} />}
                </>}
              </div>
              {!editing && <AutomationCards segment={seg} />}
              {!editing && isAdmin && seg.system === "heating" && <HeatZonesTodo segment={seg} location={location} />}
              {settingsFor === seg.full_id && <SegmentAutomationsModal segment={seg} onClose={() => setSettingsFor(null)} />}
              {!editing && seg.plans?.length > 0 && (
                <div className="rp-row">
                  {seg.plans.map((pl) => (
                    // flex-grow = width/height: all plans of the row get the same height
                    <div key={pl.title} style={{ flex: `${(pl.view?.[2] || 16) / (pl.view?.[3] || 9)} 1 0`, minWidth: 240 }}>
                      <RoomPlan plan={pl} segment={seg} onSelect={setSel} selected={sel} />
                    </div>
                  ))}
                </div>
              )}
              {seg.view === "itp" && !editing ? <ItpView segment={seg} />
                : seg.view === "windows" && !editing
                ? <WindowWall segment={seg} onSelect={setSel} selected={sel} />
                : <SegmentPlan segment={editing ? seg : heatView(seg, automations, nodes)} onSelect={setSel} selected={sel} editing={editing} drag={editing ? drag : null} />}
              {!editing && isAdmin && <TrvZones segment={seg} />}
            </section>
          );
        })}
        {!editing && extra}
      </div>

      {!editing && (
        <div className="legend">
          <span><i style={{ borderColor: "var(--green)", background: "var(--green-bg)" }} />включено</span>
          <span><i style={{ borderColor: "var(--ring)", background: "var(--tile)" }} />выключено</span>
          <span><i style={{ borderColor: "var(--red)", borderStyle: "dashed" }} />нет связи</span>
          <span><i style={{ borderColor: "var(--blue)", background: "var(--blue)" }} />А — автомат</span>
          <span><i style={{ borderColor: "var(--orange)", background: "var(--orange)" }} />Р — ручной</span>
        </div>
      )}

      {addTo && <AddDevice segment={location.segments.find((x) => x.full_id === addTo.full_id) || addTo} onClose={() => setAddTo(null)} />}
      {drag.dragging && (
        <div className="drag-ghost" style={{ left: drag.dragging.x, top: drag.dragging.y }}>
          <span className="ghost-dot" />{drag.dragging.name}
        </div>
      )}

      {charts && <TempCharts location={location} onClose={() => setCharts(false)} />}
      {sel && <NodeDrawer id={sel} onClose={() => setSel(null)} />}
    </>
  );
}

// Heating section with «Отопление зоны» scenarios: the zone air sensors are on the scenario cards (temperature +
// setpoint, + the other sensors of that zone such as humidity), so the scheme shows only the heads / valves / fans — all in one block (their zone = the scenario
// they follow, chosen below the scheme). In «Изменить расположение» the zones are shown as they are.
const HEADS = "Термоголовки и клапаны";
function heatZones(seg, automations, nodes) {
  if (seg.system !== "heating" || seg.regulator) return []; // yaml regulators (the restaurant) keep their own layout
  return automations.filter((a) => a.type === "heating_zone" && nodes[a.inputs?.temp] &&
    [...(a.outputs?.valves || []), ...(a.outputs?.fan || []), a.inputs.temp].some((id) => nodes[id]?.segment === seg.full_id));
}
function heatView(seg, automations, nodes) {
  const list = heatZones(seg, automations, nodes);
  if (!list.length) return seg;
  const inputs = new Set(list.flatMap((a) => [a.inputs.temp, ...zoneSensors(a, nodes).map((n) => n.full_id)]));
  const outs = (seg.nodes || []).filter((n) => n.kind === "valve" || n.kind === "fan");
  const fans = outs.some((n) => n.kind === "fan"), valves = outs.some((n) => n.kind === "valve");
  const title = fans && !valves ? "Тепловентиляторы" : fans ? "Тепловентиляторы и клапаны" : HEADS;
  return { ...seg, nodes: (seg.nodes || []).filter((n) => !inputs.has(n.full_id))
    .map((n) => (n.kind === "valve" || n.kind === "fan" ? { ...n, zone: title } : n)) };
}

function TrvZones({ segment }) {
  const { automations, nodes, toast, user } = useStore();
  const list = heatZones(segment, automations, nodes);
  if (!list.length) return null;
  // zone of a scenario = the zone of its devices (else of its sensor)
  const zoneOf = (a) => [...(a.outputs?.valves || []), ...(a.outputs?.fan || [])].map((id) => nodes[id]?.zone).find(Boolean) || nodes[a.inputs.temp]?.zone || "";
  const opts = [];
  for (const a of list) { const z = zoneOf(a); if (z && !opts.some((o) => o.zone === z)) opts.push({ zone: z, a }); }
  const heads = (segment.nodes || []).filter((n) => (n.kind === "valve" || n.kind === "fan") && !n.hidden);
  const move = async (n, zone) => {
    try { await api("/api/devices/move", { method: "POST", body: { id: n.full_id, segment: segment.full_id, zone } }); toast(`«${displayName(user, n)}» → ${zone || "без зоны"}`); }
    catch (e) { toast(e.message, "error"); }
  };
  return (
    <div className="trv-zones">
      <span className="muted">В «Авто» держат уставку зоны:</span>
      {heads.map((n) => (
        <label key={n.full_id} className="row" style={{ gap: 4 }}>
          <b>{displayName(user, n)}</b>
          <select value={opts.some((o) => o.zone === n.zone) ? n.zone : ""} onChange={(e) => move(n, e.target.value)}>
            <option value="">— не регулируется —</option>
            {opts.map((o) => <option key={o.zone} value={o.zone}>{o.a.name}</option>)}
          </select>
        </label>
      ))}
    </div>
  );
}
