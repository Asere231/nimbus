// What stands in the 3D world, held against what the server said.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutWorld, into, outOf, meets } from "../../internal/ui/static/world-layout.js";
import { lifeOf, personAt, shipAt } from "../../internal/ui/static/world-life.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { modelOf } from "../../internal/ui/static/world-models.js";
import { SCENERY } from "../../internal/ui/static/world-scenery.js";
import { SOPHIA_SCALE } from "../../internal/ui/static/world-sophia.js";
import { PLOT, worldCamera } from "../../internal/ui/static/world-geo.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const worldOf = (rs) => { const m = layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])))); return { m, t: buildTown(m) }; };
const { m, t } = worldOf(list);

test("every resource that is a building stands once, and nothing else is a building", () => {
  const want = everyBuilding(m).filter((n) => !n.absent).map((n) => n.key).sort();
  assert.ok(want.length > 30);
  assert.deepEqual(t.items.filter((i) => i.main).map((i) => i.node.key).sort(), want);
  assert.ok(t.items.filter((i) => !i.node).every((i) => ["tree", "olive", "pine", "fountain", "bollard", "standard", "ship", "dromon"].includes(i.kind) || i.kind in SCENERY), "scenery only");
});

test("the same resources in another order make the same world", () => {
  const b = worldOf(list.slice().reverse()).t, plain = (x) => x.items.map((i) => [i.kind, i.x, i.y, i.turn, i.scale, i.node && i.node.key].join()).sort();
  assert.deepEqual(plain(b), plain(t));
});

const turned = (b) => ({ ...b, r: Math.hypot(b.hw, b.hh) });
test("no house stands in another, in a wall or in Hagia Sophia", () => {
  const solid = t.boxes.filter((b) => b.node);
  const houses = solid.filter((b) => b.node.building);
  for (const a of houses) for (const b of solid) {
    if (a === b) continue;
    assert.ok(!meets(turned(a), turned(b), -1e-3), `${a.node.name} and ${b.node.name}`);
  }
});

test("Hagia Sophia keeps to the ground the layout gives her", () => {
  const s = t.items.find((i) => i.kind === "sophia"), mark = s.node.landmark, g = modelOf("sophia", 0x7b93a4);
  for (let i = 0; i < g.position.length; i += 3) {
    // Its own x and z, turned and made larger as the drawing does it.
    const a = (g.position[i] * s.scale) / PLOT, b = (g.position[i + 2] * s.scale) / PLOT, o = into(mark.frame, s.x + a * s.c + b * s.s, s.y - a * s.s + b * s.c);
    assert.ok(Math.abs(o.x) < mark.w / 2 + 0.3 && Math.abs(o.y) < mark.h / 2 + 0.3, "at " + o.x + "," + o.y);
  }
});

test("a state is seen: failed smokes, stopped is dark, created is in scaffolding, planned and stored are pale", () => {
  const by = (state) => t.items.filter((i) => i.main && i.node.status.state === state);
  for (const i of by("ok")) assert.equal(i.lit, 1);
  for (const i of by("stopped")) assert.ok(i.lit === 0 && i.grime > 0);
  for (const i of by("failed")) assert.ok(i.lit === 0 && t.smokes.some((s) => s.dark && s.node === i.node));
  const creating = by("creating");
  assert.equal(t.items.filter((i) => i.kind === "scaffold").length, creating.length);
  assert.ok(by("ok").some((i) => i.alpha < 1), "something in the fixture is only kept on record");
});

test("the great avenue can be flown down: no roof lifts the viewer before the forum", () => {
  const a = m.empire.children.find((c) => c.landmark).avenue.pts; let n = 0, high = 0;
  for (const p of a) { n++; if (t.heights.floor(p.x, p.y) > 0.5) high++; }
  assert.ok(n > 40 && high <= n * 0.12, high + " of " + n + " places are under a roof or a column");
});

test("the camera goes round Hagia Sophia close by and at eye height", () => {
  const s = t.items.find((i) => i.kind === "sophia"), cam = worldCamera({ width: 1200, height: 800 }, m.world, t.heights);
  let looked = 0, by = 0;
  for (let a = 0; a < 6.3; a += 0.1) {
    const { x: X, y: Y } = outOf(s.node.landmark.frame, Math.cos(a) * (s.node.landmark.w / 2 + 0.4), Math.sin(a) * (s.node.landmark.h / 2 + 0.4)); looked++;
    if (t.boxes.some((b) => { const o = into(b, X, Y); return Math.abs(o.x) < b.hw + 0.3 && Math.abs(o.y) < b.hh + 0.3; })) continue;
    by++;
    assert.ok(cam.land.floor(X, Y) < 1, `lifted to ${cam.land.floor(X, Y)} at ${a}`);
  }
  assert.ok(by > looked / 2, by + " of " + looked + " places round her are open");
});

