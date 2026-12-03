// Schematic SVG of one segment: zones as rooms, devices as round tiles.
// Drawn 1:1 in CSS pixels (viewBox = measured width). Layout presets and icon size
// come from the segment layout (admin, "Изменить расположение").
// In edit mode tiles can be dragged (mouse: press+move, touch: long press).
import React, { useLayoutEffect, useRef, useState } from "react";
import Glyph, { isOnState, isTrv, nodeIcon, readOnlyKind, stateRU, trvRange } from "./Glyph.jsx";
import { can, canSys, displayName, useStore } from "../store.jsx";

const GAP = 12;
const PAD = 14;
const SIZES = { s: 22, m: 30, l: 38 };

function metrics(width, size, preset) {
  const mobile = width < 560;
  const R = (SIZES[size] || SIZES.m) + (mobile ? 4 : 0);
  const compact = preset === "compact";
  const SX = Math.round(R * 2 + (compact ? 22 : 40));
  const SY = Math.round(R * 2 + (compact ? 44 : 56));
  return { R, SX, SY, mobile, compact };
}

function shortName(s, max) {
  return s.length > max ? s.slice(0, Math.max(1, max - 1)) + "…" : s;
}

// Zones -> rectangles. Tiles inside a zone are spread evenly over its width
// (no ragged right edge); zone heights in one row are equalized.
function layoutZones(zones, W, m, preset) {
  const inner = (w) => w - PAD * 2;
  // title and big temperature share the header row; if the zone is too narrow the
  // temperature goes to its own line under the title (no overlap)
  const titleW = (z) => (z.name ? z.name.length * 8.6 : 0);
  const stacked = (z, w) => z.temp && titleW(z) + 120 + PAD * 2 > w;
  const headOf = (z, w) => (z.temp ? (stacked(z, w) ? 96 : 72) : z.name ? 42 : 8);
  const minW = (z) => (z.temp ? Math.min(W, Math.max(240, titleW(z) + 120 + PAD * 2)) : z.name ? 200 : 0);
  const out = [];

  const place = (z, x, y, w) => {
    const n = Math.max(1, z.tiles.length);
    const cols = Math.max(1, Math.min(n, Math.floor(inner(w) / m.SX)));
    const rows = z.tiles.length ? Math.ceil(z.tiles.length / cols) : (z.name || z.empty ? 1 : 0);
    const step = inner(w) / cols;
    const head = headOf(z, w);
    const h = head + rows * m.SY + 8;
    return { ...z, x, y, w, h, cols, step, head, stacked: stacked(z, w) };
  };

  if (preset === "rows") {
    let y = 0;
    for (const z of zones) { const p = place(z, 0, y, W); out.push(p); y += p.h + GAP; }
  } else if (preset === "columns") {
    const colsN = zones.length > 1 && W >= 520 ? 2 : 1;
    const w = (W - GAP * (colsN - 1)) / colsN;
    let y = 0;
    for (let i = 0; i < zones.length; i += colsN) {
      const row = zones.slice(i, i + colsN).map((z, k) => place(z, k * (w + GAP), y, w));
      const h = Math.max(...row.map((r) => r.h));
      row.forEach((r) => { r.h = h; out.push(r); });
      y += h + GAP;
    }
  } else { // auto / compact: flow, width by tile count, rows stretched to the full width
    let x = 0, y = 0, rowH = 0;
    const maxCols = Math.max(1, Math.floor(inner(W) / m.SX));
    const tmp = [];
    for (const z of zones) {
      const cols = Math.max(1, Math.min(z.tiles.length || 1, maxCols));
      const w = Math.min(W, Math.max(cols * m.SX + PAD * 2, minW(z)));
      if (x > 0 && x + w > W) { x = 0; y += rowH + GAP; rowH = 0; }
      const p = place(z, x, y, w);
      tmp.push(p);
      x += w + GAP;
      rowH = Math.max(rowH, p.h);
    }
    const rows = {};
    for (const z of tmp) (rows[z.y] ||= []).push(z);
    let yy = 0;
    for (const key of Object.keys(rows).map(Number).sort((a, b) => a - b)) {
      const list = rows[key];
      const used = list.reduce((a, z) => a + z.w, 0) + GAP * (list.length - 1);
      const extra = (W - used) / list.length;
      let cx = 0;
      const placed = list.map((z) => { const p = place(z, cx, yy, z.w + extra); cx += p.w + GAP; return p; });
      const h = Math.max(...placed.map((p) => p.h));
      placed.forEach((p) => { p.h = h; out.push(p); });
      yy += h + GAP;
    }
  }
  const height = out.length ? Math.max(...out.map((z) => z.y + z.h)) : 40;
  return { zones: out, height };
}

