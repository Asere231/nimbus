// Hagia Sophia, in metres: the landmark of the capital. It stands for the
// subscription and for no other resource. The 2D picture in map-sophia.js and
// its page in docs/CONSTANTINOPLE-CATALOGUE.md say what each part is taken
// from; this is the same church, built so that it can be walked round.
//
// It points east, along +x: the atrium is at the west end, then the double
// narthex, the square of four piers under the dome, and the apse. It is the
// church of the Christian empire: crosses, the Mother of God in the apse, and
// nothing of what was added after 1453.

import { COL, PAT, tone } from "./world-mesh.js";

const { rose, stone, marble, verd, porphyry, gold, lit } = COL, { brick: B, ashlar: A, gold: G } = PAT;

// How much larger than the real one she stands. Bryan's choice: at her true
// size she would be only twice as high as the houses round her.
export const SOPHIA_SCALE = 2.5;

export function sophia(m, lead) {
  const roof = tone(lead, 0.06), H = Math.PI / 2;
  // The pavement, two steps up.
  m.box(0, 0, 0, 114, 0.5, 90, stone, A, stone, A); m.box(0, 0.5, 0, 111, 0.4, 87, marble, A, stone, A);
  const y = 0.9;
  m.at(3, y, 0, 0, () => {
    // ---- the atrium: a court with a colonnade on three sides ----
    for (const [x, z, w, d] of [[-44, -30, 26, 1.4], [-44, 30, 26, 1.4], [-56.4, 0, 1.4, 61]]) m.box(x, 0, z, w, 7.6, d, rose, B);
    for (const s of [-1, 1]) { m.gable(-44, 7.6, s * 27.6, 26, 2, 7, roof, "x"); for (let i = 0; i < 7; i++) m.col(-54 + i * 3.6, 0, s * 24.6, 7.4, 0.5); m.row(-44, 1.4, s * 30.7, s > 0 ? 0 : 2, 6, 4, 1.8, 4, COL.dark, 0); }
    m.gable(-54, 7.6, 0, 7, 2, 60, roof, "z"); for (let i = 0; i < 12; i++) m.col(-51, 0, -22 + i * 4, 7.4, 0.5);
    m.win(-57.1, 0, 0, 3, 5, 6.4, porphyry, 0); m.sign(-57.1, 6.6, 0, 3, 0.5);
    m.cyl(-42, 0, 0, 4.4, 1.1, marble, { n: 20, kt: PAT.water, top: COL.water }); m.cyl(-42, 1.1, 0, 0.7, 2, marble, { n: 8 }); m.dome(-42, 3.1, 0, 1.1, 1.8, gold, { n: 8, rings: 3, k: G });
    // ---- the outer narthex and the inner one, two floors ----
    m.box(-28.4, 0, 0, 6, 11, 62, rose, B, roof, 0); m.box(-22, 0, 0, 7, 19, 62, rose, B, roof, 0); m.gable(-22, 19, 0, 8, 2.4, 64, roof, "z");
    for (const z of [-24, -12, 0, 12, 24]) { m.win(-31.4, 0, z, 3, z ? 3.6 : 5.4, z ? 6.5 : 8.6, z ? porphyry : gold, z ? 0 : G); if (!z) m.win(-31.45, 0, 0, 3, 4, 7.4, porphyry, 0, 0.16); }
    m.sign(-31.4, 8.8, 0, 3, 0.9); m.row(-25.5, 12.6, 0, 3, 11, 5, 2, 4.2); m.row(-22, 3, 31, 0, 2, 3.2, 1.8, 5); m.row(-22, 12, 31, 0, 2, 3.2, 1.8, 4.4); m.row(-22, 3, -31, 2, 2, 3.2, 1.8, 5);

    // ---- the body: aisles below and galleries above ----
    m.box(8, 0, 0, 54, 21.5, 66, rose, B, roof, 0);
    m.box(8, 21.5, 0, 54.8, 0.9, 66.8, marble, 0, roof, 0);
    // A foot of marble slabs, cut so that the veins mirror one another.
    if (m.fine) {
      const slab = [marble, verd, tone(marble, -0.08), 0xd9c7cf, porphyry, tone(verd, 0.2)];
      for (let i = 0; i < 27; i++) for (const s of [-1, 1]) m.box(-18 + i * 2, 0, s * 33.05, 1.9, 4.2, 0.3, slab[(i < 14 ? i : 27 - i) % 6]);
      for (let i = 0; i < 33; i++) m.box(35.05, 0, -32 + i * 2, 0.3, 4.2, 1.9, slab[(i < 17 ? i : 33 - i) % 6]);
    }
    for (const s of [0, 2]) { const z = s ? -33 : 33; for (const [cx, n] of [[-14.5, 2], [8, 5], [31, 2]]) { m.row(cx, 5.4, z, s, n, 3.4, 2, 5.4); m.row(cx, 14, z, s, n, 3.4, 2, 5); } }
    for (const s of [-1, 1]) { m.row(35, 5.4, s * 24, 1, 4, 3.6, 2, 5.4); m.row(35, 14, s * 24, 1, 4, 3.6, 2, 5); }

    // ---- the square of the four piers ----
    m.box(8, 22.4, 0, 37, 17.4, 37, rose, B, roof, 0); m.box(8, 39.8, 0, 38, 1, 38, marble, 0, roof, 0);
    // The walls under the great arches, south and north: two rows of windows.
    for (const [f, z] of [[0, 18.5], [2, -18.5]]) {
      m.win(8, 22.6, z, f, 29, 16.8, tone(rose, -0.16), B, 0.1); m.win(8, 22.6, z, f, 26, 15.2, tone(rose, 0.16), PAT.plaster, 0.2);
      const o = f ? -0.25 : 0.25; m.row(8, 24.6, z + o, f, 7, 3, 1.7, 4.4); m.row(8, 30.4, z + o, f, 5, 3, 1.7, 4.6);
    }
    // The four great buttresses, stepped, rising over the aisles.
    for (const x of [-7.6, 23.6]) for (const s of [-1, 1]) {
      const f = s > 0 ? 0 : 2;
      m.box(x, 22.4, s * 22.6, 7.4, 13.6, 8.4, rose, B, roof, 0); m.hip(x, 36, s * 22.6, 8, 1.6, 9, roof);
      m.box(x, 22.4, s * 29, 7.4, 7.4, 5, rose, B, roof, 0); m.hip(x, 29.8, s * 29, 8, 1.4, 5.6, roof);
      m.box(x, 0, s * 35.4, 7.8, 25.4, 6.4, rose, B, roof, 0); m.hip(x, 25.4, s * 35.4, 8.4, 1.8, 7, roof);
      m.win(x, 0, s * 38.6, f, 3, 6, COL.dark, 0); m.win(x, 16, s * 38.6, f, 1.6, 3.6); m.sign(x, 9, s * 38.6, f, 1.5); m.sign(x, 31.6, s * 26.8, f, 1);
    }

    // ---- east and west: the half domes, as wide as the great dome ----
    const half = (x, a0, a1, windows) => {
      m.cyl(x, 22.4, 0, 17.6, 8, rose, { n: 34, a0, a1, k: B, cap: false }); m.cyl(x, 30.4, 0, 18, 0.8, marble, { n: 34, a0, a1, cap: false });
      m.dome(x, 31, 0, 17.6, 9.6, lead, { n: 34, rings: 6, a0, a1 });
      if (windows && m.fine) ring(x, 0, 17.6, 24.4, 9, a0, a1, 2.1, 5);
    };
    const ring = (cx, cz, r, base, n, a0, a1, w, h, over = 0.1) => {
      for (let i = 0; i < n; i++) {
        const a = a0 + ((a1 - a0) * (i + 0.5)) / n, c = Math.cos(a), s = Math.sin(a), R = r + over, P = (u, v) => [cx + c * R - s * u, base + v, cz + s * R + c * u], N = [c, 0, s];
        m.quad(P(-w / 2, 0), P(w / 2, 0), P(w / 2, h - w / 2), P(-w / 2, h - w / 2), N, lit, PAT.window);
        for (let j = 0; j < 4; j++) { const p = (Math.PI * j) / 4, q = (Math.PI * (j + 1)) / 4; m.tri(P(0, h - w / 2), P(Math.cos(p) * w / 2, h - w / 2 + Math.sin(p) * w / 2), P(Math.cos(q) * w / 2, h - w / 2 + Math.sin(q) * w / 2), N, N, N, lit, PAT.window); }
      }
    };
    half(26, -H, H, true); half(-10, H, 3 * H, true);
    // The exedrae: two smaller half domes on the shoulders of each.
    for (const s of [-1, 1]) {
      m.cyl(33.5, 21, s * 14, 8, 5.6, rose, { n: 18, a0: -H, a1: H, k: B, cap: false }); m.dome(33.5, 26.6, s * 14, 8.3, 5.4, lead, { n: 18, rings: 4, a0: -H, a1: H }); if (m.fine) ring(33.5, s * 14, 8, 22, 5, -H, H, 1.5, 3.8);
      m.cyl(-17.5, 21, s * 14, 7, 5, rose, { n: 16, a0: H, a1: 3 * H, k: B, cap: false }); m.dome(-17.5, 26, s * 14, 7.3, 5, lead, { n: 16, rings: 4, a0: H, a1: 3 * H });
    }
    // ---- the apse, with the Mother of God in gold ----
    m.cyl(34.6, 0, 0, 10, 19, rose, { n: 24, a0: -H, a1: H, k: B, cap: false }); m.cyl(34.6, 19, 0, 10.5, 0.9, marble, { n: 24, a0: -H, a1: H, cap: false }); m.dome(34.6, 19.8, 0, 10.4, 6.4, lead, { n: 24, rings: 5, a0: -H, a1: H });
    if (m.fine) { ring(34.6, 0, 10, 12, 2, -1.35, -0.72, 1.7, 4.4); ring(34.6, 0, 10, 12, 2, 0.72, 1.35, 1.7, 4.4); theotokos(m); }

    // ---- the dome: a ring of forty windows, a rib between each two ----
    m.cyl(8, 40.8, 0, 18.4, 1.6, marble, { n: 48, top: roof }); m.cyl(8, 42.4, 0, 16.6, 5, stone, { n: 40, cap: false });
    if (m.fine) {
      ring(8, 0, 16.6, 42.7, 40, 0, 4 * H, 1.35, 3.9, 0.14);
      for (let i = 0; i < 40; i++) { const a = (i / 40) * 4 * H, c = Math.cos(a), s = Math.sin(a), R = 17.7, r = 16.4, w = 0.38, P = (q, u, v) => [8 + c * q - s * u, v, s * q + c * u]; m.quad(P(R, -w, 42.2), P(R, w, 42.2), P(R - 0.7, w, 48.2), P(R - 0.7, -w, 48.2), [c, 0.12, s], lead); m.quad(P(r, w, 42.2), P(R, w, 42.2), P(R - 0.7, w, 48.2), P(r, w, 48.2), [-s, 0, c], lead); m.quad(P(r, -w, 42.2), P(R, -w, 42.2), P(R - 0.7, -w, 48.2), P(r, -w, 48.2), [s, 0, -c], lead); }
    }
    m.cyl(8, 47.2, 0, 17.4, 1, gold, { n: 40, k: G, cap: false }); m.dome(8, 47.9, 0, 17, 6.6, lead, { n: 40, rings: 7 });
    m.dome(8, 54.2, 0, 1.1, 1.2, gold, { n: 10, rings: 3, k: G, ribs: false }); m.cross(8, 55.1, 0, 2.3);
  });
}

// In the real church she is inside, in the half dome of the apse. Here she is
// set in the outer wall, or nobody would see her.
function theotokos(m) {
  // The frame and its gold ground. The mosaic itself is painted: world-icon.js.
  m.box(44.2, 2.2, 0, 1, 13.4, 9.6, marble, 0); m.win(44.72, 2.8, 0, 1, 8.4, 11.8, gold, G, 0.02);
}
