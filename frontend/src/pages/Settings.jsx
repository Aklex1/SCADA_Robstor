// Admin settings: Telegram bot + whitelist of chats with assigned locations.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { ruVoices, speak } from "../components/Voice.jsx";

const empty = { chat_id: "", name: "", locations: [], can_control: true, notify: true, active: true, topic: 0, controllers: [] };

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

const MALE_VOICE = /pavel|dmitr|maxim|yuri|artem|boris|nikolai|filipp|male/i;

// Other names of locations and sections for the voice («кафе», «разработчики»). Current names from
// «Структура» always work; these are extra.
function VoiceNames() {
  const { plant, toast } = useStore();
  const [names, setNames] = useState(null);
  const [open, setOpen] = useState(false);
  useEffect(() => { api("/api/voice/names").then(setNames).catch(() => setNames({})); }, []);
  if (!names) return null;
  const set = (id, val) => setNames({ ...names, [id]: val });
  const save = async () => {
    try { setNames(await api("/api/voice/names", { method: "PUT", body: names })); toast("Сохранено"); }
    catch (e) { toast(e.message, "error"); }
  };
  const count = Object.values(names).filter(Boolean).length;
  return (
    <div className="vnames">
      <button className="ghost vnames-head" onClick={() => setOpen(!open)}>
        <span>{open ? "▾" : "▸"} Другие названия локаций и разделов для голоса</span>
        <span className="muted">{count ? `задано: ${count}` : "не заданы"}</span>
      </button>
      {open && (
        <>
          <div className="muted" style={{ fontSize: 12 }}>
            Текущие названия из «Структуры» работают всегда, в любом падеже. Здесь — дополнительные, через запятую.
            Например, раздел «Освещение разработчики» → «разработчики, айти»; «Кофейня Robstor» → «кафе, первый этаж».
          </div>
          {plant.floors.flatMap((f) => f.locations).map((l) => (
            <div key={l.id} className="vnames-loc">
              <label><b>{l.name}</b>
                <input value={names[l.id] || ""} onChange={(e) => set(l.id, e.target.value)} placeholder="другие названия локации" /></label>
              {(l.segments || []).map((sg) => (
                <label key={sg.full_id} className="vnames-seg">{sg.name}
                  <input value={names[sg.full_id] || ""} onChange={(e) => set(sg.full_id, e.target.value)} placeholder="другие названия раздела" /></label>
              ))}
            </div>
          ))}
          <div><button className="primary" onClick={save}>Сохранить названия</button></div>
        </>
      )}
    </div>
  );
}

// «Искра, пошути»: own jokes in addition to the built-in ones, one per line
function VoiceJokes() {
  const { toast } = useStore();
  const [j, setJ] = useState(null);
  const [open, setOpen] = useState(false);
  useEffect(() => { api("/api/voice/jokes").then(setJ).catch(() => {}); }, []);
  if (!j) return null;
  const count = (j.own || "").split("\n").filter((l) => l.trim()).length;
  const save = async () => {
    try { const r = await api("/api/voice/jokes", { method: "PUT", body: { own: j.own } }); toast(`Сохранено: ${r.count}`); }
    catch (e) { toast(e.message, "error"); }
  };
  return (
    <div className="vnames">
      <button className="ghost vnames-head" onClick={() => setOpen(!open)}>
        <span>{open ? "▾" : "▸"} Шутки для «пошути»</span>
        <span className="muted">встроенных {j.builtin}, своих {count}</span>
      </button>
      {open && (
        <>
          <div className="muted" style={{ fontSize: 12 }}>Свои шутки — по одной на строку. Искра рассказывает их вперемешку со встроенными, без повторов.</div>
          <textarea rows={8} value={j.own || ""} onChange={(e) => setJ({ ...j, own: e.target.value })} placeholder="Одна шутка — одна строка" style={{ width: "100%", resize: "vertical" }} />
          <div><button className="primary" onClick={save}>Сохранить шутки</button></div>
        </>
      )}
    </div>
  );
}

