// The map: the camera, the pointer and the keyboard, and what is drawn when.
//
// What the map SAYS is decided in the pure modules (map-model, map-links,
// map-traffic); this file only looks at them. It redraws when something has
// changed and is otherwise still.

import { $ } from "./dom.js";
import { state } from "./state.js";
import { displayName } from "./types.js";
import { withGhosts, planIndex, actionFor } from "./plan.js";
import { camera, unproject } from "./map-geo.js";
import { buildModel, everyBuilding, tally } from "./map-model.js";
import { layoutMap, boundsOf, centreOf } from "./map-layout.js";
import { buildLinks, reachOf, nearOf } from "./map-links.js";
import { courierFor, gateOf } from "./map-traffic.js";
import { cloudOfAddress, tableOf, CLOUD_ORDER } from "./map-clouds.js";
import { groupOf, greekOf, englishOf } from "./map-kinds.js";
import { createScene } from "./map-scene.js";
import { createOverlay } from "./map-overlay.js";
import { paintSheet, CELL_W, CELL_H } from "./map-art.js";
import { drawPlaces, drawConnections, drawHover, drawFilters, drawLegend, trailOf } from "./map-panel.js";

const lower = (s) => String(s || "").toLowerCase();
const calm = window.matchMedia("(prefers-reduced-motion: reduce)");

// At most this many riders at once. Past it they are counted and not drawn,
// and the traffic line says how many.
const MOST_COURIERS = 40;
const RUINS_MS = 15000;

let scene = null, overlay = null, cam = null, starting = null, failed = null;
let model = null, links = null, built = {}, buildCost = 0, rebuildTimer = null;
let here = null;               // the place the list is showing
let touched = false;           // the viewer has moved the camera themself
let queued = false, flight = null;
let couriers = [], pulses = [], ruins = [];
let hover = null, onSelect = () => {}, onTally = () => {};
let plan = new Map();
const filter = { text: "", groups: new Set(), states: new Set() };
const calls = { seen: 0, placed: 0, gate: 0, deliveries: 0, skipped: 0 };
const options = { paused: false, reads: false, lines: false };

const view = { width: 1, height: 1 };

export function initMap(handlers) {
  onSelect = handlers.onSelect;
  onTally = handlers.onTally || onTally;
  try { Object.assign(options, JSON.parse(localStorage.getItem("nimbus.map") || "{}")); } catch (_) { /* no storage */ }
  wire();
}

const remember = () => { try { localStorage.setItem("nimbus.map", JSON.stringify(options)); } catch (_) { /* no storage */ } };
const still = () => calm.matches || options.paused;

// start loads the renderer, once. A browser that has none gets told so, and
// Classic, which needs nothing, is one click away.
function start() {
  if (!starting) {
    starting = createScene($("#map-stage")).then((s) => {
      scene = s;
      overlay = createOverlay($("#map-overlay"));
      measureStage();
      updateMap();
    }).catch((err) => {
      failed = err;
      $("#map-failed").hidden = false;
      $("#map-failed-why").textContent = String((err && err.message) || err);
    });
  }
  return starting;
}

function measureStage() {
  const box = $("#map-stage");
  view.width = Math.max(1, box.clientWidth);
  view.height = Math.max(1, box.clientHeight);
  scene.resize(view.width, view.height);
  overlay.resize(view.width, view.height, Math.min(2, window.devicePixelRatio || 1));
}

// ---- building --------------------------------------------------------------
// updateMap is what render() calls. It rebuilds only when the resources, the
// replay or the plan are not the ones already drawn.
export function updateMap() {
  if (!scene) { if (!failed) start(); return; }
  const now = { rev: state.rev, replay: state.replay, plan: state.plan };
  const same = model && now.rev === built.rev && now.replay === built.replay && now.plan === built.plan;
  if (!same) {
    // A big map takes a while to lay out, so a busy apply does not get a new
    // one for every event.
    if (model && buildCost > 60 && !rebuildTimer && performance.now() - built.at < buildCost * 6) {
      rebuildTimer = setTimeout(() => { rebuildTimer = null; updateMap(); }, buildCost * 6);
    }
    if (!rebuildTimer) rebuild(now);
  }
  if (!model) return;
  for (const [set, color] of [[state.entered, "#2f7d5b"], [state.flashed, "#d9a521"]]) {
    for (const key of set) { const n = model.nodes.get(key); if (n) pulses.push({ node: n, color, from: performance.now() }); }
    if (!rebuildTimer) set.clear();
  }
  if (state.replay && state.current !== built.current) {
    built.current = state.current;
    const n = model.nodes.get(state.current);
    if (n) pulses.push({ node: n, color: "#d9a521", from: performance.now() });
  }
  showCouncil();
  relook();
  drawConnections(model, links, model.nodes.get(state.selected), { go, showAll: showReach });
  drawPlaces(model, here, { go, matches: filtering() ? matches : null, selected: state.selected });
  drawFilters(model, filter, () => updateMap());
  invalidate();
}

