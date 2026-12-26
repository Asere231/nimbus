// The map's words: the list of places, the connections of what is selected,
// the hover card and the filters. The list is also the way through the map
// for anyone using a keyboard or a screen reader, so everything that can be
// clicked on the ground can be reached from it.

import { $ } from "./dom.js";
import { typeStyle, TIER_LABELS, tierOf, exposure } from "./types.js";
import { KINDS, PLACES, GROUPS, greekOf, englishOf, groupOf, edgeStyle, STATE_COLORS } from "./map-kinds.js";
import { tableOf } from "./map-clouds.js";
import { connectionsOf } from "./map-links.js";
import { everyBuilding } from "./map-model.js";
import { GLOW_WORDS } from "./world-glow.js";
import { scaleOf } from "./map-scale.js";
import { waitingFact } from "./map-queue.js";
import { state } from "./state.js";
import { formOf } from "./map-forms.js";

export const wordsFor = (n) => (n.building ? KINDS[n.kind] : PLACES[n.kind]) || KINDS.building;

function make(tag, cls, text, parent) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  if (parent) parent.appendChild(e);
  return e;
}
const greek = (text, parent) => { const s = make("span", "greek", text, parent); s.lang = "el"; return s; };

// troubles are how many in a place have failed or are being built, in words.
const troubles = (n) => [n.failed && `${n.failed} failed`, n.starting && `${n.starting} being built`].filter(Boolean);

// inWords is what a screen reader is told when something is chosen or gone to:
// its name, what it is, how it is, and where it stands.
export function inWords(n) {
  if (!n) return "";
  if (n.kind === "empire") return `All clouds, ${n.count} resources`;
  const out = [n.name, wordsFor(n).english];
  if (n.building && n.status.state !== "none") out.push(n.status.text);
  if (n.r && exposure(n.r)) out.push(exposure(n.r).label);
  if (n.children.length) out.push(n.count === 1 ? "1 resource" : `${n.count} resources`, ...troubles(n));
  return out.join(", ") + (n.parent && n.parent.kind !== "empire" ? `. In ${n.parent.name}` : "");
}

// news is which of the two there is to tell of: what was just chosen, or else
// the place just gone to, which a cloud's tab changes and leaves the choice.
export const news = (was, now) => (now.chosen && now.chosen !== was.chosen ? now.chosen : now.at !== was.at ? now.at : null);

export const trailOf = (n) => { const out = []; for (let p = n; p; p = p.parent) out.unshift(p); return out; };

// ---- places ----------------------------------------------------------------
const PAGE = 150;
export function drawPlaces(model, here, { go, matches, selected }) {
  const crumbs = $("#map-crumbs"), list = $("#map-places");
  // The trail is made anew when one of it is chosen, and the keyboard would be
  // left nowhere.
  const wasOn = crumbs.contains(document.activeElement);
  crumbs.innerHTML = "";
  for (const n of trailOf(here)) {
    const b = make("button", "crumb", n.kind === "empire" ? "Empire" : n.name, crumbs);
    if (n === here) b.setAttribute("aria-current", "location");
    b.addEventListener("click", () => go(n));
  }
  if (wasOn && crumbs.lastElementChild) crumbs.lastElementChild.focus();
  const kids = here.children.filter((n) => !n.absent).sort((a, b) =>
    Number(Boolean(a.building)) - Number(Boolean(b.building)) || a.name.localeCompare(b.name, undefined, { numeric: true }));
  const focused = list.contains(document.activeElement) ? document.activeElement.dataset.key : null;
  list.innerHTML = "";
  const show = (from) => {
    for (const n of kids.slice(from, from + PAGE)) {
      const li = make("li", "", undefined, list);
      const b = make("button", "place" + (selected === n.key ? " selected" : "") + (matches && !matches(n) ? " ghosted" : ""), undefined, li);
      b.dataset.key = n.key;
      const badge = make("span", "place-badge", n.r ? typeStyle(n.r.type, n.r.cloud)[0] : n.kind === "inn" ? "outside" : "land", b);
      if (n.r) badge.style.color = typeStyle(n.r.type, n.r.cloud)[1];
      make("span", "place-name", n.name, b);
      const what = make("span", "place-what", undefined, b);
      make("span", "", wordsFor(n).english, what);
      if (n.building && n.status.state !== "ok" && n.status.state !== "none") {
        make("span", "place-state", n.status.text, what).style.color = STATE_COLORS[n.status.state];
      }
      if (n.r && exposure(n.r)) make("span", "place-state", exposure(n.r).label, what).style.color = STATE_COLORS.failed;
      if (n.children.length && n.failed && !(n.building && n.status.state === "failed")) make("span", "place-state", `${n.failed} failed`, what).style.color = STATE_COLORS.failed;
      if (n.children.length) make("span", "place-count", String(n.count), b).title = `${n.count} resources, this one included`;
      b.addEventListener("click", () => go(n));
    }
    if (kids.length > from + PAGE) {
      const li = make("li", "", undefined, list);
      make("button", "btn ghost small", `Show ${Math.min(PAGE, kids.length - from - PAGE)} more of ${kids.length}`, li)
        .addEventListener("click", () => { li.remove(); show(from + PAGE); });
    }
  };
  show(0);
  if (!kids.length) make("li", "muted small pad", "Nothing stands here.", list);
  if (focused) { const b = [...list.querySelectorAll("button")].find((x) => x.dataset.key === focused); if (b) b.focus(); }
}

