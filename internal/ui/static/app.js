// Nimbus visualizer, entry point. Plain ES modules, no build step, no CDN: it
// ships inside the Go binary and works offline.
//
// This file does three things only -- load the initial state, apply live
// events to it, and wire the controls. Everything else lives in a module:
//
//   types.js      badges, colours and labels, dispatched per cloud (pure)
//   types-*.js    one table per cloud                            (pure)
//   graph.js      forest building and tree layout                (pure)
//   state.js      the shared mutable state
//   api.js        every server call, and fixture mode
//   dom.js        $, SVG element helper, tab switching
//   render.js     drawing the topology view
//   feed.js       the activity feed
//   inspector.js  the selected resource, its blobs and its secrets
//   export.js     SVG and PNG download
//   network.js    the network view: VNets, subnets and peerings
//   kubernetes.js the Kubernetes view: namespaces, workloads and services
//   plan.js       the terraform plan overlay                     (pure)
//   replay.js     rebuilding the graph partway through a run  (pure)
//   timeline.js   the replay bar under the canvas
//
// and two views beside Classic, which views.js plugs in. Whose a file is, its
// first word says (docs/VIEWS.md):
//
//   view-world.js, world-*   the 3D world, and nothing else uses them
//   view-flat.js,  flat-*    the 2D map, and nothing else uses them
//   map-*                    what both share: the camera's work and the pointer
//                            (map-view.js), the model, connections, panels
//   art-*                    the buildings, modelled once for both
//
// The pure modules are unit tested by node, in test/ui.

import { $, switchTab } from "./dom.js";
import { state, onMap } from "./state.js";
import * as api from "./api.js";
import { addToFeed, clearFeed, setShowReads } from "./feed.js";
import { render, scheduleRender, select, viewsFor, setMapRenderer } from "./render.js";
import { VIEWS } from "./views.js";
import { downloadSVG, downloadPNG } from "./export.js";
import { initTimeline, refreshRuns, isReplaying, endReplay } from "./timeline.js";
import { summarise as summarisePlan } from "./plan.js";

// The map and the 3D world share one controller, which comes with either of
// them. With neither there is Classic, and nothing here asks for more.
const atlas = VIEWS.length ? VIEWS[0].atlas : null;

// ---- clouds and views -----------------------------------------------------
// Which clouds exist is not a fact the page can know: it depends on what
// `nimbus start --clouds` was told to run. /api/info reports the endpoints,
// and the tabs are built from that, so a build with one cloud shows one tab
// and nothing is greyed out pretending to be coming later.
const CLOUD_LABELS = { azure: "Azure", aws: "AWS", gcp: "GCP" };

// SNIPPETS is the provider block shown on an empty graph, per cloud.
const SNIPPETS = {
  azure: (url) => `provider "azurerm" {
  features {}
  metadata_host   = "${url.replace(/^https?:\/\//, "")}"
  subscription_id = "00000000-0000-0000-0000-000000000000"
  tenant_id       = "00000000-0000-0000-0000-000000000001"
  client_id       = "00000000-0000-0000-0000-000000000002"
  client_secret   = "nimbus"
  resource_provider_registrations = "none"
}`,
  aws: (url) => `provider "aws" {
  region                      = "us-east-1"
  access_key                  = "nimbus"
  secret_key                  = "nimbus"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  s3_use_path_style           = true

  endpoints {
    sts = "${url}"
    iam = "${url}"
    ec2 = "${url}"
    s3  = "${url}"
  }
}`,
  gcp: (url) => `provider "google" {
  project      = "nimbus-local"
  region       = "us-central1"
  access_token = "nimbus"

  compute_custom_endpoint          = "${url}/compute/v1/"
  storage_custom_endpoint          = "${url}/storage/v1/"
  iam_custom_endpoint              = "${url}/"
  resource_manager_custom_endpoint = "${url}/v1/"
}`,
};

