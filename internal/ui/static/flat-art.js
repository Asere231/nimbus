// The map's pictures, all of them drawn in code when they are needed. Nothing
// is loaded: the visualizer has to work with no network at all. The building
// of a resource is cast from its model in the 3D world, see flat-cast.js; what
// is drawn here is everything round it.
//
// What each one looks like, and the photograph it was modelled on, is in
// docs/CONSTANTINOPLE-CATALOGUE.md. The rules that make them one style:
//
//   the light comes from the left, so a left wall is the wall's own colour,
//   a right wall is darker and a roof is lighter;
//   every shape has the same dark porphyry outline;
//   gold is only for what an icon painter would gild.
//
// A picture stands on ONE plot, a diamond 128 by 64, and is anchored at that
// diamond's top corner. u runs down to the right and v down to the left, so
// the wall v = max faces left ("L") and the wall u = max faces right ("R").

import { SOPHIA, paintSophia } from "./flat-sophia.js";
import { cast } from "./flat-cast.js";
import { KINDS } from "./map-kinds.js";
import { MARK_SIZE } from "./art-marks.js";

export const CELL_W = 184, CELL_H = 268;
export const ANCHOR_X = 92, ANCHOR_Y = CELL_H - 80;

const INK = "#2a0b2e";
const C = {
  gold: "#d9a521", pale: "#f5d77a", glow: "#ffd76a", purple: "#5e1a5a", porphyry: "#5a1f3d",
  marble: "#eadfc4", stone: "#cdbd94", brick: "#b4573a", band: "#ddcba0", plaster: "#e8d2b0",
  tile: "#a8432b", lead: "#6f8fa3", lapis: "#1f5c99", sea: "#2f8f9b", water: "#4fa3a5",
  malachite: "#2f7d5b", leaf: "#3f7a4a", olive: "#8a9a5b", wood: "#8a5a33", dark: "#3a2230",
  clay: "#c4754a", grey: "#a89f8c", sand: "#dcb870", skin: "#e2b88c", white: "#f6eedb",
};

// Each city has its own roof; see ROOF in its table.
const PLAIN_ROOF = "#8a7750";

function shade(hex, by) {
  const n = parseInt(hex.slice(1), 16);
  const f = (v) => Math.max(0, Math.min(255, Math.round(by < 0 ? v * (1 + by) : v + (255 - v) * by)));
  return `rgb(${f(n >> 16)},${f((n >> 8) & 255)},${f(n & 255)})`;
}

