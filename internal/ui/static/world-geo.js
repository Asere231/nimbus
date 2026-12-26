// The 3D world's geometry. Pure: no DOM and no Three.js, so node can test it.
//
// A plot is 24 metres, x goes to the east and the layout's y becomes z, with
// height on y. The camera takes and gives points in the 2D map's own pixels,
// which are only another way of writing a place on the ground, so that the
// page can ask both cameras the same things.

import { project, unproject } from "./map-geo.js";
import { PLOT, clamp, smooth } from "./map-land.js";

export const EYE = 1.7;              // how high a viewer's eyes are
const FOV = (60 * Math.PI) / 180;
// Map pixels to a metre: a plot's diagonal is 128 pixels.
const PX = 128 / (PLOT * Math.SQRT2);
const NARROW = 130;                  // nearer than this the eye keeps to the street
const CLOSEST = 14;                  // metres from what is looked at


// ---- the camera ------------------------------------------------------------
// It looks at a point of the ground from a distance. The closer it is, the
// flatter it looks: over the empire it looks down, in a street straight ahead.
// `tilt` is what the viewer has added to that themself.
//
// There are two of everything: where it has been sent (goal) and where it is
// (now), which follows. `floor` is a function that says how high the ground,
// or a roof, is at a plot.
export function worldCamera(view, world, land) {
  const goal = { x: 0, z: 0, dist: 900, yaw: 0, tilt: 0 }, now = { ...goal };
  const focal = () => view.height / 2 / Math.tan(FOV / 2);
  const cam = {
    view, world, land, fov: FOV, min: 0.02, max: 20, shift: 0, lift: 0,
    eye: { x: 0, y: 0, z: 0 }, look: { x: 0, y: 0, z: 0 }, pitch: 0,
    get x() { return project(goal.x / PLOT, goal.z / PLOT).x; },
    set x(v) { const p = unproject(v, cam.y); goal.x = p.x * PLOT; goal.z = p.y * PLOT; },
    get y() { return project(goal.x / PLOT, goal.z / PLOT).y; },
    set y(v) { const p = unproject(cam.x, v); goal.x = p.x * PLOT; goal.z = p.y * PLOT; },
    get scale() { return focal() / (PX * goal.dist); },
    set scale(v) { goal.dist = focal() / (PX * v); },
    get yaw() { return goal.yaw; }, set yaw(v) { goal.yaw = v; },
    get tilt() { return goal.tilt; }, set tilt(v) { goal.tilt = v; },
    get dist() { return now.dist; },
    distAt: (scale) => focal() / (PX * scale),
    get nowScale() { return focal() / (PX * now.dist); },
    clamp() {
      cam.max = focal() / (PX * CLOSEST);
      cam.scale = clamp(cam.scale, cam.min, cam.max);
      const w = cam.world, x = clamp(cam.x, w.x, w.x + w.w), y = clamp(cam.y, w.y, w.y + w.h);
      if (x !== cam.x) cam.x = x;
      if (y !== cam.y) cam.y = y;
      const p = pitchAt(goal.dist);
      goal.tilt = clamp(goal.tilt, 0.02 - p, 1.45 - p);
    },
    setWorld(next) { cam.world = next; cam.min = Math.min(0.09, 0.8 * Math.min(view.width / next.w, view.height / next.h)); cam.clamp(); },
    // settle is there at once; step follows, and says whether it is moving.
    settle() { cam.clamp(); Object.assign(now, goal); place(); },
    step(dt) {
      cam.clamp();
      const k = 1 - Math.exp(-Math.min(0.25, dt) * 9);
      now.x += (goal.x - now.x) * k; now.z += (goal.z - now.z) * k;
      now.dist *= (goal.dist / now.dist) ** k;
      now.yaw += (goal.yaw - now.yaw) * k; now.tilt += (goal.tilt - now.tilt) * k;
      const left = Math.hypot(goal.x - now.x, goal.z - now.z) / now.dist + Math.abs(Math.log(goal.dist / now.dist)) + Math.abs(goal.yaw - now.yaw) + Math.abs(goal.tilt - now.tilt);
      const moving = left > 0.0008;
      if (!moving) Object.assign(now, goal);
      place();
      return moving;
    },
    // up is in metres over the ground.
    toScreen(px, py, up = 0) { const p = unproject(px, py); return cam.see(p.x * PLOT, up + (up ? 0 : cam.land.ground ? Math.max(0, cam.land.ground(p.x, p.y)) : 0), p.y * PLOT); },
    see(x, y, z) {
      const e = cam.eye, dx = x - e.x, dy = y - e.y, dz = z - e.z;
      const depth = dx * F.x + dy * F.y + dz * F.z;
      if (depth < 0.5) return { x: -1e5, y: -1e5, depth, behind: true };
      const f = focal() / depth;
      return { x: view.width / 2 + cam.shift + (dx * R.x + dz * R.z) * f, y: view.height / 2 + cam.lift - (dx * U.x + dy * U.y + dz * U.z) * f, depth };
    },
    // far is how far the eye is from a point.
    far: (x, y, z) => Math.hypot(x - cam.eye.x, y - cam.eye.y, z - cam.eye.z),
    // scaleAt is how many screen pixels a map pixel has at a depth.
    scaleAt: (depth) => focal() / (PX * Math.max(1, depth)),
    ray(sx, sy) {
      const f = focal(), a = (sx - view.width / 2 - cam.shift) / f, b = (view.height / 2 + cam.lift - sy) / f;
      const d = { x: F.x + R.x * a + U.x * b, y: F.y + U.y * b, z: F.z + R.z * a + U.z * b }, n = Math.hypot(d.x, d.y, d.z);
      return { x: d.x / n, y: d.y / n, z: d.z / n };
    },
    // Where a line of sight meets level ground. Above the horizon it never
    // does, so it is given a far place in that direction.
    toWorld(sx, sy) {
      const d = cam.ray(sx, sy), far = 6000, t = d.y < -1e-4 ? Math.min(far, -cam.eye.y / d.y) : far;
      return project((cam.eye.x + d.x * t) / PLOT, (cam.eye.z + d.z * t) / PLOT);
    },
    pan(dx, dy) {
      // The ground at the middle of the view follows the pointer.
      const m = goal.dist / focal(), c = Math.cos(goal.yaw + Math.PI / 4), s = Math.sin(goal.yaw + Math.PI / 4);
      const side = -dx * m, on = (dy * m) / Math.max(0.35, Math.sin(cam.pitch));
      goal.x += c * side - s * on; goal.z += -s * side - c * on;
      cam.clamp();
    },
    turn(dx, dy) { goal.yaw -= dx * 0.005; goal.tilt += dy * 0.004; cam.clamp(); },
    zoomAt(sx, sy, factor) {
      const before = goal.dist, p = cam.toWorld(sx, sy), g = unproject(p.x, p.y);
      cam.scale = clamp(cam.scale * factor, cam.min, cam.max);
      // Move towards what is under the pointer by the share of the way that
      // the distance went, but never chase the horizon.
      const k = 1 - goal.dist / before, wx = g.x * PLOT - goal.x, wz = g.y * PLOT - goal.z, far = Math.hypot(wx, wz), most = before * 1.2;
      const s = k * (far > most ? most / far : 1);
      goal.x += wx * s; goal.z += wz * s;
      cam.clamp();
    },
    // The piece of ground in view, for the small map.
    footprint: () => [[0, 0.45], [1, 0.45], [1, 1], [0, 1]].map(([a, b]) => cam.toWorld(a * view.width, b * view.height)),
  };
  const F = { x: 0, y: 0, z: 0 }, R = { x: 0, z: 0 }, U = { x: 0, y: 0, z: 0 };
  function place() {
    const a = now.yaw + Math.PI / 4, p = clamp(pitchAt(now.dist) + now.tilt, 0.02, 1.45);
    const up = 3 + Math.min(3, now.dist * 0.02), base = Math.max(0, cam.land.ground ? cam.land.ground(now.x / PLOT, now.z / PLOT) : 0);
    const L = cam.look, E = cam.eye;
    L.x = now.x; L.z = now.z; L.y = base + up;
    const at = (d) => { const h = Math.cos(p) * d; E.x = L.x + Math.sin(a) * h; E.z = L.z + Math.cos(a) * h; E.y = L.y + Math.sin(p) * d; return cam.land.floor(E.x / PLOT, E.z / PLOT) + EYE <= E.y; };
    // In a street the eye comes closer rather than go up on a roof, as long as
    // there is a street to stand in.
    if (!at(now.dist) && now.dist < NARROW) {
      let d = 6, free = 0;
      while (d < now.dist && at(d)) { free = d; d += 1.5; }
      at(free >= 6 ? free : now.dist);
    }
    E.y = Math.max(E.y, cam.land.floor(E.x / PLOT, E.z / PLOT) + EYE);
    const dx = L.x - E.x, dy = L.y - E.y, dz = L.z - E.z, n = Math.hypot(dx, dy, dz) || 1;
    F.x = dx / n; F.y = dy / n; F.z = dz / n;
    cam.pitch = Math.asin(clamp(-F.y, -1, 1));
    const m = Math.hypot(F.x, F.z) || 1;
    R.x = -F.z / m; R.z = F.x / m;
    U.x = -F.y * F.x / m; U.y = m; U.z = -F.y * F.z / m;
  }
  cam.setWorld(world);
  cam.settle();
  return cam;
}
// How steeply the camera looks down from a distance, in radians.
// It stays low: a city is looked across, and only from the sky looked down on.
export const pitchAt = (d) => 0.05 + 0.27 * smooth(Math.log(30), Math.log(1500), Math.log(d)) + 0.3 * smooth(Math.log(1500), Math.log(6000), Math.log(d));

