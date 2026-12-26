// The map: the camera, the pointer and the keyboard, and what is drawn when.
//
// What the map SAYS is decided in the pure modules (map-model, map-links,
// map-traffic); this file only looks at them. It redraws when something has
// changed and is otherwise still.

import { $ } from "./dom.js";
import { state, onMap } from "./state.js";
import { displayName } from "./types.js";
import { withGhosts, planIndex, actionFor } from "./plan.js";
import { camera, cityBefore, hash32, project, unproject } from "./map-geo.js";
import { buildModel, stepModel, tally } from "./map-model.js";
import * as flat from "./map-layout.js";
import * as flatWays from "./map-ways.js";
import * as round from "./world-layout.js";
import * as roundWays from "./world-ways.js";
import { buildLinks, reachOf, nearOf } from "./map-links.js";
import { middle } from "./map-labels.js";
import { courierFor, gateOf, raceFor, wayOf } from "./map-traffic.js";
import { lapAt, startOf as raceStart, RACE_MS } from "./map-race.js";
import { cloudOfAddress, tableOf, CLOUD_ORDER } from "./map-clouds.js";
import { edgeStyle } from "./map-kinds.js";
import { searchOf } from "./map-search.js";
import { createScene } from "./map-scene.js";
import { createWorldScene } from "./world-scene.js";
import { worldCamera, clearView, BEFORE, FLY_TILTS, PLOT } from "./world-geo.js";
import { frontOf } from "./world-town.js";
import { firstView, fitView, flightOver, along, FLIGHT_MS } from "./world-flight.js";
import { roofOf } from "./world-models.js";
import { arcsOf, strengthOf, shows } from "./world-arcs.js";
import { bundled, farOff } from "./world-bundles.js";
import { createOverlay } from "./map-overlay.js";
import { createWorldOverlay } from "./world-overlay.js";
import { initPanels, apply as applyPanels, followSelection, covered } from "./world-panels.js";
import { drawPlaces, drawConnections, drawHover, drawFilters, drawLegend, inWords, news } from "./map-panel.js";
import { getQueues } from "./api.js";
import { counter, SOON } from "./map-waiting.js";
import { wheelMove, pinches } from "./map-hand.js";
import { sharpener } from "./world-sharp.js";

const lower = (s) => String(s || "").toLowerCase();
const calm = window.matchMedia("(prefers-reduced-motion: reduce)");

// At most this many riders at once. Past it they are counted and not drawn,
// and the traffic line says how many.
const MOST_COURIERS = 40;
const RUINS_MS = 15000;

// There are two pictures of the empire, the 3D world and the 2D map. Each has
// a scene, a camera, a layout and streets of its own; everything else in this
// file is for both. `kit` is what is the picture's own and pure.
const FLAT = { layout: flat.layoutMap, ...pick(flat), ways: flatWays.buildWays, lane: flatWays.lane, within: (n, x, y) => x >= n.x && x < n.x + n.w && y >= n.y && y < n.y + n.h };
const ROUND = { layout: round.layoutWorld, ...pick(round), ways: roundWays.buildWays, lane: roundWays.lane, within: round.within };
function pick({ boundsOf, centreOf, fallen }) { return { boundsOf, centreOf, fallen }; }
const pictures = { world: { make: createWorldScene, kit: ROUND, write: createWorldOverlay }, map: { make: createScene, kit: FLAT, write: createOverlay } };
const { trace } = flatWays;
let kit = FLAT;
const centreOf = (n) => kit.centreOf(n), boundsOf = (n) => kit.boundsOf(n), within = (n, x, y) => kit.within(n, x, y);
let scene = null, overlay = null, cam = null;
let model = null, links = null, built = {}, buildCost = 0, rebuildTimer = null;
let here = null;               // the place the list is showing
let touched = false;           // the viewer has moved the camera themself
let queued = false, flight = null, tour = null;
let ways = null, drawn = "";     // the streets, and which ways are painted on them
let clock = 0, tick = 0;         // the scenery's own time, which stops with it
let couriers = [], pulses = [], ruins = [];
const races = new Map(); // the functions that run, and since when
let hover = null, onSelect = () => {}, onTally = () => {}, onCity = () => {};
let plan = new Map();
const filter = { text: "", groups: new Set(), states: new Set() };
const calls = { own: 0, seen: 0, placed: 0, gate: 0, deliveries: 0, skipped: 0 };
// `arcs` is what `lines` is on the 2D map: all connections, which the 3D world
// shows from the start, since they fly over the roofs.
const options = { paused: false, reads: false, lines: false, arcs: true, night: false };

const view = { width: 1, height: 1 };

export function initMap(handlers) {
  onSelect = handlers.onSelect;
  onTally = handlers.onTally || onTally;
  onCity = handlers.onCity || onCity;
  try { Object.assign(options, JSON.parse(localStorage.getItem("nimbus.map") || "{}")); } catch (_) { /* no storage */ }
  wire();
  initPanels(() => { if (!$("#map-legend").hidden && model) legend(); invalidate(); });
}

const showLinesButton = () => $("#map-lines").setAttribute("aria-pressed", String(state.mode === "world" ? options.arcs : options.lines));
const remember = () => { try { localStorage.setItem("nimbus.map", JSON.stringify(options)); } catch (_) { /* no storage */ } };
const still = () => calm.matches || options.paused;

// start loads a renderer, once. A browser that has none gets told so, and
// Classic, which needs nothing, is one click away.
function start(p) {
  if (!p.starting) {
    p.starting = p.make($("#map-stage")).then((s) => {
      p.scene = s;
      s.canvas.style.display = "none";
      s.onRestored = invalidate;
      updateMap();
    }).catch((err) => {
      p.failed = String((err && err.message) || err);
      updateMap();
    });
  }
}

// choose makes the picture that is asked for the one that is drawn.
function choose() {
  const p = pictures[state.mode];
  $("#map-failed").hidden = !p.failed;
  if (p.failed) { $("#map-failed-why").textContent = p.failed; $("#map-failed-2d").hidden = state.mode !== "world"; }
  for (const q of Object.values(pictures)) if (q.scene) q.scene.canvas.style.display = q === p ? "" : "none";
  if (!p.scene) {
    scene = null;
    if (overlay) overlay.clear();
    if (!p.failed) start(p);
    return false;
  }
  if (scene === p.scene) return true;
  scene = p.scene;
  overlay = p.overlay = p.overlay || p.write($("#map-overlay"));
  measureStage();
  const was = cam;
  endTour();
  cam = p.cam || null;
  flight = null; drawn = "";
  // The other picture looks at the same place, so that nobody is lost. It is
  // laid out in its own way, and rebuild() moves the camera with the place.
  if (model && was && cam) { cam.setWorld(model.world); cam.x = was.x; cam.y = was.y; if (cam.settle) cam.settle(); }
  return true;
}

