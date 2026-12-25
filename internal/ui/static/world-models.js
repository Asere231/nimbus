// Every building of the 3D world, in metres, standing on a plot of 24 by 24
// with its middle at 0,0. What each is modelled on is in
// docs/CONSTANTINOPLE-CATALOGUE.md.
//
// One description gives two meshes. The near one has windows, columns and
// crosses; the far one leaves those out and rounds things with fewer sides.

import { mesh, COL, PAT, tone } from "./world-mesh.js";
import { sophia } from "./world-sophia.js";
import { SCENERY } from "./world-scenery.js";
import { hash32 } from "./map-geo.js";
import { scaleOf, standing } from "./map-scale.js";

const { rose, brick, stone, marble, porphyry, gold, wood, dark, verd, lit, water, purple, red, blue, green, cream, leaf, cypress, olive, trunk, skin, rope } = COL;
const { brick: B, ashlar: A, window: W, water: SEA, gold: G, plaster: P, tile: T } = PAT;

// ---- parts that many share -------------------------------------------------
// A block of rooms: floors with windows on all sides under a roof.
function hall(m, x, z, w, d, floors, { y = 0, high = 3.6, col = rose, k = B, roof = 0x888888, up = 2.8, along = w >= d ? "x" : "z", flat = false, trim = marble, gap = 3 } = {}) {
  const h = floors * high;
  m.box(x, y, z, w, h, d, col, k, tone(roof, 0.1), 0);
  if (m.fine) for (let f = 0; f < floors; f++) {
    const base = y + f * high + 1.05, nx = Math.max(1, Math.floor((w - 1.5) / gap)), nz = Math.max(1, Math.floor((d - 1.5) / gap));
    m.row(x, base, z + d / 2, 0, nx, gap, 1.15, 1.9); m.row(x, base, z - d / 2, 2, nx, gap, 1.15, 1.9); m.row(x + w / 2, base, z, 1, nz, gap, 1.15, 1.9); m.row(x - w / 2, base, z, 3, nz, gap, 1.15, 1.9);
    if (f) m.box(x, y + f * high - 0.15, z, w + 0.3, 0.3, d + 0.3, trim);
  }
  m.box(x, y + h, z, w + 0.8, 0.45, d + 0.8, trim, 0, tone(roof, 0.1), 0);
  if (!flat) m.gable(x, y + h + 0.45, z, w + 1.6, up, d + 1.6, roof, along, col);
  return y + h + 0.45;
}
// A round drum of windows with a dome and a cross.
function domed(m, x, y, z, r, drum, roof, { n = 8, col = rose, cross = 1, high = r * 0.8, k = B } = {}) {
  m.cyl(x, y, z, r, drum, col, { n: Math.max(12, n * 2), k, cap: false });
  if (m.fine) for (let i = 0; i < n; i++) { const a = ((i + 0.5) / n) * Math.PI * 2, c = Math.cos(a), s = Math.sin(a), R = r * 0.995 + 0.1, w = Math.min(1.1, r * 0.35), h = drum * 0.62, Q = (u, v) => [x + c * R - s * u, y + drum * 0.18 + v, z + s * R + c * u], N = [c, 0, s]; m.quad(Q(-w / 2, 0), Q(w / 2, 0), Q(w / 2, h), Q(-w / 2, h), N, lit, W); }
  m.cyl(x, y + drum, z, r + 0.35, 0.4, marble, { n: 16, cap: false }); m.dome(x, y + drum + 0.3, z, r + 0.25, high, roof, { n: 16, rings: 4 });
  if (cross) m.cross(x, y + drum + high, z, cross);
}
// A row of columns with a lean-to roof, along x, open towards +z.
function porch(m, x, z, w, h, deep, roof, n = Math.round(w / 3)) {
  for (let i = 0; i <= n; i++) m.col(x - w / 2 + (w * i) / n, 0, z + deep / 2 - 0.5, h);
  m.box(x, h, z, w + 1, 0.5, deep, marble); m.quad([x - w / 2 - 0.7, h + 0.5, z + deep / 2 + 0.3], [x + w / 2 + 0.7, h + 0.5, z + deep / 2 + 0.3], [x + w / 2 + 0.7, h + 1.9, z - deep / 2], [x - w / 2 - 0.7, h + 1.9, z - deep / 2], [0, 0.94, 0.34], roof, T);
}
// The teeth along the top of a wall, seen from the side.
function teeth(m, x, y, z, w, d, hex, n = Math.round(w / 2.4)) { if (!m.fine) return; for (let i = 0; i < n; i++) m.box(x - w / 2 + (w * (i + 0.5)) / n, y, z, (w / n) * 0.55, 1.5, d, hex, A); }
function crown(m, x, y, z, w, d, hex) { teeth(m, x, y, z + d / 2 - 0.35, w, 0.7, hex); teeth(m, x, y, z - d / 2 + 0.35, w, 0.7, hex); m.at(x, y, z, 1, () => { teeth(m, 0, 0, w / 2 - 0.35, d, 0.7, hex); teeth(m, 0, 0, -w / 2 + 0.35, d, 0.7, hex); }); }
function tower(m, x, z, w, h, { col = stone, k = B, roof = 0, d = w } = {}) {
  m.box(x, 0, z, w, h, d, col, k, stone, A); m.box(x, h, z, w + 0.7, 0.5, d + 0.7, marble, 0, stone, A);
  if (m.fine) for (const [f, X, Z] of [[0, x, z + d / 2], [1, x + w / 2, z], [2, x, z - d / 2], [3, x - w / 2, z]]) { m.win(X, h * 0.66, Z, f, 1, 2.4, dark, 0); m.win(X, h * 0.32, Z, f, 0.7, 2, dark, 0); }
  if (roof) m.hip(x, h + 0.5, z, w + 1.2, w * 0.62, d + 1.2, roof); else crown(m, x, h + 0.5, z, w + 0.7, d + 0.7, col);
}
const jar = (m, x, z, s = 1, hex = 0xc0703f) => { m.cyl(x, 0, z, 0.5 * s, 1.1 * s, hex, { r2: 0.95 * s, n: 9, cap: false }); m.cyl(x, 1.1 * s, z, 0.95 * s, 0.8 * s, hex, { r2: 0.42 * s, n: 9, cap: false }); m.cyl(x, 1.9 * s, z, 0.55 * s, 0.2 * s, tone(hex, -0.2), { n: 9, top: dark }); };
const crate = (m, x, z, s = 1.3) => m.box(x, 0, z, s, s, s, wood, 0, tone(wood, 0.2));
const pine = (m, x, z, s = 1) => { m.cyl(x, 0, z, 0.28 * s, 6.4 * s, trunk, { r2: 0.18 * s, n: 5, cap: false }); m.dome(x, 6 * s, z, 3.4 * s, 1.9 * s, leaf, { n: 9, rings: 2 }); };
const cypressAt = (m, x, z, s = 1) => { m.cyl(x, 0, z, 0.2 * s, 1 * s, trunk, { n: 5, cap: false }); m.cyl(x, 0.8 * s, z, 0.9 * s, 2.2 * s, cypress, { r2: 1.25 * s, n: 7, cap: false }); m.cyl(x, 3 * s, z, 1.25 * s, 6.4 * s, cypress, { r2: 0.05, n: 7, cap: false }); };
function horse(m, x, z, turn = 0, hex = 0x8a5a33) {
  m.at(x, 0, z, turn, () => { m.box(0, 1, 0, 2, 0.85, 0.62, hex); for (const a of [-0.75, 0.75]) for (const b of [-0.2, 0.2]) m.box(a, 0, b, 0.2, 1.05, 0.2, tone(hex, -0.2)); m.box(1.15, 1.5, 0, 0.45, 1.1, 0.36, hex); m.box(1.5, 2.2, 0, 0.8, 0.4, 0.34, hex); m.box(-1.1, 1, 0, 0.18, 0.8, 0.18, dark); });
}
function person(m, x, z, robe, y = 0) {
  // A tunic to the ankle, a cloak over one shoulder, arms, and a head with hair.
  m.cyl(x, y, z, 0.3, 0.95, robe, { r2: 0.19, n: 7, cap: false }); m.cyl(x, y + 0.95, z, 0.19, 0.5, tone(robe, 0.12), { r2: 0.24, n: 7, top: tone(robe, 0.12) });
  if (m.fine) { m.box(x, y + 0.93, z, 0.42, 0.07, 0.42, gold); for (const s of [-1, 1]) { m.box(x + 0.05, y + 0.82, z + s * 0.27, 0.13, 0.6, 0.12, tone(robe, -0.12)); m.box(x + 0.07, y + 0.72, z + s * 0.27, 0.1, 0.12, 0.1, skin); } m.box(x - 0.14, y + 0.35, z, 0.1, 1.08, 0.46, tone(robe, -0.3)); }
  m.cyl(x, y + 1.42, z, 0.07, 0.1, skin, { n: 5, cap: false }); m.dome(x, y + 1.6, z, 0.13, 0.17, skin, { n: 7, rings: 2, ribs: false }); m.cyl(x, y + 1.48, z, 0.06, 0.12, skin, { r2: 0.13, n: 7, cap: false }); m.dome(x - 0.025, y + 1.62, z, 0.145, 0.18, trunk, { n: 7, rings: 2, ribs: false });
}
function hull(m, x, y, z, long, wide, high, hex) {
  const n = 8, side = (i) => { const t = i / n, a = (t - 0.5) * long, w = (wide / 2) * Math.sin(Math.PI * Math.min(0.94, 0.12 + t * 0.82)) ** 0.6, lift = (Math.abs(t - 0.5) * 2) ** 3 * high * 0.7; return [a, w, lift]; };
  for (let i = 0; i < n; i++) for (const s of [-1, 1]) {
    const [a, w, l] = side(i), [b, v, k] = side(i + 1), N = [0, -0.25, s * 0.97];
    m.quad([x + a, y, z + s * w * 0.35], [x + b, y, z + s * v * 0.35], [x + b, y + high + k, z + s * v], [x + a, y + high + l, z + s * w], N, i % 2 ? hex : tone(hex, 0.08));
    m.quad([x + a, y + high + l - 0.35, z + s * w * 1.02], [x + b, y + high + k - 0.35, z + s * v * 1.02], [x + b, y + high + k, z + s * v * 1.03], [x + a, y + high + l, z + s * w * 1.03], [0, 0, s], gold, G);
    m.quad([x + a, y + high * 0.75, z], [x + b, y + high * 0.75, z], [x + b, y + high * 0.75, z + s * v * 0.9], [x + a, y + high * 0.75, z + s * w * 0.9], [0, 1, 0], tone(hex, 0.3));
  }
}
function sail(m, x, y, z, w, h, hex) { m.cyl(x, y, z, 0.2, h + 2.4, trunk, { n: 6 }); const n = 4; for (let i = 0; i < n; i++) { const p = i / n, q = (i + 1) / n, b = (t) => Math.sin(t * Math.PI) * 1.1; for (const s of [1, -1]) m.quad([x + 0.3 + b(p), y + 1.5 + h * p, z - w / 2], [x + 0.3 + b(p), y + 1.5 + h * p, z + w / 2], [x + 0.3 + b(q), y + 1.5 + h * q, z + w / 2], [x + 0.3 + b(q), y + 1.5 + h * q, z - w / 2], [s, 0, 0], hex, 0); } for (const s of [1, -1]) { const X = x + 0.3 + 1.1 + s * 0.12; m.quad([X, y + 2.4, z - 0.4], [X, y + 2.4, z + 0.4], [X, y + 0.6 + h, z + 0.4], [X, y + 0.6 + h, z - 0.4], [s, 0, 0], red); m.quad([X, y + 1.2 + h * 0.6, z - w * 0.3], [X, y + 1.2 + h * 0.6, z + w * 0.3], [X, y + 2 + h * 0.6, z + w * 0.3], [X, y + 2 + h * 0.6, z - w * 0.3], [s, 0, 0], red); } }
const chimney = (m, x, z, y, h = 5) => { m.box(x, y, z, 1.5, h, 1.5, brick, B); m.box(x, y + h, z, 1.9, 0.4, 1.9, stone, 0, dark); };
const yard = (m, w = 21, d = 21, hex = stone) => m.box(0, 0, 0, w, 0.25, d, hex, A, hex, A);

