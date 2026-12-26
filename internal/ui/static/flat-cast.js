// Pictures for the 2D map, cast from the models of the 3D world: the same
// building, seen from the corner the map looks from, with the map's own light
// and its porphyry outline. So the two views cannot disagree.
//
// Pure: a small z-buffer in plain JavaScript. A worker uses it once for each
// picture (flat-paint.js) and keeps what comes out.

import { modelOf } from "./art-models.js";
import { PAT } from "./art-mesh.js";

// How many map pixels a metre is: along the ground a plot of 24 metres is a
// diamond of 128 by 64, and upwards a little more than that angle asks for,
// as everything on this map is drawn.
export const UP = 3.7;
const FLAT = 64 / 24, FINER = 2, NONE = -1e9;
const INK = [42, 11, 46], GLOW = [255, 206, 112], AMBER = [205, 146, 74], DARK = [58, 34, 48], STONE = [228, 204, 166];
const toByte = (v) => 255 * (v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055);

const models = new Map();
export function modelFor(kind, roof, v, fine) {
  const id = kind + "|" + roof + "|" + v + "|" + fine;
  let g = models.get(id);
  if (!g) {
    g = modelOf(kind, roof, v, fine);
    g.tint = new Uint8ClampedArray(g.pat.length * 3);
    for (let i = 0; i < g.pat.length; i++) for (let k = 0; k < 3; k++) g.tint[i * 3 + k] = toByte(g.color[i * 9 + k]);
    models.set(id, g);
  }
  return g;
}

// A look is how a model stands: { c, s } the way it is turned, `tall` how much
// it is drawn out, `lit` whether its windows are, `pale` how much of the
// colour of plain stone is mixed in, `ink` how strong its outline is, `night`
// what is left of the three colours by night, `wash` the like for the colour
// of a plaster. `k` is how many pixels of the picture a map pixel is.
//
// extentOf is the part of the picture it fills, from the middle of its foot.
export function extentOf(g, look, k) {
  const P = g.position, A = FLAT * k, R = UP * k * look.tall, { c, s } = look;
  let l = 1e9, r = -1e9, t = 1e9, b = -1e9;
  for (let i = 0; i < P.length; i += 3) {
    const x = P[i] * c + P[i + 2] * s, z = P[i + 2] * c - P[i] * s, X = (x - z) * A, Y = ((x + z) * A) / 2 - P[i + 1] * R;
    if (X < l) l = X; if (X > r) r = X; if (Y < t) t = Y; if (Y > b) b = Y;
  }
  const x = Math.floor(l) - 2, y = Math.floor(t) - 2;
  return { x, y, w: Math.ceil(r) + 2 - x, h: Math.ceil(b) + 2 - y };
}

