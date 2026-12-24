// Which names float over the 3D world, and where. Pure, as map-labels.js is,
// and it uses the same grid, so that two labels never lie on each other and
// none lies under a panel.
//
// A building is named when it is near enough to be looked at: the nearer, the
// larger. What is selected and what it is connected to are named from any
// distance. A place is named at its middle while it is a fair size on the
// screen, and its label counts what is inside it.

import { labelGrid, middle } from "./map-labels.js";
import { PLOT } from "./world-geo.js";
import { roofOf } from "./world-models.js";
import { SOPHIA_SCALE } from "./world-sophia.js";

export const NAMES_TO = 260, BADGES_TO = 380;  // metres
const PLACES_TO = 1100;
const MOST = 90;                               // names of buildings at once
// Places to try for a name with no room over its roof, the nearest first.
const ASIDE = [];
for (let dx = -480; dx <= 480; dx += 40) for (let dy = -360; dy <= 360; dy += 24) ASIDE.push([dx, dy]);
ASIDE.sort((a, b) => Math.hypot(...a) - Math.hypot(...b));
const ROOM = { network: 90, ward: 90, district: 64 };
const RISE = { city: 26, network: 50, ward: 40, district: 40 };

// churchBox is the part of the screen Hagia Sophia fills. Nothing is written
// over her, unless the viewer stands so close that she is most of the view.
export function churchBox(model, cam, view) {
  const c = model.empire.children.find((n) => n.landmark && !n.absent);
  if (!c) return null;
  const m = c.landmark, x0 = (m.x + 1.6) * PLOT, x1 = (m.x + m.w - 1) * PLOT, z0 = (m.y + 1) * PLOT, z1 = (m.y + m.h - 1) * PLOT, k = SOPHIA_SCALE, pts = [];
  for (const [y, i] of [[0, 0], [26 * k, 0], [58 * k, 0.32]]) for (const x of [x0 + (x1 - x0) * i, x1 - (x1 - x0) * i]) for (const z of [z0 + (z1 - z0) * i, z1 - (z1 - z0) * i]) pts.push(cam.see(x, y, z));
  if (pts.some((p) => p.behind)) return null;
  const x = Math.max(0, Math.min(...pts.map((p) => p.x))), y = Math.max(0, Math.min(...pts.map((p) => p.y))), w = Math.min(view.width, Math.max(...pts.map((p) => p.x))) - x, h = Math.min(view.height, Math.max(...pts.map((p) => p.y))) - y;
  return w > 0 && h > 0 && w * h < 0.4 * view.width * view.height ? { x, y, w, h } : null;
}

