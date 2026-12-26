// From far off, the connections between two quarters are one ribbon with their
// number on it. Near by, each is its own again. What is chosen, what a filter
// finds and what has failed is never put in one. Pure; world-arcs.js has the
// ribbons themselves.

import { arcOf, footingOver, pointAt } from "./world-arcs.js";
import { ABOVE, mostPlaces } from "./world-labels.js";

// farOff says whether the eye is so far away that quarters are read and not
// houses. A little nearer or farther than the line, it stays as it `was`.
export const farOff = (dist, was) => dist > ABOVE * (was ? 0.86 : 1.06);

// quarterOf is the piece of a city that a place lies in: the network, the
// resource group, or what stands in the city by itself.
export function quarterOf(n) {
  let q = n;
  while (q.parent && q.parent.kind !== "city" && q.kind !== "city") q = q.parent;
  return q;
}

// broken says that a connection itself is not up: its own state says so.
const UP = /^(connected|active|available|succeeded|enabled|provisioned)$/i;
export const broken = (e) => Boolean(e.state) && !UP.test(e.state);
const failed = (n) => Boolean(n && n.status) && n.status.state === "failed";
export const alone = (arc, model) => arc.strength >= 1 || broken(arc.e) || [arc.e.from, arc.e.to, arc.e.via].some((k) => failed(model.nodes.get(k)));

// bundled puts the ribbons that may go together in one for each two quarters.
// The rest are handed on as they are, and so is one that would be by itself.
export function bundled(arcs, model, floor) {
  const out = [], sets = new Map();
  for (const a of arcs) {
    const p = quarterOf(model.nodes.get(a.e.from)), q = quarterOf(model.nodes.get(a.e.to));
    if (p === q || alone(a, model)) { out.push(a); continue; }
    const turned = p.key > q.key, id = turned ? q.key + "\n" + p.key : p.key + "\n" + q.key;
    if (!sets.has(id)) sets.set(id, { id, ends: turned ? [q, p] : [p, q], of: [], back: 0 });
    const s = sets.get(id); s.of.push(a); if (turned) s.back++;
  }
  for (const s of sets.values()) {
    if (s.of.length < 2) { out.push(s.of[0]); continue; }
    // It begins and ends in the middle of the houses that its connections join.
    const mid = (far) => { let x = 0, z = 0; for (const a of s.of) { const back = quarterOf(model.nodes.get(a.e.from)) !== s.ends[0], p = a.pts[back === far ? 0 : a.pts.length - 1]; x += p.x; z += p.z; } return footingOver(x / s.of.length, z / s.of.length, floor); };
    const a = mid(false), b = mid(true), colors = new Set(s.of.map((x) => x.style.color)), all = s.back === s.of.length;
    const pts = arcOf(a, b, floor, 0.06), run = all ? pts.reverse() : pts;
    out.push({
      id: s.id, bundle: s.of, ends: all ? [s.ends[1], s.ends[0]] : s.ends, both: s.back > 0 && !all, pts: run, long: Math.hypot(b.x - a.x, b.z - a.z),
      // In one colour if they are all of one, and else in none of theirs.
      style: colors.size === 1 ? { ...s.of[0].style, dash: [] } : { color: MIXED, dash: [], wide: 3 },
      strength: Math.max(...s.of.map((x) => x.strength)), chosen: false, built: s.of.some((x) => x.built), first: 3, text: String(s.of.length),
    });
  }
  return out;
}
export const MIXED = "#6a3b63";

// thick is how much wider a ribbon of many is than one of one.
export const thick = (arc) => (arc.bundle ? Math.min(2.6, 1.1 + 0.28 * Math.log2(arc.bundle.length)) : 1);

// A seal hangs on a bundle, with how many connections it holds. The largest
// come first and keep a distance, or a hundred of them would hide the city.
// The others show by their thickness how many they are, and get theirs nearer.
export function sealsOf(cam, list, taken, measure) {
  const out = [], most = mostPlaces(cam.view), hits = (b, x) => b.x < x.x + x.w && x.x < b.x + b.w && b.y < x.y + x.h && x.y < b.y + b.h;
  for (const a of list.filter((x) => x.bundle).sort((x, y) => y.bundle.length - x.bundle.length || (x.id < y.id ? -1 : 1))) {
    if (out.length >= most) break;
    const w = Math.max(22, measure(a.text) + 13), h = 22;
    for (const k of [0.5, 0.44, 0.56, 0.38, 0.62, 0.3, 0.7, 0.22, 0.78]) {
      const p = pointAt(a.pts, k), s = cam.see(p.x, p.y, p.z), b = { x: s.x - w / 2, y: s.y - h / 2, w, h };
      if (s.behind || b.x < 4 || b.y < 4 || b.x + w > cam.view.width - 4 || b.y + h > cam.view.height - 4 || taken.some((x) => hits(b, x)) || out.some((x) => Math.hypot(b.x - x.x, b.y - x.y) < 90)) continue;
      out.push({ ...b, text: a.text, color: a.style.color, faint: a.strength < 0.2 }); break;
    }
  }
  return out;
}
