// The buildings that came with the mapping of 2026-12-25, in metres, each on a
// plot of 24 by 24 with its front to +z. What each did in history, and how far a
// source carries its form, is in docs/CONSTANTINOPLE-CATALOGUE.md.
//
// `r` is the colour of the cloud's roofs. `v` is a form that a field of the
// resource decides, see map-forms.js; 0 is the ordinary one.

import { COL, PAT, tone } from "./world-mesh.js";

const { rose, brick, stone, marble, porphyry, gold, wood, dark, verd, lit, water, purple, red, blue, green, cream, leaf, trunk, skin, soil, lead } = COL;
const { brick: B, ashlar: A, window: W, water: SEA, gold: G, plaster: P, tile: T } = PAT;
const TAU = Math.PI * 2, SAND = 0xdcb870, BRONZE = 0x8a6a3a;

// trades gets the parts that world-models.js shares, and gives the models.
export function trades({ hall, domed, porch, crown, tower, jar, crate, cypressAt, horse: steed, person: figure, hull, sail, chimney, coin }) {
  // People and horses are for close by.
  const near = (fn) => (m, ...a) => { if (m.fine) fn(m, ...a); }, horse = near(steed), person = near(figure);
  // A bank of seats, solid, bent round a centre from one angle to another.
  function bank(m, x, z, r0, r1, h, a0, a1, hex, k = A) {
    const n = Math.max(3, Math.round(((m.fine ? 18 : 7) * (a1 - a0)) / Math.PI));
    for (let i = 0; i < n; i++) {
      const p = a0 + ((a1 - a0) * i) / n, q = a0 + ((a1 - a0) * (i + 1)) / n, at = (a, r, y) => [x + Math.cos(a) * r, y, z + Math.sin(a) * r], mid = (p + q) / 2, N = [Math.cos(mid), 0, Math.sin(mid)];
      m.quad(at(p, r1, 0), at(q, r1, 0), at(q, r1, h), at(p, r1, h), N, hex, k); m.quad(at(p, r0, 0), at(q, r0, 0), at(q, r0, h), at(p, r0, h), [-N[0], 0, -N[2]], hex, k); m.quad(at(p, r0, h), at(q, r0, h), at(q, r1, h), at(p, r1, h), [0, 1, 0], marble, 0);
    }
  }
  const floor = (m, w, d, hex = stone, k = A, h = 0.3) => m.box(0, 0, 0, w, h, d, hex, k, hex, k);
  const pole = (m, x, z, h, hex, w = 1.8, y = 0) => { m.box(x, y, z, 0.2, h, 0.2, wood); m.box(x + w / 2 + 0.1, y + h - 1.6, z, w, 1.4, 0.1, hex); };
  // A cloth hanging from a wall, with a gold hem.
  const cloth = (m, x, y, z, w, h, hex) => { m.box(x, y - h, z, w, h, 0.16, hex); m.box(x, y - h, z, w, 0.3, 0.2, gold, G); };
  const steps = (m, w, d, n, z = 0, hex = marble) => { for (let i = 0; i < n; i++) m.box(0, i * 0.45, z, w - i * 0.9, 0.45, d - i * 0.9, hex, A, hex, A); return n * 0.45; };
  const flame = (m, x, y, z, s = 1) => { m.dome(x, y, z, 0.9 * s, 2.6 * s, 0xe0582f, { n: 7, rings: 2, ribs: false }); m.dome(x, y, z + 0.15, 0.55 * s, 1.9 * s, lit, { n: 7, rings: 2, k: W, ribs: false }); };
  const door = (m, x, z, w = 2.4, h = 3.6, hex = porphyry) => m.win(x, 0, z, 0, w, h, hex, 0);
  const scroll = (m, x, y, z, w = 1.4) => { m.box(x, y, z, w, 0.5, 0.5, cream); for (const s of [-1, 1]) m.box(x + (s * w) / 2, y - 0.05, z, 0.16, 0.6, 0.6, gold, G); };
  const ship = (m, x, z, turn, long, sailHex) => m.at(x, 0.5, z, turn, () => { hull(m, 0, 0, 0, long, long * 0.36, long * 0.2, wood); if (sailHex) sail(m, 0, long * 0.1, 0, long * 0.42, long * 0.5, sailHex); });
  const chariot = (m, x, z, hex) => { if (!m.fine) return; for (const s of [-0.7, 0.7]) horse(m, x + 1.4, z + s, 0, s > 0 ? 0x4a3426 : 0xd8d0c0); m.box(x - 1, 0.7, z, 1.2, 0.2, 1.3, wood); m.box(x - 0.5, 0.9, z, 0.2, 0.9, 1.3, hex); for (const s of [-0.8, 0.8]) m.box(x - 1, 0.1, z + s, 1.1, 1.1, 0.12, gold, G); person(m, x - 1.1, z, hex, 0.9); };
  // An open shed on posts with a ridge roof.
  const shed = (m, x, z, w, h, d, r) => { for (const a of [-1, 1]) for (const b of [-1, 1]) m.box(x + (a * (w - 0.5)) / 2, 0, z + (b * (d - 0.5)) / 2, 0.45, h, 0.45, wood); m.gable(x, h, z, w + 1.2, 2, d + 1.2, r, w >= d ? "x" : "z", wood); };

  return {
    // The team that runs when a function does. It is drawn a little large.
    quadriga(m) { m.at(0, 0, 0, 0, () => { const c = m.fine; m.fine = true; chariot(m, 0, 0, 0x8b1e3f); m.fine = c; }); },
    // ---- compute: the races ----
    racecourse(m, r) {
      floor(m, 24, 19, SAND, 0, 0.25);
      for (let s = 0; s < 3; s++) { const o = 9.4 - s * 1.2, h = 5 - s * 1.5; for (const e of [-1, 1]) m.box(-2, 0, e * (o - 0.6), 10, h, 1.2, s ? marble : stone, A, marble); bank(m, 2.9, 0, o - 1.2, o, h, -Math.PI / 2, Math.PI / 2, s ? marble : stone); }
      // The spine, with an obelisk and the turning posts.
      m.box(-1.6, 0.25, 0, 9, 1, 1.5, marble, A); m.cyl(-1, 1.25, 0, 0.75, 7, rose, { r2: 0.35, n: 4 }); m.cyl(-1, 8.25, 0, 0.5, 0.9, gold, { r2: 0.02, n: 4, k: G });
      for (const x of [-5.6, 2.4]) for (const z of [-0.45, 0.45]) m.cyl(x, 1.25, z, 0.36, 1.9, gold, { r2: 0.04, n: 7, k: G });
      // The starting gates, and the box of the emperor.
      m.box(-9.6, 0, 0, 3.4, 5.6, 16.6, rose, B, tone(r, 0.1)); for (let i = 0; i < 5; i++) m.win(-7.9, 0.2, -6.4 + i * 3.2, 1, 2, 3.8, dark, 0); m.gable(-9.6, 5.6, 0, 4.4, 1.8, 17.4, r, "z");
      m.box(1, 5, -8.8, 5, 3.4, 2, cream, P); m.hip(1, 8.4, -8.8, 6, 1.6, 3, r);
    },
    gates(m, r, v) {
      floor(m, 22, 13); m.box(0, 5, -1, 20, 3, 4.6, rose, B, tone(r, 0.1)); m.gable(0, 8, -1, 21, 2.4, 5.6, r, "x");
      for (let i = 0; i <= 5; i++) m.box(-10 + i * 4, 0.3, -1, 1.2, 4.7, 4.6, marble, A);
      // Two leaves in each opening, shut across it or standing out from it.
      for (let i = 0; i < 5; i++) for (const s of [-1, 1]) { const x = -8 + i * 4; if (v) m.box(x + s * 0.7, 0.3, 1, 1.35, 4.2, 0.18, wood); else m.box(x + s * 1.35, 0.3, 2.3, 0.18, 4.2, 1.3, wood); }
      if (!v) for (const i of [0, 3]) chariot(m, -8 + i * 4, 4.4, i ? green : blue);
      for (const x of [-10, 10]) pole(m, x, -1, 5, x < 0 ? blue : green, 2, 8);
    },
    victor(m) {
      const y = steps(m, 11, 9, 3); m.box(0, y, 0, 5.4, 5.6, 4.4, marble, 0); m.box(0, y + 5.6, 0, 6.2, 0.6, 5.2, marble); m.box(0, y - 0.1, 0, 6, 0.6, 5, marble);
      for (const [z, f] of [[2.2, 0], [-2.2, 2]]) { m.win(0, y + 1, z, f, 3.6, 3.8, tone(marble, -0.18), 0, 0.05); m.box(0, y + 2, z + (f ? -0.12 : 0.12), 2, 0.7, 0.16, tone(marble, -0.3)); }
      m.at(0, y + 6.2, 0, 0, () => { for (const z of [-1.5, -0.5, 0.5, 1.5]) horse(m, 0.9, z, 0, BRONZE); m.box(-1.3, 0.9, 0, 1.6, 1.4, 1.8, BRONZE); m.cyl(-1.3, 2.2, 0, 0.45, 1.8, BRONZE, { r2: 0.3, n: 8 }); m.dome(-1.3, 4.2, 0, 0.34, 0.45, BRONZE, { n: 8, rings: 2, ribs: false }); m.box(-0.9, 3.7, 0.8, 0.2, 1.9, 0.2, BRONZE); m.cyl(-0.9, 5.6, 0.8, 0.5, 0.14, gold, { n: 10, k: G }); });
    },
    factions(m, r, v) {
      floor(m, 19, 13); for (let i = 0; i < 4; i++) m.box(0, 0.3, 2.2 - i * 1.7, 17, 1.1 + i * 1.1, 1.7, i % 2 ? marble : stone, A, marble);
      m.box(0, 0.3, -5, 17.6, 9.4, 1.2, rose, B); for (const x of [-8.4, 0, 8.4]) m.col(x, 4.7, -2, 5, 0.4); m.box(0, 9.7, -3.6, 18.6, 0.5, 4.6, marble); m.gable(0, 10.2, -3.6, 19.6, 2.4, 5.6, r, "x");
      // v is the weight of the second version, in tenths: its cloth is as long.
      const b = v ? 2 + (4.6 * Math.min(9, v)) / 10 : 0; cloth(m, -4.4, 9.4, -4.2, 6, v ? 7.6 - b : 6.4, blue); if (v) cloth(m, 4.4, 9.4, -4.2, 6, b, green);
      for (let i = 0; i < 9; i++) person(m, -7 + i * 1.75, 0.6 - (i % 3) * 1.7, v && i > 4 ? green : blue, 2.5 + (i % 3) * 1.1);
    },
    stable(m, r) {
      floor(m, 21, 14, soil, 0); hall(m, 0, -3.4, 20, 6, 1, { high: 4.6, roof: r, up: 2.6 });
      for (let i = 0; i < 6; i++) { const x = -8.2 + i * 3.3; m.win(x, 0.3, -0.4, 0, 2.3, 3.4, dark, 0); if (i % 2 === 0) horse(m, x, 1.6, 3, [0x8a5a33, 0x4a3426, 0xd8d0c0][(i / 2) % 3]); }
      // The harness on its rail, and a chariot without its team.
      m.box(0, 1.9, 5.6, 14, 0.2, 0.2, wood); for (const x of [-7, 0, 7]) m.box(x, 0, 5.6, 0.25, 2.1, 0.25, wood); for (let i = 0; i < 8; i++) m.cyl(-6 + i * 1.7, 1.1, 5.6, 0.45, 0.12, i % 3 ? wood : gold, { n: 8 }); m.box(9, 0, 4.4, 1.6, 1.2, 1.6, 0xd9b95c);
    },
    annex(m, r) {
      m.box(-3, 0, -3, 8, 8, 9, cream, P, tone(r, 0.1)); m.row(-3, 4.8, 1.5, 0, 2, 3, 1.2, 2); m.hip(-3, 8, -3, 9, 2.6, 10, r);
      // What is leaned against it is the resource: lower, of timber, with a bench.
      for (const x of [2, 8]) for (const z of [-5, 4]) m.box(x, 0, z, 0.4, x < 5 ? 5.6 : 3.4, 0.4, wood); m.quad([1, 6, -6], [1, 6, 5], [9, 3.4, 5], [9, 3.4, -6], [0.31, 0.95, 0], r, T);
      m.box(5, 0.9, 0, 5, 0.25, 1.6, wood); for (const x of [3, 7]) m.box(x, 0, 0, 0.3, 0.9, 1.3, wood); m.box(4.2, 1.15, 0, 0.5, 0.5, 0.5, dark); crate(m, 6.6, 3); jar(m, 3.4, 3.2, 0.9);
    },
    firewatch(m, r) {
      floor(m, 20, 15); hall(m, -3, -3, 12, 8, 1, { high: 5, roof: r, col: stone, k: A }); door(m, -5, 1, 3, 3.8); tower(m, 7, -3, 5.4, 12, { col: rose, roof: r }); m.cyl(7, 8.6, 0.2, 0.6, 1, gold, { r2: 0.35, n: 8, k: G });
      // Ladders, hooks and buckets: what the watch ran with.
      m.at(-0.6, 0, 1.4, 0, () => { for (const x of [-0.5, 0.5]) m.box(x, 0, 0, 0.18, 6, 0.18, wood); for (let i = 1; i < 8; i++) m.box(0, i * 0.75, 0, 1, 0.12, 0.12, wood); }); for (const x of [1.6, 2.4]) { m.box(x, 0, 1.4, 0.14, 5.4, 0.14, wood); m.box(x + 0.25, 5.2, 1.4, 0.6, 0.16, 0.14, dark); }
      for (let i = 0; i < 7; i++) m.cyl(-8 + i * 1.3, 0.3, 4.6, 0.36, 0.8, i % 2 ? wood : lead, { r2: 0.46, n: 8, top: water, kt: SEA }); person(m, 3.6, 4.6, red); person(m, 5, 5.2, red); m.box(8, 0.3, 4.6, 3, 1, 2, stone, A, water, SEA);
    },
    embolos(m, r) {
      floor(m, 23, 15); m.box(0, 0.3, -3.4, 22, 5, 6, brick, B); m.box(0, 5.3, -3.4, 22, 4.6, 6, cream, P, tone(r, 0.1)); m.row(0, 6.4, -0.4, 0, 7, 3, 1.3, 2.4);
      for (let i = 0; i < 5; i++) { const x = -8.8 + i * 4.4; m.win(x, 0.3, -0.4, 0, 3.4, 4, dark, 0); m.box(x, 0.3, 0.3, 3, 1, 0.9, wood); m.quad([x - 1.7, 4.1, -0.3], [x + 1.7, 4.1, -0.3], [x + 1.7, 3.3, 1.5], [x - 1.7, 3.3, 1.5], [0, 0.9, 0.42], [red, blue, green, purple, gold][i]); }
      // The covered walk in front, two storeys of columns.
      for (let i = 0; i <= 5; i++) { m.col(-11 + i * 4.4, 0.3, 4.6, 5, 0.5); m.col(-11 + i * 4.4, 5.8, 4.6, 3.8, 0.4); } m.box(0, 5.3, 2.4, 23, 0.5, 5.4, marble, A); m.box(0, 9.6, 2.4, 23, 0.5, 5.4, marble); m.quad([-11.8, 10.1, 5.4], [11.8, 10.1, 5.4], [11.8, 12.6, -0.6], [-11.8, 12.6, -0.6], [0, 0.92, 0.38], r, T); m.quad([-11.8, 9.9, -6.8], [11.8, 9.9, -6.8], [11.8, 12.6, -0.6], [-11.8, 12.6, -0.6], [0, 0.92, -0.38], r, T);
      person(m, -4, 6.3, blue); person(m, 3, 6.2, purple);
    },
    automaton(m, r) {
      // A basilica with its front wall left open, so that the throne is seen.
      steps(m, 22, 20, 2); for (const s of [-1, 1]) { m.box(s * 7.4, 0.9, -1, 4, 6.4, 16, rose, B); m.quad([s * 10, 7.3, -9.4], [s * 10, 7.3, 7.4], [s * 5, 9, 7.4], [s * 5, 9, -9.4], [s * 0.32, 0.95, 0], r, T); m.box(s * 5, 0.9, -1, 1, 11.4, 16, rose, B); m.row(s * 9.4, 2.6, -1, s > 0 ? 1 : 3, 4, 3.6, 1.4, 2.6); }
      m.box(0, 0.9, -8.6, 10, 11.4, 1, rose, B); m.gable(0, 12.3, -1, 11.6, 3.6, 17, r, "z"); m.arch(0, 0.9, 7, 11, 11.4, 1, 8, 9.6, marble);
      m.box(0, 0.9, -5, 6, 1.6, 4, porphyry); m.box(0, 2.5, -6, 2.6, 4, 0.8, gold, G); m.box(0, 2.5, -5, 2.4, 1, 1.8, gold, G);
      for (const s of [-1, 1]) { m.box(s * 2.4, 0.9, -1.6, 1, 1.1, 2.4, gold, G); m.dome(s * 2.4, 1.9, -0.4, 0.75, 0.9, gold, { n: 8, rings: 2, k: G, ribs: false }); }
      m.cyl(3.4, 0.9, 2.6, 0.2, 3.4, gold, { n: 6, k: G }); m.dome(3.4, 3.6, 2.6, 1.9, 2.4, gold, { n: 9, rings: 3, k: G }); for (const [x, y, z] of [[2, 4.4, 3.6], [4.8, 4.8, 3.4], [3.4, 6.1, 2.9]]) m.box(x, y, z, 0.5, 0.4, 0.3, [red, blue, green][(y * 10) % 3 | 0]);
    },
    // ---- compute: the ships ----
    basin(m, r) {
      m.box(0, 0, 0, 23, 0.5, 21, water, SEA, water, SEA); for (const [x, z, w, d] of [[0, -9.8, 23, 1.8], [-10.7, 0, 1.8, 21], [10.7, 0, 1.8, 21], [-7, 9.8, 9, 1.8], [7, 9.8, 9, 1.8]]) m.box(x, 0, z, w, 1.8, d, stone, A, marble, A);
      for (let i = 0; i < 4; i++) { const x = -7.2 + i * 4.8; m.box(x - 2.2, 1.2, -7, 0.6, 4.4, 5.4, rose, B); m.vault(x, 5.2, -7, 5, 2, 5.6, r, "z"); m.win(x, 0.5, -4.25, 0, 3.6, 5, dark, 0); } m.box(9.4, 1.2, -7, 0.6, 4.4, 5.4, rose, B); m.box(0, 1.2, -9.4, 19, 4.4, 0.6, rose, B);
      ship(m, -4.6, 1.6, 3, 7, cream); ship(m, 3.4, 3, 3, 6, 0); for (const x of [-2.4, 2.4]) { m.cyl(x, 0, 9.8, 1.3, 6.4, stone, { n: 10, k: A }); flame(m, x, 6.4, 9.8, 0.7); }
    },
    dromon(m, r, v) {
      m.box(0, 0, 0, 23, 0.4, 13, water, SEA, water, SEA); for (const z of [-5.8, 5.8]) m.box(0, 0, z, 23, 2, 1.6, stone, A, marble, A); for (const x of [-9, -3, 3, 9]) for (const z of [-5.6, 5.6]) m.box(x, 2, z, 0.5, 6, 0.5, wood); m.gable(0, 8, 0, 21, 3.6, 13.4, r, "x", wood);
      // Out on its errand, the slip is empty.
      if (v) { m.box(2, 0.4, 0, 9, 0.4, 0.5, wood); crate(m, -8, -5.6); return; }
      hull(m, 0, 0.6, 0, 15, 4.4, 2.2, porphyry); if (m.fine) for (let i = 0; i < 9; i++) for (const s of [-1, 1]) m.quad([-6.4 + i * 1.6, 2.6, s * 1.8], [-6.2 + i * 1.6, 2.6, s * 1.8], [-6.2 + i * 1.6, 0.9, s * 4.4], [-6.4 + i * 1.6, 0.9, s * 4.4], [0.1, 0.8, s * 0.6], wood); m.box(-7.6, 3.2, 0, 3, 2, 2.6, red); m.hip(-7.6, 5.2, 0, 3.6, 1.2, 3.2, gold);
    },
    voyage(m, r, v) {
      m.box(0, 0, 0, 15, 0.35, 10, water, SEA, water, SEA); m.box(0, 0, -4.6, 15, 1.4, 1.6, stone, A, marble, A); 
      // Under sail, home with the sail down, or with her back broken.
      if (v === 2) { m.at(-2.6, 0, 0.8, 0, () => hull(m, 0, 0.1, 0, 6, 3, 1.2, tone(wood, -0.3))); m.at(3, 0, 1.4, 1, () => hull(m, 0, 0, 0, 5, 2.6, 1, tone(wood, -0.3))); m.quad([-1, 0.6, 0.2], [-0.6, 0.6, 0.2], [2.6, 5.4, 1.4], [2.2, 5.4, 1.4], [0, 0, 1], wood); return; }
      hull(m, 0, 0.4, 0.6, 11, 3, 1.5, wood); if (v) { m.box(0.4, 1, 0.6, 0.3, 6, 0.3, wood); m.box(0.4, 5.4, 0.6, 4.4, 0.6, 0.6, cream); } else sail(m, 0.4, 1, 0.6, 4, 4.6, r); for (const x of [-5, 5]) { m.cyl(x, 1.4, -4.6, 0.3, 1.1, dark, { n: 6 }); m.quad([x - 0.1, 2.2, -4.4], [x + 0.1, 2.2, -4.4], [x * 0.9 + 0.1, 2, -0.6], [x * 0.9 - 0.1, 2, -0.6], [0, 1, 0], trunk); }
    },
    hull(m, r, v) {
      // The one that carries traffic is afloat, under sail.
      if (v) { m.box(0, 0, 0, 19, 0.35, 12, water, SEA, water, SEA); m.box(0, 0, -5.4, 19, 1.2, 1.4, stone, A, marble, A); hull(m, 0, 0.4, 0.6, 13, 4.4, 2.4, tone(wood, -0.1)); sail(m, 0, 1.8, 0.6, 5.4, 6, r); return; }
      floor(m, 18, 10, soil, 0); hull(m, 0, 2, 0, 13, 4.4, 2.4, tone(wood, 0.25)); for (let i = 0; i < 5; i++) { const x = -5 + i * 2.5; m.box(x, 0.3, 0, 0.5, 1.8, 3.4, wood); for (const s of [-1, 1]) m.box(x, 0.3, s * 2.6, 0.35, 3.4, 0.35, wood); }
      if (m.fine) for (let i = 0; i < 7; i++) m.box(-4.4 + i * 1.5, 3, 0, 0.3, 2.4, 3.6, tone(wood, 0.35)); m.box(-6.8, 0.3, 3.6, 0.3, 5.4, 0.3, wood); m.box(-4.8, 5.4, 3.6, 4.4, 0.25, 0.25, wood);
      for (let i = 0; i < 4; i++) m.box(6, 0.3 + i * 0.3, -3.6, 4.4, 0.28, 1.2 - i * 0.2, tone(wood, 0.3));
    },
    lodge(m, r) {
      floor(m, 22, 17, soil, 0); shed(m, -4.6, -2.6, 12, 5, 9, r); m.box(-4.6, 0.3, -2.6, 8, 0.12, 6, cream); for (const [x, z, w, d] of [[-4.6, -4.6, 6, 0.14], [-4.6, -0.6, 6, 0.14], [-7.6, -2.6, 0.14, 4], [-1.6, -2.6, 0.14, 4]]) m.box(x, 0.42, z, w, 0.04, d, blue); m.cyl(-4.6, 0.42, -2.6, 1.3, 0.05, blue, { n: 14 });
      // The model of the church that is to be built, on its table.
      m.at(4.4, 0, -4, 0, () => { m.box(0, 0, 0, 4, 1.6, 4, wood); m.box(0, 1.6, 0, 2.8, 1.4, 2.8, marble); m.dome(0, 3, 0, 1.3, 1.1, r, { n: 12, rings: 3 }); m.cross(0, 4.1, 0, 0.4); });
      m.box(8, 0, 3, 0.5, 10, 0.5, wood); m.box(5.4, 9.8, 3, 7, 0.4, 0.4, wood); m.box(2.4, 4.6, 3, 0.12, 5.2, 0.12, trunk); m.box(2.4, 3, 3, 1.8, 1.6, 1.8, marble, A); for (let i = 0; i < 3; i++) m.box(-3 + i * 2.2, 0.3, 5.8, 1.9, 1.2, 1.4, marble, A); person(m, -8.6, 3.6, blue); person(m, 0.6, 1.8, cream);
    },
    // ---- in a cluster ----
    choir(m, r) {
      m.box(0, 0, 0, 14, 0.6, 12, stone, A, stone, A); m.box(0, 0.6, -0.6, 10, 5.4, 8, rose, B); m.gable(0, 6, -0.6, 11.2, 3, 9.2, r, "x"); m.cyl(5, 0.6, -0.6, 2.4, 4.6, rose, { n: 12, a0: -1.57, a1: 1.57, k: B, cap: false }); m.dome(5, 5.2, -0.6, 2.6, 2, r, { n: 12, a0: -1.57, a1: 1.57 }); m.cross(-5, 9, -0.6, 0.8);
      m.row(-1.6, 2, 3.4, 0, 3, 2.6, 1.1, 2.6); for (let i = 0; i < 5; i++) { m.box(-5 + i * 2, 0.6, 4.7, 1.2, 1.9, 0.9, wood); person(m, -5 + i * 2, 4.9, dark, 0.9); }
    },
    porter(m, r) {
      floor(m, 17, 13); m.box(-5.4, 0.3, 0, 5, 6, 7, stone, B, tone(r, 0.1)); m.hip(-5.4, 6.3, 0, 6, 2, 8, r); door(m, -5.4, 3.5, 1.8, 3.2); m.arch(1.6, 0.3, 0, 9, 8, 3, 4, 6, stone); m.gable(1.6, 8.3, 0, 10, 1.8, 4, r, "x");
      // The bell that calls the brother who is wanted.
      m.arch(1.6, 10, 0, 3, 3, 1, 1.6, 2.4, stone); m.cyl(1.6, 10.8, 0, 0.6, 1, gold, { r2: 0.3, n: 9, k: G }); m.cross(1.6, 13, 0, 0.6); person(m, 1.6, 3, dark); m.box(1.6, 0.3, 4.4, 3.4, 0.05, 4, marble, A);
    },
    metochion(m, r) {
      for (const [x, z, w, d] of [[0, -8.6, 19, 0.8], [-9.2, 0, 0.8, 18], [9.2, 0, 0.8, 18]]) m.box(x, 0, z, w, 3.2, d, stone, B, marble); m.arch(0, 0, 8.6, 19, 3.4, 0.8, 3, 3, stone); floor(m, 18, 17, soil, 0, 0.2);
      m.box(-3, 0.2, -3, 8, 6, 7, rose, B, tone(r, 0.1)); domed(m, -3, 6.2, -3, 2.4, 2.8, r, { n: 6, cross: 1 }); m.row(-3, 1.8, 0.5, 0, 2, 3, 1.2, 2.8); hall(m, 5.6, -2, 5, 11, 1, { high: 3.6, roof: r, along: "z", col: cream, k: P }); pole(m, 6.4, 7.4, 8, purple, 3); cypressAt(m, -6.4, 5, 0.8);
    },
    diakonia(m, r) {
      floor(m, 17, 13); hall(m, -2.4, -2.4, 11, 7, 1, { high: 4.4, roof: r, col: cream, k: P }); m.cyl(5.4, 0.3, -1, 3, 1.4, brick, { n: 14, k: B }); m.dome(5.4, 1.7, -1, 2.9, 2.6, brick, { n: 14, k: B, ribs: false }); m.win(5.4, 1, 1.9, 0, 1.4, 1.4, lit, W, 0.2); chimney(m, 5.4, -3, 2.4, 4.4);
      m.box(-2.6, 0.3, 3.2, 7, 1, 1.4, wood); for (let i = 0; i < 7; i++) m.dome(-5.4 + i * 0.95, 1.3, 3.2, 0.4, 0.34, 0xc98a45, { n: 7, rings: 2, ribs: false }); person(m, 2.6, 3.4, cream);
    },
    // ---- data ----
    bay(m, r, v) {
      floor(m, 14, 15); for (const s of [-1, 1]) m.box(s * 5.2, 0.3, -0.6, 1.6, 6, 12, brick, B); m.box(0, 0.3, -6.2, 12, 6, 0.8, brick, B); m.vault(0, 6.3, -0.6, 12.4, 4, 12.4, r, "z", brick); m.box(0, 5.6, 5.2, 9, 0.8, 0.8, marble);
      // Its door stands open for a container that anybody may read.
      if (v) { for (const s of [-1, 1]) m.box(s * 4.1, 0.3, 6.8, 0.25, 5.2, 2.6, wood); for (let i = 0; i < 6; i++) m.dome(-2.4 + (i % 3) * 2.2, 0.3 + (i > 2 ? 1.4 : 0), 1.6 - (i > 2 ? 1.2 : 0), 1, 1.6, SAND, { n: 7, rings: 2, ribs: false }); }
      else { for (const s of [-1, 1]) m.box(s * 2.2, 0.3, 5.3, 4.3, 5.2, 0.3, wood); m.box(0, 2.6, 5.6, 7, 0.45, 0.3, dark); }
    },
    clerk(m, r) {
      floor(m, 12, 10); for (const x of [-4.6, 4.6]) for (const z of [-3.6, 3.6]) m.box(x, 0.3, z, 0.35, z < 0 ? 5.6 : 4.4, 0.35, wood); m.quad([-5.4, 5.9, -4.4], [5.4, 5.9, -4.4], [5.4, 4.6, 4.6], [-5.4, 4.6, 4.6], [0, 0.99, 0.14], r, 0); m.quad([-5.4, 4.6, 4.6], [5.4, 4.6, 4.6], [5.4, 3.9, 4.6], [-5.4, 3.9, 4.6], [0, 0, 1], gold);
      m.box(0, 0.3, 1, 5, 1.1, 1.8, wood); m.box(-1, 1.4, 1, 1.4, 0.16, 1, cream); jar(m, 1.6, 1, 0.28); person(m, 0, -0.6, blue, 0.3); m.box(-3, 0.3, -2.8, 2.4, 3.4, 0.9, wood); for (let i = 0; i < 3; i++) scroll(m, -3, 0.9 + i, -2.2, 1.6); 
    },
    register(m, r) {
      steps(m, 21, 17, 1); m.box(0, 0.45, -2.6, 19, 9.6, 10, cream, P, tone(r, 0.1)); m.gable(0, 10, -2.6, 20.6, 3.4, 11.4, r, "x", cream);
      // Tall shelves of bound registers in every arch of the front.
      for (let i = 0; i < 5; i++) { const x = -7.6 + i * 3.8; m.win(x, 0.5, 2.4, 0, 3, 8, dark, 0); if (m.fine) for (let s = 0; s < 4; s++) { m.box(x, 0.9 + s * 1.6, 2.6, 2.7, 0.14, 0.5, wood); for (let b = 0; b < 5; b++) m.box(x - 1 + b * 0.5, 1.04 + s * 1.6, 2.6, 0.38, 1 + ((b * 7 + s * 3 + i) % 3) * 0.12, 0.4, [porphyry, blue, green, brick, gold][(b + s + i) % 5]); } }
      for (let i = 0; i <= 5; i++) m.col(-9.5 + i * 3.8, 0.45, 4.6, 8.6, 0.5); m.box(0, 9, 3.8, 20, 0.9, 3, marble, A); m.quad([-10.4, 9.9, 5.4], [10.4, 9.9, 5.4], [10.4, 11.2, 2.2], [-10.4, 11.2, 2.2], [0, 0.92, 0.38], r, T); m.box(0, 0.45, 6.4, 2.6, 1.2, 1.4, marble); m.box(0, 1.65, 6.4, 1.8, 0.3, 1.1, porphyry);
    },
    genikon(m, r) {
      steps(m, 22, 21, 2); const h = hall(m, 0, -6, 21, 8, 3, { y: 0.9, high: 4.2, roof: r, col: stone, k: A }); for (const s of [-1, 1]) hall(m, s * 7.8, 2.6, 5.4, 9.4, 2, { y: 0.9, high: 4.2, roof: r, along: "z", col: stone, k: A });
      m.box(0, 0.9, -1.4, 7, 15, 2, porphyry); m.gable(0, 15.9, -1.4, 8.4, 2.4, 3.4, r, "x"); m.win(0, 0.9, -0.4, 0, 3, 5.4, gold, G); m.at(0, 9.6, -0.3, 0, () => coin(m, 0, 1.8, 0.1, 1.8)); m.cross(0, h + 2.4, -6, 1.2);
      m.box(0, 0.9, 4, 5, 1.3, 2, marble); for (const x of [-1.4, 0, 1.4]) coin(m, x, 2.7, 4, 0.5); person(m, -2.6, 6.4, purple, 0.9); person(m, 2.4, 6.8, blue, 0.9);
    },
    chartophylakion(m, r) {
      steps(m, 20, 17, 2); m.box(0, 0.9, -1.6, 13, 11, 11, rose, B, tone(r, 0.1)); m.hip(0, 11.9, -1.6, 14.4, 3, 12.4, r); m.cross(0, 14.8, -1.6, 0.9); m.at(0, 0.9, 3.8, 0, () => porch(m, 0, 0.8, 13, 4.6, 4, r, 4)); m.row(0, 7.4, 3.9, 0, 4, 3, 1.4, 2.8); m.row(6.5, 7.4, -1.6, 1, 3, 3, 1.4, 2.8);
      // Chests, each full of single documents.
      for (const [x, z] of [[-8.4, 3], [-8.4, -1.6], [8.4, 3], [8.4, -1.6]]) { m.box(x, 0.9, z, 2.6, 1.8, 2, wood); for (const s of [-0.5, 0, 0.5]) m.box(x + s, 2.5, z, 0.36, 0.9, 0.36, cream); m.box(x, 1.6, z + 1.05, 0.5, 0.6, 0.1, gold, G); }
    },
    nymphaeum(m, r, v) {
      steps(m, 21, 17, 2); m.cyl(0, 0.9, -3, 9, 9, marble, { n: 26, a0: Math.PI, a1: TAU, k: A, cap: false }); m.cyl(0, 0.9, -3, 7.6, 9, cream, { n: 26, a0: Math.PI, a1: TAU, cap: false });
      m.dome(0, 9.9, -3, 9.4, 5.4, r, { n: 26, a0: Math.PI, a1: TAU }); for (const s of [-1, 1]) m.box(s * 8.4, 0.9, -2.4, 1.8, 9.6, 1.8, marble, A); m.arch(0, 9, -2.6, 18.6, 7.4, 1, 15.2, 6.9, marble);
      if (m.fine) for (let i = 0; i < 5; i++) { const a = Math.PI * (1.18 + i * 0.16), x = Math.cos(a) * 7.3, z = -3 + Math.sin(a) * 7.3; m.col(x, 0.9, z, 7, 0.4); if (!v) m.cyl(x * 0.8, 1.6, -3 + (z + 3) * 0.8, 0.18, 2.6, tone(water, 0.45), { n: 5, k: SEA }); }
      // The basin is dry when nothing runs behind the resource.
      m.box(0, 0.9, 1, 17, 1.5, 9, marble, A, v ? tone(stone, -0.15) : water, v ? 0 : SEA); m.box(0, 0.9, 5.6, 18, 1.8, 0.7, marble, A); m.box(0, 2.4, -1, 2, 2.4, 2, porphyry); if (!v) for (const s of [-0.6, 0.6]) m.cyl(s, 4.8, -1, 0.14, 1.8, tone(water, 0.5), { r2: 0.05, n: 5, k: SEA }); person(m, 6.4, 6.9, blue, 0.5); jar(m, 4.6, 6.9, 0.6);
    },
    iconshop(m, r) {
      floor(m, 21, 15); hall(m, 0, -3.4, 19, 8, 1, { high: 5, roof: r, col: cream, k: P }); m.box(0, 0.3, 1.3, 14, 4.6, 0.3, dark);
      // One model on the left, larger, and the copies made after it.
      const icon = (x, y, z, w, hex) => { const h = w * 1.35; m.box(x, y, z, w, h, 0.25, gold, G); m.box(x, y + h * 0.08, z + 0.16, w * 0.6, h * 0.5, 0.06, hex); m.cyl(x, y + h * 0.62, z + 0.2, w * 0.17, 0.08, skin, { n: 9 }); m.box(x, y + h * 0.58, z + 0.17, w * 0.34, w * 0.34, 0.05, skin); };
      icon(-6.6, 0.9, 4.6, 3.4, blue); for (const s of [-1, 1]) m.box(-6.6 + s * 1.3, 0.3, 4.2, 0.2, 4.4, 0.2, wood); for (let i = 0; i < 4; i++) { icon(-1.4 + i * 2.9, 1, 4, 1.9, blue); for (const s of [-1, 1]) m.box(-1.4 + i * 2.9 + s * 0.7, 0.3, 3.7, 0.16, 2.8, 0.16, wood); } person(m, -3.8, 6, red); m.box(-3.2, 0.3, 6.6, 0.9, 1, 0.9, wood);
    },
    horologion(m, r) {
      steps(m, 15, 12, 2); m.box(0, 0.9, -1.4, 11, 10, 7, marble, A, tone(r, 0.1)); m.gable(0, 10.9, -1.4, 12.4, 3, 8.4, r, "x", marble);
      // The twelve doors of the hours, under the dial.
      for (let j = 0; j < 2; j++) for (let i = 0; i < 6; i++) m.win(-4 + i * 1.6, 1.8 + j * 2, 2.1, 0, 1, 1.6, j * 6 + i === 4 ? lit : porphyry, j * 6 + i === 4 ? W : 0); m.at(0, 8.3, 2.2, 0, () => { coin(m, 0, 0, 0.1, 2.1, cream); m.box(0, 0.6, 0.45, 0.2, 1.4, 0.12, dark); m.box(0.5, 0, 0.45, 1.1, 0.2, 0.12, dark); });
      m.box(0, 0.9, 4, 1.6, 1.2, 1.2, marble); m.quad([-0.6, 2.1, 4.4], [0.6, 2.1, 4.4], [0.6, 3.1, 3.7], [-0.6, 3.1, 3.7], [0, 0.57, 0.82], gold, G);
    },
    // ---- records and watch ----
    notary(m, r) {
      floor(m, 11, 10); m.box(0, 0.3, -2, 8, 5, 5, cream, P, tone(r, 0.1)); m.hip(0, 5.3, -2, 9, 2.2, 6, r); m.win(0, 1.4, 0.5, 0, 5, 3.4, dark, 0); m.box(0, 1.2, 0.9, 5.8, 0.3, 1.2, wood); m.quad([-3.4, 5, 0.6], [3.4, 5, 0.6], [3.4, 4.1, 2.8], [-3.4, 4.1, 2.8], [0, 0.93, 0.36], purple); person(m, -0.6, 2.4, blue); scroll(m, 1.2, 1.5, 1, 1.2); m.box(3.4, 0.3, 3, 0.2, 3.4, 0.2, wood); m.box(3.4, 3, 3.1, 1.6, 1.1, 0.12, gold, G);
    },
    vigla(m, r) {
      floor(m, 21, 16); hall(m, -2, -3.4, 16, 9, 2, { high: 4, roof: r, col: rose, flat: true }); crown(m, -2, 8.5, -3.4, 16.6, 9.6, stone); m.hip(-2, 8.6, -3.4, 13, 2.4, 6.6, r); door(m, -2, 1.1, 3, 4.4);
      for (let i = 0; i < 6; i++) { if (i === 2 || i === 3) continue; m.at(-8.2 + i * 2.5, 2.6, 1.3, 0, () => { coin(m, 0, 0.8, 0, 0.95, i % 2 ? blue : red); }); m.box(-7 + i * 2.5, 0, 1.6, 0.14, 5, 0.14, wood); }
      // The bell on its frame: this is who is woken.
      for (const s of [-1, 1]) m.box(8.4 + s * 1.5, 0.3, 1, 0.4, 7, 0.4, wood); m.box(8.4, 7.1, 1, 3.8, 0.4, 0.5, wood); m.cyl(8.4, 4.6, 1, 1.2, 1.6, gold, { r2: 0.7, n: 12, k: G }); m.dome(8.4, 6.2, 1, 0.7, 0.6, gold, { n: 10, rings: 2, k: G, ribs: false }); person(m, 6, 4.4, red); person(m, -4.8, 4.6, blue);
    },
    annona(m, r) {
      floor(m, 17, 14); hall(m, 0, -3.6, 14, 6, 1, { high: 4.6, roof: r, col: cream, k: P }); m.box(0, 0.3, 3, 1.6, 0.8, 1.6, marble); m.box(0, 1.1, 3, 0.4, 7.4, 0.4, wood); m.box(0, 8.1, 3, 10, 0.4, 0.4, gold, G);
      // The great balance: sacks on one side, weights on the other.
      for (const [x, y] of [[-4.6, 2.2], [4.6, 3.2]]) { for (const s of [-1, 1]) m.quad([x + s * 1.5, y + 0.3, 3], [x + s * 1.3, y + 0.3, 3], [x + 0.05 * s, 8.1, 3], [x - 0.05 * s, 8.1, 3], [0, 0, 1], trunk); m.cyl(x, y, 3, 1.4, 0.4, gold, { r2: 1.8, n: 12, k: G }); } for (const [x, z] of [[-5.2, 3], [-4, 3.2], [-4.6, 2.4]]) m.dome(x, 2.6, z, 0.8, 1.3, SAND, { n: 7, rings: 2, ribs: false }); m.box(4.6, 3.6, 3, 1, 1, 1, dark); m.dome(0, 8.5, 3, 0.4, 0.6, gold, { n: 7, rings: 2, k: G });
    },
    // ---- identity and rules ----
    treasury(m, r) {
      // The skeuophylakion as it stands: a rotunda, two storeys of banded stone
      // and brick and a third of plain brick, under a low dome.
      m.cyl(0, 0, 0, 8.6, 0.8, stone, { n: 26, k: A, kt: A }); m.cyl(0, 0.8, 0, 7.4, 10, rose, { n: 26, k: B, cap: false }); m.cyl(0, 5.6, 0, 7.6, 0.4, marble, { n: 26 }); m.cyl(0, 10.8, 0, 7.6, 0.4, marble, { n: 26 }); m.cyl(0, 11.2, 0, 7.2, 3.6, brick, { n: 26, k: B, cap: false }); m.cyl(0, 14.8, 0, 7.7, 0.4, marble, { n: 26 }); m.dome(0, 15.1, 0, 7.6, 3.6, r, { n: 26 }); m.cross(0, 18.6, 0, 1);
      if (m.fine) for (let j = 0; j < 2; j++) for (let i = 0; i < 12; i++) { const a = (i / 12) * TAU + 0.26, c = Math.cos(a), s = Math.sin(a), R = 7.52, w = 0.75, y = 1.8 + j * 5, q = (u, h) => [c * R - s * u, y + h, s * R + c * u]; m.quad(q(-w, 0), q(w, 0), q(w, 2.8), q(-w, 2.8), [c, 0, s], (i + j) % 3 ? tone(brick, -0.12) : lit, (i + j) % 3 ? B : W); }
      m.box(0, 0, 7.6, 4, 4.4, 2, stone, A); m.gable(0, 4.4, 7.7, 5, 1.6, 3, r, "z"); m.win(0, 0.2, 8.6, 0, 2.2, 3.4, gold, G); for (const x of [-3, 3]) person(m, x, 9.6, blue);
    },
    boulloterion(m) {
      floor(m, 12, 9, marble); m.box(0, 0.3, 0, 8, 1.4, 5, stone, A); m.at(0, 1.7, 0, 0, () => { m.box(0, 0, 0, 3, 2, 3, wood); });
      // Two arms on one pin, and between their jaws the seal.
      for (const s of [-1, 1]) { const y0 = 5 + s * 1.05, y1 = 5 - s * 1.2 + (s > 0 ? 3 : 0); m.box(-2.6, 5 + s * 0.95, 0, 1.8, 1.1, 1.8, dark); m.quad([-2, y0 - 0.3, 0.5], [-2, y0 + 0.3, 0.5], [5, y1 + 0.5, 0.5], [5, y1, 0.5], [0, 0, 1], dark); m.quad([-2, y0 - 0.3, -0.5], [-2, y0 + 0.3, -0.5], [5, y1 + 0.5, -0.5], [5, y1, -0.5], [0, 0, -1], dark); m.quad([-2, y0 + 0.3, -0.5], [-2, y0 + 0.3, 0.5], [5, y1 + 0.5, 0.5], [5, y1 + 0.5, -0.5], [0, 1, 0], tone(dark, 0.2)); }
      m.box(0, 3.7, 0, 0.8, 1, 0.8, wood); m.cyl(-2.6, 4.75, 0, 1, 0.5, gold, { n: 14, k: G }); m.cyl(0.4, 4.4, 0, 0.5, 1.4, gold, { n: 9, k: G }); m.box(5, 6.8, 0, 1.4, 0.9, 1.4, gold, G); for (const x of [-4.4, -3.2]) m.at(x, 0.3, 3.6, 0, () => coin(m, 0, 0.7, 0, 0.7, lead));
    },
    vestiarion(m, r) {
      floor(m, 17, 13, marble); hall(m, 0, -3.4, 15, 6, 1, { high: 5.2, roof: r, col: rose }); m.box(0, 0.3, 0.2, 12, 4.8, 0.4, dark);
      // A robe on its stand: the arms held out, the sleeves hanging, the gold loros.
      const robe = (x, z, hex) => { m.box(x, 0.3, z, 0.24, 5, 0.24, wood); m.box(x, 4.1, z, 3.4, 0.2, 0.24, wood); m.cyl(x, 0.5, z, 1.25, 3.7, hex, { r2: 0.7, n: 9 }); for (const s of [-1, 1]) { m.box(x + s * 1.15, 3.6, z, 1.1, 0.8, 0.8, hex); m.box(x + s * 1.6, 2.1, z, 0.5, 1.7, 0.9, hex); m.box(x + s * 1.6, 2.1, z, 0.54, 0.3, 0.94, gold, G); } m.box(x, 0.8, z + 1, 0.55, 3.3, 0.16, gold, G); m.cyl(x, 0.5, z, 1.3, 0.35, gold, { n: 9, k: G, r2: 1.26 }); };
      robe(-5, 3, purple); robe(0, 3.4, blue); robe(5, 3, red);
    },
    kletorologion(m) {
      m.cyl(0, 0, 0, 5.4, 0.5, marble, { n: 18, k: A }); m.cyl(0, 0.5, 0, 4.4, 0.5, marble, { n: 18, k: A }); m.box(0, 1, -0.6, 1.4, 4.6, 1.4, porphyry); m.quad([-3, 4.8, 1.6], [3, 4.8, 1.6], [3, 8.2, -1.2], [-3, 8.2, -1.2], [0, 0.64, 0.77], wood); m.quad([-2.7, 5.1, 1.6], [2.7, 5.1, 1.6], [2.7, 8.2, -0.95], [-2.7, 8.2, -0.95], [0, 0.64, 0.77], cream);
      if (m.fine) for (let i = 0; i < 6; i++) { const t = 0.12 + i * 0.14, y = 5.1 + 3.1 * t, z = 1.68 - 2.55 * t; m.quad([-2.2, y, z], [i % 2 ? 1.4 : 2.1, y, z], [i % 2 ? 1.4 : 2.1, y + 0.16, z - 0.12], [-2.2, y + 0.16, z - 0.12], [0, 0.64, 0.77], i ? dark : red); } for (const [y, z] of [[4.7, 1.8], [8.3, -1.2]]) { m.box(0, y, z, 7, 0.5, 0.5, gold, G); } person(m, -3.6, 2, purple, 0.6);
    },
    barbaroi(m, r) {
      steps(m, 21, 17, 1); const h = hall(m, 0, -3, 15, 10, 2, { y: 0.45, high: 4.2, roof: r, col: stone, k: A }); m.at(0, 0.45, 2.6, 0, () => porch(m, 0, 0.8, 9, 4.8, 3.6, r, 3)); m.cross(0, h + 2.8, -3, 0.9);
      // Foreign standards: a dragon, a crescent-less field, a wheel, a bird.
      for (const [i, hex] of [[0, red], [1, green], [2, 0xd9b95c], [3, 0x2f4f7a]]) { const x = -9 + i * 6; pole(m, x, 6.4, 7.6 + (i % 2), hex, 2.4, 0.45); m.box(x + 1.3, 7.4 + (i % 2), 6.5, 0.8, 0.6, 0.08, i % 2 ? gold : cream); } person(m, -4, 7, 0x7a5a3a, 0.45); person(m, 2.4, 7.2, 0x4a6a4a, 0.45); person(m, 0, 5.6, purple, 0.45); m.box(8.4, 0.45, 1.6, 2.4, 1.4, 1.6, wood);
    },
    eparch(m, r) {
      const y = steps(m, 22, 18, 4); m.box(0, y, -3, 16, 9, 9, cream, P, tone(r, 0.1)); for (let i = 0; i < 6; i++) m.col(-7.5 + i * 3, y, 4, 8, 0.6); m.box(0, y + 8, 3.2, 18, 1, 3.4, marble, A); m.gable(0, y + 9, -1, 18.6, 3.6, 13, r, "z", cream);
      for (const x of [-4.6, 0, 4.6]) m.win(x, y, 1.5, 0, 2.6, 5.6, x ? dark : porphyry, 0); m.at(0, y + 9.9, 5.4, 0, () => coin(m, 0, 0.9, 0.2, 0.9));
      // The Book of the Eparch, open before the door.
      m.box(0, y, 6.4, 1.2, 1.6, 1.2, marble); for (const s of [-1, 1]) m.quad([0, y + 1.7, 7], [s * 1.7, y + 2, 7], [s * 1.7, y + 3.2, 5.8], [0, y + 2.9, 5.8], [s * -0.16, 0.7, 0.7], cream); m.box(0, y + 1.6, 6.4, 0.14, 1.3, 0.3, red);
    },
    chain(m) {
      m.box(0, 0, 0, 24, 0.35, 8, water, SEA, water, SEA); for (const s of [-1, 1]) { tower(m, s * 9.4, 0, 5, 11, { k: A }); }
      // Links hang from tower to tower, each turned against the next.
      const n = m.fine ? 13 : 7; for (let i = 0; i < n; i++) { const t = (i + 0.5) / n, x = -6.8 + 13.6 * t, y = 1.6 + 4.6 * (2 * t - 1) ** 2, w = (13.6 / n) * 0.62; if (i % 2) { m.box(x, y, 0, w * 2, 0.26, 0.3, dark); m.box(x, y + 0.7, 0, w * 2, 0.26, 0.3, dark); for (const s of [-1, 1]) m.box(x + s * w, y, 0, 0.26, 0.96, 0.3, dark); } else { m.box(x, y + 0.35, -0.4, w * 2, 0.26, 0.26, dark); m.box(x, y + 0.35, 0.4, w * 2, 0.26, 0.26, dark); for (const s of [-1, 1]) m.box(x + s * w, y + 0.35, 0, 0.26, 0.26, 1, dark); } }
      m.box(0, 0.35, 0, 1.6, 1.6, 0.9, gold, G); m.box(0, 0.8, 0.5, 0.4, 0.7, 0.1, dark);
    },
    // ---- messaging ----
    logothesion(m, r) {
      floor(m, 23, 20); const h = hall(m, 0, -6, 21, 7, 2, { high: 4, roof: r, col: rose }); for (const s of [-1, 1]) hall(m, s * 8.4, 2.4, 4.4, 10, 1, { high: 4, roof: r, along: "z", col: rose }); m.box(0, 0.3, -2, 5, 9.6, 1.6, marble, A); m.gable(0, 9.9, -2, 6.2, 2, 2.8, r, "x"); m.win(0, 0.3, -1.2, 0, 2.6, 5, porphyry, 0);
      m.at(0, 6.4, -1.1, 0, () => coin(m, 0, 1.3, 0.1, 1.3)); m.cross(0, h + 2.4, -6, 0.9); horse(m, -3, 2.4); horse(m, 2.6, 3.6, 2, 0x4a3426); horse(m, -1, 6.4, 0, 0xd8d0c0); person(m, -4.6, 3.4, red); person(m, 4.4, 5.4, red); m.box(0, 0.3, 8.8, 3, 1, 1.2, stone, A, water, SEA);
    },
    station(m, r) {
      floor(m, 16, 13, soil, 0); m.box(-1, 0.3, -3, 12, 4.2, 5, rose, B); m.gable(-1, 4.5, -3, 13.4, 2.6, 6.4, r, "x"); for (const x of [-4.6, -0.8]) m.win(x, 0.3, -0.5, 0, 2.8, 3.4, dark, 0); door(m, 3, -0.5, 1.6, 2.8); horse(m, -4.6, 1.6, 3); horse(m, -0.6, 1.8, 3, 0x4a3426);
      // The post horn's place: a mile column with the road's sign.
      m.cyl(6.4, 0, 3, 0.8, 7, marble, { r2: 0.65, n: 10 }); m.box(6.4, 7, 3, 2, 0.4, 2, marble); m.box(6.4, 7.4, 3, 1.4, 1, 0.3, gold, G); m.box(-5.4, 0.3, 4.6, 3.6, 0.8, 1.2, wood); m.box(3, 0.3, 4.4, 1.6, 1.1, 1.6, 0xd9b95c); person(m, 2, 2.4, red);
    },
    steps(m, r) {
      // The bread steps: up one side in a line, and the tablet of who gets what.
      for (let i = 0; i < 7; i++) m.box(0, i * 0.7, -1.2 - i * 0.55, 21, 0.7, 15 - i * 1.1, i % 2 ? marble : stone, A, marble, A); m.box(0, 4.9, -7, 17, 5, 4, rose, B, tone(r, 0.1)); m.gable(0, 9.9, -7, 18.4, 2.6, 5.4, r, "x"); for (let i = 0; i < 3; i++) m.win(-5 + i * 5, 5.6, -5, 0, 3.2, 3.2, dark, 0); m.box(0, 4.9, -4.2, 13, 1.1, 1, wood); for (let i = 0; i < 9; i++) m.dome(-5.6 + i * 1.4, 6, -4.2, 0.48, 0.42, 0xc98a45, { n: 7, rings: 2, ribs: false });
      m.box(8.6, 0, 6, 0.5, 5.4, 0.5, marble); m.box(8.6, 2.4, 6.1, 2.8, 3, 0.3, BRONZE); if (m.fine) for (let i = 0; i < 5; i++) m.box(8.6, 2.8 + i * 0.5, 6.3, 2 - (i % 2) * 0.5, 0.12, 0.06, gold, G);
      for (let i = 0; i < 7; i++) { const s = Math.max(0, 6 - i); person(m, -3 + i * 0.5, -2.6 + i * 1.35, [blue, red, green, cream, purple, brick, verd][i], Math.min(6, s) * 0.7); }
    },
    outlet(m, r) {
      floor(m, 13, 10); m.box(0, 0.3, -2.6, 9, 8, 2.4, stone, B, marble); m.gable(0, 8.3, -2.6, 10.2, 2, 3.4, r, "x"); m.win(0, 0.3, -1.4, 0, 5, 6.4, tone(marble, -0.08), A); m.dome(0, 4.2, -1.3, 0.8, 0.8, gold, { n: 9, rings: 2, k: G, ribs: false }); m.box(0, 3.9, -0.7, 0.5, 0.4, 1, gold, G); m.cyl(0, 1.6, -0.2, 0.22, 2.4, tone(water, 0.45), { n: 6, k: SEA }); m.box(0, 0.3, 0.6, 7, 1.3, 3.6, marble, A, water, SEA); m.box(0, 0.3, 2.6, 7.6, 1.6, 0.4, marble); jar(m, 4.6, 2.2, 0.7); person(m, 4.4, 0.4, blue);
    },
    signalfire(m, r, v) {
      m.cyl(0, 0, 0, 10, 2.4, tone(stone, -0.18), { r2: 7.8, n: 9, k: A }); m.cyl(0.6, 2.4, -0.4, 7.4, 3, tone(stone, -0.1), { r2: 5, n: 8, k: A }); m.cyl(0, 5.4, 0, 3.4, 7, stone, { r2: 2.9, n: 12, k: B }); m.cyl(0, 12.4, 0, 3.6, 0.6, marble, { n: 12 }); for (let i = 0; i < 6; i++) { const a = i * 1.047; m.box(Math.cos(a) * 3, 13, Math.sin(a) * 3, 0.7, 1.1, 0.7, stone, A); } m.cyl(0, 13, 0, 1.3, 1, dark, { r2: 1.8, n: 9 });
      // It burns while somebody listens, and stands ready when nobody does.
      if (v) for (let i = 0; i < 5; i++) m.box(0, 14 + i * 0.28, 0, i % 2 ? 2.4 : 0.35, 0.28, i % 2 ? 0.35 : 2.4, wood); else flame(m, 0, 13.8, 0, 1.6); m.box(-5.4, 4, 3.4, 3.4, 2.4, 2.6, cream, P); m.hip(-5.4, 6.4, 3.4, 4.2, 1.4, 3.4, r); for (let i = 0; i < 3; i++) m.box(4.8, 3.6 + i * 0.4, 3, 2.6 - i * 0.6, 0.4, 1, wood); person(m, 2.6, 4.6, red, 3.4);
    },
    latins(m, r) {
      m.box(0, 0, 0, 23, 1, 20, stone, A, stone, A); m.box(0, 0, 8.6, 23, 1.2, 3, tone(water, -0.1), SEA, water, SEA); hall(m, -4.6, -3.6, 11, 11, 2, { y: 1, high: 4, roof: 0xb0573a, col: 0xc4754a }); m.row(-4.6, 1, 1.9, 0, 3, 3.4, 2.4, 3.2, dark, 0);
      // A house of the lagoon, with its own small church: not built as here.
      m.box(6.6, 1, -4, 6, 6, 8, cream, P); m.gable(6.6, 7, -4, 7, 3, 9, 0xb0573a, "z", cream); m.cyl(6.6, 5, 0.1, 0.9, 0.12, blue, { n: 10 }); m.box(8.4, 1, -7, 2.6, 13, 2.6, 0xc4754a, B); m.cyl(8.4, 14, -7, 1.9, 3, 0xb0573a, { r2: 0.05, n: 4 }); m.cross(8.4, 17, -7, 0.8);
      m.box(-9.6, 1, 4.6, 0.4, 9, 0.4, wood); m.box(-7.6, 7, 4.6, 3.8, 2.6, 0.12, red); m.dome(-7.6, 7.8, 4.7, 0.7, 0.9, gold, { n: 8, rings: 2, k: G, ribs: false }); crate(m, 1, 5); crate(m, 2.6, 5.2); jar(m, 4.4, 5, 0.9); person(m, 0, 3.4, green, 1);
    },
    // ---- network ----
    chalke(m, r) {
      const y = steps(m, 21, 19, 2); for (const a of [-1, 1]) for (const b of [-1, 1]) m.box(a * 6.4, y, b * 5.4, 4.6, 12, 4.6, rose, B, marble); for (const s of [-1, 1]) { m.arch(0, y, s * 5.4, 8.4, 12, 4, 6.4, 10, marble); m.at(s * 6.4, y, 0, 1, () => m.arch(0, 0, 0, 6.4, 12, 4, 4.8, 9.4, marble)); }
      m.box(0, y + 12, 0, 17.8, 1, 15.8, marble, A, tone(r, 0.1)); domed(m, 0, y + 13, 0, 5.2, 3, BRONZE, { n: 10, cross: 1.6 }); for (const s of [-1, 1]) m.box(s * 1.65, y, 7.2, 3.1, 7, 0.3, BRONZE, G);
      // The picture of Christ stood over its door.
      m.box(0, y + 10.2, 7.6, 2.6, 1.8, 0.2, gold, G); for (const x of [-4, 4]) person(m, x, 9, blue); m.at(-8.8, 0, 8, 0, () => coin(m, 0, 2.4, 0, 0.9, red)); m.at(8.8, 0, 8, 0, () => coin(m, 0, 2.4, 0, 0.9, red));
    },
    passage(m, r) {
      // Covered, on arches, over the heads of the street.
      for (let i = 0; i < 4; i++) m.arch(-9 + i * 6, 0, 0, 6, 6.4, 4.4, 4.2, 5.2, stone); m.box(0, 6.4, 0, 24, 0.5, 5, marble, A); m.box(0, 6.9, 0, 24, 3.6, 4.4, rose, B); m.gable(0, 10.5, 0, 24.6, 2, 5.6, r, "x"); for (const f of [0, 2]) m.row(0, 7.6, f ? -2.2 : 2.2, f, 8, 3, 1, 2); for (const s of [-1, 1]) m.win(s * 12, 6.9, 0, s > 0 ? 1 : 3, 2, 3, porphyry, 0, 0.05); person(m, 3, 0.4, brick); person(m, -9, 2.8, green);
    },
    tetrapylon(m, r) {
      floor(m, 23, 23); for (const t of [0, 1]) m.at(0, 0, 0, t, () => m.box(0, 0.3, 0, 23, 0.1, 5, marble, A)); for (const a of [-1, 1]) for (const b of [-1, 1]) { m.box(a * 5, 0.4, b * 5, 4, 11, 4, marble, A); m.col(a * 7.6, 0.4, b * 7.6, 9, 0.55); }
      for (const s of [-1, 1]) { m.arch(0, 0.4, s * 5, 6.4, 11, 3.6, 5.6, 9, marble); m.at(s * 5, 0.4, 0, 1, () => m.arch(0, 0, 0, 6.4, 11, 3.6, 5.6, 9, marble)); } m.box(0, 11.4, 0, 15, 1.6, 15, stone, A, marble); m.box(0, 13, 0, 9, 2, 9, marble, A); m.hip(0, 15, 0, 10, 3.4, 10, r); m.dome(0, 18.2, 0, 0.7, 1, gold, { n: 8, rings: 2, k: G });
      for (const [f, x, z] of [[0, 0, 6.9], [1, 6.9, 0], [2, 0, -6.9], [3, -6.9, 0]]) m.sign(x, 9.8, z, f, 1.4);
    },
    petitions(m, r) {
      const y = steps(m, 22, 19, 2); m.box(0, y, -4, 18, 9, 9, rose, B, tone(r, 0.1)); m.gable(0, y + 9, -4, 19.6, 3.4, 10.4, r, "x"); for (let i = 0; i < 4; i++) m.col(-7.5 + i * 5, y, 3, 7, 0.55); m.box(0, y + 7, 2.2, 18, 0.8, 3.6, marble, A); m.quad([-9.6, y + 7.8, 4.2], [9.6, y + 7.8, 4.2], [9.6, y + 9.4, 0.4], [-9.6, y + 9.4, 0.4], [0, 0.92, 0.39], r, T); m.row(0, y + 5, 0.5, 0, 5, 3.4, 1.3, 2.4);
      // One long counter with three clerks, and the line that waits before it.
      m.box(0, y, 3.8, 14, 1.2, 1.2, wood); for (const x of [-4.6, 0, 4.6]) { person(m, x, 2.4, purple, y); m.box(x + 0.6, y + 1.2, 3.8, 0.9, 0.1, 0.7, cream); } for (let i = 0; i < 6; i++) person(m, -4 + i * 1.7, 5.6 + (i % 2) * 0.8, [blue, brick, green, cream, red, verd][i], y * 0.5); m.box(9, 0, 7.4, 0.3, 5, 0.3, wood); m.box(9, 3.4, 7.5, 2.4, 1.6, 0.14, gold, G);
    },
    milestone(m) {
      m.box(0, 0, 0, 24, 0.3, 6, stone, A, stone, A); m.box(0, 0.3, 0, 5, 1, 5, marble, A); m.box(0, 1.3, 0, 3.4, 0.7, 3.4, marble, A); m.cyl(0, 2, 0, 1.3, 6.4, marble, { r2: 1.15, n: 14 }); m.cyl(0, 8.4, 0, 1.45, 0.4, marble, { n: 14 }); m.dome(0, 8.8, 0, 1.2, 0.9, gold, { n: 12, rings: 2, k: G });
      if (m.fine) for (let i = 0; i < 4; i++) m.box(0, 3.6 + i * 0.9, 1.2, 1.5 - (i % 2) * 0.4, 0.3, 0.16, i ? porphyry : red); m.box(4.6, 0.3, 1.6, 0.3, 3.4, 0.3, wood); m.box(5.6, 2.8, 1.7, 2.8, 0.9, 0.16, wood);
    },
    notitia(m, r) {
      floor(m, 22, 16); hall(m, 0, -4, 19, 7, 2, { high: 4.4, roof: r, col: cream, k: P }); m.box(0, 0.3, 0.6, 17, 8.2, 1.2, marble, A); m.gable(0, 8.5, 0.6, 18.4, 1.8, 2.2, r, "x");
      // The wall list: a name, and beside it the place.
      if (m.fine) for (let c = 0; c < 4; c++) { m.win(-6.2 + c * 4.1, 1, 1.2, 0, 3.4, 6.8, tone(marble, 0.3), 0, 0.05); for (let i = 0; i < 8; i++) { m.box(-7 + c * 4.1, 1.5 + i * 0.7, 1.34, 1.3, 0.24, 0.05, porphyry); m.box(-5.5 + c * 4.1, 1.5 + i * 0.7, 1.34, 0.7, 0.24, 0.05, gold, G); } } person(m, -4, 3.6, blue); person(m, 3.4, 4, brick); m.box(0, 0.3, 4.4, 2.6, 1.2, 1.4, wood); scroll(m, 0, 1.5, 4.4, 1.6);
    },
    porch(m, r) {
      m.box(0, 0, -4, 13, 9, 3, cream, P, tone(r, 0.1)); m.hip(0, 9, -4, 14, 1.8, 4, r); m.row(0, 6, -2.5, 0, 3, 3.6, 1.2, 2); m.box(0, 0, 1, 9, 0.4, 8, marble, A, marble, A); m.box(0, 0.4, 0.6, 8, 0.4, 7, marble, A, marble, A); for (const x of [-3.2, 3.2]) m.col(x, 0.8, 3.2, 5.4, 0.5); m.box(0, 6.2, 0.6, 8.4, 0.7, 6.8, marble); m.gable(0, 6.9, 0.6, 9.2, 2.2, 7.6, r, "z", marble); m.win(0, 0.8, -2.5, 0, 2.8, 4.6, porphyry, 0);
      // The number of the house, over the door.
      m.box(0, 6.2, 4.1, 3.6, 0.7, 0.12, gold, G); m.box(-0.5, 0, 7.4, 6, 0.15, 5, stone, A); 
    },
    skala(m, r) {
      m.box(0, -3, 0, 17, 4, 22, stone, A, marble, A); for (let i = 0; i < 4; i++) m.box(0, 0.7 - i * 0.55, 10 + i * 0.55, 9, 0.55, 1.6, marble, A, marble, A); m.box(-5.6, 1, -5, 4.6, 4.4, 5, rose, B); m.hip(-5.6, 5.4, -5, 5.6, 2, 6, r); m.win(-5.6, 1, -2.5, 0, 1.8, 3, porphyry, 0);
      // The number every landing stage of the Horn had, on a post of stone.
      m.box(5, 1, 4, 1.6, 0.8, 1.6, marble); m.cyl(5, 1.8, 4, 0.7, 6.4, marble, { r2: 0.55, n: 10 }); m.box(5, 8.2, 4, 3.6, 2.2, 0.4, gold, G); m.box(5, 8.5, 4.25, 2.6, 1.6, 0.1, porphyry); for (const [x, z] of [[-7.4, 7], [7.4, 9], [7.4, -2]]) m.cyl(x, 1, z, 0.4, 1.4, dark, { r2: 0.55, n: 7 }); crate(m, -1, -6); crate(m, 0.8, -6.4); jar(m, 2.8, -5.8, 0.9); person(m, 0, 4, brick, 1);
    },
  };
}
