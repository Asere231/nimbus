// The 3D world's own layout: the size of a real city, by the same rules.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap, AQUEDUCT } from "../../internal/ui/static/map-layout.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { buildWays } from "../../internal/ui/static/map-ways.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const of = (rs, o) => layoutMap(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r]))), o);
const m = of(list, { grand: true });
const capital = m.empire.children.find((c) => c.landmark);
const FIXED = -753296170;
const hits = (a, b, e = 1e-9) => a.x < b.x + b.w - e && b.x < a.x + a.w - e && a.y < b.y + b.h - e && b.y < a.y + a.h - e;

test("the 2D map is laid out as it always was", () => {
  // Taken from the 2D branch before there was a second layout.
  const now = [...of(list).nodes.values()].map((n) => [n.key, n.x, n.y, n.w, n.h, n.spot && n.spot.x, n.spot && n.spot.y].join()).sort();
  let sum = 0; for (const s of now.join("\n")) sum = (Math.imul(sum, 31) + s.codePointAt(0)) | 0;
  assert.equal(sum, FIXED);
});

test("every resource has a place, inside the place that holds it", () => {
  for (const n of m.nodes.values()) {
    for (const v of [n.x, n.y, n.w, n.h, ...(n.spot ? [n.spot.x, n.spot.y] : [])]) assert.ok(Number.isFinite(v), n.name + " has no place");
    const p = n.parent;
    if (p && p.kind !== "empire" && !n.zone) assert.ok(n.x >= p.x && n.y >= p.y && n.x + n.w <= p.x + p.w && n.y + n.h <= p.y + p.h, `${n.name} is outside ${p.name}`);
  }
});

test("plain houses and monuments stand on ground that no resource has", () => {
  let houses = 0, held = 0;
  const taken = [...m.nodes.values()].filter((n) => n.kind !== "empire" && n.kind !== "city" && n.w);
  for (const n of m.nodes.values()) {
    const at = (n.margin || 0), own = taken.filter((t) => t.parent === n || (n.building && t === n && n.spot));
    for (const f of n.fabric || []) {
      const box = { x: n.x + at + f.x + 0.5 + f.dx - f.size / 2, y: n.y + at + f.y + 0.5 + f.dy - f.size / 2, w: f.size, h: f.size };
      houses++;
      for (const t of own) {
        const b = t === n ? { ...n.spot, w: 1, h: 1 } : t.spot && !t.children.length ? { ...t.spot, w: 1, h: 1 } : t;
        if (t.zone) continue;
        held++;
        assert.ok(!hits(box, b, 0.001), `a plain house in ${n.name} stands in ${t.name}`);
      }
    }
  }
  assert.ok(held > 500, "compared with something: " + held);
  assert.ok(houses > 300, "a city, not a village: " + houses);
  for (const p of capital.monuments) for (const t of [...taken, { ...capital.landmark, name: "Hagia Sophia" }]) assert.ok(!hits(p, t), `${p.kind} stands in ${t.name}`);
  const v = capital.monuments.find((p) => p.kind === "valens"), line = { x: v.x - AQUEDUCT, y: v.y, w: AQUEDUCT, h: 1, name: "the aqueduct" };
  for (const h of m.suburbs) for (const c of [...m.empire.children, ...[...m.nodes.values()].filter((n) => n.zone === "beyond"), line]) assert.ok(!hits({ x: h.x, y: h.y, w: 1, h: 1 }, c), "a suburb inside " + c.name);
});

test("the great avenue runs from the church to the shore, and nothing but a forum stands on it", () => {
  const a = capital.avenue;
  assert.ok(a.h > 20, "long: " + a.h);
  assert.equal(capital.gate.x, a.x + 0.5, "the city's gate is at its end");
  for (const f of capital.fabric) assert.ok(!hits({ x: capital.x + capital.margin + f.x, y: capital.y + capital.margin + f.y, w: 1, h: 1 }, a));
  for (const p of capital.monuments) assert.ok(!hits(p, a) || /^(constantine|tauri|augustaion|valens)$/.test(p.kind), p.kind + " stands in the avenue");
});

test("cities are a journey apart, and the Golden Horn lies between two of them", () => {
  const [a, b] = [capital, m.empire.children.find((c) => c.face === "y" && c !== capital)];
  assert.ok(a.x - (b.x + b.w) >= 26);
  assert.ok(m.horn.x < a.x - m.horn.half && m.horn.x > b.x + b.w + m.horn.half);
});

test("every connection still finds its way, and none goes through Hagia Sophia or the water", () => {
  const links = buildLinks(m), ways = buildWays(m), s = capital.landmark;
  let n = 0;
  for (const e of links.edges.filter((x) => !x.containment)) {
    const w = ways.wayFor(e.from, e.to);
    assert.ok(w && w.length >= 2, `${e.from} to ${e.to}`);
    if (w.length === 2 && w[0].x !== w[1].x && w[0].y !== w[1].y) assert.fail(`${e.from} to ${e.to} is a straight line and not a way`);
    n++;
    for (let i = 1; i < w.length; i++) for (let k = 0; k <= 20; k++) {
      const x = w[i - 1].x + ((w[i].x - w[i - 1].x) * k) / 20, y = w[i - 1].y + ((w[i].y - w[i - 1].y) * k) / 20;
      assert.ok(!(x > s.x + 0.6 && x < s.x + s.w - 0.6 && y > s.y + 0.6 && y < s.y + s.h - 0.6), "through the church");
      assert.ok(!(Math.abs(x - m.horn.x) < m.horn.half && y > -m.horn.deep && y < 0), "through the Golden Horn");
    }
  }
  assert.ok(n > 10);
});

test("the same resources in another order give the same city, houses and all", () => {
  const plain = (x) => JSON.stringify([...x.nodes.values()].map((n) => [n.key, n.x, n.y, n.fabric, n.squares]).sort((a, b) => (a[0] < b[0] ? -1 : 1))) + JSON.stringify(x.suburbs.map((h) => [h.x, h.y, h.k]).sort());
  assert.equal(plain(of(list.slice().reverse(), { grand: true })), plain(m));
});

test("a city with nothing in it yet is a city all the same", () => {
  const one = of([{ id: "/subscriptions/00000000-0000-0000-0000-000000000000", name: "s", type: "Microsoft.Resources/subscriptions", cloud: "azure", body: {} }], { grand: true });
  assert.equal(everyBuilding(one).filter((n) => !n.absent).length, 0);
  assert.ok(one.empire.children[0].fabric.length > 100);
});
