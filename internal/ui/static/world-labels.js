// Which names float over the 3D world, and where. Pure.
//
// There are few of them and they are large. A building is named when it is
// near enough to be looked at, and its name fades with the distance. What is
// selected is named from anywhere. A place carries its name over its middle
// while it is a fair size on the screen, with the number of what is inside it.
// Nothing is written on another name, on a panel, over Hagia Sophia or over
// the building that is selected. A name that finds no room by its own house is
// left out: a long pole across the picture would say less than it hides.

import { underName } from "./map-kinds.js";
import { middle } from "./map-labels.js";
import { tableOf } from "./map-clouds.js";
import { PLOT } from "./world-geo.js";
import { outOf, within } from "./world-layout.js";
import { roofOf } from "./world-models.js";
import { SOPHIA_SCALE } from "./world-sophia.js";
import { CHIP_H, closeTo, groundOf, openFrom, spotFor } from "./world-chip.js";

export const NAMES_TO = 300;                   // metres
const PLACES_TO = 4200, SIGNS_TO = 950;
const ROOM = { network: 110, ward: 110, district: 120 };   // how wide a place is on the screen when it is named
// From above a quarter is named when it is this wide, in smaller letters, and
// only the largest few are: more would hide the city they are to explain.
export const ABOVE = 900, SMALLER = 50;
export const mostPlaces = (view) => Math.max(5, Math.min(18, Math.round((view.width * view.height) / 78000)));
const RISE = { city: 34, network: 58, ward: 44, district: 40 };
// Places to try for a name with no room over its roof, the nearest first.
const ASIDE = [];
for (let dx = -240; dx <= 240; dx += 30) for (let dy = -150; dy <= 150; dy += 25) if (Math.hypot(dx, dy) <= 240) ASIDE.push([dx, dy]);
ASIDE.sort((a, b) => Math.hypot(...a) - Math.hypot(...b));
const ease = (a, b, v) => { const k = Math.min(1, Math.max(0, (v - a) / (b - a))); return k * k * (3 - 2 * k); };

// labelGrid remembers what part of the screen is taken.
function labelGrid() {
  const out = [], grid = new Map(), cell = 64;
  const boxes = (b, fn) => {
    for (let x = Math.floor(b.x / cell); x <= Math.floor((b.x + b.w) / cell); x++) for (let y = Math.floor(b.y / cell); y <= Math.floor((b.y + b.h) / cell); y++) if (fn(x * 4096 + y)) return true;
    return false;
  };
  const clear = (b) => !boxes(b, (k) => (grid.get(k) || []).some((o) => b.x < o.x + o.w && o.x < b.x + b.w && b.y < o.y + o.h && o.y < b.y + b.h));
  const keep = (b) => { boxes(b, (k) => { if (!grid.has(k)) grid.set(k, []); grid.get(k).push(b); return false; }); };
  return { out, clear, keep, put: (l) => { keep({ x: l.x - 4, y: l.y - 4, w: l.w + 8, h: l.h + 8 }); out.push(l); } };
}

const boxOf = (pts, view) => {
  if (pts.some((p) => p.behind)) return null;
  const x = Math.max(0, Math.min(...pts.map((p) => p.x))), y = Math.max(0, Math.min(...pts.map((p) => p.y))), w = Math.min(view.width, Math.max(...pts.map((p) => p.x))) - x, h = Math.min(view.height, Math.max(...pts.map((p) => p.y))) - y;
  return w > 0 && h > 0 && w * h < 0.4 * view.width * view.height ? { x, y, w, h } : null;
};

// churchBox is the part of the screen Hagia Sophia fills, unless the viewer
// stands so close that she is most of the view.
export function churchBox(model, cam, view) {
  const c = model.empire.children.find((n) => n.landmark && !n.absent);
  if (!c) return null;
  const m = c.landmark, u0 = -m.w / 2 + 1.6, u1 = m.w / 2 - 1, v0 = -m.h / 2 + 1, v1 = m.h / 2 - 1, k = SOPHIA_SCALE, pts = [];
  for (const [y, i] of [[0, 0], [26 * k, 0], [58 * k, 0.32]]) for (const u of [u0 + (u1 - u0) * i, u1 - (u1 - u0) * i]) for (const v of [v0 + (v1 - v0) * i, v1 - (v1 - v0) * i]) { const p = outOf(m.frame, u, v); pts.push(cam.see(p.x * PLOT, y, p.y * PLOT)); }
  return boxOf(pts, view);
}
// houseBox is the part of the screen a building fills.
export function houseBox(n, cam, view) {
  const pts = [];
  for (const y of [2, roofOf(n)]) for (const a of [-0.42, 0.42]) for (const b of [-0.42, 0.42]) { const p = outOf({ ...n.frame, x: n.at.x, y: n.at.y }, a, b); pts.push(cam.see(p.x * PLOT, y, p.y * PLOT)); }
  return boxOf(pts, view);
}

