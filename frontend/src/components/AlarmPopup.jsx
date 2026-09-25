// Pop-up for the user's watched alarms ("Аварии" → «Мои избранные аварии»).
// Shown for unacknowledged alarms of watched devices (or any critical one if chosen);
// it can only be closed by acknowledging. A short beep repeats while it is open.
import React, { useEffect, useRef } from "react";
import { can, displayName, useStore } from "../store.jsx";

const SEV_RU = { critical: "Критическая", major: "Серьёзная", minor: "Незначительная", warning: "Предупреждение", info: "Инфо" };

export function watchedAlarms(user, alarms) {
  const p = user?.prefs || {};
  const watch = new Set(p.alarm_watch || []);
  if (!watch.size && !p.alarm_critical) return [];
  return alarms
    .filter((a) => !a.acked_at && ((a.node_id && watch.has(a.node_id)) || (p.alarm_critical && a.severity === "critical")))
    .sort((x, y) => new Date(x.raised_at) - new Date(y.raised_at));
}

function useBeep(active) {
  const ctx = useRef(null);
  useEffect(() => {
    if (!active) return;
    const beep = () => {
      try {
        ctx.current ||= new (window.AudioContext || window.webkitAudioContext)();
        const c = ctx.current;
        if (c.state === "suspended") c.resume();
        [0, 0.25].forEach((d) => {
          const o = c.createOscillator(), g = c.createGain();
          o.type = "square"; o.frequency.value = 880;
          g.gain.setValueAtTime(0.0001, c.currentTime + d);
          g.gain.exponentialRampToValueAtTime(0.15, c.currentTime + d + 0.02);
          g.gain.exponentialRampToValueAtTime(0.0001, c.currentTime + d + 0.18);
          o.connect(g).connect(c.destination);
          o.start(c.currentTime + d); o.stop(c.currentTime + d + 0.2);
        });
      } catch {}
    };
    beep();
    const t = setInterval(beep, 3000);
    return () => clearInterval(t);
  }, [active]);
}

export default function AlarmPopup() {
  const { user, alarms, nodes, plant, act } = useStore();
  const list = can(user, "operator") ? watchedAlarms(user, alarms) : [];
  const a = list[0];
  useBeep(!!a);
  if (!a) return null;
  const node = nodes[a.node_id];
  const loc = plant?.floors.flatMap((f) => f.locations).find((l) => l.id === (a.location || node?.location));
  const fmt = (t) => new Date(t).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });
  return (
    <div className="alarm-pop" role="alertdialog" aria-live="assertive" key={a.id}>
      <div className="row" style={{ gap: 12 }}>
        <span className="ring-ico">🔔</span>
        <div>
          <h2>Авария: {SEV_RU[a.severity] || a.severity}</h2>
          <div className="muted">{fmt(a.raised_at)}{loc ? ` · ${loc.name}` : ""}</div>
        </div>
      </div>
      <div className="msg">{a.message}</div>
      {node && <div>Прибор: <b>{displayName(user, node)}</b></div>}
      <div className="muted">{a.cleared_at ? "Причина уже устранена — подтвердите, что вы в курсе." : "Авария активна."}</div>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <span className="muted">{list.length > 1 ? `Ещё в очереди: ${list.length - 1}` : ""}</span>
        <button className="danger" onClick={() => act.ack(a.id)}>Квитировать</button>
      </div>
    </div>
  );
}
