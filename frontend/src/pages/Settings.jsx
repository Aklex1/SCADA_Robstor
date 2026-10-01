// Admin settings: Telegram bot + whitelist of chats with assigned locations.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";

const empty = { chat_id: "", name: "", locations: [], can_control: true, notify: true, active: true };

function SecurityCard() {
  const { toast, dispatch } = useStore();
  const [s, setS] = useState(null);
  useEffect(() => { api("/api/security").then(setS).catch(() => {}); }, []);
  if (!s) return null;
  const num = (k) => (e) => setS({ ...s, [k]: Number(e.target.value) });
  const save = async () => {
    try { const r = await api("/api/security", { method: "PUT", body: s }); setS(r); dispatch({ type: "security", data: r }); toast("Сохранено"); }
    catch (e) { toast(e.message, "error"); }
  };
  return (
    <section className="card" style={{ display: "grid", gap: 12, maxWidth: 760, marginBottom: 18 }}>
      <h2>Безопасность входа</h2>
      <div className="form-grid">
        <label>Автовыход после бездействия, мин (0 — выкл.)<input type="number" min="0" max="720" value={s.idle_min} onChange={num("idle_min")} /></label>
        <label>Блокировать после неверных паролей<input type="number" min="3" max="20" value={s.max_failed} onChange={num("max_failed")} /></label>
        <label>Блокировка на, мин<input type="number" min="1" max="1440" value={s.lock_min} onChange={num("lock_min")} /></label>
      </div>
      <div className="hint" style={{ marginTop: 0 }}>
        За минуту до автовыхода появляется предупреждение «Я здесь». Планшеты в залах не выходят никогда.
        Заблокированную учётную запись можно разблокировать досрочно в «Пользователи». Пароль, заданный администратором,
        пользователь меняет при первом входе. После смены пароля все остальные сеансы этого пользователя завершаются.
        Все входы с IP-адресами есть в «Пользователи» → «Журнал входов».
      </div>
      <div><button className="primary" onClick={save}>Сохранить</button></div>
    </section>
  );
}

