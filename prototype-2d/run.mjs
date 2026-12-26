// A prototype, and not a part of Nimbus: the 2D map drawn on the city plan of
// the 3D world. It is here so that the plan can be judged and is deleted
// before this branch is merged (docs/HANDOFF-PROMPT-2D-MAP.md).
//
//   node prototype-2d/run.mjs <folder for the pictures> [resources.json]
//
// It serves the real page with mock.js laid over the map, and photographs it.
// resources.json is a saved /api/resources, for a larger world.
import http from "node:http";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { launch, sleep } from "../test/map-live/chrome.mjs";

const [out = "prototype-2d/shots", big] = process.argv.slice(2), at = (f) => new URL(f, import.meta.url);
mkdirSync(out, { recursive: true });
const TYPES = { js: "text/javascript", css: "text/css", html: "text/html", json: "application/json" };
const srv = http.createServer((q, r) => {
  const f = q.url.split("?")[0].slice(1) || "index.html";
  if (f === "big.json" && big) return r.end(readFileSync(big));
  const path = [at("./" + f), at("../internal/ui/static/" + f)].find((p) => /^[\w./-]+$/.test(f) && !f.includes("..") && existsSync(p));
  if (!path) return r.writeHead(404).end();
  r.writeHead(200, { "content-type": TYPES[f.split(".").pop()] || "text/plain" });
  r.end(f === "view-flat.js" ? readFileSync(path, "utf8").replace("full: false", "full: true") : readFileSync(path));
});
await new Promise((ok) => srv.listen(0, "127.0.0.1", ok));
const url = `http://127.0.0.1:${srv.address().port}/`;
const WORLDS = [["fixture.json", [["empire", { all: 1, s: 0.075 }], ["city", { cloud: "azure", s: 0.26 }], ["district", { name: "rg-nimbus-app", s: 0.7 }], ["building", { name: "kv-nimbus-app", s: 1.25 }], ["night", { cloud: "azure", s: 0.26, night: true }]]]];
if (big) WORLDS.push(["big.json", [["1000-empire", { all: 1, s: 0.045 }], ["1000-district", { name: "rg-team-1", s: 0.55 }]]]);
const shoot = async (p, worlds) => {
  await p.open(url + "?fixture&map"); await sleep(2500);
  for (const [src, shots] of worlds) {
    console.log(src, JSON.stringify(await p.evaluate((u) => import("./mock.js").then((m) => m.load(u)), src)));
    for (const [name, o] of shots) {
      const did = await p.evaluate((o) => import("./mock.js").then((m) => {
        const M = window.mockModel, list = [...M.nodes.values()]; let at;
        if (o.all) { const c = M.empire.children.filter((k) => k.mid && !k.absent), mid = (v) => (Math.min(...v) + Math.max(...v)) / 2, a = mid(c.map((k) => k.mid.x - k.mid.y)), b = mid(c.map((k) => k.mid.x + k.mid.y)); at = { x: (a + b) / 2, y: (b - a) / 2 }; }
        else { const k = o.cloud ? M.empire.children.find((c) => c.cloud === o.cloud) : list.find((c) => c.name === o.name); at = k.at || k.mid; }
        return m.draw({ ...o, at });
      }), o);
      console.log(" ", name, JSON.stringify(did));
      writeFileSync(`${out}/${name}.jpg`, Buffer.from((await p.send("Page.captureScreenshot", { format: "jpeg", quality: 82 })).data, "base64"));
    }
  }
  if (p.errors.length) console.log("errors", p.errors.slice(0, 5));
};
try {
  await Promise.all([[{ width: 1600, height: 900, dpr: 1 }, WORLDS], [{ width: 390, height: 780, dpr: 2, phone: true }, [["fixture.json", [["phone", { cloud: "azure", s: 0.13 }]]]]]].map(async ([o, w]) => { const p = await launch({ ...o, reduced: true }); try { await shoot(p, w); } finally { await p.end(); } }));
} finally { srv.close(); srv.closeAllConnections(); }