// ---- the kinds -------------------------------------------------------------
// r is the colour of the cloud's roofs, v a number that tells houses apart.
export const MODELS = {
  // compute
  monastery(m, r) { m.box(0, 0, 0, 19, 0.8, 17, stone, A, stone, A); m.box(0, 0.8, 0, 14, 11, 13, rose, B, tone(r, 0.1)); m.vault(0, 11.8, 0, 16, 4, 6, r, "x"); m.vault(0, 11.8, 0, 6, 4, 14.6, r, "z"); domed(m, 0, 13.4, 0, 4, 6, r, { n: 10, cross: 1.7 }); for (const a of [-5, 5]) for (const b of [-4.6, 4.6]) domed(m, a, 11.8, b, 1.9, 3.4, r, { n: 6, cross: 0.8 }); m.cyl(7, 0.8, 0, 3, 9, rose, { n: 14, a0: -1.6, a1: 1.6, k: B, cap: false }); m.dome(7, 9.8, 0, 3.2, 2.6, r, { n: 14, a0: -1.6, a1: 1.6 }); for (const f of [0, 2]) { const z = f ? -6.5 : 6.5; m.row(0, 2.2, z, f, 5, 2.6, 1.3, 3.4); m.row(0, 7.6, z, f, 5, 2.6, 1.3, 2.8); } m.row(7, 7, 4.8, 1, 1, 1, 1.2, 3); m.at(0, 0.8, 6.6, 0, () => { porch(m, 0, 1.6, 9, 4, 3, r, 4); }); m.sign(0, 11.9, 7.4, 0, 0.8); },
  refectory(m, r) { m.box(0, 0, 0, 20, 7, 10, rose, B); m.vault(0, 7, 0, 21, 4.4, 11, r, "x"); m.cyl(10, 0, 0, 3.6, 6, rose, { n: 14, a0: -1.6, a1: 1.6, k: B, cap: false }); m.dome(10, 6, 0, 3.8, 3, r, { n: 14, a0: -1.6, a1: 1.6 }); for (const f of [0, 2]) m.row(0, 2.2, f ? -5 : 5, f, 6, 3, 1.5, 3.8); m.win(-10.5, 0, 0, 3, 2.4, 4, porphyry, 0); m.box(-1, 0, 8.4, 9, 0.9, 1.6, wood); for (const x of [-4, -1, 2]) m.box(x, 0, 9.9, 1.6, 0.5, 0.5, wood); chimney(m, -7, -3.4, 6, 7); },
  dormitory(m, r) { const h = hall(m, 0, 0, 20, 10, 3, { roof: r, up: 3.4 }); m.box(0, 3.4, 6.2, 19, 0.3, 2.4, wood); m.box(0, 7, 6.2, 19, 0.3, 2.4, wood); if (m.fine) for (let i = 0; i < 8; i++) { m.box(-9 + i * 2.57, 0, 7.2, 0.28, h - 0.6, 0.28, wood); } for (const y of [4.3, 7.9]) m.box(0, y, 7.2, 19, 0.16, 0.12, wood); m.cross(0, h + 3.2, 0, 0.9); },
  insula(m, r) { m.box(0, 0, 0, 19, 4.6, 17, stone, A); m.row(0, 0, 8.5, 0, 5, 3.6, 2.6, 3.8, porphyry, 0); m.row(9.5, 0, 0, 1, 4, 3.8, 2.6, 3.8, porphyry, 0); const h = hall(m, 0, 0, 18, 16, 5, { y: 4.6, high: 3.2, roof: r, col: brick, up: 3, gap: 2.9 }); for (const [x, y] of [[-5, 8], [3, 11.2], [6, 14.4], [-2, 14.4]]) { m.box(x, y, 9, 3.4, 0.25, 1.8, wood); m.box(x, y + 0.9, 9.8, 3.4, 0.15, 0.12, wood); } for (const x of [-7.4, 0, 7.4]) m.quad([x - 1.8, 4.3, 8.6], [x + 1.8, 4.3, 8.6], [x + 1.8, 3.3, 11], [x - 1.8, 3.3, 11], [0, 0.92, 0.38], [red, green, purple][(x + 8) % 3 | 0]); },
  cell(m, r) { m.cyl(0, 0, 0, 6.2, 5, stone, { n: 16, k: B, cap: false }); m.cyl(0, 5, 0, 6.6, 0.4, marble, { n: 16, cap: false }); m.dome(0, 5.3, 0, 6.4, 5, r, { n: 18 }); m.cross(0, 10.2, 0, 1); m.box(0, 0, 5.6, 3, 4, 2, stone, B); m.gable(0, 4, 5.8, 3.8, 1.2, 2.8, r, "z"); m.win(0, 0, 6.6, 0, 1.7, 3, porphyry, 0); m.box(5.9, 0, 0, 0.8, 3.4, 2, stone, B); m.win(6.3, 1.4, 0, 1, 1.1, 1.7); m.box(-5.9, 0, 0, 0.8, 3.4, 2, stone, B); m.win(-6.3, 1.4, 0, 3, 1.1, 1.7); m.box(3.6, 0, 7.4, 2.4, 0.5, 0.7, wood); },
  house(m, r, v = 0) { const c = [cream, rose, 0xe8b98e][v]; const w = [9, 11, 8][v]; hall(m, -4, -2, w, 14, 2 + (v === 2), { roof: r, along: "z", col: c, k: v === 1 ? B : P }); hall(m, 5.5, -5, 9, 8, 1 + (v !== 1), { roof: r, col: c, k: v === 1 ? B : P }); m.box(5.5, 0, 8.4, 11, 2.4, 0.5, c, P); m.box(10.6, 0, 3.6, 0.5, 2.4, 9.6, c, P); m.at(5.5, 0, -0.2, 0, () => porch(m, 0, 0.9, 9, 3, 3, r, 3)); m.win(-4, 0, 5, 0, 1.9, 3.1, [porphyry, green, blue][v], 0); m.cyl(5.5, 0, 5, 1.2, 0.8, marble, { n: 10, top: water, kt: SEA }); (v === 1 ? pine : cypressAt)(m, 8.4, 6, 0.75); },
  hippodrome(m) { const n = m.fine ? 14 : 6; for (let s = 0; s < 4; s++) { const o = 11.4 - s * 1.5, h = 6.4 - s * 1.5; for (const e of [-1, 1]) m.box(-2, 0, e * (o - 0.7), 16, h, 1.5, s ? marble : stone, A); m.cyl(6, 0, 0, o, h, s ? marble : stone, { n: n * 2, a0: -Math.PI / 2, a1: Math.PI / 2, k: A }); } m.cyl(6, 0, 0, 5.4, 6.6, COL.soil, { n: 16, a0: -Math.PI / 2, a1: Math.PI / 2, cap: true, top: COL.soil }); m.box(-1, 0, 0, 13, 0.3, 10.8, COL.soil); m.box(-1, 0.3, 0, 11, 1, 1.4, marble); m.cyl(-1, 1.3, 0, 0.75, 13, 0xd8a58a, { r2: 0.42, n: 4 }); m.cyl(-4.6, 1.3, 0, 0.36, 5.6, verd, { n: 6 }); m.cyl(2.6, 1.3, 0, 0.6, 9, stone, { r2: 0.5, n: 4 }); m.box(-10.2, 0, 0, 2, 7, 21, rose, B); m.row(-9.2, 0, 0, 1, 6, 3.3, 2, 4, dark, 0); horse(m, 1, 3.4); horse(m, 4, -3.4, 2, 0xd8d0c0); m.row(-2, 1, 11.45, 0, 5, 3, 1.8, 4, dark, 0); },
  workshop(m, r) { m.box(0, 0, -2, 20, 6, 13, brick, B); m.gable(-5, 6, -2, 10.6, 3, 14, r, "z", brick); m.gable(5, 6, -2, 10.6, 3, 14, r, "z", brick); chimney(m, 7, -6, 6, 9); m.row(0, 0, 4.5, 0, 3, 6, 4, 4.8, dark, 0); m.row(10, 2.4, -2, 1, 3, 3.6, 1.5, 2.4); m.row(-10, 2.4, -2, 3, 3, 3.6, 1.5, 2.4); m.cyl(-4, 0, 7.6, 0.7, 1, trunk, { n: 7 }); m.box(-4, 1, 7.6, 1.4, 0.5, 0.6, dark); for (let i = 0; i < 4; i++) m.cyl(4 + i * 0.9, 0, 8 - (i % 2) * 0.6, 0.38, 2.2, wood, { n: 6 }); m.box(8.4, 0, 7.4, 2.6, 1.6, 2, wood); },
  scriptorium(m, r) { const h = hall(m, 0, -2.5, 15, 11, 2, { roof: r, col: cream, k: P }); m.at(0, 0, 4.6, 0, () => porch(m, 0, 0.4, 13, 4, 4, r, 5)); m.box(-9.6, 0, -2.5, 4.4, h * 0.62, 6, rose, B); m.hip(-9.6, h * 0.62, -2.5, 5, 2, 6.8, r); m.at(9.6, 0, 7, 0, () => { m.box(0, 0, 0, 1, 2.4, 1, marble); for (const s of [1, -1]) m.quad([-1.5, 2.6, s * 0.2], [1.5, 2.6, s * 0.2], [1.5, 6, s * 0.2], [-1.5, 6, s * 0.2], [0, 0, s], cream); for (const y of [2.6, 6]) m.box(0, y - 0.2, 0, 3.6, 0.45, 0.6, wood); if (m.fine) for (let i = 0; i < 4; i++) m.box(0, 3.4 + i * 0.6, 0.24, 2.2, 0.14, 0.06, i ? dark : red); }); },
  shipyard(m, r) { for (const x of [-6, 4]) { m.box(x, 0, -4, 9.4, 6, 14, rose, B); m.vault(x, 6, -4, 10, 4, 14.8, r, "z"); m.win(x, 0, 3, 0, 7, 8, dark, 0); m.row(x + (x > 0 ? 4.7 : -4.7), 2, -4, x > 0 ? 1 : 3, 4, 3, 1.4, 2.4); } m.at(4, 0.9, 7.2, 3, () => { hull(m, 0, 0, 0, 9, 3.4, 1.8, wood); sail(m, 0, 1, 0, 4, 5, cream); }); for (const z of [5, 7, 9]) m.box(4, 0, z, 3.4, 0.9, 0.4, trunk); crate(m, -8, 6); crate(m, -6.4, 6.6, 1); crate(m, -7.4, 8, 1.6); },
  // data
  granary(m, r) { for (const z of [-5.6, 5.6]) { m.box(0, 0, z, 20, 1.2, 8, stone, A); hall(m, 0, z, 19, 7.4, 2, { y: 1.2, roof: r, col: brick, high: 3.8 }); if (m.fine) for (let i = 0; i < 7; i++) for (const s of [-1, 1]) m.box(-9 + i * 3, 1.2, z + s * 4, 0.7, 6.4, 0.8, tone(brick, -0.1), B); } m.win(10, 1.2, 0, 1, 2.4, 4, porphyry, 0); m.box(6, 0, 10.6, 2, 0.6, 1.4, stone); for (let i = 0; i < 4; i++) m.dome(-6 + i * 1.5, 0, 10.4, 0.8, 1.3, rope, { n: 6, rings: 2, ribs: false }); },
  pithos(m) { yard(m, 19, 17, COL.soil); for (const [x, z, w, d] of [[0, -8.4, 19, 0.6], [-9.4, 0, 0.6, 17], [9.4, 0, 0.6, 17]]) m.box(x, 0, z, w, 2.6, d, stone, A); for (let i = 0; i < 4; i++) for (let j = 0; j < 3; j++) jar(m, -6.4 + i * 4.2, -5 + j * 4.4, 1.75, [0xc0703f, 0xa95a30, 0xd08a55][(i + j) % 3]); m.box(-7, 0, 9.6, 3, 2, 1.4, wood); },
  church(m, r) { m.box(0, 0, 0, 18, 0.7, 16, stone, A, stone, A); m.box(0, 0.7, 0, 13, 7, 11, rose, B, tone(r, 0.1)); m.vault(0, 7.7, 0, 14.4, 3.2, 5, r, "x"); m.vault(0, 7.7, 0, 5, 3.2, 12.4, r, "z"); domed(m, 0, 9.4, 0, 3, 4.4, r, { n: 8, cross: 1.4 }); m.cyl(6.5, 0.7, 0, 2.6, 6, rose, { n: 14, a0: -1.6, a1: 1.6, k: B, cap: false }); m.dome(6.5, 6.7, 0, 2.8, 2.2, r, { n: 14, a0: -1.6, a1: 1.6 }); m.win(0, 0.7, 5.5, 0, 2.4, 4, porphyry, 0); m.sign(0, 5, 5.5, 0, 0.9); for (const f of [0, 2]) { const z = f ? -5.5 : 5.5; for (const x of [-4.4, 4.4]) m.win(x, 2.4, z, f, 1.2, 3); } m.row(-6.5, 2.4, 0, 3, 2, 5, 1.2, 3); cypressAt(m, -9.6, 7.6, 0.9); cypressAt(m, 9.6, 8, 0.8); },
  baths(m, r) { m.box(0, 0, -2, 20, 5.4, 13, stone, A, tone(r, 0.1)); m.dome(-5, 5.4, -2, 5.4, 4.4, r, { n: 20 }); m.cyl(-5, 9.6, -2, 0.9, 1.3, marble, { n: 8, top: dark }); m.dome(4, 5.4, -4, 3.4, 3, r); m.dome(6.4, 5.4, 1.6, 2.5, 2.2, r); if (m.fine) for (const [x, z, R, h] of [[-5, -2, 5.4, 4.4], [4, -4, 3.4, 3]]) for (let i = 0; i < 6; i++) { const a = i * 1.05, e = 0.9; m.cyl(x + Math.cos(a) * R * Math.cos(e), 5.4 + h * Math.sin(e) - 0.1, z + Math.sin(a) * R * Math.cos(e), 0.32, 0.3, lit, { n: 6, k: W, kt: W, top: lit }); } chimney(m, 8.6, -7, 5, 8); m.row(0, 1.4, 4.5, 0, 6, 3.1, 1.5, 3); m.box(0, 0, 8, 14, 0.7, 5, marble, 0, water, SEA); m.box(0, 0, 8, 15, 0.45, 6, marble, A); for (const x of [-7, 7]) m.col(x, 0, 10.6, 4); },
  cistern(m, r) { m.box(0, 0, 0, 21, 1, 19, stone, A, water, SEA); for (const [x, z, w, d] of [[0, -9.6, 21.6, 0.9], [0, 9.6, 21.6, 0.9], [-10.4, 0, 0.9, 19], [10.4, 0, 0.9, 19]]) m.box(x, 0, z, w, 1.7, d, marble, A); for (let i = 0; i < 5; i++) for (let j = 0; j < 4; j++) if (j < 2 || i % 4 === 0) { m.cyl(-8 + i * 4, 1, -7 + j * 4.6, 0.5, 6, marble, { n: 8, r2: 0.44, cap: false }); m.box(-8 + i * 4, 7, -7 + j * 4.6, 1.4, 0.8, 1.4, verd); } m.box(0, 7.8, -4.7, 19, 1.2, 7.4, brick, B); m.vault(0, 9, -4.7, 19.4, 1.8, 7.8, r, "x", brick); },
  kiln(m, r) { m.cyl(-4, 0, -2, 5.6, 3, brick, { n: 16, k: B, cap: false }); m.dome(-4, 3, -2, 5.6, 6, 0xc26a45, { n: 16, k: B, ribs: false }); m.cyl(-4, 8.6, -2, 1.1, 2, brick, { n: 8, k: B, top: dark }); m.box(-4, 0, 3.4, 3.6, 3.4, 2, brick, B); m.win(-4, 0, 4.4, 0, 2.2, 2.6, lit, W); hall(m, 6.4, -4, 8, 10, 1, { roof: r, along: "z", high: 4 }); for (let i = 0; i < 5; i++) jar(m, 3 + (i % 3) * 2.6, 5 + Math.floor(i / 3) * 2.6, 1.05); m.box(-7, 0, 8, 4, 1.4, 1.6, wood); },
  // monitoring
  library(m, r) { for (let i = 0; i < 4; i++) m.box(0, i * 0.45, 0.6, 20 - i * 0.7, 0.45, 19 - i * 0.7, marble, A, marble, A); m.at(0, 1.8, 0, 0, () => { m.box(0, 0, -2, 15, 9, 11, cream, P); for (let i = 0; i < 6; i++) { m.col(-8 + i * 3.2, 0, 7.2, 9, 0.62); m.col(-8 + i * 3.2, 0, -8.4, 9, 0.62); } for (let i = 1; i < 5; i++) for (const s of [-8, 8]) m.col(s, 0, -8.4 + i * 3.12, 9, 0.62); m.box(0, 9, -0.6, 18.4, 1.5, 17.4, marble, 0); m.gable(0, 10.5, -0.6, 19, 3.8, 18.6, r, "z", marble); m.win(0, 0, 3.5, 0, 3, 5.6, porphyry, 0); m.row(0, 1.4, 3.5, 0, 2, 9, 2, 4.6); m.sign(0, 11.3, 8.1, 0, 0.8); m.row(7.5, 2, -2, 1, 3, 3.2, 1.4, 4); }); },
  watchtower(m, r) { m.box(0, 0, 0, 12, 1, 12, stone, A); tower(m, 0, 0, 8.4, 21, { roof: 0 }); for (const a of [-3.4, 3.4]) for (const b of [-3.4, 3.4]) m.box(a, 23, b, 0.4, 3.4, 0.4, wood); m.hip(0, 26.2, 0, 9.2, 3.4, 9.2, r); m.cyl(0, 21.5, 0, 1.3, 1, dark, { r2: 1.7, n: 8 }); m.dome(0, 22.4, 0, 1.2, 2.4, lit, { n: 7, rings: 3, k: W, ribs: false }); m.win(0, 0, 4.2, 0, 2, 3.4, porphyry, 0); m.box(7.4, 0, 2, 5, 3.6, 7, rose, B); m.gable(7.4, 3.6, 2, 5.8, 1.8, 7.8, r, "z"); },
  hospital(m, r) { hall(m, 0, -7, 20, 6, 2, { roof: r, col: cream, k: P }); hall(m, -7.4, 2.6, 5.4, 12, 2, { roof: r, col: cream, k: P }); hall(m, 7.4, 2.6, 5.4, 12, 2, { roof: r, col: cream, k: P }); m.box(0, 0, -1, 5, 5, 5, rose, B); domed(m, 0, 5, -1, 2.3, 2.6, r, { n: 6, cross: 1.2 }); m.win(0, 0, 1.5, 0, 1.6, 3, porphyry, 0); m.box(0, 0, 4.6, 4, 0.6, 4, marble, 0, COL.leaf); m.arch(0, 0, 9, 9.4, 5, 1.4, 3, 4, cream, P); m.sign(0, 4.9, 9.7, 0, 0.7); },
  // identity
  treasury(m) { for (let i = 0; i < 3; i++) m.cyl(0, i * 0.5, 0, 10.6 - i * 0.6, 0.5, marble, { n: 28, k: A }); m.cyl(0, 1.5, 0, 7, 9, porphyry, { n: 24, cap: false }); if (m.fine) for (let i = 0; i < 12; i++) { const a = (i / 12) * Math.PI * 2; m.col(Math.cos(a) * 8.6, 1.5, Math.sin(a) * 8.6, 6.4, 0.45); } m.cyl(0, 7.9, 0, 9.3, 0.8, marble, { n: 28 }); m.cyl(0, 10.5, 0, 7.4, 0.7, gold, { n: 24, k: G, cap: false }); m.dome(0, 11.1, 0, 7.2, 6.4, gold, { n: 24, k: G }); m.cross(0, 17.4, 0, 1.5); m.win(0, 1.5, 6.9, 0, 2.6, 5, gold, G, 0.2); m.win(0, 1.5, 7, 0, 1.9, 4.2, dark, 0, 0.24); m.win(6.9, 4, 0, 1, 1.3, 2.6, lit, W, 0.2); },
  mint(m, r) { const h = hall(m, 0, -1.6, 16, 13, 2, { roof: r, high: 4, col: stone, k: A }); chimney(m, -5.6, -5, h - 1, 6); m.win(0, 0, 4.9, 0, 3, 4.4, porphyry, 0); m.at(0, 0, 9, 0, () => { m.box(0, 0, 0, 3.4, 1.4, 1.6, marble); m.at(0, 1.4, 0, 0, () => coin(m, 0, 2.1, 0, 2.1)); }); for (const x of [-7, 7]) m.col(x, 0, 6.6, 5); },
  seal(m, r) { m.box(0, 0, 0, 13, 0.6, 13, marble, A, marble, A); for (const a of [-4.6, 4.6]) for (const b of [-4.6, 4.6]) m.col(a, 0.6, b, 6, 0.55); m.box(0, 6.6, 0, 11, 0.9, 11, marble); m.hip(0, 7.5, 0, 12, 4, 12, r); m.box(0, 0.6, 0, 3, 1.4, 1.8, porphyry); m.at(0, 2, 0, 0, () => coin(m, 0, 1.8, 0, 1.8, COL.lead)); m.cross(0, 11.3, 0, 0.9); },
  chrysobull(m) { m.box(0, 0, 0, 10, 0.7, 7, marble, A, marble, A); m.box(0, 0.7, -0.6, 8, 1, 3, stone, A); for (const s of [-1, 1]) { m.box(s * 3.7, 1.7, -0.6, 0.9, 9.6, 0.9, marble); m.dome(s * 3.7, 11.3, -0.6, 0.7, 0.9, gold, { n: 8, rings: 2, k: G, ribs: false }); } for (const s of [1, -1]) m.quad([-3, 2.4, -0.6 + s * 0.16], [3, 2.4, -0.6 + s * 0.16], [3, 10.4, -0.6 + s * 0.16], [-3, 10.4, -0.6 + s * 0.16], [0, 0, s], cream); for (const y of [2.1, 10.3]) m.box(0, y, -0.6, 7, 0.6, 0.8, wood); if (m.fine) for (let i = 0; i < 7; i++) for (const s of [1, -1]) m.box(i === 6 ? -1 : 0, 9 - i * 0.85, -0.6 + s * 0.2, i === 6 ? 2.4 : 4.6, 0.26, 0.06, i ? dark : red); m.at(1.6, 1, 0.1, 0, () => coin(m, 0, 1.1, 0, 0.9)); },
  palace(m, r) { m.box(0, 0, 0, 22, 1.2, 20, marble, A, marble, A); hall(m, -6, -4, 8, 11, 3, { y: 1.2, roof: r, along: "z", col: cream, k: P }); hall(m, 6, -4, 8, 11, 3, { y: 1.2, roof: r, along: "z", col: cream, k: P }); m.box(0, 1.2, -5, 6, 14, 9, porphyry, 0); domed(m, 0, 15.2, -5, 3.2, 3.4, gold, { n: 8, cross: 1.3, col: marble, k: 0 }); m.at(0, 1.2, 3.6, 0, () => porch(m, 0, 0.8, 19, 5.4, 4, r, 7)); m.win(0, 1.2, -0.5, 0, 3, 5.4, gold, G); m.row(0, 8.8, -0.5, 0, 2, 2.6, 1.4, 4); for (const x of [-10, 10]) { m.cyl(x, 0, 9, 0.12, 8, wood, { n: 5 }); m.quad([x, 5, 9], [x + 2.4, 5.3, 9], [x + 2.4, 7.4, 9], [x, 7.6, 9], [0, 0, 1], purple); m.quad([x, 5, 8.98], [x + 2.4, 5.3, 8.98], [x + 2.4, 7.4, 8.98], [x, 7.6, 8.98], [0, 0, -1], purple); } },
  // messaging
  dromos(m, r) { hall(m, -3, -5, 16, 8, 2, { roof: r }); tower(m, 8, -5, 5.4, 14, { col: rose, roof: r }); m.at(-3, 0, 1.4, 0, () => porch(m, 0, 0.4, 15, 3.6, 4, r, 5)); horse(m, -7, 6.6); horse(m, -2.4, 7.6, 0, 0x4a3426); horse(m, 3, 6.4, 1, 0xd8d0c0); person(m, -4.8, 8.4, red); for (const z of [9.6]) for (let i = 0; i < 6; i++) m.box(-9 + i * 2.6, 0, z, 0.22, 1.5, 0.22, wood); m.box(-2.5, 1.1, 9.6, 13.4, 0.18, 0.18, wood); m.box(8, 0, 4, 2.8, 1, 1.2, stone, 0, water, SEA); },
  xenodocheion(m, r) { hall(m, 0, -7, 20, 6.4, 2, { roof: r, col: 0xe8b98e, k: P }); hall(m, -7, 2, 6, 12, 2, { roof: r, col: 0xe8b98e, k: P, along: "z" }); hall(m, 7, 2, 6, 12, 2, { roof: r, col: 0xe8b98e, k: P, along: "z" }); m.arch(0, 0, 8.4, 8, 5.4, 1.2, 3.6, 4.4, stone); m.gable(0, 5.4, 8.4, 9, 1.4, 2.4, r); m.cyl(0, 0, 1.6, 1.1, 1, stone, { n: 10, top: water, kt: SEA }); for (const x of [-1.1, 1.1]) m.box(x, 1, 1.6, 0.2, 1.8, 0.2, wood); m.box(0, 2.8, 1.6, 2.6, 0.2, 0.3, wood); m.box(4.4, 3, 9.6, 0.16, 1.8, 1.5, red); person(m, 2, 10.6, blue); person(m, 0.6, 10.9, green); person(m, -0.8, 10.7, purple); },
  dovecote(m, r) { m.cyl(0, 0, 0, 5.4, 1, stone, { n: 14, k: A }); m.cyl(0, 1, 0, 4.4, 12, cream, { r2: 3.9, n: 16, k: P, cap: false }); m.cyl(0, 13, 0, 4.8, 0.5, marble, { n: 16 }); m.cyl(0, 13.5, 0, 5, 4.6, r, { r2: 0.1, n: 14, cap: false }); if (m.fine) for (let j = 0; j < 4; j++) for (let i = 0; i < 9; i++) { const a = (i + (j % 2) / 2) * 0.698, R = 4.2 - j * 0.09; m.box(Math.cos(a) * R, 4 + j * 2.2, Math.sin(a) * R, 0.7, 0.8, 0.7, dark); } for (const [x, y, z] of [[4.6, 13.6, 1], [-2, 18, 0.4], [2, 0, 8], [3, 0, 7.4]]) { m.box(x, y, z, 0.7, 0.4, 0.4, marble); m.box(x + 0.4, y + 0.3, z, 0.25, 0.3, 0.25, marble); } m.win(0, 0, 5, 0, 1.4, 2.4, wood, 0); },
  aqueduct(m) { for (let i = 0; i < 3; i++) { m.at(-8 + i * 8, 0, 0, 0, () => { m.arch(0, 0, 0, 8, 9.4, 4, 5, 8, stone); m.arch(0, 9.4, 0, 8, 7, 3.2, 4.6, 5.6, stone); }); } m.box(0, 16.4, 0, 24, 0.5, 4, marble); m.box(0, 16.9, 0, 24, 0.5, 1.5, water, SEA, water, SEA); for (const z of [-1.2, 1.2]) m.box(0, 16.9, z, 24, 1.1, 0.6, stone, A); m.box(4, 0, 6.4, 5, 1, 3, marble, 0, water, SEA); },
  // network
  guard(m, r) { hall(m, -3.4, -2, 13, 11, 1, { roof: r, col: stone, k: A, high: 5, flat: true }); crown(m, -3.4, 5.4, -2, 13.6, 11.6, stone); tower(m, 7, -3, 7, 15); if (m.fine) for (let i = 0; i < 4; i++) { m.at(-8 + i * 3, 2.4, 3.6, 0, () => { coin(m, 0, 0.9, 0, 0.9, [red, blue, red, blue][i]); }); m.box(-9.4 + i * 3, 0, 4.2, 0.1, 4.6, 0.1, wood); } m.win(7, 0, 0.5, 0, 2.2, 3.8, porphyry, 0); person(m, 3, 7, red); person(m, -4, 7.4, red); m.box(3.5, 0, 7, 0.1, 3, 0.1, wood); m.box(-3.5, 0, 7.4, 0.1, 3, 0.1, wood); },
  fortress(m, r) { for (const a of [-7.8, 7.8]) for (const b of [-7.8, 7.8]) tower(m, a, b, 6, 14, { k: A }); for (const s of [-1, 1]) { m.box(s * 7.8, 0, 0, 3, 9, 10, stone, A); m.at(s * 7.8, 9, 0, 1, () => teeth(m, 0, 0, 0, 10, 0.8, stone)); } m.box(0, 0, -7.8, 10, 9, 3, stone, A); m.arch(0, 0, 7.8, 10, 9, 3, 4, 6, stone); teeth(m, 0, 9, 7.8, 10, 0.8, stone); tower(m, 0, -1, 7.4, 19, { k: A, roof: r }); },
  gatehouse(m, r) { for (const x of [-7.6, 7.6]) tower(m, x, 0, 7.4, 17, { col: rose, roof: r }); m.arch(0, 0, 0, 8, 12, 5, 5, 8.4, stone); crown(m, 0, 12, 0, 8, 5, stone); m.sign(0, 9.2, 2.5, 0, 1); m.box(0, 0, 7, 5, 0.2, 9, stone, A); m.box(0, 0, -7, 5, 0.2, 9, stone, A); for (const x of [-3.6, 3.6]) { m.cyl(x, 0, 6, 0.1, 6, wood, { n: 5 }); m.box(x + 0.8, 4, 6, 1.6, 1.8, 0.08, blue); } },
  postern(m) { m.arch(0, 0, 0, 13, 8, 3.4, 2.6, 4.6, stone); crown(m, 0, 8, 0, 13, 3.4, stone); m.win(0, 0, 0, 0, 2.6, 4.6, porphyry, 0); m.win(0, 0, 0, 2, 2.6, 4.6, porphyry, 0); for (const x of [-7.4, 7.4]) tower(m, x, 0, 4.6, 11); m.box(0, 0, 4, 2.6, 0.15, 5, stone, A); for (const x of [-2.4, 2.4]) { m.box(x, 0, 2.8, 0.3, 2.6, 0.3, dark); m.dome(x, 2.6, 2.8, 0.4, 0.8, lit, { n: 6, rings: 2, k: W, ribs: false }); } },
  customs(m, r) { const h = hall(m, 0, -3.6, 19, 11, 2, { roof: r, col: rose, high: 3.8 }); m.at(0, 0, 3.4, 0, () => porch(m, 0, 0.8, 18, 4.4, 4.4, r, 6)); domed(m, 0, h + 1.6, -3.6, 2.2, 2.4, r, { n: 6, cross: 1 }); m.at(-6.4, 0, 9, 0, () => { m.box(0, 0, 0, 0.3, 4.2, 0.3, wood); m.box(0, 4, 0, 4, 0.2, 0.2, gold, G); for (const s of [-1.8, 1.8]) { m.box(s, 2.2, 0, 0.05, 1.9, 0.05, rope); m.cyl(s, 1.9, 0, 0.3, 0.3, gold, { r2: 0.8, n: 8, k: G }); } }); crate(m, 5, 9); crate(m, 6.6, 9.4, 1); jar(m, 8.4, 9.2, 0.9); },
  market(m, r) { m.box(0, 0, 0, 7, 0.5, 7, marble, A, marble, A); for (const a of [-2.8, 2.8]) for (const b of [-2.8, 2.8]) m.col(a, 0.5, b, 5); m.hip(0, 5.6, 0, 8.4, 3.4, 8.4, r); m.cross(0, 8.8, 0, 0.7); const stall = (x, z, t, c) => m.at(x, 0, z, t, () => { m.box(0, 0, 0, 4.2, 1.1, 1.8, wood); for (const s of [-2, 2]) for (const u of [-1.3, 1.3]) m.box(s, 0, u, 0.14, u < 0 ? 3.6 : 2.7, 0.14, wood); for (let i = 0; i < 4; i++) m.quad([-2.3 + i * 1.15, 2.6, 1.7], [-1.15 + i * 1.15, 2.6, 1.7], [-1.15 + i * 1.15, 3.7, -1.5], [-2.3 + i * 1.15, 3.7, -1.5], [0, 0.94, 0.33], i % 2 ? cream : c); if (m.fine) for (let i = 0; i < 5; i++) m.dome(-1.6 + i * 0.8, 1.1, 0.2, 0.34, 0.4, [gold, red, green, 0xd97a2a, purple][i], { n: 5, rings: 2, ribs: false }); }); stall(-7, 7.6, 0, red); stall(0, 9, 0, green); stall(7, 7.6, 0, blue); stall(8.6, 0, 1, purple); stall(-8.6, 0, 3, 0xd97a2a); stall(-4, -8.6, 2, blue); stall(4, -8.6, 2, red); person(m, -3, 5.4, blue); person(m, 3.4, 5.8, red); person(m, 5.4, 3, green); },
  milion(m, r) { m.box(0, 0, 0, 15, 0.8, 15, marble, A, marble, A); m.at(0, 0.8, 0, 0, () => { m.arch(0, 0, 4.4, 11, 9, 2.2, 5, 7, marble); m.arch(0, 0, -4.4, 11, 9, 2.2, 5, 7, marble); m.at(0, 0, 0, 1, () => { m.arch(0, 0, 4.4, 6.6, 9, 2.2, 5, 7, marble); m.arch(0, 0, -4.4, 6.6, 9, 2.2, 5, 7, marble); }); m.box(0, 9, 0, 11.8, 0.8, 11.8, marble, 0, tone(r, 0.1)); m.dome(0, 9.8, 0, 5, 4.4, r, { n: 20 }); }); m.cross(0, 14.8, 0, 1.4); m.cyl(0, 0.8, 0, 0.7, 2.6, gold, { n: 8, k: G }); for (const [x, z] of [[9, 9], [-9, 9], [9, -9]]) { m.box(x, 0, z, 0.3, 3.6, 0.3, wood); m.box(x + 0.9, 2.6, z, 2, 0.6, 0.14, cream); } },
  lighthouse(m) { m.box(0, 0, 0, 18, 2.4, 18, stone, A, stone, A); m.box(0, 2.4, 0, 11, 15, 11, stone, B, stone, A); crown(m, 0, 17.4, 0, 11, 11, stone); m.cyl(0, 17.4, 0, 4.2, 12, marble, { r2: 3.6, n: 8, k: A }); m.cyl(0, 29.4, 0, 4.4, 0.6, marble, { n: 12 }); for (let i = 0; i < 6; i++) { const a = i * 1.047; m.box(Math.cos(a) * 2.6, 30, Math.sin(a) * 2.6, 0.4, 3.6, 0.4, marble); } m.dome(0, 30, 0, 1.7, 3.2, lit, { n: 8, rings: 3, k: W, ribs: false }); m.dome(0, 33.6, 0, 3.4, 2.4, gold, { n: 12, k: G }); m.cross(0, 35.8, 0, 1.2); m.row(0, 6, 5.5, 0, 2, 4, 1.2, 3); m.row(5.5, 6, 0, 1, 2, 4, 1.2, 3); m.win(0, 2.4, 5.5, 0, 2, 3, porphyry, 0); m.box(0, 0, 10, 4, 1.2, 2.4, stone, A); },
  jetty(m) { m.box(0, 0, 0, 17, 0.45, 15, tone(water, -0.15), SEA, water, SEA); m.box(0, 0, -1.6, 4.4, 1.5, 17, wood, 0, tone(wood, 0.25)); m.box(0, 0, -8, 15, 1.6, 4, stone, A, stone, A); if (m.fine) for (let i = 0; i < 5; i++) for (const x of [-2.3, 2.3]) m.cyl(x, 0, -6 + i * 3, 0.24, 2.5, trunk, { n: 6 }); m.at(5.2, 0.5, 2, 3, () => { hull(m, 0, 0, 0, 8, 2.6, 1.2, 0x8a4a2a); sail(m, 0, 0.8, 0, 3, 4.4, cream); }); crate(m, -4.6, -8, 1.2); m.at(0, 1.6, -8, 0, () => { crate(m, 5, 0); jar(m, 3, 0.4, 0.7); }); },
  bridge(m) { for (let i = 0; i < 3; i++) m.arch(-7.4 + i * 7.4, 0, 0, 7.4, 6.4, 7, 5.2, 4.8, stone); m.box(0, 6.4, 0, 22.6, 0.4, 7, stone, A, stone, A); for (const z of [-3.3, 3.3]) m.box(0, 6.8, z, 22.6, 1.2, 0.6, marble, A); for (const x of [-10.4, 10.4]) for (const z of [-3.3, 3.3]) { m.box(x, 6.8, z, 1.2, 2.8, 1.2, marble); m.dome(x, 9.6, z, 0.6, 0.8, gold, { n: 7, rings: 2, k: G, ribs: false }); } m.box(0, 0, 0, 23, 0.4, 11, water, SEA, water, SEA); domed(m, 0, 6.8, 0, 1.6, 2.6, marble, { n: 4, cross: 0.8, col: marble, k: 0 }); },
  harbour(m, r) { m.box(0, -3, 0, 22, 4, 22, stone, A, stone, A); m.box(-6, 1, -5, 9, 5, 9, rose, B); m.hip(-6, 6, -5, 10, 3, 10, r); m.row(-6, 1, -0.5, 0, 2, 4, 2, 3.4, porphyry, 0); m.at(6, 1, -5, 0, () => { m.cyl(0, 0, 0, 2.2, 8, marble, { r2: 1.7, n: 10, k: A }); m.cyl(0, 8, 0, 2.2, 0.4, marble, { n: 10 }); m.dome(0, 8.4, 0, 1, 1.8, lit, { n: 7, rings: 3, k: W, ribs: false }); m.dome(0, 10, 0, 1.6, 1.1, r, { n: 8, rings: 2 }); }); m.at(5, 1, 6, 0, () => { m.box(0, 0, 0, 0.6, 7, 0.6, wood); m.box(-2, 6.6, 0, 6, 0.5, 0.5, wood); m.box(-4.6, 3, 0, 0.08, 3.6, 0.08, rope); crate(m, -4.6, 0); }); m.at(0, 1, 7, 0, () => { crate(m, -7, 0, 1.6); crate(m, -5, 0.6); jar(m, -3, 0, 0.8); jar(m, -1.8, 0.6, 0.8); }); },
  causeway(m) { m.box(0, 0, 0, 24, 1, 10, stone, A, marble, A); m.box(0, 1, 0, 24, 0.12, 4.6, porphyry, 0, porphyry); for (let i = 0; i < 4; i++) for (const z of [-4.2, 4.2]) { m.col(-9 + i * 6, 1, z, 6.4, 0.5); m.at(-9 + i * 6, 7.4, z, 0, () => m.dome(0, 0, 0, 0.7, 0.9, gold, { n: 8, rings: 2, k: G, ribs: false })); } m.at(0, 1, 0, 1, () => { m.arch(0, 0, 0, 9.4, 10, 2.6, 5, 7.4, marble); m.box(0, 10, 0, 10, 0.9, 3.2, gold, G); }); },
  forum(m, r) { m.cyl(0, 0, 0, 11.6, 0.5, marble, { n: 36, k: A, kt: A }); m.cyl(0, 0.5, 0, 4, 1, stone, { n: 20, k: A }); m.box(0, 1.5, 0, 4.4, 4.6, 4.4, marble, A); for (let i = 0; i < 7; i++) { m.cyl(0, 6.1 + i * 3, 0, 1.55, 2.7, porphyry, { n: 14, cap: false }); m.cyl(0, 8.8 + i * 3, 0, 1.75, 0.3, gold, { n: 14, k: G, cap: false }); } m.box(0, 27.1, 0, 4, 1.2, 4, marble); m.cyl(0, 28.3, 0, 0.8, 4.4, gold, { r2: 0.5, n: 8, k: G }); m.dome(0, 32.6, 0, 0.55, 1, gold, { n: 8, rings: 3, k: G, ribs: false }); m.cross(1.3, 30, 0, 1.4); if (m.fine) for (let i = 0; i < 18; i++) { const a = (i / 18) * Math.PI * 2; if (Math.abs(Math.sin(a * 2)) > 0.3) m.col(Math.cos(a) * 10, 0.5, Math.sin(a) * 10, 6, 0.42); } for (let i = 0; i < 4; i++) { const a = 0.18 + i * Math.PI / 2; ringRoof(m, 10, a, a + Math.PI / 2 - 0.36, 6.5, r); } },
  ally(m, r) { const w = 10.4; for (const a of [-w, w]) for (const b of [-w, w]) tower(m, a, b, 3.4, 8, { roof: r }); for (const s of [-1, 1]) { m.box(s * w, 0, 0, 1.4, 5, 18, stone, A); m.box(0, 0, -w, 18, 5, 1.4, stone, A); } m.arch(0, 0, w, 18, 5, 1.4, 3, 4, stone); teeth(m, 0, 5, w, 18, 0.7, stone); for (const [x, z, a, b, f] of [[-5, -5, 5, 4, 2], [4.6, -5.4, 6, 4, 1], [-5.4, 3, 4, 6, 1], [5.6, 4, 4, 5, 2]]) hall(m, x, z, a, b, f, { roof: r, high: 2.8, up: 1.6, col: cream, k: P }); m.box(0, 0, 0, 3.6, 5, 3.6, rose, B); domed(m, 0, 5, 0, 1.6, 1.8, r, { n: 5, cross: 0.9 }); },
  inn(m, r) { const h = hall(m, -1, -3, 14, 10, 2, { roof: r, col: cream, k: P }); m.at(-1, 0, 3.4, 0, () => porch(m, 0, 0.8, 12, 3.2, 3.6, r, 4)); m.box(8.4, 0, 7, 0.24, 6, 0.24, wood); m.box(9.5, 3.8, 7, 2, 1.6, 0.14, red); m.box(-6, 0, 8.4, 3, 0.8, 1.2, wood); horse(m, 3, 8.6, 1); chimney(m, -6, -5, h - 1, 4); },
  building(m, r) { hall(m, 0, 0, 14, 12, 2, { roof: r, col: stone, k: A }); m.win(0, 0, 6, 0, 2, 3, porphyry, 0); },
  sophia: (m, r) => sophia(m, r),

  // ---- walls. Each piece runs along x for one plot ----
// They are two and a half times the real ones, as the church is: 30 metres
  // to the top of the inner wall.
  wall(m) {
    m.box(0, 0, 0, 24, 2.4, 8.4, stone, A, marble, A); m.box(0, 2.4, 0, 24, 25.6, 7, stone, B, stone, A); m.box(0, 28, 0, 24, 0.7, 8, marble, 0, stone, A);
    teeth(m, 0, 28.7, 3.5, 24, 1, stone, 7); teeth(m, 0, 28.7, -3.5, 24, 1, stone, 7);
    // Tall blind arches, which are what makes a wall this high look it.
    if (m.fine) for (let i = 0; i < 3; i++) for (const f of [0, 2]) { const z = f ? -3.5 : 3.5, o = f ? -0.12 : 0.12; m.win(-8 + i * 8, 2.4, z, f, 5.6, 17, tone(stone, -0.2), B, 0.06); m.win(-8 + i * 8, 13, z + o, f, 1, 2.8, dark, 0); m.win(-8 + i * 8, 22.6, z, f, 1, 2.6, dark, 0); }
  },
  outer(m) { m.box(0, 0, 0, 24, 13, 3, stone, B, stone, A); m.box(0, 13, 0, 24, 0.5, 3.6, marble, 0, stone, A); teeth(m, 0, 13.5, 1.2, 24, 0.8, stone, 8); m.box(0, 0, 0, 8, 19, 7.4, stone, B, stone, A); crown(m, 0, 19, 0, 8.4, 7.8, stone); if (m.fine) for (const x of [-7.6, 0, 7.6]) m.win(x, 7, x ? 1.5 : 3.7, 0, 0.9, 2.4, dark, 0); },
  tower(m, r) {
    m.box(0, 0, 0, 16, 3, 16, stone, A, marble, A); m.box(0, 3, 0, 14, 40, 14, stone, B, stone, A); for (const y of [16, 30]) m.box(0, y, 0, 14.5, 0.7, 14.5, marble); m.box(0, 43, 0, 15, 0.8, 15, marble, 0, stone, A); crown(m, 0, 43.8, 0, 15, 15, stone);
    if (m.fine) for (const [f, X, Z] of [[0, 0, 7], [1, 7, 0], [2, 0, -7], [3, -7, 0]]) { for (const y of [9, 21]) m.row(X, y, Z, f, 2, 5, 1.1, 3, dark, 0); m.row(X, 34, Z, f, 3, 4, 1.8, 4.4); }
  },
  bastion(m, r) {
    m.box(0, 0, 0, 20, 4, 20, stone, A, marble, A); m.box(0, 4, 0, 17.4, 40, 17.4, stone, B, stone, A); for (const y of [17, 31]) m.box(0, y, 0, 18, 0.7, 18, marble); m.box(0, 44, 0, 18.8, 0.9, 18.8, marble, 0, stone, A); m.hip(0, 44.9, 0, 19.4, 10, 19.4, r);
    if (m.fine) for (const [f, X, Z] of [[0, 0, 8.7], [1, 8.7, 0], [2, 0, -8.7], [3, -8.7, 0]]) { for (const y of [10, 22]) m.row(X, y, Z, f, 2, 6, 1.2, 3.2, dark, 0); m.row(X, 34, Z, f, 3, 4.6, 2, 5); }
    m.at(0, 54, 0, 0, () => { m.box(0, 0, 0, 0.3, 9, 0.3, wood); m.box(2.5, 5, 0, 4.6, 3.4, 0.1, purple); m.box(2.5, 5.3, 0, 0.55, 2.8, 0.16, gold, G); m.box(2.5, 6.7, 0, 2.2, 0.55, 0.16, gold, G); });
  },
  // The great gate, after the Golden Gate: marble between two square towers,
  // the emperor's way through the middle and its doors plated with gold.
  gate(m, r) {
    for (const x of [-9.4, 9.4]) { m.box(x, 0, 0, 7.6, 41, 17, marble, A, marble, A); m.box(x, 41, 0, 8.4, 0.9, 17.8, marble, 0, marble, A); crown(m, x, 41.9, 0, 8.4, 17.8, marble); m.row(x, 26, 8.5, 0, 2, 3, 1.4, 5); m.win(x, 12, 8.5, 0, 1.4, 5); m.row(x, 26, -8.5, 2, 2, 3, 1.4, 5); }
    m.arch(0, 0, 0, 11.4, 30, 10, 8, 17, marble); m.box(0, 30, 0, 11.4, 1.6, 11, gold, G, marble, A); teeth(m, 0, 31.6, 5, 11.4, 0.9, marble, 4);
    for (const s of [-1, 1]) { m.col(s * 4.9, 0, 5.7, 17, 0.7, verd); m.col(s * 4.9, 0, -5.7, 17, 0.7, verd); m.at(s * 4, 0, 3, 0, () => m.box(s * -0.1, 0, 3, 0.36, 13.5, 4, gold, G)); }
    m.sign(0, 19.4, 5, 0, 2.4); m.sign(0, 19.4, -5, 2, 2.4);
    m.at(0, 31.6, 0, 0, () => { m.box(0, 0, 0, 6, 2, 6, marble); m.at(0, 2, 0, 0, () => { horse(m, 0, 1, 3, gold); horse(m, 0, -1, 3, gold); }); });
  },

  // ---- scenery ----
  colonnade(m, r) { m.box(0, 0, -2, 24, 5.2, 0.6, rose, P); for (let i = 0; i < 7; i++) m.col(-10.3 + i * 3.43, 0, 2, 4.8, 0.4); m.box(0, 4.8, 0, 24, 0.4, 5, marble); m.quad([-12, 5.2, 2.7], [12, 5.2, 2.7], [12, 6.6, -2.6], [-12, 6.6, -2.6], [0, 0.97, 0.25], r, T); m.row(0, 0, -1.7, 0, 5, 4.6, 2.4, 3.6, porphyry, 0); },
  tree(m) { cypressAt(m, 0, 0, 1.25); },
  olive(m) { m.cyl(0, 0, 0, 0.36, 2.4, trunk, { r2: 0.26, n: 5, cap: false }); m.dome(0, 2.6, 0, 2.6, 2.4, olive, { n: 8, rings: 2 }); m.at(0, 2.7, 0, 0, () => m.cyl(0, -0.8, 0, 1.5, 0.8, tone(olive, -0.2), { r2: 2.6, n: 8, cap: false })); },
  pine(m) { pine(m, 0, 0, 1.25); },
  fountain(m) { m.cyl(0, 0, 0, 5, 0.9, marble, { n: 20, top: water, kt: SEA, k: A }); m.cyl(0, 0.9, 0, 0.6, 2.2, marble, { n: 8 }); m.cyl(0, 3, 0, 0.6, 0.6, marble, { r2: 2, n: 14, top: water, kt: SEA }); m.dome(0, 3.6, 0, 0.6, 1.5, gold, { n: 8, rings: 3, k: G, ribs: false }); m.cross(0, 5, 0, 0.5); },
  stele(m) { m.box(0, 0, 0, 2.2, 0.6, 1.8, marble, A); m.box(0, 0.6, 0, 1.4, 4, 0.8, marble, 0); m.sign(0, 2.2, 0.4, 0, 0.7); },
  standard(m, r) { m.cyl(0, 0, 0, 1, 1, marble, { n: 8 }); m.cyl(0, 1, 0, 0.2, 13, wood, { n: 6 }); m.box(0, 12.6, 0, 5, 0.24, 0.24, wood); for (const s of [1, -1]) { m.quad([-2.2, 5.4, s * 0.06], [2.2, 5.4, s * 0.06], [2.2, 12.6, s * 0.06], [-2.2, 12.6, s * 0.06], [0, 0, s], r); m.box(0, 6.8, s * 0.1, 0.5, 4.2, 0.06, gold, G); m.box(0, 9.2, s * 0.1, 2.6, 0.5, 0.06, gold, G); } m.cross(0, 13.8, 0, 0.7); },
  ruins(m) { m.box(-5, 0, -4, 1.4, 5, 7, rose, B); m.box(-1, 0, -7, 7, 2.6, 1.4, rose, B); m.box(3.6, 0, -7, 1.6, 4, 1.4, rose, B); for (let i = 0; i < 9; i++) m.at((i * 5) % 11 - 5, 0, (i * 7) % 11 - 4, i % 4, () => m.box(0, 0, 0, 1.2 + (i % 3), 0.6 + (i % 2) * 0.6, 1.1, i % 2 ? stone : rose, i % 2 ? A : B)); m.cyl(4.6, 0, 2, 0.6, 3.2, marble, { n: 8 }); m.at(1, 0.5, 5, 0, () => m.box(0, 0, 0, 5, 0.8, 0.8, marble)); },
  scaffold(m) { for (const a of [-10.4, 10.4]) for (const b of [-10.4, 10.4]) m.box(a, 0, b, 0.35, 15, 0.35, wood); for (const y of [4.6, 9.2, 13.8]) { for (const b of [-10.4, 10.4]) { m.box(0, y, b, 21.4, 0.22, 1.4, tone(wood, 0.2)); } for (const a of [-10.4, 10.4]) m.box(a, y, 0, 1.4, 0.22, 21.4, tone(wood, 0.2)); } if (m.fine) for (const [x, z] of [[0, 10.4], [0, -10.4], [10.4, 0], [-10.4, 0]]) m.box(x, 0, z, 0.3, 15, 0.3, wood); m.at(9, 0, -9, 0, () => { m.box(0, 0, 0, 0.8, 23, 0.8, wood); m.box(-5, 22, 0, 13, 0.5, 0.5, wood); m.box(-10.6, 15, 0, 0.1, 7, 0.1, rope); m.box(-10.6, 13.6, 0, 1.8, 1.4, 1.4, stone, A); }); },
  gull(m) { for (const s of [-1, 1]) m.quad([-0.35, 0, 0], [0.35, 0, 0], [0.1, 0.35, s * 1.5], [-0.3, 0.35, s * 1.5], [0, 1, 0], marble); for (const s of [-1, 1]) m.quad([-0.35, -0.02, 0], [0.35, -0.02, 0], [0.1, 0.33, s * 1.5], [-0.3, 0.33, s * 1.5], [0, -1, 0], stone); m.box(0, -0.15, 0, 1.3, 0.3, 0.3, marble); },
  puff(m) { m.dome(0, 0, 0, 1, 1, marble, { n: 10, rings: 3, ribs: false }); },
  bollard(m) { m.cyl(0, 0, 0, 0.4, 1.1, dark, { n: 7 }); m.cyl(0, 1.1, 0, 0.6, 0.3, dark, { n: 7 }); },
  ship(m) { hull(m, 0, -0.6, 0, 19, 6.4, 3.2, 0x8a4a2a); sail(m, 0, 2, 0, 9, 9, cream); m.box(-7, 2.4, 0, 3, 2, 3, wood); },
  dromon(m) { hull(m, 0, -0.6, 0, 30, 5.6, 2.6, 0x5a3426); sail(m, 3, 1.6, 0, 9, 9, purple); sail(m, -6, 1.6, 0, 7, 7, purple); if (m.fine) for (let i = 0; i < 11; i++) for (const s of [-1, 1]) m.quad([-10 + i * 2, 1.2, s * 2.6], [-9.7 + i * 2, 1.2, s * 2.6], [-9.7 + i * 2, -0.6, s * 7], [-10 + i * 2, -0.6, s * 7], [0, 0.9, s * 0.4], wood); m.box(13.6, 2.6, 0, 1, 2, 1, gold, G); },
  rider(m) { horse(m, 0, 0, 0); m.at(-0.1, 1.5, 0, 0, () => person(m, 0, 0, purple)); m.box(0.5, 2.3, 0.4, 0.5, 0.4, 0.1, cream); m.box(0.5, 2.4, 0.46, 0.16, 0.16, 0.04, red); },
  ...SCENERY,
  // ---- more people of the streets ----
  woman0(m) { person(m, 0, 0, 0x9a4f6a); m.cyl(-0.03, 0.7, 0, 0.3, 0.85, 0xe7d3b0, { r2: 0.2, n: 7, cap: false }); m.dome(-0.03, 1.55, 0, 0.19, 0.28, 0xe7d3b0, { n: 7, rings: 2, ribs: false }); },
  woman1(m) { person(m, 0, 0, 0xc98a2e); m.cyl(-0.03, 0.7, 0, 0.3, 0.85, 0x6f8aa8, { r2: 0.2, n: 7, cap: false }); m.dome(-0.03, 1.55, 0, 0.19, 0.26, 0x6f8aa8, { n: 7, rings: 2, ribs: false }); m.cyl(0, 1.8, 0, 0.1, 0.34, 0xa8623f, { r2: 0.17, n: 6 }); },
  porter(m) { person(m, 0, 0, 0xb89a6a); m.box(-0.12, 1.5, 0.16, 0.42, 0.34, 0.62, 0xd8c08a); },
  monk(m) { person(m, 0, 0, 0x2a2228); m.dome(-0.04, 1.5, 0, 0.2, 0.34, 0x2a2228, { n: 6, rings: 2, ribs: false }); m.box(0.32, 0, 0.3, 0.06, 2.2, 0.06, wood); },
  soldier(m) { person(m, 0, 0, red); m.dome(0, 1.62, 0, 0.17, 0.27, 0xb9b2a0, { n: 7, rings: 2, ribs: false }); m.cyl(0, 0.6, 0, 0.3, 0.86, 0x8d8a80, { r2: 0.26, n: 7, cap: false }); m.box(0.1, 0, 0.45, 0.06, 2.9, 0.06, wood); m.box(0.32, 0.6, -0.1, 0.08, 0.9, 0.6, gold, G); },
  donkey(m) { m.at(0, 0, 0, 0, () => horse(m, 0, 0, 0, 0x8c8278)); m.box(-0.2, 1.3, 0.62, 1, 0.8, 0.5, 0xcdb27a); m.box(-0.2, 1.3, -0.62, 1, 0.8, 0.5, 0xcdb27a); m.at(1.9, 0, 0.7, 0, () => person(m, 0, 0, 0x7d6a48)); },
  ...Object.fromEntries([red, blue, green, cream, purple].map((c, i) => ["citizen" + i, (m) => person(m, 0, 0, c)])),
};