export default function SegmentPlan({ segment, onSelect, selected, editing, drag }) {
  const { states, modes, alarms, layouts, user, control, act } = useStore();
  const box = useRef(null);
  const [W, setW] = useState(0);
  const lay = user?.role === "tablet" // wall tablet: big tiles for fingers
    ? { ...(layouts[segment.full_id] || {}), size: "l", preset: "auto" }
    : layouts[segment.full_id] || { size: "m", preset: "auto" };

  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setW(Math.floor(e.contentRect.width)));
    ro.observe(el);
    setW(Math.floor(el.getBoundingClientRect().width));
    return () => ro.disconnect();
  }, []);

  const alarmNodes = new Set(alarms.filter((a) => !a.cleared_at).map((a) => a.node_id));

  const byZone = new Map();
  for (const n of segment.nodes || []) {
    if (n.hidden && !editing) continue;
    const key = n.zone || "";
    if (!byZone.has(key)) byZone.set(key, { name: key, tiles: [], temp: null });
    const z = byZone.get(key);
    if (n.kind === "sensor" && n.zone && !z.temp && !n.hidden) z.temp = n;
    else z.tiles.push(n);
  }
  // empty section in edit mode: a drop area, so devices can be dragged into it
  if (editing && !byZone.size) byZone.set("", { name: "", tiles: [], temp: null, empty: true });

  const m = metrics(W || 800, lay.size, lay.preset);
  const { zones, height } = W ? layoutZones([...byZone.values()], W, m, lay.preset) : { zones: [], height: 0 };
  const hover = drag?.hover;

  // pointer handling for drag (edit mode only)
  const press = useRef(null);
  const onDown = (e, n) => {
    if (!editing || !drag) return;
    const p = { id: n.full_id, x: e.clientX, y: e.clientY, type: e.pointerType, started: false, timer: null };
    press.current = p;
    const begin = () => { p.started = true; drag.start(n, p.x, p.y); };
    if (e.pointerType !== "mouse") p.timer = setTimeout(begin, 380); // long press on tablets
    const move = (ev) => {
      const dx = ev.clientX - p.x, dy = ev.clientY - p.y;
      if (!p.started && p.type === "mouse" && Math.hypot(dx, dy) > 5) begin();
      if (!p.started && p.type !== "mouse" && Math.hypot(dx, dy) > 10) { clearTimeout(p.timer); cleanup(); }
    };
    const up = () => { clearTimeout(p.timer); cleanup(); };
    const cleanup = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", up); };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };
  const onClick = (n) => {
    if (drag?.justDropped()) return;
    // speed buttons act at once when switching is possible (manual mode — or operator/admin override even in Auto)
    const st = states[n.full_id];
    const presetOp = n.kind === "preset" && can(user, "operator");
    if (n.kind === "preset" && !editing && can(user, "user") && canSys(user, n.system) && control[n.segment] && (!modes[n.full_id] || presetOp) && st?.available) {
      if (st.value !== "on") act.command(n.full_id, "on");
      return;
    }
    onSelect(n.full_id);
  };

  return (
    <div ref={box} className={"plan-box" + (m.mobile ? " mobile" : "") + (editing ? " editing" : "")}>
      {W > 0 && (
        <svg className="plan" width={W} height={height} viewBox={`0 0 ${W} ${height}`} role="img" aria-label={segment.name}>
          {zones.map((z) => {
            const active = z.tiles.some((n) => isOnState(n.kind, states[n.full_id]?.value));
            const tst = z.temp ? states[z.temp.full_id] : null;
            const stale = tst && (!tst.available || tst.num == null);
            const dropZone = hover && hover.seg === segment.full_id && hover.zone === z.name && !hover.before;
            return (
              <g key={z.name || "_"}>
                <rect className={"zone-rect" + (active && (segment.system === "heating" || segment.system === "hvac") ? " active" : "") + (dropZone ? " drop" : "")}
                  data-seg={segment.full_id} data-zone={z.name}
                  x={z.x + 1} y={z.y + 1} width={z.w - 2} height={z.h - 2} rx="14" />
                {z.name && <text className="zone-title" x={z.x + PAD} y={z.y + 27} pointerEvents="none">{z.name}</text>}
                {z.empty && <text className="zone-title" x={z.x + z.w / 2} y={z.y + z.h / 2 + 5} textAnchor="middle" pointerEvents="none" opacity="0.6">
                  перетащите сюда прибор из другого раздела</text>}
                {z.name && !z.temp && !editing && segment.system === "lighting" && z.tiles.filter((n) => n.kind === "light").length > 1 && (() => {
                  // whole zone on/off («Проектировщики: вкл / выкл»), like the group buttons in HA
                  const ids = z.tiles.filter((n) => n.kind === "light" && !modes[n.full_id]).map((n) => n.full_id);
                  const ok = ids.length > 0 && can(user, "user") && canSys(user, segment.system) && control[segment.full_id];
                  const btn = (label, action, dx) => (
                    <g className={"zone-btn" + (ok ? "" : " disabled")} role="button" onClick={() => ok && ids.forEach((id) => act.command(id, action))}>
                      <title>{ok ? `${z.name}: ${label} всё` : "недоступно (нет прав, «Авто» или только наблюдение)"}</title>
                      <rect x={z.x + z.w - PAD - dx} y={z.y + 10} width="46" height="24" rx="8" />
                      <text x={z.x + z.w - PAD - dx + 23} y={z.y + 26} textAnchor="middle">{label}</text>
                    </g>
                  );
                  return <>{btn("вкл", "on", 100)}{btn("выкл", "off", 48)}</>;
                })()}
                {z.temp && (
                  <g className="node" onClick={() => onSelect(z.temp.full_id)} role="button" tabIndex={0}>
                    <text className={"zone-temp" + (stale ? " stale" : "")} x={z.stacked ? z.x + PAD : z.x + z.w - PAD}
                      y={z.stacked ? z.y + 64 : z.y + 38} textAnchor={z.stacked ? "start" : "end"}>
                      {tst?.num != null ? `${Number(tst.num).toFixed(1)}°` : "—"}
                    </text>
                    <text className="zone-sub" x={z.stacked ? z.x + PAD : z.x + z.w - PAD} y={z.stacked ? z.y + 82 : z.y + 58}
                      textAnchor={z.stacked ? "start" : "end"}>
                      {stale ? "нет данных" : z.temp.name.toLowerCase()}
                    </text>
                  </g>
                )}
                {z.tiles.map((n, i) => {
                  const st = states[n.full_id];
                  const on = isOnState(n.kind, st?.value);
                  const offline = st && (!st.available || st.value === "unavailable");
                  const col = i % z.cols, row = Math.floor(i / z.cols);
                  const cx = z.x + PAD + z.step / 2 + col * z.step;
                  const cy = z.y + z.head + m.R + 6 + row * m.SY;
                  const auto = modes[n.full_id];
                  const isDragged = drag?.dragging?.id === n.full_id;
                  const dropBefore = hover && hover.before === n.full_id;
                  const cls = ["node", on ? "on" : "", offline ? "offline" : "", alarmNodes.has(n.full_id) ? "alarm" : "",
                    selected === n.full_id ? "selected" : "", n.hidden ? "hidden-node" : "", isDragged ? "dragged" : ""].join(" ");
                  const scale = m.R / 28;
                  const maxChars = Math.floor(z.step / 7.2);
                  return (
                    <g key={n.full_id} className={cls} transform={`translate(${cx},${cy})`} tabIndex={0} role="button"
                      data-seg={segment.full_id} data-zone={z.name} data-node={n.full_id}
                      onPointerDown={(e) => onDown(e, n)}
                      onClick={() => onClick(n)}
                      onKeyDown={(e) => (e.key === "Enter" || e.key === " ") && onSelect(n.full_id)}>
                      <title>{`${displayName(user, n)} — ${stateRU(n.kind, st, n)}${!readOnlyKind(n.kind) ? (auto ? " · автомат" : " · ручной") : ""}${n.hidden ? " · скрыт" : ""}`}</title>
                      {dropBefore && <line className="drop-mark" x1={-z.step / 2 + 2} y1={-m.R - 6} x2={-z.step / 2 + 2} y2={m.R + 30} />}
                      <circle className="ring" r={m.R} />
                      <g transform={`scale(${scale})`}><Glyph kind={n.kind} value={st?.value} on={on && !offline} level={n.level} icon={nodeIcon(n)} /></g>
                      {!readOnlyKind(n.kind) && m.R >= 26 && (
                        <g transform={`translate(${m.R * 0.74},${-m.R * 0.74})`}>
                          <circle className={"mode-dot " + (auto ? "auto" : "manual")} r="9" />
                          <text className="mode-txt" y="3.5">{auto ? "А" : "Р"}</text>
                        </g>
                      )}
                      {n.hidden && <text className="sub" y={-m.R - 6}>скрыт</text>}
                      {typeof st?.attrs?.battery === "number" && m.R >= 26 && (() => {
                        const b = Math.round(st.attrs.battery), low = b < BATT_LOW;
                        return (
                          <text className={"batt-tag" + (low ? " low" : "")} x={-m.R - 4} y={-m.R + 2}>
                            <title>{low ? (isTrv(n) ? "Зарядите аккумуляторы термоголовки" : "Замените батарейку") + ` (${b} %)` : `Заряд батареи ${b} %`}</title>
                            {low ? `🪫${b}%` : `🔋${b}%`}
                          </text>
                        );
                      })()}
                      <text className="label" y={m.R + 17}>{shortName(displayName(user, n), maxChars)}</text>
                      {isTrv(n) ? <TrvSet n={n} st={st} y={m.R + 39}
                        ok={!offline && !auto && can(user, "user") && canSys(user, n.system) && control[n.segment]} />
                        : !m.compact && <text className="sub" y={m.R + 32}>{stateRU(n.kind, st, n)}</text>}
                    </g>
                  );
                })}
              </g>
            );
          })}
        </svg>
      )}
    </div>
  );
}

