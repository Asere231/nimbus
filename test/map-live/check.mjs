// The map, held against a running Nimbus, one resource at a time, in a real
// Chrome with real clicks. Six checks; docs/MAP-LIVE-TEST.md says which. Run it
// by hand before a release, after making whatever is to be looked at.
//
//   node test/map-live/check.mjs                        everything the server has
//   node test/map-live/check.mjs --view=map             the 2D map (3d is the default)
//   node test/map-live/check.mjs --only=orders          names that contain this
//   node test/map-live/check.mjs --matrix=FILE          keep which types were seen
//
// --url=http://localhost:4700 is the server, --shots=DIR takes a picture of each
// that is wrong, --headed shows the window. It ends with 1 if anything is wrong.
// The clicks are the browser's own events, and still SIMULATED: how a hand feels
// it, on a trackpad or a phone, is for a person to say.

import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { launch, sleep } from "./chrome.mjs";
import { approvedFrom, judge, namesOf } from "./judge.mjs";

const opt = Object.fromEntries(process.argv.slice(2).map((a) => a.replace(/^--/, "").split(/=(.*)/s)).map(([k, v]) => [k, v ?? true]));
const url = opt.url || "http://localhost:4700", view = opt.view || "3d", low = (s) => String(s).toLowerCase(), fixture = Boolean(opt.fixture);
const approved = approvedFrom(readFileSync(new URL("../../docs/CONSTANTINOPLE-MAPPING.md", import.meta.url), "utf8"));
const ask = async () => { const d = await (await fetch(url + (fixture ? "/fixture.json" : "/api/resources"))).json(); return (fixture ? d.resources : d).filter((r) => !r.system); };

const p = await launch({ width: 1440, height: 900, dpr: 1, headed: Boolean(opt.headed), reduced: true });
const bad = [], rows = []; let clicks = 0, byName = 0;
const say = (what, wrong) => { for (const w of wrong) { bad.push(`${what}: ${w}`); console.log(`  WRONG  ${what}: ${w}`); } };
const still = () => p.until(() => { const m = window.nimbusMap(); return Boolean(m.model) && !m.moving; }, 5000).catch(() => {});
const frame = () => p.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
const chosen = () => p.evaluate(() => { const box = document.querySelector("#inspect"); if (!box || box.hidden) return null; const dt = [...document.querySelectorAll("#i-meta dt")].find((d) => d.textContent === "ID"); return dt ? dt.nextElementSibling.textContent.trim() : null; });

// 1. As many in the API, in the world and in the top bar.
async function counts(list) {
  const [bar, world] = await p.evaluate(() => { const m = window.nimbusMap().model, keys = [...m.nodes.values()].filter((n) => n.r && !n.r.ghost && !n.absent).map((n) => n.key); return [document.querySelector("#counts").textContent, { keys, unseen: m.unseen.map((r) => r.id.toLowerCase()) }]; });
  const api = new Set(list.map((r) => low(r.id))), here = new Set([...world.keys, ...world.unseen]), wrong = [];
  if (Number.parseInt(bar, 10) !== api.size) wrong.push(`the top bar says "${bar}", and the server has ${api.size}`);
  for (const id of api) if (!here.has(id)) wrong.push(`${id} is not in the world`);
  for (const id of here) if (!api.has(id)) wrong.push(`${id} is in the world, and the server does not have it`);
  return { wrong, unseen: new Set(world.unseen) };
}

// nameOn is where the name of a piece of land is. Down among its houses their
// names come first, so whoever looks for it goes up until it is there.
async function nameOn(key) {
  for (let i = 0; i < 6; i++) {
    const at = await p.evaluate((key) => window.nimbusMap().labels.filter((x) => x.key === key).map((l) => ({ x: l.x + l.w / 2, y: l.y + l.h * 0.4 })), key);
    if (at.length) return at;
    await p.evaluate(() => document.querySelector("#map-out").click()); await still(); await frame();
  }
  return [];
}

