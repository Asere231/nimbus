// From a flat map of resources to an empire: which city, which walls, which
// district, which building. Pure.
//
//   city      a subscription, an account or a project
//   network   the walls: a VNet or a VPC
//   district  a subnet
//   ward      the commons: everything that names no subnet, by resource group
//             where a cloud has those
//
// A resource stands in a district only when it SAYS so. One that names no
// subnet stands in the commons, one that names a network and no subnet stands
// inside the walls and outside every district, and one whose subnet is not
// here stands in the commons with a note. Nothing is placed by guessing.
//
// Every resource in the map is counted exactly once: as a building, as a
// piece of land, or as one of the `unseen` that exist only so an API has
// something to address. test/ui/map-model.test.js pins that sum.

import { isRoot, isPassthrough, groupType, networkShape, displayName } from "./types.js";
import { networkKeyOf } from "./network.js";
import { tableOf, kindOf, statusOf, CLOUD_ORDER } from "./map-clouds.js";
import { ZONES } from "./map-kinds.js";

const lower = (s) => String(s || "").toLowerCase();

//
// `present` is for replaying a run: the ground is laid out for everything the
// run ever held, so that nothing moves from step to step, and what is not
// there yet, or no longer, is marked absent -- not drawn, listed or counted.
export function buildModel(resources, { present = null } = {}) {
  const nodes = new Map();
  const unseen = [];
  const empire = { key: "empire", kind: "empire", r: null, name: "Empire", children: [], parent: null };
  nodes.set(empire.key, empire);

  const add = (parent, node) => {
    node.children = [];
    node.parent = parent;
    parent.children.push(node);
    nodes.set(node.key, node);
    return node;
  };
  const land = new Map(); // resource key -> the land node it is

  // Land first, so that a building can find where it stands whatever order
  // the resources came in. Keys are sorted for the same reason.
  const all = [...resources.entries()].sort((a, b) => (a[0] < b[0] ? -1 : 1));
  const typeIs = (r, t) => Boolean(t) && lower(r.type) === t;

  for (const [key, r] of all) {
    if (isRoot(r.type, r.cloud)) {
      land.set(key, add(empire, { key, kind: "city", r, cloud: r.cloud, name: displayName(r) }));
    }
  }

  // up walks to the nearest ancestor that satisfies `want`.
  const up = (r, want) => {
    let id = lower(r.parentId);
    for (let guard = 0; id && guard < 16; guard++) {
      const p = resources.get(id);
      if (!p) return null;
      if (want(p)) return p;
      id = lower(p.parentId);
    }
    return null;
  };

  // A resource whose parents lead to no root is not put in one city of
  // several: it gets a settlement of its own, labelled so.
  const cityOf = (r) => {
    const root = up(r, (p) => isRoot(p.type, p.cloud));
    const found = root && land.get(lower(root.id));
    if (found) return found;
    // With one city in its cloud there is nowhere else it could belong.
    const cities = empire.children.filter((c) => c.r && c.cloud === r.cloud);
    if (cities.length === 1) return cities[0];
    const key = "outlying:" + r.cloud;
    return nodes.get(key) || add(empire, {
      key, kind: "city", r: null, cloud: r.cloud, outlying: true,
      name: `${tableOf(r.cloud).TITLE || r.cloud}: no parent reported`,
    });
  };

  for (const [key, r] of all) {
    if (typeIs(r, (networkShape(r.cloud) || {}).networkType)) {
      land.set(key, add(cityOf(r), { key, kind: "network", r, cloud: r.cloud, name: displayName(r) }));
    } else if (typeIs(r, groupType(r.cloud))) {
      land.set(key, add(cityOf(r), { key, kind: "ward", r, cloud: r.cloud, name: displayName(r) }));
    }
  }
  const strandedSubnets = new Set();
  for (const [key, r] of all) {
    const shape = networkShape(r.cloud);
    if (!shape || !typeIs(r, shape.subnetType)) continue;
    const net = land.get(networkKeyOf(r, resources, shape));
    if (net) land.set(key, add(net, { key, kind: "district", r, cloud: r.cloud, name: displayName(r) }));
    else strandedSubnets.add(key);
  }

  const wardOf = (r) => {
    const group = up(r, (p) => typeIs(p, groupType(p.cloud)));
    if (group && land.has(lower(group.id))) return land.get(lower(group.id));
    const city = cityOf(r);
    const key = "commons:" + city.key;
    return nodes.get(key) || add(city, { key, kind: "ward", r: null, cloud: r.cloud, name: "Commons" });
  };

  // The names a place may be given by: an ID, or the other ways a cloud
  // writes the same one.
  const alias = new Map();
  for (const [key, r] of all) for (const a of tableOf(r.cloud).aliases(r)) alias.set(lower(a), key);
  const has = (id) => resources.has(id) || alias.has(id);
  const find = (cloud, text) => {
    const id = tableOf(cloud).resolve(String(text), has);
    return id ? (resources.has(id) ? id : alias.get(id)) : null;
  };

  const placeFor = (r) => {
    const table = tableOf(r.cloud);
    const direct = table.placeOf(r);
    if (direct) {
      const key = find(r.cloud, direct[0]);
      if (key && land.has(key)) return { land: land.get(key), field: direct[1] };
      return { missing: String(direct[0]), field: direct[1] };
    }
    for (const [id, field] of table.followPlace(r)) {
      const via = resources.get(find(r.cloud, id) || "");
      const next = via && table.placeOf(via);
      const key = next && find(r.cloud, next[0]);
      if (key && land.has(key)) return { land: land.get(key), field: `${field}, then ${next[1]}` };
    }
    return null;
  };

  const buildings = new Map();
  for (const [key, r] of all) {
    if (land.has(key)) continue;
    const office = tableOf(r.cloud).officeOf(r);
    if (isPassthrough(r.type, r.cloud) && !office) { unseen.push(r); continue; }
    const kind = kindOf(r);
    buildings.set(key, { key, kind, r, cloud: r.cloud, name: office || displayName(r), status: statusOf(r), building: true });
  }

  // A part of something -- a container in a storage account, a pod in a
  // cluster -- stands in its owner's courtyard.
  const attach = (node) => {
    if (node.parent) return node;
    const r = node.r;
    const place = strandedSubnets.has(node.key) ? { missing: "its network" } : placeFor(r);
    // Nothing can be said from a body that nobody has.
    const unknown = r.ghost ? "planned: where it will stand is known once it is created"
      : r.unrecorded ? "its settings are not on record any more, so where it stood is not known" : "";
    if (place && place.missing && !unknown) node.note = `${place.missing} is not in this Nimbus`;
    if (place && place.land) {
      node.why = `stands here because of ${place.field}`;
      node.placed = place.land.kind;
      return add(place.land, node);
    }
    const owner = up(r, (p) => !isPassthrough(p.type, p.cloud));
    const yard = owner && buildings.get(lower(owner.id));
    if (yard && yard !== node) {
      node.why = `part of ${yard.name}`;
      return add(attach(yard), node);
    }
    const zone = ZONES[node.kind];
    if (zone) {
      node.zone = zone;
      node.why = zone === "shore" ? "on the shore, facing the internet" : "beyond the walls";
      return add(cityOf(r), node);
    }
    // A child of a network that is not a subnet stands inside the walls.
    const inLand = owner && land.get(lower(owner.id));
    if (inLand && (inLand.kind === "network" || inLand.kind === "district")) {
      node.why = `belongs to ${inLand.name}`;
      return add(inLand, node);
    }
    node.why = unknown || "names no subnet, so it stands in the commons";
    return add(wardOf(r), node);
  };
  for (const node of buildings.values()) attach(node);

  const book = addressBook(alias);
  addInns(nodes, add, buildings, book);

  empire.children.sort((a, b) => CLOUD_ORDER.indexOf(a.cloud) - CLOUD_ORDER.indexOf(b.cloud) ||
    Number(Boolean(a.outlying)) - Number(Boolean(b.outlying)) || (a.key < b.key ? -1 : 1));
  // byName is an exact name and nothing else, for matching an event's path.
  const byName = (id) => (resources.has(lower(id)) ? lower(id) : alias.get(lower(id)) || null);
  const model = { empire, nodes, hidden: unseen, resources, find, byName, addressesIn: book.inText, stepped: Boolean(present) };
  settle(model, present);
  return model;
}

