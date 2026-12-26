// A small mesh maker: boxes, columns, domes, roofs and arches, in metres.
// Pure, so node can check every building without a graphics card.
//
// Each corner carries a colour and a pattern number. The pattern -- brick
// between courses of stone, roof tiles, squared blocks -- is drawn by the
// graphics card from where the point is, so walls have courses close up and
// still cost two triangles.

export const PAT = { plain: 0, brick: 1, tile: 2, ashlar: 3, window: 4, water: 5, gold: 6, plaster: 7, facade: 8 };
// LIMB marks what swings as somebody walks, each kind about its own height in
// metres. The second of a pair swings the other way. It is painted plainly.
export const LIMB = { leg: 20, arm: 22, hoof: 24 }, JOINT = { leg: 0.95, arm: 1.42, hoof: 1.05 };

export const COL = {
  rose: 0xd99a7e, brick: 0xb4573a, stone: 0xe6d9ba, marble: 0xf4ead6, lead: 0x7b93a4, porphyry: 0x6b2a4a, gold: 0xe0ad2f, wood: 0x7a4f2e, dark: 0x3a2433,
  verd: 0x5f8f7a, lit: 0xffcf70, water: 0x4fa3a5, purple: 0x6a2a6a, red: 0xb23a28, blue: 0x2d5f9a, green: 0x3f7d55, cream: 0xf6e6c0, leaf: 0x4f7a3a, cypress: 0x2f5a3a, olive: 0x8a9a5b, trunk: 0x6b4a30, soil: 0xb89255, skin: 0xe2b88c, rope: 0xcdb27a,
};

