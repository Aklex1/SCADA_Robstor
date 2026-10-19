// Temperature of a location over a chosen period: a line per sensor (and the street), or bars of the average
// per period; underneath — when heating / air conditioning worked (from the device history).
import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, getToken } from "../api.js";
import { can, useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";

const RANGES = [["6ч", 6], ["24ч", 24], ["3 дня", 72], ["7 дней", 168], ["30 дней", 720]];
const COLORS = ["#4c9cff", "#ff9a3c", "#26d07c", "#a78bfa", "#f5bd4f", "#ff5364", "#2dd4bf", "#f472b6", "#94a3b8"];
const H = 300, PAD = { l: 44, r: 12, t: 12, b: 28 };

const fmtTime = (d, spanH) => spanH <= 30
  ? d.toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit" })
  : d.toLocaleDateString("ru-RU", { day: "2-digit", month: "2-digit" }) + (spanH <= 100 ? " " + d.toLocaleTimeString("ru-RU", { hour: "2-digit" }) + "ч" : "");
const localInput = (d) => new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);

export function hasTempSensors(location) {
  return location.segments.some((s) => (s.nodes || []).some((n) => n.kind === "sensor" && !n.hidden &&
    ((n.unit || "").includes("°") || (n.ref || "").includes("temperature") || /_t$/.test(n.id) || /температур/i.test(n.name))));
}

// one decision of a scenario, short: what is on (valves / fans …) — for the table and the tooltip
const onList = (d) => Object.values(d.outputs || {}).flat().filter((o) => o.value === "on" || o.value === "heat" || o.value === "cool").map((o) => o.name);
const manualList = (d) => Object.values(d.outputs || {}).flat().filter((o) => !o.auto).map((o) => o.name);
const fmtDT = (t) => new Date(t).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });

export default function TempCharts({ location, onClose }) {
  const { user } = useStore();
  const isOp = can(user, "operator");
  const [decisions, setDecisions] = useState([]);
  const [decFilter, setDecFilter] = useState("");
  const [onlyChanges, setOnlyChanges] = useState(true);
  const [range, setRange] = useState(24);
  const [custom, setCustom] = useState(null); // {from, to} Date
  const [mode, setMode] = useState("line");
  const [data, setData] = useState(null);
  const [err, setErr] = useState("");
  const [hidden, setHidden] = useState(() => new Set());
  const [hover, setHover] = useState(null); // x in px
  const box = useRef(null);
  const [W, setW] = useState(900);

  useLayoutEffect(() => {
    const ro = new ResizeObserver(([e]) => setW(Math.max(320, Math.floor(e.contentRect.width))));
    if (box.current) ro.observe(box.current);
    return () => ro.disconnect();
  }, []);

  const period = useMemo(() => {
    if (custom) return custom;
    const to = new Date();
    return { from: new Date(to.getTime() - range * 3600e3), to };
  }, [range, custom]);

  useEffect(() => {
    setData(null); setErr("");
    const pts = mode === "bars" ? 48 : 300;
    api(`/api/charts/${encodeURIComponent(location.id)}?from=${period.from.toISOString()}&to=${period.to.toISOString()}&points=${pts}`)
      .then(setData).catch((e) => setErr(e.message));
    if (isOp) api(`/api/decisions/${encodeURIComponent(location.id)}?from=${period.from.toISOString()}&to=${period.to.toISOString()}`)
      .then((l) => setDecisions((l || []).map((r) => ({ ...r, t: new Date(r.ts).getTime(), d: r.data || {} })))).catch(() => setDecisions([]));
  }, [location.id, period, mode]);

  const spanH = (period.to - period.from) / 3600e3;
  const t0 = period.from.getTime(), t1 = period.to.getTime();
  const iw = W - PAD.l - PAD.r, ih = H - PAD.t - PAD.b;
  const x = (t) => PAD.l + ((t - t0) / (t1 - t0)) * iw;

  const series = (data?.series || []).map((s, i) => ({ ...s, color: s.street ? "#94a3b8" : COLORS[i % COLORS.length],
    pts: (s.points || []).map((p) => ({ t: new Date(p.ts).getTime(), v: p.avg, mn: p.min, mx: p.max })) }));
  const shown = series.filter((s) => !hidden.has(s.id) && s.pts.length);
  const vals = shown.flatMap((s) => s.pts.flatMap((p) => [p.mn, p.mx]));
  let lo = vals.length ? Math.floor(Math.min(...vals) - 0.5) : 15, hi = vals.length ? Math.ceil(Math.max(...vals) + 0.5) : 30;
  if (hi - lo < 4) { lo -= 1; hi += 1; }
  const y = (v) => PAD.t + (1 - (v - lo) / (hi - lo)) * ih;
  const yTicks = []; const step = hi - lo > 20 ? 5 : hi - lo > 8 ? 2 : 1;
  for (let v = Math.ceil(lo / step) * step; v <= hi; v += step) yTicks.push(v);
  const nTicks = Math.max(2, Math.min(8, Math.floor(iw / 110))); // Array.from's map has no 3rd argument: count it here
  const xTicks = Array.from({ length: nTicks + 1 }, (_, i) => t0 + ((t1 - t0) * i) / nTicks);

  // value of each shown series at the hovered time (last point at or before it)
  const hoverT = hover != null ? t0 + ((hover - PAD.l) / iw) * (t1 - t0) : null;
  const at = (s) => { let r = null; for (const p of s.pts) { if (p.t <= hoverT) r = p; else break; } return r; };

  // bars: average per bucket, side by side
  const buckets = useMemo(() => [...new Set(shown.flatMap((s) => s.pts.map((p) => p.t)))].sort((a, b) => a - b), [data, hidden]);
  const acts = (data?.activity || []).filter((a) => a.intervals.length);

  return (
    <Modal title={`Температура — ${location.name}`} onClose={onClose} wide>
      <div className="row" style={{ flexWrap: "wrap", gap: 8, marginBottom: 10 }}>
        {RANGES.map(([t, h]) => <button key={h} className={!custom && range === h ? "primary" : ""} onClick={() => { setCustom(null); setRange(h); }}>{t}</button>)}
        <span className="muted" style={{ marginLeft: 6 }}>с</span>
        <input type="datetime-local" value={localInput(period.from)} onChange={(e) => e.target.value && setCustom({ from: new Date(e.target.value), to: period.to })} />
        <span className="muted">по</span>
        <input type="datetime-local" value={localInput(period.to)} onChange={(e) => e.target.value && setCustom({ from: period.from, to: new Date(e.target.value) })} />
        <span style={{ flex: 1 }} />
        <button className={mode === "line" ? "primary" : ""} onClick={() => setMode("line")}>Линии</button>
        <button className={mode === "bars" ? "primary" : ""} onClick={() => setMode("bars")}>Столбцы</button>
        <button title="Все изменения датчиков, клапанов, вентиляторов, улица, подача ИТП и решения сценариев за период — CSV для Excel"
          onClick={async () => {
            try {
              const r = await fetch(`/api/analytics/${encodeURIComponent(location.id)}?from=${period.from.toISOString()}&to=${period.to.toISOString()}`,
                { headers: { Authorization: "Bearer " + getToken() } });
              if (!r.ok) throw new Error((await r.json().catch(() => ({}))).error || r.statusText);
              const a = document.createElement("a");
              a.href = URL.createObjectURL(await r.blob());
              a.download = `scada-${location.id}-${localInput(period.from).slice(0, 10)}.csv`;
              a.click();
              setTimeout(() => URL.revokeObjectURL(a.href), 5000);
            } catch (e) { setErr("Выгрузка: " + e.message); }
          }}>⬇ CSV для анализа</button>
      </div>
      <div className="row" style={{ flexWrap: "wrap", gap: 6, marginBottom: 8 }}>
        {series.map((s) => (
          <button key={s.id} className={"chip" + (hidden.has(s.id) ? " off" : "")} style={{ borderColor: s.color }}
            onClick={() => { const n = new Set(hidden); n.has(s.id) ? n.delete(s.id) : n.add(s.id); setHidden(n); }}>
            <span style={{ display: "inline-block", width: 10, height: 10, borderRadius: 5, background: s.color, marginRight: 6 }} />
            {s.name}{s.zone && s.zone !== s.name ? ` · ${s.zone}` : ""}{!s.pts.length ? " (нет данных)" : ""}
          </button>
        ))}
      </div>
      {err && <div className="err">{err}</div>}
      <div ref={box} style={{ width: "100%", position: "relative" }}>
        {!data && !err && <div className="muted" style={{ padding: 30 }}>Загрузка…</div>}
        {data && (
          <svg width={W} height={H} style={{ display: "block" }} onMouseMove={(e) => { const r = e.currentTarget.getBoundingClientRect(); const px = e.clientX - r.left; setHover(px >= PAD.l && px <= W - PAD.r ? px : null); }}
            onMouseLeave={() => setHover(null)}>
            {yTicks.map((v) => <g key={v}><line x1={PAD.l} x2={W - PAD.r} y1={y(v)} y2={y(v)} stroke="var(--border)" />
              <text x={PAD.l - 6} y={y(v) + 4} textAnchor="end" fontSize="11" fill="var(--muted)">{v}°</text></g>)}
            {xTicks.map((t) => <text key={t} x={x(t)} y={H - 8} textAnchor="middle" fontSize="11" fill="var(--muted)">{fmtTime(new Date(t), spanH)}</text>)}
            {mode === "line" && shown.map((s) => (
              <g key={s.id}>
                {spanH > 30 && <path d={s.pts.map((p, i) => `${i ? "L" : "M"}${x(p.t)},${y(p.mx)}`).join("") + s.pts.slice().reverse().map((p) => `L${x(p.t)},${y(p.mn)}`).join("") + "Z"}
                  fill={s.color} opacity="0.12" />}
                <path d={s.pts.map((p, i) => `${i ? "L" : "M"}${x(p.t)},${y(p.v)}`).join("") + (s.pts.length ? `L${x(Math.min(t1, Date.now()))},${y(s.pts[s.pts.length - 1].v)}` : "")}
                  fill="none" stroke={s.color} strokeWidth={s.street ? 1.5 : 2} strokeDasharray={s.street ? "5 4" : undefined} />
              </g>
            ))}
            {mode === "bars" && (() => {
              const bw = Math.max(2, (iw / Math.max(1, buckets.length)) * 0.8 / Math.max(1, shown.length));
              return shown.map((s, si) => s.pts.map((p) => (
                <rect key={s.id + p.t} x={x(p.t) + si * bw} y={y(p.v)} width={bw - 1} height={Math.max(1, y(lo) - y(p.v))} fill={s.color} opacity="0.85">
                  <title>{`${s.name}: ${p.v.toFixed(1)}° (мин ${p.mn.toFixed(1)}, макс ${p.mx.toFixed(1)}) — ${new Date(p.t).toLocaleString("ru-RU")}`}</title>
                </rect>)));
            })()}
            {hover != null && <line x1={hover} x2={hover} y1={PAD.t} y2={H - PAD.b} stroke="var(--muted)" strokeDasharray="3 3" />}
          </svg>
        )}
        {hover != null && data && (
          <div className="chart-tip" style={{ left: Math.min(hover + 12, W - 220) }}>
            <b>{new Date(hoverT).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" })}</b>
            {shown.map((s) => { const p = at(s); return p && <div key={s.id}><span style={{ color: s.color }}>●</span> {s.zone || s.name}: {p.v.toFixed(1)}°</div>; })}
            {acts.filter((a) => a.intervals.some(([f, t]) => new Date(f).getTime() <= hoverT && hoverT <= new Date(t).getTime())).map((a) =>
              <div key={a.id} className="muted">🔥 {a.name}</div>)}
            {[...new Set(decisions.map((x) => x.name))].map((name) => {
              let last = null;
              for (const x of decisions) { if (x.name !== name) continue; if (x.t <= hoverT) last = x; else break; }
              return last && <div key={name} style={{ marginTop: 2 }}>⚙ {name}: <b>{last.d.action || "—"}</b>{last.d.warning ? ` · ${last.d.warning}` : ""}</div>;
            })}
          </div>
        )}
      </div>
      {data && (
        <div style={{ marginTop: 8 }}>
          <div className="muted" style={{ fontSize: 12, marginBottom: 4 }}>Работа отопления и кондиционеров за период {acts.length ? "" : "— не включались"}</div>
          {acts.map((a) => (
            <div key={a.id} className="row" style={{ gap: 8, alignItems: "center", marginBottom: 2 }}>
              <span className="muted" style={{ width: PAD.l + 120, fontSize: 12, overflow: "hidden", whiteSpace: "nowrap", textOverflow: "ellipsis" }} title={a.name}>{a.name}</span>
              <svg width={W - PAD.l - 120} height={12} style={{ flex: "none" }}>
                <rect x="0" y="2" width={W - PAD.l - 120} height="8" fill="var(--panel2)" rx="3" />
                {a.intervals.map(([f, t, v], i) => {
                  const w0 = W - PAD.l - 120, xa = ((new Date(f) - t0) / (t1 - t0)) * w0, xb = ((new Date(t) - t0) / (t1 - t0)) * w0;
                  return <rect key={i} x={Math.max(0, xa)} y="2" width={Math.max(2, Math.min(w0, xb) - Math.max(0, xa))} height="8" rx="2"
                    fill={a.kind === "climate" ? (v === "cool" ? "#4c9cff" : "#ff9a3c") : "#ff9a3c"}>
                    <title>{`${a.name}: ${new Date(f).toLocaleString("ru-RU")} — ${new Date(t).toLocaleString("ru-RU")}${a.kind === "climate" ? " (" + v + ")" : ""}`}</title></rect>;
                })}
              </svg>
            </div>
          ))}
          {isOp && <DecisionTable decisions={decisions} filter={decFilter} setFilter={setDecFilter} onlyChanges={onlyChanges} setOnlyChanges={setOnlyChanges} />}
          <div className="hint">Точка графика — среднее за {data.bucket_sec >= 3600 ? `${Math.round(data.bucket_sec / 3600)} ч` : `${Math.round(data.bucket_sec / 60)} мин`}; в длинных периодах светлая полоса — разброс мин–макс. Пунктир — улица. Наведите курсор — значения и что работало в этот момент.</div>
        </div>
      )}
    </Modal>
  );
}

// «Решения регулятора»: what each scenario saw and decided (auto_log), newest first
function DecisionTable({ decisions, filter, setFilter, onlyChanges, setOnlyChanges }) {
  const names = [...new Set(decisions.map((x) => x.name))].sort();
  const rows = useMemo(() => {
    const prev = {};
    const out = [];
    for (const x of decisions) {
      if (filter && x.name !== filter) continue;
      const sig = JSON.stringify([x.d.action, x.d.warning, x.d.sp, x.d.enabled, onList(x.d), manualList(x.d)]);
      if (onlyChanges && prev[x.name] === sig) continue;
      prev[x.name] = sig;
      out.push(x);
    }
    return out.reverse().slice(0, 500);
  }, [decisions, filter, onlyChanges]);
  return (
    <div style={{ marginTop: 14 }}>
      <div className="row" style={{ gap: 8, flexWrap: "wrap", marginBottom: 6 }}>
        <b>Решения регулятора</b>
        <span className="muted" style={{ fontSize: 12 }}>{decisions.length ? `${decisions.length} записей за период` : "за период записей нет (журнал ведётся с 19.10, 14:28)"}</span>
        <span style={{ flex: 1 }} />
        <select value={filter} onChange={(e) => setFilter(e.target.value)}>
          <option value="">все сценарии</option>
          {names.map((n) => <option key={n} value={n}>{n}</option>)}
        </select>
        <label className="row" style={{ gap: 4, fontSize: 12 }}><input type="checkbox" checked={onlyChanges} onChange={(e) => setOnlyChanges(e.target.checked)} />только изменения</label>
      </div>
      {rows.length > 0 && (
        <div style={{ maxHeight: 320, overflow: "auto", border: "1px solid var(--border)", borderRadius: 8 }}>
          <table className="dec-table">
            <thead><tr><th>Время</th><th>Сценарий</th><th>Т, °C</th><th>Уставка</th><th>Решение</th><th>Включено</th><th>Причина / примечание</th></tr></thead>
            <tbody>
              {rows.map((x, i) => {
                const on = onList(x.d), man = manualList(x.d);
                return (
                  <tr key={i} className={x.d.warning ? "warn" : ""}>
                    <td className="mono">{fmtDT(x.t)}</td>
                    <td>{x.name}{!x.d.enabled ? <span className="muted"> (выкл)</span> : null}</td>
                    <td>{x.d.value != null ? x.d.value.toFixed(1) : "—"}</td>
                    <td>{x.d.sp != null ? x.d.sp : "—"}</td>
                    <td><b>{x.d.action || "—"}</b></td>
                    <td>{on.length ? on.join(", ") : <span className="muted">ничего</span>}</td>
                    <td>{[x.d.warning, man.length ? `в ручном: ${man.join(", ")}` : "",
                      Object.entries(x.d.input_age_s || {}).filter(([, v]) => v > 1800).map(([k, v]) => `датчик ${k} не обновлялся ${Math.round(v / 60)} мин`).join("; ")]
                      .filter(Boolean).join(" · ") || <span className="muted">—</span>}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
