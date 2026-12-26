// The Mother of God enthroned with the Child, for the apse of Hagia Sophia,
// after the mosaic of 867 there. Painted small with a canvas and then laid as
// tesserae: every pixel of the sketch is one glass cube with its own tilt.

import { hash32 } from "./map-geo.js";

const W = 104, H = 146, CUBE = 7;

export function paintTheotokos(makeCanvas) {
  const sketch = makeCanvas(W, H), g = sketch.getContext("2d"), cx = W / 2;
  const fill = (c, fn) => { g.fillStyle = c; g.beginPath(); fn(); g.fill(); };
  const oval = (c, x, y, a, b) => fill(c, () => g.ellipse(x, y, a, b, 0, 0, 7));
  const line = (c, w, ...p) => { g.strokeStyle = c; g.lineWidth = w; g.lineCap = "round"; g.beginPath(); p.forEach(([x, y], i) => (i ? g.lineTo(x, y) : g.moveTo(x, y))); g.stroke(); };
  g.fillStyle = "#efe4cb"; g.fillRect(0, 0, W, H);
  const arch = (d) => { g.moveTo(d, H - d); g.lineTo(d, W / 2); g.arc(cx, W / 2, W / 2 - d, Math.PI, 0); g.lineTo(W - d, H - d); g.closePath(); };
  // A border of red, blue and green between lines of gold.
  fill("#8f2a1e", () => arch(0)); fill("#e6b52e", () => arch(1.6)); fill("#1f3f78", () => arch(3));
  for (let i = 0; i < 60; i++) { const a = Math.PI * (i / 24), up = i < 25, x = up ? cx - Math.cos(a) * (W / 2 - 5) : (i % 2 ? 5 : W - 5), y = up ? W / 2 - Math.sin(a) * (W / 2 - 5) : W / 2 + (i - 24) * 2.7; fill(["#e6b52e", "#c44a2c", "#4f9a6a"][i % 3], () => g.arc(x, y, 1.5, 0, 7)); }
  fill("#e6b52e", () => arch(7));
  const glow = g.createRadialGradient(cx, 44, 6, cx, 60, 80);
  glow.addColorStop(0, "#ffe07a"); glow.addColorStop(0.6, "#e9b835"); glow.addColorStop(1, "#bd8517");
  fill(glow, () => arch(8.4));
  // The throne, without a back, with its cushions and a footstool.
  fill("#8a4a1f", () => g.rect(20, 92, W - 40, 40)); fill("#e8c667", () => { g.rect(20, 92, W - 40, 3); g.rect(20, 110, W - 40, 2); g.rect(20, 92, 4, 40); g.rect(W - 24, 92, 4, 40); });
  for (let i = 0; i < 7; i++) fill(i % 2 ? "#2f7d5b" : "#a83222", () => g.arc(27 + i * 8.3, 103, 1.8, 0, 7));
  oval("#2f7d5b", cx, 91, 37, 5); oval("#c44a2c", cx, 87, 35, 4.4);
  fill("#e8c667", () => g.rect(30, 130, W - 60, 8)); fill("#8a4a1f", () => g.rect(32, 132, W - 64, 5));
  // Her robe, dark blue, with the folds lighter.
  const robe = "#1c2f63", fold = "#3f63a8", deep = "#0f1a3d";
  fill(robe, () => { g.moveTo(cx, 24); g.bezierCurveTo(cx - 17, 24, cx - 16, 44, cx - 18, 50); g.bezierCurveTo(cx - 31, 56, cx - 33, 78, cx - 31, 92); g.bezierCurveTo(cx - 34, 108, cx - 26, 122, cx - 21, 131); g.lineTo(cx + 21, 131); g.bezierCurveTo(cx + 26, 122, cx + 34, 108, cx + 31, 92); g.bezierCurveTo(cx + 33, 78, cx + 31, 56, cx + 18, 50); g.bezierCurveTo(cx + 16, 44, cx + 17, 24, cx, 24); });
  for (const s of [-1, 1]) { line(fold, 1.6, [cx + s * 21, 56], [cx + s * 27, 72], [cx + s * 25, 88]); line(fold, 1.4, [cx + s * 26, 94], [cx + s * 22, 110], [cx + s * 16, 128]); line(deep, 1.4, [cx + s * 17, 60], [cx + s * 21, 76]); line(fold, 1.2, [cx + s * 15, 100], [cx + s * 11, 128]); line(deep, 1.2, [cx + s * 19, 100], [cx + s * 14, 126]); line("#e8c667", 1, [cx + s * 15, 46], [cx + s * 20, 51], [cx + s * 30, 68]); }
  fill("#a83222", () => { g.ellipse(cx - 8, 131, 6, 2.6, 0, 0, 7); g.ellipse(cx + 8, 131, 6, 2.6, 0, 0, 7); });
  // Halo and face.
  g.strokeStyle = "#a83222"; g.lineWidth = 1.4; g.beginPath(); g.arc(cx, 35, 19.5, 0, 7); g.stroke();
  fill("#ffe895", () => g.arc(cx, 35, 18.6, 0, 7));
  fill(robe, () => { g.moveTo(cx, 19); g.bezierCurveTo(cx - 17, 19, cx - 15, 40, cx - 18, 51); g.lineTo(cx + 18, 51); g.bezierCurveTo(cx + 15, 40, cx + 17, 19, cx, 19); });
  line("#e8c667", 1, [cx - 10.5, 48], [cx - 11, 34], [cx - 7, 25], [cx, 22.4], [cx + 7, 25], [cx + 11, 34], [cx + 10.5, 48]);
  oval("#dfe6ee", cx, 35, 9, 11.6); oval("#e9bd90", cx, 36, 7.6, 10.4); oval("#f3d2ac", cx - 1, 34, 5, 7.4);
  fill("#d79a72", () => g.rect(cx - 3, 45, 6, 5));
  for (const s of [-1, 1]) { line("#5a3420", 0.9, [cx + s * 1.8, 32], [cx + s * 5.4, 31.6]); oval("#fff7e8", cx + s * 3.5, 34.4, 1.9, 1.1); oval("#2a1710", cx + s * 3.4, 34.4, 0.9, 1.1); oval("#dd8f78", cx + s * 4.6, 38.6, 1.5, 1.1); }
  line("#b9774f", 1, [cx, 34], [cx - 0.5, 39.2], [cx + 0.9, 39.6]); line("#b3402f", 1.2, [cx - 1.8, 42.4], [cx + 1.8, 42.4]);
  line("#e8c667", 1.1, [cx, 21], [cx, 27]); line("#e8c667", 1.1, [cx - 2, 23.4], [cx + 2, 23.4]);
  // The Child on her knees, in gold, blessing; his halo has a cross in it.
  const by = 66;
  fill("#ffe895", () => g.arc(cx, by, 10.6, 0, 7)); g.strokeStyle = "#a83222"; g.lineWidth = 1.2; g.beginPath(); g.arc(cx, by, 11.2, 0, 7); g.stroke();
  line("#a83222", 1.8, [cx, by - 10], [cx, by]); line("#a83222", 1.8, [cx - 10, by], [cx + 10, by]);
  fill("#f0c556", () => { g.moveTo(cx, by + 4); g.bezierCurveTo(cx - 14, by + 8, cx - 13, by + 26, cx - 9, by + 44); g.lineTo(cx + 9, by + 44); g.bezierCurveTo(cx + 13, by + 26, cx + 14, by + 8, cx, by + 4); });
  for (const [a, b, c, d] of [[-7, 14, -5, 40], [-1, 16, -2, 42], [5, 14, 4, 40]]) line("#a8701c", 1.1, [cx + a, by + b], [cx + c, by + d]);
  for (const [a, b, c, d] of [[-4, 14, -4, 34], [2, 14, 1, 40], [8, 16, 6, 34]]) line("#fff0b0", 1, [cx + a, by + b], [cx + c, by + d]);
  oval("#6b4224", cx, by - 1.2, 6.4, 7); oval("#efc79c", cx, by + 0.8, 5.2, 6.2);
  for (const s of [-1, 1]) { oval("#2a1710", cx + s * 2.2, by, 0.8, 0.9); } line("#b3402f", 1, [cx - 1.2, by + 4], [cx + 1.2, by + 4]);
  line("#efc79c", 2.4, [cx - 9, by + 15], [cx - 13, by + 9]); line("#efc79c", 1, [cx - 13, by + 9], [cx - 13.4, by + 5]);
  fill("#fdf4dd", () => g.rect(cx + 6, by + 17, 5, 10)); line("#a83222", 1, [cx + 8.5, by + 18], [cx + 8.5, by + 26]);
  // Her hands hold him before her.
  oval("#efc79c", cx - 13.5, by + 24, 3.4, 4.6); oval("#efc79c", cx + 13.5, by + 34, 3.4, 4.4);
  // MP OV, "Mother of God".
  g.fillStyle = "#7a1f16"; g.font = "bold 11px Georgia, serif"; g.textAlign = "center"; g.fillText("ΜΡ", 22, 58); g.fillText("ΘΥ", W - 22, 58);
  line("#7a1f16", 1, [15, 47.5], [29, 47.5]); line("#7a1f16", 1, [W - 29, 47.5], [W - 15, 47.5]);

  const px = g.getImageData(0, 0, W, H).data, out = makeCanvas(W * CUBE, H * CUBE), o = out.getContext("2d");
  o.fillStyle = "#6d5434"; o.fillRect(0, 0, out.width, out.height);
  for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
    const i = (y * W + x) * 4, h = hash32(x + "," + y), k = 0.88 + (h % 100) / 100 * 0.24;
    o.fillStyle = `rgb(${px[i] * k | 0},${px[i + 1] * k | 0},${px[i + 2] * k | 0})`;
    o.fillRect(x * CUBE + (h >> 8) % 2 * 0.6, y * CUBE + (h >> 9) % 2 * 0.6, CUBE - 0.9, CUBE - 0.9);
  }
  return out;
}
// Where she is on the church: metres from the middle of its plot.
export const APSE = { x: 47.98, y: 3.7, w: 8.4, h: 8.4 * (H / W) };
