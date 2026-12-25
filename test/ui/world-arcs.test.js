// The connections of the 3D world: ribbons over the roofs.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { layoutWorld } from "../../internal/ui/static/world-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { PLOT } from "../../internal/ui/static/world-geo.js";
import { roofOf } from "../../internal/ui/static/world-models.js";
import { shows, thin, arcsOf, arcOf, pointAt, strengthOf, CLEAR, FAINT, QUIET, saidOf } from "../../internal/ui/static/world-arcs.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const model = layoutWorld(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])))), links = buildLinks(model), town = buildTown(model), floor = town.heights.floor;
const arcs = arcsOf(model, links, floor), real = links.edges.filter((e) => !e.containment && e.from !== e.to);

test("every connection has one ribbon, and what is only 'part of' has none", () => {
  assert.equal(arcs.length, real.length); assert.ok(arcs.length > 20);
  assert.equal(new Set(arcs.map((a) => a.e)).size, arcs.length);
});

test("a ribbon goes over every roof between its two ends", () => {
  let over = 0;
  for (const a of arcs) for (let k = 0.15; k <= 0.85; k += 0.01) {
    const p = pointAt(a.pts, k), roof = floor(p.x / PLOT, p.z / PLOT);
    assert.ok(p.y > roof + CLEAR * 0.3, `${a.text} from ${a.e.from} is ${(p.y - roof).toFixed(1)} m over a roof at ${k.toFixed(2)}`);
    if (roof > 10) over++;
  }
  assert.ok(over > 200, "there were roofs on the way: " + over);
});

test("it begins and ends over the roofs of what it joins, not in the street", () => {
  for (const a of arcs) for (const [key, p] of [[a.e.from, a.pts[0]], [a.e.to, a.pts[a.pts.length - 1]]]) {
    const n = model.nodes.get(key); if (!n.building || !n.at) continue;
    assert.ok(Math.hypot(p.x - n.at.x * PLOT, p.z - n.at.y * PLOT) < 0.01); assert.ok(p.y > roofOf(n), n.name);
  }
});

test("a tall roof lifts it, and a low one does not", () => {
  const a = { x: 0, y: 10, z: 0 }, b = { x: 600, y: 10, z: 0 }, top = (pts) => Math.max(...pts.map((p) => p.y));
  const plain = arcOf(a, b, () => 8), church = arcOf(a, b, (x) => (x > 5 && x < 9 ? 170 : 8));
  assert.ok(top(church) > top(plain) + 30); assert.ok(pointAt(church, 0.28).y > 170);
});

test("two between the same houses are two, whichever way they run", () => {
  const same = arcs.filter((a) => arcs.some((b) => b !== a && ((a.e.from === b.e.from && a.e.to === b.e.to) || (a.e.from === b.e.to && a.e.to === b.e.from))));
  for (const a of same) for (const b of same) if (a !== b && [a.e.from, a.e.to].sort().join() === [b.e.from, b.e.to].sort().join()) { const p = pointAt(a.pts, 0.5), q = pointAt(b.pts, 0.5); assert.ok(Math.hypot(p.x - q.x, p.z - q.z) > 0.05 * a.long, a.text + " lies on " + b.text); }
  const two = arcsOf(model, { edges: [real[0], { ...real[0], from: real[0].to, to: real[0].from, kind: "x" }] }, floor), [p, q] = two.map((a) => pointAt(a.pts, 0.5));
  assert.ok(Math.hypot(p.x - q.x, p.z - q.z) > 0.05 * two[0].long);
});

test("the chosen one's ribbons are full and the rest are faint, not gone", () => {
  const a = arcs[0], b = arcs.find((x) => ![x.e.from, x.e.to, x.e.via].includes(a.e.from));
  assert.equal(strengthOf(a, a.e.from), 1); assert.equal(strengthOf(b, a.e.from), FAINT); assert.ok(FAINT > 0.1);
  assert.equal(strengthOf(a, null), QUIET, "with nothing chosen all are quiet"); assert.ok(QUIET < 0.5 && QUIET > FAINT);
  assert.equal(strengthOf(a, null, () => true, model), 1, "what a filter finds is full");
  assert.equal(strengthOf(a, null, () => false, model), FAINT, "a filter that finds neither end dims it");
});

test("each says what it is and its state", () => {
  for (const a of arcs) { assert.ok(a.text.startsWith(a.e.kind)); if (a.e.state) assert.ok(a.text.includes(a.e.state)); }
  assert.ok(arcs.some((a) => /: Connected/.test(a.text)));
  assert.ok(arcs[0].built, "the built roads have their word first");
});

test("a ribbon to the place a thing stands in shows only when one of the two is chosen", () => {
  const inner = arcs.filter((a) => a.inside), outer = arcs.filter((a) => !a.inside);
  assert.ok(inner.length > 0 && outer.length > 15);
  for (const a of inner) { assert.equal(shows(a, true), false, a.text); assert.equal(shows({ ...a, chosen: true }, false), true); }
  for (const a of outer) { assert.equal(shows(a, true), true); assert.equal(shows(a, false), a.built, "with all connections off the built roads stay"); }
});

test("thousands of ribbons are thinner, and each is still there", () => {
  assert.equal(thin(arcs.length), 1); assert.equal(thin(0), 1); assert.ok(thin(5000) >= 0.3 && thin(5000) < 0.5); assert.ok(thin(900) < 1 && thin(900) > thin(5000));
  const e = links.edges.filter((x) => !x.containment), many = { edges: Array.from({ length: 2000 }, (_, i) => e[i % e.length]) }, all = arcsOf(model, many, () => 0);
  assert.ok(all.length > 1500, all.length + " of 2000"); assert.ok(all.every((a) => a.pts.length <= 23 && a.pts.every((p) => Number.isFinite(p.y))));
});

test("a banner names both ends, from the one that names to the one that is named", () => {
  for (const a of arcs) {
    const [from, to] = [model.nodes.get(a.e.from), model.nodes.get(a.e.to)], said = saidOf(a, model);
    assert.equal(said, `${from.name}, ${a.text} → ${to.name}`);
  }
  const long = saidOf(arcs[0], model, (t) => t.slice(0, 3));
  assert.ok(long.includes(arcs[0].text), "its words are never cut, the names are");
});
