// The connections between resources. Pure.
//
// A connection is drawn when one resource's body NAMES another: the exact ID,
// ARN or hostname, in a field. The field travels with the connection, so the
// map can always say where a line comes from. Nothing is inferred from two
// resources merely being near, alike, or usually connected.
//
// Something that looks like an ID and matches nothing here is kept too, as
// `missing`: the resource really does name it, and Nimbus does not hold it.

import { identityLinks } from "./types.js";
import { tableOf } from "./map-clouds.js";

const lower = (s) => String(s || "").toLowerCase();
const K8S = "nimbus.kubernetes/";

export function buildLinks(model) {
  const { resources } = model;
  const there = (key) => model.nodes.has(key) && !model.nodes.get(key).absent;
  const edges = [];
  const seen = new Map();
  const missing = new Map();
  const joined = new Set(); // pairs with any connection at all
  const addressed = [];     // [from, to, field], where only an address says so

  const add = (from, to, kind, field, extra = {}) => {
    if (!from || !to || from === to || !there(from) || !there(to)) return null;
    const id = `${from}\n${to}\n${kind}`;
    const old = seen.get(id);
    if (old) {
      if (!old.fields.includes(field)) old.fields.push(field);
      return old;
    }
    const e = { from, to, kind, fields: [field], ...extra };
    seen.set(id, e);
    edges.push(e);
    joined.add(from + "\n" + to);
    return e;
  };
  const miss = (key, text, field, says = {}) => {
    const list = missing.get(key) || [];
    let m = list.find((m) => m.text === text);
    if (!m) list.push(m = { text, field });
    if (says.note) m.says = [m.says || says.state, says.note].filter(Boolean).join(", ");
    missing.set(key, list);
  };

  for (const [key, r] of resources) {
    if (r.ghost || !there(key)) continue;
    const table = tableOf(r.cloud);

    const road = table.roadOf(r);
    let ends = [];
    if (road) {
      const a = road.a && model.find(r.cloud, road.a), b = road.b && model.find(r.cloud, road.b);
      if (road.a && !a) miss(key, road.a, road.aField);
      if (road.b && !b) miss(key, road.b, road.bField);
      if (a && b) {
        add(a, b, road.kind, road.bField, { via: key, state: road.state, note: road.note, road: true });
        ends = [a, b];
      }
    }

    walk(r.body, (text, field) => {
      const says = table.linkSays(r, field);
      if (!says) return;
      const other = model.find(r.cloud, text) || byAlias(model, table, field, text);
      if (!other) {
        // An address of another resource, exact and whole, in a setting.
        for (const at of model.addressesIn(text)) {
          const parent = lower((resources.get(at) || {}).parentId);
          if (at === key || parent === key || lower(r.parentId) === at) continue;
          addressed.push([key, at, field]);
        }
        if (table.looksLikeID(text) && !table.isCatalogue(text) && !table.isSelf(text, r)) miss(key, text, field, says);
        return;
      }
      if (other === key) return;
      const target = resources.get(other);
      // A parent's list of its own children is containment, already drawn.
      if (lower(target.parentId) === key) return;
      if (ends.includes(other)) {
        add(key, other, "joins", field);
        return;
      }
      const e = add(key, other, says.kind || kindOfEdge(table, field, text), field);
      if (!e || !says.note) return;
      const notes = e.note ? e.note.split(", ") : [];
      if (!notes.includes(says.note)) e.note = [...notes, says.note].join(", ");
      if (says.state) e.state = says.state;
    }, (part) => {
      // A parent often carries whole copies of its children: a network its
      // subnets. What the copy names, the child names -- not the parent.
      const child = typeof part.id === "string" && resources.get(part.id.toLowerCase());
      return Boolean(child) && lower(child.parentId) === key;
    });

    if (lower(r.type).startsWith(K8S)) kubernetes(model, key, r, add);
  }

  // Grants: from whoever holds the identity to what the grant is on.
  const byCloud = new Map();
  for (const [key, r] of resources) {
    if (!byCloud.has(r.cloud)) byCloud.set(r.cloud, []);
    byCloud.get(r.cloud).push({ key, r });
  }
  for (const [cloud, nodes] of byCloud) {
    for (const l of identityLinks(nodes, cloud)) {
      if (!joined.has(l.from.key + "\n" + l.to.key)) add(l.from.key, l.to.key, "may act on", `a role assignment: ${l.label}`, { label: l.label });
    }
  }

  // A resource that reaches a service outside.
  for (const n of model.nodes.values()) {
    for (const x of n.reaches || []) if (!x.to) miss(n.key, x.host, x.field); else add(n.key, x.to, x.words, x.field, { host: x.host });
  }

  // Said once: an address adds nothing where an ID or a field's own word has
  // joined the two already.
  const byID = new Set(joined);
  for (const [from, to, field] of addressed) if (!byID.has(from + "\n" + to)) add(from, to, "names the address of", field);

  // What a thing is part of, when nothing above already joins the two.
  for (const n of model.nodes.values()) {
    if (!n.r || n.r.ghost || n.absent) continue;
    let p = lower(n.r.parentId);
    for (let guard = 0; p && resources.has(p) && !model.nodes.has(p) && guard < 8; guard++) p = lower(resources.get(p).parentId);
    if (!p || !model.nodes.has(p)) continue;
    if (!joined.has(n.key + "\n" + p)) {
      add(n.key, p, "part of", "its parent", { containment: true });
    }
  }

  const byKey = new Map();
  for (const e of edges) {
    for (const k of new Set([e.from, e.to, e.via].filter(Boolean))) {
      if (!byKey.has(k)) byKey.set(k, []);
      byKey.get(k).push(e);
    }
  }
  return { edges, byKey, missing };
}

