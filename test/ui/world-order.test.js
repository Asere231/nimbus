// Inside a quarter things stand in the order of the work: what lets people in
// at the front, then what works, then what is kept, and the offices behind.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutWorld, bandOf, BANDS } from "../../internal/ui/static/world-layout.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const of = (rs) => layoutWorld(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r]))));
const SUB = list.find((r) => /\/resourceGroups$/i.test(r.type)).parentId, KINDS = [["Microsoft.Network/loadBalancers", 0], ["Microsoft.Web/sites", 1], ["Microsoft.Storage/storageAccounts", 2], ["Microsoft.ServiceBus/namespaces", 2], ["Microsoft.ManagedIdentity/userAssignedIdentities", 3], ["Microsoft.OperationalInsights/workspaces", 3]];
const group = (g) => ({ cloud: "azure", id: `${SUB}/resourceGroups/${g}`, name: g, type: "Microsoft.Resources/resourceGroups", parentId: SUB, body: {} });
const thing = (g, type, name) => ({ cloud: "azure", id: `${group(g).id}/providers/${type}/${name}`, name, type, parentId: group(g).id, body: {} });
const mixed = (g, n) => [group(g), ...Array.from({ length: n }, (_, i) => { const [t] = KINDS[i % KINDS.length]; return thing(g, t, `${t.split("/")[1]}${i}`); })];
const wards = (m) => [...m.nodes.values()].filter((n) => n.streets && !n.building && n.children.length);

test("every kind of building has a place in the order, and only the four there are", () => {
  assert.equal(BANDS.length, 4);
  for (const [type, band] of KINDS) { const m = of([...list, ...mixed("rg-k", 1), thing("rg-k", type, "one")]); assert.equal(bandOf([...m.nodes.values()].find((n) => n.name === "one")), band, type); }
});

test("in every quarter the entrance is before the work, the work before what is kept, and the offices are behind", () => {
  let pairs = 0;
  for (const rs of [list, [...list, ...mixed("rg-a", 7), ...mixed("rg-b", 23), ...mixed("rg-c", 90)]]) for (const w of wards(of(rs))) for (const a of w.children) for (const b of w.children) {
    if (a.children.length || b.children.length || bandOf(a) >= bandOf(b)) continue;
    pairs++; assert.ok(a.spot.y > b.spot.y + 0.9, `${w.name}: ${a.name} (${BANDS[bandOf(a)]}) stands behind ${b.name} (${BANDS[bandOf(b)]})`);
  }
  assert.ok(pairs > 1000, pairs + " pairs");
});

test("the front is where the sea and the first view are", () => {
  const m = of([...list, ...mixed("rg-b", 23)]), c = m.empire.children.find((n) => n.landmark), w = wards(m).find((n) => n.name === "rg-b"), mean = (k) => { const l = w.children.filter((n) => bandOf(n) === k).map((n) => c.gate.dx * n.at.x + c.gate.dy * n.at.y); return l.reduce((a, b) => a + b, 0) / l.length; };
  assert.ok(mean(0) > mean(1) && mean(1) > mean(2) && mean(2) > mean(3));
});

test("the order costs no room worth speaking of", () => {
  for (const n of [4, 8, 12, 20, 40, 90]) { const w = wards(of([...list, ...mixed("rg-b", n)])).find((k) => k.name === "rg-b"); assert.ok(w.side ** 2 <= Math.max(16, n * 2.3), `${n} buildings on ${w.side} by ${w.side} plots`); }
});

test("two of them never share a plot, in whatever order they came", () => {
  const rs = [...list, ...mixed("rg-b", 41)], at = (m) => JSON.stringify([...m.nodes.values()].filter((n) => n.spot).map((n) => [n.key, n.spot.x, n.spot.y]).sort());
  const m = of(rs); assert.equal(at(of(rs.slice().reverse())), at(m));
  for (const w of wards(m)) { const seen = new Set(w.children.map((n) => n.x + "," + n.y)); assert.equal(seen.size, w.children.length, w.name); }
});

test("large yards, small ones and single buildings keep off each other", () => {
  // A namespace with queues is a walled yard, as large as what it holds.
  const yard = (i, k) => { const y = thing("rg-y", "Microsoft.ServiceBus/namespaces", "ns" + i); return [y, ...Array.from({ length: k }, (_, q) => ({ ...y, id: `${y.id}/queues/q${q}`, name: `q${i}-${q}`, type: "Microsoft.ServiceBus/namespaces/queues", parentId: y.id }))]; };
  for (let seed = 1; seed < 9; seed++) {
    const m = of([...list, ...mixed("rg-y", 9 + seed), ...Array.from({ length: 7 }, (_, i) => yard(seed * 10 + i, (i * 5 * seed) % 13 + (i % 2)))
      .flat()]), w = wards(m).find((n) => n.name === "rg-y"), c = w.children;
    assert.ok(new Set(c.map((n) => n.w)).size > 2, "yards of several sizes");
    for (const [i, a] of c.entries()) for (const b of c.slice(i + 1)) assert.ok(a.x + a.w <= b.x + 0.01 || b.x + b.w <= a.x + 0.01 || a.y + a.h <= b.y + 0.01 || b.y + b.h <= a.y + 0.01, `${a.name} and ${b.name} overlap`);
  }
});