// pen wraps a context whose origin is the plot's top corner. u runs down to
// the right and v down to the left, both from 0 to 1, and z is up in pixels.
function pen(g) {
  const P = (u, v, z = 0) => [(u - v) * 64, (u + v) * 32 - z];
  const p = {
    P,
    poly(points, fill, line = 1.6) {
      g.beginPath();
      points.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y)));
      g.closePath();
      if (fill) { g.fillStyle = fill; g.fill(); }
      if (line) { g.strokeStyle = INK; g.lineWidth = line; g.lineJoin = "round"; g.stroke(); }
    },
    box(u0, v0, u1, v1, z0, z1, col, top) {
      p.poly([P(u0, v1, z0), P(u1, v1, z0), P(u1, v1, z1), P(u0, v1, z1)], col);
      p.poly([P(u1, v0, z0), P(u1, v1, z0), P(u1, v1, z1), P(u1, v0, z1)], shade(col, -0.28));
      p.poly([P(u0, v0, z1), P(u1, v0, z1), P(u1, v1, z1), P(u0, v1, z1)], top || shade(col, 0.25));
    },
    // A ridge along u.
    gable(u0, v0, u1, v1, z, h, col) {
      const m = (v0 + v1) / 2;
      p.poly([P(u0, v0, z), P(u1, v0, z), P(u1, m, z + h), P(u0, m, z + h)], shade(col, -0.1));
      p.poly([P(u1, v0, z), P(u1, v1, z), P(u1, m, z + h)], shade(C.marble, -0.22));
      p.poly([P(u0, v1, z), P(u1, v1, z), P(u1, m, z + h), P(u0, m, z + h)], shade(col, 0.12));
      for (let i = 1; i < 6; i++) {
        const u = u0 + ((u1 - u0) * i) / 6;
        line([P(u, v1, z), P(u, m, z + h)], shade(col, -0.25), 1);
      }
    },
    drum(u, v, r, z0, z1, col) {
      const [x, y] = P(u, v, 0), ry = r / 2;
      g.beginPath();
      g.moveTo(x - r, y - z1); g.lineTo(x - r, y - z0);
      g.ellipse(x, y - z0, r, ry, 0, Math.PI, 0, true);
      g.lineTo(x + r, y - z1);
      g.closePath();
      g.fillStyle = col; g.fill();
      g.save(); g.clip(); g.fillStyle = shade(col, -0.28); g.fillRect(x + r * 0.15, y - z1 - ry, r, z1 - z0 + ry * 3); g.restore();
      ink(1.6);
      g.beginPath(); g.ellipse(x, y - z1, r, ry, 0, 0, Math.PI * 2); g.fillStyle = shade(col, 0.25); g.fill(); ink(1.6);
    },
    dome(u, v, r, z, h, col, cross = true) {
      const [x, y0] = P(u, v, 0), y = y0 - z;
      g.beginPath();
      g.moveTo(x - r, y);
      g.bezierCurveTo(x - r, y - h * 1.3, x + r, y - h * 1.3, x + r, y);
      g.ellipse(x, y, r, r / 2, 0, 0, Math.PI);
      g.closePath();
      g.fillStyle = col; g.fill();
      g.save(); g.clip();
      g.fillStyle = shade(col, -0.25);
      g.beginPath(); g.moveTo(x + r * 0.1, y - h * 1.3); g.quadraticCurveTo(x + r * 0.75, y - h * 0.4, x + r * 0.35, y + r); g.lineTo(x + r * 2, y + r); g.lineTo(x + r * 2, y - h * 1.3); g.fill();
      g.strokeStyle = shade(col, 0.35); g.lineWidth = 1.2;
      for (const k of [-0.75, -0.35, 0.1]) { g.beginPath(); g.moveTo(x, y - h); g.quadraticCurveTo(x + r * k * 1.2, y - h * 0.6, x + r * k, y + r * 0.45); g.stroke(); }
      g.restore();
      g.beginPath(); g.moveTo(x - r, y); g.bezierCurveTo(x - r, y - h * 1.3, x + r, y - h * 1.3, x + r, y); g.ellipse(x, y, r, r / 2, 0, 0, Math.PI); ink(1.6);
      if (cross) p.cross(x, y - h * 0.98);
    },
    cross(x, y, s = 1) {
      line([[x, y], [x, y - 12 * s]], INK, 4.2 * s); line([[x - 4 * s, y - 8 * s], [x + 4 * s, y - 8 * s]], INK, 4.2 * s);
      line([[x, y], [x, y - 12 * s]], C.pale, 2 * s); line([[x - 4 * s, y - 8 * s], [x + 4 * s, y - 8 * s]], C.pale, 2 * s);
    },
    cone(u, v, r, z, h, col) {
      const [x, y0] = P(u, v, 0), y = y0 - z;
      const outline = () => { g.beginPath(); g.moveTo(x - r, y); g.lineTo(x, y - h); g.lineTo(x + r, y); g.ellipse(x, y, r, r / 2, 0, 0, Math.PI); g.closePath(); g.lineJoin = "round"; };
      outline();
      g.fillStyle = col; g.fill();
      g.save(); g.clip(); g.fillStyle = shade(col, -0.28); g.beginPath(); g.moveTo(x, y - h); g.lineTo(x + r * 0.2, y + r); g.lineTo(x + r * 2, y + r); g.lineTo(x + r, y - h); g.fill(); g.restore();
      outline(); ink(1.6);
    },
    // arch paints an opening on a wall: side "L" is the wall v = at, "R" the
    // wall u = at. Its foot is at height z.
    arch(side, at, along, z, w, h, fill = C.dark) {
      const s = side === "L" ? 0.5 : -0.5;
      const [x, y] = side === "L" ? P(along, at, z) : P(at, along, z);
      g.save(); g.transform(1, s, 0, 1, x, y);
      g.beginPath(); g.moveTo(-w / 2, 0); g.lineTo(-w / 2, -h + w / 2); g.arc(0, -h + w / 2, w / 2, Math.PI, 0); g.lineTo(w / 2, 0); g.closePath();
      g.fillStyle = fill; g.fill(); ink(1.3); g.restore();
    },
    // patch paints a flat rectangle on a wall, for signs, bands and awnings.
    patch(side, at, along, z, w, h, fill, lw = 1.2) {
      const s = side === "L" ? 0.5 : -0.5;
      const [x, y] = side === "L" ? P(along, at, z) : P(at, along, z);
      g.save(); g.transform(1, s, 0, 1, x, y); g.fillStyle = fill; g.fillRect(-w / 2, -h, w, h);
      if (lw) { g.strokeStyle = INK; g.lineWidth = lw; g.strokeRect(-w / 2, -h, w, h); } g.restore();
    },
    column(u, v, z0, z1, col = C.marble) {
      p.drum(u, v, 3.6, z0, z1, col);
      const [x, y] = P(u, v, z1); g.fillStyle = C.gold; g.fillRect(x - 5.5, y - 4, 11, 4); g.strokeStyle = INK; g.lineWidth = 1.2; g.strokeRect(x - 5.5, y - 4, 11, 4);
    },
    flag(u, v, z, col, h = 26) {
      const [x, y] = P(u, v, z);
      line([[x, y], [x, y - h]], INK, 2.4);
      p.poly([[x, y - h], [x + 17, y - h + 5], [x, y - h + 11]], col, 1.3);
    },
    awning(side, at, along, z, w, a, b) {
      for (let i = 0; i < 5; i++) p.patch(side, at, along + ((i - 2) * w) / 5 / 64, z, w / 5, 9, i % 2 ? a : b, 1);
    },
    shadow(r = 0.5) {
      const [x, y] = P(0.5, 0.5); g.beginPath(); g.ellipse(x + 5, y + 3, r * 100, r * 50, 0, 0, 7); g.fillStyle = "rgba(42,11,46,.17)"; g.fill();
    },
  };
  const line = (pts, col, w) => {
    g.beginPath(); pts.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y)));
    g.strokeStyle = col; g.lineWidth = w; g.lineCap = "round"; g.stroke();
  };
  const ink = (w) => { g.strokeStyle = INK; g.lineWidth = w; g.stroke(); };
  p.line = line;
  p.ink = ink;
  p.g = g;
  return p;
}


