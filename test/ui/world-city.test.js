// Over a city it is that city's button that is lit.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { cityBefore } from "../../internal/ui/static/map-geo.js";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutWorld, boundsOf } from "../../internal/ui/static/world-layout.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;

test("over a city it is that city", () => {
  const m = layoutWorld(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])))), all = m.empire.children.map((c) => [c.cloud, boundsOf(c)]);
  assert.equal(all.length, 3);
  for (const [cloud, b] of all) for (const was of ["azure", "aws", "gcp", null]) assert.equal(cityBefore(all, b.x + b.w / 2, b.y + b.h / 2, was), cloud, `over ${cloud}, from ${was}`);
});
