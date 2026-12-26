// The map's ground, walls and buildings, drawn by PixiJS.
//
// It draws only when it is told to: nothing here keeps a clock of its own.

import { maskOf } from "./map-hand.js";
import { createAtlas, paintTesserae } from "./flat-art.js";
import { project, hash32 } from "./map-geo.js";
import { BLOCK, STREET } from "./flat-layout.js";
import { tableOf } from "./map-clouds.js";
import { formOf } from "./map-forms.js";
import { SMOKES } from "./art-models.js";
import { UP } from "./flat-cast.js";
import { tierOf } from "./types.js";
import { lifeOf, crestAt, shipAt, gullAt, personAt, puffAt } from "./flat-life.js";

const LAND = 0xdcb964, DEEP = 0x1b5877, OPEN = 0x2a7f93, SHALLOW = 0x4fa3a5, FOAM = 0xe9f4ee, SAND = 0xe8d3a0;
const SLAB = 0xd8ccb0, JOINT = 0xa99a7c, QUAY = 0xcfc0a0, MOAT = 0x4a93a0, GRASS = 0xa9b266, YARD = 0xe3d3a6, COURT = 0xd6c08a;
const DISTRICTS = [0xb7c79a, 0xc9b3d0, 0xa3c3d0, 0xe6c78a, 0xdab0a2];
const INK = 0x2a0b2e, GOLD = 0xd9a521, PAPER = 0xfbf3dc;
// The kinds that have a hearth, and where their smoke leaves them.
// Where a hearth's smoke leaves its picture: the model's place, on this plot.
const smokeAt = (kind) => { const [x, z, y] = SMOKES[kind]; return [0.5 + x / 24, 0.5 + z / 24, y * UP]; };
const MOST_SMOKES = 40, LAMP = 31 * UP; // the light of the lighthouse, over its plot

const makeCanvas = (w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h });