// A run being replayed is a council in session: the emperor in the middle,
// the bishops in their half circle, and what is being decided now.
function showCouncil() {
  const n = state.replay ? state.replayNote : null;
  $("#map-council").hidden = !n;
  if (!n) return;
  const art = $("#map-council-art");
  if (!art.firstChild) {
    let s = '<path d="M8 60 Q95 2 182 60" fill="none" stroke="#d9a521" stroke-width="3"/>';
    for (const i of [-3, 3, -2, 2, -1, 1, 0]) {
      const x = 95 + i * 25, y = 22 + i * i * 2.4, k = i ? 1 : 1.25;
      s += `<circle cx="${x}" cy="${y}" r="${10 * k}" fill="#f5d77a" stroke="#d9a521" stroke-width="2"/>` +
        `<path d="M${x - 10 * k} ${y + 26 * k}Q${x - 9 * k} ${y + 8 * k} ${x} ${y + 7 * k}Q${x + 9 * k} ${y + 8 * k} ${x + 10 * k} ${y + 26 * k}Z" fill="${i ? "#fbf3dc" : "#5e1a5a"}" stroke="#2a0b2e" stroke-width="1.4"/>` +
        `<circle cx="${x}" cy="${y + 1}" r="${5 * k}" fill="#e2b88c" stroke="#2a0b2e" stroke-width="1.2"/>` +
        (i ? `<path d="M${x} ${y + 9}v14M${x - 4} ${y + 14}h8" stroke="#a83222" stroke-width="2"/>` : `<path d="M${x - 6} ${y - 4}v-6l3 3 3-4 3 4 3-3v6z" fill="#d9a521" stroke="#2a0b2e" stroke-width="1"/>`);
    }
    art.innerHTML = s;
  }
  $("#map-council-what").textContent = `Step ${n.at} of ${n.of}` + (n.step ? `: ${n.step.action} ${n.step.name || ""}` : ": before the run");
}

function rebuild(now) {
  const t0 = performance.now();
  const live = state.replay || state.all;
  const note = state.replay && state.replayNote;
  let all = note ? note.ground : live;
  if (!state.replay && state.plan) {
    for (const cloud of CLOUD_ORDER) {
      const changes = (state.plan.changes || []).filter((c) => cloudOfAddress(c.address) === cloud);
      const mine = new Map([...live].filter(([, r]) => r.cloud === cloud));
      for (const [k, r] of withGhosts({ changes }, mine, cloud)) if (r.ghost) { if (all === live) all = new Map(live); all.set(k, r); }
    }
  }
  plan = state.replay ? new Map() : planIndex(state.plan);
  const old = model;
  model = buildModel(all, note ? { present: (key) => live.has(key) } : {});
  model.replaying = Boolean(note);
  layoutMap(model);
  links = buildLinks(model);

  // Keep the viewer where they were: what was in the middle of the view stays
  // there even when its city has been pushed along by another.
  const oldHere = here && here.key;
  here = (oldHere && model.nodes.get(oldHere)) || model.empire;
  if (!cam) { cam = camera(view, model.world); }
  const anchor = old && anchorOf(old);
  cam.setWorld(model.world);
  if (anchor) {
    const n = model.nodes.get(anchor.key), a = centreOf(anchor), b = centreOf(n);
    cam.x += b.x - a.x; cam.y += b.y - a.y; cam.clamp();
  }
  if (note) {
    ruins = [];
    for (const key of note.gone) {
      const n = model.nodes.get(key);
      if (n && n.spot) ruins.push({ name: n.name, spot: n.spot, at: centreOf(n), from: Infinity });
    }
  } else if (old && !old.replaying) fall(old);
  else ruins = [];
  if (!old || old.replaying !== model.replaying) touched = false;
  if (!touched) fitAll();
  scene.setModel(model, ruins);
  built = { ...now, at: performance.now(), current: built.current };
  buildCost = performance.now() - t0;
  onTally(tally(model), live);
  if (!$("#map-legend").hidden) legend();
}