// markFact and formFact are lines of the inspector: what is said, in words,
// and the field it was read from.
export function markFact(n) {
  const { english, says } = tableOf(n.cloud).MARK;
  return ["Landmark", `${english[0].toUpperCase()}${english.slice(1)} ${says}`];
}
export function formFact(n) {
  const form = n.building ? formOf(n) : {};
  return form.word ? ["Drawn", form.word, "read from " + form.field] : null;
}

// ---- the inspector's map part ----------------------------------------------
export function drawConnections(model, links, n, { go, showAll }) {
  const box = $("#i-map"), alone = $("#inspect-place");
  box.hidden = !n || !n.r;
  alone.hidden = !n || Boolean(n.r);
  if (!n) return;
  // What is not a resource has no inspector of its own.
  if (!n.r) { $("#inspect-empty").hidden = true; $("#inspect").hidden = true; }
  const out = n.r ? $("#i-map-body") : alone;
  out.innerHTML = "";
  const w = wordsFor(n);
  if (!n.r) make("h3", "", n.name, out);
  const head = make("p", "map-what", undefined, out);
  greek(w.greek, head);
  make("span", "", `, ${w.english}`, head);
  const facts = make("dl", "i-meta", undefined, out);
  const fact = (k, v, title) => { make("dt", "", k, facts); const d = make("dd", "", v, facts); if (title) d.title = title; };
  fact("Stands in", trailOf(n).slice(1, -1).map((p) => p.name).join(", ") || "the empire");
  if (n.why) fact("Why there", n.why);
  if (n.note) fact("Note", n.note);
  const open = n.r && exposure(n.r);
  if (open) fact(open.label, open.reason);
  if (n.building) fact("State", n.status.text, n.status.field && "read from " + n.status.field);
  if (n.r) for (const [k, v, field] of tableOf(n.cloud).facts(n.r)) fact(k, v, "read from " + field);
  if (n.landmark) fact("Landmark", "Hagia Sophia stands for this subscription");
  if (n.mark) fact(...markFact(n));
  const s = n.r && n.building ? scaleOf(n.r) : {};
  if (s.count !== null && s.count !== undefined) fact("How many", [s.countWord, s.count].filter((v) => v !== undefined).join(" "), "read from " + s.countField);
  if (s.sizeWord) fact("Drawn as", s.sizeWord, "read from " + s.sizeField);
  // Of this moment, so not beside a run that is over.
  const now = !model.replaying && waitingFact(state.queues.get(n.key));
  if (now) fact(...now);
  const drawn = formFact(n);
  if (drawn) fact(...drawn);
  if (n.children.length) fact("Holds", [`${n.count} resources, this one included`, ...troubles(n)].join(", "));

  if (model.replaying) make("p", "muted small", "The facts and connections are the ones on record now. A run does not keep what they were at each step.", out);
  const c = connectionsOf(links, n.key);
  const total = c.out.length + c.in.length + c.across.length;
  const bar = make("div", "i-json-head", undefined, out);
  make("span", "", "Connections", bar);
  if (total) make("button", "btn ghost small", "Show all on the map", bar).addEventListener("click", showAll);
  const rows = (title, list, other) => {
    if (!list.length) return;
    make("div", "map-dir", `${title} (${list.length})`, out);
    for (const e of list.slice(0, 200)) {
      const t = model.nodes.get(other(e));
      const b = make("button", "map-edge", undefined, out); b.dataset.to = t.key;
      const mark = make("i", "map-stroke", undefined, b), style = edgeStyle(e.kind);
      mark.style.borderTop = `3px ${style.dash.length ? (style.dash[0] < 5 ? "dotted" : "dashed") : "solid"} ${style.color}`;
      make("span", "map-kind", e.kind, b);
      make("span", "map-other", t.name, b);
      if (t.cloud && t.cloud !== n.cloud) make("span", "map-cloud", tableOf(t.cloud).TITLE, b);
      // A note may end in a full stop of its own.
      const why = [e.state && "state " + e.state, e.note, "from " + e.fields.join("; ")].filter(Boolean).map((s) => s.replace(/\.$/, "")).join(". ");
      make("span", "map-field", why, b);
      b.addEventListener("click", () => go(t));
    }
    if (list.length > 200) make("p", "muted small", `and ${list.length - 200} more`, out);
  };
  rows("This one names", c.out, (e) => e.to);
  rows("Named by", c.in, (e) => e.from);
  rows("Joins", c.across, (e) => e.to);
  for (const m of c.missing) {
    const p = make("div", "map-missing", undefined, out);
    make("span", "", "Names something Nimbus does not hold: ", p);
    make("code", "", m.text, p);
    if (m.says) make("span", "", ` (${m.says})`, p);
    make("span", "map-field", "from " + m.field, p);
  }
  if (!total && !c.missing.length) make("p", "muted small", "No field of this resource names another one here, and none names it.", out);
}

