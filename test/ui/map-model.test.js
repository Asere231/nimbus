// What the map claims about a stack. Every test here is about not lying:
// each resource counted once, each placed where it says it is, each line
// carrying the field it came from.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";

import { buildModel, tally, hostOf } from "../../internal/ui/static/map-model.js";
import { buildLinks, connectionsOf, reachOf } from "../../internal/ui/static/map-links.js";
import { courierFor, gateOf } from "../../internal/ui/static/map-traffic.js";
import { classify, statusOf, kindOf, tableOf } from "../../internal/ui/static/map-clouds.js";
import { KINDS, GROUPS } from "../../internal/ui/static/map-kinds.js";
import { TYPES as azureTypes } from "../../internal/ui/static/types-azure.js";
import { TYPES as awsTypes } from "../../internal/ui/static/types-aws.js";
import { TYPES as gcpTypes } from "../../internal/ui/static/types-gcp.js";

import { layoutMap, fallen } from "../../internal/ui/static/map-layout.js";
import { groundOf } from "../../internal/ui/static/replay.js";
const fixture = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url)));
const asMap = (list) => new Map(list.map((r) => [r.id.toLowerCase(), r]));
const SUB = "/subscriptions/s", RG = SUB + "/resourceGroups/rg", NET = RG + "/providers/Microsoft.Network/";
const az = (id, type, body = {}, parentId = RG) =>
  ({ cloud: "azure", id, type, name: id.split("/").pop(), parentId, backing: "state", body });
const base = [
  az(SUB, "Microsoft.Resources/subscriptions", {}, ""),
  az(RG, "Microsoft.Resources/resourceGroups", {}, SUB),
];
const vnet = (n) => az(NET + "virtualNetworks/" + n, "Microsoft.Network/virtualNetworks");
const subnet = (n, s, p = {}) => az(`${NET}virtualNetworks/${n}/subnets/${s}`,
  "Microsoft.Network/virtualNetworks/subnets", { properties: p }, NET + "virtualNetworks/" + n);
const node = (m, id) => m.nodes.get(id.toLowerCase());

test("the counts add up to the API's own list, for every cloud", () => {
  for (const list of [fixture.resources, ...["azure", "aws", "gcp"].map((c) => fixture.resources.filter((r) => r.cloud === c))]) {
    const m = buildModel(asMap(list));
    const t = tally(m);
    assert.equal(t.total, list.length);
    assert.equal(t.buildings + t.land + t.unseen, list.length);
    assert.equal(m.empire.count + t.unseen, list.length, "the tree counts each one once");
  }
  assert.ok(fixture.resources.length > 40, "and there has to be something to count");
});

test("a resource stands in a district only when it names that subnet", () => {
  const nic = (n, id) => az(NET + "networkInterfaces/" + n, "Microsoft.Network/networkInterfaces",
    { properties: { ipConfigurations: [{ properties: { subnet: { id } } }] } });
  const m = buildModel(asMap([...base, vnet("a"), subnet("a", "web"),
    nic("in", NET + "virtualNetworks/a/subnets/WEB"),
    nic("lost", NET + "virtualNetworks/gone/subnets/x"),
    nic("bare", ""),
    az(RG + "/providers/Microsoft.Compute/virtualMachines/vm", "Microsoft.Compute/virtualMachines",
      { properties: { networkProfile: { networkInterfaces: [{ id: NET + "networkInterfaces/in" }] } } }),
  ]));
  assert.equal(node(m, NET + "networkInterfaces/in").parent.name, "web", "IDs match whatever their case");
  assert.equal(node(m, RG + "/providers/Microsoft.Compute/virtualMachines/vm").parent.name, "web");
  const lost = node(m, NET + "networkInterfaces/lost");
  assert.equal(lost.parent.kind, "ward");
  assert.match(lost.note, /not in this Nimbus/);
  const bare = node(m, NET + "networkInterfaces/bare");
  assert.equal(bare.parent.kind, "ward");
  assert.equal(bare.note, undefined);
});

test("a subnet whose network is not here still stands somewhere", () => {
  const m = buildModel(asMap([...base, subnet("gone", "s")]));
  const n = node(m, NET + "virtualNetworks/gone/subnets/s");
  assert.equal(n.parent.kind, "ward");
  assert.ok(n.note);
  assert.equal(tally(m).total, 3);
});

