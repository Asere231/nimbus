// The 3D world's own layout: an uneven city on a winding coast. It shares the
// facts of the 2D map, and nothing of how that one is drawn.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/map-layout.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { layoutWorld, frameAt, into, outOf, meets } from "../../internal/ui/static/world-layout.js";
import { buildWays } from "../../internal/ui/static/world-ways.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const modelOf = (rs) => buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])));
const of = (rs) => layoutWorld(modelOf(rs));
const m = of(list), nodes = [...m.nodes.values()], cities = m.empire.children, capital = cities.find((c) => c.landmark);
const box = (f, x, y, w, h) => { const p = outOf(f, x + w / 2, y + h / 2); return { ...frameAt(p.x, p.y, f.a), hw: w / 2, hh: h / 2, r: Math.hypot(w, h) / 2 }; };
const land = (n) => box(n.frame, n.x, n.y, n.w, n.h);
const houses = (n) => n.fabric.map((f) => (n.kind === "city" ? box(f, -f.size / 2, -f.size / 2, f.size, f.size) : box(n.frame, n.x + n.margin + f.x + 0.5 + f.dx - f.size / 2, n.y + n.margin + f.y + 0.5 + f.dy - f.size / 2, f.size, f.size)));

test("the 2D map is laid out as it always was", () => {
  // Taken from the 2D branch before there was a second layout.
  const now = [...layoutMap(modelOf(list)).nodes.values()].map((n) => [n.key, n.x, n.y, n.w, n.h, n.spot && n.spot.x, n.spot && n.spot.y].join()).sort();
  let sum = 0; for (const s of now.join("\n")) sum = (Math.imul(sum, 31) + s.codePointAt(0)) | 0;
  assert.equal(sum, -542668934); // since 2026-12-25 with the landmarks of the two other cities
});

test("both pictures hold the same facts: the same things, counts, states and connections", () => {
  const flat = layoutMap(modelOf(list)), facts = (x) => [...x.nodes.values()].map((n) => [n.key, n.kind, n.name, n.count, n.status && n.status.state, n.parent && n.parent.key].join("|")).sort();
  assert.deepEqual(facts(m), facts(flat));
  const ends = (x) => buildLinks(x).edges.map((e) => [e.from, e.to, e.kind].join("|")).sort();
  assert.ok(ends(m).length > 60); assert.deepEqual(ends(m), ends(flat));
});

test("laying the world out leaves every place its own resource and its other facts", () => {
  // A size once went into the field that holds the resource: the city then had
  // no type, could not be found by it, and its badge was empty.
  const plain = modelOf(list), was = new Map([...plain.nodes.values()].map((n) => [n.key, { r: n.r, kind: n.kind, name: n.name, cloud: n.cloud, status: n.status, count: n.count, building: n.building }]));
  layoutWorld(plain);
  for (const n of plain.nodes.values()) for (const [k, v] of Object.entries(was.get(n.key))) assert.equal(n[k], v, `${n.name}: ${k} was changed`);
  assert.ok(plain.empire.children.filter((c) => c.r && typeof c.r.type === "string").length >= 3);
});

test("every resource has a place, inside the place that holds it", () => {
  let held = 0;
  for (const n of nodes) {
    if (n.kind === "empire") continue;
    for (const v of [n.mid.x, n.mid.y, n.frame.x, n.frame.a, ...(n.at ? [n.at.x, n.at.y] : [])]) assert.ok(Number.isFinite(v), n.name + " has no place");
    const p = n.parent;
    if (p.kind === "empire" || n.zone) continue;
    held++;
    if (p.kind === "city") { for (const q of n.poly) assert.ok(p.gap(q.x, q.y) < 0, `${n.name} is outside ${p.name}`); continue; }
    for (const q of n.poly) { const o = into(p.frame, q.x, q.y); assert.ok(o.x > p.x - 1e-6 && o.y > p.y - 1e-6 && o.x < p.x + p.w + 1e-6 && o.y < p.y + p.h + 1e-6, `${n.name} is outside ${p.name}`); }
  }
  assert.ok(held > 40);
});

