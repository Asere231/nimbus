// Where the 3D world is first seen from, and the flight that opens it: in from
// the sea past the lighthouse, over the quay, up the great avenue to Hagia
// Sophia, and out again to the first view. Only numbers; map-view.js flies it.

import { project } from "./map-geo.js";

export const FLIGHT_MS = 17000;

const spot = (cam, x, y, dist, yaw, tilt) => ({ ...project(x, y), scale: cam.distAt(1) / dist, yaw, tilt });

// firstView looks up the avenue and across the roofs to the great church. A
// city without one is seen from over its own quay.
export function firstView(city, cam, far = 1) {
  const a = city.avenue, m = city.landmark;
  if (!a || !m) return spot(cam, city.x + city.w * 0.45, city.y + city.h * 0.55, 420 * far, 0, -0.07);
  return spot(cam, a.x + 1.6, m.y + m.h + 13, 390 * far, -0.64, -0.07);
}

// flightOver is the list of places the flight goes through. There is none
// without Hagia Sophia to fly to.
export function flightOver(city, cam, far = 1) {
  const a = city.avenue, m = city.landmark;
  if (!a || !m) return null;
  return [
    spot(cam, 26, 26, 1500, 0.3, -0.12), spot(cam, 5, 5, 520, 0.12, -0.1),
    spot(cam, a.x + 6, 1, 300, -0.35, -0.09), spot(cam, a.x + 0.5, a.y + a.h - 6, 190, -0.76, -0.02),
    spot(cam, a.x + 0.5, a.y + 9, 210, -0.8, -0.03), spot(cam, m.x + m.w / 2, m.y + m.h * 0.6, 400, -0.55, -0.09),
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
