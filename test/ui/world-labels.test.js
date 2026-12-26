// The names over the 3D world: none on another, none under a panel, and none
// missing without being counted.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutWorld, centreOf } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/map-town.js";
import { underName } from "../../internal/ui/static/map-kinds.js";
import { fitView } from "../../internal/ui/static/world-flight.js";
import { PLOT } from "../../internal/ui/static/map-land.js";
import { worldCamera } from "../../internal/ui/static/world-geo.js";
import { chooseWorldLabels, churchBox, signsOf, NAMES_TO, mostPlaces } from "../../internal/ui/static/map-labels.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const model = layoutWorld(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))));
const town = buildTown(model), view = { width: 1200, height: 780 };
const measure = (t, role) => t.length * (role === "badge" ? 6 : 7);
const badgeOf = (n) => (n.r ? n.r.type.split("/").pop().slice(0, 4) : "out");
const camAt = (n, dist, yaw = 0) => { const c = worldCamera(view, model.world, town.heights), p = centreOf(n); c.x = p.x; c.y = p.y; c.scale = c.scale * c.dist / dist; c.yaw = yaw; c.settle(); return c; };
const choose = (cam, o = {}) => chooseWorldLabels(model, cam, view, { measure, badgeOf, sees: town.heights.sees, signs, ...o });
const signs = signsOf(model), nameOf = (l) => (l.node ? l.node.name : l.name);
const houses = everyBuilding(model).filter((n) => !n.absent);
const over = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

test("no label lies on another or under a panel, from anywhere", () => {
  const panel = { x: 0, y: 0, w: 270, h: 400 };
  let many = 0;
  for (const n of houses.filter((_, i) => i % 4 === 0)) for (const dist of [25, 90, 300, 900, 2400]) for (const yaw of [0, 2, 4]) {
    const l = choose(camAt(n, dist, yaw), { blocked: [panel] });
    many += l.length;
    for (let i = 0; i < l.length; i++) {
      assert.ok(!over(l[i], panel), nameOf(l[i]) + " under the panel");
      assert.ok(l[i].x >= 0 && l[i].y >= 0 && l[i].x + l[i].w <= view.width && l[i].y + l[i].h <= view.height, "off the screen");
      for (let j = 0; j < i; j++) assert.ok(!over(l[i], l[j]), `${nameOf(l[i])} on ${nameOf(l[j])}`);
    }
  }
  assert.ok(many > 500);
});

test("what is selected is always named in full, and so is what it is connected to", () => {
  for (const n of houses) for (const dist of [60, 700, 2000]) {
    const other = houses[(houses.indexOf(n) + 1) % houses.length];
    const l = choose(camAt(n, dist), { selected: n.key, lit: new Set([n.key, other.key]) }).find((x) => x.node === n);
    assert.ok(l && l.lines[0].text === n.name, `${n.name} from ${dist} m`);
  }
});

// From a side where Hagia Sophia is not behind it: there a name gives way.
test("a name is written near by and not from far, and is larger the nearer it is", () => {
  const n = houses.find((x) => x.name === "stnimbusapp"), near = choose(camAt(n, 60, 2), { sees: () => true }).find((l) => l.node === n), mid = choose(camAt(n, 200, 2), { sees: () => true }).find((l) => l.node === n);
  assert.ok(near && near.lines.length, "near"); assert.ok(mid && near.size > mid.size);
  assert.equal(choose(camAt(n, NAMES_TO * 3)).some((l) => l.kind === "building"), false);
});

test("a house behind another is not named, and is once the camera goes round", () => {
  const cam = camAt(houses[0], 200), all = choose(cam, { sees: () => true }), seen = choose(cam);
  assert.ok(all.length >= seen.length);
  assert.equal(choose(cam, { sees: () => false }).some((l) => l.kind === "building"), false);
});

test("from above every city is named, with the number of its resources", () => {
  const cam = worldCamera(view, model.world, town.heights), f = model.frame;
  cam.x = f.x + f.w / 2; cam.y = f.y + f.h / 2; cam.scale = Math.min(view.width / f.w, view.height / f.h) * 0.8; cam.settle();
  const l = choose(cam);
  for (const c of model.empire.children) assert.equal(l.find((x) => x.node === c)?.count, String(c.count), c.name);
});

