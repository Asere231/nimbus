// The painter of the 2D map: it paints one square of the city at one scale. It
// is given numbers (flat-pack.js) and knows nothing of resources. Pure but for
// the canvases it is handed, so it runs in a worker, and on the page where
// there are none.
//
// From the ground up: the sea and the hills, pixel by pixel; the paving; the
// ring round each resource; the shadows; and what stands, from the back.

import { cast, extentOf, modelFor, UP } from "./flat-cast.js";
import { ROW, LIT, PALE, MINE, LAMP } from "./flat-pack.js";
import { SIDE, sizeAt } from "./flat-tiles.js";

const css = (n, a = 1, k = 1) => `rgba(${((n >> 16) & 255) * k},${((n >> 8) & 255) * k},${(n & 255) * k},${a})`;
const smooth = (a, b, v) => { const k = Math.min(1, Math.max(0, (v - a) / (b - a))); return k * k * (3 - 2 * k); };
// By night everything is seen through this, but for what gives light itself.
const NIGHT = [0.31, 0.38, 0.6];

// ---- chance, the same every time ----
const DICE = new Float32Array(65536);
for (let i = 0, h = 2166136261; i < DICE.length; i++) { h = Math.imul(h ^ (i & 255), 16777619); h = Math.imul(h ^ (i >> 8), 16777619); h ^= h >>> 13; DICE[i] = (h >>> 0) / 2 ** 32; }
const die = (i, j) => DICE[((j & 255) << 8) | (i & 255)];
function noise(x, y) {
  const i = Math.floor(x), j = Math.floor(y), a = x - i, b = y - j, u = a * a * (3 - 2 * a), v = b * b * (3 - 2 * b), p = die(i, j), q = die(i + 1, j), r = die(i, j + 1), s = die(i + 1, j + 1);
  return p + (q - p) * u + (r - p) * v + (p - q - r + s) * u * v;
}

// ---- the land ----
// readerOf reads its height and how far it is out at sea at any place, from
// the uneven grid the 3D view draws.
function readerOf({ xs, ys, z, sea }) {
  const W = xs.length, table = (list) => { const lo = list[0], n = Math.ceil((list[list.length - 1] - lo) * 2) + 1, at = new Uint16Array(n); for (let k = 0, i = 0; k < n; k++) { while (i < list.length - 2 && list[i + 1] <= lo + k / 2) i++; at[k] = i; } return { lo, at, last: n - 1 }; };
  const X = table(xs), Y = table(ys), find = (T, list, v) => { let i = T.at[Math.max(0, Math.min(T.last, Math.floor((v - T.lo) * 2)))]; while (i < list.length - 2 && list[i + 1] <= v) i++; return i; };
  const spot = { o: 0, u: 0, v: 0 };
  const seek = (x, y) => { const i = find(X, xs, x), j = find(Y, ys, y); spot.o = j * W + i; spot.u = Math.min(1, Math.max(0, (x - xs[i]) / (xs[i + 1] - xs[i]))); spot.v = Math.min(1, Math.max(0, (y - ys[j]) / (ys[j + 1] - ys[j]))); };
  const mix = (g) => { const { o, u, v } = spot, a = g[o], b = g[o + 1], c = g[o + W], d = g[o + W + 1]; return a + (b - a) * u + (c - a) * v + (a - b - c + d) * u * v; };
  return { high: (x, y) => { seek(x, y); return Math.max(0, mix(z)); }, out: (x, y) => { seek(x, y); return mix(sea); } };
}

