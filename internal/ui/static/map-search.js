// What a search and the filters find. Pure.
//
// Every resource can be found, a network and a subnet as well as a building.
// Until 2026-12-24 only buildings were counted, so "vnet" found none.

import { englishOf, groupOf } from "./map-kinds.js";

const lower = (s) => String(s || "").toLowerCase();

// searchOf gives the resources found, and what is drawn bright: what was
// found, and the places it stands in. It is null when nothing is asked for.
export function searchOf(model, { text, groups, states }) {
  if (!text && !groups.size && !states.size) return null;
  const hits = new Set(), holds = new Set();
  for (const n of model.nodes.values()) {
    if (n.absent || (!n.r && !n.building)) continue;
    const words = [n.name, n.r && n.r.type, n.r && n.r.name, n.building && englishOf(n.kind)];
    if (text && !words.some((w) => w && lower(w).includes(text))) continue;
    if (groups.size && !(n.building && groups.has(groupOf(n.kind)))) continue;
    if (states.size && !(n.building && states.has(n.status.state))) continue;
    if (n.r) hits.add(n.key); else holds.add(n.key); // an outside service is shown and not counted
    for (let p = n.parent; p; p = p.parent) if (!p.building) holds.add(p.key);
  }
  return { hits, bright: (n) => hits.has(n.key) || holds.has(n.key) };
}
