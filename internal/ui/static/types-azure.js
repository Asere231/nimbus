// Azure's resource types: the badge, colour and human label for each one,
// plus the sibling ordering and the types that exist only so ARM has
// something to address.
//
// Short badge + colour per type. A type that is not here falls back to an
// abbreviation of the last path segment, so one nobody has styled still
// gets a card that reads sensibly.

export const TYPES = {
  "microsoft.resources/subscriptions": ["SUB", "#a371f7", "Subscription"],
  "microsoft.resources/resourcegroups": ["RG", "#4aa3ff", "Resource group"],
  "microsoft.resources/deployments": ["DEPLOY", "#a371f7", "Template deployment"],
  "microsoft.network/virtualnetworks": ["VNET", "#39c5cf", "Virtual network"],
  "microsoft.network/virtualnetworks/subnets": ["SNET", "#56d4bc", "Subnet"],
  "microsoft.network/networksecuritygroups": ["NSG", "#f0883e", "Network security group"],
  "microsoft.network/publicipaddresses": ["PIP", "#d2a8ff", "Public IP"],
  "microsoft.network/networkinterfaces": ["NIC", "#79c0ff", "Network interface"],
  "microsoft.network/loadbalancers": ["LB", "#ffa657", "Load balancer"],
  "microsoft.network/routetables": ["RT", "#a5d6ff", "Route table"],
  "microsoft.storage/storageaccounts": ["ST", "#3fb950", "Storage account"],
  "microsoft.storage/storageaccounts/blobservices/containers": ["BLOB", "#2ea043", "Blob container"],
  "microsoft.storage/storageaccounts/blobservices": ["BSVC", "#8b949e", "Blob service"],
  "microsoft.storage/storageaccounts/queueservices": ["QSVC", "#8b949e", "Queue service"],
  "microsoft.storage/storageaccounts/tableservices": ["TSVC", "#8b949e", "Table service"],
  "microsoft.storage/storageaccounts/queueservices/queues": ["QUE", "#2ea043", "Storage queue"],
  "microsoft.storage/storageaccounts/tableservices/tables": ["TBL", "#2ea043", "Storage table"],
  "microsoft.storage/storageaccounts/fileservices": ["FSVC", "#8b949e", "File service"],
  "microsoft.storage/storageaccounts/fileservices/shares": ["SHR", "#2ea043", "File share"],
  "microsoft.containerservice/managedclusters": ["AKS", "#326ce5", "Kubernetes cluster"],
  "microsoft.containerservice/managedclusters/agentpools": ["POOL", "#5b8def", "Node pool"],
  "nimbus.kubernetes/nodes": ["NODE", "#326ce5", "Node"],
  "nimbus.kubernetes/deployments": ["DEPL", "#7aa2f7", "Deployment"],
  "nimbus.kubernetes/pods": ["POD", "#3fb950", "Pod"],
  "nimbus.kubernetes/services": ["SVC", "#ffa657", "Service"],
  "microsoft.containerregistry/registries": ["ACR", "#58a6ff", "Container registry"],
  "microsoft.keyvault/vaults": ["KV", "#e3b341", "Key vault"],
  "microsoft.managedidentity/userassignedidentities": ["ID", "#bc8cff", "Managed identity"],
  "microsoft.authorization/roleassignments": ["ROLE", "#f0883e", "Role assignment"],
  "microsoft.operationalinsights/workspaces": ["LAW", "#8b949e", "Log Analytics"],
  "microsoft.web/serverfarms": ["ASP", "#1f6feb", "App Service plan"],
  "microsoft.web/sites": ["APP", "#388bfd", "App Service"],
  "microsoft.compute/virtualmachines": ["VM", "#f778ba", "Virtual machine"],
  "microsoft.compute/virtualmachines/extensions": ["EXT", "#f9a8d4", "VM extension"],
  "microsoft.compute/virtualmachinescalesets": ["VMSS", "#f778ba", "Scale set"],
  "microsoft.compute/disks": ["DISK", "#d2a8ff", "Managed disk"],
  "microsoft.compute/snapshots": ["SNAP", "#b392f0", "Snapshot"],
  "microsoft.compute/availabilitysets": ["AVSET", "#8b949e", "Availability set"],
  "microsoft.compute/images": ["IMG", "#8b949e", "Image"],
  "microsoft.compute/galleries": ["GAL", "#8b949e", "Compute gallery"],
  "microsoft.compute/sshpublickeys": ["SSH", "#8b949e", "SSH public key"],
  "microsoft.compute/proximityplacementgroups": ["PPG", "#8b949e", "Proximity placement group"],
  "microsoft.network/networksecuritygroups/securityrules": ["RULE", "#f0883e", "Security rule"],
  "microsoft.network/natgateways": ["NAT", "#39c5cf", "NAT gateway"],
  "microsoft.network/routetables/routes": ["ROUTE", "#a5d6ff", "Route"],
  "microsoft.network/virtualnetworks/virtualnetworkpeerings": ["PEER", "#56d4bc", "VNet peering"],
  "microsoft.network/privateendpoints": ["PE", "#79c0ff", "Private endpoint"],
  "microsoft.network/privatednszones": ["PDNS", "#a5d6ff", "Private DNS zone"],
  "microsoft.network/privatednszones/virtualnetworklinks": ["LINK", "#a5d6ff", "Private DNS link"],
  "microsoft.network/dnszones": ["DNS", "#a5d6ff", "DNS zone"],
  "microsoft.network/applicationgateways": ["AGW", "#ffa657", "Application gateway"],
  "microsoft.network/azurefirewalls": ["FW", "#f0883e", "Azure Firewall"],
  "microsoft.network/firewallpolicies": ["FWP", "#f0883e", "Firewall policy"],
  "microsoft.network/bastionhosts": ["BAS", "#d2a8ff", "Bastion host"],
  "microsoft.network/applicationsecuritygroups": ["ASG", "#f0883e", "Application security group"],
  "microsoft.network/virtualnetworkgateways": ["VGW", "#39c5cf", "VNet gateway"],
  "microsoft.network/networkwatchers": ["NW", "#8b949e", "Network watcher"],
  "microsoft.web/sites/slots": ["SLOT", "#388bfd", "Deployment slot"],
  "microsoft.web/staticsites": ["SWA", "#388bfd", "Static web app"],
  "microsoft.insights/components": ["AI", "#bc8cff", "Application Insights"],
  "microsoft.insights/autoscalesettings": ["SCALE", "#8b949e", "Autoscale setting"],
  "microsoft.insights/actiongroups": ["AG", "#8b949e", "Action group"],
  "microsoft.insights/metricalerts": ["ALERT", "#f0883e", "Metric alert"],
  "microsoft.sql/servers": ["SQL", "#3fb950", "SQL server"],
  "microsoft.sql/servers/databases": ["DB", "#2ea043", "SQL database"],
  "microsoft.sql/servers/firewallrules": ["SQLFW", "#8b949e", "SQL firewall rule"],
  "microsoft.documentdb/databaseaccounts": ["COSMOS", "#39c5cf", "Cosmos DB account"],
  "microsoft.cache/redis": ["REDIS", "#f85149", "Redis cache"],
  "microsoft.dbforpostgresql/flexibleservers": ["PG", "#58a6ff", "PostgreSQL server"],
  "microsoft.dbformysql/flexibleservers": ["MYSQL", "#58a6ff", "MySQL server"],
  "microsoft.servicebus/namespaces": ["SB", "#a371f7", "Service Bus namespace"],
  "microsoft.servicebus/namespaces/queues": ["SBQ", "#b392f0", "Service Bus queue"],
  "microsoft.servicebus/namespaces/topics": ["SBT", "#b392f0", "Service Bus topic"],
  "microsoft.servicebus/namespaces/topics/subscriptions": ["SBS", "#b392f0", "Service Bus subscription"],
  "microsoft.servicebus/namespaces/topics/subscriptions/rules": ["SBR", "#8b949e", "Service Bus subscription rule"],
  "microsoft.servicebus/namespaces/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.servicebus/namespaces/queues/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.servicebus/namespaces/topics/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.servicebus/namespaces/networkrulesets": ["NET", "#8b949e", "Network rule set"],
  "microsoft.relay/namespaces": ["RLY", "#a371f7", "Relay namespace"],
  "microsoft.relay/namespaces/hybridconnections": ["HC", "#b392f0", "Hybrid connection"],
  "microsoft.relay/namespaces/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.relay/namespaces/hybridconnections/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.relay/namespaces/networkrulesets": ["NET", "#8b949e", "Network rule set"],
  "microsoft.eventhub/namespaces": ["EH", "#a371f7", "Event Hubs namespace"],
  "microsoft.eventhub/namespaces/eventhubs": ["HUB", "#b392f0", "Event hub"],
  "microsoft.eventhub/namespaces/eventhubs/consumergroups": ["CG", "#8b949e", "Consumer group"],
  "microsoft.eventhub/namespaces/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.eventhub/namespaces/eventhubs/authorizationrules": ["SAS", "#d29922", "Shared access policy"],
  "microsoft.eventhub/namespaces/networkrulesets": ["NET", "#8b949e", "Network rule set"],
  "microsoft.containerinstance/containergroups": ["ACI", "#58a6ff", "Container group"],
  "microsoft.app/managedenvironments": ["ENV", "#1f6feb", "Container Apps environment"],
  "microsoft.app/containerapps": ["CAPP", "#388bfd", "Container app"],
  "microsoft.app/jobs": ["JOB", "#388bfd", "Container Apps job"],
  "microsoft.logic/workflows": ["FLOW", "#ffa657", "Logic app"],
  "microsoft.authorization/policydefinitions": ["POL", "#8b949e", "Policy definition"],
  "microsoft.authorization/policyassignments": ["PASG", "#8b949e", "Policy assignment"],
  "microsoft.eventgrid/topics": ["EGT", "#a371f7", "Event Grid topic"],
  "microsoft.eventgrid/topics/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.eventgrid/domains": ["EGD", "#a371f7", "Event Grid domain"],
  "microsoft.eventgrid/domains/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.eventgrid/domains/topics": ["EGDT", "#b392f0", "Event Grid domain topic"],
  "microsoft.eventgrid/domains/topics/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.eventgrid/systemtopics": ["EGSYS", "#a371f7", "Event Grid system topic"],
  "microsoft.eventgrid/systemtopics/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.eventgrid/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.alertsmanagement/alerts": ["ALR", "#f85149", "Azure Monitor alert"],
  "microsoft.eventgrid/namespaces": ["EGN", "#a371f7", "Event Grid namespace"],
  "microsoft.eventgrid/namespaces/clients": ["MQC", "#7ee787", "MQTT client"],
  "microsoft.eventgrid/namespaces/clientgroups": ["MQG", "#7ee787", "MQTT client group"],
  "microsoft.eventgrid/namespaces/topicspaces": ["MQT", "#b392f0", "MQTT topic space"],
  "microsoft.eventgrid/namespaces/permissionbindings": ["MQP", "#d29922", "MQTT permission binding"],
  "microsoft.eventgrid/namespaces/cacertificates": ["MQA", "#d29922", "MQTT CA certificate"],
  "microsoft.eventgrid/namespaces/topics": ["EGNT", "#b392f0", "Namespace topic"],
  "microsoft.eventgrid/namespaces/topics/eventsubscriptions": ["EGS", "#b392f0", "Event subscription"],
  "microsoft.eventgrid/namespaces/privateendpointconnections": ["PEC", "#8b949e", "Private endpoint connection"],
  "microsoft.eventgrid/partnernamespaces": ["EGPN", "#a371f7", "Event Grid partner namespace"],
  "microsoft.eventgrid/partnerregistrations": ["EGPR", "#8b949e", "Event Grid partner registration"],
  "microsoft.network/trafficmanagerprofiles": ["TM", "#39c5cf", "Traffic Manager profile"],
  "microsoft.network/trafficmanagerprofiles/azureendpoints": ["TMEP", "#56d4bc", "Traffic Manager endpoint"],
  "microsoft.network/trafficmanagerprofiles/externalendpoints": ["TMEP", "#56d4bc", "External endpoint"],
  "microsoft.network/trafficmanagerprofiles/nestedendpoints": ["TMEP", "#56d4bc", "Nested endpoint"],
  "microsoft.apimanagement/service": ["APIM", "#ffa657", "API Management"],
  "microsoft.authorization/locks": ["LOCK", "#f85149", "Management lock"],
  "microsoft.management/managementgroups": ["MG", "#a371f7", "Management group"],
  "microsoft.insights/diagnosticsettings": ["DIAG", "#8b949e", "Diagnostic setting"],
  "microsoft.storage/storageaccounts/managementpolicies": ["LIFE", "#8b949e", "Storage lifecycle policy"],
};