function VoiceCard() {
  const { toast, dispatch } = useStore();
  const [v, setV] = useState(null);
  useEffect(() => { api("/api/voice").then(setV).catch(() => {}); }, []);
  if (!v) return null;
  const save = async (enabled) => {
    try { await api("/api/voice", { method: "PUT", body: { enabled } }); const n = await api("/api/voice"); setV(n); dispatch({ type: "voice", data: n }); toast(enabled ? "Робин включён" : "Робин выключен"); }
    catch (e) { toast(e.message, "error"); }
  };
  return (
    <section className="card" style={{ display: "grid", gap: 12, maxWidth: 760, marginBottom: 18 }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <h2>Голосовой помощник «Робин»</h2>
        <input type="checkbox" className="toggle" checked={v.enabled} onChange={(e) => save(e.target.checked)} />
      </div>
      <div className="hint" style={{ marginTop: 0 }}>
        Голосовое управление приборами для пользователей, которым оно включено в «Пользователи» (отдельная галочка у каждого).
        Команды выполняются с правами пользователя: только его локации и системы, только приборы в режиме «Ручной», всё — в журнал (источник «голос»).
        Распознавание речи — в браузере (Chrome/Edge/Яндекс; используется онлайн-сервис браузера), поэтому SCADA нужно открывать по защищённому адресу
        <b> https://&lt;адрес&gt;:8443</b> (браузер один раз предупредит о сертификате).
      </div>
    </section>
  );
}

export default function SettingsPage() {
  const { plant, toast } = useStore();
  const [d, setD] = useState(null);
  const [token, setToken] = useState("");
  const [form, setForm] = useState(null);
  const [contact, setContact] = useState(null);
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const load = () => api("/api/telegram").then(setD).catch((e) => toast(e.message, "error"));
  useEffect(() => { load(); const t = setInterval(load, 10000); return () => clearInterval(t); }, []);
  if (!d) return <div className="muted">Загрузка…</div>;

  const saveBot = async (patch) => {
    try {
      await api("/api/telegram", { method: "PUT", body: { enabled: d.enabled, notify_min_severity: d.notify_min_severity, token: token || null, admin_contact: d.admin_contact, ...patch } });
      setToken(""); toast("Сохранено"); setTimeout(load, 1500);
    } catch (e) { toast(e.message, "error"); }
  };
  const saveUser = async () => {
    const chat = Number(form.chat_id);
    if (!chat) return toast("Укажите chat id (число)", "error");
    try {
      await api(`/api/telegram/users/${chat}`, { method: "PUT", body: { ...form, chat_id: chat } });
      setForm(null); load();
    } catch (e) { toast(e.message, "error"); }
  };
  const del = async (u) => {
    if (!confirm(`Удалить доступ для ${u.name} (${u.chat_id})?`)) return;
    try { await api(`/api/telegram/users/${u.chat_id}`, { method: "DELETE" }); load(); } catch (e) { toast(e.message, "error"); }
  };
  const toggleLoc = (id) => setForm({ ...form, locations: form.locations.includes(id) ? form.locations.filter((x) => x !== id) : [...form.locations, id] });

  return (
    <>
      <div className="page-head"><div><h1>Настройки</h1><div className="subtitle">Безопасность входа, Telegram-бот: управление приборами и аварийные уведомления</div></div></div>

      <SecurityCard />
      <VoiceCard />

      <section className="card" style={{ display: "grid", gap: 12, maxWidth: 760, marginBottom: 18 }}>
        <h2>Telegram-бот</h2>
        <div className="row">
          <span className={"dot" + (d.status.running && !d.status.error ? "" : " bad")} />
          {d.status.running ? <span>Работает{d.status.username && <> · <a href={`https://t.me/${d.status.username}`} target="_blank" rel="noreferrer">@{d.status.username}</a></>}</span> : <span className="muted">Остановлен</span>}
          {d.status.error && <span className="err">{d.status.error}</span>}
        </div>
        <div className="row">
          <input type="password" placeholder={d.has_token ? `Токен задан (${d.token_masked}) — ввести новый` : "Токен бота от @BotFather"} value={token}
            onChange={(e) => setToken(e.target.value)} style={{ flex: 1, minWidth: 260 }} autoComplete="off" />
          <button className="primary" disabled={!token} onClick={() => saveBot({})}>Сохранить токен</button>
        </div>
        <div className="row">
          <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={d.enabled} onChange={(e) => saveBot({ enabled: e.target.checked })} />бот включён</label>
          <span className="muted" style={{ marginLeft: 16 }}>Уведомлять об авариях от уровня</span>
          <select value={d.notify_min_severity} onChange={(e) => saveBot({ notify_min_severity: e.target.value })}>
            <option value="warning">предупреждение</option><option value="major">серьёзная</option><option value="critical">критическая</option>
          </select>
        </div>
        <div className="row">
          <span className="muted">Контакт администратора для новых пользователей</span>
          <input value={contact ?? (d.admin_contact || "@Alex_mlr_dev")} onChange={(e) => setContact(e.target.value)} style={{ width: 200 }} />
          <button disabled={contact === null} onClick={() => { saveBot({ admin_contact: contact }); setContact(null); }}>Сохранить</button>
        </div>
        <div className="hint" style={{ marginTop: 0 }}>
          Незнакомому пользователю на /start бот отвечает: «Ваш ChatID: … Напишите администратору для добавления нового пользователя: {d.admin_contact || "@Alex_mlr_dev"}».<br />
          Создайте бота у @BotFather и вставьте токен. Пользователь пишет боту /start — бот ответит его chat id; добавьте его ниже и назначьте локации.
          Меню бота: локация → система (Освещение, Отопление, Шторы…) → прибор → действие. Правила те же, что в SCADA: блокировки сегментов, режим «Авто», журнал.
        </div>
      </section>

      <section className="card" style={{ padding: 0, overflow: "auto" }}>
        <div className="row" style={{ padding: 14, justifyContent: "space-between" }}>
          <h2>Белый список</h2>
          <button className="primary" onClick={() => setForm({ ...empty })}>+ Добавить chat id</button>
        </div>
        {form && (
          <div style={{ padding: "0 14px 14px", display: "grid", gap: 10 }}>
            <div className="row">
              <input placeholder="chat id" value={form.chat_id} disabled={form._edit} onChange={(e) => setForm({ ...form, chat_id: e.target.value.trim() })} style={{ width: 160 }} />
              <input placeholder="Имя (для журнала)" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
              <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={form.can_control} onChange={(e) => setForm({ ...form, can_control: e.target.checked })} />управление</label>
              <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={form.notify} onChange={(e) => setForm({ ...form, notify: e.target.checked })} />аварии</label>
              <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={form.active} onChange={(e) => setForm({ ...form, active: e.target.checked })} />активен</label>
            </div>
            <div className="daypick">
              {locs.map((l) => <button key={l.id} className={form.locations.includes(l.id) ? "sel" : ""} onClick={() => toggleLoc(l.id)}>{l.name} <span className="muted">· {l.floorName}</span></button>)}
            </div>
            <div className="row"><button className="primary" onClick={saveUser}>Сохранить</button><button onClick={() => setForm(null)}>Отмена</button></div>
          </div>
        )}
        <table>
          <thead><tr><th>chat id</th><th>Имя</th><th>Локации</th><th>Права</th><th>Последняя активность</th><th /></tr></thead>
          <tbody>
            {d.users.length === 0 && <tr><td colSpan={6} className="muted" style={{ padding: 24, textAlign: "center" }}>Пока никого</td></tr>}
            {d.users.map((u) => (
              <tr key={u.chat_id} style={u.active ? undefined : { opacity: 0.5 }}>
                <td className="mono">{u.chat_id}</td>
                <td>{u.name}</td>
                <td>{u.locations.map((id) => locs.find((l) => l.id === id)?.name || id).join(", ") || <span className="err">не назначены</span>}</td>
                <td>{u.can_control ? "управление" : "просмотр"}{u.notify ? " · аварии" : ""}</td>
                <td className="mono">{u.last_seen ? new Date(u.last_seen).toLocaleString("ru-RU") : "—"}</td>
                <td className="row"><button onClick={() => setForm({ ...u, _edit: true })}>Изменить</button><button className="danger" onClick={() => del(u)}>Удалить</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}
