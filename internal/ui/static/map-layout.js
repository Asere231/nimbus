// Where everything in the empire stands. Pure.
//
// Units are plots: a building is one plot, and every piece of land is as big
// as what stands on it. Sizes are settled from the inside out, places from
// the outside in, and both depend only on which resources there are.
//
// The empire is a point of land with the sea on its two front sides, as the
// real city's was. The capital stands on the point, at x = 0 and y = 0. The
// other cities stand along the two shores behind it, and what lies outside
// all of them -- an office, an inn -- is in the country between.

import { placeSquares, project } from "./map-geo.js";
import { tableOf } from "./map-clouds.js";
import { SOPHIA } from "./map-sophia.js";
import { MARKS } from "./map-art.js";

// Bare ground inside a boundary, on every side.
const MARGIN = { city: 1, network: 1, district: 0.5, ward: 0.5, compound: 0.5 };
const GAP = 3;          // between one city and the next
const COUNTRY = 2;      // from the cities to what lies outside them

// Houses stand in blocks of two by two with a street between the blocks.
export const BLOCK = 2, STREET = 0.5;
export const lot = (p) => p + Math.floor(p / BLOCK) * STREET;

const isCompound = (n) => n.building && n.children.length > 0;

export function layoutMap(model) {
  const cities = model.empire.children;
  // The capital, and otherwise whoever there is.
  const front = ["azure", "aws", "gcp"].map((c) => cities.find((n) => n.cloud === c && !n.outlying)).find(Boolean) || cities[0];
  // A landmark is for the city on the point, and stands for that city.
  if (front && front.r && tableOf(front.cloud).LANDMARK) front.landmark = { key: "landmark", kind: tableOf(front.cloud).LANDMARK, w: SOPHIA.w, h: SOPHIA.h };
  for (const c of cities) { const t = tableOf(c.cloud).MARK; if (t && c.r && !c.outlying && !c.landmark) c.mark = { key: "mark", kind: t.kind, w: MARKS[t.kind].w, h: MARKS[t.kind].h }; }
  const left = [], right = [];
  for (const c of cities) {
    if (c === front) continue;
    const side = c.cloud === "aws" ? right : c.cloud === "gcp" ? left : left.length <= right.length ? left : right;
    side.push(c);
  }
  for (const c of cities) c.face = right.includes(c) ? "x" : "y"; // the axis its shore runs along
  measure(model.empire);
  let west = 0, north = 0;
  if (front) { settle(front, -front.w, -front.h); west = -front.w - GAP; north = -front.h - GAP; }
  let deepLeft = front ? front.h : 0, deepRight = front ? front.w : 0;
  for (const c of left) { settle(c, west - c.w, -c.h); west -= c.w + GAP; deepLeft = Math.max(deepLeft, c.h); }
  for (const c of right) { settle(c, -c.w, north - c.h); north -= c.h + GAP; deepRight = Math.max(deepRight, c.w); }

  // The country: everything that lies outside, in one field with a road's
  // width between, counted from its front corner so that a newcomer does not
  // push the others away from the cities.
  const outside = cities.flatMap((c) => c.children.filter((k) => k.zone === "beyond"));
  if (outside.length) {
    const items = outside.map((n) => ({ key: n.key, w: n.w + 1, h: n.h + 1, n }));
    placeSquares(items, 1, { tight: true });
    for (const it of items) put(it.n, -deepRight - COUNTRY - it.px - it.w, -deepLeft - COUNTRY - it.py - it.h);
  }

  const all = [...cities, ...outside];
  const e = model.empire;
  e.x = Math.min(-1, ...all.map((n) => n.x));
  e.y = Math.min(-1, ...all.map((n) => n.y));
  e.w = -e.x; e.h = -e.y;
  model.quay = Math.max(1, ...cities.map((c) => c.quay || 0));
  model.frame = frameOf([...all, ...cities.flatMap((c) => c.children.filter((k) => k.zone === "shore"))], 0.6);
  const pad = 700;
  model.world = { x: model.frame.x - pad, y: model.frame.y - pad * 0.6, w: model.frame.w + 2 * pad, h: model.frame.h + 1.2 * pad };
  return model;
}