// Heating season: when «отопление идёт», air conditioners with «Блокировать охлаждение…» (checkbox in their card) can't cool.
function SeasonCard() {
  const { season, nodes, act } = useStore();
  const [f, setF] = useState(null);
  useEffect(() => { if (season && !f) setF(season.params); }, [season]);
  if (!season || !f) return null;
  const num = (k) => (e) => setF({ ...f, [k]: Number(e.target.value) });
  const src = nodes[season.params.source];
  const blocked = (season.params.block || []).map((id) => nodes[id]).filter(Boolean);
  return (
    <section className="card" style={{ display: "grid", gap: 10, maxWidth: 760, marginBottom: 18 }}>
      <h2>Отопительный сезон</h2>
      <div className="row">
        <span className={"dot" + (season.active ? "" : " off")} />
        <b>{season.active ? "Отопление идёт" : "Отопления нет"}</b>
        <span className="muted">— {season.reason}</span>
      </div>
      <div className="hint" style={{ marginTop: 0 }}>
        Признак — температура подачи ИТП{src ? <> («{src.name}»{season.supply != null ? `, сейчас ${season.supply.toFixed(0)} °C` : ""})</> : ""}: выше верхнего порога —
        отопление идёт, ниже нижнего — нет; смена после задержки. Нет данных ИТП — по уличной температуре.
      </div>
      <div className="row" style={{ flexWrap: "wrap", gap: 10 }}>
        <label className="row" style={{ gap: 6 }}>Режим
          <select value={f.mode} onChange={(e) => setF({ ...f, mode: e.target.value })}>
            <option value="auto">авто по датчикам</option>
            <option value="on">принудительно: отопление идёт</option>
            <option value="off">принудительно: отопления нет</option>
          </select></label>
        <label className="row" style={{ gap: 6 }}>подача ≥ <input type="number" style={{ width: 64 }} value={f.on_above} onChange={num("on_above")} /> °C — идёт</label>
        <label className="row" style={{ gap: 6 }}>≤ <input type="number" style={{ width: 64 }} value={f.off_below} onChange={num("off_below")} /> °C — нет</label>
        <label className="row" style={{ gap: 6 }}>задержка <input type="number" style={{ width: 64 }} value={f.delay_min} onChange={num("delay_min")} /> мин</label>
        <label className="row" style={{ gap: 6 }}>без ИТП: улица &lt; <input type="number" style={{ width: 64 }} value={f.street_below} onChange={num("street_below")} /> °C</label>
        <button className="primary" onClick={() => act.seasonSave(f)}>Сохранить</button>
      </div>
      <div className="muted" style={{ fontSize: 13 }}>
        Блокировка охлаждения: {blocked.length ? blocked.map((n) => n.name).join(", ") : "ни у одного кондиционера"} (галочка в карточке кондиционера, раздел «Устройство»).
      </div>
    </section>
  );
}

