// From far off the ribbons between two quarters are one, with their number.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { layoutWorld } from "../../internal/ui/static/world-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { arcsOf, strengthOf, shows, FAINT } from "../../internal/ui/static/world-arcs.js";
import { bundled, quarterOf, farOff, broken, thick, alone, sealsOf } from "../../internal/ui/static/world-bundles.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const world = (rs) => { const model = layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])))), links = buildLinks(model), floor = buildTown(model).heights.floor; return { model, links, floor, arcs: arcsOf(model, links, floor) }; };
const w = world(list);
const air = ({ model, arcs }, sel = null, bright = null) => arcs.map((a) => { const strength = strengthOf(a, sel, bright, model); return { ...a, strength, chosen: Boolean(sel) && strength === 1 }; }).filter((a) => shows(a, true));
const inside = (l) => l.flatMap((a) => (a.bundle ? a.bundle : [a]));

test("every connection is in one bundle or by itself, once, and the numbers add up", () => {
  const all = air(w), out = bundled(all, w.model, w.floor), b = out.filter((a) => a.bundle);
  assert.ok(b.length >= 2 && out.length < all.length * 0.8, `${all.length} became ${out.length}`);
  assert.deepEqual(inside(out).map((a) => a.e.from + a.e.to + a.text).sort(), all.map((a) => a.e.from + a.e.to + a.text).sort());
  for (const a of b) { assert.equal(a.text, String(a.bundle.length)); assert.ok(a.bundle.length > 1); }
});

test("a bundle joins the two quarters its connections join, and no two the same", () => {
  const b = bundled(air(w), w.model, w.floor).filter((a) => a.bundle), seen = new Set();
  for (const a of b) {
    const keys = a.ends.map((n) => n.key), id = keys.slice().sort().join("\n"); assert.ok(!seen.has(id)); seen.add(id);
    let there = 0; for (const x of a.bundle) { const p = quarterOf(w.model.nodes.get(x.e.from)).key, q = quarterOf(w.model.nodes.get(x.e.to)).key; assert.deepEqual([p, q].sort(), keys.slice().sort()); if (p === keys[0]) there++; }
    // The arrow is at the end that is named, and at both where both are.
    assert.ok(there > 0); assert.equal(a.both, there < a.bundle.length);
    // It ends among the houses it stands for.
    for (const [p, k] of [[a.pts[0], keys[0]], [a.pts.at(-1), keys[1]]]) {
      const own = a.bundle.map((x) => (quarterOf(w.model.nodes.get(x.e.from)).key === k ? x.pts[0] : x.pts.at(-1))), mean = (f) => own.reduce((s, q) => s + f(q), 0) / own.length;
      assert.ok(Math.hypot(p.x - mean((q) => q.x), p.z - mean((q) => q.z)) < 0.5);
    }
  }
});

test("what has failed is never put in a bundle: neither a connection nor what stands at its end", () => {
  assert.ok(broken({ state: "Disconnected" }) && broken({ state: "NotConnected" }) && broken({ state: "Failed" })); assert.ok(!broken({ state: "Connected" }) && !broken({}));
  const all = air(w), pick = all.find((a) => { const o = bundled(all, w.model, w.floor).find((b) => b.bundle && b.bundle.length > 2 && b.bundle.includes(a)); return Boolean(o); });
  const cut = all.map((a) => (a === pick ? { ...a, e: { ...a.e, state: "Disconnected" } } : a)), out = bundled(cut, w.model, w.floor);
  assert.ok(out.some((a) => !a.bundle && a.e.from === pick.e.from && a.e.to === pick.e.to && a.e.state === "Disconnected"));
  const id = pick.e.from, bad = world(list.map((r) => (r.id.toLowerCase() === id ? { ...r, body: { ...r.body, properties: { ...(r.body || {}).properties, provisioningState: "Failed" }, state: "Failed", status: "FAILED" } } : r)));
  assert.equal(bad.model.nodes.get(id).status.state, "failed", id);
  const o = bundled(air(bad), bad.model, bad.floor); assert.ok(o.filter((a) => a.bundle).every((a) => a.bundle.every((x) => x.e.from !== id && x.e.to !== id))); assert.ok(o.some((a) => !a.bundle && a.e.from === id));
});

test("the chosen one's connections are open, and so is what a filter finds", () => {
  const b = bundled(air(w), w.model, w.floor).find((a) => a.bundle), sel = b.bundle[0].e.from;
  const out = bundled(air(w, sel), w.model, w.floor), mine = air(w, sel).filter((a) => a.chosen);
  assert.ok(mine.length > 0); for (const a of mine) assert.ok(out.includes(out.find((x) => !x.bundle && x.e === a.e)), a.text);
  for (const a of out.filter((x) => x.bundle)) { assert.equal(a.strength, FAINT); assert.ok(a.bundle.every((x) => !x.chosen)); }
  const lit = bundled(air(w, null, (n) => n.key === sel), w.model, w.floor); assert.ok(lit.filter((a) => a.bundle).every((a) => a.bundle.every((x) => x.e.from !== sel && x.e.to !== sel)));
  assert.ok(alone({ chosen: true, strength: 1, e: { from: "", to: "" } }, w.model));
});

test("it opens when you come near, and does not flicker at the line", () => {
  assert.equal(farOff(1400, false), true); assert.equal(farOff(500, true), false);
  assert.equal(farOff(900, true), true); assert.equal(farOff(900, false), false);
});

test("more connections are a thicker ribbon, up to a limit", () => {
  const of = (n) => thick({ bundle: Array(n) }); assert.equal(thick({}), 1); assert.ok(of(2) > 1 && of(20) > of(3) && of(5000) <= 2.6);
});

test("the numbers keep their distance, off the names, and the largest are said first", () => {
  const view = { width: 1440, height: 820 }, cam = { view, see: (x, y) => ({ x, y, behind: false }) }, line = (y) => Array.from({ length: 21 }, (_, i) => ({ x: 200 + i * 50, y, z: 0 }));
  const many = Array.from({ length: 80 }, (_, i) => ({ id: "b" + i, bundle: Array(2 + (i % 9)), text: String(2 + (i % 9)), pts: line(80 + i * 9), strength: 0.34, style: { color: "#000" } })), name = { x: 600, y: 200, w: 260, h: 60 };
  const out = sealsOf(cam, many, [name], (t) => t.length * 7);
  assert.ok(out.length >= 8 && out.length <= 18, out.length + " numbers"); assert.equal(out[0].text, "10");
  for (const [i, a] of out.entries()) { assert.ok(a.x + a.w <= name.x || name.x + name.w <= a.x || a.y + a.h <= name.y || name.y + name.h <= a.y); for (const b of out.slice(i + 1)) assert.ok(Math.hypot(a.x - b.x, a.y - b.y) >= 90); }
  assert.deepEqual(sealsOf(cam, [{ ...many[0], bundle: undefined }], [], () => 7), [], "one connection has no number");
});
