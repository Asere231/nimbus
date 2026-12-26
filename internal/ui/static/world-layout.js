// Where everything in the 3D world stands. Pure, and the 3D world's own: the
// 2D map is laid out by map-layout.js, which knows nothing of this one. Both
// start from the same model, so they never disagree on what there is.
//
// Lengths are in plots of 24 metres. The capital's middle is at 0,0 and its
// point looks towards the viewer. Nothing here is on one grid: every piece of
// land has a frame of its own -- a place and an angle -- and inside it things
// stand straight, as they did in a Roman quarter. `x`, `y`, `w`, `h` and
// `spot` of a node are in its frame; `mid`, `at` and `poly` are in the world.
//
// Which resources there are decides everything. Sizes grow in steps and each
// thing asks for places its own ID gives, so that one more of them moves as
// little as it can.

import { emptied } from "./map-layout.js";
import { hash32, placeSquares, project } from "./map-geo.js";
import { tableOf } from "./map-clouds.js";
import { groupOf } from "./map-kinds.js";
import { buildCoast, curve } from "./world-coast.js";
import { MARK_SIZE } from "./world-marks.js";

// Inside a quarter every house has a street round it, 14 metres wide, so that a
// resource and its name have room. The plain houses there are larger for it,
// and the quarter is as full as the rest of the city.
export const BLOCK = 1, STREET = 0.6;
const BETWEEN = 1.5;                    // the least ground between two quarters
const ROAD = 1;                         // and between two inside one network
export const lot = (p) => p + Math.floor(p / BLOCK) * STREET;
const MARGIN = { network: 1, district: 0.5, ward: 0.5, compound: 0.5 };
const CHURCH = { w: 12, h: 10 };
const APART = 52;                       // open country between two cities
const LEAST = { capital: 27, city: 13 }; // the smallest a city is, from its middle to its edge
export const FIELDS = 11;               // how far the last houses stand outside

const roll = (k, i = 0) => hash32(k, i) / 2 ** 32;
const isCompound = (n) => n.building && n.children.length > 0;

// ---- frames ----------------------------------------------------------------
export const frameAt = (x, y, a) => ({ x, y, a, c: Math.cos(a), s: Math.sin(a) });
export const outOf = (f, x, y) => ({ x: f.x + x * f.c - y * f.s, y: f.y + x * f.s + y * f.c });
export const into = (f, x, y) => { const dx = x - f.x, dy = y - f.y; return { x: dx * f.c + dy * f.s, y: dy * f.c - dx * f.s }; };
const inside = (f, x, y, a) => { const p = outOf(f, x, y); return frameAt(p.x, p.y, f.a + a); };
// A box is a frame at its middle and half its width and height.
const box = (x, y, a, hw, hh) => ({ ...frameAt(x, y, a), hw, hh, r: Math.hypot(hw, hh) });
const apart = (b, x, y) => { const p = into(b, x, y); return Math.hypot(Math.max(0, Math.abs(p.x) - b.hw), Math.max(0, Math.abs(p.y) - b.hh)); };
// meets says whether two boxes, turned any way, are nearer than a gap.
export function meets(a, b, gap = 0) {
  const dx = b.x - a.x, dy = b.y - a.y;
  if (dx * dx + dy * dy > (a.r + b.r + gap) ** 2) return false;
  for (const [p, q] of [[a, b], [b, a]]) for (const [ux, uy, half] of [[p.c, p.s, p.hw], [-p.s, p.c, p.hh]]) {
    const reach = half + q.hw * Math.abs(q.c * ux + q.s * uy) + q.hh * Math.abs(-q.s * ux + q.c * uy);
    if (Math.abs(dx * ux + dy * uy) > reach + gap) return false;
  }
  return true;
}

// ---- the whole -------------------------------------------------------------
export function layoutWorld(model) {
  const cities = model.empire.children;
  const front = ["azure", "aws", "gcp"].map((c) => cities.find((n) => n.cloud === c && !n.outlying)).find(Boolean) || cities[0];
  // A landmark is for the city on the point, and stands for that city.
  if (front && front.r && tableOf(front.cloud).LANDMARK) front.landmark = { key: "landmark", kind: tableOf(front.cloud).LANDMARK, ...CHURCH };
  // The other cities have one of their own, at its real size.
  for (const c of cities) { const t = tableOf(c.cloud).MARK; if (t && c.r) { const [w, h] = MARK_SIZE[t.kind]; c.mark = { key: "mark", kind: t.kind, w: w / 24 + 0.4, h: h / 24 + 0.5 }; } }
  const left = [], right = [];
  for (const c of cities) {
    if (c === front) continue;
    (c.cloud === "aws" ? right : c.cloud === "gcp" ? left : left.length <= right.length ? left : right).push(c);
  }
  for (const c of cities) { for (const k of c.children) measure(k); planCity(c, c === front); }

  // The capital on its point, and the others along the two shores behind it.
  if (front) stand(front, 0, 0, -Math.PI / 4);
  let far = front ? front.a : 0;
  left.forEach((c, i) => { const x = -(far + APART + c.b); stand(c, x, Math.max(20, front.b * 0.75) - c.a - i * 5, 0.14 - i * 0.05); far = -x + c.b; });
  far = front ? front.a : 0;
  right.forEach((c, i) => { const y = -(far + APART + c.b); stand(c, 16 - c.a - i * 5, y, -Math.PI / 2 - 0.16 + i * 0.05); far = -y + c.b; });
  const coast = model.coast = buildCoast({ capital: front ? Object.assign(front, { horn: Boolean(front.landmark) }) : null, left, right });

  for (const c of cities) onTheShore(c, coast);
  outInTheCountry(cities, coast);
  model.roads = countryRoads(front, left, right, coast);
  model.suburbs = suburbs(cities, model);

  const e = model.empire, all = [...model.nodes.values()].filter((n) => n.poly).flatMap((n) => n.poly);
  e.x = Math.min(-1, ...cities.flatMap((c) => c.poly.map((p) => p.x)), ...all.filter((_, i) => i % 4 === 0).map((p) => p.x).slice(0, 50000));
  e.y = Math.min(-1, ...cities.flatMap((c) => c.poly.map((p) => p.y)), ...all.filter((_, i) => i % 4 === 0).map((p) => p.y).slice(0, 50000));
  let mx = 1, my = 1; for (const p of all) { mx = Math.max(mx, p.x); my = Math.max(my, p.y); e.x = Math.min(e.x, p.x); e.y = Math.min(e.y, p.y); }
  e.w = mx - e.x; e.h = my - e.y;
  model.frame = frameOf(cities, 1);
  const pad = 2600;
  model.world = { x: model.frame.x - pad, y: model.frame.y - pad * 0.6, w: model.frame.w + 2 * pad, h: model.frame.h + 1.2 * pad };
  for (const c of cities) mend(c);
  return model;
}