function VoiceCard() {
  const { toast, dispatch } = useStore();
  const [v, setV] = useState(null);
  const [voices, setVoices] = useState([]);
  useEffect(() => { api("/api/voice").then(setV).catch(() => {}); }, []);
  useEffect(() => {
    const load = () => setVoices(ruVoices());
    load();
    try { window.speechSynthesis.onvoiceschanged = load; } catch {}
  }, []);
  if (!v) return null;
  const save = async (patch) => {
    const body = { enabled: v.enabled, name: v.name, gender: v.gender, voice: v.voice, rate: v.rate, tts: v.tts_choice, svoice: v.svoice, ...patch };
    try { await api("/api/voice", { method: "PUT", body }); const n = await api("/api/voice"); setV(n); dispatch({ type: "voice", data: n }); toast("Сохранено"); }
    catch (e) { toast(e.message, "error"); }
  };
  const female = voices.filter((x) => !MALE_VOICE.test(x.name));
  const male = voices.filter((x) => MALE_VOICE.test(x.name));
  const list = v.gender === "male" ? male : female;
  const sv = (v.server_voices || []).filter((x) => x.gender === v.gender);
  const preview = () => speak("Здравствуйте! Я " + v.name + ". Скажите, например: " + v.name + ", включи свет в переговорной.",
    { ...v, tts: v.tts_choice === "server" && v.svoice ? "server" : "browser" });
  return (
    <section className="card vcard" style={{ maxWidth: 760, marginBottom: 18 }}>
      <div className="row" style={{ justifyContent: "space-between" }}>
        <h2>Голосовой помощник «{v.name}»</h2>
        <label className="row" style={{ gap: 8, fontSize: 13 }}>
          <span className="muted">{v.enabled ? "включён" : "выключен"}</span>
          <input type="checkbox" className="toggle" checked={v.enabled} onChange={(e) => save({ enabled: e.target.checked })} />
        </label>
      </div>
      <div className="vcard-grid">
        <label>Имя (на него откликается)
          <input key={v.name} defaultValue={v.name} onBlur={(e) => e.target.value.trim() !== v.name && save({ name: e.target.value.trim() })} /></label>
        <label>Род голоса
          <select value={v.gender} onChange={(e) => save({ gender: e.target.value, voice: "", svoice: "" })}>
            <option value="female">женский</option><option value="male">мужской</option>
          </select></label>
        <label>Синтез речи
          <select value={v.tts_choice} onChange={(e) => save({ tts: e.target.value })}>
            <option value="server">Сервер SCADA</option>
            <option value="browser">Браузер устройства</option>
          </select></label>
        {v.tts_choice === "server" ? (
          <label>Голос
            <select value={v.svoice} onChange={(e) => save({ svoice: e.target.value })}>
              {!sv.length && <option value="">нет голосов этого рода</option>}
              {sv.map((x) => <option key={x.id} value={x.id}>{x.name}</option>)}
            </select></label>
        ) : (
          <label>Голос
            <select value={v.voice} onChange={(e) => save({ voice: e.target.value })}>
              <option value="">лучший доступный</option>
              {list.map((x) => <option key={x.name} value={x.name}>{x.name}</option>)}
            </select></label>
        )}
      </div>
      {v.tts_health && (() => {
        // state of the speech service on the server (downloading / loading / ready / error)
        const h = v.tts_health;
        const ru = (x) => !x ? "—" : x === "ready" ? "готов" : x === "loading" ? "загружается" : x === "downloading" ? "скачивается" : x;
        return (
          <div className={"hint" + (h.error || (h.errors || []).length ? " err" : "")} style={{ marginTop: 0 }}>
            Сервис голосов: {h.error ? h.error : <>Piper — {ru(h.piper_status)}{h.piper?.length ? ` (${h.piper.join(", ")})` : ""}; Vosk — {ru(h.vosk)}</>}
            {(h.errors || []).map((e, i) => <div key={i}>⚠ {e}</div>)}
            {!h.error && h.vosk !== "ready" && <div className="muted">Первый запуск: голоса (~1 ГБ) скачиваются на сервер, затем Vosk загружается ~2 мин. Обновите страницу позже.</div>}
          </div>
        );
      })()}
      <div className="vcard-play">
        <label>Скорость речи <b>{Number(v.rate || 1).toFixed(2)}</b>
          <input type="range" min="0.7" max="1.3" step="0.05" value={v.rate || 1} onChange={(e) => setV({ ...v, rate: Number(e.target.value) })}
            onMouseUp={() => save({})} onTouchEnd={() => save({})} /></label>
        <button className="primary" onClick={preview}>▶ Прослушать</button>
      </div>
      <VoiceNames />
      <VoiceJokes />
      <ul className="vcard-notes">
        <li><b>Сервер SCADA</b> — нейроголоса Vosk и Piper на сервере SCADA: бесплатно, без интернета (после первой загрузки), одинаково на всех устройствах.</li>
        <li><b>Браузер устройства</b> — голоса системы: лучше всего в Edge (Svetlana, Dariya). {voices.length ? `В этом браузере русских голосов: ${voices.length}.` : ""}</li>
        <li>Доступ — галочка «голосовое управление» у пользователя; команды выполняются с его правами и пишутся в журнал. Команды больше чем на 5 приборов — только после «да».</li>
        <li>Микрофон — только по адресу <b>https://&lt;адрес&gt;:8443</b> (на ПК SCADA — http://localhost:8090).</li>
      </ul>
    </section>
  );
}

