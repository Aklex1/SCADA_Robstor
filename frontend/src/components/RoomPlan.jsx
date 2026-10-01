// Room scheme in SCADA style (segment "plans", e.g. «План проектировщиков»): floor, windows with the
// street, desks with monitors, and the lamp over each desk — a warm light pool when it is on.
// Coordinates come from plant.yaml in % of the room; a lamp opens its drawer, a double click toggles it.
import React from "react";
import { can, canSys, useStore } from "../store.jsx";

const VW = 1000, VH = 560;
const X = (p) => (p / 100) * VW, Y = (p) => (p / 100) * VH;

export default function RoomPlan({ plan, segment, onSelect, selected }) {
  const { states, modes, user, control, act } = useStore();
  const nodes = Object.fromEntries((segment.nodes || []).map((n) => [n.id, n]));
  const lamps = Object.entries(plan.lamps || {}).map(([id, pos]) => ({ n: nodes[id], pos })).filter((l) => l.n && !l.n.hidden);
  const allowed = can(user, "user") && canSys(user, segment.system) && control[segment.full_id];
  const toggle = (n) => {
    const st = states[n.full_id];
    if (!allowed || modes[n.full_id] || !st?.available) return onSelect(n.full_id);
    act.command(n.full_id, st.value === "on" ? "off" : "on");
  };
  const onCount = lamps.filter((l) => states[l.n.full_id]?.value === "on").length;
  const win = plan.windows || "left";
  // crop the empty part of the room right of the furniture
  const maxX = Math.min(100, Math.max(60, ...[...(plan.desks || []), ...(plan.green || [])].map((d) => d[0] + d[2])) + 6);
  const vw = X(maxX);
  const winRect = { left: [0, 0, 3.2, 100], right: [96.8, 0, 3.2, 100], top: [0, 0, 100, 5.5], bottom: [0, 94.5, 100, 5.5] }[win];
  return (
    <div className="rp">
      <div className="rp-head">
        <div>
          <div className="rp-title">{plan.title || plan.zone}</div>
          <div className="rp-sub">{plan.street ? `окна на ул. ${plan.street} · ` : ""}включено {onCount} из {lamps.length}</div>
        </div>
        <span className="muted" style={{ fontSize: 11 }}>лампа: нажатие — управление, двойное — вкл/выкл</span>
      </div>
      <svg className="rp-svg" viewBox={`0 0 ${vw} ${VH}`} role="img" aria-label={plan.title}>
        <defs>
          <radialGradient id="rp-glow">
            <stop offset="0%" stopColor="#ffd77a" stopOpacity=".75" />
            <stop offset="45%" stopColor="#ffbf47" stopOpacity=".28" />
            <stop offset="100%" stopColor="#ffbf47" stopOpacity="0" />
          </radialGradient>
          <pattern id="rp-tiles" width="56" height="56" patternUnits="userSpaceOnUse">
            <rect width="56" height="56" className="rp-floor" />
            <path d="M56 0H0V56" className="rp-grid" />
          </pattern>
        </defs>
        <rect x="0" y="0" width={vw} height={VH} rx="14" fill="url(#rp-tiles)" />
        {/* windows */}
        <rect className="rp-window" x={X(winRect[0])} y={Y(winRect[1])} width={X(winRect[2])} height={Y(winRect[3])} />
        {(win === "left" || win === "right") && [0.2, 0.4, 0.6, 0.8].map((k) => (
          <line key={k} className="rp-mullion" x1={X(winRect[0])} x2={X(winRect[0] + winRect[2])} y1={VH * k} y2={VH * k} />
        ))}
        {plan.street && (win === "left" || win === "right")
          ? <text className="rp-street" x={X(winRect[0] + winRect[2] / 2)} y={VH / 2} transform={`rotate(-90 ${X(winRect[0] + winRect[2] / 2)} ${VH / 2})`} textAnchor="middle" dy="5">ул. {plan.street}</text>
          : plan.street && <text className="rp-street" x={vw / 2} y={Y(winRect[1] + winRect[3] / 2)} textAnchor="middle" dy="5">ул. {plan.street}</text>}
        {/* green wall */}
        {(plan.green || []).map((g, i) => <rect key={i} className="rp-green" x={X(g[0])} y={Y(g[1])} width={X(g[2])} height={Y(g[3])} rx="6" />)}
        {/* light pools under the lamps (drawn below the desks' outlines so the furniture stays readable) */}
        {lamps.map(({ n, pos }) => states[n.full_id]?.value === "on" &&
          <circle key={"g" + n.id} cx={X(pos[0])} cy={Y(pos[1])} r="120" fill="url(#rp-glow)" className="rp-pool" />)}
        {/* desks with a monitor */}
        {(plan.desks || []).map((d, i) => {
          const [x, y, w, h] = [X(d[0]), Y(d[1]), X(d[2]), Y(d[3])];
          const vertical = h > w;
          return (
            <g key={i} className="rp-desk">
              <rect x={x} y={y} width={w} height={h} rx="6" />
              {vertical
                ? <rect className="rp-monitor" x={x + w / 2 - 14} y={y + h / 2 - 4} width="28" height="8" rx="2" />
                : <rect className="rp-monitor" x={x + w / 2 - 4} y={y + h / 2 - 14} width="8" height="28" rx="2" />}
            </g>
          );
        })}
        {/* lamps */}
        {lamps.map(({ n, pos }) => {
          const st = states[n.full_id];
          const on = st?.value === "on", off = !st?.available;
          const label = n.name.replace(/^Линия\s*/i, "");
          return (
            <g key={n.id} className={"rp-lamp" + (on ? " on" : "") + (off ? " offline" : "") + (selected === n.full_id ? " selected" : "")}
              transform={`translate(${X(pos[0])} ${Y(pos[1])})`} role="button" tabIndex={0}
              onClick={() => onSelect(n.full_id)} onDoubleClick={() => toggle(n)}>
              <title>{n.name} — {off ? "нет связи" : on ? "включена" : "выключена"}{modes[n.full_id] ? " (Авто)" : ""}</title>
              <circle r="30" className="rp-lamp-ring" />
              <path d="M-9 5a13 13 0 1 1 18 0c-2.6 2.6-3.9 4.5-3.9 7.8h-10.2c0-3.3-1.3-5.2-3.9-7.8z M-5 17h10 M-3.5 21h7" className="rp-bulb" />
              <text y="52" textAnchor="middle" className="rp-lamp-label">{label}</text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