// settle says what is there and counts it. Nothing else depends on the step of
// a replay: not where a thing stands, nor which land it is on.
function settle(model, present) {
  const { empire, nodes } = model;
  if (present) {
    for (const n of nodes.values()) {
      if (!n.r) continue;
      n.absent = !present(n.key);
      // A run records that something changed, not what state it was in.
      if (n.building) n.status = { state: "none", text: "not recorded for this moment", field: "" };
    }
    // What stands for no resource is there when something in it is.
    const any = (n) => {
      let some = Boolean(n.r) && !n.absent;
      for (const c of n.children) some = any(c) || some;
      if (!n.r) n.absent = !some && n !== empire;
      return some;
    };
    any(empire);
  }
  // The number of resources in every place, its own included, and how many of
  // them have failed or are being built. A run being replayed has no states.
  const count = (n) => {
    const real = Boolean(n.r) && !n.r.ghost && !n.absent, state = real && !present ? (n.status || statusOf(n.r)).state : "";
    n.count = real ? 1 : 0; n.failed = Number(state === "failed"); n.starting = Number(state === "creating");
    for (const c of n.children) { count(c); n.count += c.count; n.failed += c.failed; n.starting += c.starting; }
  };
  count(empire);
  model.unseen = present ? model.hidden.filter((r) => present(lower(r.id))) : model.hidden;
}