const crenels = (p, u0, v0, u1, v1, z, col) => {
  for (const [u, v] of [[u0, v0], [(u0 + u1) / 2, v0], [u1, v0], [u0, (v0 + v1) / 2], [u1, (v0 + v1) / 2], [u0, v1], [(u0 + u1) / 2, v1], [u1, v1]]) {
    p.box(u - 0.035, v - 0.035, u + 0.035, v + 0.035, z, z + 7, col);
  }
};

// masonry is a wall of pale stone with courses of red brick through it, as
// the city walls and most of its churches were built.
function masonry(p, u0, v0, u1, v1, z0, z1, col = C.marble, step = 11) {
  p.box(u0, v0, u1, v1, z0, z1, col);
  const w = (u1 - u0) * 64, d = (v1 - v0) * 64;
  for (let z = z0 + 5; z < z1 - 3; z += step) {
    p.patch("L", v1, (u0 + u1) / 2, z, w - 1.5, 3.2, C.brick, 0);
    p.patch("R", u1, (v0 + v1) / 2, z, d - 1.5, 3.2, shade(C.brick, -0.25), 0);
  }
  // Joints, only a few: enough to say stone.
  p.g.strokeStyle = "rgba(42,11,46,.22)"; p.g.lineWidth = 0.7;
  for (let z = z0 + 11, r = 0; z < z1 - 2; z += step, r++) {
    for (let a = u0 + 0.06 + (r % 2) * 0.05; a < u1 - 0.02; a += 0.12) { const [x, y] = p.P(a, v1, z); p.g.beginPath(); p.g.moveTo(x, y); p.g.lineTo(x, y + 4); p.g.stroke(); }
  }
}



// person is an icon's figure in small: a tunic, a head, no face.
export function person(p, x, y, coat, extra = "", s = 1) {
  const g = p.g;
  g.beginPath(); g.moveTo(x - 4.6 * s, y); g.quadraticCurveTo(x - 4.4 * s, y - 10 * s, x, y - 11 * s); g.quadraticCurveTo(x + 4.4 * s, y - 10 * s, x + 4.6 * s, y); g.closePath(); g.fillStyle = coat; g.fill(); p.ink(1);
  g.beginPath(); g.arc(x, y - 13 * s, 2.9 * s, 0, 7); g.fillStyle = C.skin; g.fill(); p.ink(1);
  if (extra === "guard") {
    p.line([[x + 5.5 * s, y + 1], [x + 5.5 * s, y - 21 * s]], INK, 1.3);
    g.beginPath(); g.arc(x - 2.5 * s, y - 5 * s, 4 * s, 0, 7); g.fillStyle = C.tile; g.fill(); p.ink(1); p.line([[x - 2.5 * s, y - 8 * s], [x - 2.5 * s, y - 2 * s]], C.pale, 1.1); p.line([[x - 5 * s, y - 5 * s], [x, y - 5 * s]], C.pale, 1.1);
  }
  if (extra === "merchant") { g.beginPath(); g.ellipse(x + 4 * s, y - 9 * s, 3.6 * s, 3 * s, 0.4, 0, 7); g.fillStyle = "#d9bf8a"; g.fill(); p.ink(0.9); }
  if (extra === "monk") { g.beginPath(); g.arc(x, y - 14.4 * s, 3.1 * s, Math.PI, 0); g.fillStyle = C.dark; g.fill(); }
}
const at = (p, u, v, z, fn) => { const [x, y] = p.P(u, v, z); fn(x, y); };

const gold = (p, side, at_, along, z, w, h = 3.4) => p.patch(side, at_, along, z, w, h, C.gold, 0.8);

