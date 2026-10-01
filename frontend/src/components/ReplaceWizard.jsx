// Replacement of a failed JetHub from a SCADA backup + SCADA's SSH access to a controller (admin).
import React, { useEffect, useMemo, useRef, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";

const Ok = ({ v, yes = "да", no = "нет" }) => <b style={{ color: v ? "var(--green)" : "var(--red)" }}>{v ? `✓ ${yes}` : `✗ ${no}`}</b>;

// ---------------------------------------------------------------- SSH access of SCADA

export function SshWindow({ ctrl, onClose }) {
  const { toast } = useStore();
  const [st, setSt] = useState(null);
  const [pw, setPw] = useState("");
  const [busy, setBusy] = useState(false);
  const load = () => api(`/api/controllers/${encodeURIComponent(ctrl.id)}/ssh`).then(setSt).catch((e) => toast(e.message, "error"));
  useEffect(() => { load(); }, []);
  const install = async () => {
    setBusy(true);
    try { await api(`/api/controllers/${encodeURIComponent(ctrl.id)}/ssh`, { method: "POST", body: { password: pw } }); toast("Ключ SCADA установлен"); setPw(""); load(); }
    catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };
  return (
    <Modal title={`SSH-доступ SCADA — ${ctrl.title}`} onClose={onClose}>
      {!st ? <div className="muted">Проверка…</div> : (
        <div style={{ display: "grid", gap: 10 }}>
          <div>Контроллер <b className="mono">{st.host}</b>: доступ по ключу SCADA — <Ok v={st.ok} yes="есть" no="нет" /></div>
          <div className="hint" style={{ marginTop: 0 }}>
            SSH нужен, чтобы бэкап сохранял файлы контроллера (мосты, настройки брокера, службы) и чтобы по нему можно было поднять замену.
            Пароль root используется один раз для установки ключа и нигде не сохраняется.
          </div>
          {!st.ok && (
            <div className="row" style={{ gap: 8 }}>
              <input type="password" autoComplete="new-password" placeholder="Пароль root контроллера" value={pw} onChange={(e) => setPw(e.target.value)} />
              <button className="primary" disabled={!pw || busy} onClick={install}>{busy ? "Установка…" : "Установить ключ"}</button>
            </div>
          )}
          <details>
            <summary className="muted">Открытый ключ SCADA (для ручной установки в /root/.ssh/authorized_keys)</summary>
            <textarea readOnly value={st.public_key} rows={3} style={{ width: "100%", fontFamily: "monospace", fontSize: 11 }} />
          </details>
        </div>
      )}
    </Modal>
  );
}

// ---------------------------------------------------------------- replacement wizard

function guessPort(old, ports) {
  if (ports.includes(old)) return old;
  if (/Zigbee|zigbee|Sonoff|SONOFF|ITead/.test(old)) return ports.find((p) => /Zigbee|zigbee|Sonoff|ITead/.test(p)) || "";
  if (/ttyAML/.test(old)) return ports.find((p) => /ttyAML/.test(p)) || "";
  const suffix = (old.match(/-if0\d-port\d$/) || [""])[0]; // CP2105: same interface of the new bridge
  if (suffix) return ports.find((p) => p.endsWith(suffix) && !/Zigbee|Sonoff/.test(p)) || "";
  return "";
}

export function ReplaceWizard({ ctrl, onClose }) {
  const { toast } = useStore();
  const base = `/api/controllers/${encodeURIComponent(ctrl.id)}`;
  const [f, setF] = useState({ ip: "", mac: "", password: "" });
  const [probe, setProbe] = useState(null);
  const [busy, setBusy] = useState(false);
  const [opt, setOpt] = useState(null); // {backup, zigbee, flash, apps:{}, portMap:{}, switch_url}
  const [job, setJob] = useState(null);
  const logRef = useRef(null);

  // a running/finished job of this controller
  useEffect(() => { api(`${base}/replace`).then((j) => j && setJob(j)).catch(() => {}); }, []);
  useEffect(() => {
    if (!job?.running) return;
    const t = setInterval(() => api(`${base}/replace`).then((j) => j && setJob(j)).catch(() => {}), 2000);
    return () => clearInterval(t);
  }, [job?.running]);
  useEffect(() => { if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight; }, [job?.log?.length]);

  const set = probe?.backups?.find((b) => b.dir === opt?.backup);
  const doProbe = async () => {
    setBusy(true);
    try {
      const p = await api(`${base}/replace/probe`, { method: "POST", body: f });
      setProbe(p); setF({ ...f, password: "" });
      const first = p.backups.find((b) => b.has_files) || p.backups[0];
      if (first) pick(first, p);
    } catch (e) { toast(e.message, "error"); }
    setBusy(false);
  };
  const pick = (b, p = probe) => setOpt({
    backup: b.dir, zigbee: b.has_z2m, flash: true, switch_url: true,
    apps: Object.fromEntries((b.apps || []).map((a) => [a, true])),
    portMap: Object.fromEntries((b.ports || []).map((o) => [o, guessPort(o, p?.serial_ports || [])])),
  });
  const start = async () => {
    if (!confirm(`Старый контроллер «${ctrl.title}» выключен? Два контроллера с одной Zigbee-сетью мешают друг другу.\n\nНачать восстановление на ${probe.ip}?`)) return;
    try {
      const j = await api(`${base}/replace`, { method: "POST", body: {
        ip: probe.ip, backup: opt.backup, zigbee: opt.zigbee, flash: opt.zigbee && opt.flash, switch_url: opt.switch_url,
        apps: Object.entries(opt.apps).filter(([, v]) => v).map(([k]) => k),
        port_map: Object.fromEntries(Object.entries(opt.portMap).filter(([, v]) => v)),
      } });
      setJob(j);
    } catch (e) { toast(e.message, "error"); }
  };
  const sshOK = probe && (probe.ssh === "key" || probe.ssh === "password_installed");
  const isHA = ctrl.type === "ha";
  const haSets = (probe?.backups || []).filter((b) => b.ha_full > 0);
  const startHA = async () => {
    if (!confirm(`Старый Home Assistant «${ctrl.title}» выключен?

Начать восстановление на ${probe.ip}? Новый HA получит все настройки, пользователей и пароли из архива.`)) return;
    try {
      const j = await api(`${base}/replace`, { method: "POST", body: { ip: probe.ip, backup: opt.backup, zigbee: opt.addons, switch_url: opt.switch_url } });
      setJob(j);
    } catch (e) { toast(e.message, "error"); }
  };

  if (job) {
    return (
      <Modal title={`Замена контроллера — ${ctrl.title} → ${job.ip}`} onClose={onClose} wide>
        <div style={{ display: "grid", gap: 10 }}>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            {job.steps.map((s, i) => (
              <span key={i} className={"badge " + ({ ok: "unlock", fail: "crit", run: "info", skip: "lock", wait: "lock" }[s.status])} title={s.note || ""}>
                {{ ok: "✓", fail: "✗", run: "…", skip: "–", wait: "·" }[s.status]} {s.name}
              </span>
            ))}
          </div>
          {job.running && <div className="muted">Идёт восстановление — можно закрыть окно, процесс продолжится. Установка Zigbee2MQTT занимает 5–10 минут.</div>}
          {!job.running && job.ok && <div style={{ color: "var(--green)" }}><b>Готово.</b> Контроллер поднят из копии. Проверьте приборы на страницах локаций.</div>}
          {!job.running && !job.ok && <div className="err">Остановлено: {job.error}</div>}
          <pre ref={logRef} className="mono" style={{ maxHeight: 360, overflow: "auto", fontSize: 11, background: "var(--panel2)", padding: 10, borderRadius: 8, margin: 0, whiteSpace: "pre-wrap" }}>
            {job.log.join("\n")}
          </pre>
          {!job.running && <div><button onClick={() => { setJob(null); setProbe(null); }}>Новая замена</button></div>}
        </div>
      </Modal>
    );
  }

  if (isHA) {
    const ready = probe?.reachable && probe.ha && !probe.ha.onboarded && probe.ha.restore_api;
    return (
      <Modal title={`Заменить Home Assistant — ${ctrl.title}`} onClose={onClose} wide>
        <div style={{ display: "grid", gap: 14 }}>
          <div className="hint" style={{ marginTop: 0 }}>
            Установите на новый контроллер чистый <b>Home Assistant OS</b> и <b>не проходите</b> первую настройку (не создавайте пользователя).
            SCADA загрузит в него полный архив из бэкапа и запустит восстановление: вернутся интеграции, устройства, автоматизации, пользователи и токены.
            Нужна копия с «полным архивом HA».
          </div>
          <div className="form-grid">
            <label>IP нового Home Assistant<input value={f.ip} onChange={(e) => setF({ ...f, ip: e.target.value.trim() })} placeholder="172.16.50.xxx" /></label>
            <label>MAC (для проверки, необязательно)<input value={f.mac} onChange={(e) => setF({ ...f, mac: e.target.value.trim() })} /></label>
          </div>
          <div><button className="primary" disabled={!f.ip || busy} onClick={async () => {
            setBusy(true);
            try { const p = await api(`${base}/replace/probe`, { method: "POST", body: { ip: f.ip, mac: f.mac } }); setProbe(p);
              const first = p.backups.find((b) => b.ha_full > 0); if (first) setOpt({ backup: first.dir, addons: true, switch_url: true }); }
            catch (e) { toast(e.message, "error"); }
            setBusy(false);
          }}>{busy ? "Проверка…" : "Проверить"}</button></div>
          {probe && (
            <section className="card" style={{ display: "grid", gap: 6 }}>
              <div>Home Assistant отвечает (порт 8123): <Ok v={probe.reachable} /></div>
              <div>MAC: {probe.mac_seen ? <span className="mono">{probe.mac_seen}</span> : <span className="muted">не виден из этой сети</span>}
                {probe.mac_match != null && <> — {probe.mac_match ? <Ok v yes="совпадает" /> : <Ok v={false} no="НЕ совпадает" />}</>}</div>
              {probe.ha && <div>Чистая установка (первая настройка не пройдена): <Ok v={!probe.ha.onboarded} yes="да" no="нет — HA уже настроен, восстановление невозможно" /></div>}
              {probe.ha && <div>Восстановление из архива поддерживается: <Ok v={probe.ha.restore_api} /></div>}
            </section>
          )}
          {ready && (haSets.length === 0 ? <div className="err">Нет копии с полным архивом HA — включите «полный архив HA» в бэкапе этого контроллера и сделайте копию.</div> : opt && (
            <section className="card" style={{ display: "grid", gap: 10 }}>
              <label className="row" style={{ gap: 8 }}>Копия
                <select value={opt.backup} onChange={(e) => setOpt({ ...opt, backup: e.target.value })}>
                  {haSets.map((b) => <option key={b.dir} value={b.dir}>{b.dir.replace("_", " ")} · {(b.ha_full / 1048576).toFixed(0)} МБ</option>)}
                </select>
              </label>
              <label className="row" style={{ gap: 8 }}><input type="checkbox" checked={opt.addons} onChange={(e) => setOpt({ ...opt, addons: e.target.checked })} />
                <span>восстановить дополнения (Zigbee2MQTT, Mosquitto и др.) — с ними Zigbee-сеть вернётся без повторного сопряжения</span></label>
              <label className="row" style={{ gap: 8 }}><input type="checkbox" checked={opt.switch_url} onChange={(e) => setOpt({ ...opt, switch_url: e.target.checked })} />
                <span>после восстановления переключить «{ctrl.title}» в SCADA на {probe.ip}</span></label>
              <div><button className="primary" onClick={startHA}>Начать замену</button></div>
            </section>
          ))}
        </div>
      </Modal>
    );
  }

  return (
    <Modal title={`Заменить контроллер — ${ctrl.title}`} onClose={onClose} wide>
      <div style={{ display: "grid", gap: 14 }}>
        <div className="hint" style={{ marginTop: 0 }}>
          Подключите новый JetHub к сети, узнайте его IP (и MAC на наклейке). SCADA проверит его, установит свой SSH-ключ (пароль root — один раз, не сохраняется),
          поставит выбранное и восстановит настройки из бэкапа. Нужен интернет на новом контроллере.
        </div>
        <div className="form-grid">
          <label>IP нового контроллера<input value={f.ip} onChange={(e) => setF({ ...f, ip: e.target.value.trim() })} placeholder="172.16.55.xxx" /></label>
          <label>MAC (для проверки, необязательно)<input value={f.mac} onChange={(e) => setF({ ...f, mac: e.target.value.trim() })} placeholder="10:27:be:…" /></label>
          <label>Пароль root (если ключ ещё не установлен)<input type="password" autoComplete="new-password" value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} /></label>
        </div>
        <div><button className="primary" disabled={!f.ip || busy} onClick={doProbe}>{busy ? "Проверка…" : "Проверить контроллер"}</button></div>

        {probe && (
          <section className="card" style={{ display: "grid", gap: 6 }}>
            <div>Доступен по сети: <Ok v={probe.reachable} /></div>
            <div>MAC: {probe.mac_seen ? <span className="mono">{probe.mac_seen}</span> : <span className="muted">не виден из этой сети</span>}
              {probe.mac_match != null && <> — {probe.mac_match ? <Ok v yes="совпадает" /> : <Ok v={false} no="НЕ совпадает с указанным" />}</>}</div>
            <div>SSH: {sshOK ? <Ok v yes={probe.ssh === "key" ? "ключ SCADA" : "ключ SCADA установлен"} /> : <><Ok v={false} no="нет доступа" /> <span className="muted">{probe.ssh_error}</span></>}</div>
            {probe.os && <div>Система: {probe.os} · {probe.hostname}</div>}
            {sshOK && <div>Интернет: <Ok v={probe.internet} yes="есть" no="нет — установка невозможна" /></div>}
            {sshOK && <div>Последовательные порты: <span className="mono" style={{ fontSize: 12 }}>{probe.serial_ports.join(", ") || "нет"}</span></div>}
            {probe.installed?.length > 0 && <div className="muted">Уже работает: {probe.installed.join(", ")}</div>}
          </section>
        )}

        {sshOK && (
          probe.backups.length === 0 ? <div className="err">Для «{ctrl.title}» нет ни одной копии — включите «Бэкап конфигурации» и сделайте копию.</div> : opt && (
            <section className="card" style={{ display: "grid", gap: 10 }}>
              <h3 style={{ margin: 0 }}>Что восстановить</h3>
              <label className="row" style={{ gap: 8 }}>Копия
                <select value={opt.backup} onChange={(e) => pick(probe.backups.find((b) => b.dir === e.target.value))}>
                  {probe.backups.map((b) => <option key={b.dir} value={b.dir}>{b.dir.replace("_", " ")}{b.has_files ? "" : " (без файлов)"}{b.has_z2m ? " · Zigbee" : ""}</option>)}
                </select>
              </label>
              {set && !set.has_files && <div className="muted">В этой копии нет файлов контроллера (при бэкапе не было SSH-доступа) — можно восстановить только Zigbee2MQTT.</div>}
              <label className="row" style={{ gap: 8 }}>
                <input type="checkbox" checked={opt.zigbee} disabled={!set?.has_z2m} onChange={(e) => setOpt({ ...opt, zigbee: e.target.checked })} />
                <span><b>Zigbee2MQTT</b> — установить и восстановить Zigbee-сеть (ключи, устройства — без повторного сопряжения){!set?.has_z2m && " — нет в копии"}</span>
              </label>
              {opt.zigbee && (
                <label className="row" style={{ gap: 8, marginLeft: 26 }}>
                  <input type="checkbox" checked={opt.flash} onChange={(e) => setOpt({ ...opt, flash: e.target.checked })} />
                  <span>проверить прошивку USB-донгла Sonoff и обновить, если она старая (EmberZNet &lt; 7.4)</span>
                </label>
              )}
              {(set?.apps || []).map((a) => (
                <label key={a} className="row" style={{ gap: 8 }}>
                  <input type="checkbox" checked={!!opt.apps[a]} onChange={(e) => setOpt({ ...opt, apps: { ...opt.apps, [a]: e.target.checked } })} />
                  <span><b>{a.replace("opt/", "")}</b> — приложение/мост из /{a} со своей службой</span>
                </label>
              ))}
              <div className="muted" style={{ fontSize: 12 }}>Mosquitto (брокер MQTT) и его настройки из копии ставятся всегда.</div>
              {Object.keys(opt.portMap).length > 0 && (
                <div style={{ display: "grid", gap: 6 }}>
                  <b>Порты: старый → новый</b>
                  {Object.entries(opt.portMap).map(([o, n]) => (
                    <div key={o} className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                      <span className="mono" style={{ fontSize: 11, minWidth: 320 }}>{o}</span>→
                      <select value={n} onChange={(e) => setOpt({ ...opt, portMap: { ...opt.portMap, [o]: e.target.value } })}>
                        <option value="">— не менять —</option>
                        {probe.serial_ports.map((p) => <option key={p} value={p}>{p}</option>)}
                      </select>
                    </div>
                  ))}
                </div>
              )}
              <label className="row" style={{ gap: 8 }}>
                <input type="checkbox" checked={opt.switch_url} onChange={(e) => setOpt({ ...opt, switch_url: e.target.checked })} />
                <span>после установки переключить «{ctrl.title}» в SCADA на {probe.ip}</span>
              </label>
              <div><button className="primary" disabled={!probe.internet} onClick={start}>Начать замену</button></div>
            </section>
          )
        )}
      </div>
    </Modal>
  );
}