function coin(m, x, y, z, r, hex = gold) { const n = m.fine ? 18 : 8, k = hex === gold ? G : 0; for (const s of [1, -1]) for (let i = 0; i < n; i++) { const p = (i / n) * Math.PI * 2, q = ((i + 1) / n) * Math.PI * 2, N = [0, 0, s]; m.tri([x, y, z + s * 0.2], [x + Math.cos(p) * r, y + Math.sin(p) * r, z + s * 0.16], [x + Math.cos(q) * r, y + Math.sin(q) * r, z + s * 0.16], N, N, N, hex, k); if (s > 0) { const a = (p + q) / 2; m.quad([x + Math.cos(p) * r, y + Math.sin(p) * r, z - 0.16], [x + Math.cos(q) * r, y + Math.sin(q) * r, z - 0.16], [x + Math.cos(q) * r, y + Math.sin(q) * r, z + 0.16], [x + Math.cos(p) * r, y + Math.sin(p) * r, z + 0.16], [Math.cos(a), Math.sin(a), 0], tone(hex, -0.2), k); } } if (m.fine) for (const s of [1, -1]) { m.box(x, y - r * 0.55, z + s * 0.2, r * 0.16, r * 1.1, 0.08, tone(hex, -0.4)); m.box(x, y + r * 0.1, z + s * 0.2, r * 0.7, r * 0.16, 0.08, tone(hex, -0.4)); } }
function ringRoof(m, R, a0, a1, y, hex) { const n = m.fine ? 8 : 3; for (let i = 0; i < n; i++) { const p = a0 + ((a1 - a0) * i) / n, q = a0 + ((a1 - a0) * (i + 1)) / n, c = (a, r, h) => [Math.cos(a) * r, h, Math.sin(a) * r], k = (p + q) / 2; m.quad(c(p, R - 1.6, y), c(q, R - 1.6, y), c(q, R, y + 1), c(p, R, y + 1), [-Math.cos(k) * 0.5, 0.86, -Math.sin(k) * 0.5], hex, T); m.quad(c(p, R + 1.6, y), c(q, R + 1.6, y), c(q, R, y + 1), c(p, R, y + 1), [Math.cos(k) * 0.5, 0.86, Math.sin(k) * 0.5], hex, T); } }