// setScene gives the picture its model, and the camera its ground.
function setScene() {
  const p = pictures[state.mode], town = scene.setModel(model, ruins);
  p.shown = model;
  if (!cam) cam = p.cam = scene.world ? worldCamera(view, model.world, town.heights) : camera(view, model.world);
  if (scene.world) cam.land = town.heights;
  drawn = "";
}

function measureStage() {
  const box = $("#map-stage");
  view.width = Math.max(1, box.clientWidth);
  view.height = Math.max(1, box.clientHeight);
  scene.resize(view.width, view.height);
  overlay.resize(view.width, view.height, Math.min(2, window.devicePixelRatio || 1));
}

// ---- building --------------------------------------------------------------
const pause = (cost) => Math.min(cost * 6, Math.max(1000, cost * 2));
// updateMap is what render() calls. It rebuilds only when the resources, the
// replay or the plan are not the ones already drawn.
export function updateMap() {
  applyPanels();
  if (!onMap()) { endTour(); return; }
  showLinesButton();
  if (!choose()) return;
  followSelection(state.selected);
  const now = { rev: state.rev, replay: state.replay, plan: state.plan, kit: pictures[state.mode].kit };
  const same = model && now.kit === built.kit && now.rev === built.rev && now.replay === built.replay && now.plan === built.plan;
  if (!same) {
    // A big map takes a while to lay out, so a busy apply does not get a new
    // one for every event. A single change is never kept waiting long.
    // Going into a replay or out of it is asked for, and does not wait either.
    const asked = Boolean(now.replay) !== Boolean(built.replay);
    if (asked && rebuildTimer) { clearTimeout(rebuildTimer); rebuildTimer = null; }
    const rest = pause(buildCost) - (performance.now() - built.at);
    if (model && !asked && now.kit === built.kit && buildCost > 60 && !rebuildTimer && rest > 0) {
      rebuildTimer = setTimeout(() => { rebuildTimer = null; updateMap(); }, rest);
    }
    if (!rebuildTimer || now.kit !== built.kit) rebuild(now);
  }
  if (!model) return;
  waits.within(SOON);
  for (const [set, color] of [[state.entered, "#2f7d5b"], [state.flashed, "#d9a521"]]) {
    for (const key of set) { const n = model.nodes.get(key); if (n) { pulses.push({ node: n, color, from: performance.now() }); set.delete(key); } }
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
  drawPlaces(model, here, { go, matches: search && search.bright, selected: state.selected });
  drawFilters(model, filter, () => updateMap());
  say();
  invalidate();
}

// say tells a screen reader what was chosen or gone to. Not what the page
// opens with, and not again because something else in the world has changed.
let told = null;
function say() {
  const now = { chosen: state.selected, at: here.key };
  const n = told && news(told, now);
  if (n) $("#map-said").textContent = inWords(model.nodes.get(n) || (n === here.key ? here : null));
  told = now;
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
  const old = model, before = built.kit || now.kit;
  const present = note ? (key) => live.has(key) : null;
  // Every step of a run stands on the same ground, which is laid out once.
  // To lay it out for each took most of a second (2026-12-26).
  const step = note && old && old.replaying && before === now.kit && stepModel(old, all, present);
  if (!step) {
    model = buildModel(all, { present });
    model.replaying = Boolean(note);
    now.kit.layout(model);
    ways = now.kit.ways(model);
  }
  links = buildLinks(model);
  drawn = "";

  // Keep the viewer where they were: what was in the middle of the view stays
  // there even when its city has been pushed along by another.
  const oldHere = here && here.key;
  here = (oldHere && model.nodes.get(oldHere)) || model.empire;
  // Both layouts are asked where it is, each about its own.
  kit = before;
  const anchor = old && cam && anchorOf(old), first = !cam, from = anchor && centreOf(anchor);
  kit = now.kit;
  if (cam) cam.setWorld(model.world);
  if (anchor) {
    const n = model.nodes.get(anchor.key), a = from, b = centreOf(n);
    cam.x += b.x - a.x; cam.y += b.y - a.y; cam.clamp();
    if (cam.settle && (b.x !== a.x || b.y !== a.y)) cam.settle();
  }
  if (note) {
    ruins = [];
    for (const key of note.gone) {
      const n = model.nodes.get(key);
      if (n && n.spot) ruins.push({ name: n.name, spot: n.spot, world: n.at, turn: n.frame && n.frame.a, at: centreOf(n), from: Infinity });
    }
  } else if (old && !old.replaying && before === kit) fall(old);
  else ruins = [];
  state.deleted.clear();
  if (!old || old.replaying !== model.replaying) touched = false;
  setScene();
  holding = [...model.nodes.values()].some((n) => n.kind === "steps" || n.kind === "station");
  if (state.replay) endTour();
  if (tour) tour.at = tourStops();
  if (!tour && (!touched || first)) opening();
  // Not only at the first drawing: a live page is drawn once before it has
  // heard of any resource, and there is nothing to fly to yet.
  if (scene.world && !tour && !touched && !flown() && !still() && !state.replay && !state.selected) startTour();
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
  for (const r of kit.fallen(old, model, state.deleted).slice(0, 60)) ruins.push({ ...r, from: now });
  if (ruins.length) setTimeout(clearRuins, RUINS_MS + 50);
}
function clearRuins() {
  const left = ruins.filter((r) => performance.now() - r.from < RUINS_MS);
  if (left.length === ruins.length) return;
  ruins = left;
  if (scene) setScene();
  relook();
  invalidate();
}

// ---- what is bright --------------------------------------------------------
let bright = null, lit = null, search = null;
function relook() {
  const sel = model.nodes.get(state.selected);
  lit = sel ? reachOf(links, sel.key) : null;
  // A place is bright with everything inside it.
  if (sel && !sel.building) { const add = (n) => { lit.add(n.key); n.children.forEach(add); }; add(sel); }
  if (lit) for (const k of [...lit]) for (let p = model.nodes.get(k); p; p = p.parent) if (!p.building) lit.add(p.key);
  // What is chosen is shown with all it is connected to, also out of a search.
  search = searchOf(model, filter);
  bright = lit ? (n) => lit.has(n.key) : search && search.bright;
  scene.look(bright, sel);
  drawn = "";
  $("#map-matches").textContent = search ? `${search.hits.size} found` : "";
}

// The messages that wait in each queue: on its plaque, on its steps and in the
// inspector. A replay is of another time, and shows none.
let holding = false; // is there any queue here
const waits = counter({
  ask: getQueues, wanted: () => holding && onMap() && !document.hidden && !state.replay,
  changed: (now) => { state.queues = now; if (!model) return; drawConnections(model, links, model.nodes.get(state.selected), { go, showAll: showReach }); invalidate(); },
});
const NOBODY = new Map();
let written = []; // the labels of the last picture
// The city whose folded banner is open: under the pointer, or tapped.
let opened = null;
const chipAt = (x, y) => written.find((l) => l.compact && x >= l.x && x <= l.x + l.w && y >= l.y && y <= l.y + l.h);
function openChip(key) { if (opened !== key) { opened = key; invalidate(); } }
const queuesNow = () => { const now = state.replay ? NOBODY : state.queues; if (scene.queues) scene.queues(now); return now; };

// lookedAt tells the page which city is before the viewer, once a move of the
// camera has brought another there. A flight says it where it ends.
let looked = "";
function lookedAt() {
  const at = Math.round(cam.x) + "," + Math.round(cam.y);
  if (at === looked) return;
  looked = at;
  const now = cityBefore(model.empire.children.filter((c) => !c.absent).map((c) => [c.cloud, boundsOf(c)]), cam.x, cam.y, state.cloud);
  if (now && now !== state.cloud) onCity(now);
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
  if (!onMap()) endTour();
  if (!scene || !model || !onMap()) return;
  if (tour) tourStep(t);
  if (flight) {
    const k = Math.min(1, (t - flight.t0) / flight.ms), e = 1 - (1 - k) ** 3;
    // In 3D a long way is flown in a bow, up and down again.
    cam.scale = flight.a.scale * (flight.b.scale / flight.a.scale) ** e * Math.exp(-(flight.bow || 0) * Math.sin(Math.PI * e));
    cam.x = flight.a.x + (flight.b.x - flight.a.x) * e;
    cam.y = flight.a.y + (flight.b.y - flight.a.y) * e;
    cam.clamp();
    if (flight.turn) { cam.yaw = flight.a.yaw + (flight.b.yaw - flight.a.yaw) * e; cam.tilt = flight.a.tilt + (flight.b.tilt - flight.a.tilt) * e; }
    if (cam.settle) cam.settle();
    if (k >= 1) flight = null;
  }
  const gliding = cam.step ? (still() ? (cam.settle(), false) : cam.step(Math.min(0.1, Math.max(0.001, (t - tick) / 1000)))) : false;
  if (!flight && !tour) lookedAt();
  const leaning = cam.eye ? lean() : false;
  if (leaning && cam.settle && still()) cam.settle();
  searching = false;
  pulses = pulses.filter((p) => t - p.from < 1100 && model.nodes.has(p.node.key));
  couriers = couriers.filter((c) => t - c.t0 < c.ms + 700);
  if (moves()) { clock += Math.min(0.1, Math.max(0, (t - tick) / 1000)); }
  tick = t;
  const riding = couriers.map((c) => ride(c, t)).filter(Boolean);
  for (const [k, since] of races) if (t - since >= RACE_MS || !model.nodes.has(k)) races.delete(k);
  // With motion off the team stands on its track for as long.
  const teams = [...races].map(([key, since]) => ({ key, ...(lapAt(still() ? 0 : Math.max(0, t - since)) || lapAt(0)) }));
  if (scene.races) scene.races(teams);
  if (scene.riders) { scene.riders(riding); for (const r of riding) r.solid = true; }
  scene.alive(clock, cam);
  if (cam.eye) return drawWorld(t, riding, gliding || leaning);
  const mine = lit && state.selected ? (links.byKey.get(state.selected) || []).filter((e) => !e.containment) : [];
  const roads = links.edges.filter(isRoad);
  const everything = options.lines ? links.edges.filter((e) => !e.containment && !isRoad(e)) : [];
  const roadList = walked(state.selected ? roads.filter((e) => !mine.includes(e)) : roads);
  const lineList = walked(mine.length ? mine : everything);
  paintWays(roadList, lineList, mine.length > 0);
  scene.draw(cam);
  written = overlay.draw(cam, model, {
    selected: state.selected, lit, bright, ruins,
    roads: roadList, lines: lineList, nameLines: mine.length > 0, panels: panels(),
    guarded: guardedSet(), queues: queuesNow(), planOf: (n) => (n.r ? actionFor(plan, n.r) : ""),
    pulses: pulses.map((p) => ({ node: model.nodes.get(p.node.key), color: p.color, k: still() ? 0.5 : Math.max(0, t - p.from) / 1100 })),
    couriers: riding, teams, sees: cam.land && cam.land.sees,
  });
  after(gliding || leaning);
}

const sharp = sharpener();
let settling = null;
// drawWorld is the 3D picture, once everything has moved.
function drawWorld(t, riding, moving) {
  const list = flying(), how = sharp([cam.eye.x, cam.eye.y, cam.eye.z, cam.look.x, cam.look.y, cam.look.z, cam.shift, cam.lift].join(), t, scene.full());
  scene.sharp(how.ratio); scene.night(options.night);
  clearTimeout(settling); if (how.until) settling = setTimeout(invalidate, how.until - t + 4);
  scene.draw(cam);
  written = overlay.draw(cam, model, {
    selected: state.selected, opened, night: options.night, lit, bright, ruins, arcs: list, panels: panels(),
    guarded: guardedSet(), queues: queuesNow(), planOf: (n) => (n.r ? actionFor(plan, n.r) : ""),
    pulses: pulses.map((p) => ({ node: model.nodes.get(p.node.key), color: p.color, k: still() ? 0.5 : Math.max(0, t - p.from) / 1100 })),
    couriers: riding, sees: cam.land && cam.land.sees,
  });
  after(moving);
}

// flying are the ribbons there are now. What is chosen always shows its own.
// They are laid again only when something about them has changed.
let arcs = [], arcsFor = null, inTheAir = [], far = false;
function flying() {
  if (arcsFor !== links || arcs.land !== cam.land) { arcs = arcsOf(model, links, cam.land.floor); arcs.land = cam.land; arcsFor = links; drawn = ""; }
  far = farOff(cam.dist, far);
  const sel = model.nodes.get(state.selected), key = ["air", state.selected, options.arcs, far, Math.round(Math.log(cam.nowScale) * 4)].join();
  if (key === drawn) return inTheAir;
  drawn = key;
  inTheAir = arcs.map((a) => { const strength = strengthOf(a, sel && sel.key, bright, model); return { ...a, strength, chosen: Boolean(sel) && strength === 1 }; }).filter((a) => shows(a, options.arcs));
  if (far) inTheAir = bundled(inTheAir, model, cam.land.floor);
  // The chosen one's have their word first.
  inTheAir.sort((a, b) => Number(b.chosen) - Number(a.chosen));
  scene.setArcs(inTheAir); scene.setMark(sel, cam.nowScale);
  return inTheAir;
}

function after(moving) {
  drawMinimap();
  if (flight || tour || moving || pulses.length || couriers.length || races.size || searching) invalidate();
  else if (moves()) { clearTimeout(breath); breath = setTimeout(invalidate, scene.world ? 24 : 45); }
}

// The sea and the streets move at about twenty pictures a second, and only
// while somebody can see them.
let breath = null;
const moves = () => !still() && !document.hidden;
document.addEventListener("visibilitychange", () => { invalidate(); waits.within(0); });
calm.addEventListener("change", () => invalidate());

// walked finds the way of each connection. A search takes a moment, so a map
// with thousands of them finds the rest in the pictures that follow.
let searching = false;
function walked(list) {
  const until = performance.now() + 14, out = [];
  for (const e of list) {
    const points = ways.wayFor(e.from, e.to, () => performance.now() < until);
    if (points === undefined) { searching = true; continue; }
    if (!points) continue;
    if (!e.trace || e.on !== ways) { e.trace = trace(e.road ? points : kit.lane(points, hash32(e.from + e.to + e.kind))); e.on = ways; }
    out.push({ e, trace: e.trace, style: edgeStyle(e.kind), built: e.road ? (/circuit/.test(e.kind) ? "circuit" : /VPN/.test(e.kind) ? "vpn" : "peering") : null });
  }
  return out;
}
function paintWays(roads, lines, chosen) {
  // Widths are in the ground's own measure but never thinner than can be
  // seen, so they are painted again when the scale has changed enough.
  const key = [Math.round(Math.log(cam.scale) * 7), roads.length, lines.length, state.selected, options.lines, chosen].join();
  if (key === drawn) return;
  drawn = key;
  scene.setWays([...roads.map((w) => ({ ...w, points: w.trace.points, faint: lines.length > 0 && chosen })), ...lines.map((w) => ({ ...w, points: w.trace.points, faint: !chosen, chosen }))], cam.scale);
}

// panels are the parts of the view that something of the page covers.
function panels() {
  const box = $("#map-stage").getBoundingClientRect(), out = [];
  for (const id of ["#map-side", "#map-mini", "#map-traffic", "#map-council", "#map-legend", ".map-tools", ...(scene.world ? [".top", ".canvas-toolbar", "#map-filters", "#planbar", ".side", "#timeline", "#map-skip"] : [])]) {
    const e = $(id), r = e && !e.hidden && e.getBoundingClientRect();
    if (r && r.width && r.height) out.push({ x: r.left - box.left - 3, y: r.top - box.top - 3, w: r.width + 6, h: r.height + 6 });
  }
  return out;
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
  if (!model || !onMap() || state.replay) return;
  if (e.kind === "request") waits.within(SOON);
  const ran = raceFor(e, model);
  // A call while the team is out keeps it out: seven laps from now.
  if (ran && !options.paused) { races.set(ran, raceStart(races.get(ran), performance.now())); invalidate(); }
  const c = courierFor(e, model);
  if (!c) return;
  calls.seen++;
  if (c.caller) calls.own++;
  if (c.delivery) calls.deliveries++; else if (c.to) calls.placed++; else calls.gate++;
  showTraffic();
  if (options.paused || (c.read && !options.reads && !c.failed)) return;
  const gate = gateOf(model, c.cloud);
  const to = c.to ? model.nodes.get(c.to) : null;
  if (!gate && !to) return;
  // The same call to the same place a moment later rides with the first.
  const twin = couriers.find((x) => x.toKey === c.to && x.fromKey === c.from && x.call === c.text && performance.now() - x.t0 < 400);
  if (twin) { twin.times++; return; }
  if (couriers.length >= MOST_COURIERS) { calls.skipped++; showTraffic(); return; }
  const call = c.text;
  if (c.caller) c.text = `${middle(model.nodes.get(c.caller).name, 24, (s) => s.length)}: ${c.text}`;
  couriers.push({ ...c, call, toKey: c.to, fromKey: c.from, city: gate && gate.key, times: 1, t0: performance.now(), ms: 1300 });
  invalidate();
}

function ride(c, t) {
  const gate = model.nodes.get(c.city), to = model.nodes.get(c.toKey), from = model.nodes.get(c.fromKey);
  if (!gate && !to) return null;
  if (c.on !== ways) {
    // A caller comes from the sea to the city's gate and goes on by the
    // streets; a delivery goes from its sender to its receiver, and the call of
    // a function from the function to what it called.
    let points = null;
    const [start, end] = wayOf({ from: from && from.key, to: to && to.key }), last = end === "gate" ? gate && gate.key : end;
    if (start !== "sea") points = last && last !== start ? ways.wayFor(start, last) : null;
    else if (gate && gate.gate) {
      // In 3D the horse is seen to be one, so it starts on the quay.
      const g = gate.gate, out = cam.eye ? 0.35 : 3, sea = { x: g.x + g.dx * out, y: g.y + g.dy * out };
      points = [sea, ...(to ? ways.wayFor(gate.key, to.key) || [] : [{ x: g.x + g.dx * (cam.eye ? -0.6 : 0.2), y: g.y + g.dy * (cam.eye ? -0.6 : 0.2) }])];
    }
    c.path = points && points.length > 1 ? trace(points) : null;
    c.on = ways;
  }
  if (!c.path) return null;
  const k = still() ? 1 : Math.min(1, (t - c.t0) / c.ms), p = c.path.at(c.path.length * (k * (2 - k)));
  return { ...c, x: p.x, y: p.y, angle: p.angle, left: Math.cos(p.angle) < 0 };
}

function showTraffic() {
  const n = (v, one, many) => `${v} ${v === 1 ? one : many}`;
  $("#map-traffic").textContent = !calls.seen
    ? "No API calls while this map has been showing. Nimbus routes no packets, so there is no network traffic data."
    : `${n(calls.seen, "event", "events")} while this map has been showing: ${n(calls.placed, "call", "calls")} to a resource, ${calls.gate} naming none, ${n(calls.deliveries, "delivery", "deliveries")}` +
      (calls.own ? `, ${calls.own} of the calls made by a resource here` : "") +
      (calls.skipped ? `, ${calls.skipped} too many to draw` : "") + ". No network traffic data.";
}

// ---- moving about ----------------------------------------------------------
function inView(n) {
  const p = centreOf(n), s = cam.toScreen(p.x, p.y);
  return s.x > 60 && s.y > 60 && s.x < view.width - 60 && s.y < view.height - 60;
}

function moveTo(target, far) {
  endTour();
  const b = { x: target.x, y: target.y, scale: Math.min(cam.max, Math.max(cam.min, target.scale)) };
  if (target.yaw !== undefined) { b.yaw = target.yaw; b.tilt = target.tilt; }
  if (still() || !far) { Object.assign(cam, b); cam.clamp(); flight = null; } else flight = { a: { x: cam.x, y: cam.y, scale: cam.scale, yaw: cam.yaw, tilt: cam.tilt }, b, turn: b.yaw !== undefined, t0: performance.now(), ms: 650 };
  if (flight && cam.eye) {
    const long = Math.hypot(b.x - cam.x, b.y - cam.y) * Math.min(cam.scale, b.scale) / view.width;
    flight.bow = Math.min(1.1, long * 0.5); flight.ms = 900 + Math.min(1100, long * 700);
  } else if (cam.settle && !flight) cam.settle();
  invalidate();
}

// frameBox puts a box in the part of the view the list does not cover.
function frameBox(b, most = 1.6) {
  if (cam.eye) {
    // In 3D the middle of the picture itself is moved, not what is looked at.
    const c = covered();
    return { x: b.x + b.w / 2, y: b.y + b.h / 2, scale: Math.min(most, Math.min((view.width - c.left - c.right) / b.w, (view.height - c.bottom) / b.h) * 0.9) };
  }
  const cover = sideWidth();
  const scale = Math.min(most, Math.min((view.width - cover) / b.w, view.height / b.h) * 0.86);
  return { x: b.x + b.w / 2 - cover / 2 / scale, y: b.y + b.h / 2, scale };
}
// lean moves the middle of the 3D picture to the middle of what the panels
// leave free, a little in every frame, and says whether it is still moving.
function lean() {
  const c = covered(), x = (c.left - c.right) / 2, y = -c.bottom / 2, d = Math.abs(x - cam.shift) + Math.abs(y - cam.lift);
  const k = still() || d < 1 ? 1 : 0.2;
  cam.shift += (x - cam.shift) * k; cam.lift += (y - cam.lift) * k;
  return d >= 1;
}
const sideWidth = () => ($("#map-side").classList.contains("closed") || view.width < 700 ? 0 : 264);

function flyTo(n, zoom = true) {
  touched = true;
  if (n.kind === "empire") return fitAll(true);
  if (cam.eye) {
    const alone = n.building && !n.children.length, f = frameBox(boundsOf(n), n.kind === "city" ? 0.9 : 1.6);
    if (n.building && n.spot) {
      // Also one that holds others: it is looked at itself, from a clear side.
      const c = project(n.at.x, n.at.y);
      f.x = c.x; f.y = c.y;
      if (alone) f.scale = zoom ? Math.max(1.5, Math.min(cam.scale, 2.6)) : cam.scale;
      // Who waits stands before the door, and is looked at from there.
      Object.assign(f, clearView(cam.land, n.at.x * PLOT, n.at.y * PLOT, roofOf(n), cam.distAt(f.scale), ...(n.kind === "steps" ? [frontOf(n), FLY_TILTS, BEFORE] : [cam.yaw, FLY_TILTS])));
    // Walled land is looked down into, over its walls.
    } else { f.yaw = cam.yaw; f.tilt = n.kind === "city" ? 0.06 : 0.3; }
    return moveTo(f, true);
  }
  const b = boundsOf(n), f = frameBox(b, n.building && !n.children.length ? 1.25 : 1.6);
  if (n.building && !n.children.length) { const c = centreOf(n); f.x = c.x - sideWidth() / 2 / Math.max(1.15, f.scale); f.y = c.y; f.scale = zoom ? Math.max(1.15, Math.min(cam.scale, 1.6)) : cam.scale; }
  moveTo(f, true);
}

// opening is the first view: everything, or on a phone, where everything is
// too small to read, the city of the cloud that is chosen.
function opening() {
  const city = view.width < 620 && model.empire.children.find((c) => c.cloud === state.cloud && !c.absent);
  if (cam.eye && heroView()) moveTo(heroView(), false);
  else if (city && !state.replay) moveTo(frameBox(boundsOf(city), 1.1), false); else fitAll();
}

// The city the 3D world is first seen in: the capital, or the first there is.
const firstCity = () => model.empire.children.find((c) => c.landmark && !c.absent) || model.empire.children.find((c) => !c.absent);
const narrow = () => (view.width < 620 ? 1.3 : 1);
function heroView() {
  const c = firstCity();
  if (!c) return null;
  return firstView(c, cam, narrow());
}

// The flight is flown once in a visit. Any key, click or turn of the wheel
// ends it, and with reduced motion it is not flown at all.
const flown = () => { try { return Boolean(sessionStorage.getItem("nimbus.flown")); } catch (_) { return true; } };
const tourStops = () => { const c = firstCity(); return c ? flightOver(c, cam, narrow()) : null; };
function startTour() {
  const at = tourStops();
  if (!at) return;
  try { sessionStorage.setItem("nimbus.flown", "1"); } catch (_) { /* no storage */ }
  flight = null; tour = { at, t0: performance.now() };
  $("#map-skip").hidden = false;
  tourTo(0); invalidate();
}
function endTour() { if (!tour) return; tour = null; $("#map-skip").hidden = true; }
function tourStep(t) {
  const k = (t - tour.t0) / FLIGHT_MS;
  if (still() || k >= 1 || !tour.at) { if (tour.at) tourTo(1); endTour(); return; }
  tourTo(k);
}
// tourTo goes to a part of the way, from 0 to 1.
function tourTo(k) { Object.assign(cam, along(tour ? tour.at : tourStops(), k)); cam.settle(); }

function fitAll(animate = false) {
  const top = $(".top"), f = (cam.eye && fitView(model, cam, { ...covered(), top: top.offsetHeight })) || frameBox(model.frame, 1.1);
  // Facing north again, by the shortest way round.
  if (cam.eye) f.yaw = Math.round(cam.yaw / (2 * Math.PI)) * 2 * Math.PI;
  moveTo(f, animate);
}

function showReach() {
  const keys = [...nearOf(links, state.selected)].map((k) => model.nodes.get(k)).filter(Boolean);
  const b = keys.map((n) => (n.building && !n.at ? boundsOf({ x: n.spot.x, y: n.spot.y, w: 1, h: 1 }) : boundsOf(n)));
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
// at finds what is under a point: what is drawn there, or whose plot it is.
// A name plate is a part of what it names.
function at(sx, sy) {
  for (const l of written) if (l.node && (l.fade ?? 1) > 0.4 && sx >= l.x && sx <= l.x + l.w && sy >= l.y && sy <= l.y + l.h) return l.node;
  const w = cam.toWorld(sx, sy);
  if (scene.pick) return scene.pick(cam, sx, sy) || landAt(w);
  const p = unproject(w.x, w.y), n = scene.over(w.x, w.y) || standing(p.x, p.y);
  if (n) return n;
  for (const c of model.empire.children) if (c.landmark && !c.absent) { const b = flat.domeOf(c.landmark); if (w.x > b.x && w.x < b.x + b.w && w.y > b.y && w.y < b.y + b.h) return c; }
  return landAt(w);
}
function landAt(w) {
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
  let moved = 0, pinch = 0, twist = 0, middle = 0;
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
      // Its open banner says what the box at the pointer would.
      const chip = chipAt(p.x, p.y);
      openChip(chip ? chip.node.key : null);
      drawHover(chip ? null : n, links, p.x, p.y, view);
      return;
    }
    if (pointers.size === 1) {
      moved += Math.abs(p.x - was.x) + Math.abs(p.y - was.y);
      if (moved > 5) { openChip(null); flight = null; touched = true; el.style.cursor = "grabbing"; if (cam.turn && ((ev.buttons & 2) || ev.shiftKey || ev.ctrlKey)) cam.turn(p.x - was.x, p.y - was.y); else cam.pan(p.x - was.x, p.y - was.y); invalidate(); }
    }
    pointers.set(ev.pointerId, p);
    if (pointers.size === 2) {
      const [a, b] = [...pointers.values()], d = Math.hypot(a.x - b.x, a.y - b.y);
      const angle = Math.atan2(b.y - a.y, b.x - a.x), mid = (a.y + b.y) / 2;
      if (pinch) {
        touched = true; flight = null; cam.zoomAt((a.x + b.x) / 2, mid, d / pinch);
        // Two fingers turning turn the world, and moving up or down tilt it.
        if (cam.turn) { let r = angle - twist; if (r > Math.PI) r -= 2 * Math.PI; if (r < -Math.PI) r += 2 * Math.PI; cam.turn(r * 200, mid - middle); }
        invalidate();
      }
      pinch = d; twist = angle; middle = mid; moved = 99;
    }
  });
  const up = (ev) => {
    const p = pointers.get(ev.pointerId);
    pointers.delete(ev.pointerId); pinch = 0;
    el.style.cursor = "grab";
    if (!p || moved > 5 || ev.type === "pointercancel" || !model) return;
    // A finger has no hover: the first tap opens a chip, the next chooses its city.
    const chip = ev.pointerType !== "mouse" && chipAt(p.x, p.y), first = chip && opened !== chip.node.key;
    if (ev.pointerType !== "mouse") openChip(chip ? chip.node.key : null);
    if (first) return;
    const n = at(p.x, p.y);
    if (n) here = n.children.length ? n : n.parent;
    onSelect(n ? n.key : null);
  };
  el.addEventListener("pointerup", up);
  el.addEventListener("pointercancel", up);
  el.addEventListener("contextmenu", (ev) => ev.preventDefault());
  el.addEventListener("pointerleave", (ev) => { hover = null; drawHover(null); if (ev.pointerType === "mouse") openChip(null); });
  el.addEventListener("dblclick", (ev) => { if (!model) return; const p = local(ev), n = at(p.x, p.y); if (n) flyTo(n); });
  el.addEventListener("wheel", (ev) => {
    ev.preventDefault();
    if (!model) return;
    const p = local(ev), { zoom, pan } = wheelMove(ev);
    flight = null; touched = true;
    if (pan) cam.pan(pan, 0); else cam.zoomAt(p.x, p.y, zoom);
    drawHover(null);
    invalidate();
  }, { passive: false });
  pinches(el, () => pointers.size > 0 || !model, (ev, by) => {
    const p = local(ev);
    flight = null; touched = true;
    cam.zoomAt(p.x, p.y, by);
    drawHover(null);
    invalidate();
  });

  el.addEventListener("keydown", (ev) => {
    if (!model || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const step = 90, keys = { ArrowLeft: [step, 0], ArrowRight: [-step, 0], ArrowUp: [0, step], ArrowDown: [0, -step] };
    const turns = { q: [-60, 0], e: [60, 0], r: [0, 40], f: [0, -40], ArrowLeft: [-60, 0], ArrowRight: [60, 0], ArrowUp: [0, -40], ArrowDown: [0, 40] };
    if (cam.turn && turns[ev.key] && (ev.shiftKey || ev.key.length === 1)) { touched = true; flight = null; cam.turn(...turns[ev.key]); invalidate(); }
    else if (keys[ev.key]) { touched = true; flight = null; cam.pan(...keys[ev.key]); invalidate(); }
    else if (ev.key === "+" || ev.key === "=") zoomBy(1.3);
    else if (ev.key === "-") zoomBy(1 / 1.3);
    else if (ev.key === "0") { touched = false; fitAll(true); }
    else if (ev.key === "Escape") onSelect(null);
    else if (/^[np]$/i.test(ev.key)) stepBy(ev.key.toLowerCase() === "n" ? 1 : -1);
    else return;
    ev.preventDefault();
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "/" || !onMap() || /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName)) return;
    ev.preventDefault(); $("#filter").focus();
  });

  $("#filter").addEventListener("input", (ev) => { filter.text = lower(ev.target.value.trim()); searchAt = -1; if (onMap() && model) updateMap(); });
  $("#filter").addEventListener("keydown", (ev) => {
    if (!onMap() || !model) return;
    if (ev.key === "Enter") { ev.preventDefault(); nextMatch(ev.shiftKey ? -1 : 1); }
    if (ev.key === "Escape") { ev.target.value = ""; filter.text = ""; updateMap(); }
  });
  // Whoever takes hold of the world, or presses any key, has seen enough of
  // the flight. The button that skips it goes on to the first view itself.
  const enough = (ev) => { if (tour && !(ev.target.closest && ev.target.closest("#map-skip"))) { touched = true; endTour(); } };
  for (const what of ["pointerdown", "wheel", "gesturestart"]) document.addEventListener(what, enough, { capture: true, passive: true });
  document.addEventListener("keydown", enough, true);
  $("#map-skip").addEventListener("click", () => { opening(); el.focus(); });
  $("#map-tour").addEventListener("click", () => { if (model && cam.eye && !tour) { if (still()) opening(); else startTour(); } });
  $("#map-in").addEventListener("click", () => zoomBy(1.4));
  $("#map-out").addEventListener("click", () => zoomBy(1 / 1.4));
  $("#map-fit").addEventListener("click", () => { if (model) { touched = Boolean(cam.eye); fitAll(true); } });
  for (const [id, d] of [["#map-left", -1], ["#map-right", 1]]) $(id).addEventListener("click", () => { if (model && cam.turn) { touched = true; flight = null; cam.turn((d * Math.PI) / 4 / 0.005, 0); invalidate(); } });
  const flag = (id, key, after) => {
    const b = $(id); b.setAttribute("aria-pressed", String(options[key]));
    b.addEventListener("click", () => { options[key] = !options[key]; b.setAttribute("aria-pressed", String(options[key])); remember(); after(); });
  };
  flag("#map-pause", "paused", () => { couriers = []; invalidate(); });
  flag("#map-reads", "reads", () => {});
  const dusk = () => document.body.classList.toggle("night", options.night);
  flag("#map-night", "night", () => { dusk(); invalidate(); }); dusk();
  $("#map-lines").addEventListener("click", () => { const k = state.mode === "world" ? "arcs" : "lines"; options[k] = !options[k]; remember(); showLinesButton(); invalidate(); });
  $("#map-help").addEventListener("click", () => {
    if (state.mode === "world") return; // it is a panel there: world-panels.js
    const l = $("#map-legend"); l.hidden = !l.hidden; $("#map-help").setAttribute("aria-expanded", String(!l.hidden)); if (!l.hidden && model) legend(); });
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
  // A canvas is emptied when its size changes, so it is drawn again at once.
  new ResizeObserver(() => { if (scene && onMap()) { measureStage(); if (model && cam) { cam.setWorld(model.world); if (tour) tour.at = tourStops(); else if (!touched) opening(); frame(performance.now()); } } }).observe($("#map-stage"));
  showTraffic();
}

