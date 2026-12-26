// Where the 3D world is first seen from, and the flight that opens it: in from
// the sea past the lighthouse, over the quay, up the great avenue to Hagia
// Sophia, and out again to the first view. Only numbers; map-view.js flies it.

import { project } from "./map-geo.js";
import { PLOT } from "./map-land.js";
import { fitTo, pitchAt } from "./world-geo.js";
import { SOPHIA_SCALE } from "./art-sophia.js";
import { outOf } from "./map-layout.js";

export const FLIGHT_MS = 19000;

// Places are in the city's own frame: x across it and y out to sea. `turn` is
// where the viewer looks from, 0 being straight in from the sea.
const spot = (cam, city, x, y, dist, turn, tilt) => ({ ...project(...Object.values(outOf(city.frame, x, y)).slice(0, 2)), scale: cam.distAt(1) / dist, yaw: turn - city.frame.a - Math.PI / 4, tilt });

// firstView looks up the avenue and across the roofs to the great church. A
// city without one is seen from over its own quay.
export function firstView(city, cam, far = 1) {
  if (!city.landmark) return spot(cam, city, 0, city.a * 0.1, 470 * far, 0.2, 0);
  return spot(cam, city, 0.6, 5.5, 430 * far, 0.2, -0.02);
}

// sightsOf are the points that the view from above has to hold, in metres: the
// edge of every city, her dome, and whatever stands on a quay or in the country.
export function sightsOf(model) {
  const out = [], put = (p, up) => out.push({ x: p.x * PLOT, y: up, z: p.y * PLOT });
  for (const c of model.empire.children) {
    if (c.absent) continue;
    for (const p of c.poly) put(p, 0);
    if (c.landmark) put(c.landmark.mid, 64 * SOPHIA_SCALE);
    for (const k of c.children) if (k.zone && k.poly && !k.absent) for (const p of k.poly) put(p, 12);
  }
  return out;
}

// fitView is that view. It looks down as steeply as it has to for the cities to
// fill the window both ways, and at least so steeply that there is hardly any
// sky. `room` is what the panels cover on each side, in pixels.
const LEAST = 0.56, STEEPEST = 1.0, EDGE = 26, BUTTONS = 52, NAMES = 74;
export function fitView(model, cam, room) {
  const points = sightsOf(model); if (!points.length) return null;
  const { width, height } = cam.view, focal = height / 2 / Math.tan(cam.fov / 2), mid = (height - room.bottom) / 2;
  // Over the farthest city its banner needs room, too.
  const half = { side: Math.max(60, (width - room.left - room.right) / 2 - EDGE) / focal, up: Math.max(60, mid - room.top - NAMES) / focal, down: Math.max(60, mid - BUTTONS) / focal };
  let pitch = LEAST, best = fitTo(points, pitch, half);
  while (pitch < STEEPEST) { const next = fitTo(points, pitch + 0.02, half); if (!next.wide) break; pitch += 0.02; best = next; }
  // What the camera is told is the point of the ground it looks at.
  const { eye, way } = best; let dist = 0, at = null;
  for (let i = 0, base = 0; i < 6; i++) {
    dist = (eye.y - base - 3 - Math.min(3, (dist || 900) * 0.02)) / -way.y; at = { x: eye.x + way.x * dist, z: eye.z + way.z * dist };
    base = Math.max(0, cam.land.ground ? cam.land.ground(at.x / PLOT, at.z / PLOT) : 0);
  }
  return { ...project(at.x / PLOT, at.z / PLOT), scale: cam.distAt(1) / dist, yaw: 0, tilt: pitch - pitchAt(dist) };
}

// flightOver is the list of places the flight goes through. There is none
// without Hagia Sophia to fly to.
export function flightOver(city, cam, far = 1) {
  if (!city.landmark) return null;
  const a = city.avenue.pts, at = (k) => { const p = a[Math.max(0, Math.min(a.length - 1, Math.round(k * (a.length - 1))))], dx = p.x - city.mid.x, dy = p.y - city.mid.y; return [dx * city.frame.c + dy * city.frame.s, dy * city.frame.c - dx * city.frame.s]; };
  return [
    spot(cam, city, -4, city.a + 44, 1700, 0.42, -0.1), spot(cam, city, -3, city.a + 9, 620, 0.3, -0.1),
    spot(cam, city, ...at(0.86), 300, 0.12, -0.06), spot(cam, city, ...at(0.5), 200, -0.06, -0.02),
    spot(cam, city, ...at(0.22), 210, 0.04, -0.03), spot(cam, city, 0, -7, 420, 0.5, -0.08),
    firstView(city, cam, far),
  ];
}

// along is the place a part of the way through, from 0 to 1. It starts and
// ends gently, and passes through every stop on a smooth curve.
export function along(stops, k) {
  const e = k * k * (3 - 2 * k) * 0.55 + k * 0.45, n = stops.length - 1, i = Math.min(n - 1, Math.floor(e * n)), u = e * n - i;
  const near = [-1, 0, 1, 2].map((o) => stops[Math.max(0, Math.min(n, i + o))]);
  const curve = (get) => { const [a, b, c, d] = near.map(get); return b + 0.5 * u * (c - a + u * (2 * a - 5 * b + 4 * c - d + u * (3 * (b - c) + d - a))); };
  return { x: curve((s) => s.x), y: curve((s) => s.y), scale: Math.exp(curve((s) => Math.log(s.scale))), yaw: curve((s) => s.yaw), tilt: curve((s) => s.tilt) };
}