export function chooseWorldLabels(model, cam, view, { measure, badgeOf = () => "", markOf = () => "", titleOf = () => "", rangeOf = () => "", lit = null, selected = null, guarded = null, blocked = [], sees = () => true, bright = null } = {}) {
  const { out, clear, keep, put } = labelGrid();
  for (const b of blocked) keep(b);
  const church = churchBox(model, cam, view);
  if (church) keep(church);
  const whole = (b) => b.x > 2 && b.y > 2 && b.x + b.w < view.width - 2 && b.y + b.h < view.height - 2;
  const e = cam.eye, buildings = [], places = [];
  const visit = (n) => {
    if (n.absent) return;
    if (n.building) {
      const x = (n.spot.x + 0.5) * PLOT, z = (n.spot.y + 0.5) * PLOT, y = roofOf(n) + 2, far = Math.hypot(x - e.x, y - e.y, z - e.z);
      const rank = n.key === selected ? 0 : lit && lit.has(n.key) ? 1 : 2;
      if ((rank < 2 || far < BADGES_TO) && !(rank === 2 && bright && !bright(n) && far > 160)) buildings.push({ n, x, y, z, far, rank });
    } else if (n.kind !== "empire") places.push(n);
    for (const c of n.children) visit(c);
  };
  visit(model.empire);

  // The chosen one first, then the cities, then whatever is nearest.
  const named = (list) => { for (const b of list) building(b); };
  buildings.sort((a, b) => a.rank - b.rank || a.far - b.far || (a.n.key < b.n.key ? -1 : 1));
  function building({ n, x, y, z, far, rank }) {
    if (out.length > MOST && rank === 2) return;
    const p = cam.see(x, y, z);
    if (p.behind || (rank && (p.x < 0 || p.x > view.width || p.y < 0 || p.y > view.height + 40))) return;
    if (rank === 2 && !sees(e, { x, y, z })) return;
    const size = rank < 2 ? 1 : Math.max(0.78, Math.min(1.12, 1.18 - far / 1100)), full = rank < 2 || far < NAMES_TO;
    const badge = badgeOf(n), bw = measure(badge, "badge") + 20, greek = full && (rank === 0 || far < 170);
    const forms = [];
    if (full) { const text = middle(n.name, rank < 2 ? 320 : 180, measure); forms.push({ row: false, greek, lines: [{ text, role: "name" }], w: Math.max(bw + 2, measure(text, "name") + 10), h: 31 + (greek ? 14 : 0) }); }
    if (rank === 2) forms.push({ row: true, greek: false, lines: [], w: bw, h: 15 });
    for (const f of forms) for (const up of [0, 20, 44, 72]) {
      const w = f.w * size, h = f.h * size;
      const l = { node: n, kind: "building", badge, bw, ...f, size, x: p.x - w / 2, y: p.y - h - up, w, h, fade: rank < 2 ? 1 : Math.min(1, (BADGES_TO - far) / 180 + 0.25) };
      if (up) l.lead = { x: p.x, y: p.y };
      // What is selected keeps its name on the screen even when its roof is not.
      if (!rank) { l.x = Math.max(4, Math.min(view.width - w - 4, l.x)); l.y = Math.max(4, Math.min(view.height - h - 4, l.y)); }
      if (whole(l) && clear(l)) { put(l); return; }
      if (!full) break;
    }
    // The chosen one, and what it is connected to, are named wherever there is
    // room, with a line to the roof: the nearest free place on the screen.
    if (rank < 2 && full) {
      const f = forms[0], free = rank ? ASIDE.slice(0, 90) : ASIDE;
      const px = Math.max(f.w / 2 + 4, Math.min(view.width - f.w / 2 - 4, p.x)), py = Math.max(f.h + 4, Math.min(view.height - 4, p.y));
      for (const [dx, dy] of free) {
        const l = { node: n, kind: "building", badge, bw, ...f, size, x: px + dx - f.w / 2, y: py + dy - f.h, fade: 1, lead: { x: p.x, y: p.y } };
        if (whole(l) && clear(l)) { put(l); return; }
      }
    }
  }

  const depth = { city: 0, network: 1, ward: 1, district: 2 };
  places.sort((a, b) => depth[a.kind] - depth[b.kind] || b.w - a.w || (a.key < b.key ? -1 : 1));
  const inside = (n) => e.x > n.x * PLOT && e.x < (n.x + n.w) * PLOT && e.z > n.y * PLOT && e.z < (n.y + n.h) * PLOT;
  function place(n) {
    const big = n.kind === "city", mark = n.landmark, cx = (mark ? mark.x + mark.w / 2 + 0.8 : n.x + n.w / 2) * PLOT, cz = (mark ? mark.y + mark.h / 2 : n.y + n.h / 2) * PLOT, base = mark ? 64 * SOPHIA_SCALE : 1;
    const foot = cam.see(cx, base, cz), away = Math.hypot(cx - e.x, e.y, cz - e.z), wide = Math.max(n.w, n.h) * 38 * cam.scaleAt(foot.depth);
    // From far off only the cities are named.
    if (!big && away > PLACES_TO && n.key !== selected) return;
    // Whoever stands inside a place reads its name on the edge of the view.
    const here = inside(n) && away < Math.max(n.w, n.h) * PLOT;
    if ((foot.behind || (!big && wide < ROOM[n.kind])) && !here) return;
    const text = middle(n.name, 240, measure), count = String(n.count), range = !big && wide > 260 ? rangeOf(n) : "", rw = range ? measure(range, "range") + 10 : 0;
    const m = markOf(n), mw = m ? measure(m, "badge") + 12 : 0, gw = guarded && guarded.has(n.key) ? 18 : 0;
    const w = gw + mw + rw + Math.max(measure(text, big ? "city" : "place") + measure(count, "count") + 32, big ? measure(titleOf(n), "greek") + 22 : 0), h = big ? 36 : 20;
    const l = { node: n, kind: "place", big, lines: [{ text, role: big ? "city" : "place" }], count, mark: m, mw, gw, range, w, h, size: 1, fade: 1 };
    const tries = [];
    if (!foot.behind && !(here && cam.dist < 120)) {
      const top = cam.see(cx, base + RISE[n.kind], cz);
      for (const up of [0, 24, 50, 80]) tries.push([top.x, top.y - h - up, foot]);
      for (const s of [-1, 1]) tries.push([top.x + s * (w * 0.6 + 12), top.y - h - 10, foot]);
      tries.push([foot.x, foot.y - h / 2, null]);
    }
    if (here) for (let y = 6; y < 90; y += h + 4) tries.push([view.width / 2, y, null]);
    for (const [x, y, lead] of tries) {
      const t = { ...l, x: x - w / 2, y };
      if (lead && lead.y > y + h + 4) t.lead = { x: lead.x, y: lead.y };
      if (whole(t) && clear(t)) { put(t); return; }
    }
  }
  named(buildings.filter((b) => b.rank < 2).slice(0, 60));
  for (const n of places) if (n.kind === "city") place(n);
  // Near the ground the houses come first, and from above the quarters do.
  if (cam.dist > 420) { places.forEach((n) => n.kind !== "city" && place(n)); named(buildings.filter((b) => b.rank === 2)); }
  else { named(buildings.filter((b) => b.rank === 2)); places.forEach((n) => n.kind !== "city" && place(n)); }
  return out;
}
