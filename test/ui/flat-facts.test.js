// The ground of the 2D map.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { layoutMap } from "../../internal/ui/static/flat-layout.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const modelOf = (rs) => buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r])));

test("the 2D map is laid out as it always was", () => {
  // Taken from the 2D branch before there was a second layout.
  const now = [...layoutMap(modelOf(list)).nodes.values()].map((n) => [n.key, n.x, n.y, n.w, n.h, n.spot && n.spot.x, n.spot && n.spot.y].join()).sort();
  let sum = 0; for (const s of now.join("\n")) sum = (Math.imul(sum, 31) + s.codePointAt(0)) | 0;
  assert.equal(sum, -542668934); // since 2026-12-25 with the landmarks of the two other cities
});

test("it holds the facts of the model: the same things, counts, states and connections", () => {
  // Said of each view for itself, and so of any two of them.
  const plain = modelOf(list), laid = layoutMap(modelOf(list)), facts = (x) => [...x.nodes.values()].map((n) => [n.key, n.kind, n.name, n.count, n.status && n.status.state, n.parent && n.parent.key].join("|")).sort();
  assert.deepEqual(facts(laid), facts(plain));
  const ends = (x) => buildLinks(x).edges.map((e) => [e.from, e.to, e.kind].join("|")).sort();
  assert.ok(ends(laid).length > 60); assert.deepEqual(ends(laid), ends(plain));
});
