// What stands where in the 3D world. Pure: it turns the layout into a list of
// models, a list of paved pieces of ground and a list of boxes to click on and
// not to fly through.
//
// Every piece of land has a frame, a place and an angle of its own (see
// world-layout.js), and what is on it is given in that frame, in plots.
// Heights are in metres.

import { hash32 } from "./map-geo.js";
import { BLOCK, STREET, outOf } from "./world-layout.js";
import { beside } from "./world-coast.js";
import { tableOf } from "./map-clouds.js";
import { formOf } from "./map-forms.js";
import { tierOf } from "./types.js";
import { buildTerrain, heightsOf, boxAt, PLOT, SEA } from "./world-geo.js";
import { PAT, tone } from "./world-mesh.js";
import { footOf, roofOf, rowOf, tallOf, topOf, SMOKES } from "./world-models.js";
import { SOPHIA_SCALE } from "./world-sophia.js";

const SLAB = 0xcdbf9f, JOINT = 0xa99a7c, QUAY = 0xc7b793, MOAT = 0x4a93a0, YARD = 0xd9c794, COURT = 0xcbb27c, MARBLE = 0xeadfc4, GOLD = 0xe0ad2f, PLAN = 0x2f6db5, DIRT = 0xb79a63;
const DISTRICTS = [0x9fb27f, 0xb79fc0, 0x8fb0be, 0xd6b672, 0xc99c8c];
const M = 1 / PLOT;                      // one metre, in plots
const MOST_TREES = 6800;
const LAYER = 0.07;                      // between one paving and the next
const TILE = 0xa8623f;
const WORLD = { x: 0, y: 0, a: 0, c: 1, s: 0 };

// A house has its door on the street its block has on that side. In quarter turns.
function turnOf(n) {
  const p = n.parent, row = p && p.streets && p.frame === n.frame ? Math.round((n.y - p.y - p.margin) / (BLOCK + STREET)) % 2 : 1;
  return row < 0.5 ? 2 : 0;
}
// doorsOf is the light on the street before each building that works, for the
// night: narrow at the door and wide further out. What is being built has a
// little. What has failed or is stopped has none, and nor has scenery.
const DOOR = [[-1, 0], [-1, 1], [1, 1], [1, 0]], OUT = 13.4, REACH = 18, HALF = 13; // in metres
export function doorsOf(town) {
  const out = [], seen = new Set();
  for (const it of town.items) {
    if (!it.main || !it.node || !it.lit || seen.has(it.node.key)) continue;
    seen.add(it.node.key);
    const x = it.node.at.x * PLOT, z = it.node.at.y * PLOT;
    out.push({ node: it.node, lit: it.lit, on: DOOR.map(([u, v]) => { const a = u * HALF, b = OUT + v * REACH, X = x + a * it.c + b * it.s, Z = z + b * it.c - a * it.s; return { u, v, x: X, z: Z, y: Math.max(0, town.terrain.at(X / PLOT, Z / PLOT)) + 0.9 }; }) });
  }
  return out;
}
// frontOf is how the camera is turned that looks at its door, a little from the side.
export const frontOf = (n) => (turnOf(n) * Math.PI) / 2 - n.frame.a - Math.PI / 4 + 0.35;