// stepModel takes a model that was laid out for a run to another step of it,
// and returns it, or null when it is for something else and has to be built.
export function stepModel(model, resources, present) {
  if (!model.stepped || model.resources.size !== resources.size) return null;
  for (const [key, r] of resources) {
    const was = model.resources.get(key);
    // A deleted resource has a card, made from the record at every step.
    if (was !== r && !(was && was.unrecorded && r.unrecorded)) return null;
  }
  settle(model, present);
  return model;
}

// hostOf is the host in a URL or a bare hostname. Only the host is ever kept:
// a webhook's URL often carries its password in the query.
export function hostOf(text) {
  const s = String(text || "").trim();
  const m = s.match(/^[a-z][a-z0-9+.-]*:\/\/(?:[^/@?#]*@)?([^/?#]+)/i) || s.match(/^([a-z0-9.-]+(?::\d+)?)$/i);
  return m ? m[1].toLowerCase() : "";
}

// addressBook is who answers at an address: the whole of one, up to the end of
// a segment, because several resources can share a host -- every Cloud Run
// service here does.
function addressBook(alias) {
  const bare = (s) => String(s).toLowerCase().replace(/^[a-z][a-z0-9+.-]*:\/\//, "").replace(/\/+$/, "");
  const held = [...alias].filter(([name]) => hostOf(name)).map(([name, key]) => ({ at: bare(name), host: hostOf(name), key }))
    .sort((a, b) => b.at.length - a.at.length);
  // A name of its own, with or without a port, is one resource's alone. A host
  // that needs a path after it is shared, and a number is this machine's.
  const own = new Map(), nameOf = (host) => host.replace(/:\d+$/, "");
  for (const h of held) { const n = nameOf(h.host); if (h.at === h.host && n.includes(".") && /[a-z]/.test(n)) own.set(n, own.has(n) && own.get(n) !== h.key ? null : h.key); }
  const whole = (target) => { const text = bare(target); return held.find((h) => text === h.at || (text.startsWith(h.at) && /[/?#]/.test(text[h.at.length]))); };
  // inText is every resource whose address stands in a text: alone, in a URL,
  // or in a connection string.
  const inText = (text) => {
    if (!held.length || !/[./]/.test(text)) return [];
    const out = new Set();
    for (const part of String(text).split(/[\s;,='"()<>|]+/)) {
      const token = part.replace(/^tcp:/i, ""), host = hostOf(token); if (!host) continue;
      const key = (whole(token) || {}).key || own.get(nameOf(host)); if (key) out.add(key);
    }
    return [...out];
  };
  return { whole, inText, shares: (host) => held.some((h) => h.host === host) };
}

// An inn stands for a service outside, and is NOT a resource: it is there
// because a resource names its host. It carries no count.
function addInns(nodes, add, buildings, book) {
  for (const node of [...buildings.values()]) {
    for (const [target, field, words] of tableOf(node.cloud).outside(node.r)) {
      const host = hostOf(target);
      if (!host) continue;
      const found = book.whole(target);
      // An address of this Nimbus that nothing here answers on is not a
      // service outside.
      const ours = !found && book.shares(host);
      (node.reaches = node.reaches || []).push({ to: found ? found.key : ours ? null : "inn:" + host, field, words, host });
      if (found || ours || nodes.has("inn:" + host)) continue;
      let city = node;
      while (city.kind !== "city") city = city.parent;
      add(city, {
        key: "inn:" + host, kind: "inn", r: null, cloud: node.cloud, name: host, zone: "beyond",
        building: true, status: { state: "none", text: "outside Nimbus", field: "" },
        why: "named by a resource here; Nimbus does not hold it",
      });
    }
  }
}

export function everyBuilding(model) {
  return [...model.nodes.values()].filter((n) => n.building && !n.absent);
}

// tally is what the counts line says, and it has to add up to the API's list.
export function tally(model) {
  const t = { total: 0, buildings: 0, land: 0, unseen: model.unseen.length, planned: 0, outside: 0 };
  for (const n of model.nodes.values()) {
    if (n.absent) continue;
    if (!n.r) { if (n.kind === "inn") t.outside++; continue; }
    if (n.r.ghost) { t.planned++; continue; }
    if (n.building) t.buildings++; else t.land++;
  }
  t.total = t.buildings + t.land + t.unseen;
  return t;
}