// ---- inside one piece of land ----------------------------------------------
function measure(n) {
  for (const c of n.children) measure(c);
  if (n.building && !n.children.length) { n.w = n.h = 1; return; }
  const margin = n.margin = MARGIN[isCompound(n) ? "compound" : n.kind], spare = [];
  n.streets = !n.children.some((c) => !c.building);
  if (n.streets) {
    const items = n.children.slice();
    // A compound's owner stands in the middle of its parts.
    if (isCompound(n)) { n.seat = { key: n.key, w: 1, h: 1, centre: true }; items.push(n.seat); }
    const o = inOrder(items, spare);
    n.side = o ? o.side : placeSquares(items, n.building ? 1 : 2, { free: spare }); n.deep = o ? o.deep : n.side; // plots across, and from the front to the back
    n.w = Math.ceil(lot(n.side - 1) + 1 + 2 * margin); n.h = Math.ceil(lot(n.deep - 1) + 1 + 2 * margin);
    n.free = spare.map(([x, y]) => [lot(x), lot(y)]);
  } else {
    // Land in land: each piece has a road on its two front sides.
    const items = n.children.map((c) => ({ key: c.key, w: c.w + (c.building ? 0 : ROAD), h: c.h + (c.building ? 0 : ROAD), c }));
    pack(items, spare);
    for (const it of items) { it.c.px = it.px; it.c.py = it.py; }
    const reach = (at, size) => Math.max(2, ...items.map(({ c }) => c[at] + c[size])), w = reach("px", "w"), h = reach("py", "h");
    n.w = w + 2 * margin; n.h = h + 2 * margin;
    n.free = spare.filter(([x, y]) => x < w && y < h);
  }
  build(n);
  // Openings in the walls: the great gate in front and a small one beside.
  if (n.kind === "network") n.gates = { front: Math.floor(n.w / 2), side: Math.floor(n.h / 2) };
}

// ---- the order of the work ----
// Inside a quarter, from the front to the back: what lets people in, what
// works, what is kept or waits, and the offices that watch over it. The front
// is towards the sea, where a caller comes from and the viewer stands.
export const BANDS = ["entrance", "work", "stores", "offices"];
const BAND = { network: 0, compute: 1, data: 2, messaging: 2 };
export const bandOf = (n) => BAND[groupOf(n.kind)] ?? 3;