export function buildTown(model, ruins = []) {
  const terrain = buildTerrain(model);
  const items = [], ground = [], boxes = [], smokes = [], kitchens = [], plots = [];
  // stand puts a model at a place of a frame, and turns it with the frame.
  // `c` and `s` are how the model's own x and z lie in the world.
  const stand = (F, kind, x, y, extra = {}) => {
    const p = outOf(F, x, y), it = { kind, x: p.x, y: p.y, up: 0, turn: 0, scale: 1, tall: 1, roof: 0, v: 0, node: null, lit: 0, alpha: 1, grime: 0, ...extra }, a = (it.turn * Math.PI) / 2 - F.a;
    it.c = Math.cos(a); it.s = Math.sin(a); items.push(it); return it;
  };
  // Every paving lies a little above the one it is on.
  const pave = (F, x, y, w, h, color, pat = 0, layer = 1, extra = {}) => { if (w > 0 && h > 0) ground.push({ p: [outOf(F, x, y), outOf(F, x, y + h), outOf(F, x + w, y + h), outOf(F, x + w, y)], lie: F.a, color, pat, up: layer * LAYER, ...extra }); };
  const frame = (F, x, y, w, h, wide, color, layer, pat = 0) => { const b = wide * M; pave(F, x, y, w, b, color, pat, layer); pave(F, x, y + h - b, w, b, color, pat, layer); pave(F, x, y + b, b, h - 2 * b, color, pat, layer); pave(F, x + w - b, y + b, b, h - 2 * b, color, pat, layer); };
  const dashes = (F, x, y, w, h, color, layer) => { const s = 2.4 * M, b = 0.5 * M; for (let a = 0; a < w; a += 2 * s) for (const e of [0, h - b]) pave(F, x + a, y + e, Math.min(s, w - a), b, color, 0, layer); for (let a = 0; a < h; a += 2 * s) for (const e of [0, w - b]) pave(F, x + e, y + a, b, Math.min(s, h - a), color, 0, layer); };
  const solid = (F, x, y, w, h, top, node, extra = {}) => boxes.push(boxAt(F, x, y, w, h, top, node, extra));
  // band is a strip of paving along a winding line, between two distances to
  // the side of it. Where the ground is not level it goes up and down with it.
  const band = (pts, from, to, color, pat, layer, extra = {}) => {
    const a = beside(pts, from), b = beside(pts, to);
    for (let i = 1; i < pts.length; i++) ground.push({ p: [a[i - 1], b[i - 1], b[i], a[i]], lie: Math.atan2(pts[i].y - pts[i - 1].y, pts[i].x - pts[i - 1].x), color, pat, up: layer * LAYER, ...extra });
  };
  // along calls fn with a frame every so many plots of a line, x going on.
  const along = (pts, step, fn, start = step / 2) => {
    let run = start, i = 0;
    for (let k = 1; k < pts.length; k++) {
      const a = pts[k - 1], b = pts[k], d = Math.hypot(b.x - a.x, b.y - a.y), t = Math.atan2(b.y - a.y, b.x - a.x);
      while (run <= d) { fn({ x: a.x + ((b.x - a.x) * run) / d, y: a.y + ((b.y - a.y) * run) / d, a: t, c: Math.cos(t), s: Math.sin(t) }, i++); run += step; }
      run -= d;
    }
  };

  // house stands a plain house with its middle in the middle of a frame, and
  // square a little open place. Where each goes was settled with the layout.
  function house(F, x, y, h, up = 0) {
    // Not where a ruin lies: the lot is empty for as long as it does.
    if (ruins.length) { const at = outOf(F, x, y); if (ruins.some((r) => Math.hypot(r.world.x - at.x, r.world.y - at.y) < 0.5 + h.size / 2)) return; }
    const tall = 0.63 + ((h.k >>> 4) % 100) / 300, half = h.size / 2 - 0.03;
    // Here and there a lot is a parish church's, or a bath house's.
    const of = h.size > 0.94 && h.size <= 1.1 ? (h.k >>> 6) % 61 : -1, other = of === 7 || of === 23 ? "parish0" : of === 41 ? "parish1" : of === 53 ? "bathhouse" : "";
    if (other) { stand(F, other, x, y, { turn: (h.k >>> 11) % 4, scale: 1, tall: 1, up }); solid(F, x - half, y - half, 2 * half, 2 * half, up + 10, null); return; }
    // A broad house is broad, and no higher than the rest of the city.
    const it = stand(F, "tenement", x, y, { v: h.k % 6, turn: (h.k >>> 11) % 4, scale: h.size, tall: h.size > 1.1 ? (tall || 1) / h.size : tall, up });
    solid(F, x - half, y - half, 2 * half, 2 * half, up + 21 * h.size * tall, null);
    // One kitchen in twelve has its fire lit.
    if ((h.k >>> 13) % 12 === 0) kitchens.push({ node: null, x: it.x - 0.2, y: it.y - 0.1, up: up + 20 * h.size * tall });
  }
  function square(F, x, y, k, n, layer) {
    const inn = n.building ? 1 + (k % 2) * 2 : k % 5;
    pave(F, x - 0.46, y - 0.46, 0.92, 0.92, inn === 1 ? 0x9a9a55 : MARBLE, inn === 1 ? 0 : PAT.ashlar, layer);
    if (inn === 1) for (let i = 0; i < 9; i++) stand(F, "olive", x - 0.3 + 0.3 * (i % 3), y - 0.3 + 0.3 * Math.floor(i / 3), { scale: 0.9 + ((k >>> i) % 10) / 30, turn: i % 4 });   // an orchard
    else if (inn === 2 || inn === 4) for (let i = 0; i < 6; i++) stand(F, "stall", x - 0.3 + 0.3 * (i % 3), y - 0.2 + 0.4 * Math.floor(i / 3), { v: (k + i) % 6, turn: i > 2 ? 2 : 0, scale: 1.15 });
    else { stand(F, "fountain", x, y, { scale: 1.3 }); for (const [a, b] of [[-0.34, -0.34], [0.34, -0.34], [-0.34, 0.34], [0.34, 0.34]]) stand(F, inn ? "pine" : "tree", x + a, y + b); }
  }
  function fill(n, layer) {
    const m = n.margin;
    for (const f of n.fabric) house(n.frame, n.x + m + f.x + 0.5 + f.dx, n.y + m + f.y + 0.5 + f.dy, f);
    for (const [x, y, k] of n.squares) square(n.frame, n.x + m + x + 0.5, n.y + m + y + 0.5, k, n, layer);
  }

  function city(n) {
    const t = tableOf(n.cloud), F = n.frame, big = Boolean(n.landmark);
    // Trodden earth and stone under everything, and a street round the edge.
    const floor = tone(t.GROUND, -0.1);
    // It stops short of the harbours, which are cut into it.
    const many = 180, rimAt = (i) => {
      const t = (i / many) * Math.PI * 2, dx = Math.sin(t) * n.b, dy = Math.cos(t) * n.a, d = Math.hypot(dx, dy) || 1, ux = dx / d, uy = dy / d; let far = d * n.rim(t);
      for (const b of n.basins) { const q = { x: (b.x - F.x) * F.c + (b.y - F.y) * F.s, y: (b.y - F.y) * F.c - (b.x - F.x) * F.s }, on = q.x * ux + q.y * uy, off = Math.abs(q.x * uy - q.y * ux), r = b.r + 0.2; if (on > 0 && off < r) far = Math.min(far, on - Math.sqrt(r * r - off * off)); }
      return outOf(F, ux * far, uy * far);
    };
    for (let i = 0; i < many; i++) ground.push({ p: [n.mid, rimAt(i + 1), rimAt(i)], lie: F.a, color: floor, pat: PAT.ashlar, up: LAYER });
    if (n.quay && n.quay.length > 1) {
      band(n.quay, -1.5, 0, QUAY, PAT.ashlar, 2, { skirt: 5 }); band(n.quay, -0.1, 0.02, MARBLE, PAT.ashlar, 3);
      along(n.quay, 1.4, (q) => stand(q, "bollard", 0, -0.13));
      for (const b of n.basins || []) for (const m of b.moles || []) { band(m, -0.3, 0.3, QUAY, PAT.ashlar, 3, { skirt: 6 }); const e = m[m.length - 1]; if (!n.absent) stand({ ...WORLD, x: e.x, y: e.y }, "beacon", 0, 0, { up: 0.2, lit: 1 }); }
    }
    if (n.absent) return;
    if (n.mark) monumentsOf(n, t);
    // Cranes, stalls and moored ships along the harbour front.
    if (n.quay) {
      along(n.quay, 4.6, (q, i) => {
        // The shore bends, so whatever stands to one side is asked for its ground.
        const dry = (x, y) => { const p = outOf(q, x, y); return terrain.shore(p.x, p.y) < -0.45; };
        stand(q, "crane", 0, -0.3, { turn: 3, scale: 1.2 }); if (dry(1.5, -0.95)) stand(q, "stall", 1.5, -0.95, { v: i % 6, scale: 1.2 }); if (dry(2.6, -0.8)) stand(q, "cart", 2.6, -0.8, { v: i % 3 });
        for (const [x, y] of [[0.7, -0.5], [0.95, -0.55], [0.8, -0.72], [-0.7, -0.6], [-0.9, -0.48]]) if (dry(x, y)) stand(q, "goods", x, y, { v: (i * 3 + Math.round(x * 9)) & 3, turn: i % 4 });
        if (!moored(q, 0.75)) stand(q, i % 4 === 2 ? "galley" : "ship", 0.6, 0.55, { up: SEA, scale: 1.6 });
      }, 3);
      for (const b of n.basins || []) for (let i = 0; i < 4; i++) { const a = i * 1.6 + b.r, r = b.r * (0.2 + 0.4 * ((i * 0.37) % 1)); if (terrain.shore(b.x + Math.cos(a) * r, b.y + Math.sin(a) * r) > 0.8) stand({ ...WORLD, x: b.x, y: b.y }, i % 2 ? "ship" : "boat", Math.cos(a) * r, Math.sin(a) * r, { up: SEA, scale: 1.5, turn: i }); }
    }
    for (const r of n.roads) {
      band(r.pts, -r.w * 0.56, r.w * 0.56, r.grand ? 0xd8c8a4 : SLAB, PAT.ashlar, 2);
      if (r.grand) band(r.pts, -0.06, 0.06, MARBLE, PAT.ashlar, 3);
    }
    avenueOf(n, t, big);
    // The banner of the cloud goes round the city, on poles at its edge.
    const edge = n.poly.map((p, i) => ({ p, i })).filter(({ i }) => i % 3 === 0);
    for (const { p } of edge) { const q = { x: p.x + (n.mid.x - p.x) * 0.012, y: p.y + (n.mid.y - p.y) * 0.012 }; if (!n.basins.some((b) => Math.hypot(q.x - b.x, q.y - b.y) < b.r + 0.3)) stand({ ...WORLD, x: q.x, y: q.y, a: F.a }, "standard", 0, 0, { roof: t.BANNER, scale: 1.5 }); }
    if (big) {
      const G = n.landmark.frame, k = SOPHIA_SCALE, w = n.landmark.w, h = n.landmark.h;
      pave(G, -w / 2 - 0.3, -h / 2 - 0.3, w + 0.6, h + 0.6, MARBLE, PAT.ashlar, 2); frame(G, -w / 2 - 0.3, -h / 2 - 0.3, w + 0.6, h + 0.6, 1.2, GOLD, 3, PAT.gold);
      stand(G, n.landmark.kind, 0, 0, { roof: t.ROOF, node: n, lit: 1, great: true, scale: k });
      // It is stepped, so that the camera can go round close to its walls.
      for (const [x, y, w2, h2, top] of [[-27, -40, 72, 80, 24], [-55, -32, 30, 64, 11], [-14, -29, 50, 58, 41], [-8, -20, 38, 40, 58]]) solid(G, x * k * M, y * k * M, w2 * k * M, h2 * k * M, top * k, n, { great: true });
      quarterOf(n, t);
    }
    for (const h of n.fabric) house(h, 0, 0, h);
    for (const q of n.squares) square(q, 0, 0, q.k, n, 2);
  }
  // Is a pier in the way of a ship at the quay?
  const piers = [...model.nodes.values()].filter((c) => c.zone === "shore" && c.frame);
  const moored = (q, r) => { const p = outOf(q, 0.6, 0.55); return piers.some((c) => Math.hypot(c.mid.x - p.x, c.mid.y - p.y) < r + 0.5 || Math.hypot(c.pier.root.x - p.x, c.pier.root.y - p.y) < r); };

  // The great avenue between its covered walks, with the banners of the city,
  // stalls, lamps and carts. A smaller city has trees along its own.
  function avenueOf(n, t, big) {
    const pts = n.avenue.pts, clear = (p, r) => !n.monuments.some((m) => { const x = (p.x - m.mid.x) * m.frame.c + (p.y - m.mid.y) * m.frame.s, y = (p.y - m.mid.y) * m.frame.c - (p.x - m.mid.x) * m.frame.s; return Math.abs(x) < m.w / 2 + r && Math.abs(y) < m.h / 2 + r; }) && n.gap(p.x, p.y) < -0.4;
    along(pts, 1, (q, i) => {
      if (!clear(q, 0.35)) return;
      if (big) for (const [y, turn] of [[-0.57, 0], [0.57, 2]]) { stand(q, "stoa", 0, y, { turn, roof: TILE }); solid(q, -0.5, y - 0.09, 1, 0.18, 11, null); }
      else for (const y of [-0.42, 0.42]) stand(q, i % 3 ? "tree" : "lamp", 0.2, y, { lit: 1 });
      if (!big) return;
      if (i % 3 === 1) stand(q, "standards", 0, 0, { turn: 1, roof: t.BANNER, scale: 0.86 });
      else for (const y of [-0.27, 0.27]) { const k = hash32(n.key + i, Math.round(y * 50)); if (k % 3) stand(q, "stall", ((k >>> 5) % 10) / 20 - 0.25, y, { v: k % 6, turn: y < 0 ? 0 : 2, scale: 1.1 }); }
      for (const y of [-0.4, 0.4]) stand(q, "lamp", 0.48, y, { lit: 1 });
      if (i % 7 === 3) stand(q, "cart", 0.1, 0.12, { v: i % 3 });
    });
  }

  // The capital's monuments. All of them are scenery.
  const TOPS = { terraces: [[0, 0, 1, 0.42, 26], [0, 0.42, 1, 0.36, 15], [0, 0.78, 1, 0.22, 6]], arena: [[0, 0, 0.21, 1, 27], [0.79, 0, 0.21, 1, 27], [0.21, 0, 0.58, 0.09, 27], [0.21, 0.94, 0.58, 0.06, 15]], cisterna: [[0, 0, 1, 1, 5]], augustaion: [[0.62, 0.05, 0.14, 0.75, 24]], horreum: [[0.03, 0.1, 0.94, 0.72, 27]],
    basilike: [[0, 0, 1, 0.17, 15], [0, 0.83, 1, 0.17, 15], [0, 0.17, 0.09, 0.66, 15], [0.91, 0.17, 0.09, 0.66, 15]] };
  function monumentsOf(n, t) {
    for (const p of n.monuments) {
      // A city's own landmark is the city, to whoever clicks on it.
      const own = n.mark && p.kind === n.mark.kind ? n : null;
      if (p.kind !== "augustaion") pave(p.frame, -p.w / 2 + 0.04, -p.h / 2 + 0.04, p.w - 0.08, p.h - 0.08, YARD, PAT.ashlar, 2);
      stand(p.frame, p.kind, 0, 0, { roof: tone(parseInt(String(t.ROOF).slice(1), 16) || 0, 0), monument: true, node: own });
      for (const [x, y, w, h, top] of TOPS[p.kind] || []) solid(p.frame, (x - 0.5) * p.w, (y - 0.5) * p.h, w * p.w, h * p.h, top, own);
    }
  }
  function quarterOf(n, t) {
    monumentsOf(n, t);
    // The aqueduct comes in over the hills, its water level all the way.
    along(n.aqueduct, 1, (q) => {
      const up = Math.max(0, terrain.at(q.x, q.y) * 0.8 - 3);
      if (terrain.shore(q.x, q.y) > 0.1) return;
      stand(q, "valens", 0, 0, { up }); solid(q, -0.5, -0.12, 1, 0.24, up + 36, null);
    });
  }

  // Land walls after Theodosius: a high inner wall with towers, a lower one
  // before it, and a moat.
  function network(n) {
    const F = n.frame;
    const ghost = Boolean(n.r && n.r.ghost), roof = tableOf(n.cloud).ROOF, own = { node: n, roof, alpha: ghost ? 0.45 : 1, lit: ghost ? 0 : 1 };
    const f = n.gates.front, s = n.gates.side, X = n.x + n.w, Y = n.y + n.h;
    for (const [x, y, w, h] of [[n.x, Y + 0.5, f, 0.2], [n.x + f + 1, Y + 0.5, n.w - f - 0.3, 0.2], [X + 0.5, n.y, 0.2, s], [X + 0.5, n.y + s + 1, 0.2, n.h - s - 0.3]]) {
      pave(F, x, y, w, h, MOAT, PAT.water, 4); frame(F, x - M, y - M, w + 2 * M, h + 2 * M, 1, MARBLE, 5, PAT.ashlar);
    }
    // A road goes out through each gate.
    pave(F, n.x + f + 0.36, Y - 0.6, 0.28, 1.5, SLAB, PAT.ashlar, 4); pave(F, X - 0.6, n.y + s + 0.36, 1.5, 0.28, SLAB, PAT.ashlar, 4);
    pave(F, n.x, n.y, n.w, n.h, SLAB, PAT.ashlar, 2);
    if (ghost) dashes(F, n.x + 0.2, n.y + 0.2, n.w - 0.4, n.h - 0.4, PLAN, 5);
    for (let i = 0; i < n.w; i++) {
      stand(F, "wall", n.x + i + 0.5, n.y, { ...own, turn: 2 });
      if (i === f) stand(F, "gate", n.x + i + 0.5, Y, own); else { stand(F, "wall", n.x + i + 0.5, Y, own); stand(F, "outer", n.x + i + 0.5, Y + 0.33, own); }
      if (i && i % 3 === 0) { if (i !== f && i !== f + 1) stand(F, "tower", n.x + i, Y, own); stand(F, "tower", n.x + i, n.y, { ...own, turn: 2 }); }
    }
    for (let i = 0; i < n.h; i++) {
      stand(F, "wall", n.x, n.y + i + 0.5, { ...own, turn: 3 });
      if (i === s) stand(F, "gate", X, n.y + i + 0.5, { ...own, turn: 1 }); else { stand(F, "wall", X, n.y + i + 0.5, { ...own, turn: 1 }); stand(F, "outer", X + 0.33, n.y + i + 0.5, { ...own, turn: 1 }); }
      if (i && i % 3 === 0) { if (i !== s && i !== s + 1) stand(F, "tower", X, n.y + i, { ...own, turn: 1 }); stand(F, "tower", n.x, n.y + i, { ...own, turn: 3 }); }
    }
    for (const [x, y] of [[0, 0], [n.w, 0], [0, n.h], [n.w, n.h]]) stand(F, "bastion", n.x + x, n.y + y, own);
    const d = 0.16, gap = 0.15, top = 31, side = { wall: true };
    solid(F, n.x - d, n.y - d, n.w + 2 * d, 2 * d, top, n, side); solid(F, n.x - d, n.y, 2 * d, n.h, top, n, side);
    solid(F, n.x - d, Y - d, f + d + 0.5 - gap, 2 * d, top, n, side); solid(F, n.x + f + 0.5 + gap, Y - d, n.w - f - 0.5 - gap + d, 2 * d, top, n, side);
    solid(F, X - d, n.y, 2 * d, s + 0.5 - gap, top, n, side); solid(F, X - d, n.y + s + 0.5 + gap, 2 * d, n.h - s - 0.5 - gap, top, n, side);
    if (ghost) return;
    fill(n, 3);
    // Along the inside of the walls the garrison has its carts, its stores and
    // its shade, and the people of the quarter their market.
    const inner = (x, y, turn, k) => { if (k % 7 < 6) stand(F, ["tree", "stall", "cart", "pine", "stall", "lamp"][k % 7], x, y, { turn, v: (k >>> 4) % 6, lit: 1, scale: 1.15 }); };
    for (let i = 0; i < n.w - 1; i++) { if (Math.abs(i - f) > 1) inner(n.x + i + 1, Y - 0.42, 2, hash32(n.key, i)); inner(n.x + i + 1, n.y + 0.42, 0, hash32(n.key, 200 + i)); }
    for (let i = 1; i < n.h - 2; i++) { if (Math.abs(i - s) > 1) inner(X - 0.42, n.y + i + 1, 3, hash32(n.key, 400 + i)); inner(n.x + 0.42, n.y + i + 1, 1, hash32(n.key, 600 + i)); }
  }


  // A district or a ward: blocks of houses with streets between.
  function quarter(n, deep) {
    const F = n.frame;
    const ghost = Boolean(n.r && n.r.ghost), district = n.kind === "district", m = n.margin, step = BLOCK + STREET, L = deep ? 3 : 2;
    const color = district ? DISTRICTS[hash32(n.key) % DISTRICTS.length] : YARD;
    pave(F, n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, SLAB, PAT.ashlar, L);
    if (n.streets) for (let i = 0; i < n.side; i += BLOCK) for (let j = 0; j < n.deep; j += BLOCK) {
      const x = n.x + m + (i / BLOCK) * step, y = n.y + m + (j / BLOCK) * step, w = Math.min(BLOCK, n.side - i), h = Math.min(BLOCK, n.deep - j);
      pave(F, x, y, w, h, color, PAT.plain, L + 1); frame(F, x, y, w, h, 0.6, JOINT, L + 2);
    }
    if (ghost) dashes(F, n.x + 0.06, n.y + 0.06, n.w - 0.12, n.h - 0.12, PLAN, L + 3);
    else { if (district) { frame(F, n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, 1.4, tone(color, -0.45), L + 2); frame(F, n.x + 0.13, n.y + 0.13, n.w - 0.26, n.h - 0.26, 0.6, GOLD, L + 2); } fill(n, L + 2); }
    if (district) stand(F, "stele", n.x + n.w - 0.24, n.y + n.h - 0.24, { node: n, alpha: ghost ? 0.5 : 1 });
  }


  function building(n, deep) {
    const { x, y } = n.spot, state = n.status.state, cx = x + 0.5, cy = y + 0.5, L = deep ? 6 : 5, F = n.frame;
    if (n.zone === "shore") pave(F, -n.w / 2, -n.pier.off - 0.3, n.w, n.pier.off + n.h / 2 + 0.36, QUAY, PAT.ashlar, 3, { skirt: 5 });
    else if (n.zone === "beyond") { pave(F, n.x - 0.15, n.y - 0.15, n.w + 0.3, n.h + 0.3, YARD, PAT.plain, 1); frame(F, n.x - 0.15, n.y - 0.15, n.w + 0.3, n.h + 0.3, 1, JOINT, 2); }
    if (n.children.length) {
      pave(F, n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, COURT, PAT.ashlar, L); frame(F, n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, 1, 0x7d3a24, L + 1);
      fill(n, L + 1);
    }
    // What Nimbus only keeps on record, with nothing behind it, is a little
    // transparent and stands on a dashed plot.
    const stored = Boolean(n.r && !n.r.ghost && tierOf(n.r) === "state");
    if (state === "planned" || stored) dashes(F, x + 0.03, y + 0.03, 0.94, 0.94, state === "planned" ? PLAN : 0x6d5b4a, L + 2);
    const own = { node: n, turn: turnOf(n), alpha: { planned: 0.5, deleting: 0.5 }[state] || (stored ? 0.74 : 1) };
    const up = footOf(n), tall = tallOf(n);
    if (up) stand(F, "plinth", cx, cy, { ...own, grime: 0, foot: true });
    // One house, or as many as the resource is of.
    const { row: rows } = rowOf(n);
    for (const h of rows) stand(F, n.kind, cx + h.x * M, cy + h.y * M, { ...own, up, scale: h.k, tall: tall / h.k, roof: tableOf(n.cloud).ROOF, v: n.kind === "house" ? hash32(n.key) % 3 : formOf(n).v, lit: state === "ok" ? 1 : state === "creating" ? 0.25 : 0, grime: state === "failed" ? 0.55 : state === "stopped" ? 0.4 : 0, main: true });
    if (state === "deleting") stand(F, "ruins", cx, cy, { ...own, up });
    if (state === "creating") stand(F, "scaffold", cx, cy, { ...own, up, tall: tall * 1.25, alpha: 1 });
    const top = roofOf(n);
    if (state === "failed") smokes.push({ node: n, x: n.at.x, y: n.at.y, up: top * 0.8, dark: true });
    else if (state === "ok" && SMOKES[n.kind]) { const [a, b, h] = SMOKES[n.kind], { x: ox, y: oy, k } = rows[0], s = own.turn ? -k : k, q = outOf(F, cx + (ox + a * s) * M, cy + (oy + b * s) * M); smokes.push({ node: n, x: q.x, y: q.y, up: up + h * tall }); }
    // Scaffolding and its crane stand in the way as much as walls do.
    solid(F, x + 0.06, y + 0.06, 0.88, 0.88, state === "creating" ? Math.max(top, up + topOf("scaffold") * tall * 1.25) : top, n);
    const p0 = outOf(F, cx, cy), a0 = (own.turn * Math.PI) / 2 - F.a;
    plots.push({ node: n, X: p0.x * PLOT, Z: p0.y * PLOT, c: Math.cos(a0), s: Math.sin(a0), alpha: own.alpha, top });
  }

  const walk = (n, deep) => {
    if (n.absent) {
      // Only the plan of what this run will build, or has pulled down.
      if (!n.building && n.kind !== "city") { dashes(n.frame, n.x + 0.1, n.y + 0.1, n.w - 0.2, n.h - 0.2, 0x8a7750, 3); }
      for (const c of n.children) walk(c, deep);
      return;
    }
    if (n.kind === "city") city(n);
    else if (n.kind === "network") network(n);
    else if (n.kind === "district" || n.kind === "ward") quarter(n, deep);
    else if (n.building) building(n, deep);
    for (const c of n.children) walk(c, deep || n.kind === "network");
  };
  for (const c of model.empire.children) walk(c, false);

  // Country roads, up hill and down: scenery, and nobody's connection.
  for (const r of model.roads) band(r.pts, -r.w / 2, r.w / 2, DIRT, PAT.plain, 5, { drape: true });
  // The suburbs, on whatever ground there is.
  const housed = new Set(), cell = (x, y) => Math.floor(x) + "," + Math.floor(y);
  for (const h of model.suburbs) {
    if (h.city.absent) continue;
    housed.add(cell(h.x, h.y));
    const at = [[-0.5, -0.5], [0.5, -0.5], [-0.5, 0.5], [0.5, 0.5]].map(([a, b]) => { const p = outOf(h, a, b); return terrain.at(p.x, p.y); }), low = Math.min(...at), high = Math.max(...at);
    if (high - low < 9) house(h, 0, 0, h, (low + high) / 2 - 0.3); else for (let i = 0; i < 3; i++) { const p = outOf(h, 0.3 * (i - 1), 0.2 * (i % 2)); stand(WORLD, "tree", p.x, p.y, { up: terrain.at(p.x, p.y) - 0.3 }); }
  }
  // Farms by the country roads, each with its own few trees.
  for (const r of model.roads) for (const [q, i] of every(r.pts, 4.2, along)) {
    const k = hash32("farm" + r.pts.length, i), side = k % 2 ? 1 : -1, p = outOf(q, 0, side * (1.2 + ((k >>> 3) % 100) / 60));
    if (k % 5 > 2 || terrain.shore(p.x, p.y) > -2 || terrain.away(p.x, p.y) < 1.5 || housed.has(cell(p.x, p.y))) continue;
    const near = [[0.4, 0], [-0.4, 0], [0, 0.4], [0, -0.4]].map(([a, b]) => terrain.at(p.x + a, p.y + b)); if (Math.max(...near) - Math.min(...near) > 6) continue;
    housed.add(cell(p.x, p.y));
    stand({ ...q, x: p.x, y: p.y }, "farm", 0, 0, { turn: side > 0 ? 2 : 0, v: k % 3, up: Math.min(...near) });
    solid({ ...q, x: p.x, y: p.y }, -0.35, -0.3, 0.7, 0.6, Math.min(...near) + 9, null);
  }
  // The city's lighthouse, on a rock before the point.
  const capital = model.empire.children.find((c) => c.landmark && !c.absent);
  if (capital) stand({ ...capital.frame, ...lighthouseOf(capital) }, "pharos", 0, 0, { lit: 1, beam: true });

  for (const r of ruins) stand({ ...WORLD, x: r.world.x, y: r.world.y, a: r.turn || 0 }, "ruins", 0, 0, { ruin: true });

  // Groves and pines in the country, thinner the farther out.
  const e = model.empire, wide = e.w + 90, high = e.h + 90, roads = new Set();
  for (const r of model.roads) for (const p of r.pts) for (const a of [-0.6, 0.6]) for (const b of [-0.6, 0.6]) roads.add(cell(p.x + a, p.y + b));
  for (const c of model.empire.children) if (c.aqueduct) for (const p of c.aqueduct) roads.add(cell(p.x, p.y));
  let trees = 0;
  for (let i = 0; i < 42000 && trees < MOST_TREES; i++) {
    const x = e.x - 60 + (hash32("grove", 2 * i) / 2 ** 32) * wide, y = e.y - 60 + (hash32("grove", 2 * i + 1) / 2 ** 32) * high;
    const out = terrain.shore(x, y), far = terrain.away(x, y);
    if (out > -0.6 || far < 0.8 || housed.has(cell(x, y)) || roads.has(cell(x, y)) || terrain.noise(x / 5, y / 5, 9) < 0.5) continue;
    const up = terrain.at(x, y), kind = up > 24 ? "pine" : terrain.noise(x / 9, y / 9, 11) < 0.55 ? "olive" : hash32(i, 3) % 3 ? "tree" : "pine";
    stand(WORLD, kind, x, y, { up: up - 0.3, scale: 0.8 + (hash32(i, 4) % 100) / 130, turn: hash32(i, 5) % 4 }); trees++;
  }
  return { items, ground, boxes, plots, smokes: smokes.concat(kitchens), terrain, heights: heightsOf(boxes, terrain) };
}
const every = (pts, step, along) => { const out = []; along(pts, step, (q, i) => out.push([q, i])); return out; };
// Before the point, a little to the left of the avenue's end.
export const lighthouseOf = (c) => outOf(c.frame, -c.b * 0.42, c.a + 6.5);
