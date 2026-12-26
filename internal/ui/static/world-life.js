// What moves in the 3D world and stands for nothing: ships, gulls, people in
// the streets. Pure: every position is worked out from the time, so stopping
// the clock stops all of it.
//
// None of it is data, the legend says so, and it is made so that it cannot be
// taken for data: each keeps to one short piece of one street, and nobody
// walks from one resource to another. What a resource really did is a rider,
// which is map-traffic.js.

import { hash32 } from "./map-geo.js";
import { outOf } from "./world-layout.js";
import { curve } from "./world-coast.js";
import { PLOT } from "./world-geo.js";
import { JOINT } from "./world-mesh.js";

const part = (key, seed) => hash32(key, seed) / 2 ** 32;
// there and back again, 0 to 1 to 0
const pace = (t) => { const k = ((t % 2) + 2) % 2; return k < 1 ? k : 2 - k; };
const MOST_CROWD = 1700;
// Who walks about, the common ones more than once.
export const FOLK = ["citizen0", "citizen1", "citizen2", "citizen3", "citizen4", "woman0", "woman1", "bearer", "monk", "soldier", "donkey"];
const CAST = [0, 1, 2, 3, 4, 5, 6, 0, 2, 3, 5, 6, 7, 7, 8, 9, 10];

// `clear` says whether a place of the ground is open.
export function lifeOf(model, clear = () => true) {
  const people = [], gulls = [];
  const add = (key, i, a, b) => {
    const long = Math.hypot(b.x - a.x, b.y - a.y);
    if (people.length >= MOST_CROWD || long < 0.2) return;
    for (const k of [0, 0.25, 0.5, 0.75, 1]) if (!clear(a.x + (b.x - a.x) * k, a.y + (b.y - a.y) * k)) return;
    const who = FOLK[CAST[hash32(key, 700 + i) % CAST.length]];
    people.push({ key, picture: who, a, b, takes: long * (13 + part(key, 800 + i) * 9), beat: part(key, 900 + i) * 2, size: 0.92 + part(key, 1000 + i) * 0.16 });
  };
  for (const c of model.empire.children) {
    if (c.absent) continue;
    // Down the avenue, on both sides of the middle.
    const pts = c.avenue.pts, wide = c.avenue.w;
    for (let i = 0; i < Math.min(460, pts.length * 13); i++) {
      const k = Math.floor(part(c.key, 2000 + i) * (pts.length - 4)), a = pts[k], b = pts[k + 1 + (i % 3)], d = Math.hypot(b.x - a.x, b.y - a.y) || 1, o = (i % 2 ? 1 : -1) * (0.1 + part(c.key, 3000 + i) * 0.3) * wide, nx = -(b.y - a.y) / d, ny = (b.x - a.x) / d;
      add(c.key, 2000 + i, { x: a.x + nx * o, y: a.y + ny * o }, { x: b.x + nx * o, y: b.y + ny * o });
    }
    // Standing about in the forums and before the church.
    for (const p of c.monuments) if (/^(augustaion|constantine|tauri)$/.test(p.kind)) for (let i = 0; i < 80; i++) {
      const key = p.kind + p.y, x = (part(key, i) - 0.5) * (p.w - 1.3), y = (part(key, 100 + i) - 0.5) * (p.h - 1.1), t = part(key, 200 + i) * 6.3;
      add(key, i, outOf(p.frame, x, y), outOf(p.frame, x + Math.cos(t) * 0.45, y + Math.sin(t) * 0.45));
    }
    // On the quays, and in the lanes between the houses.
    for (let i = 0; i < Math.min(170, c.quay.length * 2); i++) { const k = Math.floor(part(c.key, 6000 + i) * (c.quay.length - 3)), o = -0.25 - part(c.key, 6100 + i) * 0.9, at = (q) => ({ x: q.x + q.nx * o, y: q.y + q.ny * o }); if (k >= 0 && c.quay[k + 2]) add(c.key, 6000 + i, at(c.quay[k]), at(c.quay[k + 1 + (i % 2)])); }
    for (let i = 0; i < Math.min(420, c.fabric.length); i++) { const h = c.fabric[hash32(c.key, 7000 + i) % c.fabric.length], y = 0.6, x = part(c.key, 7100 + i) - 0.5; add(c.key, 7000 + i, outOf(h, x - 0.4, y), outOf(h, x + 0.5, y)); }
    // Along the streets round and inside each piece of land.
    const walk = (n) => {
      if (n.absent || !n.frame || n.zone) return;
      if (!n.building) for (let i = 0; i < Math.min(50, (n.w + n.h) * 1.5); i++) {
        const across = i % 2 === 0, long = across ? n.w : n.h, a = part(n.key, 5000 + i) * long * 0.7, b = a + 0.6 + part(n.key, 5200 + i) * long * 0.28, side = i % 4 < 2 ? n.margin * 0.5 : (across ? n.h : n.w) - n.margin * 0.5;
        add(n.key, 5000 + i, outOf(n.frame, n.x + (across ? a : side), n.y + (across ? side : a)), outOf(n.frame, n.x + (across ? b : side), n.y + (across ? side : b)));
      }
      n.children.forEach(walk);
    };
    c.children.forEach(walk);
    // Gulls over the harbours, and flocks over the domes.
    for (const b of c.basins) for (let i = 0; i < 2; i++) gulls.push({ x: b.x, y: b.y, r: 1.5 + i * 1.7, takes: 16 + 7 * i, up: 70 + 60 * i });
    if (c.landmark) for (let i = 0; i < 5; i++) gulls.push({ x: c.landmark.mid.x + (i - 2) * 2, y: c.landmark.mid.y + part("dome", i) * 8 - 4, r: 3 + i, takes: 30 + 6 * i, up: 440 + i * 50 });
  }
  return { people, gulls, ships: shipsOf(model) };
}