// wallsBox is the part of the screen a network fills with its walls: it is a
// resource as much as the houses in it. None when the viewer is that near.
export function wallsBox(n, cam, view) {
  const pts = [], m = n.mid;
  // The towers at its corners stand ten metres out and are 55 high.
  for (const p of n.poly || []) { const d = Math.hypot(p.x - m.x, p.y - m.y) || 1, k = 1 + 10 / PLOT / d; for (const y of [0, 55]) pts.push(cam.see((m.x + (p.x - m.x) * k) * PLOT, y, (m.y + (p.y - m.y) * k) * PLOT)); }
  return pts.length ? boxOf(pts, view) : null;
}

// signsOf are the names of the scenery: the forums, the avenue, the waters.
// They are written as on stone, without a frame, a badge or a number, so that
// nobody takes them for a resource.
const SIGNS = {
  augustaion: ["Αυγουσταίον", "Augustaion"], arena: ["Ιππόδρομος", "Hippodrome"], terraces: ["Μέγα Παλάτιον", "Great Palace"], cisterna: ["Κινστέρνα", "Cistern"],
  constantine: ["Φόρος Κωνσταντίνου", "Forum of Constantine"], tauri: ["Φόρος Θεοδοσίου", "Forum of Theodosius"],
};
export function signsOf(model) {
  const out = [], c = model.empire.children.find((n) => n.landmark && !n.absent), add = (at, up, [greek, name], water = false, to = SIGNS_TO) => out.push({ at, up, greek, name, water, to });
  const any = c || model.empire.children.find((n) => !n.absent);
  if (any) add(outOf(any.frame, any.b * 0.75, any.a + 13), 0, ["Θάλασσα", "the sea, which is the internet"], true, 5200);
  for (const n of model.empire.children) if (n.mark && !n.absent) for (const m of n.monuments) if (m.kind === n.mark.kind) { const t = tableOf(n.cloud).MARK; add(m.mid, m.kind === "horreum" ? 34 : 22, [t.greek, t.english]); }
  if (!c) return out;
  const up = { arena: 34, terraces: 62, constantine: 60, tauri: 60, cisterna: 14, augustaion: 74 }, seen = new Set();
  for (const m of c.monuments) { if (SIGNS[m.kind] && !seen.has(m.kind)) add(m.kind === "augustaion" ? outOf(m.frame, -2.6, 0) : m.mid, up[m.kind], SIGNS[m.kind]); seen.add(m.kind); }
  // She has her own name, apart from the city's banner over her dome.
  add(outOf(c.landmark.frame, 0, c.landmark.h / 2 + 0.5), 6, ["Ἁγία Σοφία", "Hagia Sophia"]);
  const pts = c.avenue.pts;
  add(pts[Math.floor(pts.length * 0.58)], 15, ["Μέση Οδός", "the Mese, the great avenue"]);
  if (c.aqueduct) add(c.aqueduct[Math.floor(c.aqueduct.length * 0.7)], 46, ["Αγωγός Ουάλεντος", "Aqueduct of Valens"]);
  const h = model.coast.horn; if (h) add(h.mid[Math.floor(h.mid.length * 0.16)], 0, ["Κεράτιος Κόλπος", "the Golden Horn"], true, 3600);
  add(outOf(c.frame, -c.b * 1.1, c.a + 22), 0, ["Βόσπορος", "the Bosporus"], true, 4600);
  return out;
}