function zoomBy(f) { if (!model || !cam) return; touched = true; flight = null; cam.zoomAt(view.width / 2, view.height / 2, f); invalidate(); }

function stepBy(d) {
  const list = here.children.length ? here.children : (here.parent || here).children;
  const i = list.findIndex((n) => n.key === state.selected);
  const n = list[(i + d + list.length) % list.length] || list[0];
  if (n) { const keep = here; flyTo(n); onSelect(n.key); here = keep; }
}

let searchAt = -1;
function nextMatch(d) {
  const found = [...(search ? search.hits : [])].map((k) => model.nodes.get(k)).sort((a, b) =>
    Number(!lower(a.name).startsWith(filter.text)) - Number(!lower(b.name).startsWith(filter.text)) || a.name.localeCompare(b.name));
  if (!found.length) return;
  searchAt = (searchAt + d + found.length) % found.length;
  go(found[searchAt]);
  $("#map-matches").textContent += `, showing ${searchAt + 1}`;
}

// ---- the small map ---------------------------------------------------------
function miniScale() {
  const c = $("#map-mini"), b = model.frame;
  const k = Math.min(c.clientWidth / b.w, c.clientHeight / b.h) * 0.94;
  return { k, x: c.clientWidth / 2 - (b.x + b.w / 2) * k, y: c.clientHeight / 2 - (b.y + b.h / 2) * k };
}
function drawMinimap() {
  const c = $("#map-mini"), dpr = Math.min(2, window.devicePixelRatio || 1);
  if (!c.clientWidth) return;
  if (c.width !== Math.round(c.clientWidth * dpr)) { c.width = Math.round(c.clientWidth * dpr); c.height = Math.round(c.clientHeight * dpr); }
  const g = c.getContext("2d"), m = miniScale();
  g.setTransform(dpr, 0, 0, dpr, 0, 0);
  g.fillStyle = "#2a7f93"; g.fillRect(0, 0, c.clientWidth, c.clientHeight);
  const quad = (x, y, w, h, fill, stroke) => {
    g.beginPath();
    for (const [px, py] of [[x, y], [x + w, y], [x + w, y + h], [x, y + h]]) { g.lineTo((px - py) * 64 * m.k + m.x, (px + py) * 32 * m.k + m.y); }
    g.closePath(); g.fillStyle = fill; g.fill(); if (stroke) { g.strokeStyle = stroke; g.lineWidth = 1; g.stroke(); }
  };
  const e = model.empire;
  if (model.coast) miniWorld(g, c, m); else quad(-400, -400, 400.4, 400.4, "#dcb964");
  for (const n of model.coast ? [] : e.children) {
    if (n.absent) continue;
    quad(n.x, n.y, n.w, n.h, "#eadfc4", "#" + tableOf(n.cloud).BANNER.toString(16).padStart(6, "0"));
    for (const k of n.children) if (!k.building) { quad(k.x, k.y, k.w, k.h, k.kind === "network" ? "#c98a6b" : "#cdb983"); if (k.kind === "network") for (const d of k.children) if (!d.building) quad(d.x, d.y, d.w, d.h, "#7fa58a"); }
  }
  const sel = model.nodes.get(state.selected);
  if (sel) { const p = centreOf(sel); g.beginPath(); g.arc(p.x * m.k + m.x, p.y * m.k + m.y, 4, 0, 7); g.fillStyle = "#f5d77a"; g.fill(); g.strokeStyle = "#2a0b2e"; g.lineWidth = 1.5; g.stroke(); }
  if (cam.footprint) {
    g.beginPath(); for (const p of cam.footprint()) g.lineTo(p.x * m.k + m.x, p.y * m.k + m.y); g.closePath();
    g.strokeStyle = "#2a0b2e"; g.lineWidth = 3.5; g.stroke(); g.strokeStyle = "#fff"; g.lineWidth = 1.6; g.stroke();
    return;
  }
  const a = cam.toWorld(0, 0), b = cam.toWorld(view.width, view.height);
  g.strokeStyle = "#2a0b2e"; g.lineWidth = 3.5; g.strokeRect(a.x * m.k + m.x, a.y * m.k + m.y, (b.x - a.x) * m.k, (b.y - a.y) * m.k);
  g.strokeStyle = "#fff"; g.lineWidth = 1.6; g.strokeRect(a.x * m.k + m.x, a.y * m.k + m.y, (b.x - a.x) * m.k, (b.y - a.y) * m.k);
}

