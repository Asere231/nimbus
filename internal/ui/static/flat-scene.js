// The 2D map's picture, drawn by PixiJS.
//
// The city itself is painted by workers, a square at a time (flat-paint.js).
// Here the finished squares are laid out, and over them comes whatever moves
// or changes at once: ships, people and riders, the veil over what is not
// asked for, the connections, and the light over what needs attention.
//
// It draws only when it is told to: nothing here keeps a clock of its own.

import { project, unproject } from "./map-geo.js";
import { PLOT, hitBox } from "./map-land.js";
import { buildTown } from "./map-town.js";
import { outOf } from "./map-layout.js";
import { lifeOf, shipAt, gullAt, personAt, FOLK } from "./map-life.js";
import { peopleOf, TALL } from "./map-queue.js";
import { columnOf, columnHeight } from "./map-glow.js";
import { roofOf } from "./art-models.js";
import { cast, extentOf, modelFor, UP } from "./flat-cast.js";
import { packTown } from "./flat-pack.js";
import { changedIn, levelFor, staleIn, wanted, SIDE } from "./flat-tiles.js";
import { stripsOf, flatOf, VERTEX, FRAGMENT } from "./flat-ribbon.js";

const DEEP = 0x16547a, INK = 0x2a0b2e, GOLD = 0xffcf4a, DUSK = 0x5f6fae;
const TURNS = 16, SHARP = 3, MOST_FOLK = 420;
const makeCanvas = (w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h });
const small = () => window.innerWidth < 700;

// painters gives something that paints squares: workers, or the page itself
// where a browser has none. ask() answers with a picture, `free` says how many
// more can be asked for now.
function painters(onDone) {
  const many = small() ? 1 : Math.max(1, Math.min(3, (navigator.hardwareConcurrency || 2) - 1)), most = small() ? 14 : 34, busy = new Map();
  let id = 0, hands = [], local = null;
  const finish = (n, picture, ms) => { const b = busy.get(n); if (!b) { if (picture && picture.close) picture.close(); return; } busy.delete(n); onDone(b.job, b.version, picture, ms); };
  try {
    if (typeof OffscreenCanvas === "undefined" || typeof Worker === "undefined") throw new Error("no workers");
    hands = Array.from({ length: many }, () => { const w = new Worker(new URL("./flat-worker.js", import.meta.url), { type: "module" }); w.onmessage = ({ data }) => { if (data.error) console.error("flat-worker: " + data.error); finish(data.id, data.bitmap || null, data.ms); }; w.onerror = (e) => { console.error("flat-worker: " + (e.message || "did not start")); for (const [n, b] of [...busy]) if (b.hand === w) finish(n, null, 0); }; return w; });
  } catch (_) { hands = []; }
  const surface = (w, h) => { const canvas = makeCanvas(w, h); return { canvas, g: canvas.getContext("2d", { willReadFrequently: true }) }; };
  return {
    city(city) { if (hands.length) for (const w of hands) w.postMessage({ city, most }); else { const was = local; local = import("./flat-paint.js").then(async (m) => { const p = (was && (await was)) || m.createPainter(surface, most); p.setCity(city); return p; }); } },
    free: () => (hands.length ? hands.length * 2 : 1) - busy.size,
    ask(job, version) {
      const n = ++id;
      if (hands.length) { const load = (w) => { let k = 0; for (const b of busy.values()) if (b.hand === w) k++; return k; }, hand = hands.slice().sort((a, b) => load(a) - load(b))[0]; busy.set(n, { job, version, hand }); hand.postMessage({ id: n, job }); } else { busy.set(n, { job, version }); setTimeout(() => local.then((p) => { const t = performance.now(), c = p.tile(job); finish(n, c, performance.now() - t); }), 0); }
    },
    asked: (key, version) => { for (const b of busy.values()) if (b.job.key === key && b.version === version) return true; return false; },
    stop: () => hands.forEach((w) => w.terminate()),
  };
}