function measure(n) {
  for (const c of n.children) measure(c);
  if (n.kind === "empire") return;
  if (n.building && !n.children.length) { n.w = n.h = 1; return; }

  const inside = n.children.filter((c) => !c.zone);
  const margin = n.margin = MARGIN[isCompound(n) ? "compound" : n.kind];
  const spare = [];
  n.streets = !inside.some((c) => !c.building) && !n.landmark && !n.mark;
  if (n.streets) {
    const items = inside.slice();
    // A compound's owner stands in the middle of its parts.
    if (isCompound(n)) { n.seat = { key: n.key, w: 1, h: 1, centre: true }; items.push(n.seat); }
    const side = placeSquares(items, n.building ? 1 : 2, { free: spare });
    n.side = side;
    // Whole plots, so that whatever holds this one can put it on its grid.
    n.w = n.h = Math.ceil(lot(side - 1) + 1 + 2 * margin);
    n.free = spare.map(([x, y]) => [lot(x), lot(y)]);
  } else {
    // Land in land: each piece has a road on its two front sides.
    const items = inside.map((c) => ({ key: c.key, w: c.w + (c.building ? 0 : 1), h: c.h + (c.building ? 0 : 1), c }));
    // At the back of the city, where it rises over the rest and hides none of it.
    const mark = n.landmark && { key: n.landmark.key, w: n.landmark.w + 1, h: n.landmark.h + 1, c: n.landmark, back: true };
    if (mark) items.push(mark);
    if (n.mark) items.push({ key: n.mark.key, w: n.mark.w + 1, h: n.mark.h + 1, c: n.mark, back: true });
    pack(items, spare);
    for (const it of items) { it.c.px = it.px; it.c.py = it.py; }
    const far = (at, size) => Math.max(2, ...items.map(({ c }) => c[at] + c[size]));
    const w = far("px", "w"), h = far("py", "h");
    n.w = w + 2 * margin; n.h = h + 2 * margin;
    n.free = spare.filter(([x, y]) => x < w && y < h);
  }
  if (n.kind === "network") {
    // Openings in the walls: the great gate in front and a small one beside.
    n.gates = { front: Math.floor(n.w / 2), side: Math.floor(n.h / 2) };
  }
  if (n.kind === "city") n.quay = strip(n.children.filter((c) => c.zone === "shore"), n.face === "x" ? n.h : n.w);
}