test("on a phone too every city is named from above, though a banner is most of the width", () => {
  const small = { width: 390, height: 844 }, cam = worldCamera(small, model.world, town.heights), bar = { x: 0, y: 0, w: 390, h: 142 }, tools = { x: 0, y: 740, w: 390, h: 104 };
  cam.lift = -52; Object.assign(cam, fitView(model, cam, { left: 0, right: 0, top: 142, bottom: 104 })); cam.settle();
  const l = chooseWorldLabels(model, cam, small, { measure, badgeOf, titleOf: (n) => ({ azure: "Κωνσταντινούπολις, Azure", aws: "Εμπόριον, AWS", gcp: "Πανδιδακτήριον, Google Cloud" })[n.cloud], sees: () => true, signs, blocked: [bar, tools] });
  for (const c of model.empire.children) {
    const its = l.find((x) => x.node === c), at = cam.see(c.mid.x * PLOT, 0, c.mid.y * PLOT);
    assert.ok(its, c.name + " has no name");
    assert.ok(at.x > its.x - 45 && at.x < its.x + its.w + 45 && Math.abs(at.y - its.y) < 200, `the name of ${c.name}, at ${at.x.toFixed()},${at.y.toFixed()}, is on ${its.x.toFixed()},${its.y.toFixed()}`);
  }
});

test("nothing is written over Hagia Sophia, unless she is most of the view", () => {
  const capital = model.empire.children.find((c) => c.landmark), at = { spot: null, ...capital }, mid = { x: capital.landmark.frame.x, y: capital.landmark.frame.y };
  let looked = 0, labels = 0;
  for (const dist of [350, 500, 900, 1800, 3000]) for (const yaw of [0, 0.8, 2, 3.4, 5]) {
    const cam = camAt(at, dist, yaw), p = { x: (mid.x - mid.y) * 64, y: (mid.x + mid.y) * 32 };
    cam.x = p.x; cam.y = p.y; cam.settle();
    const box = churchBox(model, cam, view);
    if (!box) continue;
    looked++;
    for (const l of choose(cam, { selected: houses[3].key })) { labels++; assert.ok(!over(l, box), nameOf(l) + " over the church from " + dist); }
  }
  assert.ok(looked > 15 && labels > 100, looked + " views, " + labels + " labels");
});
test("from far off no building is named, and of the quarters only a few, each wide enough for it", () => {
  // Until 2026-12-25 only the cities were. With 200 resources that said nothing.
  const one = list.find((r) => /storageaccounts$/i.test(r.type)), more = Array.from({ length: 400 }, (_, i) => ({ ...one, id: one.id + "x" + i, name: one.name + i }));
  const big = layoutWorld(buildModel(new Map([...list, ...more].map((r) => [r.id.toLowerCase(), r])))), land = buildTown(big).heights, mark = everyBuilding(big).find((n) => n.name === one.name);
  let named = 0;
  for (const dist of [1500, 2000, 2600]) {
    const cam = worldCamera(view, big.world, land), p = centreOf(mark);
    cam.x = p.x; cam.y = p.y; cam.scale = cam.scale * cam.dist / dist; cam.settle();
    const l = chooseWorldLabels(big, cam, view, { measure, badgeOf, sees: land.sees });
    assert.ok(l.length > 0);
    const quarters = l.filter((x) => x.node && x.node.kind !== "city");
    assert.deepEqual(quarters.filter((x) => x.kind === "building").map((x) => x.node.name), [], "from " + dist);
    assert.ok(quarters.length <= mostPlaces(view), quarters.length + " from " + dist);
    named += quarters.length;
  }
  assert.ok(named > 0, "the large group is named");
});

test("of many quarters only the largest few are named from above", () => {
  const rg = list.find((r) => /\/resourceGroups$/i.test(r.type)), st = list.find((r) => /storageaccounts$/i.test(r.type)), more = [];
  for (let g = 0; g < 40; g++) { const id = rg.id + "-" + g; more.push({ ...rg, id, name: "rg" + g, body: {} }); for (let i = 0; i < 30; i++) more.push({ ...st, id: id + "/x/s" + i, name: "s" + i, parentId: id, body: {} }); }
  const big = layoutWorld(buildModel(new Map([...list, ...more].map((r) => [r.id.toLowerCase(), r])))), land = buildTown(big).heights, small = { width: 1100, height: 700 }, cam = worldCamera(small, big.world, land), p = centreOf(big.empire.children.find((c) => c.landmark));
  Object.assign(cam, { x: p.x, y: p.y, tilt: 0.4 }); cam.scale = cam.scale * cam.dist / 1100;
  // Which of them have room for a name depends on the side they are seen from.
  const named = [0, 0.7, 1.4, 2.1, 2.8, 3.5, 4.2, 4.9, 5.6].map((yaw) => { cam.yaw = yaw; cam.settle(); return chooseWorldLabels(big, cam, small, { measure, badgeOf, sees: land.sees }).filter((x) => x.node && x.node.kind === "ward").length; });
  assert.equal(Math.max(...named), mostPlaces(small)); assert.ok(Math.min(...named) >= mostPlaces(small) - 3, named.join());
});

