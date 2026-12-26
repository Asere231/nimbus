// The camera of the 2D map. It looks down from one corner and never turns, and
// near things are not larger than far ones: a plot is a diamond of 128 by 64
// pixels everywhere. Pure.
//
// It answers what the 3D view's camera answers, so that the names, the
// connections and the page can ask either. Its places are in map pixels, and
// heights are in metres.

import { project, unproject } from "./map-geo.js";
import { PLOT, clamp } from "./map-land.js";
import { UP } from "./flat-cast.js";

const FOV = (60 * Math.PI) / 180, PX = 128 / (PLOT * Math.SQRT2);
// Of how far a move may still have to go it goes this share in a second.
const QUICK = 14;

export function flatCamera(view, world, land) {
  const goal = { x: 0, y: 0, scale: 0.1 }, now = { ...goal };
  // There is no distance here, only a scale. Where one is asked for it is that
  // from which the other camera would see things as large.
  const distAt = (scale) => view.height / 2 / Math.tan(FOV / 2) / (PX * scale);
  const cam = {
    view, world, land, fov: FOV, min: 0.02, max: 3.2, shift: 0, lift: 0, pitch: Math.PI / 6, yaw: 0, tilt: 0,
    eye: { x: 0, y: 0, z: 0 }, look: { x: 0, y: 0, z: 0 },
    get x() { return goal.x; }, set x(v) { goal.x = v; },
    get y() { return goal.y; }, set y(v) { goal.y = v; },
    get scale() { return goal.scale; }, set scale(v) { goal.scale = v; },
    get nowScale() { return now.scale; }, get dist() { return distAt(now.scale); }, distAt,
    // at is what the picture is drawn with: the middle of it and its scale.
    get at() { return now; },
    clamp() {
      goal.scale = clamp(goal.scale, cam.min, cam.max);
      const w = cam.world;
      goal.x = clamp(goal.x, w.x, w.x + w.w); goal.y = clamp(goal.y, w.y, w.y + w.h);
    },
    setWorld(next) { cam.world = next; cam.min = Math.min(0.09, 0.8 * Math.min(view.width / next.w, view.height / next.h)); cam.clamp(); },
    settle() { cam.clamp(); Object.assign(now, goal); place(); },
    // step follows. The middle and one over the scale go the same share of
    // their way, and so the point under the pointer stays under it.
    step(dt) {
      cam.clamp();
      const k = 1 - Math.exp(-Math.min(0.25, dt) * QUICK), a = 1 / now.scale, b = 1 / goal.scale;
      now.x += (goal.x - now.x) * k; now.y += (goal.y - now.y) * k; now.scale = 1 / (a + (b - a) * k);
      const moving = Math.hypot(goal.x - now.x, goal.y - now.y) * now.scale > 0.3 || Math.abs(Math.log(goal.scale / now.scale)) > 0.0008;
      if (!moving) Object.assign(now, goal);
      place();
      return moving;
    },
    see(x, y, z) {
      const p = project(x / PLOT, z / PLOT);
      return { x: view.width / 2 + cam.shift + (p.x - now.x) * now.scale, y: view.height / 2 + cam.lift + (p.y - y * UP - now.y) * now.scale, depth: cam.dist };
    },
    toScreen(px, py, up = 0) { const p = unproject(px, py); return cam.see(p.x * PLOT, up || (cam.land.ground ? Math.max(0, cam.land.ground(p.x, p.y)) : 0), p.y * PLOT); },
    far: (x, y, z) => Math.hypot(cam.dist, x - cam.look.x, z - cam.look.z),
    scaleAt: () => now.scale,
    // Nothing on the ground is behind the viewer, and roofs are seen from above.
    sees: () => true,
    toWorld: (sx, sy) => ({ x: now.x + (sx - view.width / 2 - cam.shift) / now.scale, y: now.y + (sy - view.height / 2 - cam.lift) / now.scale }),
    // ray is the line of sight through a point of the screen, in metres. All of
    // them are parallel: a plot on along both axes is as much lower on the
    // screen as 64 / UP metres of height are higher.
    ray(sx, sy) { const w = cam.toWorld(sx, sy), g = unproject(w.x, w.y), t = 200; return { from: { x: (g.x + t) * PLOT, y: (t * 64) / UP, z: (g.y + t) * PLOT }, way: { x: -PLOT, y: -64 / UP, z: -PLOT } }; },
    pan(dx, dy) { goal.x -= dx / goal.scale; goal.y -= dy / goal.scale; cam.clamp(); now.x = goal.x; now.y = goal.y; if (now.scale !== goal.scale) now.scale = goal.scale; place(); },
    zoomAt(sx, sy, factor) {
      const s = clamp(goal.scale * factor, cam.min, cam.max), a = sx - view.width / 2 - cam.shift, b = sy - view.height / 2 - cam.lift;
      goal.x += a / goal.scale - a / s; goal.y += b / goal.scale - b / s; goal.scale = s;
      cam.clamp();
    },
    footprint: () => [[0, 0], [1, 0], [1, 1], [0, 1]].map(([a, b]) => cam.toWorld(a * view.width, b * view.height)),
  };
  function place() {
    const g = unproject(now.x, now.y);
    cam.look.x = cam.eye.x = g.x * PLOT; cam.look.z = cam.eye.z = g.y * PLOT; cam.eye.y = cam.dist;
  }
  cam.setWorld(world);
  cam.settle();
  return cam;
}

// fitOver is the place from which everything is seen: the edge of every city,
// and whatever stands on a quay or in the country. `room` is what the panels
// cover on each side, in pixels.
const EDGE = 26, BUTTONS = 40, NAMES = 84;
export function fitOver(model, cam, room, only = null) {
  let l = Infinity, r = -Infinity, t = Infinity, b = -Infinity;
  const put = (p) => { const q = project(p.x, p.y); l = Math.min(l, q.x); r = Math.max(r, q.x); t = Math.min(t, q.y); b = Math.max(b, q.y); };
  for (const c of only ? [only] : model.empire.children) if (!c.absent) { c.poly.forEach(put); for (const k of c.children) if (k.zone && k.poly && !k.absent) k.poly.forEach(put); }
  if (l > r) return null;
  const { width, height } = cam.view, up = room.top + NAMES, down = room.bottom + BUTTONS;
  const scale = Math.min((width - room.left - room.right - 2 * EDGE) / (r - l), (height - up - down) / (b - t), cam.max);
  if (!(scale > 0)) return null;
  // lean() moves the picture to the middle of what is left free.
  return { x: (l + r) / 2, y: (t + b) / 2 - ((up - down + room.bottom) / 2) / scale, scale };
}