function renderCloudTabs() {
  const clouds = Object.keys((state.info && state.info.clouds) || {}).sort();
  const nav = $("#clouds"), wasOn = nav.contains(document.activeElement);
  nav.innerHTML = "";
  if (!clouds.includes(state.cloud)) state.cloud = clouds[0] || state.cloud;
  for (const name of clouds) {
    const b = document.createElement("button");
    b.className = "cloud" + (name === state.cloud ? " active" : "");
    b.dataset.cloud = name;
    b.textContent = CLOUD_LABELS[name] || name;
    b.setAttribute("aria-pressed", String(name === state.cloud));
    b.addEventListener("click", () => selectCloud(name));
    nav.appendChild(b);
    // The tabs are made anew when one is chosen, and the keyboard stays on it.
    if (wasOn && name === state.cloud) b.focus();
  }
  renderViewTabs();
  showSnippet();
}

// The switcher offers the views this cloud has: a VPC is not a VNet, so the
// network and Kubernetes views are Azure's and simply are not there for AWS.
function renderViewTabs() {
  const available = viewsFor(state.cloud);
  if (!available.some((v) => v.id === state.view)) state.view = available[0].id;
  const nav = $("#views"), wasOn = nav.contains(document.activeElement);
  nav.innerHTML = "";
  for (const v of available) {
    const b = document.createElement("button");
    b.className = "view" + (v.id === state.view ? " active" : "");
    b.dataset.view = v.id;
    b.textContent = v.label;
    b.addEventListener("click", () => {
      state.view = v.id;
      renderViewTabs();
      render();
    });
    b.setAttribute("aria-pressed", String(v.id === state.view));
    nav.appendChild(b);
    if (wasOn && v.id === state.view) b.focus();
  }
}

function showSnippet() {
  const url = ((state.info && state.info.clouds) || {})[state.cloud];
  const make = SNIPPETS[state.cloud];
  $("#snippet").textContent = url && make ? make(url) : "";
}

// The camera has come to another city: its button is the one that is lit. The
// buttons stay the same ones, so whoever is on them with the keyboard stays.
function atCity(name) {
  if (name === state.cloud || !onMap()) return;
  state.cloud = name;
  useCloud();
  for (const b of $("#clouds").children) { b.classList.toggle("active", b.dataset.cloud === name); b.setAttribute("aria-pressed", String(b.dataset.cloud === name)); }
  renderViewTabs();
  showSnippet();
}

async function selectCloud(name) {
  if (onMap()) {
    // One empire holds every cloud, so a tab is a place to go to.
    state.cloud = name;
    useCloud();
    renderCloudTabs();
    atlas.flyToCloud(name);
    return;
  }
  if (name === state.cloud) return;
  state.cloud = name;
  state.selected = null;
  state.replay = null;
  renderCloudTabs();
  await loadAll();
}

// ---- data loading ---------------------------------------------------------
async function loadInfo() {
  try {
    state.info = await api.getInfo();
    renderCloudTabs();
  } catch (_) { /* server not up yet */ }
}

async function loadAll() {
  const list = await api.getResources("");
  state.all = new Map(list.map((r) => [r.id.toLowerCase(), r]));
  state.rev++;
  useCloud();
  render();
}

// useCloud fills `resources` with the current cloud's share of everything.
function useCloud() {
  state.resources.clear();
  for (const [key, r] of state.all) if (r.cloud === state.cloud) state.resources.set(key, r);
}

function hold(r) {
  const key = r.id.toLowerCase();
  state.all.set(key, r);
  state.rev++;
  if (r.cloud === state.cloud) state.resources.set(key, r);
}

function drop(key) {
  state.all.delete(key);
  state.resources.delete(key);
  state.rev++;
  state.deleted.add(key);
  if (state.selected === key) state.selected = null;
}

