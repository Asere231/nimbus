// The map's pictures, all of them drawn here, in code, when they are needed.
// Nothing is loaded: the visualizer has to work with no network at all.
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

import { SOPHIA, paintSophia } from "./map-sophia.js";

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

// Windows and doors say whether anything is going on inside.
const pane = (o) => (o.off ? C.wood : o.lit ? C.glow : C.dark);
const door = (o, col = C.wood) => (o.off ? C.dark : col);
function shutters(p, side, at, along, z, w, h, o) {
  p.arch(side, at, along, z, w, h, pane(o));
  if (!o.off) { const k = w / 64; p.patch(side, at, along - k * 0.72, z, w * 0.38, h - 2, C.malachite, 0.9); p.patch(side, at, along + k * 0.72, z, w * 0.38, h - 2, C.malachite, 0.9); }
}

function amphora(p, u, v, z = 0, s = 1) {
  const [x, y] = p.P(u, v, z), g = p.g;
  g.beginPath(); g.moveTo(x, y); g.bezierCurveTo(x - 7 * s, y - 6 * s, x - 6 * s, y - 14 * s, x - 2 * s, y - 15 * s); g.lineTo(x - 2.4 * s, y - 19 * s); g.lineTo(x + 2.4 * s, y - 19 * s); g.lineTo(x + 2 * s, y - 15 * s); g.bezierCurveTo(x + 6 * s, y - 14 * s, x + 7 * s, y - 6 * s, x, y); g.closePath();
  g.fillStyle = C.clay; g.fill(); p.ink(1.1);
  g.beginPath(); g.arc(x - 3.4 * s, y - 15.5 * s, 2 * s, 0.5, 4.4); g.stroke(); g.beginPath(); g.arc(x + 3.4 * s, y - 15.5 * s, 2 * s, -1.2, 2.6); g.stroke();
}
function sack(p, u, v) { const [x, y] = p.P(u, v), g = p.g; g.beginPath(); g.moveTo(x - 6, y); g.quadraticCurveTo(x - 7, y - 9, x - 1, y - 10); g.lineTo(x - 2, y - 13); g.lineTo(x + 3, y - 13); g.lineTo(x + 2, y - 10); g.quadraticCurveTo(x + 8, y - 8, x + 6, y); g.closePath(); g.fillStyle = "#d9bf8a"; g.fill(); p.ink(1.1); }
const crate = (p, u, v, z = 0, s = 0.13, h = 11) => { p.box(u, v, u + s, v + s, z, z + h, C.wood); p.patch("L", v + s, u + s / 2, z + h * 0.35, s * 64, 2, shade(C.wood, 0.35), 0); };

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

// tambour is a dome's drum with windows round it.
function tambour(p, u, v, r, z0, z1, col, o) {
  p.drum(u, v, r, z0, z1, col);
  const n = Math.max(3, Math.round(r / 5)), [x, y] = p.P(u, v, 0), g = p.g;
  for (let i = 0; i < n; i++) {
    const a = Math.PI * (0.1 + (0.8 * i) / (n - 1)), wx = x - Math.cos(a) * r * 0.86, wy = y - z0 + Math.sin(a) * r * 0.43, w = 2.8 * Math.max(0.5, Math.sin(a)), h = (z1 - z0) * 0.6;
    g.beginPath(); g.moveTo(wx - w / 2, wy - 2); g.lineTo(wx - w / 2, wy - h); g.arc(wx, wy - h, w / 2, Math.PI, 0); g.lineTo(wx + w / 2, wy - 2); g.closePath(); g.fillStyle = pane(o); g.fill(); p.ink(0.7);
  }
}
// vault is a barrel roof along u.
function vault(p, u0, v0, u1, v1, z, h, col) {
  const n = 8, m = (v0 + v1) / 2, r = (v1 - v0) / 2, at_ = (i) => { const a = (Math.PI * i) / n; return [m - Math.cos(a) * r, z + Math.sin(a) * h]; };
  for (let i = 0; i < n; i++) { const [a, za] = at_(i), [b, zb] = at_(i + 1); p.poly([p.P(u0, a, za), p.P(u1, a, za), p.P(u1, b, zb), p.P(u0, b, zb)], shade(col, i < n / 2 ? -0.12 + i * 0.05 : 0.2 - (i - n / 2) * 0.07), 0); }
  p.poly([...Array(n + 1).keys()].map((i) => p.P(u1, ...at_(i))), shade(C.marble, -0.22), 1.4);
  p.line([p.P(u0, v1, z), p.P(u1, v1, z)], INK, 1.5); p.line([p.P(u0, at_(4)[0], at_(4)[1]), p.P(u1, at_(4)[0], at_(4)[1])], shade(col, -0.3), 1);
  for (let k = 1; k < 5; k++) { const u = u0 + ((u1 - u0) * k) / 5; p.g.beginPath(); for (let i = 3; i <= n; i++) { const [a, za] = at_(i), [x, y] = p.P(u, a, za); if (i === 3) p.g.moveTo(x, y); else p.g.lineTo(x, y); } p.g.strokeStyle = shade(col, -0.28); p.g.lineWidth = 0.9; p.g.stroke(); }
}
const gold = (p, side, at_, along, z, w, h = 3.4) => p.patch(side, at_, along, z, w, h, C.gold, 0.8);

