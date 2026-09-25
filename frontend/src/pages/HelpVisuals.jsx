// Help illustrations: minimal infographics + "live screenshots" — interface fragments drawn
// with the same components/CSS classes as the real UI, so they follow the theme and never go stale.
import React from "react";
import Glyph from "../components/Glyph.jsx";

export function Fig({ caption, children, wide }) {
  return (
    <figure className={"hv" + (wide ? " wide" : "")}>
      <div className="hv-body">{children}</div>
      {caption && <figcaption>{caption}</figcaption>}
    </figure>
  );
}

// numbered callout used on mockups and in legends
const N = ({ n }) => <span className="hv-n">{n}</span>;
export function Legend({ items }) {
  return <ol className="hv-legend">{items.map((t, i) => <li key={i}><N n={i + 1} /> {t}</li>)}</ol>;
}

// ---------------------------------------------------------------- live fragments

// one device tile exactly as on the schematic
function Tile({ kind, cls = "", on, value, mode, label, sub, x = 0, y = 0 }) {
  const R = 30;
  return (
    <g className={"node " + cls} transform={`translate(${x},${y})`}>
      <circle className="ring" r={R} />
      <g transform={`scale(${R / 28})`}><Glyph kind={kind} value={value} on={on} /></g>
      {mode && (
        <g transform={`translate(${R * 0.74},${-R * 0.74})`}>
          <circle className={"mode-dot " + (mode === "А" ? "auto" : "manual")} r="9" />
          <text className="mode-txt" y="3.5">{mode}</text>
        </g>
      )}
      <text className="label" y={R + 17}>{label}</text>
      {sub && <text className="sub" y={R + 32}>{sub}</text>}
    </g>
  );
}

export function TileStates() {
  const items = [
    { kind: "light", cls: "on", on: true, mode: "Р", label: "Включён", sub: "зелёный" },
    { kind: "light", cls: "", on: false, mode: "Р", label: "Выключен", sub: "серый" },
    { kind: "fan", cls: "on", on: true, mode: "А", label: "Автомат", sub: "буква А" },
    { kind: "valve", cls: "offline", on: false, mode: "Р", label: "Нет связи", sub: "пунктир" },
    { kind: "light", cls: "alarm", on: false, mode: "Р", label: "Авария", sub: "красная рамка" },
  ];
  return (
    <Fig caption="Прибор на схеме: цвет круга — состояние, буква в углу — режим (А — автомат, Р — ручной).">
      <svg viewBox="0 0 560 130" className="hv-svg" role="img" aria-label="Состояния приборов">
        {items.map((t, i) => <Tile key={i} {...t} x={56 + i * 112} y={44} />)}
      </svg>
    </Fig>
  );
}

// top bar with numbered callouts (real classes)
export function TopbarMock({ admin }) {
  return (
    <Fig wide caption="Верхняя строка">
      <div className="hv-shot">
        <div className="hv-topbar">
          <div className="floors"><button className="active">16 этаж</button><button>1 этаж</button><N n={1} /></div>
          <div className="spacer" />
          <div className="svc">
            <button className="active">Аварии</button><button>Журнал</button>{admin && <button>…</button>}<button>Помощь</button>
          </div><N n={2} />
          <div className="street">T улицы <b>+11.8°</b></div><N n={3} />
          <button className="alarm-btn warm" tabIndex={-1}>⚠ 2</button><N n={4} />
          <div className="conn"><span className="dot" />online</div>
          <button className="ghost user" tabIndex={-1}><b>Иванов</b><br />Администратор локации</button><N n={5} />
        </div>
      </div>
      <Legend items={["Этажи здания", "Разделы: аварии, журнал, наработка, помощь (у администратора — ещё настройки системы)",
        "Температура улицы (ОВЕН)", "Открытые аварии; мигает красным при серьёзной", "Ваше имя → «Мой интерфейс»: локации, избранное"]} />
    </Fig>
  );
}

export function ModeSwitchMock() {
  return (
    <Fig caption="Переключатель режима — у прибора, сегмента, зоны отопления и всей локации">
      <div className="hv-shot hv-row">
        <div className="am"><button className="sel-auto" tabIndex={-1}>Авто</button><button tabIndex={-1}>Ручной</button></div>
        <span className="hv-arrow">⇄</span>
        <div className="am"><button tabIndex={-1}>Авто</button><button className="sel-man" tabIndex={-1}>Ручной</button></div>
      </div>
    </Fig>
  );
}

export function PinPadMock() {
  return (
    <Fig caption="Экран планшета после настройки: только название и PIN">
      <div className="hv-shot" style={{ display: "grid", justifyItems: "center", gap: 8 }}>
        <div className="tablet-name" style={{ fontSize: 16 }}>Планшет в ресторане</div>
        <div className="pin-dots"><span className="on" /><span className="on" /><span /><span /></div>
        <div className="pinpad hv-mini">
          {["1", "2", "3", "4", "5", "6", "7", "8", "9", "⌫", "0", "OK"].map((k) => <button key={k} tabIndex={-1} className={k === "OK" ? "primary" : ""}>{k}</button>)}
        </div>
      </div>
    </Fig>
  );
}

export function AlarmPopupMock() {
  return (
    <Fig caption="Всплывающее окно избранной аварии: закрывается только кнопкой «Квитировать»">
      <div className="hv-shot">
        <div className="alarm-pop hv-static">
          <div className="row" style={{ gap: 12 }}>
            <span className="ring-ico">🔔</span>
            <div><h2>Авария: Критическая</h2><div className="muted">25.09, 14:02:11 · Кухня</div></div>
          </div>
          <div className="msg">Пропало питание морозильной камеры</div>
          <div className="row" style={{ justifyContent: "flex-end" }}><button className="danger" tabIndex={-1}>Квитировать</button></div>
        </div>
      </div>
    </Fig>
  );
}