// inOrder gives each band whole rows of its own. The entrance and the work are
// counted from the front and the other two from the back, so that the rows
// nobody needs lie in the middle: a band can grow into them and nobody moves.
// Where in its rows a building stands comes from its ID, as everywhere. It
// answers null where all are of one band and there is no order to keep.
const FULL = 0.85;                      // of a band's rows, before it takes another
const SIDES = [2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 14, 17, 20];
const sideAt = (i) => SIDES[i] || Math.ceil(SIDES[SIDES.length - 1] * 1.2 ** (i - SIDES.length + 1));
// Yards among the houses stand in slots, so that one more leaves the others
// where they are. A slot is a multiple of three plots, and what is in it can
// grow a good deal before it needs a larger one. The ground of a band is cut
// into parts, always in the same order, and the ID of each thing names a
// place for it in the first part, one in the next and so on: it takes the first
// that is free. So a quarter grows by whole parts, and whoever has a place keeps it.
// Packed as tightly as they went, one more yard moved two thirds of its quarter
// (2026-12-26).
const SLOT = 3, WIDE = 12, HIGH = 6;
const slotOf = (w) => Math.ceil((w + STREET) / (BLOCK + STREET) / SLOT) * SLOT;
function inOrder(items, spare) {
  const bands = BANDS.map(() => []), seat = items.find((it) => it.centre);
  // One or two are packed among the houses: there is little to move, and slots
  // for them made a world of 1,000 resources a third larger, and slower to draw.
  if (!seat && items.filter((it) => it.w > 1).length > 2) return inSlots(items, spare);
  for (const it of items) if (it !== seat) bands[bandOf(it)].push(it);
  if (bands.filter((b) => b.length).length < 2) return null;
  for (const b of bands) b.sort((p, q) => q.w * q.h - p.w * p.h || hash32(p.key) - hash32(q.key) || (p.key < q.key ? -1 : 1));
  // It is as wide as it is deep. Where yards stand among the houses it may be
  // less or more so, if that leaves less of it empty. A yard itself is square,
  // for its owner stands in the middle.
  const square = Boolean(seat) || items.every((it) => it.w * it.h === 1);
  let best = null;
  for (let i = 0; !best || sideAt(i) * sideAt(i) * 0.6 < best.side * best.deep; i++) {
    const side = sideAt(i);
    for (let j = 0; sideAt(j) <= side * 1.7; j++) {
      const deep = sideAt(j);
      if (deep < side * 0.6 || (square && deep !== side) || (best && side * deep >= best.side * best.deep)) continue;
      const taken = placeBands(bands, side, deep, seat);
      if (taken) { best = { side, deep, taken, at: items.map((it) => [it.px, it.py]) }; break; }
    }
  }
  items.forEach((it, i) => { [it.px, it.py] = best.at[i]; });
  best.taken.forEach((t, k) => { if (!t) spare.push([k % best.side, Math.floor(k / best.side)]); });
  return best;
}
function inSlots(items, spare) {
  const bands = BANDS.map(() => []);
  for (const n of items) bands[bandOf(n)].push({ n, key: n.key, k: n.w > 1 ? slotOf(n.w) : 1 });
  const rows = bands.map(slots), all = bands.flat(), need = rows.reduce((a, b) => a + b, 0);
  const side = Math.ceil(Math.max(...all.map((it) => it.x + it.k)) / HIGH) * HIGH, deep = Math.ceil(Math.max(need, side / 2) / WIDE) * WIDE, taken = new Uint8Array(side * deep);
  for (const [i, list] of bands.entries()) {
    // The first two are counted from the front, and the others from the back.
    const from = i === 1 ? rows[0] : i === 2 ? rows[3] : 0;
    for (const { n, k, x, r } of list) {
      n.px = x; n.py = i < 2 ? deep - from - r - k : from + r;
      for (let v = n.py; v < n.py + k; v++) taken.fill(1, v * side + x, v * side + x + k);
    }
  }
  taken.forEach((t, k) => { if (!t) spare.push([k % side, Math.floor(k / side)]); });
  return { side, deep };
}
// slots gives each thing of a band its column and its row from the band's own
// end, and answers how many rows that takes.
function slots(list) {
  const taken = new Set(), yards = list.some((it) => it.k > 1); let deep = 0;
  list.sort((p, q) => q.k - p.k || hash32(p.key) - hash32(q.key) || (p.key < q.key ? -1 : 1));
  for (const it of list) {
    const { key, k } = it, w = Math.ceil(k / WIDE) * WIDE, h = yards ? Math.ceil(k / HIGH) * HIGH : 2, step = k > 1 && HIGH % k ? SLOT : k, across = Math.floor((w - k) / step) + 1, down = Math.floor((h - k) / step) + 1;
    const free = (x, r) => { for (let v = 0; v < k; v++) for (let u = 0; u < k; u++) if (taken.has((r + v) * 4096 + x + u)) return false; return true; };
    const parts = partsOf(w, h);
    for (let i = 0; ; i++) {
      const part = parts(), at = hash32(key, i) % (across * down), x = part[0] * w + (at % across) * step, r = part[1] * h + Math.floor(at / across) * step;
      if (!free(x, r)) continue;
      for (let v = 0; v < k; v++) for (let u = 0; u < k; u++) taken.add((r + v) * 4096 + x + u);
      it.x = x; it.r = r; deep = Math.max(deep, yards ? Math.ceil((r + k) / SLOT) * SLOT : r + 1); break;
    }
  }
  return deep;
}
// partsOf gives the parts of a band one after the other: another column or
// another row of them, whichever keeps it about as wide as it is deep.
function partsOf(w, h) {
  let c = 1, r = 1; const next = [[0, 0]];
  return () => {
    if (!next.length) {
      if (c * w <= r * h * 1.5) { for (let j = 0; j < r; j++) next.push([c, j]); c++; } else { for (let j = 0; j < c; j++) next.push([j, r]); r++; }
    }
    return next.shift();
  };
}
function placeBands(bands, side, deep, seat) {
  const taken = new Uint8Array(side * deep), middle = seat ? (side - 1) >> 1 : -1;
  // A yard's owner stands in the middle, and its row belongs to nobody else.
  const clear = () => { taken.fill(0); if (seat) { seat.px = seat.py = middle; taken[middle * side + middle] = 1; } };
  const rows = bands.map((b) => (b.length ? Math.max(b[0].h, Math.ceil(b.reduce((v, it) => v + it.w * it.h, 0) / (side < 4 ? side : side * FULL))) : 0));
  // Yards of several sizes leave gaps between them. A band that has no room for
  // one of its own takes another row, as long as there is one.
  while (rows.reduce((a, b) => a + b, 0) <= deep - Number(Boolean(seat)) && bands.every((b) => !b.length || b[0].w <= side)) {
    clear();
    const stuck = placeRows(bands, rows, side, deep, middle, taken);
    if (stuck < 0) return taken;
    rows[stuck]++;
  }
  return null;
}
// placeRows puts every band into its rows. It answers which band had no room,
// or -1.
function placeRows(bands, rows, side, deep, middle, taken) {
  // `line` is the rows from the front to the back. Each band has its own from the
  // side where it stays on, so that a new one is the last of them.
  const line = Array.from({ length: deep }, (_, y) => deep - 1 - y).filter((y) => y !== middle), n = line.length;
  const own = [line.slice(0, rows[0]), line.slice(rows[0], rows[0] + rows[1]), line.slice(n - rows[3] - rows[2], n - rows[3]).reverse(), line.slice(n - rows[3]).reverse()];
  for (const [k, list] of bands.entries()) {
    const mine = new Uint8Array(deep); for (const y of own[k]) mine[y] = 1;
    const full = (x, y) => x < 0 || x >= side || y < 0 || y >= deep || !mine[y] || taken[y * side + x] === 1;
    for (const it of list) {
      const free = (x, y) => { if (x + it.w > side) return false; for (let v = y; v < y + it.h; v++) for (let u = x; u < x + it.w; u++) if (full(u, v)) return false; return true; };
      // A yard goes where it leaves the fewest gaps: against the edge and the
      // yards that stand already.
      const touch = (x, y) => { if (it.w * it.h === 1) return 0; let t = 0; for (let v = y; v < y + it.h; v++) t += Number(full(x - 1, v)) + Number(full(x + it.w, v)); for (let u = x; u < x + it.w; u++) t += Number(full(u, y - 1)) + Number(full(u, y + it.h)); return t; };
      // Every plot of the band draws a lot for it, and it takes the best that is
      // free. So a new row or column takes a few from the others, and the rest
      // stay where they are.
      let best = -1, most = -1;
      for (const [i, y] of own[k].entries()) for (let x = 0; x < side; x++) {
        if (taken[y * side + x] || !free(x, y)) continue;
        const t = touch(x, y), lot = hash32(it.key, 1000 * (i + 1) + x);
        if (t > most || (t === most && lot > best)) { most = t; best = lot; it.px = x; it.py = y; }
      }
      if (best < 0) return k;
      for (let v = it.py; v < it.py + it.h; v++) taken.fill(1, v * side + it.px, v * side + it.px + it.w);
    }
  }
  return -1;
}

// build settles what stands on the ground nobody has: plain houses, wall to
// wall, and now and then a square. `dx` and `dy` push a house to its neighbour.
function build(n) {
  n.fabric = []; n.squares = [];
  for (const [x, y] of n.free || []) {
    const k = hash32(n.key + ":" + x + "," + y);
    if (k % 100 < (n.streets ? 5 : 8)) { n.squares.push([x, y, k >>> 8]); continue; }
    // With streets a house stands in the middle of its own plot, and without
    // them two stand together.
    const push = (v) => (n.streets ? 0 : v % 2 ? -0.075 : 0.075);
    n.fabric.push({ x, y, dx: push(x), dy: push(y), size: n.streets ? 1.38 : 0.85, k: k >>> 8 });
  }
}

// mend builds on the plots that a compound's place in the grid left over
// beside it, once it is known where each compound stands.
function mend(n) {
  for (const c of n.children) mend(c);
  if (!n.streets || (n.r && n.r.ghost)) return;
  const m = n.margin, had = [...n.fabric.map((f) => [f.x, f.y, 1, 1]), ...n.squares.map(([x, y]) => [x, y, 1, 1]), ...n.children.map((c) => [c.x - n.x - m, c.y - n.y - m, c.w, c.h])];
  if (n.seat) had.push([n.spot.x - n.x - m, n.spot.y - n.y - m, 1, 1]);
  for (let i = 0; i < n.side; i++) for (let j = 0; j < n.deep; j++) {
    const x = lot(i), y = lot(j);
    if (had.some(([a, b, w, h]) => a < x + 0.99 && x < a + w - 0.01 && b < y + 0.99 && y < b + h - 0.01)) continue;
    n.fabric.push({ x, y, dx: 0, dy: 0, size: 1.2, k: (hash32(n.key + ":mend" + x + "," + y) >>> 8) | 1 });
  }
}