test("sizes are those of a real city: houses of three to eight floors, narrow streets, a wide avenue", () => {
  const high = t.items.filter((i) => i.kind === "tenement").map((i) => modelOf("tenement", 0x9a5a3a, i.v).top * (i.tall || 1) * (i.scale || 1));
  assert.ok(high.length > 300);
  assert.ok(Math.max(...high) > 20 && high.filter((h) => h >= 12).length > high.length * 0.8 && Math.min(...high) > 6 && Math.max(...high) <= 28, Math.min(...high) + " to " + Math.max(...high));
  const sophia = modelOf("sophia", 0x7b93a4).top;
  assert.ok(sophia * SOPHIA_SCALE > Math.max(...high) * 4.5, "Hagia Sophia is vast beside them");
  // Two houses with a street between their blocks.
  let met = 0;
  for (const n of m.nodes.values()) if (n.streets && n.kind !== "city") for (const f of n.fabric || []) {
    const at = n.fabric.reduce((map, h) => map.set(h.x + "," + h.y, h), new Map()), g = at.get(f.x + 1.5 + "," + f.y);
    if (!g || f.dx <= 0 || g.dx >= 0) continue;
    const gap = (1.5 + g.dx - f.dx - (f.size + g.size) / 2) * PLOT;
    met++; assert.ok(gap > 6 && gap < 9, "a street of " + gap);
  }
  assert.ok(met > 0, "streets were measured");
  assert.equal(m.empire.children.find((n) => n.landmark).avenue.w * PLOT, 24);
});

test("scenery cannot be clicked, named or counted", () => {
  for (const b of t.boxes) if (!b.node) assert.ok(b.top > 0);
  assert.ok(t.boxes.some((b) => !b.node), "plain houses are solid to the viewer");
  const real = new Set([...m.nodes.values()]);
  for (const i of t.items) if (i.kind in SCENERY && i.kind !== "plinth") assert.ok(!i.node, i.kind + " says it is " + (i.node && i.node.name));
  for (const b of t.boxes) if (b.node) assert.ok(real.has(b.node));
});

test("harbours are cut into the city: no paving, house or cart lies on their water", () => {
  const c = m.empire.children.find((n) => n.landmark); let wet = 0;
  assert.ok(c.basins.length > 0);
  for (const b of c.basins) for (const i of t.items) {
    if (/^(ship|dromon|boat|bollard|crane|beacon|plinth)$/.test(i.kind) || i.node) continue;
    wet++; assert.ok(Math.hypot(i.x - b.x, i.y - b.y) > b.r - 0.35, i.kind + " in the harbour");
  }
  assert.ok(wet > 1000);
});

test("nobody walks on the water and no ship sails on land, at any time", () => {
  const life = lifeOf(m, (x, y) => t.heights.floor(x, y) < 0.8);
  assert.ok(life.people.length > 300 && life.ships.length > 5);
  assert.ok(new Set(life.people.map((p) => p.picture)).size >= 8, "all sorts of people");
  for (const at of [0, 37, 411]) {
    for (const p of life.people) { const o = personAt(p, at); assert.ok(m.coast.shore(o.x, o.y) < 0.6, p.picture + " in the sea"); }
    for (const s of life.ships) { const o = shipAt(s, at); assert.ok(m.coast.shore(o.x, o.y) > 0.2, "a " + s.picture + " aground at " + o.x + "," + o.y); }
  }
});

test("one resource more keeps the same land, and another city makes a new one", () => {
  const one = list.find((r) => /storageaccounts$/i.test(r.type)), before = worldOf(list).t;
  assert.equal(worldOf([...list, { ...one, id: one.id + "x", name: "another" }]).t.terrain, before.terrain);
  const less = worldOf(list.filter((r) => r.cloud !== "gcp")).t;
  assert.notEqual(less.terrain, before.terrain);
  // And what is remembered is what would be made.
  const again = worldOf(list).t.terrain;
  assert.notEqual(again, before.terrain); assert.deepEqual(again.z, before.terrain.z);
});
