// The pictures of the 2D map, cast from the 3D view's own models.
import { test } from "node:test";
import assert from "node:assert/strict";
import { cast, extentOf, modelFor } from "../../internal/ui/static/flat-cast.js";
import { KINDS } from "../../internal/ui/static/map-kinds.js";

const LOOK = { c: 1, s: 0, tall: 1, lit: 1, ink: 1 };
const paint = (kind, look = {}, k = 0.5) => { const g = modelFor(kind, 0x4a7ba6, 0, true), l = { ...LOOK, ...look }, e = extentOf(g, l, k); return { ...e, px: cast(g, l, k, e) }; };
const filled = (p) => { let n = 0; for (let i = 3; i < p.px.length; i += 4) if (p.px[i] > 128) n++; return n; };

test("every kind of building has a picture that fills its frame and is not cut off", () => {
  for (const kind of Object.keys(KINDS)) {
    const p = paint(kind); assert.ok(filled(p) > 120, `${kind}: ${filled(p)} pixels`);
    for (let x = 0; x < p.w; x++) assert.equal(p.px[x * 4 + 3], 0, kind + " touches the top");
    for (let y = 0; y < p.h; y++) assert.equal(p.px[y * p.w * 4 + 3], 0, kind + " touches the side");
  }
});

test("a picture cast in pieces is the one cast whole, to the pixel", () => {
  const g = modelFor("treasury", 0x4a7ba6, 0, true), k = 1.5, e = extentOf(g, LOOK, k), all = cast(g, LOOK, k, e), half = Math.floor(e.w / 2), cut = Math.floor(e.h / 3);
  for (const [x, y, w, h] of [[0, 0, half, cut], [half, 0, e.w - half, cut], [0, cut, half, e.h - cut], [half, cut, e.w - half, e.h - cut]]) {
    const p = cast(g, LOOK, k, { x: e.x + x, y: e.y + y, w, h }); let off = 0;
    for (let j = 0; j < h; j++) for (let i = 0; i < w * 4; i++) if (Math.abs(p[j * w * 4 + i] - all[(j + y) * e.w * 4 + x * 4 + i]) > 1) off++;
    assert.equal(off, 0, `the piece at ${x}, ${y}`);
  }
});

test("a building can be turned, and drawn out, and its light still comes from the left", () => {
  const a = paint("milestone"), b = paint("milestone", { tall: 2 }); assert.ok(b.h > a.h * 1.5);
  const turned = paint("steps", { c: Math.cos(0.8), s: Math.sin(0.8) }), straight = paint("steps"); assert.notEqual(turned.w + "x" + turned.h, straight.w + "x" + straight.h);
  // A box, whatever way it is turned, is lighter on its left wall.
  for (const a of [0, Math.PI / 2, Math.PI]) {
    const p = paint("tenement", { c: Math.cos(a), s: Math.sin(a), lit: 0 }, 1), sum = [0, 0], n = [0, 0];
    for (let y = Math.round(p.h * 0.6); y < p.h; y++) for (let x = 0; x < p.w; x++) { const i = (y * p.w + x) * 4; if (p.px[i + 3] < 250) continue; const side = Number(x > -p.x); sum[side] += p.px[i] + p.px[i + 1] + p.px[i + 2]; n[side]++; }
    assert.ok(sum[0] / n[0] > sum[1] / n[1] * 1.05, `turned by ${a}: ${sum[0] / n[0]} and ${sum[1] / n[1]}`);
  }
});

test("by night all is dark but the windows of what works", () => {
  const night = [0.3, 0.38, 0.6], lit = paint("counting", { night }), off = paint("counting", { night, lit: 0 }), bright = (p) => { let n = 0; for (let i = 0; i < p.px.length; i += 4) if (p.px[i] > 150 && p.px[i + 3] > 200) n++; return n; };
  const kind = Object.keys(KINDS).find((k) => { const g = modelFor(k, 0x4a7ba6, 0, true); return g.pat.filter((v) => v === 4).length > 20; }), a = paint(kind, { night }, 1), b = paint(kind, { night, lit: 0 }, 1);
  assert.ok(bright(a) > 10, `${kind}: ${bright(a)}`); assert.equal(bright(b), 0); assert.equal(bright(off), 0); assert.ok(lit.w > 0);
});
