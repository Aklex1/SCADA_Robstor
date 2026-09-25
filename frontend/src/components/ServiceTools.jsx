// Service windows of a JetHub controller (admin): Zigbee pairing + naming, RS-485 line test.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";

const fmtT = (t) => new Date(t).toLocaleTimeString("ru-RU");

function usePoll(url, ms = 2000) {
  const [data, setData] = useState(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    let alive = true;
    const load = () => api(url).then((d) => alive && (setData(d), setErr(""))).catch((e) => alive && setErr(e.message));
    load();
    const t = setInterval(load, ms);
    return () => { alive = false; clearInterval(t); };
  }, [url]);
  return [data, err];
}

// ---------------------------------------------------------------- Zigbee pairing

export function ZigbeeWindow({ driver, onClose }) {
  const { toast } = useStore();
  const [d, err] = usePoll(`/api/zigbee/${encodeURIComponent(driver)}`);
  const [pick, setPick] = useState({});
  const [, tick] = useState(0);
  useEffect(() => { const t = setInterval(() => tick((x) => x + 1), 1000); return () => clearInterval(t); }, []);

  const permit = async (seconds) => {
    try { await api(`/api/zigbee/${encodeURIComponent(driver)}/permit`, { method: "POST", body: { seconds } }); toast(seconds ? "Сопряжение открыто" : "Сопряжение закрыто"); }
    catch (e) { toast(e.message, "error"); }
  };
  const rename = async (ieee) => {
    const name = pick[ieee];
    if (!name) return;
    try { await api(`/api/zigbee/${encodeURIComponent(driver)}/rename`, { method: "POST", body: { ieee, name } }); toast(`Назначено: ${name}`); }
    catch (e) { toast(e.message, "error"); }
  };

  const st = d?.status;
  const exp = d?.expected || [];
  const byName = Object.fromEntries((st?.devices || []).map((x) => [x.name, x]));
  const left = st?.permit_end ? Math.max(0, Math.round((new Date(st.permit_end) - Date.now()) / 1000)) : 0;
  const bridgeOK = st?.bridge === "online";

  return (
    <Modal title={`Zigbee: сопряжение — ${d?.title || driver}`} onClose={onClose} wide>
      {err && <div className="err">{err}</div>}
      {st && (
        <div style={{ display: "grid", gap: 12 }}>
          <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
            <span className="row" style={{ gap: 6 }}><span className={"dot" + (bridgeOK ? "" : " bad")} />
              Zigbee2MQTT: {bridgeOK ? "работает" : st.bridge ? st.bridge : "не отвечает"}</span>
            {st.version && <span className="muted">версия {st.version}{st.coordinator ? ` · ${st.coordinator}` : ""}</span>}
            <span className="grow" />
            {left > 0 ? (
              <>
                <span className="badge unlock">сопряжение открыто: {Math.floor(left / 60)}:{String(left % 60).padStart(2, "0")}</span>
                <button onClick={() => permit(0)}>Закрыть</button>
              </>
            ) : <button className="primary" disabled={!bridgeOK} onClick={() => permit(254)}>Открыть сопряжение (4 мин)</button>}
          </div>
          <div className="hint" style={{ marginTop: 0 }}>
            1) «Открыть сопряжение». 2) На устройстве включите режим сопряжения (реле Tuya/Sonoff: удерживайте кнопку ~5 с до частого мигания;
            автомат: см. инструкцию). 3) Устройство появится ниже — дождитесь «готово» и назначьте ему роль. Сеть закроется сама через 4 мин.
          </div>

          <div>
            <h3 style={{ margin: "4px 0 6px" }}>Устройства в сети</h3>
            <table>
              <thead><tr><th>Имя</th><th>Модель</th><th>IEEE</th><th>Статус</th><th>Назначить роль</th></tr></thead>
              <tbody>
                {st.devices.length === 0 && <tr><td colSpan={5} className="muted" style={{ padding: 14, textAlign: "center" }}>Устройств нет — откройте сопряжение</td></tr>}
                {st.devices.map((x) => {
                  const known = exp.find((e) => e.name === x.name);
                  return (
                    <tr key={x.ieee}>
                      <td><b>{x.name}</b>{known && <div className="muted" style={{ fontSize: 12 }}>{known.title}</div>}</td>
                      <td>{x.vendor} {x.model}<div className="muted" style={{ fontSize: 11 }}>{x.description}</div></td>
                      <td className="mono" style={{ fontSize: 12 }}>{x.ieee}</td>
                      <td>{x.interviewed ? (x.supported ? <span className="badge unlock">готово</span> : <span className="badge warning">не поддерживается</span>)
                        : <span className="badge lock">опрос…</span>}</td>
                      <td className="row" style={{ gap: 6 }}>
                        <select value={pick[x.ieee] ?? ""} onChange={(e) => setPick({ ...pick, [x.ieee]: e.target.value })}>
                          <option value="">— выбрать —</option>
                          {exp.map((e) => <option key={e.name} value={e.name} disabled={byName[e.name] && byName[e.name].ieee !== x.ieee}>
                            {e.title} ({e.name}){byName[e.name] ? (byName[e.name].ieee === x.ieee ? " ✓" : " — занято") : ""}</option>)}
                        </select>
                        <button disabled={!pick[x.ieee] || pick[x.ieee] === x.name} onClick={() => rename(x.ieee)}>Назначить</button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {exp.length > 0 && (
            <div>
              <h3 style={{ margin: "4px 0 6px" }}>Ожидает SCADA</h3>
              <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                {exp.map((e) => (
                  <span key={e.name} className={"badge " + (byName[e.name] ? "unlock" : "lock")} title={e.node}>
                    {byName[e.name] ? "✓" : "…"} {e.title} · {e.location}
                  </span>
                ))}
              </div>
            </div>
          )}

          {st.events.length > 0 && (
            <div>
              <h3 style={{ margin: "4px 0 6px" }}>События</h3>
              <div className="pick-list" style={{ maxHeight: 180 }}>
                {[...st.events].reverse().map((e, i) => (
                  <div key={i} className="pick" style={{ cursor: "default" }}>
                    <span className="mono muted">{fmtT(e.at)}</span> <b>{e.name || e.ieee}</b> — {e.message}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}

// ---------------------------------------------------------------- RS-485 line test

const STATUS_RU = {
  ok: ["unlock", "отвечает"], exception: ["warning", "ответ с ошибкой Modbus"], echo: ["warning", "эхо запроса"],
  garbage: ["crit", "мусор на линии"], silent: ["lock", "нет ответа"],
};

function hint(test) {
  const all = (test?.ports || []).flatMap((p) => p.results || []);
  if (!all.length) return "";
  if (all.some((r) => r.status === "ok")) return "Связь есть. Если какой-то ПЧ молчит — проверьте его адрес (F12.01) и подключение к общей линии.";
  if (all.some((r) => r.status === "garbage")) return "Приходят искажённые данные: чаще всего перепутаны A и B, либо у ПЧ другая скорость/формат (F12.02 = 3 → 9600, F12.03 = 0 → N,8,1).";
  if (all.some((r) => r.status === "echo")) return "Возвращается собственный запрос — линия замкнута или адаптер в режиме эха. Проверьте проводку.";
  return "Полная тишина: проверьте питание ПЧ, подключение линии к нужному порту, попробуйте поменять A и B местами. Параметры ПЧ: F12.01 адрес, F12.02 = 3 (9600), F12.03 = 0 (N,8,1), F01.01 = 2 и F01.02 = 6 (управление и частота по RS-485).";
}

// action node that resets VFD faults on this bridge ("vfd:<base>/10,12"), optionally covering one slave
export function vfdResetNode(nodes, base, slave) {
  return Object.values(nodes).find((n) => n.kind === "action" && n.actions?.reset && n.ref?.startsWith("vfd:" + base + "/") &&
    (slave == null || n.ref.slice(("vfd:" + base + "/").length).split(",").includes(String(slave))));
}

export function VfdResetButton({ node, label = "СБРОС АВАРИЙ ПЧ" }) {
  const { act } = useStore();
  if (!node) return null;
  return <button className="danger" onClick={() => confirm("Сбросить аварию частотных преобразователей?") && act.command(node.full_id, "reset")}>⟲ {label}</button>;
}

export function Rs485Window({ driver, onClose }) {
  const { toast, nodes } = useStore();
  const [d, err] = usePoll(`/api/modbus/${encodeURIComponent(driver)}`, 1500);
  const [scanTo, setScanTo] = useState(0);
  const [allPorts, setAllPorts] = useState(false);
  const [sent, setSent] = useState(null);
  const bridge = d?.bridges?.[0];
  const test = bridge?.test && (typeof bridge.test === "string" ? JSON.parse(bridge.test) : bridge.test);
  const slaves = (bridge?.slaves || []).map((s) => s.slave);
  const testAt = test?.at ? new Date(test.at + "Z") : null; // bridge clock is UTC
  const waiting = sent && (!testAt || testAt < sent);

  const run = async () => {
    try {
      await api(`/api/modbus/${encodeURIComponent(driver)}/test`, { method: "POST", body: { base: bridge.base, slaves, scan_to: scanTo, all_ports: allPorts } });
      setSent(new Date(Date.now() - 5000));
    } catch (e) { toast(e.message, "error"); }
  };

  return (
    <Modal title={`RS-485: тест линии — ${driver}`} onClose={onClose} wide>
      {err && <div className="err">{err}</div>}
      {d && !bridge && <div className="stub">Мост Modbus на этом контроллере не найден (нет топиков …/modbus/…).</div>}
      {bridge && (
        <div style={{ display: "grid", gap: 12 }}>
          <div className="row" style={{ gap: 10, flexWrap: "wrap" }}>
            <span className="row" style={{ gap: 6 }}><span className={"dot" + (bridge.online ? "" : " bad")} />мост {bridge.base}: {bridge.online ? "работает" : "нет связи"}</span>
            {bridge.slaves.map((s) => (
              <span key={s.slave} className={"badge " + (s.online ? "unlock" : "lock")}>
                ПЧ {s.slave}: {s.online ? `на связи${s.freq != null ? ` · ${s.freq} Гц` : ""}${s.status != null && s.status & 16 ? " · АВАРИЯ" : ""}` : "нет ответа"}
              </span>
            ))}
          </div>
          <div className="hint" style={{ marginTop: 0 }}>
            Тест только <b>читает</b> регистр состояния ПЧ 0x2002 (функция 03) — никаких команд пуска/останова не отправляется.
          </div>
          <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
            <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={allPorts} onChange={(e) => setAllPorts(e.target.checked)} />все порты RS контроллера</label>
            <label className="row" style={{ gap: 6 }}>поиск адресов 1…
              <select value={scanTo} onChange={(e) => setScanTo(Number(e.target.value))}>
                <option value={0}>не искать</option><option value={16}>16</option><option value={32}>32</option><option value={64}>64</option><option value={247}>247 (долго)</option>
              </select></label>
            <button className="primary" disabled={waiting || !bridge.online} onClick={run}>{waiting ? "Идёт тест…" : "Проверить линию"}</button>
            <span className="grow" />
            <VfdResetButton node={vfdResetNode(nodes, bridge.base)} />
          </div>

          {test && (
            <div style={{ display: "grid", gap: 10 }}>
              <div className="muted">Результат {testAt?.toLocaleString("ru-RU")} · {test.baud} бод, {test.parity}81</div>
              {test.error && <div className="err">{test.error}</div>}
              {(test.ports || []).map((p) => {
                const shown = (p.results || []).filter((r) => r.status !== "silent" || slaves.includes(r.slave));
                const silentScan = (p.results || []).length - shown.length;
                return (
                  <div key={p.port} className="card" style={{ padding: 10 }}>
                    <b>{p.tty}</b>{p.main && <span className="badge info" style={{ marginLeft: 6 }}>порт моста</span>}
                    {p.error && <div className="err">{p.error}</div>}
                    <table style={{ marginTop: 6 }}>
                      <tbody>
                        {shown.map((r) => (
                          <tr key={r.slave}><td style={{ width: 90 }}>адрес {r.slave}</td>
                            <td><span className={"badge " + STATUS_RU[r.status][0]}>{STATUS_RU[r.status][1]}</span>
                              {r.status === "ok" && <span className="muted"> · состояние 0x{r.value.toString(16).padStart(4, "0")}{r.value & 1 ? " (в работе)" : " (остановлен)"}{r.value & 16 ? " · АВАРИЯ" : ""}</span>}</td>
                            <td className="mono muted" style={{ fontSize: 11 }}>{r.rx || ""}</td></tr>
                        ))}
                        {silentScan > 0 && <tr><td colSpan={3} className="muted">ещё {silentScan} адрес(ов) — нет ответа</td></tr>}
                      </tbody>
                    </table>
                  </div>
                );
              })}
              <div className="hint" style={{ marginTop: 0 }}>{hint(test)}</div>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}
