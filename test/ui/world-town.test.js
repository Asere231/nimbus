// What stands in the 3D world, held against what the server said.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { STREET, layoutWorld, into, outOf, meets } from "../../internal/ui/static/map-layout.js";
import { lifeOf, personAt, shipAt, FOLK } from "../../internal/ui/static/map-life.js";
import { glowOf, GLOW_WORDS, columnOf, columnHeight, COLUMNS } from "../../internal/ui/static/map-glow.js";
import { tableOf } from "../../internal/ui/static/map-clouds.js";
import { buildTown, doorsOf, frontOf } from "../../internal/ui/static/map-town.js";
import { modelOf, roofOf, topOf } from "../../internal/ui/static/art-models.js";
import { project } from "../../internal/ui/static/map-geo.js";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { LIMB, JOINT } from "../../internal/ui/static/art-mesh.js";
import { SCENERY } from "../../internal/ui/static/art-scenery.js";
import { spotOf } from "../../internal/ui/static/map-queue.js";
import { SOPHIA_SCALE } from "../../internal/ui/static/art-sophia.js";
import { PLOT, hitBox } from "../../internal/ui/static/map-land.js";
import { worldCamera, clearView, BEFORE, FLY_TILTS } from "../../internal/ui/static/world-geo.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const worldOf = (rs) => { const m = layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])))); return { m, t: buildTown(m) }; };
const { m, t } = worldOf(list);

