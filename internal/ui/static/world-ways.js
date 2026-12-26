// The way from one place to another in the 3D world. Pure, and its own: the
// 2D map has straight streets and flat-ways.js to walk them.
//
// A connection is drawn as somebody would walk it: out of the house, along
// the streets, through the gates in the walls, and in the country by the
// roads. Nothing about a route is a fact of the resources -- a way is only how
// a line gets from one end to the other without crossing houses -- and the
// legend says so.
//
// The ground is cut into squares and each has a cost. A way is found square by
// square, in eight directions, and then pulled straight wherever that crosses
// nothing dearer, so that it follows a winding street as a walker does.

import { hash32 } from "./map-geo.js";
import { BLOCK, STREET, outOf } from "./world-layout.js";

const ROAD = 10, OPEN = 13, WILD = 17, HOUSE = 170, SEA = 255, BUILT = 80;
const MOST = 700000;                    // squares; past it they are twice as wide

export function buildWays(model) {
  const e = model.empire, pad = 5, x0 = Math.floor(e.x - pad), y0 = Math.floor(e.y - pad), wide = e.w + 2 * pad, high = e.h + 2 * pad;
  const CELL = (wide * high) / 0.25 > MOST ? ((wide * high) / 0.25 > MOST * 4 ? 1 : 0.7) : 0.5;
  const W = Math.ceil(wide / CELL), H = Math.ceil(high / CELL), cost = new Uint8Array(W * H).fill(WILD), zone = new Uint16Array(W * H), gate = new Uint8Array(W * H);
  const col = (x) => Math.floor((x - x0) / CELL), row = (y) => Math.floor((y - y0) / CELL);
  // fill paints a piece of a frame: every square whose middle is in it.
  const fill = (grid, f, x, y, w, h, v, more = 0) => {
    const a = x - more, b = y - more, c = x + w + more, d = y + h + more, p = [outOf(f, a, b), outOf(f, c, b), outOf(f, c, d), outOf(f, a, d)];
    const c0 = Math.max(0, col(Math.min(...p.map((q) => q.x)))), c1 = Math.min(W - 1, col(Math.max(...p.map((q) => q.x)))), r0 = Math.max(0, row(Math.min(...p.map((q) => q.y)))), r1 = Math.min(H - 1, row(Math.max(...p.map((q) => q.y))));
    for (let r = r0; r <= r1; r++) for (let k = c0; k <= c1; k++) {
      const dx = x0 + (k + 0.5) * CELL - f.x, dy = y0 + (r + 0.5) * CELL - f.y, u = dx * f.c + dy * f.s, t = dy * f.c - dx * f.s;
      if (u >= a && u < c && t >= b && t < d) grid[r * W + k] = v;
    }
  };
  const along = (pts, w, v) => { for (let i = 1; i < pts.length; i++) { const a = pts[i - 1], b = pts[i], d = Math.hypot(b.x - a.x, b.y - a.y), n = Math.ceil(d / (CELL * 0.5)); for (let k = 0; k <= n; k++) { const x = a.x + ((b.x - a.x) * k) / n, y = a.y + ((b.y - a.y) * k) / n, m = Math.max(0, Math.ceil(w / 2 / CELL - 0.5)); for (let r = -m; r <= m; r++) for (let c = -m; c <= m; c++) { const j = (row(y) + r) * W + col(x) + c; if (j >= 0 && j < cost.length && cost[j] !== SEA) cost[j] = v; } } } };

  for (let r = 0; r < H; r++) for (let k = 0; k < W; k++) if (model.coast.shore(x0 + (k + 0.5) * CELL, y0 + (r + 0.5) * CELL) > 0.1) cost[r * W + k] = SEA;
  const plain = (h) => fill(cost, h, -0.42, -0.42, 0.84, 0.84, BUILT);
  for (const c of e.children) {
    for (let r = Math.max(0, row(c.mid.y - c.radius * 1.5)); r < Math.min(H, row(c.mid.y + c.radius * 1.5)); r++) for (let k = Math.max(0, col(c.mid.x - c.radius * 1.5)); k < Math.min(W, col(c.mid.x + c.radius * 1.5)); k++) if (cost[r * W + k] === WILD && c.gap(x0 + (k + 0.5) * CELL, y0 + (r + 0.5) * CELL) < 1.6) cost[r * W + k] = OPEN;
    for (const h of c.fabric) plain(h);
  }
  for (const h of model.suburbs) plain(h);
  for (const r of model.roads) along(r.pts, r.w, ROAD);
  let walls = 0;
  const paint = (n) => {
    const f = n.frame;
    if (n.kind === "network") {
      fill(cost, f, n.x, n.y, n.w, n.h, ROAD, 0.7);
      // As thick as the walls are, so that no way cuts a corner of them.
      fill(zone, f, n.x - 0.25, n.y - 0.25, n.w + 0.5, n.h + 0.5, ++walls);
      fill(gate, f, n.x + n.gates.front, n.y + n.h - 1.2, 1, 2.4, 1);
      fill(gate, f, n.x + n.w - 1.2, n.y + n.gates.side, 2.4, 1, 1);
    } else if (n.kind !== "city" && !n.building) fill(cost, f, n.x, n.y, n.w, n.h, ROAD);
    else if (n.kind !== "city" && n.children.length) fill(cost, f, n.x, n.y, n.w, n.h, OPEN);
    if (n.zone === "shore") { fill(cost, f, n.x - 0.4, n.y - 1.6, n.w + 0.8, n.h + 1.8, OPEN); for (let i = 0; i <= 12; i++) { const p = n.pier.root, x = p.x + ((n.mid.x - p.x) * i) / 12, y = p.y + ((n.mid.y - p.y) * i) / 12, j = row(y) * W + col(x); if (cost[j] === SEA) cost[j] = OPEN; } }
    if (n.kind !== "city" && n.streets) {
      // Between the blocks is street; on them, houses and gardens.
      const m = n.margin, step = BLOCK + STREET;
      for (let i = 0; i < n.side; i += BLOCK) for (let j = 0; j < n.deep; j += BLOCK) fill(cost, f, n.x + m + (i / BLOCK) * step, n.y + m + (j / BLOCK) * step, Math.min(BLOCK, n.side - i), Math.min(BLOCK, n.deep - j), OPEN + 6);
    }
    if (n.kind !== "city") for (const h of n.fabric || []) fill(cost, f, n.x + (n.margin || 0) + h.x, n.y + (n.margin || 0) + h.y, 1, 1, BUILT);
    if (n.kind === "city") {
      for (const p of n.monuments) fill(cost, p.frame, -p.w / 2, -p.h / 2, p.w, p.h, p.kind === "augustaion" ? OPEN : HOUSE);
      for (const r of n.roads) along(r.pts, r.w * 0.6, ROAD);
      if (n.landmark) fill(cost, n.landmark.frame, -n.landmark.w / 2, -n.landmark.h / 2, n.landmark.w, n.landmark.h, HOUSE);
    }
    for (const c of n.children) paint(c);
    if (n.spot) fill(cost, f, n.spot.x, n.spot.y, 1, 1, HOUSE);
  };
  for (const c of e.children) paint(c);

  // One search at a time, so its tables are kept and stamped, not cleared.
  const N = W * H, best = new Float32Array(N), from = new Int32Array(N), stamp = new Uint32Array(N);
  let run = 0;
  const DX = [1, -1, 0, 0, 1, 1, -1, -1], DY = [0, 0, 1, -1, 1, -1, 1, -1];
  const cell = (x, y) => Math.min(H - 1, Math.max(0, row(y))) * W + Math.min(W - 1, Math.max(0, col(x)));
  const midOf = (i) => ({ x: x0 + ((i % W) + 0.5) * CELL, y: y0 + (Math.floor(i / W) + 0.5) * CELL });

  // doorOf is where a way to a place ends: the middle of a house, the gate of
  // walled land, the front edge of open land.
  const doorOf = (n) => {
    if (n.at) return { x: n.at.x, y: n.at.y, r: 0.72 };
    if (n.kind === "city") return { x: n.gate.x - n.gate.dx, y: n.gate.y - n.gate.dy, r: 1 };
    if (n.kind === "network") return { ...outOf(n.frame, n.x + n.gates.front + 0.5, n.y + n.h + 0.5), r: 0.6 };
    return { ...outOf(n.frame, n.x + n.w / 2, n.y + n.h - 0.15), r: 0.6 };
  };

  const heap = [];
  const push = (f, i) => { heap.push([f, i]); let k = heap.length - 1; while (k) { const p = (k - 1) >> 1; if (heap[p][0] <= heap[k][0]) break; [heap[p], heap[k]] = [heap[k], heap[p]]; k = p; } };
  const pop = () => { const top = heap[0], end = heap.pop(); if (heap.length) { heap[0] = end; let k = 0; for (;;) { let m = 2 * k + 1; if (m >= heap.length) break; if (m + 1 < heap.length && heap[m + 1][0] < heap[m][0]) m++; if (heap[k][0] <= heap[m][0]) break; [heap[m], heap[k]] = [heap[k], heap[m]]; k = m; } } return top; };
  // The squares of the two houses themselves are free to walk.
  const pays = (i, a, b) => { const p = midOf(i); return Math.hypot(p.x - a.x, p.y - a.y) < a.r || Math.hypot(p.x - b.x, p.y - b.y) < b.r ? ROAD : cost[i]; };
  function search(a, b) {
    heap.length = 0; run++;
    const s = cell(a.x, a.y), g = cell(b.x, b.y), gc = g % W, gr = (g - gc) / W;
    const left = (i) => { const c = Math.abs((i % W) - gc), r = Math.abs(Math.floor(i / W) - gr); return (Math.max(c, r) + 0.4142 * Math.min(c, r)) * ROAD; };
    best[s] = 0; from[s] = -1; stamp[s] = run; push(left(s), s);
    while (heap.length) {
      const [f, i] = pop();
      if (i === g) { const path = []; for (let k = i; k >= 0; k = from[k]) path.push(k); return path.reverse(); }
      if (f > best[i] + left(i) + 0.01) continue;     // reached cheaper since
      const c = i % W, r = (i - c) / W;
      for (let k = 0; k < 8; k++) {
        const nc = c + DX[k], nr = r + DY[k];
        if (nc < 0 || nr < 0 || nc >= W || nr >= H) continue;
        const to = nr * W + nc;
        if (!passes(i, to)) continue;
        // Not through the corner between two walls.
        if (k > 3 && (!passes(i, r * W + nc) || !passes(i, nr * W + c))) continue;
        const p = pays(to, a, b); if (p === SEA && to !== g) continue;
        const cheap = best[i] + p * (k > 3 ? 1.4142 : 1);
        if (stamp[to] === run && best[to] <= cheap + 1e-4) continue;
        stamp[to] = run; best[to] = cheap; from[to] = i; push(cheap + left(to), to);
      }
    }
    return null;
  }
  // A wall can be crossed only at a gate.
  const passes = (i, j) => zone[i] === zone[j] || (gate[i] && gate[j]);

  // straight asks what it costs to go from one square straight to another.
  const straight = (p, q, a, b) => {
    const d = Math.hypot(q.x - p.x, q.y - p.y), n = Math.max(1, Math.ceil(d / (CELL * 0.45))); let sum = 0, was = cell(p.x, p.y);
    for (let i = 1; i <= n; i++) { const k = cell(p.x + ((q.x - p.x) * i) / n, p.y + ((q.y - p.y) * i) / n); if (k !== was && !passes(was, k)) return Infinity; const c = pays(k, a, b); if (c === SEA) return Infinity; sum += c; was = k; }
    return (sum * d) / n / CELL;
  };
  function pull(cells, a, b) {
    const pts = cells.map(midOf), far = [0];
    for (let i = 1; i < pts.length; i++) far.push(far[i - 1] + (Math.hypot(pts[i].x - pts[i - 1].x, pts[i].y - pts[i - 1].y) * pays(cells[i], a, b)) / CELL);
    pts[0] = { x: a.x, y: a.y }; pts[pts.length - 1] = { x: b.x, y: b.y };
    const out = [pts[0]];
    for (let i = 0; i < pts.length - 1; ) {
      let to = i + 1;
      for (let j = Math.min(pts.length - 1, i + 60), step = 0; j > i + 1; j -= step < 12 ? 1 : 4, step++) if (straight(pts[i], pts[j], a, b) <= (far[j] - far[i]) * 1.03 + 6) { to = j; break; }
      out.push(pts[to]); i = to;
    }
    return out;
  }
  // Corners are rounded a little, and never into something.
  function round(line, a, b) {
    if (line.length < 3) return line;
    const out = [line[0]];
    for (let i = 1; i < line.length - 1; i++) {
      const [p, q, r] = [line[i - 1], line[i], line[i + 1]], cutAt = (s, o) => { const d = Math.hypot(o.x - s.x, o.y - s.y), k = Math.min(0.5, 0.45 / Math.max(d, 0.01)); return { x: s.x + (o.x - s.x) * k, y: s.y + (o.y - s.y) * k }; };
      const u = cutAt(q, p), v = cutAt(q, r), m = { x: (u.x + v.x + 2 * q.x) / 4, y: (u.y + v.y + 2 * q.y) / 4 };
      if (straight(u, v, a, b) < Infinity) out.push(u, m, v); else out.push(q);
    }
    out.push(line[line.length - 1]);
    return out;
  }

  const known = new Map();
  // wayFor returns the corners of the way, in plots. `may` is asked before a
  // new search: a map with thousands of lines finds them over several frames.
  function wayFor(aKey, bKey, may = () => true) {
    const id = aKey + "\n" + bKey;
    if (known.has(id)) return known.get(id);
    const a = model.nodes.get(aKey), b = model.nodes.get(bKey);
    if (!a || !b) return null;
    const back = known.get(bKey + "\n" + aKey);
    if (back) { const w = back.slice().reverse(); known.set(id, w); return w; }
    if (!may()) return undefined;
    const p = doorOf(a), q = doorOf(b), cells = search(p, q);
    const line = cells && cells.length > 1 ? round(pull(cells, p, q), p, q) : [{ x: p.x, y: p.y }, { x: q.x, y: q.y }];
    known.set(id, line);
    return line;
  }
  return { wayFor, doorOf, cell: CELL, costAt: (x, y) => cost[cell(x, y)], wallAt: (x, y) => zone[cell(x, y)] };
}

// lane moves a way a little to its side, so that two ways in one street run
// beside each other and not on top.
export function lane(points, n) {
  const o = [0.07, -0.07, 0.15, -0.15][n % 4];
  return points.map((p, i) => {
    if (!i || i === points.length - 1) return p;
    const a = points[i - 1], b = points[i + 1], d = Math.hypot(b.x - a.x, b.y - a.y) || 1;
    return { x: p.x - ((b.y - a.y) / d) * o, y: p.y + ((b.x - a.x) / d) * o };
  });
}
export const laneOf = (e) => hash32(e.from + e.to + e.kind);
