// Room scheme in SCADA style (segment "plans"), copied 1:1 from the HA floor plans: windows with the
// street, desks, seats, cabinets, green partitions and the lamps as light bars over the desks —
// a lit bar casts a warm light pool. Units = the plan's own (view = x, y, w, h).
// A lamp: click — its drawer, double click — on/off.
import React, { useId } from "react";
import { can, canSys, lightsToOff, useStore } from "../store.jsx";

// a cloud-like blob in a 0..1 box (decorative «Облако» lamps)
const CLOUD = [[0.16, 0.58], [0.02, 0.42, 0.12, 0.12, 0.38, 0.16], [0.5, 0.0, 0.8, 0.02, 0.86, 0.26], [1.02, 0.36, 1.0, 0.72, 0.78, 0.8],
  [0.7, 1.0, 0.4, 1.0, 0.32, 0.86], [0.1, 0.9, 0.02, 0.7, 0.16, 0.58]];
// the cloud path in plan units (no scale transform: strokes keep their width)
const cloudPath = (x, y, w, h) => {
  const p = (i, j) => `${(x + CLOUD[i][j] * w).toFixed(1)},${(y + CLOUD[i][j + 1] * h).toFixed(1)}`;
  return `M${p(0, 0)} ` + CLOUD.slice(1).map((_, k) => `C${p(k + 1, 0)} ${p(k + 1, 2)} ${p(k + 1, 4)}`).join(" ") + " Z";
};
const DOTS = [[0.15, 0.2], [0.45, 0.1], [0.8, 0.2], [0.3, 0.45], [0.65, 0.42], [0.1, 0.7], [0.48, 0.72], [0.85, 0.68], [0.3, 0.95], [0.7, 0.95]];

const shortName = (s) => s.replace(/^Линия\s*/i, "").replace(/^Светильник над\s*/i, "над ").replace(/\s*светильники?$/i, "");

