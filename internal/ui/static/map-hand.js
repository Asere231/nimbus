// What a wheel, or two fingers on a trackpad, ask of the map. Pure, so node
// can test it.
//
// A trackpad says it in three ways. Two fingers sliding are a wheel with a
// deltaX as well. A pinch is a wheel with ctrlKey set in Chrome, Edge and
// Firefox, although no key is down. Safari has gesture events of its own for
// it instead, and zooms the page unless they are taken.

// A pinch arrives as 100 times the logarithm of how far the fingers spread, so
// this rate zooms the map by as much. A real wheel with Ctrl held down sends
// 100 or more for one notch, and is left at the wheel's own rate.
const PINCH = 0.01, WHEEL = 0.0016, LINES = 0.05, NOTCH = 100, LINE = 16;

// wheelMove is { zoom } or { pan }. One thing at a time: fingers never slide
// quite straight, and a zoom that also drifted sideways would be hard to aim.
export function wheelMove({ deltaX = 0, deltaY = 0, deltaMode = 0, ctrlKey = false }) {
  if (ctrlKey && !deltaMode && Math.abs(deltaY) < NOTCH) return { zoom: Math.exp(-deltaY * PINCH) };
  if (!ctrlKey && Math.abs(deltaX) > Math.abs(deltaY)) return { pan: -deltaX * (deltaMode ? LINE : 1) };
  return { zoom: Math.exp(-deltaY * (deltaMode ? LINES : WHEEL)) };
}

// pinches takes Safari's gesture events on an element and gives the zoom since
// the last one. An iPhone sends them too, beside the touches that the map
// already follows, and `busy` says when that is so.
export function pinches(el, busy, zoom) {
  let last = 1;
  const take = (ev) => {
    ev.preventDefault();
    if (ev.type === "gesturechange" && !busy() && ev.scale > 0) zoom(ev, ev.scale / last);
    if (ev.scale > 0) last = ev.scale; // a start says 1
  };
  for (const what of ["gesturestart", "gesturechange", "gestureend"]) el.addEventListener(what, take, { passive: false });
}