function byAlias(model, table, field, text) {
  const name = table.named && table.named(field, text);
  return name ? model.byName(name) : null;
}

// The keys under these are names somebody chose for a setting, a tag or a
// label. What is said under them is that the value is there, and no more.
const CHOSEN = /(^|\.)(variables|env|appsettings|tags|labels|annotations|metadata\.items)[.[]/i;

function kindOfEdge(table, field, text) {
  if (CHOSEN.test(field)) return /^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? "names the address of" : "refers to";
  // The most specific name in the path decides, read from its end.
  const parts = field.split(".");
  for (let i = parts.length - 1; i >= 0; i--) {
    const tail = parts.slice(0, i + 1).join(".");
    for (const [pattern, kind] of table.EDGE_KINDS) {
      if (pattern.test(parts[i]) || pattern.test(tail) && pattern.source.startsWith("^")) return kind;
    }
  }
  return "refers to";
}

// walk calls back with every string in a body and the path to it, except
// inside what `skip` turns down. AWS keeps whole documents as text, such as the
// RedrivePolicy that names a queue's dead letter queue: those are opened.
const opened = (s) => { if (!/^\s*[{[]/.test(s) || s.length > 65536) return null; try { return JSON.parse(s); } catch { return null; } };
export function walk(value, fn, skip = () => false, path = "", depth = 0) {
  if (typeof value === "string") {
    const inside = depth > 14 ? null : opened(value);
    if (inside) walk(inside, fn, skip, path, depth + 1); else if (value && value.length < 2000) fn(value, path);
    return;
  }
  if (!value || typeof value !== "object" || depth > 14) return;
  if (Array.isArray(value)) value.forEach((v, i) => walk(v, fn, skip, `${path}[${i}]`, depth + 1));
  else if (!skip(value)) for (const k of Object.keys(value)) walk(value[k], fn, skip, path ? `${path}.${k}` : k, depth + 1);
}

// Kubernetes joins its objects by owner reference and by label.
function kubernetes(model, key, r, add) {
  const p = (r.body || {}).properties || {};
  const cluster = lower(r.parentId);
  if (p.ownerKind && p.ownerName) {
    add(key, `${cluster}/kubernetes/${lower(p.ownerKind)}s/${lower(p.namespace)}/${lower(p.ownerName)}`,
      "owned by", "metadata.ownerReferences[0]");
  }
  if (p.node) add(key, `${cluster}/kubernetes/nodes/${lower(p.node)}`, "runs on", "spec.nodeName");
  const wanted = Object.entries(p.selector || {});
  if (lower(r.type) !== K8S + "services" || !wanted.length) return;
  for (const [other, o] of model.resources) {
    if (lower(o.type) !== K8S + "pods" || lower(o.parentId) !== cluster) continue;
    const q = (o.body || {}).properties || {};
    if (q.namespace === p.namespace && wanted.every(([k, v]) => (q.labels || {})[k] === v)) {
      add(key, other, "selects", "spec.selector");
    }
  }
}

// connectionsOf lists a node's connections both ways, for the inspector.
export function connectionsOf(links, key) {
  const out = [], back = [], across = [];
  for (const e of links.byKey.get(key) || []) {
    if (e.via === key) across.push(e);
    else if (e.from === key) out.push(e);
    else back.push(e);
  }
  return { out, in: back, across, missing: links.missing.get(key) || [] };
}

// What a thing is part of is a connection, but showing a role together with
// the whole account it is in shows neither. So `near` leaves containment out
// wherever there is anything else to show.
export function nearOf(links, key) {
  const mine = (links.byKey.get(key) || []).filter((e) => !e.containment);
  if (!mine.length) return reachOf(links, key);
  return new Set([key, ...mine.flatMap((e) => [e.from, e.to, e.via].filter(Boolean))]);
}

// reachOf is everything that stays lit when a node is selected.
export function reachOf(links, key) {
  const lit = new Set([key]);
  for (const e of links.byKey.get(key) || []) {
    for (const k of [e.from, e.to, e.via]) if (k) lit.add(k);
  }
  return lit;
}
