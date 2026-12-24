// The map's pictures, all of them drawn here, in code, when the page opens.
// Nothing is loaded: the visualizer has to work with no network at all.
//
// Everything is painted onto one sheet with a 2D canvas and cut into sprites
// from there. The rules that make it one style:
//
//   the light comes from the left, so a left wall is the wall's own colour,
//   a right wall is darker and a roof is lighter;
//   every shape has the same dark porphyry outline;
//   gold is only for what an icon painter would gild: domes, crosses, halos.
//
// A picture stands on ONE plot, a diamond 128 by 64, and is anchored at that
// diamond's top corner.

export const CELL_W = 160, CELL_H = 224;
export const ANCHOR_X = 80, ANCHOR_Y = CELL_H - 72;
const SHARP = 2;          // sheet pixels per world pixel
const COLUMNS = 12;

const INK = "#2a0b2e";
const C = {
  gold: "#d9a521", pale: "#f5d77a", purple: "#5e1a5a", porphyry: "#4b1248",
  marble: "#eadfc4", stone: "#cdbd94", brick: "#b4573a", band: "#ddcba0",
  tile: "#a8432b", lead: "#6f8894", lapis: "#1f5c99", sea: "#2f77b5",
  malachite: "#2f7d5b", leaf: "#3f7a4a", wood: "#8a5a33", dark: "#3a2230",
};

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
  for (const [u, v] of [[u0, v1], [(u0 + u1) / 2, v1], [u1, v1], [u1, (v0 + v1) / 2], [u1, v0]]) {
    p.box(u - 0.035, v - 0.035, u + 0.035, v + 0.035, z, z + 7, col);
  }
};