function anchorOf(old) {
  const sel = old.nodes.get(state.selected);
  if (sel && model.nodes.has(sel.key) && inView(sel)) return sel;
  const p = unproject(cam.x, cam.y);
  let n = old.empire;
  for (let next = n; next; ) { n = next; next = n.children.find((c) => within(c, p.x, p.y) && model.nodes.has(c.key)); }
  return n === old.empire ? null : n;
}

// fall leaves ruins where something was deleted. They are cleared away after
// a quarter of a minute.
function fall(old) {
  const now = performance.now();
  ruins = ruins.filter((r) => now - r.from < RUINS_MS);
  if (!model.empire.children.length) return;
  for (const n of old.nodes.values()) {
    if (!n.building || !n.r || n.r.ghost || model.nodes.has(n.key) || !model.nodes.has(n.parent.key) || ruins.length > 60) continue;
    const p = model.nodes.get(n.parent.key), spot = { x: n.spot.x + p.x - n.parent.x, y: n.spot.y + p.y - n.parent.y };
    if (p.children.some((c) => within(c, spot.x + 0.5, spot.y + 0.5))) continue; // built over already
    ruins.push({ name: n.name, spot, at: centreOf({ spot }), from: now });
  }
  if (ruins.length) setTimeout(clearRuins, RUINS_MS + 50);
}
function clearRuins() {
  const left = ruins.filter((r) => performance.now() - r.from < RUINS_MS);
  if (left.length === ruins.length) return;
  ruins = left;
  scene.setModel(model, ruins);
  relook();
  invalidate();
}

// ---- what is bright --------------------------------------------------------
const filtering = () => Boolean(filter.text || filter.groups.size || filter.states.size);
function matches(n) {
  const text = filter.text;
  const self = (m) => (!text || lower(m.name).includes(text) || (m.r && (lower(m.r.type).includes(text) || lower(m.r.name).includes(text))) || lower(englishOf(m.kind)).includes(text)) &&
    (!filter.groups.size || (m.building && filter.groups.has(groupOf(m.kind)))) &&
    (!filter.states.size || (m.building && filter.states.has(m.status.state)));
  return self(n);
}
let bright = null, lit = null;
function relook() {
  const sel = model.nodes.get(state.selected);
  lit = sel ? reachOf(links, sel.key) : null;
  // A place is bright with everything inside it.
  if (sel && !sel.building) { const add = (n) => { lit.add(n.key); n.children.forEach(add); }; add(sel); }
  if (lit) for (const k of [...lit]) for (let p = model.nodes.get(k); p; p = p.parent) if (!p.building) lit.add(p.key);
  const on = filtering();
  bright = !lit && !on ? null : (n) => (!lit || lit.has(n.key)) && (!on || !n.building || matches(n));
  scene.look(bright, sel);
  const all = everyBuilding(model).filter((n) => n.r);
  $("#map-matches").textContent = on ? `${all.filter(matches).length} of ${all.length} buildings match` : "";
}

const isRoad = (e) => e.road || e.host !== undefined ||
  (!e.containment && model.nodes.get(e.from).cloud !== model.nodes.get(e.to).cloud);

// ---- drawing ---------------------------------------------------------------
function invalidate() {
  if (queued) return;
  queued = true;
  requestAnimationFrame(frame);
}