// shipsOf lays lanes along the coast, each a line some way out at sea, and
// puts ships on them that go there and back.
function shipsOf(model) {
  const { line, shore } = model.coast, ships = [];
  let out = 0; for (const n of model.nodes.values()) if (n.pier) out = Math.max(out, n.pier.off + 1);
  [5.5, 9, 14, 21].forEach((o, lane) => {
    const off = o + out;
    let run = [];
    const close = () => {
      if (run.length > 6) {
        const path = curve(run, 1.5), many = Math.max(1, Math.round(path.length / (lane ? 34 : 26)));
        for (let i = 0; i < many; i++) { const from = Math.floor((path.length * i) / many), piece = path.slice(from, Math.min(path.length, from + Math.ceil(path.length / many) + 8)); if (piece.length > 5) ships.push({ picture: (i + lane) % 4 === 3 ? "galley" : (i + lane) % 3 === 1 ? "boat" : "ship", path: piece, takes: piece.length * (4 + lane + 2 * part("ship" + lane, i)), beat: part("ship" + lane, 50 + i) * 2 }); }
      }
      run = [];
    };
    for (let i = 6; i < line.length - 6; i += 5) {
      const a = line[i - 4], b = line[i + 4], d = Math.hypot(b.x - a.x, b.y - a.y) || 1, p = { x: line[i].x - ((b.y - a.y) / d) * off, y: line[i].y + ((b.x - a.x) / d) * off }, s = shore(p.x, p.y), was = run[run.length - 1];
      if (d < 1 || s < off * 0.62 || Math.hypot(p.x - model.empire.x - model.empire.w / 2, p.y - model.empire.y - model.empire.h / 2) > Math.max(model.empire.w, model.empire.h) * 0.9 + 30) { close(); continue; }
      if (was && Math.hypot(p.x - was.x, p.y - was.y) < 3) continue;
      if (was && Math.hypot(p.x - was.x, p.y - was.y) > 16) close();
      run.push(p);
    }
    close();
  });
  return ships.filter((s) => s.path.every((p) => shore(p.x, p.y) > 2.4)).slice(0, 44);
}

// Where each is at a time in seconds.
export function shipAt(s, t) {
  const k = pace(t / s.takes + s.beat) * (s.path.length - 1.001), i = Math.floor(k), u = k - i, a = s.path[i], b = s.path[i + 1];
  const back = (((t / s.takes + s.beat) % 2) + 2) % 2 >= 1 ? -1 : 1, d = Math.hypot(b.x - a.x, b.y - a.y) || 1;
  return { x: a.x + (b.x - a.x) * u, y: a.y + (b.y - a.y) * u, dx: ((b.x - a.x) / d) * back, dy: ((b.y - a.y) / d) * back, bob: Math.sin(t * 1.3 + s.beat * 9) * 0.24 };
}
export function gullAt(g, t) {
  const a = (t / g.takes) * Math.PI * 2;
  return { x: g.x + Math.cos(a) * g.r, y: g.y + Math.sin(a) * g.r, up: g.up + Math.sin(t * 0.7 + g.r) * 8 };
}
// Somebody walks to the end of their piece of street, turns round there, and
// walks back. `swing` is how far the legs are apart, as an angle: a step is as
// long as the legs make it, so that no foot slides over the ground.
const TURN = 1.3, STRIDE = 0.42, STEP = 2 * JOINT.leg * Math.tan(STRIDE);
export function personAt(p, t) {
  const leg = p.takes + TURN, all = 2 * leg, at = (((t + p.beat * p.takes) % all) + all) % all, second = at >= leg, into = second ? at - leg : at;
  const dx = p.b.x - p.a.x, dy = p.b.y - p.a.y, d = Math.hypot(dx, dy) || 1, gone = Math.min(1, into / p.takes), k = second ? 1 - gone : gone;
  const round = Math.max(0, into - p.takes) / TURN, a = Math.atan2(dy, dx) + (second ? Math.PI : 0) + round * Math.PI * (p.beat < 1 ? 1 : -1);
  // While they turn they mark time with small steps, two of them.
  const size = d * PLOT, beats = round ? round * 2 : (gone * size) / STEP, wide = round ? 0.3 : Math.min(1, 6 * gone, 6 * (1 - gone) + 0.3), s = Math.sin(beats * Math.PI);
  return { x: p.a.x + dx * k, y: p.a.y + dy * k, dx: Math.cos(a), dy: Math.sin(a), swing: s * STRIDE * wide, up: (1 - Math.abs(s)) * 0.06 * wide };
}