// Siblings are ordered so a stack reads the way it was built -- network
// before storage before compute -- rather than alphabetically.
export const ORDER = ["subscriptions", "resourcegroups", "virtualnetworks", "subnets", "networksecuritygroups",
  "storageaccounts", "containers", "managedclusters", "agentpools", "nodes", "deployments", "services", "pods"];

// Types that exist only so ARM has something to address. A storage account
// really does have blobServices/default and three siblings -- azurerm polls
// them -- but drawing four "default" boxes under every account is noise.
// They are skipped and their children lifted to the grandparent, so a
// container appears directly under its account, which is how people think
// about it. A job's executions are its history, up to a hundred of them, and
// are read with `az containerapp job execution list`. An API Management
// service's portal settings and tenant access are three and one more, made
// by the service and not by whoever created it.
export const PASSTHROUGH = /\/(blob|queue|table|file)services$|^microsoft\.app\/jobs\/executions$|^microsoft\.apimanagement\/service\/(portalsettings|tenant)$|^microsoft\.web\/sites(\/slots)?\/(config|basicpublishingcredentialspolicies)$/;

// The type at the top of the tree, which the toolbar's toggle hides.
export const ROOT_TYPE = "microsoft.resources/subscriptions";
export const ROOT_LABEL = "subscriptions";