function frame(t) {
  queued = false;
  if (!scene || !model || state.mode !== "map") return;
  if (flight) {
    const k = Math.min(1, (t - flight.t0) / flight.ms), e = 1 - (1 - k) ** 3;
    cam.scale = flight.a.scale * (flight.b.scale / flight.a.scale) ** e;
    cam.x = flight.a.x + (flight.b.x - flight.a.x) * e;
    cam.y = flight.a.y + (flight.b.y - flight.a.y) * e;
    cam.clamp();
    if (k >= 1) flight = null;
  }
  pulses = pulses.filter((p) => t - p.from < 1100 && model.nodes.has(p.node.key));
  couriers = couriers.filter((c) => t - c.t0 < c.ms + 700);
  scene.draw(cam);
  const mine = lit && state.selected ? (links.byKey.get(state.selected) || []).filter((e) => !e.containment) : [];
  const roads = links.edges.filter(isRoad);
  const everything = options.lines ? links.edges.filter((e) => !e.containment && !isRoad(e)) : [];
  overlay.draw(cam, model, {
    selected: state.selected, lit, bright, ruins,
    roads: state.selected ? roads.filter((e) => !mine.includes(e)) : roads,
    lines: mine.length ? mine : everything, nameLines: mine.length > 0,
    guarded: guardedSet(), planOf: (n) => (n.r ? actionFor(plan, n.r) : ""),
    pulses: pulses.map((p) => ({ node: model.nodes.get(p.node.key), color: p.color, k: calm.matches ? 0.5 : (t - p.from) / 1100 })),
    couriers: couriers.map((c) => ride(c, t)).filter(Boolean),
  });
  drawMinimap();
  if (flight || pulses.length || couriers.length) invalidate();
}

let guardedFor = null, guardedKeys = null;
function guardedSet() {
  if (guardedFor !== links) {
    guardedFor = links;
    guardedKeys = new Set(links.edges.filter((e) => e.kind === "guarded by" && !model.nodes.get(e.from).building).map((e) => e.from));
  }
  return guardedKeys;
}

// ---- couriers --------------------------------------------------------------
// mapEvent is called for every live event. Only a recorded call or delivery
// becomes a rider.
export function mapEvent(e) {
  if (!model || state.mode !== "map" || state.replay) return;
  const c = courierFor(e, model);
  if (!c) return;
  calls.seen++;
  if (c.delivery) calls.deliveries++; else if (c.to) calls.placed++; else calls.gate++;
  showTraffic();
  if (options.paused || (c.read && !options.reads && !c.failed)) return;
  const gate = gateOf(model, c.cloud);
  const to = c.to ? model.nodes.get(c.to) : null;
  if (!gate && !to) return;
  // The same call to the same place a moment later rides with the first.
  const twin = couriers.find((x) => x.toKey === c.to && x.fromKey === c.from && x.text === c.text && performance.now() - x.t0 < 400);
  if (twin) { twin.times++; return; }
  if (couriers.length >= MOST_COURIERS) { calls.skipped++; showTraffic(); return; }
  const at = { x: gate ? gate.x + gate.w / 2 : 0, y: 0.4 };
  couriers.push({ ...c, toKey: c.to, fromKey: c.from, city: gate && gate.key, start: at, times: 1, t0: performance.now(), ms: 1300 });
  invalidate();
}

function ride(c, t) {
  const gate = model.nodes.get(c.city), to = model.nodes.get(c.toKey), from = model.nodes.get(c.fromKey);
  if (!gate && !to) return null;
  // The gate is the middle of the city's front wall; a caller comes from the sea.
  const door = gate ? centreOf({ x: gate.x + gate.w / 2, y: 0, w: 0, h: 0 }) : centreOf(to);
  const sea = gate ? centreOf({ x: gate.x + gate.w / 2, y: 3, w: 0, h: 0 }) : door;
  const a = from ? centreOf(from) : sea, b = to ? centreOf(to) : door;
  const k = still() ? 1 : Math.min(1, (t - c.t0) / c.ms);
  const viaDoor = !from && to;
  let x, y;
  if (viaDoor) {
    const [p, q, s] = k < 0.35 ? [sea, door, k / 0.35] : [door, b, (k - 0.35) / 0.65];
    x = p.x + (q.x - p.x) * s; y = p.y + (q.y - p.y) * s;
  } else { x = a.x + (b.x - a.x) * k; y = a.y + (b.y - a.y) * k; }
  return { ...c, x, y };
}

