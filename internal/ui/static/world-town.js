// What stands where in the 3D world. Pure: it turns the map's layout, which
// the 2D map uses too, into a list of models, a list of paved pieces of
// ground and a list of boxes to click on and not to fly through.
//
// Plots are plots, as in the layout. Heights are in metres.

import { hash32 } from "./map-geo.js";
import { BLOCK, STREET } from "./map-layout.js";
import { tableOf } from "./map-clouds.js";
import { tierOf } from "./types.js";
import { buildTerrain, heightsOf, PLOT } from "./world-geo.js";
import { PAT, tone } from "./world-mesh.js";
import { topOf } from "./world-models.js";

const SLAB = 0xcdbf9f, JOINT = 0xa99a7c, QUAY = 0xc7b793, MOAT = 0x4a93a0, GRASS = 0x93a354, YARD = 0xd9c794, COURT = 0xcbb27c, MARBLE = 0xeadfc4, GOLD = 0xe0ad2f, PLAN = 0x2f6db5;
const DISTRICTS = [0x9fb27f, 0xb79fc0, 0x8fb0be, 0xd6b672, 0xc99c8c];
const M = 1 / PLOT;                      // one metre, in plots
const MOST_TREES = 2600;
const LAYER = 0.07;                      // between one paving and the next

// The kinds that have a hearth, and where their smoke leaves them, in metres.
export const SMOKES = { house: [-4, -4, 9], workshop: [7, -6, 15], refectory: [-7, -3.4, 13], kiln: [-4, -2, 10.5], baths: [8.6, -7, 13], inn: [-6, -5, 11], mint: [-5.6, -5, 13] };

