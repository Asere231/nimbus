// The coast of the 3D world, as one winding line. Pure.
//
// The mainland is everything on one side of a line that comes in from the far
// left, passes before the cities of the left shore, runs up one bank of the
// Golden Horn and down the other, goes round the capital's point and on along
// the right shore. Across the Bosphorus lies Asia, and in the open sea to the
// right a few islands. Lengths are in plots; `shore` is how far out at sea a
// point is, and is negative on land.

import { hash32 } from "./map-geo.js";

const roll = (k, i) => hash32(k, i) / 2 ** 32;

// curve goes smoothly through a list of points, a step at a time.
export function curve(points, step = 1) {
  const out = [];
  for (let i = 0; i < points.length - 1; i++) {
    const [a, b, c, d] = [-1, 0, 1, 2].map((o) => points[Math.max(0, Math.min(points.length - 1, i + o))]);
    const n = Math.max(1, Math.ceil(Math.hypot(c.x - b.x, c.y - b.y) / step));
    for (let k = 0; k < n; k++) {
      const u = k / n, at = (p) => b[p] + 0.5 * u * (c[p] - a[p] + u * (2 * a[p] - 5 * b[p] + 4 * c[p] - d[p] + u * (3 * (b[p] - c[p]) + d[p] - a[p])));
      out.push({ x: at("x"), y: at("y") });
    }
  }
  out.push({ ...points[points.length - 1] });
  return out;
}

// beside is a line moved to one side of another by a width that may change.
export function beside(line, wide) {
  return line.map((p, i) => {
    const a = line[Math.max(0, i - 1)], b = line[Math.min(line.length - 1, i + 1)], d = Math.hypot(b.x - a.x, b.y - a.y) || 1, w = typeof wide === "function" ? wide(i / (line.length - 1)) : wide;
    return { x: p.x - ((b.y - a.y) / d) * w, y: p.y + ((b.x - a.x) / d) * w };
  });
}

// nearLine answers how far a point is from a line, and on which side. It keeps
// for each square of the ground the few pieces that can be the nearest.
export function nearLine(line, size = 12) {
  const n = line.length - 1, cells = new Map();
  const dx = new Float64Array(n), dy = new Float64Array(n), len = new Float64Array(n);
  for (let i = 0; i < n; i++) { dx[i] = line[i + 1].x - line[i].x; dy[i] = line[i + 1].y - line[i].y; len[i] = dx[i] ** 2 + dy[i] ** 2 || 1e-9; }
  const square = (i, x, y) => { const t = Math.min(1, Math.max(0, ((x - line[i].x) * dx[i] + (y - line[i].y) * dy[i]) / len[i])); return (line[i].x + dx[i] * t - x) ** 2 + (line[i].y + dy[i] * t - y) ** 2; };
  const listAt = (x, y) => {
    const ci = Math.floor(x / size), cj = Math.floor(y / size), id = ci * 65536 + cj;
    let list = cells.get(id);
    if (!list) {
      const mx = (ci + 0.5) * size, my = (cj + 0.5) * size, far = new Float64Array(n); let best = Infinity;
      for (let i = 0; i < n; i++) { far[i] = Math.sqrt(square(i, mx, my)); if (far[i] < best) best = far[i]; }
      list = []; for (let i = 0; i < n; i++) if (far[i] <= best + size * 1.4143) list.push(i);
      cells.set(id, list);
    }
    return list;
  };
  return (x, y) => {
    let best = Infinity, side = 1, lead = -1;
    for (const i of listAt(x, y)) {
      const ux = x - line[i].x, uy = y - line[i].y, t = Math.min(1, Math.max(0, (ux * dx[i] + uy * dy[i]) / len[i]));
      const ex = ux - dx[i] * t, ey = uy - dy[i] * t, d = ex * ex + ey * ey, cross = dx[i] * uy - dy[i] * ux;
      // At a corner two pieces are equally near, and the one that is seen
      // more from the side is the one that knows.
      const sure = Math.abs(cross) / Math.sqrt(len[i]);
      if (d < best - 1e-9 || (d < best + 1e-9 && sure > lead)) { best = d; side = cross > 0 ? 1 : -1; lead = sure; }
    }
    return side * Math.sqrt(best);
  };
}

