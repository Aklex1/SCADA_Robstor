// Curtains drawn as a facade (segment view "windows"): one card per zone «Проектировщики · Дружба»
// (area · street the windows face); every window is the upper curtain RT<n> over the lower one R<n>.
// The fill shows how far a curtain is closed; a pane opens the device drawer; each row has ▲ ■ ▼.
import React from "react";
import { can, canSys, useStore } from "../store.jsx";

const num = (id) => parseInt(String(id).replace(/^.*\.(rt|r)/, ""), 10);
const isTop = (n) => /\.rt\d+$/.test(n.full_id);

// closed share 0…1 from the HA state (position 100 = open)
function closedShare(st) {
  if (!st) return 0;
  const p = Number(st.attrs?.current_position);
  if (Number.isFinite(p)) return Math.max(0, Math.min(1, 1 - p / 100));
  return st.value === "closed" ? 1 : 0;
}

function Pane({ node, st, x, y, w, h, selected, onSelect }) {
  const off = !st?.available;
  const share = closedShare(st);
  const moving = st?.value === "opening" || st?.value === "closing";
  const fillH = Math.round(h * share);
  return (
    <g className={"ww-pane" + (selected ? " selected" : "") + (off ? " off" : "") + (moving ? " moving" : "")}
      onClick={() => onSelect(node.full_id)} role="button" aria-label={node.name}>
      <title>{node.name} ({node.full_id.split(".").pop().toUpperCase()}) — {off ? "нет связи" : st?.value === "closed" ? "закрыта" : st?.value === "open" ? (share > 0.02 ? `открыта на ${Math.round((1 - share) * 100)} %` : "открыта") : st?.value}</title>
      <rect className="ww-glass" x={x} y={y} width={w} height={h} rx="3" />
      {fillH > 0 && <rect className="ww-blind" x={x} y={y} width={w} height={fillH} rx="3" />}
      {fillH > 4 && Array.from({ length: Math.floor(fillH / 5) }, (_, i) => (
        <line key={i} className="ww-slat" x1={x + 2} x2={x + w - 2} y1={y + 4 + i * 5} y2={y + 4 + i * 5} />
      ))}
      <rect className="ww-frame" x={x} y={y} width={w} height={h} rx="3" />
    </g>
  );
}

function Zone({ name, nodes, segment, onSelect, selected }) {
  const { states, user, control, act } = useStore();
  const [area, street] = name.split(" · ");
  const wins = new Map();
  for (const n of nodes) {
    const k = num(n.full_id);
    if (!wins.has(k)) wins.set(k, {});
    wins.get(k)[isTop(n) ? "top" : "bottom"] = n;
  }
  const list = [...wins.entries()].sort((a, b) => a[0] - b[0]);
  const allowed = can(user, "user") && canSys(user, segment.system) && control[segment.full_id];
  const run = (row, action) => {
    const ids = list.map(([, w]) => (row === "all" ? [w.top, w.bottom] : [w[row]])).flat().filter(Boolean).map((n) => n.full_id);
    ids.forEach((id) => act.command(id, action));
  };
  const W = 40, GAP = 7, TOP = 30, BOT = 44, PADX = 6;
  const svgW = PADX * 2 + list.length * W + (list.length - 1) * GAP;
  const svgH = 12 + TOP + 4 + BOT + 18;
  const rowCtl = (row, label) => (
    <div className="ww-row">
      <span className="ww-row-name">{label}</span>
      {[["open", "▲", "открыть"], ["stop", "■", "стоп"], ["close", "▼", "закрыть"]].map(([a, ic, t]) => (
        <button key={a} className="ghost ww-btn" disabled={!allowed} title={`${label}: ${t}`} onClick={() => run(row, a)}>{ic}</button>
      ))}
    </div>
  );
  return (
    <div className="ww-zone" style={list.length > 6 ? { gridColumn: "1 / -1" } : undefined}>
      <div className="ww-head">
        <div>
          <div className="ww-title">{area}</div>
          {street && <div className="ww-street">окна на ул. {street}</div>}
        </div>
        <div className="ww-ctl">
          {rowCtl("top", "Верх")}
          {rowCtl("bottom", "Низ")}
          {rowCtl("all", "Все")}
        </div>
      </div>
      <div className="ww-scroll">
        <svg className="ww-facade" width={svgW} height={svgH} viewBox={`0 0 ${svgW} ${svgH}`}>
          <rect className="ww-wall" x="0" y="4" width={svgW} height={svgH - 18} rx="6" />
          {list.map(([k, w], i) => {
            const x = PADX + i * (W + GAP);
            return (
              <g key={k}>
                {w.top && <Pane node={w.top} st={states[w.top.full_id]} x={x} y={12} w={W} h={TOP} selected={selected === w.top.full_id} onSelect={onSelect} />}
                {w.bottom && <Pane node={w.bottom} st={states[w.bottom.full_id]} x={x} y={12 + TOP + 4} w={W} h={BOT} selected={selected === w.bottom.full_id} onSelect={onSelect} />}
                <text className="ww-num" x={x + W / 2} y={svgH - 4} textAnchor="middle">{k}</text>
              </g>
            );
          })}
        </svg>
      </div>
    </div>
  );
}

export default function WindowWall({ segment, onSelect, selected }) {
  const zones = new Map();
  for (const n of segment.nodes || []) {
    if (n.hidden || n.kind !== "cover") continue;
    const z = n.zone || segment.name;
    if (!zones.has(z)) zones.set(z, []);
    zones.get(z).push(n);
  }
  return (
    <div className="ww">
      {[...zones.entries()].map(([z, nodes]) => (
        <Zone key={z} name={z} nodes={nodes} segment={segment} onSelect={onSelect} selected={selected} />
      ))}
      <div className="ww-legend">
        <span><i className="ww-l-open" />открыта</span>
        <span><i className="ww-l-closed" />закрыта</span>
        <span>верхний ряд — RT, нижний — R; номер окна под ним</span>
      </div>
    </div>
  );
}
