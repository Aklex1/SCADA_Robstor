import React, { useEffect, useMemo, useState } from "react";
import { api } from "../api.js";
import { can, displayName, useStore, ROLE_RU, SYSTEMS_RU } from "../store.jsx";
import { allLocations } from "../components/MyInterface.jsx";

const fmt = (ts) => (ts ? new Date(ts).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", year: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }) : "");
const SEV_RU = { critical: "Критическая", major: "Серьёзная", warning: "Предупреждение", info: "Инфо" };
const SEV_CLS = { critical: "crit", major: "major", warning: "warning", info: "info" };
const CAT_RU = { command: "Команда", mode: "Режим", schedule: "Расписание", alarm: "Авария", auth: "Вход", system: "Система", config: "Настройка" };
const SRC_RU = { ui: "оператор", schedule: "расписание", auto: "автоматика", system: "система", telegram: "Telegram", voice: "голос (Робин)" };

// ---------------------------------------------------------------- Alarms
export function AlarmsPage() {
  const { alarms, user, act, nodes } = useStore();
  const [showHist, setShowHist] = useState(false);
  const [histRows, setHistRows] = useState([]);
  const isOp = can(user, "operator");
  useEffect(() => { if (showHist) api("/api/alarms?history=1").then((l) => setHistRows(l || [])); }, [showHist, alarms]);
  const hist = showHist ? histRows : null;
  const setHist = (v) => setShowHist(v !== null);
  const list = hist ?? alarms;
  const [watchOpen, setWatchOpen] = useState(false);
  const watchCount = (user.prefs?.alarm_watch || []).length + (user.prefs?.alarm_critical ? 1 : 0);
  return (
    <>
      <div className="page-head">
        <div><h1>Аварии и события</h1><div className="subtitle">Активные — не устранены или не квитированы оператором</div></div>
        <div className="row">
          <button className={hist === null ? "primary" : ""} onClick={() => setHist(null)}>Активные ({alarms.length})</button>
          <button className={hist !== null ? "primary" : ""} onClick={() => setHist([])}>История</button>
          {isOp && hist === null && <button onClick={() => act.ackAll()} disabled={!alarms.some((a) => !a.acked_at)}>Квитировать все</button>}
          {isOp && <button data-tour="alarm-watch" onClick={() => setWatchOpen((v) => !v)}>★ Мои избранные аварии ({watchCount})</button>}
        </div>
      </div>
      {isOp && watchOpen && <AlarmWatch onClose={() => setWatchOpen(false)} />}
      <div className="card" style={{ padding: 0, overflow: "auto" }}>
        <table>
          <thead><tr><th>Важность</th><th>Сообщение</th><th>Узел</th><th>Возникла</th><th>Устранена</th><th>Квитирована</th><th /></tr></thead>
          <tbody>
            {list.length === 0 && <tr><td colSpan={7} className="muted" style={{ padding: 30, textAlign: "center" }}>Нет аварий</td></tr>}
            {list.map((a) => (
              <tr key={a.id} style={!a.cleared_at ? { fontWeight: 600 } : undefined}>
                <td><span className={"badge " + SEV_CLS[a.severity]}>{SEV_RU[a.severity] || a.severity}</span></td>
                <td>{a.message}</td>
                <td className="muted">{nodes[a.node_id]?.name || a.node_id || "—"}</td>
                <td className="mono">{fmt(a.raised_at)}</td>
                <td className="mono">{a.cleared_at ? fmt(a.cleared_at) : <span style={{ color: "var(--red)" }}>активна</span>}</td>
                <td className="mono">{a.acked_at ? `${fmt(a.acked_at)} · ${a.acked_by}` : "—"}</td>
                <td>{isOp && !a.acked_at && <button onClick={() => act.ack(a.id)}>Квитировать</button>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

// Personal watch list: alarms of these devices pop up and must be acknowledged.
function AlarmWatch({ onClose }) {
  const { user, plant, act } = useStore();
  const prefs = user.prefs || {};
  const [sel, setSel] = useState(() => new Set(prefs.alarm_watch || []));
  const [crit, setCrit] = useState(!!prefs.alarm_critical);
  const [all, setAll] = useState(false);
  const [q, setQ] = useState("");
  const locs = allLocations(plant);
  const toggle = (id) => { const n = new Set(sel); n.has(id) ? n.delete(id) : n.add(id); setSel(n); };
  const save = async () => {
    if (await act.savePrefs({ ...prefs, alarm_watch: [...sel], alarm_critical: crit })) onClose();
  };
  return (
    <section className="card" style={{ display: "grid", gap: 10, marginBottom: 14 }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <h2>Мои избранные аварии</h2>
        <button className="ghost" onClick={onClose}>✕</button>
      </div>
      <div className="hint" style={{ marginTop: 0 }}>
        При аварии отмеченного прибора на любой странице SCADA появится окно со звуковым сигналом. Закрыть его можно только кнопкой
        «Квитировать». Список личный — другие пользователи его не видят.
      </div>
      <label className="pick" style={{ border: "1px solid var(--border)", borderRadius: 10 }}>
        <input type="checkbox" checked={crit} onChange={(e) => setCrit(e.target.checked)} />
        <b>Все критические аварии в моих локациях</b>
      </label>
      <div className="row">
        <input placeholder="Поиск прибора" value={q} onChange={(e) => setQ(e.target.value)} style={{ flex: 1 }} />
        <label className="row muted" style={{ gap: 6 }}><input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />все приборы (не только с настроенной аварией)</label>
      </div>
      <div className="pick-list" style={{ maxHeight: "45vh" }}>
        {locs.map((l) => l.segments.map((s) => {
          const nodes = (s.nodes || []).filter((n) => !n.hidden && (all || n.alarm || sel.has(n.full_id)) &&
            (!q || (n.name + displayName(user, n)).toLowerCase().includes(q.toLowerCase())));
          if (!nodes.length) return null;
          return (
            <div key={s.full_id}>
              <div className="ent-group">{l.name} · {s.name}</div>
              {nodes.map((n) => (
                <label key={n.full_id} className="pick">
                  <input type="checkbox" checked={sel.has(n.full_id)} onChange={() => toggle(n.full_id)} />
                  {displayName(user, n)}{n.zone ? <span className="muted"> · {n.zone}</span> : null}
                  {n.alarm && <span className={"badge " + (SEV_CLS[n.alarm.severity] || "warning")}>{n.alarm.message || SEV_RU[n.alarm.severity]}</span>}
                </label>
              ))}
            </div>
          );
        }))}
      </div>
      <div className="row" style={{ justifyContent: "flex-end" }}>
        <span className="muted grow">Выбрано приборов: {sel.size}</span>
        <button onClick={onClose}>Отмена</button>
        <button className="primary" onClick={save}>Сохранить</button>
      </div>
    </section>
  );
}

// ---------------------------------------------------------------- Journal
export function JournalPage() {
  const { journal, plant, nodes } = useStore();
  const [f, setF] = useState({ category: "", location: "", level: "", q: "" });
  const [rows, setRows] = useState([]);
  const [more, setMore] = useState(true);
  const live = !f.category && !f.location && !f.level && !f.q;
  const load = async (before) => {
    const p = new URLSearchParams({ ...f, limit: 200 });
    if (before) p.set("before", before);
    const l = (await api("/api/journal?" + p)) || [];
    setMore(l.length === 200);
    setRows((r) => (before ? [...r, ...l] : l));
  };
  useEffect(() => { load(); }, [f.category, f.location, f.level, f.q]);
  // merge live entries into unfiltered view
  const list = useMemo(() => {
    if (!live) return rows;
    const ids = new Set(rows.map((r) => r.id));
    return [...journal.filter((j) => !ids.has(j.id)), ...rows].sort((a, b) => b.id - a.id);
  }, [rows, journal, live]);
  const locs = plant.floors.flatMap((fl) => fl.locations);

  return (
    <>
      <div className="page-head"><div><h1>Журнал</h1><div className="subtitle">Все команды, режимы, расписания, аварии и входы — с пользователем и источником</div></div></div>
      <div className="filters">
        <select value={f.category} onChange={(e) => setF({ ...f, category: e.target.value })}>
          <option value="">Все категории</option>{Object.entries(CAT_RU).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </select>
        <select value={f.location} onChange={(e) => setF({ ...f, location: e.target.value })}>
          <option value="">Все локации</option>{locs.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
        </select>
        <select value={f.level} onChange={(e) => setF({ ...f, level: e.target.value })}>
          <option value="">Любой уровень</option><option value="info">Инфо</option><option value="warning">Предупреждение</option><option value="error">Ошибка</option>
        </select>
        <input placeholder="Поиск по тексту / пользователю" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} style={{ minWidth: 240 }} />
      </div>
      <div className="card" style={{ padding: 0, overflow: "auto", maxHeight: "calc(100vh - 260px)" }}>
        <table>
          <thead><tr><th>Время</th><th>Категория</th><th>Пользователь</th><th>Источник</th><th>Локация</th><th>Событие</th></tr></thead>
          <tbody>
            {list.map((e) => (
              <tr key={e.id} className={"lvl-" + e.level}>
                <td className="mono">{fmt(e.ts)}</td>
                <td>{CAT_RU[e.category] || e.category}</td>
                <td>{e.username || "—"}</td>
                <td className="muted">{SRC_RU[e.source] || e.source}</td>
                <td className="muted">{locs.find((l) => l.id === e.location)?.name || ""}</td>
                <td>{e.message}{e.node_id && nodes[e.node_id] ? "" : ""}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {more && <div style={{ padding: 12, textAlign: "center" }}><button onClick={() => load(rows[rows.length - 1]?.id)}>Показать ещё</button></div>}
      </div>
    </>
  );
}

// ---------------------------------------------------------------- Runtime (наработка)
const SYS_RU = { lighting: "Освещение", heating: "Отопление", hvac: "Кондиционирование", ventilation: "Вентиляция", equipment: "Оборудование", curtains: "Шторы" };

export function RuntimePage() {
  const { plant, nodes } = useStore();
  const today = new Date();
  const iso = (d) => d.toISOString().slice(0, 10);
  const [q, setQ] = useState({ from: iso(new Date(today.getTime() - 29 * 864e5)), to: iso(today), group: "system", location: "", system: "" });
  const [data, setData] = useState(null);
  useEffect(() => { api("/api/runtime?" + new URLSearchParams(q)).then(setData).catch(() => setData({ rows: [] })); }, [q]);
  const rows = data?.rows || [];
  const max = Math.max(1, ...rows.map((r) => r.hours));
  const locs = plant.floors.flatMap((f) => f.locations);
  const label = (k) => q.group === "system" ? (SYS_RU[k] || k) : q.group === "location" ? (locs.find((l) => l.id === k)?.name || k)
    : q.group === "node" ? (nodes[k] ? `${nodes[k].name} · ${locs.find((l) => l.id === nodes[k].location)?.name}`
      : <span className="muted" title={k}>удалённый прибор · {locs.find((l) => l.id === k.split(".")[0])?.name || k.split(".")[0]} <span className="mono" style={{ fontSize: 11 }}>({k.split(".").pop()})</span></span>) : k;
  const total = rows.reduce((a, r) => a + r.hours, 0);
  const perNode = q.group !== "node";
  const since = data?.since && data.since > q.from ? data.since : null; // accounting started after the chosen "from"
  const ru = (d) => d.split("-").reverse().join(".");

  return (
    <>
      <div className="page-head">
        <div><h1>Наработка</h1><div className="subtitle">Часы работы оборудования для аудита энергопотребления · сумма по всем узлам {total.toFixed(1)} ч</div></div>
      </div>
      <div className="filters">
        <input type="date" value={q.from} onChange={(e) => setQ({ ...q, from: e.target.value })} />
        <input type="date" value={q.to} onChange={(e) => setQ({ ...q, to: e.target.value })} />
        <select value={q.group} onChange={(e) => setQ({ ...q, group: e.target.value })}>
          <option value="system">По системам</option><option value="location">По локациям</option><option value="node">По узлам</option><option value="day">По дням</option>
        </select>
        <select value={q.location} onChange={(e) => setQ({ ...q, location: e.target.value })}>
          <option value="">Все локации</option>{locs.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
        </select>
        <select value={q.system} onChange={(e) => setQ({ ...q, system: e.target.value })}>
          <option value="">Все системы</option>{Object.entries(SYS_RU).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </select>
      </div>
      {since && (
        <div className="hint" style={{ margin: "0 0 10px" }}>
          Данные с {ru(since)}: наработка считается с первого запуска SCADA, за более ранние дни записей нет.
        </div>
      )}
      <div className="card" style={{ padding: 0, overflow: "auto" }}>
        <table>
          <thead><tr><th style={{ width: "26%" }}>{{ system: "Система", location: "Локация", node: "Узел", day: "День" }[q.group]}</th>
            <th title="Сумма часов всех узлов группы">Часы, сумма</th><th style={{ width: "28%" }} />
            {perNode && <th title="Сумма часов ÷ число узлов">В среднем на узел</th>}
            <th title="Среднее время работы одного узла за сутки (по дням с данными)">ч/сутки на узел</th>
            <th>Включений</th><th>Узлов</th></tr></thead>
          <tbody>
            {rows.length === 0 && <tr><td colSpan={7} className="muted" style={{ padding: 30, textAlign: "center" }}>Данные накапливаются — наработка считается каждую минуту</td></tr>}
            {rows.map((r) => (
              <tr key={r.key}>
                <td>{label(r.key)}</td>
                <td className="mono">{r.hours.toFixed(1)}</td>
                <td><div className="bar" style={{ width: `${(r.hours / max) * 100}%` }} /></td>
                {perNode && <td className="mono">{(r.hours / Math.max(1, r.nodes)).toFixed(1)}</td>}
                <td className="mono">{(r.hours / Math.max(1, r.node_days)).toFixed(1)}</td>
                <td className="mono">{r.starts}</td>
                <td className="mono">{r.nodes}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

// ---------------------------------------------------------------- Users (admin)
const ROLE_HINT = {
  admin: "всё, включая устройства, контроллеры, структуру, автоматизацию, пользователей и настройки",
  building_admin: "все этажи и локации: управление, режимы Авто/Ручной, расписания, уставки, квитирование аварий",
  location_admin: "то же, что администратор здания, но только в выбранных локациях (можно несколько)",
  user: "включение/выключение своих приборов в выбранных локациях (обычно офис); выбирает приборы сам",
  viewer: "только просмотр выбранных локаций",
  tablet: "планшет в зале: одна локация, вход по PIN, без выхода из системы, крупные кнопки; только ВКЛ/ВЫКЛ в режиме «Ручной»",
};
const SCOPED = ["location_admin", "user", "viewer", "tablet"];
// ready-made wall tablets; any other location can be chosen too
const TABLET_NAMES = { restoran: "Планшет в ресторане", office: "Планшет в офисе", cafe: "Планшет в кофейне", kitchen: "Планшет на кухне" };
const tabletName = (l) => TABLET_NAMES[l.id] || `Планшет: ${l.name}`;

function LoginLog() {
  const { toast } = useStore();
  const [f, setF] = useState({ user: "", ip: "", failed: false });
  const [rows, setRows] = useState([]);
  useEffect(() => {
    const p = new URLSearchParams({ user: f.user, ip: f.ip, failed: f.failed ? "1" : "", limit: 300 });
    const t = setTimeout(() => api("/api/logins?" + p).then((l) => setRows(l || [])).catch((e) => toast(e.message, "error")), 250);
    return () => clearTimeout(t);
  }, [f.user, f.ip, f.failed]);
  return (
    <section className="card" style={{ marginTop: 16, display: "grid", gap: 10 }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <h2>Журнал входов</h2>
        <div className="row">
          <input placeholder="Логин" value={f.user} onChange={(e) => setF({ ...f, user: e.target.value })} style={{ width: 140 }} />
          <input placeholder="IP" value={f.ip} onChange={(e) => setF({ ...f, ip: e.target.value })} style={{ width: 140 }} />
          <label className="row muted" style={{ gap: 6 }}><input type="checkbox" checked={f.failed} onChange={(e) => setF({ ...f, failed: e.target.checked })} />только неудачные</label>
        </div>
      </div>
      <div style={{ overflow: "auto", maxHeight: 420 }}>
        <table>
          <thead><tr><th>Время</th><th>Логин</th><th>IP</th><th>Результат</th><th>Браузер</th></tr></thead>
          <tbody>
            {rows.length === 0 && <tr><td colSpan={5} className="muted" style={{ padding: 20, textAlign: "center" }}>Нет записей</td></tr>}
            {rows.map((r) => (
              <tr key={r.id}>
                <td className="mono">{fmt(r.ts)}</td>
                <td><b>{r.username}</b></td>
                <td className="mono">{r.ip}</td>
                <td>{r.ok ? <span className="badge unlock">вход</span> : <span className="badge crit">{r.reason || "отказ"}</span>}</td>
                <td className="muted" style={{ fontSize: 11, maxWidth: 320, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }} title={r.user_agent}>{r.user_agent}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

export function UsersPage() {
  const { toast, user: me, plant } = useStore();
  const [list, setList] = useState([]);
  const [form, setForm] = useState(null);
  const [tabletMenu, setTabletMenu] = useState(false);
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const locName = (id) => locs.find((l) => l.id === id)?.name || id;
  const load = () => api("/api/users").then(setList).catch((e) => toast(e.message, "error"));
  useEffect(() => { load(); }, []);
  const isTab = form?.role === "tablet";
  const self = form?.id === me.id;
  const save = async () => {
    try {
      await api(form.id ? `/api/users/${form.id}` : "/api/users", { method: form.id ? "PUT" : "POST",
        body: { username: form.username, full_name: form.full_name, role: form.role, active: form.active,
          password: isTab ? "" : form.password || "", pin: isTab ? form.pin || "" : "", must_change_pw: form.must_change,
          locations: SCOPED.includes(form.role) ? form.locations : [], systems: form.role === "admin" ? [] : form.systems, voice: !!form.voice } });
      setForm(null); load(); toast("Сохранено");
    } catch (e) { toast(e.message, "error"); }
  };
  const del = async (u) => {
    if (!confirm(`Удалить пользователя ${u.username}?`)) return;
    try { await api(`/api/users/${u.id}`, { method: "DELETE" }); load(); } catch (e) { toast(e.message, "error"); }
  };
  const unlock = async (u) => {
    try { await api(`/api/users/${u.id}/unlock`, { method: "POST" }); load(); toast(`${u.username} разблокирован`); } catch (e) { toast(e.message, "error"); }
  };
  const toggleLoc = (id) => setForm({ ...form, locations: isTab ? [id] : form.locations.includes(id) ? form.locations.filter((x) => x !== id) : [...form.locations, id] });
  const toggleSys = (id) => setForm({ ...form, systems: form.systems.includes(id) ? form.systems.filter((x) => x !== id) : [...form.systems, id] });
  const blank = { username: "", full_name: "", role: "location_admin", password: "", pin: "", must_change: true, active: true, locations: [], systems: [], voice: false };
  const newTablet = (l) => {
    setTabletMenu(false);
    const taken = new Set(list.map((u) => u.username));
    let username = "tablet_" + l.id, i = 2;
    while (taken.has(username)) username = `tablet_${l.id}_${i++}`;
    // a tablet usually switches light and curtains only
    setForm({ ...blank, role: "tablet", username, full_name: tabletName(l), locations: [l.id], systems: ["lighting", "curtains"] });
  };
  const locked = (u) => u.locked_until && new Date(u.locked_until) > new Date();
  const locOK = !SCOPED.includes(form?.role) || (isTab ? form.locations.length === 1 : form.locations.length > 0);
  const secretOK = form?.id || (isTab ? /^\d{4,8}$/.test(form?.pin || "") : (form?.password || "").length >= 6);

  return (
    <>
      <div className="page-head">
        <div><h1>Пользователи</h1><div className="subtitle">Роли, зоны ответственности, права по системам, планшеты в залах. Интерфейс (вкладки, избранное, свои названия) каждый настраивает сам.</div></div>
        <div className="row" style={{ position: "relative" }}>
          <button onClick={() => setTabletMenu((v) => !v)}>+ Планшет ▾</button>
          {tabletMenu && (
            <div className="menu-pop">
              {["restoran", "office", "cafe"].map((id) => locs.find((l) => l.id === id)).filter(Boolean).map((l) => (
                <button key={l.id} onClick={() => newTablet(l)}><b>{tabletName(l)}</b></button>
              ))}
              <div className="muted" style={{ fontSize: 11, padding: "6px 10px 2px" }}>Другая локация</div>
              {locs.filter((l) => !["restoran", "office", "cafe"].includes(l.id)).map((l) => (
                <button key={l.id} onClick={() => newTablet(l)}>{tabletName(l)} <span className="muted">· {l.floorName}</span></button>
              ))}
            </div>
          )}
          <button className="primary" onClick={() => { setTabletMenu(false); setForm(blank); }}>+ Пользователь</button>
        </div>
      </div>
      {form && (
        <div className="card" style={{ marginBottom: 16, display: "grid", gap: 10, maxWidth: 820 }}>
          <h2>{form.id ? `Изменить: ${form.username}` : isTab ? "Новый планшет" : "Новый пользователь"}</h2>
          <div className="row">
            <input placeholder="Логин" value={form.username} disabled={!!form.id} onChange={(e) => setForm({ ...form, username: e.target.value })} />
            <input placeholder={isTab ? "Название планшета" : "ФИО"} value={form.full_name} onChange={(e) => setForm({ ...form, full_name: e.target.value })} style={{ minWidth: 240 }} />
          </div>
          <div className="row">
            <select value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value, locations: e.target.value === "tablet" ? form.locations.slice(0, 1) : form.locations })}>
              {Object.entries(ROLE_RU).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
            </select>
            {isTab ? (
              <input type="password" inputMode="numeric" autoComplete="new-password" placeholder={form.id ? "Новый PIN (не менять — пусто)" : "PIN: 4–8 цифр"}
                value={form.pin} onChange={(e) => setForm({ ...form, pin: e.target.value.replace(/\D/g, "").slice(0, 8) })} style={{ width: 200 }} />
            ) : (
              <input type="password" autoComplete="new-password" placeholder={form.id ? "Новый пароль (не менять — пусто)" : "Пароль (мин. 6)"}
                value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
            )}
            <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={form.active} onChange={(e) => setForm({ ...form, active: e.target.checked })} />активен</label>
            {form.role !== "viewer" && (
              <label className="row" style={{ gap: 6 }} title="Голосовые команды помощнику «Робин» (если модуль включён в «Настройках»)">
                <input type="checkbox" className="toggle" checked={!!form.voice} onChange={(e) => setForm({ ...form, voice: e.target.checked })} />голосовое управление (Робин)
              </label>
            )}
          </div>
          {!isTab && !self && (form.password || !form.id) && (
            <label className="row" style={{ gap: 6 }}>
              <input type="checkbox" checked={form.must_change} onChange={(e) => setForm({ ...form, must_change: e.target.checked })} />
              потребовать смену пароля при первом входе (рекомендуется)
            </label>
          )}
          <div className="hint" style={{ marginTop: 0 }}>{ROLE_RU[form.role]}: {ROLE_HINT[form.role]}</div>
          {SCOPED.includes(form.role) && (
            <div style={{ display: "grid", gap: 6 }}>
              <span className="muted" style={{ fontSize: 12 }}>{isTab ? "Локация планшета (основная, одна):" : "Локации (можно несколько):"}</span>
              <div className="daypick">
                {locs.map((l) => (
                  <button key={l.id} className={form.locations.includes(l.id) ? "sel" : ""} onClick={() => toggleLoc(l.id)}>
                    {l.name} <span className="muted">· {l.floorName}</span>
                  </button>
                ))}
              </div>
              {!locOK && <span className="err">{isTab ? "Выберите локацию планшета" : "Выберите хотя бы одну локацию"}</span>}
            </div>
          )}
          {form.role !== "admin" && (
            <div style={{ display: "grid", gap: 6 }}>
              <span className="muted" style={{ fontSize: 12 }}>Права на управление по системам (ничего не отмечено — все системы). Видно всё, управлять можно только отмеченными:</span>
              <div className="daypick">
                {Object.entries(SYSTEMS_RU).map(([id, name]) => (
                  <button key={id} className={form.systems.includes(id) ? "sel" : ""} onClick={() => toggleSys(id)}>{name}</button>
                ))}
              </div>
            </div>
          )}
          {(form.password || form.pin || !form.id) && (
            <div className="hint" style={{ marginTop: 0 }}>
              {isTab ? "PIN" : "Пароль"} задаёт администратор <b>{me.username}</b>{me.full_name ? ` (${me.full_name})` : ""}. Это сохранится в карточке пользователя и в журнале.
              {isTab && " На планшете: откройте SCADA → «Вход для планшета (PIN)» → логин планшета → PIN. Дальше браузер помнит планшет и спрашивает только PIN."}
            </div>
          )}
          <div className="row">
            <button className="primary" disabled={!locOK || !secretOK} onClick={save}>Сохранить</button>
            <button onClick={() => setForm(null)}>Отмена</button>
          </div>
        </div>
      )}
      <div className="card" style={{ padding: 0, overflow: "auto" }}>
        <table>
          <thead><tr><th>Логин</th><th>ФИО</th><th>Роль</th><th>Локации</th><th>Системы</th><th>Статус</th><th>Пароль задал</th><th>Последний вход</th><th /></tr></thead>
          <tbody>
            {list.map((u) => (
              <tr key={u.id}>
                <td><b>{u.username}</b></td><td>{u.full_name}</td><td>{ROLE_RU[u.role] || u.role}</td>
                <td>{SCOPED.includes(u.role) ? (u.locations || []).map(locName).join(", ") || <span className="err">не назначены</span> : <span className="muted">все</span>}</td>
                <td>{u.role !== "admin" && u.systems?.length ? u.systems.map((x) => SYSTEMS_RU[x] || x).join(", ") : <span className="muted">все</span>}</td>
                <td>
                  {u.active ? "активен" : <span className="muted">отключён</span>}
                  {locked(u) && <div><span className="badge crit">заблокирован до {new Date(u.locked_until).toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit" })}</span></div>}
                  {!locked(u) && u.failed_logins > 0 && <div className="muted" style={{ fontSize: 11 }}>неверных попыток: {u.failed_logins}</div>}
                  {u.must_change_pw && <div className="muted" style={{ fontSize: 11 }}>ждёт смены пароля</div>}
                  {u.voice && <div className="muted" style={{ fontSize: 11 }}>🎙 голос (Робин)</div>}
                </td>
                <td>{u.password_set_by ? <><b>{u.password_set_by === u.username ? "сам пользователь" : u.password_set_by}</b>
                  <div className="muted mono">{fmt(u.password_set_at)}</div></> : "—"}</td>
                <td className="mono">{fmt(u.last_login) || "—"}</td>
                <td className="row">
                  {(locked(u) || u.failed_logins > 0) && <button onClick={() => unlock(u)}>Разблокировать</button>}
                  <button onClick={() => setForm({ ...blank, ...u, password: "", pin: "", must_change: true, locations: u.locations || [], systems: u.systems || [] })}>Изменить</button>
                  {u.id !== me.id && <button className="danger" onClick={() => del(u)}>Удалить</button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <LoginLog />
    </>
  );
}