// fitTo is the place from which all of a list of points is seen, as large as
// they can be, by an eye that looks down at `pitch` and north. `half` is how far
// from the middle of the picture there is room: to each side, up and down, in
// parts of the focal length.
//
// A point is in the picture when it lies between four planes through the eye.
// Along the line of sight each pair of planes says how far back the eye has to
// be, so the answer is worked out and not searched for.
export function fitTo(points, pitch, half) {
  const a = Math.PI / 4, c = Math.cos(pitch), s = Math.sin(pitch), F = [-Math.sin(a) * c, -s, -Math.cos(a) * c], R = [Math.cos(a), 0, -Math.sin(a)], U = [-Math.sin(a) * s, c, -Math.cos(a) * s];
  const dot = (v, p) => v[0] * p.x + v[1] * p.y + v[2] * p.z;
  let r = -Infinity, l = -Infinity, u = -Infinity, d = -Infinity;
  for (const p of points) { const x = dot(R, p), y = dot(U, p), z = dot(F, p); r = Math.max(r, x - half.side * z); l = Math.max(l, -x - half.side * z); u = Math.max(u, y - half.up * z); d = Math.max(d, -y - half.down * z); }
  const wide = -(r + l) / (2 * half.side), tall = -(u + d) / (half.up + half.down), z = Math.min(wide, tall);
  // The way that has room to spare is shared out on both sides.
  const x = (r + half.side * z - l - half.side * z) / 2, y = (u + half.up * z - d - half.down * z) / 2;
  return { eye: { x: R[0] * x + U[0] * y + F[0] * z, y: U[1] * y + F[1] * z, z: R[2] * x + U[2] * y + F[2] * z }, way: { x: F[0], y: F[1], z: F[2] }, wide: wide <= tall };
}

