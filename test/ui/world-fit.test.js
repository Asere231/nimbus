// The view from above, which "Fit" goes to: every city whole, as large as the
// window allows, and little sky.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutWorld } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/map-town.js";
import { PLOT } from "../../internal/ui/static/map-land.js";
import { worldCamera } from "../../internal/ui/static/world-geo.js";
import { fitView, sightsOf } from "../../internal/ui/static/world-flight.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const st = list.find((r) => /storageaccounts$/i.test(r.type)), more = (n) => [...list, ...Array.from({ length: n }, (_, i) => ({ ...st, id: st.id + "x" + i, name: "n" + i }))];
const worldOf = (rs) => { const model = layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])))); return { model, town: buildTown(model) }; };
const worlds = [["the sample", worldOf(list)], ["220", worldOf(more(160))], ["one city", worldOf(list.filter((r) => r.cloud === "aws"))]];
const NONE = { left: 0, right: 0, top: 0, bottom: 0 };
const shown = (w, view, room) => {
  const cam = worldCamera(view, w.model.world, w.town.heights);
  cam.shift = (room.left - room.right) / 2; cam.lift = -room.bottom / 2;
  Object.assign(cam, fitView(w.model, cam, room)); cam.settle();
  return cam;
};
const VIEWS = [[1440, 820, { ...NONE, top: 44 }], [1440, 820, { left: 264, right: 392, top: 44, bottom: 0 }], [1920, 1080, NONE], [1024, 768, NONE], [390, 844, { ...NONE, top: 96, bottom: 60 }]];

test("everything there is can be seen, in any window and beside any panel", () => {
  for (const [name, w] of worlds) for (const [width, height, room] of VIEWS) {
    const cam = shown(w, { width, height }, room);
    // Every building itself, and not only the points that the view is made from.
    const all = [...w.model.nodes.values()].filter((n) => n.building && n.at && !n.absent).map((n) => [n.name, n.at]);
    for (const c of w.model.empire.children) if (!c.absent) for (const p of c.poly) all.push([c.name, p]);
    for (const [what, p] of all) {
      const s = cam.see(p.x * PLOT, 0, p.y * PLOT);
      assert.ok(!s.behind && s.x >= room.left && s.x <= width - room.right && s.y >= room.top && s.y <= height - room.bottom, `${name}, ${width}x${height}: ${what} is at ${s.x.toFixed()}, ${s.y.toFixed()}`);
    }
  }
});

test("it fills the window: from edge to edge one way at least, and half of it the other", () => {
  for (const [name, w] of worlds) for (const [width, height, room] of VIEWS) {
    const cam = shown(w, { width, height }, room), s = sightsOf(w.model).map((p) => cam.see(p.x, p.y, p.z));
    const wide = (Math.max(...s.map((p) => p.x)) - Math.min(...s.map((p) => p.x))) / (width - room.left - room.right), tall = (Math.max(...s.map((p) => p.y)) - Math.min(...s.map((p) => p.y))) / (height - room.top - room.bottom);
    assert.ok(Math.max(wide, tall) > 0.76, `${name}, ${width}x${height}: ${wide.toFixed(2)} by ${tall.toFixed(2)}`);
    if (width > height && !room.left) assert.ok(Math.min(wide, tall) > 0.5, `${name}, ${width}x${height}: ${wide.toFixed(2)} by ${tall.toFixed(2)}`);
  }
});

test("the window is land and sea to its upper edge, and no sky", () => {
  for (const [name, w] of worlds) for (const [width, height, room] of VIEWS) {
    const cam = shown(w, { width, height }, room);
    const horizon = height / 2 + cam.lift - Math.tan(cam.pitch) * (height / 2 / Math.tan(cam.fov / 2));
    assert.ok(horizon < room.top + 1, `${name}, ${width}x${height}: the horizon is at ${horizon.toFixed()}`);
    assert.ok(cam.pitch < 1.2, "and it is no plan drawn from straight above: " + cam.pitch);
  }
});

test("behind the cities the land goes on to both sides of the view, without an end", () => {
  // It once narrowed towards the horizon, and its two ends stood torn in the haze.
  for (const [name, w] of worlds) for (const [width, height, room] of VIEWS.slice(0, 1)) {
    const cam = shown(w, { width, height }, room), far = Math.max(...w.model.empire.children.filter((c) => !c.absent).map((c) => Math.hypot(c.mid.x * PLOT - cam.eye.x, c.mid.y * PLOT - cam.eye.z)));
    let sea = 0;
    for (let sx = 0; sx <= width; sx += 20) for (const k of [2, 2.6, 3.4, 5]) {
      const d = cam.ray(sx, height / 2), n = Math.hypot(d.x, d.z), at = far * k + 5000, x = cam.eye.x + (d.x / n) * at, z = cam.eye.z + (d.z / n) * at;
      if (w.model.coast.shore(x / PLOT, z / PLOT) > 0) sea++;
    }
    assert.ok(sea <= 3, `${name}: ${sea} of ${4 * (width / 20 + 1)} points far behind are open water`);
  }
});

test("an empty world has nothing to fit", () => {
  const w = worlds[0][1];
  assert.equal(fitView(layoutWorld(buildModel(new Map())), worldCamera({ width: 900, height: 700 }, w.model.world, w.town.heights), NONE), null);
});
