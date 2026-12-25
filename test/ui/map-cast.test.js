// The 2D map's pictures are the 3D models seen from one corner. A canvas that
// only keeps its bytes stands in for the browser's.
import { test } from "node:test";
import assert from "node:assert/strict";
import { cast, UP } from "../../internal/ui/static/map-cast.js";
import { modelOf } from "../../internal/ui/static/world-models.js";
import { PAT } from "../../internal/ui/static/world-mesh.js";

const W = 128, H = 200, X = 64, Y = 160, FLAT = 64 / 24, GLOW = [255, 215, 106], DARK = [58, 34, 48], WOOD = [138, 90, 51];
function picture(kind, look) {
  const out = new Uint8ClampedArray(W * H * 4);
  cast(() => ({ getContext: () => ({ createImageData: (w, h) => ({ width: w, height: h, data: new Uint8ClampedArray(w * h * 4) }),
    putImageData: (im, l, t) => { for (let j = 0; j < im.height; j++) for (let i = 0; i < im.width; i++) for (let k = 0; k < 4; k++) if (i + l < W && j + t < H) out[((j + t) * W + i + l) * 4 + k] = im.data[(j * im.width + i) * 4 + k]; } }) }),
  kind, look, { w: W, h: H, x: X, y: Y }, 1);
  return out;
}
const at = (px, x, y) => [...px.slice((y * W + x) * 4, (y * W + x) * 4 + 3)], same = (a, b) => a.every((v, i) => Math.abs(v - b[i]) < 2);

// front is the surface nearest to the eye at a point, found without a buffer:
// every triangle is asked.
function front(g, px, py) {
  const P = g.position, sx = (i) => X + (P[i] - P[i + 2]) * FLAT, sy = (i) => Y + (P[i] + P[i + 2]) * (FLAT / 2) - P[i + 1] * UP, near = (i) => P[i] + P[i + 2] + P[i + 1] * 1.15; let best = -1e9, is = -1;
  for (let t = 0; t < P.length; t += 9) {
    const [ax, ay, bx, by, cx, cy] = [sx(t), sy(t), sx(t + 3), sy(t + 3), sx(t + 6), sy(t + 6)], area = (bx - ax) * (cy - ay) - (by - ay) * (cx - ax); if (Math.abs(area) < 1e-3) continue;
    const u = ((px - ax) * (cy - ay) - (py - ay) * (cx - ax)) / area, v = ((bx - ax) * (py - ay) - (by - ay) * (px - ax)) / area; if (u < 0 || v < 0 || u + v > 1) continue;
    const d = (1 - u - v) * near(t) + u * near(t + 3) + v * near(t + 6); if (d > best) { best = d; is = g.pat[t / 3]; }
  }
  return is;
}

test("a window is seen where it is the nearest thing, lit, dark or shuttered as the state says, and nowhere else", () => {
  for (const kind of ["house", "workshop"]) {
    const g = modelOf(kind, "#c4552d", 0, true), lit = picture(kind, { roof: "#c4552d", lit: true }), dark = picture(kind, { roof: "#c4552d" }), off = picture(kind, { roof: "#c4552d", off: true }); let panes = 0, others = 0;
    for (let y = 1; y < H - 1; y++) for (let x = 1; x < W - 1; x++) {
      if (!lit[(y * W + x) * 4 + 3]) continue;
      const round = [[0.5, 0.5], [0.25, 0.25], [0.75, 0.25], [0.25, 0.75], [0.75, 0.75], [-0.6, 0.5], [1.6, 0.5], [0.5, -0.6], [0.5, 1.6]].map(([a, b]) => front(g, x + a, y + b) === PAT.window);
      if (round.every(Boolean)) { panes++; assert.ok(same(at(lit, x, y), GLOW) && same(at(dark, x, y), DARK) && same(at(off, x, y), WOOD), `${kind} ${x},${y} ${at(lit, x, y)}`); }
      else if (!round.some(Boolean)) { others++; assert.deepEqual(at(lit, x, y), at(dark, x, y), `${kind}: a light through a wall at ${x},${y}`); }
    }
    assert.ok(panes > 4 && others > 500, `${kind} ${panes} ${others}`);
  }
});

test("a picture takes its city's roof and its resource's form", () => {
  assert.notDeepEqual(picture("house", { roof: "#c4552d" }), picture("house", { roof: "#6f8fa3" }));
  assert.notDeepEqual(picture("gates", { roof: "#c4552d", v: 1 }), picture("gates", { roof: "#c4552d", v: 0 }));
});