const HORN = [5.4, 4.6, 4.2, 3.8, 3.1, 2.2, 1.1];   // half its width, from its mouth to its end

// buildCoast lays the line. Every city says with `front(theta)` where its own
// shore is, for an angle from -PI to PI with 0 straight ahead.
export function buildCoast({ capital, left, right }) {
  // Before there is any resource there is open country, and the sea.
  if (!capital && !left.length && !right.length) return { line: [], quays: new Map(), horn: null, main: null, shore: (x, y) => Math.max(x, y) - 20 + 4 * Math.sin((x - y) * 0.08) };
  const line = [], quays = new Map();
  const wander = (a, b, name, depth, many = Math.max(1, Math.round(Math.hypot(b.x - a.x, b.y - a.y) / 17))) => {
    const out = [], d = Math.hypot(b.x - a.x, b.y - a.y) || 1, nx = -(b.y - a.y) / d, ny = (b.x - a.x) / d;
    for (let i = 1; i <= many; i++) { const t = i / (many + 1), w = (roll(name, i) * 1.5 - 1) * depth * Math.sin(Math.PI * Math.min(1, t * 1.15)); out.push({ x: a.x + (b.x - a.x) * t + nx * w, y: a.y + (b.y - a.y) * t + ny * w }); }
    return out;
  };
  // Small headlands and coves, everywhere but along a quay.
  const add = (points, city = null, name = "", wild = 1) => {
    for (let i = 0; i < points.length; i++) {
      const p = points[i];
      if (!city && i && i < points.length - 1) { const a = points[i - 1], b = points[i + 1], d = Math.hypot(b.x - a.x, b.y - a.y) || 1, w = (Math.sin(i * 0.9) * 0.35 + Math.sin(i * 0.37 + 1) * 0.6 + (roll(name, i) - 0.5) * 0.5) * wild * Math.min(1, i / 4, (points.length - 1 - i) / 4); line.push({ x: p.x - ((b.y - a.y) / d) * w, y: p.y + ((b.x - a.x) / d) * w }); } else line.push({ x: p.x, y: p.y });
      if (city) { if (!quays.has(city)) quays.set(city, []); quays.get(city).push({ x: p.x, y: p.y, basin: Boolean(p.basin), rock: Boolean(p.rock) }); }
    }
  };
  const last = () => line[line.length - 1];
  const edge = (c, from, to) => c.front(from, to);

  const L = left.map((c) => edge(c, -1.2, 1.2)), R = right.map((c) => edge(c, -1.2, 1.2));
  const cape = capital ? edge(capital, capital.horn ? -1.95 : -1.5, 2.05) : [];
  const horn = capital && capital.horn ? hornOf(capital) : null;
  const first = L.length ? L[L.length - 1][0] : horn ? horn.far[0] : cape[0] || R[0][0];
  // Behind the cities the coast turns away to both sides. It once went straight
  // back, and the land ended as a strip in the haze.
  const start = { x: first.x - 330, y: first.y + 150 };
  let from = start;
  const reach = (to, name, depth, by = null) => { const all = curve([from, ...wander(from, by || to, name, depth), ...(by ? [by] : []), to], 1.4); add(all.slice(line.length ? 1 : 0, -1), null, name); };
  for (let i = L.length - 1; i >= 0; i--) { reach(L[i][0], "left" + i, 14); add(L[i], left[i]); from = last(); }
  // Galata is a headland: the coast comes round it to the mouth of the Horn, and
  // not over the Horn's own bank.
  if (horn) {
    const p = horn.far[0], q = horn.mid[0], d = Math.hypot(p.x - q.x, p.y - q.y) || 1;
    reach(p, "galata", 7, { x: p.x + ((p.x - q.x) / d) * 9, y: p.y + ((p.y - q.y) / d) * 9 });
    /* near its end the two banks are close, and coves would close it */ add(horn.far, null, "bank", 0.3); add(horn.near.slice(1), null, "near", 0.3); from = last(); add(curve([from, cape[0]], 1).slice(1, -1), null, "neck");
  } else if (cape.length) reach(cape[0], "cape", 9);
  if (cape.length) { add(cape, capital); from = last(); }
  for (let i = 0; i < R.length; i++) { reach(R[i][0], "right" + i, 14); add(R[i], right[i]); from = last(); }
  const end = { x: from.x + 150, y: from.y - 330 };
  add(curve([from, ...wander(from, end, "far right", 13), end], 1.6).slice(1), null, "end");
  // Out of sight the land goes on for ever.
  line.unshift({ x: line[0].x - 900, y: line[0].y + 300 }); line.push({ x: last().x + 300, y: last().y - 900 });

  const main = nearLine(line), base = capital || left[0] || right[0], f = base.frame, tip = base.a;
  // Asia comes near on the left, where the Bosphorus is, and falls back on the
  // right, where the open sea begins.
  const side = -base.b * 0.9, asia = (u, v) => tip + 46 + 8 * Math.sin(u * 0.045 + 1) + 4.5 * Math.sin(u * 0.13) + 2 * Math.sin(u * 0.31 + 2) + (u > 20 ? (u - 20) * 1.5 : 0) + (u < side ? (u - side) * 0.5 : 0) - v;
  const ISLES = [[74, tip + 26, 7.5], [93, tip + 41, 5.2], [66, tip + 50, 4]];
  const shore = (x, y) => {
    const dx = x - f.x, dy = y - f.y, u = dx * f.c + dy * f.s, v = -dx * f.s + dy * f.c;
    let s = Math.min(main(x, y), asia(u, v) * 0.72);
    for (const [a, b, r] of ISLES) { const d = Math.hypot(u - a, v - b); if (d < r + 60) { const t = Math.atan2(v - b, u - a); s = Math.min(s, d - r * (1 + 0.2 * Math.sin(3 * t + r) + 0.1 * Math.sin(7 * t))); } }
    return s;
  };
  return { line, shore, main, quays, horn, asia };
}