// Every picture. The names are the kinds of map-kinds.js, and then the parts
// of the city that are not resources.
const PICTURES = {
  basilica(p) {
    p.shadow(0.62);
    p.box(0.06, 0.1, 0.94, 0.9, 0, 30, C.marble);
    for (const a of [0.2, 0.36, 0.64, 0.8]) p.arch("L", 0.9, a, 6, 8, 17);
    for (const a of [0.26, 0.42, 0.58, 0.74]) p.arch("R", 0.94, a, 6, 7, 17);
    p.arch("L", 0.9, 0.5, 0, 13, 24, C.purple);
    p.patch("L", 0.9, 0.5, 30, 56, 4, C.brick, 0.8);
    p.dome(0.5, 0.26, 21, 30, 16, C.lead, false);
    p.dome(0.24, 0.5, 21, 30, 16, C.lead, false);
    p.box(0.27, 0.27, 0.73, 0.73, 30, 46, C.stone);
    p.drum(0.5, 0.5, 26, 48, 60, C.marble);
    for (const k of [-18, -9, 0, 9, 18]) { const [x, y] = p.P(0.5, 0.5, 47); p.g.fillStyle = C.dark; p.g.fillRect(x + k - 1.8, y - 2 + (4 - Math.abs(k) / 5), 3.6, 8); }
    p.dome(0.5, 0.5, 27, 61, 30, C.gold);
    p.dome(0.5, 0.8, 12, 30, 11, C.lead, false);
  },
  barracks(p) {
    p.shadow();
    p.box(0.08, 0.28, 0.92, 0.74, 0, 24, C.stone);
    for (const a of [0.2, 0.4, 0.6, 0.8]) p.arch("L", 0.74, a, 0, 10, 17, a === 0.4 ? C.purple : C.dark);
    p.arch("R", 0.92, 0.51, 6, 9, 13);
    p.gable(0.05, 0.24, 0.95, 0.78, 24, 17, C.tile);
    p.flag(0.12, 0.5, 40, C.brick);
  },
  house(p) {
    p.shadow(0.44);
    p.box(0.18, 0.2, 0.82, 0.78, 0, 34, C.marble);
    p.arch("L", 0.78, 0.36, 0, 12, 21, C.wood);
    p.arch("L", 0.78, 0.66, 12, 8, 13, C.lapis);
    p.arch("R", 0.82, 0.49, 12, 9, 14, C.lapis);
    p.gable(0.13, 0.15, 0.87, 0.83, 34, 22, C.tile);
    p.box(0.3, 0.32, 0.4, 0.42, 48, 64, C.brick);
  },
  workshop(p) {
    p.shadow(0.46);
    p.box(0.14, 0.24, 0.86, 0.76, 0, 28, C.band);
    p.arch("L", 0.76, 0.3, 0, 19, 23);
    p.patch("L", 0.76, 0.68, 7, 24, 13, C.wood);
    p.awning("L", 0.76, 0.5, 34, 45, C.malachite, C.marble);
    p.box(0.12, 0.22, 0.88, 0.78, 28, 33, C.stone);
    p.arch("R", 0.86, 0.5, 9, 10, 15, C.gold);
    p.drum(0.7, 0.4, 7, 33, 58, C.brick);
    p.dome(0.36, 0.48, 17, 33, 13, C.malachite, false);
  },
  cell(p) {
    p.shadow(0.3);
    p.drum(0.5, 0.52, 23, 0, 17, C.marble);
    p.dome(0.5, 0.52, 24, 18, 18, C.lead, false);
    const [x, y] = p.P(0.5, 0.52); p.g.beginPath(); p.g.moveTo(x - 12, y + 10); p.g.lineTo(x - 12, y - 3); p.g.arc(x - 7, y - 3, 5, Math.PI, 0); p.g.lineTo(x - 2, y + 11); p.g.closePath(); p.g.fillStyle = C.dark; p.g.fill(); p.ink(1.2);
  },
  granary(p) {
    p.shadow(0.5);
    for (const [u, v] of [[0.34, 0.3], [0.7, 0.4], [0.36, 0.68]]) {
      p.drum(u, v, 21, 0, 36, C.band);
      const [x, y] = p.P(u, v); p.g.strokeStyle = C.brick; p.g.lineWidth = 3; for (const z of [11, 24]) { p.g.beginPath(); p.g.ellipse(x, y - z, 21, 10.5, 0, 0.05, Math.PI - 0.05); p.g.stroke(); }
      p.cone(u, v, 24, 36, 22, C.gold);
    }
  },
  cistern(p) {
    p.shadow(0.55);
    p.box(0.08, 0.08, 0.92, 0.92, 0, 9, C.stone);
    p.poly([p.P(0.18, 0.18, 9), p.P(0.82, 0.18, 9), p.P(0.82, 0.82, 9), p.P(0.18, 0.82, 9)], C.sea);
    for (const o of [0.32, 0.5, 0.68]) p.line([p.P(o, 0.26, 9), p.P(o, 0.74, 9)], "#8fc1e6", 1.4);
    for (const [u, v] of [[0.2, 0.2], [0.5, 0.2], [0.8, 0.2], [0.2, 0.5], [0.2, 0.8]]) p.column(u, v, 9, 40);
    p.box(0.12, 0.12, 0.88, 0.28, 44, 51, C.brick);
    p.box(0.12, 0.28, 0.28, 0.88, 44, 51, C.brick);
    p.column(0.8, 0.8, 9, 34);
  },
  arsenal(p) {
    p.shadow();
    p.box(0.08, 0.2, 0.92, 0.8, 0, 32, C.brick);
    for (const z of [10, 22]) p.patch("L", 0.8, 0.5, z, 54, 4, C.band, 0);
    p.arch("L", 0.8, 0.3, 0, 23, 28, C.wood); p.arch("L", 0.8, 0.7, 0, 23, 28, C.wood);
    p.arch("R", 0.92, 0.5, 8, 11, 17);
    p.gable(0.05, 0.16, 0.95, 0.5, 32, 13, C.lead); p.gable(0.05, 0.5, 0.95, 0.84, 32, 13, C.lead);
    p.box(0.74, 0.84, 0.88, 0.97, 0, 11, C.wood); p.box(0.6, 0.86, 0.72, 0.97, 0, 8, C.wood);
  },
  library(p) {
    p.shadow();
    p.box(0.1, 0.18, 0.9, 0.82, 0, 6, C.stone);
    p.box(0.18, 0.24, 0.84, 0.66, 6, 38, C.marble);
    for (const a of [0.3, 0.42, 0.6, 0.72]) for (const z of [12, 21, 30]) p.patch("L", 0.66, a, z, 6, 6, z === 21 ? C.gold : C.purple, 0.8);
    for (const u of [0.18, 0.34, 0.51, 0.68, 0.85]) p.column(u, 0.76, 6, 36);
    p.box(0.12, 0.2, 0.9, 0.82, 40, 45, C.stone);
    p.gable(0.12, 0.2, 0.9, 0.82, 45, 18, C.malachite);
  },
  treasury(p) {
    p.shadow(0.45);
    p.box(0.16, 0.16, 0.84, 0.84, 0, 36, C.porphyry);
    p.patch("L", 0.84, 0.5, 35, 43, 4, C.gold, 0.8); p.patch("R", 0.84, 0.5, 35, 43, 4, C.gold, 0.8);
    p.arch("L", 0.84, 0.5, 0, 22, 29, C.gold);
    p.arch("L", 0.84, 0.5, 9, 6, 11, C.dark);
    p.arch("R", 0.84, 0.5, 14, 7, 11, C.gold);
    p.drum(0.5, 0.5, 25, 38, 46, C.purple);
    p.dome(0.5, 0.5, 26, 47, 24, C.gold);
  },
  seal(p) {
    p.shadow(0.3);
    p.box(0.3, 0.3, 0.7, 0.7, 0, 13, C.stone); p.box(0.38, 0.38, 0.62, 0.62, 13, 22, C.marble);
    const [x, y] = p.P(0.5, 0.5, 45); const g = p.g;
    g.beginPath(); g.arc(x + 3, y, 23, 0, 7); g.fillStyle = shade(C.gold, -0.35); g.fill(); p.ink(1.6);
    g.beginPath(); g.arc(x, y, 23, 0, 7); g.fillStyle = C.gold; g.fill(); p.ink(1.6);
    g.beginPath(); g.arc(x, y, 18, 0, 7); g.strokeStyle = C.brick; g.lineWidth = 1.4; g.setLineDash([2, 2.4]); g.stroke(); g.setLineDash([]);
    g.beginPath(); g.arc(x, y - 4, 6, 0, 7); g.fillStyle = C.purple; g.fill();
    g.beginPath(); g.arc(x, y + 13, 11, Math.PI * 1.08, Math.PI * 1.92); g.closePath(); g.fill();
  },
  chrysobull(p) {
    p.shadow(0.3);
    p.box(0.3, 0.34, 0.7, 0.68, 0, 10, C.stone);
    const [x, y] = p.P(0.5, 0.5, 10);
    p.poly([[x - 19, y - 56], [x + 19, y - 56], [x + 19, y - 6], [x - 19, y - 6]], "#f3e6c4");
    for (let i = 0; i < 5; i++) p.line([[x - 13, y - 47 + i * 7], [x + (i === 4 ? 2 : 13), y - 47 + i * 7]], C.brick, 1.8);
    p.poly([[x - 24, y - 61], [x + 24, y - 61], [x + 24, y - 54], [x - 24, y - 54]], C.wood);
    p.poly([[x - 24, y - 8], [x + 24, y - 8], [x + 24, y - 1], [x - 24, y - 1]], C.wood);
    p.g.beginPath(); p.g.arc(x + 10, y - 12, 8, 0, 7); p.g.fillStyle = C.gold; p.g.fill(); p.ink(1.5);
  },
  dromos(p) {
    p.shadow();
    p.box(0.1, 0.28, 0.9, 0.72, 0, 26, C.band);
    for (const a of [0.24, 0.5, 0.76]) p.arch("L", 0.72, a, 0, 18, 23);
    p.arch("R", 0.9, 0.5, 5, 11, 16, C.lapis);
    p.gable(0.06, 0.24, 0.94, 0.76, 26, 14, C.lapis);
    p.flag(0.5, 0.5, 38, C.gold, 30);
    // A horse waits in the middle arch.
    const [x, y] = p.P(0.5, 0.86); const g = p.g;
    g.fillStyle = C.wood; g.strokeStyle = INK; g.lineWidth = 1.4;
    g.beginPath(); g.moveTo(x - 13, y - 12); g.quadraticCurveTo(x - 4, y - 16, x + 6, y - 12); g.lineTo(x + 12, y - 22); g.lineTo(x + 18, y - 18); g.lineTo(x + 13, y - 14); g.lineTo(x + 9, y - 5); g.lineTo(x + 8, y + 3); g.lineTo(x + 5, y + 3); g.lineTo(x + 4, y - 4); g.lineTo(x - 7, y - 4); g.lineTo(x - 8, y + 3); g.lineTo(x - 11, y + 3); g.closePath(); g.fill(); g.stroke();
  },
  guard(p) {
    p.shadow(0.36);
    p.box(0.28, 0.28, 0.72, 0.72, 0, 66, C.brick);
    for (const z of [14, 32, 50]) { p.patch("L", 0.72, 0.5, z, 27, 4, C.band, 0); p.patch("R", 0.72, 0.5, z, 27, 4, shade(C.band, -0.28), 0); }
    p.arch("L", 0.72, 0.5, 0, 11, 13, C.wood); p.arch("L", 0.72, 0.5, 37, 5, 10); p.arch("R", 0.72, 0.5, 37, 5, 10);
    p.box(0.22, 0.22, 0.78, 0.78, 66, 73, C.stone);
    crenels(p, 0.26, 0.26, 0.74, 0.74, 73, C.stone);
    p.flag(0.5, 0.5, 74, C.brick, 24);
  },
  gatehouse(p) {
    p.shadow(0.6);
    p.box(0.3, 0.36, 0.7, 0.64, 0, 38, C.marble);
    p.box(0.7, 0.28, 0.98, 0.72, 0, 58, C.marble); p.box(0.02, 0.28, 0.3, 0.72, 0, 58, C.marble);
    p.arch("L", 0.64, 0.5, 0, 20, 31, C.gold); p.arch("L", 0.64, 0.5, 0, 14, 25, C.dark);
    for (const u of [0.16, 0.84]) { p.arch("L", 0.72, u, 30, 6, 13); p.patch("L", 0.72, u, 20, 17, 4, C.gold, 0.8); }
    crenels(p, 0.05, 0.31, 0.27, 0.69, 58, C.marble); crenels(p, 0.73, 0.31, 0.95, 0.69, 58, C.marble);
  },
  postern(p) {
    p.shadow(0.4);
    p.box(0.1, 0.42, 0.9, 0.62, 0, 34, C.brick);
    p.patch("L", 0.62, 0.5, 14, 51, 4, C.band, 0); p.patch("L", 0.62, 0.5, 28, 51, 4, C.band, 0);
    p.arch("L", 0.62, 0.5, 0, 15, 25, C.marble); p.arch("L", 0.62, 0.5, 0, 10, 20, C.purple);
    crenels(p, 0.13, 0.45, 0.87, 0.59, 34, C.brick);
  },
  customs(p) {
    p.shadow(0.44);
    p.box(0.16, 0.26, 0.84, 0.72, 0, 25, C.stone);
    p.arch("L", 0.72, 0.32, 0, 14, 21); p.patch("L", 0.72, 0.68, 6, 27, 11, C.dark);
    p.awning("L", 0.76, 0.5, 35, 43, C.brick, C.pale);
    p.box(0.13, 0.23, 0.87, 0.75, 27, 31, C.wood);
    const [x, y] = p.P(0.5, 0.48, 31);
    p.line([[x, y], [x, y - 30]], INK, 3); p.line([[x - 20, y - 25], [x + 20, y - 30]], INK, 3); p.line([[x - 20, y - 25], [x + 20, y - 30]], C.gold, 1.4);
    for (const [dx, dy] of [[-20, -25], [20, -30]]) { p.poly([[x + dx - 9, y + dy + 13], [x + dx + 9, y + dy + 13], [x + dx + 5, y + dy + 19], [x + dx - 5, y + dy + 19]], C.gold, 1.3); p.line([[x + dx - 8, y + dy + 13], [x + dx, y + dy], [x + dx + 8, y + dy + 13]], INK, 1); }
  },
  market(p) {
    p.shadow();
    [[0.3, 0.3, C.brick], [0.7, 0.34, C.lapis], [0.32, 0.72, C.malachite], [0.72, 0.74, C.purple]].forEach(([u, v, col]) => {
      p.box(u - 0.15, v - 0.13, u + 0.15, v + 0.13, 0, 9, C.wood);
      for (let i = 0; i < 3; i++) { const [x, y] = p.P(u - 0.09 + i * 0.09, v + 0.05, 11); p.g.beginPath(); p.g.arc(x, y, 3.4, 0, 7); p.g.fillStyle = [C.gold, C.tile, C.leaf][i]; p.g.fill(); p.ink(1); }
      p.line([p.P(u - 0.14, v + 0.13, 9), p.P(u - 0.14, v + 0.13, 27)], INK, 2); p.line([p.P(u + 0.14, v + 0.13, 9), p.P(u + 0.14, v + 0.13, 27)], INK, 2);
      p.gable(u - 0.19, v - 0.17, u + 0.19, v + 0.17, 27, 11, col);
    });
  },
  milion(p) {
    p.shadow(0.4);
    p.box(0.2, 0.2, 0.8, 0.8, 0, 5, C.stone);
    for (const [u, v] of [[0.28, 0.28], [0.72, 0.28], [0.28, 0.72]]) p.box(u - 0.07, v - 0.07, u + 0.07, v + 0.07, 5, 34, C.marble);
    const [x, y] = p.P(0.5, 0.5, 5); p.poly([[x - 5, y + 2], [x - 4, y - 21], [x, y - 25], [x + 4, y - 21], [x + 5, y + 2]], C.gold);
    p.box(0.65, 0.65, 0.79, 0.79, 5, 34, C.marble);
    p.box(0.18, 0.18, 0.82, 0.82, 34, 42, C.stone);
    p.dome(0.5, 0.5, 24, 43, 21, C.lead);
  },
  jetty(p) {
    p.shadow(0.3);
    p.box(0.26, 0.38, 0.8, 0.62, 5, 10, C.wood);
    for (const [u, v] of [[0.3, 0.62], [0.76, 0.62]]) p.line([p.P(u, v, 5), p.P(u, v, -3)], INK, 4);
    for (const u of [0.32, 0.74]) { p.drum(u, 0.42, 4, 10, 30, C.wood); }
    p.line([p.P(0.32, 0.42, 26), p.P(0.53, 0.42, 17), p.P(0.74, 0.42, 26)], C.pale, 2);
    p.box(0.46, 0.47, 0.6, 0.58, 10, 20, C.gold);
  },
  bridge(p) {
    p.shadow(0.5);
    p.box(0.02, 0.36, 0.98, 0.64, 13, 26, C.stone);
    for (const a of [0.22, 0.5, 0.78]) p.arch("L", 0.64, a, 0, 21, 19, C.lapis);
    p.box(0.02, 0.58, 0.98, 0.64, 26, 32, C.marble);
    for (const u of [0.05, 0.95]) p.column(u, 0.61, 26, 46);
  },
  harbour(p) {
    p.shadow(0.4);
    p.box(0.12, 0.12, 0.72, 0.62, 0, 8, C.stone);
    p.drum(0.34, 0.34, 15, 8, 40, C.marble); p.drum(0.34, 0.34, 11, 40, 60, C.brick);
    const [x, y] = p.P(0.34, 0.34, 62); p.g.beginPath(); p.g.moveTo(x - 7, y); p.g.quadraticCurveTo(x - 6, y - 12, x, y - 19); p.g.quadraticCurveTo(x + 7, y - 11, x + 7, y); p.g.closePath(); p.g.fillStyle = C.pale; p.g.fill(); p.ink(1.5);
    hull(p, ...p.P(0.72, 0.84), C.wood, C.purple, 0.8);
  },
  causeway(p) {
    p.shadow(0.55);
    p.box(0, 0.34, 1, 0.66, 0, 5, C.marble);
    for (const u of [0.18, 0.5, 0.82]) p.column(u, 0.36, 5, 42);
    p.box(0.1, 0.32, 0.9, 0.4, 46, 51, C.gold);
    for (const u of [0.18, 0.5, 0.82]) p.column(u, 0.64, 5, 36);
  },
  forum(p) {
    p.shadow(0.55);
    p.box(0.08, 0.08, 0.92, 0.92, 0, 4, C.marble);
    for (let i = 0; i < 9; i++) { const a = (i / 9) * Math.PI * 2 + 3.6; const u = 0.5 + Math.cos(a) * 0.36, v = 0.5 + Math.sin(a) * 0.36; if (u + v < 1.05) p.column(u, v, 4, 27); }
    p.drum(0.5, 0.5, 8, 4, 66, C.purple); p.box(0.42, 0.42, 0.58, 0.58, 4, 13, C.stone);
    const [x, y] = p.P(0.5, 0.5, 68); p.poly([[x - 6, y], [x - 4, y - 14], [x + 4, y - 14], [x + 6, y]], C.gold); p.g.beginPath(); p.g.arc(x, y - 19, 5, 0, 7); p.g.fillStyle = C.pale; p.g.fill(); p.ink(1.4);
    for (let i = 0; i < 9; i++) { const a = (i / 9) * Math.PI * 2 + 3.6; const u = 0.5 + Math.cos(a) * 0.36, v = 0.5 + Math.sin(a) * 0.36; if (u + v >= 1.05) p.column(u, v, 4, 27); }
  },
  ally(p) {
    p.shadow(0.62);
    p.box(0.05, 0.05, 0.95, 0.12, 0, 26, C.stone); p.box(0.05, 0.05, 0.12, 0.95, 0, 26, C.stone);
    p.box(0.24, 0.24, 0.5, 0.5, 0, 34, C.marble); p.dome(0.37, 0.37, 13, 34, 13, C.malachite, false);
    p.box(0.56, 0.24, 0.82, 0.44, 0, 24, C.band); p.gable(0.54, 0.22, 0.84, 0.46, 24, 10, C.tile);
    p.box(0.24, 0.58, 0.46, 0.8, 0, 22, C.band); p.gable(0.22, 0.56, 0.48, 0.82, 22, 10, C.tile);
    p.box(0.05, 0.88, 0.95, 0.95, 0, 22, C.stone); p.box(0.88, 0.05, 0.95, 0.95, 0, 22, C.stone);
    p.arch("L", 0.95, 0.5, 0, 13, 18, C.wood);
    p.flag(0.92, 0.92, 22, C.malachite, 30);
  },
  inn(p) {
    p.shadow(0.48);
    p.box(0.12, 0.2, 0.88, 0.8, 0, 22, C.stone);
    p.arch("L", 0.8, 0.5, 0, 17, 20, C.wood);
    p.box(0.1, 0.18, 0.9, 0.82, 22, 26, C.wood);
    p.box(0.18, 0.26, 0.82, 0.72, 26, 44, C.marble);
    for (const a of [0.3, 0.5, 0.7]) p.arch("L", 0.72, a, 29, 8, 12, C.pale);
    p.gable(0.14, 0.22, 0.86, 0.76, 44, 14, C.purple);
    const [x, y] = p.P(0.9, 0.86, 30); p.line([[x - 8, y], [x + 8, y]], INK, 2.4); p.poly([[x - 4, y + 3], [x + 6, y + 3], [x + 6, y + 14], [x - 4, y + 14]], C.gold, 1.4);
  },
  building(p) {
    p.shadow(0.42);
    p.box(0.18, 0.18, 0.82, 0.82, 0, 7, C.stone);
    p.box(0.28, 0.28, 0.72, 0.72, 7, 32, C.band);
    p.arch("L", 0.72, 0.5, 7, 12, 19); p.arch("R", 0.72, 0.5, 11, 9, 14);
    p.box(0.22, 0.22, 0.78, 0.78, 32, 37, C.stone);
    p.cone(0.5, 0.5, 32, 38, 21, C.brick);
  },

  // ---- what is not a resource ----
  tree(p) {
    const [x, y] = p.P(0.5, 0.5); p.g.beginPath(); p.g.ellipse(x + 3, y + 1, 11, 5, 0, 0, 7); p.g.fillStyle = "rgba(42,11,46,.17)"; p.g.fill();
    p.line([[x, y], [x, y - 9]], C.wood, 4);
    p.g.beginPath(); p.g.moveTo(x, y - 52); p.g.quadraticCurveTo(x + 13, y - 20, x + 6, y - 7); p.g.lineTo(x - 6, y - 7); p.g.quadraticCurveTo(x - 13, y - 20, x, y - 52); p.g.fillStyle = C.leaf; p.g.fill(); p.ink(1.5);
    p.line([[x - 3, y - 15], [x - 1, y - 38]], "#7dab70", 2);
  },
  // One plot of wall along u at v = 0, and one along v at u = 0.
  wallU: (p) => wall(p, 0, -0.07, 1, 0.07),
  wallV: (p) => wall(p, -0.07, 0, 0.07, 1),
  tower(p) {
    p.box(-0.17, -0.17, 0.17, 0.17, 0, 44, C.brick);
    for (const z of [10, 24, 38]) { p.patch("L", 0.17, 0, z, 21, 4, C.band, 0); p.patch("R", 0.17, 0, z, 21, 4, shade(C.band, -0.28), 0); }
    p.arch("L", 0.17, 0, 26, 5, 9); p.arch("R", 0.17, 0, 26, 5, 9);
    crenels(p, -0.15, -0.15, 0.15, 0.15, 44, C.band);
  },
  gateU(p) {
    wall(p, 0, -0.07, 1, 0.07);
    p.box(0.14, -0.15, 0.36, 0.15, 0, 42, C.marble); p.box(0.36, -0.1, 0.64, 0.1, 0, 36, C.marble);
    p.arch("L", 0.1, 0.5, 0, 16, 27, C.gold); p.arch("L", 0.1, 0.5, 0, 11, 21, C.dark);
    p.box(0.64, -0.15, 0.86, 0.15, 0, 42, C.marble);
    crenels(p, 0.17, -0.12, 0.33, 0.12, 42, C.marble); crenels(p, 0.67, -0.12, 0.83, 0.12, 42, C.marble);
  },
  scaffold(p) {
    for (const [u, v] of [[0.1, 0.9], [0.5, 0.9], [0.9, 0.9], [0.9, 0.5], [0.9, 0.1]]) p.line([p.P(u, v), p.P(u, v, 74)], C.wood, 3);
    for (const z of [24, 48, 70]) { p.line([p.P(0.05, 0.9, z), p.P(0.95, 0.9, z)], C.gold, 2.6); p.line([p.P(0.9, 0.05, z), p.P(0.9, 0.95, z)], shade(C.gold, -0.25), 2.6); }
    p.line([p.P(0.1, 0.9), p.P(0.5, 0.9, 48)], C.wood, 2); p.line([p.P(0.9, 0.5, 48), p.P(0.9, 0.1)], C.wood, 2);
  },
  ruins(p) {
    p.shadow(0.4);
    p.box(0.2, 0.24, 0.42, 0.34, 0, 20, C.stone); p.box(0.2, 0.34, 0.3, 0.7, 0, 9, C.stone);
    p.box(0.62, 0.3, 0.76, 0.42, 0, 13, C.stone);
    p.drum(0.6, 0.66, 6, 0, 24, C.marble); p.drum(0.8, 0.62, 6, 0, 8, C.marble);
    for (const [u, v, s] of [[0.44, 0.76, 0.09], [0.56, 0.86, 0.06], [0.3, 0.84, 0.07], [0.76, 0.8, 0.08]]) p.box(u, v, u + s, v + s, 0, s * 70, C.stone);
  },
  smoke(p) {
    const [x, y] = p.P(0.5, 0.5, 40);
    [[0, 0, 15], [9, -18, 18], [-3, -39, 21], [9, -61, 16]].forEach(([dx, dy, r], i) => { p.g.beginPath(); p.g.arc(x + dx, y + dy, r, 0, 7); p.g.fillStyle = ["#3a2230", "#51404a", "#6b5c64", "#8b7f84"][i]; p.g.fill(); p.ink(1.5); });
    p.poly([[x - 13, y + 22], [x - 8, y - 4], [x - 1, y + 9], [x + 6, y - 9], [x + 13, y + 22]], C.tile); p.poly([[x - 5, y + 22], [x, y + 8], [x + 6, y + 22]], C.pale, 0);
  },
  halo(p) {
    const [x, y] = p.P(0.5, 0.5, 30); const g = p.g;
    for (let i = 0; i < 32; i++) { const a = (i / 32) * Math.PI * 2; p.line([[x + Math.cos(a) * 60, y + Math.sin(a) * 60], [x + Math.cos(a) * 71, y + Math.sin(a) * 71]], i % 2 ? C.gold : C.brick, 3); }
    g.beginPath(); g.arc(x, y, 59, 0, 7); g.fillStyle = C.pale; g.fill(); g.strokeStyle = C.gold; g.lineWidth = 6; g.stroke();
    g.beginPath(); g.arc(x, y, 63, 0, 7); p.ink(1.6); g.beginPath(); g.arc(x, y, 55, 0, 7); p.ink(1);
  },
  ship(p) { hull(p, ...p.P(0.5, 0.5), C.wood, C.marble, 1.15); },
  standard(p) {
    const [x, y] = p.P(0.5, 0.5); p.line([[x, y], [x, y - 92]], INK, 4.5); p.line([[x, y], [x, y - 92]], C.gold, 2.2);
    p.g.fillStyle = "#ffffff"; p.poly([[x - 19, y - 86], [x + 19, y - 86], [x + 19, y - 42], [x, y - 34], [x - 19, y - 42]], "#ffffff"); p.cross(x, y - 90, 0.9);
  },
};

