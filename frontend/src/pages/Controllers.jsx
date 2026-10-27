// Admin: field controllers (Home Assistant, JetHub MQTT, JetHub ventilation app) — add / test / edit / disable / delete.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { RelaysWindow, Rs485Window, ZigbeeWindow } from "../components/ServiceTools.jsx";
import { ReplaceWizard, SshWindow } from "../components/ReplaceWizard.jsx";

const TYPE_RU = { ha: "Home Assistant", jethub_mqtt: "JetHub MQTT", kitchen_vent: "JetHub вентиляция", modbus: "Modbus / RS-485" };

const PERIODS = [[1, "каждый день"], [3, "раз в 3 дня"], [7, "раз в неделю"], [14, "раз в 2 недели"], [30, "раз в месяц"]];

// scheduled backup of the controller's full configuration
function BackupCell({ c, b, reload }) {
  const { toast } = useStore();
  const [busy, setBusy] = useState(false);
  if (!b) return <span className="muted">—</span>;
  if (!b.supported) return <span className="muted" title="Для этого типа контроллера выгрузка конфигурации не поддерживается">не поддерживается</span>;
  const save = async (cfg) => {
    try { await api(`/api/controller-backups/${encodeURIComponent(c.id)}`, { method: "PUT", body: { ...b.config, ...cfg } }); reload(); }
    catch (e) { toast(e.message, "error"); }
  };
  const run = async () => {
    setBusy(true);
    try {
      const st = await api(`/api/controller-backups/${encodeURIComponent(c.id)}/run`, { method: "POST" });
      toast(`Бэкап готов: ${st.files} файлов`);
    } catch (e) { toast(e.message, "error"); }
    setBusy(false); reload();
  };
  const st = b.status || {};
  const fmtD = (t) => new Date(t).toLocaleString("ru-RU", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });
  return (
    <div style={{ display: "grid", gap: 4, minWidth: 210 }}>
      <label className="row" style={{ gap: 6 }}>
        <input type="checkbox" checked={b.config.enabled} onChange={(e) => save({ enabled: e.target.checked })} />
        <select value={b.config.days} disabled={!b.config.enabled} onChange={(e) => save({ days: Number(e.target.value) })}>
          {PERIODS.map(([d, t]) => <option key={d} value={d}>{t}</option>)}
        </select>
      </label>
      {b.native && (
        <label className="row" style={{ gap: 6, fontSize: 12 }} title="Штатный архив Home Assistant: интеграции, устройства, пароли, дополнения — нужен для замены HA. Хранится в 2 последних копиях.">
          <input type="checkbox" checked={b.config.full} disabled={!b.config.enabled} onChange={(e) => save({ full: e.target.checked })} />полный архив HA
        </label>
      )}
      <div className="row" style={{ gap: 6 }}>
        <button disabled={busy || b.running || !c.enabled} onClick={run} title="Выгрузить полную конфигурацию сейчас">{busy || b.running ? "Выгрузка…" : "Сделать сейчас"}</button>
      </div>
      {st.at && (
        <div style={{ fontSize: 11 }} title={st.dir || st.error}>
          {st.ok ? <span style={{ color: "var(--green)" }}>✓ {fmtD(st.at)} · {st.files} файлов, {(st.bytes / 1024).toFixed(0)} КБ</span>
            : <span style={{ color: "var(--red)" }}>✗ {fmtD(st.at)}: {st.error}</span>}
          {st.note && <div className="muted" title={st.note}>с замечаниями</div>}
        </div>
      )}
      {b.next && b.config.enabled && <div className="muted" style={{ fontSize: 11 }}>следующий: {fmtD(b.next)}</div>}
    </div>
  );
}