export async function createScene(host) {
  // Imported here rather than at the top: the page in Classic view never
  // needs these 900 kilobytes.
  const PIXI = await import("./vendor/pixi.min.js");
  const app = new PIXI.Application(), ratio = () => Math.min(2, window.devicePixelRatio || 1);
  await app.init({
    preference: "webgl", powerPreference: "high-performance", autoStart: false, sharedTicker: false, antialias: true, background: DEEP,
    resolution: ratio(), autoDensity: true, width: Math.max(1, host.clientWidth), height: Math.max(1, host.clientHeight),
  });
  app.canvas.setAttribute("aria-hidden", "true");
  host.prepend(app.canvas);

  const box = (parent) => { const c = new PIXI.Container(); parent.addChild(c); return c; };
  const world = new PIXI.Container({ isRenderGroup: true }); app.stage.addChild(world);
  const floor = box(world), sea = box(world), street = box(world), sky = box(world), veil = box(world), marks = box(world), lines = box(world), lights = box(world);
  let town = null, city = null, model = null, life = null, bright = null, chosen = null, night = false, version = 0;
  let view = { width: host.clientWidth, height: host.clientHeight };

  // ---- the squares ----
  // Each is kept by its scale, its place and whether it is by night. One that
  // something has changed on is shown until the new one is there.
  const squares = new Map(), MOST = small() ? 60 : 190;
  let clock = 0, painted = 0, cost = 0, need = null, was = "";
  const crew = painters((job, made, picture, ms) => {
    if (!picture) return;
    painted++; cost += ms || 0;
    const old = squares.get(job.key);
    if (old) old.sprite.destroy({ texture: true, textureSource: true });
    const texture = PIXI.Texture.from(new PIXI.ImageSource({ resource: picture, alphaMode: "no-premultiply-alpha", scaleMode: "linear" }), true), sprite = new PIXI.Sprite(texture);
    sprite.position.set(job.x, job.y); sprite.scale.set(job.d / SIDE); sprite.visible = false; sprite.zIndex = job.z; floor.addChild(sprite);
    squares.set(job.key, { ...job, sprite, stale: made !== version, used: ++clock });
    was = ""; api.onRestored && api.onRestored();
  });
  floor.sortableChildren = true;
  function lay(cam) {
    const s = cam.at.scale * app.renderer.resolution, a = cam.toWorld(0, 0), seen = { x: a.x, y: a.y, w: view.width / cam.at.scale, h: view.height / cam.at.scale };
    need = wanted(seen, s, whole());
    const key = (t) => t.id + (night ? "n" : "d"), state = [need.z, night, version, need.seen[0] && need.seen.map((t) => t.id).join()].join();
    // The most needed first. Those that are asked for already will come.
    let free = crew.free();
    if (city) for (const t of need.all) { if (free <= 0) break; const k = key(t), had = squares.get(k); if ((had && !had.stale) || crew.asked(k, version)) continue; crew.ask({ ...t, key: k, night }, version); free--; }
    if (state === was) return;
    was = state;
    let whole1 = true; for (const t of need.seen) { const q = squares.get(key(t)); if (q) q.used = ++clock; else whole1 = false; }
    // While one is missing whatever lies there at another scale is shown.
    for (const q of squares.values()) {
      const here = q.x < seen.x + seen.w && seen.x < q.x + q.d && q.y < seen.y + seen.h && seen.y < q.y + q.d, right = q.night === night;
      q.sprite.visible = here && (q.z === need.z && right ? true : !whole1);
      q.sprite.zIndex = (right ? 100 : 0) + (q.z === need.z ? 50 : q.z);
    }
    if (squares.size > MOST) for (const [k, q] of [...squares].sort((x, y) => x[1].used - y[1].used).slice(0, squares.size - MOST)) if (!q.sprite.visible && q.d < 9000) { q.sprite.destroy({ texture: true, textureSource: true }); squares.delete(k); }
  }
  const whole = () => { const f = model.frame; return { x: f.x - f.w * 0.15, y: f.y - f.h * 0.15, w: f.w * 1.3, h: f.h * 1.3 }; };

  // ---- small pictures: people, ships, riders ----
  // They are cast here, when one is first seen, on a sheet of their own.
  const sheet = makeCanvas(2048, 1024), ink = sheet.getContext("2d"), paper = new PIXI.CanvasSource({ resource: sheet, scaleMode: "linear" }), small1 = new Map(); let sx = 0, sy = 0, row = 0, wet = false;
  function figure(kind, dx, dy, small = false) {
    const turn = ((Math.round((Math.atan2(-dy, dx) / (2 * Math.PI)) * TURNS) % TURNS) + TURNS) % TURNS, id = kind + turn + (small ? "s" : "");
    let f = small1.get(id);
    if (!f) {
      const a = (turn / TURNS) * 2 * Math.PI, g = modelFor(kind, 0, 0, true), look = { c: Math.cos(a), s: Math.sin(a), tall: 1, ink: small ? 0.25 : 0.85, lit: 1 }, k = /^(ship|galley|boat)$/.test(kind) ? (small ? 0.3 : 1.5) : SHARP, e = extentOf(g, look, k);
      if (sx + e.w > 2048) { sx = 0; sy += row + 1; row = 0; }
      if (sy + e.h > 1024) { sx = sy = row = 0; ink.clearRect(0, 0, 2048, 1024); small1.clear(); }
      ink.putImageData(new ImageData(cast(g, look, k, e), e.w, e.h), sx, sy);
      f = { texture: new PIXI.Texture({ source: paper, frame: new PIXI.Rectangle(sx, sy, e.w, e.h) }), ax: -e.x / e.w, ay: -e.y / e.h, k: 1 / k };
      sx += e.w + 1; row = Math.max(row, e.h); wet = true; small1.set(id, f);
    }
    return f;
  }
  // pool hands out sprites for this picture and hides those it has no use for.
  function pool(parent) {
    const list = []; let n = 0;
    return {
      begin() { n = 0; },
      put(f, x, y, scale = 1, alpha = 1, tint = night ? DUSK : 0xffffff) { let s = list[n]; if (!s) { s = new PIXI.Sprite(f.texture); list.push(s); parent.addChild(s); } n++; s.visible = true; if (s.texture !== f.texture) s.texture = f.texture; s.anchor.set(f.ax, f.ay); s.position.set(x, y); s.scale.set(f.k * scale); s.alpha = alpha; s.tint = tint; return s; },
      end() { for (let i = n; i < list.length; i++) list[i].visible = false; },
    };
  }
  const afloat = pool(sea), afoot = pool(street), above = pool(sky);
  const puff = (() => { const c = makeCanvas(32, 32), g = c.getContext("2d"), r = g.createRadialGradient(16, 16, 0, 16, 16, 16); r.addColorStop(0, "rgba(255,255,255,1)"); r.addColorStop(0.5, "rgba(255,255,255,.6)"); r.addColorStop(1, "rgba(255,255,255,0)"); g.fillStyle = r; g.fillRect(0, 0, 32, 32); return { texture: PIXI.Texture.from(c), ax: 0.5, ay: 0.5, k: 1 / 8 }; })();

  // hides says whether something taller stands between a place and the viewer:
  // a plot nearer on both axes has to be this much higher to be in the way.
  const RISE = 64 / UP;
  const hides = (x, y, up) => { for (const t of [0.35, 0.7, 1.1, 1.6, 2.2]) if (town.heights.floor(x + t, y + t) > up + t * RISE + 1) return true; return false; };

  let riders = [], races = [], waiting = new Map();
  function alive(t, cam) {
    if (!town || !cam) return;
    const s = cam.at.scale, a = cam.toWorld(-60, -60), b = cam.toWorld(view.width + 60, view.height + 60), inside = (p) => p.x > a.x && p.x < b.x && p.y > a.y && p.y < b.y;
    for (const p of [afloat, afoot, above]) p.begin();
    if (s > 0.045) for (const v of life.ships) { const q = shipAt(v, t), p = project(q.x, q.y); if (inside(p)) afloat.put(figure(v.picture, q.dx, q.dy, s < 0.35), p.x, p.y - q.bob * UP, Math.max(1, 0.12 / s)); }
    if (s > 0.42) { let n = 0; for (const v of life.people) { const q = personAt(v, t), p = project(q.x, q.y); if (!inside(p) || n >= MOST_FOLK) continue; const g = Math.max(0, town.terrain.at(q.x, q.y)); if (hides(q.x, q.y, g + 1)) continue; n++; afoot.put(figure(v.picture, q.dx, q.dy), p.x, p.y - (g + q.up) * UP, v.size * 1.25, Math.min(1, (s - 0.42) * 6)); } }
    if (s > 0.12) {
      for (const g of life.gulls) for (let i = 0; i < 3; i++) { const q = gullAt(g, t - i * 1.1), n = gullAt(g, t - i * 1.1 + 0.1), p = project(q.x, q.y); p.y -= q.up * UP * 0.6; if (inside(p)) above.put(figure("gull", n.x - q.x, n.y - q.y), p.x, p.y, 1.5); }
      let n = 0; for (const f of town.smokes) { const p = project(f.x, f.y); if (!inside(p) || n > 40) continue; n++; for (let i = 0; i < 4; i++) { const k = ((((t / (f.dark ? 7 : 5) + i / 4 + f.x * 0.37) % 1) + 1) % 1); above.put(puff, p.x + k * (f.dark ? 40 : 18) + Math.sin(k * 4 + i) * 3, p.y - (f.up + k * (f.dark ? 22 : 9)) * UP, (f.dark ? 1.8 : 0.7) * (0.5 + k * 1.7), (f.dark ? 0.6 : 0.38) * (1 - k) * Math.min(1, k * 8), f.dark ? 0x3a3340 : night ? 0x7a83ad : 0xffffff); } }
    }
    if (races.length && s > 0.2) for (const it of town.items) {
      if (!it.main || it.kind !== "racecourse") continue;
      const r = races.find((x) => x.key === it.node.key); if (!r) continue;
      const k = it.scale / PLOT, x = it.x + (r.x * it.c + r.z * it.s) * k, y = it.y + (r.z * it.c - r.x * it.s) * k, p = project(x, y);
      if (inside(p)) afoot.put(figure("quadriga", r.dx * it.c + r.dz * it.s, r.dz * it.c - r.dx * it.s), p.x, p.y - (it.up + 0.3) * UP, 1.3 * it.scale);
    }
    // The messages that wait, as people before their queue. Nobody moves: each
    // is there until the server says that the message is not.
    if (waiting.size && s > 0.3) for (const it of town.items) {
      if (!it.main || it.kind !== "steps" || !waiting.has(it.node.key) || !inside(project(it.x, it.y))) continue;
      const k = it.scale / PLOT, low = Math.max(0, town.terrain.at(it.x, it.y)) + it.up;
      for (const q of peopleOf(waiting.get(it.node.key)).map((q) => ({ ...q, X: it.x + (q.x * it.c + q.z * it.s) * k, Y: it.y + (q.z * it.c - q.x * it.s) * k })).sort((m, n) => m.X + m.Y - n.X - n.Y)) { const p = project(q.X, q.Y); afoot.put(figure(q.who, q.dx * it.c + q.dz * it.s, q.dz * it.c - q.dx * it.s), p.x, p.y - (low + q.y * it.scale) * UP, TALL * it.scale * 1.1); }
    }
    for (const r of riders.slice(0, 48)) { const g = unproject(r.x, r.y), d = unproject(Math.cos(r.angle), Math.sin(r.angle)); afoot.put(figure("rider", d.x, d.y), r.x, r.y - Math.max(0, town.terrain.at(g.x, g.y)) * UP, Math.max(1.6, 0.62 / s), 1, 0xffffff); }
    for (const p of [afloat, afoot, above]) p.end();
    if (wet) { paper.update(); wet = false; }
  }

  // ---- the city ----
  function setModel(next, ruins = []) {
    model = next; town = buildTown(next, ruins);
    const packed = packTown(town), same = city && city.land.form === packed.land.form;
    version++;
    if (!same) for (const q of squares.values()) q.stale = true;
    else { const boxes = changedIn(city, packed); if (boxes.length > 400) for (const q of squares.values()) q.stale = true; else for (const q of staleIn([...squares.values()], boxes)) q.stale = true; }
    city = packed;
    crew.city(same ? { ...packed, land: null } : packed);
    life = lifeOf(next, (x, y) => town.heights.floor(x, y) < 0.8);
    was = ""; setColumns(); look(bright, chosen);
    return town;
  }

  // ---- what is asked for ----
  // A veil lies over the city, with a hole for each thing that is asked for. It
  // stands in its own light then, and nothing has to be painted again.
  const shape = (n) => {
    if (!n.building || n.children.length) return n.poly && n.poly.map((p) => project(p.x, p.y));
    const f = { ...n.frame, x: n.at.x, y: n.at.y }, foot = [[-0.52, -0.52], [0.52, -0.52], [0.52, 0.52], [-0.52, 0.52]].map(([x, y]) => { const p = outOf(f, x, y); return project(p.x, p.y); }), up = roofOf(n) * UP;
    const l = foot.reduce((p, q) => (q.x < p.x ? q : p)), r = foot.reduce((p, q) => (q.x > p.x ? q : p)), t = foot.reduce((p, q) => (q.y < p.y ? q : p)), b = foot.reduce((p, q) => (q.y > p.y ? q : p));
    return [l, b, r, { x: r.x, y: r.y - up * 0.8 }, { x: t.x, y: t.y - up }, { x: l.x, y: l.y - up * 0.8 }];
  };
  function look(on, sel) {
    bright = on; chosen = sel; for (const c of veil.removeChildren()) c.destroy();
    if (!on || !model) return;
    const w = whole(), holes = new PIXI.Graphics(), sheetOf = new PIXI.Graphics().rect(w.x - w.w, w.y - w.h, w.w * 3, w.h * 3).fill({ color: night ? 0x0b0a1c : 0xe9d9b4, alpha: night ? 0.62 : 0.6 });
    let any = 0;
    const open = (n) => { if (n.absent) return; if (n.kind !== "empire" && ((n.building && on(n)) || n === sel)) { const p = shape(n); if (p) { holes.poly(p).fill(0xffffff); any++; } } n.children.forEach(open); };
    open(model.empire);
    veil.addChild(sheetOf);
    if (any) { veil.addChild(holes); sheetOf.setMask({ mask: holes, inverse: true }); } else holes.destroy();
  }

  // ---- connections ----
  const uniforms = new PIXI.UniformGroup({ uScale: { value: 1, type: "f32" } });
  const shader = PIXI.Shader.from({ gl: { vertex: VERTEX, fragment: FRAGMENT }, resources: { ribbon: uniforms } });
  let strips = null;
  function setArcs(list) {
    if (strips) { const g = strips.geometry; strips.destroy(); g.destroy(true); strips = null; }
    if (!list.length) return;
    const s = stripsOf(list), each = (data, format) => ({ buffer: data, format });
    strips = new PIXI.Mesh({ geometry: new PIXI.Geometry({ attributes: { aPosition: each(s.at, "float32x2"), aWay: each(s.dir, "float32x2"), aInfo: each(s.info, "float32x3"), aPaint: each(s.paint, "float32x4"), aRun: each(s.run, "float32x3") } }), shader });
    lines.addChild(strips);
  }

  // ---- the mark on what is selected ----
  function setMark(n, scale) {
    for (const c of marks.removeChildren()) c.destroy();
    if (!n || !n.frame) return;
    const f = n.at && { ...n.frame, x: n.at.x, y: n.at.y }, ring = (n.at && !n.children.length ? [[-0.62, -0.62], [0.62, -0.62], [0.62, 0.62], [-0.62, 0.62]].map(([a, b]) => outOf(f, a, b)) : n.poly || []).map((p) => { const q = project(p.x, p.y); return { x: q.x, y: q.y - Math.max(0, town.terrain.at(p.x, p.y)) * UP }; });
    if (!ring.length) return;
    const g = new PIXI.Graphics(); for (const [w, c] of [[7, INK], [3.8, GOLD]]) g.poly(ring).stroke({ width: (w * Math.min(1.5, Math.max(1, scale))) / scale, color: c, join: "round" });
    marks.addChild(g);
  }

  // ---- columns of light ----
  const beamOf = (() => { const kept = new Map(); return (color) => { if (!kept.has(color)) { const c = makeCanvas(24, 128), g = c.getContext("2d"), r = (color >> 16) & 255, q = (color >> 8) & 255, b = color & 255, v = g.createLinearGradient(0, 128, 0, 0); v.addColorStop(0, `rgba(${r},${q},${b},.95)`); v.addColorStop(1, `rgba(${r},${q},${b},.25)`); g.fillStyle = `rgba(${r},${q},${b},.25)`; g.fillRect(0, 0, 24, 128); g.fillStyle = v; g.fillRect(6, 0, 12, 128); kept.set(color, PIXI.Texture.from(c)); } return kept.get(color); }; })();
  let columns = [], leaders = null;
  function setColumns() {
    for (const c of lights.removeChildren()) c.destroy();
    const seen = new Set(); columns = [];
    for (const it of town.plots) { const c = columnOf(it.node); if (!c || !it.node.at || seen.has(it.node.key)) continue; seen.add(it.node.key); const s = new PIXI.Sprite(beamOf(c.color)), p = project(it.node.at.x, it.node.at.y); s.anchor.set(0.5, 1); s.position.set(p.x, p.y - roofOf(it.node) * UP); lights.addChild(s); columns.push({ s, c, node: it.node }); }
  }

  function draw(cam) {
    const n = cam.at, mpp = (cam.dist * 2 * Math.tan(cam.fov / 2)) / view.height;
    world.scale.set(n.scale); world.position.set(view.width / 2 + cam.shift - n.x * n.scale, view.height / 2 + cam.lift - n.y * n.scale);
    uniforms.uniforms.uScale = n.scale; lines.alpha = night ? 0.78 : 1;
    for (const { s, c, node } of columns) { s.visible = !leaders || leaders.has(node.key); s.width = 13 / n.scale; s.height = columnHeight(c, mpp) * UP; s.alpha = !bright || bright(node) ? 0.92 : 0.25; }
    if (city) lay(cam);
    app.render();
  }

  // portrait draws one building for the legend.
  function portrait(kind, roof, w = 192, h = 220) {
    const g = modelFor(kind, roof, 0, true), look = { c: 1, s: 0, tall: 1, lit: 1, ink: 1 }, e = extentOf(g, look, 1), k = Math.min(1.9, (w - 12) / e.w, (h - 14) / e.h), f = extentOf(g, look, k), out = makeCanvas(w, h), c = out.getContext("2d");
    c.fillStyle = "#dcb964"; c.fillRect(0, 0, w, h);
    const t = makeCanvas(f.w, f.h); t.getContext("2d").putImageData(new ImageData(cast(g, look, k, f), f.w, f.h), 0, 0);
    c.drawImage(t, Math.round((w - f.w) / 2), h - 8 - f.h);
    return out;
  }

  const api = {
    setModel, setArcs, setMark, look, alive, draw, canvas: app.canvas, portrait, world: true, onRestored: null,
    night(on) { if (on !== night) { night = on; was = ""; look(bright, chosen); } },
    riders: (list) => { riders = list; }, races: (list) => { races = list; }, queues: (map) => { waiting = map; },
    town: () => town,
    // lead says which columns stand for others near them, by key, or null for all.
    lead(keys) { leaders = keys; },
    pick(cam, sx, sy) {
      const { from, way } = cam.ray(sx, sy); let best = null, near = Infinity;
      for (const b of town.boxes) { if (!b.node) continue; const far = hitBox(from, way, b); if (far < near) { near = far; best = b.node; } }
      return best;
    },
    renderer: () => "webgl (pixi.js)",
    // busy says whether something in sight is still being painted.
    busy: () => !need || need.seen.some((t) => { const q = squares.get(t.id + (night ? "n" : "d")); return !q || q.stale; }),
    cost: () => ({ squares: squares.size, painted, ms: Math.round(cost), waiting: !need || api.busy() }),
    finish: () => { const g = app.renderer.gl; if (g) g.readPixels(0, 0, 1, 1, g.RGBA, g.UNSIGNED_BYTE, new Uint8Array(4)); },
    full: ratio, sharp() {},
    resize(w, h) { view = { width: Math.max(1, w), height: Math.max(1, h) }; app.renderer.resolution = ratio(); app.renderer.resize(view.width, view.height); was = ""; },
  };
  return api;
}
