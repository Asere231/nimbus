// Which recorded events the map can show moving, and between what. Pure.
//
// Nimbus routes no packets, so there is no network traffic to show and the
// map says so. What it has is a record of every API call it answered and of
// the deliveries it made itself: an event to a queue, a log to a bucket. A
// courier moves for one of those and for nothing else.
//
// Who made a call is in the record only where the credential proves it: the call
// of a function, an instance or a service, sent with what Nimbus gave to that one
// alone. Its courier goes on from there to what was called. Every other call
// starts at the city's gate. Where it ends is the resource the record names; when it names none --
// every EC2 and IAM call posts to "/" -- the courier stops at the gate too.

import { tableOf } from "./map-clouds.js";

const DELIVERIES = new Set(["push", "notification", "delivery", "destination", "notify", "replication"]);

export function courierFor(e, model) {
  // That a function ran is no journey of its own: see raceFor.
  if (!e || e.kind !== "request" || e.action === "invoke") return null;
  const table = tableOf(e.cloud);
  // Where a request was passed on to running code, the record says to whose.
  const reached = e.resourceId ? model.byName(e.resourceId) : null;
  const to = reached || nearest(model, table.eventNames(e));
  const sender = DELIVERIES.has(e.action) ? table.eventSender(e) : e.callerId;
  const from = sender ? model.byName(sender) : null;
  const failed = e.status >= 400;
  return {
    to: to && model.nodes.has(to) ? to : null,
    from: from && model.nodes.has(from) ? from : null,
    cloud: e.cloud,
    // Who called, by its credential. What the map does not hold is not said.
    caller: !DELIVERIES.has(e.action) && from && model.nodes.has(from) ? from : null,
    delivery: DELIVERIES.has(e.action),
    read: !DELIVERIES.has(e.action) && /^(GET|HEAD)$/.test(e.method || ""),
    failed,
    text: `${e.method || "call"} ${e.status || ""}`.trim(),
  };
}

// raceFor is the function that ran, when an event is the record of a run. Its
// chariot goes round then and at no other time.
export function raceFor(e, model) {
  if (!e || e.kind !== "request" || !e.resourceId) return null;
  const n = model.nodes.get(model.byName(e.resourceId));
  return n && n.kind === "racecourse" ? n.key : null;
}

// wayOf is where a courier goes: a way between two places, or "gate" for one of
// them. A caller nobody knows comes in from the sea.
export const wayOf = (c) => (c.from ? [c.from, c.to || "gate"] : ["sea", c.to || "gate"]);

// nearest is the resource a path names, or the closest thing above it that
// the path also names: a call to .../storageAccounts/st/listKeys is a call to
// st. The path is only ever shortened, never completed.
function nearest(model, names) {
  const found = new Set();
  for (const name of names) {
    let id = String(name || "").replace(/\/+$/, "");
    while (id) {
      const key = model.byName(id);
      if (key) { found.add(key); break; }
      const cut = id.lastIndexOf("/");
      if (cut <= 0) break;
      id = id.slice(0, cut);
    }
  }
  // Two readings of one path that both match is not an answer.
  return found.size === 1 ? [...found][0] : null;
}

// cityOf is whose gate a courier waits at when its call names no resource.
export function gateOf(model, cloud) {
  return model.empire.children.find((c) => c.cloud === cloud && !c.outlying) ||
    model.empire.children.find((c) => c.cloud === cloud) || null;
}