test("a function in two subnets is inside the walls and in no district", () => {
  const acct = { cloud: "aws", id: "arn:aws:iam::0:root", type: "AWS::Account", name: "0", parentId: "", body: {} };
  const aws = (id, type, body, parentId = acct.id) => ({ cloud: "aws", id, type, name: id, parentId, body });
  const m = buildModel(asMap([acct, aws("vpc-0a1b2c3d", "AWS::EC2::VPC", {}),
    aws("subnet-0a1b2c3d", "AWS::EC2::Subnet", { vpcId: "vpc-0a1b2c3d" }),
    aws("subnet-1a1b2c3d", "AWS::EC2::Subnet", { vpcId: "vpc-0a1b2c3d" }),
    aws("arn:aws:eks:us-east-1:0:cluster/c", "AWS::EKS::Cluster",
      { resourcesVpcConfig: { vpcId: "vpc-0a1b2c3d", subnetIds: ["subnet-0a1b2c3d", "subnet-1a1b2c3d"] } }),
    aws("key-1", "AWS::EC2::KeyPair", {}, ""),
  ]));
  assert.equal(node(m, "arn:aws:eks:us-east-1:0:cluster/c").parent.kind, "network");
  // It reports no parent, and there is only one account it can be in.
  assert.equal(node(m, "key-1").parent.parent.r, acct);
  const two = buildModel(asMap([acct, { ...acct, id: "arn:aws:iam::1:root" }, aws("key-1", "AWS::EC2::KeyPair", {}, "")]));
  assert.ok(node(two, "key-1").parent.parent.outlying, "with two accounts, neither is claimed");
});

test("every connection says which field it came from, and both ends exist", () => {
  const m = buildModel(asMap(fixture.resources));
  const links = buildLinks(m);
  assert.ok(links.edges.length > 20);
  for (const e of links.edges) {
    assert.ok(e.kind && e.fields.length && e.fields.every(Boolean), JSON.stringify(e));
    assert.ok(m.nodes.has(e.from) && m.nodes.has(e.to));
  }
  // The field is real: following it in the body gives the name of the target.
  let followed = 0;
  for (const e of links.edges.filter((x) => !x.containment && !x.via && !x.host && /^[\w.[\]]+$/.test(x.fields[0]))) {
    const value = e.fields[0].split(/[.[\]]+/).filter(Boolean).reduce((o, k) => (o || {})[k], m.nodes.get(e.from).r.body);
    if (typeof value !== "string") continue;
    assert.equal(m.find(m.nodes.get(e.from).cloud, value), e.to, e.fields[0]);
    followed++;
  }
  assert.ok(followed > 8, "only followed " + followed);
});

test("what a network's copy of a subnet names is the subnet's, not the network's", () => {
  const nsg = az(NET + "networkSecurityGroups/g", "Microsoft.Network/networkSecurityGroups");
  const s = subnet("a", "s", { networkSecurityGroup: { id: nsg.id } });
  const net = { ...vnet("a"), body: { properties: { subnets: [{ id: s.id, properties: s.body.properties }] } } };
  const edges = buildLinks(buildModel(asMap([...base, net, s, nsg]))).edges.filter((e) => e.kind === "guarded by");
  assert.deepEqual(edges.map((e) => e.from), [s.id.toLowerCase()]);
});

test("a name that matches nothing is reported, never joined", () => {
  const gone = NET + "networkSecurityGroups/gone";
  const m = buildModel(asMap([...base, vnet("a"), subnet("a", "s", { networkSecurityGroup: { id: gone } })]));
  const links = buildLinks(m);
  const c = connectionsOf(links, (NET + "virtualNetworks/a/subnets/s").toLowerCase());
  assert.deepEqual(c.missing, [{ text: gone, field: "properties.networkSecurityGroup.id" }]);
  assert.ok(!links.edges.some((e) => e.kind === "guarded by"));
});

