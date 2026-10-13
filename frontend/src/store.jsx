import React, { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef } from "react";
import { api, connectWS, getToken, setToken } from "./api.js";

const Ctx = createContext(null);

const initial = {
  user: null,
  plant: null,       // { floors: [...] }
  nodes: {},         // full_id -> node meta (with floor)
  states: {},        // full_id -> state
  modes: {},         // full_id -> auto bool
  control: {},       // segment full_id -> bool
  drivers: {},       // name -> online
  alarms: [],        // open alarms (uncleared or unacked)
  journal: [],       // live feed, newest first
  schedulesVersion: 0,
  automations: [],  // scenarios with live status
  autoTypes: [],    // type catalogue (forms)
  layouts: {},       // segment full_id -> {size, preset}
  ws: false,
  toasts: [],
  season: null, // heating season + cooling interlock (GET /api/season)
};

function reducer(s, a) {
  switch (a.type) {
    case "user": return { ...s, user: a.user };
    case "prefs": return { ...s, user: { ...s.user, prefs: a.prefs } };
    case "logout": return { ...initial };
    case "security": return { ...s, security: a.data };
    case "voice": return { ...s, voice: a.data };
    case "season": return { ...s, season: a.data };
    case "plant": {
      const nodes = {};
      for (const f of a.plant.floors)
        for (const l of f.locations)
          for (const seg of l.segments)
            for (const n of seg.nodes || []) nodes[n.full_id] = { ...n, floor: f.id };
      return { ...s, plant: a.plant, nodes, layouts: a.plant.layouts || {} };
    }
    case "layout": return { ...s, layouts: { ...s.layouts, [a.data.segment]: a.data.layout } };
    case "snapshot": return { ...s, states: a.data.states, modes: a.data.modes, control: a.data.control, drivers: a.data.drivers };
    case "ws": return { ...s, ws: a.on };
    case "state": return { ...s, states: { ...s.states, [a.data.id]: a.data.state } };
    case "mode": {
      const modes = { ...s.modes };
      for (const id of a.data.ids) modes[id] = a.data.auto;
      return { ...s, modes };
    }
    case "control": return { ...s, control: { ...s.control, [a.data.segment]: a.data.enabled } };
    case "driver": return { ...s, drivers: { ...s.drivers, [a.data.name]: a.data.online } };
    case "alarms": return { ...s, alarms: a.list };
    case "alarm": {
      const al = a.data;
      const rest = s.alarms.filter((x) => x.id !== al.id);
      const keep = !al.cleared_at || !al.acked_at;
      return { ...s, alarms: keep ? [al, ...rest].sort((x, y) => new Date(y.raised_at) - new Date(x.raised_at)) : rest };
    }
    case "journal": return { ...s, journal: [a.data, ...s.journal].slice(0, 300) };
    case "journalInit": return { ...s, journal: a.list };
    case "schedule": return { ...s, schedulesVersion: s.schedulesVersion + 1 };
    case "automations": return { ...s, automations: a.data || a.list || [] };
    case "autoTypes": return { ...s, autoTypes: a.list || [] };
    case "toast": return { ...s, toasts: [...s.toasts, a.toast] };
    case "untoast": return { ...s, toasts: s.toasts.filter((t) => t.id !== a.id) };
    default: return s;
  }
}