// Every picture. The names are the kinds of map-kinds.js, and then the parts
// of the city that are not resources. o is what can differ between two of a
// kind: roof (the city's), v (a pattern, 0 to 2), lit, off, real.
const PICTURES = {
  // ---- what is not a resource ----
  tree(p) { // cypress
    at(p, 0.5, 0.5, 0, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x + 3, y + 1, 11, 5, 0, 0, 7); g.fillStyle = "rgba(42,11,46,.17)"; g.fill(); p.line([[x, y], [x, y - 9]], C.wood, 4); g.beginPath(); g.moveTo(x, y - 58); g.quadraticCurveTo(x + 13, y - 22, x + 6, y - 6); g.lineTo(x - 6, y - 6); g.quadraticCurveTo(x - 13, y - 22, x, y - 58); g.fillStyle = "#2f6b45"; g.fill(); g.save(); g.clip(); g.fillStyle = "#235237"; g.fillRect(x + 2, y - 60, 14, 60); g.restore(); p.ink(1.5); for (const [a, b] of [[-4, -16], [-3, -27], [-1, -38]]) p.line([[x + a, y + b], [x + a + 3, y + b - 7]], "#6fa37a", 1.7); });
  },
  olive(p) {
    at(p, 0.5, 0.5, 0, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x + 3, y + 1, 15, 6, 0, 0, 7); g.fillStyle = "rgba(42,11,46,.17)"; g.fill(); p.line([[x - 2, y], [x - 4, y - 12]], C.wood, 4); p.line([[x + 1, y], [x + 5, y - 12]], C.wood, 3.4); g.beginPath(); for (const [dx, dy, r] of [[-9, -17, 8], [9, -17, 8], [0, -24, 10], [0, -15, 8]]) { g.moveTo(x + dx + r, y + dy); g.arc(x + dx, y + dy, r, 0, 7); } g.strokeStyle = INK; g.lineWidth = 3; g.stroke(); g.fillStyle = C.olive; g.fill(); for (const [dx, dy] of [[-8, -20], [-1, -27], [7, -19]]) { g.beginPath(); g.arc(x + dx, y + dy, 3.6, 0, 7); g.fillStyle = "#aebb7e"; g.fill(); } for (const [dx, dy] of [[-5, -14], [4, -23], [10, -14]]) { g.fillStyle = INK; g.fillRect(x + dx, y + dy, 2, 2); } });
  },
  pine(p) {
    at(p, 0.5, 0.5, 0, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x + 3, y + 1, 14, 6, 0, 0, 7); g.fillStyle = "rgba(42,11,46,.17)"; g.fill(); p.line([[x, y], [x + 1, y - 40]], INK, 5); p.line([[x, y], [x + 1, y - 40]], C.wood, 3); p.line([[x, y - 28], [x + 10, y - 40]], C.wood, 2); g.beginPath(); g.moveTo(x - 23, y - 38); g.quadraticCurveTo(x - 19, y - 55, x, y - 56); g.quadraticCurveTo(x + 21, y - 55, x + 24, y - 38); g.quadraticCurveTo(x, y - 33, x - 23, y - 38); g.closePath(); g.fillStyle = C.leaf; g.fill(); p.ink(1.5); p.line([[x - 13, y - 46], [x - 3, y - 50]], "#7dab70", 2.4); });
  },
  fountain(p) {
    at(p, 0.5, 0.5, 0, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x, y, 22, 11, 0, 0, 7); g.fillStyle = C.marble; g.fill(); p.ink(1.5); g.beginPath(); g.ellipse(x, y - 5, 20, 10, 0, 0, 7); g.fillStyle = C.white; g.fill(); p.ink(1.3); g.beginPath(); g.ellipse(x, y - 5, 16, 7.6, 0, 0, 7); g.fillStyle = C.water; g.fill(); }); p.drum(0.5, 0.5, 4, 5, 22, C.marble); at(p, 0.5, 0.5, 22, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x, y - 6, 5, 8, 0, 0, 7); g.fillStyle = C.gold; g.fill(); p.ink(1.2); for (const s of [-1, 1]) { g.beginPath(); g.moveTo(x, y - 3); g.quadraticCurveTo(x + 9 * s, y - 6, x + 12 * s, y + 15); g.strokeStyle = "#dff3f2"; g.lineWidth = 1.6; g.stroke(); } });
  },
  stele(p) { p.box(0.42, 0.42, 0.58, 0.58, 0, 4, C.stone); p.box(0.45, 0.45, 0.55, 0.55, 4, 22, C.white); at(p, 0.5, 0.55, 15, (x, y) => { p.line([[x, y - 4], [x, y + 4]], C.tile, 1.5); p.line([[x - 3, y - 2], [x + 3, y + 1]], C.tile, 1.5); }); },
  bollard(p) { p.drum(0.5, 0.5, 3.4, 0, 9, C.dark); p.drum(0.5, 0.5, 4.4, 9, 11, C.dark); },
  // One plot of the colonnade along a main street.
  colonnade(p, o) {
    for (const u of [0.02, 0.35, 0.68]) p.column(u, 0.5, 0, 25);
    p.box(-0.06, 0.4, 0.94, 0.6, 25, 29, C.white); p.poly([p.P(-0.06, 0.36, 34), p.P(0.94, 0.36, 34), p.P(0.94, 0.64, 28), p.P(-0.06, 0.64, 28)], o.roof);
    at(p, 0.52, 0.6, 19, (x, y) => { p.line([[x, y - 7], [x, y]], INK, 1); p.g.beginPath(); p.g.arc(x, y + 1, 2.6, 0, 7); p.g.fillStyle = C.glow; p.g.fill(); p.ink(0.9); });
  },
  // One plot of wall along u at v = 0, and one along v at u = 0. The wall is
  // double: a low one and a moat lie before the high one.
  wallU: (p) => wall(p, 0, -0.07, 1, 0.07),
  wallV: (p) => wall(p, -0.07, 0, 0.07, 1),
  outerU: (p) => outer(p, 0, 0.3, 1, 0.36),
  outerV: (p) => outer(p, 0.3, 0, 0.36, 1),
  tower(p, o) {
    masonry(p, -0.17, -0.17, 0.17, 0.17, 0, 46, C.marble, 12);
    p.arch("L", 0.17, 0, 28, 5, 10, C.dark); p.arch("R", 0.17, 0, 28, 5, 10, C.dark);
    p.box(-0.2, -0.2, 0.2, 0.2, 46, 50, C.stone); p.cone(0, 0, 17, 50, 21, o.roof); p.line([p.P(0, 0, 70), p.P(0, 0, 79)], INK, 2); at(p, 0, 0, 79, (x, y) => p.poly([[x, y], [x + 10, y + 3], [x, y + 6]], C.gold, 1));
  },
  towerFlat(p) { masonry(p, -0.13, -0.13, 0.13, 0.13, 0, 40, C.marble, 12); p.arch("L", 0.13, 0, 24, 4, 9, C.dark); p.arch("R", 0.13, 0, 24, 4, 9, C.dark); crenels(p, -0.11, -0.11, 0.11, 0.11, 40, C.marble); },
  gateU(p) { // the Golden Gate
    wall(p, 0, -0.07, 1, 0.07);
    p.box(0.02, -0.16, 0.24, 0.16, 0, 52, C.white); p.box(0.24, -0.1, 0.76, 0.1, 0, 40, C.white);
    for (const [a, w, h] of [[0.33, 6, 18], [0.5, 11, 28], [0.67, 6, 18]]) { p.arch("L", 0.1, a, 0, w + 4, h + 3, C.gold); p.arch("L", 0.1, a, 0, w, h, C.dark); if (a === 0.5) for (const k of [0.455, 0.545]) p.patch("L", 0.12, k, 0, 4, 18, C.gold, 0.9); }
    gold(p, "L", 0.1, 0.5, 34, 33);
    at(p, 0.5, 0, 41, (x, y) => { for (const k of [-10, -3.4, 3.4, 10]) { p.g.beginPath(); p.g.ellipse(x + k, y - 5 + k * 0.5, 3.6, 2.6, 0, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(0.9); p.line([[x + k + 2, y - 6 + k * 0.5], [x + k + 4, y - 11 + k * 0.5]], INK, 3); p.line([[x + k + 2, y - 6 + k * 0.5], [x + k + 4, y - 11 + k * 0.5]], C.gold, 1.6); } });
    p.box(0.76, -0.16, 0.98, 0.16, 0, 52, C.white); for (const a of [0.13, 0.87]) { gold(p, "L", 0.16, a, 40, 14); p.arch("L", 0.16, a, 22, 4, 10, C.dark); }
    crenels(p, 0.05, -0.12, 0.21, 0.12, 52, C.white); crenels(p, 0.79, -0.12, 0.95, 0.12, 52, C.white);
  },
  scaffold(p) {
    const w = C.wood;
    for (const [u, v] of [[0.06, 0.94], [0.36, 0.94], [0.66, 0.94], [0.94, 0.94], [0.94, 0.62], [0.94, 0.32], [0.94, 0.06]]) { p.line([p.P(u, v), p.P(u, v, 72)], INK, 4); p.line([p.P(u, v), p.P(u, v, 72)], w, 2.4); }
    for (const z of [22, 46, 68]) { for (const [c, k] of [[INK, 4], [C.sand, 2.4]]) { p.line([p.P(0.03, 0.94, z), p.P(0.97, 0.94, z)], c, k); p.line([p.P(0.94, 0.03, z), p.P(0.94, 0.97, z)], c, k); } }
    p.line([p.P(0.06, 0.94), p.P(0.36, 0.94, 46)], w, 2); p.line([p.P(0.94, 0.62, 46), p.P(0.94, 0.32)], w, 2); for (let i = 1; i < 6; i++) p.line([p.P(0.68, 0.96, i * 8), p.P(0.76, 0.96, i * 8)], w, 1.6);
    p.line([p.P(0.5, 0.94, 68), p.P(0.5, 0.94, 104)], INK, 4.4); p.line([p.P(0.5, 0.94, 68), p.P(0.5, 0.94, 104)], w, 2.6); p.line([p.P(0.36, 0.94, 92), p.P(0.86, 0.94, 108)], INK, 4); p.line([p.P(0.36, 0.94, 92), p.P(0.86, 0.94, 108)], w, 2.2); p.line([p.P(0.86, 0.94, 108), p.P(0.86, 0.94, 82)], INK, 1.2); p.box(0.8, 0.9, 0.92, 0.98, 74, 82, C.stone);
  },
  ruins(p) {
    p.shadow(0.4);
    p.box(0.16, 0.2, 0.42, 0.3, 0, 22, C.stone); p.poly([p.P(0.16, 0.3, 22), p.P(0.26, 0.3, 32), p.P(0.32, 0.3, 24), p.P(0.42, 0.3, 22)], C.stone, 1.2); p.box(0.16, 0.3, 0.26, 0.72, 0, 9, C.stone); p.arch("L", 0.3, 0.33, 0, 7, 15, C.dark);
    p.box(0.62, 0.26, 0.78, 0.4, 0, 13, C.brick); p.drum(0.6, 0.66, 6, 0, 24, C.marble); p.drum(0.82, 0.62, 6, 0, 8, C.marble);
    for (const [u, v, s] of [[0.44, 0.76, 0.09], [0.56, 0.88, 0.06], [0.3, 0.86, 0.07], [0.76, 0.8, 0.08]]) p.box(u, v, u + s, v + s, 0, s * 70, C.stone);
    for (const [u, v] of [[0.2, 0.8], [0.5, 0.6], [0.7, 0.74], [0.9, 0.5], [0.4, 0.94], [0.52, 0.4]]) at(p, u, v, 0, (x, y) => { for (const k of [-3, 0, 3]) p.line([[x, y], [x + k, y - 8 + Math.abs(k)]], C.leaf, 1.6); });
  },
  smoke(p) {
    at(p, 0.5, 0.5, 46, (x, y) => { [[0, 0, 14], [10, -18, 17], [-3, -38, 20], [10, -60, 15]].forEach(([dx, dy, r], i) => { p.g.beginPath(); p.g.arc(x + dx, y + dy, r, 0, 7); p.g.fillStyle = ["#3a2230", "#51404a", "#6b5c64", "#8b7f84"][i]; p.g.fill(); p.ink(1.5); }); p.poly([[x - 13, y + 20], [x - 8, y - 5], [x - 1, y + 8], [x + 6, y - 9], [x + 13, y + 20]], "#e0582f"); p.poly([[x - 5, y + 20], [x, y + 6], [x + 6, y + 20]], C.pale, 0); });
    at(p, 0.02, 0.98, 0, (x, y) => { p.line([[x, y], [x, y - 62]], INK, 4); p.line([[x, y], [x, y - 62]], C.wood, 2); p.poly([[x, y - 62], [x + 24, y - 58], [x + 18, y - 50], [x + 24, y - 41], [x, y - 44]], "#b3261e"); p.line([[x + 5, y - 57], [x + 12, y - 47]], "#fff", 2.2); p.line([[x + 12, y - 57], [x + 5, y - 47]], "#fff", 2.2); });
  },
  halo(p) {
    const [x, y] = p.P(0.5, 0.5, 34), g = p.g;
    for (let i = 0; i < 36; i++) { const a = (i / 36) * Math.PI * 2; p.line([[x + Math.cos(a) * 66, y + Math.sin(a) * 66], [x + Math.cos(a) * 78, y + Math.sin(a) * 78]], i % 2 ? C.gold : C.brick, 3); }
    g.beginPath(); g.arc(x, y, 65, 0, 7); g.fillStyle = "rgba(245,215,122,.34)"; g.fill(); g.strokeStyle = C.gold; g.lineWidth = 6; g.stroke();
    g.beginPath(); g.arc(x, y, 69, 0, 7); p.ink(1.6); g.beginPath(); g.arc(x, y, 61, 0, 7); p.ink(1);
  },
  standard(p) {
    const [x, y] = p.P(0.5, 0.5); p.line([[x, y], [x, y - 92]], INK, 4.5); p.line([[x, y], [x, y - 92]], C.gold, 2.2);
    p.poly([[x - 19, y - 86], [x + 19, y - 86], [x + 19, y - 42], [x, y - 34], [x - 19, y - 42]], "#ffffff"); p.cross(x, y - 90, 0.9);
  },
  // ---- what moves ----
  ship(p) { hull(p, ...p.P(0.5, 0.5), C.wood, C.white, 1.25, C.tile, true); },
  galley(p) {
    const [x, y] = p.P(0.5, 0.5), g = p.g;
    for (let i = 0; i < 9; i++) p.line([[x - 40 + i * 9, y - 4], [x - 47 + i * 9, y + 9]], C.wood, 1.7);
    g.beginPath(); g.moveTo(x - 50, y - 16); g.quadraticCurveTo(x - 44, y + 4, x - 30, y + 4); g.lineTo(x + 40, y + 3); g.lineTo(x + 58, y - 4); g.lineTo(x + 40, y - 7); g.quadraticCurveTo(x - 20, y - 5, x - 42, y - 9); g.quadraticCurveTo(x - 46, y - 24, x - 38, y - 27); g.quadraticCurveTo(x - 52, y - 27, x - 50, y - 16); g.closePath(); g.fillStyle = "#7a3a24"; g.fill(); p.ink(1.5); p.line([[x - 40, y - 3], [x + 40, y - 2]], C.gold, 1.6);
    p.line([[x + 2, y - 6], [x + 2, y - 50]], INK, 2.8); g.beginPath(); g.moveTo(x - 20, y - 24); g.quadraticCurveTo(x + 8, y - 26, x + 26, y - 62); g.quadraticCurveTo(x + 28, y - 34, x + 12, y - 14); g.quadraticCurveTo(x - 6, y - 14, x - 20, y - 24); g.closePath(); g.fillStyle = C.white; g.fill(); p.ink(1.5); p.cross(x + 9, y - 24, 1.1);
  },
  gull(p) { const [x, y] = p.P(0.5, 0.5); p.g.beginPath(); p.g.moveTo(x - 13, y - 4); p.g.quadraticCurveTo(x - 6, y - 11, x, y - 3); p.g.quadraticCurveTo(x + 6, y - 11, x + 13, y - 4); p.g.quadraticCurveTo(x + 6, y - 6, x, y + 2); p.g.quadraticCurveTo(x - 6, y - 6, x - 13, y - 4); p.g.fillStyle = "#fff"; p.g.fill(); p.ink(1.1); },
  puff(p) { const [x, y] = p.P(0.5, 0.5); p.g.beginPath(); p.g.arc(x, y, 9, 0, 7); p.g.fillStyle = "#fff"; p.g.fill(); },
  beam(p) { const [x, y] = p.P(0.5, 0.5), g = p.g, f = g.createLinearGradient(x, y, x + 86, y); f.addColorStop(0, "rgba(255,226,140,.85)"); f.addColorStop(1, "rgba(255,226,140,0)"); g.beginPath(); g.moveTo(x, y - 2); g.lineTo(x + 86, y - 15); g.lineTo(x + 86, y + 15); g.lineTo(x, y + 2); g.closePath(); g.fillStyle = f; g.fill(); },
  crest(p) { const [x, y] = p.P(0.5, 0.5); for (const [dx, dy, s] of [[-12, 0, 1], [10, 4, 0.7]]) { p.g.beginPath(); p.g.moveTo(x + dx - 11 * s, y + dy - 5 * s); p.g.quadraticCurveTo(x + dx - 3 * s, y + dy - 8 * s, x + dx, y + dy); p.g.quadraticCurveTo(x + dx + 4 * s, y + dy - 2 * s, x + dx + 12 * s, y + dy + 5 * s); p.g.strokeStyle = "#e9f4ee"; p.g.lineWidth = 2; p.g.lineCap = "round"; p.g.stroke(); } },
  citizen0: (p) => person(p, ...p.P(0.5, 0.5), C.lapis, "", 1.25),
  citizen1: (p) => person(p, ...p.P(0.5, 0.5), C.tile, "merchant", 1.25),
  citizen2: (p) => person(p, ...p.P(0.5, 0.5), C.dark, "monk", 1.25),
  citizen3: (p) => person(p, ...p.P(0.5, 0.5), C.malachite, "", 1.25),
  citizen4: (p) => person(p, ...p.P(0.5, 0.5), C.gold, "", 1.15),
};

