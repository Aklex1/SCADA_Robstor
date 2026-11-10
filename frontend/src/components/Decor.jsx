// Seasonal decoration (SVG): autumn — maple leaves, rowan, acorns, raindrops; winter — snowflakes, snow drifts;
// spring — flowers. Chosen by the calendar (summer: none). Purely decorative: pointer-events none, never over
// values or buttons; one leaf / snowflake / petal falls through the screen now and then (not on wall tablets,
// not with «reduce motion»). Each user can switch it off (button next to the theme, prefs.decor_off).
import React, { useEffect, useId, useState } from "react";
import { useStore } from "../store.jsx";

export function season(d = new Date()) {
  try { // preview of another season in this browser: localStorage "scada.decor_season" = autumn | winter | spring
    const o = localStorage.getItem("scada.decor_season");
    if (["autumn", "winter", "spring"].includes(o)) return o;
  } catch {}
  const m = d.getMonth() + 1;
  return m >= 9 && m <= 11 ? "autumn" : m === 12 || m <= 2 ? "winter" : m <= 5 ? "spring" : null;
}

export function useDecor() {
  const { user } = useStore();
  const s = season();
  return s && !user?.prefs?.decor_off ? s : null;
}

// ---------------------------------------------------------------- shapes (24×24)

const LEAF = "M12 1.5 13.6 5.6 16.3 4.2 15.7 8.6 19.9 6.9 18.3 10.2 21.6 11.3 17.7 13.9 18.8 16 13.2 15.2 12.6 18.6 12 18.4 11.4 18.6 10.8 15.2 5.2 16 6.3 13.9 2.4 11.3 5.7 10.2 4.1 6.9 8.3 8.6 7.7 4.2 10.4 5.6Z";
const VEINS = "M12 22.5V7M12 15.5 6.5 11M12 15.5 17.5 11M12 12 9 6.5M12 12 15 6.5";
const TONES = [["#f2a03d", "#c9442a"], ["#e8702a", "#a8301f"], ["#f4c64a", "#d9792a"], ["#e35d2b", "#8f2a1c"], ["#f0b03a", "#c2552a"]];

const box = (size, rot, op) => ({ width: size, height: size, display: "block", transform: `rotate(${rot || 0}deg)`, opacity: op ?? 1 });

export function Leaf({ size = 24, rot = 0, tone = 0, op }) {
  const id = useId();
  const [a, b] = TONES[tone % TONES.length];
  return (
    <svg viewBox="0 0 24 24" style={box(size, rot, op)} aria-hidden="true">
      <defs><linearGradient id={id} x1="0" y1="0" x2="1" y2="1"><stop offset="0" stopColor={a} /><stop offset="1" stopColor={b} /></linearGradient></defs>
      <path d={LEAF} fill={`url(#${id})`} />
      <path d={VEINS} stroke="rgba(70,25,5,.5)" strokeWidth=".6" fill="none" strokeLinecap="round" />
    </svg>
  );
}

function Rowan({ size = 40, rot = 0 }) {
  const berries = [[13, 15], [15.6, 14.2], [14.4, 17.2], [17.2, 16.6], [11.6, 17.8], [16, 19.4], [13.4, 20]];
  return (
    <svg viewBox="0 0 24 24" style={box(size, rot)} aria-hidden="true">
      <path d="M3 3C6 6 10 9 14 15" stroke="#6b3a1e" strokeWidth=".7" fill="none" strokeLinecap="round" />
      {[[5, 4.6, 35], [7.4, 6.6, 35], [9.6, 8.8, 40]].map(([x, y, r], i) => (
        <g key={i}>
          <ellipse cx={x - 1.6} cy={y + 1.4} rx="1.7" ry=".7" fill="#c8641f" transform={`rotate(${r + 70} ${x - 1.6} ${y + 1.4})`} />
          <ellipse cx={x + 1.4} cy={y - 1.5} rx="1.7" ry=".7" fill="#d98a2a" transform={`rotate(${r - 20} ${x + 1.4} ${y - 1.5})`} />
        </g>
      ))}
      {berries.map(([x, y], i) => (
        <g key={i}>
          <circle cx={x} cy={y} r="1.45" fill={i % 2 ? "#c42a22" : "#de3b26"} />
          <circle cx={x - .45} cy={y - .45} r=".38" fill="rgba(255,255,255,.55)" />
        </g>
      ))}
    </svg>
  );
}

