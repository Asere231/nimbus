// The connections of the 2D map, as strips for the graphics card. Each strip
// knows its own way and is given its width there, so that it is as wide on the
// screen at every scale and nothing is worked out again while one zooms. Pure.

import { PLOT } from "./map-land.js";
import { thick } from "./map-bundles.js";
import { thin } from "./map-arcs.js";
import { UP } from "./flat-cast.js";

export const flatOf = (p) => ({ x: ((p.x - p.z) * 64) / PLOT, y: ((p.x + p.z) * 32) / PLOT - p.y * UP });
const DASH = 26; // pixels
const rgb = (c) => { const n = typeof c === "string" ? parseInt(c.slice(1), 16) : c; return [((n >> 16) & 255) / 255, ((n >> 8) & 255) / 255, (n & 255) / 255]; };

// stripsOf gives the corners of all: where, which way it runs, [side, width,
// forward], colour, and [dash, how far along, how long]. A ribbon ends in an
// arrow at the one that is named, and one that goes both ways has two.
export function stripsOf(arcs) {
  // Hundreds of them together would hide the city: the more there are, the
  // fainter is each that nobody has asked for.
  const most = thin(arcs.length), faint = Math.max(0.3, Math.min(1, Math.sqrt(40 / Math.max(1, arcs.length)))); let n = 0;
  for (const a of arcs) n += (a.pts.length - 1) * 6 + (a.both ? 6 : 3);
  const at = new Float32Array(n * 2), dir = new Float32Array(n * 2), info = new Float32Array(n * 3), paint = new Float32Array(n * 4), run = new Float32Array(n * 3);
  let k = 0;
  const put = (p, d, side, wide, on, color, alpha, dash, along, long) => { at.set([p.x, p.y], k * 2); dir.set([d.x, d.y], k * 2); info.set([side, wide, on], k * 3); paint.set([...color, alpha], k * 4); run.set([dash, along, long], k * 3); k++; };
  // The chosen ones are painted last, over the rest.
  for (const a of arcs.slice().sort((p, q) => p.strength - q.strength)) {
    const pts = a.pts.map(flatOf), c = rgb(a.style.color), full = a.strength >= 1, wide = (full ? 5.6 : 4.2) * thick(a) * (full ? 1 : most * faint ** 0.4), alpha = full ? 1 : Math.min(1, a.strength * 2.1) * faint, dash = a.style.dash && a.style.dash.length ? 0.6 : 1;
    const way = pts.map((_, i) => { const p = pts[Math.max(0, i - 1)], q = pts[Math.min(pts.length - 1, i + 1)], d = Math.hypot(q.x - p.x, q.y - p.y) || 1; return { x: (q.x - p.x) / d, y: (q.y - p.y) / d }; }), along = [0];
    for (let i = 1; i < pts.length; i++) along.push(along[i - 1] + Math.hypot(pts[i].x - pts[i - 1].x, pts[i].y - pts[i - 1].y));
    const long = along[along.length - 1];
    for (let i = 1; i < pts.length; i++) for (const [j, side] of [[i - 1, 1], [i - 1, -1], [i, -1], [i - 1, 1], [i, -1], [i, 1]]) put(pts[j], way[j], side, wide, 0, c, alpha, dash, along[j], long);
    const head = (p, d) => { for (const [side, on] of [[1, -13], [-1, -13], [0, 5]]) put(p, d, side, 15 * Math.min(1.5, thick(a)) * (full ? 1 : Math.max(0.55, most * faint ** 0.4)), on, c, alpha, -1, 0, long); };
    head(pts[pts.length - 1], way[way.length - 1]);
    if (a.both) head(pts[0], { x: -way[0].x, y: -way[0].y });
  }
  return { at, dir, info, paint, run, count: n };
}

export const VERTEX = `precision highp float;
attribute vec2 aPosition; attribute vec2 aWay; attribute vec3 aInfo; attribute vec4 aPaint; attribute vec3 aRun;
uniform mat3 uProjectionMatrix; uniform mat3 uWorldTransformMatrix; uniform mat3 uTransformMatrix; uniform float uScale;
varying vec4 vPaint; varying vec3 vInfo; varying vec2 vRun;
void main() {
  // One that is short on the screen is thinner, and its arrow smaller.
  float small = clamp(aRun.z * uScale / 150., aRun.x < 0. ? .4 : .5, 1.);
  vec2 p = aPosition + (vec2(-aWay.y, aWay.x) * aInfo.x * aInfo.y * .5 + aWay * aInfo.z) * small / uScale;
  gl_Position = vec4((uProjectionMatrix * uWorldTransformMatrix * uTransformMatrix * vec3(p, 1.)).xy, 0., 1.);
  vPaint = aPaint; vInfo = vec3(aInfo.x, aInfo.y * small, 0.); vRun = vec2(aRun.x, aRun.y * uScale / ${DASH}.);
}`;
// A pale edge keeps it apart from roofs and sea alike.
export const FRAGMENT = `precision highp float;
varying vec4 vPaint; varying vec3 vInfo; varying vec2 vRun;
void main() {
  vec3 c = vPaint.rgb; float a = vPaint.a;
  if (vRun.x >= 0.) {
    float px = abs(vInfo.x) * vInfo.y * .5, edge = vInfo.y * .5 - max(1., vInfo.y * .24), on = vRun.x < 1. ? step(fract(vRun.y), vRun.x) : 1.;
    c = mix(vec3(1., .95, .80), c, on * (1. - smoothstep(edge - .6, edge + .4, px)));
    a *= 1. - smoothstep(vInfo.y * .5 - .9, vInfo.y * .5, px);
  }
  gl_FragColor = vec4(c * a, a);
}`;
