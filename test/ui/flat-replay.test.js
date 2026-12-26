// A step of a replay on the 2D map: what stands changes, and not where.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, stepModel, tally } from "../../internal/ui/static/map-model.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { layoutMap } from "../../internal/ui/static/flat-layout.js";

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

const words = (model) => JSON.stringify([tally(model), [...model.nodes.values()].map((n) => [n.key, Boolean(n.absent), n.count]), buildLinks(model).edges.map((e) => [e.from, e.to, e.kind]).sort()]);
const where = (model) => JSON.stringify([...model.nodes.values()].map((n) => [n.key, n.x, n.y, n.w, n.h]));

test("a step on the old ground is the same picture as one laid out anew", () => {
  const one = layoutMap(buildModel(ground(), { present: (k) => steps[0].has(k) }));
  for (const there of steps) {
    const all = ground(), present = (k) => there.has(k);
    assert.ok(stepModel(one, all, present) === one, "the ground is the same, and was laid out again");
    const fresh = layoutMap(buildModel(all, { present }));
    same(words(one), words(fresh), `${there.size} resources`);
    same(where(one), where(fresh), `${there.size} resources`);
  }
});
