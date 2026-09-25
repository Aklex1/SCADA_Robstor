// Settings of the kitchen ventilation controller (JetHome 172.16.55.135:5000), proxied by the backend.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { can, useStore } from "../store.jsx";

const DAYS = ["Пн", "Вт", "Ср", "Чт", "Пт", "Сб", "Вс"];

export default function KitchenSettings() {
  const { user, toast } = useStore();
  const isOp = can(user, "operator"), isAdmin = can(user, "admin");
  const [s, setS] = useState(null);
  const [sched, setSched] = useState([]);
  const [time, setTime] = useState(null);
  const [diag, setDiag] = useState(null);
  const [f, setF] = useState({ day: "Пн", on: "09:00", off: "20:00", inletSpeed: 50, outletSpeed: 50 });
  const [iso, setIso] = useState("");
  const [open, setOpen] = useState(false);

  const load = () => {
    api("/api/kitchen/settings").then(setS).catch(() => {});
    api("/api/kitchen/get_schedule").then((l) => setSched(l || [])).catch(() => {});
    api("/api/kitchen/controller_time").then(setTime).catch(() => {});
  };
  useEffect(() => { if (open) load(); }, [open]);
  const post = async (path, body, ok = "Готово") => {
    try { await api(`/api/kitchen/${path}`, { method: "POST", body }); toast(ok); load(); }
    catch (e) { toast(e.message, "error"); }
  };

  return (
    <section className="card" style={{ gridColumn: "1 / -1" }}>
      <div className="seg-head">
        <h2>Настройки контроллера кухни</h2>
        <span className="grow" />
        <button onClick={() => setOpen(!open)}>{open ? "Свернуть" : "Открыть"}</button>
      </div>
      {open && (
        <div style={{ display: "grid", gap: 18 }}>
          <div className="reg">
            <h3 style={{ margin: 0 }}>Расписание (контроллер кухни)</h3>
            <div className="hint" style={{ marginTop: 0 }}>Работает на самом контроллере кухни, когда его «Ручной режим» выключен. Время — системное время контроллера.</div>
            <table>
              <thead><tr><th>#</th><th>День</th><th>Вкл</th><th>Выкл</th><th>Вытяжка %</th><th>Приток %</th><th /></tr></thead>
              <tbody>
                {sched.map((x, i) => (
                  <tr key={i}><td>{i + 1}</td><td>{x.day}</td><td className="mono">{x.on}</td><td className="mono">{x.off}</td>
                    <td>{x.outletSpeed}</td><td>{x.inletSpeed}</td>
                    <td>{isOp && <button className="danger" onClick={() => confirm(`Удалить строку ${i + 1}?`) && post("remove_schedule", { index: i }, "Удалено")}>Удалить</button>}</td></tr>
                ))}
              </tbody>
            </table>
            {isOp && (
              <div className="row">
                <select value={f.day} onChange={(e) => setF({ ...f, day: e.target.value })}>{DAYS.map((d) => <option key={d}>{d}</option>)}</select>
                <input type="time" value={f.on} onChange={(e) => setF({ ...f, on: e.target.value })} />
                <input type="time" value={f.off} onChange={(e) => setF({ ...f, off: e.target.value })} />
                <label className="row" style={{ gap: 4 }}>Вытяжка<input type="number" min="0" max="100" value={f.outletSpeed} style={{ width: 70 }} onChange={(e) => setF({ ...f, outletSpeed: Number(e.target.value) })} />%</label>
                <label className="row" style={{ gap: 4 }}>Приток<input type="number" min="0" max="100" value={f.inletSpeed} style={{ width: 70 }} onChange={(e) => setF({ ...f, inletSpeed: Number(e.target.value) })} />%</label>
                <button className="primary" onClick={() => post("add_schedule", f, "Добавлено")}>Добавить</button>
              </div>
            )}
          </div>

          <div className="reg">
            <h3 style={{ margin: 0 }}>Режим гриля</h3>
            <div className="hint" style={{ marginTop: 0 }}>После включения гриля: приток и вытяжка 100%, клапан гриля открыт, пароконвектор закрыт; по окончании пароконвектор снова открывается.</div>
            <div className="row">
              <span className="muted">Длительность, мин</span>
              <input type="number" min="1" max="600" value={s?.grille_boost_minutes ?? ""} disabled={!isAdmin} style={{ width: 90 }}
                onChange={(e) => setS({ ...s, grille_boost_minutes: Number(e.target.value) })} />
              {isAdmin && <button className="primary" onClick={() => post("settings", { grille_boost_minutes: s.grille_boost_minutes }, "Сохранено")}>Сохранить</button>}
            </div>
          </div>

          <div className="reg">
            <h3 style={{ margin: 0 }}>Время контроллера</h3>
            <div className="row">
              <span className="muted">Сейчас на контроллере:</span><b className="mono">{time ? `${time.date} ${time.time}` : "—"}</b>
              <button className="ghost" onClick={load}>🔄</button>
            </div>
            {isAdmin && (
              <div className="row">
                <input type="datetime-local" step="1" value={iso} onChange={(e) => setIso(e.target.value)} />
                <button disabled={!iso} onClick={() => post("controller_time", { iso }, "Время установлено")}>Применить время</button>
                <button onClick={() => post("controller_time/ntp", {}, "Синхронизация NTP запущена")}>Синхронизировать NTP</button>
              </div>
            )}
          </div>

          <div className="reg">
            <h3 style={{ margin: 0 }}>Связь с main.py (JetHome)</h3>
            <div className="row">
              <span className="muted">Базовый URL</span>
              <input value={s?.jethome_api_base ?? ""} disabled={!isAdmin} style={{ minWidth: 240 }} onChange={(e) => setS({ ...s, jethome_api_base: e.target.value })} />
              {isAdmin && <button onClick={() => confirm("Изменить адрес main.py на контроллере кухни?") && post("settings", { jethome_api_base: s.jethome_api_base }, "Сохранено")}>Сохранить URL</button>}
              <button onClick={() => api("/api/kitchen/jethome_diag").then(setDiag).catch((e) => toast(e.message, "error"))}>Проверить MQTT (диагностика)</button>
            </div>
            {diag && <pre className="mono" style={{ whiteSpace: "pre-wrap", maxHeight: 260, overflow: "auto", background: "var(--room)", padding: 10, borderRadius: 8 }}>{JSON.stringify(diag.device_states || diag, null, 2)}</pre>}
          </div>
        </div>
      )}
    </section>
  );
}
