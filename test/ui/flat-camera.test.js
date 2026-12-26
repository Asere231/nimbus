// The 2D map's camera: one corner, one scale, and the same answers the 3D
// view's camera gives.
import { test } from "node:test";
import assert from "node:assert/strict";
import { flatCamera, fitOver } from "../../internal/ui/static/flat-camera.js";
import { PLOT, hitBox } from "../../internal/ui/static/map-land.js";
import { project } from "../../internal/ui/static/map-geo.js";

const world = { x: -20000, y: -20000, w: 40000, h: 40000 }, view = () => ({ width: 1200, height: 800 });
const make = () => flatCamera(view(), world, { floor: () => 0, ground: () => 0 });
const near = (a, b, by = 1e-6) => assert.ok(Math.abs(a - b) <= by, `${a} is not ${b}`);

test("a point of the ground and its place on the screen lead to each other", () => {
  const cam = make(); Object.assign(cam, { x: 310, y: -90, scale: 0.7 }); cam.shift = 40; cam.lift = -12; cam.settle();
  for (const [sx, sy] of [[0, 0], [600, 400], [1190, 13]]) { const w = cam.toWorld(sx, sy), s = cam.toScreen(w.x, w.y); near(s.x, sx); near(s.y, sy); }
});

test("what is under the pointer stays under it while one zooms, in every frame of it", () => {
  const cam = make(); Object.assign(cam, { x: 0, y: 0, scale: 0.2 }); cam.settle();
  const at = [900, 150], was = cam.toWorld(...at);
  cam.zoomAt(...at, 3); let frames = 0, scale = cam.nowScale;
  while (cam.step(1 / 60)) { frames++; const w = cam.toWorld(...at); near(w.x, was.x, 0.02); near(w.y, was.y, 0.02); assert.ok(cam.nowScale > scale); scale = cam.nowScale; }
  assert.ok(frames > 8, "it glides: " + frames); near(cam.nowScale, 0.6, 1e-3);
});

test("a hand that drags the map holds the same place of it", () => {
  const cam = make(); cam.scale = 0.5; cam.settle();
  const was = cam.toWorld(300, 300); cam.pan(120, -45); const now = cam.toWorld(420, 255); near(now.x, was.x); near(now.y, was.y);
});

test("the line of sight through a roof on the screen meets that house, and not the one behind", () => {
  const cam = make(); cam.scale = 1; cam.settle();
  const house = (x, y, top) => ({ x, y, hw: 0.4, hh: 0.4, c: 1, s: 0, top }), front = house(2, 2, 30), back = house(1, 1, 8);
  const p = cam.see(2 * PLOT, 29, 2 * PLOT), { from, way } = cam.ray(p.x, p.y);
  assert.ok(hitBox(from, way, front) < hitBox(from, way, back));
  const q = cam.see(1 * PLOT, 7.9, 1 * PLOT), r = cam.ray(q.x, q.y); assert.ok(hitBox(r.from, r.way, back) < Infinity);
});

test("everything fits between the panels", () => {
  const cam = make(), poly = [[-90, -40], [70, -60], [110, 80], [-60, 100]].map(([x, y]) => ({ x, y })), model = { empire: { children: [{ poly, children: [] }] } }, room = { left: 264, right: 350, top: 44, bottom: 0 };
  const f = fitOver(model, cam, room); Object.assign(cam, f); cam.shift = (room.left - room.right) / 2; cam.settle();
  for (const p of poly) { const g = project(p.x, p.y), s = cam.toScreen(g.x, g.y); assert.ok(s.x >= room.left && s.x <= 1200 - room.right && s.y >= room.top && s.y <= 800, `${s.x}, ${s.y}`); }
  assert.equal(fitOver({ empire: { children: [] } }, cam, room), null);
});
