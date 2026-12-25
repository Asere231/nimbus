// How many of something a resource stands for, and how large one of them is.
// Pure.
//
// Both are read from a field of the resource, or from a machine's name where
// the cloud documents what its parts mean. What says neither is one, and of
// the usual size: nothing is worked out from anything else. Which fields those
// are is in each cloud's own table: COUNTS and SIZE.

import { tableOf } from "./map-clouds.js";

const at = (o, path) => path.split(".").reduce((v, k) => (v === null || v === undefined ? undefined : v[k]), o);

const SIZES = ["small", "medium", "large", "very large"];
const tier = (n) => (n <= 1 ? 0 : n < 8 ? 1 : n < 24 ? 2 : 3);

export function scaleOf(r) {
  const type = String(r.type || "").toLowerCase(), b = r.body || {}, t = tableOf(r.cloud), out = { count: null, countField: "", size: null, sizeWord: "", sizeField: "" };
  const how = (t.COUNTS || []).find(([re]) => re.test(type));
  if (how) {
    const v = at(b, how[1]), n = typeof v === "string" && /^\d+$/.test(v) ? Number(v) : v;
    if (Number.isInteger(n) && n >= 0) { out.count = n; out.countField = how[1]; if (how[2]) out.countWord = how[2]; }
  }
  const large = (t.SIZE || {})[type], v = large && at(b, large[0]), cores = v && large[1](v);
  if (cores) { out.size = tier(cores); out.sizeWord = SIZES[out.size]; out.sizeField = large[0]; }
  return out;
}

// standing is where that many stand on one plot, in metres from its middle, and
// how large each is made. Past nine they could not be told apart: then nine
// stand there and the number is on the plaque.
export const MOST = 9;
export function standing(count) {
  const n = Math.max(1, Math.min(MOST, count || 1));
  if (n === 1) return [{ x: 0, y: 0, k: 1 }];
  if (n <= 4) { const d = 6.3; return [[-d, n === 2 ? 0 : -d], [d, n === 2 ? 0 : -d], ...(n === 3 ? [[0, d]] : [[-d, d], [d, d]])].slice(0, n).map(([x, y]) => ({ x, y, k: 0.5 })); }
  const out = []; for (const y of [-8.4, 0, 8.4]) for (const x of [-8.4, 0, 8.4]) out.push({ x, y, k: 0.33 });
  return out.slice(0, n);
}
