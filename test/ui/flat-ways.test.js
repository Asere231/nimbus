// A connection is drawn along streets and through gates, and what only moves
// for the look of it never leaves its own street.

import { test } from "node:test";
import assert from "node:assert/strict";

import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/flat-layout.js";
import { buildWays, lane } from "../../internal/ui/static/flat-ways.js";
import { trace } from "../../internal/ui/static/map-geo.js";
import { lifeOf, personAt, shipAt, crestAt, puffAt, MOST_PEOPLE } from "../../internal/ui/static/flat-life.js";

const SUB = "/subscriptions/s", RG = SUB + "/resourceGroups/rg", NET = RG + "/providers/Microsoft.Network/";
const res = (id, type, body = {}, parentId = RG) => ({ cloud: "azure", id, type, name: id.split("/").pop(), parentId, backing: "state", body });
function empire(nets = 2, each = 7, stores = 12) {
  const list = [res(SUB, "Microsoft.Resources/subscriptions", {}, ""), res(RG, "Microsoft.Resources/resourceGroups", {}, SUB)];
  for (let v = 0; v < nets; v++) {
    const net = `${NET}virtualNetworks/n${v}`;
    list.push(res(net, "Microsoft.Network/virtualNetworks"));
    for (let s = 0; s < 2; s++) {
      list.push(res(`${net}/subnets/s${s}`, "Microsoft.Network/virtualNetworks/subnets", {}, net));
      for (let i = 0; i < each; i++) list.push(res(`${NET}networkInterfaces/nic-${v}-${s}-${i}`, "Microsoft.Network/networkInterfaces", { properties: { ipConfigurations: [{ properties: { subnet: { id: `${net}/subnets/s${s}` } } }] } }));
    }
  }
  for (let i = 0; i < stores; i++) list.push(res(`${RG}/providers/Microsoft.Storage/storageAccounts/st${i}`, "Microsoft.Storage/storageAccounts"));
  return layoutMap(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))));
}
const nic = (v, s, i) => `${NET}networkInterfaces/nic-${v}-${s}-${i}`.toLowerCase();
// Every half plot a way passes over.
const steps = (way) => {
  const out = [];
  for (let i = 1; i < way.length; i++) {
    const a = way[i - 1], b = way[i], n = Math.max(1, Math.round((Math.abs(a.x - b.x) + Math.abs(a.y - b.y)) / 0.5));
    for (let k = i === 1 ? 0 : 1; k <= n; k++) out.push({ x: a.x + ((b.x - a.x) * k) / n, y: a.y + ((b.y - a.y) * k) / n });
  }
  return out;
};

test("a way goes from one door to the other in straight pieces", () => {
  const model = empire(), ways = buildWays(model), a = nic(0, 0, 0), b = nic(1, 1, 3);
  const way = ways.wayFor(a, b), p = model.nodes.get(a).spot, q = model.nodes.get(b).spot;
  assert.ok(way.length >= 2);
  assert.ok(Math.abs(way[0].x - p.x - 0.5) <= 0.5 && Math.abs(way[0].y - p.y - 0.5) <= 0.5);
  const end = way[way.length - 1];
  assert.ok(Math.abs(end.x - q.x - 0.5) <= 0.5 && Math.abs(end.y - q.y - 0.5) <= 0.5);
  for (let i = 1; i < way.length; i++) assert.ok(way[i].x === way[i - 1].x || way[i].y === way[i - 1].y, "streets are straight");
  assert.deepEqual(ways.wayFor(b, a), way.slice().reverse(), "the way back is the same street");
});

