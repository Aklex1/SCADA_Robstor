import React from "react";

// Авто / Ручной switch. value: true | false | null (mixed).
export default function ModeSwitch({ value, onChange, disabled, small }) {
  const style = small ? { padding: "4px 9px", fontSize: 11 } : undefined;
  return (
    <div className={"am" + (value === null ? " mixed" : "")} title={value === null ? "Режимы узлов различаются" : undefined}>
      <button style={style} className={value === true ? "sel-auto" : ""} disabled={disabled} onClick={() => onChange(true)}>Авто</button>
      <button style={style} className={value === false ? "sel-man" : ""} disabled={disabled} onClick={() => onChange(false)}>Ручной</button>
    </div>
  );
}

export function aggregateMode(ids, modes) {
  const vals = ids.map((id) => !!modes[id]);
  if (!vals.length) return null;
  if (vals.every((v) => v)) return true;
  if (vals.every((v) => !v)) return false;
  return null;
}