function showTraffic() {
  const n = (v, one, many) => `${v} ${v === 1 ? one : many}`;
  $("#map-traffic").textContent = !calls.seen
    ? "No API calls since this page opened. Nimbus routes no packets, so there is no network traffic data."
    : `${n(calls.seen, "event", "events")} since this page opened: ${n(calls.placed, "call", "calls")} to a resource, ${calls.gate} naming none, ${n(calls.deliveries, "delivery", "deliveries")}` +
      (calls.skipped ? `, ${calls.skipped} too many to draw` : "") + ". No network traffic data.";
}

// ---- moving about ----------------------------------------------------------
function inView(n) {
  const p = centreOf(n), s = cam.toScreen(p.x, p.y);
  return s.x > 60 && s.y > 60 && s.x < view.width - 60 && s.y < view.height - 60;
}

function moveTo(target, far) {
  const b = { x: target.x, y: target.y, scale: Math.min(cam.max, Math.max(cam.min, target.scale)) };
  if (calm.matches || !far) { Object.assign(cam, b); cam.clamp(); flight = null; } else flight = { a: { x: cam.x, y: cam.y, scale: cam.scale }, b, t0: performance.now(), ms: 650 };
  invalidate();
}

// frameBox puts a box in the part of the view the list does not cover.
function frameBox(b, most = 1.6) {
  const cover = sideWidth();
  const scale = Math.min(most, Math.min((view.width - cover) / b.w, view.height / b.h) * 0.86);
  return { x: b.x + b.w / 2 - cover / 2 / scale, y: b.y + b.h / 2, scale };
}
const sideWidth = () => ($("#map-side").classList.contains("closed") || view.width < 700 ? 0 : 264);

function flyTo(n, zoom = true) {
  touched = true;
  if (n.kind === "empire") return fitAll(true);
  const b = boundsOf(n), f = frameBox(b, n.building && !n.children.length ? 1.25 : 1.6);
  if (n.building && !n.children.length) { const c = centreOf(n); f.x = c.x - sideWidth() / 2 / Math.max(1.15, f.scale); f.y = c.y; f.scale = zoom ? Math.max(1.15, Math.min(cam.scale, 1.6)) : cam.scale; }
  moveTo(f, true);
}

function fitAll(animate = false) {
  // The sea and the empty ground beyond are not worth a third of the view.
  const e = model.empire, all = { x: e.x, y: e.y, w: e.w, h: e.h + model.quay + 1 };
  moveTo(frameBox(boundsOf(all), 1.1), animate);
}

function showReach() {
  const keys = [...nearOf(links, state.selected)].map((k) => model.nodes.get(k)).filter(Boolean);
  const b = keys.map((n) => (n.building ? boundsOf({ x: n.spot.x, y: n.spot.y, w: 1, h: 1 }) : boundsOf(n)));
  const x = Math.min(...b.map((k) => k.x)), y = Math.min(...b.map((k) => k.y));
  touched = true;
  moveTo(frameBox({ x, y, w: Math.max(...b.map((k) => k.x + k.w)) - x, h: Math.max(...b.map((k) => k.y + k.h)) - y }), true);
}

// go is a choice from the list, the trail or the connections.
function go(n) {
  if (n.kind === "empire") { here = n; onSelect(null); fitAll(true); return; }
  here = n.children.length ? n : n.parent;
  flyTo(n);
  onSelect(n.key);
}

export function flyToKey(key) {
  const n = model && model.nodes.get(key);
  if (n) { here = n.children.length ? n : n.parent; flyTo(n); }
}

export function flyToCloud(cloud) {
  const c = model && model.empire.children.find((x) => x.cloud === cloud);
  if (c) { here = c; flyTo(c); updateMap(); }
}

// ---- the pointer -----------------------------------------------------------
const within = (n, x, y) => x >= n.x && x < n.x + n.w && y >= n.y && y < n.y + n.h;

