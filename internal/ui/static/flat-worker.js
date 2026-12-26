// A painter of the 2D map in a thread of its own, so that the page moves while
// the city is being painted. The page sends a city, and then squares to paint.

import { createPainter } from "./flat-paint.js";

const surface = (w, h) => { const canvas = new OffscreenCanvas(w, h); return { canvas, g: canvas.getContext("2d", { willReadFrequently: true }) }; };
let painter = null;
self.onmessage = ({ data }) => {
  if (data.city) { painter = painter || createPainter(surface, data.most); painter.setCity(data.city); return; }
  try {
    const t0 = performance.now(), bitmap = painter.tile(data.job).transferToImageBitmap();
    self.postMessage({ id: data.id, bitmap, ms: performance.now() - t0 }, [bitmap]);
  } catch (err) { self.postMessage({ id: data.id, error: String((err && err.stack) || err) }); }
};
