// The map's dispatcher: every question about a resource goes to its own
// cloud's table. No type name appears here or in any other shared module.

import * as azure from "./map-azure.js";
import * as aws from "./map-aws.js";
import * as gcp from "./map-gcp.js";

const TABLES = { azure, aws, gcp };
const EMPTY = {
  TERRAFORM: "", TITLE: "", SHORT: "", SEAT: { greek: "", english: "" }, BANNER: 0x7a6a4a, ROOF: "#8a7750", GROUND: 0xe0d2a8, GLOW: 0xe8d6a0, LANDMARK: "", MARK: null, officeOf: () => "", KIND_OF: [], FORMS: [], EDGE_KINDS: [], kindFrom: () => null,
  placeOf: () => null, followPlace: () => [], statusOf: () => [], looksLikeID: () => false,
  isCatalogue: () => false, isSelf: () => false, resolve: () => null, aliases: () => [], outside: () => [], roadOf: () => null, facts: () => [],
  eventNames: () => [], eventSender: () => null, linkSays: () => ({}),
};

// The order the cities stand in along the shore, the capital in the middle.
export const CLOUD_ORDER = ["gcp", "azure", "aws"];

export const tableOf = (cloud) => TABLES[String(cloud || "").toLowerCase()] || EMPTY;

// cloudOfAddress says whose a pending change is: module.net.aws_vpc.main is
// AWS's. A provider with no emulator here belongs to none.
export function cloudOfAddress(address) {
  const at = CLOUD_ORDER.find((c) => TABLES[c].TERRAFORM &&
    new RegExp(`(^|\\.)${TABLES[c].TERRAFORM}[a-z0-9_]+\\.[^.]+$`).test(String(address || "")));
  return at || null;
}

export function kindOf(r) {
  const type = String((r && r.type) || "").toLowerCase();
  const special = tableOf(r && r.cloud).kindFrom(r || {}, type);
  if (special) return special;
  for (const [pattern, kind] of tableOf(r && r.cloud).KIND_OF) if (pattern.test(type)) return kind;
  return "building";
}

// Words the APIs use for a state, sorted into the five things the map draws.
// Kept strict: a word nobody listed is shown as it is and drawn as "other",
// never as healthy.
const WORDS = [
  ["failed", /fail|error|crash|notready|degraded|unhealthy|expired|refused/],
  ["deleting", /delet|terminating|shutting/],
  ["stopped", /stopped|stopping|terminated|disabled|suspended|deallocat|paused|inactive|notconnected|disconnected/],
  ["creating", /creating|pending|provisioning|updating|starting|staging|reconciling|accepted|inprogress|initiated|connecting|running_with/],
  ["ok", /^(succeeded|active|running|ready|enabled|available|connected|online|healthy|true|condition_succeeded|successful|provisioned|done)$/],
];

export function classify(word) {
  const w = String(word || "").toLowerCase().replace(/[\s-]/g, "");
  if (!w) return "none";
  const counts = w.match(/^(\d+)\/(\d+)ready$/); // a deployment: ready of wanted
  if (counts) return Number(counts[1]) >= Number(counts[2]) ? "ok" : "creating";
  for (const [state, pattern] of WORDS) if (pattern.test(w)) return state;
  return "other";
}

// statusOf returns { state, text, field }: what to draw, the API's own word,
// and where it was read. The most telling of several words wins, so a site
// that was provisioned and then stopped is stopped.
const RANK = ["deleting", "failed", "stopped", "creating", "other", "ok"];
export function statusOf(r) {
  if (r.ghost) return { state: "planned", text: "in the plan, not created", field: "terraform plan" };
  if (r.deleting) return { state: "deleting", text: "being deleted", field: "Nimbus's own record" };
  let best = null;
  for (const [field, text] of tableOf(r.cloud).statusOf(r)) {
    if (!text) continue;
    const state = classify(text);
    if (!best || RANK.indexOf(state) < RANK.indexOf(best.state)) best = { state, text, field };
  }
  return best || { state: "none", text: "no status reported", field: "" };
}