// at finds what is under a point. A building stands up from its plot, so the
// ground a little below the point is asked too, nearest the viewer first.
function at(sx, sy) {
  const w = cam.toWorld(sx, sy);
  for (let d = 84; d >= 0; d -= 7) {
    const p = unproject(w.x, w.y + d), n = standing(p.x, p.y);
    if (n && Math.abs(w.x - centreOf(n).x) < 46) return n;
  }
  const p = unproject(w.x, w.y);
  let n = null, next = model.empire.children.find((c) => !c.absent && within(c, p.x, p.y));
  while (next) { n = next; next = n.children.find((c) => !c.zone && !c.absent && within(c, p.x, p.y)); }
  return n;
}
function standing(x, y) {
  let found = null;
  const walk = (n) => {
    if (n.absent) return;
    if (n.spot && x >= n.spot.x && x < n.spot.x + 1 && y >= n.spot.y && y < n.spot.y + 1) { found = n; return; }
    for (const c of n.children) { if (found) return; if (within(c, x, y) || c.kind === "city") walk(c); }
  };
  walk(model.empire);
  return found;
}

function wire() {
  const el = $("#map-overlay"), pointers = new Map();
  let moved = 0, pinch = 0;
  const local = (ev) => { const r = el.getBoundingClientRect(); return { x: ev.clientX - r.left, y: ev.clientY - r.top }; };
  el.addEventListener("pointerdown", (ev) => {
    el.setPointerCapture(ev.pointerId);
    pointers.set(ev.pointerId, local(ev));
    if (pointers.size === 1) moved = 0;
    pinch = 0;
    drawHover(null);
  });
  el.addEventListener("pointermove", (ev) => {
    if (!model) return;
    const p = local(ev), was = pointers.get(ev.pointerId);
    if (!was) {
      const n = at(p.x, p.y);
      hover = n;
      el.style.cursor = n ? "pointer" : "grab";
      drawHover(n, links, p.x, p.y, view);
      return;
    }
    if (pointers.size === 1) {
      moved += Math.abs(p.x - was.x) + Math.abs(p.y - was.y);
      if (moved > 5) { flight = null; touched = true; el.style.cursor = "grabbing"; cam.pan(p.x - was.x, p.y - was.y); invalidate(); }
    }
    pointers.set(ev.pointerId, p);
    if (pointers.size === 2) {
      const [a, b] = [...pointers.values()], d = Math.hypot(a.x - b.x, a.y - b.y);
      if (pinch) { touched = true; cam.zoomAt((a.x + b.x) / 2, (a.y + b.y) / 2, d / pinch); invalidate(); }
      pinch = d; moved = 99;
    }
  });
  const up = (ev) => {
    const p = pointers.get(ev.pointerId);
    pointers.delete(ev.pointerId); pinch = 0;
    el.style.cursor = "grab";
    if (!p || moved > 5 || ev.type === "pointercancel" || !model) return;
    const n = at(p.x, p.y);
    if (n) here = n.children.length ? n : n.parent;
    onSelect(n ? n.key : null);
  };
  el.addEventListener("pointerup", up);
  el.addEventListener("pointercancel", up);
  el.addEventListener("pointerleave", () => { hover = null; drawHover(null); });
  el.addEventListener("dblclick", (ev) => { if (!model) return; const p = local(ev), n = at(p.x, p.y); if (n) flyTo(n); });
  el.addEventListener("wheel", (ev) => {
    ev.preventDefault();
    if (!model) return;
    const p = local(ev);
    flight = null; touched = true;
    cam.zoomAt(p.x, p.y, Math.exp(-ev.deltaY * (ev.deltaMode ? 0.05 : 0.0016)));
    drawHover(null);
    invalidate();
  }, { passive: false });

  el.addEventListener("keydown", (ev) => {
    if (!model || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const step = 90, keys = { ArrowLeft: [step, 0], ArrowRight: [-step, 0], ArrowUp: [0, step], ArrowDown: [0, -step] };
    if (keys[ev.key]) { touched = true; flight = null; cam.pan(...keys[ev.key]); invalidate(); }
    else if (ev.key === "+" || ev.key === "=") zoomBy(1.3);
    else if (ev.key === "-") zoomBy(1 / 1.3);
    else if (ev.key === "0") { touched = false; fitAll(true); }
    else if (ev.key === "Escape") onSelect(null);
    else if (/^[np]$/i.test(ev.key)) stepBy(ev.key.toLowerCase() === "n" ? 1 : -1);
    else return;
    ev.preventDefault();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "/" || state.mode !== "map" || /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName)) return;
    ev.preventDefault(); $("#filter").focus();
  });

  $("#filter").addEventListener("input", (ev) => { filter.text = lower(ev.target.value.trim()); searchAt = -1; if (state.mode === "map" && model) updateMap(); });
  $("#filter").addEventListener("keydown", (ev) => {
    if (state.mode !== "map" || !model) return;
    if (ev.key === "Enter") { ev.preventDefault(); nextMatch(ev.shiftKey ? -1 : 1); }
    if (ev.key === "Escape") { ev.target.value = ""; filter.text = ""; updateMap(); }
  });
  $("#map-in").addEventListener("click", () => zoomBy(1.4));
  $("#map-out").addEventListener("click", () => zoomBy(1 / 1.4));
  $("#map-fit").addEventListener("click", () => { if (model) { touched = false; fitAll(true); } });
  const flag = (id, key, after) => {
    const b = $(id); b.setAttribute("aria-pressed", String(options[key]));
    b.addEventListener("click", () => { options[key] = !options[key]; b.setAttribute("aria-pressed", String(options[key])); remember(); after(); });
  };
  flag("#map-pause", "paused", () => { couriers = []; invalidate(); });
  flag("#map-reads", "reads", () => {});
  flag("#map-lines", "lines", invalidate);
  $("#map-help").addEventListener("click", () => { const l = $("#map-legend"); l.hidden = !l.hidden; $("#map-help").setAttribute("aria-expanded", String(!l.hidden)); if (!l.hidden && model) legend(); });
  $("#map-legend-close").addEventListener("click", () => { $("#map-legend").hidden = true; $("#map-help").setAttribute("aria-expanded", "false"); $("#map-help").focus(); });
  $("#map-places-toggle").addEventListener("click", () => {
    const open = $("#map-side").classList.toggle("closed") === false;
    $("#map-places-toggle").setAttribute("aria-expanded", String(open));
  });
  if (window.innerWidth < 900) { $("#map-side").classList.add("closed"); $("#map-places-toggle").setAttribute("aria-expanded", "false"); }

  const mini = $("#map-mini");
  const jump = (ev) => {
    if (!model || !(ev.buttons & 1)) return;
    const r = mini.getBoundingClientRect(), m = miniScale();
    touched = true; flight = null;
    cam.x = (ev.clientX - r.left - m.x) / m.k; cam.y = (ev.clientY - r.top - m.y) / m.k; cam.clamp(); invalidate();
  };
  mini.addEventListener("pointerdown", (ev) => { mini.setPointerCapture(ev.pointerId); jump(ev); });
  mini.addEventListener("pointermove", jump);
  new ResizeObserver(() => { if (scene && state.mode === "map") { measureStage(); if (model) { cam.setWorld(model.world); if (!touched) fitAll(); invalidate(); } } }).observe($("#map-stage"));
  showTraffic();
}