// ---------------------------------------------------------------- infographics

// generic horizontal flow of steps
export function Flow({ steps, caption }) {
  return (
    <Fig caption={caption}>
      <div className="hv-flow">
        {steps.map((s, i) => (
          <React.Fragment key={i}>
            {i > 0 && <span className="hv-flow-arrow" aria-hidden>→</span>}
            <div className={"hv-step" + (s.accent ? " accent" : "")}>
              <b>{s.t}</b>{s.d && <span>{s.d}</span>}
            </div>
          </React.Fragment>
        ))}
      </div>
    </Fig>
  );
}

export function StructureTree() {
  const lv = [["Этаж", "16 этаж"], ["Локация", "Ресторан"], ["Сегмент", "Отопление"], ["Зона", "Сцена"], ["Прибор", "Вентилятор"]];
  return (
    <Fig caption="Иерархия объекта: каждый уровень добавляется в разделе «Структура», приборы — в «Устройства»">
      <div className="hv-tree">
        {lv.map(([k, v], i) => (
          <div key={k} className="hv-tree-row" style={{ paddingLeft: i * 22 }}>
            {i > 0 && <span className="hv-tree-l" />}<span className="hv-tree-k">{k}</span><span className="hv-tree-v">{v}</span>
          </div>
        ))}
      </div>
    </Fig>
  );
}

export function RolesLadder() {
  const roles = [
    ["Администратор системы", "всё + настройки системы", 5],
    ["Администратор здания", "управление во всех локациях", 4],
    ["Администратор локации", "управление в своих локациях", 3],
    ["Пользователь · Планшет", "ВКЛ/ВЫКЛ своих приборов", 2],
    ["Наблюдатель", "только просмотр", 1],
  ];
  return (
    <Fig caption="Роли: чем выше ступень, тем больше прав. Права по системам сужают управление внутри локаций">
      <div className="hv-ladder">
        {roles.map(([n, d, r]) => (
          <div key={n} className="hv-rung">
            <div className="hv-rung-bar" style={{ width: `${30 + r * 14}%` }} />
            <b>{n}</b><span>{d}</span>
          </div>
        ))}
      </div>
    </Fig>
  );
}

// heating thresholds on a temperature axis (SP = setpoint)
export function HeatingChart() {
  const W = 560, x = (d) => 40 + ((d + 1.1) / 1.6) * (W - 80); // −1.1 … +0.5 °C around SP
  const ticks = [[-0.8, "−0.8"], [-0.5, "−0.5"], [-0.3, "−0.3"], [0, "SP"], [0.3, "+0.3"]];
  return (
    <Fig wide caption="Зона отопления: пороги относительно уставки (SP). Вентилятор отключается раньше радиаторов и включается снова при −0,8">
      <svg viewBox={`0 0 ${W} 150`} className="hv-svg" role="img" aria-label="Пороги отопления">
        <line x1="30" x2={W - 30} y1="118" y2="118" className="hv-axis" />
        {ticks.map(([d, t]) => (
          <g key={t}>
            <line x1={x(d)} x2={x(d)} y1="18" y2="122" className={d === 0 ? "hv-sp" : "hv-tick"} />
            <text x={x(d)} y="138" className="hv-tx" textAnchor="middle">{t}</text>
          </g>
        ))}
        {/* valves: open ≤ −0.5, close at +0.3 */}
        <rect x={x(-1.1)} y="34" width={x(0.3) - x(-1.1)} height="20" rx="6" className="hv-band heat" />
        <text x={x(-1.1) + 8} y="48" className="hv-bt">Радиаторы: открыты при ≤ −0,5 … закрываются при +0,3</text>
        {/* fan: on ≤ −0.5 (restart at −0.8), off at −0.3 */}
        <rect x={x(-1.1)} y="72" width={x(-0.3) - x(-1.1)} height="20" rx="6" className="hv-band fan" />
        <text x={x(-1.1) + 8} y="86" className="hv-bt">Вентилятор: до −0,3</text>
        {/* start points */}
        <circle cx={x(-0.5)} cy="104" r="4" className="hv-dot" />
        <text x={x(-0.5) + 7} y="108" className="hv-tx">пуск обоих</text>
        <circle cx={x(-0.8)} cy="104" r="4" className="hv-dot fan" />
        <text x={x(-0.8) - 7} y="108" className="hv-tx" textAnchor="end">вентилятор снова</text>
        <text x={x(0.3) + 6} y="22" className="hv-tx">T зоны →</text>
      </svg>
    </Fig>
  );
}

export function CurtainSteps() {
  const s = [["выше −4°", "Выкл", 0], ["≤ −4°", "Мин", 1], ["≤ −12°", "Сред", 2], ["≤ −20°", "Макс", 3]];
  return (
    <Fig caption="Воздушная завеса кофейни: ступень по наружной температуре">
      <div className="hv-steps">
        {s.map(([t, v, k]) => (
          <div key={v} className="hv-stepcol">
            <div className="hv-stepbar" style={{ height: 12 + k * 18, opacity: 0.35 + k * 0.2 }} />
            <b>{v}</b><span>{t}</span>
          </div>
        ))}
      </div>
    </Fig>
  );
}