function Acorns({ size = 30, rot = 0 }) {
  const one = (x, y, r) => (
    <g transform={`rotate(${r} ${x} ${y})`}>
      <ellipse cx={x} cy={y + 3.4} rx="3" ry="3.9" fill="#c98a3c" />
      <ellipse cx={x - .9} cy={y + 2.6} rx=".7" ry="1.6" fill="rgba(255,255,255,.25)" />
      <path d={`M${x - 3.6} ${y + .6}Q${x} ${y - 3.2} ${x + 3.6} ${y + .6}Q${x} ${y + 1.9} ${x - 3.6} ${y + .6}Z`} fill="#7a4a24" />
      <path d={`M${x} ${y - 1.4}l.4 -1.6`} stroke="#5b3518" strokeWidth=".7" strokeLinecap="round" />
    </g>
  );
  return <svg viewBox="0 0 24 24" style={box(size, rot)} aria-hidden="true">{one(8.5, 8, -18)}{one(15.5, 11, 22)}</svg>;
}

function Drop({ size = 8 }) {
  return (
    <svg viewBox="0 0 24 24" style={box(size)} aria-hidden="true">
      <path d="M12 2C12 2 5 11 5 15.5a7 7 0 0 0 14 0C19 11 12 2 12 2Z" fill="rgba(160,205,255,.38)" stroke="rgba(200,230,255,.6)" strokeWidth="1" />
      <ellipse cx="9.4" cy="14.5" rx="1.4" ry="2.6" fill="rgba(255,255,255,.55)" />
    </svg>
  );
}

export function Snowflake({ size = 22, rot = 0, op }) {
  const arm = "M12 12V2.5M12 5.5 9.8 3.6M12 5.5l2.2-1.9M12 8.6 10.2 7M12 8.6 13.8 7";
  return (
    <svg viewBox="0 0 24 24" style={box(size, rot, op)} aria-hidden="true">
      <g stroke="var(--decor-snow)" strokeWidth="1.1" strokeLinecap="round" fill="none">
        {[0, 60, 120, 180, 240, 300].map((a) => <path key={a} d={arm} transform={`rotate(${a} 12 12)`} />)}
      </g>
    </svg>
  );
}

function Drift({ w = 46, flip }) {
  return (
    <svg viewBox="0 0 48 14" style={{ width: w, height: w * 14 / 48, display: "block", transform: flip ? "scaleX(-1)" : undefined }} aria-hidden="true">
      <path d="M0 14V7C5 2 10 4 15 3S25 0 30 3s10 1 13 4 5 3 5 7Z" fill="var(--decor-snow)" opacity=".9" />
      <path d="M4 8C9 5 13 6 18 5" stroke="rgba(255,255,255,.8)" strokeWidth="1" fill="none" strokeLinecap="round" />
    </svg>
  );
}

export function Flower({ size = 20, rot = 0, tone = 0, op }) {
  const c = ["#f4a7c0", "#ffffff", "#c9b3f2", "#f7c5d6"][tone % 4];
  return (
    <svg viewBox="0 0 24 24" style={box(size, rot, op)} aria-hidden="true">
      {[0, 72, 144, 216, 288].map((a) => <ellipse key={a} cx="12" cy="6.6" rx="3.4" ry="4.6" fill={c} stroke="rgba(150,80,110,.35)" strokeWidth=".5" transform={`rotate(${a} 12 12)`} />)}
      <circle cx="12" cy="12" r="2.6" fill="#f2c341" />
    </svg>
  );
}

// ---------------------------------------------------------------- placements

const Row = ({ children, style }) => <div style={{ display: "flex", alignItems: "flex-start", ...style }}>{children}</div>;
const Gap = ({ children, t = 0, l = 0 }) => <div style={{ marginTop: t, marginLeft: l }}>{children}</div>;

