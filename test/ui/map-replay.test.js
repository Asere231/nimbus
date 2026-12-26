// A step of a replay changes what stands, not where: the ground is laid out
// once for a run and used for every step of it.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import { buildModel, stepModel } from "../../internal/ui/static/map-model.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const ground = () => new Map(list.map((r) => [r.id.toLowerCase(), r]));
const keys = [...ground().keys()];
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
