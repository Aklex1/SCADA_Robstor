// REST client + WebSocket with auto-reconnect.

const TOKEN_KEY = "scada.token";

export function getToken() {
  try { return localStorage.getItem(TOKEN_KEY) || ""; } catch { return ""; }
}
export function setToken(t) {
  try { t ? localStorage.setItem(TOKEN_KEY, t) : localStorage.removeItem(TOKEN_KEY); } catch {}
}

export class ApiError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

export async function api(path, { method = "GET", body } = {}) {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", Authorization: "Bearer " + getToken() },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch {}
  if (res.status === 401 && path !== "/api/login") {
    setToken("");
    window.dispatchEvent(new Event("scada:logout"));
  }
  if (!res.ok) throw new ApiError(res.status, (data && data.error) || res.statusText);
  return data;
}

export function connectWS(onEvent, onStatus) {
  let ws, timer, closed = false, delay = 1000;
  const open = () => {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    ws = new WebSocket(`${proto}://${location.host}/api/ws?token=${encodeURIComponent(getToken())}`);
    ws.onopen = () => { delay = 1000; onStatus(true); };
    ws.onmessage = (m) => { try { onEvent(JSON.parse(m.data)); } catch {} };
    ws.onclose = () => {
      onStatus(false);
      if (!closed) { timer = setTimeout(open, delay); delay = Math.min(delay * 2, 15000); }
    };
  };
  open();
  return () => { closed = true; clearTimeout(timer); ws && ws.close(); };
}

export const DAYS = ["Пн", "Вт", "Ср", "Чт", "Пт", "Сб", "Вс"];
export const PRESETS = { "Будни": 31, "Выходные": 96, "Ежедневно": 127 };

export function daysLabel(mask) {
  for (const [k, v] of Object.entries(PRESETS)) if (v === mask) return k.toLowerCase();
  return DAYS.filter((_, i) => mask & (1 << i)).join(", ");
}