export default function SettingsPage() {
  const { plant, toast } = useStore();
  const [d, setD] = useState(null);
  const [token, setToken] = useState("");
  const [form, setForm] = useState(null);
  const [contact, setContact] = useState(null);
  const [proxy, setProxy] = useState(null); // bot proxy being edited
  const [drvChat, setDrvChat] = useState(null); // controller alerts chat being edited
  const [supers, setSupers] = useState(null); // full-access people being edited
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
      <SeasonCard />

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
        <div className="row">
          <span className="muted" title="Если сервер SCADA не видит api.telegram.org — бот ходит через этот прокси (только бот)">Прокси для Telegram</span>
          <input value={proxy ?? (d.proxy || "")} placeholder="не нужен" onChange={(e) => setProxy(e.target.value)} style={{ width: 240 }} />
          <button disabled={proxy === null} onClick={() => { saveBot({ proxy }); setProxy(null); }}>Сохранить</button>
        </div>
        <RelayKey seen={d.relay_seen} relay={d.proxy === "relay"} />
        <div className="row">
          <span className="muted" title="Из любого разрешённого чата: все локации и управление даже в «Авто» (прибор переводится в «Ручной»)">Полный доступ через бота</span>
          <input value={supers ?? (d.super_users || []).map((s) => "@" + s).join(", ")} placeholder="@username, …"
            onChange={(e) => setSupers(e.target.value)} style={{ width: 240 }} />
          <button disabled={supers === null} onClick={() => {
            saveBot({ super_users: supers.split(/[,\s]+/).map((x) => x.replace(/^@/, "").trim()).filter(Boolean) }); setSupers(null);
          }}>Сохранить</button>
        </div>
        <div className="row">
          <span className="muted" title="Нет связи с контроллером дольше минуты → сообщение; восстановление → сообщение с длительностью перерыва">Связь с контроллерами → чат</span>
          <input value={drvChat ?? (d.driver_chat || "")} placeholder="ChatID или ChatID:тема" onChange={(e) => setDrvChat(e.target.value)} style={{ width: 240 }} />
          <button disabled={drvChat === null} onClick={() => { saveBot({ driver_chat: drvChat }); setDrvChat(null); }}>Сохранить</button>
          <button disabled={!d.driver_chat || drvChat !== null} title="Пробное сообщение в этот чат / тему" onClick={async () => {
            try { await api("/api/telegram/driver-test", { method: "POST", body: {} }); toast("Отправлено"); } catch (e) { toast(e.message, "error"); }
          }}>✉ Тест</button>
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
              <label className="row" style={{ gap: 6 }} title="Группа с темами: номер темы для аварий и напоминаний (из ссылки t.me/c/…/<тема>); 0 — «Общее»">тема
                <input type="number" min="0" value={form.topic || 0} onChange={(e) => setForm({ ...form, topic: Number(e.target.value) || 0 })} style={{ width: 70 }} /></label>
              <label className="row" style={{ gap: 6 }} title="Для группы: кто из участников может управлять через бота (@username через запятую). Пусто — все участники.">управляют
                <input value={(form.controllers || []).map((c) => "@" + c).join(", ")} placeholder="все участники"
                  onChange={(e) => setForm({ ...form, controllers: e.target.value.split(/[,\s]+/).map((x) => x.replace(/^@/, "").trim()).filter(Boolean) })} style={{ width: 200 }} /></label>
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
                <td>{u.can_control ? "управление" : "просмотр"}{u.notify ? " · аварии" : ""}{u.topic ? ` · тема ${u.topic}` : ""}{u.controllers?.length ? ` · управляют: ${u.controllers.map((c) => "@" + c).join(", ")}` : ""}</td>
                <td className="mono">{u.last_seen ? new Date(u.last_seen).toLocaleString("ru-RU") : "—"}</td>
                <td className="row"><button onClick={() => setForm({ ...u, _edit: true })}>Изменить</button>
                  <button title="Отправить в этот чат тестовое сообщение" onClick={async () => {
                    const text = prompt("Текст тестового сообщения", "⚠️ <b>Предупреждение (тест):</b> вытяжка кухни не отключена.");
                    if (text == null) return;
                    try { await api(`/api/telegram/users/${u.chat_id}/test`, { method: "POST", body: { text } }); toast("Отправлено в " + u.name); } catch (e) { toast(e.message, "error"); }
                  }}>✉ Тест</button><button className="danger" onClick={() => del(u)}>Удалить</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}

// Telegram relay agent (tgproxy -relay on a PC that connects OUT to the server): its key, shown on request
function RelayKey({ seen, relay }) {
  const { toast } = useStore();
  const [key, setKey] = useState(null);
  const ago = seen && !seen.startsWith("0001") ? Math.round((Date.now() - new Date(seen).getTime()) / 1000) : null;
  const show = () => api("/api/telegram/relay-key").then((r) => setKey(r.key)).catch((e) => toast(e.message, "error"));
  return (
    <div className="row" style={{ flexWrap: "wrap", gap: 8 }}>
      <span className="muted" title="Прокси = relay: бот ходит в Telegram через ПК, который сам подключается к серверу (tgproxy -relay … -key-file …)">
        Посредник на ПК (relay)
      </span>
      <span className={ago != null && ago < 90 ? "" : "muted"}>
        {ago != null && ago < 90 ? "● подключён" : ago != null ? `нет связи ${Math.round(ago / 60)} мин` : "не подключался"}{relay ? "" : " · не используется"}
      </span>
      {key ? <>
        <input readOnly value={key} style={{ width: 380, fontFamily: "monospace" }} onFocus={(e) => e.target.select()} />
        <button onClick={() => navigator.clipboard?.writeText(key).then(() => toast("Ключ скопирован"))}>Копировать</button>
        <button onClick={() => setKey(null)}>Скрыть</button>
      </> : <button onClick={show}>Показать ключ</button>}
    </div>
  );
}
