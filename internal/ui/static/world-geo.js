// The 3D world's geometry. Pure: no DOM and no Three.js, so node can test it.
//
// Everything stands where the 2D map puts it. A plot is 24 metres, x goes to
// the east and the map's y becomes z, with height on y. The camera takes and
// gives points in the 2D map's own pixels, which are only another way of
// writing a place on the ground, so what works on one map works on the other.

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
    view, world, land, fov: FOV, min: 0.02, max: 20, shift: 0,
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
      return { x: view.width / 2 + cam.shift + (dx * R.x + dz * R.z) * f, y: view.height / 2 - (dx * U.x + dy * U.y + dz * U.z) * f, depth };
    },
    // scaleAt is how many screen pixels a map pixel has at a depth.
    scaleAt: (depth) => focal() / (PX * Math.max(1, depth)),
    ray(sx, sy) {
      const f = focal(), a = (sx - view.width / 2 - cam.shift) / f, b = (view.height / 2 - sy) / f;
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
const pitchAt = (d) => 0.05 + 0.27 * smooth(Math.log(30), Math.log(1500), Math.log(d)) + 0.3 * smooth(Math.log(1500), Math.log(6000), Math.log(d));

// ---- the ground ------------------------------------------------------------
// value noise, the same every time
const lattice = (i, j, s) => hash32(i + "," + j, s) / 2 ** 32;
function noise(x, y, s) {
  const i = Math.floor(x), j = Math.floor(y), u = smooth(0, 1, x - i), v = smooth(0, 1, y - j);
  const a = lattice(i, j, s), b = lattice(i + 1, j, s), c = lattice(i, j + 1, s), d = lattice(i + 1, j + 1, s);
  return a + (b - a) * u + (c - a) * v + (a - b - c + d) * u * v;
}

const FAR_SHORE = 74;                  // plots across the strait
export const SEA = -1.3;               // how far below the quays the water is

// buildTerrain lays the land out on a grid whose lines are close together
// where the cities are and far apart towards the horizon. `at` reads the very
// triangles that are drawn, so a tree stands on the hill and not in it.
export function buildTerrain(model) {
  const e = model.empire, cities = e.children.filter((c) => !c.absent);
  const taken = cities.map((c) => [c.x, c.y, c.w, c.h]);
  for (const c of cities) for (const k of c.children) if (k.zone === "beyond") taken.push([k.x - 0.6, k.y - 0.6, k.w + 1.2, k.h + 1.2]);
  const away = (x, y) => { let d = 1e9; for (const [a, b, w, h] of taken) d = Math.min(d, Math.hypot(Math.max(a - x, 0, x - a - w), Math.max(b - y, 0, y - b - h))); return d; };
  // The coast is straight in front of a city and wanders between them.
  const capital = cities.find((c) => c.landmark), horn = capital && model.horn;
  const coastAt = (axis, a) => {
    let near = 9;
    for (const c of cities) {
      const on = axis === "y" ? c.y + c.h > -0.01 : c.x + c.w > -0.01;
      if (!on) continue;
      const [p, s] = axis === "y" ? [c.x, c.w] : [c.y, c.h];
      near = Math.min(near, Math.max(0, p - a, a - p - s));
    }
    const wild = Math.min(1, near / 2.5);
    return 0.42 + wild * (Math.sin(a * 0.4) * 1.1 + Math.sin(a * 0.13 + 1) * 2.6 - 1.2);
  };
  // shore is how far a point is out at sea, in plots; negative on land.
  // The Golden Horn runs up into the land and narrows; across the strait lies
  // another shore, with hills of its own.
  const inlet = (x, y) => {
    if (!horn || y > 1.5) return -1e3;
    const t = -y / horn.deep, mid = horn.x + Math.sin(y * 0.16) * 1.2 * Math.min(1, -y / 6);
    return t < 1 ? horn.half * Math.sqrt(1 - Math.max(0, t)) - Math.abs(x - mid) : -Math.hypot((t - 1) * horn.deep, x - mid);
  };
  const strait = (x, y) => { const u = (x + y) * Math.SQRT1_2, v = (x - y) * Math.SQRT1_2; return FAR_SHORE + 9 * Math.sin(v * 0.045 + 1) + 5 * Math.sin(v * 0.13) + Math.max(0, Math.abs(v) - 70) * 0.35 - u; };
  const shore = (x, y) => Math.min(strait(x, y), Math.max(y - coastAt("y", Math.min(x, 0.42)), x - coastAt("x", Math.min(y, 0.42)), inlet(x, y)));
  const raw = (x, y) => {
    const s = shore(x, y), d = away(x, y);
    if (d <= 1.01) return s > 0.05 ? -6 : 0;
    const beach = s > 0 ? -Math.min(9, 0.6 + s * 6) : Math.min(0, -(s + 0.35) * 0) - (s > -0.5 ? 1.2 * (s + 0.5) * 2 : 0);
    if (s > -0.5) return beach;
    // Here and there the land ends in a cliff and not on a beach.
    const cliff = smooth(2.5, 5, d) * smooth(0.5, 0.62, noise(x / 9 + 40, y / 9, 6)) * smooth(0.5, 1.3, -s);
    const rise = Math.max(smooth(3, 20, d) * smooth(0.5, 9, -s), cliff * 0.55);
    const small = noise(x / 7, y / 7, 1) * 0.35 + noise(x / 17, y / 17, 2) * 0.65;
    const big = noise(x / 45, y / 45, 3);
    const back = smooth(30, 150, d);
    return rise * (2 + 58 * small * small + back * (30 + 250 * big * big)) + cliff * 9;
  };
  const lines = (from) => {
    const out = [];
    for (let v = 6; v > from; v -= 1) out.unshift(v);
    for (let v = 6, s = 1.3; v < 260; s = Math.min(9, s * 1.2)) { v += s; out.push(v); }
    for (let v = out[0], s = 1.4; v > from - 330; s *= 1.13) { v -= s; out.unshift(v); }
    return out;
  };
  const xs = lines(Math.floor(e.x) - 16), ys = lines(Math.floor(e.y) - 16), W = xs.length, H = ys.length;
  const z = new Float32Array(W * H);
  for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) z[j * W + i] = raw(xs[i], ys[j]);
  const find = (list, v) => { let lo = 0, hi = list.length - 2; while (lo < hi) { const m = (lo + hi + 1) >> 1; if (list[m] <= v) lo = m; else hi = m - 1; } return lo; };
  const at = (x, y) => {
    const i = find(xs, x), j = find(ys, y), u = clamp((x - xs[i]) / (xs[i + 1] - xs[i]), 0, 1), v = clamp((y - ys[j]) / (ys[j + 1] - ys[j]), 0, 1);
    const a = z[j * W + i], b = z[j * W + i + 1], c = z[(j + 1) * W + i], d = z[(j + 1) * W + i + 1];
    return u + v < 1 ? a + (b - a) * u + (c - a) * v : d + (c - d) * (1 - u) + (b - d) * (1 - v);
  };
  return { xs, ys, z, at, shore, away, coastAt, noise };
}

