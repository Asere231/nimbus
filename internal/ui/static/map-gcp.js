// What the map needs to know about Google Cloud. See map-azure.js for what
// each of these is for and the rule they follow.
//
// A Google ID is the URL the resource answers on, or a "projects/..." name,
// and the same resource is written both ways in different bodies. Both are
// reduced to the part after the API's own prefix before they are compared.

export const TERRAFORM = "google_";

export const TITLE = "Google Cloud";
export const SHORT = "GCP"; // on a chip, where there is no room for more
export const SEAT = { greek: "Πανδιδακτήριον", english: "the scholars' city" };
export const BANNER = 0x2f7d5b;
export const LANDMARK = "";
// What stands for the project: the court where the city's teachers, its
// library and its law courts were. It is no resource.
export const MARK = { kind: "basilike", greek: "Βασίλειος Στοά", english: "the Basilike Stoa", says: "stands for this project" };
export const ROOF = "#4f8f6d", GROUND = 0xdfdcb6, GLOW = 0x3fe08f;

export const KIND_OF = [
  [/^nimbus\.kubernetes\/pods$/, "cell"],
  [/^nimbus\.kubernetes\/replicasets$/, "choir"],
  [/^nimbus\.kubernetes\/nodes$/, "dormitory"],
  [/^nimbus\.kubernetes\/deployments$/, "refectory"],
  [/^nimbus\.kubernetes\/services$/, "porter"],
  [/^container\.googleapis\.com\/cluster$/, "monastery"],
  [/^container\.googleapis\.com\/nodepool$/, "insula"],
  [/^compute\.googleapis\.com\/instance$/, "house"],
  [/^compute\.googleapis\.com\/firewall$/, "guard"],
  [/^compute\.googleapis\.com\/route$/, "milestone"],
  [/^compute\.googleapis\.com\/router$/, "milion"],
  [/^run\.googleapis\.com\/revision$/, "hull"],
  [/^run\.googleapis\.com\/execution$/, "voyage"],
  [/^run\.googleapis\.com\/job$/, "dromon"],
  [/^run\.googleapis\.com\//, "shipyard"],
  [/^cloudfunctions\.googleapis\.com\//, "racecourse"],
  [/^storage\.googleapis\.com\//, "granary"],
  [/^cloudkms\.googleapis\.com\/cryptokey$/, "boulloterion"],
  [/^cloudkms\.googleapis\.com\//, "treasury"],
  [/^iam\.googleapis\.com\/workloadidentitypool/, "barbaroi"],
  [/^iam\.googleapis\.com\//, "mint"],
  [/^pubsub\.googleapis\.com\/subscription$/, "station"],
  [/^pubsub\.googleapis\.com\/snapshot$/, "horologion"],
  [/^pubsub\.googleapis\.com\//, "dromos"],
];

// See map-azure.js. Google writes a machine's cores at the end of its name.
// FORMS is what a field does to a building, see map-forms.js.
const last = (s) => String(s || "").split("/").pop();
export const FORMS = [
  [/^run\.googleapis\.com\/job$/, (b) => ((b.latestCreatedExecution || {}).completionStatus === "EXECUTION_RUNNING" ? [1, "its galley out: an execution runs", "latestCreatedExecution.completionStatus"] : null)],
  [/^run\.googleapis\.com\/execution$/, (b) => (!b.completionTime ? null : b.failedCount > 0 ? [2, "wrecked: it failed", "failedCount"] : [1, "home, its sail down: it has ended", "completionTime"])],
  // Only the service knows what each of its revisions carries.
  [/^run\.googleapis\.com\/revision$/, (b, r, service) => {
    const carries = (((service || {}).body || {}).trafficStatuses || []).filter((t) => t && last(t.revision) === last(r.name)).reduce((s, t) => s + (t.percent || 0), 0);
    return carries > 0 ? [1, `under sail: it carries ${carries}% of the traffic`, "trafficStatuses of its service"] : null;
  }],
];
export const COUNTS = [
  [/^nimbus\.kubernetes\/(deployments|replicasets)$/, "properties.replicas"],
  [/^container\.googleapis\.com\/nodepool$/, "initialNodeCount"],
  [/^run\.googleapis\.com\/service$/, "template.scaling.minInstanceCount", "at least"],
];
const CORES = { micro: 1, small: 1, medium: 2 };
export const SIZE = {
  "compute.googleapis.com/instance": ["machineType", (s) => {
    const t = String(s).split("/").pop(), m = t.match(/^[a-z]\d[a-z]?-[a-z]+-(\d+)$/), w = t.match(/^[a-z]\d[a-z]?-(micro|small|medium)$/);
    return m ? Number(m[1]) : w ? CORES[w[1]] : null;
  }],
};

export const kindFrom = () => null;

const first = (list) => (Array.isArray(list) ? list : []);
const short = (s) => String(s).toLowerCase()
  .replace(/^https?:\/\/[^/]+\//, "").replace(/^(upload\/|download\/)/, "")
  .replace(/^(compute|storage)\/v1\//, "").replace(/^v\d+[a-z0-9]*\//, "");

export function placeOf(r) {
  const b = r.body || {};
  const nics = first(b.networkInterfaces);
  for (let i = 0; i < nics.length; i++) {
    if (nics[i] && nics[i].subnetwork) return [nics[i].subnetwork, `networkInterfaces[${i}].subnetwork`];
  }
  const net = b.networkConfig || {};
  if (net.subnetwork) return [net.subnetwork, "networkConfig.subnetwork"];
  if (net.network) return [net.network, "networkConfig.network"];
  if (typeof b.network === "string" && b.network) return [b.network, "network"];
  return null;
}
export const followPlace = () => [];

export function statusOf(r) {
  const b = r.body || {};
  if (String(r.type || "").toLowerCase().startsWith("nimbus.kubernetes/")) {
    // A service's "status" is its kind and not a state it is in.
    return /\/services$/i.test(r.type) ? [] : [["status", b.status]];
  }
  const out = [["status", b.status], ["state", b.state], ["lifecycleState", b.lifecycleState],
    ["terminalCondition.state", (b.terminalCondition || {}).state]];
  const ready = first(b.conditions).find((c) => c && c.type === "Ready");
  if (ready) out.push(["conditions[Ready].state", ready.state]);
  if (b.reconciling === true) out.unshift(["reconciling", "RECONCILING"]);
  return out.filter(([, v]) => typeof v === "string");
}

export const linkSays = () => ({});
export const EDGE_KINDS = [
  [/bindings/i, "granted to"],
  [/subnetwork|network/i, "network"],
  [/deadLetter/i, "dead letters to"],
  [/pushEndpoint/i, "delivers to"],
  [/^topic$/i, "subscribes to"],
  [/serviceAccount|email/i, "identity"],
  [/kmsKey|cryptoKey/i, "encrypted by"],
  [/revision|service$/i, "serves"],
];

// Machine types, images and the like are Google's catalogue. A disk has no
// record of its own here, and an operation or a region is not a resource.
export const isCatalogue = (s) =>
  /\/(machinetypes|disktypes|images|imagefamilyviews|disks|zones|regions|operations|licenses|acceleratortypes)(\/|$)[^/]*$/i.test(s) || /\/global\/gateways\/default-internet-gateway$/i.test(s);

export const isSelf = (s, r) => short(s) === short(r.id);

export const looksLikeID = (s) => /^(https?:\/\/[^/]+\/.*)?projects\/[^/]+\/.+\/[^/]+$/i.test(s) && !/\s/.test(s);

// Prefixed, so that a shortened name can never be mistaken for a whole ID.
export const aliases = (r) => {
  const out = ["gcp:" + short(r.id)];
  const b = r.body || {};
  if (b.email) out.push(b.email);
  if (/^storage\.googleapis\.com\/bucket$/i.test(r.type) && b.name) out.push("bucket:" + b.name);
  for (const u of [b.uri, (b.serviceConfig || {}).uri]) if (typeof u === "string" && u) out.push(u);
  // A Cloud Run service answers at a name of its own as well, and each of its
  // tags before that name.
  const run = /^run\.googleapis\.com\/service$/i.test(r.type) && String(b.uri).match(/^https?:\/\/[^/:]+(:\d+)?\/_nimbus\/run\/([^/]+)$/);
  if (run) for (const t of ["", ...(Array.isArray(b.traffic) ? b.traffic : []).map((x) => x && x.tag).filter(Boolean).map((t) => t + "---")]) out.push(`${t}${run[2]}.run.nimbus.localhost${run[1] || ""}`);
  return out;
};
// named is for the fields that hold a bucket's bare name by their definition:
// a function's source, and nothing else.
export const named = (field, value) => (/(^|\.)storageSource\.bucket$/i.test(field) ? "bucket:" + value : null);

export function resolve(text, has) {
  if (/\s/.test(text) || text.length > 600) return null;
  const id = text.toLowerCase().replace(/^serviceaccount:/, "");
  if (has(id)) return id;
  if (/projects\/|\/b\//.test(id) && has("gcp:" + short(id))) return "gcp:" + short(id);
  return null;
}

export function outside(r) {
  const url = ((r.body || {}).pushConfig || {}).pushEndpoint;
  return url ? [[url, "pushConfig.pushEndpoint", "delivers to"]] : [];
}
export const roadOf = () => null;

export function facts(r) {
  const b = r.body || {}, out = [];
  const add = (k, v, f) => { if (v !== undefined && v !== null && v !== "") out.push([k, String(v), f]); };
  add("Address range", b.ipCidrRange, "ipCidrRange");
  add("Machine", b.machineType && String(b.machineType).split("/").pop(), "machineType");
  add("Storage class", b.storageClass, "storageClass");
  add("Address", b.uri, "uri");
  add("Direction", b.direction, "direction");
  add("Version", b.currentMasterVersion, "currentMasterVersion");
  return out;
}

// The path without its API prefix, shortened a segment at a time by the
// caller. A bucket's objects are under /b/{bucket}/o/.
export const eventNames = (e) => ["gcp:" + short(String(e.path || "").replace(/^\//, "")).replace(/:[a-z]+$/i, "")];
export const eventSender = (e) => {
  const m = e.action === "notify" && String(e.note || "").match(/^the notification of gs:\/\/(\S+) /);
  return m ? "gcp:b/" + m[1].toLowerCase() : null;
};

// No service of this cloud is stored as a row of settings.
export const officeOf = () => "";
