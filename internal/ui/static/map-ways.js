// The way from one place to another on the ground. Pure.
//
// A connection is drawn as somebody would walk it: out of the house, along
// the streets, through the gates in the walls. Nothing about a route is a
// fact of the resources -- a way is only how a line gets from one end to the
// other without crossing houses -- and the legend says so.
//
// The ground is cut into half plots, the width of a side street, and each has
// a cost: a paved street is cheap, open ground dearer, a house dearest. A wall
// can be crossed only at a gate.

import { project } from "./map-geo.js";
import { BLOCK, STREET } from "./map-layout.js";

const CELL = 0.5, ROAD = 10, OPEN = 12, WILD = 15, HOUSE = 160, SEA = 255, TURN = 14;
const BUILT = 70;                       // plain houses: gone round, if there is a way round

export function buildWays(model) {
  const e = model.empire, pad = 3;
  const x0 = Math.floor(e.x - pad), y0 = Math.floor(e.y - pad), out = model.quay + 1;
  const W = Math.ceil((out - x0) / CELL), H = Math.ceil((out - y0) / CELL);
  const cost = new Uint8Array(W * H).fill(WILD), zone = new Uint16Array(W * H), gate = new Uint8Array(W * H);
  const fill = (grid, x, y, w, h, v) => {
    const c0 = Math.max(0, Math.round((x - x0) / CELL)), c1 = Math.min(W, Math.round((x + w - x0) / CELL));
    const r0 = Math.max(0, Math.round((y - y0) / CELL)), r1 = Math.min(H, Math.round((y + h - y0) / CELL));
    for (let r = r0; r < r1; r++) if (c1 > c0) grid.fill(v, r * W + c0, r * W + c1);
  };
  fill(cost, 0, y0, out, H, SEA);
  fill(cost, x0, 0, W, out, SEA);
  if (model.grand) {
    for (const h of model.suburbs) fill(cost, h.x, h.y, 1, 1, BUILT);
    if (model.horn) fill(cost, model.horn.x - model.horn.half - 1.5, -model.horn.deep, 2 * model.horn.half + 3, model.horn.deep, SEA);
  }
  let walls = 0;
  const paint = (n) => {
    if (n.kind === "city") fill(cost, n.x, n.y, n.w, n.h, OPEN);
    else if (n.kind === "network") {
      fill(cost, n.x, n.y, n.w, n.h, ROAD);
      fill(zone, n.x, n.y, n.w, n.h, ++walls);
      fill(gate, n.x + n.gates.front, n.y + n.h - 1, 1, 2, 1);
      fill(gate, n.x + n.w - 1, n.y + n.gates.side, 2, 1, 1);
    } else if (!n.building) fill(cost, n.x, n.y, n.w, n.h, ROAD);
    else if (n.children.length) fill(cost, n.x, n.y, n.w, n.h, OPEN);
    if (n.zone === "shore") fill(cost, n.x - 1, n.y - 1, n.w + 1, n.h + 1, OPEN);
    if (n.streets) {
      // Between the blocks is street; on them, houses and gardens.
      const m = n.margin, step = BLOCK + STREET;
      for (let i = 0; i < n.side; i += BLOCK) for (let j = 0; j < n.side; j += BLOCK) {
        fill(cost, n.x + m + (i / BLOCK) * step, n.y + m + (j / BLOCK) * step, Math.min(BLOCK, n.side - i), Math.min(BLOCK, n.side - j), OPEN + 6);
      }
    }
    for (const h of (n.w && n.fabric) || []) fill(cost, n.x + (n.margin || 0) + h.x, n.y + (n.margin || 0) + h.y, 1, 1, BUILT);
    for (const p of n.monuments || []) fill(cost, p.x, p.y, p.w, p.h, p.kind === "valens" || p.kind === "augustaion" ? OPEN : HOUSE);
    if (n.avenue) fill(cost, n.avenue.x, n.avenue.y, n.avenue.w, n.avenue.h, ROAD);
    if (n.landmark) fill(cost, n.landmark.x, n.landmark.y, n.landmark.w, n.landmark.h, HOUSE);
    for (const c of n.children) paint(c);
    if (n.spot) fill(cost, n.spot.x, n.spot.y, 1, 1, HOUSE);
  };
  for (const c of e.children) paint(c);

  // One search at a time, so its tables are kept and stamped, not cleared.
  const N = W * H * 4, best = new Int32Array(N), from = new Int32Array(N), stamp = new Uint32Array(N);
  let run = 0;
  const DX = [1, -1, 0, 0], DY = [0, 0, 1, -1];
  const cell = (x, y) => [Math.min(W - 1, Math.max(0, Math.floor((x - x0) / CELL))), Math.min(H - 1, Math.max(0, Math.floor((y - y0) / CELL)))];

  // doorOf is where a way to a place ends: the middle of a house, the gate of
  // walled land, the front edge of open land.
  const doorOf = (n) => (n.spot ? { x: n.spot.x + 0.5, y: n.spot.y + 0.5, in: n.spot }
    : n.kind === "network" ? { x: n.x + n.gates.front + 0.5, y: n.y + n.h + 0.25 }
      : n.kind === "city" ? { x: n.gate.x + n.gate.dx * 0.3 - 0.4 * n.gate.dx, y: n.gate.y - 0.25 }
        : { x: n.x + Math.floor(n.w / 2), y: n.y + n.h - 0.25 });

  function search(a, b) {
    const heap = [];
    const push = (f, i) => { let k = heap.length; heap.push([f, i]); while (k) { const p = (k - 1) >> 1; if (heap[p][0] <= heap[k][0]) break; [heap[p], heap[k]] = [heap[k], heap[p]]; k = p; } };
    const pop = () => { const top = heap[0], last = heap.pop(); if (heap.length) { heap[0] = last; let k = 0; for (;;) { let c = 2 * k + 1; if (c >= heap.length) break; if (c + 1 < heap.length && heap[c + 1][0] < heap[c][0]) c++; if (heap[k][0] <= heap[c][0]) break; [heap[c], heap[k]] = [heap[k], heap[c]]; k = c; } } return top; };
    const own = (c, r, p) => p.in && Math.abs((c + 0.5) * CELL + x0 - p.x) < 0.5 && Math.abs((r + 0.5) * CELL + y0 - p.y) < 0.5;
    const [sc, sr] = cell(a.x, a.y), [gc, gr] = cell(b.x, b.y);
    run++;
    for (let d = 0; d < 4; d++) { const i = (sr * W + sc) * 4 + d; best[i] = 0; from[i] = -1; stamp[i] = run; push(0, i); }
    while (heap.length) {
      const [f, i] = pop(), d = i & 3, at = i >> 2, c = at % W, r = (at - c) / W;
      if (c === gc && r === gr) { const path = []; for (let k = i; k >= 0; k = from[k]) path.push(k >> 2); return path.reverse(); }
      const g = best[i];
      if (f > g + (Math.abs(c - gc) + Math.abs(r - gr)) * ROAD) continue; // reached cheaper since
      for (let k = 0; k < 4; k++) {
        const nc = c + DX[k], nr = r + DY[k];
        if (nc < 0 || nr < 0 || nc >= W || nr >= H) continue;
        const to = nr * W + nc;
        if (zone[to] !== zone[at] && !(gate[to] && gate[at])) continue;
        const ends = own(nc, nr, a) || own(nc, nr, b);
        if (cost[to] === SEA && !ends && !(nc === gc && nr === gr)) continue;
        const cheap = g + (ends ? ROAD : cost[to]) + (k === d ? 0 : TURN), j = to * 4 + k;
        if (stamp[j] === run && best[j] <= cheap) continue;
        stamp[j] = run; best[j] = cheap; from[j] = i;
        push(cheap + (Math.abs(nc - gc) + Math.abs(nr - gr)) * ROAD, j);
      }
    }
    return null;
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
    let line = [p, q];
    if (cells) {
      const pts = cells.map((i) => ({ x: ((i % W) + 0.5) * CELL + x0, y: (Math.floor(i / W) + 0.5) * CELL + y0 }));
      line = pts.filter((t, i) => i === 0 || i === pts.length - 1 ||
        (pts[i - 1].x === t.x) !== (t.x === pts[i + 1].x) || (pts[i - 1].y === t.y) !== (t.y === pts[i + 1].y));
    }
    line = line.map((t) => ({ x: t.x, y: t.y }));
    known.set(id, line);
    return line;
  }
  return { wayFor, doorOf, crosses: (x, y) => { const [c, r] = cell(x, y); return cost[r * W + c]; }, wallAt: (x, y) => { const [c, r] = cell(x, y); return zone[r * W + c]; } };
}

// lane moves a way a little to its side, so that two ways in one street run
// beside each other and not on top.
export function lane(points, n) {
  const o = [0.08, -0.08, 0.17, -0.17][n % 4];
  return points.map((p) => ({ x: p.x + o, y: p.y + o }));
}

// trace turns a way into world pixels and knows how long it is.
export function trace(points) {
  const p = points.map((t) => project(t.x, t.y)), far = [0];
  for (let i = 1; i < p.length; i++) far.push(far[i - 1] + Math.hypot(p[i].x - p[i - 1].x, p[i].y - p[i - 1].y));
  const length = far[far.length - 1];
  const at = (d) => {
    const w = Math.min(length, Math.max(0, d));
    let i = 1;
    while (i < p.length - 1 && far[i] < w) i++;
    if (p.length < 2) return { ...p[0], angle: 0 };
    const s = far[i] - far[i - 1], k = s ? (w - far[i - 1]) / s : 0;
    return { x: p[i - 1].x + (p[i].x - p[i - 1].x) * k, y: p[i - 1].y + (p[i].y - p[i - 1].y) * k, angle: Math.atan2(p[i].y - p[i - 1].y, p[i].x - p[i - 1].x) };
  };
  return { points: p, length, at };
}
