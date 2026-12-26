// What is written over the 3D world: plaques for the places and the
// buildings, a banner on each connection, the words of a rider, and the ring
// round what has just changed. A plain 2D canvas in screen pixels, so that
// text is as sharp as the page's own. Which words, and where, is decided in
// world-labels.js.

import { pointAt, saidOf } from "./world-arcs.js";
import { sealsOf } from "./world-bundles.js";
import { middle } from "./map-labels.js";
import { scaleOf } from "./map-scale.js";
import { waitingWords } from "./map-queue.js";
import { centreOf } from "./world-layout.js";
import { underName, STATE_MARKS, STATE_COLORS } from "./map-kinds.js";
import { tableOf } from "./map-clouds.js";
import { typeStyle, tierOf, exposure } from "./types.js";
import { chooseWorldLabels, churchBox, houseBox, signsOf } from "./world-labels.js";
import { MARKS } from "./plan.js";
import { columnOf, columnHeight } from "./world-glow.js";
import { roofOf } from "./world-models.js";
import { PLOT } from "./world-geo.js";

const SANS = 'ui-sans-serif, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif', GREEK = '"Palatino Linotype", Palatino, "Book Antiqua", "Iowan Old Style", Georgia, serif';
const FONTS = {
  name: `650 14.5px ${SANS}`, badge: `700 11px ${SANS}`, place: `650 15px ${SANS}`, count: `700 13px ${SANS}`, city: `600 15px ${SANS}`, seat: `italic 700 21px ${GREEK}`,
  greek: `italic 13.5px ${GREEK}`, range: "600 12px ui-monospace, Consolas, monospace", edge: `650 13px ${SANS}`, sign: `italic 700 19px ${GREEK}`, signs: `italic 14px ${GREEK}`,
};
// By night the plaques are dark with pale letters, or they would be the
// brightest things in the picture.
let INK = "#2a0b2e", PAPER = "#fbf3dc", GOLD = "#e0ad2f", PURPLE = "#4a1248", PALE = "#f8dd8f", RIM = "#b8871a";
function lightAs(night) { [INK, PAPER, GOLD, PURPLE, RIM] = night ? ["#efe3c8", "#262038", "#8d7440", "#c9b3d8", "#6f5f45"] : ["#2a0b2e", "#fbf3dc", "#e0ad2f", "#4a1248", "#b8871a"]; }
const LAND = { network: "#7c2f1d", district: "#24503f", ward: "#5b4a26" };