test("selecting either end lights the other", () => {
  const nsg = az(NET + "networkSecurityGroups/g", "Microsoft.Network/networkSecurityGroups");
  const m = buildModel(asMap([...base, vnet("a"), subnet("a", "s", { networkSecurityGroup: { id: nsg.id } }), nsg]));
  const links = buildLinks(m);
  const s = (NET + "virtualNetworks/a/subnets/s").toLowerCase(), g = nsg.id.toLowerCase();
  assert.ok(reachOf(links, s).has(g) && reachOf(links, g).has(s));
  assert.equal(connectionsOf(links, s).out.find((e) => e.to === g).kind, "guarded by");
  assert.equal(connectionsOf(links, g).in.find((e) => e.from === s).kind, "guarded by");
});

test("a peering is one bridge between two networks and says it goes no further", () => {
  const peer = (a, b) => az(`${NET}virtualNetworks/${a}/virtualNetworkPeerings/${a}-${b}`,
    "Microsoft.Network/virtualNetworks/virtualNetworkPeerings",
    { properties: { peeringState: "Connected", remoteVirtualNetwork: { id: NET + "virtualNetworks/" + b } } }, NET + "virtualNetworks/" + a);
  const m = buildModel(asMap([...base, vnet("a"), vnet("b"), vnet("c"), peer("a", "b"), peer("b", "c")]));
  const links = buildLinks(m);
  const bridges = links.edges.filter((e) => e.kind === "peering");
  assert.equal(bridges.length, 2);
  assert.match(bridges[0].note, /does not carry on/);
  assert.equal(bridges[0].state, "Connected");
  const id = (n) => (NET + "virtualNetworks/" + n).toLowerCase();
  assert.ok(!reachOf(links, id("a")).has(id("c")), "a does not reach c");
});

test("a VPN road runs from the gatehouse to the allied city", () => {
  const list = [...base,
    az(NET + "virtualNetworkGateways/vgw", "Microsoft.Network/virtualNetworkGateways"),
    az(NET + "localNetworkGateways/office", "Microsoft.Network/localNetworkGateways", { properties: { gatewayIpAddress: "203.0.113.5" } }),
    az(NET + "connections/cn", "Microsoft.Network/connections", { properties: { connectionType: "IPsec",
      virtualNetworkGateway1: { id: NET + "virtualNetworkGateways/vgw" }, localNetworkGateway2: { id: NET + "localNetworkGateways/office" } } }),
    az(NET + "expressRouteCircuits/er", "Microsoft.Network/expressRouteCircuits",
      { properties: { serviceProviderProperties: { bandwidthInMbps: 200 } } })];
  const m = buildModel(asMap(list));
  const road = buildLinks(m).edges.find((e) => e.kind === "VPN");
  assert.equal(road.from, list[2].id.toLowerCase());
  assert.equal(road.to, list[3].id.toLowerCase());
  assert.equal(road.state, "", "no connectionStatus was reported, so none is claimed");
  assert.equal(node(m, list[3].id).zone, "beyond");
  const er = node(m, list[5].id);
  assert.equal(er.kind, "causeway");
  assert.deepEqual(tableOf("azure").facts(er.r).find((f) => f[0] === "Bandwidth").slice(0, 2), ["Bandwidth", "200 Mbps"]);
});

test("an outside service is an inn with its host, and is not counted", () => {
  const topic = RG + "/providers/Microsoft.EventGrid/topics/t";
  const m = buildModel(asMap([...base, az(topic, "Microsoft.EventGrid/topics"),
    az(topic + "/eventSubscriptions/s", "Microsoft.EventGrid/topics/eventSubscriptions",
      { properties: { destination: { endpointType: "WebHook",
        properties: { endpointBaseUrl: "https://hooks.example.com/in?code=SECRET" } } } }, topic)]));
  const inn = m.nodes.get("inn:hooks.example.com");
  assert.equal(inn.name, "hooks.example.com");
  assert.equal(tally(m).total, 4);
  assert.equal(tally(m).outside, 1);
  const links = buildLinks(m);
  assert.equal(links.edges.find((e) => e.to === inn.key).kind, "delivers to");
  assert.ok(!JSON.stringify([...m.nodes.values()].map((n) => [n.name, n.why, n.reaches])).includes("SECRET"));
  assert.equal(hostOf("https://user:pw@h.example:8443/x"), "h.example:8443");
});