test("a way passes through no house but its own two, and through walls only at a gate", () => {
  const model = empire(3, 9, 20), ways = buildWays(model);
  const houses = [...model.nodes.values()].filter((n) => n.building);
  const nets = [...model.nodes.values()].filter((n) => n.kind === "network");
  let walls = 0;
  for (let i = 0; i < houses.length; i += 3) {
    const a = houses[i], b = houses[(i * 7 + 11) % houses.length];
    if (a === b) continue;
    const walk = steps(ways.wayFor(a.key, b.key));
    for (const s of walk) for (const h of houses) {
      if (h === a || h === b) continue;
      assert.ok(!(s.x > h.spot.x && s.x < h.spot.x + 1 && s.y > h.spot.y && s.y < h.spot.y + 1), `${a.name} to ${b.name} goes through ${h.name}`);
    }
    for (const n of nets) for (let k = 1; k < walk.length; k++) {
      const inside = (s) => s.x > n.x && s.x < n.x + n.w && s.y > n.y && s.y < n.y + n.h;
      if (inside(walk[k]) === inside(walk[k - 1])) continue;
      walls++;
      const s = walk[k], front = Math.abs(s.x - (n.x + n.gates.front + 0.5)) <= 0.5, side = Math.abs(s.y - (n.y + n.gates.side + 0.5)) <= 0.5;
      assert.ok(front || side, `${a.name} to ${b.name} goes over the wall of ${n.name}`);
    }
  }
  assert.ok(walls > 10, `only ${walls} walls were crossed`);
});

test("a search that may not run now leaves the question open", () => {
  const ways = buildWays(empire());
  assert.equal(ways.wayFor(nic(0, 0, 0), nic(0, 0, 1), () => false), undefined);
  assert.ok(ways.wayFor(nic(0, 0, 0), nic(0, 0, 1)));
});

test("many ways are found quickly", () => {
  const model = empire(4, 60, 2000), ways = buildWays(model), all = [...model.nodes.values()].filter((n) => n.building);
  const t = performance.now();
  for (let i = 0; i < 100; i++) ways.wayFor(all[i].key, all[all.length - 1 - i].key);
  assert.ok(performance.now() - t < 4000, "took " + (performance.now() - t));
});

test("two ways in one street run beside each other, and a rider keeps to the way", () => {
  const way = [{ x: 0, y: 0 }, { x: 4, y: 0 }, { x: 4, y: 3 }];
  assert.notDeepEqual(lane(way, 1), way);
  const t = trace(way);
  assert.deepEqual([t.at(0).x, t.at(0).y], [t.points[0].x, t.points[0].y]);
  assert.deepEqual([t.at(1e9).x, t.at(1e9).y], [t.points[2].x, t.points[2].y]);
  const corner = Math.hypot(4 * 64, 4 * 32);
  assert.ok(Math.abs(t.at(corner).x - t.points[1].x) < 1e-6);
});

test("people keep to one street of their own district, and stand still when time does", () => {
  const model = empire(3, 12, 40), life = lifeOf(model);
  assert.ok(life.people.length > 5 && life.people.length <= MOST_PEOPLE);
  assert.equal(lifeOf(empire(60, 9, 40)).people.length, MOST_PEOPLE, "a big map has no more than that");
  const houses = [...model.nodes.values()].filter((n) => n.building);
  for (const p of life.people) {
    const n = model.nodes.get(p.key);
    for (let t = 0; t < 200; t += 1.7) {
      const s = personAt(p, t);
      assert.ok(s.x > n.x && s.x < n.x + n.w && s.y > n.y && s.y < n.y + n.h, "left the district");
      assert.ok(!houses.some((h) => s.x > h.spot.x && s.x < h.spot.x + 1 && s.y > h.spot.y && s.y < h.spot.y + 1), "walked into a house");
    }
    assert.deepEqual(personAt(p, 42), personAt(p, 42));
  }
});

test("ships and waves stay on the sea", () => {
  const model = empire(), life = lifeOf(model);
  for (let t = 0; t < 500; t += 3) {
    for (const s of life.ships) { const p = shipAt(s, t); assert.ok(p.x > model.quay || p.y > model.quay); }
    for (const c of life.crests) { const p = crestAt(c, t); assert.ok(p.x > model.quay || p.y > model.quay); assert.ok(p.alpha >= 0 && p.alpha <= 1); }
  }
  for (let t = 0; t < 10; t += 0.3) assert.ok(puffAt("k", 1, t).alpha >= 0);
});
