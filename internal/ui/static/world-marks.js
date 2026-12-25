// The landmarks of the two other cities, in metres and at their real size. See
// map-marks.js. What is not known is left plain: a wall without ornament, a
// roof of tiles.

import { COL, PAT, tone } from "./world-mesh.js";

const { rose, stone, marble, wood, dark, gold, water } = COL, { brick: B, ashlar: A, water: SEA, gold: G, tile: T } = PAT, ROCK = 0xc4b48c, TILE = 0xa8623f;

// How large each is on the ground, in metres.
export const MARK_SIZE = { basilike: [138, 66], horreum: [85, 27] };

export const MARK_MODELS = {
  // A long court of living rock, open to the sky, with a colonnaded stoa on
  // each side. As long and as broad as the cistern that lies under it.
  basilike(m) {
    const [L, D] = MARK_SIZE.basilike, d = 11, h = 11, a = L / 2, b = D / 2, u = m.fine ? 6 : 16;
    m.box(0, 0, 0, L, 0.6, D, marble, A, marble, A); m.box(0, 0.6, 0, L - 2 * d, 0.1, D - 2 * d, ROCK, 0, ROCK, A);
    for (const s of [-1, 1]) {
      m.box(0, 0.6, s * (b - 0.8), L, h + 2, 1.6, rose, B); m.box(s * (a - 0.8), 0.6, 0, 1.6, h + 2, D - 3.2, rose, B);
      m.box(0, h - 0.6, s * (b - d), L - 2 * d + 2, 1.4, 1.6, marble, A); m.box(s * (a - d), h - 0.6, 0, 1.6, 1.4, D - 2 * d, marble, A);
      // One slope of tiles, from the back wall down to the court.
      const e = d + 1, n = Math.hypot(3.4, d), up = d / n, out = 3.4 / n;
      m.quad([-a, h + 4.4, s * b], [a, h + 4.4, s * b], [a - e, h + 0.9, s * (b - e)], [-a + e, h + 0.9, s * (b - e)], [0, up, -s * out], TILE, T);
      m.quad([s * a, h + 4.4, -b], [s * a, h + 4.4, b], [s * (a - e), h + 0.9, b - e], [s * (a - e), h + 0.9, -b + e], [-s * out, up, 0], TILE, T);
      m.box(0, h + 2.6, s * (b - 0.5), L, 1.9, 1, marble, A); m.box(s * (a - 0.5), h + 2.6, 0, 1, 1.9, D, marble, A);
      if (m.fine) { for (let i = 0; i <= Math.floor((L - 2 * d) / u); i++) m.col(-a + d + i * ((L - 2 * d) / Math.floor((L - 2 * d) / u)), 0.6, s * (b - d), h - 1.2, 0.7); for (let i = 1; i < 7; i++) m.col(s * (a - d), 0.6, -b + d + (i * (D - 2 * d)) / 7, h - 1.2, 0.7); }
      else for (let i = 0; i < 9; i++) m.box(-a + d + (i * (L - 2 * d)) / 8, 0.6, s * (b - d), 1.4, h - 1.2, 1.4, marble);
    }
    // The way in from the street, and the mouths of the cistern in the rock.
    for (const x of [-34, 0, 34]) m.win(x, 0.6, b, 0, x ? 5 : 7, x ? 7 : 9, x ? dark : gold, x ? 0 : G, 0.12);
    for (const x of [-30, 0, 30]) { m.cyl(x, 0.6, 0, 2.2, 1.6, marble, { n: 14, top: water, kt: SEA }); m.box(x + 4.2, 0.6, 0, 1.6, 1, 0.8, marble); }
  },
  // Eight stores side by side behind one front, each with its door, and a
  // small window over it. The third stands open.
  horreum(m) {
    const [L, D] = MARK_SIZE.horreum, h = 19, w = L / 8;
    m.box(0, 0, 0, L + 5, 0.8, D + 7, stone, A, stone, A); m.box(0, 0.8, -1, L, h, D, stone, A); m.box(0, 11.6, -1, L + 1, 0.8, D + 1, marble, A); m.box(0, h + 0.4, -1, L + 1.4, 0.9, D + 1.4, marble, A);
    m.gable(0, h + 1.2, -1, L + 2, 6.4, D + 2, TILE, "x", stone);
    const z = D / 2 - 1;
    for (let i = 0; i < 8; i++) {
      const x = -L / 2 + w * (i + 0.5); m.box(x, 0.8, z + 0.3, 5.6, 8.6, 0.7, marble, A); m.win(x, 0.8, z + 0.65, 0, 3.8, 7, i === 2 ? wood : dark, 0, 0.05); m.win(x, 13.4, z, 0, 2, 3.4, dark, 0);
      if (i) m.box(x - w / 2, 0.8, z + 0.2, 1, h - 0.4, 0.6, tone(stone, -0.05), A);
    }
    for (const s of [-1, 1]) m.row((s * L) / 2, 13.4, -1, s > 0 ? 1 : 3, 3, 7, 2, 3.4, dark, 0);
    for (let i = 0; i < 12; i++) m.dome(-L / 2 + w * 2.5 - 5 + (i % 6) * 2, 0.8, z + 3 + Math.floor(i / 6) * 1.8, 0.9, 1.5, 0xdcb870, { n: 7, rings: 2, ribs: false });
  },
};