function Form({ initial, types, onDone }) {
  const { toast } = useStore();
  const [f, setF] = useState(initial);
  const [test, setTest] = useState(null);
  const [busy, setBusy] = useState(false);
  const t = types.find((x) => x.type === f.type) || {};
  const isNew = !f.id;
  const set = (k, v) => { setF({ ...f, [k]: v }); setTest(null); };

  const doTest = async () => {
    setBusy(true); setTest({ message: "Проверяю связь… (до 12 с)" });
    try { setTest(await api("/api/controllers/test", { method: "POST", body: f })); }
    catch (e) { setTest({ ok: false, message: e.message }); }
    setBusy(false);
  };
  const save = async () => {
    setBusy(true);
    try {
      await api(isNew ? "/api/controllers" : `/api/controllers/${encodeURIComponent(f.id)}`, { method: isNew ? "POST" : "PUT", body: f });
      toast(isNew ? "Контроллер добавлен" : "Сохранено, переподключаю");
      onDone();
    } catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };

  return (
    <section className="card" style={{ display: "grid", gap: 12, marginBottom: 18 }}>
      <h2>{isNew ? "Новый контроллер" : `Изменить «${initial.title}»`}</h2>
      <div className="form-grid">
        <label>Тип
          <select value={f.type} disabled={!isNew} onChange={(e) => set("type", e.target.value)}>
            {types.map((x) => <option key={x.type} value={x.type}>{x.title}</option>)}
          </select>
        </label>
        <label>Название<input value={f.title} onChange={(e) => set("title", e.target.value)} placeholder="Например: HA 2 этаж" /></label>
        <label>Адрес<input value={f.url} onChange={(e) => set("url", e.target.value)} placeholder={t.url_hint} /></label>
        {f.type === "jethub_mqtt" && <label>Логин MQTT<input value={f.username} onChange={(e) => set("username", e.target.value)} placeholder="пусто — без логина" autoComplete="off" /></label>}
        {t.secret && (
          <label>{t.secret}
            <input type="password" value={f.secret} autoComplete="new-password" onChange={(e) => set("secret", e.target.value)}
              placeholder={!isNew && initial.has_secret ? `задан (${initial.secret_masked}) — пусто = не менять` : ""} />
          </label>
        )}
      </div>
      <div className="row">
        {f.type === "jethub_mqtt" && (
          <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={f.bridge} onChange={(e) => set("bridge", e.target.checked)} />
            на JetHub работает Modbus-мост SCADA (можно добавлять реле по адресу)</label>
        )}
        <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={f.enabled} onChange={(e) => set("enabled", e.target.checked)} />включён</label>
      </div>
      {test && <div className={test.ok ? "test-ok" : test.ok === false ? "err" : "muted"}>{test.ok ? "✓ " : test.ok === false ? "✕ " : ""}{test.message}</div>}
      <div className="row">
        <button onClick={doTest} disabled={busy || !f.url}>Проверить связь</button>
        <button className="primary" onClick={save} disabled={busy || !f.title.trim() || !f.url.trim()}>{isNew ? "Добавить" : "Сохранить"}</button>
        <button onClick={onDone}>Отмена</button>
      </div>
      <div className="hint" style={{ marginTop: 0 }}>
        Токены и пароли хранятся в базе зашифрованными и не показываются целиком. После сохранения контроллер подключается сразу —
        его устройства появятся источником в «Устройства → Добавить устройство».
      </div>
    </section>
  );
}

