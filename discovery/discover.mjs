// Read-only discovery of Home Assistant instances: dashboards, entities, devices, areas.
// Usage: node discovery/discover.mjs   (reads ../secrets.env, writes discovery/raw/<name>.json)
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const env = Object.fromEntries(
  fs.readFileSync(path.join(here, "..", "secrets.env"), "utf8")
    .split(/\r?\n/).filter(l => l && !l.startsWith("#") && l.includes("="))
    .map(l => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)])
);

const targets = ["RESTORAN", "OFFICE", "RECEPTION", "CAFE"].map(k => ({
  name: k.toLowerCase(), url: env[`HA_${k}_URL`], token: env[`HA_${k}_TOKEN`],
}));

function ws(url, token) {
  return new Promise((resolve, reject) => {
    const sock = new WebSocket(url.replace(/^http/, "ws") + "/api/websocket");
    let id = 1; const pending = new Map();
    const t = setTimeout(() => reject(new Error("ws timeout")), 15000);
    sock.onerror = e => reject(new Error("ws error " + (e.message || "")));
    sock.onmessage = ev => {
      const m = JSON.parse(ev.data);
      if (m.type === "auth_required") sock.send(JSON.stringify({ type: "auth", access_token: token }));
      else if (m.type === "auth_invalid") reject(new Error("auth_invalid"));
      else if (m.type === "auth_ok") {
        clearTimeout(t);
        resolve({
          call: (msg) => new Promise((res) => {
            const i = id++; pending.set(i, res); sock.send(JSON.stringify({ ...msg, id: i }));
          }),
          close: () => sock.close(),
        });
      } else if (m.type === "result" && pending.has(m.id)) {
        pending.get(m.id)(m.success ? m.result : { error: m.error }); pending.delete(m.id);
      }
    };
  });
}

fs.mkdirSync(path.join(here, "raw"), { recursive: true });

for (const t of targets) {
  try {
    const c = await ws(t.url, t.token);
    const out = {};
    out.config = await c.call({ type: "get_config" });
    out.states = await c.call({ type: "get_states" });
    out.devices = await c.call({ type: "config/device_registry/list" });
    out.entities = await c.call({ type: "config/entity_registry/list" });
    out.areas = await c.call({ type: "config/area_registry/list" });
    out.dashboards = await c.call({ type: "lovelace/dashboards/list" });
    out.lovelace = { _default: await c.call({ type: "lovelace/config", url_path: null }) };
    for (const d of Array.isArray(out.dashboards) ? out.dashboards : []) {
      out.lovelace[d.url_path] = await c.call({ type: "lovelace/config", url_path: d.url_path });
    }
    c.close();
    fs.writeFileSync(path.join(here, "raw", `${t.name}.json`), JSON.stringify(out, null, 1));
    const doms = {};
    for (const s of out.states) { const d = s.entity_id.split(".")[0]; doms[d] = (doms[d] || 0) + 1; }
    console.log(`${t.name} ${t.url} OK  HA ${out.config.version}  location="${out.config.location_name}"  ` +
      `entities=${out.states.length} dashboards=${(out.dashboards || []).map(d => d.url_path).join(",")}`);
    console.log("   domains:", JSON.stringify(doms));
  } catch (e) {
    console.log(`${t.name} ${t.url} FAILED: ${e.message}`);
  }
}
