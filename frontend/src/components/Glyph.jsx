// Node glyphs drawn around (0,0), fit in a circle of r≈26. `on` enables animations.
import React from "react";

const Spin = ({ dur = "1.4s" }) => (
  <animateTransform attributeName="transform" type="rotate" from="0 0 0" to="360 0 0" dur={dur} repeatCount="indefinite" />
);

function Fan({ on }) {
  return (
    <g>
      {[0, 120, 240].map((a) => (
        <path key={a} className="glyph" d="M0 0 C 4 -8, 14 -14, 12 -18 C 6 -20, -2 -12, 0 0" transform={`rotate(${a})`} />
      ))}
      <circle className="glyph" r="2.5" />
      {on && <Spin />}
    </g>
  );
}

function Radiator({ on }) {
  return (
    <g>
      <rect className="glyph" x="-14" y="-4" width="28" height="20" rx="3" />
      {[-7, 0, 7].map((x) => <line key={x} className="glyph" x1={x} y1="-1" x2={x} y2="13" />)}
      {on && [-7, 0, 7].map((x, i) => (
        <path key={x} className="glyph heat" d={`M${x} -8 q 3 -3 0 -6 q -3 -3 0 -6`} opacity="0">
          <animateTransform attributeName="transform" type="translate" values="0 4; 0 -5" dur="1.6s" begin={`${-i * 0.55}s`} repeatCount="indefinite" />
          <animate attributeName="opacity" values="0;1;0" dur="1.6s" begin={`${-i * 0.55}s`} repeatCount="indefinite" />
        </path>
      ))}
    </g>
  );
}

// rising heat waves (radiator, thermostatic head, floor heating)
const HeatWaves = ({ xs, y }) => xs.map((x, i) => (
  <path key={x} className="glyph heat" d={`M${x} ${y} q 3 -3 0 -6 q -3 -3 0 -6`} opacity="0">
    <animateTransform attributeName="transform" type="translate" values="0 4; 0 -5" dur="1.6s" begin={`${-i * 0.55}s`} repeatCount="indefinite" />
    <animate attributeName="opacity" values="0;1;0" dur="1.6s" begin={`${-i * 0.55}s`} repeatCount="indefinite" />
  </path>
));

// thermostatic radiator head on its valve: ribbed knob, neck, pipe
function Trv({ on }) {
  return (
    <g>
      <rect className="glyph" x="-7" y="-15" width="14" height="17" rx="4" />
      {[-3, 0, 3].map((x) => <line key={x} className="glyph" x1={x} y1="-11" x2={x} y2="-2" />)}
      <rect className="glyph" x="-3.5" y="2" width="7" height="4" rx="1" />
      <rect className="glyph" x="-15" y="6" width="30" height="8" rx="2" />
      {on && <HeatWaves xs={[-12, 12]} y={-1} />}
    </g>
  );
}

// floor heating: serpentine pipe under the floor line
function FloorHeat({ on }) {
  return (
    <g>
      <path className="glyph" d="M-13 -4 H8 a4 4 0 0 1 0 8 H-8 a4 4 0 0 0 0 8 H13" />
      <line className="glyph" x1="-16" y1="-9" x2="16" y2="-9" />
      {on && <HeatWaves xs={[-8, 0, 8]} y={-11} />}
    </g>
  );
}

function Bulb({ on }) {
  return (
    <g>
      {on && <circle className="glow" r="22"><animate attributeName="opacity" values=".12;.28;.12" dur="2.4s" repeatCount="indefinite" /></circle>}
      <path className="glyph" d="M-8 4 C -14 -2, -12 -16, 0 -16 C 12 -16, 14 -2, 8 4 L 7 8 L -7 8 Z" />
      <line className="glyph" x1="-6" y1="12" x2="6" y2="12" />
      <line className="glyph" x1="-4" y1="16" x2="4" y2="16" />
      {on && <path className="glyph" d="M-3 2 L 0 -6 L 3 2" />}
    </g>
  );
}