// pack puts pieces of land as close together as they go, biggest first, each
// where the whole stays smallest.
function pack(items, spare) {
  if (items.length > 60) { placeSquares(items, 2, { tight: true, free: spare }); return; }
  const order = items.slice().sort((a, b) => b.w * b.h - a.w * a.h || (a.key < b.key ? -1 : 1)), done = [];
  let W = 0, H = 0;
  for (const it of order) {
    let best = null;
    for (const x of new Set([0, ...done.map((d) => d.px + d.w)])) for (const y of new Set([0, ...done.map((d) => d.py + d.h)])) {
      if (done.some((d) => x < d.px + d.w && d.px < x + it.w && y < d.py + d.h && d.py < y + it.h)) continue;
      const w = Math.max(W, x + it.w), h = Math.max(H, y + it.h), cost = [Math.max(w, h) + 0.4 * Math.min(w, h), x + y, x];
      if (!best || cost[0] < best.cost[0] || (cost[0] === best.cost[0] && (cost[1] < best.cost[1] || (cost[1] === best.cost[1] && cost[2] < best.cost[2])))) best = { x, y, w, h, cost };
    }
    it.px = best.x; it.py = best.y; W = best.w; H = best.h;
    done.push(it);
  }
  for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) if (!done.some((d) => x >= d.px && x < d.px + d.w && y >= d.py && y < d.py + d.h)) spare.push([x, y]);
}

// ---- a city ----------------------------------------------------------------
// It is a round, uneven place in a frame of its own, with the sea in front
// (+y) and the country behind. planCity finds the smallest size that holds
// everything, and grows it in steps so that one house more changes nothing.
const larger = (r) => (r < 60 ? r + 3 : Math.ceil(r * 1.08));
function planCity(n, first) {
  const zoned = (c) => c.zone, pieces = n.children.filter((c) => !zoned(c) && c.w > 1), singles = n.children.filter((c) => !zoned(c) && c.w === 1);
  const order = (list) => list.sort((a, b) => b.w * b.h - a.w * a.h || hash32(a.key) - hash32(b.key) || (a.key < b.key ? -1 : 1));
  order(pieces); order(singles);
  const area = pieces.reduce((s, p) => s + (p.w + 2 * BETWEEN) * (p.h + 2 * BETWEEN) * 1.1, first && n.landmark ? 520 : 90) + singles.length * 1.7;
  let r = n.landmark ? LEAST.capital : LEAST.city;
  while (Math.PI * r * r * 1.3 < area) r = larger(r);
  while (!tryCity(n, r, pieces, singles)) r = larger(r);
}