function wall(p, u0, v0, u1, v1) { masonry(p, u0, v0, u1, v1, 0, 28, C.marble, 11); const u = u1 - u0 > 0.5; for (const a of [0.12, 0.37, 0.62, 0.87]) { if (u) p.box(a - 0.06, v0, a + 0.06, v1, 28, 34, C.marble); else p.box(u0, a - 0.06, u1, a + 0.06, 28, 34, C.marble); } }
function outer(p, u0, v0, u1, v1) { p.box(u0, v0, u1, v1, 0, 11, C.stone); const u = u1 - u0 > 0.5; if (u) p.patch("L", v1, 0.5, 4, 63, 2.6, C.brick, 0); else p.patch("R", u1, 0.5, 4, 63, 2.6, shade(C.brick, -0.25), 0); for (const a of [0.12, 0.37, 0.62, 0.87]) { if (u) p.box(a - 0.05, v0, a + 0.05, v1, 11, 15, C.stone); else p.box(u0, a - 0.05, u1, a + 0.05, 11, 15, C.stone); } }

function hull(p, x, y, wood, sail, s, flag, lateen) {
  const g = p.g;
  g.beginPath(); g.moveTo(x - 27 * s, y - 12 * s); g.quadraticCurveTo(x - 20 * s, y + 8 * s, x, y + 8 * s); g.quadraticCurveTo(x + 20 * s, y + 7 * s, x + 30 * s, y - 16 * s); g.quadraticCurveTo(x, y - 1 * s, x - 27 * s, y - 12 * s); g.closePath();
  g.fillStyle = wood; g.fill(); p.ink(1.5);
  for (const k of [2, 5]) { g.beginPath(); g.moveTo(x - (22 - k) * s, y + (k - 4) * s); g.quadraticCurveTo(x, y + (k + 3) * s, x + (24 - k) * s, y + (k - 6) * s); g.strokeStyle = "rgba(42,11,46,.45)"; g.lineWidth = 1; g.stroke(); }
  p.line([[x, y - 3 * s], [x, y - 46 * s]], INK, 2.6);
  g.beginPath();
  if (lateen) { g.moveTo(x - 18 * s, y - 16 * s); g.quadraticCurveTo(x + 6 * s, y - 24 * s, x + 17 * s, y - 52 * s); g.quadraticCurveTo(x + 24 * s, y - 28 * s, x + 14 * s, y - 9 * s); g.quadraticCurveTo(x - 4 * s, y - 8 * s, x - 18 * s, y - 16 * s); } else { g.moveTo(x - 16 * s, y - 40 * s); g.lineTo(x + 15 * s, y - 43 * s); g.quadraticCurveTo(x + 26 * s, y - 28 * s, x + 17 * s, y - 13 * s); g.lineTo(x - 13 * s, y - 11 * s); g.quadraticCurveTo(x - 7 * s, y - 26 * s, x - 16 * s, y - 40 * s); }
  g.closePath(); g.fillStyle = sail; g.fill(); p.ink(1.5);
  p.cross(x + 5 * s, y - 20 * s, 0.95 * s);
  if (flag) p.poly([[x, y - 46 * s], [x - 13 * s, y - 43 * s], [x, y - 40 * s]], flag, 1);
}


