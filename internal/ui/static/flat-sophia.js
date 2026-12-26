// Hagia Sophia, the landmark of the capital. It stands for the subscription
// itself -- the city it is in -- and for no other resource.
//
// It is the church of the Christian empire: a gold cross on the dome, crosses
// over the doors, the Mother of God in the apse, and nothing of what was added
// after 1453. The church points east, which on this map is down and to the
// right: the apse faces the viewer's right, the long south side with its two
// great buttresses faces left, and the atrium lies behind on the left.
//
// The parts, from the plan: an atrium with a fountain; a double narthex; a
// square of four piers with the dome on pendentives over it; a half dome east
// and one west as wide as the dome, each opening into two smaller ones, the
// exedrae; and at the very end the apse.

export const SOPHIA = { w: 5, h: 4, cellW: 632, cellH: 440, ax: 286, ay: 134 };

const INK = "#2a0b2e", GOLD = "#d9a521", GLOW = "#ffd76a", LEAD = "#7b93a4";
const ROSE = "#dfa58c", BRICK = "#b4573a", STONE = "#eadfc4", MARBLE = "#f4ead6", VERD = "#5f8f7a", PORPHYRY = "#6b2a4a";

const tone = (hex, k) => {
  const n = parseInt(hex.slice(1), 16), t = k < 0 ? 0 : 255, a = Math.abs(k);
  return "rgb(" + [n >> 16, (n >> 8) & 255, n & 255].map((c) => Math.round(c + (t - c) * a)).join(",") + ")";
};

