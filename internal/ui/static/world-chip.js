// A city's banner when it would be in the way. Pure.
//
// From afar the banner hangs whole over its city. Close to a city, or where it
// has no ground of its own to hang over, it is folded to a chip: the cloud, the
// number, and what has failed or is being built. The chip goes over the city's
// landmark, or to the edge of the screen, where it hides no resource. It opens
// under the pointer or a finger, and only the chip can be clicked: whatever
// lies under the open banner is still there for the pointer.

import { PLOT } from "./world-geo.js";
import { within } from "./world-layout.js";

// A city this wide, as a share of the window, is one the viewer is close to.
export const CLOSE = 0.31;
export const CHIP_H = 26;
const hits = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

export function closeTo(model, cam, view) {
  return model.empire.children.some((n) => {
    if (n.absent) return false;
    const size = Math.max(n.w, n.h) * 38, inside = [cam.eye, cam.look].some((p) => within(n, p.x / PLOT, p.z / PLOT));
    const p = cam.see(n.mid.x * PLOT, 1, n.mid.y * PLOT), seen = !p.behind && p.x > -view.width * 0.5 && p.x < view.width * 1.5 && p.y < view.height * 1.5;
    return (seen || inside) && size * cam.scaleAt(seen ? p.depth : cam.dist) > CLOSE * view.width;
  });
}

// groundOf knows what the buildings fill on the screen, by cells, so that a
// thousand of them can be asked about for every place a chip might go.
export function groundOf(boxes) {
  const cell = 48, grid = new Map();
  for (const b of boxes) for (let x = Math.floor(b.x / cell); x <= Math.floor((b.x + b.w) / cell); x++) for (let y = Math.floor(b.y / cell); y <= Math.floor((b.y + b.h) / cell); y++) { const k = x * 4096 + y; if (!grid.has(k)) grid.set(k, []); grid.get(k).push(b); }
  // hidden is how many of them a box would lie on.
  return (b) => {
    const found = new Set();
    for (let x = Math.floor(b.x / cell); x <= Math.floor((b.x + b.w) / cell); x++) for (let y = Math.floor(b.y / cell); y <= Math.floor((b.y + b.h) / cell); y++) for (const o of grid.get(x * 4096 + y) || []) if (hits(b, o)) found.add(o);
    return found.size;
  };
}

// spotFor is where a chip goes: over the landmark; where it was, if it lay
// at the edge; or along the edges, the top first. `free` says what is not taken.
export function spotFor({ w, h, over, near, was, view, free, hidden }) {
  const middle = Math.max(8, Math.min(view.width - w - 8, near - w / 2)), tries = [];
  if (over) for (const up of [0, 16, 34, 56, 84, 120]) tries.push({ x: over.x - w / 2, y: over.y - h - up });
  if (was) tries.push({ ...was, edge: true });
  for (let y = 8; y < view.height * 0.4; y += 14) for (const dx of [0, -120, 120, -260, 260, -420, 420]) tries.push({ x: middle + dx, y, edge: true });
  for (let y = 8; y < view.height - h - 8; y += 14) for (const x of near < view.width / 2 ? [8, view.width - w - 8] : [view.width - w - 8, 8]) tries.push({ x, y, edge: true });
  for (let y = view.height - h - 8; y > view.height * 0.6; y -= 14) for (const dx of [0, -120, 120, -260, 260, -420, 420]) tries.push({ x: middle + dx, y, edge: true });
  let best = null, least = Infinity;
  for (const t of tries) {
    const b = { ...t, w, h }; if (!free(b)) continue;
    const n = hidden(b); if (!n) return b;
    if (n < least) { least = n; best = b; }
  }
  // Nowhere at the edge: any ground at all without a building on it.
  for (let y = 8; y < view.height - h - 8; y += 18) for (let x = 8; x < view.width - w - 8; x += 24) { const b = { x, y, w, h, edge: true }; if (free(b) && !hidden(b)) return b; }
  return best;
}

// openFrom lays the whole banner out from its chip, to whichever side has room
// for it, and never over what is selected.
export function openFrom(chip, l, view, walls) {
  const k = Math.min(1, (view.width - 16) / l.w), w = l.w * k, h = l.h * k;
  const side = (x) => Math.max(8, Math.min(view.width - w - 8, x));
  for (const y of [chip.y, chip.y + chip.h - h]) for (const x of [chip.x + chip.w / 2 - w / 2, chip.x, chip.x + chip.w - w]) {
    const b = { ...l, x: side(x), y, w, h, size: l.size * k };
    if (b.y >= 6 && b.y + h <= view.height - 6 && !walls.some((o) => hits(b, o))) return b;
  }
  return undefined;
}
