// A step of a replay changes what stands, not where: the ground is laid out
// once for a run and used for every step of it.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import { buildModel, stepModel, tally } from "../../internal/ui/static/map-model.js";
import { layoutWorld } from "../../internal/ui/static/world-layout.js";
import { layoutMap } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";

// same says only that two pictures differ, and where first. assert.equal would
// print the difference of two texts of megabytes, which took 65 GB of memory.
const same = (a, b, what) => {
  if (a === b) return;
  let i = 0; while (a[i] === b[i]) i++;
  assert.fail(`${what}: ...${a.slice(Math.max(0, i - 60), i + 60)} is not ...${b.slice(Math.max(0, i - 60), i + 60)}`);
};

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const ground = () => new Map(list.map((r) => [r.id.toLowerCase(), r]));
const keys = [...ground().keys()];
const steps = [0, 1, 5, Math.floor(keys.length / 2), Math.floor(keys.length / 2) + 1, keys.length, keys.length - 3, 2]
  .map((n) => new Set(keys.slice(0, n)));

// What is on the screen: every model with its place, and what may be clicked.
const drawn = (model) => {
  const t = buildTown(model, []);
  const items = t.items.map((i) => [i.kind, i.x, i.y, i.up, i.c, i.s, i.scale, i.tall, i.v, i.lit, i.alpha, i.node && i.node.key].join());
  return JSON.stringify([items.sort(), t.ground.length, t.boxes.length, t.smokes.length, [...t.terrain.z].reduce((a, b) => a + b, 0)]);
};
const words = (model) => JSON.stringify([tally(model), [...model.nodes.values()].map((n) => [n.key, Boolean(n.absent), n.count]), buildLinks(model).edges.map((e) => [e.from, e.to, e.kind]).sort()]);
const where = (model) => JSON.stringify([...model.nodes.values()].map((n) => [n.key, n.x, n.y, n.w, n.h]));

for (const [name, layout] of [["3D world", layoutWorld], ["2D map", layoutMap]]) {
  test(`${name}: a step on the old ground is the same picture as one laid out anew`, () => {
    const one = layout(buildModel(ground(), { present: (k) => steps[0].has(k) }));
    for (const there of steps) {
      const all = ground(), present = (k) => there.has(k);
      assert.ok(stepModel(one, all, present) === one, "the ground is the same, and was laid out again");
      const fresh = layout(buildModel(all, { present }));
      same(words(one), words(fresh), `${there.size} resources`);
      if (layout === layoutWorld) same(drawn(one), drawn(fresh), `${there.size} resources`);
      else same(where(one), where(fresh), `${there.size} resources`);
    }
  });
}

test("another run, or a resource that has changed meanwhile, is laid out anew", () => {
  const one = buildModel(ground(), { present: () => true }), less = ground(), other = ground();
  less.delete(keys[keys.length - 1]);
  assert.ok(stepModel(one, less, () => true) === null);
  other.set(keys[3], { ...other.get(keys[3]) });
  assert.ok(stepModel(one, other, () => true) === null);
  assert.ok(stepModel(buildModel(ground()), ground(), () => true) === null, "the live map is no replay");
  // The card of a deleted resource is made again at every step, and says the same.
  const cards = () => new Map([...ground()].map(([k, r]) => [k, { ...r, body: {}, unrecorded: true }]));
  const old = buildModel(cards(), { present: () => true });
  assert.ok(stepModel(old, cards(), () => true) === old);
});

test("the land does not change when something appears outside the walls", () => {
  const model = layoutWorld(buildModel(ground(), { present: () => false })), at = buildTown(model, []).terrain;
  stepModel(model, ground(), () => true);
  assert.ok(buildTown(model, []).terrain === at, "it was built again, which takes a third of a second");
});

test("before the first step no house of any city stands", () => {
  const town = buildTown(layoutWorld(buildModel(ground(), { present: () => false })), []);
  assert.equal(town.items.filter((i) => i.kind === "tenement").length, 0);
});
