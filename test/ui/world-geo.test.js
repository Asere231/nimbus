// The 3D world's geometry: the camera, the ground and what a click hits.
import { test } from "node:test";
import assert from "node:assert/strict";
import { project } from "../../internal/ui/static/map-geo.js";
import { frameAt } from "../../internal/ui/static/map-layout.js";
import { heightsOf, boxAt, hitBox, PLOT } from "../../internal/ui/static/map-land.js";
import { worldCamera, clearYaw, clearView, EYE } from "../../internal/ui/static/world-geo.js";

const near = (a, b, e = 1e-6, m = "") => assert.ok(Math.abs(a - b) <= e, `${m} ${a} is not ${b}`);
const view = { width: 1200, height: 800 };
const flat = { floor: () => 0 };
const cam = (o = {}) => { const c = worldCamera(view, { x: -4000, y: -4000, w: 8000, h: 8000 }, flat); Object.assign(c, o); c.settle(); return c; };

test("a point on the ground goes to the screen and back again", () => {
  for (const yaw of [0, 0.8, 2.5, -2]) for (const scale of [0.1, 0.4, 1.5]) {
    const c = cam({ x: 100, y: -300, scale, yaw });
    for (const [sx, sy] of [[600, 400], [200, 700], [1100, 600]]) {
      const w = c.toWorld(sx, sy), s = c.toScreen(w.x, w.y);
      near(s.x, sx, 0.01, "x"); near(s.y, sy, 0.01, "y");
    }
  }
});

test("the first view looks the way the 2D map does: x to the right, y to the left, both down", () => {
  const c = cam({ x: 0, y: 0, scale: 0.4 }), o = c.toScreen(0, 0);
  const x = project(3, 0), y = project(0, 3), sx = c.toScreen(x.x, x.y), sy = c.toScreen(y.x, y.y);
  assert.ok(sx.x > o.x && sx.y > o.y, "x goes right and down");
  assert.ok(sy.x < o.x && sy.y > o.y, "y goes left and down");
});

test("what is behind the viewer is on no part of the screen", () => {
  const c = cam({ x: 0, y: 0, scale: 3 });
  const e = c.eye, back = project((e.x + (e.x - 0) * 2) / PLOT, (e.z + (e.z - 0) * 2) / PLOT);
  assert.equal(c.toScreen(back.x, back.y).behind, true);
});

test("the viewer is never under the ground or inside a house", () => {
  const roof = { floor: (x, y) => (x > 1 && x < 3 && y > 1 && y < 3 ? 40 : 5) };
  for (let i = 0; i < 400; i++) {
    const c = worldCamera(view, { x: -4000, y: -4000, w: 8000, h: 8000 }, roof), p = project((i % 20) / 3 - 2, Math.floor(i / 20) / 3 - 2);
    Object.assign(c, { x: p.x, y: p.y, scale: 4 + (i % 7) * 3, yaw: i, tilt: -2 }); c.settle();
    const at = roof.floor(c.eye.x / PLOT, c.eye.z / PLOT);
    assert.ok(c.eye.y >= at + EYE - 1e-6, `eye ${c.eye.y} over ${at}`);
  }
});

test("close to the ground the view is level, and high up it looks down", () => {
  const low = cam({ scale: 20 }), high = cam({ scale: 0.05 });
  assert.ok(low.pitch < 0.1, "street " + low.pitch); assert.ok(high.pitch > 0.35 && high.pitch > low.pitch * 5, "empire " + high.pitch);
  assert.ok(low.eye.y < 12, "about as high as a rider: " + low.eye.y);
});

test("zooming keeps what is under the pointer where it is", () => {
  const c = cam({ x: 0, y: 0, scale: 0.4 }), w = c.toWorld(900, 600);
  c.zoomAt(900, 600, 1.5); c.settle();
  const s = c.toScreen(w.x, w.y);
  near(s.x, 900, 45); near(s.y, 600, 45);
});

test("dragging moves the ground with the pointer, whichever way the viewer faces", () => {
  for (const yaw of [0, 1.4, 3]) {
    const c = cam({ x: 0, y: 0, scale: 0.4, yaw }), w = c.toWorld(600, 400);
    c.pan(60, 30); c.settle();
    const s = c.toScreen(w.x, w.y);
    near(s.x, 660, 6); near(s.y, 430, 12);
  }
});

test("the camera glides to where it is sent, and arrives", () => {
  const c = cam({ x: 0, y: 0, scale: 0.4 });
  c.pan(300, 0);
  assert.equal(c.step(0.016), true, "still on its way");
  let n = 0; while (c.step(0.016) && n < 600) n++;
  assert.ok(n > 5 && n < 200, "arrives after " + n);
  // Whatever the frame rate is, the same time has the same effect.
  const a = cam({ x: 0, y: 0, scale: 0.4 }), b = cam({ x: 0, y: 0, scale: 0.4 });
  a.pan(300, 0); b.pan(300, 0); a.step(0.1); for (let i = 0; i < 10; i++) b.step(0.01);
  near(a.eye.x, b.eye.x, 0.01);
});

const here = frameAt(0, 0, 0), box = (x, y, w, h, top, f = here) => boxAt(f, x, y, w, h, top, null);

