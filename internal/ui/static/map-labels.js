// Which names are written on the map at a given zoom, and where. Pure: the
// canvas that measures text is passed in.
//
// The rule is that two labels never lie on top of each other, and that what
// is left out is still counted: every place's label says how many resources
// are inside it. A building has its name and badge written as soon as there
// is room for them on its own plot, whatever else has to give way. The one
// that is selected has its whole name, over a neighbour's if it must be.

import { project, unproject } from "./map-geo.js";
import { boundsOf, domeOf } from "./map-layout.js";

export const NAME_FROM = 0.6;    // the scale at which buildings get names
export const BADGE_FROM = 0.3;   // and type badges alone
export const GREEK_FROM = 1.05;  // and the Greek word for what they are

const LINE = 14;
// A place needs to be this wide on screen before it is worth naming.
const ROOM = { city: 0, network: 70, ward: 70, district: 54 };

export function chooseLabels(model, cam, view, { measure, badgeOf = () => "", markOf = () => "", titleOf = () => "", lit = null, selected = null, blocked = [], rangeOf = () => "", guarded = null } = {}) {
  const out = [];
  const grid = new Map();
  const cell = 64;
  const boxes = (b, fn) => {
    for (let x = Math.floor(b.x / cell); x <= Math.floor((b.x + b.w) / cell); x++) {
      for (let y = Math.floor(b.y / cell); y <= Math.floor((b.y + b.h) / cell); y++) if (fn(x + "," + y)) return true;
    }
    return false;
  };
  const clear = (b) => !boxes(b, (k) => (grid.get(k) || []).some((o) =>
    b.x < o.x + o.w && o.x < b.x + b.w && b.y < o.y + o.h && o.y < b.y + b.h));
  const put = (l) => {
    boxes(l, (k) => { if (!grid.has(k)) grid.set(k, []); grid.get(k).push(l); return false; });
    out.push(l);
  };
  const onScreen = (b) => b.x < view.width && b.x + b.w > 0 && b.y < view.height && b.y + b.h > 0;
  const seen = (n) => {
    const b = boundsOf(n), p = cam.toScreen(b.x, b.y);
    return onScreen({ x: p.x, y: p.y, w: b.w * cam.scale, h: b.h * cam.scale });
  };

  // Ground that no label may use: the panels, the words on a way, the domes of
  // the landmark.
  const keep = (b) => boxes(b, (k) => { if (!grid.has(k)) grid.set(k, []); grid.get(k).push(b); return false; });
  for (const b of blocked) keep(b);
  const domes = (n) => { const b = domeOf(n.landmark), p = cam.toScreen(b.x, b.y); return { x: p.x, y: p.y, w: b.w * cam.scale, h: b.h * cam.scale }; };
  for (const n of model.empire.children) if (n.landmark && !n.absent) { const b = domes(n); if (onScreen(b)) keep(b); }

  // The whole name of what is selected, whatever lies there already.
  const whole = (n) => {
    const w = project(n.spot.x + 0.5, n.spot.y + 0.5), p = cam.toScreen(w.x, w.y), badge = badgeOf(n), bw = measure(badge, "badge") + 20;
    const text = middle(n.name, 320, measure), greek = cam.scale >= GREEK_FROM, wide = Math.max(bw + 2, measure(text, "name") + 10);
    put({ node: n, kind: "building", row: false, greek, lines: [{ text, role: "name" }], badge, bw, x: p.x - wide / 2, y: p.y + 13 * cam.scale, w: wide, h: LINE + 17 + (greek ? LINE : 0) });
  };

  const buildings = [], places = [];
  const visit = (n) => {
    if (n.absent) return;
    // The empire has no size of its own; every other node knows its bounds,
    // zoned children stand outside them, so those are always looked at.
    if (n.kind !== "empire" && !seen(n)) { for (const c of n.children) if (c.zone) visit(c); return; }
    if (n.building) buildings.push(n);
    else if (n.kind !== "empire") places.push(n);
    if (cam.scale < BADGE_FROM && n.kind === "district") return;
    for (const c of n.children) visit(c);
  };
  visit(model.empire);

  if (cam.scale >= BADGE_FROM) {
    // Front to back, so a tie goes to the building nearer the viewer. What is
    // selected or connected to it comes first of all.
    const rank = (n) => (n.key === selected ? 0 : lit && lit.has(n.key) ? 1 : 2);
    buildings.sort((a, b) => rank(a) - rank(b) || (b.spot.x + b.spot.y) - (a.spot.x + a.spot.y) || (a.key < b.key ? -1 : 1));
    const named = cam.scale >= NAME_FROM;
    // A plot is a diamond 128 by 64, so two neighbours are 128 apart along a
    // row and half a height apart along a wall. One line no wider than the
    // first and no taller than the second can never touch the next one's --
    // that is what every building gets, and then a roomier label where the
    // ground around it happens to be free.
    const room = 128 * cam.scale - 4;
    const mine = [];
    for (const n of buildings) {
      const w = project(n.spot.x + 0.5, n.spot.y + 0.5);
      const p = cam.toScreen(w.x, w.y);
      const badge = badgeOf(n), bw = measure(badge, "badge") + 20;
      if (n.key === selected) { whole(n); continue; }
      const lines = named ? [{ text: middle(n.name, Math.max(12, room - bw - 8), measure), role: "name" }] : [];
      const width = Math.min(Math.max(room, bw), bw + (named ? measure(lines[0].text, "name") + 8 : 0));
      const l = { node: n, kind: "building", row: true, lines, badge, bw, x: p.x - width / 2, y: p.y + 13 * cam.scale, w: width, h: 15 };
      if (clear(l)) { put(l); mine.push(l); }
    }
    for (const l of named ? mine : []) {
      const greek = cam.scale >= GREEK_FROM;
      const text = middle(l.node.name, Math.max(room, 170), measure);
      const width = Math.max(l.bw + 2, measure(text, "name") + 10);
      const big = { x: l.x + l.w / 2 - width / 2, y: l.y, w: width, h: LINE + 17 + (greek ? LINE : 0) };
      const others = boxes(big, (k) => (grid.get(k) || []).some((o) => o !== l &&
        big.x < o.x + o.w && o.x < big.x + big.w && big.y < o.y + o.h && o.y < big.y + big.h));
      if (others) continue;
      boxes(l, (k) => { grid.set(k, grid.get(k).filter((o) => o !== l)); return false; });
      Object.assign(l, big, { row: false, greek, lines: [{ text, role: "name" }] });
      boxes(l, (k) => { if (!grid.has(k)) grid.set(k, []); grid.get(k).push(l); return false; });
    }
  } else {
    // From far off no building is named but the one that is selected.
    const n = selected && model.nodes.get(selected);
    if (n && n.building && n.spot && !n.absent && seen(n)) whole(n);
  }

  const depth = { city: 0, network: 1, ward: 1, district: 2 };
  places.sort((a, b) => depth[a.kind] - depth[b.kind] || b.w - a.w || (a.key < b.key ? -1 : 1));
  for (const n of places) {
    const wide = (n.w + n.h) * 64 * cam.scale;
    if (wide < ROOM[n.kind]) continue;
    const big = n.kind === "city";
    const text = middle(n.name, Math.max(90, Math.min(260, wide * 0.8)), measure);
    const count = String(n.count);
    // The range of addresses, once there is room to read it.
    const range = !big && wide > 260 ? rangeOf(n) : "", rw = range ? measure(range, "range") + 10 : 0;
    const mark = markOf(n), mw = mark ? measure(mark, "badge") + 12 : 0;
    // A shield before the name of a place that has guards at its gate.
    const gw = guarded && guarded.has(n.key) ? 18 : 0;
    const w = gw + mw + rw + Math.max(measure(text, big ? "city" : "place") + measure(count, "count") + 32, big ? measure(titleOf(n), "greek") + 22 : 0);
    const h = big ? 36 : 20;
    const corner = (gx, gy) => { const q = project(gx, gy); return cam.toScreen(q.x, q.y); };
    // On top of its own back corner, and otherwise on its own ground. Never
    // below its front corner: what is written there reads as the name of
    // whatever comes next.
    const at = [
      [corner(n.x, n.y), 0, -h], [corner(n.x, n.y), 0, 5], [corner(n.x + n.w * 0.12, n.y + n.h * 0.6), 0, -h / 2],
      [corner(n.x + n.w * 0.6, n.y + n.h * 0.12), 0, -h / 2], [corner(n.x + n.w, n.y + n.h), 0, -h - 7],
      [corner(n.x + n.w / 2, n.y + n.h / 2), 0, -h / 2],
    ];
    // Over its landmark, where it has one.
    if (n.landmark) { const b = domes(n); at.unshift([{ x: b.x + b.w / 2, y: b.y }, 0, -h - 2]); }
    // And when all of those are taken, off to a side, on a line to its corner.
    const own = corner(n.x, n.y), aside = [];
    for (const [dx, dy] of [[0, -h - 24], [w * 0.6, -h - 12], [-w * 0.6, -h - 12], [0, -h - 48], [w * 0.7, -h - 40], [-w * 0.7, -h - 40]]) aside.push([own, dx, dy, own]);
    // A city has open country behind it, so its name goes there before it goes
    // on its own streets.
    if (big) at.splice(n.landmark ? 2 : 1, 0, ...aside); else at.push(...aside);
    const inside = (c, g) => g.x > c.x && g.x < c.x + c.w && g.y > c.y && g.y < c.y + c.h;
    const ground = (x, y) => { const q = cam.toWorld(x, y); return unproject(q.x, q.y); };
    // A name on the ground of a place inside this one would be read as its name.
    const others = n.children.filter((c) => !c.building && !c.zone);
    // The city around everything in view is named on the edge of the view.
    if (big && inside(n, ground(view.width / 2, 0))) at.push([{ x: view.width / 2, y: 2 }, 0, 0]);
    for (const [p, dx, dy, lead] of at) {
      const l = { node: n, kind: "place", big, lines: [{ text, role: big ? "city" : "place" }], count, mark, mw, gw, range, x: p.x - w / 2 + dx, y: p.y + dy, w, h };
      if (lead) { if (lead.x < 0 || lead.y < 0 || lead.x > view.width || lead.y > view.height) continue; l.lead = lead; }
      // Kept whole on the screen, so a place that fills it is still named.
      if (l.y < 0 && l.y > -h * 3) l.y = 2;
      if (l.y > 2 && dy !== -h && !lead && others.some((c) => inside(c, ground(l.x + w / 2, l.y + h / 2)))) continue;
      if (onScreen(l) && clear(l)) { put(l); break; }
    }
  }
  return out;
}

// middle shortens a name in its middle, because the end is usually what tells
// two names apart: web-prod-eu-01 and web-prod-eu-02.
export function middle(text, max, measure) {
  const s = String(text);
  if (measure(s, "name") <= max) return s;
  let lo = 1, hi = s.length;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (measure(cut(s, mid), "name") <= max) lo = mid; else hi = mid - 1;
  }
  return cut(s, lo);
}
const cut = (s, n) => {
  if (n >= s.length) return s;
  const tail = Math.floor(n * 0.45);
  return s.slice(0, n - tail) + "…" + (tail ? s.slice(-tail) : "");
};
