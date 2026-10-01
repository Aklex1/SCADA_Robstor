// Room scheme in SCADA style (segment "plans"), copied 1:1 from the HA floor plans: windows with the
// street, desks, seats, cabinets, green partitions and the lamps as light bars over the desks —
// a lit bar casts a warm light pool. Units = the plan's own (view = x, y, w, h).
// A lamp: click — its drawer, double click — on/off.
import React from "react";
import { can, canSys, useStore } from "../store.jsx";

export default function RoomPlan({ plan, segment, onSelect, selected }) {
  const { states, modes, user, control, act } = useStore();
  const nodes = Object.fromEntries((segment.nodes || []).map((n) => [n.id, n]));
  const lamps = Object.entries(plan.lamps || {}).map(([id, r]) => ({ n: nodes[id], r })).filter((l) => l.n && !l.n.hidden);
  const allowed = can(user, "user") && canSys(user, segment.system) && control[segment.full_id];
  const toggle = (n) => {
    const st = states[n.full_id];
    if (!allowed || modes[n.full_id] || !st?.available) return onSelect(n.full_id);
    act.command(n.full_id, st.value === "on" ? "off" : "on");
  };
  const onCount = lamps.filter((l) => states[l.n.full_id]?.value === "on").length;
  const [vx, vy, vw, vh] = plan.view || [0, 0, 1000, 600];
  const streets = (plan.windows || []).filter((w) => w.street).map((w) => w.street);
  return (
    <div className="rp">
      <div className="rp-head">
        <div>
          <div className="rp-title">{plan.title}</div>
          <div className="rp-sub">{streets.length ? `окна: ${streets.map((s) => "ул. " + s).join(", ")} · ` : ""}включено {onCount} из {lamps.length}</div>
        </div>
        <span className="muted" style={{ fontSize: 11 }}>лампа: нажатие — управление, двойное — вкл/выкл</span>
      </div>
      <svg className="rp-svg" viewBox={`${vx} ${vy} ${vw} ${vh}`} role="img" aria-label={plan.title}>
        <defs>
          <radialGradient id="rp-glow">
            <stop offset="0%" stopColor="#ffd77a" stopOpacity=".7" />
            <stop offset="45%" stopColor="#ffbf47" stopOpacity=".25" />
            <stop offset="100%" stopColor="#ffbf47" stopOpacity="0" />
          </radialGradient>
          <pattern id="rp-tiles" width="80" height="80" patternUnits="userSpaceOnUse">
            <rect width="80" height="80" className="rp-floor" />
            <path d="M80 0H0V80" className="rp-grid" />
          </pattern>
        </defs>
        <rect x={vx} y={vy} width={vw} height={vh} rx="24" fill="url(#rp-tiles)" />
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
                ? <text className="rp-street" x={x + ww / 2} y={y + h / 2} transform={`rotate(-90 ${x + ww / 2} ${y + h / 2})`} textAnchor="middle" dy="12">ул. {w.street}</text>
                : <text className="rp-street" x={x + ww / 2} y={y + h / 2} textAnchor="middle" dy="12">ул. {w.street}</text>)}
            </g>
          );
        })}
        {(plan.labels || []).map((l, i) => <text key={"l" + i} className="rp-area" x={l.at[0]} y={l.at[1]} textAnchor="middle">{l.text}</text>)}
        {(plan.green || []).map((g, i) => <rect key={"g" + i} className="rp-green" x={g[0]} y={g[1]} width={g[2]} height={g[3]} rx="18" />)}
        {(plan.furniture || []).map((f, i) => <rect key={"f" + i} className="rp-furn" x={f[0]} y={f[1]} width={f[2]} height={f[3]} rx="26" />)}
        {lamps.map(({ n, r }) => states[n.full_id]?.value === "on" &&
          <ellipse key={"p" + n.id} className="rp-pool" cx={r[0] + r[2] / 2} cy={r[1] + r[3] / 2} rx={Math.max(r[2], r[3]) * 0.8} ry={Math.max(r[2], r[3]) * 0.8} fill="url(#rp-glow)" />)}
        {(plan.seats || []).map((s, i) => <circle key={"s" + i} className="rp-seat" cx={s[0]} cy={s[1]} r="42" />)}
        {(plan.desks || []).map((d, i) => <rect key={"d" + i} className="rp-desk" x={d[0]} y={d[1]} width={d[2]} height={d[3]} rx="16" />)}
        {(plan.seams || []).map((l, i) => <line key={"m" + i} className="rp-seam" x1={l[0]} y1={l[1]} x2={l[2]} y2={l[3]} />)}
        {lamps.map(({ n, r }) => {
          const st = states[n.full_id];
          const on = st?.value === "on", off = !st?.available;
          const [x, y, w, h] = r;
          const vertical = h > w;
          const label = n.name.replace(/^Линия\s*/i, "");
          const lx = vertical ? x - 30 : x + w / 2, ly = vertical ? y + h / 2 + 12 : y - 16; // beside a vertical bar, above a horizontal one
          return (
            <g key={n.id} className={"rp-lamp" + (on ? " on" : "") + (off ? " offline" : "") + (selected === n.full_id ? " selected" : "")}
              role="button" tabIndex={0} onClick={() => onSelect(n.full_id)} onDoubleClick={() => toggle(n)}>
              <title>{n.name} — {off ? "нет связи" : on ? "включена" : "выключена"}{modes[n.full_id] ? " (Авто)" : ""}</title>
              <rect className="rp-hit" x={x - 24} y={y - 24} width={w + 48} height={h + 48} rx="20" />
              <rect className="rp-bar" x={x} y={y} width={w} height={h} rx="16" />
              <text className="rp-lamp-label" x={lx} y={ly} textAnchor="middle">{label}</text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