// ---- what stands on it -----------------------------------------------------
// heightsOf knows how high everything is. `boxes` are in plots, with `top` in
// metres.
const SLOPE = 0.09; // of a plot, over which a roof comes down to the street
export function heightsOf(boxes, terrain) {
  const grid = new Map(), key = (i, j) => i + "," + j, tallest = boxes.reduce((h, b) => Math.max(h, b.top), 0);
  for (const b of boxes) for (let i = Math.floor(b.x - SLOPE); i <= Math.floor(b.x + b.w + SLOPE); i++) for (let j = Math.floor(b.y - SLOPE); j <= Math.floor(b.y + b.h + SLOPE); j++) {
    const k = key(i, j); if (!grid.has(k)) grid.set(k, []); grid.get(k).push(b);
  }
  const ground = (x, y) => terrain.at(x, y);
  const floor = (x, y) => {
    let top = 0;
    for (const b of grid.get(key(Math.floor(x), Math.floor(y))) || []) {
      const out = Math.max(b.x - x, x - b.x - b.w, b.y - y, y - b.y - b.h);
      if (out < SLOPE) top = Math.max(top, b.top * (1 - smooth(-0.02, SLOPE, out)));
    }
    return Math.max(top, terrain.at(x, y), 0);
  };
  // sees walks from the eye towards a point and asks whether a house is in
  // the way. It stops a plot short, and the house the point is in does not
  // count: nothing hides behind its own walls.
  const sees = (eye, to, { short = 0.75, step = 6 } = {}) => {
    const dx = to.x - eye.x, dy = to.y - eye.y, dz = to.z - eye.z, far = Math.hypot(dx, dz), n = Math.min(160, Math.ceil(far / step)), stop = 1 - (PLOT * short) / Math.max(far, 1), tx = to.x / PLOT, ty = to.z / PLOT;
    for (let i = 1; i < n; i++) {
      const k = i / n;
      if (k > stop) break;
      const x = (eye.x + dx * k) / PLOT, y = (eye.z + dz * k) / PLOT, h = eye.y + dy * k;
      if (h > tallest) { if (dy >= 0) break; continue; }
      for (const b of grid.get(key(Math.floor(x), Math.floor(y))) || []) if (h < b.top - 1 && x > b.x && x < b.x + b.w && y > b.y && y < b.y + b.h && !(tx > b.x && tx < b.x + b.w && ty > b.y && ty < b.y + b.h)) return false;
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
// roofs, no higher than it has to.
export function clearView(land, x, z, top, dist, yaw, tilts = [0, 0.14, 0.3, 0.5, 0.75]) {
  for (const tilt of tilts) {
    const p = pitchAt(dist) + tilt;
    for (const turn of [0, 0.5, -0.5, 1, -1, 1.6, -1.6, 2.3, -2.3, Math.PI]) {
      const a = yaw + turn + Math.PI / 4, h = Math.cos(p) * dist, eye = { x: x + Math.sin(a) * h, y: 3 + Math.min(3, dist * 0.02) + Math.sin(p) * dist, z: z + Math.cos(a) * h };
      if (land.floor(eye.x / PLOT, eye.z / PLOT) + EYE > eye.y) continue;
      // Its next neighbour is asked about as well, hence the closer look, and
      // not only its middle has to be seen but something to each side of it.
      const clear = (k, side) => land.sees(eye, { x: x + Math.cos(a) * side, y: 3 + (top - 3) * k, z: z - Math.sin(a) * side }, { short: 0.05, step: 1 });
      if ([[0.35, 0], [0.6, 0], [0.8, 0], [0.6, 3], [0.6, -3]].every(([k, side]) => clear(k, side))) return { yaw: yaw + turn, tilt };
    }
  }
  return { yaw, tilt: tilts[tilts.length - 1] };
}

// hitBox is how far along a ray a box on the ground is met.
export function hitBox(o, d, b) {
  let near = 0, far = Infinity;
  for (const [p, v, lo, hi] of [[o.x, d.x, b.x0, b.x1], [o.z, d.z, b.z0, b.z1], [o.y, d.y, -5, b.top]]) {
    if (Math.abs(v) < 1e-9) { if (p < lo || p > hi) return Infinity; continue; }
    const a = (lo - p) / v, c = (hi - p) / v;
    near = Math.max(near, Math.min(a, c)); far = Math.min(far, Math.max(a, c));
  }
  return near <= far ? near : Infinity;
}