// ---- hover -----------------------------------------------------------------
export function drawHover(n, links, x, y, view) {
  const tip = $("#map-tip");
  tip.hidden = !n;
  if (!n) return;
  tip.innerHTML = "";
  make("b", "", n.name, tip);
  if (n.r && n.r.type) make("div", "tip-type", n.r.type, tip);
  const w = wordsFor(n), line = make("div", "", undefined, tip);
  greek(w.greek, line); make("span", "", `, ${w.english}`, line);
  if (n.building) {
    const s = make("div", "", undefined, tip);
    make("i", "tip-dot", undefined, s).style.background = STATE_COLORS[n.status.state];
    make("span", "", n.status.text, s);
    if (n.r && !n.r.ghost) make("div", "muted", TIER_LABELS[tierOf(n.r)], tip);
  } else if (n.count) make("div", "", `${n.count} resources`, tip);
  const open = n.r && exposure(n.r);
  if (open) make("div", "tip-note", `${open.label}: ${open.reason}`, tip);
  if (n.r && n.r.location) make("div", "muted", n.r.location, tip);
  if (n.note) make("div", "tip-note", n.note, tip);
  const c = connectionsOf(links, n.key), k = c.out.length + c.in.length + c.across.length;
  make("div", "muted", k === 1 ? "1 connection" : `${k} connections`, tip);
  const r = tip.getBoundingClientRect();
  tip.style.left = Math.max(4, Math.min(view.width - r.width - 8, x + 16)) + "px";
  tip.style.top = Math.max(4, y + 18 + r.height > view.height ? y - r.height - 12 : y + 18) + "px";
}

// ---- filters ---------------------------------------------------------------
const STATES = { ok: "Healthy", creating: "Being built", failed: "Failed", stopped: "Stopped", deleting: "Being deleted", other: "Another state", none: "No status", planned: "Planned" };

