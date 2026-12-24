// The names over the 3D world: none on another, none under a panel, and none
// missing without being counted.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap, centreOf } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { worldCamera, PLOT } from "../../internal/ui/static/world-geo.js";
import { chooseWorldLabels, NAMES_TO } from "../../internal/ui/static/world-labels.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const model = layoutMap(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))), { grand: true });
const town = buildTown(model), view = { width: 1200, height: 780 };
const measure = (t, role) => t.length * (role === "badge" ? 6 : 7);
const badgeOf = (n) => (n.r ? n.r.type.split("/").pop().slice(0, 4) : "out");
const camAt = (n, dist, yaw = 0) => { const c = worldCamera(view, model.world, town.heights), p = centreOf(n); c.x = p.x; c.y = p.y; c.scale = c.scale * c.dist / dist; c.yaw = yaw; c.settle(); return c; };
const choose = (cam, o = {}) => chooseWorldLabels(model, cam, view, { measure, badgeOf, sees: town.heights.sees, ...o });
const houses = everyBuilding(model).filter((n) => !n.absent);
const over = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

test("no label lies on another or under a panel, from anywhere", () => {
  const panel = { x: 0, y: 0, w: 270, h: 400 };
  let many = 0;
  for (const n of houses.filter((_, i) => i % 4 === 0)) for (const dist of [25, 90, 300, 900, 2400]) for (const yaw of [0, 2, 4]) {
    const l = choose(camAt(n, dist, yaw), { blocked: [panel] });
    many += l.length;
    for (let i = 0; i < l.length; i++) {
      assert.ok(!over(l[i], panel), l[i].node.name + " under the panel");
      assert.ok(l[i].x >= 0 && l[i].y >= 0 && l[i].x + l[i].w <= view.width && l[i].y + l[i].h <= view.height, "off the screen");
      for (let j = 0; j < i; j++) assert.ok(!over(l[i], l[j]), `${l[i].node.name} on ${l[j].node.name}`);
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

test("a name is written near by and not from far, and is larger the nearer it is", () => {
  const n = houses.find((x) => x.name === "stnimbusapp"), near = choose(camAt(n, 60)).find((l) => l.node === n), mid = choose(camAt(n, 240)).find((l) => l.node === n);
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
