// What the map needs to know about AWS. See map-azure.js for what each of
// these is for and for the rule they all follow: read a field, say which.
//
// AWS names things with ARNs, or with bare ids inside EC2, so a reference is
// an exact match against one of those.

export const TERRAFORM = "aws_";

export const TITLE = "AWS";
export const SHORT = "AWS"; // on a chip, where there is no room for more
export const SEAT = { greek: "Εμπόριον", english: "the trading port" };
export const BANNER = 0xc8641b;
export const LANDMARK = "";
// What stands for the account: where the grain fleet unloaded. It is no
// resource, and not a building of Constantinople itself.
export const MARK = { kind: "horreum", greek: "Ὡρεῖον τῆς Τενέδου", english: "Justinian's granary on Tenedos", says: "stands for this account" };
export const ROOF = "#c4552d", GROUND = 0xead3ac, GLOW = 0xffb22e;

export const KIND_OF = [
  [/^nimbus\.kubernetes\/pods$/, "cell"],
  [/^nimbus\.kubernetes\/replicasets$/, "choir"],
  [/^nimbus\.kubernetes\/nodes$/, "dormitory"],
  [/^nimbus\.kubernetes\/deployments$/, "refectory"],
  [/^nimbus\.kubernetes\/services$/, "porter"],
  [/^aws::eks::cluster$/, "monastery"],
  [/^aws::eks::nodegroup$/, "insula"],
  [/^aws::eks::fargateprofile$/, "metochion"],
  [/^aws::eks::addon$/, "diakonia"],
  [/^aws::eks::accessentry$|^aws::iam::policy$/, "chrysobull"],
  [/^aws::ec2::instance$/, "house"],
  [/^aws::ec2::keypair$/, "seal"],
  [/^aws::ec2::internetgateway$/, "harbour"],
  [/^aws::ec2::eip$/, "skala"],
  [/^aws::ec2::natgateway$/, "customs"],
  [/^aws::ec2::(securitygroup|networkacl)$/, "guard"],
  [/^aws::ec2::routetable$/, "milion"],
  [/^aws::lambda::function$/, "racecourse"],
  [/^aws::lambda::eventsourcemapping$/, "gates"],
  [/^aws::lambda::version$/, "victor"],
  [/^aws::lambda::alias$/, "factions"],
  [/^aws::lambda::layerversion$/, "stable"],
  [/^aws::s3::/, "granary"],
  [/^aws::dynamodb::/, "register"],
  [/^aws::sqs::/, "steps"],
  [/^aws::logs::/, "library"],
  [/^aws::iam::instanceprofile$/, "vestiarion"],
  [/^aws::iam::user$/, "kletorologion"],
  [/^aws::iam::oidcprovider$/, "barbaroi"],
  [/^aws::iam::/, "mint"],
];

// See map-azure.js. AWS has words for the sizes of its machines; a function's
// is its memory, and 1,769 MB of that are one core.
// FORMS is what a field does to a building, see map-forms.js.
export const FORMS = [
  [/^aws::lambda::eventsourcemapping$/, (b) => (/^disabl/i.test(b.State || "") ? [1, "its gates shut: the mapping is off", "State"] : null)],
  [/^aws::lambda::alias$/, (b) => {
    const w = Object.values((b.RoutingConfig || {}).AdditionalVersionWeights || {}).filter((x) => x > 0)[0];
    return w ? [Math.max(1, Math.min(9, Math.round(w * 10))), `two banners: ${Math.round(w * 100)}% of the calls go to the second version`, "RoutingConfig.AdditionalVersionWeights"] : null;
  }],
];
export const COUNTS = [
  [/^nimbus\.kubernetes\/(deployments|replicasets)$/, "properties.replicas"],
  [/^aws::eks::nodegroup$/, "scalingConfig.desiredSize"],
];
const CORES = { nano: 1, micro: 1, small: 1, medium: 2, large: 2 };
export const SIZE = {
  "aws::ec2::instance": ["instanceType", (s) => {
    const m = String(s).match(/^[a-z][a-z0-9-]*\.(?:(\d*)xlarge|(nano|micro|small|medium|large)|(metal)[a-z0-9-]*)$/);
    return m && (m[3] ? 96 : m[2] ? CORES[m[2]] : 4 * Number(m[1] || 1));
  }],
  "aws::lambda::function": ["MemorySize", (mb) => (Number.isInteger(mb) ? mb / 1769 : null)],
};

export const kindFrom = () => null;

const first = (list) => (Array.isArray(list) ? list : []);