function tryCity(n, r, pieces, singles) {
  const big = Boolean(n.landmark), a = big ? r * 1.2 : r * 0.92, b = big ? r * 0.86 : r * 1.12, seed = n.cloud + (n.outlying ? "?" : "");
  const [h1, h2, h3] = [1, 2, 3].map((i) => roll(seed, i) * Math.PI * 2);
  // How far out the edge is, in every direction: 1 is the plain ellipse.
  const rim = (t) => 1 + 0.045 * Math.sin(3 * t + h1) + 0.03 * Math.sin(5 * t + h2) + 0.018 * Math.sin(9 * t + h3);
  const gapAt = (x, y) => { const u = x / b, v = y / a, d = Math.hypot(u, v); return d < 1e-6 ? -r : (d - rim(Math.atan2(u, v))) * Math.hypot(x, y) / d; };
  // Harbours are cut into the shore.
  const basins = (big ? [[1.02, 4.4], [-0.72, 2.9]] : [[seed === "aws" ? 0.5 : -0.5, 3]]).map(([t, k]) => ({ x: b * rim(t) * Math.sin(t), y: a * rim(t) * Math.cos(t), r: k }));
  const taken = [], roads = [], streetAt = (x, y) => 0.26 * Math.sin(x * 0.12 + h1) + 0.22 * Math.sin(y * 0.1 + h2) + (big ? 0.42 * (x / b) * Math.max(-0.4, y / a) * -1 : 0);

  // The great avenue, winding a little from the quay to the middle, and on to
  // the gate behind.
  const top = big ? -3 : 0, sway = big ? 2.1 : 1.3, bend = (y) => sway * Math.sin((y - top) * (big ? 0.125 : 0.24)) * Math.min(1, (y - top) / 4 + 0.1);
  const main = []; for (let y = top; y <= a + 0.9; y += 1) main.push({ x: bend(y), y });
  main.push({ x: bend(a + 1.1), y: a * rim(0) + 1.6 });
  const back = big ? curve([{ x: 6.9, y: -4.4 }, { x: 8.1, y: -8 }, { x: 7.6, y: -14 }, { x: 4, y: -20 }, { x: 1, y: -a - 1.5 }], 1) : curve([{ x: 0, y: 0 }, { x: -0.8, y: -a * 0.5 }, { x: 0.4, y: -a - 1.5 }], 1);
  roads.push({ pts: main, w: big ? 1 : 0.7, grand: big }, { pts: back, w: 0.55 });
  n.monuments = [];
  const add = (kind, x, y, w, h, turn = 0, room = 0) => { n.monuments.push({ kind, x, y, w, h, turn }); taken.push(box(x, y, turn, w / 2 + room, h / 2 + room)); };
  if (big) {
    taken.push(box(0, -10.4, 0, CHURCH.w / 2 + 0.6, CHURCH.h / 2 + 0.6));
    add("augustaion", 0, -4.1, 13, 2); add("arena", 8.6, 4.6, 6, 13, -0.1); add("terraces", -7.6, 1, 6, 6, 0.1); add("cisterna", -7.8, 7.4, 6, 3, -0.06);
    for (let i = 0, y = 12.2; y + 3.4 < a; i++, y += 13.5) add(i % 2 ? "tauri" : "constantine", bend(y), y, 5, 5, Math.atan(-(bend(y + 1) - bend(y - 1)) / 2));
    // The aqueduct comes over the hills and ends behind the race course.
    const line = curve([{ x: b + 9, y: -a - 14 }, { x: b * 0.8, y: -a * 0.86 }, { x: 14.6, y: -13.5 }, { x: 12.6, y: -5.2 }], 1);
    n.aqueduct = line; for (const p of line) taken.push(box(p.x, p.y, 0, 0.5, 0.5));
  }
  // Beside the avenue, on the side it does not lean to, facing the sea.
  if (!big && n.mark) add(n.mark.kind, -1.7 - n.mark.w / 2, 1.2 + n.mark.h / 2, n.mark.w, n.mark.h, 0, 0.25);
  const byRoad = (x, y) => roads.some((s) => s.pts.some((p, i) => i && Math.abs(p.x - x) < 3 && Math.abs(p.y - y) < 3 && Math.hypot(p.x - x, p.y - y) < s.w / 2 + 0.62));
  const blocks = (q, gap) => taken.some((t) => meets(q, t, gap)) || roads.some((s) => s.pts.some((p) => (p.x - q.x) ** 2 + (p.y - q.y) ** 2 < (q.r + 2) ** 2 && apart(q, p.x, p.y) < s.w / 2 + 0.55));
  const wet = (x, y, room) => basins.some((k) => Math.hypot(k.x - x, k.y - y) < k.r + room);

  // Every piece of land goes to the first place that is free, from the middle
  // outwards, and lies as the streets there do.
  const from = { x: 0, y: big ? a * 0.3 : 0 }, many = Math.ceil((a * b * Math.PI) / 1.5), places = new Map();
  for (const p of pieces) {
    const hw = p.w / 2, hh = p.h / 2, size = p.w + "x" + p.h;
    let found = false;
    for (let i = places.get(size) || 0; i < many * 2 && !found; i++) {
      const d = Math.sqrt(i * 0.48) * 1.0, t = i * 2.39996, x = from.x + Math.cos(t) * d, y = from.y + Math.sin(t) * d;
      if (gapAt(x, y) > -1) continue;
      const q = box(x, y, streetAt(x, y), hw, hh);
      let ok = true;
      for (const [u, v] of [[-1, -1], [1, -1], [1, 1], [-1, 1], [0, 1], [1, 0], [0, -1], [-1, 0]]) { const c = outOf(q, u * hw, v * hh); if (gapAt(c.x, c.y) > -1.1 || wet(c.x, c.y, 1.1)) { ok = false; break; } }
      if (!ok || wet(x, y, q.r * 0.8 + 1) || blocks(q, BETWEEN)) continue;
      p.local = [x, y, q.a]; taken.push(q); places.set(size, i + 1); found = true;
    }
    if (!found) return false;
  }

  // The streets between them. The ground is divided among parishes, each with
  // a lie of its own, and the rows of houses in each bend a little.
  const cells = new Map(), cellOf = (x, y) => Math.floor(x / 4) * 4096 + Math.floor(y / 4);
  for (const t of taken) for (let i = Math.floor((t.x - t.r - 1) / 4); i <= Math.floor((t.x + t.r + 1) / 4); i++) for (let j = Math.floor((t.y - t.r - 1) / 4); j <= Math.floor((t.y + t.r + 1) / 4); j++) { const k = i * 4096 + j; if (!cells.has(k)) cells.set(k, []); cells.get(k).push(t); }
  const free = (x, y, room) => !(cells.get(cellOf(x, y)) || []).some((t) => apart(t, x, y) < room) && !wet(x, y, room + 0.7) && !byRoad(x, y);
  const lots = parishes({ a: a + FIELDS + 2, b: b + FIELDS + 2, seed, streetAt }).filter((s) => { s.gap = gapAt(s.x, s.y); return s.gap < FIELDS && free(s.x, s.y, 0.66); });
  const town = lots.filter((s) => s.gap < -0.15), rooms = town.filter((s) => s.gap < -1.4);
  if (rooms.length * 0.72 < singles.length) return false;
  // A building with no land of its own takes the plot of a plain house: the
  // one nearest to where its ID points.
  const grid = new Map(); rooms.forEach((s) => { const k = cellOf(s.x, s.y); if (!grid.has(k)) grid.set(k, []); grid.get(k).push(s); });
  for (const p of singles) {
    let best = null;
    for (let i = 0; i < 40 && !best; i++) {
      const t = roll(p.key, 2 * i + 1) * Math.PI * 2, d = Math.sqrt(roll(p.key, 2 * i + 2)), x = Math.sin(t) * d * b, y = Math.cos(t) * d * a;
      let near = 2.2;
      for (const s of grid.get(cellOf(x, y)) || []) { const far = Math.hypot(s.x - x, s.y - y); if (!s.used && far < near) { near = far; best = s; } }
    }
    best = best || rooms.find((s) => !s.used);
    best.used = true; p.local = [best.x, best.y, best.turn];
  }
  infill(lots, { a, b, taken, roads, basins, gapAt, streetAt, seed });
  Object.assign(n, { a, b, radius: r, rim, gapAt, basins, roads, lots: lots.filter((s) => !s.used), avenue: { pts: main, w: big ? 1 : 0.7 }, street: roads });
  return true;
}

// parishes are the plots of plain houses, in rows two deep, over an ellipse.
function parishes({ a, b, seed, streetAt }) {
  const STEP = 13.5, seeds = [], out = [];
  for (let j = -Math.ceil(a / STEP) - 1; j <= Math.ceil(a / STEP) + 1; j++) for (let i = -Math.ceil(b / STEP) - 1; i <= Math.ceil(b / STEP) + 1; i++) {
    const k = seed + "~" + i + "," + j, x = (i + (j % 2 ? 0.5 : 0) + (roll(k, 1) - 0.5) * 0.7) * STEP, y = (j + (roll(k, 2) - 0.5) * 0.7) * STEP * 0.92;
    seeds.push({ x, y, k, turn: streetAt(x, y) + (roll(k, 3) - 0.5) * 0.9, bow: (roll(k, 4) < 0.5 ? -1 : 1) / (70 + 90 * roll(k, 5)) });
  }
  const at = (i) => i + Math.floor(i / 2) * 0.3 + Math.floor(i / 8) * 0.42;
  for (const s of seeds) {
    const c = Math.cos(s.turn), z = Math.sin(s.turn), near = seeds.filter((o) => o !== s && Math.hypot(o.x - s.x, o.y - s.y) < STEP * 3);
    for (let j = -10; j <= 10; j++) for (let i = -10; i <= 10; i++) {
      const u = at(i), v = at(j), R = 1 / s.bow - v, t = u * s.bow, lx = Math.sin(t) * R, ly = 1 / s.bow - Math.cos(t) * R, x = s.x + lx * c - ly * z, y = s.y + lx * z + ly * c;
      if ((x / b) ** 2 + (y / a) ** 2 > 1.1) continue;
      const mine = Math.hypot(x - s.x, y - s.y);
      if (near.some((o) => Math.hypot(x - o.x, y - o.y) < mine + 0.9)) continue;
      const k = hash32(s.k, (i + 20) * 64 + j + 20), fit = 1 - v * s.bow;
      out.push({ x, y, turn: s.turn + t + (((j % 2) + 2) % 2 ? 0 : Math.PI), size: Math.min(1.03, 0.985 * Math.min(1, fit)), k });
    }
  }
  return out;
}

