// The landmarks of the cities, on the 2D map.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/flat-layout.js";
import { MARKS } from "../../internal/ui/static/flat-art.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const load = () => buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])));

test("the 2D map has the same landmarks, and she is the greatest of them", () => {
  const flat = layoutMap(load()).empire.children, her = flat.find((c) => c.landmark).landmark;
  for (const c of flat.filter((c) => c.mark)) {
    const m = c.mark; assert.equal(m.w, MARKS[m.kind].w); assert.ok(m.w * m.h < her.w * her.h);
    assert.ok(m.x >= c.x && m.y >= c.y && m.x + m.w <= c.x + c.w && m.y + m.h <= c.y + c.h, "inside its city");
    for (const k of c.children) if (!k.zone) assert.ok(k.x + k.w <= m.x || m.x + m.w <= k.x || k.y + k.h <= m.y || m.y + m.h <= k.y, k.name + " is under it");
  }
  assert.equal(flat.filter((c) => c.mark).length, 2);
});