export function placeOf(r) {
  const b = r.body || {};
  if (b.subnetId) return [b.subnetId, "subnetId"];
  for (const [name, list] of [
    ["resourcesVpcConfig.subnetIds", first((b.resourcesVpcConfig || {}).subnetIds)],
    ["VpcConfig.SubnetIds", first((b.VpcConfig || {}).SubnetIds)],
    ["subnets", first(b.subnets)],
  ]) {
    // In exactly one subnet, or in no particular one.
    if (list.length === 1) return [list[0], name];
  }
  const vpc = (b.resourcesVpcConfig || {}).vpcId || (b.VpcConfig || {}).VpcId || b.vpcId;
  return vpc ? [vpc, b.vpcId ? "vpcId" : "the VPC configuration"] : null;
}
export const followPlace = () => [];

export function statusOf(r) {
  const b = r.body || {};
  if (String(r.type || "").toLowerCase().startsWith("nimbus.kubernetes/")) {
    // A service's "status" is its kind and not a state it is in.
    return /\/services$/i.test(r.type) ? [] : [["status", b.status]];
  }
  return [
    ["instanceState.name", (b.instanceState || {}).name], ["TableStatus", b.TableStatus],
    ["State", b.State], ["status", b.status], ["state", b.state],
  ].filter(([, v]) => typeof v === "string");
}

// linkSays is what one field of a body adds to the connection it makes: which
// way a route leads, and that its target is gone. A route is no resource in
// AWS, it has no id, so it is drawn as the road from its table. False: another
// field of the two says the same already.
export function linkSays(r, field) {
  const b = r.body || {}, type = String(r.type || "").toLowerCase();
  const at = field.match(/^routeSet\[(\d+)\]\./);
  if (at && type === "aws::ec2::routetable") {
    const to = first(b.routeSet)[at[1]] || {};
    const state = to.state && to.state !== "active" ? to.state : "";
    return { note: "for " + (to.destinationCidrBlock || to.destinationIpv6CidrBlock), ...(state && { state }) };
  }
  if (type === "aws::ec2::networkacl" && field.startsWith("associationSet")) return { kind: "filters" };
  if (type === "aws::ec2::eip" && field === "natGatewayId") return false;
  if (field.endsWith("networkInterfaceId") && /^aws::ec2::(eip|natgateway)$/.test(type)) return false;
  return {};
}

export const EDGE_KINDS = [
  [/groupSet|securityGroup/i, "guarded by"],
  [/routeSet/i, "routes to"],
  [/associationSet/i, "routes for"],
  [/attachmentSet/i, "opens"],
  [/subnet|vpc/i, "network"],
  [/eventSourceArn/i, "reads from"],
  [/deadLetterTargetArn/i, "dead letters to"],
  [/functionArn/i, "calls"],
  [/logGroup/i, "logs to"],
  [/role/i, "identity"],
  [/polic/i, "policy"],
  [/iamInstanceProfile/i, "identity"],
  [/keyName/, "key pair"],
  [/allocationId/, "public address"],
  [/^instanceId$/, "public address of"],
  [/queue|topic|destination|deadLetter/i, "delivers to"],
];

// AWS's own managed policies and layers, which no account holds.
export const isCatalogue = (s) => /^arn:aws:[a-z0-9-]+:[a-z0-9-]*:aws:/i.test(s) || /^arn:aws:iam::\d+:root$/i.test(s);

// EC2 is addressed by a bare id and also writes its own ARN, which ends in it.
// The start of its own ARN is the family a version belongs to.
export const isSelf = (s, r) => s.toLowerCase().endsWith("/" + String(r.id).toLowerCase()) || String(r.id).toLowerCase().startsWith(s.toLowerCase() + ":");

export const looksLikeID = (s) => /^arn:aws:[a-z0-9-]+:[a-z0-9-]*:\d*:.+/i.test(s) ||
  /^(vpc|subnet|sg|igw|nat|rtb|i|eni|acl|eipalloc)-[0-9a-f]{8,}$/i.test(s);

// An ARN may name a part of a resource: a table's stream, a function's alias.
// The part is tried first and then the thing it belongs to.
export function resolve(text, has) {
  if (!looksLikeID(text)) return null;
  const id = text.toLowerCase();
  if (has(id)) return id;
  let whole = null;
  if (/^arn:aws:dynamodb:/.test(id)) whole = id.replace(/\/(stream|index)\/.*$/, "");
  if (/^arn:aws:lambda:/.test(id)) whole = id.split(":").slice(0, 7).join(":");
  if (/^arn:aws:s3:::/.test(id)) whole = id.split("/")[0];
  if (/^arn:aws:logs:/.test(id)) whole = id.replace(/(:\*)?$/, ":*");
  return whole && whole !== id && has(whole) ? whole : null;
}