// The type a resource names when it says which group it belongs to. The
// plan overlay uses it to park a not-yet-created resource in the right
// place; AWS has no equivalent, so it has none.
export const GROUP_TYPE = "microsoft.resources/resourcegroups";

// ROLE_ASSIGNMENT was the FIRST Azure relationship that is not
// containment: a principal somewhere in the graph granted access to a
// resource somewhere else. render.js draws these as dashed links.
export const ROLE_ASSIGNMENT = "microsoft.authorization/roleassignments";

// CONTAINER_APP is the second. An app's ARM parent is its resource group,
// because that is where its id says it lives -- the environment is a
// REFERENCE in properties.managedEnvironmentId, structurally the same kind
// of thing as a role assignment's scope. So it is drawn as a link rather
// than by nesting the app inside the environment, which would make the
// graph disagree with the resource id.
export const CONTAINER_APP = "microsoft.app/containerapps";

// CONTAINER_JOB runs in an environment in the same way, under the other name
// that reference has.
export const CONTAINER_JOB = "microsoft.app/jobs";

// identityLinks returns the from/to pairs to draw for a set of laid-out
// nodes -- every non-containment edge, not only the identity ones it was
// written for. A cloud without such a relationship simply does not export
// it.
export function identityLinks(nodes) {
  // principalId -> the node that OWNS that principal. A user-assigned
  // identity reports it in properties; everything else carries one in
  // `identity`. A role assignment also has a principalId in properties, but
  // it REFERS to a principal rather than owning one -- counting it would
  // make every link start and end at the assignment itself.
  const owners = new Map();
  for (const n of nodes) {
    const type = (n.r.type || "").toLowerCase();
    if (type === ROLE_ASSIGNMENT) continue;
    const body = n.r.body || {};
    const props = body.properties || {};
    if (type === "microsoft.managedidentity/userassignedidentities" && props.principalId) {
      owners.set(String(props.principalId).toLowerCase(), n);
    }
    if (body.identity && body.identity.principalId) {
      owners.set(String(body.identity.principalId).toLowerCase(), n);
    }
  }
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const out = [];
  for (const n of nodes) {
    if ((n.r.type || "").toLowerCase() !== ROLE_ASSIGNMENT) continue;
    const props = (n.r.body && n.r.body.properties) || {};
    const from = owners.get(String(props.principalId || "").toLowerCase());
    const to = byKey.get(String(props.scope || "").toLowerCase());
    if (!from || !to || from === to) continue;
    out.push({ from, to, label: roleName(props.roleDefinitionId) });
  }

  // A container app, or a job, to the environment it runs in.
  for (const n of nodes) {
    if (![CONTAINER_APP, CONTAINER_JOB].includes((n.r.type || "").toLowerCase())) continue;
    const props = (n.r.body && n.r.body.properties) || {};
    const to = byKey.get(String(props.managedEnvironmentId || props.environmentId || "").toLowerCase());
    if (!to || to === n) continue;
    out.push({ from: n, to, label: "environment" });
  }
  return out;
}