test("one more of any kind moves its own quarter only now and then", () => {
  // A row that is full takes the next, and then some of its band move there. A
  // quarter without an order moved at 2 of these 20, and 12% of it in all.
  for (const [type] of KINDS) {
    const rs = [...list, ...mixed("rg-b", 14)]; let was = of(rs), calm = 0, all = 0;
    for (let i = 0; i < 20; i++) {
      rs.push(thing("rg-b", type, "new" + i));
      const now = of(rs), local = (m) => { const w = wards(m).find((n) => n.name === "rg-b"); return new Map(w.children.map((n) => [n.key, [n.x - w.x, w.y + w.h - n.y]])); }, a = local(was), b = local(now);
      const moved = [...a].filter(([k, p]) => { const q = b.get(k); return Math.abs(p[0] - q[0]) > 0.01 || Math.abs(p[1] - q[1]) > 0.01; }).length;
      if (moved <= a.size * 0.15) calm++;
      all += moved / a.size / 20;
      was = now;
    }
    assert.ok(calm >= 14, `${type}: its quarter moved ${20 - calm} times in 20`);
    assert.ok(all < 0.25, `${type}: ${(all * 100).toFixed(0)}% of its quarter moves for each new one`);
  }
});

test("a quarter with yards of many sizes is not mostly empty", () => {
  // Found by the live test: one large yard with no room in its band made the
  // whole quarter grow, to nine times the land it had needed.
  for (let seed = 1; seed < 6; seed++) {
    const yards = Array.from({ length: 24 }, (_, i) => { const y = thing("rg-z", i % 3 ? "Microsoft.ServiceBus/namespaces" : "Microsoft.Web/sites", "y" + seed + "-" + i), kind = i % 3 ? "/queues" : "/slots"; return [y, ...Array.from({ length: (i * seed * 7) % 11 }, (_, q) => ({ ...y, id: `${y.id}${kind}/k${q}`, name: `k${i}-${q}`, type: y.type + kind, parentId: y.id }))]; }).flat();
    const w = wards(of([...list, ...mixed("rg-z", 45), ...yards])).find((n) => n.name === "rg-z"), used = w.children.reduce((a, c) => a + c.w * c.h, 0);
    // Five until 2026-12-25. Yards that keep their places need more room.
    assert.ok(w.w * w.h < used * 6, `${w.w} by ${w.h} plots for ${used}`);
  }
});

// One namespace more moved two thirds of its quarter until 2026-12-25: every
// yard was packed against the others, so each one's place was all the others'.
test("one more namespace, queue or house leaves a quarter of yards where it was", () => {
  const SB = "Microsoft.ServiceBus/namespaces", LOOSE = ["Microsoft.Storage/storageAccounts", "Microsoft.Compute/virtualMachines", "Microsoft.KeyVault/vaults", "Microsoft.Network/loadBalancers"];
  const queue = (y, i) => ({ cloud: "azure", id: `${y.id}/queues/q${i}`, name: "q" + i, type: SB + "/queues", parentId: y.id, body: {} });
  const yard = (name, queues) => { const y = thing("rg-y", SB, name); return [y, ...Array.from({ length: queues }, (_, i) => queue(y, i))]; };
  const places = (rs) => { const w = wards(of(rs)).find((n) => n.name === "rg-y"); return new Map(w.children.map((n) => [n.key, [n.x - w.x, w.y + w.h - n.y - n.h].map((v) => v.toFixed(2)).join()])); };
  const moved = { namespace: [], queue: [], house: [] };
  for (let seed = 0; seed < 4; seed++) for (const [yards, loose] of [[3, 6], [6, 0], [8, 14]]) {
    const many = (i) => 1 + ((i * 7 + seed * 3) % 9);
    let rs = [group("rg-y")];
    for (let i = 0; i < yards; i++) rs.push(...yard(`ns${seed}-${i}`, many(i)));
    for (let i = 0; i < loose; i++) rs.push(thing("rg-y", LOOSE[i % 4], `r${seed}-${i}`));
    let was = places(rs);
    const add = (what, more) => { rs = [...rs, ...more]; const now = places(rs); moved[what].push([...was].filter(([k, p]) => now.get(k) !== p).length / was.size); was = now; };
    for (let i = yards; i < yards + 4; i++) add("namespace", yard(`ns${seed}-${i}`, many(i)));
    for (let i = 20; i < 23; i++) add("queue", [queue(rs[1], i)]);
    for (let i = 0; i < 3; i++) add("house", [thing("rg-y", LOOSE[i], `n${seed}-${i}`)]);
  }
  for (const [what, most] of [["namespace", 0.3], ["queue", 0.1], ["house", 0.2]]) {
    const mean = moved[what].reduce((a, b) => a + b, 0) / moved[what].length;
    assert.ok(mean < most, `one ${what} more moves ${(100 * mean).toFixed(0)}% of the quarter`);
  }
  const half = moved.namespace.filter((v) => v > 0.5).length;
  assert.ok(half * 5 < moved.namespace.length, `${half} of ${moved.namespace.length} new namespaces moved more than half of it`);
});
