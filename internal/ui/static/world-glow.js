// The light round the foot of every resource in the 3D world: how one tells a
// resource from the houses that are only scenery. Pure.

import { tableOf } from "./map-clouds.js";

const FAILED = 0xff4a3d, STILL = 0xb9b2ad;

// glowOf is its cloud's colour, red for what has failed and grey for what has
// been stopped.
export function glowOf(n) {
  const state = n.status && n.status.state;
  return state === "failed" ? FAILED : state === "stopped" ? STILL : tableOf(n.cloud).GLOW;
}
export const GLOW_WORDS = { failed: FAILED, stopped: STILL };

// ---- columns of light ----
// Over what has failed, is being built or is stopped stands a column of light,
// so that it is found from above among a hundred others. Its height is in
// pixels from far off, the worst the highest. The colour never says it alone:
// each has a sign of its own at the top.
export const COLUMNS = {
  failed: { color: 0xff3b2e, ink: 0xb3261e, px: 132, sign: "cross", rank: 0 },
  creating: { color: 0xffb21c, ink: 0x8f5c08, px: 96, sign: "dots", rank: 1 },
  stopped: { color: 0x9b93a6, ink: 0x5b5360, px: 70, sign: "bars", rank: 2 },
};
const LEAST = 34;                       // metres, from close by
export const columnOf = (n) => (n.building && n.r && !n.r.ghost && !n.absent && COLUMNS[n.status.state]) || null;
// columnHeight is in metres, for so many metres to a pixel.
export const columnHeight = (c, mpp) => Math.max((LEAST * c.px) / COLUMNS.failed.px, c.px * mpp);