// Built-in role names, for labelling assignments and their links. A display
// convenience only: the authoritative table is builtInRoles in
// internal/azure/authorization.go, and anything missing here falls back to
// the GUID, which is still correct, just unfriendly.
export const ROLE_NAMES = {
  "8e3af657-a8ff-443c-a75c-2fe8c4bcb635": "Owner",
  "b24988ac-6180-42a0-ab88-20f7382dd24c": "Contributor",
  "acdd72a7-3385-48ef-bd42-f606fba81ae7": "Reader",
  "18d7d88d-d35e-4fb5-a5c3-7773c20a72d9": "User Access Administrator",
  "f58310d9-a9f6-439a-9e8d-f62e7b41a168": "Role Based Access Control Administrator",
  "00482a5a-887f-4fb3-b363-3b7fe8e74483": "Key Vault Administrator",
  "b86a8fe4-44ce-4948-aee5-eccb2c155cd7": "Key Vault Secrets Officer",
  "4633458b-17de-408a-b874-0445c86b69e6": "Key Vault Secrets User",
  "21090545-7ca7-4776-b22c-e363652d74d2": "Key Vault Reader",
  "7f951dda-4ed3-4680-a7ca-43fe172d538d": "AcrPull",
  "8311e382-0749-4cb8-b61a-304f252e45ec": "AcrPush",
  "ba92f5b4-2d11-453d-a403-e96b0029c9fe": "Storage Blob Data Contributor",
  "2a2b9908-6ea1-4ae2-8e65-a410df84e7d1": "Storage Blob Data Reader",
  "f1a07417-d97a-45cb-824c-7a7467783830": "Managed Identity Operator",
  "4abbcc35-e782-43d8-92c5-2d3f1bd2253f": "AKS Cluster User",
};
export function roleName(roleDefinitionId) {
  const guid = String(roleDefinitionId || "").split("/").pop().toLowerCase();
  return ROLE_NAMES[guid] || guid.slice(0, 8) || "role";
}


