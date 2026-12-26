// What stands in the 3D world and is no resource: the plain houses, the
// monuments along the great avenue, stalls, cranes and the lighthouse. In
// metres, each round its own middle. None of it has a name, a badge or a
// count, and the legend says so. docs/CONSTANTINOPLE-CATALOGUE.md says what
// each is modelled on.

import { COL, PAT, tone } from "./world-mesh.js";

const { rose, brick, stone, marble, porphyry, gold, wood, dark, verd, lit, water, red, blue, green, cream, cypress, leaf, trunk, rope, soil } = COL;
const { ashlar: A, brick: B, gold: G, window: W, water: SEA, tile: T, plaster: P, facade: F } = PAT;
const TAU = Math.PI * 2;

const TILES = 0xa8623f;
const WALLS = [0xd9c39b, 0xc99f7c, 0xe2d2b0, 0xc4ab84, 0xb98f70, 0xd6b896], ROOFS = [0xa8623f, 0x9a5a3c, 0xb0704a, 0x8f5638];
// How many floors each of a block's four wings has.
const FLOORS = [[4, 3, 5, 3], [3, 5, 4, 2], [5, 4, 3, 4], [6, 4, 4, 3], [4, 5, 6, 3], [3, 3, 4, 5]];

const cypressAt = (m, x, y, z, s) => { m.cyl(x, y, z, 0.9 * s, 2.2 * s, cypress, { r2: 1.25 * s, n: 6, cap: false }); m.cyl(x, y + 2.2 * s, z, 1.25 * s, 6.4 * s, cypress, { r2: 0.05, n: 6, cap: false }); };
const statue = (m, x, y, z, s) => { m.cyl(x, y, z, 0.8 * s, 3 * s, gold, { r2: 0.45 * s, n: 8, k: G }); m.dome(x, y + 3 * s, z, 0.45 * s, 0.9 * s, gold, { n: 8, rings: 2, k: G, ribs: false }); m.cross(x + 0.9 * s, y + 0.9 * s, z, 0.9 * s); };
const rider = (m, x, y, z, s) => { m.box(x, y + 1.6 * s, z, 3.4 * s, 1.4 * s, 1.1 * s, gold, G); for (const a of [-1.2, 1.2]) for (const b of [-0.35, 0.35]) m.box(x + a * s, y, z + b * s, 0.35 * s, 1.7 * s, 0.35 * s, gold, G); m.box(x + 1.9 * s, y + 2.5 * s, z, 0.8 * s, 1.8 * s, 0.6 * s, gold, G); m.box(x + 2.5 * s, y + 3.7 * s, z, 1.3 * s, 0.7 * s, 0.55 * s, gold, G); m.at(x - 0.2 * s, y + 2.8 * s, z, 0, () => { m.cyl(0, 0, 0, 0.6 * s, 2 * s, gold, { r2: 0.4 * s, n: 7, k: G }); m.dome(0, 2 * s, 0, 0.36 * s, 0.7 * s, gold, { n: 7, rings: 2, k: G, ribs: false }); }); };
// A round column on a stepped foot, with bands or a carved spiral.
function column(m, x, z, h, r, hex, { bands = 0, foot = 1 } = {}) {
  for (let i = 0; i < 4; i++) m.box(x, i * 0.9 * foot, z, (r * 7 - i * r * 0.9), 0.9 * foot, (r * 7 - i * r * 0.9), marble, A, marble, A);
  m.box(x, 3.6 * foot, z, r * 3.2, r * 2.6, r * 3.2, marble, A, marble, 0);
  const y = 3.6 * foot + r * 2.6, tall = h - y - r * 0.9;
  m.cyl(x, y, z, r, tall, hex, { r2: r * 0.86, n: 18, cap: false });
  if (m.fine) for (let i = 1; i < bands; i++) m.cyl(x, y + (tall * i) / bands, z, r * 1.08, r * 0.28, bands > 9 ? tone(hex, -0.18) : gold, { n: 18, k: bands > 9 ? 0 : G, cap: false });
  m.box(x, h - r * 0.9, z, r * 2.7, r * 0.9, r * 2.7, marble, 0);
  return h;
}
// A covered walk along x, open towards +z, two floors high.
function stoa(m, long, r, { deep = 5, back = true, n = Math.round(long / 4) } = {}) {
  if (back) m.box(0, 0, -deep / 2 + 0.3, long, 9.4, 0.6, rose, P);
  if (m.fine) for (let i = 0; i < n; i++) { m.col(-long / 2 + (long * (i + 0.5)) / n, 0, deep / 2 - 0.6, 5.6, 0.42); m.col(-long / 2 + (long * (i + 0.5)) / n, 5.9, deep / 2 - 0.6, 3.4, 0.3); }
  else m.box(0, 0, deep / 2 - 0.7, long, 5.4, 0.12, tone(marble, -0.38), 0);
  // The floor stands out a little behind, or it and the back wall share a plane.
  m.box(0, 5.5, -0.06, long, 0.5, deep + 0.12, marble); m.box(0, 9.2, 0, long, 0.4, deep + 0.4, marble);
  m.quad([-long / 2, 9.6, deep / 2 + 0.5], [long / 2, 9.6, deep / 2 + 0.5], [long / 2, 11.2, -deep / 2], [-long / 2, 11.2, -deep / 2], [0, 0.95, 0.3], r, T);
  if (back) m.row(0, 0, -deep / 2 + 0.62, 0, Math.round(long / 5), 5, 3, 4.4, dark, 0);
}