// The log group's name is how a function names it.
export function aliases(r) {
  const b = r.body || {};
  if (/^aws::logs::loggroup$/i.test(r.type) && b.logGroupName) return ["loggroup:" + b.logGroupName];
  if (/^aws::ec2::keypair$/i.test(r.type) && b.keyName) return ["keypair:" + b.keyName];
  // A queue's URL is its account and its name, on whatever host was asked.
  const q = /^aws::sqs::queue$/i.test(r.type) && String(r.id).match(/:(\d{12}):([^:]+)$/);
  return q ? [`queueurl:${q[1]}/${q[2]}`] : [];
}
// named turns a bare name into the alias above, for the fields whose meaning
// is documented. A name anywhere else is only a word.
export function named(field, value) {
  if (/(^|\.)LoggingConfig\.LogGroup$/.test(field)) return "loggroup:" + value;
  if (field === "keyName") return "keypair:" + value;
  const q = value.match(/^https?:\/\/[^/]+\/(\d{12})\/([\w.-]+)$/i);
  if (q) return `queueurl:${q[1]}/${q[2]}`;
  return null;
}

export const outside = () => [];
export const roadOf = () => null;

const PROTOCOLS = { "-1": "all traffic", 1: "ICMP", 6: "TCP", 17: "UDP", 58: "ICMPv6" };
export function facts(r) {
  const b = r.body || {}, out = [];
  const add = (k, v, f) => { if (v !== undefined && v !== null && v !== "") out.push([k, String(v), f]); };
  add("Address range", b.cidrBlock, "cidrBlock");
  add("Zone", b.availabilityZone || (b.placement || {}).availabilityZone, "availabilityZone");
  add("Type", b.instanceType, "instanceType");
  add("Public address", b.publicIp, "publicIp");
  add("Private address", b.privateIpAddress, "privateIpAddress");
  for (const a of first(b.natGatewayAddressSet)) {
    add("Public address", a.publicIp, "natGatewayAddressSet");
    add("Private address", a.privateIp, "natGatewayAddressSet");
  }
  add("Why it failed", b.failureMessage, "failureMessage");
  for (const e of first(b.entrySet)) {
    const ports = e.portRange ? ` ports ${e.portRange.from} to ${e.portRange.to}` : "";
    add(`Rule ${e.ruleNumber === 32767 ? "*" : e.ruleNumber} ${e.egress ? "out" : "in"}`,
      `${e.ruleAction} ${PROTOCOLS[e.protocol] || "protocol " + e.protocol}${ports}, ${e.cidrBlock || e.ipv6CidrBlock}`, "entrySet");
  }
  add("Runtime", b.Runtime, "Runtime");
  add("Memory", b.MemorySize && b.MemorySize + " MB", "MemorySize");
  add("Versioning", b.versioning, "versioning");
  add("Version", b.version, "version");
  return out;
}

// S3 and the REST services name the resource in the path. Every Query service
// posts to "/", so a call to EC2 or IAM names nothing and is not placed.
export function eventNames(e) {
  const p = String(e.path || "");
  if (p.startsWith("arn:")) return [p];
  const fn = p.match(/^\/\d{4}-\d\d-\d\d\/functions\/([^/]+)/);
  if (fn) {
    const name = decodeURIComponent(fn[1]);
    return [name.startsWith("arn:") ? name : "arn:aws:lambda:us-east-1:000000000000:function:" + name];
  }
  const eks = p.match(/^\/clusters\/([^/]+)/);
  const bucket = p.match(/^\/([^/]+)/);
  const out = [];
  if (eks) out.push("arn:aws:eks:us-east-1:000000000000:cluster/" + eks[1]);
  if (bucket) out.push("arn:aws:s3:::" + bucket[1]);
  return out;
}

// The sender, where the server's own note names one.
export function eventSender(e) {
  const n = String(e.note || "");
  let m;
  if (e.action === "notification" && (m = n.match(/^s3 (\S+) to /))) return "arn:aws:s3:::" + m[1];
  if (e.action === "delivery" && (m = n.match(/^access logs of ([^\s:]+)/))) return "arn:aws:s3:::" + m[1];
  if (e.action === "destination" && (m = n.match(/^lambda (\S+) to /))) {
    return "arn:aws:lambda:us-east-1:000000000000:function:" + m[1];
  }
  return null;
}

// No service of this cloud is stored as a row of settings.
export const officeOf = () => "";