// Scenery that is cast from its model too: it is a building, and no resource.
const CASTS = ["parish0", "parish1", "bathhouse"];

// An atlas paints a picture the first time it is asked for. Most of a map is
// a few kinds repeated, so a page of twenty holds almost any of them.
const BIG = { sophia: (p) => paintSophia(p), sophiaGlow: (p) => paintSophia(p, { glow: true }) };
// MARKS are the landmarks of the other cities: how many plots each has, and
// the canvas it is cast on, which is larger than a plot's.
const SMALLER = 0.8; // as Hagia Sophia is smaller here than her true size
export const MARKS = Object.fromEntries(Object.entries(MARK_SIZE).map(([kind, [x, z]]) => {
  const w = Math.ceil((x * SMALLER) / 24), h = Math.ceil((z * SMALLER) / 24) + (z < 40 ? 1 : 0), high = 90;
  return [kind, { w, h, cellW: (w + h) * 64 + 24, cellH: (w + h) * 32 + high + 12, ax: h * 64 + 12, ay: high }];
}));
const ACROSS = 5, DOWN = 4;
export function createAtlas(makeCanvas, sharp) {
  const pages = [], cells = new Map();
  let used = ACROSS * DOWN, open = -1; // the page being filled
  return {
    sharp, pages,
    get(name, o = {}) {
      const look = { roof: o.roof || PLAIN_ROOF, v: o.v || 0, lit: Boolean(o.lit), off: Boolean(o.off) };
      const key = [name, ...Object.values(look)].join("|");
      let cell = cells.get(key);
      if (cell) return cell;
      if (BIG[name]) {
        // Too large for a page of its fellows: it has one to itself.
        const b = SOPHIA, canvas = makeCanvas(b.cellW * sharp, b.cellH * sharp), g = canvas.getContext("2d");
        g.scale(sharp, sharp); g.translate(b.ax, b.ay);
        BIG[name](pen(g));
        const at = pages.push({ canvas, dirty: true }) - 1;
        cell = { page: at, x: 0, y: 0, w: canvas.width, h: canvas.height, ax: b.ax / b.cellW, ay: b.ay / b.cellH };
        cells.set(key, cell);
        return cell;
      }
      if (MARKS[name]) {
        const b = MARKS[name], canvas = cast(makeCanvas, name, { ...look, lit: true }, { w: b.cellW, h: b.cellH, x: b.ax + ((b.w - b.h) / 2) * 64, y: b.ay + ((b.w + b.h) / 2) * 32, k: SMALLER }, sharp).canvas;
        cell = { page: pages.push({ canvas, dirty: true }) - 1, x: 0, y: 0, w: canvas.width, h: canvas.height, ax: b.ax / b.cellW, ay: b.ay / b.cellH };
        cells.set(key, cell);
        return cell;
      }
      if (used === ACROSS * DOWN) { pages.push({ canvas: makeCanvas(ACROSS * CELL_W * sharp, DOWN * CELL_H * sharp), dirty: true }); used = 0; open = pages.length - 1; }
      const page = pages[open], g = page.canvas.getContext("2d");
      const x = (used % ACROSS) * CELL_W, y = Math.floor(used / ACROSS) * CELL_H;
      used++;
      g.save(); g.scale(sharp, sharp);
      g.beginPath(); g.rect(x + 1, y + 1, CELL_W - 2, CELL_H - 2); g.clip();
      g.translate(x + ANCHOR_X, y + ANCHOR_Y);
      if (PICTURES[name]) PICTURES[name](pen(g), look);
      else {
        // A resource's building is the one of the 3D world, on its shadow.
        const kind = KINDS[name] || CASTS.includes(name) ? name : "building", { canvas, reach } = cast(makeCanvas, kind, look, { w: CELL_W, h: CELL_H, x: ANCHOR_X, y: ANCHOR_Y + 32 }, sharp);
        pen(g).shadow(Math.min(0.6, 0.06 + reach / 24));
        g.drawImage(canvas, -ANCHOR_X, -ANCHOR_Y, CELL_W, CELL_H);
      }
      if (look.off) { // in shade, whatever it is
        g.globalCompositeOperation = "source-atop"; g.fillStyle = "rgba(38,22,58,.42)"; g.fillRect(-ANCHOR_X, -ANCHOR_Y, CELL_W, CELL_H);
      }
      g.restore();
      page.dirty = true;
      cell = { page: open, x: x * sharp, y: y * sharp, w: CELL_W * sharp, h: CELL_H * sharp, ax: ANCHOR_X / CELL_W, ay: ANCHOR_Y / CELL_H };
      cells.set(key, cell);
      return cell;
    },
  };
}