export function buildTown(model, ruins = []) {
  const terrain = buildTerrain(model);
  const items = [], ground = [], boxes = [], smokes = [], quarters = [];
  const stand = (kind, x, y, extra = {}) => { const it = { kind, x, y, up: 0, turn: 0, scale: 1, roof: 0, v: 0, node: null, lit: 0, alpha: 1, grime: 0, ...extra }; items.push(it); return it; };
  // Every paving lies a little above the one it is on.
  const pave = (x, y, w, h, color, pat = 0, layer = 1, extra = {}) => { if (w > 0 && h > 0) ground.push({ x, y, w, h, color, pat, up: layer * LAYER, ...extra }); };
  const frame = (x, y, w, h, wide, color, layer, pat = 0) => { const b = wide * M; pave(x, y, w, b, color, pat, layer); pave(x, y + h - b, w, b, color, pat, layer); pave(x, y + b, b, h - 2 * b, color, pat, layer); pave(x + w - b, y + b, b, h - 2 * b, color, pat, layer); };
  const dashes = (x, y, w, h, color, layer) => { const s = 2.4 * M, b = 0.5 * M; for (let a = 0; a < w; a += 2 * s) for (const e of [0, h - b]) pave(x + a, y + e, Math.min(s, w - a), b, color, 0, layer); for (let a = 0; a < h; a += 2 * s) for (const e of [0, w - b]) pave(x + e, y + a, b, Math.min(s, h - a), color, 0, layer); };
  const solid = (x, y, w, h, top, node, extra = {}) => boxes.push({ x, y, w, h, top, node, ...extra });

  // gardens fills ground that nobody stands on.
  function gardens(n, some, layer) {
    const m = n.margin;
    let fountain = n.kind === "ward" && n.side >= 3;
    for (const [fx, fy] of (n.free || []).slice(0, 700)) {
      const x = n.x + m + fx, y = n.y + m + fy, k = hash32(n.key + fx + "," + fy) / 2 ** 32, c = { x: x + 0.5, y: y + 0.5 };
      if (fountain && k < 0.5) { stand("fountain", c.x, c.y); fountain = false; continue; }
      if (k > some) { frame(x + 0.14, y + 0.14, 0.72, 0.72, 0.9, 0x8a9a5b, layer); pave(x + 0.3, y + 0.3, 0.4, 0.4, MARBLE, PAT.ashlar, layer); continue; }
      pave(x + 0.07, y + 0.07, 0.86, 0.86, GRASS, 0, layer);
      const kind = k < some * 0.45 ? "tree" : k < some * 0.85 ? "olive" : "pine";
      for (let i = 0; i < 4; i++) stand(kind, x + 0.26 + 0.48 * (i % 2), y + 0.26 + 0.48 * (i >> 1), { scale: 0.75 + ((hash32(k + "g", i) % 100) / 100) * 0.4, turn: i });
    }
  }

  function city(n) {
    const t = tableOf(n.cloud), roof = t.ROOF;
    if (n.y + n.h === 0) { pave(n.x - 0.1, -0.02, n.w + 0.5, 0.42, QUAY, PAT.ashlar, 1, { skirt: 5 }); for (let x = n.x + 0.5; x < 0; x += 1) stand("bollard", x, 0.33); }
    if (n.x + n.w === 0) { pave(-0.02, n.y - 0.1, 0.42, n.h + 0.12, QUAY, PAT.ashlar, 1, { skirt: 5 }); for (let y = n.y + 0.5; y < 0; y += 1) stand("bollard", 0.33, y); }
    pave(n.x, n.y, n.w, n.h, tone(t.GROUND, -0.06), PAT.ashlar, 1);
    frame(n.x, n.y, n.w, n.h, 2.4, t.BANNER, 2); frame(n.x + 3 * M, n.y + 3 * M, n.w - 6 * M, n.h - 6 * M, 0.8, GOLD, 2);
    // The main street along the shore side, with a colonnade behind it.
    pave(n.x + 0.2, n.y + n.h - 0.82, n.w - 0.4, 0.62, SLAB, PAT.ashlar, 2);
    if (!n.absent) {
      for (let i = 0; i < n.w - 1; i++) if (Math.abs(i + 0.9 - n.w / 2) > 0.8) { stand("colonnade", n.x + 0.95 + i, n.y + n.h - 0.96, { roof }); solid(n.x + 0.45 + i, n.y + n.h - 1.08, 1, 0.24, 7, null); }
      for (let i = 1; i < n.h - 1; i++) stand("tree", n.x + n.w - 0.55, n.y + i, { scale: 0.9 });
      for (const [x, y] of [[0.3, n.h - 0.3], [n.w - 0.3, n.h - 0.3], [n.w - 0.3, 0.3], [0.3, 0.3]]) stand("standard", n.x + x, n.y + y, { roof: t.BANNER, scale: 1.5 });
    }
    if (n.landmark && !n.absent) {
      const m = n.landmark, cx = m.x + m.w / 2, cy = m.y + m.h / 2;
      pave(m.x - 0.3, m.y - 0.3, m.w + 0.6, m.h + 0.6, MARBLE, PAT.ashlar, 2); frame(m.x - 0.3, m.y - 0.3, m.w + 0.6, m.h + 0.6, 1.2, GOLD, 3, PAT.gold);
      stand(m.kind, cx, cy, { roof, node: n, lit: 1, great: true });
      // It is stepped, so that the camera can go round close to its walls.
      for (const [x, y, w, h, top] of [[-27, -40, 72, 80, 24], [-55, -32, 30, 64, 11], [-14, -29, 50, 58, 41], [-8, -20, 38, 40, 58]]) solid(cx + x * M, cy + y * M, w * M, h * M, top, n);
    }
    gardens(n, 0.55, 2);
  }

  // Land walls after Theodosius: a high inner wall with towers, a lower one
  // before it, and a moat.
  function network(n) {
    const ghost = Boolean(n.r && n.r.ghost), roof = tableOf(n.cloud).ROOF, own = { node: n, roof, alpha: ghost ? 0.45 : 1, lit: ghost ? 0 : 1 };
    const f = n.gates.front, s = n.gates.side, X = n.x + n.w, Y = n.y + n.h;
    for (const [x, y, w, h] of [[n.x, Y + 0.46, f, 0.2], [n.x + f + 1, Y + 0.46, n.w - f - 0.34, 0.2], [X + 0.46, n.y, 0.2, s], [X + 0.46, n.y + s + 1, 0.2, n.h - s - 0.34]]) {
      pave(x, y, w, h, MOAT, PAT.water, 4); frame(x - M, y - M, w + 2 * M, h + 2 * M, 1, MARBLE, 5, PAT.ashlar);
    }
    // A road goes out through each gate.
    pave(n.x + f + 0.36, Y - 0.6, 0.28, 1.5, SLAB, PAT.ashlar, 4); pave(X - 0.6, n.y + s + 0.36, 1.5, 0.28, SLAB, PAT.ashlar, 4);
    pave(n.x, n.y, n.w, n.h, SLAB, PAT.ashlar, 2);
    if (ghost) dashes(n.x + 0.2, n.y + 0.2, n.w - 0.4, n.h - 0.4, PLAN, 5);
    for (let i = 0; i < n.w; i++) {
      stand("wall", n.x + i + 0.5, n.y, { ...own, turn: 2 });
      if (i === f) stand("gate", n.x + i + 0.5, Y, own); else { stand("wall", n.x + i + 0.5, Y, own); stand("outer", n.x + i + 0.5, Y + 0.3, own); }
      if (i && i % 3 === 0) { if (i !== f && i !== f + 1) stand("tower", n.x + i, Y, own); stand("tower", n.x + i, n.y, { ...own, turn: 2 }); }
    }
    for (let i = 0; i < n.h; i++) {
      stand("wall", n.x, n.y + i + 0.5, { ...own, turn: 3 });
      if (i === s) stand("gate", X, n.y + i + 0.5, { ...own, turn: 1 }); else { stand("wall", X, n.y + i + 0.5, { ...own, turn: 1 }); stand("outer", X + 0.3, n.y + i + 0.5, { ...own, turn: 1 }); }
      if (i && i % 3 === 0) { if (i !== s && i !== s + 1) stand("tower", X, n.y + i, { ...own, turn: 1 }); stand("tower", n.x, n.y + i, { ...own, turn: 3 }); }
    }
    for (const [x, y] of [[0, 0], [n.w, 0], [0, n.h], [n.w, n.h]]) stand("bastion", n.x + x, n.y + y, own);
    const d = 0.12, gap = 0.12, top = 15, side = { wall: true };
    solid(n.x - d, n.y - d, n.w + 2 * d, 2 * d, top, n, side); solid(n.x - d, n.y, 2 * d, n.h, top, n, side);
    solid(n.x - d, Y - d, f + d + 0.5 - gap, 2 * d, top, n, side); solid(n.x + f + 0.5 + gap, Y - d, n.w - f - 0.5 - gap + d, 2 * d, top, n, side);
    solid(X - d, n.y, 2 * d, s + 0.5 - gap, top, n, side); solid(X - d, n.y + s + 0.5 + gap, 2 * d, n.h - s - 0.5 - gap, top, n, side);
    if (!ghost) gardens(n, 0.5, 3);
  }

  // A district or a ward: blocks of houses with streets between.
  function quarter(n, deep) {
    const ghost = Boolean(n.r && n.r.ghost), district = n.kind === "district", m = n.margin, step = BLOCK + STREET, L = deep ? 3 : 2;
    const color = district ? DISTRICTS[hash32(n.key) % DISTRICTS.length] : YARD;
    quarters.push(n);
    pave(n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, SLAB, PAT.ashlar, L);
    if (n.streets) for (let i = 0; i < n.side; i += BLOCK) for (let j = 0; j < n.side; j += BLOCK) {
      const x = n.x + m + (i / BLOCK) * step, y = n.y + m + (j / BLOCK) * step, w = Math.min(BLOCK, n.side - i), h = Math.min(BLOCK, n.side - j);
      pave(x, y, w, h, color, PAT.plain, L + 1); frame(x, y, w, h, 0.6, JOINT, L + 2);
    }
    if (ghost) dashes(n.x + 0.06, n.y + 0.06, n.w - 0.12, n.h - 0.12, PLAN, L + 3);
    else { if (district) { frame(n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, 1.4, tone(color, -0.45), L + 2); frame(n.x + 0.13, n.y + 0.13, n.w - 0.26, n.h - 0.26, 0.6, GOLD, L + 2); } gardens(n, 0.65, L + 2); }
    if (district) stand("stele", n.x + n.w - 0.24, n.y + n.h - 0.24, { node: n, alpha: ghost ? 0.5 : 1 });
  }

  function building(n, deep) {
    const { x, y } = n.spot, state = n.status.state, c = { x: x + 0.5, y: y + 0.5 }, L = deep ? 6 : 5;
    if (n.zone === "shore") {
      const face = n.parent.face === "x";
      if (face) pave(-0.05, n.y - 0.02, n.x + n.w + 0.12, n.h + 0.04, QUAY, PAT.ashlar, 3, { skirt: 5 }); else pave(n.x - 0.02, -0.05, n.w + 0.04, n.y + n.h + 0.12, QUAY, PAT.ashlar, 3, { skirt: 5 });
    } else if (n.zone === "beyond") { pave(n.x - 0.15, n.y - 0.15, n.w + 0.3, n.h + 0.3, YARD, PAT.plain, 1); frame(n.x - 0.15, n.y - 0.15, n.w + 0.3, n.h + 0.3, 1, JOINT, 2); }
    if (n.children.length) {
      pave(n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, COURT, PAT.plain, L); frame(n.x + 0.04, n.y + 0.04, n.w - 0.08, n.h - 0.08, 1, 0x7d3a24, L + 1);
      gardens(n, 0.5, L + 1);
    }
    // What Nimbus only keeps on record, with nothing behind it, is a little
    // transparent and stands on a dashed plot.
    const stored = Boolean(n.r && !n.r.ghost && tierOf(n.r) === "state");
    if (state === "planned" || stored) dashes(x + 0.03, y + 0.03, 0.94, 0.94, state === "planned" ? PLAN : 0x6d5b4a, L + 2);
    // A house has its door on the street its block has on that side.
    const p = n.parent, row = p && p.streets ? (y - p.y - p.margin) % (BLOCK + STREET) : 1;
    const own = { node: n, turn: row < 0.5 ? 2 : 0, alpha: { planned: 0.5, deleting: 0.5 }[state] || (stored ? 0.74 : 1) };
    stand(n.kind, c.x, c.y, { ...own, roof: tableOf(n.cloud).ROOF, v: n.kind === "house" ? hash32(n.key) % 3 : 0, lit: state === "ok" ? 1 : state === "creating" ? 0.25 : 0, grime: state === "failed" ? 0.55 : state === "stopped" ? 0.4 : 0, main: true });
    if (state === "deleting") stand("ruins", c.x, c.y, own);
    if (state === "creating") stand("scaffold", c.x, c.y, { ...own, alpha: 1 });
    const top = topOf(n.kind);
    if (state === "failed") smokes.push({ node: n, x: c.x, y: c.y, up: top * 0.8, dark: true });
    else if (state === "ok" && SMOKES[n.kind]) { const [a, b, h] = SMOKES[n.kind], s = own.turn ? -1 : 1; smokes.push({ node: n, x: c.x + a * s * M, y: c.y + b * s * M, up: h }); }
    solid(x + 0.06, y + 0.06, 0.88, 0.88, top, n);
  }

  const walk = (n, deep) => {
    if (n.absent) {
      // Only the plan of what this run will build, or has pulled down.
      if (!n.building) { dashes(n.x + 0.1, n.y + 0.1, n.w - 0.2, n.h - 0.2, 0x8a7750, 3); }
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
  for (const r of ruins) stand("ruins", r.spot.x + 0.5, r.spot.y + 0.5, { ruin: true });

  // Groves and pines in the country, thinner the farther out.
  const e = model.empire, wide = Math.max(e.w, e.h) + 46;
  let trees = 0;
  for (let i = 0; i < 9000 && trees < MOST_TREES; i++) {
    const a = hash32("grove", 2 * i) / 2 ** 32, b = hash32("grove", 2 * i + 1) / 2 ** 32, x = 1 - a * wide, y = 1 - b * wide;
    const out = terrain.shore(x, y), far = terrain.away(x, y);
    if (out > -0.6 || far < 0.8 || terrain.noise(x / 5, y / 5, 9) < 0.5) continue;
    const up = terrain.at(x, y), kind = up > 24 ? "pine" : terrain.noise(x / 9, y / 9, 11) < 0.55 ? "olive" : hash32(i, 3) % 3 ? "tree" : "pine";
    stand(kind, x, y, { up: up - 0.3, scale: 0.8 + (hash32(i, 4) % 100) / 130, turn: hash32(i, 5) % 4 }); trees++;
  }
  return { items, ground, boxes, smokes, quarters, terrain, heights: heightsOf(boxes, terrain) };
}