export default function ControllersPage() {
  const { toast } = useStore();
  const [data, setData] = useState(null);
  const [form, setForm] = useState(null);
  const [svc, setSvc] = useState(null); // {kind: "zigbee" | "rs485", driver}
  const [backups, setBackups] = useState({});
  const loadBackups = () => api("/api/controller-backups").then((l) => setBackups(Object.fromEntries((l || []).map((x) => [x.id, x])))).catch(() => {});
  useEffect(() => { loadBackups(); const t = setInterval(loadBackups, 15000); return () => clearInterval(t); }, []);
  const load = () => api("/api/controllers").then(setData).catch((e) => toast(e.message, "error"));
  useEffect(() => { load(); const t = setInterval(load, 10000); return () => clearInterval(t); }, []);
  if (!data) return <div className="muted">Загрузка…</div>;

  const del = async (c) => {
    let q = "";
    if (c.devices > 0) {
      const ok = confirm(`К «${c.title}» привязано устройств: ${c.devices}` +
        (c.automations?.length ? `\nИспользуются в сценариях: ${c.automations.join(", ")}` : "") +
        `\n\nУдалить контроллер ВМЕСТЕ с его устройствами?\n(устройства удаляются мягко — их можно восстановить, если контроллер вернуть с тем же ID «${c.id}»)`);
      if (!ok) return;
      q = "?devices=delete";
    } else if (!confirm(`Удалить контроллер «${c.title}»?`)) return;
    try { await api(`/api/controllers/${encodeURIComponent(c.id)}${q}`, { method: "DELETE" }); toast("Удалено"); load(); }
    catch (e) { toast(e.message, "error"); }
  };
  const toggle = async (c) => {
    try {
      await api(`/api/controllers/${encodeURIComponent(c.id)}`, { method: "PUT",
        body: { type: c.type, title: c.title, url: c.url, username: c.username, secret: "", bridge: c.bridge, enabled: !c.enabled } });
      load();
    } catch (e) { toast(e.message, "error"); }
  };

  return (
    <>
      <div className="page-head">
        <div><h1>Контроллеры</h1><div className="subtitle">Home Assistant, JetHome/JetHub — подключение без перезапуска SCADA</div></div>
        {!form && <button className="primary" onClick={() => setForm({ type: "ha", title: "", url: "", username: "", secret: "", bridge: false, enabled: true })}>+ Контроллер</button>}
      </div>

      {form && <Form initial={form} types={data.types} onDone={() => { setForm(null); load(); }} />}
      {svc?.kind === "zigbee" && <ZigbeeWindow driver={svc.driver} onClose={() => setSvc(null)} />}
      {svc?.kind === "rs485" && <Rs485Window driver={svc.driver} onClose={() => setSvc(null)} />}
      {svc?.kind === "relays" && <RelaysWindow ctrl={svc.ctrl} onClose={() => setSvc(null)} />}
      {svc?.kind === "ssh" && <SshWindow ctrl={svc.ctrl} onClose={() => { setSvc(null); loadBackups(); }} />}
      {svc?.kind === "replace" && <ReplaceWizard ctrl={svc.ctrl} onClose={() => { setSvc(null); load(); }} />}

      <section className="card" style={{ padding: 0, overflow: "auto" }}>
        <table>
          <thead><tr><th>Контроллер</th><th>Тип</th><th>Адрес</th><th>Связь</th><th>Устройств</th><th title="Периодическая выгрузка полной конфигурации контроллера в папку резервных копий SCADA">Бэкап конфигурации</th><th>ID</th><th /></tr></thead>
          <tbody>
            {data.controllers.map((c) => (
              <tr key={c.id} style={c.enabled ? undefined : { opacity: 0.55 }}>
                <td><b>{c.title}</b>{c.bridge && <div className="muted" style={{ fontSize: 12 }}>Modbus-мост SCADA</div>}</td>
                <td>{TYPE_RU[c.type] || c.type}</td>
                <td className="mono">{c.url}{c.username ? <div className="muted">{c.username}</div> : null}</td>
                <td>{!c.enabled ? <span className="muted">отключён</span>
                  : <span className="row" style={{ gap: 6 }}><span className={"dot" + (c.online ? "" : " bad")} />{c.online ? "на связи" : "нет связи"}</span>}
                  {c.since && <div className="muted mono" style={{ fontSize: 11 }}>с {new Date(c.since).toLocaleString("ru-RU")}</div>}</td>
                <td>{c.devices}{c.automations?.length ? <div className="muted" style={{ fontSize: 12 }}>сценарии: {c.automations.length}</div> : null}</td>
                <td><BackupCell c={c} b={backups[c.id]} reload={loadBackups} /></td>
                <td className="mono muted">{c.id}</td>
                <td className="row">
                  {c.type === "jethub_mqtt" && c.enabled && <>
                    <button onClick={() => setSvc({ kind: "zigbee", driver: c.id })} title="Сопряжение Zigbee-устройств и назначение ролей">Zigbee</button>
                    <button onClick={() => setSvc({ kind: "rs485", driver: c.id })} title="Тест линии RS-485 и связи с ПЧ">RS-485</button>
                    <button onClick={() => setSvc({ kind: "ssh", ctrl: c })} title="SSH-доступ SCADA (для полного бэкапа и замены)">SSH</button>
                  </>}
                  {c.type === "ha" && c.enabled && <button onClick={() => setSvc({ kind: "zigbee", driver: c.id })}
                    title="Сопряжение Zigbee-устройств (Zigbee2MQTT в Home Assistant) и добавление их в SCADA">Zigbee</button>}
                  {c.type === "modbus" && c.enabled && <button onClick={() => setSvc({ kind: "relays", ctrl: c })}
                    title="Реле на линии RS-485: адрес, проверка, добавление в SCADA">RS-485 реле</button>}
                  {(c.type === "jethub_mqtt" || c.type === "ha") && <button className="danger" onClick={() => setSvc({ kind: "replace", ctrl: c })}
                    title="Поднять новый контроллер вместо вышедшего из строя по бэкапу">Заменить</button>}
                  <button onClick={() => setForm({ ...c, secret: "" })}>Изменить</button>
                  <button onClick={() => toggle(c)}>{c.enabled ? "Отключить" : "Включить"}</button>
                  <button className="danger" onClick={() => del(c)}>Удалить</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}
