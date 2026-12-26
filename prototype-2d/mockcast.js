// Pictures for the map drawn from above, cast from the models of the 3D world:
// the same building, seen from the corner the map looks from, with the map's
// own light and its porphyry outline. So the two views cannot disagree.
//
// Pure but for the canvas it is given: a small z-buffer in plain JavaScript,
// used once for each picture and then kept in the atlas.

import { modelOf } from "./art-models.js";
import { PAT } from "./art-mesh.js";

// How many pixels a metre is: along the ground a plot of 24 metres is a
// diamond of 128 by 64, and upwards a little more than that angle asks for,
// as everything on this map is drawn.
const FLAT = 64 / 24, FINER = 2;
export const UP = 3.7;
const INK = [42, 11, 46], GLOW = [255, 215, 106], DARK = [58, 34, 48], WOOD = [138, 90, 51];
const toByte = (v) => 255 * (v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055);

// cast draws a model into a canvas of w by h pixels, `sharp` times as fine,
// with the middle of its ground at (x, y) and k times its own size.
const turned=new Map();
function modelAt(kind,roof,v,fine,c,s,tall){ const id=[kind,roof,v,fine,c.toFixed(3),s.toFixed(3),tall].join(); let t=turned.get(id); if(t) return t; const g=modelOf(kind,roof,v,fine),P=new Float32Array(g.position.length),N=new Float32Array(g.normal.length);
 for(let i=0;i<P.length;i+=3){ const x=g.position[i],z=g.position[i+2]; P[i]=x*c+z*s; P[i+1]=g.position[i+1]*tall; P[i+2]=z*c-x*s; const a=g.normal[i],b=g.normal[i+2]; N[i]=a*c+b*s; N[i+1]=g.normal[i+1]; N[i+2]=b*c-a*s; } t={...g,position:P,normal:N}; turned.set(id,t); return t; }
