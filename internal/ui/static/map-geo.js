// The map's geometry: the projection, where things stand, and the camera.
//
// Pure -- no DOM, no PixiJS -- so node can test it.
//
// The projection is 2:1 dimetric, the one city-building games use: a square
// plot becomes a diamond twice as wide as it is tall. It has no perspective,
// so a building is the same size wherever it stands and a click can be turned
// back into a plot with two additions.

// Half of one plot's diamond, in world pixels at zoom 1.
export const HALF_W = 64, HALF_H = 32;

export function project(gx, gy) {
  return { x: (gx - gy) * HALF_W, y: (gx + gy) * HALF_H };
}

export function unproject(x, y) {
  const a = x / HALF_W, b = y / HALF_H;
  return { x: (a + b) / 2, y: (b - a) / 2 };
}

// hash32 turns a resource ID into a number (FNV-1a, then mixed so that IDs
// differing only in their last character still land far apart).
export function hash32(text, seed = 0) {
  let h = (0x811c9dc5 ^ Math.imul(seed + 1, 0x9e3779b1)) >>> 0;
  const s = String(text);
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 0x01000193) >>> 0;
  h = Math.imul(h ^ (h >>> 16), 0x85ebca6b) >>> 0;
  h = Math.imul(h ^ (h >>> 13), 0xc2b2ae35) >>> 0;
  return (h ^ (h >>> 16)) >>> 0;
}

// The sides a plot of land may have. Coarse on purpose: a ward keeps its
// size, and so its layout, until it really has outgrown it.
const SIDES = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 20, 22, 24, 26, 28, 30, 32, 36, 40, 50, 64, 80, 100, 128, 160, 200, 256, 320, 400, 512, 640, 800, 1024];

// How much of a plot may be built on. The rest is gardens, and it is also
// what keeps a newcomer from having to push anyone aside.
const FILL = 0.8;

// placeSquares gives every item a place (px, py) and returns the side of the
// square that holds them all, with the ground nobody took in `free`.
//
// Each item asks for the plots its own ID hashes to, in order, and takes the
// first free one. Items ask in a fixed order -- biggest first, then by hash --
// so the answer depends on WHICH items there are and never on when they
// arrived. That is also why a newcomer can move a neighbour: if it asks
// earlier and wants the same plot, the neighbour takes its next choice.
//
// With `tight` the square is the smallest they fit in. That is for land that
// holds other land -- a few big squares -- which changes seldom, and where
// loose packing is what makes a map too big to see.
export function placeSquares(items, minSide = 1, { tight = false, free = null } = {}) {
  let area = 0, widest = 0;
  for (const it of items) { area += it.w * it.h; widest = Math.max(widest, it.w, it.h); }
  const order = items.map((it) => ({ it, h: hash32(it.key) }))
    .sort((a, b) => Number(Boolean(b.it.centre || b.it.back)) - Number(Boolean(a.it.centre || a.it.back)) ||
      b.it.w * b.it.h - a.it.w * a.it.h || a.h - b.h || (a.it.key < b.it.key ? -1 : 1));
  if (tight) {
    for (let side = Math.max(minSide, widest, Math.ceil(Math.sqrt(area))); ; side += Math.max(1, side >> 5)) {
      if (tryPlace(order, side, 24, free) || tryPlace(order, side, 0, free)) return side;
    }
  }
  // One or two things need no garden to choose from.
  const enough = (s) => (items.length < 3 ? s * s >= area : s * s * FILL >= area);
  let i = SIDES.findIndex((s) => s >= minSide && s >= widest && enough(s));
  if (i < 0) i = SIDES.length - 1;
  for (; ; i++) {
    const side = SIDES[i] || SIDES[SIDES.length - 1] * 2 ** (i - SIDES.length + 1);
    if (tryPlace(order, side, 24, free) || tryPlace(order, side, 0, free)) return side;
  }
}