function Power() {
  return (
    <g>
      <path className="glyph" d="M-9 -9 A 13 13 0 1 0 9 -9" />
      <line className="glyph" x1="0" y1="-15" x2="0" y2="-2" />
    </g>
  );
}

function Vent({ on }) {
  return (
    <g>
      {[-8, 0, 8].map((y, i) => (
        <path key={y} className="glyph" d={`M-14 ${y} q 7 -5 14 0 t 14 0`}>
          {on && <animateTransform attributeName="transform" type="translate" values="-3 0; 3 0; -3 0" dur="1.2s" begin={`${-i * 0.3}s`} repeatCount="indefinite" />}
        </path>
      ))}
    </g>
  );
}

// power monitor: a plug
function Plug({ on }) {
  return (
    <g>
      <path className="glyph" d="M-6 -14 v8 M6 -14 v8 M-11 -6 h22 v6 a11 11 0 0 1 -22 0 z M0 11 v6" />
      {on && <circle cx="0" cy="3" r="2.5" className="glyph fill" />}
    </g>
  );
}

// speed preset: 4 rising bars, the first `level` filled
function Speed({ level = 1, on }) {
  return (
    <g>
      {[0, 1, 2, 3].map((i) => {
        const h = 7 + i * 5, x = -13 + i * 7;
        return <rect key={i} x={x} y={11 - h} width="5" height={h} rx="1.5"
          className={i < level ? "glyph fill" : "glyph"} style={i < level ? undefined : { strokeWidth: 1.6 }} />;
      })}
      {on && <circle cx="12" cy="-11" r="2.5" className="glyph fill" />}
    </g>
  );
}

function Cover({ value }) {
  const open = value === "open" || value === "opening";
  const moving = value === "opening" || value === "closing";
  const slats = open ? 2 : 5;
  return (
    <g>
      <rect className="glyph" x="-14" y="-15" width="28" height="30" rx="2" />
      {Array.from({ length: slats }).map((_, i) => (
        <line key={i} className="glyph" x1="-11" y1={-11 + i * 5} x2="11" y2={-11 + i * 5} />
      ))}
      {moving && <path className="glyph heat" d={value === "opening" ? "M0 10 L0 2 M-3 5 L0 2 L3 5" : "M0 2 L0 10 M-3 7 L0 10 L3 7"} />}
    </g>
  );
}

function Blinds() {
  return (
    <g>
      <line className="glyph" x1="-14" y1="-14" x2="14" y2="-14" />
      <path className="glyph" d="M-12 -14 L -12 12 M 12 -14 L 12 12" />
      <path className="glyph" d="M-3 -6 L 0 -9 L 3 -6 M -3 4 L 0 7 L 3 4" />
      <line className="glyph" x1="0" y1="-9" x2="0" y2="7" />
    </g>
  );
}

function Climate({ value, on }) {
  const heat = value === "heat";
  return heat ? (
    <g>
      <circle className="glyph" r="6" />
      {[0, 45, 90, 135, 180, 225, 270, 315].map((a) => <line key={a} className="glyph" x1="0" y1="-10" x2="0" y2="-15" transform={`rotate(${a})`} />)}
      {on && <Spin dur="8s" />}
    </g>
  ) : (
    <g>
      {[0, 60, 120].map((a) => (
        <g key={a} transform={`rotate(${a})`}>
          <line className="glyph" x1="0" y1="-15" x2="0" y2="15" />
          <path className="glyph" d="M-4 -11 L0 -7 L4 -11 M-4 11 L0 7 L4 11" />
        </g>
      ))}
      {on && <Spin dur="6s" />}
    </g>
  );
}

function Thermo() {
  return (
    <g>
      <path className="glyph" d="M-3 6 L -3 -12 A 3 3 0 0 1 3 -12 L 3 6" />
      <circle className="glyph" cy="10" r="5.5" />
      <circle className="glyph fill" cy="10" r="2.5" />
    </g>
  );
}

