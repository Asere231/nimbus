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
import { buildTown } from "../../internal/ui/static/world-town.js";
import { layoutWorld, fallen as fallenThere } from "../../internal/ui/static/world-layout.js";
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
  const want = { azure: { "microsoft.network/natgateways": "customs", "microsoft.network/privateendpoints": "passage",
    "microsoft.network/publicipaddresses": "skala", "microsoft.network/loadbalancers": "market",
    "microsoft.keyvault/vaults": "treasury", "microsoft.compute/virtualmachines": "house",
    "microsoft.network/virtualnetworks/virtualnetworkpeerings": "bridge", "microsoft.app/containerapps": "shipyard",
    "microsoft.storage/storageaccounts": "granary", "microsoft.cache/redis": "nymphaeum", "microsoft.eventhub/namespaces": "aqueduct",
    "microsoft.dbforpostgresql/flexibleservers": "genikon", "microsoft.managedidentity/userassignedidentities": "mint" },
  aws: { "aws::ec2::natgateway": "customs", "aws::ec2::internetgateway": "harbour", "aws::eks::cluster": "monastery", "aws::lambda::function": "racecourse", "aws::sqs::queue": "steps" },
  gcp: { "compute.googleapis.com/firewall": "guard", "pubsub.googleapis.com/topic": "dromos", "pubsub.googleapis.com/subscription": "station" } };
  // A site says itself that it runs functions.
  assert.equal(kindOf({ cloud: "azure", type: "Microsoft.Web/sites", body: { kind: "functionapp,linux" } }), "racecourse");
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