// These are more than a plot wide, or stand to one side of its middle: how
// far to move them, and how much smaller they are made.
const FIT = { hippodrome: [-3, 0.82], refectory: [-1.8, 0.98], ally: [0, 0.96] };
export function modelOf(kind, roof, v = 0, fine = true) {
  const m = mesh(fine);
  // The clouds' tables write a roof's colour as CSS does.
  (MODELS[kind] || MODELS.building)(m, typeof roof === "string" ? parseInt(roof.slice(1), 16) : roof, v);
  const g = m.done(), [dx, k] = FIT[kind] || [0, 1];
  if (k === 1) return g;
  for (let i = 0; i < g.position.length; i += 3) { g.position[i] = (g.position[i] + dx) * k; g.position[i + 1] *= k; g.position[i + 2] *= k; }
  g.top *= k; g.reach = g.position.reduce((r, p, i) => (i % 3 === 1 ? r : Math.max(r, Math.abs(p))), 0);
  return g;
}

// blockOf is a building seen from very far away: its body and its roof, or its
// dome, as large as they are and in their colours.
export function blockOf(kind, roof) {
  const m = mesh(false), g = modelOf(kind, roof, 0, false), hex = typeof roof === "string" ? parseInt(roof.slice(1), 16) : roof, w = Math.min(21, g.reach * 1.75), h = g.top;
  if (DOMED.test(kind)) { m.box(0, 0, 0, w, h * 0.46, w * 0.86, rose, P, tone(hex, 0.1), 0); m.cyl(0, h * 0.46, 0, w * 0.27, h * 0.16, cream, { n: 8, cap: false }); m.dome(0, h * 0.62, 0, w * 0.3, h * 0.26, hex, { n: 8, rings: 2 }); }
  else { m.box(0, 0, 0, w, h * 0.68, w * 0.8, rose, P); m.hip(0, h * 0.68, 0, w + 1, h * 0.26, w * 0.8 + 1, hex); }
  return m.done();
}

