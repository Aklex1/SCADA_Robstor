// Summarize discovery/raw/*.json: dashboards -> views -> entities used, with current state.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const only = process.argv[2];

function collect(node, acc) {
  if (Array.isArray(node)) { node.forEach(n => collect(n, acc)); return acc; }
  if (node && typeof node === "object") {
    for (const [k, v] of Object.entries(node)) {
      if ((k === "entity" || k === "entity_id") && typeof v === "string" && v.includes(".")) acc.add(v);
      else if (k === "entity_id" && Array.isArray(v)) v.forEach(x => typeof x === "string" && acc.add(x));
      else if ((k === "perform_action" || k === "service") && typeof v === "string") acc.add("svc:" + v);
      else collect(v, acc);
    }
  }
  return acc;
}

for (const f of fs.readdirSync(path.join(here, "raw"))) {
  const name = f.replace(".json", "");
  if (only && name !== only) continue;
  const d = JSON.parse(fs.readFileSync(path.join(here, "raw", f), "utf8"));
  const st = Object.fromEntries(d.states.map(s => [s.entity_id, s]));
  console.log(`\n######## ${name}`);
  for (const [dash, cfg] of Object.entries(d.lovelace)) {
    if (!cfg || cfg.error || !cfg.views) { console.log(`-- ${dash}: ${cfg?.error?.message || "auto/empty"}`); continue; }
    for (const v of cfg.views) {
      const ents = [...collect(v, new Set())];
      console.log(`-- ${dash} / view "${v.title || v.path || "?"}" (${ents.length})`);
      for (const e of ents.sort()) {
        const s = st[e];
        console.log(`     ${e}  = ${s ? s.state : "?"}  ${s?.attributes?.friendly_name ? "«" + s.attributes.friendly_name + "»" : ""}`);
      }
    }
  }
}