const BATT_LOW = 20; // %, the same as on the scenario cards

// thermostatic head on the scheme: «− 22° +» under the icon (its own range / step); the value shown at once,
// the head confirms within a few seconds
function TrvSet({ n, st, y, ok }) {
  const { act } = useStore();
  const [want, setWant] = useState(null);
  const t = useRef(null);
  const r = trvRange(st);
  const sp = want ?? r.sp;
  const step = (d) => (e) => {
    e.stopPropagation();
    if (!ok || sp == null) return;
    const v = r.clamp(sp + d * r.step);
    setWant(v);
    clearTimeout(t.current);
    t.current = setTimeout(() => { act.command(n.full_id, "set_temperature", v); setTimeout(() => setWant(null), 4000); }, 600);
  };
  const stop = (e) => e.stopPropagation();
  const fmt = (v) => (r.step < 1 ? v.toFixed(1) : String(v));
  return (
    <g className={"trv-set" + (ok ? "" : " disabled")} transform={`translate(0,${y})`} onPointerDown={stop}>
      <title>{ok ? `Уставка термоголовки ${r.min}…${r.max}°, шаг ${r.step}` : "уставка: «Авто», нет связи или только наблюдение"}</title>
      <g role="button" onClick={step(-1)}><rect x="-58" y="-15" width="30" height="28" rx="8" /><text x="-43" y="5">−</text></g>
      <text className="trv-val" x="0" y="5">{sp != null ? `${fmt(sp)}°` : "—"}</text>
      <g role="button" onClick={step(1)}><rect x="28" y="-15" width="30" height="28" rx="8" /><text x="43" y="5">+</text></g>
    </g>
  );
}