// groundInto paints the sea and the hills. `step` is how many pixels of the
// square one of the picture's is.
function groundInto(px, n, land, ox, oy, s, step, night) {
  const wide = Math.max(0.16, 1.6 / (s * 90)); // of the edge of the water, in plots
  for (let j = 0, o = 0; j < n; j++) for (let i = 0; i < n; i++, o += 4) {
    const X = ox + ((i + 0.5) * step) / s, Y = oy + ((j + 0.5) * step) / s;
    // A hill is drawn higher up than it stands, so what is seen here stands
    // further down.
    let gx = X / 128 + Y / 64, gy = Y / 64 - X / 128, h = land.high(gx, gy);
    if (h > 0.3) for (let k = 0; k < 4; k++) { const y = Y + h * UP; gx = X / 128 + y / 64; gy = y / 64 - X / 128; h = land.high(gx, gy); }
    const v = land.out(gx, gy) + (noise(gx * 0.9, gy * 0.9) - 0.5) * 0.5 * (h > 0 ? 0 : 1);
    let r, g, b;
    const wet = smooth(-wide, wide, v);
    if (wet > 0) {
      const deep = 1 - Math.exp(-v / 11), wave = (noise(gx * 2.1 + 9, gy * 2.1) - 0.5) * 9 + (noise(gx * 0.35, gy * 0.35) - 0.5) * 12, line = Math.abs(((v + noise(gx * 0.5, gy * 0.5) * 1.6) % 2.6) - 1.3), swell = v < 8 ? (1 - smooth(0.05, 0.05 + wide, line)) * 22 * (1 - v / 8) : 0;
      r = 74 - 52 * deep + wave + swell; g = 166 - 82 * deep + wave + swell; b = 172 - 56 * deep + wave + swell;
      const foam = 1 - smooth(0.12, 0.5 + wide, v); r += (244 - r) * foam * 0.85; g += (240 - g) * foam * 0.85; b += (222 - b) * foam * 0.85;
    }
    if (wet < 1) {
      const slope = Math.max(-30, Math.min(26, (h - land.high(gx + 0.8, gy - 0.15)) * 5.5)), fine = noise(gx / 1.7, gy / 1.7), broad = noise(gx / 12 + 40, gy / 12), top = Math.min(1, h / 90);
      const green = Math.max(0, broad * 0.9 + fine * 0.7 - 0.72) * (1 - top * 0.5), grain = (die(Math.floor(gx * 9), Math.floor(gy * 9)) - 0.5) * 7;
      let R = 214 - 30 * top - 62 * green + slope + grain, G = 190 - 22 * top - 20 * green + slope + grain, B = 128 + 6 * top - 34 * green + slope * 0.9 + grain;
      const sand = smooth(-1.5, -0.5, v) * (1 - smooth(0, 6, h)); R += (238 - R) * sand; G += (217 - G) * sand; B += (164 - B) * sand;
      if (wet > 0) { r = R + (r - R) * wet; g = G + (g - G) * wet; b = B + (b - B) * wet; } else { r = R; g = G; b = B; }
    }
    if (night) { r *= NIGHT[0]; g *= NIGHT[1]; b *= NIGHT[2]; }
    px[o] = r; px[o + 1] = g; px[o + 2] = b; px[o + 3] = 255;
  }
}

// ---- the sheets ----
// Every picture is cast once for each scale and kept on a sheet with others.
// A large one is cut in pieces, of which only those in sight are cast.
const SHEET = 1024, PIECE = 384;
function sheets(surface, most) {
  const pages = [];
  const page = (key) => { const p = { key, ...surface(SHEET, SHEET), x: 0, y: 0, row: 0, used: 0, gone: false }; pages.push(p); if (pages.length > most) { pages.sort((a, b) => a.used - b.used); pages.shift().gone = true; } return p; };
  let clock = 0;
  return {
    touch: (p) => { p.used = ++clock; },
    put(key, w, h, data) {
      let p = pages.find((q) => q.key === key && q.open);
      const room = () => { if (p.x + w > SHEET) { p.x = 0; p.y += p.row; p.row = 0; } return p.y + h <= SHEET; };
      if (!p || !room()) { if (p) p.open = false; p = page(key); p.open = true; }
      const at = { p, x: p.x, y: p.y }; p.x += w; p.row = Math.max(p.row, h); p.used = ++clock;
      p.g.putImageData(new ImageData(data, w, h), at.x, at.y);
      return at;
    },
    size: () => pages.length,
  };
}