// ---- the map and Classic --------------------------------------------------
const viewOf = (mode) => VIEWS.find((v) => v.id === mode);
if (VIEWS.length) for (const v of [...VIEWS, { id: "classic", label: "Classic" }]) {
  const b = Object.assign(document.createElement("button"), { className: "view", textContent: v.label });
  b.dataset.mode = v.id;
  b.addEventListener("click", () => setMode(v.id));
  $("#modes").append(b);
}
if (!VIEWS.length) $("#modes").remove();
function setMode(mode, keep = true) {
  state.mode = mode;
  if (keep) { try { localStorage.setItem("nimbus.view", mode); } catch (_) { /* no storage */ } }
  document.body.classList.toggle("mode-map", mode !== "classic");
  document.body.classList.toggle("full-pane", Boolean(viewOf(mode) && viewOf(mode).picture.full));
  document.body.classList.toggle("mode-classic", mode === "classic");
  for (const b of document.querySelectorAll("#modes .view")) {
    b.classList.toggle("active", b.dataset.mode === mode);
    b.setAttribute("aria-pressed", String(b.dataset.mode === mode));
  }
  $("#filter").placeholder = mode !== "classic" ? "Find a resource (press /)" : "Filter by name or type";
  const sel = state.all.get(state.selected);
  if (mode === "classic") {
    $("#inspect-place").hidden = true;
    if (sel && sel.cloud !== state.cloud) { state.cloud = sel.cloud; useCloud(); }
    if (!sel) { state.selected = null; $("#inspect-empty").hidden = false; $("#inspect").hidden = true; }
    renderCloudTabs();
  }
  render();
}

// What was chosen last time, and otherwise the first there is.
function rememberedMode() {
  let kept = null;
  try { kept = localStorage.getItem("nimbus.view"); } catch (_) { /* no storage */ }
  return kept === "classic" || viewOf(kept) ? kept : VIEWS.length ? VIEWS[0].id : "classic";
}

function firstMode() {
  const asked = new URLSearchParams(location.search);
  if (asked.has("classic")) return "classic";
  for (const v of VIEWS) if (asked.has(v.asked)) return v.id;
  return rememberedMode();
}

// The tabs follow what is chosen on the map.
function selectOnMap(key) {
  const r = state.all.get(key);
  if (r && r.cloud !== state.cloud) { state.cloud = r.cloud; useCloud(); renderCloudTabs(); }
  select(key);
}

// A choice from the feed also goes there; one made on the map already has.
function selectFromFeed(key) {
  if (onMap()) atlas.flyToKey(key);
  select(key);
}

// The run list is rebuilt a moment after activity stops, rather than on every
// event: a run does not exist until the gap that ends it has passed, so
// asking sooner just returns the same list again.
let runsTimer = null;
function runsSoon() {
  if (runsTimer) clearTimeout(runsTimer);
  runsTimer = setTimeout(refreshRuns, 6000);
}

// The same total the API gives, and what became of each one of them.
function showTally(t, live) {
  const real = [...live.values()].filter((r) => r.backing === "real").length;
  $("#counts").textContent = `${t.total} resources · ${real} running locally`;
  $("#counts").title = `${t.buildings} buildings and ${t.land} cities, networks, subnets and groups` +
    (t.unseen ? `, and ${t.unseen} that only give the API something to address and are not drawn` : "") +
    (t.planned ? `. ${t.planned} more are planned and not counted` : "") +
    (t.outside ? `. ${t.outside} outside services are drawn and not counted` : "");
}

async function refreshOne(id) {
  const r = await api.getResource(id);
  if (!r) return;
  hold(r);
  if (!isReplaying()) scheduleRender();
}

// The plan overlay is pushed in by `nimbus plan-view` while the page is
// already open, so it is polled rather than waited for. Half a minute is
// plenty: a plan is something you look at, not something that races.
async function loadPlan() {
  const overlay = await api.getPlan();
  const had = state.plan && (state.plan.changes || []).length;
  state.plan = overlay && (overlay.changes || []).length ? overlay : null;
  $("#planbar").hidden = !state.plan;
  $("#plan-summary").textContent = state.plan ? summarisePlan(state.plan) : "";
  if (!!state.plan !== !!had) render();
  else if (state.plan) render();
}

