// What the map needs to know about Azure: which building a type is, which
// subnet a resource stands in, and what it says about the world outside.
//
// Everything here READS a field the API reported. Nothing is worked out from
// a name or from what is usual, and every answer carries the field it came
// from, so the inspector can show it.

// Terraform's prefix for this cloud, which is how a plan says whose a
// resource is.
export const TERRAFORM = "azurerm_";

export const TITLE = "Azure";
export const SHORT = "Azure"; // on a chip, where there is no room for more
export const SEAT = { greek: "Κωνσταντινούπολις", english: "the capital" };
export const BANNER = 0x1f4e9c;
export const ROOF = "#6f8fa3", GROUND = 0xe6d8b6, GLOW = 0x3fb2ff;
// The capital has a landmark, which stands for the subscription itself.
export const LANDMARK = "sophia";
export const MARK = null;

// The first pattern that matches decides, so the narrow ones come first.
export const KIND_OF = [
  [/^nimbus\.kubernetes\/pods$/, "cell"],
  [/^nimbus\.kubernetes\/replicasets$/, "choir"],
  [/^nimbus\.kubernetes\/nodes$/, "dormitory"],
  [/^nimbus\.kubernetes\/deployments$/, "refectory"],
  [/^nimbus\.kubernetes\/services$/, "porter"],
  [/^microsoft\.containerservice\/managedclusters$/, "monastery"],
  [/^microsoft\.containerservice\/managedclusters\/agentpools$/, "insula"],
  [/^microsoft\.resources\/deployments$/, "lodge"],
  [/^microsoft\.management\/managementgroups$/, "palace"],
  [/^microsoft\.authorization\/locks$/, "chain"],
  [/\/(authorizationrules|cacertificates|sshpublickeys)$/, "seal"],
  [/\/networkrulesets$|\/firewallrules$/, "guard"],
  [/^microsoft\.compute\/(disks|snapshots)/, "pithos"],
  [/^microsoft\.compute\/(images|galleries)/, "iconshop"],
  [/^microsoft\.compute\/(availabilitysets|proximityplacementgroups|hostgroups)$/, "firewatch"],
  [/^microsoft\.compute\/virtualmachines\/extensions$/, "annex"],
  [/^microsoft\.compute\/virtualmachinescalesets$/, "insula"],
  [/^microsoft\.compute\//, "house"],
  [/^microsoft\.network\/virtualnetworks\/virtualnetworkpeerings$|^microsoft\.network\/connections$/, "bridge"],
  [/^microsoft\.network\/publicip/, "skala"],
  [/^microsoft\.network\/(localnetworkgateways|vpnsites)$/, "ally"],
  [/^microsoft\.network\/expressroute/, "causeway"],
  [/^microsoft\.network\/(virtualhubs|virtualwans)/, "forum"],
  [/^microsoft\.network\/bastionhosts/, "chalke"],
  [/^microsoft\.network\/(virtualnetworkgateways|vpngateways)/, "gatehouse"],
  [/^microsoft\.network\/private(endpoints|linkservices)$/, "passage"],
  [/^microsoft\.network\/natgateways$/, "customs"],
  [/^microsoft\.network\/loadbalancers/, "market"],
  [/^microsoft\.network\/(applicationgateways|frontdoors)|^microsoft\.cdn\//, "tetrapylon"],
  [/^microsoft\.network\/(firewallpolicies|.*waf)/, "eparch"],
  [/^microsoft\.network\/azurefirewalls/, "fortress"],
  [/^microsoft\.network\/(networksecuritygroups|applicationsecuritygroups)/, "guard"],
  [/^microsoft\.network\/routetables\/routes$/, "milestone"],
  [/^microsoft\.network\/routetables/, "milion"],
  [/^microsoft\.network\/(dnszones|privatednszones)/, "notitia"],
  [/^microsoft\.network\/trafficmanagerprofiles/, "lighthouse"],
  [/^microsoft\.network\/networkwatchers/, "watchtower"],
  [/^microsoft\.network\/networkinterfaces$/, "porch"],
  [/^microsoft\.apimanagement\/service$/, "petitions"],
  [/^microsoft\.app\/managedenvironments$/, "basin"],
  [/^microsoft\.(app\/jobs$|batch\/)/, "dromon"],
  [/^microsoft\.(app|containerinstance)\//, "shipyard"],
  [/^microsoft\.logic\//, "automaton"],
  [/^microsoft\.web\/serverfarms$/, "embolos"],
  [/^microsoft\.web\//, "workshop"],
  [/^microsoft\.storage\/storageaccounts\/managementpolicies$/, "eparch"],
  [/^microsoft\.storage\/.*\/queues$/, "steps"],
  [/^microsoft\.storage\/.*\/tables$/, "register"],
  [/^microsoft\.storage\/.*\/shares$/, "cistern"],
  [/^microsoft\.storage\/.*\/containers$/, "bay"],
  [/^microsoft\.storage\/.*\/(blob|queue|table|file)services$/, "clerk"],
  [/^microsoft\.storage\//, "granary"],
  [/^microsoft\.containerregistry\//, "kiln"],
  [/^microsoft\.cache\//, "nymphaeum"],
  [/^microsoft\.documentdb\//, "chartophylakion"],
  [/^microsoft\.(sql|dbfor[a-z]+)\/.*\/databases$/, "register"],
  [/^microsoft\.(sql|dbfor[a-z]+)\//, "genikon"],
  [/^microsoft\.keyvault\//, "treasury"],
  [/^microsoft\.managedidentity\//, "mint"],
  [/^microsoft\.authorization\/polic|\/subscriptions\/rules$/, "eparch"],
  [/^microsoft\.authorization\/|\/permissionbindings$/, "chrysobull"],
  [/\/consumergroups$/, "outlet"],
  [/\/eventsubscriptions$|^microsoft\.eventgrid\/namespaces\/client|\/topics\/subscriptions$/, "station"],
  [/^microsoft\.servicebus\/namespaces\/queues$/, "steps"],
  [/^microsoft\.eventhub\//, "aqueduct"],
  [/^microsoft\.relay\//, "signalfire"],
  [/^microsoft\.eventgrid\/partner/, "latins"],
  [/^microsoft\.(servicebus\/namespaces|eventgrid\/(namespaces|domains))$/, "logothesion"],
  [/^microsoft\.(eventgrid|servicebus)\//, "dromos"],
  [/^microsoft\.insights\/actiongroups$/, "vigla"],
  [/^microsoft\.insights\/autoscalesettings$/, "annona"],
  [/^microsoft\.insights\/diagnosticsettings$/, "notary"],
  [/^microsoft\.(insights\/metricalerts|alertsmanagement\/)/, "watchtower"],
  [/^microsoft\.(insights|operationalinsights|operationsmanagement)\//, "library"],
  [/^microsoft\.(recoveryservices|dataprotection)\//, "hospital"],
];

// FORMS is what a field does to a building, see map-forms.js: for a type, what
// is read and [the form, its words, the field], or null for the ordinary one.
const partitions = (b) => { const n = (b.properties || {}).partitionCount; return Number.isInteger(n) && n > 1 ? [Math.min(6, n), `${n} channels, one for each partition`, "properties.partitionCount"] : null; };
const open = (b) => { const p = (b.properties || {}).publicAccess; return p && !/^none$/i.test(p) ? [1, "its door open: anybody may read it", "properties.publicAccess"] : null; };
export const FORMS = [
  [/^microsoft\.eventhub\/namespaces\/eventhubs$/, partitions],
  [/^microsoft\.storage\/.*\/containers$/, open],
  [/^microsoft\.compute\/snapshots$/, () => [1, "one sealed jar: a snapshot", "type"]],
  [/\/(securityrules|networkrulesets|firewallrules)$/, () => [1, "one guard: a single rule", "type"]],
  [/^microsoft\.relay\/namespaces\/(hybridconnections|wcfrelays)$/, (b) => ((b.properties || {}).listenerCount === 0 ? [1, "unlit: nobody listens", "properties.listenerCount"] : null)],
];

// COUNTS is the field that says how many of something a resource is, with the
// word before the number where it is not simply their number. SIZE is the field
// that says how large one is, and how many cores that means: from the parts of
// a machine's name that the cloud documents, and null for any other.
export const COUNTS = [
  [/^nimbus\.kubernetes\/(deployments|replicasets)$/, "properties.replicas"],
  [/^microsoft\.containerservice\/managedclusters\/agentpools$/, "properties.count"],
  [/^microsoft\.(compute\/virtualmachinescalesets|web\/serverfarms)$/, "sku.capacity"],
  [/^microsoft\.app\/containerapps$/, "properties.template.scale.minReplicas", "at least"],
];
export const SIZE = {
  "microsoft.compute/virtualmachines": ["properties.hardwareProfile.vmSize", (s) => { const m = String(s).match(/^(?:Standard|Basic)_[A-Z]+(\d+)/i); return m && Number(m[1]); }],
};

// A site says itself, in `kind`, that it runs functions.
export const kindFrom = (r, type) =>
  (/^microsoft\.web\/sites(\/slots)?$/.test(type) && /functionapp/i.test((r.body || {}).kind || "") ? "racecourse" : null);

const props = (r) => (r.body || {}).properties || {};
const first = (list) => (Array.isArray(list) ? list : []);

// placeOf returns [the subnet or network a resource says it is in, the field
// that says so], or null. A web app's virtualNetworkSubnetId is left out on
// purpose: it is where the app's OUTGOING calls enter the network, and the
// app itself does not stand there. It is still drawn, as a connection.
export function placeOf(r) {
  const p = props(r);
  for (const [name, list] of [
    ["ipConfigurations", p.ipConfigurations], ["gatewayIPConfigurations", p.gatewayIPConfigurations],
    ["frontendIPConfigurations", p.frontendIPConfigurations],
  ]) {
    for (let i = 0; i < first(list).length; i++) {
      const id = (((list[i] || {}).properties || {}).subnet || {}).id;
      if (id) return [id, `properties.${name}[${i}].properties.subnet.id`];
    }
  }
  if (p.subnet && p.subnet.id) return [p.subnet.id, "properties.subnet.id"];
  if (p.vnetConfiguration && p.vnetConfiguration.infrastructureSubnetId) {
    return [p.vnetConfiguration.infrastructureSubnetId, "properties.vnetConfiguration.infrastructureSubnetId"];
  }
  if (p.network && p.network.delegatedSubnetResourceId) {
    return [p.network.delegatedSubnetResourceId, "properties.network.delegatedSubnetResourceId"];
  }
  if (typeof p.subnetId === "string" && p.subnetId) return [p.subnetId, "properties.subnetId"];
  const pools = [...new Set(first(p.agentPoolProfiles).map((a) => a && a.vnetSubnetID).filter(Boolean))];
  // Pools in two subnets put the cluster in neither.
  if (pools.length === 1) return [pools[0], "properties.agentPoolProfiles[].vnetSubnetID"];
  return null;
}

// followPlace is for a resource that names its place through another one: a
// virtual machine names its network interfaces, and those name the subnet.
export function followPlace(r) {
  const nics = first((props(r).networkProfile || {}).networkInterfaces);
  return nics.map((n, i) => [n && n.id, `properties.networkProfile.networkInterfaces[${i}].id`]).filter((x) => x[0]);
}

// A Kubernetes service's "status" is its kind, ClusterIP and so on, which is
// not a state it is in.
const kubeStatus = (r, field, word) => (/\/services$/i.test(r.type) ? [] : [[field, word]]);

// status is the words the API used, most telling first.
export function statusOf(r) {
  const p = props(r);
  if (String(r.type || "").toLowerCase().startsWith("nimbus.kubernetes/")) return kubeStatus(r, "properties.status", p.status);
  const out = [["properties.provisioningState", p.provisioningState]];
  for (const f of ["state", "status", "runningStatus", "connectionStatus", "peeringState", "circuitProvisioningState"]) {
    if (typeof p[f] === "string") out.push(["properties." + f, p[f]]);
  }
  // Whether a machine is on is Nimbus's own field: Azure has it in the instance view.
  if (typeof (r.body || {}).nimbusPower === "string") out.push(["power state", r.body.nimbusPower]);
  return out;
}

// The words for a connection, by the last named field of its path.
export const linkSays = () => ({});
export const EDGE_KINDS = [
  [/networkSecurityGroup/i, "guarded by"],
  [/routeTable/i, "routes from"],
  [/managedEnvironmentId|environmentId|serverFarmId/i, "runs in"],
  [/remoteVirtualNetwork/i, "peering"],
  [/privateLinkServiceId/i, "private link"],
  [/publicIP/i, "public address"],
  [/^backend/i, "sends traffic to"],
  [/subnet/i, "network"],
  [/networkInterfaces/i, "network"],
  [/workspace/i, "logs to"],
  [/destination|deadLetter|endpoint/i, "delivers to"],
  [/identit/i, "identity"],
  [/^properties\.scope$/i, "grants on"],
  [/^properties\.(topic|source)$/i, "events from"],
];

// Names of things Azure keeps itself, which no subscription ever holds.
export const isCatalogue = (s) => /\/providers\/microsoft\.authorization\/(roledefinitions|policydefinitions)\//i.test(s);

// A resource writing down its own name is not naming another one.
export const isSelf = () => false;

// officeOf is the name of a storage account's blob, file, queue or table
// service. Its own is "default" for all four. It keeps the service's settings,
// and what the service holds stands in the account's yard beside it.
export const officeOf = (r) => { const m = String(r.type).match(/\/(blob|queue|table|file)services$/i); return m ? m[1].toLowerCase() + " service" : ""; };

export const looksLikeID = (s) => /^\/subscriptions\/[^/]+\/resourcegroups\/[^/]+\/providers\/[^/]+\/[^/]+\/[^/]+/i.test(s);

// resolve finds the resource a string names. ARM names the parts of a
// resource with its own ID and two more segments each, and a part is not
// stored by itself, so those are walked back to the resource they belong to.
export function resolve(text, has) {
  if (!/^\/(subscriptions|providers)\//i.test(text)) return null;
  let id = text.toLowerCase().replace(/\/+$/, "");
  if (has(id)) return id; // at a subscription, or above it
  while (looksLikeID(id)) {
    if (has(id)) return id;
    id = id.split("/").slice(0, -2).join("/");
  }
  return null;
}

// aliases are the other exact names a resource goes by: its hostnames.
export function aliases(r) {
  const p = props(r);
  const out = [];
  for (const h of [p.defaultHostName, p.fqdn, p.loginServer, p.fullyQualifiedDomainName, p.hostName,
    ((p.configuration || {}).ingress || {}).fqdn, p.gatewayUrl, p.gatewayRegionalUrl, p.portalUrl, p.developerPortalUrl, p.managementApiUrl, p.scmUrl,
    p.vaultUri, p.documentEndpoint, p.serviceBusEndpoint, p.endpoint, (p.dnsConfig || {}).fqdn, (p.dnsSettings || {}).fqdn, p.privateFQDN,
    ...Object.values(p.primaryEndpoints || {}), (p.topicsConfiguration || {}).hostname, (p.topicSpacesConfiguration || {}).hostname]) {
    if (typeof h === "string" && h) out.push(h);
  }
  return out;
}

// outside lists what a resource says about places Nimbus does not hold:
// [the hostname or address, the field, the words for the connection].
export function outside(r) {
  const p = props(r), type = String(r.type || "").toLowerCase();
  const out = [];
  if (type.endsWith("/eventsubscriptions")) {
    for (const holder of ["destination", "deliveryWithResourceIdentity.destination"]) {
      const d = holder.split(".").reduce((o, k) => (o || {})[k], p) || {};
      const url = (d.properties || {}).endpointBaseUrl || (d.properties || {}).endpointUrl;
      if (url) out.push([url, `properties.${holder}.properties.endpointBaseUrl`, "delivers to"]);
    }
  }
  if (type === "microsoft.network/trafficmanagerprofiles/externalendpoints" && p.target) {
    out.push([p.target, "properties.target", "sends traffic to"]);
  }
  if (type.startsWith("microsoft.apimanagement/service/") && (p.serviceUrl || (type.endsWith("/backends") && p.url))) {
    out.push([p.serviceUrl || p.url, p.serviceUrl ? "properties.serviceUrl" : "properties.url", "calls"]);
  }
  return out;
}

// roadOf describes a resource that IS a connection between two others.
export function roadOf(r) {
  const p = props(r), type = String(r.type || "").toLowerCase();
  if (type === "microsoft.network/virtualnetworks/virtualnetworkpeerings") {
    return {
      kind: "peering", state: p.peeringState || "", stateField: "properties.peeringState",
      a: String(r.id).split(/\/virtualNetworkPeerings\//i)[0], aField: "the peering's own ID",
      b: (p.remoteVirtualNetwork || {}).id || "", bField: "properties.remoteVirtualNetwork.id",
      note: "Peering joins these two networks only. It does not carry on to a third.",
    };
  }
  if (type === "microsoft.network/connections") {
    const far = p.localNetworkGateway2 ? "localNetworkGateway2" : p.peer ? "peer" : "virtualNetworkGateway2";
    return {
      kind: far === "peer" ? "dedicated circuit" : "VPN", state: p.connectionStatus || "", stateField: "properties.connectionStatus",
      a: (p.virtualNetworkGateway1 || {}).id || "", aField: "properties.virtualNetworkGateway1.id",
      b: (p[far] || {}).id || "", bField: `properties.${far}.id`, note: p.connectionType ? "Type " + p.connectionType : "",
    };
  }
  return null;
}

// facts are the lines worth reading without opening the body.
export function facts(r) {
  const p = props(r), out = [];
  const add = (k, v, f) => { if (v !== undefined && v !== null && v !== "") out.push([k, String(v), f]); };
  add("Address space", first((p.addressSpace || {}).addressPrefixes).join(", "), "properties.addressSpace.addressPrefixes");
  add("Address range", p.addressPrefix || first(p.addressPrefixes).join(", "), "properties.addressPrefix");
  const sp = p.serviceProviderProperties || {};
  add("Bandwidth", sp.bandwidthInMbps && sp.bandwidthInMbps + " Mbps", "properties.serviceProviderProperties.bandwidthInMbps");
  add("Provider", sp.serviceProviderName, "properties.serviceProviderProperties.serviceProviderName");
  add("Gateway address", p.gatewayIpAddress, "properties.gatewayIpAddress");
  add("Public address", p.ipAddress, "properties.ipAddress");
  add("Size", (p.hardwareProfile || {}).vmSize, "properties.hardwareProfile.vmSize");
  add("Hostname", aliases(r)[0], "the hostname it reports");
  add("SKU", ((r.body || {}).sku || {}).name, "sku.name");
  add("Rules", Array.isArray(p.securityRules) ? p.securityRules.length : "", "properties.securityRules");
  return out;
}

// eventKeys are the names a recorded event may carry for a resource. ARM's
// request path is the resource's own ID.
export const eventNames = (e) => [e.path];
// What a delivery's note says sent it. Event Grid's names only the target.
export const eventSender = () => null;