// infill builds on the corners that are left where two parishes meet, or
// beside a wall. The ground is cut into small squares, each knows how far the
// nearest thing is, to a few hundredths, and wherever that is more than a
// street a smaller house goes in.
const GRAIN = 0.25;
function infill(lots, { a, b, taken, roads, basins, gapAt, streetAt, seed }) {
  const x0 = -b * 1.15, y0 = -a * 1.15, W = Math.ceil((b * 2.3) / GRAIN), H = Math.ceil((a * 2.3) / GRAIN), far = new Float32Array(W * H).fill(9);
  const mark = (f, hw, hh) => {
    const rx = hw * Math.abs(f.c) + hh * Math.abs(f.s), ry = hw * Math.abs(f.s) + hh * Math.abs(f.c);
    for (let j = Math.max(0, Math.floor((f.y - ry - y0) / GRAIN)); j <= Math.min(H - 1, Math.ceil((f.y + ry - y0) / GRAIN)); j++) for (let i = Math.max(0, Math.floor((f.x - rx - x0) / GRAIN)); i <= Math.min(W - 1, Math.ceil((f.x + rx - x0) / GRAIN)); i++) { const p = into(f, x0 + (i + 0.5) * GRAIN, y0 + (j + 0.5) * GRAIN); if (Math.abs(p.x) <= hw + 0.1 && Math.abs(p.y) <= hh + 0.1) far[j * W + i] = 0; }
  };
  for (const h of lots) mark(frameAt(h.x, h.y, h.turn), 0.5, 0.5);
  for (const t of taken) mark(t, t.hw, t.hh);
  for (const k of basins) mark(frameAt(k.x, k.y, 0), k.r + 0.6, k.r + 0.6);
  for (const s of roads) for (const p of s.pts) mark(frameAt(p.x, p.y, 0), s.w / 2 + 0.2, s.w / 2 + 0.2);
  // Two sweeps give every square its distance.
  const D = GRAIN, Q = GRAIN * 1.4142, see = (i, j, k, d) => { if (i >= 0 && j >= 0 && i < W && j < H && far[j * W + i] + d < far[k]) far[k] = far[j * W + i] + d; };
  for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) { const k = j * W + i; see(i - 1, j, k, D); see(i, j - 1, k, D); see(i - 1, j - 1, k, Q); see(i + 1, j - 1, k, Q); }
  for (let j = H - 1; j >= 0; j--) for (let i = W - 1; i >= 0; i--) { const k = j * W + i; see(i + 1, j, k, D); see(i, j + 1, k, D); see(i + 1, j + 1, k, Q); see(i - 1, j + 1, k, Q); }
  const added = new Map(), cell = (x, y) => Math.floor(x) * 8192 + Math.floor(y);
  for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) {
    const d = far[j * W + i]; if (d < 0.5) continue;
    const x = x0 + (i + 0.5) * GRAIN, y = y0 + (j + 0.5) * GRAIN, gap = gapAt(x, y); if (gap > -0.55) continue;
    const size = Math.min(1, Math.max(0.56, (d - 0.16) * 1.6)); let near = false;
    for (let u = -1; u <= 1 && !near; u++) for (let v = -1; v <= 1 && !near; v++) near = (added.get(cell(x + u, y + v)) || []).some((o) => Math.hypot(o.x - x, o.y - y) < (o.size + size) * 0.62 + 0.04);
    if (near) continue;
    const h = { x, y, turn: streetAt(x, y), size, gap, small: true, k: hash32(seed + "fill", j * 8192 + i) };
    // Never a square: there is no room for one.
    if (h.k % 100 < 6) h.k += 6;
    const c = cell(x, y); if (!added.has(c)) added.set(c, []); added.get(c).push(h); lots.push(h);
  }
}

// ---- putting it down -------------------------------------------------------
// stand puts a planned city at its place in the world.
function stand(n, x, y, turn) {
  const f = n.frame = frameAt(x, y, turn);
  n.x = -n.b; n.y = -n.a; n.w = 2 * n.b; n.h = 2 * n.a; n.mid = { x, y };
  const edge = (t, o = 0) => { const k = n.rim(t); return outOf(f, (n.b * k + o) * Math.sin(t), (n.a * k + o) * Math.cos(t)); };
  n.poly = Array.from({ length: 48 }, (_, i) => edge((i / 48) * Math.PI * 2));
  n.gap = (px, py) => { const p = into(f, px, py); return n.gapAt(p.x, p.y); };
  const line = (pts) => pts.map((p) => outOf(f, p.x, p.y));
  for (const r of n.roads) r.pts = line(r.pts);
  n.avenue = { ...n.avenue, pts: n.roads[0].pts };
  if (n.aqueduct) n.aqueduct = line(n.aqueduct);
  for (const b of n.basins) Object.assign(b, outOf(f, b.x, b.y));
  for (const m of n.monuments) { m.frame = inside(f, m.x, m.y, m.turn); m.mid = { x: m.frame.x, y: m.frame.y }; }
  if (n.landmark) { n.landmark.frame = inside(f, 0, -10.4, 0); n.landmark.mid = { x: n.landmark.frame.x, y: n.landmark.frame.y }; }
  n.fabric = []; n.squares = []; n.outer = [];
  for (const s of n.lots) {
    const p = { ...inside(f, s.x, s.y, s.turn), size: s.size, k: s.k, gap: s.gap };
    if (s.gap > -0.15) n.outer.push(p); else if (s.k % 100 < 6) n.squares.push(p); else n.fabric.push(p);
  }
  for (const c of n.children) if (c.local) settle(c, inside(f, ...c.local));
  // The shore, from one end of the quays to the other, with the harbours cut
  // into it. How far out it is changes from place to place.
  n.front = (from, to) => {
    const many = Math.ceil((Math.max(n.a, n.b) * (to - from)) / 0.85), pts = [];
    for (let i = 0; i <= many; i++) {
      const t = from + ((to - from) * i) / many, far = Math.abs(t) > 1.25 ? (Math.abs(t) - 1.25) * 3 : 0;
      const wide = 1.75 + 0.5 * Math.sin(t * 7 + n.radius) + 0.3 * Math.sin(t * 17) + far * (0.6 + 0.4 * Math.sin(t * 11));
      pts.push({ ...edge(t, wide), rock: Math.abs(t) > 1.62 });
    }
    for (const b of n.basins) cut(pts, b);
    return pts;
  };
  const g = n.avenue.pts[n.avenue.pts.length - 1], out = outOf({ ...f, x: 0, y: 0 }, 0, 1);
  n.gate = { x: g.x, y: g.y, dx: out.x, dy: out.y };
}