export function chooseWorldLabels(model, cam, view, { measure, badgeOf = () => "", markOf = () => "", titleOf = () => "", shortOf = () => "", rangeOf = () => "", stateOf = () => "", lit = null, selected = null, guarded = null, blocked = [], sees = () => true, bright = null, signs = [], opened = null, walls = blocked, last = new Map() } = {}) {
  const { out, clear, keep, put } = labelGrid(), phone = view.width < 620;
  for (const b of blocked) keep(b);
  const church = churchBox(model, cam, view), chosen = model.nodes.get(selected);
  if (church) keep(church);
  const mine = chosen && chosen.at ? houseBox(chosen, cam, view) : null;
  if (mine) keep(mine);
  // What would be too faint to read is not written.
  const faint = (l) => l.fade < 0.5;
  const whole = (b) => b.x > 6 && b.y > 6 && b.x + b.w < view.width - 6 && b.y + b.h < view.height - 6;
  const e = cam.eye, buildings = [], places = [], most = Math.max(9, Math.min(34, Math.round((view.width * view.height) / 46000)));
  const close = closeTo(model, cam, view), standing = [], walled = [];
  const visit = (n) => {
    if (n.absent) return;
    if (n.building) {
      standing.push(n);
      const x = n.at.x * PLOT, z = n.at.y * PLOT, y = roofOf(n) + 2, far = Math.hypot(x - e.x, y - e.y, z - e.z);
      const rank = n.key === selected ? 0 : lit && lit.has(n.key) ? 1 : 2;
      // What is not asked about lies low, and has no name over it.
      if (rank < 2 || (far < NAMES_TO && (!bright || bright(n)))) buildings.push({ n, x, y, z, far, rank });
    } else if (n.kind !== "empire") { places.push(n); if (n.kind === "network") walled.push(n); }
    for (const c of n.children) visit(c);
  };
  visit(model.empire);

  // The chosen one first, then the cities, then whatever is nearest.
  buildings.sort((a, b) => a.rank - b.rank || a.far - b.far || (a.n.key < b.n.key ? -1 : 1));
  let named = 0;
  function building({ n, x, y, z, far, rank }) {
    if (rank === 2 && named >= most) return;
    const p = cam.see(x, y, z);
    if (rank && (p.behind || p.x < 0 || p.x > view.width || p.y < 0 || p.y > view.height + 40)) return;
    if (rank === 2 && !sees(e, { x, y, z })) return;
    const size = rank < 2 ? 1 : Math.max(0.8, Math.min(1.1, 1.16 - far / 900)), badge = badgeOf(n), state = stateOf(n), bw = measure(badge, "badge") + 24, sw = state ? measure(state, "badge") + 14 : 0;
    const greek = rank === 0 || far < 120, text = middle(n.name, rank < 2 ? 300 : phone ? 150 : 210, measure);
    const w0 = Math.max(bw + sw + 14, measure(text, "name") + 24, greek ? measure(underName(n), "greek") + 20 : 0), h0 = 44 + (greek ? 17 : 0), w = w0 * size, h = h0 * size;
    const l = { node: n, kind: "building", badge, bw, state, sw, greek, lines: [{ text, role: "name" }], size, w, h, fade: rank < 2 ? 1 : 1 - 0.75 * ease(NAMES_TO * 0.55, NAMES_TO, far) };
    if (faint(l)) return;
    const sx = rank ? p.x : Math.max(w / 2 + 8, Math.min(view.width - w / 2 - 8, p.behind ? view.width / 2 : p.x)), sy = rank ? p.y : Math.max(h + 16, Math.min(view.height - 12, p.behind ? view.height - 12 : p.y));
    const tries = [[0, -10], [0, -26], [-w * 0.35, -14], [w * 0.35, -14], ...(rank < 2 ? ASIDE : [])];
    for (const [dx, dy] of rank === 0 ? tries : rank === 1 ? tries.filter(([a, b]) => Math.hypot(a, b) < 85) : tries.slice(0, 4)) {
      const t = { ...l, x: sx + dx - w / 2, y: sy + dy - h };
      if (!whole(t) || !clear(t)) continue;
      if (!p.behind) t.tip = { x: p.x, y: p.y };
      put(t); if (rank === 2) named++; return;
    }
    // The chosen one is always named: at worst wherever there is room.
    if (rank === 0) for (let ty = 10; ty < view.height - h - 8; ty += 22) for (let k = 0; k < 24; k++) { const t = { ...l, x: view.width / 2 + (k % 2 ? 1 : -1) * Math.ceil(k / 2) * (view.width / 26) - w / 2, y: ty }; if (whole(t) && clear(t)) { put(t); return; } }
  }

  // What the buildings fill on the screen, asked for once a banner needs it.
  let hides = null;
  const hidden = (b) => (hides = hides || groundOf([...standing.map((n) => houseBox(n, cam, view)), ...walled.map((n) => wallsBox(n, cam, view))].filter(Boolean)))(b);
  // chip folds a city's banner. `over` is the point above its landmark.
  function chip(l, n, over, near) {
    const short = shortOf(n) || n.cloud || "";
    const pills = [[n.failed, "failed", "failed"], [n.starting, "building", "creating"]].filter(([k]) => k).map(([k, word, state]) => ({ text: `${k} ${word}`, state, w: measure(`${k} ${word}`, "badge") + 14 }));
    const w = 14 + measure(short, "badge") + 8 + l.cw + pills.reduce((a, p) => a + p.w, 0) + 6;
    const at = spotFor({ w, h: CHIP_H, over, near, was: last.get(n.key), view, free: (b) => whole(b) && clear(b), hidden });
    if (!at) return;
    const t = { node: n, kind: "place", big: true, compact: true, short, lines: l.lines, count: l.count, cw: l.cw, pills, size: 1, fade: 1, ...at };
    put(t);
    if (opened === n.key) t.whole = l;
  }
  const above = cam.dist > ABOVE, roomOf = (n) => (above && n.kind !== "district" ? SMALLER : ROOM[n.kind]); let written = 0;
  const depth = { city: 0, network: 1, ward: 1, district: 2 };
  places.sort((a, b) => depth[a.kind] - depth[b.kind] || b.w - a.w || (a.key < b.key ? -1 : 1));
  function place(n) {
    if (bright && !bright(n)) return;
    const big = n.kind === "city", mark = n.landmark, c = mark ? outOf(mark.frame, 0.8, 0) : n.mid, cx = c.x * PLOT, cz = c.y * PLOT, base = mark ? 64 * SOPHIA_SCALE : 1;
    const foot = cam.see(cx, base, cz), away = Math.hypot(cx - e.x, e.y, cz - e.z), wide = Math.max(n.w, n.h) * 38 * cam.scaleAt(foot.depth);
    // From far off only the cities are named.
    if (!big && n.key !== selected && (away > PLACES_TO || (above && written >= mostPlaces(view)))) return;
    // Whoever stands inside a place reads its name on the edge of the view.
    const here = within(n, e.x / PLOT, e.z / PLOT) && away < Math.max(n.w, n.h) * PLOT;
    if ((foot.behind || (!big && wide < roomOf(n) && n.key !== selected)) && !here) return;
    const text = middle(n.name, phone ? 190 : 300, measure), count = String(n.count), title = titleOf(n), range = !big && (wide > 240 || here) && !phone ? rangeOf(n) : "", rw = range ? measure(range, "range") + 14 : 0;
    const m = markOf(n), mw = m ? measure(m, "badge") + 16 : 0, gw = guarded && guarded.has(n.key) ? 24 : 0, cw = measure(count, "count") + 16;
    // What has failed or is being built in there is said beside the number.
    const pills = [[n.failed, "failed", "failed"], [phone && !(big && close) ? 0 : n.starting, "being built", "creating"]].filter(([k]) => k).map(([k, word, state]) => ({ text: `${k} ${word}`, state, w: measure(`${k} ${word}`, "badge") + 16 })), pw = pills.reduce((w, p) => w + p.w, 0);
    const small = !big && (depth[n.kind] === 2 || phone), size = above && !big ? 0.8 : big ? (phone ? 0.86 : away < 900 && !here ? 1.12 : 1) : small ? 0.9 : 1;
    const w0 = big ? Math.max(measure(text, "city") + cw + mw + pw + 44, measure(title, "seat") + 44) : gw + mw + pw + rw + cw + measure(text, "place") + 30, h0 = big ? 58 : 30, w = w0 * size, h = h0 * size;
    const l = { node: n, kind: "place", big, title, lines: [{ text, role: big ? "city" : "place" }], count, cw, mark: m, mw, pills, gw, range, w, h, size, fade: big || here || n.key === selected ? 1 : Math.min(1, 0.25 + (above ? 0.75 : 0) + 0.75 * ease(roomOf(n), roomOf(n) * 1.8, wide)) * (1 - 0.7 * ease(PLACES_TO * 0.6, PLACES_TO, away)) };
    if (faint(l)) return;
    // From down in the streets another city is named only if it can be seen.
    if (big && !here && cam.dist < 330 && n.key !== selected && !sees(e, { x: cx, y: base + 20, z: cz })) return;
    const over = foot.behind ? null : cam.see(cx, base + RISE[n.kind], cz);
    if (big && close) {
      const inside = here || within(n, cam.look.x / PLOT, cam.look.z / PLOT), shown = over && over.x > 0 && over.x < view.width && over.y < view.height && over.y > 0;
      if (inside || shown) chip(l, n, shown ? over : null, shown ? over.x : view.width / 2);
      return;
    }
    const tries = [];
    if (!foot.behind && !(here && cam.dist < 120)) {
      const top = over;
      for (const up of [0, 18, 36]) tries.push([top.x, top.y - h - up, foot]);
      for (const s of [-1, 1]) tries.push([top.x + s * (w * 0.6 + 12), top.y - h - 4, null]);
      if (big) for (const up of [60, 90, 130, 170, 210, 250]) for (const dx of up < 130 ? [0] : [0, -90, 90, -180, 180]) tries.push([top.x + dx, top.y - h - up, foot]);
      if (!mark) tries.push([foot.x, foot.y - h / 2, null]);
      // A banner is wide for a phone: it is moved in from the edge, over its city
      // still, and then goes under it.
      if (big && foot.x > 0 && foot.x < view.width) { const x = Math.max(w / 2 + 8, Math.min(view.width - w / 2 - 8, top.x)); for (const up of [0, 30, 60, 90, 130, 170]) tries.push([x, top.y - h - up, foot]); for (const down of [14, 40, 70]) tries.push([x, foot.y + down, null]); }
    }
    if (here) for (let y = 10; y < 130; y += h + 6) tries.push([view.width / 2, y, null]);
    // A city under a panel or at the edge is still named, as near as can be.
    if (big && !foot.behind && foot.x > 0 && foot.x < view.width) for (let y = 10; y < 220; y += 30) for (const dx of [0, -150, 150, -300, 300]) tries.push([foot.x + dx, y, null]);
    for (const [x, y, tip] of tries) {
      const t = { ...l, x: x - w / 2, y };
      if (!whole(t) || !clear(t) || (big && hidden(t))) continue;
      if (tip && tip.y > y + h) t.tip = { x: tip.x, y: Math.abs(tip.x - x) < w / 2 ? Math.min(tip.y, y + h + 16) : tip.y };
      put(t); if (!big) written++; return;
    }
    // No ground of its own for a whole banner, even from here.
    if (big && over && foot.x > 0 && foot.x < view.width) chip(l, n, over, over.x);
  }
  const run = (rank) => { for (const b of buildings) if (rank(b.rank)) building(b); };
  run((r) => r === 0);
  // So is a place that is chosen, before the names of all that it holds.
  places.sort((a, b) => Number(b.key === selected) - Number(a.key === selected));
  for (const n of places) if (n.kind === "city" || n.key === selected) place(n);
  run((r) => r === 1);
  const rest = places.filter((n) => n.kind !== "city" && n.key !== selected);
  // Near the ground the houses come first, and from above the quarters do.
  if (cam.dist > 380) { rest.forEach(place); run((r) => r === 2); }
  else { run((r) => r === 2); rest.forEach(place); }

  // What is only scenery takes the room that is left.
  if (!lit) for (const s of signs) {
    const x = s.at.x * PLOT, z = s.at.y * PLOT, away = Math.hypot(x - e.x, s.up - e.y, z - e.z), p = cam.see(x, s.up, z);
    if (p.behind || away > s.to || (s.water ? cam.dist < 260 : !sees(e, { x, y: s.up, z }))) continue;
    const size = Math.max(0.8, Math.min(1.5, (s.water ? 1900 : 330) / away)), w = (Math.max(measure(s.greek, "sign"), measure(s.name, "signs")) + 10) * size, h = 38 * size;
    const t = { kind: "sign", greek: s.greek, name: s.name, water: s.water, size, w, h, x: p.x - w / 2, y: p.y - h, fade: 0.95 * (1 - ease(s.to * 0.6, s.to, away)) };
    if (whole(t) && clear(t)) put(t);
  }
  // Opened last, when it is known where the name of what is selected went.
  const chosenName = out.find((l) => l.node && l.node.key === selected && l.kind === "building");
  for (const l of out) if (l.whole) { l.open = openFrom(l, l.whole, view, [...walls, mine, chosenName].filter(Boolean)); delete l.whole; }
  return out;
}
