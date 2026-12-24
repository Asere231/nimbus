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
const SIDES = [2, 3, 4, 5, 6, 8, 10, 13, 16, 18, 20, 22, 25, 28, 32, 40, 50, 64, 80, 100, 128, 160, 200, 256, 320, 400, 512, 640, 800, 1024];

// How much of a plot may be built on. The rest is streets and gardens, and it
// is also what keeps a newcomer from having to push anyone aside.
//
// Land that holds other land -- a few big squares -- is packed closer: it
// changes seldom, and loose packing there is what makes a map too big to see.
const FILL = 0.5, FILL_LAND = 0.72;

// placeSquares gives every item a place (px, py) and returns the side of the
// square that holds them all.
//
// Each item asks for the plots its own ID hashes to, in order, and takes the
// first free one. Items ask in a fixed order -- biggest first, then by hash --
// so the answer depends on WHICH items there are and never on when they
// arrived. That is also why a newcomer can move a neighbour: if it asks
// earlier and wants the same plot, the neighbour takes its next choice.
export function placeSquares(items, minSide = 2) {
  let area = 0, widest = 0;
  for (const it of items) { area += it.w * it.h; widest = Math.max(widest, it.w, it.h); }
  const order = items.map((it) => ({ it, h: hash32(it.key) }))
    .sort((a, b) => b.it.w * b.it.h - a.it.w * a.it.h || a.h - b.h || (a.it.key < b.it.key ? -1 : 1));
  const fill = items.length && items.every((it) => it.w > 1) ? FILL_LAND : FILL;
  let i = SIDES.findIndex((s) => s >= minSide && s >= widest && s * s * fill >= area);
  if (i < 0) i = SIDES.length - 1;
  for (; ; i++) {
    const side = SIDES[i] || SIDES[SIDES.length - 1] * 2 ** (i - SIDES.length + 1);
    if (tryPlace(order, side, 24) || tryPlace(order, side, 0)) return side;
  }
}

// With no probes at all everything is packed from the corner, which is the
// second try: it fits where scattered squares would not.
function tryPlace(order, side, probes) {
  const taken = new Uint8Array(side * side);
  const free = (x, y, w, h) => {
    for (let r = y; r < y + h; r++) for (let c = x; c < x + w; c++) if (taken[r * side + c]) return false;
    return true;
  };
  for (const { it } of order) {
    const nx = side - it.w + 1, ny = side - it.h + 1;
    let x = 0, y = 0, found = false;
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