// cut takes a round bite out of a shore.
function cut(pts, b) {
  const i = pts.findIndex((p) => Math.hypot(p.x - b.x, p.y - b.y) < b.r); if (i < 1) return;
  let j = i; while (j < pts.length - 1 && Math.hypot(pts[j].x - b.x, pts[j].y - b.y) < b.r) j++;
  const a0 = Math.atan2(pts[i - 1].y - b.y, pts[i - 1].x - b.x); let a1 = Math.atan2(pts[j].y - b.y, pts[j].x - b.x);
  // Round by the land, which lies on the right of whoever follows the shore.
  while (a1 < a0) a1 += Math.PI * 2;
  const many = Math.ceil(((a1 - a0) * b.r) / 0.8), arc = [];
  for (let k = 0; k <= many; k++) { const t = a0 + ((a1 - a0) * k) / many; arc.push({ x: b.x + Math.cos(t) * b.r, y: b.y + Math.sin(t) * b.r, basin: true }); }
  // Two moles reach out from its ends and leave a way in between them.
  const open = Math.PI * 2 - (a1 - a0), reach = Math.max(0.2, open * 0.5 - 0.9 / b.r);
  b.moles = [1, -1].map((s) => Array.from({ length: 9 }, (_, k) => { const t = s > 0 ? a0 - (reach * k) / 8 : a1 + (reach * k) / 8; return { x: b.x + Math.cos(t) * (b.r + 0.35 * Math.sin((k / 8) * Math.PI)), y: b.y + Math.sin(t) * (b.r + 0.35 * Math.sin((k / 8) * Math.PI)) }; }));
  pts.splice(i, j - i, ...arc);
}

// settle gives a piece of land and all in it one frame, with its middle at
// the frame's own.
export function settle(n, f) {
  const visit = (k, x, y) => {
    k.x = x; k.y = y; k.frame = f;
    const m = k.margin || 0, at = k.streets ? lot : (p) => p;
    if (k.seat) k.spot = { x: x + m + lot(k.seat.px), y: y + m + lot(k.seat.py) }; else if (k.building) k.spot = { x, y };
    if (k.spot) k.at = outOf(f, k.spot.x + 0.5, k.spot.y + 0.5);
    k.mid = outOf(f, x + k.w / 2, y + k.h / 2);
    k.poly = [[0, 0], [1, 0], [1, 1], [0, 1]].map(([a, b]) => outOf(f, x + a * k.w, y + b * k.h));
    for (const c of k.children) visit(c, x + m + at(c.px), y + m + at(c.py));
  };
  visit(n, -n.w / 2, -n.h / 2);
}

// onTheShore lines a city's harbours up along its quays, each on a pier of its
// own that looks out to sea.
function onTheShore(n, coast) {
  const line = coast.quays.get(n) || [], items = n.children.filter((c) => c.zone === "shore").sort((a, b) => (a.key < b.key ? -1 : 1));
  n.quay = quayOf(line, n);
  if (!items.length) return;
  const wide = Math.max(...items.map((c) => c.w)) + 0.7, slots = [], used = [];
  let run = wide;
  for (let i = 1; i < n.quay.length - 1; i++) {
    const p = n.quay[i], d = Math.hypot(p.x - n.quay[i - 1].x, p.y - n.quay[i - 1].y); run += d;
    if (p.basin || p.rock || run < wide || Math.hypot(p.x - n.gate.x, p.y - n.gate.y) < 2.2 || n.basins.some((b) => Math.hypot(p.x - b.x, p.y - b.y) < b.r + 1.6)) continue;
    slots.push(p); run = 0;
  }
  if (!slots.length) slots.push({ x: n.gate.x, y: n.gate.y, nx: n.gate.dx, ny: n.gate.dy });
  for (const c of items) {
    const start = Math.floor(roll(c.key) * slots.length);
    for (let i = 0; ; i++) {
      const s = slots[(start + i) % slots.length], row = Math.floor(i / slots.length), off = c.h / 2 + 0.3 + row * (wide + 0.2);
      const f = frameAt(s.x + s.nx * off, s.y + s.ny * off, Math.atan2(-s.nx, s.ny)), q = { ...f, hw: c.w / 2, hh: c.h / 2, r: Math.hypot(c.w, c.h) / 2 };
      if (used.some((o) => meets(q, o, 0.3)) || (row < 6 && coast.shore(f.x, f.y) < 0.2)) { if (i < slots.length * 40) continue; }
      used.push(q); settle(c, f); c.pier = { root: { x: s.x, y: s.y }, off }; break;
    }
  }
}
// quayOf is the shore with the way out to sea at every point.
function quayOf(line, n) {
  return line.map((p, i) => {
    const a = line[Math.max(0, i - 2)], b = line[Math.min(line.length - 1, i + 2)], d = Math.hypot(b.x - a.x, b.y - a.y) || 1;
    return { ...p, nx: -(b.y - a.y) / d, ny: (b.x - a.x) / d, city: n };
  });
}

// What lies beyond the walls -- an office, an inn, another network's end --
// stands in the country behind its own city.
function outInTheCountry(cities, coast) {
  const done = [];
  for (const n of cities) for (const c of n.children.filter((k) => k.zone === "beyond").sort((a, b) => (a.key < b.key ? -1 : 1))) {
    for (let i = 0; ; i++) {
      const t = Math.PI + (roll(c.key, 10 + i) - 0.5) * 2.4, far = 13 + roll(c.key, 500 + i) * 15 + i * 0.35, k = n.rim(t), p = outOf(n.frame, (n.b * k + far) * Math.sin(t), (n.a * k + far) * Math.cos(t));
      const q = { ...frameAt(p.x, p.y, roll(c.key, 3) * 1.4 - 0.7 + n.frame.a), hw: c.w / 2, hh: c.h / 2, r: Math.hypot(c.w, c.h) / 2 };
      if (i < 400 && (coast.shore(p.x, p.y) > -q.r - 2.5 || cities.some((o) => o.gap(p.x, p.y) < q.r + 9) || done.some((o) => meets(q, o, 3)) || cities.some((o) => (o.aqueduct || []).some((v) => Math.hypot(v.x - p.x, v.y - p.y) < q.r + 2.5)))) continue;
      done.push(q); settle(c, frameAt(q.x, q.y, q.a)); break;
    }
  }
}