const EXACT = /^(wall|outer|tower|bastion|aqueduct|arch|bridge|causeway|mole)/;
// The plasters of the plain houses, so that a street is not all of one colour.
const WASH = [null, [1.04, 1, 0.94], [0.95, 0.93, 0.93], [1.05, 1.03, 1.02], [0.98, 0.95, 0.88]];
const PROP = /^(tree|olive|pine|cypress|stall|goods|cart|bollard|fountain|plinth|lamp|crane|barrel)$/;

// createPainter: surface(w, h) gives { canvas, g }, and `most` is how many
// sheets may be kept.
export function createPainter(surface, most = 40) {
  let city = null, land = null, cells = null, half = null;
  const store = sheets(surface, most), looks = new Map(), CELL = 1024;

  // A new city. Pictures are kept: they are of models and not of places.
  function setCity(next) {
    city = next;
    if (next.land) land = readerOf(next.land);
    const n = city.items.length / ROW, paved = n + city.ends.length; cells = new Map();
    for (let i = 0; i < city.box.length / 4; i++) {
      const [x, y, w, h] = city.box.subarray(i * 4, i * 4 + 4);
      for (let b = Math.floor(y / CELL); b * CELL < y + h; b++) for (let a = Math.floor(x / CELL); a * CELL < x + w; a++) { const k = a * 65536 + b; let c = cells.get(k); if (!c) cells.set(k, (c = { items: [], ground: [], rings: [] })); if (i < n) c.items.push(i); else if (i < paved) c.ground.push(i - n); else c.rings.push(i - paved); }
    }
  }
  function inside(x, y, d) {
    const out = { items: [], ground: [], rings: [] }, n = city.items.length / ROW, paved = n + city.ends.length, had = new Uint8Array(city.box.length / 4), B = city.box;
    for (let b = Math.floor(y / CELL); b * CELL < y + d; b++) for (let a = Math.floor(x / CELL); a * CELL < x + d; a++) {
      const c = cells.get(a * 65536 + b); if (!c) continue;
      for (const [list, to, base] of [[c.items, out.items, 0], [c.ground, out.ground, n], [c.rings, out.rings, paved]]) for (const i of list) { const k = (base + i) * 4; if (had[base + i] || B[k] > x + d || B[k] + B[k + 2] < x || B[k + 1] > y + d || B[k + 1] + B[k + 3] < y) continue; had[base + i] = 1; to.push(i); }
    }
    out.items.sort((p, q) => p - q); out.ground.sort((p, q) => p - q);
    return out;
  }

  // lookOf is the picture of an item at a scale: its extent, and its pieces.
  function lookOf(i, s, night, z) {
    const I = city.items, o = i * ROW, kind = city.kinds[I[o]], roof = city.roofs[I[o + 1]], v = I[o + 2], flag = city.flags[i], pale = flag & PALE, small = s < 0.2;
    // Seen small, nobody can tell a house that is turned a little from one
    // that is not, and there are far fewer pictures to make.
    const turns = I[o + 8] > 2 ? 1024 : EXACT.test(kind) ? 128 : PROP.test(kind) ? (small ? 1 : 8) : small && pale ? 16 : 32, turn = Math.round((Math.atan2(I[o + 7], I[o + 6]) / (2 * Math.PI)) * turns);
    const size = Math.round(Math.log2(I[o + 8]) * 8) / 8, tall = Math.round(I[o + 9] * (small ? 6 : 12)) / (small ? 6 : 12), x = I[o + 3];
    const lit = flag & LIT || (night && !(flag & MINE) && Math.abs(Math.floor(x * 7.13)) % 4 === 0) ? 1 : 0;
    const wash = pale ? Math.abs(Math.floor(x * 3.31 + I[o + 4] * 1.7)) % WASH.length : 0;
    const id = [kind, roof, v, turn, turns, size, tall, wash, lit, night ? 1 : 0, z].join("|");
    let l = looks.get(id);
    if (!l) {
      const k = 2 ** size * s, g = modelFor(kind, roof, v, k > 0.3), a = (turn / turns) * 2 * Math.PI;
      const look = { c: Math.cos(a), s: Math.sin(a), tall, lit, pale: pale ? 0.46 : 0, wash: WASH[wash], night: night ? NIGHT : null, ink: Math.max(0.1, Math.min(1, (k - 0.02) * (pale ? 1.25 : 3.4))) };
      l = { g, look, k, ...extentOf(g, look, k), pieces: new Map(), key: z + "|" + (night ? 1 : 0) };
      if (looks.size > 60000) looks.clear();
      looks.set(id, l);
    }
    return l;
  }
  function piece(l, a, b) {
    const id = a * 64 + b; let p = l.pieces.get(id);
    if (!p || p.at.p.gone) {
      const x = a * PIECE, y = b * PIECE, w = Math.min(PIECE, l.w - x), h = Math.min(PIECE, l.h - y);
      p = { x, y, w, h, at: store.put(l.key, w, h, cast(l.g, l.look, l.k, { x: l.x + x, y: l.y + y, w, h })) };
      l.pieces.set(id, p);
    } else store.touch(p.at.p);
    return p;
  }
  // each goes through the pieces of a picture that lie on the square.
  function each(l, x, y, fn) {
    const X = Math.round(x) + l.x, Y = Math.round(y) + l.y;
    for (let b = Math.max(0, Math.floor(-Y / PIECE)); b * PIECE < l.h && Y + b * PIECE < SIDE; b++) for (let a = Math.max(0, Math.floor(-X / PIECE)); a * PIECE < l.w && X + a * PIECE < SIDE; a++) {
      const p = piece(l, a, b); fn(p.at.p.canvas, p.at.x, p.at.y, p.w, p.h, X + p.x, Y + p.y);
    }
  }

  // The outline of a model lies on the ground as its shadow: over to the right
  // and back, as far as it is high.
  function shadow(g, i, s, x, y, night) {
    const I = city.items, o = i * ROW, m = modelFor(city.kinds[I[o]], city.roofs[I[o + 1]], I[o + 2], false), k = I[o + 8] * s, w = m.reach * 0.72, h = m.top * I[o + 9], c = I[o + 6], q = I[o + 7];
    if (h * k < 0.5) return;
    const dx = h * UP * k * 0.55, dy = -h * UP * k * 0.17, at = (a, b) => { const X = a * c + b * q, Z = b * c - a * q; return [x + ((X - Z) * 64 * k) / 24, y + ((X + Z) * 32 * k) / 24]; };
    const foot = [at(-w, -w), at(w, -w), at(w, w), at(-w, w)], all = [...foot, ...foot.map(([a, b]) => [a + dx * 0.85, b + dy])];
    // The outline round both, by its corners from left to right.
    all.sort((a, b) => a[0] - b[0] || a[1] - b[1]); const turn = (a, b, d) => (b[0] - a[0]) * (d[1] - a[1]) - (b[1] - a[1]) * (d[0] - a[0]), side = (list) => { const out = []; for (const p of list) { while (out.length > 1 && turn(out[out.length - 2], out[out.length - 1], p) <= 0) out.pop(); out.push(p); } out.pop(); return out; };
    const ring = [...side(all), ...side(all.slice().reverse())];
    ring.forEach((p, n) => (n ? g.lineTo(p[0], p[1]) : g.moveTo(p[0], p[1]))); g.closePath();
  }

  const joints = new Map(); // the pattern of the paving, for each scale
  function jointsAt(g, s) {
    if (!joints.has(s)) {
      const w = Math.round(32 * s), h = Math.round(16 * s), t = surface(w, h); t.g.strokeStyle = "rgba(90,60,30,.20)"; t.g.lineWidth = Math.max(0.7, s * 0.7);
      t.g.beginPath(); t.g.moveTo(0, h / 2); t.g.lineTo(w / 2, 0); t.g.lineTo(w, h / 2); t.g.lineTo(w / 2, h); t.g.closePath(); t.g.stroke();
      joints.set(s, g.createPattern(t.canvas, "repeat"));
    }
    return joints.get(s);
  }

  // tile paints a square and gives its canvas.
  function tile({ z, i, j, night }) {
    const s = 2 ** z, d = sizeAt(z), ox = i * d, oy = j * d, { canvas, g } = surface(SIDE, SIDE), has = inside(ox, oy, d), I = city.items, dark = night ? 0.4 : 1;
    // The ground is worked out for every second pixel, and one round the edge,
    // so that two squares meet without a seam.
    const n = SIDE / 2 + 2; half = half || surface(n, n); const image = half.g.createImageData(n, n);
    groundInto(image.data, n, land, ox - 2 / s, oy - 2 / s, s, 2, night); half.g.putImageData(image, 0, 0);
    g.imageSmoothingEnabled = true; g.imageSmoothingQuality = "high"; g.drawImage(half.canvas, 0, 0, n, n, -2, -2, n * 2, n * 2); g.imageSmoothingEnabled = false;
    const X = (x) => (x - ox) * s, Y = (y) => (y - oy) * s;

    // paving
    const P = city.pts, paint = (v, k = 1) => { const m = night ? NIGHT : [1, 1, 1]; return `rgb(${((v >> 16) & 255) * m[0] * k},${((v >> 8) & 255) * m[1] * k},${(v & 255) * m[2] * k})`; };
    let color = -1; g.lineWidth = 0.8;
    for (const e of has.ground) {
      const from = e ? city.ends[e - 1] : 0, to = city.ends[e], c = city.look[e * 2], skirt = city.look[e * 2 + 1] * UP * s;
      if (skirt > 0.6) {
        g.fillStyle = paint(c, 0.62); color = -1;
        for (let k = from; k < to; k += 2) { const m = k + 2 < to ? k + 2 : from, ax = X(P[k]), ay = Y(P[k + 1]), bx = X(P[m]), by = Y(P[m + 1]); g.beginPath(); g.moveTo(ax, ay); g.lineTo(bx, by); g.lineTo(bx, by + skirt); g.lineTo(ax, ay + skirt); g.closePath(); g.fill(); }
      }
      if (c !== color) { color = c; g.fillStyle = g.strokeStyle = paint(c); }
      g.beginPath(); for (let k = from; k < to; k += 2) g.lineTo(X(P[k]), Y(P[k + 1])); g.closePath(); g.fill(); g.stroke();
    }
    if (s >= 0.5 && has.ground.length) {
      g.save(); g.beginPath();
      for (const e of has.ground) { const from = e ? city.ends[e - 1] : 0; for (let k = from; k < city.ends[e]; k += 2) (k === from ? g.moveTo(X(P[k]), Y(P[k + 1])) : g.lineTo(X(P[k]), Y(P[k + 1]))); g.closePath(); }
      g.clip(); const w = Math.round(32 * s), h = Math.round(16 * s); g.translate(-(((ox * s) % w) + w) % w, -(((oy * s) % h) + h) % h); g.fillStyle = jointsAt(g, s); g.fillRect(-w, -h, SIDE + 3 * w, SIDE + 3 * h); g.restore();
    }

    // The ring round a resource, in its cloud's colour: scenery has none.
    for (const k of has.rings) {
      const [a, b, c, full] = city.rings.subarray(k * 4, k * 4 + 4), x = X(a), y = Y(b), R = Math.max(5, 60 * s);
      g.save(); g.translate(x, y); g.scale(1, 0.5);
      const glow = g.createRadialGradient(0, 0, R * 0.5, 0, 0, R * 1.22); glow.addColorStop(0, css(c, 0.5 * full)); glow.addColorStop(0.72, css(c, 0.3 * full)); glow.addColorStop(1, css(c, 0));
      g.fillStyle = glow; g.beginPath(); g.arc(0, 0, R * 1.22, 0, 7); g.fill();
      for (const [w, ink] of [[Math.max(2.4, 7 * s), `rgba(42,11,46,${0.55 * full})`], [Math.max(1.5, 4 * s), css(c, 0.95 * full, night ? 0.85 : 1)]]) { g.lineWidth = w; g.strokeStyle = ink; g.beginPath(); g.arc(0, 0, R, 0, 7); g.stroke(); }
      g.restore();
    }

    // shadows, all in one so that two do not make a darker one
    g.beginPath();
    for (const k of has.items) { const o = k * ROW; if (city.flags[k] & LAMP || I[o + 10] < 0.7) continue; shadow(g, k, s, X(I[o + 3]), Y(I[o + 4] - I[o + 5] * UP), night); }
    g.fillStyle = `rgba(42,11,46,${night ? 0.2 : 0.27})`; g.fill("nonzero");

    // By night a lamp lights the stones at its foot, and a building that works
    // the street before it. Neither is brighter than the lit windows.
    if (night) {
      g.save(); g.globalCompositeOperation = "lighter";
      for (const k of has.items) {
        const f = city.flags[k], lamp = f & LAMP; if (!lamp && !(f & LIT)) continue;
        const o = k * ROW, x = X(I[o + 3]), y = Y(I[o + 4]), R = Math.max(lamp ? 5 : 8, (lamp ? 34 : 84) * s);
        g.save(); g.translate(x, y); g.scale(1, 0.5); const pool = g.createRadialGradient(0, 0, 0, 0, 0, R), a = (lamp ? 0.26 : 0.34) * (s < 0.3 ? 1.35 : 1); pool.addColorStop(0, `rgba(255,178,92,${a})`); pool.addColorStop(0.5, `rgba(255,160,76,${a * 0.45})`); pool.addColorStop(1, "rgba(255,150,60,0)"); g.fillStyle = pool; g.fillRect(-R, -R, 2 * R, 2 * R); g.restore();
      }
      g.restore();
    }

    // What stands. All its pictures are cast before the first is drawn: to
    // write on a sheet between two readings of it copies the whole sheet.
    const list = [];
    for (const k of has.items) {
      const o = k * ROW; if (s < 0.1 && city.flags[k] & LAMP) continue;
      const l = lookOf(k, s, night, z); if (l.w < 5 && l.h < 5) continue;
      each(l, X(I[o + 3]), Y(I[o + 4] - I[o + 5] * UP), (...a) => list.push(a, I[o + 10]));
    }
    for (let k = 0; k < list.length; k += 2) { const [c, a, b, w, h, x, y] = list[k]; g.globalAlpha = list[k + 1]; g.drawImage(c, a, b, w, h, x, y, w, h); }
    g.globalAlpha = 1;
    // From afar a window is less than a pixel: a spark on every fourth house,
    // and on every building that works. A lamp has its flame.
    if (night) {
      g.globalCompositeOperation = "lighter";
      const spark = (x, y, r, a) => { const p = g.createRadialGradient(x, y, 0, x, y, r); p.addColorStop(0, `rgba(255,206,124,${a})`); p.addColorStop(0.35, `rgba(255,170,80,${a * 0.5})`); p.addColorStop(1, "rgba(255,150,60,0)"); g.fillStyle = p; g.fillRect(x - r, y - r, 2 * r, 2 * r); };
      for (const k of has.items) {
        const o = k * ROW, f = city.flags[k], x = X(I[o + 3]), y = Y(I[o + 4] - I[o + 5] * UP);
        if (f & LAMP) spark(x, y - 14 * s, Math.max(4.5, 13 * s), 0.6);
        else if (s < 0.3 && f & LIT) spark(x, y - 16 * s, Math.max(5, 40 * s), EXACT.test(city.kinds[I[o]]) ? 0.24 : 0.55);
        else if (s < 0.8 && f & PALE && Math.abs(Math.floor(I[o + 3] * 7.13)) % 4 === 0) spark(x, y - 12 * s, Math.max(2.6, 12 * s), 0.6);
      }
      g.globalCompositeOperation = "source-over";
    }
    return canvas;
  }
  return { setCity, tile, sheets: store.size, dark: NIGHT };
}
