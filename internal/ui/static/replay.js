// Rebuilding the graph as it stood partway through a run.
//
// The whole timeline rests on one property of core.Event: a resource event
// carries the id, type, name and parent of what changed. That is everything a
// card needs, so a run can be replayed from its events alone -- including the
// resources it created and then destroyed, which are not in the store any
// more and cannot be looked up.
//
// What an event does NOT carry is the resource body or its backing tier. Both
// are taken from the live store when the resource still exists, so replaying
// a run that built what is on screen gives the real thing; anything since
// deleted gets a plain card, correctly labelled, with no body to inspect.
//
// Pure: no DOM, no fetch. Tested by node.

// steps returns the events a scrubber moves through -- the ones that changed
// something, in the order they happened.
export function steps(events) {
  return (events || []).filter((e) => e.kind === "resource" || e.kind === "reset");
}

// stateAt returns the resource map as it stood after applying the first
// `count` steps. `live` is the current store, used to fill in bodies, and
// `baseline` is what already existed when the run began -- without it a
// replay starts from an empty world, so everything the run created floats
// with no resource group or subscription around it.
export function stateAt(events, count, live = new Map(), baseline = []) {
  const out = new Map();
  for (const r of baseline || []) {
    const key = String(r.id || "").toLowerCase();
    if (key) out.set(key, live.get(key) || card(r));
  }
  const list = steps(events);
  for (const e of list.slice(0, Math.max(0, count))) {
    if (e.kind === "reset") {
      out.clear();
      continue;
    }
    const key = String(e.resourceId || "").toLowerCase();
    if (!key) continue;
    if (e.action === "delete") {
      out.delete(key);
      continue;
    }
    out.set(key, live.get(key) || card({
      cloud: e.cloud, id: e.resourceId, type: e.resourceType,
      name: e.name, parentId: e.parentId,
    }, e.time));
  }
  return out;
}

// startOf is what existed when a run began: the server's own list, and what
// the live store knows to be older than the run. The server reads its list off
// the last thousand events, and on one that has been in use for a while the
// older creations have gone out of that record.
//
// A cloud's root -- the subscription, the account, the project -- was there
// before anything a run could do, also when the run is the one the server
// started in and its record holds the root's creation. Only a delete or a reset
// in the run itself takes it away.
export function startOf(run, live, isRoot = () => false) {
  const out = (run.baseline || []).slice(), known = new Set(out.map((r) => String(r.id || "").toLowerCase())), start = new Date(run.start).getTime();
  const add = (r, key) => { if (key && !known.has(key)) { known.add(key); out.push(r); } };
  for (const [key, r] of live) if (isRoot(r.type, r.cloud) || new Date(r.createdAt).getTime() < start) add(r, key);
  return out;
}

// groundOf is everything a run ever held, for a view that lays the ground out
// once and then builds on it. goneAt is what had been deleted by a step.
export function groundOf(events, live, baseline) {
  const out = new Map();
  const put = (r, when) => { const key = String(r.id || "").toLowerCase(); if (key && !out.has(key)) out.set(key, live.get(key) || card(r, when)); };
  for (const r of baseline || []) put(r);
  for (const e of steps(events)) {
    if (e.kind === "resource") put({ cloud: e.cloud, id: e.resourceId, type: e.resourceType, name: e.name, parentId: e.parentId }, e.time);
  }
  return out;
}

export function goneAt(events, count) {
  const gone = new Set();
  for (const e of steps(events).slice(0, Math.max(0, count))) {
    if (e.kind === "reset") { gone.clear(); continue; }
    const key = String(e.resourceId || "").toLowerCase();
    if (e.action === "delete") gone.add(key); else gone.delete(key);
  }
  return gone;
}

// card is the stand-in for a resource that is not in the store any more:
// built from what the event or the baseline knows about it.
//
// Nothing in either says which backing tier it had. "state" is the honest
// answer for something we can no longer look up, and it is also the tier
// that draws as a dashed outline, which reads correctly as "this is gone".
function card(r, when) {
  return {
    cloud: r.cloud || "azure",
    id: r.id,
    type: r.type || "",
    name: r.name || "",
    parentId: r.parentId || "",
    location: "",
    backing: "state",
    body: {},
    unrecorded: true,
    createdAt: when || null,
    updatedAt: when || null,
  };
}

// CALL_WINDOW is how far either side of a step callFor will look.
const CALL_WINDOW = 2000;

// callFor returns the API call that caused step `i` -- which is the NEXT
// request event, not the previous one.
//
// That is backwards from how it reads, and it cost a wrong answer on screen
// before it was noticed. A resource event is published by the store in the
// middle of handling a request, while the request event is published by
// ServeHTTP once the response has been written and its duration is known
// (internal/azure/server.go). So the PUT that created a resource is logged
// microseconds AFTER the creation it caused, and looking backwards finds
// whatever the client happened to ask for beforehand.
//
// Nothing is shown when there is no request close by: a change can come from
// inside Nimbus rather than off the wire -- the default subscription at
// startup, or the cluster watcher mirroring a pod -- and those genuinely
// have no call behind them.
// Order comes from the ARRAY, not from the timestamps. The server sorts a
// run's events with nanosecond precision, and a JavaScript Date keeps only
// milliseconds -- three creates inside the same millisecond all compare
// equal, which put the route table's PUT under the creation of the NSG.
// Timestamps are still used for the window, where a millisecond does not
// matter.
export function callFor(events, i) {
  const list = steps(events);
  if (!list.length) return null;
  const step = list[Math.min(Math.max(i, 0), list.length - 1)];
  const from = events.indexOf(step);
  if (from < 0) return null;
  const when = new Date(step.time).getTime();
  for (let k = from + 1; k < events.length; k++) {
    const e = events[k];
    // That a function ran is a record beside the call, not the call.
    if (e.kind !== "request" || e.action === "invoke") continue;
    if (new Date(e.time).getTime() - when > CALL_WINDOW) break;
    return e;
  }
  return null;
}

// markText names a command `nimbus run` marked, and how it ended. One still
// running, or whose wrapper was killed, has no status.
export function markText(mark) {
  return mark.name + (Number.isInteger(mark.exit) ? ` (exit ${mark.exit})` : "");
}

// summarise is the one-line description of a run for the picker.
export function summarise(run) {
  const start = new Date(run.start);
  const secs = Math.max(0, Math.round((new Date(run.end) - start) / 1000));
  const parts = [];
  if (run.created) parts.push(`${run.created} created`);
  if (run.updated) parts.push(`${run.updated} updated`);
  if (run.deleted) parts.push(`${run.deleted} deleted`);
  const marks = (run.marks || []).map(markText).join(" + ");
  return `${start.toLocaleTimeString([], { hour12: false })} · ${marks ? marks + " · " : ""}${parts.join(", ") || "no changes"} · ${secs}s`;
}
