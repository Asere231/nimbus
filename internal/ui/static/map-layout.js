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

import { hash32, placeSquares, project } from "./map-geo.js";
import { tableOf } from "./map-clouds.js";
import { SOPHIA } from "./map-sophia.js";

// Bare ground inside a boundary, on every side.
const MARGIN = { city: 1, network: 1, district: 0.5, ward: 0.5, compound: 0.5 };
const GAP = 3;          // between one city and the next
const COUNTRY = 2;      // from the cities to what lies outside them

// Houses stand in blocks of two by two with a street between the blocks.
export const BLOCK = 2, STREET = 0.5;
export const lot = (p) => p + Math.floor(p / BLOCK) * STREET;

// The 3D world is laid out by the same rules at the size of a real city: a
// far larger church, room between the cities for a journey, and a capital
// with a quarter of its own monuments down which its great avenue runs. The
// 2D map asks for none of this and is laid out as it always was.
// How far the aqueduct is seen coming in from the hills, in plots.
export const AQUEDUCT = 16;
const GRAND = { church: { w: 12, h: 10 }, gap: 26, country: 9, quarter: 14, avenue: 6, least: 36, small: 12, suburb: 12 };

const isCompound = (n) => n.building && n.children.length > 0;

export function layoutMap(model, { grand = false } = {}) {
  model.grand = grand;
  const gap = grand ? GRAND.gap : GAP, country = grand ? GRAND.country : COUNTRY, church = grand ? GRAND.church : SOPHIA;
  const cities = model.empire.children;
  // The capital, and otherwise whoever there is.
  const front = ["azure", "aws", "gcp"].map((c) => cities.find((n) => n.cloud === c && !n.outlying)).find(Boolean) || cities[0];
  // A landmark is for the city on the point, and stands for that city.
  if (front && front.r && tableOf(front.cloud).LANDMARK) front.landmark = { key: "landmark", kind: tableOf(front.cloud).LANDMARK, w: church.w, h: church.h };
  const left = [], right = [];
  for (const c of cities) {
    if (c === front) continue;
    const side = c.cloud === "aws" ? right : c.cloud === "gcp" ? left : left.length <= right.length ? left : right;
    side.push(c);
  }
  for (const c of cities) c.face = right.includes(c) ? "x" : "y"; // the axis its shore runs along
  measure(model.empire, grand);
  let west = 0, north = 0;
  if (front) { settle(front, -front.w, -front.h); west = -front.w - gap; north = -front.h - gap; }
  let deepLeft = front ? front.h : 0, deepRight = front ? front.w : 0;
  for (const c of left) { settle(c, west - c.w, -c.h); west -= c.w + gap; deepLeft = Math.max(deepLeft, c.h); }
  for (const c of right) { settle(c, -c.w, north - c.h); north -= c.h + gap; deepRight = Math.max(deepRight, c.w); }

  // The country: everything that lies outside, in one field with a road's
  // width between, counted from its front corner so that a newcomer does not
  // push the others away from the cities.
  const outside = cities.flatMap((c) => c.children.filter((k) => k.zone === "beyond"));
  if (outside.length) {
    const items = outside.map((n) => ({ key: n.key, w: n.w + 1, h: n.h + 1, n }));
    placeSquares(items, 1, { tight: true });
    for (const it of items) put(it.n, -deepRight - country - it.px - it.w, -deepLeft - country - it.py - it.h);
  }

  const all = [...cities, ...outside];
  const e = model.empire;
  e.x = Math.min(-1, ...all.map((n) => n.x));
  e.y = Math.min(-1, ...all.map((n) => n.y));
  e.w = -e.x; e.h = -e.y;
  if (grand) {
    // The Golden Horn: an arm of the sea along the capital's far side.
    model.horn = front ? { x: -front.w - gap / 2, half: 4.2, deep: Math.min(46, front.h * 0.62) } : null;
    model.suburbs = suburbs(cities, outside, model.horn);
  }
  model.quay = Math.max(1, ...cities.map((c) => c.quay || 0));
  model.frame = frameOf([...all, ...cities.flatMap((c) => c.children.filter((k) => k.zone === "shore"))], 0.6);
  const pad = grand ? 2600 : 700;
  model.world = { x: model.frame.x - pad, y: model.frame.y - pad * 0.6, w: model.frame.w + 2 * pad, h: model.frame.h + 1.2 * pad };
  return model;
}