function wall(p, u0, v0, u1, v1) {
  p.box(u0, v0, u1, v1, 0, 26, C.brick);
  const u = u1 - u0 > 0.5;
  for (const z of [9, 19]) {
    if (u) p.patch("L", v1, 0.5, z, 64, 3.6, C.band, 0); else p.patch("R", u1, 0.5, z, 64, 3.6, shade(C.band, -0.2), 0);
  }
  for (const a of [0.12, 0.37, 0.62, 0.87]) {
    if (u) p.box(a - 0.06, v0, a + 0.06, v1, 26, 32, C.band); else p.box(u0, a - 0.06, u1, a + 0.06, 26, 32, C.band);
  }
}

function hull(p, x, y, wood, sail, s) {
  const g = p.g;
  g.beginPath(); g.moveTo(x - 25 * s, y - 9 * s); g.quadraticCurveTo(x - 19 * s, y + 7 * s, x, y + 7 * s); g.quadraticCurveTo(x + 19 * s, y + 6 * s, x + 28 * s, y - 13 * s); g.quadraticCurveTo(x, y - 1 * s, x - 25 * s, y - 9 * s); g.closePath();
  g.fillStyle = wood; g.fill(); p.ink(1.6);
  p.line([[x, y - 3 * s], [x, y - 41 * s]], INK, 2.6);
  p.poly([[x - 15 * s, y - 37 * s], [x + 15 * s, y - 41 * s], [x + 20 * s, y - 13 * s], [x - 11 * s, y - 10 * s]], sail);
  p.cross(x + 3 * s, y - 18 * s, 0.9 * s);
}

// paintSheet draws everything and says where each picture is on the sheet.
export function paintSheet(makeCanvas) {
  const names = Object.keys(PICTURES);
  const rows = Math.ceil(names.length / COLUMNS);
  const canvas = makeCanvas(COLUMNS * CELL_W * SHARP, rows * CELL_H * SHARP);
  const g = canvas.getContext("2d");
  const frames = {};
  names.forEach((name, i) => {
    const x = (i % COLUMNS) * CELL_W, y = Math.floor(i / COLUMNS) * CELL_H;
    g.save();
    g.scale(SHARP, SHARP);
    g.beginPath(); g.rect(x + 1, y + 1, CELL_W - 2, CELL_H - 2); g.clip();
    g.translate(x + ANCHOR_X, y + ANCHOR_Y);
    PICTURES[name](pen(g));
    g.restore();
    frames[name] = { x: x * SHARP, y: y * SHARP, w: CELL_W * SHARP, h: CELL_H * SHARP };
  });
  return { canvas, frames, sharp: SHARP };
}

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

export const pictureNames = () => Object.keys(PICTURES);