// one ornament per section corner, varied by the section's index
function sectionItem(s, i) {
  const left = i % 2 === 1;
  if (s === "autumn") return [left, [
    <Row><Leaf size={36} rot={25} tone={i} /><Gap t={20} l={-8}><Leaf size={21} rot={-60} tone={i + 2} op={.9} /></Gap></Row>,
    <Leaf size={34} rot={-35} tone={i} />,
    <Rowan size={42} rot={8} />,
    <Row><Acorns size={30} rot={-10} /><Gap t={14} l={-10}><Leaf size={19} rot={40} tone={3} op={.9} /></Gap></Row>,
  ][i % 4]];
  if (s === "winter") return [left, [
    <Row><Snowflake size={26} rot={10} /><Gap t={18} l={-4}><Snowflake size={14} rot={30} op={.8} /></Gap></Row>,
    <Drift w={54} />,
    <Row><Snowflake size={20} /><Gap t={4}><Drift w={44} flip /></Gap></Row>,
    <Snowflake size={24} rot={20} op={.9} />,
  ][i % 4]];
  return [left, [
    <Row><Flower size={24} tone={0} /><Gap t={16} l={-6}><Flower size={15} tone={1} rot={20} /></Gap></Row>,
    <Flower size={22} tone={2} rot={15} />,
    <Row><Flower size={18} tone={3} /><Gap t={10} l={-3}><Flower size={13} tone={1} /></Gap></Row>,
    <Flower size={20} tone={0} rot={-20} />,
  ][i % 4]];
}

// inside a section, first child: a zero-height anchor at the content box (the card's padding is 16px)
export function SectionDecor({ index }) {
  const s = useDecor();
  if (!s) return null;
  const [left, item] = sectionItem(s, index);
  const pad = s === "winter" && index % 4 !== 0 && index % 4 !== 3 ? -17 : -30; // drifts sit on the border
  return (
    <div className="decor-anchor" aria-hidden="true">
      <div className="decor" style={left ? { left: pad, top: pad } : { right: pad, top: pad }}>{item}</div>
      {s === "autumn" && index % 3 === 1 && (
        <div className="decor decor-drops" style={left ? { right: -10, top: 18 } : { left: -10, top: 22 }}>
          <Drop size={9} /><Gap t={3} l={4}><Drop size={6} /></Gap><Gap l={1}><Drop size={7} /></Gap>
        </div>
      )}
    </div>
  );
}

export function SeasonIcon({ size = 14, cold }) {
  const s = useDecor();
  if (!s) return null;
  if (cold || s === "winter") return <Snowflake size={size} />;
  return s === "autumn" ? <Leaf size={size} rot={-20} /> : <Flower size={size} />;
}

// fixed cluster in the bottom-left corner + the occasional falling one
export function DecorLayer({ still }) {
  const s = useDecor();
  const [fall, setFall] = useState(null);
  useEffect(() => {
    if (!s || still || window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
    let n = 0;
    const drop = () => setFall({ key: ++n, left: 8 + Math.random() * 80, sway: Math.random() < .5 ? -1 : 1, tone: n % 5 });
    const first = setTimeout(drop, 8000);
    const t = setInterval(drop, 55000);
    return () => { clearTimeout(first); clearInterval(t); };
  }, [s, still]);
  if (!s) return null;
  const item = (k, size, rot) => s === "autumn" ? <Leaf size={size} rot={rot} tone={k} /> : s === "winter" ? <Snowflake size={size} rot={rot} /> : <Flower size={size} rot={rot} tone={k} />;
  return <>
    <div className="decor decor-corner" aria-hidden="true">
      <Row style={{ alignItems: "flex-end" }}>{item(1, 34, -20)}<Gap l={-8}>{item(2, 24, 25)}</Gap><Gap l={-5}><div style={{ marginBottom: 16 }}>{item(0, 16, 70)}</div></Gap></Row>
    </div>
    {fall && (
      <div key={fall.key} className={"decor decor-fall" + (fall.sway < 0 ? " left" : "")} style={{ left: `${fall.left}vw` }}
        onAnimationEnd={() => setFall(null)} aria-hidden="true">
        <div className="decor-spin">{item(fall.tone, s === "autumn" ? 26 : 20, 0)}</div>
      </div>
    )}
  </>;
}

export function DecorToggle() {
  const { user, act } = useStore();
  const s = season();
  if (!s) return null;
  const off = !!user?.prefs?.decor_off;
  return (
    <button className={"ghost decor-toggle" + (off ? " off" : "")} aria-label="Сезонное оформление"
      title={off ? "Включить сезонное оформление" : "Выключить сезонное оформление"}
      onClick={() => act.savePrefs({ ...user.prefs, decor_off: !off })}>
      {s === "autumn" ? <Leaf size={16} rot={-20} /> : s === "winter" ? <Snowflake size={16} /> : <Flower size={16} />}
    </button>
  );
}