// ---- live events ----------------------------------------------------------
// Events older than the page are history replayed by the server: they go in
// the feed, but the graph already has the current state from loadAll().
const pageLoadedAt = Date.now();
function onEvent(e) {
  const isReplay = new Date(e.time).getTime() < pageLoadedAt;
  addToFeed(e, !isReplay, selectFromFeed);
  if (isReplay) return;
  if (atlas) atlas.mapEvent(e);
  // A marked run says it is over, so there is no quiet spell to wait for.
  if (e.kind === "run" && e.action === "end") refreshRuns();
  runsSoon();
  if (e.kind === "reset") { state.all.clear(); state.resources.clear(); state.rev++; state.selected = null; if (!isReplaying()) scheduleRender(); return; }
  if (e.kind !== "resource") return;
  const key = e.resourceId.toLowerCase();
  if (e.action === "delete") {
    drop(key);
    if (!isReplaying()) scheduleRender();
  } else {
    (e.action === "create" ? state.entered : state.flashed).add(key);
    refreshOne(e.resourceId);
  }
}

let disconnect = () => {};
function connect() {
  let first = true;
  disconnect = api.subscribe({
    onEvent,
    onOpen: (how) => {
      $("#conn-dot").className = "dot ok";
      $("#conn-text").textContent = how;
      if (!first) loadAll(); // resync after a reconnect
      first = false;
    },
    onError: () => {
      $("#conn-dot").className = "dot down";
      $("#conn-text").textContent = "reconnecting…";
    },
  });
}

// ---- wiring ---------------------------------------------------------------
document.querySelectorAll(".tab").forEach((t) =>
  t.addEventListener("click", () => switchTab(t.dataset.tab)));
$("#filter").addEventListener("input", () => { if (!onMap()) scheduleRender(); });
window.addEventListener("resize", () => { if (!onMap()) scheduleRender(); });
$("#show-subs").addEventListener("change", scheduleRender);
$("#show-reads").addEventListener("change", (ev) => setShowReads(ev.target.checked));
$("#clear-feed").addEventListener("click", clearFeed);
$("#reset").addEventListener("click", async () => {
  if (!confirm("Delete every resource in every cloud? Files, messages and secrets in them go too, and what runs behind them is stopped. This cannot be undone.")) return;
  // Stopping containers takes seconds, and until then nothing seems to happen.
  // Not `disabled`, which would throw the keyboard off the button.
  const b = $("#reset");
  if (b.getAttribute("aria-disabled")) return;
  b.setAttribute("aria-disabled", "true"); b.textContent = "Deleting…";
  try { await api.reset(); } finally { b.removeAttribute("aria-disabled"); b.textContent = "Delete all"; }
});
// The clusters' own pods are left out of the graph, the feed, the runs and
// every count until this is on. A new stream is opened with it, and the feed
// is filled again from the start.
let systemAsked = 0;
$("#show-system").addEventListener("change", (ev) => {
  api.includeSystem(ev.target.checked);
  disconnect();
  clearFeed();
  // Clicked twice before the first answer, only the last click connects.
  const mine = ++systemAsked;
  loadAll().catch(() => {}).finally(() => { if (mine === systemAsked) connect(); });
});
$("#plan-clear").addEventListener("click", async () => { await api.clearPlan(); await loadPlan(); });
$("#export-svg").addEventListener("click", () => downloadSVG($("#graph")));
$("#export-png").addEventListener("click", () => (onMap() ? atlas.exportMap() : downloadPNG($("#graph"))));
$("#copy-json").addEventListener("click", () => {
  const r = state.all.get(state.selected);
  if (r && navigator.clipboard) navigator.clipboard.writeText(JSON.stringify(r.body, null, 2));
});

if (atlas) {
  atlas.initMap({ views: VIEWS, onSelect: selectOnMap, onTally: showTally, onCity: atCity, onReplayClose: endReplay });
  setMapRenderer(atlas.updateMap);
  window.nimbusMap = atlas.mapState;
}
setMode(firstMode(), false);
initTimeline();
loadPlan().catch(() => {});
setInterval(() => loadPlan().catch(() => {}), 30000);
loadInfo().then(loadAll).catch(() => {}).finally(connect);
