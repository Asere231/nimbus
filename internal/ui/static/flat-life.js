// What moves on the map and stands for nothing: waves, ships, gulls, people in
// the streets, smoke. Pure: every position is worked out from the time, so
// stopping the clock stops all of it.
//
// None of it is data, the legend says so, and it is made so that it cannot be
// taken for data: people keep to one street, and nobody walks from one
// resource to another. What a resource really did is a rider, which is
// map-traffic.js.

import { hash32 } from "./map-geo.js";
import { BLOCK, STREET } from "./flat-layout.js";

const part = (key, seed) => hash32(key, seed) / 2 ** 32;
// there and back again, 0 to 1 to 0
const pace = (t) => { const k = ((t % 2) + 2) % 2; return k < 1 ? k : 2 - k; };

export const MOST_PEOPLE = 90;

export function lifeOf(model) {
  const e = model.empire, quay = model.quay;
  const crests = [], ships = [], gulls = [], people = [];
  // Waves lie off both shores, thicker near them.
  const reach = Math.min(70, Math.max(e.w, e.h) + 14);
  for (let i = 0; i < 150; i++) {
    const along = 8 - part("wave", 2 * i) * reach, off = quay + 0.9 + part("wave", 2 * i + 1) ** 1.6 * 13;
    crests.push({ x: i % 2 ? along : off, y: i % 2 ? off : along, beat: part("wave", 900 + i), slow: 3.5 + part("wave", 1200 + i) * 3 });
  }
  for (const [axis, size] of [["y", e.w], ["x", e.h]]) {
    for (let i = 0; i < 2; i++) {
      ships.push({ axis, picture: i ? "galley" : "ship", off: quay + 3.4 + i * 2.6, from: 2 + i * 2, to: -Math.min(40, size) - 2, takes: 90 + i * 45, beat: part(axis, i) * 2 });
    }
  }
  for (let i = 0; i < 5; i++) {
    const near = -part("gull", i) * Math.min(30, Math.max(e.w, e.h)), out = quay + 1.5 + part("gull", 20 + i) * 4;
    gulls.push({ x: i % 2 ? near : out, y: i % 2 ? out : near, r: 1 + part("gull", 40 + i), takes: 14 + 8 * part("gull", 60 + i), up: 70 + 50 * part("gull", 80 + i) });
  }
  // People: a few to each district and ward, on the streets between blocks.
  const walk = (n) => {
    if (n.absent) return;
    if (!n.building && n.streets && n.side) {
      const lines = Math.floor((n.side - 1) / BLOCK), step = BLOCK + STREET, m = n.margin;
      const long = n.w - 2 * m;
      const many = Math.min(4, 1 + Math.floor(n.children.length / 4));
      for (let i = 0; i < many && n.children.length && people.length < MOST_PEOPLE; i++) {
        const k = Math.floor(part(n.key, 300 + i) * (lines + 2)), across = part(n.key, 310 + i) < 0.5;
        // Either between two rows of blocks, or along the edge of the land.
        const at = k === 0 ? m / 2 : k > lines ? n.w - m / 2 : m + k * step - STREET / 2;
        const a = m / 2 + part(n.key, 320 + i) * long * 0.4, b = n.w - m / 2 - part(n.key, 330 + i) * long * 0.3;
        people.push({ key: n.key, picture: "citizen" + Math.floor(part(n.key, 340 + i) * 5), across, at: (across ? n.y : n.x) + at, a: (across ? n.x : n.y) + a, b: (across ? n.x : n.y) + b, takes: (b - a) * (2.6 + part(n.key, 350 + i)), beat: part(n.key, 360 + i) * 2 });
      }
    }
    for (const c of n.children) walk(c);
  };
  for (const c of e.children) walk(c);
  return { crests, ships, gulls, people };
}

// Where each is at a time in seconds.
export function crestAt(c, t) {
  const k = ((t / c.slow + c.beat) % 1 + 1) % 1;
  return { x: c.x - k * 0.5, y: c.y + k * 0.5, alpha: Math.sin(k * Math.PI) * 0.85 };
}
export function shipAt(s, t) {
  const run = t / s.takes + s.beat, k = pace(run), along = s.from + (s.to - s.from) * k;
  const back = ((run % 2) + 2) % 2 >= 1;
  // Along y the way out goes to the left of the screen, along x to the right.
  return { x: s.axis === "y" ? along : s.off, y: s.axis === "y" ? s.off : along, bob: Math.sin(t * 1.3 + s.off) * 2, left: (s.axis === "y") !== back };
}
export function gullAt(g, t) {
  const a = (t / g.takes) * Math.PI * 2;
  return { x: g.x + Math.cos(a) * g.r, y: g.y + Math.sin(a) * g.r, up: g.up + Math.sin(t * 0.7 + g.r) * 8, flap: 0.6 + 0.4 * Math.abs(Math.sin(t * 3 + g.x)) };
}
export function personAt(p, t) {
  const k = pace(t / p.takes + p.beat), at = p.a + (p.b - p.a) * k;
  return { x: p.across ? at : p.at, y: p.across ? p.at : at, up: Math.abs(Math.sin(t * 5 + p.beat * 9)) * 1.5 };
}
// puffAt is one of three puffs rising over a chimney.
export function puffAt(key, i, t) {
  const k = ((t / 4 + i / 3 + part(key, 7)) % 1 + 1) % 1;
  return { up: k * 44, side: Math.sin(k * 3 + i) * 5 + k * 8, size: 0.35 + k * 0.75, alpha: 0.5 * (1 - k) * Math.min(1, k * 6) };
}
