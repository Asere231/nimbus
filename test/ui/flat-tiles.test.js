// The 2D map's city is painted in squares. Which are needed, which first, and
// which have to be painted again.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutWorld } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/map-town.js";
import { packTown, ROW, PALE, MINE } from "../../internal/ui/static/flat-pack.js";
import { createPainter } from "../../internal/ui/static/flat-paint.js";
import { glowOf } from "../../internal/ui/static/map-glow.js";
import { changedIn, inBox, levelFor, sizeAt, staleIn, wanted, HIGHEST, LOWEST, SIDE } from "../../internal/ui/static/flat-tiles.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources.filter((r) => !r.system);
const cityOf = (rs) => { const model = layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])))), town = buildTown(model); return { model, town, city: packTown(town) }; };
const A = cityOf(list);

test("a view is covered without a gap, from the middle out, and never much enlarged", () => {
  for (const scale of [0.03, 0.1, 0.33, 1, 2.9]) {
    const box = { x: -700.5 / scale, y: 55 / scale, w: 1600 / scale, h: 900 / scale }, w = wanted(box, scale, { x: -9000, y: -9000, w: 18000, h: 18000 });
    assert.ok(scale / 2 ** w.z < 1.25, `${scale} on ${w.z}`); assert.equal(w.z, levelFor(scale));
    for (const [x, y] of [[0, 0], [box.w - 0.01, 0], [0, box.h - 0.01], [box.w / 2, box.h / 2], [box.w - 0.01, box.h - 0.01]]) assert.equal(w.seen.filter((t) => box.x + x >= t.x && box.x + x < t.x + t.d && box.y + y >= t.y && box.y + y < t.y + t.d).length, 1);
    const off = w.seen.map((t) => Math.hypot(t.x + t.d / 2 - box.x - box.w / 2, t.y + t.d / 2 - box.y - box.h / 2)); assert.deepEqual(off, off.slice().sort((a, b) => a - b));
    assert.equal(new Set(w.all.map((t) => t.id)).size, w.all.length); assert.deepEqual(w.all.slice(0, w.seen.length), w.seen);
  }
  assert.equal(levelFor(1000), HIGHEST); assert.equal(levelFor(1e-6), LOWEST); assert.equal(sizeAt(0), SIDE);
});

test("each resource has a ring in its place, and scenery has none", () => {
  const { town, city } = A; assert.equal(city.rings.length / 4, town.plots.length); assert.ok(town.plots.length > 40);
  town.plots.forEach((it, i) => { const at = it.node.at || it.node.mid, [x, , color, full] = city.rings.slice(i * 4, i * 4 + 4); assert.ok(Math.abs(x - (at.x - at.y) * 64) < 130, `${it.node.name}: ${x}`); assert.equal(color, glowOf(it.node)); assert.ok(full > 0); });
  let plain = 0; for (let i = 0; i < city.flags.length; i++) { assert.ok(!(city.flags[i] & PALE && city.flags[i] & MINE)); if (city.flags[i] & PALE) plain++; } assert.ok(plain > 1000);
  for (let i = 1; i < city.flags.length; i++) { const at = (k) => city.items[k * ROW + 4]; assert.ok(at(i) >= at(i - 1) - 1e-2, "from the back to the front"); }
});

test("a change is painted where it is, and nowhere else", () => {
  assert.deepEqual(changedIn(A.city, A.city), []);
  const failed = list.find((r) => /virtualMachines$/i.test(r.type) && r.cloud !== "aws") || list.find((r) => A.model.nodes.get(r.id.toLowerCase())?.at), now = { ...failed, status: "Failed", body: { ...failed.body, properties: { ...(failed.body || {}).properties, provisioningState: "Failed" } } };
  const B = cityOf(list.map((r) => (r === failed ? now : r))), boxes = changedIn(A.city, B.city), node = B.model.nodes.get(failed.id.toLowerCase());
  assert.equal(node.status.state, "failed"); assert.ok(boxes.length > 0 && boxes.length < 20, "boxes: " + boxes.length);
  const all = inBox(-1, { x: -8000, y: -8000, w: 16000, h: 16000 }), stale = staleIn(all, boxes); assert.ok(stale.length > 0 && stale.length < all.length / 20, `${stale.length} of ${all.length}`);
  const x = (node.at.x - node.at.y) * 64, y = (node.at.x + node.at.y) * 32; assert.ok(stale.some((t) => x >= t.x && x < t.x + t.d && y >= t.y && y < t.y + t.d), "its own square is one of them");
});

test("what is gone, and one of two alike, are changes too", () => {
  const city = (...rows) => ({ hash: Uint32Array.from(rows.map((r) => r[0])), box: Float32Array.from(rows.flatMap((r) => [r[1], 0, 10, 10])) });
  assert.deepEqual(changedIn(city([7, 1], [7, 50], [9, 90]), city([7, 50])).map((b) => b.x).length, 2);
  assert.deepEqual(changedIn(city([9, 90], [7, 1]), city([7, 1])).map((b) => b.x), [90]); assert.deepEqual(changedIn(city([7, 1]), city([7, 1], [8, 30])).map((b) => b.x), [30]);
});

// A canvas that only writes down what it is asked to do.
globalThis.ImageData ??= class { constructor(data, width, height) { Object.assign(this, { data, width, height }); } };
function recorder() {
  const log = [], surface = (w, h) => { const canvas = { w, h }, g = new Proxy({}, { get: (o, k) => (k in o ? o[k] : k === "createImageData" ? (a, b) => new ImageData(new Uint8ClampedArray(a * b * 4), a, b) : (...a) => { log.push([k, a, o.fillStyle, canvas]); return { addColorStop() {} }; }), set: (o, k, v) => { o[k] = v; return true; } }); return { canvas, g }; };
  return { log, surface };
}

test("a square shows its resources, the same every time, and is quicker the second time", () => {
  const { log, surface } = recorder(), painter = createPainter(surface, 8); painter.setCity(A.city);
  const node = [...A.model.nodes.values()].find((n) => n.building && n.at), x = (node.at.x - node.at.y) * 64, y = (node.at.x + node.at.y) * 32, d = sizeAt(-1), job = { z: -1, i: Math.floor(x / d), j: Math.floor(y / d), night: false };
  painter.tile(job); const first = log.splice(0), drawn = first.filter(([k, a]) => k === "drawImage" && a[0].w === 1024), puts = first.filter(([k]) => k === "putImageData");
  assert.ok(drawn.length > 30, "drawn: " + drawn.length); assert.ok(first.filter(([k, a]) => k === "arc" && a[2] > 0).length >= 3, "its ring");
  // To write on a sheet between two readings of it copies the whole sheet: the
  // first picture of a city took twelve seconds that way, and takes one.
  const last = first.findLastIndex(([k]) => k === "putImageData"), from = first.findIndex(([k, a]) => k === "drawImage" && a[0].w === 1024); assert.ok(last < from, "all are cast before the first is drawn"); assert.ok(puts.length > 5);
  painter.tile(job); const again = log.splice(0); assert.equal(again.filter(([k]) => k === "putImageData").length, 1, "only the ground"); assert.deepEqual(again.filter(([k, a]) => k === "drawImage" && a[0].w === 1024).map(([, a]) => a.slice(5, 7)), drawn.map(([, a]) => a.slice(5, 7)));
});
