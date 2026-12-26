// The connections of the 2D map, as strips for the graphics card.
import { test } from "node:test";
import assert from "node:assert/strict";
import { flatOf, stripsOf } from "../../internal/ui/static/flat-ribbon.js";

const arc = (extra = {}) => ({ pts: [{ x: 0, y: 10, z: 0 }, { x: 60, y: 40, z: 10 }, { x: 120, y: 10, z: 20 }], style: { color: "#336699", dash: [] }, strength: 0.34, ...extra });

test("a strip begins over one end and its arrow is at the other", () => {
  const a = arc(), s = stripsOf([a]), first = flatOf(a.pts[0]), end = flatOf(a.pts[2]), n = s.count;
  assert.equal(n, 2 * 6 + 3); assert.deepEqual([s.at[0], s.at[1]].map(Math.fround), [first.x, first.y].map(Math.fround));
  for (let k = n - 3; k < n; k++) { assert.deepEqual([s.at[k * 2], s.at[k * 2 + 1]], [end.x, end.y].map(Math.fround)); assert.equal(s.run[k * 3], -1); }
  assert.ok(s.info[(n - 1) * 3 + 2] > 0, "the point is before the end, not behind it");
});
test("one that goes both ways has an arrow at each end", () => assert.equal(stripsOf([arc({ both: true })]).count, 18));
test("what is chosen is painted last and in full, and a dashed one says so", () => {
  const s = stripsOf([arc({ strength: 1 }), arc({ style: { color: "#ff0000", dash: [6, 4] } })]), alpha = (k) => s.paint[k * 4 + 3];
  assert.ok(alpha(0) < 1); assert.equal(alpha(s.count - 1), 1); assert.ok(s.run[0] > 0 && s.run[0] < 1); assert.equal(s.run[(s.count - 4) * 3], 1);
});
test("every number is one, also for a way of no length", () => { const p = { x: 5, y: 5, z: 5 }, s = stripsOf([arc({ pts: [p, p, p] })]); for (const l of [s.at, s.dir, s.info, s.paint, s.run]) for (const v of l) assert.ok(Number.isFinite(v)); });
test("the more connections there are, the fainter is each, and never the chosen one", () => {
  const many = (n) => stripsOf([...Array.from({ length: n }, () => arc()), arc({ strength: 1 })]), alpha = (s, k) => s.paint[k * 4 + 3], few = many(10), lots = many(400);
  assert.ok(alpha(lots, 0) < alpha(few, 0) * 0.6); assert.ok(alpha(lots, 0) > 0.1, "still to be seen");
  assert.equal(alpha(lots, lots.count - 1), 1); assert.equal(alpha(few, few.count - 1), 1);
});
