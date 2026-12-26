// The panels of the 3D page. The world fills the whole window and everything
// else lies over it, opens and closes, and stays as it was left. The 2D map
// and Classic keep the page they had: outside the 3D view this file does
// nothing but put things back.

import { $, switchTab } from "./dom.js";
import { state } from "./state.js";

let world = () => false; // whether the view fills the window: the view says so
// Where the keyboard is: in a field that takes letters, in the replay's own
// controls, or neither.
const where = () => { const e = document.activeElement; return e.closest && e.closest("#timeline") ? "timeline" : /^(INPUT|TEXTAREA|SELECT)$/.test(e.tagName) ? "typing" : null; };
const typing = () => { const e = document.activeElement; return /^(INPUT|TEXTAREA|SELECT)$/.test(e.tagName) && !/^(range|checkbox)$/.test(e.type); };
// What there is, the key that opens it and the class the page then has.
export const PANELS = {
  places: { key: "o", name: "Places" }, filters: { key: "v", name: "Filters" }, activity: { key: "a", name: "Activity" }, inspect: { key: "i", name: "Inspector" },
  legend: { key: "l", name: "Legend" }, mini: { key: "m", name: "Small map" }, replay: { key: "t", name: "Replay" },
};
const FIRST = { places: false, filters: false, activity: false, inspect: false, legend: false, mini: true, replay: false };

// toggled is the panels after one of them is opened or closed, and `size` is
// "wide", "narrow" or "phone". What is on the right shares its place. In a
// narrow window whatever would lie on something else closes it, and on a phone
// only one is open. The small map is never in the way.
const RIGHT = ["activity", "inspect", "legend"];
export function toggled(open, name, on, size) {
  const next = { ...open, [name]: on };
  if (!on || name === "mini") return next;
  const both = (a, b) => size === "phone" || (RIGHT.includes(a) && RIGHT.includes(b)) || (size === "narrow" && (a === "filters" || b === "filters" || a === "replay" || b === "replay"));
  for (const k of Object.keys(PANELS)) if (k !== name && k !== "mini" && both(name, k)) next[k] = false;
  return next;
}

// Closing the bar ends the replay and goes back to live. That another panel
// needed the room does not: the replay goes on, and its button opens it again.
export const endsReplay = (name, on) => name === "replay" && !on;
// escapes says whether Escape closes the replay.
export const escapes = (open, at, replaying = false) => (open.replay || replaying) && at !== "typing";
let leave = () => {};
export function whenReplayCloses(fn) { leave = fn; }
export function closeReplay() { setPanel("replay", false); leave(); }

let shown = false, open = { ...FIRST }, changed = () => {}, auto = false, was = null;
const phone = () => window.innerWidth < 700, sizeNow = () => (phone() ? "phone" : window.innerWidth < 1300 ? "narrow" : "wide");