function zoomBy(f) { if (!model) return; touched = true; flight = null; cam.zoomAt(view.width / 2, view.height / 2, f); invalidate(); }

function stepBy(d) {
  const list = here.children.length ? here.children : (here.parent || here).children;
  const i = list.findIndex((n) => n.key === state.selected);
  const n = list[(i + d + list.length) % list.length] || list[0];
  if (n) { const keep = here; flyTo(n); onSelect(n.key); here = keep; }
}

let searchAt = -1;
function nextMatch(d) {
  const found = [...model.nodes.values()].filter((n) => n.r && !n.absent && matches(n)).sort((a, b) =>
    Number(!lower(a.name).startsWith(filter.text)) - Number(!lower(b.name).startsWith(filter.text)) || a.name.localeCompare(b.name));
  if (!filtering() || !found.length) return;
  searchAt = (searchAt + d + found.length) % found.length;
  go(found[searchAt]);
  $("#map-matches").textContent += `, showing ${searchAt + 1}`;
}

// ---- the small map ---------------------------------------------------------
function miniScale() {
  const c = $("#map-mini"), e = model.empire, b = boundsOf({ x: e.x, y: e.y, w: e.w, h: e.h + model.quay + 1 });
  const k = Math.min(c.clientWidth / b.w, c.clientHeight / b.h) * 0.94;
  return { k, x: c.clientWidth / 2 - (b.x + b.w / 2) * k, y: c.clientHeight / 2 - (b.y + b.h / 2) * k };
}
function drawMinimap() {
  const c = $("#map-mini"), dpr = Math.min(2, window.devicePixelRatio || 1);
  if (!c.clientWidth) return;
  if (c.width !== Math.round(c.clientWidth * dpr)) { c.width = Math.round(c.clientWidth * dpr); c.height = Math.round(c.clientHeight * dpr); }
  const g = c.getContext("2d"), m = miniScale();
  g.setTransform(dpr, 0, 0, dpr, 0, 0);
  g.fillStyle = "#1b4c80"; g.fillRect(0, 0, c.clientWidth, c.clientHeight);
  const quad = (x, y, w, h, fill, stroke) => {
    g.beginPath();
    for (const [px, py] of [[x, y], [x + w, y], [x + w, y + h], [x, y + h]]) { g.lineTo((px - py) * 64 * m.k + m.x, (px + py) * 32 * m.k + m.y); }
    g.closePath(); g.fillStyle = fill; g.fill(); if (stroke) { g.strokeStyle = stroke; g.lineWidth = 1; g.stroke(); }
  };
  const e = model.empire;
  quad(e.x - 400, e.y - 400, e.w + 800, 400 - e.y, "#c9a24a");
  for (const n of e.children) {
    if (n.absent) continue;
    quad(n.x, n.y, n.w, n.h, "#eadfc4", "#" + tableOf(n.cloud).BANNER.toString(16).padStart(6, "0"));
    for (const k of n.children) if (!k.building) { quad(k.x, k.y, k.w, k.h, k.kind === "network" ? "#c98a6b" : "#cdb983"); if (k.kind === "network") for (const d of k.children) if (!d.building) quad(d.x, d.y, d.w, d.h, "#7fa58a"); }
  }
  const sel = model.nodes.get(state.selected);
  if (sel) { const p = centreOf(sel); g.beginPath(); g.arc(p.x * m.k + m.x, p.y * m.k + m.y, 4, 0, 7); g.fillStyle = "#f5d77a"; g.fill(); g.strokeStyle = "#2a0b2e"; g.lineWidth = 1.5; g.stroke(); }
  const a = cam.toWorld(0, 0), b = cam.toWorld(view.width, view.height);
  g.strokeStyle = "#2a0b2e"; g.lineWidth = 3.5; g.strokeRect(a.x * m.k + m.x, a.y * m.k + m.y, (b.x - a.x) * m.k, (b.y - a.y) * m.k);
  g.strokeStyle = "#fff"; g.lineWidth = 1.6; g.strokeRect(a.x * m.k + m.x, a.y * m.k + m.y, (b.x - a.x) * m.k, (b.y - a.y) * m.k);
}

