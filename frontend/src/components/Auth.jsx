// Sign-in (password or tablet PIN), forced password change, idle auto-logout.
import React, { useEffect, useRef, useState } from "react";
import { api, setToken } from "../api.js";
import { useStore } from "../store.jsx";
import Logo from "./Logo.jsx";

const TABLET_KEY = "scada.tablet"; // {username, name} of the wall tablet this browser belongs to

function tabletOf() {
  try { return JSON.parse(localStorage.getItem(TABLET_KEY) || "null"); } catch { return null; }
}
function rememberTablet(v) {
  try { v ? localStorage.setItem(TABLET_KEY, JSON.stringify(v)) : localStorage.removeItem(TABLET_KEY); } catch {}
}

function PinPad({ value, onChange, onSubmit, busy }) {
  const press = (k) => {
    if (busy) return;
    if (k === "⌫") onChange(value.slice(0, -1));
    else if (k === "OK") onSubmit();
    else if (value.length < 8) onChange(value + k);
  };
  useEffect(() => {
    const f = (e) => {
      if (/^\d$/.test(e.key)) press(e.key);
      else if (e.key === "Backspace") press("⌫");
      else if (e.key === "Enter") press("OK");
    };
    window.addEventListener("keydown", f);
    return () => window.removeEventListener("keydown", f);
  });
  return (
    <>
      <div className="pin-dots" aria-label="PIN">{Array.from({ length: Math.max(4, value.length) }, (_, i) => <span key={i} className={i < value.length ? "on" : ""} />)}</div>
      <div className="pinpad">
        {["1", "2", "3", "4", "5", "6", "7", "8", "9", "⌫", "0", "OK"].map((k) => (
          <button type="button" key={k} className={k === "OK" ? "primary" : ""} disabled={busy || (k === "OK" && value.length < 4)} onClick={() => press(k)}>{k}</button>
        ))}
      </div>
    </>
  );
}

export function LoginPage() {
  const { start } = useStore();
  const saved = tabletOf();
  const [mode, setMode] = useState(saved ? "pin" : "password");
  const [u, setU] = useState(saved?.username || "");
  const [p, setP] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const pin = mode === "pin";

  const submit = async (e) => {
    e?.preventDefault();
    if (busy) return;
    setBusy(true); setErr("");
    try {
      const r = await api("/api/login", { method: "POST", body: pin ? { username: u.trim(), pin: p } : { username: u.trim(), password: p } });
      if (r.user.role === "tablet") rememberTablet({ username: r.user.username, name: r.user.full_name || r.user.username });
      setToken(r.token);
      await start();
    } catch (e2) { setErr(e2.message); setP(""); }
    setBusy(false);
  };

  return (
    <div className="login-wrap">
      <form className={"card login" + (pin ? " tablet-login" : "")} onSubmit={submit}>
        <div className="brand"><Logo size={40} /><h1>ROBSTOR SCADA · вход</h1></div>
        {pin ? (
          <>
            {saved ? <div className="tablet-name">{saved.name}</div>
              : <input autoFocus placeholder="Логин планшета" value={u} onChange={(e) => setU(e.target.value)} autoComplete="username" />}
            <PinPad value={p} onChange={setP} onSubmit={submit} busy={busy || !u} />
          </>
        ) : (
          <>
            <input autoFocus placeholder="Логин" value={u} onChange={(e) => setU(e.target.value)} autoComplete="username" />
            <input type="password" placeholder="Пароль" value={p} onChange={(e) => setP(e.target.value)} autoComplete="current-password" />
          </>
        )}
        {err && <div className="err">{err}</div>}
        {!pin && <button className="primary" disabled={busy || !u || !p}>{busy ? "Вход…" : "Войти"}</button>}
        <button type="button" className="ghost" onClick={() => { setMode(pin ? "password" : "pin"); setErr(""); setP(""); if (pin) setU(""); else setU(saved?.username || ""); }}>
          {pin ? "Вход по паролю" : "Вход для планшета (PIN)"}
        </button>
        {pin && saved && (
          <button type="button" className="ghost" style={{ fontSize: 12 }}
            onClick={() => { rememberTablet(null); setU(""); setMode("pin"); location.reload(); }}>
            Это другой планшет
          </button>
        )}
      </form>
    </div>
  );
}