test("every resource that is a building stands once, and nothing else is a building", () => {
  const want = everyBuilding(m).filter((n) => !n.absent).map((n) => n.key).sort();
  assert.ok(want.length > 30);
  assert.deepEqual(t.plots.map((p) => p.node.key).sort(), want);
  assert.deepEqual([...new Set(t.items.filter((i) => i.main).map((i) => i.node.key))].sort(), want);
  assert.ok(t.items.filter((i) => !i.node).every((i) => ["tree", "olive", "pine", "fountain", "bollard", "standard", "ship", "galley"].includes(i.kind) || i.kind in SCENERY), "scenery only");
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
    const g = n.fabric.find((h) => h.y === f.y && Math.abs(h.x - f.x - 1 - STREET) < 0.01);
    if (!g || f.size < 1.3 || g.size < 1.3) continue;
    const gap = (1 + STREET + g.dx - f.dx - (f.size + g.size) / 2) * PLOT;
    met++; assert.ok(gap > 4.5 && gap < 9, "a street of " + gap);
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
    if (/^(ship|galley|boat|bollard|crane|beacon|plinth)$/.test(i.kind) || i.node) continue;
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

test("people walk with their legs, face where they go, and turn round without a jump", () => {
  const life = lifeOf(m), angle = (o) => Math.atan2(o.dy, o.dx), T = 1 / 30;
  let turns = 0, steps = 0;
  for (const p of life.people.slice(0, 40)) {
    let was = personAt(p, 0);
    for (let t = T; t < 2 * p.takes + 4; t += T) {
      const o = personAt(p, t), gone = Math.hypot(o.x - was.x, o.y - was.y) * PLOT;
      const by = Math.abs(Math.atan2(Math.sin(angle(o) - angle(was)), Math.cos(angle(o) - angle(was))));
      assert.ok(by < 0.12, `${p.picture} turned ${by.toFixed(2)} at once`);
      if (by > 1e-6) { turns++; assert.ok(gone < 0.1, "turned and walked at once"); }
      // Forwards, and not backwards or to the side.
      if (gone > 1e-3 && by < 1e-6) assert.ok(((o.x - was.x) * o.dx + (o.y - was.y) * o.dy) * PLOT > 0.999 * gone, "walked another way than they looked");
      assert.ok(Math.abs(o.swing) < 0.6 && o.up >= 0 && o.up < 0.1);
      if (o.swing * was.swing < 0) steps++;
      was = o;
    }
    // As many steps as the way is long: each is 0.6 to 1.1 metres.
    const long = Math.hypot(p.b.x - p.a.x, p.b.y - p.a.y) * PLOT; let n = 0; was = null;
    for (let t = 0; t < 2 * (p.takes + 1.3); t += T) { const o = personAt(p, t); if (was && o.swing * was.swing < 0 && Math.hypot(o.x - was.x, o.y - was.y) > 0) n++; was = o; }
    assert.ok((2 * long) / 1.1 - 3 <= n && n <= (2 * long) / 0.6 + 3, `${n} steps for ${(2 * long).toFixed(1)} metres`);
    assert.deepEqual(personAt(p, 42), personAt(p, 42));
  }
  assert.ok(turns > 40 && steps > 200);
});

test("everybody has two legs, and what swings is marked in pairs", () => {
  for (const k of FOLK) {
    const g = modelOf(k, 0, 0, true), n = (code) => g.pat.filter((v) => v === code).length;
    for (const limb of [LIMB.leg, LIMB.arm]) assert.ok(n(limb) > 0 && n(limb) === n(limb + 1), k);
    if (k === "donkey") assert.ok(n(LIMB.hoof) > 0 && n(LIMB.hoof) === n(LIMB.hoof + 1));
    for (let i = 0; i < g.pat.length; i++) if (g.pat[i] === LIMB.leg || g.pat[i] === LIMB.leg + 1) assert.ok(g.position[3 * i + 1] <= JOINT.leg && g.position[3 * i + 1] >= 0, k + "'s leg is above the hip");
  }
});

test("one resource more keeps the same land, and another city makes a new one", () => {
  // Compared with ok(), since a land that differs is far too long to print.
  const one = list.find((r) => /storageaccounts$/i.test(r.type)), base = [...list, ...[0, 1, 2].map((i) => ({ ...one, id: one.id + "y" + i, name: "y" + i }))], before = worldOf(base).t;
  assert.ok(worldOf([...base, { ...one, id: one.id + "x", name: "another" }]).t.terrain === before.terrain, "the land was made again for one house");
  const less = worldOf(base.filter((r) => r.cloud !== "gcp")).t;
  assert.ok(less.terrain !== before.terrain, "a city less has another land");
  // And what is remembered is what would be made.
  const again = worldOf(base).t.terrain;
  assert.ok(again !== before.terrain); assert.deepEqual(again.z, before.terrain.z);
});

test("a resource is told from scenery: a light in its cloud's colour, and scenery has none", () => {
  const clouds = [...new Set(m.empire.children.map((c) => c.cloud))], glows = clouds.map((c) => tableOf(c).GLOW);
  assert.equal(new Set(glows).size, clouds.length, "each cloud has its own");
  for (const it of t.items.filter((i) => i.main)) { const s = it.node.status.state, g = glowOf(it.node); if (s === "failed" || s === "stopped") assert.equal(g, GLOW_WORDS[s]); else assert.equal(g, tableOf(it.node.cloud).GLOW); }
  assert.ok(t.items.filter((i) => i.kind === "tenement").every((i) => !i.main && !i.node), "a plain house is nobody's");
});

test("flying from any building to any other, more than half of it can be seen", () => {
  const cam = worldCamera({ width: 1440, height: 820 }, m.world, t.heights), all = everyBuilding(m).filter((n) => !n.absent && n.spot);
  const boxes = t.boxes.filter((b) => b.top > 0), own = new Map(boxes.filter((b) => b.node).map((b) => [b.node, b]));
  const fly = (n) => {
    const at = project(n.at.x, n.at.y), scale = Math.max(1.5, Math.min(cam.scale, 2.6));
    Object.assign(cam, { x: at.x, y: at.y, scale, ...clearView(cam.land, n.at.x * PLOT, n.at.y * PLOT, roofOf(n), cam.distAt(scale), cam.yaw, FLY_TILTS) });
    cam.settle();
  };
  // Rays to sixteen places on its front, met by the boxes that a click meets.
  const seen = (n) => {
    const b = own.get(n), a = cam.yaw + Math.PI / 4, hits = [];
    for (const u of [-0.35, -0.12, 0.12, 0.35]) for (const k of [0.3, 0.5, 0.7, 0.9]) {
      const s = cam.see((n.at.x + Math.cos(a) * u) * PLOT, roofOf(n) * k, (n.at.y - Math.sin(a) * u) * PLOT), ray = cam.ray(s.x, s.y), far = hitBox(cam.eye, ray, b);
      if (far < Infinity) hits.push(boxes.every((o) => o === b || hitBox(cam.eye, ray, o) >= far - 0.01));
    }
    return hits.filter(Boolean).length / hits.length;
  };
  // Every building is flown to from eight others, spread over the cities.
  let flights = 0;
  for (let i = 0; i < 8; i++) for (const n of all) {
    const from = all[Math.floor((i * all.length) / 8)];
    if (from === n) continue;
    Object.assign(cam, { yaw: 0, tilt: 0, scale: 0.4 }); cam.settle();
    fly(from); fly(n); flights++;
    const share = seen(n);
    assert.ok(share > 0.5, `${from.name} to ${n.name}: ${Math.round(share * 100)}% of it can be seen`);
  }
  assert.ok(flights > 300, flights + " flights");
});

test("three of a thing are three houses on its plot, with one ring and one place to click", () => {
  const pool = list.find((r) => /agentpools$/i.test(r.type)), at = (count) => {
    const { m, t } = worldOf(list.map((r) => (r === pool ? { ...r, body: { ...r.body, properties: { ...r.body.properties, count } } } : r))), n = m.nodes.get(pool.id.toLowerCase());
    return { n, main: t.items.filter((i) => i.main && i.node === n), plots: t.plots.filter((p) => p.node === n), boxes: t.boxes.filter((b) => b.node === n) };
  };
  const one = at(1);
  for (const k of [1, 3, 9, 30]) {
    const a = at(k);
    assert.equal(a.main.length, Math.min(9, k)); assert.equal(a.plots.length, 1); assert.equal(a.boxes.length, 1);
    assert.equal(new Set(a.main.map((i) => i.x + "," + i.y)).size, a.main.length);
    assert.ok(roofOf(a.n) > 0.7 * roofOf(one.n), k + " are not much lower than one");
    for (const i of a.main) assert.ok(Math.abs(i.up + topOf(i.kind) * i.scale * i.tall - roofOf(a.n)) < 0.01, "the roof is where the name and the click are");
  }
});

test("a large machine is a taller house than a small one", () => {
  const vm = list.find((r) => /virtualmachines$/i.test(r.type)), high = (vmSize) => roofOf(worldOf(list.map((r) => (r === vm ? { ...r, body: { ...r.body, properties: { ...r.body.properties, hardwareProfile: { vmSize } } } } : r))).m.nodes.get(vm.id.toLowerCase()));
  const [s, m, l, x, none] = ["Standard_B1s", "Standard_D2s_v5", "Standard_D8s_v5", "Standard_D64s_v5", "what"].map(high);
  assert.ok(s < m && m < l && l < x); assert.equal(none, m, "one of no known size is of the usual size");
});

test("a column of light stands over what failed, starts or is stopped, and over nothing else", () => {
  const { m } = worldOf(list), seen = new Set();
  for (const n of m.nodes.values()) {
    const c = columnOf(n), state = n.building && n.r ? n.status.state : "";
    assert.equal(Boolean(c), ["failed", "creating", "stopped"].includes(state), n.name); if (c) seen.add(state);
    if (c) { assert.ok(columnHeight(c, 4) > columnHeight(c, 1)); assert.ok(columnHeight(c, 0) > 10, "close by it has a height of its own"); }
  }
  assert.equal(seen.size, 3);
  assert.equal(columnOf({ building: true, r: { ghost: true }, status: { state: "failed" } }), null);
  const all = Object.values(COLUMNS); assert.equal(new Set(all.map((c) => c.sign)).size, all.length, "each has a sign of its own, not only a colour"); assert.ok(COLUMNS.failed.px > COLUMNS.creating.px && COLUMNS.creating.px > COLUMNS.stopped.px);
});

test("whatever moves in the 3D world has a model, by the name it is asked for", () => {
  const life = lifeOf(m), names = new Set([...life.ships, ...life.people].map((x) => x.picture)); assert.ok(names.size > 5);
  const plain = modelOf("building", 0x888888).triangles, kinds = new Set(Object.keys(KINDS));
  for (const k of names) { assert.notEqual(modelOf(k, 0x888888).triangles, plain, k); assert.ok(!kinds.has(k), k + " is the name of a resource's building"); }
});

test("scaffolding is as high to the camera as it is drawn", () => {
  const up = t.items.filter((i) => i.kind === "scaffold"); assert.ok(up.length > 0);
  for (const i of up) { const b = t.boxes.find((b) => b.node === i.node); assert.ok(b.top >= i.up + topOf("scaffold") * i.scale * i.tall - 0.01, `${i.node.name}: ${b.top}`); }
});

test("a flight to a queue arrives before its steps, where the line stands", () => {
  const queues = Array.from({ length: 14 }, (_, i) => ({ id: `arn:aws:sqs:us-east-1:000000000000:q${i}`, type: "AWS::SQS::Queue", name: "q" + i, cloud: "aws", parentId: "000000000000", body: {} }));
  const w = worldOf([...list, ...queues]), its = w.t.items.filter((i) => i.main && i.kind === "steps"); assert.equal(its.length, 14);
  assert.equal(new Set(its.map((i) => Math.round(i.turn))).size, 2, "some face one street and some the other");
  for (const it of its) {
    const cam = worldCamera({ width: 1440, height: 820 }, w.m.world, { roof: () => 0, ground: () => 0, floor: () => 0, sees: () => true }), n = it.node, dist = cam.distAt(1.5);
    const v = clearView(cam.land, n.at.x * PLOT, n.at.y * PLOT, roofOf(n), dist, frontOf(n), FLY_TILTS, BEFORE), at = project(n.at.x, n.at.y);
    Object.assign(cam, { x: at.x, y: at.y, scale: 1.5, ...v }); cam.settle();
    const p = spotOf(12), X = (p.x * it.c + p.z * it.s), Z = (p.z * it.c - p.x * it.s), ex = cam.eye.x - n.at.x * PLOT, ez = cam.eye.z - n.at.y * PLOT;
    assert.ok((X * ex + Z * ez) / Math.hypot(X, Z) / Math.hypot(ex, ez) > 0.6, it.node.name + " is looked at from behind");
  }
  for (const turn of BEFORE) assert.ok(Math.abs(turn + 0.35) < 1.2, "a side from which the line is not seen");
});

test("at night there is light before the door of what works, and before nothing else", () => {
  const doors = doorsOf(t), of = new Map(doors.map((d) => [d.node.key, d])), stateOf = (n) => n.status.state;
  assert.equal(of.size, doors.length, "one light for each, however many houses it has");
  const seen = new Set();
  for (const n of everyBuilding(m).filter((x) => !x.absent)) {
    seen.add(stateOf(n)); const d = of.get(n.key);
    if (stateOf(n) === "ok") assert.equal(d && d.lit, 1, n.name + " works"); else if (stateOf(n) === "creating") assert.ok(d.lit > 0 && d.lit < 0.5, n.name + " is being built");
    else if (["failed", "stopped"].includes(stateOf(n))) assert.ok(!d, `${n.name} is ${stateOf(n)} and has light`);
    if (!d) continue;
    // It lies before the door, outside the ring, and on the ground.
    const it = t.items.find((i) => i.main && i.node === n), mid = { x: d.on.reduce((s, p) => s + p.x, 0) / 4 - n.at.x * PLOT, z: d.on.reduce((s, p) => s + p.z, 0) / 4 - n.at.y * PLOT };
    assert.ok((mid.x * it.s + mid.z * it.c) / Math.hypot(mid.x, mid.z) > 0.99, n.name + " has its light behind it");
    for (const p of d.on) { assert.ok((p.x - n.at.x * PLOT) * it.s + (p.z - n.at.y * PLOT) * it.c > PLOT / 2, "inside the plot"); assert.ok(Math.abs(p.y - Math.max(0, t.terrain.at(p.x / PLOT, p.z / PLOT))) < 1.5, "in the air"); }
  }
  for (const s of ["ok", "creating", "failed", "stopped"]) assert.ok(seen.has(s), "nothing here is " + s);
});