test("the name of a forum or a street is only letters, has its real name under it, and is no resource", () => {
  const seen = new Map();
  for (const at of model.empire.children) for (const dist of [120, 300, 700, 1600]) for (const yaw of [0, 1, 2, 3, 4, 5]) for (const l of choose(camAt(at, dist, yaw))) if (l.kind === "sign") { assert.equal(l.node, undefined); assert.equal(l.count, undefined); seen.set(l.name, l.greek); }
  assert.ok(seen.has("the Golden Horn") && seen.size >= 4, [...seen.keys()].join());
  for (const g of seen.values()) assert.match(g, /[\u0370-\u03ff\u1f00-\u1fff]/);
});

test("nothing is written too faintly to be read, and a selection silences the scenery", () => {
  let n = 0;
  for (const h of houses.filter((_, i) => i % 5 === 0)) for (const dist of [60, 200, 290, 600]) {
    for (const l of choose(camAt(h, dist))) if (l.kind !== "sign") { n++; assert.ok(l.fade >= 0.5, nameOf(l) + " at " + l.fade); }
    assert.equal(choose(camAt(h, dist), { selected: h.key, lit: new Set([h.key]) }).filter((l) => l.kind === "sign").length, 0);
  }
  assert.ok(n > 50);
});

test("a place says how many in it have failed or are being built", () => {
  const cam = camAt(model.empire.children.find((c) => c.landmark), 2000), city = (o, v = view) => chooseWorldLabels(model, cam, v, { measure, badgeOf, sees: town.heights.sees, ...o }).find((l) => l.big && l.node.landmark);
  const l = city({});
  assert.deepEqual(l.pills.map((p) => p.text), [`${l.node.failed} failed`, `${l.node.starting} being built`]);
  assert.ok(l.w / l.size >= l.pills.reduce((w, p) => w + p.w, 0) + l.cw + measure(l.lines[0].text, "city"), "with room for them");
  const calm = model.empire.children.find((c) => !c.failed && !c.starting);
  if (calm) assert.deepEqual(choose(camAt(calm, 2000)).find((x) => x.node === calm).pills, []);
});

test("what is not asked about has no name over it", () => {
  for (const h of houses.filter((_, i) => i % 6 === 0)) for (const l of choose(camAt(h, 90), { bright: (n) => n === h })) assert.ok(!l.node || l.node === h || l.node.kind === "city", nameOf(l));
});

test("a card is as wide as everything written on it", () => {
  let greek = 0;
  for (const n of houses) for (const l of choose(camAt(n, 60), { selected: n.key })) {
    if (l.kind !== "building" || !l.greek) continue;
    greek++; assert.ok(l.w / l.size >= measure(underName(l.node), "greek") + 12, `${l.node.name}: ${underName(l.node)}`);
  }
  assert.ok(greek > 50);
});

test("a chosen quarter or network has its own name before those of all it holds", () => {
  const land = [...model.nodes.values()].filter((n) => n.r && !n.building && !n.absent && n.kind !== "empire"), holds = (n) => n.children.flatMap((c) => [c.key, ...holds(c)]);
  assert.ok(land.some((n) => holds(n).length > 20)); let twice = 0;
  for (const n of land) for (const dist of [200, 430, 700, 1200]) for (const yaw of [0, 2.5]) {
    const l = choose(camAt(n, dist, yaw), { selected: n.key, lit: new Set([n.key, ...holds(n)]) });
    twice = Math.max(twice, l.filter((x) => x.node === n).length); assert.ok(l.some((x) => x.node === n), `${n.name} from ${dist}`);
  }
  assert.equal(twice, 1, "and once");
});
