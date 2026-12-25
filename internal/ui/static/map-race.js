// A race on a function's course: seven laps when Nimbus has recorded that the
// function ran, and an empty track at any other time. Pure.
//
// The laps take the same time whatever the function did. How long it ran is a
// number in the activity feed, and is not acted out.

export const LAPS = 7, LAP_MS = 900, RACE_MS = LAPS * LAP_MS;

// The course round the spine, in metres from the middle of the plot: two
// straights, and a turn at each end, tight before the gates.
const L = 8.9, WEST = -6, EAST = 2.9, R = 3.5, TIGHT = 1.7, long = Math.PI * R, short = Math.PI * 2.7, ROUND = 2 * L + long + short;

// startOf is when the race on a course began, for a run recorded `now`. While
// the team is out it goes on from where it is, for seven more laps.
export function startOf(since, now) {
  return since !== undefined && now - since < RACE_MS ? now - ((now - since) % LAP_MS) : now;
}

// lapAt is where the team is and which way it runs, `ms` after the start, or
// null when the race is over.
export function lapAt(ms) {
  if (!(ms >= 0) || ms >= RACE_MS) return null;
  // Off from a stand, and in at a trot.
  const k = ms / RACE_MS, eased = k < 0.06 ? (k * k) / 0.12 : k > 0.94 ? 0.94 - (1 - k) ** 2 / 0.12 : k - 0.03, whole = 0.94;
  let d = ((Math.min(eased, whole) / whole) * LAPS * ROUND) % ROUND;
  if (d < L) return { x: WEST + d, z: R, dx: 1, dz: 0 };
  d -= L;
  if (d < long) { const a = Math.PI / 2 - d / R; return { x: EAST + Math.cos(a) * R, z: Math.sin(a) * R, dx: Math.sin(a), dz: -Math.cos(a) }; }
  d -= long;
  if (d < L) return { x: EAST - d, z: -R, dx: -1, dz: 0 };
  const a = ((d - L) / short) * Math.PI, dx = -Math.cos(a) * TIGHT, dz = Math.sin(a) * R, n = Math.hypot(dx, dz) || 1;
  return { x: WEST - Math.sin(a) * TIGHT, z: -Math.cos(a) * R, dx: dx / n, dz: dz / n };
}