export const SCENERY = {
  // A block of tenements round a yard, one plot wall to wall: shops at the
  // street and floors above. The windows are the painted kind, so that ten
  // thousand of them cost nothing.
  tenement(m, r, v = 0) {
    // It goes on below the ground, for the houses on a slope.
    m.box(0, -9, 0, 24, 9.2, 24, 0xb5a68a, A, 0xb5a68a, A);
    const wing = (x, z, w, d, floors, i) => {
      const h = 4.2 + floors * 3.3, c = WALLS[(i * 2 + v) % 6];
      m.box(x, 0, z, w, h, d, c, F); m.hip(x, h, z, w + 1.1, 2.4, d + 1.1, ROOFS[(i + v) % 4]);
      if (!m.fine) return;
      m.box(x, 4, z, w + 0.35, 0.35, d + 0.35, tone(c, -0.18));
      // Awnings over the shops and balconies above them, on the street sides.
      for (const [f, len, X, Z] of [[0, w, x, z + d / 2], [1, d, x + w / 2, z], [2, w, x, z - d / 2], [3, d, x - w / 2, z]]) {
        if (Math.abs(f % 2 ? X : Z) < 10) continue;
        m.at(X, 0, Z, f, () => {
          const cloth = [red, 0xc98a2e, blue, green, cream][(i + f + v) % 5];
          m.quad([-len * 0.3, 3.7, 0], [len * 0.12, 3.7, 0], [len * 0.12, 2.9, 1.7], [-len * 0.3, 2.9, 1.7], [0, 0.9, 0.4], cloth); m.quad([-len * 0.3, 3.68, 0], [len * 0.12, 3.68, 0], [len * 0.12, 2.88, 1.7], [-len * 0.3, 2.88, 1.7], [0, -0.9, -0.4], tone(cloth, -0.4));
          if ((i + f + v) % 2 && floors > 2) { const y = 4.2 + 3.3 * (1 + ((i + v) % 2)); m.box(len * 0.2, y, 0.6, len * 0.36, 0.22, 1.3, wood); m.box(len * 0.2, y + 0.95, 1.2, len * 0.36, 0.12, 0.1, wood); for (const q of [0.03, 0.2, 0.37]) m.box(len * q, y, 1.2, 0.1, 1, 0.1, wood); }
        });
      }
    };
    const n = FLOORS[v % 6];
    wing(-7.8, -2.4, 8.2, 19, n[0], 0); wing(4.1, -7.9, 15.6, 8, n[1], 1); wing(7.8, 4.1, 8.2, 15.6, n[2], 2); wing(-4.2, 8.4, 15.4, 7, n[3], 3);
    if (m.fine) { m.box(0, 0.2, 0.6, 6.6, 0.06, 7, 0x8a9a5b); cypressAt(m, 1.4, 0.2, 1.6, 1); m.cyl(-1.6, 0.2, -0.6, 0.8, 0.9, stone, { n: 8, top: dark }); }
  },
  // The same from very far away.
  mass(m, r, v = 0) { const n = FLOORS[v % 6], a = 4.2 + n[0] * 3.3, b = 4.2 + n[2] * 3.3; m.walls(-6, -6, 0, 12, a + 6, 23.6, WALLS[v], F, a <= b ? 1 : 0); m.hip(-6, a, 0, 13, 2.4, 24.4, ROOFS[v % 4]); m.walls(6, -6, 0, 12, b + 6, 23.6, WALLS[(4 + v) % 6], F, b < a ? -1 : 0); m.hip(6, b, 0, 13, 2.4, 24.4, ROOFS[(2 + v) % 4]); },
  // And from high over the empire, where it is a few pixels.
  speck(m, r, v = 0) { const n = FLOORS[v % 6], a = 4.2 + ((n[0] + n[2]) / 2) * 3.3; m.walls(0, -6, 0, 23.6, a + 6, 23.6, WALLS[v], F); m.hip(0, a, 0, 24.4, 3.4, 24.4, ROOFS[v % 4]); },
  // What a resource's building stands on, so that it stands over the houses.
  plinth(m) { m.box(0, 0, 0, 23.2, 3.6, 23.2, stone, A, marble, A); m.box(0, 3.6, 0, 23.6, 0.4, 23.6, marble, 0, marble, A); for (let i = 0; i < 6; i++) m.box(0, 0, 11.6 + 0.35 * (6 - i) - 0.2, 7, 0.6 * (i + 1), 0.5, marble, 0); },
  stoa(m, r) { stoa(m, 24, r); },

  // ---- parish churches and baths ----
  // The small churches of the quarters, about ten metres broad. They are of
  // two common kinds and of nobody in particular: plain brick under tiles or
  // lead, one small dome or none. Hagia Sophia is a model of her own, and no
  // part of hers is used here.
  parish0(m) { // four columns and one dome, after the church of the Myrelaion
    m.box(0, 0, 0, 13, 0.4, 11, stone, A, stone, A); m.box(0, 0.4, 0, 9.4, 5, 7.4, brick, B, TILES); m.vault(0, 5.4, 0, 10, 1.9, 3, TILES, "x", brick); m.vault(0, 5.4, 0, 3, 1.9, 8, TILES, "z", brick);
    m.cyl(0, 6.6, 0, 1.7, 2, brick, { n: 10, k: B, cap: false }); if (m.fine) for (let i = 0; i < 8; i++) { const a = (i * TAU) / 8; m.box(Math.cos(a) * 1.68, 7, Math.sin(a) * 1.68, 0.5, 1.1, 0.5, dark); } m.dome(0, 8.6, 0, 1.95, 1.3, TILES, { n: 10, rings: 3 }); m.cross(0, 9.8, 0, 0.45);
    m.cyl(4.7, 0.4, 0, 1.6, 4, brick, { n: 10, a0: -1.6, a1: 1.6, k: B, cap: false }); m.cyl(4.7, 4.4, 0, 1.9, 1.1, TILES, { r2: 0.1, n: 10, a0: -1.6, a1: 1.6 });
    m.win(-4.7, 0.4, 0, 3, 1.5, 2.6, wood, 0); m.row(0, 1.8, 3.7, 0, 3, 2.6, 0.8, 2, dark, 0); m.row(0, 1.8, -3.7, 2, 3, 2.6, 0.8, 2, dark, 0); cypressAt(m, -7.6, 0, 4.6, 0.7);
  },
  parish1(m) { // a small basilica: a nave between two aisles, and no dome
    m.box(0, 0, 0, 16, 0.4, 11.5, stone, A, stone, A); m.box(0, 0.4, 0, 12, 3.4, 9.6, stone, B); m.quad([-6.4, 3.7, 5.2], [6.4, 3.7, 5.2], [6.4, 4.9, 2.3], [-6.4, 4.9, 2.3], [0, 0.92, 0.38], TILES, T); m.quad([-6.4, 3.7, -5.2], [6.4, 3.7, -5.2], [6.4, 4.9, -2.3], [-6.4, 4.9, -2.3], [0, 0.92, -0.38], TILES, T);
    m.box(0, 3.8, 0, 12, 3, 4.6, stone, B); m.gable(0, 6.8, 0, 13, 1.7, 5.6, TILES, "x", stone); for (const f of [0, 2]) m.row(0, 5, f ? -2.3 : 2.3, f, 5, 2.1, 0.7, 1.3, dark, 0);
    m.cyl(6, 0.4, 0, 1.9, 4.6, stone, { n: 10, a0: -1.6, a1: 1.6, k: B, cap: false }); m.cyl(6, 5, 0, 2.2, 1.2, TILES, { r2: 0.1, n: 10, a0: -1.6, a1: 1.6 }); m.win(-6, 0.4, 0, 3, 1.6, 2.6, wood, 0); m.cross(-6.2, 8.5, 0, 0.45); cypressAt(m, 5, 0, 5.4, 0.6);
  },
  // Public baths, which stood in every quarter: low vaulted rooms with round
  // glass in the domes, a boiler's chimney, and a cold pool in front.
  bathhouse(m) {
    m.box(0, 0, -2, 18, 4.6, 12, stone, A, TILES, 0); m.dome(-4.6, 4.6, -2, 4.6, 3.4, 0x9aa59a, { n: 14 }); m.dome(3.6, 4.6, -3.6, 3, 2.4, 0x9aa59a, { n: 12 }); m.dome(6, 4.6, 1.4, 2.2, 1.8, 0x9aa59a, { n: 10 });
    if (m.fine) for (const [x, z, R, h] of [[-4.6, -2, 4.6, 3.4], [3.6, -3.6, 3, 2.4]]) for (let i = 0; i < 6; i++) { const a = i * 1.05; m.cyl(x + Math.cos(a) * R * 0.62, 4.5 + h * 0.78, z + Math.sin(a) * R * 0.62, 0.28, 0.3, cream, { n: 6 }); }
    m.box(8.2, 0, -6.6, 1.6, 9.6, 1.6, brick, B, dark); m.row(0, 1.2, 4, 0, 5, 3.2, 1.2, 2.4, dark, 0); m.box(0, 0, 7.4, 12, 0.7, 4.4, marble, A, water, SEA);
  },

  // ---- the quarter of the great avenue. North, the church, is -z ----
  // The square before the church: the column of Justinian with the emperor on
  // horseback, the senate house, and a covered walk along both sides.
  augustaion(m, r) {
    m.box(0, 0, 0, 312, 0.5, 48, marble, A, marble, A);
    m.at(0, 0.5, 0, 0, () => {
      column(m, -62, 0, 62, 3.4, 0xb89a62, { bands: 14, foot: 1.6 }); rider(m, -62, 62, 0, 3);
      for (const s of [-1, 1]) for (const x of [-116, 98]) m.at(x, 0, s * 20, s > 0 ? 2 : 0, () => stoa(m, 72, r));
      m.at(66, 0, -2, 0, () => { m.box(0, 0, -4, 44, 3, 34, marble, A, marble, A); m.box(0, 3, -7, 34, 17, 22, cream, P); for (let i = 0; i < 8; i++) m.cyl(-17.5 + i * 5, 3, 8, 1.1, 14, marble, { r2: 0.95, n: 10, cap: false }); m.box(0, 17, 1, 39, 2.4, 17, marble); m.gable(0, 19.4, -4, 40, 6.5, 30, r, "z", marble); m.row(0, 4, 4.1, 0, 3, 9, 3.6, 8, porphyry, 0); });
      for (const x of [-22, 22]) { m.cyl(x, 0, 0, 5.4, 1, marble, { n: 20, top: water, kt: SEA, k: A }); m.cyl(x, 1, 0, 0.7, 3, marble, { n: 8 }); m.cyl(x, 4, 0, 0.7, 0.8, marble, { r2: 2.4, n: 14, top: water, kt: SEA }); }
    });
  },
  // One plot of the aqueduct of Valens: two rows of arches.
  valens(m) {
    for (const x of [-6, 6]) { m.arch(x, -8, 0, 12, 29, 6, 7.4, 25, stone); m.arch(x, 21, 0, 12, 13, 5, 6.4, 9.6, stone); }
    m.box(0, 20.6, 0, 24, 0.7, 6.6, marble, 0); m.box(0, 34, 0, 24, 0.7, 5.8, marble, 0); m.box(0, 34.7, 0, 24, 1.6, 4.4, stone, A, water, SEA);
  },
  // Where the avenue goes under it.
  valensgate(m) { m.arch(0, 0, 0, 24, 34, 7, 16, 26, stone); m.box(0, 34, 0, 24, 0.7, 7.6, marble, 0); m.box(0, 34.7, 0, 24, 1.6, 4.4, stone, A, water, SEA); m.sign(0, 27, 3.5, 0, 2.4); },
  // The Great Palace, on three terraces going down.
  terraces(m, r) {
    const steps = [[0, -40, 140, 60, 24], [0, 16, 140, 52, 14], [0, 56, 140, 30, 5]];
    for (const [x, z, w, d, h] of steps) { m.box(x, 0, z, w, h, d, stone, B, marble, A); m.box(x, h, z + d / 2 - 0.5, w, 1.4, 0.8, marble, 0); if (m.fine) for (let i = 0; i < Math.floor(w / 12); i++) m.win(-w / 2 + 6 + i * 12, 0, z + d / 2, 0, 6, h * 0.72, dark, 0); }
    // The throne hall under its gold dome, and the wings beside it.
    m.at(0, 24, -42, 0, () => { m.cyl(0, 0, 0, 19, 13, rose, { n: 8, k: B, cap: false }); m.box(0, 0, 17, 14, 11, 12, rose, B); m.gable(0, 11, 17, 15, 3.4, 13, r, "z"); m.cyl(0, 13, 0, 19.6, 1, marble, { n: 8, top: r }); m.cyl(0, 14, 0, 12, 7, rose, { n: 24, k: B, cap: false }); if (m.fine) for (let i = 0; i < 16; i++) { const a = (i / 16) * TAU, c = Math.cos(a), s = Math.sin(a), Q = (u, y) => [c * 12.15 - s * u, y, s * 12.15 + c * u]; m.quad(Q(-1, 15), Q(1, 15), Q(1, 19.6), Q(-1, 19.6), [c, 0, s], lit, W); } m.dome(0, 21, 0, 12.4, 9.5, gold, { n: 28, rings: 6, k: G }); m.cross(0, 30.4, 0, 2.4); });
    for (const s of [-1, 1]) { m.box(s * 47, 24, -44, 36, 15, 22, cream, F); m.hip(s * 47, 39, -44, 38, 5, 24, r); m.at(s * 47, 24, -26, 0, () => stoa(m, 36, r, { back: false })); m.box(s * 44, 14, 6, 40, 12, 16, rose, F); m.hip(s * 44, 26, 6, 42, 4.4, 18, r); }
    m.at(0, 14, 20, 0, () => { m.box(0, 0, 0, 30, 0.8, 22, marble, 0, water, SEA); for (let i = 0; i < 6; i++) for (const s of [-1, 1]) cypressAt(m, s * (22 + (i % 2) * 5), 0, -12 + i * 5, 1.5); });
    m.at(0, 5, 58, 0, () => { for (let i = 0; i < 12; i++) cypressAt(m, -62 + i * 11.3, 0, (i % 2) * 8 - 6, 1.7); });
  },
  // An open cistern: a lake within walls.
  cisterna(m) { m.box(0, 0, 0, 142, 1.2, 70, marble, A, 0x3f8f95, 0); for (const [x, z, w, d] of [[0, -34, 142, 3], [0, 34, 142, 3], [-69.5, 0, 3, 70], [69.5, 0, 3, 70]]) m.box(x, 0, z, w, 5, d, stone, B, marble, A); for (let i = 0; i < 10; i++) cypressAt(m, -63 + i * 14, 0, 33 * (i % 2 ? 1 : -1), 1.3); },
  // The race course: tiers of seats round the track, and down its middle the
  // obelisk of Theodosius, the serpent column and the built obelisk.
  arena(m, r) {
    const L = 214, W0 = 132;
    m.box(0, 0, 10, 80, 0.4, L + 40, soil, 0);
    for (let s = 0; s < 5; s++) {
      const o = W0 / 2 - s * 5.6, h = 26 - s * 4.8, c = s % 2 ? marble : stone;
      for (const e of [-1, 1]) m.box(e * (o - 2.8), 0, 12, 5.6, h, L, s ? c : stone, s ? A : B, c, 0);
      if (!s) m.cyl(0, 0, -95, o, h, stone, { n: 40, a0: Math.PI, a1: TAU, k: B, cap: false });
      bend(m, -95, o - 5.6, o, h, h - 4.8, c);
    }
    m.cyl(0, 0.2, -95, 37.8, 0.6, soil, { n: 30, a0: Math.PI, a1: TAU, top: soil }); m.cyl(0, 1.4, -95, 37.8, 0.4, soil, { n: 30, a0: Math.PI, a1: TAU, top: soil });
    // Open arches round the outside, and a colonnade over the top row.
    if (m.fine) for (const e of [-1, 1]) { m.row(e * (W0 / 2), 0, 12, e > 0 ? 1 : 3, 19, 11, 6, 9, dark, 0); m.row(e * (W0 / 2), 12, 12, e > 0 ? 1 : 3, 19, 11, 5, 8, dark, 0); for (let i = 0; i < 27; i++) m.col(e * (W0 / 2 - 2.4), 26, -91 + i * 8, 6.4, 0.6); }
    for (const e of [-1, 1]) m.box(e * (W0 / 2 - 2.4), 32.4, 12, 5, 0.8, L, marble);
    // The gates the chariots start from, with four gilded horses over them.
    m.box(0, 0, 124, W0, 15, 10, rose, B, marble, A); if (m.fine) m.row(0, 0, 119, 2, 9, 9.4, 6, 9, dark, 0); for (const x of [-60, 60]) { m.box(x, 0, 124, 16, 27, 15, stone, B, stone, A); m.hip(x, 27, 124, 17, 7, 16, r); } for (const x of [-7.5, -2.5, 2.5, 7.5]) m.at(x, 15, 122, 1, () => rider(m, 0, 0, 0, 1.3));
    // The spine.
    m.box(0, 0, 4, 8, 2.4, 170, marble, A, marble, A);
    m.at(0, 2.4, -14, 0, () => { m.box(0, 0, 0, 7, 2, 7, marble, A); m.box(0, 2, 0, 4.6, 4.6, 4.6, marble, 0); m.cyl(0, 6.6, 0, 2.6, 24, 0xd8a58a, { r2: 1.8, n: 4 }); m.cyl(0, 30.6, 0, 1.8, 3, 0xd8a58a, { r2: 0.05, n: 4, cap: false }); });
    m.at(0, 2.4, 14, 0, () => { m.cyl(0, 0, 0, 1.6, 0.8, marble, { n: 12 }); for (let i = 0; i < (m.fine ? 12 : 4); i++) m.cyl(0, 0.8 + (i * 10) / (m.fine ? 12 : 4), 0, 0.95, 5 / (m.fine ? 12 : 4), verd, { r2: 0.6, n: 9, cap: false }), m.cyl(0, 0.8 + ((i + 0.5) * 10) / (m.fine ? 12 : 4), 0, 0.6, 5 / (m.fine ? 12 : 4), tone(verd, -0.15), { r2: 0.95, n: 9, cap: false }); for (let i = 0; i < 3; i++) { const a = (i / 3) * TAU; m.box(Math.cos(a) * 1.2, 10.6, Math.sin(a) * 1.2, 1.9, 0.8, 0.8, verd); } m.cyl(0, 11, 0, 1.8, 0.4, gold, { r2: 2.4, n: 12, k: G }); });
    m.at(0, 2.4, 42, 0, () => { m.box(0, 0, 0, 6, 3, 6, marble, A); m.cyl(0, 3, 0, 2.8, 27, stone, { r2: 1.7, n: 4, k: A }); m.cyl(0, 30, 0, 1.7, 2.4, gold, { r2: 0.05, n: 4, k: G, cap: false }); });
    for (const z of [-78, 86]) for (const x of [-2.2, 0, 2.2]) m.cyl(x, 2.4, z, 0.9, 8, gold, { r2: 0.1, n: 8, k: G, cap: false });
    // The emperor's box, from the palace side.
    m.box(-58, 0, -4, 22, 31, 26, porphyry, B, marble, A); m.at(-47, 31, -4, 1, () => stoa(m, 24, r, { back: false })); m.dome(-60, 31, -4, 8, 7, gold, { n: 18, k: G }); m.cross(-60, 38, -4, 1.6);
  },
  // The forum of Constantine: round, two floors of columns, an arch where the
  // avenue enters and leaves, and his porphyry column with the statue.
  constantine(m, r) {
    m.cyl(0, 0, 0, 59, 0.5, marble, { n: 48, k: A, kt: A });
    column(m, 0, 0, 50, 2.6, porphyry, { bands: 8, foot: 1.5 }); statue(m, 0, 50, 0, 2.2);
    ring(m, 54, r);
    for (const s of [-1, 1]) m.at(0, 0, s * 53, 0, () => triumph(m, 26, 24));
    for (const s of [-1, 1]) { m.cyl(s * 26, 0.5, 0, 4.4, 1, marble, { n: 16, top: water, kt: SEA, k: A }); m.cyl(s * 26, 1.5, 0, 0.6, 3.4, marble, { r2: 0.5, n: 8 }); m.dome(s * 26, 4.9, 0, 1, 1.4, gold, { n: 8, rings: 3, k: G, ribs: false }); }
  },
  // The forum of Theodosius: square, with a column carved like Trajan's and
  // the arch whose shafts are cut like knotted clubs.
  tauri(m, r) {
    m.box(0, 0, 0, 116, 0.5, 116, marble, A, marble, A);
    column(m, -26, 0, 46, 2.8, marble, { bands: 16, foot: 1.5 }); statue(m, -26, 46, 0, 2.4);
    for (const s of [-1, 1]) { m.at(s * 55, 0, 0, s > 0 ? 3 : 1, () => stoa(m, 116, r)); for (const x of [-35, 35]) m.at(x, 0, s * 55, s > 0 ? 2 : 0, () => stoa(m, 42, r)); m.at(0, 0, s * 53, 0, () => triumph(m, 28, 26)); }
    m.at(32, 0, 0, 3, () => { m.box(0, 0, 0, 40, 2, 22, marble, A, marble, A); m.box(0, 2, -3, 34, 15, 14, rose, F); m.gable(0, 17, -3, 36, 5, 16, r, "x"); m.at(0, 2, 6.6, 0, () => stoa(m, 34, r, { back: false })); });
  },
  standards(m, r) { for (const s of [-1, 1]) { m.cyl(s * 9, 0, 0, 0.8, 1, marble, { n: 8 }); m.cyl(s * 9, 1, 0, 0.18, 15, wood, { n: 5 }); m.box(s * 9, 14.6, 0, 4, 0.2, 0.2, wood); for (const f of [1, -1]) { m.quad([s * 9 - 1.8, 6.6, f * 0.06], [s * 9 + 1.8, 6.6, f * 0.06], [s * 9 + 1.8, 14.6, f * 0.06], [s * 9 - 1.8, 14.6, f * 0.06], [0, 0, f], r); m.box(s * 9, 8, f * 0.1, 0.42, 4.6, 0.06, gold, G); m.box(s * 9, 10.6, f * 0.1, 2.2, 0.42, 0.06, gold, G); } } },
  stall(m, r, v = 0) {
    const c = [red, green, blue, 0xc98a2e, porphyry, 0xd97a2a][v % 6];
    m.box(0, 0, 0, 3.8, 1, 1.7, wood); for (const s of [-1.8, 1.8]) for (const u of [-1.2, 1.2]) m.box(s, 0, u, 0.12, u < 0 ? 3.3 : 2.5, 0.12, wood);
    for (let i = 0; i < 4; i++) { const a = -2.1 + i * 1.05, k = i % 2 ? cream : c; m.quad([a, 2.4, 1.6], [a + 1.05, 2.4, 1.6], [a + 1.05, 3.4, -1.4], [a, 3.4, -1.4], [0, 0.94, 0.33], k); }
    if (m.fine) for (let i = 0; i < 5; i++) m.dome(-1.4 + i * 0.7, 1, 0.2, 0.32, 0.38, [gold, red, leaf, 0xd97a2a, porphyry][(i + v) % 5], { n: 5, rings: 2, ribs: false });
  },
  // An ox cart: sacks, jars or cloth.
  cart(m, r, v = 0) { m.box(0, 1, 0, 3.4, 0.24, 1.9, wood); for (const s of [-1, 1]) { m.box(0, 1.2, s * 0.9, 3.4, 0.6, 0.12, tone(wood, 0.15)); for (const x of [-1, 1]) for (let i = 0; i < 4; i++) m.at(x, 0.72, s * 1.1, 0, () => { const a = (i * TAU) / 8; m.quad([-Math.cos(a) * 0.72, -Math.sin(a) * 0.72, 0], [Math.cos(a) * 0.72, Math.sin(a) * 0.72, 0], [Math.cos(a + 0.5) * 0.72, Math.sin(a + 0.5) * 0.72, 0], [-Math.cos(a + 0.5) * 0.72, -Math.sin(a + 0.5) * 0.72, 0], [0, 0, s], tone(wood, -0.2)); }); } for (let i = 0; i < 4; i++) v % 3 === 1 ? m.cyl(-1.2 + i * 0.8, 1.2, (i % 2) * 0.7 - 0.35, 0.34, 1.2, 0xb4573a, { r2: 0.2, n: 6 }) : m.box(-1.1 + i * 0.75, 1.24, 0, 0.66, 0.8 - (i % 2) * 0.2, 1.4, v % 3 ? [red, blue, green, cream][i] : 0xcdb27a); m.box(2.6, 1, 0, 2, 0.12, 0.12, wood); m.box(4, 0.75, 0, 2.3, 1, 0.95, 0x9b7a58); m.box(5.3, 1.3, 0, 0.8, 0.6, 0.5, 0x8a6a4a); for (const a of [-0.8, 0.8]) for (const b of [-0.3, 0.3]) m.box(4 + a, 0, b, 0.22, 0.8, 0.22, 0x7d5f42); },
  // What lies on a quay: jars, sacks, bales, timber.
  goods(m, r, v = 0) { if (v % 4 === 0) for (let i = 0; i < 5; i++) { const x = (i % 3) * 0.9 - 0.9, z = Math.floor(i / 3) * 0.9 - 0.4; m.cyl(x, 0, z, 0.16, 0.5, 0xb4573a, { r2: 0.4, n: 6, cap: false }); m.cyl(x, 0.5, z, 0.4, 0.75, 0xb4573a, { r2: 0.14, n: 6 }); } else if (v % 4 === 1) for (let i = 0; i < 6; i++) m.box((i % 3) * 0.95 - 0.9, Math.floor(i / 3) * 0.55, (i % 2) * 0.2, 0.85, 0.55, 1.3, tone(0xcdb27a, (i % 3) * -0.08)); else if (v % 4 === 2) { m.box(0, 0, 0, 2.2, 1.6, 1.6, tone(wood, 0.2)); m.box(1.7, 0, 0.4, 1.1, 1, 1.1, tone(wood, 0.05)); m.box(0.2, 1.6, 0, 1.1, 0.9, 1, tone(wood, 0.3)); } else for (let i = 0; i < 5; i++) m.box(0, Math.floor(i / 3) * 0.4, (i % 3) * 0.45 - 0.4 + Math.floor(i / 3) * 0.2, 4.6, 0.38, 0.38, tone(wood, (i % 2) * 0.14)); },
  // A post with an oil lamp, as the great avenue had at night.
  lamp(m) { m.box(0, 0, 0, 1, 0.5, 1, marble, 0); m.cyl(0, 0.5, 0, 0.16, 5, 0x4a3a30, { r2: 0.12, n: 5, cap: false }); m.box(0, 5.4, 0, 1.8, 0.12, 0.12, 0x4a3a30); for (const s of [-1, 1]) m.dome(s * 0.8, 4.7, 0, 0.3, 0.6, lit, { n: 6, rings: 2, k: W, ribs: false }); },
  // The end of a mole: a drum of stone with a fire on it.
  beacon(m) { m.cyl(0, -6, 0, 6.4, 9, stone, { r2: 5.6, n: 12, k: A, top: marble }); m.cyl(0, 3, 0, 3.4, 11, stone, { r2: 2.8, n: 8, k: B }); m.cyl(0, 14, 0, 3.8, 0.6, marble, { n: 10 }); m.dome(0, 14.6, 0, 1.5, 2.2, lit, { n: 7, rings: 2, k: W, ribs: false }); for (let i = 0; i < 4; i++) { const a = (i / 4) * TAU + 0.8; m.box(Math.cos(a) * 2.6, 14.6, Math.sin(a) * 2.6, 0.4, 3.4, 0.4, stone); } m.cyl(0, 18, 0, 3.6, 2, 0xa8623f, { r2: 0.1, n: 8, cap: false }); },
  // A fishing boat.
  boat(m) { m.quad([-3.4, 0.9, -1], [2.6, 0.9, -1.1], [4, 1.3, 0], [-3.4, 0.9, 1], [0, 1, 0], tone(wood, 0.25)); m.quad([-3.4, 0.9, 1], [2.6, 0.9, 1.1], [2, -0.6, 0.4], [-3, -0.6, 0.4], [0, 0, 1], [0x2d5f9a, 0xb23a28][0]); m.quad([2.6, 0.9, 1.1], [4, 1.3, 0], [2, -0.6, 0], [2, -0.6, 0.4], [0.6, 0, 0.6], blue); m.quad([-3.4, 0.9, -1], [2.6, 0.9, -1.1], [2, -0.6, -0.4], [-3, -0.6, -0.4], [0, 0, -1], blue); m.quad([2.6, 0.9, -1.1], [4, 1.3, 0], [2, -0.6, 0], [2, -0.6, -0.4], [0.6, 0, -0.6], blue); m.quad([-3.4, 0.9, -1], [-3.4, 0.9, 1], [-3, -0.6, 0.4], [-3, -0.6, -0.4], [-1, 0, 0], blue); m.cyl(0.2, 0.6, 0, 0.1, 5, trunk, { n: 5, cap: false }); for (const s of [1, -1]) m.tri([0.3, 5.4, 0], [0.3, 1.4, 0], [-2.8, 1.6, s * 0.5], [0, 0, s], [0, 0, s], [0, 0, s], cream, 0); },
  // A farm in the country: a low house, a barn and a threshing floor.
  farm(m, r, v = 0) { const c = [0xe2d2b0, 0xd6b896, 0xc99f7c][v % 3]; m.box(-2.6, -4, -1.6, 8.4, 7.6, 5, c, P); m.gable(-2.6, 3.6, -1.6, 9.2, 1.8, 6, ROOFS[v % 4], "x", c); m.box(4.6, -4, 0.6, 4.6, 6.4, 8, c, P); m.gable(4.6, 2.4, 0.6, 5.4, 1.6, 8.8, ROOFS[(v + 1) % 4], "z", c); m.win(-2.6, 0, 0.9, 0, 1.4, 2.4, dark, 0); m.win(-5, 1.2, 0.9, 0, 0.7, 1.1, dark, 0); m.cyl(-2, -0.2, 5, 2.6, 0.35, 0xc9b184, { n: 12 }); m.dome(1, 0, 5.6, 1.1, 1.7, 0xcfa24a, { n: 7, rings: 2, ribs: false }); cypressAt(m, -8, 0, -2.6, 0.9); },
  // A treadwheel crane on the quay.
  crane(m) { m.box(0, 0, 0, 4.4, 0.7, 4.4, wood); for (const a of [-1.6, 1.6]) for (const b of [-1.6, 1.6]) m.box(a, 0.7, b, 0.4, 9, 0.4, wood); m.box(0, 9.5, 0, 4.2, 0.5, 4.2, wood); m.at(0, 0, 0, 1, () => { m.cyl(0, 2, 2, 0.3, 0.3, dark, { n: 5 }); }); for (let i = 0; i < 9; i++) { const k = i / 9; m.box(k * 9, 10 + k * 7, 0, 1.15, 0.8, 0.5, wood); } m.box(9.4, 6.4, 0, 0.09, 10.6, 0.09, rope); m.box(9.4, 4.6, 0, 1.9, 1.8, 1.9, tone(wood, 0.2)); const n = m.fine ? 12 : 6; for (let i = 0; i < n; i++) { const p = (i / n) * TAU, q = ((i + 1) / n) * TAU, R = 2.3; m.quad([Math.cos(p) * R, 4.6 + Math.sin(p) * R, 2.2], [Math.cos(q) * R, 4.6 + Math.sin(q) * R, 2.2], [Math.cos(q) * R, 4.6 + Math.sin(q) * R, 3.1], [Math.cos(p) * R, 4.6 + Math.sin(p) * R, 3.1], [Math.cos((p + q) / 2), Math.sin((p + q) / 2), 0], tone(wood, i % 2 ? 0.1 : -0.1)); } },
  // The lighthouse before the point. The resource kind of that name is a small
  // one on a plot; this is the city's own, on its rock in the sea.
  pharos(m) { m.cyl(0, -9, 0, 26, 10, 0x8f7f66, { r2: 19, n: 11, k: A, top: 0x8f7f66 }); m.box(0, 1, 0, 24, 5, 24, stone, A, marble, A); m.cyl(0, 6, 0, 9.4, 26, stone, { r2: 7.6, n: 4, k: B }); m.cyl(0, 32, 0, 8.4, 0.9, marble, { n: 8 }); m.cyl(0, 32.9, 0, 5.4, 16, marble, { r2: 4.6, n: 8, k: A }); m.cyl(0, 48.9, 0, 6, 0.8, marble, { n: 12 }); for (let i = 0; i < 8; i++) { const a = (i / 8) * TAU; m.box(Math.cos(a) * 3.8, 49.7, Math.sin(a) * 3.8, 0.5, 5, 0.5, marble); } m.dome(0, 49.7, 0, 2.4, 4.2, lit, { n: 10, rings: 3, k: W, ribs: false }); m.dome(0, 54.7, 0, 4.8, 3.4, gold, { n: 16, k: G }); m.cross(0, 57.8, 0, 1.8); m.box(15, 1, 8, 9, 7, 8, rose, B); m.hip(15, 8, 8, 10, 2.6, 9, 0xa8623f); },
};

