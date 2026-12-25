// The panels of the 3D page. The world fills the whole window and everything
// else lies over it, opens and closes, and stays as it was left. The 2D map
// and Classic keep the page they had: outside the 3D view this file does
// nothing but put things back.

import { $, switchTab } from "./dom.js";
import { state } from "./state.js";

const world = () => state.mode === "world";
const typing = () => /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName);
// What there is, the key that opens it and the class the page then has.
export const PANELS = {
  places: { key: "o", name: "Places" }, filters: { key: "v", name: "Filters" }, activity: { key: "a", name: "Activity" }, inspect: { key: "i", name: "Inspector" },
  legend: { key: "l", name: "Legend" }, mini: { key: "m", name: "Small map" }, replay: { key: "t", name: "Replay" },
};
const FIRST = { places: false, filters: false, activity: false, inspect: false, legend: false, mini: true, replay: false };

// toggled is the panels after one of them is opened or closed. The two that
// share the drawer replace one another, and on a phone only one is open.
export function toggled(open, name, on, phone) {
  const next = { ...open, [name]: on };
  if (on) for (const k of Object.keys(PANELS)) if (k !== name && (phone ? k !== "mini" : (name === "activity" && k === "inspect") || (name === "inspect" && k === "activity") || (name === "legend" && /^(activity|inspect)$/.test(k)) || (/^(activity|inspect)$/.test(name) && k === "legend"))) next[k] = false;
  return next;
}

let open = { ...FIRST }, changed = () => {}, auto = false, was = null;
const phone = () => window.innerWidth < 700;

export function initPanels(onChange) {
  changed = onChange;
  try { open = { ...FIRST, ...JSON.parse(localStorage.getItem("nimbus.panels") || "{}") }; } catch (_) { /* no storage */ }
  // What is about one resource is not opened again for none.
  open.inspect = false;
  if (phone()) for (const k of Object.keys(open)) if (k !== "mini") open[k] = false;
  for (const b of document.querySelectorAll("[data-panel]")) {
    b.title = `${b.title || PANELS[b.dataset.panel].name} (${PANELS[b.dataset.panel].key.toUpperCase()})`;
    b.addEventListener("click", () => setPanel(b.dataset.panel, !open[b.dataset.panel]));
  }
  $("#side-close").addEventListener("click", () => { setPanel("activity", false); setPanel("inspect", false); $("#map-overlay").focus(); });
  $("#map-legend-close").addEventListener("click", () => { if (world()) setPanel("legend", false); });
  for (const t of document.querySelectorAll(".tab")) t.addEventListener("click", () => { if (world()) setPanel(t.dataset.tab, true); });
  document.addEventListener("keydown", (ev) => {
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
  open = toggled(open, name, on, phone());
  auto = byItself && on;
  keep();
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

const HOMES = [["#system-toggle", "#world-more"], ["#export-png", "#world-more"], ["#map-traffic", "#world-traffic"]], places = new Map();
export function apply() {
  const on = world(), c = document.body.classList;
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
  if (on) $("#map-legend").hidden = !open.legend;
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
