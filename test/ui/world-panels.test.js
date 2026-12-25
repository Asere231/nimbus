// The panels over the 3D world: what opens, what makes room for it, and what
// each key does.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { PANELS, toggled } from "../../internal/ui/static/world-panels.js";

const none = Object.fromEntries(Object.keys(PANELS).map((k) => [k, false]));
const page = readFileSync(new URL("../../internal/ui/static/index.html", import.meta.url), "utf8");

test("every panel has a button on the page and a key of its own, which no other thing uses", () => {
  const keys = Object.values(PANELS).map((p) => p.key);
  assert.equal(new Set([...keys, "h", "/"]).size, keys.length + 2);
  for (const k of Object.keys(PANELS)) assert.ok(page.includes('data-panel="' + k + '"'), k + " has no button");
});

test("the drawer holds one thing at a time, and the rest stays as it was", () => {
  let p = toggled({ ...none, places: true, mini: true }, "activity", true, false);
  assert.deepEqual([p.activity, p.places, p.mini], [true, true, true]);
  p = toggled(p, "inspect", true, false);
  assert.deepEqual([p.activity, p.inspect, p.places], [false, true, true]);
  p = toggled(p, "legend", true, false);
  assert.deepEqual([p.inspect, p.legend], [false, true]);
  p = toggled(p, "legend", false, false);
  assert.equal(Object.values(p).filter(Boolean).length, 2);
});

test("on a phone one panel is open at a time, and the small map stays", () => {
  let p = { ...none, mini: true };
  for (const k of Object.keys(PANELS)) if (k !== "mini") { p = toggled(p, k, true, true); assert.deepEqual(Object.keys(p).filter((n) => p[n]).sort(), [k, "mini"].sort()); }
});