// With no probes at all everything is packed from the corner, which is the
// second try: it fits where scattered squares would not.
function tryPlace(order, side, probes, spare) {
  const taken = new Uint8Array(side * side);
  const free = (x, y, w, h) => {
    for (let r = y; r < y + h; r++) for (let c = x; c < x + w; c++) if (taken[r * side + c]) return false;
    return true;
  };
  for (const { it } of order) {
    const nx = side - it.w + 1, ny = side - it.h + 1;
    let x = 0, y = 0, found = false;
    if (it.centre || it.back) { x = it.back ? 0 : nx >> 1; y = it.back ? 0 : ny >> 1; found = free(x, y, it.w, it.h); }
    for (let k = 0; k < probes && !found; k++) {
      // Scaled rather than taken modulo, so a plot keeps its rough position
      // when the land around it grows.
      x = Math.floor((hash32(it.key, 2 * k + 1) / 2 ** 32) * nx);
      y = Math.floor((hash32(it.key, 2 * k + 2) / 2 ** 32) * ny);
      found = free(x, y, it.w, it.h);
    }
    for (let n = 0, start = y * nx + x; n < nx * ny && !found; n++) {
      const at = (start + n) % (nx * ny);
      x = at % nx; y = Math.floor(at / nx);
      found = free(x, y, it.w, it.h);
    }
    if (!found) return false;
    for (let r = y; r < y + it.h; r++) taken.fill(1, r * side + x, r * side + x + it.w);
    it.px = x; it.py = y;
  }
  if (spare) { spare.length = 0; for (let i = 0; i < taken.length; i++) if (!taken[i]) spare.push([i % side, Math.floor(i / side)]); }
  return true;
}

// camera is where the viewer stands: a point of the world at the middle of
// the view, and a scale.
export function camera(view, world) {
  const cam = {
    x: world.x + world.w / 2, y: world.y + world.h / 2, scale: 1, min: 0.02, max: 2.5, view, world,
    fitScale(w, h, margin = 0.9) {
      return Math.min(cam.max, Math.max(cam.min, Math.min(cam.view.width / w, cam.view.height / h) * margin));
    },
    setWorld(next) {
      cam.world = next;
      cam.min = Math.min(0.5, 0.6 * Math.min(cam.view.width / next.w, cam.view.height / next.h));
      cam.clamp();
    },
    toWorld: (sx, sy) => ({
      x: cam.x + (sx - cam.view.width / 2) / cam.scale,
      y: cam.y + (sy - cam.view.height / 2) / cam.scale,
    }),
    toScreen: (wx, wy) => ({
      x: (wx - cam.x) * cam.scale + cam.view.width / 2,
      y: (wy - cam.y) * cam.scale + cam.view.height / 2,
    }),
    clamp() {
      cam.scale = Math.min(cam.max, Math.max(cam.min, cam.scale));
      const w = cam.world;
      cam.x = Math.min(w.x + w.w, Math.max(w.x, cam.x));
      cam.y = Math.min(w.y + w.h, Math.max(w.y, cam.y));
    },
    pan(dx, dy) { cam.x -= dx / cam.scale; cam.y -= dy / cam.scale; cam.clamp(); },
    zoomAt(sx, sy, factor) {
      const p = cam.toWorld(sx, sy);
      cam.scale = Math.min(cam.max, Math.max(cam.min, cam.scale * factor));
      cam.x = p.x - (sx - cam.view.width / 2) / cam.scale;
      cam.y = p.y - (sy - cam.view.height / 2) / cam.scale;
      cam.clamp();
    },
  };
  cam.setWorld(world);
  return cam;
}

// cityBefore says which city a viewer looks at: the one whose edge is nearest to
// the middle of the picture. `boxes` are [cloud, box] in map pixels. The one
// before, `was`, stays until another is clearly nearer, so that it cannot flicker.
export function cityBefore(boxes, x, y, was = null) {
  const off = ([, b]) => Math.hypot(b.x + b.w / 2 - x, b.y + b.h / 2 - y) - Math.max(b.w, b.h) / 2;
  let best = null;
  for (const b of boxes) if (!best || off(b) < off(best)) best = b;
  const old = boxes.find(([c]) => c === was);
  return !best ? null : old && off(old) - off(best) < 0.1 * Math.max(best[1].w, best[1].h) ? was : best[0];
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

// emptied is the plot of n, or the nearest of its old neighbours', that nothing
// stands on any more. `moved` is where an old plot lies today.
export function emptied(n, old, moved, taken) {
  const from = moved(n), far = (p) => Math.hypot(p.x - from.x, p.y - from.y);
  return [from, ...old.filter((c) => c !== n).map(moved).sort((a, b) => far(a) - far(b))].find((p) => !taken(p)) || null;
}