test("one cloud naming another's resource is joined across the sea", () => {
  const proj = { cloud: "gcp", id: "http://localhost:4703/v1/projects/p", type: "cloudresourcemanager.googleapis.com/Project", name: "p", parentId: "", body: {} };
  const sub = { cloud: "gcp", id: "projects/p/subscriptions/s", type: "pubsub.googleapis.com/Subscription", name: "s", parentId: proj.id,
    body: { pushConfig: { pushEndpoint: "https://web.example.localhost:4811/hook" } } };
  const app = az(RG + "/providers/Microsoft.App/containerApps/web", "Microsoft.App/containerApps",
    { properties: { configuration: { ingress: { fqdn: "web.example.localhost:4811" } } } });
  const m = buildModel(asMap([...base, app, proj, sub]));
  const e = buildLinks(m).edges.find((x) => x.from === sub.id);
  assert.equal(e.to, app.id.toLowerCase());
  assert.equal(tally(m).outside, 0, "it is held here, so it is not an outside service");
});

test("a state is shown in the API's own word, and an unknown word is not health", () => {
  assert.equal(classify("Succeeded"), "ok");
  assert.equal(classify("CONDITION_RECONCILING"), "creating");
  assert.equal(classify("0/2 ready"), "creating");
  assert.equal(classify("NotReady"), "failed");
  assert.equal(classify("shutting-down"), "deleting");
  assert.equal(classify("Flummoxed"), "other");
  assert.equal(classify(""), "none");
  const site = az("x", "Microsoft.Web/sites", { properties: { provisioningState: "Succeeded", state: "Stopped" } });
  assert.deepEqual(statusOf(site), { state: "stopped", text: "Stopped", field: "properties.state" });
  assert.equal(statusOf(az("x", "Microsoft.Web/sites")).text, "no status reported");
  assert.equal(statusOf({ ...site, deleting: true }).state, "deleting");
});

// A courier is a claim that something happened between two places.
test("a courier goes only where the record says", () => {
  const st = RG + "/providers/Microsoft.Storage/storageAccounts/st";
  const acct = { cloud: "aws", id: "arn:aws:iam::0:root", type: "AWS::Account", name: "0", parentId: "", body: {} };
  const bucket = (n) => ({ cloud: "aws", id: "arn:aws:s3:::" + n, type: "AWS::S3::Bucket", name: n, parentId: acct.id, body: {} });
  const m = buildModel(asMap([...base, az(st, "Microsoft.Storage/storageAccounts"), acct, bucket("data"), bucket("logs")]));
  const go = (e) => courierFor({ kind: "request", action: "call", status: 200, ...e }, m);

  assert.equal(go({ cloud: "azure", method: "POST", path: st + "/listKeys" }).to, st.toLowerCase());
  assert.equal(go({ cloud: "aws", method: "PUT", path: "/data/a/b.txt" }).to, "arn:aws:s3:::data");
  // Every Query call posts to "/", so it names nothing.
  const ec2 = go({ cloud: "aws", method: "POST", path: "/" });
  assert.equal(ec2.to, null);
  assert.equal(ec2.from, null);
  assert.equal(gateOf(m, "aws").cloud, "aws");
  // A blob call's path does not carry the account, which is in the host.
  assert.equal(go({ cloud: "azure", method: "PUT", path: "/docs/a.txt" }).to, null);
  // A delivery names its sender in the note.
  const d = go({ cloud: "aws", action: "delivery", method: "PUT", path: "/logs/p", note: "access logs of data" });
  assert.deepEqual([d.from, d.to, d.delivery], ["arn:aws:s3:::data", "arn:aws:s3:::logs", true]);
  assert.equal(go({ cloud: "azure", method: "GET", path: st, status: 403 }).failed, true);
  assert.equal(courierFor({ kind: "resource", action: "create", resourceId: st }, m), null);
});