export async function createScene(host) {
  // Imported here rather than at the top: the page in Classic view never
  // needs these 900 kilobytes.
  const PIXI = await import("./vendor/pixi.min.js");
  const app = new PIXI.Application();
  await app.init({
    preference: "webgl", powerPreference: "high-performance", autoStart: false, sharedTicker: false, antialias: true, background: DEEP,
    resolution: Math.min(2, window.devicePixelRatio || 1), autoDensity: true,
    width: Math.max(1, host.clientWidth), height: Math.max(1, host.clientHeight),
  });
  app.canvas.setAttribute("aria-hidden", "true");
  host.prepend(app.canvas);

  // A picture is painted when the map first needs it, onto a page that goes
  // to the graphics card once the whole map has been gone through.
  const atlas = createAtlas(makeCanvas, window.innerWidth < 700 ? 1.6 : 2.2);
  const sources = [], textures = new Map();
  function texture(name, opts) {
    const f = atlas.get(name, opts);
    let t = textures.get(f);
    if (!t) {
      if (!sources[f.page]) { sources[f.page] = PIXI.Texture.from(atlas.pages[f.page].canvas).source; sources[f.page].autoGenerateMipmaps = true; }
      t = new PIXI.Texture({ source: sources[f.page], frame: new PIXI.Rectangle(f.x, f.y, f.w, f.h) });
      t.anchorAt = [f.ax, f.ay]; t.of = f;
      textures.set(f, t);
    }
    return t;
  }
  function upload() {
    atlas.pages.forEach((p, i) => { if (p.dirty && sources[i]) { sources[i].update(); sources[i].updateMipmaps(); p.dirty = false; } });
  }
  const floor = PIXI.Texture.from(paintTesserae(makeCanvas));
  floor.source.addressMode = "repeat";
  floor.source.autoGenerateMipmaps = true;
  floor.source.updateMipmaps();

  const world = new PIXI.Container(), ground = new PIXI.Graphics(), water = new PIXI.Container();
  const ways = new PIXI.Graphics(), standing = new PIXI.Container(), sky = new PIXI.Container();
  standing.sortableChildren = true;
  world.addChild(ground, water, ways, standing, sky);
  app.stage.addChild(world);

  let sprites = [];                 // { sprite, node, alpha }
  let life = null, moving = null, lamps = [], smokes = [], beams = [];
  const halo = sprite("halo", 0, 0);
  halo.visible = false;

  function sprite(name, gx, gy, scale = 1, opts = undefined) {
    const t = texture(name, opts), s = new PIXI.Sprite(t), p = project(gx, gy);
    s.anchor.set(...t.anchorAt);
    s.position.set(p.x, p.y);
    s.scale.set(scale / atlas.sharp);
    return s;
  }
  const quad = (x, y, w, h) => [project(x, y), project(x + w, y), project(x + w, y + h), project(x, y + h)];
  const tiles = (points, color, alpha = 1) =>
    ground.poly(points).fill({ texture: floor, color, alpha, textureSpace: "global" });
  const line = (g, pts, width, color, alpha = 1) => { g.moveTo(pts[0].x, pts[0].y); for (let i = 1; i < pts.length; i++) g.lineTo(pts[i].x, pts[i].y); g.stroke({ width, color, alpha, cap: "round", join: "round" }); };
  // PixiJS has no dashed line, so a dash is a short line of its own.
  function dashed(g, pts, width, color, on, off, alpha = 1) {
    let left = on, drawing = true;
    for (let i = 1; i < pts.length; i++) {
      const a = pts[i - 1], b = pts[i], d = Math.hypot(b.x - a.x, b.y - a.y);
      for (let at = 0; at < d;) {
        const next = Math.min(d, at + left);
        if (drawing) { g.moveTo(a.x + ((b.x - a.x) * at) / d, a.y + ((b.y - a.y) * at) / d); g.lineTo(a.x + ((b.x - a.x) * next) / d, a.y + ((b.y - a.y) * next) / d); }
        left -= next - at; at = next;
        if (left <= 1e-6) { drawing = !drawing; left = drawing ? on : off; }
      }
    }
    g.stroke({ width, color, alpha });
  }

  function setModel(model, ruins = []) {
    ground.clear();
    for (const { sprite: s } of sprites) s.destroy();
    sprites = []; lamps = []; smokes = []; beams = [];
    halo.removeFromParent();
    standing.removeChildren(); sky.removeChildren(); water.removeChildren();
    const stand = (name, gx, gy, depth, extra = {}) => {
      const s = sprite(name, gx, gy, extra.scale, extra.opts);
      s.zIndex = depth;
      standing.addChild(s);
      const x = { sprite: s, node: null, alpha: 1, ...extra };
      sprites.push(x);
      return s;
    };
    country(model, stand);
    const paint = (n) => {
      if (n.absent) {
        // Only the plan of what this run will build, or has pulled down.
        if (!n.building) dashed(ground, closed(quad(n.x, n.y, n.w, n.h)), 2, 0x8a7750, 9, 7, 0.6);
        for (const c of n.children) paint(c);
        return;
      }
      if (n.kind === "city") city(n, stand);
      else if (n.kind === "network") network(n, stand);
      else if (n.kind === "district" || n.kind === "ward") quarter(n, stand);
      else if (n.building) building(n, stand);
      for (const c of n.children) paint(c);
    };
    for (const c of model.empire.children) paint(c);
    for (const r of ruins) stand("ruins", r.spot.x, r.spot.y, r.spot.x + r.spot.y + 0.99);
    livingThings(model);
    upload();
  }
  const closed = (q) => [...q, q[0]];

  // ---- the country and the sea ----
  function country(model, stand) {
    const e = model.empire, cities = e.children.filter((c) => !c.absent), FAR = 240 + 3 * Math.max(e.w, e.h);
    const outside = cities.flatMap((c) => c.children.filter((k) => k.zone === "beyond" && !k.absent));
    // The coast runs straight in front of a city and wanders between them.
    const shoreAt = (axis, a) => {
      let near = 9;
      for (const c of cities) { if ((c.face || "y") !== axis && !(c.landmark || c.x + c.w === 0 && c.y + c.h === 0)) continue; const [p, s] = axis === "y" ? [c.x, c.w] : [c.y, c.h]; near = Math.min(near, a < p ? p - a : a > p + s ? a - p - s : 0); }
      const wild = Math.min(1, near / 1.6);
      return 0.42 + wild * (Math.sin(a * 0.55) * 0.75 + Math.sin(a * 0.21 + 1) * 1.1 - 0.75);
    };
    const coast = [];
    for (let a = -FAR; a <= 0; a += a > -90 ? 0.5 : 10) coast.push(project(a, shoreAt("y", a)));
    coast.push(project(0.42, 0.42));
    for (let a = 0; a >= -FAR; a -= a > -90 ? 0.5 : 10) coast.push(project(shoreAt("x", a), a));
    tiles(quad(-FAR, -FAR, 2 * FAR, 2 * FAR), DEEP);
    line(ground, coast, 860, OPEN, 0.55); line(ground, coast, 470, OPEN, 0.7); line(ground, coast, 210, SHALLOW, 0.75);
    line(ground, coast, 58, 0x8cc7bf, 0.75); line(ground, coast, 30, FOAM);
    tiles([...coast, project(-FAR, -FAR)], LAND);
    line(ground, coast, 13, SAND);

    // Fields, groves and pines, on a grid counted from the point so that they
    // stay where they are when a city grows.
    const taken = [...cities.map((c) => [c.x - 1, c.y - 1, c.w + 2, c.h + 2]), ...outside.map((n) => [n.x - 0.6, n.y - 0.6, n.w + 1.2, n.h + 1.2])];
    const hits = (x, y, w, h) => taken.some(([a, b, c, d]) => x < a + c && a < x + w && y < b + d && b < y + h);
    const CELL = 6, w = Math.ceil((e.w + 26) / CELL), h = Math.ceil((e.h + 26) / CELL), every = Math.max(1, Math.ceil((w * h) / 500));
    const TILLED = [0xd3ad4e, 0xc7b65e, 0xcfa347, 0xb9b465, 0xd9b95c, 0xbfa24c];
    for (let i = 1; i <= w; i++) for (let j = 1; j <= h; j++) {
      const k = hash32(i + "," + j), bit = (n, of) => hash32(k, n) % of;
      const x = -i * CELL - 0.6 + bit(1, 5) * 0.2, y = -j * CELL - 0.6 + bit(2, 5) * 0.2;
      if (k % every) continue;
      const what = bit(3, 10);
      if (what < 5) {
        // A farm: strips of different widths, some along and some across.
        const long = bit(4, 2), deep = 3.6 + bit(5, 4) * 0.5;
        for (let r = 0, at = 0; at < 4.6; r++) {
          const wide = 0.9 + bit(20 + r, 4) * 0.35, [a, b, c, d] = long ? [x + at, y, wide, deep - bit(40 + r, 3) * 0.4] : [x, y + at, deep - bit(40 + r, 3) * 0.4, wide];
          at += wide + 0.08;
          if (hits(a, b, c, d)) continue;
          tiles(quad(a, b, c, d), TILLED[bit(60 + r, TILLED.length)], 0.9);
          for (let v = 0.22; v < wide; v += 0.22) line(ground, long ? [project(a + v, b), project(a + v, b + d)] : [project(a, b + v), project(a + c, b + v)], 1.6, 0x9a7f35, 0.4);
        }
        if (!hits(x + 4.6, y + 4, 1, 1)) stand("olive", x + 4.7, y + 4.1, x + y + 9.8);
      } else if (what < 8) {
        for (let a = 0; a < 5; a++) for (let b = 0; b < 4; b++) {
          const tx = x + a * 0.95, ty = y + b * 0.95;
          if (bit(100 + a * 5 + b, 6) && !hits(tx, ty, 1, 1)) stand("olive", tx, ty, tx + ty + 1);
        }
      } else for (let a = 0; a < 5; a++) {
        const tx = x + bit(200 + a, 40) / 10, ty = y + bit(210 + a, 40) / 10;
        if (!hits(tx, ty, 1, 1)) stand(what === 8 ? "pine" : "tree", tx, ty, tx + ty + 1);
      }
    }
  }

  // ---- a city ----
  function city(n, stand) {
    const table = tableOf(n.cloud), banner = table.BANNER, q = quad(n.x, n.y, n.w, n.h);
    // Quays on every side that faces the water.
    for (const [on, z] of [[n.y + n.h === 0, quad(n.x - 0.1, -0.1, n.w + 0.5, 0.5)], [n.x + n.w === 0, quad(-0.1, n.y - 0.1, 0.5, n.h + 0.5)]]) if (on) { tiles(z, QUAY); ground.poly(z).stroke({ width: 2.5, color: INK, alpha: 0.7 }); }
    if (n.y + n.h === 0) for (let x = n.x + 0.5; x < 0; x += 2) stand("bollard", x - 0.5, -0.28, x + 0.3);
    if (n.x + n.w === 0) for (let y = n.y + 0.5; y < 0; y += 2) stand("bollard", -0.28, y - 0.5, y + 0.3);
    tiles(q, table.GROUND);
    ground.poly(q).stroke({ width: 11, color: INK });
    ground.poly(q).stroke({ width: 7, color: banner });
    ground.poly(quad(n.x + 0.16, n.y + 0.16, n.w - 0.32, n.h - 0.32)).stroke({ width: 2.5, color: GOLD });
    // The main street, with its slabs, and a colonnade along it.
    const sy = n.y + n.h - 0.82, street = quad(n.x + 0.2, sy, n.w - 0.4, 0.62);
    tiles(street, SLAB); for (let i = 1; i < n.w * 2; i++) line(ground, [project(n.x + i / 2, sy), project(n.x + i / 2, sy + 0.62)], 1.2, JOINT, 0.7);
    line(ground, [project(n.x + 0.2, sy + 0.31), project(n.x + n.w - 0.2, sy + 0.31)], 2.5, 0x8d7f6b, 0.55);
    const roof = { roof: table.ROOF };
    for (let i = 0; i < n.w - 1; i++) if (Math.abs(i + 0.9 - n.w / 2) > 0.8) stand("colonnade", n.x + 0.45 + i, n.y + n.h - 1.42, n.x + n.y + n.h + i - 0.3, { opts: roof });
    for (let i = 1; i < n.h - 1; i += 1) if (i % 2 || n.h < 8) stand("tree", n.x + n.w - 1.02, n.y + i - 0.5, n.x + n.w + n.y + i - 0.5);
    for (const [x, y] of [[n.x, n.y + n.h - 1], [n.x + n.w - 1, n.y + n.h - 1], [n.x + n.w - 1, n.y]]) {
      stand("standard", x, y, x + y + 1.4, { tint: banner, flutter: hash32(n.key + x) % 7 });
    }
    if (n.landmark && !n.absent) {
      const m = n.landmark, depth = m.x + m.y + (m.w + m.h) * 0.5;
      const z = quad(m.x - 0.3, m.y - 0.3, m.w + 0.6, m.h + 0.6);
      tiles(z, 0xeadfc4); ground.poly(z).stroke({ width: 3, color: GOLD });
      stand(m.kind, m.x, m.y, depth, { node: n });
      lamps.push(stand(m.kind + "Glow", m.x, m.y, depth + 0.01, { node: n, lamp: true }));
    }
    if (n.mark && !n.absent) { const m = n.mark; tiles(quad(m.x - 0.15, m.y - 0.15, m.w + 0.3, m.h + 0.3), 0xeadfc4); stand(m.kind, m.x, m.y, m.x + m.y + (m.w + m.h) * 0.5, { node: n }); }
    gardens(n, stand, 0.5);
  }

  // gardens fills ground that nobody stands on.
  function gardens(n, stand, some) {
    const m = n.margin, free = (n.free || []).slice(0, 700);
    let fountain = n.kind === "ward" && n.side >= 3;
    for (const [fx, fy] of free) {
      const x = n.x + m + fx, y = n.y + m + fy, k = hash32(n.key + fx + "," + fy) / 2 ** 32;
      if (fountain && k < 0.5) { stand("fountain", x, y, x + y + 1); fountain = false; continue; }
      // In a free quarter now and then a parish church, or a bath house.
      if (n.kind !== "network" && !n.building && hash32(n.key + "p" + fx + "," + fy) % 14 === 0) { const c = hash32(fx + "c" + fy + n.key) % 5; stand(c === 4 ? "bathhouse" : "parish" + (c % 2), x, y, x + y + 1); continue; }
      if (k > some) { // a paved yard with a border of flowers
        const q = quad(x + 0.16, y + 0.16, 0.68, 0.68);
        ground.poly(q).stroke({ width: 5, color: 0x8a9a5b, alpha: 0.75 }); ground.poly(q).stroke({ width: 1.4, color: 0xc4754a, alpha: 0.8 });
        continue;
      }
      tiles(quad(x + 0.08, y + 0.08, 0.84, 0.84), GRASS, 0.8);
      stand(k < some * 0.4 ? "tree" : k < some * 0.85 ? "olive" : "pine", x, y, x + y + 1);
    }
  }

  // ---- walls ----
  function network(n, stand) {
    const ghost = n.r && n.r.ghost, own = { node: n, alpha: ghost ? 0.45 : 1, opts: { roof: tableOf(n.cloud).ROOF } };
    // The moat, on the two sides that are seen, with a crossing at the gate.
    const f = n.gates.front, s = n.gates.side;
    for (const [x, y, w, h] of [[n.x, n.y + n.h + 0.44, f, 0.22], [n.x + f + 1, n.y + n.h + 0.44, n.w - f - 0.34, 0.22], [n.x + n.w + 0.44, n.y, 0.22, s], [n.x + n.w + 0.44, n.y + s + 1, 0.22, n.h - s - 0.34]]) {
      const q = quad(x, y, w, h); ground.poly(q).fill({ color: MOAT, alpha: ghost ? 0.4 : 1 }).stroke({ width: 2, color: INK, alpha: 0.6 });
    }
    tiles(quad(n.x, n.y, n.w, n.h), SLAB, ghost ? 0.5 : 1);
    if (ghost) dashed(ground, closed(quad(n.x, n.y, n.w, n.h)), 5, 0x2f6db5, 16, 10);
    for (let i = 0; i < n.w; i++) {
      stand("wallU", n.x + i, n.y, n.x + n.y + i + 0.5, own);
      stand(i === f ? "gateU" : "wallU", n.x + i, n.y + n.h, n.x + n.y + n.h + i + 0.5, own);
      if (i !== f) stand("outerU", n.x + i, n.y + n.h, n.x + n.y + n.h + i + 0.8, own);
      if (i && i % 3 === 0 && i !== f && i !== f + 1) stand("towerFlat", n.x + i, n.y + n.h, n.x + n.y + n.h + i + 0.1, own);
    }
    for (let i = 0; i < n.h; i++) {
      stand("wallV", n.x, n.y + i, n.x + n.y + i + 0.5, own);
      if (i !== s) { stand("wallV", n.x + n.w, n.y + i, n.x + n.w + n.y + i + 0.5, own); stand("outerV", n.x + n.w, n.y + i, n.x + n.w + n.y + i + 0.8, own); }
      if (i === s || i === s + 1 || (i && i % 3 === 0)) stand("towerFlat", n.x + n.w, n.y + i, n.x + n.w + n.y + i + 0.1, own);
    }
    for (const [x, y] of [[0, 0], [n.w, 0], [0, n.h], [n.w, n.h]]) stand("tower", n.x + x, n.y + y, n.x + n.y + x + y + 0.11, own);
    if (!ghost) gardens(n, stand, 0.45);
  }

  // ---- a district or the commons: blocks of houses with streets between ----
  function quarter(n, stand) {
    const ghost = n.r && n.r.ghost, district = n.kind === "district", a = ghost ? 0.5 : 1;
    const q = quad(n.x + 0.06, n.y + 0.06, n.w - 0.12, n.h - 0.12), m = n.margin, step = BLOCK + STREET;
    const color = district ? DISTRICTS[hash32(n.key) % DISTRICTS.length] : YARD;
    tiles(q, SLAB, a);
    if (n.streets) for (let i = 0; i < n.side; i += BLOCK) for (let j = 0; j < n.side; j += BLOCK) {
      const b = quad(n.x + m + (i / BLOCK) * step, n.y + m + (j / BLOCK) * step, Math.min(BLOCK, n.side - i), Math.min(BLOCK, n.side - j));
      tiles(b, color, a); ground.poly(b).stroke({ width: 2, color: JOINT, alpha: a });
    }
    if (ghost) dashed(ground, closed(q), 4, 0x2f6db5, 14, 9);
    else {
      ground.poly(q).stroke({ width: district ? 4 : 3, color: INK, alpha: district ? 0.8 : 0.45 });
      if (district) ground.poly(quad(n.x + 0.14, n.y + 0.14, n.w - 0.28, n.h - 0.28)).stroke({ width: 2, color: GOLD });
      gardens(n, stand, 0.65);
    }
    if (district) stand("stele", n.x + n.w - 0.78, n.y + n.h - 0.78, n.x + n.y + n.w + n.h - 0.5, { node: n, alpha: a });
  }

  function building(n, stand) {
    const { x, y } = n.spot, state = n.status.state, depth = x + y + 1;
    if (n.zone === "shore") {
      const c = n.parent, q = c.face === "x" ? quad(-0.1, n.y, n.x + n.w + 0.1, n.h) : quad(n.x, -0.1, n.w, n.y + n.h + 0.1);
      tiles(q, QUAY); ground.poly(q).stroke({ width: 2.5, color: INK });
    } else if (n.zone === "beyond") {
      const q = quad(n.x - 0.15, n.y - 0.15, n.w + 0.3, n.h + 0.3);
      tiles(q, YARD); ground.poly(q).stroke({ width: 2, color: 0x8a7750 });
    }
    if (n.children.length) {
      const q = quad(n.x + 0.06, n.y + 0.06, n.w - 0.12, n.h - 0.12);
      tiles(q, COURT); ground.poly(q).stroke({ width: 2.5, color: 0x7d3a24 });
      gardens(n, stand, 0.5);
      if (n.kind === "monastery") {
        // The cloister wall, open in the middle of its front.
        const gap = Math.floor(n.w / 2), own = { node: n };
        for (let i = 0; i < n.w; i++) { stand("outerU", n.x + i, n.y - 0.24, n.x + n.y + i + 0.2, own); if (i !== gap) stand("outerU", n.x + i, n.y + n.h - 0.42, n.x + n.y + n.h + i + 0.1, own); }
        for (let i = 0; i < n.h; i++) { stand("outerV", n.x - 0.24, n.y + i, n.x + n.y + i + 0.2, own); stand("outerV", n.x + n.w - 0.42, n.y + i, n.x + n.w + n.y + i + 0.1, own); }
      }
    }
    // What Nimbus only keeps on record, with nothing behind it, stands on a
    // dashed plot and is a little pale.
    const stored = n.r && !n.r.ghost && tierOf(n.r) === "state";
    if (state === "planned" || stored) dashed(ground, closed(quad(x + 0.04, y + 0.04, 0.92, 0.92)), 3, state === "planned" ? 0x2f6db5 : 0x6d5b4a, 9, 6);
    const own = { node: n, alpha: { planned: 0.5, deleting: 0.55 }[state] || (stored ? 0.88 : 1) };
    const opts = { roof: tableOf(n.cloud).ROOF, v: n.kind === "house" ? hash32(n.key) % 3 : formOf(n).v, lit: state === "ok", off: state === "stopped" };
    if (state === "deleting") stand("ruins", x, y, depth - 0.01, own);
    stand(n.kind, x, y, depth, { ...own, opts, tint: state === "failed" ? 0xe0b3a8 : undefined });
    if (state === "creating") stand("scaffold", x, y, depth + 0.01, own);
    if (state === "failed") stand("smoke", x, y, depth + 0.01, own);
    if (state === "ok" && SMOKES[n.kind]) smokes.push({ n, key: n.key, at: smokeAt(n.kind) });
    if (n.kind === "lighthouse" && state !== "stopped" && state !== "failed") beams.push(n);
  }

  // look says what is bright: everything, or only what is asked for.
  let dim = null;
  function look(bright, selected) {
    dim = bright;
    for (const x of sprites) {
      x.sprite.tint = x.tint === undefined ? 0xffffff : x.tint;
      x.sprite.alpha = x.alpha * (!x.node || !bright || bright(x.node) ? 1 : 0.2);
    }
    halo.removeFromParent();
    halo.visible = Boolean(selected && selected.spot);
    if (halo.visible) {
      const p = project(selected.spot.x, selected.spot.y);
      halo.position.set(p.x, p.y);
      halo.alpha = 0.95;
      halo.zIndex = selected.spot.x + selected.spot.y + 0.995;
      standing.addChild(halo);
    }
  }

  // ---- ways ----
  // setWays draws the connections on the ground, under the houses. A way that
  // IS a resource -- a peering, a VPN, a circuit -- is built of stone; any
  // other is a painted line.
  function setWays(list, scale) {
    ways.clear();
    const least = (w, px) => Math.max(w, px / scale);
    for (const { points: p, style, faint, built } of list) {
      if (p.length < 2) continue;
      const a = faint ? 0.45 : 1;
      if (built) {
        const w = least(built === "circuit" ? 34 : 28, 5);
        line(ways, p, w + least(5, 1.4), INK, a);
        line(ways, p, w, { circuit: GOLD, vpn: 0x8a6a44, peering: 0xcdbd94 }[built], a);
        line(ways, p, w * (built === "circuit" ? 0.66 : 0.8), { circuit: 0xf6eedb, vpn: 0xb08a5a, peering: 0xeadfc4 }[built], a);
        dashed(ways, p, w * (built === "vpn" ? 0.34 : 0.8), built === "vpn" ? 0x5a3d22 : JOINT, built === "vpn" ? w * 0.9 : least(1.6, 0.4), built === "vpn" ? w * 0.6 : w * 0.55, a);
        continue;
      }
      const w = least(style.wide * 2.3, style.wide), color = parseInt(style.color.slice(1), 16);
      line(ways, p, w + least(6, 2.4), faint ? 0xeadfc4 : PAPER, faint ? 0.35 : 1);
      if (style.dash.length) dashed(ways, p, w, color, w * style.dash[0] / style.wide, w * style.dash[1] / style.wide, a); else line(ways, p, w, color, a);
    }
  }

  // ---- what moves ----
  function livingThings(model) {
    life = lifeOf(model);
    const mk = (parent, name) => { const s = sprite(name, 0, 0); parent.addChild(s); return s; };
    moving = {
      crests: life.crests.map(() => mk(water, "crest")), ships: life.ships.map((s) => mk(water, s.picture)), gulls: life.gulls.map(() => mk(sky, "gull")),
      people: life.people.map((p) => mk(standing, p.picture)), beams: beams.map(() => mk(sky, "beam")),
      puffs: Array.from({ length: smokes.length ? MOST_SMOKES * 3 : 0 }, () => { const s = mk(sky, "puff"); s.visible = false; return s; }),
    };
    alive(0, null);
  }

  // alive puts every moving thing where it is at a time. `cam` tells it what
  // is near enough to be worth it.
  function alive(t, cam) {
    if (!life) return;
    const k = 1 / atlas.sharp, near = cam && cam.scale >= 0.42;
    life.crests.forEach((c, i) => { const p = crestAt(c, t), q = project(p.x, p.y); moving.crests[i].position.set(q.x, q.y); moving.crests[i].alpha = p.alpha; });
    life.ships.forEach((s, i) => { const p = shipAt(s, t), q = project(p.x, p.y); moving.ships[i].position.set(q.x, q.y + p.bob); moving.ships[i].scale.set(p.left ? -k * 1.25 : k * 1.25, k * 1.25); });
    life.gulls.forEach((g, i) => { const p = gullAt(g, t), q = project(p.x, p.y); moving.gulls[i].position.set(q.x, q.y - p.up); moving.gulls[i].scale.set(k, k * p.flap); });
    life.people.forEach((h, i) => {
      const s = moving.people[i]; s.visible = Boolean(near);
      if (!near) return;
      const p = personAt(h, t), q = project(p.x - 0.5, p.y - 0.5);
      s.position.set(q.x, q.y - p.up); s.zIndex = p.x + p.y - 0.02; s.alpha = dim ? 0.3 : 1;
    });
    for (const s of lamps) s.alpha = (dim && !dim(sprites.find((x) => x.sprite === s).node) ? 0.2 : 1) * (0.72 + 0.2 * Math.sin(t * 0.9) + 0.06 * Math.sin(t * 2.3));
    for (const x of sprites) if (x.flutter !== undefined) x.sprite.skew.y = Math.sin(t * 1.6 + x.flutter) * 0.035;
    beams.forEach((n, i) => { const s = moving.beams[i], p = project(n.spot.x + 0.5, n.spot.y + 0.5), a = t * 0.5; s.position.set(p.x, p.y - LAMP); const c = Math.cos(a); s.scale.set(k * 1.5 * (Math.abs(c) * 0.85 + 0.15) * (c < 0 ? -1 : 1), k * (0.5 + 0.7 * (1 - Math.abs(c)))); s.alpha = dim && !dim(n) ? 0.1 : 0.4 + 0.45 * Math.max(0, Math.sin(a) * 0.5 + 0.5); });
    let used = 0;
    if (near) for (const x of smokes) {
      if (used >= moving.puffs.length) break;
      if (dim && !dim(x.n)) continue;
      const p = project(x.n.spot.x + x.at[0], x.n.spot.y + x.at[1]), at = cam.toScreen(p.x, p.y);
      if (at.x < -50 || at.y < -50 || at.x > cam.view.width + 50 || at.y > cam.view.height + 150) continue;
      for (let i = 0; i < 3; i++) { const s = moving.puffs[used++], f = puffAt(x.key, i, t); s.visible = true; s.position.set(p.x + f.side, p.y - x.at[2] - f.up); s.anchor.set(...texture("puff").anchorAt); s.scale.set(k * f.size); s.alpha = f.alpha; }
    }
    for (; used < moving.puffs.length; used++) moving.puffs[used].visible = false;
  }

  // over is the building whose picture is painted at a point, the nearest first.
  function over(wx, wy) {
    let best = null;
    for (const { sprite: s, node } of sprites) {
      if (!node || !node.building || (best && s.zIndex < best.zIndex)) continue;
      const f = s.texture.of, x = Math.floor((wx - s.x) / s.scale.x + f.ax * f.w), y = Math.floor((wy - s.y) / s.scale.y + f.ay * f.h);
      if (x < 0 || y < 0 || x >= f.w || y >= f.h) continue;
      if (!f.mask) f.mask = maskOf(atlas.pages[f.page].canvas.getContext("2d").getImageData(f.x, f.y, f.w, f.h).data, f.w, f.h);
      if (f.mask(x, y)) best = { zIndex: s.zIndex, node };
    }
    return best && best.node;
  }

  return {
    setModel, setWays, look, alive, over, canvas: app.canvas,
    // For the legend, which shows the very pictures the map uses.
    picture: (name, opts) => { const f = atlas.get(name, opts); return { canvas: atlas.pages[f.page].canvas, ...f }; },
    renderer: () => (app.renderer.name || "webgl"),
    resize(w, h) { app.renderer.resize(Math.max(1, w), Math.max(1, h)); },
    draw(cam) {
      world.scale.set(cam.scale);
      world.position.set(cam.view.width / 2 - cam.x * cam.scale, cam.view.height / 2 - cam.y * cam.scale);
      app.renderer.render(app.stage);
    },
  };
}