export function createWorldOverlay(canvas) {
  const g = canvas.getContext("2d"), widths = new Map();
  const measure = (text, role) => {
    const k = role + "|" + text;
    let w = widths.get(k);
    if (w === undefined) { g.font = FONTS[role]; w = g.measureText(text).width; if (widths.size > 20000) widths.clear(); widths.set(k, w); }
    return w;
  };
  const badgeOf = (n) => (n.r ? typeStyle(n.r.type, n.r.cloud)[0] : "outside");
  const titleOf = (n) => (n.kind === "city" ? `${tableOf(n.cloud).SEAT.greek}, ${tableOf(n.cloud).TITLE}` : "");
  const write = (text, x, y, role, color, align = "left") => { g.font = FONTS[role]; g.fillStyle = color; g.textAlign = align; g.textBaseline = "alphabetic"; g.fillText(text, x, y); };
  const plate = (x, y, w, h, fill, stroke, r = 4, lw = 1.4) => { g.beginPath(); g.roundRect(x, y, w, h, r); g.fillStyle = fill; g.fill(); if (stroke) { g.strokeStyle = stroke; g.lineWidth = lw; g.stroke(); } };
  const shade = (x, y, w, h, r = 4) => { g.beginPath(); g.roundRect(x + 1.5, y + 3, w, h, r); g.fillStyle = "rgba(24,6,28,.34)"; g.fill(); };

  // point joins a plaque to what it names, when that is not far.
  function point(l, fill) {
    const x = Math.max(l.x + 10, Math.min(l.x + l.w - 10, l.tip.x)), below = l.tip.y > l.y + l.h, y = below ? l.y + l.h - 0.5 : l.y + 0.5, d = Math.abs(l.tip.y - y);
    if (l.tip.x > l.x - 4 && l.tip.x < l.x + l.w + 4 && d < 34 && below) { g.beginPath(); g.moveTo(x - 6, y); g.lineTo(x + 6, y); g.lineTo(l.tip.x, y + Math.min(d, 13)); g.closePath(); g.fillStyle = fill; g.fill(); return; }
    if (Math.hypot(l.tip.x - x, l.tip.y - y) < 14) return;
    for (const [w, c] of [[4, INK], [2, PALE]]) { g.beginPath(); g.moveTo(x, y); g.lineTo(l.tip.x, l.tip.y); g.strokeStyle = c; g.lineWidth = w; g.stroke(); }
    g.beginPath(); g.arc(l.tip.x, l.tip.y, 4, 0, 7); g.fillStyle = PALE; g.fill(); g.strokeStyle = INK; g.lineWidth = 1.4; g.stroke();
  }

  // A building's plaque: its real name, its type's letters with a frame that
  // says how much of it is really running -- thick, thin, dashed -- and a
  // ribbon when its state is not simply running.
  function building(l, o) {
    const n = l.node, chosen = o.selected === n.key, tier = n.r ? tierOf(n.r) : "state", mid = l.w / 2;
    shade(0, 0, l.w, l.h); plate(0, 0, l.w, l.h, chosen ? PALE : PAPER, chosen ? "#2a0b2e" : RIM, 4, chosen ? 2.4 : 1.6);
    write(l.lines[0].text, mid, 17.5, "name", chosen ? "#2a0b2e" : INK, "center");
    const x = mid - (l.bw + (l.sw ? l.sw + 4 : 0)) / 2;
    g.beginPath(); g.roundRect(x, 23, l.bw, 16.5, 3); g.fillStyle = "#2a1230"; g.fill();
    g.strokeStyle = n.r ? typeStyle(n.r.type, n.r.cloud)[1] : "#b9a9a0"; g.lineWidth = tier === "real" ? 2.6 : 1.4; g.setLineDash(tier === "state" ? [3, 2] : []); g.stroke(); g.setLineDash([]);
    g.beginPath(); g.arc(x + 9.5, 31.2, 3.6, 0, 7);
    if (n.status.state === "none") { g.strokeStyle = "#b9a9a0"; g.lineWidth = 1.2; g.stroke(); } else { g.fillStyle = STATE_COLORS[n.status.state]; g.fill(); }
    write(l.badge, x + l.bw / 2 + 5, 35.3, "badge", "#f7ecd2", "center");
    if (l.sw) { const open = n.r && exposure(n.r), X = x + l.bw + 4; g.beginPath(); g.moveTo(X, 23); g.lineTo(X + l.sw, 23); g.lineTo(X + l.sw - 5, 31.2); g.lineTo(X + l.sw, 39.5); g.lineTo(X, 39.5); g.closePath(); g.fillStyle = open ? "#b3261e" : STATE_MARKS[n.status.state] ? STATE_COLORS[n.status.state] : "#2f6db5"; g.fill(); write(l.state, X + 5, 35.3, "badge", "#fff"); }
    if (l.greek) write(underName(n), mid, 54.5, "greek", chosen ? "#4a1248" : PURPLE, "center");
  }

  // A city's banner hangs in its cloud's colour. A smaller place has a plate.
  function place(l, o) {
    const n = l.node, chosen = o.selected === n.key;
    if (l.big) {
      const cloth = "#" + tableOf(n.cloud).BANNER.toString(16).padStart(6, "0"), tail = 9;
      const path = (d) => { g.beginPath(); g.moveTo(d, d); g.lineTo(l.w - d, d); g.lineTo(l.w - d, l.h - tail - d); g.lineTo(l.w - 26, l.h - tail - d); g.lineTo(l.w - 35, l.h - d); g.lineTo(l.w - 44, l.h - tail - d); g.lineTo(44, l.h - tail - d); g.lineTo(35, l.h - d); g.lineTo(26, l.h - tail - d); g.lineTo(d, l.h - tail - d); g.closePath(); };
      g.save(); g.translate(2, 4); path(0); g.fillStyle = "rgba(24,6,28,.34)"; g.fill(); g.restore();
      path(0); g.fillStyle = "#3b0f3b"; g.fill(); g.strokeStyle = chosen ? "#fff" : GOLD; g.lineWidth = chosen ? 3 : 2; g.stroke();
      g.fillStyle = cloth; g.fillRect(4, 4, 9, l.h - tail - 8); g.fillRect(l.w - 13, 4, 9, l.h - tail - 8);
      write(l.title, 21, 22, "seat", PALE); write(l.lines[0].text, 21, 41, "city", "#fdf4dd");
    } else {
      shade(0, 0, l.w, l.h); plate(0, 0, l.w, l.h, LAND[n.kind], chosen ? "#fff" : GOLD, 4, chosen ? 3 : 1.6);
      write(l.lines[0].text, 11 + l.gw, 20.5, "place", "#fdf4dd");
      if (l.range) write(l.range, l.gw + 20 + measure(l.lines[0].text, "place"), 20, "range", PALE);
      if (l.gw) { g.beginPath(); g.moveTo(8, 6); g.lineTo(26, 6); g.lineTo(26, 15); g.quadraticCurveTo(25, 22, 17, 26); g.quadraticCurveTo(9, 22, 8, 15); g.closePath(); g.fillStyle = "#a83222"; g.fill(); g.strokeStyle = PAPER; g.lineWidth = 1.6; g.stroke(); }
    }
    const right = l.w - (l.big ? 18 : 6), base = l.big ? 41 : 20;
    plate(right - l.cw, base - 13.5, l.cw, 18, "#fdf4dd", null, 9); write(l.count, right - l.cw / 2, base, "count", "#2a0b2e", "center");
    if (l.mark) { plate(right - l.cw - l.mw, base - 13.5, l.mw - 4, 18, "#2f6db5", "#fff", 3, 1); write(l.mark, right - l.cw - l.mw / 2 - 2, base - 0.6, "badge", "#fff", "center"); }
    let x = right - l.cw - l.mw;
    for (const p of l.pills) { plate(x - p.w, base - 13.5, p.w - 4, 18, STATE_COLORS[p.state], "#fff", 9, 1); write(p.text, x - p.w / 2 - 2, base - 0.6, "badge", "#fff", "center"); x -= p.w; }
  }
  // A banner folded to a chip: the ground shows through its cloth, and its
  // letters are whole.
  function chip(l, o) {
    const base = 17.6, a = g.globalAlpha;
    g.globalAlpha = a * 0.72; plate(0, 0, l.w, l.h, "#3b0f3b", null, l.h / 2);
    g.globalAlpha = a; g.beginPath(); g.roundRect(0, 0, l.w, l.h, l.h / 2); g.strokeStyle = o.selected === l.node.key ? "#fff" : GOLD; g.lineWidth = o.selected === l.node.key ? 2.6 : 1.4; g.stroke();
    let x = 14; write(l.short, x, base - 0.4, "badge", "#fdf4dd"); x += measure(l.short, "badge") + 8;
    plate(x, 4, l.cw, 18, "#fdf4dd", null, 9); write(l.count, x + l.cw / 2, base, "count", "#2a0b2e", "center"); x += l.cw + 4;
    for (const p of l.pills) { plate(x, 4, p.w - 4, 18, STATE_COLORS[p.state], "#fff", 9, 1); write(p.text, x + (p.w - 4) / 2, base - 0.6, "badge", "#fff", "center"); x += p.w; }
  }
  // The name of a forum or of a water: letters only.
  function sign(l) {
    g.lineJoin = "round"; g.textAlign = "center"; g.lineWidth = 3.4; g.strokeStyle = l.water ? "rgba(8,52,66,.55)" : "rgba(42,11,46,.62)";
    for (const [t, y, f, c] of [[l.greek, 17, "sign", l.water ? "#fbe9b4" : "#fdf0cc"], [l.name, 33, "signs", "#f6e6c0"]]) { g.font = FONTS[f]; g.strokeText(t, l.w / 2, y); g.fillStyle = c; g.fillText(t, l.w / 2, y); }
  }
  const scaled = (l, fn) => { g.save(); g.translate(l.x, l.y); g.scale(l.size, l.size); fn({ ...l, w: l.w / l.size, h: l.h / l.size }); g.restore(); };

  // A banner on a connection: who names whom, as what, in the resource's own
  // words, and its state. It hangs on the ribbon, near the top of its arch.
  function edges(cam, model, list, taken, sees) {
    const longest = cam.view.width < 620 ? 84 : 170, short = (t) => middle(t, longest, (s) => measure(s, "edge")), out = [], hits = (b, x) => b.x < x.x + x.w && x.x < b.x + b.w && b.y < x.y + x.h && x.y < b.y + b.h, most = Math.max(6, Math.round((cam.view.width * cam.view.height) / 70000));
    let asked = 0;
    for (const a of list) {
      if (out.length >= most || asked > 160) break;
      if (a.strength < 0.5 || a.bundle) continue;
      // Too short on the screen for its own words: they would hide it.
      const from = cam.see(a.pts[0].x, a.pts[0].y, a.pts[0].z), last = a.pts[a.pts.length - 1], to = cam.see(last.x, last.y, last.z), said = saidOf(a, model, short), w = measure(said, "edge") + 30, h = 24;
      if (!a.chosen && !from.behind && !to.behind && Math.hypot(from.x - to.x, from.y - to.y) < w * 1.15) continue;
      asked++;
      for (const k of [0.5, 0.42, 0.58, 0.34, 0.66, 0.26, 0.74, 0.18, 0.82]) {
        const p = pointAt(a.pts, k), s = cam.see(p.x, p.y, p.z), b = { x: s.x - w / 2, y: s.y - h - 7, w, h, tip: s };
        if (s.behind || b.x < 6 || b.y < 6 || b.x + w > cam.view.width - 6 || b.y + h > cam.view.height - 6 || [...taken, ...out].some((x) => hits(b, x)) || (sees && !sees(cam.eye, p))) continue;
        out.push(Object.assign(b, { text: said, color: a.style.color })); break;
      }
    }
    return out;
  }
  function seal({ x, y, w, h, text, color }) {
    g.beginPath(); g.roundRect(x, y, w, h, h / 2); g.fillStyle = PAPER; g.fill(); g.strokeStyle = color; g.lineWidth = 2.6; g.stroke();
    write(text, x + w / 2, y + 15.6, "edge", INK, "center");
  }
  function banner(b) {
    const { x, y, w, h } = b;
    g.beginPath(); g.moveTo(b.tip.x - 5, y + h - 1); g.lineTo(b.tip.x + 5, y + h - 1); g.lineTo(b.tip.x, y + h + 6); g.closePath(); g.fillStyle = b.color; g.fill();
    // A strip of cloth with cut ends, in the colour the way has on the ground.
    const path = () => { g.beginPath(); g.moveTo(x, y); g.lineTo(x + w, y); g.lineTo(x + w - 7, y + h / 2); g.lineTo(x + w, y + h); g.lineTo(x, y + h); g.lineTo(x + 7, y + h / 2); g.closePath(); };
    g.save(); g.translate(1.5, 3); path(); g.fillStyle = "rgba(24,6,28,.34)"; g.fill(); g.restore();
    path(); g.fillStyle = PAPER; g.fill(); g.strokeStyle = b.color; g.lineWidth = 2.4; g.lineJoin = "round"; g.stroke();
    write(b.text, x + w / 2, y + 16.6, "edge", INK, "center");
  }

  // signsAt are the signs on the columns of light, the worst first. One that
  // would lie on another is left out: its column still stands there.
  let troubled = [], troubledFor = null;
  function signsAt(cam, model, bright, panels) {
    if (troubledFor !== model) { troubledFor = model; troubled = [...model.nodes.values()].filter((n) => n.at && columnOf(n)).sort((a, b) => columnOf(a).rank - columnOf(b).rank || (a.key < b.key ? -1 : 1)); }
    const mpp = (cam.dist * 2 * Math.tan(cam.fov / 2)) / cam.view.height, out = [], full = new Set();
    for (const n of troubled) {
      if (out.length >= 60) break;
      if (bright && !bright(n)) continue;
      const c = columnOf(n), p = cam.see(n.at.x * PLOT, roofOf(n) + columnHeight(c, mpp), n.at.y * PLOT), b = { x: p.x - 11, y: p.y - 11, w: 22, h: 22 };
      if (p.behind || b.x < 0 || b.y < 0 || b.x + 22 > cam.view.width || b.y + 22 > cam.view.height || panels.some((q) => b.x < q.x + q.w && q.x < b.x + 22 && b.y < q.y + q.h && q.y < b.y + 22)) continue;
      const cell = Math.round(p.x / 22) + "," + Math.round(p.y / 22); if (full.has(cell)) continue; full.add(cell);
      out.push({ ...b, cx: p.x, cy: p.y, c });
    }
    return out;
  }
  function trouble({ cx, cy, c }) {
    g.beginPath(); g.arc(cx, cy, 10, 0, 7); g.fillStyle = "#" + c.ink.toString(16).padStart(6, "0"); g.fill(); g.strokeStyle = PAPER; g.lineWidth = 2; g.stroke();
    g.strokeStyle = g.fillStyle = "#fff"; g.lineWidth = 2.6; g.lineCap = "round"; g.beginPath();
    if (c.sign === "cross") { g.moveTo(cx - 3.6, cy - 3.6); g.lineTo(cx + 3.6, cy + 3.6); g.moveTo(cx + 3.6, cy - 3.6); g.lineTo(cx - 3.6, cy + 3.6); g.stroke(); }
    else if (c.sign === "bars") { g.moveTo(cx - 3, cy - 4); g.lineTo(cx - 3, cy + 4); g.moveTo(cx + 3, cy - 4); g.lineTo(cx + 3, cy + 4); g.stroke(); }
    else { for (const d of [-4.6, 0, 4.6]) { g.moveTo(cx + d + 1.6, cy); g.arc(cx + d, cy, 1.6, 0, 7); } g.fill(); }
    g.lineCap = "butt";
  }

  // ring marks a change: once, and it is over.
  function ring(cam, n, k, color) {
    const w = centreOf(n), p = cam.toScreen(w.x, w.y); if (p.behind) return;
    const r = Math.max(16, Math.min(150, 46 * cam.scaleAt(p.depth))) * (0.5 + k);
    g.globalAlpha = 1 - k * k; g.beginPath(); g.ellipse(p.x, p.y, r * 1.5, r * 0.6, 0, 0, 7);
    g.strokeStyle = INK; g.lineWidth = 6; g.stroke(); g.strokeStyle = color; g.lineWidth = 3.4; g.stroke(); g.globalAlpha = 1;
  }
  // The rider is in the scene. Here are the words: the call itself.
  function courier(p, c) {
    if (p.behind || c.label === false) return;
    const col = c.failed ? "#b3261e" : c.delivery ? "#2f7d5b" : c.read ? "#1f5c99" : "#5e1a5a", text = c.text + (c.times > 1 ? ` ×${c.times}` : ""), w = measure(text, "edge") + 18;
    shade(p.x - w / 2, p.y - 58, w, 22); plate(p.x - w / 2, p.y - 58, w, 22, col, PAPER, 4, 1.6); write(text, p.x, p.y - 42.5, "edge", "#fff", "center");
  }

  let signsFor = null, signs = [];
  const last = new Map(); // where each chip at the edge was, so that it stays
  return {
    measure,
    clear() { g.setTransform(1, 0, 0, 1, 0, 0); g.clearRect(0, 0, canvas.width, canvas.height); },
    resize(w, h, dpr) { canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr); canvas.style.width = w + "px"; canvas.style.height = h + "px"; },
    draw(cam, model, o) {
      const planned = (n) => (o.planOf && o.planOf(n) ? MARKS[o.planOf(n)] : "");
      // ! is open to anyone, and + ~ - are Terraform's own marks for a plan.
      const timesOf = (n) => { const s = n.r && n.building ? scaleOf(n.r) : {}; return s.count > 1 ? `\u00d7${s.count}${s.countWord ? "+" : ""}` : ""; };
      const signed = (n) => [n.r && exposure(n.r) ? "!" : "", planned(n), badgeOf(n), timesOf(n), waitingWords(o.queues && o.queues.get(n.key))].filter(Boolean).join(" ");
      const stateOf = (n) => [n.r && exposure(n.r) && exposure(n.r).label, STATE_MARKS[n.status.state] || "", planned(n) && !(n.r && n.r.ghost) ? "plan " + planned(n) : ""].filter(Boolean).join(", ");
      const rangeOf = (n) => { const f = n.r && !n.r.ghost && tableOf(n.cloud).facts(n.r).find(([k]) => /^Address/.test(k)); return f ? String(f[1]) : ""; };
      const markOf = (n) => (planned(n) ? "plan " + planned(n) : "");
      lightAs(o.night);
      if (signsFor !== model) { signsFor = model; signs = signsOf(model); }
      const dpr = canvas.width / cam.view.width, view = cam.view;
      g.setTransform(dpr, 0, 0, dpr, 0, 0); g.clearRect(0, 0, view.width, view.height);
      const sel = model.nodes.get(o.selected), church = churchBox(model, cam, view), mine = sel && sel.at ? houseBox(sel, cam, view) : null, panels = o.panels || [], marks = signsAt(cam, model, o.bright, panels), kept = [...panels, church, mine, ...marks].filter(Boolean);
      // The banner of the chosen building is settled before the connections'.
      const say = { sees: o.sees, bright: o.bright, measure, badgeOf: signed, stateOf, markOf, rangeOf, titleOf, shortOf: (n) => tableOf(n.cloud).SHORT, opened: o.opened, walls: panels, last, guarded: o.guarded, lit: o.lit, selected: o.selected, signs };
      const first = sel ? chooseWorldLabels(model, cam, view, { ...say, lit: new Set([sel.key]), blocked: panels, bright: (n) => n === sel, signs: [] }).filter((l) => l.node === sel) : [];
      // Nor does a banner lie on the pointer from a name to its building.
      const pole = first.filter((l) => l.tip).map((l) => ({ x: Math.min(l.x + l.w / 2, l.tip.x) - 8, y: Math.min(l.y + l.h, l.tip.y), w: Math.abs(l.x + l.w / 2 - l.tip.x) + 16, h: Math.abs(l.tip.y - l.y - l.h) + 6 }));
      const words = edges(cam, model, o.arcs, [...kept, ...first, ...pole], o.sees);
      const labels = chooseWorldLabels(model, cam, view, { ...say, blocked: [...panels, ...marks, ...words.map((b) => ({ x: b.x - 4, y: b.y - 4, w: b.w + 8, h: b.h + 10 }))] });
      last.clear(); for (const l of labels) if (l.compact && l.edge) last.set(l.node.key, { x: l.x, y: l.y });
      const numbers = sealsOf(cam, o.arcs, [...kept, ...pole, ...words, ...labels], (t) => measure(t, "edge"));
      g.globalAlpha = 1; for (const m of marks) trouble(m);
      for (const l of labels) if (l.kind === "sign") { g.globalAlpha = l.fade; scaled(l, sign); }
      for (const b of words) { g.globalAlpha = 1; banner(b); }
      for (const b of numbers) { g.globalAlpha = b.faint ? 0.45 : 1; seal(b); }
      for (const l of labels.slice().reverse()) {
        if (l.kind === "sign") continue;
        g.globalAlpha = (o.bright && !o.bright(l.node) ? 0.3 : 1) * l.fade;
        if (l.tip) point(l, l.kind === "building" ? (o.selected === l.node.key ? PALE : "#b8871a") : GOLD);
        if (l.compact) { if (!l.open) scaled(l, (x) => chip(x, o)); continue; }
        scaled(l, l.kind === "building" ? (x) => building(x, o) : (x) => place(x, o));
      }
      // An open one lies over the names round it, for as long as it is asked for.
      g.globalAlpha = 0.94; for (const l of labels) if (l.open) scaled(l.open, (x) => place(x, o));
      g.globalAlpha = 1;
      for (const n of o.ruins) { const p = cam.toScreen(n.at.x, n.at.y); if (p.behind) continue; const t = `${n.name}, deleted`, w = measure(t, "edge") + 18; plate(p.x - w / 2, p.y + 6, w, 22, "#6d5b4a", PAPER, 4); write(t, p.x, p.y + 21.5, "edge", "#fff", "center"); }
      for (const p of o.pulses) ring(cam, p.node, p.k, p.color);
      for (const c of o.couriers) courier(cam.toScreen(c.x, c.y), c);
      return labels;
    },
  };
}