// only: Set of full ids the viewer may use («Мои приборы» of a regular user) — other lamps are drawn dim and inactive
export default function RoomPlan({ plan, segment, onSelect, selected, only }) {
  const uid = useId().replace(/:/g, "");
  const { states, modes, user, control, act, nodes } = useStore();
  // a lamp key is a node id of this segment («l5») or a full id; a lamp moved to another section keeps its full id
  const lamps = Object.entries(plan.lamps || {}).map(([id, r]) => ({ n: nodes[id.includes(".") ? id : `${segment.full_id}.${id}`], r }))
    .filter((l) => l.n && !l.n.hidden);
  const toggle = (n) => {
    const st = states[n.full_id];
    const allowed = can(user, "user") && canSys(user, n.system) && control[n.segment];
    if (!allowed || modes[n.full_id] || !st?.available) return onSelect(n.full_id);
    act.command(n.full_id, st.value === "on" ? "off" : "on");
  };
  const own = only ? lamps.filter((l) => only.has(l.n.full_id)) : lamps;
  const onCount = own.filter((l) => states[l.n.full_id]?.value === "on").length;
  const [vx, vy, vw, vh] = plan.view || [0, 0, 1000, 600];
  const streets = (plan.windows || []).filter((w) => w.street).map((w) => w.street);
  // text sizes follow the plan size (a small room gets smaller labels)
  const fs = Math.round(Math.min(vw, vh) / 31);
  return (
    <div className="rp">
      <div className="rp-head">
        <div>
          <div className="rp-title">{plan.title}</div>
          <div className="rp-sub">{streets.length ? `окна: ${streets.map((s) => "ул. " + s).join(", ")} · ` : ""}{only ? "ваших ламп " : ""}включено {onCount} из {own.length}</div>
        </div>
        <div className="row" style={{ gap: 8, alignItems: "center" }}>
          {vw > vh && <span className="muted" style={{ fontSize: 11 }}>лампа: нажатие — управление, двойное — вкл/выкл</span>}
          {(() => {
            const off = lightsToOff(lamps.map((l) => l.n).filter((n) => !only || only.has(n.full_id)), { states, modes, control, user });
            return off.length > 0 && <button className="ghost small-btn" onClick={() => off.forEach((id) => act.command(id, "off"))}>⏻ выключить всё</button>;
          })()}
        </div>
      </div>
      <svg className="rp-svg" viewBox={`${vx} ${vy} ${vw} ${vh}`} role="img" aria-label={plan.title}>
        <defs>
          <radialGradient id={uid + "glow"}>
            <stop offset="0%" stopColor="#ffd77a" stopOpacity=".7" />
            <stop offset="45%" stopColor="#ffbf47" stopOpacity=".25" />
            <stop offset="100%" stopColor="#ffbf47" stopOpacity="0" />
          </radialGradient>
          <pattern id={uid + "tiles"} width="80" height="80" patternUnits="userSpaceOnUse">
            <rect width="80" height="80" className="rp-floor" />
            <path d="M80 0H0V80" className="rp-grid" />
          </pattern>
        </defs>
        {plan.outline?.length > 2
          ? <polygon className="rp-outline" points={plan.outline.map((p) => p.join(",")).join(" ")} fill={`url(#${uid}tiles)`} />
          : <rect x={vx} y={vy} width={vw} height={vh} rx="24" fill={`url(#${uid}tiles)`} />}
        {(plan.windows || []).map((w, i) => {
          const [x, y, ww, h] = w.rect;
          const vertical = h > ww;
          const n = Math.max(2, Math.round((vertical ? h : ww) / 240));
          return (
            <g key={"w" + i}>
              <rect className="rp-window" x={x} y={y} width={ww} height={h} />
              {Array.from({ length: n - 1 }, (_, k) => vertical
                ? <line key={k} className="rp-mullion" x1={x} x2={x + ww} y1={y + (h * (k + 1)) / n} y2={y + (h * (k + 1)) / n} />
                : <line key={k} className="rp-mullion" y1={y} y2={y + h} x1={x + (ww * (k + 1)) / n} x2={x + (ww * (k + 1)) / n} />)}
              {w.street && (vertical
                ? <text className="rp-street" fontSize={fs} x={x + ww / 2} y={y + h / 2} transform={`rotate(-90 ${x + ww / 2} ${y + h / 2})`} textAnchor="middle" dy={fs * 0.35}>ул. {w.street}</text>
                : <text className="rp-street" fontSize={fs} x={x + ww / 2} y={y + h / 2} textAnchor="middle" dy={fs * 0.35}>ул. {w.street}</text>)}
            </g>
          );
        })}
        {(plan.labels || []).map((l, i) => <text key={"l" + i} className="rp-area" fontSize={fs * 1.15} x={l.at[0]} y={l.at[1]} textAnchor="middle">{l.text}</text>)}
        {(plan.green || []).map((g, i) => <rect key={"g" + i} className="rp-green" x={g[0]} y={g[1]} width={g[2]} height={g[3]} rx="18" />)}
        {(plan.furniture || []).map((f, i) => <rect key={"f" + i} className="rp-furn" x={f[0]} y={f[1]} width={f[2]} height={f[3]} rx="26" />)}
        {lamps.map(({ n, r }) => states[n.full_id]?.value === "on" &&
          <ellipse key={"p" + n.full_id} className="rp-pool" cx={r[0] + r[2] / 2} cy={r[1] + r[3] / 2} rx={Math.max(r[2], r[3]) * 0.8} ry={Math.max(r[2], r[3]) * 0.8} fill={`url(#${uid}glow)`} />)}
        {(plan.seats || []).map((s, i) => <circle key={"s" + i} className="rp-seat" cx={s[0]} cy={s[1]} r="42" />)}
        {(plan.desks || []).map((d, i) => <rect key={"d" + i} className="rp-desk" x={d[0]} y={d[1]} width={d[2]} height={d[3]} rx="16" />)}
        {(plan.seams || []).map((l, i) => <line key={"m" + i} className="rp-seam" x1={l[0]} y1={l[1]} x2={l[2]} y2={l[3]} />)}
        {lamps.map(({ n, r }) => {
          const st = states[n.full_id];
          const on = st?.value === "on", off = !st?.available;
          const [x, y, w, h] = r;
          const shape = plan.shapes?.[n.id] || "bar";
          const vertical = shape === "bar" && h > w;
          const label = shortName(n.name);
          // beside a vertical bar (to the left), above a horizontal bar, a cloud or a group of spots
          const inside = shape === "cloud"; // a cloud carries its name inside
          const leftHalf = x + w / 2 < vx + vw / 2; // a vertical bar on the left wall gets its label on the right
          const lx = vertical ? (leftHalf ? x + w + fs * 0.4 : x - fs * 0.4) : x + w / 2;
          const ly = inside ? y + h / 2 + fs * 0.35 : vertical ? y + h / 2 + fs * 0.35 : y - fs * 0.45;
          return (
            <g key={n.full_id} className={"rp-lamp" + (on ? " on" : "") + (off ? " offline" : "") + (selected === n.full_id ? " selected" : "") + (only && !only.has(n.full_id) ? " foreign" : "")}
              role="button" tabIndex={0} onClick={() => (!only || only.has(n.full_id)) && onSelect(n.full_id)}
              onDoubleClick={() => (!only || only.has(n.full_id)) && toggle(n)}>
              <title>{n.name} — {off ? "нет связи" : on ? "включена" : "выключена"}{modes[n.full_id] ? " (Авто)" : ""}</title>
              <rect className="rp-hit" x={x - 24} y={y - 24} width={w + 48} height={h + 48} rx="20" />
              {shape === "cloud" && <path className="rp-bar" d={cloudPath(x, y, w, h)} />}
              {shape === "dots" && DOTS.map(([dx, dy], i) => <circle key={i} className="rp-bar" cx={x + dx * w} cy={y + dy * h} r={Math.min(w, h) / 11} />)}
              {shape === "bar" && <rect className="rp-bar" x={x} y={y} width={w} height={h} rx={Math.min(16, Math.min(w, h) / 2)} />}
              <text className={"rp-lamp-label" + (inside ? " inside" : "")} fontSize={inside ? fs * 0.85 : fs} x={lx} y={ly} textAnchor={vertical ? (leftHalf ? "start" : "end") : "middle"}>{label}</text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
