// Which pieces of the city the 2D map needs, and which first. Pure.
//
// The city is painted in squares of 512 pixels, at scales that are powers of
// two, as a street map on the web is. Moving about then costs the same with
// ten resources and with ten thousand: only finished squares move.

export const SIDE = 512;
export const LOWEST = -7, HIGHEST = 2;
// levelFor is the power of two whose squares are shown at a scale. They are
// drawn smaller rather than larger, except for a little, or they would blur.
export const levelFor = (scale) => Math.max(LOWEST, Math.min(HIGHEST, Math.ceil(Math.log2(scale) - 0.28)));
export const sizeAt = (z) => SIDE / 2 ** z; // in map pixels
export const idOf = (z, i, j) => z + "/" + i + "/" + j;

export function inBox(z, box) {
  const d = sizeAt(z), out = [];
  for (let j = Math.floor(box.y / d); j * d < box.y + box.h; j++) for (let i = Math.floor(box.x / d); i * d < box.x + box.w; i++) out.push({ z, i, j, id: idOf(z, i, j), x: i * d, y: j * d, d });
  return out;
}

// wanted lists the squares of a view, the most needed first: what is in it from
// the middle out, then the whole city small, so that there is always something
// under a quick move, then a border round the view.
export function wanted(box, scale, whole) {
  const z = levelFor(scale), cx = box.x + box.w / 2, cy = box.y + box.h / 2, near = (a, b) => Math.hypot(a.x + a.d / 2 - cx, a.y + a.d / 2 - cy) - Math.hypot(b.x + b.d / 2 - cx, b.y + b.d / 2 - cy);
  const seen = inBox(z, box).sort(near), out = [...seen], had = new Set(seen.map((t) => t.id)), add = (list) => { for (const t of list) if (!had.has(t.id)) { had.add(t.id); out.push(t); } };
  const base = levelFor(1400 / Math.max(whole.w, whole.h));
  if (base <= z) add(inBox(base, whole));
  const edge = Math.min(sizeAt(z) * 0.6, box.w / 3);
  add(inBox(z, { x: box.x - edge, y: box.y - edge, w: box.w + 2 * edge, h: box.h + 2 * edge }).sort(near));
  return { z, seen, all: out };
}

// staleIn are the squares that something in one of the boxes is on.
export const staleIn = (tiles, boxes) => tiles.filter((t) => boxes.some((b) => b.x < t.x + t.d && t.x < b.x + b.w && b.y < t.y + t.d && t.y < b.y + b.h));

// changedIn compares two cities and gives the boxes of all that is new, gone or
// another: { hash: Uint32Array, box: Float32Array of x, y, w, h }.
export function changedIn(was, now) {
  const count = new Map(), out = [], put = (list, at) => out.push({ x: list.box[at * 4], y: list.box[at * 4 + 1], w: list.box[at * 4 + 2], h: list.box[at * 4 + 3] });
  for (const h of was.hash) count.set(h, (count.get(h) || 0) + 1);
  now.hash.forEach((h, i) => { const n = count.get(h) || 0; if (n) count.set(h, n - 1); else put(now, i); });
  was.hash.forEach((h, i) => { const n = count.get(h) || 0; if (n) { put(was, i); count.set(h, n - 1); } });
  return out;
}