// clearYaw is the way to face a house so that no other stands before it: the
// way the viewer faces already if that will do, and otherwise the smallest
// turn from it.
export function clearYaw(land, x, z, top, dist, yaw) { return clearView(land, x, z, top, dist, yaw, [0]).yaw; }

// clearView does the same, and where no way round is clear it goes up over the
// roofs, no higher than it has to. Where even that does not do, it is the view
// that shows most.
//
// A building is looked at in nine places, over most of its width and height.
// Its middle alone was not enough: on 2026-12-24, 176 of the 2,450 flights
// between two buildings of the fixture ended with less than half of the
// building to be seen, and a click on it chose the one in front.
// FLY_TILTS is how much steeper than usual a building may be looked at when it
// is flown to.
export const FLY_TILTS = [0.1, 0.24, 0.4, 0.6, 0.8];
const ACROSS = [0, -8, 8], UP = [0.3, 0.6, 0.85];
const ROUND = [0, 0.5, -0.5, 1, -1, 1.6, -1.6, 2.3, -2.3, Math.PI];
export const BEFORE = [0, 0.3, -0.4, -0.8, 0.7]; // all from before the door
export function clearView(land, x, z, top, dist, yaw, tilts = [0, 0.14, 0.3, 0.5, 0.75], turns = ROUND) {
  const base = Math.max(0, land.ground ? land.ground(x / PLOT, z / PLOT) : 0);
  let best = { yaw, tilt: tilts[tilts.length - 1] }, most = -1;
  for (const tilt of tilts) {
    const p = pitchAt(dist) + tilt;
    for (const turn of turns) {
      const a = yaw + turn + Math.PI / 4, h = Math.cos(p) * dist, eye = { x: x + Math.sin(a) * h, y: base + 3 + Math.min(3, dist * 0.02) + Math.sin(p) * dist, z: z + Math.cos(a) * h };
      if (land.floor(eye.x / PLOT, eye.z / PLOT) + EYE > eye.y) continue;
      // Its next neighbour is asked about as well, hence the closer look, and
      // so is a wall whose top the eye would only just clear.
      let seen = 0;
      for (const side of ACROSS) for (const k of UP) if (land.sees(eye, { x: x + Math.cos(a) * side, y: top * k, z: z - Math.sin(a) * side }, { short: 0.05, step: 1, slack: -0.5 })) seen++;
      if (seen === ACROSS.length * UP.length) return { yaw: yaw + turn, tilt };
      if (seen > most) { most = seen; best = { yaw: yaw + turn, tilt }; }
    }
  }
  return best;
}