export function drawFilters(model, filter, changed) {
  const box = $("#map-filters");
  const count = (key) => {
    const m = new Map();
    for (const n of everyBuilding(model)) if (n.r) m.set(key(n), (m.get(key(n)) || 0) + 1);
    return m;
  };
  const focused = box.contains(document.activeElement) ? document.activeElement.dataset.chip : null;
  box.innerHTML = "";
  const chips = (names, counts, set, id) => {
    const g = make("div", "chips", undefined, box);
    for (const [k, label] of Object.entries(names)) {
      if (!counts.get(k) && !set.has(k)) continue;
      const b = make("button", "chip" + (set.has(k) ? " on" : ""), undefined, g);
      b.dataset.chip = id + k;
      b.setAttribute("aria-pressed", String(set.has(k)));
      if (id === "s") make("i", "tip-dot", undefined, b).style.background = STATE_COLORS[k];
      make("span", "", label, b);
      make("span", "chip-n", String(counts.get(k) || 0), b);
      b.addEventListener("click", () => { set.has(k) ? set.delete(k) : set.add(k); changed(); });
    }
  };
  chips(GROUPS, count((n) => groupOf(n.kind)), filter.groups, "g");
  chips(STATES, count((n) => n.status.state), filter.states, "s");
  if (filter.groups.size || filter.states.size) {
    make("button", "btn ghost small", "Clear filters", box).addEventListener("click", () => { filter.groups.clear(); filter.states.clear(); changed(); });
  }
  if (focused) { const b = [...box.querySelectorAll("button")].find((x) => x.dataset.chip === focused); if (b) b.focus(); }
}