export function StoreProvider({ children }) {
  const [s, dispatch] = useReducer(reducer, initial);
  const wsStop = useRef(null);

  const toast = useCallback((text, kind = "info") => {
    const id = Math.random().toString(36).slice(2);
    dispatch({ type: "toast", toast: { id, text, kind } });
    setTimeout(() => dispatch({ type: "untoast", id }), kind === "error" ? 6000 : 3500);
  }, []);

  const start = useCallback(async () => {
    const [me, security] = await Promise.all([api("/api/me"), api("/api/security").catch(() => null)]);
    dispatch({ type: "security", data: security });
    if (me.must_change_pw) { dispatch({ type: "user", user: me }); return; } // only the password form until changed
    api("/api/voice").then((v) => dispatch({ type: "voice", data: v })).catch(() => {});
    api("/api/season").then((v) => dispatch({ type: "season", data: v })).catch(() => {});
    const [user, plant, alarms, journal, automations, autoTypes] = await Promise.all([
      api("/api/me"), api("/api/plant"), api("/api/alarms"), api("/api/journal?limit=100"),
      api("/api/automations"), api("/api/automation-types"),
    ]);
    dispatch({ type: "automations", list: automations || [] });
    dispatch({ type: "autoTypes", list: autoTypes || [] });
    dispatch({ type: "user", user });
    dispatch({ type: "plant", plant });
    dispatch({ type: "alarms", list: alarms || [] });
    dispatch({ type: "journalInit", list: journal || [] });
    wsStop.current && wsStop.current();
    wsStop.current = connectWS(
      (e) => {
        if (e.type === "plant") { // devices added / moved / hidden: reload the model
          api("/api/plant").then((p) => dispatch({ type: "plant", plant: p })).catch(() => {});
          api("/api/snapshot").then((d) => dispatch({ type: "snapshot", data: d })).catch(() => {});
          return;
        }
        dispatch(e.type === "snapshot" ? { type: "snapshot", data: e.data } : { type: e.type, data: e.data });
      },
      (on) => dispatch({ type: "ws", on })
    );
  }, []);

  const logout = useCallback(() => {
    setToken("");
    wsStop.current && wsStop.current();
    dispatch({ type: "logout" });
  }, []);

  // a new UI version was deployed: reload open pages (wall tablets stay up to date by themselves)
  useEffect(() => {
    const mine = [...document.scripts].map((x) => x.src).find((src) => /assets\/index-[\w-]+\.js/.test(src)) || "";
    if (!mine) return; // dev server
    const t = setInterval(() => {
      fetch("/api/health", { cache: "no-store" }).then((r) => r.json()).then((h) => {
        if (h.web && !mine.endsWith(h.web)) location.reload();
      }).catch(() => {});
    }, 60000);
    return () => clearInterval(t);
  }, []);

  useEffect(() => {
    if (getToken()) start().catch(() => logout());
    const onLogout = () => logout();
    window.addEventListener("scada:logout", onLogout);
    return () => window.removeEventListener("scada:logout", onLogout);
  }, [start, logout]);

  // action helpers with user-visible errors
  const act = useMemo(() => ({
    async command(id, action, value) {
      try { await api(`/api/nodes/${id}/command`, { method: "POST", body: { action, value } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async nodeMode(id, auto) {
      try { await api(`/api/nodes/${id}/mode`, { method: "PUT", body: { auto } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async segmentMode(id, auto) {
      try { await api(`/api/segments/${id}/mode`, { method: "PUT", body: { auto } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async locationMode(id, auto) {
      try { await api(`/api/locations/${id}/mode`, { method: "PUT", body: { auto } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async groupMode(ids, auto, scope) {
      try { await api(`/api/modes`, { method: "PUT", body: { ids, auto, scope } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async moveNode(id, segment, zone, before) {
      try { await api(`/api/devices/move`, { method: "POST", body: { id, segment, zone, before } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async updateDevice(id, patch) {
      try { await api(`/api/devices/${encodeURIComponent(id)}`, { method: "PUT", body: patch }); return true; }
      catch (e) { toast(e.message, "error"); return false; }
    },
    async seasonBlock(id, on) {
      try { dispatch({ type: "season", data: await api(`/api/season/block/${encodeURIComponent(id)}`, { method: "PUT", body: { on } }) }); return true; }
      catch (e) { toast(e.message, "error"); return false; }
    },
    async seasonSave(params) {
      try { dispatch({ type: "season", data: await api("/api/season", { method: "PUT", body: params }) }); toast("Сохранено"); return true; }
      catch (e) { toast(e.message, "error"); return false; }
    },
    async deleteDevice(id) {
      try { await api(`/api/devices/${encodeURIComponent(id)}`, { method: "DELETE" }); return true; }
      catch (e) { toast(e.message, "error"); return false; }
    },
    async setLayout(segment, layout) {
      try { await api(`/api/layouts/${encodeURIComponent(segment)}`, { method: "PUT", body: layout }); }
      catch (e) { toast(e.message, "error"); }
    },
    async autoParams(id, params) {
      try { await api(`/api/automations/${id}/params`, { method: "PATCH", body: params }); return true; }
      catch (e) { toast(e.message, "error"); return false; }
    },
    async savePrefs(prefs) {
      try {
        const p = await api(`/api/me/prefs`, { method: "PUT", body: prefs });
        dispatch({ type: "prefs", prefs: p });
        return true;
      } catch (e) { toast(e.message, "error"); return false; }
    },
    async segmentControl(id, enabled) {
      try { await api(`/api/segments/${id}/control`, { method: "PUT", body: { enabled } }); }
      catch (e) { toast(e.message, "error"); }
    },
    async ack(id) {
      try { await api(`/api/alarms/${id}/ack`, { method: "POST" }); }
      catch (e) { toast(e.message, "error"); }
    },
    async ackAll() {
      try { await api(`/api/alarms/ack-all`, { method: "POST" }); }
      catch (e) { toast(e.message, "error"); }
    },
  }), [toast]);

  const value = useMemo(() => ({ ...s, dispatch, start, logout, toast, act }), [s, start, logout, toast, act]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export const useStore = () => useContext(Ctx);

// roles: viewer < user < location_admin < building_admin < admin ("operator" = can operate = location_admin)
const RANK = { viewer: 1, user: 2, tablet: 2, location_admin: 3, operator: 3, building_admin: 4, admin: 5 };
export const can = (user, role) => !!user && RANK[user.role] >= RANK[role];

export const ROLE_RU = { admin: "Администратор системы", building_admin: "Администратор здания", location_admin: "Администратор локации",
  user: "Пользователь", viewer: "Наблюдатель", tablet: "Планшет" };

export const SYSTEMS_RU = { lighting: "Освещение", curtains: "Шторы", heating: "Отопление", hvac: "Климат",
  ventilation: "Вентиляция", equipment: "Оборудование" };

// control rights by system inside the user's locations (empty list = all systems)
// lamps that are on and this user may switch off now (manual mode, control unlocked, rights)
// heating-season cooling ban of an air conditioner: null (no ban), or the footnote for its card
export const COOL_BAN_MSG = "Установлен запрет охлаждения во время работы отопления. Начало отопительного сезона — на вкладке ИТП";
export function coolBan(season, id) {
  if (!(season?.params?.block || []).includes(id)) return null;
  const supply = season.supply != null ? `, подача ИТП ${Math.round(season.supply)} °C` : "";
  return season.active
    ? { active: true, text: `❄✕ Идёт отопление${supply} — охлаждение запрещено` }
    : { active: false, text: "Запрет охлаждения включится, когда начнётся отопление (признак — вкладка ИТП)" };
}

// «вкл все / выкл все» of a section: devices the user may switch right now (manual mode, control unlocked, online)
// that are not yet in the wanted state. Curtains (cover): open / close. Command buttons (action) are left out.
const ONOFF = ["light", "relay", "fan", "valve", "vent", "climate"];
export function groupTargets(list, want, { states, modes, control, user }) {
  return list.filter((n) => {
    const st = states[n.full_id];
    if (n.hidden || !st?.available || modes[n.full_id] || !control[n.segment] || !can(user, "user") || !canSys(user, n.system)) return false;
    if (n.kind === "cover") return want === "on" ? st.value !== "open" : st.value !== "closed";
    if (!ONOFF.includes(n.kind)) return false;
    const on = n.kind === "climate" ? st.value !== "off" : st.value === "on";
    return want === "on" ? !on : on;
  }).map((n) => n.full_id);
}

export function lightsToOff(list, { states, modes, control, user }) {
  return list.filter((n) => n.kind === "light" && !n.hidden && states[n.full_id]?.value === "on" && states[n.full_id]?.available
    && !modes[n.full_id] && control[n.segment] && can(user, "user") && canSys(user, n.system)).map((n) => n.full_id);
}

export const canSys = (user, system) => !user?.systems?.length || user.role === "admin" || user.systems.includes(system);

// personal display name of a device (per user alias)
export const displayName = (user, node) => (node && user?.prefs?.aliases?.[node.full_id]) || node?.name || "";
