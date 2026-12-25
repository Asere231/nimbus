// The cloud buttons follow the camera: the city before the viewer is the one lit.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { cityBefore } from "../../internal/ui/static/map-geo.js";
import { buildModel } from "../../internal/ui/static/map-model.js";
import * as flat from "../../internal/ui/static/map-layout.js";
import * as round from "../../internal/ui/static/world-layout.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const boxes = [["azure", { x: 0, y: 0, w: 1000, h: 800 }], ["aws", { x: 3000, y: 0, w: 400, h: 400 }]];

test("over a city it is that city, in 3D and on the map", () => {
  for (const [name, layout, boundsOf] of [["3D", round.layoutWorld, round.boundsOf], ["map", flat.layoutMap, flat.boundsOf]]) {
    const m = layout(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])))), all = m.empire.children.map((c) => [c.cloud, boundsOf(c)]);
    assert.equal(all.length, 3);
    for (const [cloud, b] of all) for (const was of ["azure", "aws", "gcp", null]) assert.equal(cityBefore(all, b.x + b.w / 2, b.y + b.h / 2, was), cloud, `${name}: over ${cloud}, from ${was}`);
  }
});

test("between two the nearer edge counts, so nobody inside a large city is told of the small one beside it", () => {
  assert.equal(cityBefore(boxes, 1400, 400), "azure"); assert.equal(cityBefore(boxes, 2700, 200), "aws");
  const near = [["azure", { x: 0, y: 0, w: 4000, h: 4000 }], ["aws", { x: 4400, y: 1800, w: 400, h: 400 }]];
  assert.equal(cityBefore(near, 4550, 2000), "aws"); assert.equal(cityBefore(near, 3600, 2000), "azure", "still inside the large one, though the small one's middle is nearer");
});

test("half way it stays the one it was, so the button cannot flicker", () => {
  const seen = (from, to, was) => { const out = [was]; for (let i = 0; i <= 400; i++) { const x = from + ((to - from) * i) / 400 + (i % 2 ? 25 : -25), c = cityBefore(boxes, x, 200, out.at(-1)); if (c !== out.at(-1)) out.push(c); } return out; };
  assert.deepEqual(seen(500, 3200, "azure"), ["azure", "aws"]); assert.deepEqual(seen(3200, 500, "aws"), ["aws", "azure"]);
});

test("a cloud with no city is not kept, and no city at all is nobody", () => {
  assert.equal(cityBefore(boxes, 100, 100, "gcp"), "azure"); assert.equal(cityBefore([], 0, 0, "azure"), null);
});