test("no two pieces of land overlap, however they are turned", () => {
  let looked = 0;
  for (const p of nodes) { const kids = p.children.filter((c) => c.w && c.kind !== "city").map((c) => [c, land(c)]); for (let i = 0; i < kids.length; i++) for (let j = 0; j < i; j++) { looked++; assert.ok(!meets(kids[i][1], kids[j][1], -0.01), `${kids[i][0].name} on ${kids[j][0].name}`); } }
  assert.ok(looked > 200);
});

test("many things on the quays and out in the country each have a place of their own, on land and near by", () => {
  const out = nodes.filter((n) => n.zone && n.r && n.cloud === "azure"), zones = new Set(out.map((n) => n.zone));
  assert.deepEqual([...zones].sort(), ["beyond", "shore"]);
  const more = out.flatMap((n) => Array.from({ length: 25 }, (_, i) => ({ ...n.r, id: n.r.id + "-more" + i, name: n.r.name + i })));
  const b = of([...list, ...more]), kept = [...b.nodes.values()].filter((n) => n.zone && n.w).map((n) => [n, land(n)]);
  assert.ok(kept.length > 60);
  for (let i = 0; i < kept.length; i++) for (let j = 0; j < i; j++) assert.ok(!meets(kept[i][1], kept[j][1], -0.01), `${kept[i][0].name} on ${kept[j][0].name}`);
  for (const [n] of kept) if (n.zone === "beyond") assert.ok(b.coast.shore(n.mid.x, n.mid.y) < 0, n.name + " is in the sea");
});

test("plain houses and monuments stand on ground that no resource has", () => {
  let many = 0;
  const pieces = nodes.filter((n) => n.w && !/^(empire|city)$/.test(n.kind));
  for (const n of nodes) {
    if (!n.fabric) continue;
    const own = pieces.filter((t) => t.parent === n).map((t) => [t, land(t)]);
    if (n.building && n.spot) own.push([n, box(n.frame, n.spot.x, n.spot.y, 1, 1)]);
    for (const h of houses(n)) { many++; for (const [t, b] of own) assert.ok(!meets(h, b, -0.06), `a plain house of ${n.name} stands in ${t.name}`); }
  }
  assert.ok(many > 1500, "a city, not a village: " + many);
  const marks = capital.monuments.filter((p) => p.w).map((p) => [p.kind, box(p.frame, -p.w / 2, -p.h / 2, p.w, p.h)]);
  assert.ok(marks.length >= 5);
  for (const [k, b] of marks) for (const t of capital.children) if (!t.zone) assert.ok(!meets(b, land(t), -0.01), `${k} stands in ${t.name}`);
});

test("the coast is no straight line, and neither is the avenue", () => {
  // The share of the way along the shore on which it bends.
  const turns = (pts, step) => { let bent = 0, n = 0; for (let i = 2 * step; i < pts.length; i += step) { const [a, b, c] = [pts[i - 2 * step], pts[i - step], pts[i]], t = Math.atan2(c.y - b.y, c.x - b.x) - Math.atan2(b.y - a.y, b.x - a.x); n++; if (Math.abs(Math.atan2(Math.sin(t), Math.cos(t))) > 0.05) bent++; } return bent / n; };
  assert.ok(m.coast.line.length > 400);
  assert.ok(turns(m.coast.line, 6) > 0.5, "the shore bends on " + turns(m.coast.line, 6));
  const a = capital.avenue.pts, run = Math.hypot(a.at(-1).x - a[0].x, a.at(-1).y - a[0].y), way = a.slice(1).reduce((s, p, i) => s + Math.hypot(p.x - a[i].x, p.y - a[i].y), 0);
  assert.ok(run > 20 && way > run * 1.01, `${way} along, ${run} straight`);
});

test("quarters and cities are turned each its own way", () => {
  const ways = new Set(nodes.filter((n) => /^(ward|network)$/.test(n.kind) || n.kind === "city").map((n) => n.frame.a.toFixed(2)));
  assert.ok(ways.size >= 5, [...ways].join());
  assert.ok(new Set(capital.fabric.map((h) => h.a.toFixed(1))).size > 8, "the streets of the plain houses too");
});