test("the longest address that fits is the one meant, and a shared host or a number is nobody's name", () => {
  const g = (id, type, body, parentId = "projects/p") => ({ cloud: "gcp", id, type, name: id.split("/").pop(), parentId, backing: "real", body });
  const svc = (n, uri) => g("projects/p/locations/l/services/" + n, "run.googleapis.com/Service", { uri }), S = "projects/p/locations/l/services/";
  const to = (value, ...services) => buildLinks(buildModel(asMap([g("projects/p", "cloudresourcemanager.googleapis.com/Project", {}, ""), ...services,
    g(S + "asks", "run.googleapis.com/Service", { template: { containers: [{ env: [{ name: "AT", value }] }] } })]))).edges.filter((e) => e.from === S + "asks" && !e.containment).map((e) => e.to);
  const short = svc("a", "http://run.nimbus.localhost:4703/x"), long = svc("b", "http://run.nimbus.localhost:4703/x/y");
  for (const both of [[short, long], [long, short]]) { assert.deepEqual(to("http://run.nimbus.localhost:4703/x/y/z", ...both), [S + "b"]); assert.deepEqual(to("http://run.nimbus.localhost:4703/x/q", ...both), [S + "a"]); }
  assert.deepEqual(to("http://run.nimbus.localhost:4703/other", short), [], "another path of a host that is shared");
  assert.deepEqual(to("127.0.0.1", svc("a", "http://127.0.0.1:4703/_nimbus/run/a")), [], "this machine is no service");
  assert.deepEqual(to("127.0.0.1:5432", svc("a", "http://127.0.0.1:9000")), []);
  // One name, two ports: the port decides, and without it nobody does.
  const one = svc("a", "http://two.nimbus.localhost:1"), two = svc("b", "http://two.nimbus.localhost:2");
  assert.deepEqual(to("two.nimbus.localhost:2", one, two), [S + "b"]); assert.deepEqual(to("two.nimbus.localhost", one, two), []); assert.deepEqual(to("two.nimbus.localhost:5432", one), [S + "a"]);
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

test("a ruin stands as near to where the building was as there is room", () => {
  const rows = Array.from({ length: 9 }, (_, i) => az(RG + "/providers/Microsoft.Cache/redis/r" + i, "Microsoft.Cache/redis")), key = (r) => r.id.toLowerCase();
  for (let gone = 0; gone < 9; gone++) for (const more of [[], [1, 2, 4], [3, 5, 7]]) {
    const all = [gone, ...more.map((k) => (gone + k) % 9)];
    const old = layoutMap(buildModel(asMap([...base, ...rows]))), now = layoutMap(buildModel(asMap([...base, ...rows.filter((_, i) => !all.includes(i))]))), was = old.nodes.get(key(rows[gone])), p = now.nodes.get(was.parent.key);
    const here = (c) => ({ x: c.spot.x + p.x - was.parent.x, y: c.spot.y + p.y - was.parent.y }), from = here(was), far = (q) => Math.hypot(q.x - from.x, q.y - from.y);
    const free = was.parent.children.filter((c) => c.spot).map(here).filter((q) => !p.children.some((c) => q.x + 0.5 >= c.x && q.x + 0.5 < c.x + c.w && q.y + 0.5 >= c.y && q.y + 0.5 < c.y + c.h));
    const [r] = fallen(old, now, new Set(all.map((i) => key(rows[i])))); assert.equal(far(r.spot), Math.min(...free.map(far)), String(all));
  }
});

test("no plain house stands on a ruin, and the city does not change otherwise", () => {
  const rows = Array.from({ length: 12 }, (_, i) => az(RG + "/providers/Microsoft.Cache/redis/r" + i, "Microsoft.Cache/redis")), gone = rows.slice(2, 7);
  const old = layoutWorld(buildModel(asMap([...base, ...rows]))), now = layoutWorld(buildModel(asMap([...base, ...rows.filter((r) => !gone.includes(r))])));
  const left = fallenThere(old, now, new Set(gone.map((r) => r.id.toLowerCase()))), houses = (town) => town.items.filter((i) => /^(tenement|parish\d|bathhouse)$/.test(i.kind)).map((i) => [i.x, i.y]);
  // One more, put where a house is.
  const plain = houses(buildTown(now)), [x, y] = plain[40]; left.push({ name: "x", world: { x, y }, turn: 0 });
  const after = houses(buildTown(now, left)); assert.ok(after.length < plain.length && after.length > plain.length - 12, plain.length + " " + after.length);
  for (const h of after) for (const r of left) assert.ok(Math.hypot(h[0] - r.world.x, h[1] - r.world.y) > 0.8, "a house on a ruin");
});

test("every deleted building leaves a ruin, on a plot that is empty now, in both views", () => {
  const pods = ["a", "b", "c", "d", "e", "f", "g"].map((n) => az(RG + "/providers/Microsoft.Cache/redis/" + n, "Microsoft.Cache/redis")), key = (r) => r.id.toLowerCase();
  for (const [lay, fell, at] of [[layoutMap, fallen, (n) => [n.spot.x, n.spot.y]], [layoutWorld, fallenThere, (n) => [n.at.x, n.at.y]]]) for (const gone of [[0], [3], [6], [0, 1, 2], [1, 3, 5], [0, 1, 2, 3, 4, 5], [6, 5, 4, 3, 2]]) {
    const old = lay(buildModel(asMap([...base, ...pods]))), now = lay(buildModel(asMap([...base, ...pods.filter((_, i) => !gone.includes(i))])));
    const left = fell(old, now, new Set(gone.map((i) => key(pods[i])))), where = left.map((r) => (r.spot ? [r.spot.x, r.spot.y] : [r.world.x, r.world.y]));
    assert.deepEqual(left.map((r) => r.name), gone.map((i) => pods[i].name), String(gone));
    const stands = [...now.nodes.values()].filter((n) => n.building).map(at);
    where.forEach((a, i) => { for (const b of [...stands, ...where.slice(0, i)]) assert.ok(Math.hypot(a[0] - b[0], a[1] - b[1]) > 0.85, "a ruin on something: " + a + " and " + b); });
  }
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

test("a setting that holds another resource's exact address is a connection to it", () => {
  const P = RG + "/providers/", ns = ".database.nimbus.localhost";
  const site = (id, settings) => ({ ...az(P + "Microsoft.Web/sites/" + id, "Microsoft.Web/sites"), body: { properties: { defaultHostName: id + ".azurewebsites.nimbus.localhost:4701", hostNames: [id + ".azurewebsites.nimbus.localhost:4701"], siteConfig: { appSettings: settings.map(([name, value]) => ({ name, value })) } } } });
  const list = [...base,
    { ...az(P + "Microsoft.Sql/servers/db", "Microsoft.Sql/servers"), body: { properties: { fullyQualifiedDomainName: "db" + ns } } },
    { ...az(P + "Microsoft.Sql/servers/db2", "Microsoft.Sql/servers"), body: { properties: { fullyQualifiedDomainName: "db2" + ns } } },
    { ...az(P + "Microsoft.KeyVault/vaults/kv", "Microsoft.KeyVault/vaults"), body: { properties: { vaultUri: "https://kv.vault.nimbus.localhost:4701/" } } },
    { ...az(P + "Microsoft.Storage/storageAccounts/st", "Microsoft.Storage/storageAccounts"), body: { properties: { primaryEndpoints: { blob: "https://st.blob.storage.nimbus.localhost:4701/", queue: "https://st.queue.storage.nimbus.localhost:4701/" } } } },
    { ...az(P + "Microsoft.ApiManagement/service/api", "Microsoft.ApiManagement/service"), body: { properties: { gatewayUrl: "https://api.azure-api.nimbus.localhost" } } },
    { ...az(P + "Microsoft.Network/trafficManagerProfiles/tm/externalEndpoints/e", "Microsoft.Network/trafficManagerProfiles/externalEndpoints"), body: { properties: { target: "api.azure-api.nimbus.localhost" } } },
    site("plain", [["DB_HOST", "db" + ns]]), site("string", [["CS", `Server=tcp:db${ns},1433;Database=x;User=y`], ["KV", "@Microsoft.KeyVault(SecretUri=https://kv.vault.nimbus.localhost:4701/secrets/a/)"], ["IMG", "https://st.blob.storage.nimbus.localhost:4701/docs/a.png"]]),
    site("words", [["NOTE", "mydb" + ns], ["B", "db.example.com"], ["C", "the db"], ["D", "xdb" + ns + "x"]])];
  const model = buildModel(asMap(list)), links = buildLinks(model), of = (n) => links.edges.filter((e) => e.from.endsWith("/" + n) && !e.containment).map((e) => `${e.kind} ${model.nodes.get(e.to).name} ${e.fields}`).sort();
  assert.deepEqual(of("plain"), ["names the address of db properties.siteConfig.appSettings[0].value"]);
  assert.deepEqual(of("string"), ["names the address of db properties.siteConfig.appSettings[0].value", "names the address of kv properties.siteConfig.appSettings[1].value", "names the address of st properties.siteConfig.appSettings[2].value"]);
  assert.deepEqual(of("words"), [], "part of an address is no address");
  assert.deepEqual(of("e"), ["sends traffic to api properties.target"], "said once, in the word of its own field");
  assert.ok(![...model.nodes.keys()].some((k) => k.startsWith("inn:")), "nothing here is outside");
});

test("a function's setting that holds a queue's URL is a connection to the queue", () => {
  const arn = (s, n) => `arn:aws:${s}:us-east-1:000000000000:${n}`, root = { cloud: "aws", id: "arn:aws:iam::000000000000:root", type: "AWS::Account", name: "a", body: {} };
  const q = { cloud: "aws", id: arn("sqs", "orders"), type: "AWS::SQS::Queue", name: "orders", parentId: root.id, body: { queueName: "orders", queueArn: arn("sqs", "orders") } };
  const f = (env) => ({ cloud: "aws", id: arn("lambda", "function:f"), type: "AWS::Lambda::Function", name: "f", parentId: root.id, body: { Environment: { Variables: { Q: env } } } });
  const to = (env) => buildLinks(buildModel(asMap([root, q, f(env)]))).edges.filter((e) => !e.containment).map((e) => e.to);
  assert.deepEqual(to("http://localhost:4702/000000000000/orders"), [q.id.toLowerCase()]);
  assert.deepEqual(to("http://localhost:4702/000000000000/orders2"), []); assert.deepEqual(to("orders"), []);
  // What somebody called a variable is no evidence of what is done with it.
  const words = (name, v) => buildLinks(buildModel(asMap([root, q, { ...f(""), body: { Environment: { Variables: { [name]: v } } } }]))).edges.filter((e) => !e.containment).map((e) => e.kind);
  for (const name of ["QUEUE_URL", "DestinationQueueUrl", "x"]) assert.deepEqual(words(name, "http://localhost:4702/000000000000/orders"), ["names the address of"]);
  assert.deepEqual(words("TARGET_ARN", q.id), ["refers to"]);
});

test("a policy at the subscription, and a run service by its own name, are found", () => {
  const S = "/subscriptions/s", D = S + "/providers/Microsoft.Authorization/policyDefinitions/need-tag";
  const m = buildModel(asMap([...base, { ...az(D, "Microsoft.Authorization/policyDefinitions") }, { ...az(RG + "/providers/Microsoft.Authorization/policyAssignments/a", "Microsoft.Authorization/policyAssignments"), body: { properties: { policyDefinitionId: D } } }]));
  assert.ok(buildLinks(m).edges.some((e) => e.from.endsWith("/a") && e.to === D.toLowerCase()));
  const g = (id, type, body, parentId = "projects/p") => ({ cloud: "gcp", id, type, name: id.split("/").pop(), parentId, body }), svc = "projects/p/locations/l/services/web";
  const to = (url) => buildLinks(buildModel(asMap([g("projects/p", "cloudresourcemanager.googleapis.com/Project", {}, ""), g(svc, "run.googleapis.com/Service", { uri: "http://localhost:4703/_nimbus/run/web", traffic: [{ tag: "canary" }] }), g("projects/p/subscriptions/s", "pubsub.googleapis.com/Subscription", { pushConfig: { pushEndpoint: url } }),
    g("projects/p/global/routes/r", "compute.googleapis.com/Route", { nextHopGateway: "http://localhost:4703/compute/v1/projects/p/global/gateways/default-internet-gateway" })])));
  for (const h of ["web", "canary---web"]) assert.deepEqual(to(`http://${h}.run.nimbus.localhost:4703/push`).edges.filter((e) => e.kind === "delivers to").map((e) => e.to), [svc]);
  assert.match(to("http://other.run.nimbus.localhost:4703/").edges.find((e) => e.kind === "delivers to").to, /^inn:/);
  assert.equal((to("http://x.example/").missing.get("projects/p/global/routes/r") || []).length, 0, "the way to the internet is not a resource that is missing");
});

test("an address adds no second line beside an ID, and a function's source is in its bucket", () => {
  const P = RG + "/providers/", kv = { ...az(P + "Microsoft.KeyVault/vaults/kv", "Microsoft.KeyVault/vaults"), body: { properties: { vaultUri: "https://kv.vault.nimbus.localhost:4701/" } } };
  const a = { ...az(P + "Microsoft.AlertsManagement/alerts/a", "Microsoft.AlertsManagement/alerts"), body: { properties: { url: "https://kv.vault.nimbus.localhost:4701/secrets/x", then: kv.id } } };
  assert.deepEqual(buildLinks(buildModel(asMap([...base, kv, a]))).edges.filter((e) => e.from === a.id.toLowerCase() && !e.containment).map((e) => e.kind), ["refers to"]);
  const g = (id, type, body, parentId = "projects/p") => ({ cloud: "gcp", id, type, name: id.split("/").pop(), parentId, body });
  const list = [g("projects/p", "cloudresourcemanager.googleapis.com/Project", {}, ""), g("http://localhost:4703/storage/v1/b/src", "storage.googleapis.com/Bucket", { name: "src" }), g("projects/p/locations/l/functions/f", "cloudfunctions.googleapis.com/Function", { labels: { x: "src" }, buildConfig: { source: { storageSource: { bucket: "src", object: "f.zip" } } } })];
  assert.deepEqual(buildLinks(buildModel(asMap(list))).edges.filter((e) => !e.containment).map((e) => [e.to, ...e.fields]), [["http://localhost:4703/storage/v1/b/src", "buildConfig.source.storageSource.bucket"]]);
});

test("a document kept as text is read too, such as the policy that names a dead letter queue", () => {
  const q = (name, attributes) => ({ cloud: "aws", id: "arn:aws:sqs:us-east-1:000000000000:" + name, name, type: "AWS::SQS::Queue", parentId: "arn:aws:iam::000000000000:root", body: { queueName: name, attributes } });
  const list = [{ cloud: "aws", id: "arn:aws:iam::000000000000:root", name: "000000000000", type: "AWS::Account", body: {} }, q("jobs", { RedrivePolicy: JSON.stringify({ deadLetterTargetArn: "arn:aws:sqs:us-east-1:000000000000:jobs-dead", maxReceiveCount: "3" }) }), q("jobs-dead", {}), q("odd", { RedrivePolicy: "{not json", Policy: "[" })];
  const { edges } = buildLinks(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))));
  const e = edges.filter((x) => !x.containment);
  assert.deepEqual(e.map((x) => [x.from.split(":").pop(), x.kind, x.to.split(":").pop(), x.fields[0]]), [["jobs", "dead letters to", "jobs-dead", "attributes.RedrivePolicy.deadLetterTargetArn"]]);
});

// Azure keeps a machine's power out of its body, so Nimbus says it in a field
// of its own: a machine that is off is not drawn as one that works.
test("an Azure machine that is switched off is drawn stopped, in the words of its power state", () => {
  const vm = (power) => az(RG + "/providers/Microsoft.Compute/virtualMachines/vm", "Microsoft.Compute/virtualMachines",
    { properties: { provisioningState: "Succeeded" }, ...(power && { nimbusPower: power }) });
  for (const [power, state] of [["", "ok"], ["running", "ok"], ["deallocated", "stopped"], ["stopped", "stopped"], ["deallocating", "stopped"], ["starting", "creating"]]) {
    assert.equal(statusOf(vm(power)).state, state, power || "never switched");
  }
  assert.equal(statusOf(vm("deallocated")).text, "deallocated");
});

const ec2 = (id, type, body, parentId = "vpc-0aaaaaaaa") => ({ cloud: "aws", id, type: "AWS::EC2::" + type, name: id, parentId, backing: "modelled", body });
const awsNet = (more) => buildModel(asMap([
  { cloud: "aws", id: "arn:aws:iam::000000000000:root", type: "AWS::Account", name: "a", parentId: "", body: {} },
  ec2("vpc-0aaaaaaaa", "VPC", { vpcId: "vpc-0aaaaaaaa", cidrBlock: "10.0.0.0/16" }, "arn:aws:iam::000000000000:root"),
  ec2("subnet-0bbbbbbbb", "Subnet", { vpcId: "vpc-0aaaaaaaa", subnetId: "subnet-0bbbbbbbb" }), ...more]));

// A route has no id in AWS, so it is not a building: it is the road from its
// table to where it leads, with the range it is for.
test("a route is the road from its table, and says when it leads nowhere", () => {
  const table = (state) => ec2("rtb-0cccccccc", "RouteTable", { vpcId: "vpc-0aaaaaaaa", routeTableId: "rtb-0cccccccc", associationSet: [], routeSet: [
    { destinationCidrBlock: "10.0.0.0/16", gatewayId: "local", state: "active" },
    { destinationCidrBlock: "0.0.0.0/0", gatewayId: "igw-0dddddddd", state },
    { destinationIpv6CidrBlock: "::/0", gatewayId: "igw-0dddddddd", state }] });
  const gate = ec2("igw-0dddddddd", "InternetGateway", { internetGatewayId: "igw-0dddddddd", attachmentSet: [] });
  const road = (state) => buildLinks(awsNet([table(state), gate])).edges.filter((e) => e.kind === "routes to");
  assert.deepEqual(road("active").map((e) => [e.to, e.note, e.state]), [["igw-0dddddddd", "for 0.0.0.0/0, for ::/0", undefined]]);
  assert.equal(road("blackhole")[0].state, "blackhole");
  const lost = buildLinks(awsNet([table("blackhole")]));
  assert.equal(lost.missing.get("rtb-0cccccccc")[0].text, "igw-0dddddddd", "one whose target is gone still names it");
  assert.equal(lost.missing.get("rtb-0cccccccc")[0].says, "blackhole, for 0.0.0.0/0, for ::/0", "and says what became of it");
});

test("an address, a NAT gateway and a network ACL are joined to what they are on, once", () => {
  const links = buildLinks(awsNet([
    ec2("eipalloc-0eeeeeeee", "EIP", { allocationId: "eipalloc-0eeeeeeee", publicIp: "198.51.100.1", natGatewayId: "nat-0ffffffff", networkInterfaceId: "eni-011111111" }, "arn:aws:iam::000000000000:root"),
    ec2("nat-0ffffffff", "NatGateway", { natGatewayId: "nat-0ffffffff", subnetId: "subnet-0bbbbbbbb", state: "available", natGatewayAddressSet: [{ allocationId: "eipalloc-0eeeeeeee", networkInterfaceId: "eni-011111111" }] }, "subnet-0bbbbbbbb"),
    ec2("acl-022222222", "NetworkAcl", { networkAclId: "acl-022222222", vpcId: "vpc-0aaaaaaaa", entrySet: [], associationSet: [{ networkAclId: "acl-022222222", subnetId: "subnet-0bbbbbbbb" }] }),
  ]));
  const of = (key) => (links.byKey.get(key) || []).map((e) => `${e.from} ${e.kind} ${e.to}`);
  assert.deepEqual(of("eipalloc-0eeeeeeee").filter((t) => !/part of/.test(t)), ["nat-0ffffffff public address eipalloc-0eeeeeeee"]);
  assert.ok(of("acl-022222222").includes("acl-022222222 filters subnet-0bbbbbbbb"));
  assert.equal(links.missing.size, 0, "an interface Nimbus does not hold is not a loss");
});