// Country roads are scenery: they lead from city to city round the head of the
// Golden Horn, and past what stands outside. They are nobody's connection.
function countryRoads(front, left, right, coast) {
  const out = [], behind = (n, d) => outOf(n.frame, 0, -n.a - d), dry = (p) => { for (let i = 0; i < 30 && coast.shore(p.x, p.y) > -3; i++) p = { x: p.x - 1.2, y: p.y - 1.2 }; return p; };
  const join = (stops, name) => {
    const pts = [stops[0]];
    for (let k = 1; k < stops.length; k++) {
      const a = stops[k - 1], b = stops[k], d = Math.hypot(b.x - a.x, b.y - a.y), many = Math.max(1, Math.round(d / 14));
      for (let i = 1; i < many; i++) { const t = i / many, w = (roll(name + k, i) - 0.5) * 7; pts.push(dry({ x: a.x + (b.x - a.x) * t - ((b.y - a.y) / d) * w, y: a.y + (b.y - a.y) * t + ((b.x - a.x) / d) * w })); }
      pts.push(b);
    }
    out.push({ pts: curve(pts, 1.2), w: 0.42 });
  };
  for (const [side, list] of [["left", left], ["right", right]]) {
    let from = front;
    list.forEach((c, i) => {
      if (from) {
        const a = behind(from, 1.4), b = behind(c, 1.4);
        // Round the Horn, whose end is behind the capital.
        const round = side === "left" && from === front && coast.horn ? [behind(front, 22), outOf(front.frame, -front.b * 0.25, -front.a * 0.9 - 50), outOf(front.frame, -front.b - 12, -front.a - 50)] : [];
        join([a, ...round, b], side + i);
      }
      from = c;
    });
  }
  const near = out.flatMap((r) => r.pts);
  for (const n of [front, ...left, ...right]) if (n) {
    near.push(behind(n, 1.4));
    for (const c of n.children) if (c.zone === "beyond") {
      // It ends at the door, on the side its front is, and comes from the
      // nearest road that can be reached without a boat.
      const door = outOf(c.frame, 0, c.h / 2 + 0.35), dist = (p) => Math.hypot(p.x - door.x, p.y - door.y);
      const dryAll = (p) => { for (let i = 1; i < 24; i++) if (coast.shore(p.x + ((door.x - p.x) * i) / 24, p.y + ((door.y - p.y) * i) / 24) > -0.8) return false; return true; };
      const list = near.slice().sort((p, q) => dist(p) - dist(q)), best = list.find((p, i) => i % 5 === 0 && dryAll(p)) || list[0];
      join([best, door], c.key); near.push(...out[out.length - 1].pts.slice(2));
    }
  }
  return out;
}

// suburbs lie before each city and thin out into the fields.
function suburbs(cities, model) {
  const out = [], { shore } = model.coast, beyond = cities.flatMap((c) => c.children.filter((k) => k.zone === "beyond")).map((c) => ({ ...c.frame, hw: c.w / 2, hh: c.h / 2 }));
  const road = new Set(); for (const r of model.roads) for (const p of r.pts) for (const a of [-0.6, 0, 0.6]) for (const b of [-0.6, 0, 0.6]) road.add(Math.floor(p.x + a) + "," + Math.floor(p.y + b));
  for (const c of cities) {
    for (const s of c.outer) {
      const thin = Math.max(0, s.gap) / FIELDS;
      if (roll("suburb", s.k) < 0.12 + thin * 1.05 || shore(s.x, s.y) > -2.6 || road.has(Math.floor(s.x) + "," + Math.floor(s.y))) continue;
      if (cities.some((o) => o !== c && o.gap(s.x, s.y) < 1) || beyond.some((b) => apart(b, s.x, s.y) < 1.2)) continue;
      out.push(s); s.city = c;
    }
  }
  return out;
}

// ---- what the page asks ----------------------------------------------------
export const centreOf = (n) => { const p = n.at || n.mid || n; return project(p.x, p.y); };

// boundsOf is a place in map pixels, for flying to.
export function boundsOf(n) {
  const c = (n.building && n.at && !n.children.length ? [[-0.5, -0.5], [0.5, -0.5], [0.5, 0.5], [-0.5, 0.5]].map(([a, b]) => ({ x: n.at.x + a, y: n.at.y + b })) : n.poly).map((p) => project(p.x, p.y));
  const xs = c.map((p) => p.x), ys = c.map((p) => p.y), x = Math.min(...xs), y = Math.min(...ys) - 90;
  return { x, y, w: Math.max(...xs) - x, h: Math.max(...ys) - y };
}
export const within = (n, x, y) => { if (n.gap) return n.gap(x, y) < 0.4; if (!n.frame) return false; const p = into(n.frame, x, y); return p.x >= n.x && p.x < n.x + n.w && p.y >= n.y && p.y < n.y + n.h; };

function frameOf(cities, pad) {
  if (!cities.length) return { x: -400, y: -300, w: 800, h: 500 };
  const b = cities.map(boundsOf), x = Math.min(...b.map((k) => k.x)) - pad * 128, y = Math.min(...b.map((k) => k.y));
  return { x, y, w: Math.max(...b.map((k) => k.x + k.w)) + pad * 128 - x, h: Math.max(...b.map((k) => k.y + k.h)) + pad * 64 - y };
}

// fallen is where ruins go after a rebuild: one for each building that was
// DELETED. One that is only not being shown leaves nothing. See map-layout.js
// for where it stands when the neighbours have closed up.
export function fallen(old, model, deleted) {
  const out = [];
  for (const key of deleted) {
    const n = old.nodes.get(key), p = n && n.parent && model.nodes.get(n.parent.key);
    if (!p || !n.at || model.nodes.has(key) || !p.frame) continue;
    const at = emptied(n, n.parent.children.filter((c) => c.building && c.at), (c) => { const q = into(n.parent.frame, c.at.x, c.at.y); return outOf(p.frame, q.x, q.y); },
      (at) => p.children.some((c) => (c.w > 1 ? within(c, at.x, at.y) : c.at && Math.hypot(c.at.x - at.x, c.at.y - at.y) < 0.9)) || out.some((r) => Math.hypot(r.world.x - at.x, r.world.y - at.y) < 0.9));
    if (!at) continue;
    out.push({ name: n.name, world: at, turn: n.frame.a, at: project(at.x, at.y) });
  }
  return out;
}
