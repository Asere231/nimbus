// Fewer pixels while the camera moves, all of them when it stands.
import { test } from "node:test";
import assert from "node:assert/strict";
import { sharpener } from "../../internal/ui/static/world-sharp.js";

test("a camera in motion is drawn coarser, and sharp again soon after it stands", () => {
  const s = sharpener();
  assert.equal(s("a", 0, 2).ratio, 2);
  assert.equal(s("b", 16, 2).ratio, 1.25);
  const moving = s("c", 32, 2);
  assert.equal(moving.ratio, 1.25); assert.ok(moving.until > 32);
  assert.equal(s("c", 60, 2).ratio, 1.25, "not at once, or a slow drag would flicker");
  assert.equal(s("c", moving.until, 2).ratio, 2); assert.equal(s("c", moving.until, 2).until, 0);
});

test("one jump is no movement, however long the page stood before", () => {
  const s = sharpener(); s("a", 0, 2);
  assert.equal(s("b", 5000, 2).ratio, 2);
  assert.equal(s("c", 9000, 2).ratio, 2);
});

test("a screen with one pixel to a point stays as it is, and none goes below that", () => {
  const s = sharpener(); s("a", 0, 1); assert.equal(s("b", 16, 1).ratio, 1);
  const p = sharpener(); p("a", 0, 1.5); assert.equal(p("b", 16, 1.5).ratio, 1);
});
