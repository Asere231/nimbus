// What the map should say of a resource, worked out from what the server says
// and from the approved mapping, and from nothing of the map's own code. It is
// kept simple on purpose: a second opinion is worth something only if it was
// not reached in the same way. Pure, and tested in test/ui/map-live.test.js.

const low = (s) => String(s).toLowerCase();

// approvedFrom reads docs/CONSTANTINOPLE-MAPPING.md: type -> "Βαθμοί, queue".
// What stands in brackets after a name says which type is meant, for a reader.
export function approvedFrom(text) {
  const out = new Map();
  for (const [, type, cells] of text.replace(/\r/g, "").matchAll(/^\| `([^`]+)` \| (.*) \|$/gm)) { const c = cells.split(" | ").find((x) => /^[\u0370-\u03ff\u1f00-\u1fff]/.test(x)); if (c) out.set(type, c.replace(/ \([^()]*\)$/, "")); }
  return out;
}

// leaves is every text in a body, with the way to it and the IDs of the objects
// it lies in. AWS keeps whole documents as text, and those are opened.
export function leaves(v, path = [], within = []) {
  if (typeof v === "string") {
    if (/^\s*[{[]/.test(v)) try { return leaves(JSON.parse(v), path, within); } catch { /* it only looks like one */ }
    return [{ text: v, path: path.join("."), within }];
  }
  if (!v || typeof v !== "object") return [];
  const own = !Array.isArray(v) && typeof v.id === "string" ? [...within, low(v.id)] : within;
  return Object.entries(v).flatMap(([k, x]) => [...(k.includes("/") ? [{ text: k, path: path.join("."), within: own }] : []), ...leaves(x, [...path, k], own)]);
}

// plain is an ID without what differs from one way of writing it to another.
export function plain(s) {
  let t = low(s).trim().replace(/:\*$/, "").replace(/\/+$/, "");
  const at = t.search(/(^|\/)projects\/[^/]+(\/|$)/);
  if (at >= 0 && /^(https?:)?\/\/|^projects\//.test(t)) t = t.slice(t[at] === "/" ? at + 1 : at);
  return t.replace(/^\/{2,}/, "/");
}

const ADDRESS = /^(fqdn|defaulthostname|hostname|loginserver|vaulturi|uri|url|invokeurl|fullyqualifieddomainname|servicebusendpoint|endpoint|queueurl|blob|queue|table|file|dfs|web|eventstreamendpoint|latestrevisionfqdn)$/i;
const bare = (s) => low(s).replace(/^[a-z+]+:\/\//, "").replace(/\/+$/, "");

// addressesOf is what others call a resource by over the network, where that
// belongs to it alone: a name of its own, or a path on a host that many share.
export function addressesOf(r) {
  const out = new Set();
  // An identity provider holds the address of an issuer elsewhere. It is not its own.
  if (/oidcprovider$/i.test(r.type)) return out;
  for (const l of leaves(r.body || {})) {
    if (!ADDRESS.test(l.path.split(".").pop())) continue;
    const a = bare(l.text), host = a.split("/")[0], name = host.replace(/:\d+$/, "");
    if (/\s/.test(a) || !/[a-z]/.test(name)) continue;
    if (name === "localhost" || name === "host.docker.internal" || !name.includes(".")) { if (/\/[^/]+/.test(a)) out.add(a); } else out.add(a);
  }
  return out;
}
const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// namesOf is which other resources each one names: id -> Map(other id -> path).
export function namesOf(resources) {
  const byId = new Map(resources.map((r) => [plain(r.id), r])), out = new Map(), owners = new Map();
  // The short IDs of EC2 stand alone in a body: vpc-0a1b2c3d.
  for (const r of resources) { const s = low(r.id).split(/[/:]/).pop(); if (/^[a-z]+-[0-9a-f]{8,}$/.test(s) && !byId.has(s)) byId.set(s, r); }
  for (const r of resources) for (const a of addressesOf(r)) owners.set(a, owners.has(a) && owners.get(a) !== r ? null : r);
  const finders = [...owners].filter(([, r]) => r).map(([a, r]) => ({ r, a, re: new RegExp(`(^|[^a-z0-9.-])${esc(a)}($|[^a-z0-9.:-])`) }));
  const up = (r) => { const s = new Set(); for (let p = r; p && !s.has(low(p.id)); p = byId.get(plain(p.parentId || ""))) s.add(low(p.id)); return s; };
  const holds = (a, b) => low(b.id).startsWith(low(a.id) + "/") || up(b).has(low(a.id));
  // nearest is what an ID names, or what it is a part of.
  const nearest = (s) => { for (let t = s; t.length > 6; ) { const r = byId.get(t); if (r) return r; const i = t.lastIndexOf("/"); if (i <= 0) return null; t = t.slice(0, i); } return null; };
  for (const r of resources) {
    const named = new Map(); out.set(r.id, named);
    for (const l of leaves(r.body || {})) {
      const s = plain(l.text), found = [];
      if (/^(\/subscriptions\/|\/providers\/|arn:|projects\/)/.test(s) || byId.has(s)) found.push(nearest(s));
      else {
        // An ID inside a longer text: a policy, a list, a connection string.
        for (const [id] of l.text.matchAll(/(arn:aws|\/subscriptions\/|(?<![\w-])projects\/)[^\s"',;<>()\\]+/gi)) found.push(nearest(plain(id)));
        for (const f of finders) if (low(l.text).includes(f.a) && f.re.test(low(l.text))) found.push(f.r);
      }
      for (const x of found) {
        if (!x || x === r || holds(r, x) || holds(x, r)) continue;
        // A parent has whole copies of its children. What a copy names, the child does.
        if (l.within.some((id) => { const c = byId.get(plain(id)); return c && c !== r && holds(r, c); })) continue;
        if (!named.has(x.id)) named.set(x.id, l.path);
      }
    }
  }
  return out;
}

// sameName says whether what is written on a label is the resource's name. A
// long one is cut in the middle.
export function sameName(shown, r) {
  // Two kinds have a name that nobody chose: a GUID, and "default".
  if (/\/roleassignments$/i.test(r.type)) return shown.length > 0 && !/^[0-9a-f-]{36}$/.test(shown);
  const office = r.name === "default" && low(r.type).match(/\/(\w+)services$/); if (office) return shown === office[1] + " service";
  const tag = ((r.body && (r.body.tags || r.body.tagSet || r.body.Tags)) || {}), tags = Array.isArray(tag) ? Object.fromEntries(tag.map((t) => [t.key || t.Key, t.value || t.Value])) : tag;
  const names = [r.name, String(r.name).split("/").pop(), String(r.id).split(/[/:]/).pop(), tags.Name, r.body && r.body.displayName].filter(Boolean).map(String);
  return names.some((n) => { if (shown === n) return true; if (n === tags.Name || n === (r.body && r.body.displayName)) return shown.startsWith(n); const i = shown.indexOf("…"); return i > 0 && n.length > shown.length - 1 && n.startsWith(shown.slice(0, i)) && n.endsWith(shown.slice(i + 1)); });
}

// The one type that stands as two: the mapping says so under its table.
export function buildingOf(r, approved) {
  return approved.get(low(r.type) === "microsoft.web/sites" && /functionapp/i.test((r.body && r.body.kind) || "") ? "aws::lambda::function" : low(r.type));
}
// Nimbus keeps a cluster's objects in a short form, and the map names the field
// that Kubernetes has it in.
const SHORT = { nodeName: "node", ownerReferences: "ownerName" };

// judge holds what was seen of one resource against what should be there, and
// says in words what is wrong. `seen` is what check.mjs read from the page.
export function judge(r, seen, { approved, names, byId }) {
  const wrong = [], want = buildingOf(r, approved);
  // Some exist only so that an API has something to address, such as a site's
  // settings. They are counted and stand nowhere, and nobody approved a building.
  if (seen.unseen) return want ? [`"${want}" was approved, and it stands nowhere`] : [];
  if (!want) wrong.push(`the mapping has no building for ${r.type}`);
  if (!seen.found) return [...wrong, `the search for "${seen.asked}" does not reach it`];
  // Land has a word more in one place or the other: a quarter, no subnet.
  const said = seen.land ? low(seen.building).split(",")[0] === low(want || "").split(",")[0] : low(seen.building) === low(want || "");
  if (want && !said) wrong.push(`it is "${seen.building}", and "${want}" was approved`);
  if (seen.label === null) wrong.push("no label when it is chosen"); else if (!sameName(seen.label, r)) wrong.push(`its label is "${seen.label}", and its name ${r.name}`);
  if (low(seen.clicked || "") !== low(r.id)) wrong.push(`a click on it opens ${seen.clicked || "nothing"}`);
  for (const c of seen.connections) {
    const other = byId.get(c.to);
    if (!other && !c.outside) wrong.push(`a connection to ${c.to}, which the server does not have`);
    if (!c.field || c.field === "from ") wrong.push(`the connection to ${c.to} names no field`);
    else for (const f of c.field.replace(/^.*?from /, "").split("; ")) { const key = /^[\w.[\]-]+$/.test(f) && f.split(/[.[\]]+/).filter((k) => k && !/^\d+$/.test(k)).pop(); if (key && ![r, other].some((x) => x && new RegExp(`"(${esc(key)}|${SHORT[key] || esc(key)})"`, "i").test(JSON.stringify(x).replace(/\\"/g, '"')))) wrong.push(`the connection to ${c.to} is read from ${f}, which neither has`); }
  }
  const has = new Set(seen.connections.map((c) => c.to));
  for (const [id, path] of names.get(r.id) || []) if (!has.has(low(id)) && !seen.partly) wrong.push(`${path} names ${id}, and no connection says so`);
  return wrong;
}
