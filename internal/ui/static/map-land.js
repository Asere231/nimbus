// The ground the city stands on: its hills, the water round it, and how high
// everything on it is. Pure, and for every view.
//
// A plot is 24 metres, x goes to the east and the layout's y becomes z, with
// height on y.

import { hash32 } from "./map-geo.js";

export const PLOT = 24;
export const clamp = (v, a, b) => Math.min(b, Math.max(a, v));
export const smooth = (a, b, v) => { const k = clamp((v - a) / (b - a), 0, 1); return k * k * (3 - 2 * k); };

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
// coast itself is map-coast.js.
// Making the hills is half the work of a new model, and one resource more
// seldom changes them, so the last land is given again when all that shapes it
// is the same.
let last = null;
export function buildTerrain(model) {
  const e = model.empire, cities = e.children, { shore } = model.coast;
  const alone = e.children.flatMap((c) => c.children.filter((k) => k.zone === "beyond" && k.frame)).map((k) => ({ x: k.mid.x, y: k.mid.y, r: Math.hypot(k.w, k.h) / 2 + 0.5 }));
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