export const pictureNames = () => [...Object.keys(PICTURES), ...Object.keys(BIG), ...Object.keys(KINDS), ...CASTS, ...Object.keys(MARKS)];

// paintTesserae is the floor: small glass tiles laid along the map's own
// diagonals, each a little lighter or darker than the next. It is grey, and
// takes its colour from whatever it is laid on. It repeats without a seam.
export function paintTesserae(makeCanvas) {
  const canvas = makeCanvas(512, 256);
  const g = canvas.getContext("2d");
  g.fillStyle = "#c9c9c9"; g.fillRect(0, 0, 512, 256);
  let seed = 7;
  const next = () => (seed = (Math.imul(seed, 1103515245) + 12345) >>> 0) / 2 ** 32;
  const N = 32, w = 16, h = 8; // 32 tiles along each axis make one repeat
  const tone = [];
  for (let i = 0; i < N * N; i++) tone.push(214 + Math.floor(next() * 41));
  for (let a = -N; a < 2 * N; a++) for (let b = -N; b < 2 * N; b++) {
    const x = (a - b) * (w / 2) + 256, y = (a + b) * (h / 2);
    if (x < -w || x > 512 + w || y < -h || y > 256 + h) continue;
    // The same tile again half a repeat away, or the seam would show.
    const v = tone[(((a % N) + N) % N) * N + (((b % N) + N) % N)];
    g.fillStyle = `rgb(${v},${v},${v})`;
    g.beginPath(); g.moveTo(x, y + 0.7); g.lineTo(x + w / 2 - 1.2, y + h / 2); g.lineTo(x, y + h - 0.7); g.lineTo(x - w / 2 + 1.2, y + h / 2); g.fill();
  }
  return canvas;
}