test("every styled type is some building, and the telling ones are the right one", () => {
  for (const [cloud, types] of [["azure", azureTypes], ["aws", awsTypes], ["gcp", gcpTypes]]) {
    for (const type of Object.keys(types)) {
      const k = kindOf({ cloud, type });
      assert.ok(KINDS[k], type + " is a " + k);
      assert.ok(GROUPS[KINDS[k].group]);
    }
  }
  const want = { azure: { "microsoft.network/natgateways": "customs", "microsoft.network/privateendpoints": "postern",
    "microsoft.network/publicipaddresses": "harbour", "microsoft.network/loadbalancers": "market",
    "microsoft.keyvault/vaults": "treasury", "microsoft.compute/virtualmachines": "house",
    "microsoft.network/virtualnetworks/virtualnetworkpeerings": "bridge", "microsoft.app/containerapps": "shipyard",
    "microsoft.storage/storageaccounts": "granary", "microsoft.cache/redis": "baths", "microsoft.eventhub/namespaces": "aqueduct",
    "microsoft.dbforpostgresql/flexibleservers": "church", "microsoft.managedidentity/userassignedidentities": "mint" },
  aws: { "aws::ec2::natgateway": "customs", "aws::ec2::internetgateway": "harbour", "aws::eks::cluster": "monastery", "aws::lambda::function": "scriptorium", "aws::sqs::queue": "xenodocheion" },
  gcp: { "compute.googleapis.com/firewall": "guard", "pubsub.googleapis.com/topic": "dromos", "pubsub.googleapis.com/subscription": "dovecote" } };
  // A site says itself that it runs functions.
  assert.equal(kindOf({ cloud: "azure", type: "Microsoft.Web/sites", body: { kind: "functionapp,linux" } }), "scriptorium");
  assert.equal(kindOf({ cloud: "azure", type: "Microsoft.Web/sites", body: { kind: "app,linux" } }), "workshop");
  for (const [cloud, m] of Object.entries(want)) {
    for (const [type, kind] of Object.entries(m)) assert.equal(kindOf({ cloud, type }), kind, type);
  }
});

test("every cloud's map table has the same shape", () => {
  const shape = Object.keys(tableOf("azure")).sort();
  for (const cloud of ["aws", "gcp"]) {
    for (const k of shape) assert.equal(typeof tableOf(cloud)[k], typeof tableOf("azure")[k], `${cloud}.${k}`);
  }
});

test("the map reaches for nothing on the network", () => {
  const dir = new URL("../../internal/ui/static/", import.meta.url);
  const files = [...readdirSync(dir).filter((f) => /\.(js|css|html)$/.test(f)), "vendor/pixi.min.js"];
  assert.ok(files.some((f) => f.startsWith("map-")));
  for (const f of files) {
    const src = readFileSync(new URL(f, dir), "utf8");
    const hosts = [...src.matchAll(/https?:\/\/([a-z0-9.-]+\.[a-z]{2,})/gi)].map((m) => m[1])
      .filter((h) => !["www.w3.org", "www.pixijs.com", "www.opensource.org"].includes(h));
    assert.deepEqual(hosts, [], f + " names an outside host");
  }
});

test("two services on one host are told apart by the rest of the address", () => {
  const g = (id, type, body, parentId = "projects/p") => ({ cloud: "gcp", id, type, name: id.split("/").pop(), parentId, backing: "real", body });
  const at = (n) => "http://localhost:4703/_nimbus/run/" + n;
  const list = [g("projects/p", "cloudresourcemanager.googleapis.com/Project", {}, "")];
  for (const n of ["a", "ab", "b"]) list.push(g("projects/p/locations/l/services/" + n, "run.googleapis.com/Service", { uri: at(n) }));
  const sub = (n, to) => list.push(g("projects/p/subscriptions/" + n, "pubsub.googleapis.com/Subscription", { pushConfig: { pushEndpoint: to } }));
  sub("exact", at("a")); sub("path", at("a") + "/orders"); sub("nobody", at("abc")); sub("away", "https://hooks.example/x");
  const model = buildModel(asMap(list)), links = buildLinks(model);
  const to = (n) => links.edges.filter((e) => e.from === "projects/p/subscriptions/" + n && e.kind === "delivers to").map((e) => e.to);
  assert.deepEqual(to("exact"), ["projects/p/locations/l/services/a"]);
  assert.deepEqual(to("path"), ["projects/p/locations/l/services/a"]);
  assert.deepEqual(to("nobody"), [], "an address of ours that nothing answers on is not a service outside");
  assert.equal(links.missing.get("projects/p/subscriptions/nobody")[0].text, "localhost:4703");
  assert.deepEqual(to("away"), ["inn:hooks.example"]);
});