test("cities stand on dry land, a journey apart, with the Golden Horn beside the capital", () => {
  for (const c of cities) assert.ok(m.coast.shore(c.mid.x, c.mid.y) < -3, c.name + " is in the sea");
  for (const n of nodes) if (n.at && n.zone !== "shore") assert.ok(m.coast.shore(n.at.x, n.at.y) < 0, n.name + " is in the sea");
  for (const a of cities) for (const b of cities) if (a !== b) assert.ok(Math.hypot(a.mid.x - b.mid.x, a.mid.y - b.mid.y) - a.radius - b.radius > 40, `${a.name} and ${b.name}`);
  for (const p of m.coast.horn.mid.slice(2, -2)) assert.ok(m.coast.shore(p.x, p.y) > 0, "the Horn is water all the way");
});

test("every connection finds its way, and none goes through Hagia Sophia or the water", () => {
  const links = buildLinks(m), ways = buildWays(m), s = capital.landmark;
  let n = 0;
  for (const e of links.edges.filter((x) => !x.containment)) {
    const w = ways.wayFor(e.from, e.to);
    assert.ok(w && w.length >= 2, `${e.from} to ${e.to}`);
    n++;
    for (let i = 1; i < w.length; i++) for (let k = 0; k <= 20; k++) {
      const x = w[i - 1].x + ((w[i].x - w[i - 1].x) * k) / 20, y = w[i - 1].y + ((w[i].y - w[i - 1].y) * k) / 20, o = into(s.frame, x, y);
      assert.ok(!(Math.abs(o.x) < s.w / 2 - 0.8 && Math.abs(o.y) < s.h / 2 - 0.8), "through the church");
      // Dry land all the way, the Horn round its inland end. Only a pier is out in the water.
      if (![e.from, e.to].some((k) => m.nodes.get(k).zone === "shore")) assert.ok(m.coast.shore(x, y) < 0.15, `${e.from} to ${e.to} goes through the water`);
    }
  }
  assert.ok(n > 10);
});

test("a way goes into and out of a network only by its gates", () => {
  const links = buildLinks(m), ways = buildWays(m), walled = nodes.filter((n) => n.kind === "network" && !n.absent); let crossed = 0;
  for (const e of links.edges.filter((x) => !x.containment)) {
    const w = ways.wayFor(e.from, e.to);
    for (const n of walled) {
      let was = null;
      for (let i = 1; i < w.length; i++) { const d = Math.ceil(Math.hypot(w[i].x - w[i - 1].x, w[i].y - w[i - 1].y) / 0.05) || 1; for (let k = 0; k <= d; k++) {
        const o = into(n.frame, w[i - 1].x + ((w[i].x - w[i - 1].x) * k) / d, w[i - 1].y + ((w[i].y - w[i - 1].y) * k) / d), x = o.x - n.x, y = o.y - n.y, inn = x > 0 && y > 0 && x < n.w && y < n.h;
        if (was !== null && inn !== was) { crossed++; const front = Math.abs(y - n.h) < 0.4 && x > n.gates.front - 0.5 && x < n.gates.front + 1.5, side = Math.abs(x - n.w) < 0.4 && y > n.gates.side - 0.5 && y < n.gates.side + 1.5; assert.ok(front || side, `${e.from} to ${e.to} goes through the wall of ${n.name} at ${x.toFixed(1)}, ${y.toFixed(1)}`); }
        was = inn;
      } }
    }
  }
  assert.ok(crossed > 5, "gates were used: " + crossed);
});

const places = (x) => JSON.stringify([...x.nodes.values()].filter((n) => n.frame).map((n) => [n.key, n.x, n.y, n.frame, n.at, n.squares, (n.fabric || []).map((h) => [h.x, h.y, h.k, h.size]).sort()]).sort((a, b) => (a[0] < b[0] ? -1 : 1))) + JSON.stringify(x.suburbs.map((h) => [h.x, h.y, h.k]).sort());
test("the same resources in another order give the same world, houses and all", () => {
  // Not assert.equal: it would print the difference of two very long texts.
  assert.ok(places(of(list.slice().reverse())) === places(m), "the order the resources arrive in moved something");
});

