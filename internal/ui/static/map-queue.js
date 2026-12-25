// The people on the steps: the messages that wait in a queue now. Pure.
//
// The number is the server's own, from the store that keeps the messages (see
// /api/queues). One person is one message, as far as there is room to stand; the
// number is always on the plaque. A queue whose number is not known has nobody
// and no number: an empty line would say that nothing waits.

export const TREADS = 7, TREAD = 0.7;
// The front edge of a tread, counted from the lowest, in metres of the plot.
export const edgeOf = (i) => 6.3 - 1.1 * i;
export const treadAt = (z) => { let up = 0; for (let i = 0; i < TREADS; i++) if (z < edgeOf(i)) up = (i + 1) * TREAD; return up; };

// They are drawn larger than life, or nobody would see them from where a whole
// building is looked at. LINE is how many can stand in line, ASIDE beside it.
export const TALL = 1.7, LINE = 31, ASIDE = 8;
const ROBES = 5;

// spotOf is where the i-th in line stands. The first is at the counter, seven
// come up the steps, and the rest wait in rows before them.
export function spotOf(i) {
  if (i < 7) { const z = -0.8 + i * 1.1; return { x: -6.4 + i * 1.55, z, y: treadAt(z), dx: -0.77, dz: -0.64 }; }
  const n = i - 7, row = Math.floor(n / 8), k = n % 8, left = row % 2 === 1;
  return { x: (left ? -5.4 + k * 1.9 : 7.9 - k * 1.9), z: 7.4 + row * 1.75, y: 0, dx: left ? 1 : -1, dz: 0 };
}

// asideOf is where one stands who was sent away: at the left, in grey.
export const asideOf = (i) => ({ x: -10.5 + (i % 2) * 1.8, z: 5.6 + Math.floor(i / 2) * 1.75, y: 0, dx: 1, dz: 0.2 });

export function peopleOf(w) {
  if (!w) return [];
  const out = [];
  for (let i = 0; i < Math.min(LINE, w.ready); i++) out.push({ ...spotOf(i), who: "citizen" + ((i * 3 + 1) % ROBES) });
  for (let i = 0; i < Math.min(ASIDE, w.dead || 0); i++) out.push({ ...asideOf(i), who: "outcast" });
  return out;
}

// waitingWords is what a plaque says, and the inspector in full.
export function waitingWords(w) { return !w ? "" : [`${w.ready} waiting`, w.dead ? `${w.dead} dead` : ""].filter(Boolean).join(", "); }
export function waitingFact(w) {
  if (!w) return null;
  const all = [`${w.ready} waiting`, `${w.held} with a consumer or not due yet`]; if (w.dead) all.push(`${w.dead} in its dead-letter queue`);
  return ["Messages now", all.join(", "), "counted by the store that keeps them, a moment ago"];
}

// waitingFrom is the server's list by key, and changed whether it says anything new.
export const waitingFrom = (list) => new Map((list || []).filter((w) => w && w.id && Number.isInteger(w.ready)).map((w) => [w.id.toLowerCase(), { ready: w.ready, held: w.held || 0, dead: w.dead || 0 }]));
export const sameNumbers = (a, b) => a.size === b.size && [...a].every(([k, v]) => { const w = b.get(k); return w && w.ready === v.ready && w.held === v.held && w.dead === v.dead; });