test("the floor over a house is its roof, and it slopes down to the street without a step", () => {
  const h = heightsOf([box(0, 0, 1, 1, 30)], { at: () => 0 });
  near(h.floor(0.5, 0.5), 30); near(h.floor(1.6, 0.5), 0); near(h.floor(-3, 9), 0);
  let last = h.floor(0.5, 0.5);
  for (let x = 0.5; x < 1.5; x += 0.01) { const v = h.floor(x, 0.5); assert.ok(Math.abs(v - last) < 5, "a step at " + x); last = v; }
});

test("a house in the way hides what is behind it, and not what is above it", () => {
  const h = heightsOf([box(2, 0, 1, 1, 30)], { at: () => 0 });
  const eye = { x: 0, y: 5, z: 0.5 * PLOT };
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 5, z: 0.5 * PLOT }), false);
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 120, z: 0.5 * PLOT }), true);
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 5, z: 5 * PLOT }), true);
  assert.equal(h.sees(eye, { x: 2.5 * PLOT, y: 31, z: 0.5 * PLOT }), true, "its own roof");
});

test("a click hits the nearest box on its ray", () => {
  const o = { x: 0, y: 10, z: 0 }, d = { x: 1, y: 0, z: 0 };
  const m = 1 / PLOT, a = box(20 * m, -5 * m, 10 * m, 10 * m, 15), b = box(50 * m, -5 * m, 10 * m, 10 * m, 50);
  near(hitBox(o, d, a), 20); near(hitBox(o, d, b), 50);
  assert.equal(hitBox(o, d, { ...a, top: 8 }), Infinity, "over a low roof");
  assert.equal(hitBox(o, { x: -1, y: 0, z: 0 }, a), Infinity, "behind");
});

test("a turned house is hit where it stands, and its floor is under its own corners", () => {
  // Turned by an eighth, a square of 1 reaches 0.707 along the axes, and its old corner is outside.
  const f = frameAt(0, 0, Math.PI / 4), b = box(-0.5, -0.5, 1, 1, 20, f), o = { x: -100, y: 5, z: 0 };
  near(hitBox(o, { x: 1, y: 0, z: 0 }, b), 100 - Math.SQRT1_2 * PLOT, 1e-6);
  assert.equal(hitBox({ ...o, z: 0.6 * PLOT }, { x: 1, y: 0, z: 0 }, b) < Infinity, true);
  assert.equal(hitBox({ ...o, z: 0.72 * PLOT }, { x: 1, y: 0, z: 0 }, b), Infinity);
  const h = heightsOf([b], { at: () => 0 });
  near(h.floor(0.6, 0), 20); assert.ok(h.floor(0.48, 0.48) < 20, "the corner of the house that is not turned");
});

test("flying to a house, the camera turns until no other stands before it", () => {
  const house = box(0, 0, 1, 1, 10), mid = PLOT / 2;
  assert.equal(clearYaw(heightsOf([house], { at: () => 0 }), mid, mid, 10, 90, 0.3), 0.3, "it stays where it is when that will do");
  const land = heightsOf([house, box(1, 1, 1, 1, 40), box(1.2, -0.3, 1, 1.2, 40)], { at: () => 0 });
  const yaw = clearYaw(land, mid, mid, 10, 90, 0), a = yaw + Math.PI / 4;
  assert.notEqual(yaw, 0);
  assert.ok(land.sees({ x: mid + Math.sin(a) * 80, y: 35, z: mid + Math.cos(a) * 80 }, { x: mid, y: 5, z: mid }));
});

test("tilting past the end is forgotten, so tilting back works at once", () => {
  const c = cam({ scale: 1 });
  for (let i = 0; i < 50; i++) c.turn(0, 400);
  c.settle(); const top = c.pitch;
  c.turn(0, -40); c.settle();
  assert.ok(top > 1.3 && c.pitch < top - 0.1, `${top} then ${c.pitch}`);
});

test("where no way round a house is clear, the view is the one that shows most of it", () => {
  // Only from one side, and only its upper part, can it be seen at all.
  const want = 1, land = { floor: () => 0, ground: () => 0, sees: (eye, p) => p.y > 8 && Math.abs(Math.atan2(eye.x, eye.z) - want - Math.PI / 4) < 0.01 };
  assert.equal(clearView(land, 0, 0, 12, 90, 0, [0, 0.3]).yaw, want);
});

test("the view that is tried is the one the camera will have, on a hill too", () => {
  const land = { floor: () => 0, ground: () => 40 }, c = worldCamera({ width: 1440, height: 820 }, { x: -9999, y: -9999, w: 19998, h: 19998 }, land);
  let eye;
  clearView({ ...land, sees: (e) => { eye = eye || e; return true; } }, 0, 0, 12, c.distAt(1.5), 0.4, [0.1]);
  Object.assign(c, { x: 0, y: 0, scale: 1.5, yaw: 0.4, tilt: 0.1 }); c.settle();
  for (const k of ["x", "y", "z"]) assert.ok(Math.abs(c.eye[k] - eye[k]) < 1e-6, `${k}: ${c.eye[k]} and ${eye[k]}`);
});