// One row of seats round the end of the race course: its top, and the step
// down to the row before it.
function bend(m, z, r0, r1, h, low, hex) {
  const n = m.fine ? 30 : 14, c = (a, r, y) => [Math.cos(a) * r, y, z + Math.sin(a) * r];
  for (let i = 0; i < n; i++) { const p = Math.PI + (Math.PI * i) / n, q = Math.PI + (Math.PI * (i + 1)) / n, k = (p + q) / 2; m.quad(c(p, r0, h), c(q, r0, h), c(q, r1, h), c(p, r1, h), [0, 1, 0], hex); m.quad(c(p, r0, Math.max(0, low)), c(q, r0, Math.max(0, low)), c(q, r0, h), c(p, r0, h), [-Math.cos(k), 0, -Math.sin(k)], hex, A); }
}
// A ring of columns two floors high, open where the avenue goes through.
function ring(m, R, r) {
  const n = m.fine ? 44 : 22, gap = 0.27;
  for (let i = 0; i < n; i++) {
    const p = (i / n) * TAU, q = ((i + 1) / n) * TAU, k = (p + q) / 2;
    if (Math.abs(Math.cos(k)) < gap) continue;
    const c = (a, d, y) => [Math.cos(a) * d, y, Math.sin(a) * d], out = [Math.cos(k), 0, Math.sin(k)], N = [-out[0], 0, -out[2]];
    m.quad(c(p, R + 3, 0), c(q, R + 3, 0), c(q, R + 3, 12), c(p, R + 3, 12), out, rose, B); m.quad(c(p, R + 2.4, 0), c(q, R + 2.4, 0), c(q, R + 2.4, 12), c(p, R + 2.4, 12), N, tone(rose, -0.1), P);
    for (const y of [6.4, 12]) { m.quad(c(p, R - 3, y), c(q, R - 3, y), c(q, R - 3, y + 0.8), c(p, R - 3, y + 0.8), N, marble); m.quad(c(p, R - 3, y), c(q, R - 3, y), c(q, R + 3, y), c(p, R + 3, y), [0, -1, 0], tone(marble, -0.3)); }
    m.quad(c(p, R - 3.4, 12.8), c(q, R - 3.4, 12.8), c(q, R + 3.4, 14.6), c(p, R + 3.4, 14.6), [N[0] * 0.3, 0.95, N[2] * 0.3], r, T);
    m.col(Math.cos(k) * (R - 2.6), 0.5, Math.sin(k) * (R - 2.6), 6, 0.55); m.col(Math.cos(k) * (R - 2.6), 7.2, Math.sin(k) * (R - 2.6), 5, 0.42);
  }
}
// An arch over the avenue, seen from both sides.
function triumph(m, w, h) { m.arch(0, 0, 0, w, h * 0.8, 7, 14, h * 0.66, marble); m.box(0, h * 0.8, 0, w + 1, 1.2, 8.4, gold, G); m.box(0, h * 0.8 + 1.2, 0, w - 2, h * 0.14, 6, marble, A); for (const s of [-1, 1]) { for (const f of [-1, 1]) m.cyl(s * (w / 2 - 2.2), 0, f * 4.4, 0.9, h * 0.76, verd, { r2: 0.78, n: 10, cap: false }); } statue(m, 0, h * 0.94 + 1.2, 0, 1.5); }