test("one resource more moves almost nothing, and nothing in another city", () => {
  // The city of the sample stands on the edge of a step, so three go in first.
  const one0 = list.find((r) => /storageaccounts$/i.test(r.type)), base = [...list, ...[0, 1, 2].map((i) => ({ ...one0, id: one0.id + "y" + i, name: "y" + i }))], nodes = [...of(base).nodes.values()];
  const one = list.find((r) => /storageaccounts$/i.test(r.type)), kinds = [["a store", { ...one, id: one.id + "x", name: "another" }], ["a group", { id: one.id.split("/").slice(0, 3).join("/") + "/resourceGroups/rg-new", name: "rg-new", type: "Microsoft.Resources/resourceGroups", cloud: "azure", parentId: one.id.split("/").slice(0, 3).join("/"), body: {} }]];
  for (const [what, r] of kinds) {
    const b = of([...base, r]), had = nodes.filter((n) => n.at), moved = had.filter((n) => { const o = b.nodes.get(n.key); return Math.hypot(o.at.x - n.at.x, o.at.y - n.at.y) > 0.01; });
    assert.ok(moved.length <= had.length * 0.12, `${what} moves ${moved.length} of ${had.length}: ${moved.map((n) => n.name)}`);
    assert.deepEqual(moved.filter((n) => n.cloud !== "azure").map((n) => n.name), []);
  }
});

test("many quarters in one city keep their distance too", () => {
  // The sample has too few of them to lie close.
  const rg = list.find((r) => /\/resourceGroups$/i.test(r.type)), st = list.find((r) => /storageaccounts$/i.test(r.type)), more = [];
  for (let g = 0; g < 14; g++) { const id = rg.id + "-" + g; more.push({ ...rg, id, name: "rg" + g, body: {} }); for (let i = 0; i < 6; i++) more.push({ ...st, id: id + "/x/s" + i, name: "s" + i, parentId: id, body: {} }); }
  const ps = of([...list, ...more]).empire.children.find((c) => c.landmark).children.filter((k) => !k.zone && k.w > 1);
  assert.ok(ps.length >= 15, ps.length + " quarters");
  for (const a of ps) for (const b of ps) if (a !== b) assert.ok(!meets(land(a), land(b), 1.4), a.name + " and " + b.name);
});

test("a city that grows one resource at a time moves only now and then", () => {
  // A city has a size that goes in steps, and on a step everything in it moves.
  const one = list.find((r) => /storageaccounts$/i.test(r.type)); let was = m, still = 0; const rs = list.slice();
  for (let i = 0; i < 24; i++) {
    rs.push({ ...one, id: one.id + "x" + i, name: "n" + i });
    const now = of(rs), had = [...was.nodes.values()].filter((n) => n.at), moved = had.filter((n) => { const o = now.nodes.get(n.key); return Math.hypot(o.at.x - n.at.x, o.at.y - n.at.y) > 0.01; });
    if (moved.length <= had.length * 0.12) still++;
    was = now;
  }
  assert.ok(still >= 21, `it moved ${24 - still} times in 24`);
});

test("the Golden Horn is open water all the way, whatever the size of the city", () => {
  const one = list.find((r) => /storageaccounts$/i.test(r.type));
  for (const k of [1, 150, 500, 1000]) { const w = of([...list, ...Array.from({ length: k }, (_, i) => ({ ...one, id: one.id + "x" + i, name: "n" + i }))]); for (const p of w.coast.horn.mid.slice(2, -2)) assert.ok(w.coast.shore(p.x, p.y) > 0, k + " more"); }
});

test("a resource has a street round it, and quarters have ground between them", () => {
  for (const n of nodes) if (n.at && n.parent && n.parent.streets) for (const o of n.parent.children) if (o !== n && o.at && !o.children.length && !n.children.length) assert.ok(Math.hypot(o.at.x - n.at.x, o.at.y - n.at.y) >= 1.55, n.name + " stands against " + o.name);
  for (const c of cities) { const ps = c.children.filter((k) => k.w > 1 && !k.zone); for (const a of ps) for (const b of ps) if (a !== b) assert.ok(!meets(land(a), land(b), 1.4), a.name + " and " + b.name); }
});

test("a world with nothing in it, and a city with nothing in it yet", () => {
  assert.equal(of([]).empire.children.length, 0);
  const one = of([{ id: "/subscriptions/00000000-0000-0000-0000-000000000000", name: "s", type: "Microsoft.Resources/subscriptions", cloud: "azure", body: {} }]);
  assert.equal(everyBuilding(one).filter((n) => !n.absent).length, 0);
  assert.ok(one.empire.children[0].fabric.length > 100);
});
