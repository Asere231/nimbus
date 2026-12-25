// The people on the steps are the messages that wait, and nobody else.
import { test } from "node:test";
import assert from "node:assert/strict";
import { peopleOf, spotOf, asideOf, treadAt, waitingWords, waitingFact, waitingFrom, sameNumbers, LINE, ASIDE } from "../../internal/ui/static/map-queue.js";
import { counter, SOON, AGAIN } from "../../internal/ui/static/map-waiting.js";
import { modelOf } from "../../internal/ui/static/world-models.js";
import { FOLK } from "../../internal/ui/static/world-life.js";

test("one person is one message, as far as there is room, and the number is always said", () => {
  for (const n of [0, 1, 2, 6, 7, 8, 19, 20, LINE]) assert.equal(peopleOf({ ready: n, held: 0, dead: 0 }).length, n, n + " messages");
  assert.equal(peopleOf({ ready: 4000, held: 0, dead: 0 }).length, LINE); assert.equal(waitingWords({ ready: 4000, held: 3, dead: 0 }), "4000 waiting");
  assert.equal(waitingWords({ ready: 0, held: 0, dead: 0 }), "0 waiting", "nought is a number");
  // Who is with a consumer has left the line, and the inspector says so.
  assert.equal(peopleOf({ ready: 2, held: 9, dead: 0 }).length, 2); assert.match(waitingFact({ ready: 2, held: 9, dead: 0 })[1], /^2 waiting, 9 with a consumer or not due yet$/);
  const dead = peopleOf({ ready: 1, held: 0, dead: 3 }); assert.equal(dead.filter((p) => p.who === "outcast").length, 3); assert.equal(waitingWords({ ready: 1, held: 0, dead: 3 }), "1 waiting, 3 dead");
  assert.equal(peopleOf({ ready: 0, held: 0, dead: 99 }).length, ASIDE); assert.match(waitingFact({ ready: 1, held: 0, dead: 3 })[1], /3 in its dead-letter queue/);
});

test("a queue whose number is not known has nobody and no number", () => {
  assert.deepEqual(peopleOf(undefined), []); assert.equal(waitingWords(undefined), ""); assert.equal(waitingFact(undefined), null);
  const m = waitingFrom([{ id: "/A/Q", ready: 0, held: 0 }, { id: "x" }, null, { ready: 3 }]);
  assert.deepEqual([...m], [["/a/q", { ready: 0, held: 0, dead: 0 }]]); assert.equal(waitingFrom(null).size, 0);
  assert.ok(sameNumbers(m, waitingFrom([{ id: "/a/q", ready: 0 }]))); for (const other of [{ ready: 1 }, { ready: 0, held: 1 }, { ready: 0, dead: 1 }]) assert.ok(!sameNumbers(m, waitingFrom([{ id: "/a/q", ...other }])));
});

test("they stand on the steps and before them, each on a spot of its own, and on their plot", () => {
  const all = [...Array.from({ length: LINE }, (_, i) => spotOf(i)), ...Array.from({ length: ASIDE }, (_, i) => asideOf(i))];
  for (const [i, a] of all.entries()) { assert.ok(Math.abs(a.x) <= 11.4 && Math.abs(a.z) <= 11.4, `${i} is off the plot`); for (const b of all.slice(i + 1)) assert.ok(Math.hypot(a.x - b.x, a.z - b.z) > 1.6, i + " shares a spot"); }
  // The feet of each are on what the model has there.
  const g = modelOf("steps", 0x7b93a4), top = (x, z) => { let up = 0; const p = g.position, ix = g.index; const tri = ix ? ix.length : p.length / 3; for (let t = 0; t < tri; t += 3) { const v = [0, 1, 2].map((k) => { const j = (ix ? ix[t + k] : t + k) * 3; return [p[j], p[j + 1], p[j + 2]]; }); const [a, b, c] = v, d = (b[2] - c[2]) * (a[0] - c[0]) + (c[0] - b[0]) * (a[2] - c[2]); if (Math.abs(d) < 1e-6) continue; const u = ((b[2] - c[2]) * (x - c[0]) + (c[0] - b[0]) * (z - c[2])) / d, w = ((c[2] - a[2]) * (x - c[0]) + (a[0] - c[0]) * (z - c[2])) / d, q = 1 - u - w; if (u < 0 || w < 0 || q < 0) continue; const y = u * a[1] + w * b[1] + q * c[1]; if (y < 5.2) up = Math.max(up, y); } return up; };
  for (let i = 0; i < LINE; i++) { const s = spotOf(i); assert.ok(Math.abs(top(s.x, s.z) - s.y) < 0.25, `${i} has his feet at ${s.y}, and the stone is at ${top(s.x, s.z)}`); }
  assert.ok(treadAt(-3) > treadAt(3) && treadAt(9) === 0);
  for (const p of peopleOf({ ready: LINE, held: 0, dead: ASIDE })) if (p.who !== "outcast") assert.ok(FOLK.includes(p.who)); else assert.ok(modelOf("outcast", 0).position.length > 0);
});

const world = () => {
  const w = { t: 0, jobs: [], asked: 0, list: [], told: [], look: true };
  w.c = counter({ ask: async () => { w.asked++; if (w.list instanceof Error) throw w.list; return w.list; }, wanted: () => w.look, changed: (m) => w.told.push([...m]), clock: () => w.t, set: (fn, ms) => { const j = { fn, at: w.t + ms }; w.jobs.push(j); return j; }, clear: (j) => { w.jobs = w.jobs.filter((x) => x !== j); } });
  w.go = async (ms) => { const end = w.t + ms; for (;;) { w.jobs.sort((a, b) => a.at - b.at); const j = w.jobs[0]; if (!j || j.at > end) break; w.jobs.shift(); w.t = j.at; await j.fn(); } w.t = end; };
  return w;
};

test("it asks soon after a call, now and then after that, and one question at a time", async () => {
  const w = world(); w.list = [{ id: "q", ready: 1, held: 0 }]; w.c.within(0); await w.go(0);
  assert.equal(w.asked, 1); assert.deepEqual(w.told, [[["q", { ready: 1, held: 0, dead: 0 }]]]);
  await w.go(AGAIN * 3); assert.equal(w.asked, 4); assert.equal(w.told.length, 1, "the same number is not told again");
  // A call every 50 ms does not put the question off for ever.
  const before = w.asked; for (let i = 0; i < 40; i++) { w.c.within(SOON); await w.go(50); } assert.ok(w.asked - before >= 6 && w.asked - before <= 9, w.asked - before + " in two seconds"); assert.equal(w.jobs.length, 1);
});

test("nobody looks, nothing is asked; no answer is no number", async () => {
  const w = world(); w.list = [{ id: "q", ready: 5, held: 0 }]; w.look = false; w.c.within(0); await w.go(9000); assert.equal(w.asked, 0);
  w.look = true; w.c.within(0); await w.go(0); assert.equal(w.told.length, 1); w.list = new Error("gone"); await w.go(AGAIN); assert.deepEqual(w.told.at(-1), []);
  w.look = false; const n = w.asked; await w.go(AGAIN * 8); assert.equal(w.asked, n, "it stops at once");
  w.look = true; w.list = [{ id: "q", ready: 6, held: 0 }]; w.c.within(0); await w.go(0); assert.deepEqual(w.told.at(-1), [["q", { ready: 6, held: 0, dead: 0 }]], "and goes on");
});
