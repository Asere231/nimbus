// The 3D world's geometry. Pure: no DOM and no Three.js, so node can test it.
//
// A plot is 24 metres, x goes to the east and the layout's y becomes z, with
// height on y. The camera takes and gives points in the 2D map's own pixels,
// which are only another way of writing a place on the ground, so that the
// page can ask both cameras the same things.

import { project, unproject, hash32 } from "./map-geo.js";

export const PLOT = 24;
export const EYE = 1.7;              // how high a viewer's eyes are
const FOV = (60 * Math.PI) / 180;
// Map pixels to a metre: a plot's diagonal is 128 pixels.
const PX = 128 / (PLOT * Math.SQRT2);
const NARROW = 130;                  // nearer than this the eye keeps to the street
const CLOSEST = 14;                  // metres from what is looked at

const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
const smooth = (a, b, v) => { const k = clamp((v - a) / (b - a), 0, 1); return k * k * (3 - 2 * k); };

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

// ---- the ground ------------------------------------------------------------
// value noise, the same every time
const lattice = (i, j, s) => hash32(i + "," + j, s) / 2 ** 32;
function noise(x, y, s) {
  const i = Math.floor(x), j = Math.floor(y), u = smooth(0, 1, x - i), v = smooth(0, 1, y - j);
  const a = lattice(i, j, s), b = lattice(i + 1, j, s), c = lattice(i, j + 1, s), d = lattice(i + 1, j + 1, s);
  return a + (b - a) * u + (c - a) * v + (a - b - c + d) * u * v;
}

export const SEA = -1.3;               // how far below the quays the water is

// buildTerrain lays the land out on a grid whose lines are close together
// where the cities are and far apart towards the horizon. `at` reads the very
// triangles that are drawn, so a tree stands on the hill and not in it. The
// coast itself is world-coast.js.
// Making the hills is half the work of a new model, and one resource more
// seldom changes them, so the last land is given again when all that shapes it
// is the same.
let last = null;
export function buildTerrain(model) {
  const e = model.empire, cities = e.children.filter((c) => !c.absent), { shore } = model.coast;
  const alone = e.children.flatMap((c) => c.children.filter((k) => k.zone === "beyond" && k.frame && !k.absent)).map((k) => ({ x: k.mid.x, y: k.mid.y, r: Math.hypot(k.w, k.h) / 2 + 0.5 }));
  const form = JSON.stringify([e.x, e.y, e.w, e.h, cities.map((c) => [c.key, c.a, c.b, c.radius, c.frame, (c.basins || []).map((b) => [b.x, b.y, b.r])]), alone, model.coast.line]);
  if (last && last.form === form) return last;
  // away is how far a point is from everything that stands on level ground.
  const away = (x, y) => { let d = 1e9; for (const c of cities) d = Math.min(d, c.gap(x, y) - 1.6); for (const k of alone) d = Math.min(d, Math.hypot(x - k.x, y - k.y) - k.r); return Math.max(0, d); };
  const raw = (x, y) => {
    const s = shore(x, y), d = away(x, y);
    // Along a quay the water is deep at once.
    if (d <= 1.01) return s > -0.3 ? -6 : 0;
    if (s > -0.5) return s > 0 ? -Math.min(9, 0.6 + s * 6) : -1.2 * (s + 0.5) * 2;
    // Here and there the land ends in a cliff and not on a beach.
    const cliff = smooth(3, 7, d) * smooth(0.47, 0.6, noise(x / 11 + 40, y / 11, 6)) * smooth(0.6, 1.5, -s);
    const rise = Math.max(smooth(3, 22, d) * smooth(0.5, 11, -s), cliff * 0.7);
    const small = noise(x / 7, y / 7, 1) * 0.35 + noise(x / 17, y / 17, 2) * 0.65, big = noise(x / 45, y / 45, 3), ridge = 1 - Math.abs(2 * noise(x / 30 + 9, y / 30, 5) - 1);
    const back = smooth(34, 170, d);
    return rise * (2 + 64 * small * small + 16 * ridge * smooth(10, 40, d) + back * (30 + 260 * big * big)) + cliff * 15;
  };
  // Lines a plot apart through the cities, wider between them.
  const lines = (at, size) => {
    const spans = [...cities.map((c) => [c.mid[at] - Math.max(c.a, c.b) * 1.12 - 14, c.mid[at] + Math.max(c.a, c.b) * 1.12 + 10]), ...alone.map((k) => [k[at] - 3, k[at] + 3])], lo = e[at] - 14, hi = e[at] + size + 14, out = [];
    const fine = Math.max(1, size / 330);
    for (let v = lo; v < hi; ) { out.push(v); v += spans.some(([a, b]) => v >= a && v <= b) ? fine : 2; }
    for (let v = out[out.length - 1], s = 2; v < hi + 900; s = Math.min(70, s * 1.15)) { v += s; out.push(v); }
    for (let v = out[0], s = 2; v > lo - 1300; s = Math.min(70, s * 1.12)) { v -= s; out.unshift(v); }
    return out;
  };
  const xs = lines("x", e.w), ys = lines("y", e.h), W = xs.length, H = ys.length;
  const z = new Float32Array(W * H), sea = new Float32Array(W * H);
  for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) { z[j * W + i] = raw(xs[i], ys[j]); sea[j * W + i] = shore(xs[i], ys[j]); }
  const find = (list, v) => { let lo = 0, hi = list.length - 2; while (lo < hi) { const m = (lo + hi + 1) >> 1; if (list[m] <= v) lo = m; else hi = m - 1; } return lo; };
  const at = (x, y) => {
    const i = find(xs, x), j = find(ys, y), u = clamp((x - xs[i]) / (xs[i + 1] - xs[i]), 0, 1), v = clamp((y - ys[j]) / (ys[j + 1] - ys[j]), 0, 1);
    const a = z[j * W + i], b = z[j * W + i + 1], c = z[(j + 1) * W + i], d = z[(j + 1) * W + i + 1];
    return u + v < 1 ? a + (b - a) * u + (c - a) * v : d + (c - d) * (1 - u) + (b - d) * (1 - v);
  };
  return (last = { form, xs, ys, z, sea, at, shore, away, noise });
}

