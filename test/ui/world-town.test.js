// What stands in the 3D world, held against what the server said.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { modelOf } from "../../internal/ui/static/world-models.js";
import { SCENERY } from "../../internal/ui/static/world-scenery.js";
import { SOPHIA_SCALE } from "../../internal/ui/static/world-sophia.js";
import { PLOT, worldCamera } from "../../internal/ui/static/world-geo.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const worldOf = (rs) => { const m = layoutMap(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r]))), { grand: true }); return { m, t: buildTown(m) }; };
const { m, t } = worldOf(list);

test("every resource that is a building stands once, and nothing else is a building", () => {
  const want = everyBuilding(m).filter((n) => !n.absent).map((n) => n.key).sort();
  assert.ok(want.length > 30);
  assert.deepEqual(t.items.filter((i) => i.main).map((i) => i.node.key).sort(), want);
  assert.ok(t.items.filter((i) => !i.node).every((i) => ["tree", "olive", "pine", "fountain", "bollard", "colonnade", "standard"].includes(i.kind) || i.kind in SCENERY), "scenery only");
});

test("the same resources in another order make the same world", () => {
  const b = worldOf(list.slice().reverse()).t, plain = (x) => x.items.map((i) => [i.kind, i.x, i.y, i.turn, i.scale, i.node && i.node.key].join()).sort();
  assert.deepEqual(plain(b), plain(t));
});

test("no house stands in another, in a wall or in Hagia Sophia", () => {
  const solid = t.boxes.filter((b) => b.node);
  const houses = solid.filter((b) => b.node.building);
  for (const a of houses) for (const b of solid) {
    if (a === b) continue;
    const over = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x) > 1e-6 && Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y) > 1e-6;
    assert.ok(!over, `${a.node.name} and ${b.node.name}`);
  }
});

test("Hagia Sophia keeps to the ground the layout gives her", () => {
  const s = t.items.find((i) => i.kind === "sophia"), mark = s.node.landmark, g = modelOf("sophia", 0x7b93a4);
  for (let i = 0; i < g.position.length; i += 3) {
    const x = s.x + g.position[i] / PLOT, y = s.y + g.position[i + 2] / PLOT;
    assert.ok(x > mark.x - 0.3 && x < mark.x + mark.w + 0.3 && y > mark.y - 0.3 && y < mark.y + mark.h + 0.3, "at " + x + "," + y);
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

test("a street can be flown down: from gate to gate no roof lifts the viewer", () => {
  let streets = 0;
  const sub = "/subscriptions/00000000-0000-0000-0000-000000000000", vaults = Array.from({ length: 40 }, (_, i) => ({ id: `${sub}/resourceGroups/rg/providers/Microsoft.KeyVault/vaults/kv${i}`, name: "kv" + i, type: "Microsoft.KeyVault/vaults", cloud: "azure", parentId: sub + "/resourceGroups/rg", backing: "state", body: {} }));
  const { m, t } = worldOf([...vaults, { id: sub, name: "s", type: "Microsoft.Resources/subscriptions", cloud: "azure", body: {} }, { id: sub + "/resourceGroups/rg", name: "rg", type: "Microsoft.Resources/resourceGroups", cloud: "azure", parentId: sub, body: {} }]);
  for (const n of m.nodes.values()) {
    if (n.building || !n.streets || n.side < 3 || n.kind === "city") continue;
    const x = n.x + n.margin + 2.25; // the first street between blocks
    // A monastery and its cells stand on more than one block, across a street.
    if (n.children.some((c) => c.children.length && x > c.x - 0.3 && x < c.x + c.w + 0.3)) continue;
    streets++;
    for (let y = n.y + 0.1; y < n.y + n.h - 0.35; y += 0.05) assert.ok(t.heights.floor(x, y) < 0.5, `${n.name}: ${t.heights.floor(x, y)} m at ${y}`);
  }
  assert.ok(streets > 0);
});

test("the camera goes round Hagia Sophia close by and at eye height", () => {
  const s = t.items.find((i) => i.kind === "sophia"), cam = worldCamera({ width: 1200, height: 800 }, m.world, t.heights);
  for (let a = 0; a < 6.3; a += 0.1) {
    const X = s.x + Math.cos(a) * 3.1, Y = s.y + Math.sin(a) * 2.6;
    if (t.boxes.some((b) => X > b.x - 0.3 && X < b.x + b.w + 0.3 && Y > b.y - 0.3 && Y < b.y + b.h + 0.3)) continue;
    assert.ok(cam.land.floor(X, Y) < 1, `lifted to ${cam.land.floor(X, Y)} at ${a}`);
  }
});

test("sizes are those of a real city: houses of three to eight floors, narrow streets, a wide avenue", () => {
  const high = t.items.filter((i) => i.kind === "tenement").map((i) => modelOf("tenement", 0x9a5a3a, i.v).top * (i.tall || 1) * (i.scale || 1));
  assert.ok(high.length > 300);
  assert.ok(Math.min(...high) >= 12 && Math.max(...high) <= 28, Math.min(...high) + " to " + Math.max(...high));
  const sophia = modelOf("sophia", 0x7b93a4).top;
  assert.ok(sophia * SOPHIA_SCALE > Math.max(...high) * 4.5, "Hagia Sophia is vast beside them");
  // Two houses with a street between their blocks.
  let met = 0;
  for (const n of m.nodes.values()) if (n.streets) for (const f of n.fabric || []) {
    const at = n.fabric.reduce((map, h) => map.set(h.x + "," + h.y, h), new Map()), g = at.get(f.x + 1.5 + "," + f.y);
    if (!g || f.dx < 0 || g.dx > 0) continue;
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
  const flat = layoutMap(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))));
  for (const c of flat.empire.children) assert.equal(m.nodes.get(c.key).count, c.count, "the same number as on the 2D map");
});
