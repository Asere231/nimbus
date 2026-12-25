// The connections of the 3D world. Each is a ribbon through the air, from roof
// to roof, over everything that stands between: most of the time the viewer
// looks down from above, and a line in a street cannot be seen from there.
// Riders still go by the streets. Pure; world-scene.js draws the ribbons.

import { hash32 } from "./map-geo.js";
import { edgeStyle } from "./map-kinds.js";
import { PLOT } from "./world-geo.js";
import { SOPHIA_SCALE } from "./world-sophia.js";
import { roofOf } from "./world-models.js";

export const CLEAR = 9;       // metres a ribbon keeps over a roof
const OVER_LAND = 36;          // over the houses and walls of a quarter
const HIGHEST = 520, ENDS = 0.14; // near its ends it is over its own two houses

// footing is where a ribbon begins or ends: over the roof of a building, over
// the dome for the city she stands for, or over the middle of a piece of land.
export function footing(n, floor) {
  const p = n.landmark ? n.landmark.mid : n.at || n.mid;
  const y = n.landmark ? 64 * SOPHIA_SCALE : n.building && n.at ? roofOf(n) : Math.max(OVER_LAND, floor(p.x, p.y));
  return { x: p.x * PLOT, y: y + 3, z: p.y * PLOT };
}
// footingOver is one over a spot that is no building's: in metres.
export const footingOver = (x, z, floor) => ({ x, y: Math.max(OVER_LAND, floor(x / PLOT, z / PLOT)) + 3, z });

// arcOf is the way from one footing to another. It rises with the distance,
// and more if a roof on the way would touch it. `side` bends it to one side,
// so that two between the same houses are two.
export function arcOf(a, b, floor, side = 0, most = 48) {
  const dx = b.x - a.x, dz = b.z - a.z, d = Math.hypot(dx, dz), n = Math.max(14, Math.min(most, Math.ceil(d / 26))), ux = d ? -dz / d : 0, uz = d ? dx / d : 0;
  const at = (t) => { const s = side * d * 4 * t * (1 - t); return [a.x + dx * t + ux * s, a.z + dz * t + uz * s, a.y + (b.y - a.y) * t]; };
  let high = Math.max(20, Math.min(260, d * 0.2));
  for (let i = 1; i < n; i++) {
    const t = i / n; if (t < ENDS || t > 1 - ENDS) continue;
    const [x, z, y] = at(t);
    high = Math.max(high, Math.min(HIGHEST, (floor(x / PLOT, z / PLOT) + CLEAR - y) / (4 * t * (1 - t))));
  }
  const pts = [];
  for (let i = 0; i <= n; i++) { const t = i / n, [x, z, y] = at(t); pts.push({ x, y: y + 4 * high * t * (1 - t), z }); }
  return pts;
}

// With thousands of ribbons in the air each is thinner, or together they would
// hide the city and take too long to paint. None is left out.
const MANY = 1500;
export const thin = (count) => Math.max(0.34, Math.min(1, Math.sqrt(400 / Math.max(1, count))));

// holds says whether one place has the other in it.
const holds = (n, x) => { for (let p = x.parent; p; p = p.parent) if (p === n) return true; return false; };

// arcsOf are the ribbons of a world's connections, the ones worth a word first:
// the built roads and those between cities, then the longest. What only says
// that a thing is part of another has none: the place it stands in says that.
export function arcsOf(model, links, floor) {
  const out = [], pairs = new Map(), most = links.edges.length > MANY ? 22 : 48;
  for (const e of links.edges) {
    if (e.containment) continue;
    const a = model.nodes.get(e.from), b = model.nodes.get(e.to);
    if (!a || !b || a === b || a.absent || b.absent || !(a.at || a.mid) || !(b.at || b.mid)) continue;
    const pair = e.from < e.to ? e.from + "\n" + e.to : e.to + "\n" + e.from, nth = pairs.get(pair) || 0; pairs.set(pair, nth + 1);
    // The same bend whichever way round it is drawn, and the next to its other side.
    const lean = 0.05 + (hash32(pair) % 5) * 0.012 + Math.floor(nth / 2) * 0.05, side = (nth % 2 ? -1 : 1) * (e.from < e.to ? 1 : -1) * lean;
    const pts = arcOf(footing(a, floor), footing(b, floor), floor, side, most), long = Math.hypot(pts[pts.length - 1].x - pts[0].x, pts[pts.length - 1].z - pts[0].z);
    out.push({ e, pts, long, style: edgeStyle(e.kind), built: Boolean(e.road), inside: holds(a, b) || holds(b, a), first: e.road ? 2 : a.cloud !== b.cloud ? 1 : 0, text: e.kind + (e.state ? `: ${e.state}` : "") });
  }
  return out.sort((a, b) => b.first - a.first || b.long - a.long || (a.e.from + a.e.to + a.text < b.e.from + b.e.to + b.text ? -1 : 1));
}

// pointAt is a point of a ribbon, from 0 to 1.
export function pointAt(pts, k) {
  const v = Math.max(0, Math.min(0.99999, k)) * (pts.length - 1), i = Math.floor(v), u = v - i, a = pts[i], b = pts[i + 1];
  return { x: a.x + (b.x - a.x) * u, y: a.y + (b.y - a.y) * u, z: a.z + (b.z - a.z) * u };
}

// shows says which ribbons there are. One to the place a thing stands in tells
// nothing that the picture does not, so it is there only for the chosen one.
export const shows = (arc, all) => arc.chosen || (!arc.inside && (all || arc.built));

// How strong a ribbon is drawn: quiet when nothing is chosen, so that the city
// is seen, and with a choice or a filter its own full and the others faint, but
// still there. Only a full one has a banner.
export const QUIET = 0.34, FAINT = 0.14;
export function strengthOf(arc, selected, bright = null, model = null) {
  if (selected) return arc.e.from === selected || arc.e.to === selected || arc.e.via === selected ? 1 : FAINT;
  if (bright && !(bright(model.nodes.get(arc.e.from)) || bright(model.nodes.get(arc.e.to)))) return FAINT;
  return bright ? 1 : QUIET;
}

// saidOf is what its banner says: who names whom, as what, and in what state.
// short cuts a name that is too long to read.
export function saidOf(arc, model, short = (t) => t) {
  return `${short(model.nodes.get(arc.e.from).name)}, ${arc.text} → ${short(model.nodes.get(arc.e.to).name)}`;
}