// cast paints the part `win` of the picture and gives its pixels, RGBA.
export function cast(g, look, k, win) {
  const { c, s, tall, ink: strong = 1, pale = 0 } = look, P = g.position, N = g.normal, S = FINER * k, A = FLAT * S, R = UP * S * tall;
  const far = Math.max(1, Math.round(S * 0.46)), W = win.w * FINER + 2 * far, H = win.h * FINER + 2 * far, ox = win.x * FINER - far, oy = win.y * FINER - far;
  const deep = new Float32Array(W * H).fill(NONE), who = new Int32Array(W * H).fill(-1), n = P.length / 3, sx = new Float32Array(n), sy = new Float32Array(n), near = new Float32Array(n);
  for (let i = 0; i < n; i++) {
    const px = P[i * 3], py = P[i * 3 + 1] * tall, pz = P[i * 3 + 2], x = px * c + pz * s, z = pz * c - px * s;
    sx[i] = (x - z) * A - ox; sy[i] = ((x + z) * A) / 2 - P[i * 3 + 1] * R - oy; near[i] = x + z + py * 1.15;
  }
  for (let a = 0; a < n; a += 3) {
    const b = a + 1, d = a + 2, ax = sx[a], ay = sy[a], bx = sx[b], by = sy[b], cx = sx[d], cy = sy[d], area = (bx - ax) * (cy - ay) - (by - ay) * (cx - ax);
    if (area < 1e-3 && area > -1e-3) continue;
    const x0 = Math.max(0, Math.floor(Math.min(ax, bx, cx))), x1 = Math.min(W - 1, Math.ceil(Math.max(ax, bx, cx))), y0 = Math.max(0, Math.floor(Math.min(ay, by, cy))), y1 = Math.min(H - 1, Math.ceil(Math.max(ay, by, cy)));
    const ux = (cy - ay) / area, uy = -(cx - ax) / area, vx = -(by - ay) / area, vy = (bx - ax) / area, da = near[a], db = near[b] - da, dc = near[d] - da;
    for (let j = y0; j <= y1; j++) for (let i = x0; i <= x1; i++) {
      const px = i + 0.5 - ax, py = j + 0.5 - ay, u = px * ux + py * uy, v = px * vx + py * vy;
      if (u < -1e-4 || v < -1e-4 || u + v > 1.0001) continue;
      const q = da + u * db + v * dc, o = j * W + i;
      if (q > deep[o]) { deep[o] = q; who[o] = a; }
    }
  }
  // Only what is seen is given a colour.
  const rgb = new Float32Array(W * H * 3), way = new Float32Array(W * H * 3), pane = !look.lit ? DARK : look.night ? GLOW : AMBER;
  for (let o = 0; o < who.length; o++) {
    const a = who[o]; if (a < 0) continue;
    const t = a / 3, pat = g.pat[t], bx = sx[a + 1] - sx[a], by = sy[a + 1] - sy[a], cx = sx[a + 2] - sx[a], cy = sy[a + 2] - sy[a], area = bx * cy - by * cx, px = (o % W) + 0.5 - sx[a], py = Math.floor(o / W) + 0.5 - sy[a];
    const u = (px * cy - py * cx) / area, v = (bx * py - by * px) / area, q = 1 - u - v, i = a * 3, mix = (L, m) => q * L[i + m] + u * L[i + 3 + m] + v * L[i + 6 + m];
    const mx = mix(N, 0), ny = mix(N, 1), mz = mix(N, 2), nx = mx * c + mz * s, nz = mz * c - mx * s, up = Math.max(0, ny);
    // From the left: a left wall is the wall's colour, a right one is darker,
    // and what looks up is lighter.
    let f = 0.22 * up - 0.3 * Math.max(0, nx) * (1 - up * 0.4) - (nz < 0 && ny < 0.5 ? 0.12 : 0) + 0.05 * Math.max(0, nz) * (1 - up);
    // A wall that is all windows still has a light and a dark side.
    if (pat === PAT.window) f = look.lit ? -0.1 - 0.22 * Math.max(0, nx) - 0.3 * up : 0;
    else if (pat === PAT.tile || (ny < 0.5 && (pat === PAT.brick || pat === PAT.ashlar))) {
      const y = mix(P, 1), on = pat === PAT.tile ? (Math.abs(mx) > Math.abs(mz) ? mix(P, 2) : mix(P, 0)) / 1.7 : y / (pat === PAT.brick ? 1.9 : 2.1), r = on - Math.floor(on);
      if (r < (pat === PAT.tile ? 0.2 : pat === PAT.brick ? 0.24 : 0.12)) f -= pat === PAT.tile ? 0.16 : 0.12;
    } else if (pat === PAT.gold) f += 0.2 * Math.max(0, up - Math.max(0, nx) * 0.8) ** 3;
    for (let m = 0; m < 3; m++) { const base = pat === PAT.window ? pane[m] : g.tint[t * 3 + m], tone = pat === PAT.window ? base : base + (STONE[m] - base) * pale; rgb[o * 3 + m] = (f < 0 ? tone * (1 + f) : tone + (255 - tone) * f) * (look.wash && pat !== PAT.window ? look.wash[m] : 1) * (look.night && !(pat === PAT.window && look.lit) ? look.night[m] : 1); }
    way[o * 3] = nx; way[o * 3 + 1] = ny; way[o * 3 + 2] = nz;
  }
  // Ink where a thing ends and where two of its sides meet.
  const steps = [far, -far, far * W, -far * W], out = new Uint8ClampedArray(win.w * win.h * 4);
  const line = (o) => {
    const here = deep[o]; let ink = 0;
    for (const d of steps) {
      const p = o + d, there = deep[p];
      if (here === NONE) { if (there !== NONE) return strong; continue; }
      if (there === NONE || there - here > 2.2) return strong;
      if (here - there < 2.2 && way[o * 3] * way[p * 3] + way[o * 3 + 1] * way[p * 3 + 1] + way[o * 3 + 2] * way[p * 3 + 2] < 0.62) ink = 0.62 * strong;
    }
    return ink;
  };
  for (let j = 0; j < win.h; j++) for (let i = 0; i < win.w; i++) {
    let r = 0, gr = 0, b = 0, all = 0;
    for (let q = 0; q < FINER; q++) for (let p = 0; p < FINER; p++) {
      const o = (j * FINER + q + far) * W + i * FINER + p + far, ink = line(o), solid = deep[o] !== NONE, full = solid ? 1 : ink; if (!full) continue;
      const on = solid ? ink : 1, d = o * 3;
      all += full; r += full * (rgb[d] * (1 - on) + INK[0] * on); gr += full * (rgb[d + 1] * (1 - on) + INK[1] * on); b += full * (rgb[d + 2] * (1 - on) + INK[2] * on);
    }
    if (!all) continue;
    const o = (j * win.w + i) * 4; out[o] = r / all; out[o + 1] = gr / all; out[o + 2] = b / all; out[o + 3] = (255 * all) / (FINER * FINER);
  }
  return out;
}