// displayName is what a card shows. A role assignment's name is a GUID
// nobody chose; the role it grants is the only part worth reading.
// The type whose children the Kubernetes view draws; see types-aws.js.
export const K8S_CLUSTER_TYPE = "microsoft.containerservice/managedclusters";

export function displayName(r) {
  if ((r.type || "").toLowerCase() === "microsoft.authorization/roleassignments") {
    const props = (r.body && r.body.properties) || {};
    return roleName(props.roleDefinitionId);
  }
  return (r.body && r.body.displayName) ? r.body.displayName + " (" + r.name.slice(0, 8) + ")" : r.name;
}

// --- the network view's model ----------------------------------------------
//
// What the shared network view needs to know about Azure's networking, so
// that `network.js` can draw three clouds without naming any of their
// types. The uniform fact the view rests on: in every cloud a subnet is a
// stored resource that NAMES its network. Azure names it by parent id,
// which is also what the topology view nests on.
//
// Azure is the only one of the three with two things attached to a SUBNET
// (a security group and a route table) and the only one where an instance
// takes two hops to reach one: a VM names its network interfaces, and a
// NIC's ipConfigurations name the subnet. AWS and GCP both name a subnet
// directly.
export const NETWORK = {
  networkType: "microsoft.network/virtualnetworks",
  subnetType: "microsoft.network/virtualnetworks/subnets",
  instanceType: "microsoft.compute/virtualmachines",

  // A VNet's own address space, shown beside its name.
  prefixesOf: (r) => (((r.body || {}).properties || {}).addressSpace || {}).addressPrefixes || [],

  cidrOf: (r) => {
    const p = (r.body || {}).properties || {};
    return p.addressPrefix || (p.addressPrefixes || [])[0] || "";
  },

  // The subnet's network. Azure's hierarchy puts a subnet under its VNet,
  // so the parent id IS the answer.
  networkOf: (r) => String(r.parentId || "").toLowerCase(),

  // A security group and a route table, each by resource id. The order is
  // the order they are drawn in, right to left. The second argument --
  // every resource -- is what AWS needs to find a route table that names
  // the subnet rather than the other way round; Azure's subnet points at
  // both of its attachments and ignores it.
  chipsOf: (r) => {
    const p = (r.body || {}).properties || {};
    const out = [];
    const rt = p.routeTable && p.routeTable.id;
    const nsg = p.networkSecurityGroup && p.networkSecurityGroup.id;
    if (rt) out.push({ kind: "rt", id: rt, label: "Route table" });
    if (nsg) out.push({ kind: "nsg", id: nsg, label: "Network security group" });
    return out;
  },

  // VM -> NIC -> subnet. The NIC ids a machine names, for the view to
  // follow; it resolves them itself because it holds every resource.
  instanceHops: (r) => {
    const nics = (((r.body || {}).properties || {}).networkProfile || {}).networkInterfaces || [];
    return nics.map((n) => String(n.id || "").toLowerCase()).filter(Boolean);
  },
  // What a NIC points at, which is the second hop.
  hopType: "microsoft.network/networkinterfaces",
  hopSubnet: (r) => {
    const configs = ((r.body || {}).properties || {}).ipConfigurations || [];
    for (const c of configs) {
      const id = ((c.properties || {}).subnet || {}).id;
      if (id) return String(id).toLowerCase();
    }
    return "";
  },

  // A machine worth distinguishing from a record, and its size.
  instanceLabel: (r) => (((r.body || {}).properties || {}).hardwareProfile || {}).vmSize || "",

  // Peerings are their own type and name the VNet at the far end. The only
  // cross-network relationship any of the three clouds has here.
  peeringType: "microsoft.network/virtualnetworks/virtualnetworkpeerings",
  peeringEnds: (r) => {
    const p = (r.body || {}).properties || {};
    return {
      from: String(r.id).split(/\/virtualNetworkPeerings\//i)[0].toLowerCase(),
      to: String((p.remoteVirtualNetwork && p.remoteVirtualNetwork.id) || "").toLowerCase(),
      state: p.peeringState || "",
    };
  },

  // Which types belong in the "attached to nothing" column. An unattached
  // security group is usually a mistake and is invisible in the tree.
  isNetworkResource: (type) => {
    const t = (type || "").toLowerCase();
    if (!t.startsWith("microsoft.network/")) return false;
    if (t === "microsoft.network/virtualnetworks") return false;
    return !t.includes("/virtualnetworks/"); // subnets, peerings
  },
};

// vaultCount summarises a vault's mixed contents by kind, because "4 secrets"
// would be wrong for a vault holding one secret, two keys and a certificate.
//
// It lives here rather than in inspector-azure.js for the reason CLAUDE.md
// gives: the pure parts stay out of the DOM so they can be tested. The
// inspector imports api.js, which reads `location` at module load, so nothing
// that imports it can be loaded under node at all -- which is why the other
// tests read that file as TEXT instead.
export function vaultCount(objects) {
  if (!objects.length) return "empty";
  const n = {};
  for (const o of objects) {
    const kind = o.kind || "secret";
    n[kind] = (n[kind] || 0) + 1;
  }
  const plural = { secret: "secrets", key: "keys", certificate: "certificates" };
  const parts = [];
  // A FIXED order, so the panel does not reshuffle as a vault's contents
  // change -- the same argument the grouped KQL result needed.
  for (const kind of ["secret", "key", "certificate"]) {
    if (n[kind]) parts.push(`${n[kind]} ${n[kind] === 1 ? kind : plural[kind]}`);
  }
  return parts.join(", ");
}