// How high a kind stands, for the camera, for clicks and for its name.
const tops = new Map();
export function topOf(kind) { if (!tops.has(kind)) tops.set(kind, modelOf(kind, 0x888888, 0, false).top); return tops.get(kind); }

// ---- how large a resource's building is made -------------------------------
// It stands on a stone foot, over the plain houses round it, and halls are
// built higher than in the models. A dome is only a little: drawn out, it would
// be an onion and not a dome of this city.
export const FOOT = 4;
const AFLOAT = /^(jetty|harbour|bridge|causeway|shipyard)$/;
const DOMED = /^(monastery|church|cell|treasury|baths|milion|hospital|palace|customs|kiln|hippodrome|forum|dovecote|seal|mint|ally|fountain)$/;
export const footOf = (n) => (AFLOAT.test(n.kind) || n.zone === "shore" ? 0 : FOOT);
// A large machine is a taller house and a small one a lower. Several of a thing
// are as many houses on one plot, each narrower and a little drawn out, so that
// ten are not lower than one.
const BY_SIZE = [0.8, 1, 1.3, 1.6];
const scales = new WeakMap();
export function rowOf(n) {
  if (!n.r) return { row: standing(1), high: 1 };
  if (!scales.has(n.r)) { const s = scaleOf(n.r), row = standing(s.count), k = row[0].k; scales.set(n.r, { row, high: (s.size === null ? 1 : BY_SIZE[s.size]) * (k === 1 ? 1 : k * (k > 0.4 ? 1.55 : 2.1)) }); }
  return scales.get(n.r);
}
export const tallOf = (n) => (footOf(n) ? (DOMED.test(n.kind) ? 1.12 : 1.4) + (hash32(n.key, 5) % 100) / 600 : 1) * rowOf(n).high;
export const roofOf = (n) => footOf(n) + topOf(n.kind) * tallOf(n);