function measure(n, grand) {
  for (const c of n.children) measure(c, grand);
  if (n.kind === "empire") return;
  if (n.building && !n.children.length) { n.w = n.h = 1; return; }

  const inside = n.children.filter((c) => !c.zone);
  const margin = n.margin = MARGIN[isCompound(n) ? "compound" : n.kind];
  const spare = [];
  n.streets = !inside.some((c) => !c.building) && !n.landmark;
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
    if (mark && !grand) items.push(mark);
    if (items.length || !grand) pack(items, spare);
    if (grand && n.kind === "city") { monuments(n, items, mark); return; }
    for (const it of items) { it.c.px = it.px; it.c.py = it.py; }
    const far = (at, size) => Math.max(2, ...items.map(({ c }) => c[at] + c[size]));
    const w = far("px", "w"), h = far("py", "h");
    n.w = w + 2 * margin; n.h = h + 2 * margin;
    n.free = spare.filter(([x, y]) => x < w && y < h);
  }
  if (grand) build(n);
  if (n.kind === "network") {
    // Openings in the walls: the great gate in front and a small one beside.
    n.gates = { front: Math.floor(n.w / 2), side: Math.floor(n.h / 2) };
  }
  if (n.kind === "city") n.quay = strip(n.children.filter((c) => c.zone === "shore"), n.face === "x" ? n.h : n.w);
}

// monuments lays out a city of the 3D world. The capital has a strip of its
// own beside everything else: the church, the square before it, and below them
// the great avenue, down to the shore, between the palace and the race course
// and through one forum after another. What stands there is scenery.
function monuments(n, items, mark) {
  const m = n.margin, side = mark ? GRAND.quarter : 0;
  for (const it of items) { it.c.px = it.px + side; it.c.py = it.py; }
  const far = (at, size) => Math.max(0, ...items.map((it) => it[at] + it[size]));
  const w = side + Math.max(far("px", "w"), GRAND.small), h = Math.max(far("py", "h"), mark ? GRAND.least : GRAND.small);
  const used = new Uint8Array(w * h), take = (x, y, a, b) => { for (let j = Math.max(0, y); j < Math.min(h, y + b); j++) for (let i = Math.max(0, x); i < Math.min(w, x + a); i++) used[j * w + i] = 1; };
  for (const it of items) take(it.px + side, it.py, it.w, it.h);
  n.w = w + 2 * m; n.h = h + 2 * m;
  n.quay = strip(n.children.filter((c) => c.zone === "shore"), n.face === "x" ? n.h : n.w);
  n.monuments = [];
  if (mark) {
    n.landmark.px = 0; n.landmark.py = 0;
    const add = (kind, x, y, a, b) => { n.monuments.push({ kind, x, y, w: a, h: b }); take(x, y, a, b); };
    take(0, 0, side, GRAND.church.h + 1);
    add("augustaion", 0, 11, 13, 2); add("valens", 0, 13, 13, 1);
    add("terraces", 0, 15, 6, 6); add("cisterna", 0, 22, 6, 3); add("arena", 7, 15, 6, 13);
    let y = 29;
    for (let i = 0; y + 5 <= h - 1; i++, y += 13) add(i % 2 ? "tauri" : "constantine", 4, y, 5, 5);
    take(GRAND.avenue, 11, 1, h);             // the avenue
    take(side - 1, 0, 1, h);                  // the road beside the quarter
    n.avenue = { x: GRAND.avenue, y: 11, w: 1, h: n.h - m - 11 };
  }
  n.free = [];
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) if (!used[y * w + x]) n.free.push([x, y]);
  build(n);
}