// pack puts pieces of land as close together as they go, biggest first, each
// where the whole stays smallest. Like everything here it depends only on
// which pieces there are.
function pack(items, spare) {
  if (items.length > 60) { placeSquares(items, 2, { tight: true, free: spare }); return; }
  const order = items.slice().sort((a, b) => Number(Boolean(b.back)) - Number(Boolean(a.back)) || b.w * b.h - a.w * a.h || (a.key < b.key ? -1 : 1));
  const done = [];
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

// strip lines things up along a city's edge and returns how deep the strip
// is. Each asks for the place its ID hashes to, as everywhere else.
function strip(items, width) {
  if (!items.length) return 0;
  // Every cell is as big as the biggest thing in the row.
  const spacing = Math.max(...items.map((it) => it.w));
  const cells = Math.max(1, Math.floor(width / spacing));
  let rows = 1;
  while (rows * cells * 0.6 < items.length && rows * cells < items.length + 1) rows++;
  const square = Math.max(cells, rows);
  const taken = new Set();
  const sorted = items.slice().sort((a, b) => (a.key < b.key ? -1 : 1));
  // placeSquares gives an order-free answer on a square; folding it onto the
  // strip keeps that, and a clash takes the next free cell.
  placeSquares(sorted, square);
  for (const it of sorted) {
    let at = (it.py * square + it.px) % (rows * cells);
    while (taken.has(at)) at = (at + 1) % (rows * cells);
    taken.add(at);
    it.stripX = (at % cells) * spacing;
    it.stripY = Math.floor(at / cells) * spacing;
  }
  return Math.max(...sorted.map((it) => it.stripY + it.h));
}

// settle puts a city on its shore, with its gate in the middle of that side.
function settle(city, x, y) {
  city.gate = city.face === "y" ? { x: x + city.w / 2, y: y + city.h, dx: 0, dy: 1 } : { x: x + city.w, y: y + city.h / 2, dx: 1, dy: 0 };
  put(city, x, y);
}

function put(n, x, y) {
  n.x = x;
  n.y = y;
  const m = n.margin || 0;
  const at = n.streets ? lot : (p) => p;
  if (n.seat) n.spot = { x: x + m + lot(n.seat.px), y: y + m + lot(n.seat.py) };
  else if (n.building) n.spot = { x, y };
  if (n.landmark) { n.landmark.x = x + m + n.landmark.px; n.landmark.y = y + m + n.landmark.py; }
  if (n.mark) { n.mark.x = x + m + n.mark.px; n.mark.y = y + m + n.mark.py; }
  for (const c of n.children) {
    if (c.zone === "beyond") continue;
    if (c.zone === "shore") n.face === "x" ? put(c, x + n.w + c.stripY, y + c.stripX) : put(c, x + c.stripX, y + n.h + c.stripY);
    else put(c, x + m + at(c.px), y + m + at(c.py));
  }
}

function frameOf(nodes, pad) {
  if (!nodes.length) return { x: -400, y: -300, w: 800, h: 500 };
  const b = nodes.map(boundsOf);
  const x = Math.min(...b.map((k) => k.x)) - pad * 128, y = Math.min(...b.map((k) => k.y));
  return { x, y, w: Math.max(...b.map((k) => k.x + k.w)) + pad * 128 - x, h: Math.max(...b.map((k) => k.y + k.h)) + pad * 64 - y };
}

// domeOf is the box a landmark's domes fill above its ground, in world pixels.
export function domeOf(mark) {
  const p = project(mark.x + 2.96, mark.y + 2);
  return { x: p.x - 170, y: p.y - 232, w: 380, h: 250 };
}

// boundsOf is a piece of land or a building in world pixels, for flying to.
export function boundsOf(n) {
  const c = [project(n.x, n.y), project(n.x + n.w, n.y), project(n.x, n.y + n.h), project(n.x + n.w, n.y + n.h)];
  const xs = c.map((p) => p.x), ys = c.map((p) => p.y);
  const x = Math.min(...xs), y = Math.min(...ys) - 90;
  return { x, y, w: Math.max(...xs) - x, h: Math.max(...ys) - y };
}

// fallen is where ruins go after a rebuild: one for each building that was
// DELETED. A building can also leave the map because it is not being shown,
// and that leaves nothing. Where the neighbours have closed up over its plot,
// the ruin stands on the nearest one of theirs that is empty now.
export function fallen(old, model, deleted) {
  const out = [];
  const covers = (c, x, y) => x >= c.x && x < c.x + c.w && y >= c.y && y < c.y + c.h;
  for (const key of deleted) {
    const n = old.nodes.get(key), p = n && n.parent && model.nodes.get(n.parent.key);
    if (!p || !n.spot || model.nodes.has(key)) continue;
    const spot = emptied(n, n.parent.children.filter((c) => c.spot), (c) => ({ x: c.spot.x + p.x - n.parent.x, y: c.spot.y + p.y - n.parent.y }),
      (at) => p.children.some((c) => covers(c, at.x + 0.5, at.y + 0.5)) || out.some((r) => r.spot.x === at.x && r.spot.y === at.y));
    if (!spot) continue;
    out.push({ name: n.name, spot, at: centreOf({ spot }) });
  }
  return out;
}

// emptied is the plot of n, or the nearest of its old neighbours', that nothing
// stands on any more. `moved` is where an old plot lies today.
export function emptied(n, old, moved, taken) {
  const from = moved(n), far = (p) => Math.hypot(p.x - from.x, p.y - from.y);
  return [from, ...old.filter((c) => c !== n).map(moved).sort((a, b) => far(a) - far(b))].find((p) => !taken(p)) || null;
}

// centreOf is where a line to a node ends: the foot of the building, or the
// middle of the land.
export function centreOf(n) {
  return n.spot ? project(n.spot.x + 0.5, n.spot.y + 0.5) : project(n.x + n.w / 2, n.y + n.h / 2);
}
