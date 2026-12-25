// How sharp the 3D picture is drawn. Pure.
//
// What a picture costs is its pixels: on a screen with two to a point, a view
// in motion was drawn 43 to 65 times a second, and with 1.25 to a point 114 to
// 155 times (measured 2026-12-24, 1440 by 820). Nobody reads a brick while the
// camera moves, so it has fewer then and all of them as soon as it stands.

const STILL_MS = 140, COARSE = 0.625;

// sharpener is told in every frame where the camera is, and answers how many
// pixels to a point to draw with. One jump is not a movement. `until` is when
// to ask again, or 0.
export function sharpener() {
  let was = "", moved = -Infinity, runs = 0;
  return (pose, t, full) => {
    if (pose !== was) { runs = t - moved < STILL_MS ? runs + 1 : 1; was = pose; moved = t; }
    const fast = runs > 1 && t - moved < STILL_MS;
    return { ratio: fast ? Math.min(full, Math.max(1, full * COARSE)) : full, until: fast ? moved + STILL_MS : 0 };
  };
}