// look finds one by its name, reads what is said of it, lets go of it and
// clicks on the building itself.
async function look(r) {
  const seen = { asked: r.name, connections: [] };
  await p.evaluate(() => { const f = document.querySelector("#filter"); f.focus(); f.value = ""; });
  await p.send("Input.insertText", { text: r.name });
  const many = await p.evaluate(() => Number.parseInt(document.querySelector("#map-matches").textContent, 10) || 0);
  for (let i = 0; i < Math.min(many, 60) && !seen.found; i++) { await p.key("Enter"); seen.found = low(await chosen() || "") === low(r.id); }
  if (!seen.found) return seen;
  await still(); await frame();
  Object.assign(seen, await p.evaluate((key) => {
    const what = document.querySelector("#i-map-body .map-what"), l = window.nimbusMap().labels.find((x) => x.key === key), n = window.nimbusMap().model.nodes.get(key);
    return {
      building: what ? what.textContent.trim() : "", label: l ? l.text : null, land: !n.building,
      partly: Boolean([...document.querySelectorAll("#i-map-body p.muted")].find((x) => /^and \d+ more/.test(x.textContent))),
      connections: [...document.querySelectorAll("#i-map-body .map-edge")].map((b) => ({ to: b.dataset.to, kind: b.querySelector(".map-kind").textContent, name: b.querySelector(".map-other").textContent, field: b.querySelector(".map-field").textContent, outside: !(window.nimbusMap().model.nodes.get(b.dataset.to) || {}).r })),
    };
  }, low(r.id)));
  // Nothing is chosen and nothing searched for. Then the click. What is only
  // land is clicked on its name.
  await p.evaluate(() => { const f = document.querySelector("#filter"); f.value = ""; f.dispatchEvent(new Event("input")); document.querySelector("#map-overlay").focus(); });
  await p.key("Escape"); await frame();
  if (await chosen()) { seen.clicked = "itself still, for Escape did not let go of it"; return seen; }
  const spots = seen.land ? await nameOn(low(r.id)) : null;
  for (const s of spots || await p.evaluate((key) => {
    // Not where the name plate of another lies over it: nobody would click there.
    const m = window.nimbusMap(), free = (p) => !m.labels.some((l) => l.key && l.key !== key && p.x >= l.x && p.x <= l.x + l.w && p.y >= l.y && p.y <= l.y + l.h);
    return m.pointsOf(key).map(({ x, y }) => ({ x, y })).filter(free).slice(0, 8)
      // One that stands behind a taller neighbour is clicked on by its name.
      .concat(m.labels.filter((l) => l.key === key).map((l) => ({ x: l.x + l.w / 2, y: l.y + l.h * 0.4, name: true })));
  }, low(r.id))) {
    if (!(await p.evaluate((s) => document.elementFromPoint(s.x + document.querySelector("#map-overlay").getBoundingClientRect().left, s.y + document.querySelector("#map-overlay").getBoundingClientRect().top)?.id === "map-overlay", s))) continue;
    const o = await p.evaluate(() => { const b = document.querySelector("#map-overlay").getBoundingClientRect(); return { x: b.left, y: b.top }; });
    await p.click(o.x + s.x, o.y + s.y); clicks++; seen.tries = (seen.tries || 0) + 1; await frame();
    seen.clicked = await chosen(); if (low(seen.clicked || "") === low(r.id)) { if (s.name) byName++; break; }
    await p.key("Escape"); await frame();
  }
  return seen;
}

try {
  const page = `${url}/?${view}${fixture ? "&fixture" : ""}`;
  await p.open(page); await p.evaluate(() => { localStorage.clear(); sessionStorage.setItem("nimbus.flown", "1"); }); await p.open(page);
  await p.until(() => { const m = window.nimbusMap && window.nimbusMap(); return Boolean(m && m.model && m.cam && !m.touring); }, 20000); await sleep(500);
  const list = await ask(), byId = new Map(list.map((r) => [low(r.id), r])), names = namesOf(list), { wrong, unseen } = await counts(list);
  console.log(`${list.length} resources at ${url}, in ${view}`); say("the count", wrong);
  const from = Date.now();
  for (const r of list) {
    if (opt.only && !low(r.name).includes(low(opt.only))) continue;
    const seen = unseen.has(low(r.id)) ? { unseen: true, connections: [] } : await look(r), w = judge(r, seen, { approved, names, byId });
    say(`${r.name} (${r.type})`, w); rows.push({ type: low(r.type), name: r.name, seen, wrong: w });
    if (w.length && opt.shots) { mkdirSync(opt.shots, { recursive: true }); await p.shot(`${opt.shots}/${rows.length}-${r.name.replace(/[^\w-]+/g, "_").slice(0, 60)}.jpg`); }
  }
  // In the 3D world nothing stands before what the camera was brought to, so the
  // first click is the right one. Many second tries are a fault of the pointer.
  const again = rows.filter((x) => x.seen.tries > 1).length;
  if (view === "3d" && Math.max(again, byName * 2) > Math.max(2, rows.length * 0.08)) say("the pointer", [`${again} of ${rows.length} were met only at a second click or a later one`]);
  // What the browser itself complained about is a fault like any other.
  say("the browser", [...new Set(p.errors)].slice(0, 10));
  const drawn = rows.filter((x) => !x.seen.unseen), types = new Set(rows.map((x) => x.type));
  console.log(`${rows.length} looked at, ${rows.length - drawn.length} of them only counted, ${clicks} clicks (${byName} had to be on the name), ${drawn.reduce((n, x) => n + x.seen.connections.length, 0)} connections, ${[...names.values()].reduce((n, m) => n + m.size, 0)} names of others found in bodies, ${((Date.now() - from) / 1000).toFixed()} s`);
  if (opt.matrix) {
    // Kept from run to run, so that several stacks make one table.
    const old = existsSync(opt.matrix) ? JSON.parse(readFileSync(opt.matrix, "utf8")) : {};
    for (const t of types) { const mine = rows.filter((x) => x.type === t), was = old[t] || { looked: 0, wrong: [], views: [] }; old[t] = { looked: was.looked + mine.length, views: [...new Set([...was.views, view])], wrong: [...was.wrong, ...mine.flatMap((x) => x.wrong.map((w) => `${x.name}: ${w}`))] }; }
    writeFileSync(opt.matrix, JSON.stringify(old, null, 1));
    const all = [...approved.keys()], ok = all.filter((t) => old[t] && !old[t].wrong.length), no = all.filter((t) => old[t] && old[t].wrong.length), none = all.filter((t) => !old[t]);
    console.log(`the matrix: of ${all.length} types ${ok.length} pass, ${no.length} fail and ${none.length} were not there`);
    if (opt.missing) console.log(none.join("\n"));
  } else console.log(`${types.size} of the ${approved.size} types`);
  console.log(bad.length ? `${bad.length} wrong` : "nothing wrong");
} catch (err) { bad.push(String(err)); console.log(err); } finally { await p.end(); }
process.exit(bad.length ? 1 : 0);