// miniWorld is the coast and the land of the 3D world. The coast is looked up
// once for each layout, for every second pixel.
let coastOf = null, coastArt = null;
function miniWorld(g, c, m) {
  const W = Math.ceil(c.clientWidth / 2), H = Math.ceil(c.clientHeight / 2);
  if (coastOf !== model || coastArt.width !== W) {
    coastOf = model; coastArt = Object.assign(document.createElement("canvas"), { width: W, height: H });
    const k = coastArt.getContext("2d");
    for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) { const p = unproject((x * 2 - m.x) / m.k, (y * 2 - m.y) / m.k), s = model.coast.shore(p.x, p.y); if (s < 0) { k.fillStyle = s > -3 ? "#e9cf8c" : "#c9ab5e"; k.fillRect(x, y, 1, 1); } }
  }
  g.drawImage(coastArt, 0, 0, W * 2, H * 2);
  const at = (p) => { const q = project(p.x, p.y); return [q.x * m.k + m.x, q.y * m.k + m.y]; };
  const shape = (poly, fill, stroke) => { g.beginPath(); for (const p of poly) g.lineTo(...at(p)); g.closePath(); g.fillStyle = fill; g.fill(); if (stroke) { g.strokeStyle = stroke; g.lineWidth = 1.6; g.stroke(); } };
  g.strokeStyle = "#8a6a3a"; g.lineWidth = 1; for (const r of model.roads) { g.beginPath(); for (const p of r.pts) g.lineTo(...at(p)); g.stroke(); }
  for (const n of model.empire.children) {
    if (n.absent) continue;
    shape(n.poly, "#eadfc4", "#" + tableOf(n.cloud).BANNER.toString(16).padStart(6, "0"));
    for (const k of n.children) if (!k.building && k.poly) { shape(k.poly, k.kind === "network" ? "#c98a6b" : "#cdb983"); if (k.kind === "network") for (const d of k.children) if (!d.building) shape(d.poly, "#7fa58a"); }
  }
}