export function paintSophia(p, { glow = false } = {}) {
  const g = p.g, lamps = [];
  let apseLamp = null;
  const poly = (pts, fill, line = 1) => {
    g.beginPath(); pts.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y))); g.closePath();
    g.fillStyle = fill; g.fill();
    if (line) { g.strokeStyle = INK; g.lineWidth = line; g.lineJoin = "round"; g.stroke(); }
  };
  const P = p.P;
  const box = (u0, v0, u1, v1, z0, z1, col, top = tone(col, 0.25)) => {
    poly([P(u0, v1, z0), P(u1, v1, z0), P(u1, v1, z1), P(u0, v1, z1)], col, 1.3);
    poly([P(u1, v0, z0), P(u1, v1, z0), P(u1, v1, z1), P(u1, v0, z1)], tone(col, -0.26), 1.3);
    poly([P(u0, v0, z1), P(u1, v0, z1), P(u1, v1, z1), P(u0, v1, z1)], top, 1.3);
  };
  // Courses of brick between courses of stone, on both faces.
  const bands = (u0, v0, u1, v1, z0, z1, step = 9) => {
    for (let z = z0 + 4; z < z1 - 2; z += step) {
      poly([P(u0, v1, z), P(u1, v1, z), P(u1, v1, z + 2.6), P(u0, v1, z + 2.6)], BRICK, 0);
      poly([P(u1, v0, z), P(u1, v1, z), P(u1, v1, z + 2.6), P(u1, v0, z + 2.6)], tone(BRICK, -0.26), 0);
    }
  };
  // An arched opening in the face v = at ("L") or u = at ("R").
  const arch = (side, at, along, z, w, h, col, line = 1, lamp = 0) => {
    const k = w / 128, pts = [], Q = (a, y) => (side === "L" ? P(along + a, at, y) : P(at, along - a, y));
    pts.push(Q(-k, z), Q(-k, z + h - w / 2));
    for (let i = 1; i < 8; i++) { const t = Math.PI * (1 - i / 8); pts.push(Q(Math.cos(t) * k, z + h - w / 2 + Math.sin(t) * w / 2)); }
    pts.push(Q(k, z + h - w / 2), Q(k, z));
    poly(pts, col, line);
    if (lamp) lamps.push([...Q(0, z + h / 2), lamp]);
  };
  // A gilded cross on a wall.
  const cross = (side, at, along, z, s) => {
    const Q = (a, y) => (side === "L" ? P(along + a, at, y) : P(at, along - a, y));
    for (const [w, col] of [[4.6 * s, INK], [2.4 * s, "#f5d77a"]]) { g.strokeStyle = col; g.lineWidth = w; g.beginPath(); g.moveTo(...Q(0, z)); g.lineTo(...Q(0, z + 13 * s)); g.moveTo(...Q(-0.06 * s, z + 9 * s)); g.lineTo(...Q(0.06 * s, z + 9 * s)); g.stroke(); }
  };
  // A piece of a round wall, and a piece of a dome, both from angle a0 to a1
  // where 0 looks along u. Only what faces the viewer is drawn.
  const seen = (a) => Math.cos(a) + Math.sin(a) > -0.05;
  const light = (a, up) => -0.02 + 0.2 * Math.sin(a) - 0.2 * Math.cos(a) + 0.22 * up;
  const at = (c, r, a, z) => P(c[0] + Math.cos(a) * r, c[1] + Math.sin(a) * r, z);
  const round = (c, r, z0, z1, a0, a1, col, { n = 0, h = 0, w = 0.5, band = true, lamp = 0 } = {}) => {
    const m = 28, da = (a1 - a0) / m;
    for (let i = 0; i < m; i++) { const a = a0 + i * da; if (seen(a + da / 2)) poly([at(c, r, a, z0), at(c, r, a + da, z0), at(c, r, a + da, z1), at(c, r, a, z1)], tone(col, light(a + da / 2, 0)), 0); }
    const ring = (z, width, color) => { g.beginPath(); let on = false; for (let i = 0; i <= 60; i++) { const a = a0 + ((a1 - a0) * i) / 60; if (!seen(a)) { on = false; continue; } const [x, y] = at(c, r, a, z); if (on) g.lineTo(x, y); else g.moveTo(x, y); on = true; } g.strokeStyle = color; g.lineWidth = width; g.stroke(); };
    if (band) for (let z = z0 + 5; z < z1 - 3; z += 9) ring(z, 2.4, BRICK);
    ring(z0, 1.3, INK); ring(z1, 1.6, INK);
    for (const a of [a0, a1]) if (seen(a) && a1 - a0 < 6) { const s = at(c, r, a, z0), t = at(c, r, a, z1); g.beginPath(); g.moveTo(...s); g.lineTo(...t); g.stroke(); }
    // Arched windows round it, each as wide as its angle lets it look.
    for (let i = 0; i < n; i++) {
      const a = a0 + ((a1 - a0) * (i + 0.5)) / n, half = ((a1 - a0) / n) * w * 0.5;
      if (!seen(a) || !seen(a - half) || !seen(a + half)) continue;
      const zz = z0 + (z1 - z0 - h) / 2, pts = [at(c, r, a - half, zz), at(c, r, a - half, zz + h * 0.75), at(c, r, a - half * 0.5, zz + h * 0.95), at(c, r, a, zz + h), at(c, r, a + half * 0.5, zz + h * 0.95), at(c, r, a + half, zz + h * 0.75), at(c, r, a + half, zz)];
      poly(pts, GLOW, 0.9);
      lamps.push([...at(c, r, a, zz + h / 2), lamp || h * 0.9]);
    }
  };
  const shell = (c, r, z0, h, a0, a1, col, ribs) => {
    const E = 9, facets = [];
    const pt = (a, e) => at(c, r * Math.cos(e), a, z0 + h * Math.sin(e));
    for (let i = 0; i < ribs * 2; i++) for (let j = 0; j < E; j++) {
      const a = a0 + ((a1 - a0) * i) / (ribs * 2), b = a0 + ((a1 - a0) * (i + 1)) / (ribs * 2), e = (Math.PI / 2) * (j / E), f = (Math.PI / 2) * ((j + 1) / E);
      const am = (a + b) / 2, em = (e + f) / 2;
      const flat = (h / (r * 78)) || 1;
      if (Math.cos(em) * (Math.cos(am) + Math.sin(am)) * 0.612 * flat + Math.sin(em) * 0.5 < -0.02) continue;
      facets.push([[pt(a, e), pt(b, e), pt(b, f), pt(a, f)], tone(col, light(am, 0) * Math.cos(em) + 0.2 * Math.sin(em))]);
    }
    g.lineJoin = "round"; g.strokeStyle = INK; g.lineWidth = 3;
    for (const [q] of facets) { g.beginPath(); q.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y))); g.closePath(); g.stroke(); }
    for (const [q, fill] of facets) { g.beginPath(); q.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y))); g.closePath(); g.fillStyle = fill; g.fill(); g.strokeStyle = fill; g.lineWidth = 0.7; g.stroke(); }
    // Seams of the lead sheets.
    g.strokeStyle = "rgba(42,11,46,.42)"; g.lineWidth = 0.9;
    for (let i = 0; i <= ribs; i++) { const a = a0 + ((a1 - a0) * i) / ribs; if (Math.cos(a) + Math.sin(a) < -0.35) continue; g.beginPath(); for (let j = 0; j <= 10; j++) { const [x, y] = pt(a, (Math.PI / 2) * (j / 10)); if (j) g.lineTo(x, y); else g.moveTo(x, y); } g.stroke(); }
  };
  const lean = (u0, v0, u1, v1, zl, zh, dir) => { // a tiled roof sloping to one side
    const z = dir === "v" ? [zh, zh, zl, zl] : [zh, zl, zl, zh];
    poly([P(u0, v0, z[0]), P(u1, v0, z[1]), P(u1, v1, z[2]), P(u0, v1, z[3])], tone(LEAD, 0.12), 1.2);
  };
  const post = (u, v, z0, z1, col = MARBLE) => { const [x, y] = P(u, v, z0), [, t] = P(u, v, z1); g.fillStyle = INK; g.fillRect(x - 3, t, 6, y - t); g.fillStyle = col; g.fillRect(x - 2, t, 4, y - t); g.fillStyle = GOLD; g.fillRect(x - 3.2, t, 6.4, 3); };

  // ---- the ground, and the atrium behind ----
  poly([P(0, 0), P(5, 0), P(5, 4), P(0, 4)], "#e9dcc0", 1.6);
  { g.strokeStyle = "rgba(42,11,46,.16)"; g.lineWidth = 1; for (let i = 1; i < 10; i++) { for (const [a, b] of [[P(i / 2, 0), P(i / 2, 4)], [P(0, i / 2 > 4 ? 4 : i / 2), P(5, i / 2 > 4 ? 4 : i / 2)]]) { g.beginPath(); g.moveTo(...a); g.lineTo(...b); g.stroke(); } } }
  box(0.02, 0.42, 1.12, 0.5, 0, 24, STONE); box(0.02, 0.5, 0.1, 3.5, 0, 24, STONE);
  lean(0.02, 0.42, 1.12, 0.74, 21, 28, "v"); lean(0.02, 0.5, 0.34, 3.5, 21, 28, "u");
  for (const u of [0.34, 0.6, 0.86]) post(u, 0.74, 0, 21); for (let v = 1; v < 3.3; v += 0.36) post(0.34, v, 0, 21);
  { const [x, y] = P(0.72, 2); for (const [r, z, c] of [[19, 0, STONE], [16, 5, "#4fa3a5"]]) { g.beginPath(); g.ellipse(x, y - z, r, r / 2, 0, 0, 7); g.fillStyle = c; g.fill(); g.strokeStyle = INK; g.lineWidth = 1.2; g.stroke(); } g.fillStyle = GOLD; g.beginPath(); g.ellipse(x, y - 17, 4, 7, 0, 0, 7); g.fill(); g.stroke(); }
  // ---- the double narthex ----
  box(1.12, 0.4, 1.4, 3.6, 0, 34, ROSE); bands(1.12, 0.4, 1.4, 3.6, 0, 34);
  box(1.4, 0.4, 1.78, 3.6, 0, 58, ROSE); bands(1.4, 0.4, 1.78, 3.6, 0, 58);
  lean(1.36, 0.36, 1.82, 3.64, 58, 66, "v");
  arch("L", 3.6, 1.26, 0, 13, 23, PORPHYRY); arch("L", 3.6, 1.59, 0, 17, 30, GOLD); arch("L", 3.6, 1.59, 0, 12, 25, PORPHYRY); cross("L", 3.6, 1.59, 36, 1.2);
  // The atrium's near side, in front of its court.
  box(0.02, 3.5, 1.12, 3.58, 0, 24, STONE); for (const a of [0.2, 0.44, 0.68, 0.92]) arch("L", 3.58, a, 0, 11, 18, "#51404a"); lean(0.02, 3.28, 1.12, 3.62, 24, 28, "v");

  // ---- the body: aisles below, galleries above ----
  const u0 = 1.78, u1 = 4.24, lo = 72;
  // Back buttresses rise behind it.
  for (const u of [2.18, 3.52]) box(u, 0.42, u + 0.32, 1.2, 0, 122, ROSE, tone(LEAD, 0.1));
  box(u0, 0.4, u1, 3.6, 0, lo, ROSE, tone(LEAD, 0.16)); bands(u0, 0.4, u1, 3.6, 0, lo);
  // A foot of marble slabs, cut so that the veins mirror one another.
  for (let i = 0; i < 12; i++) { const a = u0 + ((u1 - u0) * i) / 12, b = u0 + ((u1 - u0) * (i + 1)) / 12, c = [MARBLE, VERD, MARBLE, "#d9c7cf"][i % 4]; poly([P(a, 3.6, 0), P(b, 3.6, 0), P(b, 3.6, 13), P(a, 3.6, 13)], c, 0.8); }
  for (let i = 0; i < 14; i++) { const a = 0.4 + (3.2 * i) / 14, b = 0.4 + (3.2 * (i + 1)) / 14; poly([P(u1, a, 0), P(u1, b, 0), P(u1, b, 13), P(u1, a, 13)], tone([MARBLE, VERD, MARBLE, "#d9c7cf"][i % 4], -0.22), 0.8); }
  for (const a of [1.96, 2.74, 2.96, 3.18, 3.98]) { arch("L", 3.6, a, 17, 11, 21, GLOW, 1, 13); arch("L", 3.6, a, 46, 11, 18, GLOW, 1, 13); }
  for (const v of [0.72, 1.04, 2.96, 3.28]) { arch("R", u1, v, 17, 10, 21, GLOW, 1, 12); arch("R", u1, v, 46, 10, 18, GLOW, 1, 12); }

  // ---- the square of the four piers, with the west half dome behind it ----
  const c = [2.96, 2], top = 128;
  round([2.2, 2], 0.74, lo, 98, Math.PI / 2, (3 * Math.PI) / 2, ROSE); shell([2.2, 2], 0.76, 98, 38, Math.PI / 2, (3 * Math.PI) / 2, LEAD, 9);
  box(2.16, 1.2, 3.76, 2.8, lo, top, ROSE, tone(LEAD, 0.2)); bands(2.16, 1.2, 3.76, 2.8, lo, top);
  // The south wall under its great arch: two rows of windows.
  arch("L", 2.8, 2.96, lo, 88, 54, tone(ROSE, -0.12), 2.2); arch("L", 2.8, 2.96, lo, 80, 49, tone(ROSE, 0.18), 1.2);
  for (let i = 0; i < 7; i++) arch("L", 2.8, 2.96 + (i - 3) * 0.155, lo + 5, 6.4, 14, GLOW, 0.9, 9);
  for (let i = 0; i < 5; i++) arch("L", 2.8, 2.96 + (i - 2) * 0.155, lo + 25, 6.4, 14, GLOW, 0.9, 9);
  // The two great buttresses of the south side, stepped, capped with lead.
  for (const u of [2.02, 3.56]) {
    box(u, 2.8, u + 0.34, 3.3, lo - 1, 112, ROSE, tone(LEAD, 0.1)); bands(u, 2.8, u + 0.34, 3.3, lo, 112); cross("L", 3.3, u + 0.17, 98, 1);
    box(u, 3.3, u + 0.34, 3.6, lo - 1, 92, ROSE, tone(LEAD, 0.1)); bands(u, 3.3, u + 0.34, 3.6, lo, 92);
    box(u - 0.02, 3.6, u + 0.36, 3.94, 0, 84, ROSE, tone(LEAD, 0.1)); bands(u - 0.02, 3.6, u + 0.36, 3.94, 0, 84); arch("L", 3.94, u + 0.17, 0, 12, 24, "#51404a"); arch("L", 3.94, u + 0.17, 52, 7, 14, GLOW, 1, 8); cross("L", 3.94, u + 0.17, 32, 1.3);
  }
  // ---- the east end: half dome, two exedrae, apse ----
  round([3.74, 2], 0.74, lo, 98, -Math.PI / 2, Math.PI / 2, ROSE, { n: 9, h: 15, lamp: 11 }); shell([3.74, 2], 0.76, 98, 38, -Math.PI / 2, Math.PI / 2, LEAD, 9);
  for (const v of [1.36, 2.64]) { round([4.12, v], 0.36, lo - 6, 82, -Math.PI / 2, Math.PI / 2, ROSE, { n: 5, h: 9, lamp: 7, band: false }); shell([4.12, v], 0.38, 82, 21, -Math.PI / 2, Math.PI / 2, LEAD, 5); }
  round([4.22, 2], 0.42, 0, 66, -Math.PI / 2, Math.PI / 2, ROSE, { band: true });
  shell([4.22, 2], 0.45, 66, 25, -Math.PI / 2, Math.PI / 2, LEAD, 6);
  apse();

  // ---- the dome: forty windows, a rib between each two ----
  round(c, 0.86, top, top + 5, 0, Math.PI * 2, STONE, { band: false });
  round(c, 0.8, top + 5, top + 24, 0, Math.PI * 2, STONE, { n: 40, h: 15, w: 0.52, band: false, lamp: 11 });
  for (let i = 0; i < 40; i++) { const a = (i / 40) * Math.PI * 2; if (!seen(a)) continue; const s = at(c, 0.86, a, top + 5), t = at(c, 0.8, a, top + 25); g.beginPath(); g.moveTo(...s); g.lineTo(...t); g.strokeStyle = INK; g.lineWidth = 3; g.stroke(); g.strokeStyle = tone(LEAD, 0.2); g.lineWidth = 1.6; g.stroke(); }
  shell(c, 0.82, top + 24, 43, 0, Math.PI * 2, LEAD, 20);
  {
    const [x, y] = P(c[0], c[1], top + 67);
    g.beginPath(); g.arc(x, y - 3, 4.4, 0, 7); g.fillStyle = GOLD; g.fill(); g.strokeStyle = INK; g.lineWidth = 1.4; g.stroke();
    for (const [w, col] of [[6.4, INK], [3.4, "#f5d77a"]]) { g.strokeStyle = col; g.lineWidth = w; g.lineCap = "square"; g.beginPath(); g.moveTo(x, y - 8); g.lineTo(x, y - 30); g.moveTo(x - 7.5, y - 22); g.lineTo(x + 7.5, y - 22); g.stroke(); }
    g.lineCap = "butt";
  }

  // The mosaic of the Mother of God shines out through the apse. In the real
  // church she is on the inside of its half dome; here the wall is opened so
  // that she can be seen.
  function apse() {
    const wide = 0.62, cc = [4.22, 2], r = 0.43, a = Math.PI / 5.2;
    const pts = [at(cc, r, a - wide, 14)]; for (let i = 0; i <= 12; i++) { const k = i / 12; pts.push(at(cc, r, a - wide + 2 * wide * k, 38 + Math.sin(k * Math.PI) * 20)); } pts.push(at(cc, r, a + wide, 14));
    poly(pts, GOLD, 1.8);
    const [x, y] = at(cc, r, a, 15);
    apseLamp = [x, y - 20, 46];
    for (const s of [-1, 1]) { const q = s < 0 ? a - wide - 0.28 : a + wide + 0.28; if (seen(q)) { const b = [at(cc, r, q - 0.12, 20), at(cc, r, q - 0.12, 38), at(cc, r, q, 44), at(cc, r, q + 0.12, 38), at(cc, r, q + 0.12, 20)]; poly(b, GLOW, 1); lamps.push([...at(cc, r, q, 30), 12]); } }
    for (let i = 0; i < 40; i++) { g.fillStyle = i % 3 ? "#f5d77a" : "#fff0b8"; g.fillRect(x - 15 + ((i * 11) % 31), y - 36 + ((i * 7) % 34), 1.2, 1.2); }
    // Throne, robe, Child, halo.
    poly([[x - 9, y - 1], [x + 9, y + 1], [x + 9, y - 13], [x - 9, y - 15]], "#e8d2b0", 0.9);
    g.beginPath(); g.moveTo(x - 7, y); g.quadraticCurveTo(x - 8, y - 18, x, y - 25); g.quadraticCurveTo(x + 8, y - 17, x + 7, y + 1); g.closePath(); g.fillStyle = "#1f3f78"; g.fill(); g.strokeStyle = INK; g.lineWidth = 1; g.stroke();
    g.beginPath(); g.arc(x, y - 27, 6, 0, 7); g.fillStyle = "#fff0b8"; g.fill(); g.strokeStyle = "#a83222"; g.stroke();
    g.beginPath(); g.arc(x, y - 27, 3.8, 0, 7); g.fillStyle = "#1f3f78"; g.fill(); g.beginPath(); g.ellipse(x, y - 26.4, 2.1, 2.7, 0, 0, 7); g.fillStyle = "#e2b88c"; g.fill();
    g.beginPath(); g.ellipse(x, y - 11, 3.4, 5.4, 0, 0, 7); g.fillStyle = "#f5d77a"; g.fill(); g.strokeStyle = INK; g.lineWidth = 0.8; g.stroke(); g.beginPath(); g.arc(x, y - 17.4, 2.3, 0, 7); g.fillStyle = "#e2b88c"; g.fill(); g.stroke();
  }

  if (glow) {
    // Only the light is wanted, and only of windows that nothing hides: a
    // window that is still window-coloured in the finished picture.
    const m = g.getTransform(), c = g.canvas;
    const lit = lamps.filter(([x, y]) => { const q = g.getImageData(Math.round(m.a * x + m.e), Math.round(m.d * y + m.f), 1, 1).data; return q[0] > 200 && q[1] > 150 && q[2] < 150; });
    g.save(); g.setTransform(1, 0, 0, 1, 0, 0); g.clearRect(0, 0, c.width, c.height); g.restore();
    g.globalCompositeOperation = "lighter";
    for (const [x, y, r] of [...lit, apseLamp]) { const f = g.createRadialGradient(x, y, 0, x, y, r); f.addColorStop(0, "rgba(255,214,110,.75)"); f.addColorStop(1, "rgba(255,190,70,0)"); g.fillStyle = f; g.fillRect(x - r, y - r, 2 * r, 2 * r); }
    g.globalCompositeOperation = "source-over";
  }
  return lamps.length;
}
