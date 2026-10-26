// Service windows of a JetHub controller (admin): Zigbee pairing + naming, RS-485 line test.
import React, { useEffect, useState } from "react";
import { api } from "../api.js";
import { useStore } from "../store.jsx";
import { Modal } from "./Automations.jsx";

const FREE = "__free__"; // «свободная конфигурация» in the role list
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

// «Свободная конфигурация»: a device outside the preset schemes — own name, chosen properties become SCADA devices
const TRANS = { а: "a", б: "b", в: "v", г: "g", д: "d", е: "e", ё: "e", ж: "zh", з: "z", и: "i", й: "y", к: "k", л: "l", м: "m", н: "n", о: "o",
  п: "p", р: "r", с: "s", т: "t", у: "u", ф: "f", х: "h", ц: "ts", ч: "ch", ш: "sh", щ: "sch", ъ: "", ы: "y", ь: "", э: "e", ю: "yu", я: "ya" };
const techName = (t) => [...t.toLowerCase()].map((c) => TRANS[c] ?? c).join("").replace(/[^a-z0-9_-]+/g, "_").replace(/^_+|_+$/g, "").slice(0, 40);
const SWITCH_KINDS = [["relay", "Реле"], ["light", "Свет"], ["fan", "Вентилятор"], ["valve", "Клапан / радиатор"], ["vent", "Вентиляция"]];
const PROP_RU = { state: "включение", temperature: "температура", humidity: "влажность", power: "мощность", energy: "энергия", voltage: "напряжение",
  current: "ток", contact: "контакт (дверь/окно)", occupancy: "присутствие", presence: "присутствие", illuminance: "освещённость",
  illuminance_lux: "освещённость", battery: "батарея", water_leak: "протечка", smoke: "дым", co2: "CO₂", pressure: "давление" };
const propRU = (p) => PROP_RU[p] || (p.startsWith("state_") ? "включение " + p.slice(6) : p);
const DEFAULT_ON = ["temperature", "humidity", "contact", "occupancy", "presence", "water_leak", "smoke"];

