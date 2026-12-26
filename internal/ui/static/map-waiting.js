// When the page asks how many messages wait. The number changes with every
// message and no event says so, so it is asked for: soon after an API call,
// which may have put or taken one, and every few seconds, because a consumer
// over AMQP or a lock that runs out makes no call. It asks nothing while nobody
// looks or there is no queue.

import { waitingFrom, sameNumbers } from "./map-queue.js";

export const SOON = 250, AGAIN = 2500;

// `ask` gives the server's list, or null when it did not answer. `wanted` says
// whether anybody looks at a queue. `changed` is given the new numbers.
export function counter({ ask, wanted, changed, set = setTimeout, clear = clearTimeout, clock = () => performance.now() }) {
  let numbers = new Map(), timer = null, due = Infinity, asking = false;
  async function count() {
    timer = null; due = Infinity;
    if (!wanted()) return;
    asking = true;
    const list = await ask().catch(() => null);
    asking = false;
    // No answer is no number. The last one would be told as if it were now.
    const now = waitingFrom(list);
    if (!sameNumbers(now, numbers)) { numbers = now; changed(now); }
    within(AGAIN);
  }
  // within asks in at most that long, and never puts off what is due before.
  function within(ms) {
    const at = clock() + ms;
    if (asking || !wanted() || (timer !== null && due <= at)) return;
    if (timer !== null) clear(timer);
    due = at; timer = set(count, ms);
  }
  return { within };
}