// ---- the legend and the picture --------------------------------------------
function legend() {
  drawLegend(model, links, (kind) => {
    if (scene.portrait) { const c = scene.portrait(kind, tableOf(state.cloud).ROOF); c.setAttribute("aria-hidden", "true"); invalidate(); return c; }
    const c = Object.assign(document.createElement("canvas"), { width: 96, height: 110 }), f = scene.picture(kind, { roof: tableOf(state.cloud).ROOF, lit: true, real: true });
    // The building stands in the lower part of its cell.
    const w = f.w * 0.72, h = (w * 110) / 96;
    c.getContext("2d").drawImage(f.canvas, f.x + (f.w - w) / 2, f.y + f.h - h, w, h, 0, 0, 96, 110);
    c.setAttribute("aria-hidden", "true");
    return c;
  }, Boolean(scene.world));
}

// exportMap is the map as it is on the screen, names included.
export function exportMap() {
  if (!scene || !model) return;
  if (scene.sharp) scene.sharp(scene.full());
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

// pointsOf is where on the screen a building stands, for a click on it.
function pointsOf(key) {
  const n = model && model.nodes.get(key);
  if (!n || !n.spot) return [];
  if (!cam.see) { const c = centreOf(n), p = cam.toScreen(c.x, c.y); return [0, 10, 24].flatMap((up) => [0, -14, 14].map((on) => ({ x: p.x + on, y: p.y - up }))); }
  const top = roofOf(n);
  return [0.35, 0.6, 0.85, 0.1].flatMap((k) => [[0, 0], [-6, -6], [6, 6], [6, -6], [-6, 6]].map(([x, z]) => cam.see(n.at.x * PLOT + x, cam.land.ground(n.at.x, n.at.y) + top * k, n.at.y * PLOT + z))).filter((p) => !p.behind);
}
// For the tests that drive a real browser: what the map says it is showing.
export const mapState = () => ({
  model,
  tally: model && tally(model), scale: cam && cam.scale, couriers: couriers.length, calls: { ...calls }, races: races.size, moving: Boolean(flight || couriers.length || pulses.length || races.size),
  buildMs: buildCost, renderer: scene && scene.renderer(), touring: Boolean(tour), tourTo, cost: scene && scene.cost && scene.cost(), cam, scene, pointsOf,
  labels: written.map((l) => ({ key: l.node && l.node.key, text: l.lines && l.lines[0] ? l.lines[0].text : l.name || (l.node && l.node.name), x: l.x, y: l.y, w: l.w, h: l.h, chip: Boolean(l.compact), open: Boolean(l.open) })),
});