// ---- what stands on it -----------------------------------------------------
// heightsOf knows how high everything is. `boxes` are in plots, with `top` in
// metres.
const SLOPE = 0.09; // of a plot, over which a roof comes down to the street
// boxAt is a solid thing on the ground: its middle, half its sides, how it is
// turned and how high it is.
export const boxAt = (f, x, y, w, h, top, node, extra) => ({ x: f.x + (x + w / 2) * f.c - (y + h / 2) * f.s, y: f.y + (x + w / 2) * f.s + (y + h / 2) * f.c, hw: w / 2, hh: h / 2, c: f.c, s: f.s, top, node, ...extra });
const outside = (b, x, y) => { const dx = x - b.x, dy = y - b.y; return Math.max(Math.abs(dx * b.c + dy * b.s) - b.hw, Math.abs(dy * b.c - dx * b.s) - b.hh); };
export function heightsOf(boxes, terrain) {
  const grid = new Map(), key = (i, j) => (i + 4096) * 8192 + j + 4096, tallest = boxes.reduce((h, b) => Math.max(h, b.top), 0);
  for (const b of boxes) {
    const rx = b.hw * Math.abs(b.c) + b.hh * Math.abs(b.s) + SLOPE, ry = b.hw * Math.abs(b.s) + b.hh * Math.abs(b.c) + SLOPE;
    for (let i = Math.floor(b.x - rx); i <= Math.floor(b.x + rx); i++) for (let j = Math.floor(b.y - ry); j <= Math.floor(b.y + ry); j++) { const k = key(i, j); if (!grid.has(k)) grid.set(k, []); grid.get(k).push(b); }
  }
  const ground = (x, y) => terrain.at(x, y), near = (x, y) => grid.get(key(Math.floor(x), Math.floor(y))) || [];
  const floor = (x, y) => {
    let top = 0;
    for (const b of near(x, y)) { const out = outside(b, x, y); if (out < SLOPE) top = Math.max(top, b.top * (1 - smooth(-0.02, SLOPE, out))); }
    return Math.max(top, terrain.at(x, y), 0);
  };
  // sees walks from the eye towards a point and asks whether a house is in
  // the way. It stops a plot short, and the house the point is in does not
  // count: nothing hides behind its own walls.
  const sees = (eye, to, { short = 0.75, step = 6, slack = 1 } = {}) => {
    const dx = to.x - eye.x, dy = to.y - eye.y, dz = to.z - eye.z, far = Math.hypot(dx, dz), n = Math.min(160, Math.ceil(far / step)), stop = 1 - (PLOT * short) / Math.max(far, 1), tx = to.x / PLOT, ty = to.z / PLOT;
    for (let i = 1; i < n; i++) {
      const k = i / n;
      if (k > stop) break;
      const x = (eye.x + dx * k) / PLOT, y = (eye.z + dz * k) / PLOT, h = eye.y + dy * k;
      if (h > tallest) { if (dy >= 0) break; continue; }
      for (const b of near(x, y)) if (h < b.top - slack && outside(b, x, y) < 0 && outside(b, tx, ty) >= 0) return false;
    }
    return true;
  };
  return { floor, ground, sees };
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

// hitBox is how far along a ray a box is met. The ray is in metres and is
// turned into the box's own frame first.
export function hitBox(o, d, b) {
  const x = o.x - b.x * PLOT, z = o.z - b.y * PLOT;
  let near = 0, far = Infinity;
  for (const [p, v, lo, hi] of [[x * b.c + z * b.s, d.x * b.c + d.z * b.s, -b.hw * PLOT, b.hw * PLOT], [z * b.c - x * b.s, d.z * b.c - d.x * b.s, -b.hh * PLOT, b.hh * PLOT], [o.y, d.y, -5, b.top]]) {
    if (Math.abs(v) < 1e-9) { if (p < lo || p > hi) return Infinity; continue; }
    const a = (lo - p) / v, c = (hi - p) / v;
    near = Math.max(near, Math.min(a, c)); far = Math.min(far, Math.max(a, c));
  }
  return near <= far ? near : Infinity;
}
