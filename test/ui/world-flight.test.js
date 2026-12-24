// The flight that opens the 3D world, and the view it ends in.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/map-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { worldCamera, PLOT, EYE } from "../../internal/ui/static/world-geo.js";
import { firstView, flightOver, along } from "../../internal/ui/static/world-flight.js";
import { SOPHIA_SCALE } from "../../internal/ui/static/world-sophia.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const worldOf = (rs) => { const model = layoutMap(buildModel(new Map(rs.map((r) => [r.id.toLowerCase(), r]))), { grand: true }); return { model, town: buildTown(model) }; };
const { model, town } = worldOf(list), view = { width: 1200, height: 780 };
const capital = model.empire.children.find((c) => c.landmark);
const at = (w, s) => { const c = worldCamera(view, w.model.world, w.town.heights); Object.assign(c, s); c.settle(); return c; };
const cam = at({ model, town }, {});
const dome = (c) => { const m = capital.landmark; return c.see((m.x + m.w / 2 + 0.8) * PLOT, 50 * SOPHIA_SCALE, (m.y + m.h / 2) * PLOT); };

test("the flight comes in from the sea, over the quay, to Hagia Sophia, and ends in the first view", () => {
  const stops = flightOver(capital, cam);
  const first = at({ model, town }, along(stops, 0)), last = at({ model, town }, along(stops, 1));
  assert.ok(first.eye.x > 0 && first.eye.z > 0, "it begins over the water");
  assert.ok(first.dist > 1200, "far out: " + first.dist);
  const end = firstView(capital, cam);
  for (const k of ["x", "y", "scale", "yaw", "tilt"]) assert.ok(Math.abs(last[k] - end[k]) < 1e-6 * Math.max(1, Math.abs(end[k])), k + " at the end");
});

test("all the way the viewer moves smoothly, keeps out of the houses, and has the dome before him", () => {
  const stops = flightOver(capital, cam);
  let before = null, seen = 0;
  for (let i = 0; i <= 200; i++) {
    const c = at({ model, town }, along(stops, i / 200));
    assert.ok(c.eye.y >= town.heights.floor(c.eye.x / PLOT, c.eye.z / PLOT) + EYE - 0.01, "inside a roof at " + i);
    if (before) assert.ok(Math.hypot(c.eye.x - before.x, c.eye.y - before.y, c.eye.z - before.z) < 60, "a jump at " + i);
    before = { ...c.eye };
    const p = dome(c);
    if (!p.behind && p.x > 0 && p.x < view.width && p.y > -200 && p.y < view.height) seen++;
  }
  assert.ok(seen > 185, "the dome is in sight: " + seen);
});

test("the first view is low, and Hagia Sophia is in it", () => {
  const c = at({ model, town }, firstView(capital, cam)), p = dome(c);
  assert.ok(c.eye.y < 160, "a bird's height: " + c.eye.y);
  assert.ok(!p.behind && p.x > 200 && p.x < view.width - 200 && p.y > 40 && p.y < view.height / 2);
});

test("without the capital there is no flight, and still a first view of the city there is", () => {
  const w = worldOf(list.filter((r) => r.cloud === "aws")), city = w.model.empire.children.find((c) => !c.absent);
  assert.ok(!city.landmark);
  const c = at(w, {});
  assert.equal(flightOver(city, c), null);
  const v = at(w, firstView(city, c)), mid = v.see((city.x + city.w / 2) * PLOT, 1, (city.y + city.h / 2) * PLOT);
  assert.ok(!mid.behind && mid.x > 0 && mid.x < view.width && mid.y > 0 && mid.y < view.height);
});