function FreeConfig({ driver, dev, onDone }) {
  const { plant, toast } = useStore();
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const props = dev.props || [];
  const raw = /^0x/.test(dev.name);
  const [title, setTitle] = useState("");
  const [name, setName] = useState(raw ? "" : dev.name);
  const [nameTouched, setNameTouched] = useState(!raw);
  const [loc, setLoc] = useState("");
  const [seg, setSeg] = useState("");
  const [zone, setZone] = useState("");
  const [rows, setRows] = useState(() => Object.fromEntries(props.map((p) =>
    [p.property, { on: p.kind === "relay" || DEFAULT_ON.includes(p.property), kind: p.kind, label: "" }])));
  const location = locs.find((l) => l.id === loc);
  const chosen = props.filter((p) => rows[p.property]?.on);
  const set = (prop, patch) => setRows({ ...rows, [prop]: { ...rows[prop], ...patch } });
  const nodeName = (p) => rows[p.property].label.trim() || (chosen.length > 1 ? `${title.trim()} — ${propRU(p.property)}` : title.trim());
  const save = async () => {
    const nodes = chosen.map((p) => ({ property: p.property, kind: rows[p.property].kind, name: nodeName(p), segment: seg, zone, unit: p.unit || "" }));
    try {
      await api(`/api/zigbee/${encodeURIComponent(driver)}/free`, { method: "POST", body: { ieee: dev.ieee, name, nodes } });
      toast(`«${title.trim()}»: добавлено в SCADA приборов — ${nodes.length}`);
      onDone();
    } catch (e) { toast(e.message, "error"); }
  };
  if (!props.length) return <div className="hint" style={{ margin: 0 }}>Устройство ещё опрашивается или не сообщает свойств — дождитесь «готово».</div>;
  return (
    <div className="free-cfg">
      <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
        <input placeholder="Название, например «Бойлер кухня»" value={title} style={{ flex: 2, minWidth: 200 }}
          onChange={(e) => { setTitle(e.target.value); if (!nameTouched) setName(techName(e.target.value)); }} />
        <input placeholder="имя в Zigbee (латиница)" value={name} className="mono" style={{ flex: 1, minWidth: 150 }}
          title="Техническое имя в Zigbee2MQTT: латиница, цифры, _ и -"
          onChange={(e) => { setName(e.target.value); setNameTouched(true); }} />
      </div>
      <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
        <select value={loc} onChange={(e) => { setLoc(e.target.value); setSeg(""); }}>
          <option value="">— локация —</option>
          {locs.map((l) => <option key={l.id} value={l.id}>{l.floorName} · {l.name}</option>)}
        </select>
        <select value={seg} disabled={!location} onChange={(e) => setSeg(e.target.value)}>
          <option value="">— раздел —</option>
          {location?.segments.map((x) => <option key={x.full_id} value={x.full_id}>{x.name}</option>)}
        </select>
        <input placeholder="зона (необязательно)" value={zone} style={{ width: 170 }} onChange={(e) => setZone(e.target.value)} />
      </div>
      <table>
        <thead><tr><th></th><th>Свойство</th><th>Тип в SCADA</th><th>Название прибора</th></tr></thead>
        <tbody>
          {props.map((p) => (
            <tr key={p.property}>
              <td><input type="checkbox" checked={rows[p.property].on} onChange={(e) => set(p.property, { on: e.target.checked })} /></td>
              <td>{propRU(p.property)} <span className="muted mono" style={{ fontSize: 11 }}>{p.property}{p.unit ? `, ${p.unit}` : ""}</span></td>
              <td>{p.kind === "relay"
                ? <select value={rows[p.property].kind} onChange={(e) => set(p.property, { kind: e.target.value })}>
                    {SWITCH_KINDS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}
                  </select>
                : <span className="muted">датчик</span>}</td>
              <td><input disabled={!rows[p.property].on} value={rows[p.property].label} style={{ width: "100%" }}
                placeholder={rows[p.property].on ? nodeName(p) || "название" : ""} onChange={(e) => set(p.property, { label: e.target.value })} /></td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="row" style={{ gap: 8 }}>
        <button className="primary" disabled={!name || !seg || !title.trim() || !chosen.length} onClick={save}>Добавить в SCADA</button>
        <span className="hint" style={{ margin: 0 }}>Приборы появятся в выбранном разделе; в «Автоматизациях» их можно выбрать в любом сценарии (например «Порог»).</span>
      </div>
    </div>
  );
}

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
            автомат: см. инструкцию). 3) Устройство появится ниже — дождитесь «готово» и назначьте ему роль из схемы — или «✎ Свободная конфигурация»: своё название, локация и какие свойства (реле, датчики) добавить в SCADA. Сеть закроется сама через 4 мин.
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
                    <React.Fragment key={x.ieee}>
                    <tr>
                      <td><b>{x.name}</b>{known && <div className="muted" style={{ fontSize: 12 }}>{known.title}</div>}</td>
                      <td>{x.vendor} {x.model}<div className="muted" style={{ fontSize: 11 }}>{x.description}</div></td>
                      <td className="mono" style={{ fontSize: 12 }}>{x.ieee}</td>
                      <td>{x.interviewed ? (x.supported ? <span className="badge unlock">готово</span> : <span className="badge warning">не поддерживается</span>)
                        : x.interview_failed ? <span className="badge crit" title="Удалите устройство в Zigbee2MQTT (Remove, Force) и сопрягите заново">опрос не удался</span>
                        : <span className="badge lock">опрос…</span>}</td>
                      <td className="row" style={{ gap: 6 }}>
                        <select value={pick[x.ieee] ?? ""} onChange={(e) => setPick({ ...pick, [x.ieee]: e.target.value })}>
                          <option value="">— выбрать —</option>
                          <option value={FREE}>✎ Свободная конфигурация</option>
                          {exp.map((e) => <option key={e.name} value={e.name} disabled={byName[e.name] && byName[e.name].ieee !== x.ieee}>
                            {e.title} ({e.name}){byName[e.name] ? (byName[e.name].ieee === x.ieee ? " ✓" : " — занято") : ""}</option>)}
                        </select>
                        {pick[x.ieee] !== FREE && <button disabled={!pick[x.ieee] || pick[x.ieee] === x.name} onClick={() => rename(x.ieee)}>Назначить</button>}
                      </td>
                    </tr>
                    {pick[x.ieee] === FREE && <tr><td colSpan={5}><FreeConfig driver={driver} dev={x} onDone={() => setPick({ ...pick, [x.ieee]: "" })} /></td></tr>}
                    </React.Fragment>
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

// ---------------------------------------------------------------- RS-485 relays behind a Modbus converter

const RELAY_KINDS = [["fan", "Тепловентилятор"], ["valve", "Клапан радиатора"], ["relay", "Реле"]];
const coilAddr = (ref) => Number((ref || "").replace(/^coil:/, "").split(":")[0]);

export function RelaysWindow({ ctrl, onClose }) {
  const { toast, nodes, states, plant } = useStore();
  const driver = ctrl.id;
  const [info, setInfo] = useState(null);
  const [busy, setBusy] = useState("");
  const [cur, setCur] = useState(null);        // address read from the single relay on the line
  const [newAddr, setNewAddr] = useState("");
  const [addr, setAddr] = useState("");        // address to test / add
  const [test, setTest] = useState(null);
  const [scanTo, setScanTo] = useState(16);
  const [found, setFound] = useState(null);
  const [kind, setKind] = useState("fan");
  const [name, setName] = useState("");
  const [loc, setLoc] = useState("office");
  const [seg, setSeg] = useState("");
  const [zone, setZone] = useState("");

  const mine = Object.values(nodes).filter((n) => n.driver === driver && n.ref?.startsWith("coil:"))
    .sort((x, y) => coilAddr(x.ref) - coilAddr(y.ref));
  const used = new Set(mine.map((n) => coilAddr(n.ref)));
  const nextFree = () => { for (let i = 2; i <= 247; i++) if (!used.has(i)) return i; return ""; };
  const locs = plant.floors.flatMap((f) => f.locations.map((l) => ({ ...l, floorName: f.name })));
  const location = locs.find((l) => l.id === loc);
  const segments = location?.segments || [];
  const segTitle = Object.fromEntries(locs.flatMap((l) => l.segments.map((x) => [x.full_id, `${l.name} · ${x.name}`])));
  const zones = [...new Set(Object.values(nodes).filter((n) => n.segment === seg && n.zone).map((n) => n.zone))];

  useEffect(() => { api(`/api/relays/${encodeURIComponent(driver)}`).then(setInfo).catch((e) => setInfo({ error: e.message })); }, [driver]);
  useEffect(() => { if (!seg && segments.length) setSeg((segments.find((s) => s.system === "heating") || segments[0]).full_id); }, [loc, segments.length]);
  useEffect(() => { if (!name && addr) setName(`${kind === "fan" ? "Тепловентилятор" : kind === "valve" ? "Клапан" : "Реле"} ID${addr}`); }, [addr, kind, name]);

  const call = async (label, body) => {
    setBusy(label);
    try { return await api(`/api/relays/${encodeURIComponent(driver)}`, { method: "POST", body }); }
    catch (e) { toast(e.message, "error"); return null; }
    finally { setBusy(""); }
  };
  const readAddr = async () => {
    const r = await call("read", { op: "read_address" });
    if (r) { setCur(r.address); setNewAddr(String(used.has(r.address) || r.address === 1 ? nextFree() : r.address)); setAddr(String(r.address)); setName(""); }
  };
  const writeAddr = async () => {
    const n = Number(newAddr);
    if (used.has(n) && !confirm(`Адрес ${n} уже занят прибором SCADA. Всё равно записать?`)) return;
    const r = await call("write", { op: "set_address", address: n });
    if (!r) return;
    if (r.warning) toast(r.warning, "error");
    else { toast(`Адрес реле: ${r.address}`); setCur(r.address); setAddr(String(r.address)); setName(""); }
  };
  const doTest = async (action) => {
    const r = await call("test" + action, { op: "test", address: Number(addr), action });
    setTest(r ? { addr, state: r.state, at: new Date() } : { addr, error: true, at: new Date() });
  };
  const scan = async () => { const r = await call("scan", { op: "scan", to: scanTo }); if (r) setFound(r.found); };
  const add = async () => {
    try {
      await api("/api/devices", { method: "POST", body: { segment: seg, zone: zone.trim(), name: name.trim(), kind, driver, ref: `coil:${Number(addr)}` } });
      toast(`«${name.trim()}» добавлен`);
      setAddr(""); setName(""); setTest(null);
    } catch (e) { toast(e.message, "error"); }
  };
  const remove = async (n) => {
    if (!confirm(`Удалить «${n.name}» (адрес ${coilAddr(n.ref)}) из SCADA?`)) return;
    try { await api(`/api/devices/${encodeURIComponent(n.full_id)}`, { method: "DELETE" }); toast("Удалено"); }
    catch (e) { toast(e.message, "error"); }
  };
  const stateRU = (v) => (v === "on" ? "ВКЛ" : v === "off" ? "ВЫКЛ" : "нет ответа");
  const a = Number(addr);
  const addrOK = a >= 1 && a <= 247;

  return (
    <Modal title={`RS-485 реле — ${ctrl.title}`} onClose={onClose} wide>
      <div style={{ display: "grid", gap: 14 }}>
        <div className="hint" style={{ marginTop: 0 }}>
          Конвертер <span className="mono">{ctrl.url}</span>. Реле — как в отоплении ресторана: 9600 бод, 8N1, катушка 0.
          {info?.error && <div className="err">{info.error}</div>}
          {info && !info.error && !info.rtu && <div className="err">Чтение и смена адреса работают только с адресом rtu+tcp:// (конвертер в прозрачном режиме «TCP Server»).</div>}
        </div>

        <section className="card" style={{ padding: 12, display: "grid", gap: 8 }}>
          <b>1. Новое реле: адрес</b>
          <div className="muted" style={{ fontSize: 12 }}>На линии должно быть <b>только одно</b> реле (остальные отключите от A/B): адрес читается и пишется широковещательно.</div>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <button disabled={!!busy} onClick={readAddr}>{busy === "read" ? "Читаю…" : "Прочитать адрес"}</button>
            {cur != null && <span>текущий адрес: <b>{cur}</b>{used.has(cur) ? <span className="err" style={{ display: "inline" }}> — занят в SCADA</span> : null}</span>}
            <span className="grow" />
            <label className="row" style={{ gap: 6 }}>новый адрес
              <input type="number" min={1} max={247} value={newAddr} style={{ width: 80 }} onChange={(e) => setNewAddr(e.target.value)} /></label>
            <button className="primary" disabled={!!busy || !(Number(newAddr) >= 1 && Number(newAddr) <= 247)} onClick={writeAddr}>{busy === "write" ? "Записываю…" : "Записать адрес"}</button>
          </div>
          <div className="muted" style={{ fontSize: 12 }}>Свободный адрес: {nextFree()} · занятые: {[...used].sort((x, y) => x - y).join(", ") || "—"}</div>
        </section>

        <section className="card" style={{ padding: 12, display: "grid", gap: 8 }}>
          <b>2. Проверка: опрос и переключение</b>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <label className="row" style={{ gap: 6 }}>адрес <input type="number" min={1} max={247} value={addr} style={{ width: 80 }} onChange={(e) => { setAddr(e.target.value); setName(""); }} /></label>
            <button disabled={!!busy || !addrOK} onClick={() => doTest("read")}>Опросить</button>
            <button disabled={!!busy || !addrOK} onClick={() => doTest("on")}>Включить</button>
            <button disabled={!!busy || !addrOK} onClick={() => doTest("off")}>Выключить</button>
            {test && <span>адрес {test.addr}: {test.error ? <b style={{ color: "var(--red)" }}>нет ответа</b> : <b>{stateRU(test.state)}</b>} <span className="muted">{fmtT(test.at)}</span></span>}
          </div>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <span className="muted">найти все реле на линии: адреса 1…</span>
            <select value={scanTo} onChange={(e) => setScanTo(Number(e.target.value))}>
              <option value={16}>16</option><option value={32}>32</option><option value={64}>64</option><option value={247}>247 (долго)</option></select>
            <button disabled={!!busy} onClick={scan}>{busy === "scan" ? "Ищу…" : "Поиск"}</button>
            {found && (found.length ? found.map((f) => (
              <button key={f.address} className="chip" onClick={() => { setAddr(String(f.address)); setName(""); }}
                title={used.has(f.address) ? "уже в SCADA" : "выбрать"}>{f.address}: {stateRU(f.state)}{used.has(f.address) ? " ✓" : ""}</button>
            )) : <span className="muted">никто не ответил</span>)}
          </div>
        </section>

        <section className="card" style={{ padding: 12, display: "grid", gap: 8 }}>
          <b>3. Добавить в SCADA</b>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <span>адрес <b>{addrOK ? a : "—"}</b>{used.has(a) ? <span style={{ color: "var(--red)" }}> — уже в SCADA</span> : null}</span>
            <select value={kind} onChange={(e) => { setKind(e.target.value); setName(""); }}>
              {RELAY_KINDS.map(([k, t]) => <option key={k} value={k}>{t}</option>)}</select>
            <input placeholder="название" value={name} style={{ minWidth: 200 }} onChange={(e) => setName(e.target.value)} />
          </div>
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <select value={loc} onChange={(e) => { setLoc(e.target.value); setSeg(""); setZone(""); }}>
              {locs.map((l) => <option key={l.id} value={l.id}>{l.floorName} · {l.name}</option>)}</select>
            <select value={seg} onChange={(e) => { setSeg(e.target.value); setZone(""); }}>
              <option value="">— раздел —</option>
              {segments.map((x) => <option key={x.full_id} value={x.full_id}>{x.name}</option>)}</select>
            <input list="relay-zones" placeholder="зона, например «Переговорная»" value={zone} style={{ width: 220 }} onChange={(e) => setZone(e.target.value)} />
            <datalist id="relay-zones">{zones.map((z) => <option key={z} value={z} />)}</datalist>
            <button className="primary" disabled={!addrOK || used.has(a) || !seg || !name.trim()} onClick={add}>Добавить</button>
          </div>
          <div className="muted" style={{ fontSize: 12 }}>Приборы появятся в выбранном разделе и зоне. Автоматическое регулирование — сценарий «Отопление зоны» в «Автоматизациях» (нужен датчик температуры зоны).</div>
        </section>

        <section className="card" style={{ padding: 0, overflow: "auto" }}>
          <table>
            <thead><tr><th>Адрес</th><th>Прибор</th><th>Раздел / зона</th><th>Состояние</th><th /></tr></thead>
            <tbody>
              {mine.length === 0 && <tr><td colSpan={5} className="muted">Через этот конвертер пока нет приборов</td></tr>}
              {mine.map((n) => {
                const s = states[n.full_id];
                return (
                  <tr key={n.full_id}>
                    <td className="mono">{coilAddr(n.ref)}</td>
                    <td>{n.name} <span className="muted">· {RELAY_KINDS.find(([k]) => k === n.kind)?.[1] || n.kind}</span></td>
                    <td>{segTitle[n.segment] || n.segment}{n.zone ? ` · ${n.zone}` : ""}</td>
                    <td><span className={"dot" + (s?.available ? "" : " bad")} /> {s?.available ? stateRU(s.value) : "нет ответа"}</td>
                    <td className="row"><button onClick={() => { setAddr(String(coilAddr(n.ref))); setName(""); }}>Проверить</button>
                      <button className="danger" onClick={() => remove(n)}>Удалить</button></td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </section>
      </div>
    </Modal>
  );
}