// Every picture. The names are the kinds of map-kinds.js, and then the parts
// of the city that are not resources. o is what can differ between two of a
// kind: roof (the city's), v (a pattern, 0 to 2), lit, off, real.
const PICTURES = {
  // ---- compute ----
  monastery(p, o) {
    p.shadow(0.66);
    masonry(p, 0.03, 0.08, 0.97, 0.92, 0, 34);
    for (const a of [0.16, 0.3, 0.7, 0.84]) p.arch("L", 0.92, a, 8, 7, 18, pane(o));
    for (const a of [0.2, 0.38, 0.62, 0.8]) p.arch("R", 0.97, a, 8, 6.5, 18, pane(o));
    p.arch("L", 0.92, 0.5, 0, 17, 28, C.gold); p.arch("L", 0.92, 0.5, 0, 12.5, 24, o.off ? C.dark : C.purple);
    if (o.lit) p.arch("L", 0.92, 0.5, 0, 5, 16, C.glow);
    p.patch("L", 0.92, 0.5, 33, 58, 3.4, C.tile, 0.8); p.patch("R", 0.97, 0.5, 33, 52, 3.4, shade(C.tile, -0.25), 0.8);
    p.gable(0.1, 0.36, 0.95, 0.66, 34, 12, o.roof);
    for (const [u, v] of [[0.2, 0.22], [0.82, 0.24], [0.2, 0.8]]) { tambour(p, u, v, 11, 34, 44, C.marble, o); p.dome(u, v, 12, 44, 11, o.roof, false); }
    masonry(p, 0.28, 0.28, 0.72, 0.72, 34, 52, C.marble, 9);
    tambour(p, 0.5, 0.5, 26, 53, 69, C.marble, o);
    p.dome(0.5, 0.5, 28, 70, 30, o.roof);
    tambour(p, 0.82, 0.8, 11, 34, 44, C.marble, o); p.dome(0.82, 0.8, 12, 44, 11, o.roof, false);
    // The bell arch beside the door.
    p.box(0.02, 0.94, 0.14, 1.0, 0, 34, C.marble); p.arch("L", 1.0, 0.08, 18, 5, 11, C.dark); at(p, 0.08, 1.0, 21, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 2.3, Math.PI, 0); p.g.lineTo(x + 3, y + 3); p.g.lineTo(x - 3, y + 3); p.g.closePath(); p.g.fillStyle = C.gold; p.g.fill(); p.ink(0.8); });
  },
  refectory(p, o) {
    p.shadow(0.52);
    p.drum(0.86, 0.5, 13, 0, 24, C.plaster); p.dome(0.86, 0.5, 14, 24, 10, o.roof, false);
    p.box(0.04, 0.28, 0.82, 0.74, 0, 27, C.plaster);
    p.patch("L", 0.74, 0.43, 23, 49, 3.2, C.brick, 0);
    for (const a of [0.12, 0.24, 0.52, 0.64, 0.75]) p.arch("L", 0.74, a, 9, 5.5, 13, pane(o));
    p.arch("L", 0.74, 0.38, 0, 9, 18, door(o));
    p.gable(0.01, 0.24, 0.85, 0.78, 27, 17, o.roof);
    p.box(0.18, 0.4, 0.26, 0.48, 38, 53, C.brick);
    at(p, 0.6, 0.9, 0, (x, y) => person(p, x, y, C.dark, "monk"));
  },
  dormitory(p, o) {
    p.shadow(0.52);
    masonry(p, 0.06, 0.26, 0.94, 0.7, 0, 19);
    for (const a of [0.16, 0.38, 0.62, 0.84]) p.arch("L", 0.7, a, 0, 8, 14, door(o));
    p.box(0.06, 0.26, 0.94, 0.7, 19, 38, C.plaster);
    for (const a of [0.16, 0.38, 0.62, 0.84]) p.arch("L", 0.7, a, 23, 6, 10, pane(o));
    p.arch("R", 0.94, 0.48, 23, 7, 11, pane(o));
    p.box(0.04, 0.7, 0.96, 0.82, 18, 21, C.wood);
    for (const a of [0.06, 0.28, 0.5, 0.72, 0.94]) p.line([p.P(a, 0.82, 0), p.P(a, 0.82, 38)], shade(C.wood, -0.2), 2.4);
    p.line([p.P(0.05, 0.82, 27), p.P(0.95, 0.82, 27)], C.wood, 1.8);
    p.gable(0.02, 0.22, 0.98, 0.84, 38, 13, o.roof);
    p.flag(0.1, 0.5, 49, o.roof, 20);
  },
  insula(p, o) {
    p.shadow(0.48);
    const b = "#c06a45";
    p.box(0.12, 0.14, 0.88, 0.86, 0, 100, b);
    for (const z of [22, 47, 72, 96]) { p.patch("L", 0.86, 0.5, z, 48.6, 3, C.band, 0.6); p.patch("R", 0.88, 0.5, z, 46, 3, shade(C.band, -0.25), 0.6); }
    for (const a of [0.25, 0.5, 0.75]) p.arch("L", 0.86, a, 0, 11, 19, a === 0.5 ? door(o) : o.off ? C.wood : C.dark);
    for (const z of [28, 53, 78]) { for (const a of [0.22, 0.4, 0.6, 0.78]) p.arch("L", 0.86, a, z, 6, 13, pane(o)); for (const a of [0.28, 0.5, 0.72]) p.arch("R", 0.88, a, z, 6, 13, pane(o)); }
    for (const a of [0.31, 0.69]) { p.box(a - 0.14, 0.86, a + 0.14, 0.95, 49, 52, C.wood); p.line([p.P(a - 0.14, 0.95, 59), p.P(a + 0.14, 0.95, 59)], INK, 1.4); for (const k of [-0.14, 0, 0.14]) p.line([p.P(a + k, 0.95, 52), p.P(a + k, 0.95, 59)], INK, 1.1); }
    if (!o.off) { p.line([p.P(0.2, 0.9, 74), p.P(0.8, 0.9, 74)], INK, 0.9); [[0.28, C.white], [0.42, o.roof], [0.55, C.pale], [0.69, C.white]].forEach(([a, c]) => p.patch("L", 0.9, a, 65, 6, 9, c, 0.8)); }
    p.box(0.09, 0.11, 0.91, 0.89, 100, 106, C.band);
    p.box(0.5, 0.25, 0.75, 0.5, 106, 116, C.plaster); p.gable(0.47, 0.22, 0.78, 0.53, 116, 8, o.roof);
  },
  cell(p, o) {
    p.shadow(0.3);
    p.drum(0.5, 0.52, 23, 0, 18, C.white);
    p.dome(0.5, 0.52, 25, 19, 18, o.roof, false);
    at(p, 0.5, 0.52, 0, (x, y) => {
      const g = p.g; g.beginPath(); g.moveTo(x - 13, y + 10); g.lineTo(x - 13, y - 3); g.arc(x - 8, y - 3, 5, Math.PI, 0); g.lineTo(x - 3, y + 11.5); g.closePath(); g.fillStyle = pane({ ...o, off: o.off }); g.fill(); p.ink(1.2);
      p.line([[x + 7, y - 5], [x + 7, y + 3]], C.tile, 1.6); p.line([[x + 4, y - 2.5], [x + 10, y - 2.5]], C.tile, 1.6);
      p.line([[x, y - 38], [x, y - 46]], INK, 2.2);
    });
  },
  house(p, o) {
    p.shadow(0.5);
    const wall = [C.marble, C.plaster, C.band][o.v];
    if (o.v === 1) {
      // Two gables at an angle, the yard in the corner between them.
      p.box(0.5, 0.12, 0.9, 0.56, 0, 27, wall); p.arch("R", 0.9, 0.34, 9, 7, 12, pane(o)); p.gable(0.46, 0.09, 0.94, 0.6, 27, 13, o.roof);
      masonry(p, 0.1, 0.3, 0.62, 0.84, 0, 38, wall, 14);
      p.arch("L", 0.84, 0.24, 0, 10, 19, door(o)); shutters(p, "L", 0.84, 0.47, 12, 7, 11, o); p.arch("L", 0.84, 0.36, 27, 5, 8, pane(o)); p.arch("R", 0.62, 0.68, 14, 7, 12, pane(o));
      p.gable(0.06, 0.26, 0.66, 0.88, 38, 18, o.roof);
      p.box(0.66, 0.82, 0.98, 0.86, 0, 9, C.stone); p.box(0.94, 0.6, 0.98, 0.86, 0, 9, C.stone);
      amphora(p, 0.76, 0.74);
    } else {
      p.box(0.66, 0.22, 0.95, 0.72, 0, 20, C.stone); p.arch("R", 0.95, 0.47, 0, 15, 17, C.dark); p.gable(0.63, 0.19, 0.98, 0.75, 20, 9, shade(o.roof, -0.12));
      masonry(p, 0.1, 0.18, 0.7, 0.8, 0, o.v ? 34 : 41, wall, 13);
      p.arch("L", 0.8, 0.25, 0, 11, 20, door(o)); shutters(p, "L", 0.8, 0.52, 11, 8, 12, o);
      if (!o.v) { p.arch("L", 0.8, 0.3, 28, 5, 9, pane(o)); p.arch("L", 0.8, 0.52, 28, 5, 9, pane(o)); }
      p.gable(0.06, 0.14, 0.74, 0.84, o.v ? 34 : 41, 20, o.roof);
      // A vine over the door.
      for (let i = 0; i < 7; i++) at(p, 0.13 + i * 0.045, 0.83, 21 + Math.sin(i * 1.9) * 3, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 3, 0, 7); p.g.fillStyle = i % 3 ? C.leaf : C.olive; p.g.fill(); });
      if (o.v) crate(p, 0.78, 0.8, 0, 0.12, 9);
    }
    const z = o.v === 1 ? 50 : o.v ? 48 : 54; p.box(0.24, 0.36, 0.33, 0.45, z, z + 15, C.brick); p.box(0.22, 0.34, 0.35, 0.47, z + 15, z + 18, C.stone);
  },
  hippodrome(p, o) {
    p.shadow(0.62);
    const g = p.g, ring = (r, z, c) => { g.beginPath(); for (let i = 0; i <= 24; i++) { const a = Math.PI * (0.5 + i / 24), u = 0.36 + Math.cos(a) * r, v = 0.5 + Math.sin(a) * r, [x, y] = p.P(u, v, z); if (i) g.lineTo(x, y); else g.moveTo(...p.P(0.96, 0.5 + r, z)), g.lineTo(x, y); } g.lineTo(...p.P(0.96, 0.5 - r, z)); g.closePath(); g.fillStyle = c; g.fill(); p.ink(1.4); };
    ring(0.46, 0, shade(C.marble, -0.3)); ring(0.46, 13, C.marble); ring(0.41, 10, shade(C.marble, -0.08)); ring(0.36, 7, C.marble); ring(0.31, 3, C.sand);
    p.box(0.28, 0.46, 0.78, 0.54, 3, 8, C.marble);
    at(p, 0.4, 0.5, 8, (x, y) => { p.poly([[x - 4, y + 1], [x - 2.4, y - 44], [x, y - 49], [x + 2.4, y - 44], [x + 4, y + 1]], "#d98f63", 1.4); for (let i = 1; i < 5; i++) p.line([[x - 1.4, y - i * 9], [x + 1.4, y - i * 9 - 2]], INK, 0.8); });
    at(p, 0.56, 0.5, 8, (x, y) => { for (let i = 0; i < 9; i++) p.line([[x - 2.6, y - i * 2.6], [x + 2.6, y - i * 2.6 - 1.6]], "#4f7d6a", 2.4); });
    p.cone(0.72, 0.5, 4, 8, 17, C.gold);
    for (const v of [0.24, 0.41, 0.59, 0.76]) { p.box(0.92, v - 0.08, 0.99, v + 0.08, 0, 19, C.marble); p.arch("R", 0.99, v, 0, 7, 14, o.off ? C.wood : C.dark); }
    if (!o.off) at(p, 0.66, 0.76, 3, (x, y) => { g.fillStyle = C.wood; g.beginPath(); g.ellipse(x, y - 5, 7, 3.4, 0.4, 0, 7); g.fill(); p.ink(1); p.box(0.72, 0.74, 0.8, 0.8, 5, 11, C.tile); });
  },
  workshop(p, o) {
    p.shadow(0.5);
    p.box(0.1, 0.2, 0.9, 0.76, 0, 31, C.band);
    p.patch("L", 0.76, 0.5, 25, 50, 3, C.brick, 0);
    p.arch("L", 0.76, 0.28, 0, 19, 24, o.off ? C.wood : C.dark); if (o.lit) p.arch("L", 0.76, 0.28, 0, 8, 15, C.glow);
    p.patch("L", 0.76, 0.68, 7, 24, 14, pane(o));
    p.box(0.48, 0.76, 0.88, 0.86, 0, 9, C.wood);
    if (!o.off) for (let i = 0; i < 4; i++) at(p, 0.54 + i * 0.09, 0.81, 9, (x, y) => { p.g.beginPath(); p.g.arc(x, y - 3, 3.2, 0, 7); p.g.fillStyle = [C.gold, C.tile, C.lapis, C.leaf][i]; p.g.fill(); p.ink(0.9); });
    p.awning("L", 0.86, 0.5, 26, 50, C.malachite, C.white);
    p.arch("R", 0.9, 0.48, 9, 9, 15, pane(o));
    p.box(0.07, 0.17, 0.93, 0.79, 31, 36, C.stone);
    p.dome(0.34, 0.46, 16, 36, 13, o.roof, false);
    p.drum(0.72, 0.36, 6.5, 36, 60, C.brick); p.drum(0.72, 0.36, 8, 60, 63, C.stone);
    p.line([p.P(0.94, 0.8, 26), p.P(1.0, 0.86, 26)], INK, 2); at(p, 0.99, 0.85, 14, (x, y) => { p.g.beginPath(); p.g.arc(x, y - 4, 5, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1.1); });
  },
  scriptorium(p, o) {
    p.shadow(0.4);
    p.box(0.2, 0.22, 0.84, 0.76, 0, 32, C.marble);
    p.arch("L", 0.76, 0.52, 0, 31, 30, o.off ? C.dark : C.purple);
    if (!o.off) {
      p.patch("L", 0.76, 0.66, 8, 9, 15, C.wood, 0.9); for (const z of [9, 14, 19]) p.patch("L", 0.76, 0.66, z, 7, 3, [C.tile, C.gold, C.lapis][(z - 9) / 5], 0);
      at(p, 0.45, 0.8, 1, (x, y) => { person(p, x, y, C.lapis); p.poly([[x + 4, y - 1], [x + 15, y + 4], [x + 13, y - 6], [x + 5, y - 9]], C.wood, 1); p.poly([[x + 5, y - 9], [x + 13, y - 6], [x + 11, y - 11], [x + 6, y - 13]], C.white, 0.9); });
      if (o.lit) at(p, 0.52, 0.77, 25, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 6, 0, 7); p.g.fillStyle = "rgba(255,215,106,.45)"; p.g.fill(); p.g.beginPath(); p.g.arc(x, y, 2.4, 0, 7); p.g.fillStyle = C.glow; p.g.fill(); p.ink(0.9); });
    }
    p.arch("R", 0.84, 0.5, 11, 7, 12, pane(o));
    gold(p, "L", 0.76, 0.52, 31, 41); vault(p, 0.17, 0.18, 0.87, 0.8, 33, 15, o.roof);
  },
  shipyard(p, o) {
    p.shadow(0.56);
    p.box(0.03, 0.1, 0.97, 0.66, 0, 24, "#d9c9a4");
    // Vaults run back from the front, so their open ends are what is seen.
    for (const u of [0.26, 0.74]) {
      p.arch("L", 0.66, u, 0, 25, 34, C.marble); p.arch("L", 0.66, u, 0, 20, 30, C.dark);
      const [x, y] = p.P(u, 0.66, 24), [bx, by] = p.P(u, 0.1, 24), g = p.g;
      g.beginPath(); g.moveTo(x - 14, y - 7); g.quadraticCurveTo(x - 7, y - 21, x + 2, y - 15); g.quadraticCurveTo(x + 12, y - 10, x + 14, y + 7); g.lineTo(bx + 14, by + 7); g.quadraticCurveTo(bx + 12, by - 12, bx + 1, by - 17); g.closePath(); g.fillStyle = o.roof; g.fill(); p.ink(1.5);
      for (let i = 1; i < 5; i++) { const k = i / 5; p.line([[x + (bx - x) * k + 2, y + (by - y) * k - 15], [x + (bx - x) * k + 13, y + (by - y) * k + 3]], shade(o.roof, -0.28), 1); }
    }
    p.box(0.14, 0.66, 0.4, 0.98, 0, 2, C.wood); p.box(0.6, 0.66, 0.88, 0.98, 0, 2, C.wood);
    for (const u of [0.18, 0.27, 0.36]) p.line([p.P(u, 0.68, 2), p.P(u, 0.97, 2)], shade(C.wood, -0.3), 1.1);
    if (!o.off) at(p, 0.27, 0.86, 6, (x, y) => { hull(p, x, y, C.wood, C.white, 0.78, o.roof); });
    crate(p, 0.62, 0.72, 2); crate(p, 0.76, 0.72, 2); crate(p, 0.69, 0.73, 13, 0.12, 10); crate(p, 0.72, 0.87, 2, 0.12, 9);
  },
  // ---- data ----
  granary(p, o) {
    p.shadow(0.56);
    masonry(p, 0.05, 0.14, 0.92, 0.8, 0, 38, C.brick, 99);
    for (const z of [9, 20, 31]) { p.patch("L", 0.8, 0.485, z, 55, 3, C.band, 0); p.patch("R", 0.92, 0.47, z, 42, 3, shade(C.band, -0.28), 0); }
    for (const a of [0.09, 0.33, 0.64, 0.88]) p.box(a - 0.035, 0.8, a + 0.035, 0.86, 0, 32, shade(C.brick, 0.08));
    p.arch("L", 0.8, 0.485, 0, 17, 25, C.marble); p.arch("L", 0.8, 0.485, 0, 13, 22, door(o));
    for (const a of [0.21, 0.76]) p.patch("L", 0.8, a, 27, 3, 8, C.dark, 0.7); for (const a of [0.3, 0.47, 0.64]) p.patch("R", 0.92, a, 25, 3, 9, C.dark, 0.7);
    p.gable(0.02, 0.1, 0.95, 0.47, 38, 14, o.roof); p.gable(0.02, 0.47, 0.95, 0.84, 38, 14, o.roof);
    amphora(p, 0.72, 0.95, 0, 0.9); amphora(p, 0.82, 0.93, 0, 0.9); amphora(p, 0.92, 0.91, 0, 0.9); amphora(p, 0.78, 1.0, 0, 0.9);
    sack(p, 0.22, 0.94); sack(p, 0.32, 0.97);
    p.line([p.P(0.12, 0.92, 0), p.P(0.12, 0.92, 14)], INK, 2); p.patch("L", 0.92, 0.12, 9, 10, 9, C.white, 1); for (const k of [0, 3, 6]) p.patch("L", 0.92, 0.12, 10 + k, 6, 1, C.brick, 0);
  },
  pithos(p, o) {
    p.shadow(0.5);
    p.box(0.08, 0.08, 0.92, 0.92, 0, 3, "#b08a5a");
    p.box(0.08, 0.08, 0.92, 0.13, 3, 15, C.stone); p.box(0.08, 0.13, 0.13, 0.92, 3, 15, C.stone);
    const jar = (u, v) => { const [x, y] = p.P(u, v, 3), g = p.g; g.beginPath(); g.moveTo(x - 11, y + 2); g.bezierCurveTo(x - 15, y - 12, x - 9, y - 18, x - 6, y - 19); g.lineTo(x - 7, y - 23); g.lineTo(x + 7, y - 23); g.lineTo(x + 6, y - 19); g.bezierCurveTo(x + 9, y - 18, x + 15, y - 12, x + 11, y + 2); g.quadraticCurveTo(x, y + 7, x - 11, y + 2); g.fillStyle = C.clay; g.fill(); g.save(); g.clip(); g.fillStyle = shade(C.clay, -0.25); g.fillRect(x + 3, y - 24, 14, 32); g.restore(); p.ink(1.4); g.beginPath(); g.moveTo(x - 12, y - 8); g.quadraticCurveTo(x, y - 3, x + 12, y - 8); g.strokeStyle = C.pale; g.lineWidth = 1.6; g.stroke(); g.beginPath(); g.ellipse(x, y - 23, 7, 3.2, 0, 0, 7); g.fillStyle = o.off ? C.stone : C.dark; g.fill(); p.ink(1.2); };
    for (const [u, v] of [[0.3, 0.3], [0.56, 0.3], [0.3, 0.56], [0.8, 0.34], [0.56, 0.58], [0.34, 0.82]]) jar(u, v);
    for (const u of [0.1, 0.9]) p.line([p.P(u, 0.24, 3), p.P(u, 0.24, 34)], C.wood, 2.2);
    p.poly([p.P(0.05, 0.06, 40), p.P(0.95, 0.06, 40), p.P(0.95, 0.26, 32), p.P(0.05, 0.26, 32)], o.roof);
    jar(0.8, 0.78);
  },
  church(p, o) {
    p.shadow(0.56);
    masonry(p, 0.1, 0.14, 0.9, 0.86, 0, 33);
    p.drum(0.92, 0.5, 10, 0, 25, C.marble); p.dome(0.92, 0.5, 11, 25, 8, o.roof, false);
    p.arch("L", 0.86, 0.5, 0, 16, 26, C.white); p.arch("L", 0.86, 0.5, 0, 12, 22, o.off ? C.wood : o.real ? C.glow : C.dark);
    if (o.real && !o.off) for (const [a, z] of [[0.46, 3], [0.5, 3], [0.54, 3], [0.48, 11], [0.52, 11]]) p.patch("L", 0.86, a, z, 2.3, 6, [C.tile, C.lapis, C.purple][Math.round(a * 50) % 3], 0.5);
    for (const a of [0.22, 0.78]) p.arch("L", 0.86, a, 10, 6, 14, pane(o)); for (const a of [0.26, 0.74]) p.arch("R", 0.9, a, 10, 6, 14, pane(o));
    p.gable(0.07, 0.34, 0.93, 0.68, 33, 14, o.roof);
    p.poly([p.P(0.34, 0.86, 33), p.P(0.66, 0.86, 33), p.P(0.5, 0.86, 48)], C.marble); p.poly([p.P(0.66, 0.86, 33), p.P(0.5, 0.86, 48), p.P(0.5, 0.5, 48), p.P(0.66, 0.5, 33)], shade(o.roof, -0.2)); p.poly([p.P(0.34, 0.86, 33), p.P(0.5, 0.86, 48), p.P(0.5, 0.5, 48), p.P(0.34, 0.5, 33)], shade(o.roof, 0.14));
    at(p, 0.5, 0.86, 39, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 2.8, 0, 7); p.g.fillStyle = pane(o); p.g.fill(); p.ink(1); });
    tambour(p, 0.5, 0.48, 18, 44, 62, C.marble, o); p.dome(0.5, 0.48, 20, 62, 20, o.roof);
  },
  baths(p, o) {
    p.shadow(0.56);
    p.box(0.06, 0.12, 0.94, 0.62, 0, 24, "#d9a58c"); p.patch("L", 0.62, 0.5, 19, 55, 3, C.brick, 0);
    for (const a of [0.2, 0.5, 0.8]) p.patch("L", 0.62, a, 0, 3, 19, C.brick, 0);
    p.arch("L", 0.62, 0.35, 0, 9, 14, door(o));
    p.arch("R", 0.94, 0.37, 0, 11, 13, o.off ? C.dark : "#e0782f");
    for (const u of [0.2, 0.5, 0.8]) { p.dome(u, 0.37, 18, 24, 15, o.roof, false); at(p, u, 0.37, 24, (x, y) => { for (const [dx, dy] of [[-8, -7], [-2, -11], [4, -8], [-5, -2], [3, -2]]) { p.g.beginPath(); p.g.arc(x + dx, y + dy, 1.7, 0, 7); p.g.fillStyle = o.off ? C.dark : C.pale; p.g.fill(); p.ink(0.6); } }); }
    p.box(0.1, 0.7, 0.9, 0.96, 0, 5, C.marble);
    p.poly([p.P(0.15, 0.74, 5), p.P(0.85, 0.74, 5), p.P(0.85, 0.92, 5), p.P(0.15, 0.92, 5)], o.off ? C.stone : C.water);
    if (!o.off) for (const u of [0.3, 0.52, 0.7]) p.line([p.P(u, 0.82, 5), p.P(u + 0.1, 0.82, 5)], C.white, 1.3);
  },
  cistern(p, o) {
    p.shadow(0.6);
    // The front half of the ground is cut away: this is what is below.
    p.poly([p.P(0.03, 0.34, 0), p.P(0.97, 0.34, 0), p.P(0.97, 0.97, 0), p.P(0.03, 0.97, 0)], C.stone);
    p.poly([p.P(0.08, 0.38, 0), p.P(0.92, 0.38, 0), p.P(0.92, 0.92, 0), p.P(0.08, 0.92, 0)], o.off ? "#8d7f6b" : C.sea);
    p.poly([p.P(0.08, 0.38, 0), p.P(0.92, 0.38, 0), p.P(0.92, 0.38, 30), p.P(0.08, 0.38, 30)], "#7b3a22"); p.poly([p.P(0.08, 0.38, 0), p.P(0.08, 0.92, 0), p.P(0.08, 0.92, 30), p.P(0.08, 0.38, 30)], "#93482b");
    if (!o.off) { const g = p.g; for (const u of [0.24, 0.5, 0.76]) for (const v of [0.52, 0.76]) { const [x, y] = p.P(u, v); g.fillStyle = "rgba(255,215,106,.35)"; g.fillRect(x - 2, y, 4, 13); } for (const v of [0.6, 0.72, 0.84]) p.line([p.P(0.16, v), p.P(0.4, v)], "rgba(255,255,255,.55)", 1.1); }
    for (const v of [0.52, 0.76]) for (const u of [0.24, 0.5, 0.76]) p.column(u, v, 0, 30);
    at(p, 0.24, 0.76, 0, (x, y) => { p.g.beginPath(); p.g.ellipse(x, y, 7, 5, 0, 0, 7); p.g.fillStyle = C.malachite; p.g.fill(); p.ink(1.2); for (const k of [-3, 3]) { p.g.fillStyle = INK; p.g.fillRect(x + k - 1, y - 1, 2, 2); } });
    // The square above, on its vaults.
    p.box(0.03, 0.03, 0.97, 0.42, 30, 37, C.marble); for (const a of [0.2, 0.4, 0.6, 0.8]) p.arch("L", 0.42, a, 24, 11, 9, "#7b3a22");
    p.box(0.03, 0.42, 0.1, 0.97, 30, 34, C.marble);
    p.box(0.55, 0.12, 0.82, 0.32, 37, 50, C.plaster); p.arch("L", 0.32, 0.68, 37, 9, 11, door(o)); p.gable(0.52, 0.09, 0.85, 0.35, 50, 9, o.roof);
    p.drum(0.24, 0.22, 7, 37, 43, C.stone);
    for (let i = 0; i < 4; i++) p.box(0.84, 0.44 + i * 0.09, 0.95, 0.53 + i * 0.09, 0, 24 - i * 7, C.stone);
  },
  kiln(p, o) {
    p.shadow(0.54);
    p.drum(0.34, 0.36, 23, 0, 14, C.brick); p.dome(0.34, 0.36, 24, 14, 26, C.clay, false); p.drum(0.34, 0.36, 5, 38, 46, C.brick);
    at(p, 0.34, 0.36, 0, (x, y) => { const g = p.g; g.beginPath(); g.moveTo(x - 7, y + 11); g.lineTo(x - 7, y + 3); g.arc(x, y + 3, 7, Math.PI, 0); g.lineTo(x + 7, y + 11); g.closePath(); g.fillStyle = o.off ? C.dark : "#e0782f"; g.fill(); p.ink(1.3); if (!o.off) { g.beginPath(); g.arc(x, y + 7, 3.4, 0, 7); g.fillStyle = C.glow; g.fill(); } });
    // The crane: a mast, a jib and the wheel that men walked in.
    p.line([p.P(0.82, 0.3, 0), p.P(0.82, 0.3, 72)], INK, 5); p.line([p.P(0.82, 0.3, 0), p.P(0.82, 0.3, 72)], C.wood, 3);
    p.line([p.P(0.82, 0.3, 70), p.P(0.72, 0.78, 78)], INK, 4.4); p.line([p.P(0.82, 0.3, 70), p.P(0.72, 0.78, 78)], C.wood, 2.4); p.line([p.P(0.72, 0.78, 78), p.P(0.72, 0.78, 24)], INK, 1.2);
    at(p, 0.86, 0.36, 24, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x, y, 13, 15, 0, 0, 7); g.fillStyle = "rgba(138,90,51,.35)"; g.fill(); g.strokeStyle = INK; g.lineWidth = 4; g.stroke(); g.strokeStyle = C.wood; g.lineWidth = 2; g.stroke(); for (let i = 0; i < 4; i++) { const a = (i * Math.PI) / 4; p.line([[x - Math.cos(a) * 13, y - Math.sin(a) * 15], [x + Math.cos(a) * 13, y + Math.sin(a) * 15]], C.wood, 1.4); } });
    crate(p, 0.66, 0.72, 12); crate(p, 0.56, 0.82); crate(p, 0.72, 0.82); at(p, 0.625, 0.95, 5, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 2.6, 0, 7); p.g.fillStyle = "#9aa3ab"; p.g.fill(); p.ink(0.8); });
    for (const [u, v] of [[0.12, 0.72], [0.22, 0.74], [0.32, 0.76], [0.17, 0.84], [0.27, 0.86]]) amphora(p, u, v, 0, 0.85);
  },
  // ---- monitoring ----
  library(p, o) {
    p.shadow(0.54);
    p.box(0.06, 0.12, 0.94, 0.9, 0, 4, C.stone); p.box(0.1, 0.16, 0.9, 0.86, 4, 8, C.marble);
    p.box(0.15, 0.2, 0.86, 0.62, 8, 44, C.marble);
    p.patch("L", 0.62, 0.505, 11, 40, 27, o.off ? C.wood : C.purple, 1);
    if (!o.off) for (let r = 0; r < 4; r++) { p.patch("L", 0.62, 0.505, 11 + r * 7, 40, 1.2, C.wood, 0); for (let i = 0; i < 9; i++) at(p, 0.23 + i * 0.068, 0.62, 15 + r * 7, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 2, 0, 7); p.g.fillStyle = [C.pale, C.white, C.tile, C.gold][(i * 3 + r) % 4]; p.g.fill(); }); }
    p.arch("R", 0.86, 0.41, 14, 10, 20, C.stone); at(p, 0.87, 0.42, 15, (x, y) => person(p, x, y, C.white));
    for (const u of [0.14, 0.32, 0.5, 0.68, 0.86]) p.column(u, 0.78, 8, 42);
    p.box(0.08, 0.16, 0.92, 0.86, 44, 49, C.marble); gold(p, "L", 0.86, 0.5, 44, 53);
    p.gable(0.08, 0.16, 0.92, 0.86, 49, 19, o.roof);
  },
  watchtower(p, o) {
    p.shadow(0.36);
    p.box(0.26, 0.26, 0.74, 0.74, 0, 8, C.stone);
    p.box(0.3, 0.3, 0.7, 0.7, 8, 92, C.stone);
    for (let z = 10; z < 88; z += 13) { p.patch("L", 0.7, 0.33, z, 4, 6, C.brick, 0); p.patch("L", 0.7, 0.67, z + 5, 4, 6, C.brick, 0); p.patch("R", 0.7, 0.33, z + 3, 4, 6, shade(C.brick, -0.25), 0); }
    p.arch("L", 0.7, 0.5, 24, 9, 16, door(o)); for (const k of [0, 1]) p.line([p.P(0.46 + k * 0.08, 0.86, 0), p.P(0.46 + k * 0.08, 0.71, 25)], C.wood, 1.6); for (let i = 1; i < 6; i++) p.line([p.P(0.46, 0.86 - i * 0.025, i * 4.2), p.P(0.54, 0.86 - i * 0.025, i * 4.2)], C.wood, 1.2);
    p.arch("L", 0.7, 0.5, 60, 4, 11, pane(o)); p.arch("R", 0.7, 0.5, 48, 4, 11, pane(o));
    p.box(0.22, 0.22, 0.78, 0.78, 92, 97, C.wood); at(p, 0.32, 0.8, 84, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 4, Math.PI, 0); p.g.lineTo(x + 5, y + 5); p.g.lineTo(x - 5, y + 5); p.g.closePath(); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1); });
    crenels(p, 0.26, 0.26, 0.74, 0.74, 97, C.stone);
    p.drum(0.5, 0.5, 9, 97, 107, C.dark);
    if (o.fire) at(p, 0.5, 0.5, 108, (x, y) => { for (const [w, h, c] of [[10, 30, "#e0582f"], [6, 20, C.glow]]) { p.g.beginPath(); p.g.moveTo(x - w, y); p.g.quadraticCurveTo(x - w, y - h * 0.5, x, y - h); p.g.quadraticCurveTo(x + w, y - h * 0.4, x + w, y); p.g.closePath(); p.g.fillStyle = c; p.g.fill(); p.ink(1.2); } });
    else for (const k of [-5, 0, 5]) at(p, 0.5, 0.5, 107, (x, y) => p.line([[x + k - 3, y], [x + k + 3, y - 4]], C.wood, 2.4));
  },
  hospital(p, o) {
    p.shadow(0.56);
    p.box(0.06, 0.08, 0.94, 0.36, 0, 24, C.white); p.gable(0.03, 0.05, 0.97, 0.4, 24, 12, o.roof);
    p.box(0.66, 0.36, 0.94, 0.9, 0, 22, C.white); p.arch("R", 0.94, 0.5, 7, 7, 11, pane(o)); p.arch("R", 0.94, 0.74, 7, 7, 11, pane(o)); p.arch("L", 0.9, 0.8, 0, 9, 16, o.off ? C.dark : C.malachite);
    p.poly([p.P(0.63, 0.36, 22), p.P(0.97, 0.36, 22), p.P(0.97, 0.93, 22), p.P(0.63, 0.93, 22)], o.roof); p.poly([p.P(0.63, 0.93, 22), p.P(0.97, 0.93, 22), p.P(0.8, 0.93, 33)], C.white); p.poly([p.P(0.97, 0.36, 22), p.P(0.97, 0.93, 22), p.P(0.8, 0.93, 33), p.P(0.8, 0.36, 33)], shade(o.roof, -0.15)); p.poly([p.P(0.63, 0.36, 22), p.P(0.63, 0.93, 22), p.P(0.8, 0.93, 33), p.P(0.8, 0.36, 33)], shade(o.roof, 0.15));
    for (const a of [0.16, 0.34, 0.52]) p.arch("L", 0.38, a, 0, 9, 17, C.dark);
    for (const [u, v] of [[0.1, 0.5], [0.36, 0.5], [0.1, 0.74], [0.36, 0.74]]) { p.box(u, v, u + 0.2, v + 0.16, 0, 3, C.wood); for (let i = 0; i < 6; i++) at(p, u + 0.03 + (i % 3) * 0.07, v + 0.04 + Math.floor(i / 3) * 0.07, 4, (x, y) => { p.g.beginPath(); p.g.arc(x, y - 1, 2.6, 0, 7); p.g.fillStyle = [C.leaf, C.olive, C.malachite][i % 3]; p.g.fill(); }); }
    at(p, 0.8, 0.94, 21, (x, y) => { p.g.beginPath(); p.g.arc(x, y - 2, 5.5, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1.1); p.line([[x, y + 1], [x, y - 5]], C.tile, 1.6); p.line([[x - 3, y - 2], [x + 3, y - 2]], C.tile, 1.6); });
  },
  // ---- identity and management ----
  treasury(p, o) {
    p.shadow(0.5);
    p.box(0.1, 0.1, 0.9, 0.9, 0, 5, C.marble);
    p.drum(0.5, 0.5, 40, 5, 42, C.porphyry);
    at(p, 0.5, 0.5, 5, (x, y) => {
      const g = p.g; g.fillStyle = "rgba(245,215,170,.5)"; for (let i = 0; i < 46; i++) { const a = ((i * 37) % 100) / 100 * Math.PI, h = (i * 53) % 34; g.fillRect(x - Math.cos(a) * 38, y + Math.sin(a) * 19 - 2 - h, 1.3, 1.3); }
      const d = (dx, dy, w, h, c) => { g.beginPath(); g.moveTo(x + dx - w, y + dy); g.lineTo(x + dx - w, y + dy - h + w); g.arc(x + dx, y + dy - h + w, w, Math.PI, 0); g.lineTo(x + dx + w, y + dy); g.closePath(); g.fillStyle = c; g.fill(); p.ink(1.3); };
      d(-6, 20, 11, 31, C.marble); d(-6, 20, 8, 27, o.off ? "#8d7f6b" : C.gold);
      g.beginPath(); g.arc(x - 6, y + 6, 2.6, 0, 7); g.moveTo(x - 6, y + 6); g.lineTo(x - 8, y + 14); g.lineTo(x - 4, y + 14); g.closePath(); g.fillStyle = INK; g.fill();
      d(23, 12, 4, 13, C.dark); for (const k of [-1.6, 1.6]) p.line([[x + 23 + k, y + 11], [x + 23 + k, y + 1]], C.gold, 1);
      if (o.off) p.line([[x - 17, y + 7], [x + 5, y + 12]], C.wood, 3.4);
    });
    const g = p.g; for (const z of [38, 12]) at(p, 0.5, 0.5, z, (x, y) => { g.beginPath(); g.ellipse(x, y, 40, 20, 0, 0.04, Math.PI - 0.04); g.strokeStyle = INK; g.lineWidth = 4.4; g.stroke(); g.strokeStyle = C.gold; g.lineWidth = 2.6; if (z > 20) g.stroke(); else { g.strokeStyle = shade(C.porphyry, 0.2); g.stroke(); } });
    tambour(p, 0.5, 0.5, 31, 43, 52, C.purple, o); p.dome(0.5, 0.5, 33, 53, 27, C.gold);
    if (!o.off) { at(p, 0.24, 0.98, 0, (x, y) => person(p, x, y, C.lapis, "guard", 1.15)); at(p, 0.7, 1.0, 0, (x, y) => person(p, x, y, C.lapis, "guard", 1.15)); }
  },
  mint(p, o) {
    p.shadow(0.46);
    masonry(p, 0.16, 0.2, 0.86, 0.8, 0, 34, "#a99b80", 15);
    p.arch("L", 0.8, 0.3, 0, 11, 20, o.off ? C.dark : C.purple); p.patch("L", 0.8, 0.68, 10, 13, 12, pane(o), 1.2); for (const k of [0.63, 0.68, 0.73]) p.patch("L", 0.8, k, 10, 1, 12, INK, 0);
    p.box(0.12, 0.16, 0.9, 0.84, 34, 39, C.stone);
    p.drum(0.76, 0.3, 6, 39, 58, C.brick);
    at(p, 0.42, 0.62, 62, (x, y) => {
      const g = p.g; p.line([[x, y + 20], [x, y + 28]], INK, 4);
      g.beginPath(); g.arc(x + 3.4, y, 23, 0, 7); g.fillStyle = shade(C.gold, -0.35); g.fill(); p.ink(1.6); g.beginPath(); g.arc(x, y, 23, 0, 7); g.fillStyle = C.gold; g.fill(); p.ink(1.6);
      for (let i = 0; i < 26; i++) { const a = (i / 26) * 6.2832; g.beginPath(); g.arc(x + Math.cos(a) * 19.4, y + Math.sin(a) * 19.4, 1.2, 0, 7); g.fillStyle = C.pale; g.fill(); }
      g.beginPath(); g.moveTo(x - 12, y + 14); g.quadraticCurveTo(x - 10, y + 3, x, y + 3); g.quadraticCurveTo(x + 10, y + 3, x + 12, y + 14); g.closePath(); g.fillStyle = shade(C.gold, -0.3); g.fill(); p.ink(1.1);
      g.beginPath(); g.ellipse(x, y - 3, 6, 7.4, 0, 0, 7); g.fillStyle = C.pale; g.fill(); p.ink(1.1);
      p.poly([[x - 7.5, y - 7], [x - 8, y - 14], [x - 4, y - 10], [x, y - 16], [x + 4, y - 10], [x + 8, y - 14], [x + 7.5, y - 7]], shade(C.gold, 0.3), 1.1);
      for (const k of [-2.4, 2.4]) { g.fillStyle = INK; g.fillRect(x + k - 0.7, y - 4.4, 1.5, 1.5); }
    });
  },
  seal(p, o) {
    p.shadow(0.32);
    p.box(0.26, 0.26, 0.74, 0.74, 0, 7, C.stone); p.box(0.34, 0.34, 0.66, 0.66, 7, 19, C.marble);
    at(p, 0.5, 0.5, 42, (x, y) => {
      const g = p.g, lead = o.off ? "#6d7278" : "#9aa3ab";
      p.line([[x - 9, y - 21], [x - 15, y - 33]], C.purple, 3); p.line([[x + 9, y - 21], [x + 14, y - 34]], C.purple, 3);
      g.beginPath(); g.arc(x + 3.4, y, 23, 0, 7); g.fillStyle = shade(lead, -0.35); g.fill(); p.ink(1.6); g.beginPath(); g.arc(x, y, 23, 0, 7); g.fillStyle = lead; g.fill(); p.ink(1.6);
      g.beginPath(); g.arc(x, y, 18.5, 0, 7); g.strokeStyle = shade(lead, -0.4); g.lineWidth = 1.2; g.stroke();
      p.line([[x, y - 14], [x, y + 14]], shade(lead, 0.6), 4); p.line([[x - 14, y], [x + 14, y]], shade(lead, 0.6), 4);
      g.fillStyle = shade(lead, -0.55); g.font = "bold 9px serif"; g.textAlign = "center"; for (const [t, dx, dy] of [["Θ", -8, -5], ["Κ", 8, -5], ["Β", -8, 11], ["Θ", 8, 11]]) g.fillText(t, x + dx, y + dy);
    });
  },
  chrysobull(p, o) {
    p.shadow(0.34);
    p.box(0.28, 0.32, 0.72, 0.7, 0, 6, C.stone); p.box(0.44, 0.44, 0.56, 0.58, 6, 14, C.wood);
    at(p, 0.5, 0.5, 13, (x, y) => {
      if (!o.off) {
        p.poly([[x - 18, y - 60], [x + 18, y - 60], [x + 18, y - 3], [x - 18, y - 3]], "#f3e6c4");
        p.poly([[x - 13, y - 56], [x + 13, y - 56], [x + 13, y - 44], [x - 13, y - 44]], C.gold, 0.9); for (const k of [-5, 5]) { p.g.fillStyle = k < 0 ? C.purple : C.tile; p.g.fillRect(x + k - 2.4, y - 52, 4.8, 8); p.g.beginPath(); p.g.arc(x + k, y - 53, 2, 0, 7); p.g.fillStyle = C.skin; p.g.fill(); }
        for (let i = 0; i < 5; i++) p.line([[x - 13, y - 39 + i * 5.4], [x + 13 - (i % 2) * 4, y - 39 + i * 5.4]], C.purple, 1.3);
        p.line([[x - 11, y - 9], [x - 5, y - 13], [x, y - 8], [x + 8, y - 13]], C.tile, 2);
        p.line([[x + 12, y - 3], [x + 16, y + 8]], C.purple, 1.6);
      }
      for (const dy of [o.off ? -14 : -62, -3]) { p.poly([[x - 23, y + dy - 4], [x + 23, y + dy - 4], [x + 23, y + dy + 3], [x - 23, y + dy + 3]], C.wood); for (const k of [-25, 25]) { p.g.beginPath(); p.g.arc(x + k, y + dy - 0.5, 3.4, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1); } }
      p.g.beginPath(); p.g.arc(x + 17, y + 11, 7, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1.4); p.line([[x + 17, y + 7], [x + 17, y + 15]], C.tile, 1.4); p.line([[x + 13, y + 11], [x + 21, y + 11]], C.tile, 1.4);
    });
  },
  palace(p, o) {
    p.shadow(0.68);
    p.box(0.0, 0.02, 1.0, 1.0, 0, 9, C.white); p.box(0.08, 0.08, 0.94, 0.88, 9, 19, C.marble);
    gold(p, "L", 1.0, 0.5, 6, 63, 2.4); gold(p, "L", 0.88, 0.51, 15.5, 54, 2.4);
    p.box(0.12, 0.16, 0.34, 0.76, 19, 42, C.white); p.arch("L", 0.76, 0.23, 23, 7, 14, pane(o)); p.gable(0.09, 0.13, 0.37, 0.79, 42, 11, o.roof);
    p.box(0.34, 0.14, 0.72, 0.7, 19, 48, C.white); for (const a of [0.42, 0.53, 0.64]) { p.arch("L", 0.7, a, 19, 6.4, 22, a === 0.53 ? door(o, C.gold) : pane(o)); }
    p.box(0.72, 0.16, 0.92, 0.76, 19, 42, C.white); p.arch("L", 0.76, 0.82, 23, 7, 14, pane(o)); p.arch("R", 0.92, 0.34, 24, 7, 13, pane(o)); p.arch("R", 0.92, 0.58, 24, 7, 13, pane(o)); p.gable(0.69, 0.13, 0.95, 0.79, 42, 11, o.roof);
    for (const a of [0.38, 0.475, 0.585, 0.68]) { p.drum(a, 0.78, 2.7, 19, 44, C.porphyry); }
    p.box(0.33, 0.68, 0.73, 0.82, 44, 49, C.gold);
    tambour(p, 0.53, 0.42, 23, 49, 64, C.marble, o); p.dome(0.53, 0.42, 25, 65, 27, C.gold);
    for (let i = 0; i < 3; i++) p.box(0.42, 0.88 + i * 0.05, 0.64, 0.93 + i * 0.05, 0, 18 - i * 5, C.marble);
    for (const u of [0.2, 0.84]) { p.patch("L", 0.9, u, 1, 9, 17, C.purple, 1); at(p, u, 0.9, 9, (x, y) => { p.line([[x, y - 5], [x, y + 4]], C.pale, 1.6); p.line([[x - 3, y - 1], [x + 3, y - 1]], C.pale, 1.6); }); }
    if (!o.off) { at(p, 0.38, 1.0, 1, (x, y) => person(p, x, y, C.tile, "guard")); at(p, 0.7, 1.0, 1, (x, y) => person(p, x, y, C.tile, "guard")); }
  },
  // ---- messaging ----
  dromos(p, o) {
    p.shadow(0.54);
    p.box(0.06, 0.24, 0.94, 0.72, 0, 27, C.band); p.patch("L", 0.72, 0.5, 23, 55, 3, C.lapis, 0);
    for (const a of [0.22, 0.5, 0.78]) { p.arch("L", 0.72, a, 0, 17, 22, C.dark); }
    p.arch("R", 0.94, 0.48, 5, 11, 16, pane(o));
    p.gable(0.02, 0.2, 0.98, 0.76, 27, 15, o.roof); p.flag(0.5, 0.48, 40, C.gold, 28);
    if (!o.off) horse(p, ...p.P(0.42, 0.92));
    p.box(0.74, 0.8, 0.96, 0.9, 0, 15, C.wood); for (let i = 0; i < 6; i++) at(p, 0.78 + (i % 3) * 0.07, 0.9, 4 + Math.floor(i / 3) * 6, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 2.3, 0, 7); p.g.fillStyle = i % 2 ? C.pale : C.white; p.g.fill(); p.ink(0.8); });
  },
  xenodocheion(p, o) {
    p.shadow(0.6);
    p.box(0.04, 0.04, 0.96, 0.96, 0, 2, C.sand);
    p.box(0.04, 0.04, 0.96, 0.24, 0, 34, C.plaster); p.box(0.04, 0.24, 0.24, 0.96, 0, 34, C.plaster);
    for (const a of [0.34, 0.5, 0.66, 0.82]) { p.arch("L", 0.24, a, 3, 7, 13, C.dark); p.arch("L", 0.24, a, 20, 7, 11, pane(o)); } for (const a of [0.34, 0.5, 0.66]) { p.arch("R", 0.24, a, 3, 7, 13, C.dark); p.arch("R", 0.24, a, 20, 7, 11, pane(o)); }
    p.poly([p.P(0.01, 0.01, 40), p.P(0.99, 0.01, 40), p.P(0.99, 0.28, 34), p.P(0.28, 0.28, 34)], o.roof); p.poly([p.P(0.01, 0.01, 40), p.P(0.28, 0.28, 34), p.P(0.28, 0.99, 34), p.P(0.01, 0.99, 40)], shade(o.roof, -0.12));
    p.drum(0.55, 0.55, 7, 2, 9, C.stone);
    p.box(0.8, 0.24, 0.96, 0.96, 0, 21, C.plaster); p.arch("R", 0.96, 0.4, 7, 6, 10, pane(o)); p.arch("R", 0.96, 0.64, 7, 6, 10, pane(o)); p.poly([p.P(0.77, 0.24, 21), p.P(0.99, 0.24, 26), p.P(0.99, 0.99, 26), p.P(0.77, 0.99, 21)], shade(o.roof, 0.1));
    p.box(0.24, 0.82, 0.8, 0.96, 0, 21, C.plaster); p.poly([p.P(0.24, 0.79, 21), p.P(0.8, 0.79, 21), p.P(0.8, 0.99, 26), p.P(0.24, 0.99, 26)], shade(o.roof, 0.16));
    p.box(0.4, 0.8, 0.62, 0.99, 0, 34, C.marble); p.arch("L", 0.99, 0.51, 0, 11, 26, C.gold); p.arch("L", 0.99, 0.51, 0, 8, 22, door(o, C.dark)); p.box(0.38, 0.78, 0.64, 1.01, 34, 38, C.stone);
    p.box(0.1, 1.0, 0.34, 1.04, 0, 5, C.wood); if (!o.off) for (const u of [0.14, 0.22, 0.3]) sack(p, u, 1.03);
  },
  dovecote(p, o) {
    p.shadow(0.36);
    p.drum(0.5, 0.5, 24, 0, 52, C.white);
    at(p, 0.5, 0.5, 0, (x, y) => {
      const g = p.g;
      for (const z of [12, 46]) { g.beginPath(); g.ellipse(x, y - z, 24, 12, 0, 0.04, 3.1); g.strokeStyle = C.brick; g.lineWidth = 3; g.stroke(); }
      for (let r = 0; r < 3; r++) for (let i = 0; i < 6; i++) { const a = Math.PI * (0.14 + 0.144 * i + (r % 2) * 0.05); if (a > 3) continue; g.beginPath(); g.ellipse(x - Math.cos(a) * 21.5, y + Math.sin(a) * 11 - 19 - r * 9, 2.4 * Math.max(0.4, Math.sin(a)), 2.7, 0, 0, 7); g.fillStyle = o.off ? C.wood : C.dark; g.fill(); }
      g.beginPath(); g.moveTo(x - 11, y + 10.5); g.lineTo(x - 11, y - 1); g.arc(x - 6.5, y - 1, 4.5, Math.PI, 0); g.lineTo(x - 2, y + 12); g.closePath(); g.fillStyle = door(o); g.fill(); p.ink(1.1);
    });
    p.cone(0.5, 0.5, 28, 52, 24, o.roof);
    if (!o.off) for (const [dx, dy, f] of [[-21, -45, 1], [13, -49, -1]]) at(p, 0.5, 0.5, 0, (x, y) => { const g = p.g, X = x + dx, Y = y + dy; g.beginPath(); g.ellipse(X, Y, 5, 3, -0.3 * f, 0, 7); g.fillStyle = C.white; g.fill(); p.ink(0.9); g.beginPath(); g.arc(X + 4 * f, Y - 3.4, 2, 0, 7); g.fill(); p.ink(0.9); });
  },
  aqueduct(p, o) {
    p.shadow(0.5);
    const c = "#d2c39c";
    p.box(-0.02, 0.4, 1.02, 0.6, 0, 34, c); for (const a of [0.17, 0.5, 0.83]) { p.arch("L", 0.6, a, 0, 16, 28, shade(c, -0.3)); p.arch("L", 0.6, a, 0, 13, 25, "#6f8f8a"); }
    p.box(-0.04, 0.38, 1.04, 0.62, 34, 38, C.stone);
    p.box(-0.02, 0.42, 1.02, 0.58, 38, 62, c); for (const a of [0.1, 0.3, 0.5, 0.7, 0.9]) p.arch("L", 0.58, a, 40, 9, 17, "#8fb0ab");
    p.box(-0.04, 0.39, 1.04, 0.61, 62, 67, C.stone);
    p.poly([p.P(-0.04, 0.44, 67), p.P(1.04, 0.44, 67), p.P(1.04, 0.56, 67), p.P(-0.04, 0.56, 67)], o.off ? "#a99a7c" : C.water); if (!o.off) for (const u of [0.1, 0.4, 0.7]) p.line([p.P(u, 0.5, 67), p.P(u + 0.14, 0.5, 67)], C.white, 1.4);
    for (const [u, z] of [[0.33, 20], [0.66, 8], [0.05, 48], [0.8, 60]]) at(p, u, 0.6, z, (x, y) => { p.g.beginPath(); p.g.ellipse(x, y, 5, 2.2, 0.4, 0, 7); p.g.fillStyle = "rgba(63,122,74,.55)"; p.g.fill(); });
    if (!o.off) { const g = p.g; at(p, 1.03, 0.5, 66, (x, y) => { g.beginPath(); g.moveTo(x - 3, y); g.quadraticCurveTo(x + 9, y + 10, x + 8, y + 58); g.lineTo(x + 2, y + 58); g.quadraticCurveTo(x + 3, y + 14, x - 6, y + 3); g.closePath(); g.fillStyle = C.water; g.fill(); p.ink(1.1); }); }
    at(p, 1.0, 0.74, 0, (x, y) => { const g = p.g; g.beginPath(); g.ellipse(x + 8, y - 4, 13, 6.5, 0, 0, 7); g.fillStyle = C.marble; g.fill(); p.ink(1.3); g.beginPath(); g.ellipse(x + 8, y - 5, 9.5, 4.4, 0, 0, 7); g.fillStyle = o.off ? C.stone : C.water; g.fill(); });
  },
  // ---- network ----
  guard(p, o) {
    p.shadow(0.42);
    masonry(p, 0.28, 0.28, 0.72, 0.72, 0, 58, C.marble, 13);
    p.arch("L", 0.72, 0.5, 0, 10, 17, door(o)); p.arch("L", 0.72, 0.5, 44, 4, 9, pane(o)); p.arch("R", 0.72, 0.5, 34, 4, 10, pane(o));
    at(p, 0.5, 0.72, 31, (x, y) => { const g = p.g; g.save(); g.transform(1, 0.5, 0, 1, x, y); g.beginPath(); g.arc(0, 0, 8.4, 0, 7); g.fillStyle = C.tile; g.fill(); p.ink(1.4); g.beginPath(); g.arc(0, 0, 6, 0, 7); g.strokeStyle = C.gold; g.lineWidth = 1.2; g.stroke(); g.restore(); p.line([[x, y - 7], [x, y + 7]], C.pale, 2); p.line([[x - 6, y - 3], [x + 6, y + 3]], C.pale, 2); });
    p.box(0.22, 0.22, 0.78, 0.78, 58, 64, C.stone); crenels(p, 0.26, 0.26, 0.74, 0.74, 64, C.stone);
    p.flag(0.5, 0.5, 66, C.tile, 22);
    if (!o.off) { at(p, 0.2, 0.86, 0, (x, y) => person(p, x, y, C.lapis, "guard", 1.2)); at(p, 0.62, 0.95, 0, (x, y) => person(p, x, y, C.lapis, "guard", 1.2)); }
  },
  fortress(p, o) {
    p.shadow(0.6);
    const t = (u, v, h) => { p.drum(u, v, 14, 0, h, C.grey); at(p, u, v, h * 0.55, (x, y) => { p.g.fillStyle = C.dark; p.g.fillRect(x - 1.4, y + 2, 2.8, 9); }); p.drum(u, v, 16, h, h + 6, shade(C.grey, 0.1)); for (let i = 0; i < 6; i++) { const a = (i / 6) * 6.283 + 0.3; at(p, u, v, h + 6, (x, y) => { p.g.fillStyle = shade(C.grey, 0.15); p.g.fillRect(x + Math.cos(a) * 13 - 2.4, y + Math.sin(a) * 6.5 - 6, 4.8, 6); p.g.strokeStyle = INK; p.g.lineWidth = 1; p.g.strokeRect(x + Math.cos(a) * 13 - 2.4, y + Math.sin(a) * 6.5 - 6, 4.8, 6); }); } };
    t(0.18, 0.18, 54); p.box(0.18, 0.16, 0.86, 0.24, 0, 36, C.grey);
    p.box(0.26, 0.24, 0.8, 0.8, 0, 50, shade(C.grey, 0.08)); for (const z of [14, 28, 42]) p.patch("L", 0.8, 0.53, z, 34, 2.4, C.brick, 0); crenels(p, 0.3, 0.28, 0.76, 0.76, 50, C.grey);
    t(0.86, 0.18, 48); t(0.18, 0.86, 48);
    p.arch("L", 0.8, 0.53, 0, 15, 26, C.stone); p.arch("L", 0.8, 0.53, 0, 11, 22, o.off ? C.dark : C.wood);
    for (const s of [1, -1]) for (let i = 0; i < 6; i++) at(p, 0.53, 0.81, 11, (x, y) => { p.g.beginPath(); p.g.ellipse(x - 10 + i * 4, y - 5 * s + i * 2 * s + (s > 0 ? 0 : 1), 2.5, 1.7, 0.4, 0, 7); p.g.strokeStyle = "#5b5f66"; p.g.lineWidth = 1.7; p.g.stroke(); });
    at(p, 0.53, 0.82, 6, (x, y) => { p.g.beginPath(); p.g.arc(x, y - 6, 3.4, Math.PI, 0); p.g.strokeStyle = INK; p.g.lineWidth = 2; p.g.stroke(); p.poly([[x - 5, y - 6], [x + 5, y - 6], [x + 5, y + 3], [x - 5, y + 3]], C.gold, 1.2); });
    t(0.88, 0.88, 54);
  },
  gatehouse(p, o) {
    p.shadow(0.6);
    p.box(0.28, 0.34, 0.72, 0.66, 0, 42, C.white); masonry(p, 0.72, 0.26, 1.0, 0.74, 0, 62, C.white, 15); masonry(p, 0.0, 0.26, 0.28, 0.74, 0, 62, C.white, 15);
    p.arch("L", 0.66, 0.5, 0, 22, 34, C.gold); p.arch("L", 0.66, 0.5, 0, 17, 29, C.dark);
    if (o.off) p.patch("L", 0.66, 0.5, 0, 16, 20, C.wood, 1.2); else for (const u of [0.38, 0.62]) p.patch("L", 0.68, u, 0, 6, 20, C.gold, 1.1);
    for (const u of [0.14, 0.86]) { p.arch("L", 0.74, u, 34, 6, 13, pane(o)); gold(p, "L", 0.74, u, 27, 17); }
    gold(p, "L", 0.66, 0.5, 37, 28); crenels(p, 0.32, 0.38, 0.68, 0.62, 42, C.white);
    for (const u of [0.0, 0.72]) { p.box(u - 0.02, 0.24, u + 0.3, 0.76, 62, 66, C.stone); crenels(p, u + 0.03, 0.29, u + 0.25, 0.71, 66, C.white); }
    p.flag(0.14, 0.5, 68, o.roof, 24); p.flag(0.86, 0.5, 68, o.roof, 24);
  },
  postern(p, o) {
    p.shadow(0.44);
    masonry(p, 0.04, 0.4, 0.96, 0.62, 0, 38, C.marble, 11); crenels(p, 0.09, 0.44, 0.91, 0.58, 38, C.marble);
    p.box(0.36, 0.6, 0.66, 0.68, 0, 32, C.white); p.arch("L", 0.68, 0.51, 0, 12, 24, C.gold); p.arch("L", 0.68, 0.51, 0, 9, 21, o.off ? C.brick : C.purple);
    at(p, 0.545, 0.69, 8, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 1.5, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); });
    at(p, 0.51, 0.7, 28, (x, y) => { if (o.lit) { p.g.beginPath(); p.g.arc(x, y, 6, 0, 7); p.g.fillStyle = "rgba(255,215,106,.45)"; p.g.fill(); } p.g.beginPath(); p.g.arc(x, y, 2.6, 0, 7); p.g.fillStyle = o.lit ? C.glow : C.stone; p.g.fill(); p.ink(1); });
  },
  customs(p, o) {
    p.shadow(0.5);
    masonry(p, 0.12, 0.2, 0.84, 0.7, 0, 28, C.stone, 14);
    p.arch("L", 0.7, 0.28, 0, 14, 22, door(o, C.dark)); p.patch("L", 0.7, 0.62, 8, 24, 12, pane(o)); p.box(0.44, 0.7, 0.8, 0.76, 0, 8, C.wood);
    p.awning("L", 0.77, 0.48, 27, 45, C.tile, C.pale); p.box(0.09, 0.17, 0.87, 0.73, 30, 34, C.wood);
    p.patch("R", 0.84, 0.45, 8, 18, 15, C.white, 1); for (let i = 0; i < 4; i++) p.patch("R", 0.84, 0.45, 10 + i * 3, 13, 1, C.brick, 0);
    at(p, 0.5, 0.45, 34, (x, y) => { p.line([[x, y], [x, y - 32]], INK, 3.4); p.line([[x - 21, y - 27], [x + 21, y - 31]], INK, 3.2); p.line([[x - 21, y - 27], [x + 21, y - 31]], C.gold, 1.6); for (const [dx, dy] of [[-21, -27], [21, -31]]) { p.line([[x + dx - 8, y + dy + 13], [x + dx, y + dy], [x + dx + 8, y + dy + 13]], INK, 1); p.poly([[x + dx - 9, y + dy + 13], [x + dx + 9, y + dy + 13], [x + dx + 5, y + dy + 19], [x + dx - 5, y + dy + 19]], C.gold, 1.3); } });
    // A cart at the door.
    p.box(0.16, 0.86, 0.4, 0.98, 6, 12, C.wood); sack(p, 0.26, 0.92 - 0.1); at(p, 0.22, 1.0, 5, (x, y) => { const g = p.g; g.beginPath(); g.arc(x, y, 5.6, 0, 7); g.fillStyle = shade(C.wood, 0.25); g.fill(); p.ink(1.4); p.line([[x - 5, y], [x + 5, y]], INK, 1); p.line([[x, y - 5], [x, y + 5]], INK, 1); });
  },
  market(p, o) {
    p.shadow(0.6);
    p.box(0.02, 0.02, 0.98, 0.98, 0, 3, C.marble);
    for (const a of [0.08, 0.29, 0.5, 0.71, 0.92]) p.column(a, 0.07, 3, 30); p.box(0.03, 0.03, 0.97, 0.11, 30, 34, C.marble);
    for (const a of [0.29, 0.5, 0.71, 0.92]) p.column(0.07, a, 3, 30); p.box(0.03, 0.11, 0.11, 0.97, 30, 34, C.marble);
    const stall = (u, v, col) => {
      p.box(u - 0.13, v - 0.1, u + 0.13, v + 0.1, 3, 12, C.wood);
      if (!o.off) for (let i = 0; i < 3; i++) at(p, u - 0.08 + i * 0.08, v + 0.03, 14, (x, y) => { p.g.beginPath(); p.g.arc(x, y, 3.2, 0, 7); p.g.fillStyle = [C.gold, C.tile, C.leaf][(i + Math.round(u * 10)) % 3]; p.g.fill(); p.ink(0.9); });
      p.line([p.P(u - 0.13, v + 0.1, 12), p.P(u - 0.13, v + 0.1, 28)], INK, 1.8); p.line([p.P(u + 0.13, v + 0.1, 12), p.P(u + 0.13, v + 0.1, 28)], INK, 1.8);
      p.gable(u - 0.17, v - 0.15, u + 0.17, v + 0.15, 28, 10, col);
    };
    stall(0.34, 0.3, C.tile); stall(0.78, 0.3, C.lapis); stall(0.3, 0.76, C.malachite);
    for (const [u, v] of [[0.5, 0.5], [0.72, 0.5], [0.5, 0.72]]) p.column(u, v, 3, 34); p.drum(0.61, 0.61, 7, 3, 9, C.stone); p.column(0.72, 0.72, 3, 34); p.cone(0.61, 0.61, 24, 35, 20, o.roof);
    stall(0.8, 0.86, C.purple);
    if (!o.off) at(p, 0.52, 0.94, 3, (x, y) => person(p, x, y, C.tile));
  },
  milion(p, o) {
    p.shadow(0.48);
    p.box(0.14, 0.14, 0.86, 0.86, 0, 4, C.stone); p.box(0.2, 0.2, 0.8, 0.8, 4, 8, C.marble);
    for (const [u, v] of [[0.28, 0.28], [0.72, 0.28], [0.28, 0.72]]) p.box(u - 0.08, v - 0.08, u + 0.08, v + 0.08, 8, 40, C.marble);
    at(p, 0.5, 0.5, 8, (x, y) => { p.poly([[x - 5.4, y + 2], [x - 4.4, y - 22], [x, y - 27], [x + 4.4, y - 22], [x + 5.4, y + 2]], C.gold); p.line([[x - 3, y - 10], [x + 3, y - 10]], C.brick, 1.4); p.line([[x - 3, y - 15], [x + 3, y - 15]], C.brick, 1.4); });
    p.box(0.64, 0.64, 0.8, 0.8, 8, 40, C.marble);
    p.box(0.18, 0.18, 0.82, 0.82, 38, 47, C.white); gold(p, "L", 0.82, 0.5, 42, 40); gold(p, "R", 0.82, 0.5, 42, 40);
    p.dome(0.5, 0.5, 27, 48, 22, o.roof);
    at(p, 0.96, 0.78, 0, (x, y) => { p.line([[x, y], [x, y - 34]], INK, 3.4); p.line([[x, y], [x, y - 34]], C.wood, 1.8); for (const [dy, d] of [[-31, 1], [-23, -1], [-15, 1]]) p.poly([[x, y + dy], [x + 15 * d, y + dy], [x + 19 * d, y + dy + 3], [x + 15 * d, y + dy + 6], [x, y + dy + 6]], C.white, 1.1); });
  },
  lighthouse(p, o) {
    p.shadow(0.46);
    p.box(0.14, 0.14, 0.86, 0.86, 0, 10, C.stone);
    p.box(0.24, 0.24, 0.76, 0.76, 10, 58, C.white); for (const z of [20, 36, 52]) { p.patch("L", 0.76, 0.5, z, 33, 7, C.brick, 0); p.patch("R", 0.76, 0.5, z, 33, 7, shade(C.brick, -0.28), 0); }
    p.arch("L", 0.76, 0.5, 10, 9, 17, door(o)); p.arch("L", 0.76, 0.5, 40, 5, 10, pane(o)); p.box(0.2, 0.2, 0.8, 0.8, 58, 62, C.stone);
    p.drum(0.5, 0.5, 17, 62, 90, C.white); at(p, 0.5, 0.5, 70, (x, y) => { p.g.beginPath(); p.g.ellipse(x, y, 17, 8.5, 0, 0.03, 3.11); p.g.strokeStyle = C.brick; p.g.lineWidth = 7; p.g.stroke(); }); p.drum(0.5, 0.5, 20, 90, 94, C.stone);
    p.drum(0.5, 0.5, 10, 94, 108, o.lit || !o.off ? C.glow : C.dark); p.cone(0.5, 0.5, 14, 108, 14, o.roof);
    at(p, 0.84, 0.94, 0, (x, y) => { p.line([[x, y], [x, y - 22]], INK, 3); for (const dy of [-21, -13]) p.poly([[x - 11, y + dy], [x + 11, y + dy], [x + 11, y + dy + 6], [x - 11, y + dy + 6]], C.white, 1); });
  },
  jetty(p, o) {
    p.shadow(0.36);
    for (const [u, v] of [[0.18, 0.36], [0.5, 0.36], [0.84, 0.36]]) p.line([p.P(u, v, 8), p.P(u, v, 0)], INK, 4);
    p.box(0.12, 0.34, 0.9, 0.66, 7, 11, C.wood); for (let i = 1; i < 8; i++) p.line([p.P(0.12 + i * 0.0975, 0.34, 11), p.P(0.12 + i * 0.0975, 0.66, 11)], shade(C.wood, -0.35), 1);
    for (const u of [0.2, 0.52, 0.84]) p.line([p.P(u, 0.66, 8), p.P(u, 0.66, -4)], INK, 4);
    for (const u of [0.18, 0.84]) p.drum(u, 0.42, 4, 11, 30, shade(C.wood, -0.1));
    p.g.beginPath(); { const [a, b] = p.P(0.18, 0.42, 27), [c, d] = p.P(0.84, 0.42, 27); p.g.moveTo(a, b); p.g.quadraticCurveTo((a + c) / 2, (b + d) / 2 + 13, c, d); p.g.strokeStyle = INK; p.g.lineWidth = 3; p.g.stroke(); p.g.strokeStyle = C.pale; p.g.lineWidth = 1.5; p.g.stroke(); }
    if (!o.off) crate(p, 0.4, 0.46, 11, 0.15, 11);
    at(p, 0.7, 0.58, 11, (x, y) => { for (const r of [7, 4.6, 2.2]) { p.g.beginPath(); p.g.ellipse(x, y, r, r / 2, 0, 0, 7); p.g.strokeStyle = r === 7 ? INK : "#c9a86a"; p.g.lineWidth = 2; p.g.stroke(); } });
  },
  bridge(p, o) {
    p.shadow(0.54);
    p.poly([p.P(-0.04, 0.28), p.P(1.04, 0.28), p.P(1.04, 0.72), p.P(-0.04, 0.72)], C.water, 0);
    const c = C.stone; p.box(-0.04, 0.34, 1.04, 0.66, 12, 28, c);
    for (const a of [0.16, 0.5, 0.84]) { p.arch("L", 0.66, a, 0, 19, 24, shade(c, 0.2)); p.arch("L", 0.66, a, 0, 15, 21, C.sea); }
    for (const a of [0.33, 0.67]) p.box(a - 0.04, 0.62, a + 0.04, 0.72, 0, 20, c);
    p.box(-0.04, 0.34, 1.04, 0.38, 28, 34, C.marble);
    p.box(0.42, 0.34, 0.48, 0.66, 28, 54, C.marble); p.box(0.54, 0.34, 0.6, 0.66, 28, 54, C.marble); p.box(0.4, 0.32, 0.62, 0.68, 54, 60, C.white); at(p, 0.51, 0.5, 60, (x, y) => p.cross(x, y, 1.1));
    p.box(-0.04, 0.62, 1.04, 0.66, 28, 34, C.marble); if (o.off) p.line([p.P(0.5, 0.64, 36), p.P(0.5, 0.36, 36)], C.tile, 4);
  },
  harbour(p, o) {
    p.shadow(0.4);
    p.box(0.04, 0.02, 0.96, 0.52, 0, 9, C.stone); for (let i = 1; i < 6; i++) p.line([p.P(0.04 + i * 0.153, 0.52, 0), p.P(0.04 + i * 0.153, 0.52, 9)], "rgba(42,11,46,.4)", 1);
    for (let i = 0; i < 3; i++) p.box(0.66, 0.52 + i * 0.05, 0.88, 0.57 + i * 0.05, 0, 7 - i * 2.4, C.marble);
    p.drum(0.22, 0.24, 12, 9, 40, C.white); at(p, 0.22, 0.24, 22, (x, y) => { p.g.beginPath(); p.g.ellipse(x, y, 12, 6, 0, 0.04, 3.1); p.g.strokeStyle = C.brick; p.g.lineWidth = 6; p.g.stroke(); }); p.drum(0.22, 0.24, 14, 40, 43, C.stone); p.drum(0.22, 0.24, 7, 43, 52, o.off ? C.dark : C.glow); p.cone(0.22, 0.24, 9.5, 52, 10, o.roof);
    p.box(0.6, 0.2, 0.72, 0.3, 9, 24, C.white); at(p, 0.66, 0.3, 17, (x, y) => { p.line([[x, y - 4], [x, y + 4]], C.brick, 1.5); p.line([[x - 3, y - 2], [x + 3, y + 1]], C.brick, 1.5); });
    for (const u of [0.42, 0.9]) p.drum(u, 0.44, 3, 9, 16, C.dark);
    if (!o.off) at(p, 0.44, 0.84, 0, (x, y) => hull(p, x, y, C.wood, C.white, 1, o.roof));
  },
  causeway(p, o) {
    p.shadow(0.55);
    p.box(-0.04, 0.32, 1.04, 0.68, 0, 13, C.white); for (const a of [0.12, 0.31, 0.5, 0.69, 0.88]) p.arch("L", 0.68, a, 0, 8, 10, C.dark);
    for (let i = 0; i < 7; i++) p.line([p.P(0.02 + i * 0.16, 0.32, 13), p.P(0.02 + i * 0.16, 0.68, 13)], "#b9aa88", 1);
    p.box(-0.04, 0.32, 1.04, 0.35, 13, 18, C.gold); p.box(-0.04, 0.65, 1.04, 0.68, 13, 18, C.gold);
    p.box(0.42, 0.4, 0.58, 0.56, 13, 20, C.marble); p.drum(0.5, 0.48, 5, 20, 62, C.porphyry); p.box(0.42, 0.4, 0.58, 0.56, 62, 66, C.gold);
    at(p, 0.5, 0.48, 67, (x, y) => { p.poly([[x, y], [x - 5, y - 6], [x - 18, y - 17], [x - 15, y - 5], [x - 6, y - 1]], C.gold, 1.3); p.poly([[x, y], [x + 5, y - 6], [x + 18, y - 17], [x + 15, y - 5], [x + 6, y - 1]], C.gold, 1.3); p.poly([[x - 5, y + 1], [x - 4, y - 14], [x - 9, y - 19], [x - 2, y - 18], [x, y - 14], [x + 2, y - 18], [x + 9, y - 19], [x + 4, y - 14], [x + 5, y + 1]], C.gold, 1.3); });
    p.drum(0.14, 0.74, 3.6, 0, 20, C.stone);
  },
  forum(p, o) {
    p.shadow(0.62);
    p.box(0.03, 0.03, 0.97, 0.97, 0, 3, C.marble); at(p, 0.5, 0.5, 3, (x, y) => { for (const [r, c] of [[46, "#d9c9a4"], [36, C.white], [24, "#cdb7a2"]]) { p.g.beginPath(); p.g.ellipse(x, y, r, r / 2, 0, 0, 7); p.g.fillStyle = c; p.g.fill(); p.ink(1); } });
    const ring = (back) => { for (let i = 0; i < 16; i++) { if (i % 4 === 0) continue; const a = (i / 16) * 6.2832 + 0.785, u = 0.5 + Math.cos(a) * 0.42, v = 0.5 + Math.sin(a) * 0.42; if ((u + v < 1) === back) { p.column(u, v, 3, 26); } } };
    ring(true);
    p.box(0.38, 0.38, 0.62, 0.62, 3, 10, C.marble); p.box(0.42, 0.42, 0.58, 0.58, 10, 22, C.white);
    p.drum(0.5, 0.5, 8, 22, 98, C.porphyry); for (const z of [36, 50, 64, 78]) at(p, 0.5, 0.5, z, (x, y) => { p.g.beginPath(); p.g.ellipse(x, y, 8, 4, 0, 0.03, 3.11); p.g.strokeStyle = C.gold; p.g.lineWidth = 2.4; p.g.stroke(); });
    p.box(0.42, 0.42, 0.58, 0.58, 98, 103, C.gold); at(p, 0.5, 0.5, 104, (x, y) => { person(p, x, y, C.gold, "", 1.5); for (let i = 0; i < 7; i++) { const a = Math.PI + (i / 6) * Math.PI; p.line([[x + Math.cos(a) * 5.5, y - 20 + Math.sin(a) * 5.5], [x + Math.cos(a) * 10, y - 20 + Math.sin(a) * 10]], C.gold, 1.6); } });
    ring(false);
  },
  ally(p) {
    p.shadow(0.66);
    const w = "#c9bb97"; p.box(0.02, 0.02, 0.98, 0.98, 0, 2, C.olive);
    p.box(0.04, 0.04, 0.96, 0.1, 0, 25, w); p.box(0.04, 0.04, 0.1, 0.96, 0, 25, w);
    const h = (u, v, a, b, z, c) => { p.box(u, v, u + a, v + b, 0, z, C.plaster); p.arch("L", v + b, u + a / 2, 3, 5, 9, C.dark); p.gable(u - 0.02, v - 0.02, u + a + 0.02, v + b + 0.02, z, 9, c); };
    h(0.5, 0.16, 0.26, 0.2, 20, "#7a6a4a"); p.box(0.18, 0.18, 0.42, 0.42, 0, 34, C.white); p.dome(0.3, 0.3, 13, 34, 13, C.malachite); h(0.18, 0.54, 0.22, 0.2, 17, "#8a7750"); h(0.5, 0.5, 0.3, 0.2, 18, C.malachite); h(0.24, 0.78, 0.2, 0.1, 13, "#7a6a4a");
    p.box(0.9, 0.04, 0.96, 0.96, 0, 21, w); p.box(0.04, 0.9, 0.96, 0.96, 0, 21, w); crenels(p, 0.07, 0.93, 0.93, 0.93, 21, w);
    for (const [u, v] of [[0.07, 0.93], [0.93, 0.93], [0.93, 0.07]]) { p.box(u - 0.07, v - 0.07, u + 0.07, v + 0.07, 0, 30, w); p.cone(u, v, 8, 30, 10, C.malachite); }
    p.arch("L", 0.96, 0.5, 0, 12, 18, C.wood); p.flag(0.3, 0.3, 50, C.malachite, 22);
  },
  inn(p) {
    p.shadow(0.58);
    const w = "#c2ab7c"; p.box(0.06, 0.06, 0.94, 0.94, 0, 2, C.sand); p.box(0.06, 0.06, 0.94, 0.2, 0, 28, w); p.box(0.06, 0.2, 0.2, 0.94, 0, 28, w);
    for (const a of [0.34, 0.5, 0.66, 0.82]) p.arch("L", 0.2, a, 2, 7, 18, C.dark); for (const a of [0.34, 0.5, 0.66]) p.arch("R", 0.2, a, 2, 7, 18, C.dark);
    p.drum(0.54, 0.54, 6, 2, 8, C.stone);
    p.box(0.8, 0.2, 0.94, 0.94, 0, 26, w); p.box(0.2, 0.8, 0.8, 0.94, 0, 26, w); crenels(p, 0.24, 0.84, 0.9, 0.9, 26, w);
    p.box(0.38, 0.78, 0.62, 0.98, 0, 42, shade(w, 0.12)); p.arch("L", 0.98, 0.5, 0, 12, 31, C.lapis); p.arch("L", 0.98, 0.5, 0, 9, 26, C.wood); crenels(p, 0.41, 0.81, 0.59, 0.95, 42, w);
    // A board for the name, and a camel.
    at(p, 0.78, 1.02, 0, (x, y) => { p.line([[x, y], [x, y - 30]], INK, 3); p.poly([[x - 13, y - 30], [x + 13, y - 30], [x + 13, y - 19], [x - 13, y - 19]], C.white, 1.3); for (const k of [-27, -23]) p.line([[x - 9, y + k], [x + 9, y + k]], C.wood, 1.2); });
    at(p, 0.16, 1.03, 0, (x, y) => { const g = p.g; g.fillStyle = "#c79a5b"; g.strokeStyle = INK; g.lineWidth = 1.3; g.beginPath(); g.moveTo(x - 12, y); g.lineTo(x - 11, y - 12); g.quadraticCurveTo(x - 9, y - 17, x - 4, y - 15); g.quadraticCurveTo(x, y - 25, x + 4, y - 15); g.quadraticCurveTo(x + 10, y - 14, x + 12, y - 25); g.lineTo(x + 19, y - 25); g.lineTo(x + 18, y - 21); g.lineTo(x + 15, y - 21); g.quadraticCurveTo(x + 13, y - 10, x + 8, y - 9); g.lineTo(x + 8, y); g.lineTo(x + 5, y); g.lineTo(x + 4, y - 8); g.lineTo(x - 7, y - 8); g.lineTo(x - 9, y); g.closePath(); g.fill(); g.stroke(); });
  },
  building(p, o) {
    p.shadow(0.4);
    p.box(0.2, 0.2, 0.8, 0.8, 0, 30, C.band); p.patch("L", 0.8, 0.5, 25, 38, 2.6, C.stone, 0);
    p.arch("L", 0.8, 0.38, 0, 11, 19, door(o)); p.arch("L", 0.8, 0.65, 10, 7, 11, pane(o)); p.arch("R", 0.8, 0.5, 10, 8, 12, pane(o));
    p.poly([p.P(0.15, 0.15, 30), p.P(0.85, 0.15, 30), p.P(0.5, 0.5, 52)], shade(o.roof, -0.2)); p.poly([p.P(0.85, 0.15, 30), p.P(0.85, 0.85, 30), p.P(0.5, 0.5, 52)], shade(o.roof, -0.12)); p.poly([p.P(0.15, 0.85, 30), p.P(0.85, 0.85, 30), p.P(0.5, 0.5, 52)], shade(o.roof, 0.14));
  },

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
  milestone(p) { p.box(0.42, 0.42, 0.58, 0.58, 0, 4, C.stone); p.drum(0.5, 0.5, 4.4, 4, 26, C.white); },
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
  dromon(p) {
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

function horse(p, x, y) {
  const g = p.g; g.fillStyle = C.wood; g.strokeStyle = INK; g.lineWidth = 1.4;
  g.beginPath(); g.moveTo(x - 15, y - 13); g.quadraticCurveTo(x - 4, y - 18, x + 7, y - 14); g.lineTo(x + 12, y - 26); g.lineTo(x + 15, y - 28); g.lineTo(x + 21, y - 21); g.lineTo(x + 15, y - 18); g.lineTo(x + 11, y - 7); g.lineTo(x + 10, y + 3); g.lineTo(x + 7, y + 3); g.lineTo(x + 5, y - 5); g.lineTo(x - 8, y - 5); g.lineTo(x - 9, y + 3); g.lineTo(x - 12, y + 3); g.closePath(); g.fill(); g.stroke();
  p.poly([[x - 5, y - 17], [x + 4, y - 17], [x + 3, y - 8], [x - 4, y - 8]], C.tile, 1.1); p.line([[x - 15, y - 13], [x - 19, y - 4]], INK, 2.6);
}

// An atlas paints a picture the first time it is asked for. Most of a map is
// a few kinds repeated, so a page of twenty holds almost any of them.
const BIG = { sophia: (p) => paintSophia(p), sophiaGlow: (p) => paintSophia(p, { glow: true }) };
const ACROSS = 5, DOWN = 4;
export function createAtlas(makeCanvas, sharp) {
  const pages = [], cells = new Map();
  let used = ACROSS * DOWN;
  return {
    sharp, pages,
    get(name, o = {}) {
      const look = { roof: o.roof || PLAIN_ROOF, v: o.v || 0, lit: Boolean(o.lit), off: Boolean(o.off), real: Boolean(o.real), fire: Boolean(o.fire) };
      const key = [name, ...Object.values(look)].join("|");
      let cell = cells.get(key);
      if (cell) return cell;
      if (BIG[name]) {
        // Too large for a page of its fellows: it has one to itself.
        const b = SOPHIA, canvas = makeCanvas(b.cellW * sharp, b.cellH * sharp), g = canvas.getContext("2d");
        g.scale(sharp, sharp); g.translate(b.ax, b.ay);
        BIG[name](pen(g));
        const at = pages.push({ canvas, dirty: true }) - 1;
        if (used < ACROSS * DOWN) used = ACROSS * DOWN; // the page before it is closed
        cell = { page: at, x: 0, y: 0, w: canvas.width, h: canvas.height, ax: b.ax / b.cellW, ay: b.ay / b.cellH };
        cells.set(key, cell);
        return cell;
      }
      if (used === ACROSS * DOWN) { pages.push({ canvas: makeCanvas(ACROSS * CELL_W * sharp, DOWN * CELL_H * sharp), dirty: true }); used = 0; }
      const page = pages[pages.length - 1], g = page.canvas.getContext("2d");
      const x = (used % ACROSS) * CELL_W, y = Math.floor(used / ACROSS) * CELL_H;
      used++;
      g.save(); g.scale(sharp, sharp);
      g.beginPath(); g.rect(x + 1, y + 1, CELL_W - 2, CELL_H - 2); g.clip();
      g.translate(x + ANCHOR_X, y + ANCHOR_Y);
      (PICTURES[name] || PICTURES.building)(pen(g), look);
      if (look.off) { // in shade, whatever it is
        g.globalCompositeOperation = "source-atop"; g.fillStyle = "rgba(38,22,58,.42)"; g.fillRect(-ANCHOR_X, -ANCHOR_Y, CELL_W, CELL_H);
      }
      g.restore();
      page.dirty = true;
      cell = { page: pages.length - 1, x: x * sharp, y: y * sharp, w: CELL_W * sharp, h: CELL_H * sharp, ax: ANCHOR_X / CELL_W, ay: ANCHOR_Y / CELL_H };
      cells.set(key, cell);
      return cell;
    },
  };
}

export const pictureNames = () => [...Object.keys(PICTURES), ...Object.keys(BIG)];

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