// Password set by an admin must be replaced by the user before anything else.
export function ChangePasswordScreen() {
  const { user, start, logout } = useStore();
  const [f, setF] = useState({ old: "", n1: "", n2: "" });
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const bad = f.n1.length < 6 ? "не короче 6 символов" : f.n1 !== f.n2 ? "пароли не совпадают" : f.n1 === f.old ? "новый пароль должен отличаться" : "";
  const submit = async (e) => {
    e.preventDefault();
    setBusy(true); setErr("");
    try {
      const r = await api("/api/me/password", { method: "POST", body: { old: f.old, new: f.n1 } });
      setToken(r.token);
      await start();
    } catch (e2) { setErr(e2.message); }
    setBusy(false);
  };
  return (
    <div className="login-wrap">
      <form className="card login" onSubmit={submit}>
        <div className="brand"><Logo size={40} /><h1>Смена пароля</h1></div>
        <div className="hint" style={{ marginTop: 0 }}>
          {user.full_name || user.username}, пароль вам задал администратор. Придумайте свой — его будете знать только вы.
        </div>
        <input type="password" placeholder="Текущий пароль (от администратора)" value={f.old} onChange={(e) => setF({ ...f, old: e.target.value })} autoComplete="current-password" autoFocus />
        <input type="password" placeholder="Новый пароль (мин. 6)" value={f.n1} onChange={(e) => setF({ ...f, n1: e.target.value })} autoComplete="new-password" />
        <input type="password" placeholder="Повторите новый пароль" value={f.n2} onChange={(e) => setF({ ...f, n2: e.target.value })} autoComplete="new-password" />
        {f.n1 && bad && <div className="muted">{bad}</div>}
        {err && <div className="err">{err}</div>}
        <button className="primary" disabled={busy || !f.old || !!bad}>{busy ? "Сохранение…" : "Сменить пароль и войти"}</button>
        <button type="button" className="ghost" onClick={logout}>Выйти</button>
      </form>
    </div>
  );
}

// Idle auto-logout: warning a minute before, then sign-out. Not for wall tablets.
export function IdleLogout() {
  const { user, security, logout } = useStore();
  const min = user?.role === "tablet" ? 0 : security?.idle_min ?? 30;
  const last = useRef(Date.now());
  const [left, setLeft] = useState(null);
  useEffect(() => {
    if (!min) return;
    const touch = () => { last.current = Date.now(); };
    const evs = ["pointerdown", "keydown", "wheel", "touchstart", "mousemove"];
    evs.forEach((e) => window.addEventListener(e, touch, { passive: true }));
    const t = setInterval(() => {
      const rest = min * 60000 - (Date.now() - last.current);
      if (rest <= 0) { logout(); return; }
      setLeft(rest <= 60000 ? Math.ceil(rest / 1000) : null);
    }, 1000);
    return () => { evs.forEach((e) => window.removeEventListener(e, touch)); clearInterval(t); };
  }, [min, logout]);
  if (left == null) return null;
  return (
    <div className="idle-warn" role="alert">
      Нет активности — выход из системы через <b>{left} с</b>. <button className="primary" onClick={() => { last.current = Date.now(); setLeft(null); }}>Я здесь</button>
    </div>
  );
}

// Wall tablet has no logout button: hold the logo 3 s and enter the PIN.
export function useTabletExit() {
  const { user, logout, toast } = useStore();
  const timer = useRef(null);
  const start = () => {
    if (user?.role !== "tablet") return;
    timer.current = setTimeout(async () => {
      const pin = window.prompt("Выход из режима планшета. Введите PIN:");
      if (!pin) return;
      try {
        await api("/api/login", { method: "POST", body: { username: user.username, pin } });
        logout();
      } catch (e) { toast(e.message, "error"); }
    }, 3000);
  };
  const stop = () => clearTimeout(timer.current);
  return { onPointerDown: start, onPointerUp: stop, onPointerLeave: stop };
}