// sRGB to the linear light the renderer reckons in.
const line = (v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
export const linear = (hex) => [line(((hex >> 16) & 255) / 255), line(((hex >> 8) & 255) / 255), line((hex & 255) / 255)];
export const tone = (hex, k) => { const t = k < 0 ? 0 : 255, a = Math.abs(k); return [16, 8, 0].reduce((n, s) => n | (Math.round(((hex >> s) & 255) + (t - ((hex >> s) & 255)) * a) << s), 0); };

const TAU = Math.PI * 2;

export function mesh(fine = true) {
  const pos = [], nor = [], col = [], pat = [];
  let ox = 0, oy = 0, oz = 0, turned = 0;
  // Every piece can be moved, and turned by quarters, as one.
  const spin = (x, z) => (turned === 0 ? [x, z] : turned === 1 ? [z, -x] : turned === 2 ? [-x, -z] : [-z, x]);
  const put = (p, n, c, k) => { const [x, z] = spin(p[0], p[2]), [a, b] = spin(n[0], n[2]); pos.push(x + ox, p[1] + oy, z + oz); nor.push(a, n[1], b); col.push(c[0], c[1], c[2]); pat.push(k); };
  // A triangle is wound so that it faces the way its corners' normals do.
  const tri = (a, b, c, na, nb, nc, hex, k) => {
    const u = [b[0] - a[0], b[1] - a[1], b[2] - a[2]], v = [c[0] - a[0], c[1] - a[1], c[2] - a[2]];
    const g = [u[1] * v[2] - u[2] * v[1], u[2] * v[0] - u[0] * v[2], u[0] * v[1] - u[1] * v[0]];
    if (Math.hypot(...g) < 1e-7) return;
    const l = linear(hex), out = g[0] * (na[0] + nb[0] + nc[0]) + g[1] * (na[1] + nb[1] + nc[1]) + g[2] * (na[2] + nb[2] + nc[2]) >= 0;
    put(a, na, l, k); if (out) { put(b, nb, l, k); put(c, nc, l, k); } else { put(c, nc, l, k); put(b, nb, l, k); }
  };
  const quad = (a, b, c, d, n, hex, k = 0) => { tri(a, b, c, n, n, n, hex, k); tri(a, c, d, n, n, n, hex, k); };
  const unit = (v) => { const n = Math.hypot(...v) || 1; return [v[0] / n, v[1] / n, v[2] / n]; };

  const m = {
    fine,
    // at moves everything made inside fn.
    at(x, y, z, turn, fn) { const s = [ox, oy, oz, turned], [a, b] = spin(x, z); ox += a; oy += y; oz += b; turned = (turned + turn) % 4; fn(); [ox, oy, oz, turned] = s; return m; },
    quad, tri,
    // walls are the four sides of a box, for what has a roof on it and is seen
    // from far; `but` leaves out the side that stands against another.
    walls(x, y, z, w, h, d, hex, k = 0, but = 0) {
      const a = x - w / 2, b = x + w / 2, c = z - d / 2, e = z + d / 2, t = y + h;
      quad([a, y, e], [b, y, e], [b, t, e], [a, t, e], [0, 0, 1], hex, k); quad([a, y, c], [b, y, c], [b, t, c], [a, t, c], [0, 0, -1], hex, k);
      if (but !== 1) quad([b, y, c], [b, y, e], [b, t, e], [b, t, c], [1, 0, 0], hex, k); if (but !== -1) quad([a, y, c], [a, y, e], [a, t, e], [a, t, c], [-1, 0, 0], hex, k);
    },
    box(x, y, z, w, h, d, hex, k = 0, top = hex, kt = 0) {
      const a = x - w / 2, b = x + w / 2, c = z - d / 2, e = z + d / 2, t = y + h;
      quad([a, y, e], [b, y, e], [b, t, e], [a, t, e], [0, 0, 1], hex, k); quad([a, y, c], [b, y, c], [b, t, c], [a, t, c], [0, 0, -1], hex, k);
      quad([b, y, c], [b, y, e], [b, t, e], [b, t, c], [1, 0, 0], hex, k); quad([a, y, c], [a, y, e], [a, t, e], [a, t, c], [-1, 0, 0], hex, k);
      quad([a, t, c], [b, t, c], [b, t, e], [a, t, e], [0, 1, 0], top, kt);
      return m;
    },
    // A round wall from angle a0 to a1, 0 along x and a quarter along z.
    cyl(x, y, z, r, h, hex, { r2 = r, n = 14, a0 = 0, a1 = TAU, k = 0, cap = true, top = hex, kt = 0 } = {}) {
      const s = Math.max(3, Math.round((fine ? n : Math.min(n, 7)) * (a1 - a0) / TAU + 0.49)), lean = (r - r2) / (h || 1);
      for (let i = 0; i < s; i++) {
        const p = a0 + ((a1 - a0) * i) / s, q = a0 + ((a1 - a0) * (i + 1)) / s, cp = Math.cos(p), sp = Math.sin(p), cq = Math.cos(q), sq = Math.sin(q);
        const np = unit([cp, lean, sp]), nq = unit([cq, lean, sq]);
        const A = [x + cp * r, y, z + sp * r], B = [x + cq * r, y, z + sq * r], C = [x + cq * r2, y + h, z + sq * r2], D = [x + cp * r2, y + h, z + sp * r2];
        tri(A, B, C, np, nq, nq, hex, k); tri(A, C, D, np, nq, np, hex, k);
        if (cap && r2 > 0.01) tri([x, y + h, z], D, C, [0, 1, 0], [0, 1, 0], [0, 1, 0], top, kt);
      }
      return m;
    },
    dome(x, y, z, r, h, hex, { n = 20, rings = 5, a0 = 0, a1 = TAU, k = 0, ribs = true } = {}) {
      const s = Math.max(3, Math.round((fine ? n : Math.min(n, 8)) * (a1 - a0) / TAU + 0.49)), e = fine ? rings : 2;
      const P = (a, b) => [x + Math.cos(a) * Math.cos(b) * r, y + Math.sin(b) * h, z + Math.sin(a) * Math.cos(b) * r];
      const N = (a, b) => unit([Math.cos(a) * Math.cos(b) / r, Math.sin(b) / h, Math.sin(a) * Math.cos(b) / r]);
      for (let i = 0; i < s; i++) for (let j = 0; j < e; j++) {
        const p = a0 + ((a1 - a0) * i) / s, q = a0 + ((a1 - a0) * (i + 1)) / s, u = (Math.PI / 2) * (j / e), v = (Math.PI / 2) * ((j + 1) / e);
        // Sheets of lead, every other one a little darker.
        const c = ribs && i % 2 ? tone(hex, -0.07) : hex;
        tri(P(p, u), P(q, u), P(q, v), N(p, u), N(q, u), N(q, v), c, k); tri(P(p, u), P(q, v), P(p, v), N(p, u), N(q, v), N(p, v), c, k);
      }
      return m;
    },
    // A ridge roof. The ridge runs along x, or along z with turn.
    gable(x, y, z, w, h, d, hex, along = "x", wall = COL.rose) {
      const f = (px, pz, py) => (along === "x" ? [x + px, y + py, z + pz] : [x + pz, y + py, z + px]), g = (a, b, c) => (along === "x" ? [a, b, c] : [c, b, a]);
      const L = (along === "x" ? w : d) / 2, S = (along === "x" ? d : w) / 2, n = Math.hypot(h, S);
      quad(f(-L, S, 0), f(L, S, 0), f(L, 0, h), f(-L, 0, h), g(0, S / n, h / n), hex, PAT.tile); quad(f(-L, -S, 0), f(L, -S, 0), f(L, 0, h), f(-L, 0, h), g(0, S / n, -h / n), hex, PAT.tile);
      const i = L - 0.7;
      for (const s of [-1, 1]) tri(f(s * i, -S + 0.6, 0), f(s * i, S - 0.6, 0), f(s * i, 0, h - 0.4), g(s, 0, 0), g(s, 0, 0), g(s, 0, 0), wall, PAT.brick);
      return m;
    },
    hip(x, y, z, w, h, d, hex) {
      const a = [x - w / 2, y, z - d / 2], b = [x + w / 2, y, z - d / 2], c = [x + w / 2, y, z + d / 2], e = [x - w / 2, y, z + d / 2], long = Math.max(0, Math.abs(w - d) / 2), t = w >= d ? [[x - long, y + h, z], [x + long, y + h, z]] : [[x, y + h, z - long], [x, y + h, z + long]];
      const S = Math.min(w, d) / 2, n = Math.hypot(h, S), up = S / n, out = h / n;
      if (w >= d) { quad(e, c, t[1], t[0], [0, up, out], hex, PAT.tile); quad(a, b, t[1], t[0], [0, up, -out], hex, PAT.tile); tri(b, c, t[1], [out, up, 0], [out, up, 0], [out, up, 0], hex, PAT.tile); tri(a, e, t[0], [-out, up, 0], [-out, up, 0], [-out, up, 0], hex, PAT.tile); }
      else { quad(b, c, t[1], t[0], [out, up, 0], hex, PAT.tile); quad(a, e, t[1], t[0], [-out, up, 0], hex, PAT.tile); tri(e, c, t[1], [0, up, out], [0, up, out], [0, up, out], hex, PAT.tile); tri(a, b, t[0], [0, up, -out], [0, up, -out], [0, up, -out], hex, PAT.tile); }
      return m;
    },
    // A barrel vault lying along x, or along z.
    vault(x, y, z, w, h, d, hex, along = "x", wall = COL.rose) {
      const s = fine ? 10 : 4, L = (along === "x" ? w : d) / 2, S = (along === "x" ? d : w) / 2, f = (px, pz, py) => (along === "x" ? [x + px, y + py, z + pz] : [x + pz, y + py, z + px]), g = (a, b, c) => (along === "x" ? [a, b, c] : [c, b, a]);
      for (let i = 0; i < s; i++) {
        const p = (Math.PI * i) / s, q = (Math.PI * (i + 1)) / s, a = [Math.cos(p) * S, Math.sin(p) * h], b = [Math.cos(q) * S, Math.sin(q) * h], na = unit(g(0, Math.sin(p) / h, Math.cos(p) / S)), nb = unit(g(0, Math.sin(q) / h, Math.cos(q) / S));
        tri(f(-L, a[0], a[1]), f(L, a[0], a[1]), f(L, b[0], b[1]), na, na, nb, hex, PAT.plain); tri(f(-L, a[0], a[1]), f(L, b[0], b[1]), f(-L, b[0], b[1]), na, nb, nb, hex, PAT.plain);
        for (const e of [-1, 1]) tri(f(e * L, 0, 0), f(e * L, a[0], a[1]), f(e * L, b[0], b[1]), g(e, 0, 0), g(e, 0, 0), g(e, 0, 0), wall, PAT.brick);
      }
      return m;
    },
    // An arched panel set on a wall: a window, a door, a niche. face 0 looks
    // along z, 1 along x, 2 and 3 the other ways.
    win(x, y, z, face, w, h, hex = COL.lit, k = PAT.window, off = 0.09) {
      if (!fine) return m;
      const n = [[0, 0, 1], [1, 0, 0], [0, 0, -1], [-1, 0, 0]][face], P = (a, b) => (face % 2 ? [x + n[0] * off, y + b, z + a] : [x + a, y + b, z + n[2] * off]);
      const s = h - w / 2, N = 4;
      quad(P(-w / 2, 0), P(w / 2, 0), P(w / 2, s), P(-w / 2, s), n, hex, k);
      for (let i = 0; i < N; i++) { const p = (Math.PI * i) / N, q = (Math.PI * (i + 1)) / N; tri(P(0, s), P(Math.cos(p) * w / 2, s + Math.sin(p) * w / 2), P(Math.cos(q) * w / 2, s + Math.sin(q) * w / 2), n, n, n, hex, k); }
      return m;
    },
    // A row of windows centred on a point of a wall.
    row(x, y, z, face, many, gap, w, h, hex, k) { for (let i = 0; i < many; i++) { const o = (i - (many - 1) / 2) * gap; m.win(face % 2 ? x : x + o, y, face % 2 ? z + o : z, face, w, h, hex, k); } return m; },
    // A wall with an open archway through it. It runs along x.
    arch(x, y, z, w, h, d, ow, oh, hex, k = PAT.ashlar) {
      const side = (w - ow) / 2;
      m.box(x - ow / 2 - side / 2, y, z, side, h, d, hex, k); m.box(x + ow / 2 + side / 2, y, z, side, h, d, hex, k);
      const s = fine ? 8 : 3, r = ow / 2, spring = oh - r;
      for (let i = 0; i < s; i++) {
        const p = (Math.PI * i) / s, q = (Math.PI * (i + 1)) / s, a = [Math.cos(p) * r, spring + Math.sin(p) * r], b = [Math.cos(q) * r, spring + Math.sin(q) * r];
        for (const e of [-1, 1]) quad([x + a[0], y + a[1], z + e * d / 2], [x + b[0], y + b[1], z + e * d / 2], [x + b[0], y + h, z + e * d / 2], [x + a[0], y + h, z + e * d / 2], [0, 0, e], hex, k);
        const mid = (p + q) / 2, n = [-Math.cos(mid), -Math.sin(mid), 0];
        quad([x + a[0], y + a[1], z - d / 2], [x + a[0], y + a[1], z + d / 2], [x + b[0], y + b[1], z + d / 2], [x + b[0], y + b[1], z - d / 2], n, tone(hex, -0.25), k);
      }
      quad([x - ow / 2, y + h, z - d / 2], [x + ow / 2, y + h, z - d / 2], [x + ow / 2, y + h, z + d / 2], [x - ow / 2, y + h, z + d / 2], [0, 1, 0], hex, 0);
      return m;
    },
    col(x, y, z, h, r = 0.42, hex = COL.marble) {
      if (!fine) return m;
      m.box(x, y, z, r * 2.8, 0.35, r * 2.8, hex); m.cyl(x, y + 0.35, z, r, h - 1, hex, { r2: r * 0.86, n: 7, cap: false }); m.box(x, y + h - 0.65, z, r * 2.8, 0.65, r * 2.8, COL.gold, PAT.gold);
      return m;
    },
    // A standing cross, or one on a wall when it has a face.
    cross(x, y, z, s = 1, hex = COL.gold) { if (!fine && s < 1.6) return m; m.box(x, y, z, 0.28 * s, 2.4 * s, 0.28 * s, hex, PAT.gold); m.box(x, y + 1.35 * s, z, 1.4 * s, 0.28 * s, 0.28 * s, hex, PAT.gold); return m; },
    sign(x, y, z, face, s = 1) { if (!fine) return m; const n = [[0, 1], [1, 0], [0, -1], [-1, 0]][face], X = x + n[0] * 0.12, Z = z + n[1] * 0.12, a = face % 2 ? [0.2, 1.3 * s] : [1.3 * s, 0.2], b = face % 2 ? [0.2, 0.3 * s] : [0.3 * s, 0.2]; m.box(X, y, Z, b[0], 2 * s, b[1], COL.gold, PAT.gold); m.box(X, y + 1.15 * s, Z, a[0], 0.3 * s, a[1], COL.gold, PAT.gold); return m; },
    done() {
      let top = 0, reach = 0;
      for (let i = 0; i < pos.length; i += 3) { top = Math.max(top, pos[i + 1]); reach = Math.max(reach, Math.abs(pos[i]), Math.abs(pos[i + 2])); }
      return { position: new Float32Array(pos), normal: new Float32Array(nor), color: new Float32Array(col), pat: new Float32Array(pat), triangles: pos.length / 9, top, reach };
    },
  };
  return m;
}
