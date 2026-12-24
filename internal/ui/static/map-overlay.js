// What is written and drawn over the scene: names, connections, couriers, the
// ring around what just changed. A plain 2D canvas, in screen pixels, so that
// text is as sharp as the page's own at any zoom.

import { project } from "./map-geo.js";
import { centreOf } from "./map-layout.js";
import { edgeStyle, greekOf, STATE_MARKS, STATE_COLORS } from "./map-kinds.js";
import { tableOf } from "./map-clouds.js";
import { typeStyle, tierOf, exposure } from "./types.js";
import { chooseLabels } from "./map-labels.js";
import { MARKS } from "./plan.js";

const SANS = 'ui-sans-serif, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif';
export const GREEK = '"Palatino Linotype", Palatino, "Book Antiqua", "Iowan Old Style", Georgia, serif';
const FONTS = {
  name: `600 12px ${SANS}`, badge: `700 10px ${SANS}`, place: `600 12px ${SANS}`, count: `600 11px ${SANS}`,
  city: `650 14px ${SANS}`, greek: `italic 12px ${GREEK}`, edge: `600 11px ${SANS}`,
};
const INK = "#2a0b2e", PAPER = "#fbf3dc", GOLD = "#d9a521", PURPLE = "#3b0f3b";

export function createOverlay(canvas) {
  const g = canvas.getContext("2d");
  const widths = new Map();
  const measure = (text, role) => {
    const k = role + "|" + text;
    let w = widths.get(k);
    if (w === undefined) {
      g.font = FONTS[role] || FONTS.name;
      w = g.measureText(text).width;
      if (widths.size > 20000) widths.clear();
      widths.set(k, w);
    }
    return w;
  };
  const badgeOf = (n) => (n.r ? typeStyle(n.r.type, n.r.cloud)[0] : "outside");

  const titleOf = (n) => `${tableOf(n.cloud).SEAT.greek}, ${tableOf(n.cloud).TITLE}`;

  const write = (text, x, y, role, color, align = "left") => {
    g.font = FONTS[role]; g.fillStyle = color; g.textAlign = align; g.textBaseline = "alphabetic"; g.fillText(text, x, y);
  };
  const plate = (x, y, w, h, fill, stroke, r = 3, lw = 1.2) => {
    g.beginPath(); g.roundRect(x, y, w, h, r); g.fillStyle = fill; g.fill();
    if (stroke) { g.strokeStyle = stroke; g.lineWidth = lw; g.stroke(); }
  };

  // curve is a connection's path on screen: a low arch, so that two resources
  // side by side do not have their line hidden by their own walls.
  function curve(cam, a, b) {
    const p = centreOf(a), q = centreOf(b);
    const s = cam.toScreen(p.x, p.y), t = cam.toScreen(q.x, q.y);
    const d = Math.hypot(t.x - s.x, t.y - s.y);
    return { s, t, c: { x: (s.x + t.x) / 2, y: (s.y + t.y) / 2 - Math.min(160, d * 0.24) - 8 }, d };
  }
  const along = ({ s, c, t }, k) => ({
    x: (1 - k) ** 2 * s.x + 2 * (1 - k) * k * c.x + k * k * t.x,
    y: (1 - k) ** 2 * s.y + 2 * (1 - k) * k * c.y + k * k * t.y,
  });

  function edges(cam, view, list, model, { labels, faint }) {
    const written = [];
    for (const e of list) {
      const a = model.nodes.get(e.from), b = model.nodes.get(e.to);
      if (!a || !b) continue;
      const k = curve(cam, a, b);
      if (Math.max(k.s.x, k.t.x) < 0 || Math.min(k.s.x, k.t.x) > view.width || Math.max(k.s.y, k.t.y) < 0 || Math.min(k.s.y, k.t.y, k.c.y) > view.height) continue;
      const style = edgeStyle(e.kind);
      g.globalAlpha = faint ? 0.5 : 1;
      g.beginPath(); g.moveTo(k.s.x, k.s.y); g.quadraticCurveTo(k.c.x, k.c.y, k.t.x, k.t.y);
      if (!faint) { g.setLineDash([]); g.strokeStyle = PAPER; g.lineWidth = style.wide + 3; g.lineCap = "round"; g.stroke(); }
      g.setLineDash(style.dash); g.strokeStyle = style.color; g.lineWidth = style.wide; g.lineCap = "butt"; g.stroke();
      g.setLineDash([]);
      if (k.d > 26) {
        const tip = along(k, 0.93), back = along(k, 0.86), r = Math.atan2(tip.y - back.y, tip.x - back.x), z = 5 + style.wide;
        g.beginPath(); g.moveTo(tip.x + Math.cos(r) * z, tip.y + Math.sin(r) * z);
        g.lineTo(tip.x + Math.cos(r + 2.5) * z, tip.y + Math.sin(r + 2.5) * z); g.lineTo(tip.x + Math.cos(r - 2.5) * z, tip.y + Math.sin(r - 2.5) * z);
        g.closePath(); g.fillStyle = style.color; g.fill(); if (!faint) { g.strokeStyle = PAPER; g.lineWidth = 1.2; g.stroke(); }
      }
      g.globalAlpha = 1;
      if (labels) written.push([k, e, style]);
    }
    // Words after every line, and each moved along its own line until it is
    // clear of the others.
    const taken = [];
    for (const [k, e, style] of written) {
      const text = e.kind + (e.state ? `: ${e.state}` : "");
      const w = measure(text, "edge") + 12;
      for (const at of [0.5, 0.4, 0.6, 0.3, 0.7, 0.22, 0.78]) {
        const p = along(k, at), box = { x: p.x - w / 2, y: p.y - 9, w, h: 18 };
        if (at !== 0.78 && taken.some((o) => box.x < o.x + o.w && o.x < box.x + box.w && box.y < o.y + o.h && o.y < box.y + box.h)) continue;
        taken.push(box);
        plate(box.x, box.y, w, 18, PAPER, style.color, 9, 1.5);
        write(text, p.x, p.y + 4, "edge", INK, "center");
        break;
      }
    }
  }

  // badge is a type's letters. Its frame says how much of the resource is
  // really running, as the Classic cards' do -- thick, thin, dashed -- and its
  // dot is the state.
  function badge(l, x, y) {
    const n = l.node, tier = n.r ? tierOf(n.r) : "state";
    g.beginPath(); g.roundRect(x, y + 1, l.bw, 14, 3); g.fillStyle = "#2a1230"; g.fill();
    g.strokeStyle = n.r ? typeStyle(n.r.type, n.r.cloud)[1] : "#b9a9a0";
    g.lineWidth = tier === "real" ? 2.4 : 1.3; g.setLineDash(tier === "state" ? [3, 2] : []); g.stroke(); g.setLineDash([]);
    g.beginPath(); g.arc(x + 8, y + 8, 3.2, 0, 7);
    if (n.status.state === "none") { g.strokeStyle = "#b9a9a0"; g.lineWidth = 1.2; g.stroke(); } else { g.fillStyle = STATE_COLORS[n.status.state]; g.fill(); }
    write(l.badge, x + l.bw / 2 + 4, y + 11.6, "badge", "#f7ecd2", "center");
  }

  function buildingLabel(l, opts) {
    const n = l.node, cx = l.x + l.w / 2;
    let y = l.y;
    const chosen = opts.selected === n.key;
    if (l.row) {
      if (l.lines.length) {
        plate(l.x, y, l.w, 15, chosen ? GOLD : PAPER, chosen ? INK : "rgba(42,11,46,.45)", 3, 1);
        write(l.lines[0].text, l.x + l.bw + 4, y + 11.5, "name", INK);
      }
      badge(l, l.x, y);
      return;
    }
    if (l.lines.length) {
      plate(l.x, y, l.w, 15, chosen ? GOLD : PAPER, chosen ? INK : "rgba(42,11,46,.45)", 3, 1);
      write(l.lines[0].text, cx, y + 11.5, "name", INK, "center");
      y += 15;
    }
    const bw = l.bw;
    badge(l, cx - bw / 2, y);
    const mark = STATE_MARKS[n.status.state] || "";
    const plan = opts.planOf ? opts.planOf(n) : "";
    const open = n.r && exposure(n.r);
    const extra = [open && open.label, mark, plan && !n.r.ghost ? "plan " + MARKS[plan] : ""].filter(Boolean).join(", ");
    if (extra) {
      const w = measure(extra, "badge") + 8;
      plate(cx + bw / 2 + 2, y + 1, w, 14, open ? "#b3261e" : mark ? STATE_COLORS[n.status.state] : "#2f6db5", null, 3);
      write(extra, cx + bw / 2 + 6, y + 11.6, "badge", "#fff");
    }
    y += 16;
    if (l.greek) {
      g.font = FONTS.greek; g.textAlign = "center"; g.lineWidth = 3; g.lineJoin = "round"; g.strokeStyle = "rgba(251,243,220,.85)";
      g.strokeText(greekOf(n.kind), cx, y + 11); write(greekOf(n.kind), cx, y + 11, "greek", PURPLE, "center");
    }
  }

  function placeLabel(l, opts) {
    const n = l.node, city = n.kind === "city";
    const chosen = opts.selected === n.key;
    const fill = city ? PURPLE : n.kind === "network" ? "#7c2f1d" : n.kind === "district" ? "#24503f" : "#5b4a26";
    plate(l.x, l.y, l.w, l.h, fill, chosen ? "#fff" : GOLD, city ? 4 : 3, chosen ? 3 : 1.4);
    const base = l.y + (city ? 30 : 14);
    if (city) {
      const banner = "#" + tableOf(n.cloud).BANNER.toString(16).padStart(6, "0");
      g.fillStyle = banner; g.fillRect(l.x + 1.5, l.y + 1.5, 5, l.h - 3);
      write(titleOf(n), l.x + 12, l.y + 14, "greek", "#f5d77a");
    }
    write(l.lines[0].text, l.x + (city ? 12 : 8), base, city ? "city" : "place", "#fdf4dd");
    const cw = measure(l.count, "count") + 9;
    plate(l.x + l.w - cw - 5, base - 11, cw, 14, "#fdf4dd", null, 7);
    write(l.count, l.x + l.w - cw / 2 - 5, base, "count", INK, "center");
    if (l.mark) {
      plate(l.x + l.w - cw - l.mw - 3, base - 11, l.mw - 4, 14, "#2f6db5", "#fff", 3, 1);
      write(l.mark, l.x + l.w - cw - l.mw / 2 - 5, base - 0.5, "badge", "#fff", "center");
    }
    if (opts.guarded && opts.guarded.has(n.key)) {
      const x = l.x - 9, y = l.y + 2;
      g.beginPath(); g.moveTo(x - 7, y); g.lineTo(x + 7, y); g.lineTo(x + 7, y + 8); g.quadraticCurveTo(x + 6, y + 14, x, y + 17); g.quadraticCurveTo(x - 6, y + 14, x - 7, y + 8); g.closePath();
      g.fillStyle = "#a83222"; g.fill(); g.strokeStyle = PAPER; g.lineWidth = 1.5; g.stroke();
    }
  }

  function outline(cam, n) {
    const c = [[n.x, n.y], [n.x + n.w, n.y], [n.x + n.w, n.y + n.h], [n.x, n.y + n.h]].map(([x, y]) => { const p = project(x, y); return cam.toScreen(p.x, p.y); });
    g.beginPath(); c.forEach((p, i) => (i ? g.lineTo(p.x, p.y) : g.moveTo(p.x, p.y))); g.closePath();
    g.strokeStyle = INK; g.lineWidth = 7; g.lineJoin = "round"; g.stroke(); g.strokeStyle = "#f5d77a"; g.lineWidth = 4; g.stroke();
  }

  // ring marks a change: once, and it is over.
  function ring(cam, n, k, color) {
    const w = centreOf(n), p = cam.toScreen(w.x, w.y), r = Math.max(14, 46 * cam.scale) * (0.5 + k);
    g.globalAlpha = 1 - k * k; g.beginPath(); g.ellipse(p.x, p.y, r * 1.5, r * 0.75, 0, 0, 7);
    g.strokeStyle = INK; g.lineWidth = 6; g.stroke(); g.strokeStyle = color; g.lineWidth = 3.4; g.stroke(); g.globalAlpha = 1;
  }

  // courier is a rider with a sealed letter. The words are the call itself.
  function courier(p, c) {
    const col = c.failed ? "#b3261e" : c.delivery ? "#2f7d5b" : c.read ? "#1f5c99" : "#5e1a5a";
    const { x, y } = p;
    g.lineJoin = "round"; g.strokeStyle = INK; g.lineWidth = 1.4;
    g.fillStyle = "#8a5a33"; g.beginPath(); g.moveTo(x - 11, y - 9); g.lineTo(x + 5, y - 9); g.lineTo(x + 10, y - 17); g.lineTo(x + 15, y - 14); g.lineTo(x + 9, y - 6); g.lineTo(x + 8, y); g.lineTo(x + 5, y); g.lineTo(x + 4, y - 4); g.lineTo(x - 6, y - 4); g.lineTo(x - 7, y); g.lineTo(x - 10, y); g.closePath(); g.fill(); g.stroke();
    g.fillStyle = col; g.beginPath(); g.moveTo(x, y - 22); g.lineTo(x + 4, y - 8); g.lineTo(x - 12, y - 7); g.closePath(); g.fill(); g.stroke();
    g.fillStyle = "#f0c9a0"; g.beginPath(); g.arc(x + 1, y - 24, 3.4, 0, 7); g.fill(); g.stroke();
    if (c.label === false) return;
    const text = c.text + (c.times > 1 ? ` ×${c.times}` : ""), w = measure(text, "badge") + 10;
    plate(x - w / 2, y - 45, w, 15, col, PAPER, 3, 1.2); write(text, x, y - 34, "badge", "#fff", "center");
  }

  return {
    measure,
    resize(w, h, dpr) { canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr); canvas.style.width = w + "px"; canvas.style.height = h + "px"; },
    draw(cam, model, o) {
      const planned = (n) => (o.planOf && o.planOf(n) ? MARKS[o.planOf(n)] : "");
      // Short enough for the smallest label: ! is open to anyone, and + ~ - are
      // Terraform's own marks for what a plan will do.
      const signed = (n) => [n.r && exposure(n.r) ? "!" : "", planned(n), badgeOf(n)].filter(Boolean).join(" ");
      const markOf = (n) => (planned(n) ? "plan " + planned(n) : "");
      const dpr = canvas.width / cam.view.width;
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.clearRect(0, 0, cam.view.width, cam.view.height);
      const sel = model.nodes.get(o.selected);
      if (sel && !sel.building) outline(cam, sel);
      edges(cam, cam.view, o.roads, model, { labels: cam.scale > 0.15 && !o.lines.length, faint: o.lines.length > 0 });
      edges(cam, cam.view, o.lines, model, { labels: o.nameLines && cam.scale > 0.16, faint: !o.nameLines });
      const labels = chooseLabels(model, cam, cam.view, { measure, badgeOf: signed, markOf, titleOf, lit: o.lit, selected: o.selected });
      for (const l of labels) {
        g.globalAlpha = o.bright && !o.bright(l.node) ? 0.28 : 1;
        if (l.kind === "building") buildingLabel(l, o); else placeLabel(l, o);
      }
      g.globalAlpha = 1;
      seaName(cam, model);
      for (const r of o.ruins) { const n = r; const p = cam.toScreen(n.at.x, n.at.y); g.globalAlpha = 0.9; const t = `${n.name}, deleted`, w = measure(t, "edge") + 12; plate(p.x - w / 2, p.y + 6, w, 17, "#6d5b4a", PAPER, 3); write(t, p.x, p.y + 18, "edge", "#fff", "center"); g.globalAlpha = 1; }
      for (const p of o.pulses) ring(cam, p.node, p.k, p.color);
      for (const c of o.couriers) courier(cam.toScreen(c.x, c.y), c);
      return labels;
    },
  };

  function seaName(cam, model) {
    const e = model.empire, w = project(e.x + e.w / 2, model.quay + 2.6), p = cam.toScreen(w.x, w.y);
    g.font = `italic ${Math.max(13, Math.min(34, 60 * cam.scale + 8))}px ${GREEK}`; g.textAlign = "center";
    g.save(); g.translate(p.x, p.y); g.transform(1, 0.5, 0, 1, 0, 0);
    g.fillStyle = "rgba(245,226,170,.92)"; g.fillText("Θάλασσα, the internet", 0, 0); g.restore();
  }
}