// ---- the legend ------------------------------------------------------------
export function drawLegend(model, links, picture, solid = false) {
  const box = $("#map-legend-body");
  box.innerHTML = "";
  make("h3", "", "Reading the map", box);
  make("p", "", "A city is a subscription, an account or a project. Walls with a moat are a network, the coloured quarters inside them are subnets, and the open quarters outside hold what names no subnet. Every building is one resource, under its real name. Roofs tell the clouds apart: grey-blue lead for Azure, red tile for AWS, green copper for GCP. A pale building on a dashed plot is kept on record with nothing running behind it. Hagia Sophia, the great church of the capital, stands for the Azure subscription itself.", box);
  if (solid) make("p", "", "The plain houses with red-brown roofs are only scenery. Their windows are dark, and at night a lamp burns in some. So are the monuments along the great avenue, the suburbs and farms, the aqueduct, the country roads between the cities, the harbours, the market stalls and the lighthouse. They stand for nothing, cannot be selected and are not counted. A road through the country is not a connection. Where a forum, a street or a water has its historic name, the name is in slanted letters with no plate behind it. A resource stands on a stone foot, under its cloud's roof, with a name when you come near.", box);
  if (solid) make("p", "", "A quarter stands in the order of its work. At its front, towards the sea, is what lets people in: networks and gates. Behind it is what works, then what is kept or waits, and at the back the offices: keys, identities, logs and the rest. An order says what a building is, not what it is connected to.", box);
  if (solid) {
    make("h4", "", "Resource or scenery", box);
    const rows = make("ul", "legend-edges", undefined, box), hex = (c) => "#" + c.toString(16).padStart(6, "0"), row = (color, text) => { const li = make("li", "", undefined, rows), i = make("i", "legend-ring", undefined, li); if (color) i.style.cssText = `border-color:${color};box-shadow:0 0 7px ${color}`; else i.className += " none"; make("span", "", text, li); };
    for (const c of new Set(model.empire.children.map((n) => n.cloud))) row(hex(tableOf(c).GLOW), `a ring of light: a resource of ${tableOf(c).TITLE}`);
    row(hex(GLOW_WORDS.failed), "a resource that has failed"); row(hex(GLOW_WORDS.stopped), "a resource that is stopped"); row(null, "no ring, brown roof, dull and dark: only scenery");
    make("p", "", "A column of light stands over what needs a look, so that it is seen from far off: red with a cross for failed, amber with dots for being built, grey with two bars for stopped. At night there is light before the door of what works, a little before what is being built, and none before what has failed or is stopped. The banner of a city or a quarter says how many of them are in it.", box);
    make("p", "", "Several of one thing, such as three nodes of a pool or three replicas, are as many houses on one plot, up to nine, and the number is on the plaque. A large machine is a taller house and a small one a lower. Both are read from a field of the resource, which the inspector names. Where no field says it there is one house of the usual height, and heights otherwise mean nothing.", box);
    make("p", "", "With something selected or searched for, every other resource lies low as its own ground plan. Nothing has happened to it.", box);
  }
  const here = new Set(everyBuilding(model).map((n) => n.kind));
  const list = make("ul", "legend-kinds", undefined, box);
  for (const [k, v] of Object.entries(KINDS)) {
    if (!here.has(k)) continue;
    const li = make("li", "", undefined, list);
    li.appendChild(picture(k));
    const t = make("span", "", undefined, li);
    greek(v.greek, t); make("span", "", v.english, t);
  }
  make("h4", "", "Connections on this map", box);
  const kinds = [...new Set(links.edges.filter((e) => !e.containment).map((e) => e.kind))].sort();
  const el = make("ul", "legend-edges", undefined, box);
  for (const k of kinds) {
    const li = make("li", "", undefined, el), s = edgeStyle(k);
    make("i", "map-stroke", undefined, li).style.borderTop = `3px ${s.dash.length ? (s.dash[0] < 5 ? "dotted" : "dashed") : "solid"} ${s.color}`;
    make("span", "", k, li);
  }
  if (!kinds.length) make("li", "muted", "none", el);
  make("p", "", "A connection is drawn only where a field of one resource names another. Select a resource to see the field. " + (solid ? "It flies over the roofs, and its arrow points to what is named. From far off all those between two quarters are one ribbon with their number on it, thicker the more there are, and nearer by each is its own again; what has failed is never put in one. All are faint until you select a resource: then its own are bright, and each has a banner with the names of both ends. One that only names the place the resource stands in is shown when you select that resource. The height and the bend of a ribbon say nothing. Riders go by the streets." : "It follows the streets and gates because that is easier to read; the streets themselves are not data. A peering, a VPN and a dedicated circuit are resources, and are built as stone roads."), box);
  make("p", "", "On a badge, ! means anyone can reach it, and + ~ - are what a loaded plan will create, change and destroy.", box);
  make("h4", "", "What moves", box);
  if (solid) make("p", "", "A chariot runs in a function's racecourse when Nimbus records that it ran. The people on a queue's steps are the messages that wait in it, one for one while there is room, and those in grey beside them are its dead letters. The number is on the plaque.", box);
  make("p", "", "A rider is an API call Nimbus answered or a delivery it made, and carries its method and status. Nimbus routes no packets, so there is no network traffic to show. A call that names no resource stops at the city gate. Where the caller's own credential proves that it was a function, an instance or a service here, the rider starts at its door and carries its name; nobody is guessed. Everything else that moves is scenery and says nothing: people keep to one street, and ships, gulls, waves, smoke and trees stand for no resource. Pause motion stops all of it.", box);
  make("h4", "", "Keys", box);
  make("p", "", "Arrows move, + and - zoom, 0 shows everything," + (solid ? " Q and E turn, R and F tilt," : "") + " / searches, N and P step through what stands here, Escape clears the selection." + (solid ? " O opens the places, V the filters, A the activity, I the inspector, L this legend, M the small map and T the replay. H puts every panel away and brings them back." : ""), box);
  if (solid) make("p", "", "With a mouse, drag to move, drag with the right button (or with Shift) to turn and tilt, and roll the wheel to come down to the street. On a trackpad, pinch or slide two fingers up and down to zoom, and slide them sideways to move. On a touch screen, pinch to zoom, twist to turn, and slide both fingers up or down to tilt.", box);
}