// build settles what stands on the ground nobody has: rows of plain houses,
// wall to wall, and now and then a square. Houses stand two and two with an
// alley between, so `dx` and `dy` push each towards its neighbour, or in a
// quarter with streets of its own out towards them.
function build(n) {
  n.fabric = []; n.squares = [];
  for (const [x, y] of n.free || []) {
    const k = hash32(n.key + ":" + x + "," + y);
    if (k % 100 < (n.streets ? 5 : 8)) { n.squares.push([x, y, k >>> 8]); continue; }
    const i = n.streets ? Math.round(x - Math.floor(x / (BLOCK + STREET)) * (BLOCK + STREET)) : x % 2, j = n.streets ? Math.round(y - Math.floor(y / (BLOCK + STREET)) * (BLOCK + STREET)) : y % 2;
    const s = n.streets ? 0.05 : 0.075;
    n.fabric.push({ x, y, dx: (i ? 1 : -1) * (n.streets ? s : -s), dy: (j ? 1 : -1) * (n.streets ? s : -s), size: n.streets ? 1.1 : 0.85, k: k >>> 8 });
  }
}

// suburbs lie before the walls on the land side and thin out into the fields.
function suburbs(cities, outside, horn) {
  const out = [], R = GRAND.suburb, near = [...cities, ...outside].map((c) => [c.x - 1.2, c.y - 1.2, c.x + c.w + 0.2, c.y + c.h + 0.2]);
  // Nor in the way of the aqueduct.
  for (const c of cities) for (const p of c.monuments || []) if (p.kind === "valens") near.push([p.x - AQUEDUCT - 1, p.y - 1.2, p.x, p.y + p.h + 0.2]);
  const seen = new Set();
  for (const c of cities) {
    if (c.absent || !(c.w > 0)) continue;
    for (let i = -R; i < c.w + R; i++) for (let j = -R; j < c.h + R; j++) {
      const x = c.x + i, y = c.y + j, away = Math.hypot(Math.max(-i, 0, i + 1 - c.w), Math.max(-j, 0, j + 1 - c.h)), k = hash32(c.key + "~" + i + "," + j), id = x + "," + y;
      if (x > -2 || y > -2 || seen.has(id) || ((i % 7) + 7) % 7 === 3 || ((j % 7) + 7) % 7 === 3) continue;
      if (away / R > 0.2 + (k % 100) / 125 || near.some(([a, b, d, e]) => x > a && x < d && y > b && y < e)) continue;
      if (horn && Math.abs(x + 0.5 - horn.x) < horn.half + 2.5 && y > -horn.deep - 2) continue;
      seen.add(id);
      const u = ((i % 2) + 2) % 2, v = ((j % 2) + 2) % 2;
      out.push({ x, y, dx: u ? -0.075 : 0.075, dy: v ? -0.075 : 0.075, size: 0.85, k: k >>> 8, city: c });
    }
  }
  return out;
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
  const a = city.avenue && city.face === "y" ? city.margin + city.avenue.x + 0.5 : city.w / 2;
  city.gate = city.face === "y" ? { x: x + a, y: y + city.h, dx: 0, dy: 1 } : { x: x + city.w, y: y + city.h / 2, dx: 1, dy: 0 };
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
  // Settled once: a place is put down one time for each layout.
  for (const p of [...(n.monuments || []), ...(n.avenue ? [n.avenue] : [])]) { p.x += x + m; p.y += y + m; }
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
// and that leaves nothing.
export function fallen(old, model, deleted) {
  const out = [];
  const covers = (c, x, y) => x >= c.x && x < c.x + c.w && y >= c.y && y < c.y + c.h;
  for (const key of deleted) {
    const n = old.nodes.get(key), p = n && n.parent && model.nodes.get(n.parent.key);
    if (!p || !n.spot || model.nodes.has(key)) continue;
    const spot = { x: n.spot.x + p.x - n.parent.x, y: n.spot.y + p.y - n.parent.y };
    if (p.children.some((c) => covers(c, spot.x + 0.5, spot.y + 0.5))) continue; // built over already
    out.push({ name: n.name, spot, at: centreOf({ spot }) });
  }
  return out;
}

// centreOf is where a line to a node ends: the foot of the building, or the
// middle of the land.
export function centreOf(n) {
  return n.spot ? project(n.spot.x + 0.5, n.spot.y + 0.5) : project(n.x + n.w / 2, n.y + n.h / 2);
}