// icon variants of a kind (node.icon); a Zigbee thermostatic head (ref …trv:…) is drawn as a head by default
export const VALVE_ICONS = [["radiator", "радиатор"], ["trv", "термоголовка"], ["floor", "тёплый пол"]];
export const nodeIcon = (n) => n.icon || (n.kind !== "valve" ? "" : /(^|\/)trv:/.test(n.ref || "") ? "trv" : "radiator");

// Zigbee thermostatic head (its own setpoint, range and step from the device)
export const isTrv = (n) => n?.kind === "valve" && /(^|\/)trv:/.test(n.ref || "");
export const trvRange = (st) => {
  const a = st?.attrs || {};
  const step = Number(a.target_temp_step) || 0.5;
  const min = a.min_temp != null ? Number(a.min_temp) : 5, max = a.max_temp != null ? Number(a.max_temp) : 30;
  const clamp = (v) => Math.min(max, Math.max(min, Math.round(v / step) * step));
  return { min, max, step, clamp, sp: a.temperature != null ? Number(a.temperature) : null };
};

export default function Glyph({ kind, value, on, level, icon }) {
  if (kind === "valve" && icon === "trv") return <Trv on={on} />;
  if (kind === "valve" && icon === "floor") return <FloorHeat on={on} />;
  switch (kind) {
    case "preset": return <Speed level={level} on={on} />;
    case "power": return <Plug on={on} />;
    case "fan": return <Fan on={on} />;
    case "valve": return <Radiator on={on} />;
    case "light": return <Bulb on={on} />;
    case "vent": return <Vent on={on} />;
    case "cover": return <Cover value={value} />;
    case "action": return <Blinds />;
    case "climate": return <Climate value={value} on={on} />;
    case "sensor": return <Thermo />;
    case "select": return <Vent on={on} />;
    default: return <Power />;
  }
}

// nothing to switch: sensors and power monitors
export const readOnlyKind = (kind) => kind === "sensor" || kind === "power";

export const isOnState = (kind, v) => {
  if (["light", "relay", "fan", "valve", "vent", "preset", "power"].includes(kind)) return v === "on";
  if (kind === "climate") return v && !["off", "unavailable", "unknown"].includes(v);
  if (kind === "cover") return v === "open" || v === "opening";
  if (kind === "select") return ["Мин", "Сред", "Макс"].includes(v);
  return false;
};

export const stateRU = (kind, st, node) => {
  if (!st) return "—";
  const v = st.value;
  if (!st.available || v === "unavailable") return "нет связи";
  if (kind === "power") return v === "on" ? "питание есть" : v === "off" ? "нет питания" : v;
  if (kind === "preset") return `${parseFloat(node?.option) || node?.option || ""}${node?.unit ? " " + node.unit : ""}${v === "on" ? " · выбрана" : ""}`;
  if (kind === "vent" && (v === "on" || v === "off")) return v === "on" ? "работает" : "стоп";
  if (kind === "select") return node?.unit && !isNaN(parseFloat(v)) ? `${parseFloat(v)} ${node.unit}` : v;
  if (kind === "fan" && node?.speed && st.attrs?.speed != null) return v === "on" ? `ВКЛ ${st.attrs.speed}%` : "ВЫКЛ";
  if (kind === "light" && v === "on" && st.attrs?.brightness != null) return `ВКЛ ${Math.max(1, Math.round(st.attrs.brightness / 2.55))}%`;
  if (kind === "sensor") {
    if (st.num != null) return `${Number(st.num).toFixed(st.attrs?.unit_of_measurement === "лк" || st.attrs?.unit_of_measurement === "lx" ? 0 : 1)}${st.attrs?.unit_of_measurement ? " " + st.attrs.unit_of_measurement : ""}`.replace(" °C", "°C");
    if (v === "on") return "есть";
    if (v === "off") return "нет";
    return v;
  }
  if (kind === "action") return "команды";
  const map = { on: "ВКЛ", off: "ВЫКЛ", open: "открыто", closed: "закрыто", opening: "открывается", closing: "закрывается",
    cool: "охлаждение", heat: "нагрев", fan_only: "вентиляция", dry: "осушение", auto: "авто", heat_cool: "авто", unknown: "нет данных" };
  return map[v] || v;
};
