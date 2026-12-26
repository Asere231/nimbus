// The city as the painters of the 2D map are given it: numbers in rows, which
// go to another thread at once, and no resources. Pure.

import { hash32, project } from "./map-geo.js";
import { modelOf } from "./art-models.js";
import { glowOf } from "./map-glow.js";
import { PLOT } from "./map-land.js";
import { UP } from "./flat-cast.js";

const PX = 128 / (24 * Math.SQRT2);
// The plain houses are lower and paler here than in 3D: seen from above they
// would otherwise hide the resources, which is all that anybody looks for.
const PLAIN = /^(tenement|parish\d|bathhouse|farm)$/, LOWER = 0.62, LOWEST = 0.42;
export const plain = (it) => !it.node && PLAIN.test(it.kind);
const LEAN = 0.42;
export const ROW = 11; // numbers to an item, see below
export const LIT = 1, PALE = 2, MINE = 4, LAMP = 8;

// sizeOf is how far a kind reaches from its middle, and how high, in metres.
const sizes = new Map();
export function sizeOf(kind) {
  if (!sizes.has(kind)) { const g = modelOf(kind, 0x888888, 0, false); sizes.set(kind, { reach: g.reach * 1.2, top: g.top }); }
  return sizes.get(kind);
}

const bits = new Float32Array(1), whole = new Uint32Array(bits.buffer);
const stir = (h, v) => { bits[0] = v; return Math.imul(h ^ whole[0], 0x01000193) >>> 0; };

// packTown gives { kinds, roofs, items, ground, ends, terrain }, and for each
// thing a hash and the box it fills, by which two cities are compared.
export function packTown(town) {
  const kinds = [], roofs = [], kindAt = new Map(), roofAt = new Map(), index = (list, at, v) => { if (!at.has(v)) { at.set(v, list.length); list.push(v); } return at.get(v); };
  const list = town.items.map((it, i) => ({ it, i, deep: it.x + it.y })).sort((a, b) => a.deep - b.deep || a.i - b.i).map((x) => x.it);
  const n = list.length, items = new Float32Array(n * ROW), hash = new Uint32Array(n + town.ground.length + town.plots.length), box = new Float32Array(hash.length * 4);
  list.forEach((it, i) => {
    const p = project(it.x, it.y), low = plain(it), tall = it.tall * (low ? (it.kind === "tenement" ? LOWEST : LOWER) : 1), flags = (it.lit > 0 ? LIT : 0) | (low ? PALE : 0) | (it.node ? MINE : 0) | (it.kind === "lamp" ? LAMP : 0);
    // Hagia Sophia is turned a little from her square, so that one sees her
    // front and her side at once, and not only the one or the other.
    const lean = it.kind === "sophia" ? LEAN : 0, c = it.c * Math.cos(lean) - it.s * Math.sin(lean), s = it.s * Math.cos(lean) + it.c * Math.sin(lean);
    const row = [index(kinds, kindAt, it.kind), index(roofs, roofAt, it.roof), it.v, p.x, p.y, it.up, c, s, it.scale, tall, it.alpha];
    items.set(row, i * ROW);
    let h = hash32(it.kind + "|" + it.roof, flags); for (let k = 2; k < ROW; k++) h = stir(h, row[k]); hash[i] = h;
    const z = sizeOf(it.kind), r = z.reach * it.scale * PX, up = z.top * it.scale * tall * UP;
    box.set([p.x - r - 4, p.y - it.up * UP - up - r * 0.6 - 4, 2 * r + up * 0.7 + 8, up + 1.4 * r + 8], i * 4);
  });
  const flags = new Uint8Array(n); list.forEach((it, i) => { flags[i] = (it.lit > 0 ? LIT : 0) | (plain(it) ? PALE : 0) | (it.node ? MINE : 0) | (it.kind === "lamp" ? LAMP : 0); });
  // Paving, the lowest first: x and y of each corner, and a wall under its edge.
  const paved = town.ground.map((g, i) => ({ g, i })).sort((a, b) => a.g.up - b.g.up || a.i - b.i).map((x) => x.g), pts = [], ends = new Uint32Array(paved.length), look = new Float32Array(paved.length * 2);
  paved.forEach((g, i) => {
    let h = 7, l = 1e9, r = -1e9, t = 1e9, b = -1e9;
    for (const q of g.p) {
      const p = project(q.x, q.y), y = p.y - (g.drape ? Math.max(0, town.terrain.at(q.x, q.y)) : 0) * UP;
      pts.push(p.x, y); h = stir(stir(h, p.x), y); l = Math.min(l, p.x); r = Math.max(r, p.x); t = Math.min(t, y); b = Math.max(b, y);
    }
    ends[i] = pts.length; look.set([g.color, g.skirt || 0], i * 2); hash[n + i] = stir(stir(h, g.color), g.skirt || 0);
    box.set([l - 2, t - 2, r - l + 4, b - t + 4 + (g.skirt || 0) * UP], (n + i) * 4);
  });
  // A ring for each resource: where, its colour, and how strong.
  const rings = new Float32Array(town.plots.length * 4);
  town.plots.forEach((it, i) => {
    const x = ((it.X - it.Z) * 64) / PLOT, y = ((it.X + it.Z) * 32) / PLOT - Math.max(0, town.terrain.at(it.X / PLOT, it.Z / PLOT)) * UP, row = [x, y, glowOf(it.node), it.alpha < 0.6 ? 0.5 : 1], k = n + paved.length + i;
    rings.set(row, i * 4); hash[k] = row.reduce(stir, 11); box.set([x - 90, y - 46, 180, 92], k * 4);
  });
  const { xs, ys, z, sea, form } = town.terrain;
  return { kinds, roofs, items, flags, rings, hash, box, pts: new Float32Array(pts), ends, look, land: { form, xs: Float32Array.from(xs), ys: Float32Array.from(ys), z, sea } };
}
