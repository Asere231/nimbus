// Where everything in the empire stands. Pure.
//
// Units are plots: a building is one plot, and every piece of land is as big
// as what stands on it. Sizes are settled from the inside out, places from
// the outside in, and both depend only on which resources there are.

import { placeSquares, project } from "./map-geo.js";

// Bare ground inside a boundary, on every side.
const MARGIN = { city: 1, network: 1, district: 0.5, ward: 0.5, compound: 0.25 };
const GAP = 3;          // between one city and the next
const BEYOND = 3;       // from a city's back wall to what lies outside it

const isCompound = (n) => n.building && n.children.length > 0;

export function layoutMap(model) {
  measure(model.empire);
  let x = 0;
  for (const city of model.empire.children) {
    // Every city has its front wall on the shore, which is the line y = 0.
    put(city, x, -city.h);
    x += city.w + GAP;
  }
  model.empire.w = Math.max(1, x - GAP);
  const far = Math.min(0, ...model.empire.children.map((c) => c.y - (c.behind || 0)));
  model.empire.x = 0;
  model.empire.y = far;
  model.empire.h = -far;
  model.shore = 0;
  model.quay = Math.max(1, ...model.empire.children.map((c) => c.quay || 0));
  model.world = worldOf(model);
  return model;
}

function measure(n) {
  for (const c of n.children) measure(c);
  if (n.kind === "empire") return;
  if (n.building && !n.children.length) { n.w = n.h = 1; return; }

  const inside = n.children.filter((c) => !c.zone);
  const margin = MARGIN[isCompound(n) ? "compound" : n.kind];
  // A compound's owner stands among its parts, on a plot of its own.
  const items = inside.slice();
  if (isCompound(n)) {
    n.seat = { key: n.key, w: 1, h: 1 };
    items.push(n.seat);
  }
  const side = placeSquares(items);
  n.margin = margin;
  // Whole plots, so that whatever holds this one can put it on its grid.
  n.w = n.h = Math.ceil(side + 2 * margin);
  n.margin = (n.w - side) / 2;

  if (n.kind !== "city") return;
  n.quay = strip(n.children.filter((c) => c.zone === "shore"), n.w);
  n.behind = strip(n.children.filter((c) => c.zone === "beyond"), n.w, 2);
  if (n.behind) n.behind += BEYOND;
}

// strip lines things up along a city's edge and returns how deep the strip
// is. Each asks for the place its ID hashes to, as everywhere else.
function strip(items, width, least = 1) {
  if (!items.length) return 0;
  // Every cell is as big as the biggest thing in the row.
  const spacing = Math.max(least, ...items.map((it) => it.w));
  const cells = Math.max(1, Math.floor(width / spacing));
  let rows = 1;
  while (rows * cells * 0.5 < items.length) rows++;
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

function put(n, x, y) {
  n.x = x;
  n.y = y;
  const m = n.margin || 0;
  if (n.seat) n.spot = { x: x + m + n.seat.px, y: y + m + n.seat.py };
  else if (n.building) n.spot = { x, y };
  for (const c of n.children) {
    if (c.zone === "shore") put(c, x + c.stripX, y + n.h + c.stripY);
    else if (c.zone === "beyond") put(c, x + c.stripX, y - BEYOND - c.stripY - c.h);
    else put(c, x + m + c.px, y + m + c.py);
  }
}

// worldOf is the drawing's bounds in world pixels, sea included.
function worldOf(model) {
  const e = model.empire;
  const pad = 3, sea = model.quay + 7;
  const corners = [
    project(e.x - pad, e.y - pad), project(e.x + e.w + pad, e.y - pad),
    project(e.x - pad, sea), project(e.x + e.w + pad, sea),
  ];
  const xs = corners.map((p) => p.x), ys = corners.map((p) => p.y);
  const x = Math.min(...xs), y = Math.min(...ys) - 120;
  return { x, y, w: Math.max(...xs) - x, h: Math.max(...ys) - y, sea, pad };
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
