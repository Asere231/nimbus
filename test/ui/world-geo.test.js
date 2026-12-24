// The 3D world's geometry: the camera, the ground and what a click hits.
import { test } from "node:test";
import assert from "node:assert/strict";
import { project } from "../../internal/ui/static/map-geo.js";
import { worldCamera, buildTerrain, heightsOf, hitBox, clearYaw, PLOT, EYE } from "../../internal/ui/static/world-geo.js";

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

const place = (x, y, w, h, more = {}) => ({ kind: "city", x, y, w, h, children: [], ...more });
const land = (...children) => ({ empire: { x: -40, y: -40, w: 40, h: 40, children }, quay: 1 });

test("the ground is level under every city and what stands outside, and hills rise behind", () => {
  const inn = place(-34, -36, 1, 1, { building: true, zone: "beyond" }), city = place(-20, -18, 20, 18, { face: "y", children: [inn] });
  const t = buildTerrain(land(city));
  for (let x = -20; x <= 0; x += 1.3) for (let y = -18; y <= 0; y += 1.3) near(t.at(x, y), 0, 1e-9);
  near(t.at(-33.5, -35.5), 0, 1e-9);
  let top = 0; for (let x = -160; x < -60; x += 5) for (let y = -160; y < -60; y += 5) top = Math.max(top, t.at(x, y));
  assert.ok(top > 30, "hills: " + top);
  assert.ok(t.at(3, -10) < -1 && t.at(-10, 3) < -1, "the sea bed is under the sea");
  assert.deepEqual(t.at(-77.3, -80.1), buildTerrain(land(city)).at(-77.3, -80.1));
});

test("the floor over a house is its roof, and it slopes down to the street without a step", () => {
  const h = heightsOf([{ x: 0, y: 0, w: 1, h: 1, top: 30 }], { at: () => 0 });
  near(h.floor(0.5, 0.5), 30); near(h.floor(1.6, 0.5), 0); near(h.floor(-3, 9), 0);
  let last = h.floor(0.5, 0.5);
  for (let x = 0.5; x < 1.5; x += 0.01) { const v = h.floor(x, 0.5); assert.ok(Math.abs(v - last) < 5, "a step at " + x); last = v; }
});

test("a house in the way hides what is behind it, and not what is above it", () => {
  const h = heightsOf([{ x: 2, y: 0, w: 1, h: 1, top: 30 }], { at: () => 0 });
  const eye = { x: 0, y: 5, z: 0.5 * PLOT };
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 5, z: 0.5 * PLOT }), false);
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 120, z: 0.5 * PLOT }), true);
  assert.equal(h.sees(eye, { x: 6 * PLOT, y: 5, z: 5 * PLOT }), true);
  assert.equal(h.sees(eye, { x: 2.5 * PLOT, y: 31, z: 0.5 * PLOT }), true, "its own roof");
});

test("a click hits the nearest box on its ray", () => {
  const o = { x: 0, y: 10, z: 0 }, d = { x: 1, y: 0, z: 0 };
  const a = { x0: 20, x1: 30, z0: -5, z1: 5, top: 15 }, b = { x0: 50, x1: 60, z0: -5, z1: 5, top: 50 };
  assert.equal(hitBox(o, d, a), 20); assert.equal(hitBox(o, d, b), 50);
  assert.equal(hitBox(o, d, { ...a, top: 8 }), Infinity, "over a low roof");
  assert.equal(hitBox(o, { x: -1, y: 0, z: 0 }, a), Infinity, "behind");
});

test("flying to a house, the camera turns until no other stands before it", () => {
  const house = { x: 0, y: 0, w: 1, h: 1, top: 10 }, mid = PLOT / 2;
  assert.equal(clearYaw(heightsOf([house], { at: () => 0 }), mid, mid, 10, 90, 0.3), 0.3, "it stays where it is when that will do");
  const land = heightsOf([house, { x: 1, y: 1, w: 1, h: 1, top: 40 }, { x: 1.2, y: -0.3, w: 1, h: 1.2, top: 40 }], { at: () => 0 });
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
