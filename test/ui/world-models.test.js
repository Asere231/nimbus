// Every building of the 3D world, checked as a mesh.
import { test } from "node:test";
import assert from "node:assert/strict";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { MODELS, modelOf, topOf } from "../../internal/ui/static/world-models.js";
import { PAT } from "../../internal/ui/static/world-mesh.js";

const LEAD = 0x7b93a4;

test("every kind of building has a model of its own", () => {
  for (const k of Object.keys(KINDS)) assert.equal(typeof MODELS[k], "function", k + " would be drawn as a plain hall");
  const shapes = new Map();
  for (const k of Object.keys(KINDS)) { const g = modelOf(k, LEAD), s = `${g.triangles}/${g.top.toFixed(2)}`; assert.ok(!shapes.has(s), `${k} looks like ${shapes.get(s)}`); shapes.set(s, k); }
});

test("a building is whole, stays on its plot and is no taller than Hagia Sophia", () => {
  const great = topOf("sophia");
  assert.ok(great > 55 && great < 64, "about 55 metres to the top of the dome, and a cross: " + great);
  for (const k of Object.keys(KINDS)) for (const fine of [true, false]) {
    const g = modelOf(k, LEAD, 0, fine);
    assert.ok(g.position.every(Number.isFinite) && g.normal.every(Number.isFinite), k + " has a hole in it");
    assert.ok(g.reach <= 12.61, `${k} is ${g.reach} m wide of its plot's middle`);
    assert.ok(g.top > 3 && g.top < great * 0.75, `${k} is ${g.top} m high`);
    for (let i = 0; i < g.normal.length; i += 3) assert.ok(Math.abs(Math.hypot(g.normal[i], g.normal[i + 1], g.normal[i + 2]) - 1) < 0.06, k + " has a crooked normal");
  }
});

test("far away a building costs a fraction, and is as tall", () => {
  for (const k of [...Object.keys(KINDS), "wall", "outer", "tower", "bastion", "gate", "olive"]) {
    const near = modelOf(k, LEAD), far = modelOf(k, LEAD, 0, false);
    assert.ok(near.triangles < 2600, `${k} near: ${near.triangles}`); assert.ok(far.triangles < 760, `${k} far: ${far.triangles}`);
    if (/^(house|insula|library|wall|granary)$/.test(k)) assert.ok(near.pat.includes(PAT.window) !== (k === "wall") && !far.pat.includes(PAT.window), k + " has windows only close by");
    assert.ok(far.top > near.top * 0.68, `${k} shrinks from ${near.top} to ${far.top}`);
  }
});

test("Hagia Sophia has forty windows under the dome, lit, and she is in the apse", () => {
  const g = modelOf("sophia", LEAD), ring = new Set();
  // Each window looks its own way, so the ways are counted.
  for (let i = 0; i < g.pat.length; i++) if (g.pat[i] === PAT.window && g.position[3 * i + 1] > 42 && g.position[3 * i + 1] < 49) {
    ring.add(Math.round((Math.atan2(g.normal[3 * i + 2], g.normal[3 * i]) * 1800) / Math.PI));
  }
  assert.equal(ring.size, 40);
  assert.ok(g.position.some((v, i) => i % 3 === 0 && v > 47 && g.pat[(i / 3) | 0] === PAT.gold), "the gold of the apse, at the east end");
  assert.ok(g.triangles < 16000, "triangles " + g.triangles);
});

test("a roof has its city's colour, however it is written", () => {
  assert.deepEqual(modelOf("house", "#6f8fa3").color, modelOf("house", 0x6f8fa3).color);
  assert.notDeepEqual(modelOf("house", "#6f8fa3").color, modelOf("house", "#c4552d").color);
});

test("walls are as high as eight floors, towers half as high again, and the two walls stand apart", () => {
  assert.ok(Math.abs(topOf("wall") - 29) < 3, "wall " + topOf("wall"));
  assert.ok(topOf("bastion") > 55 && topOf("tower") > 42 && topOf("gate") > topOf("wall"));
  assert.ok(topOf("outer") < topOf("wall") * 0.75);
});

test("the back wall of a covered walk and its floor beam do not share one plane", () => {
  // Two faces on one plane leave it to the graphics card which is seen. An AMD
  // Radeon on Windows drew the beam as a line of dots (2026-12-26).
  for (const fine of [true, false]) {
    const g = modelOf("stoa", LEAD, 0, fine), faces = [];
    for (let i = 0; i < g.normal.length / 3; i += 6) {
      if (g.normal[3 * i + 2] > -0.99) continue;
      const at = (k) => Array.from({ length: 6 }, (_, j) => g.position[3 * (i + j) + k]), x = at(0), y = at(1);
      faces.push({ z: g.position[3 * i + 2], x0: Math.min(...x), x1: Math.max(...x), y0: Math.min(...y), y1: Math.max(...y) });
    }
    assert.ok(faces.length > 2, "nothing looks backwards, so nothing was checked");
    for (const [i, a] of faces.entries()) for (const b of faces.slice(i + 1)) {
      const over = Math.min(a.x1, b.x1) - Math.max(a.x0, b.x0) > 0.01 && Math.min(a.y1, b.y1) - Math.max(a.y0, b.y0) > 0.01;
      assert.ok(!over || Math.abs(a.z - b.z) >= 0.1, `two faces lie on one another at z ${a.z}, ${fine ? "near" : "far"}`);
    }
  }
});