export function boxOf(kind,look,k){ const g=modelAt(kind,look.roof,look.v||0,look.fine,look.c,look.s,look.tall),P=g.position; let l=1e9,r=-1e9,t=1e9,b=-1e9; for(let i=0;i<P.length;i+=3){const X=(P[i]-P[i+2])*FLAT*k,Y=(P[i]+P[i+2])*FLAT*k/2-P[i+1]*UP*k; l=Math.min(l,X);r=Math.max(r,X);t=Math.min(t,Y);b=Math.max(b,Y);} return {w:r-l+6,h:b-t+6,x:3-l,y:3-t}; }
export function cast(makeCanvas, kind, look, { w: wide, h: high, x: mx, y: my, k = 1 }, sharp) {
  const g = modelAt(kind, look.roof, look.v || 0, look.fine, look.c, look.s, look.tall), P = g.position, N = g.normal, K = g.color, S = sharp * FINER, ACROSS = FLAT * k, RISE = UP * k;
  // Only the part the building fills is worked on, and it is much the smaller.
  let l = 1e9, r = -1e9, t0 = 1e9, b0 = -1e9;
  for (let i = 0; i < P.length; i += 3) { const a = mx + (P[i] - P[i + 2]) * ACROSS, b = my + (P[i] + P[i + 2]) * (ACROSS / 2) - P[i + 1] * RISE; l = Math.min(l, a); r = Math.max(r, a); t0 = Math.min(t0, b); b0 = Math.max(b0, b); }
  l = Math.max(0, Math.floor(l) - 2); t0 = Math.max(0, Math.floor(t0) - 2);
  const w = Math.min(wide, Math.ceil(r) + 2) - l, h = Math.min(high, Math.ceil(b0) + 2) - t0, x = mx - l, y = my - t0, W = Math.round(w * S), H = Math.round(h * S);
  const deep = new Float32Array(W * H).fill(-1e9), rgb = new Float32Array(W * H * 3), way = new Float32Array(W * H * 3), pane = look.off ? WOOD : look.lit ? GLOW : DARK;
  const sx = (i) => (x + (P[i] - P[i + 2]) * ACROSS) * S, sy = (i) => (y + (P[i] + P[i + 2]) * (ACROSS / 2) - P[i + 1] * RISE) * S, near = (i) => P[i] + P[i + 2] + P[i + 1] * 1.15;
  for (let t = 0; t < P.length; t += 9) {
    const a = t, b = t + 3, c = t + 6, ax = sx(a), ay = sy(a), bx = sx(b), by = sy(b), cx = sx(c), cy = sy(c), area = (bx - ax) * (cy - ay) - (by - ay) * (cx - ax);
    if (Math.abs(area) < 1e-3) continue;
    const da = near(a), db = near(b), dc = near(c), pat = g.pat[t / 3], tint = pat === PAT.window ? pane : [toByte(K[a]), toByte(K[a + 1]), toByte(K[a + 2])];
    const x0 = Math.max(0, Math.floor(Math.min(ax, bx, cx))), x1 = Math.min(W - 1, Math.ceil(Math.max(ax, bx, cx))), y0 = Math.max(0, Math.floor(Math.min(ay, by, cy))), y1 = Math.min(H - 1, Math.ceil(Math.max(ay, by, cy)));
    for (let j = y0; j <= y1; j++) for (let i = x0; i <= x1; i++) {
      const px = i + 0.5, py = j + 0.5, u = ((px - ax) * (cy - ay) - (py - ay) * (cx - ax)) / area, v = ((bx - ax) * (py - ay) - (by - ay) * (px - ax)) / area, q = 1 - u - v;
      if (u < -1e-4 || v < -1e-4 || q < -1e-4) continue;
      const d = q * da + u * db + v * dc, o = j * W + i;
      if (d <= deep[o]) continue;
      deep[o] = d;
      const mix = (A, k) => q * A[a + k] + u * A[b + k] + v * A[c + k], nx = mix(N, 0), ny = mix(N, 1), nz = mix(N, 2);
      // From the left: a left wall is the wall's colour, a right one is darker,
      // and what looks up is lighter.
      let f = 0.24 * Math.max(0, ny) - 0.28 * Math.max(0, nx) * (1 - Math.max(0, ny) * 0.4) - (nz < 0 && ny < 0.5 ? 0.12 : 0);
      if (pat === PAT.window) f = 0; else {
        const wx = mix(P, 0), wy = mix(P, 1), wz = mix(P, 2), along = Math.abs(nx) > Math.abs(nz) ? wz : wx, r = (s, k) => { const m = s / k; return m - Math.floor(m); };
        if (pat === PAT.tile && r(along, 1.7) < 0.2) f -= 0.17; else if (pat === PAT.brick && ny < 0.5 && r(wy, 1.9) < 0.24) f -= 0.13; else if (pat === PAT.ashlar && ny < 0.5 && r(wy, 2.1) < 0.12) f -= 0.12;
      }
      for (let k = 0; k < 3; k++) { const s = look.pale && pat !== PAT.window ? tint[k] + ([226, 200, 160][k] - tint[k]) * look.pale : tint[k]; rgb[o * 3 + k] = f < 0 ? s * (1 + f) : s + (255 - s) * f; }
      way[o * 3] = nx; way[o * 3 + 1] = ny; way[o * 3 + 2] = nz;
    }
  }
  // Ink where a thing ends and where two of its sides meet.
  const w2 = Math.round(w * sharp), h2 = Math.round(h * sharp), out = makeCanvas(Math.round(wide * sharp), Math.round(high * sharp)), ctx = out.getContext("2d"), image = ctx.createImageData(w2, h2), px = image.data, far = Math.max(1, Math.round(S * 0.46));
  const line = (i, j) => {
    const o = j * W + i, here = deep[o]; let ink = 0;
    for (const [a, b] of [[far, 0], [-far, 0], [0, far], [0, -far]]) {
      const X = i + a, Y = j + b; if (X < 0 || Y < 0 || X >= W || Y >= H) continue;
      const n = Y * W + X, there = deep[n];
      if (here < -1e8) { if (there > -1e8) return look.ink ?? 1; continue; }
      if (there < -1e8 || there - here > 2.2) ink = 1;
      else if (Math.abs(there - here) < 2.2 && way[o * 3] * way[n * 3] + way[o * 3 + 1] * way[n * 3 + 1] + way[o * 3 + 2] * way[n * 3 + 2] < 0.62) ink = Math.max(ink, 0.62);
    }
    return ink * (look.ink ?? 1);
  };
  for (let j = 0; j < h2; j++) for (let i = 0; i < w2; i++) {
    let R = 0, G = 0, B = 0, A = 0;
    for (let b = 0; b < FINER; b++) for (let a = 0; a < FINER; a++) {
      const I = i * FINER + a, J = j * FINER + b; if (I >= W || J >= H) continue;
      const o = J * W + I, k = line(I, J), full = deep[o] > -1e8 ? 1 : k; if (!full) continue;
      const on = deep[o] > -1e8 ? k : 1; A += full; R += rgb[o * 3] * (1 - on) + INK[0] * on; G += rgb[o * 3 + 1] * (1 - on) + INK[1] * on; B += rgb[o * 3 + 2] * (1 - on) + INK[2] * on;
    }
    if (!A) continue;
    const o = (j * w2 + i) * 4; px[o] = R / A; px[o + 1] = G / A; px[o + 2] = B / A; px[o + 3] = (255 * A) / (FINER * FINER);
  }
  ctx.putImageData(image, Math.round(l * sharp), Math.round(t0 * sharp));
  return { canvas: out, reach: g.reach };
}