// ---- the legend and the picture --------------------------------------------
let sheet = null;
function legend() {
  if (!sheet) sheet = paintSheet((w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h }));
  drawLegend(model, links, (kind) => {
    const c = Object.assign(document.createElement("canvas"), { width: 88, height: 88 }), f = sheet.frames[kind];
    // The building stands in the lower part of its cell.
    c.getContext("2d").drawImage(sheet.canvas, f.x + 10, f.y + f.h - 300, CELL_W * 2 - 20, 300, 0, 0, 88, 88);
    c.setAttribute("aria-hidden", "true");
    return c;
  });
}

// exportMap is the map as it is on the screen, names included.
export function exportMap() {
  if (!scene || !model) return;
  scene.draw(cam); // the drawing buffer is only sure to be there right after
  const top = $("#map-overlay"), c = Object.assign(document.createElement("canvas"), { width: top.width, height: top.height });
  const g = c.getContext("2d");
  g.drawImage(scene.canvas, 0, 0, c.width, c.height);
  g.drawImage(top, 0, 0);
  c.toBlob((blob) => {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = "nimbus-map.png";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  });
}

// For the tests that drive a real browser: what the map says it is showing.
export const mapState = () => ({
  tally: model && tally(model), scale: cam && cam.scale, couriers: couriers.length, calls: { ...calls }, moving: Boolean(flight || couriers.length || pulses.length),
  buildMs: buildCost, renderer: scene && scene.renderer(),
});