// hornOf is the Golden Horn: along the capital's left side and on into the
// land behind it, winding and growing narrower.
function hornOf(c) {
  const { a, b } = c, at = (t, o) => ({ x: (b * c.rim(t) + o) * Math.sin(t), y: (a * c.rim(t) + o) * Math.cos(t) });
  const mid = curve([at(-1.12, 7.2), at(-1.36, 6.2), at(-1.72, 5.9), at(-1.99, 6.6), { x: -b * 0.8 - 1, y: -a * 0.62 - 9 }, { x: -b * 0.98 - 3, y: -a * 0.8 - 20 }, { x: -b * 0.66 - 1, y: -a * 0.86 - 31 }, { x: -b * 0.86 - 2, y: -a * 0.9 - 42 }], 1.2);
  const half = (t) => { const k = t * (HORN.length - 1), i = Math.min(HORN.length - 2, Math.floor(k)); return HORN[i] + (HORN[i + 1] - HORN[i]) * (k - i); };
  const world = (p) => ({ x: c.frame.x + p.x * c.frame.c - p.y * c.frame.s, y: c.frame.y + p.x * c.frame.s + p.y * c.frame.c });
  const far = beside(mid, (t) => -half(t)), near = beside(mid, half);
  // Its near bank is the capital's own shore until the city is behind it.
  const from = near.findIndex((p) => p.y < -a * 0.42);
  return { mid: mid.map(world), far: far.map(world), near: near.slice(from).reverse().map(world), half };
}