test("nothing is claimed about where a resource stood when its body is gone", () => {
  const vm = az(RG + "/providers/Microsoft.Compute/virtualMachines/vm", "Microsoft.Compute/virtualMachines");
  const why = (extra) => buildModel(asMap([...base, { ...vm, ...extra }])).nodes.get(vm.id.toLowerCase()).why;
  assert.match(why({}), /names no subnet/);
  assert.match(why({ unrecorded: true }), /not on record/);
  assert.match(why({ ghost: true }), /planned/);
  const gone = [...groundOf([{ kind: "resource", action: "create", resourceId: vm.id, resourceType: vm.type, name: "vm" }], new Map(), []).values()];
  assert.equal(gone[0].unrecorded, true);
});

test("a planned resource is not in any count", () => {
  const vm = az(RG + "/vm", "Microsoft.Compute/virtualMachines");
  const m = buildModel(asMap([...base, { ...vm, ghost: true }]));
  assert.equal(m.empire.count, 2);
  assert.deepEqual([tally(m).total, tally(m).planned], [2, 1]);
});

test("a path that can be read two ways names neither", () => {
  const a = (id, type) => ({ cloud: "aws", id, type, name: id.split(/[:/]/).pop(), parentId: "root", backing: "real", body: {} });
  const list = [{ ...a("root", "AWS::Account"), parentId: "" }, a("arn:aws:s3:::clusters", "AWS::S3::Bucket")];
  const eks = a("arn:aws:eks:us-east-1:000000000000:cluster/x", "AWS::EKS::Cluster");
  const to = (l) => courierFor({ kind: "request", cloud: "aws", method: "GET", path: "/clusters/x", status: 200 }, buildModel(asMap(l))).to;
  assert.equal(to(list), "arn:aws:s3:::clusters");
  assert.equal(to([...list, eks]), null);
});

test("a Kubernetes service's kind is not a state", () => {
  for (const cloud of ["azure", "aws", "gcp"]) {
    const of = (type) => statusOf({ cloud, type: "Nimbus.Kubernetes/" + type, body: { status: "ClusterIP", properties: { status: "ClusterIP" } } });
    assert.equal(of("services").state, "none", cloud);
    assert.equal(of("pods").text, "ClusterIP", cloud);
  }
});

test("ruins are left by a delete and not by hiding", () => {
  const pod = (n) => az(RG + "/kubernetes/pods/x/" + n, "Nimbus.Kubernetes/pods");
  const old = layoutMap(buildModel(asMap([...base, pod("a"), pod("b")]))), now = layoutMap(buildModel(asMap(base)));
  assert.equal(fallen(old, now, new Set()).length, 0);
  assert.deepEqual(fallen(old, now, new Set([pod("a").id.toLowerCase()])).map((r) => r.name), ["a"]);
});

test("a place says how many in it have failed or are being built", () => {
  const all = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
  const m = buildModel(new Map(all.map((r) => [r.id.toLowerCase(), r])));
  const bad = [...m.nodes.values()].filter((n) => n.building && n.status.state === "failed");
  assert.ok(bad.length > 0);
  assert.equal(m.empire.failed, bad.length);
  for (const n of bad) for (let p = n; p; p = p.parent) assert.ok(p.failed >= 1, p.name);
  for (const c of m.empire.children) assert.equal(c.failed, bad.filter((n) => { let p = n; while (p.kind !== "city") p = p.parent; return p === c; }).length);
  assert.equal(m.empire.starting, [...m.nodes.values()].filter((n) => n.building && n.status.state === "creating").length);
});

test("a network or a subnet that has failed counts too, and a plan or a replay does not", () => {
  const sub = { id: "/subscriptions/s", type: "Microsoft.Resources/subscriptions", name: "s", cloud: "azure" };
  const net = { id: "/subscriptions/s/resourceGroups/g/providers/Microsoft.Network/virtualNetworks/n", type: "Microsoft.Network/virtualNetworks", name: "n", cloud: "azure", parentId: "/subscriptions/s", body: { properties: { provisioningState: "Failed" } } };
  const of = (r, o) => buildModel(new Map([sub, r].map((x) => [x.id.toLowerCase(), x])), o).empire.failed;
  assert.equal(of(net), 1);
  assert.equal(of({ ...net, ghost: true }), 0);
  assert.equal(of(net, { present: () => true }), 0);
});
