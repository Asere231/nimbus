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
