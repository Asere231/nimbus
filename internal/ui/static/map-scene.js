// The map's ground, walls and buildings, drawn by PixiJS.
//
// It draws only when it is told to. Nothing on the map moves by itself, so a
// page left open costs nothing.

import { paintSheet, paintTesserae, ANCHOR_X, ANCHOR_Y, CELL_W, CELL_H } from "./map-art.js";
import { project, hash32 } from "./map-geo.js";
import { tableOf } from "./map-clouds.js";

const LAND = 0xd9b459, SEA = 0x2a6ba5, DEEP = 0x1b4c80, SHORE = 0xf0dfae;
const GROUND = { city: 0xeadfc4, network: 0xd3c199, ward: 0xe0cf9f, compound: 0xd6c08a, quay: 0xcdbd94 };
const DISTRICTS = [0xb9cda6, 0xcdb7d2, 0xa9c7d6, 0xe2c08c, 0xd9b3a4];
const INK = 0x2a0b2e, GOLD = 0xd9a521;

const makeCanvas = (w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h });

export async function createScene(host) {
  // Imported here rather than at the top: the page in Classic view never
  // needs these 900 kilobytes.
  const PIXI = await import("./vendor/pixi.min.js");
  const app = new PIXI.Application();
  await app.init({
    preference: "webgl", autoStart: false, sharedTicker: false, antialias: true, background: LAND,
    resolution: Math.min(2, window.devicePixelRatio || 1), autoDensity: true,
    width: Math.max(1, host.clientWidth), height: Math.max(1, host.clientHeight),
  });
  app.canvas.setAttribute("aria-hidden", "true");
  host.prepend(app.canvas);

  const sheet = paintSheet(makeCanvas);
  const source = PIXI.Texture.from(sheet.canvas).source;
  source.autoGenerateMipmaps = true;
  source.updateMipmaps();
  const textures = {};
  for (const [name, f] of Object.entries(sheet.frames)) {
    textures[name] = new PIXI.Texture({ source, frame: new PIXI.Rectangle(f.x, f.y, f.w, f.h) });
  }
  const floor = PIXI.Texture.from(paintTesserae(makeCanvas));
  floor.source.addressMode = "repeat";
  floor.source.autoGenerateMipmaps = true;
  floor.source.updateMipmaps();

  const world = new PIXI.Container();
  const ground = new PIXI.Graphics();
  const standing = new PIXI.Container();
  world.addChild(ground, standing);
  app.stage.addChild(world);

  let sprites = [];                 // { sprite, node, alpha }
  const halo = sprite("halo", 0, 0);
  halo.visible = false;

  function sprite(name, gx, gy, scale = 1) {
    const s = new PIXI.Sprite(textures[name] || textures.building);
    const p = project(gx, gy);
    s.anchor.set(ANCHOR_X / CELL_W, ANCHOR_Y / CELL_H);
    s.position.set(p.x, p.y);
    s.scale.set(scale / sheet.sharp);
    return s;
  }
  const quad = (x, y, w, h) => [project(x, y), project(x + w, y), project(x + w, y + h), project(x, y + h)];
  const tiles = (points, color, alpha = 1) =>
    ground.poly(points).fill({ texture: floor, color, alpha, textureSpace: "global" });

  function setModel(model, ruins = []) {
    ground.clear();
    halo.removeFromParent();
    for (const { sprite: s } of sprites) s.destroy();
    sprites = [];
    const e = model.empire, FAR = 260;
    tiles(quad(e.x - FAR, e.y - FAR, e.w + 2 * FAR, FAR - e.y), LAND);
    tiles(quad(e.x - FAR, 0, e.w + 2 * FAR, FAR), SEA);
    tiles(quad(e.x - FAR, model.quay + 4, e.w + 2 * FAR, FAR), DEEP, 0.55);
    tiles(quad(e.x - FAR, -0.45, e.w + 2 * FAR, 0.6), SHORE);
    const standingUp = [];
    const stand = (name, gx, gy, depth, extra = {}) =>
      standingUp.push({ sprite: sprite(name, gx, gy, extra.scale), depth, node: null, alpha: 1, ...extra });

    const paint = (n) => {
      if (n.absent) {
        // Only the plan of what this run will build, or has pulled down.
        if (!n.building) ground.poly(quad(n.x, n.y, n.w, n.h)).stroke({ width: 2, color: 0x8a7750, alpha: 0.5 });
        for (const c of n.children) paint(c);
        return;
      }
      if (n.kind === "city") city(n, stand);
      else if (n.kind === "network") network(n, stand);
      else if (n.kind === "district") {
        const q = quad(n.x + 0.08, n.y + 0.08, n.w - 0.16, n.h - 0.16);
        tiles(q, DISTRICTS[hash32(n.key) % DISTRICTS.length], n.r && n.r.ghost ? 0.45 : 1);
        ground.poly(q).stroke({ width: 3, color: INK, alpha: 0.75 });
        ground.poly(quad(n.x + 0.16, n.y + 0.16, n.w - 0.32, n.h - 0.32)).stroke({ width: 2, color: GOLD });
      } else if (n.kind === "ward") {
        const q = quad(n.x + 0.1, n.y + 0.1, n.w - 0.2, n.h - 0.2);
        tiles(q, GROUND.ward);
        ground.poly(q).stroke({ width: 2, color: 0x8a7750 });
      } else if (n.building) building(n, stand);
      for (const c of n.children) paint(c);
    };
    for (const c of e.children) paint(c);
    for (const r of ruins) stand("ruins", r.spot.x, r.spot.y, r.spot.x + r.spot.y + 0.99);

    standingUp.sort((a, b) => a.depth - b.depth);
    standing.removeChildren();
    for (const x of standingUp) standing.addChild(x.sprite);
    sprites = standingUp;
  }

  function city(n, stand) {
    const q = quad(n.x, n.y, n.w, n.h);
    const banner = tableOf(n.cloud).BANNER;
    tiles(q, GROUND.city);
    ground.poly(q).stroke({ width: 11, color: INK });
    ground.poly(q).stroke({ width: 7, color: banner });
    ground.poly(quad(n.x + 0.18, n.y + 0.18, n.w - 0.36, n.h - 0.36)).stroke({ width: 2.5, color: GOLD });
    for (const [x, y] of [[n.x, n.y + n.h - 1], [n.x + n.w - 1, n.y + n.h - 1], [n.x + n.w - 1, n.y]]) {
      stand("standard", x, y, x + y + 1, { tint: banner });
    }
    // Cypresses on ground nobody stands on. They are garden, not data.
    const near = n.children.filter((c) => !c.zone);
    for (let i = 0, put = 0; i < n.w * 3 && put < n.w; i++) {
      const x = n.x + 0.2 + (hash32(n.key, 90 + 2 * i) / 2 ** 32) * (n.w - 1.4);
      const y = n.y + 0.2 + (hash32(n.key, 91 + 2 * i) / 2 ** 32) * (n.h - 1.4);
      if (near.some((c) => x + 0.9 > c.x - 0.3 && x + 0.1 < c.x + c.w + 0.3 && y + 0.9 > c.y - 0.3 && y + 0.1 < c.y + c.h + 0.3)) continue;
      stand("tree", x, y, x + y + 1);
      put++;
    }
  }

  function network(n, stand) {
    const ghost = n.r && n.r.ghost;
    tiles(quad(n.x, n.y, n.w, n.h), GROUND.network, ghost ? 0.5 : 1);
    const own = { node: n, alpha: ghost ? 0.45 : 1 };
    const gate = Math.floor(n.w / 2);
    for (let i = 0; i < n.w; i++) {
      stand("wallU", n.x + i, n.y, n.x + n.y + i + 0.5, own);
      stand(i === gate ? "gateU" : "wallU", n.x + i, n.y + n.h, n.x + n.y + n.h + i + 0.5, own);
    }
    for (let i = 0; i < n.h; i++) {
      stand("wallV", n.x, n.y + i, n.x + n.y + i + 0.5, own);
      stand("wallV", n.x + n.w, n.y + i, n.x + n.w + n.y + i + 0.5, own);
    }
    for (const [x, y] of [[0, 0], [n.w, 0], [0, n.h], [n.w, n.h]]) {
      stand("tower", n.x + x, n.y + y, n.x + n.y + x + y + 0.01, own);
    }
  }

  function building(n, stand) {
    const { x, y } = n.spot, state = n.status.state;
    if (n.zone === "shore") {
      const q = quad(n.x, -0.3, n.w, n.y + n.h + 0.3);
      tiles(q, GROUND.quay); ground.poly(q).stroke({ width: 2, color: INK });
    } else if (n.zone === "beyond") {
      tiles(quad(n.x, n.y, n.w, n.h), GROUND.ward);
    }
    if (n.children.length) {
      const q = quad(n.x + 0.06, n.y + 0.06, n.w - 0.12, n.h - 0.12);
      tiles(q, GROUND.compound); ground.poly(q).stroke({ width: 2, color: 0x7d3a24 });
    }
    const depth = x + y + 1;
    const own = { node: n, alpha: { planned: 0.5, deleting: 0.6 }[state] || 1 };
    stand(n.kind, x, y, depth, { ...own, tint: { stopped: 0x7d7486, failed: 0xe0b3a8 }[state] });
    if (state === "creating") stand("scaffold", x, y, depth + 0.01, own);
    if (state === "failed") stand("smoke", x, y, depth + 0.01, own);
    if (state === "deleting") stand("ruins", x, y, depth + 0.01, { ...own, scale: 0.7 });
  }

  // look says what is bright: everything, or only what is asked for.
  function look(bright, selected) {
    for (const x of sprites) {
      x.sprite.tint = x.tint === undefined ? 0xffffff : x.tint;
      x.sprite.alpha = x.alpha * (!x.node || !bright || bright(x.node) ? 1 : 0.2);
    }
    halo.removeFromParent();
    halo.visible = Boolean(selected && selected.spot);
    if (halo.visible) {
      const at = sprites.findIndex((x) => x.node === selected);
      const p = project(selected.spot.x, selected.spot.y);
      halo.position.set(p.x, p.y);
      halo.alpha = 0.95;
      standing.addChildAt(halo, Math.max(0, at));
    }
  }

  return {
    setModel, look, canvas: app.canvas,
    renderer: () => (app.renderer.name || "webgl"),
    resize(w, h) { app.renderer.resize(Math.max(1, w), Math.max(1, h)); },
    draw(cam) {
      world.scale.set(cam.scale);
      world.position.set(cam.view.width / 2 - cam.x * cam.scale, cam.view.height / 2 - cam.y * cam.scale);
      app.renderer.render(app.stage);
    },
  };
}