export function initPanels(isFull, onChange) {
  world = isFull;
  changed = onChange;
  try { open = { ...FIRST, ...JSON.parse(localStorage.getItem("nimbus.panels") || "{}") }; } catch (_) { /* no storage */ }
  // What is about one resource is not opened again for none.
  open.inspect = false;
  if (sizeNow() !== "wide") for (const k of Object.keys(open)) if (k !== "mini") open[k] = false;
  for (const b of document.querySelectorAll("[data-panel]")) {
    b.title = `${b.title || PANELS[b.dataset.panel].name} (${PANELS[b.dataset.panel].key.toUpperCase()})`;
    b.addEventListener("click", () => setPanel(b.dataset.panel, !open[b.dataset.panel]));
  }
  // The row of buttons ends where the status begins, however long that is: it
  // once had a fixed place, and "Legend" was printed over "live".
  const status = $(".top .status");
  new ResizeObserver(() => document.body.style.setProperty("--status-w", Math.ceil(status.offsetWidth) + 22 + "px")).observe(status);
  $("#side-close").addEventListener("click", () => { setPanel("activity", false); setPanel("inspect", false); $("#map-overlay").focus(); });
  $("#tl-close").addEventListener("click", closeReplay);
  $("#council-close").addEventListener("click", closeReplay);
  $("#map-legend-close").addEventListener("click", () => { if (world()) setPanel("legend", false); });
  for (const t of document.querySelectorAll(".tab")) t.addEventListener("click", () => { if (world()) setPanel(t.dataset.tab, true); });
  document.addEventListener("keydown", (ev) => {
    if (world() && ev.key === "Escape" && escapes(open, where(), Boolean(state.replay))) { closeReplay(); ev.preventDefault(); ev.stopPropagation(); return; }
    if (!world() || typing() || ev.ctrlKey || ev.metaKey || ev.altKey) return;
    const k = ev.key.toLowerCase(), name = Object.keys(PANELS).find((n) => PANELS[n].key === k);
    if (name && !(name === "replay" && $("#timeline").hidden)) setPanel(name, !open[name]);
    else if (k === "h") { const any = Object.keys(open).some((n) => open[n]); if (any) { was = open; open = Object.fromEntries(Object.keys(PANELS).map((n) => [n, false])); } else open = was || { ...FIRST }; keep(); apply(); } else return;
    ev.preventDefault(); ev.stopPropagation();
  }, true);
}

const keep = () => { try { localStorage.setItem("nimbus.panels", JSON.stringify(open)); } catch (_) { /* no storage */ } };
export function setPanel(name, on, byItself = false) {
  if (open[name] === on) return;
  open = toggled(open, name, on, sizeNow());
  auto = byItself && on;
  keep();
  if (endsReplay(name, on)) leave();
  apply();
}

// Choosing something opens the Inspector. Letting go of it closes the
// Inspector again if that is what opened it.
let last = null;
export function followSelection(key) {
  if (key === last) return;
  last = key;
  if (!world()) return;
  if (key) setPanel("inspect", true, !open.inspect); else if (auto) setPanel("inspect", false);
}

const HOMES = [["#system-toggle", "#pane-more"], ["#export-png", "#pane-more"], ["#map-traffic", "#pane-traffic"]], places = new Map();
export function apply() {
  const on = world(), c = document.body.classList;
  // A replay begun on another page brings its bar along.
  if (on && !shown && state.replay && !open.replay) open = toggled(open, "replay", true, sizeNow());
  // A few things have another place on this page, and go back when it closes.
  for (const [what, to] of HOMES) {
    const e = $(what);
    if (on && !places.has(e)) { const mark = document.createComment(what); e.before(mark); places.set(e, mark); $(to).appendChild(e); }
    if (!on && places.has(e)) { places.get(e).replaceWith(e); places.delete(e); }
  }
  for (const k of Object.keys(PANELS)) c.toggle("open-" + k, on && open[k]);
  c.toggle("open-side", on && (open.activity || open.inspect));
  if (on && open.activity) switchTab("activity"); else if (on && open.inspect) switchTab("inspect");
  for (const b of document.querySelectorAll("[data-panel]")) b.setAttribute("aria-pressed", String(open[b.dataset.panel]));
  // The 2D map has a legend of its own, with other words, and opens it itself.
  if (on || shown) { $("#map-legend").hidden = !on || !open.legend; $("#map-help").setAttribute("aria-expanded", "false"); }
  shown = on;
  changed(open);
}

// covered is how much of each side of the view the panels take, so that what
// is looked at can stand in the middle of the rest.
export function covered() {
  if (!world()) return { left: 0, right: 0, bottom: 0 };
  const side = open.activity || open.inspect;
  if (phone()) return { left: 0, right: 0, bottom: side ? $(".side").offsetHeight : 0 };
  return { left: open.places ? 264 : 0, right: side ? 392 : open.legend ? 350 : 0, bottom: 0 };
}
