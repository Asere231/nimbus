// The judge of the live test, test/map-live, is itself held to account: a judge
// that finds nothing wrong is worth something only if it can.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { addressesOf, approvedFrom, buildingOf, judge, leaves, namesOf, plain, sameName } from "../map-live/judge.mjs";

const approved = approvedFrom(readFileSync(new URL("../../docs/CONSTANTINOPLE-MAPPING.md", import.meta.url), "utf8"));
const RG = "/subscriptions/s/resourceGroups/rg", res = (id, type, body = {}, more = {}) => ({ id, type, name: id.split(/[/:]/).pop(), body, ...more });
const pairs = (list) => [...namesOf(list)].flatMap(([a, m]) => [...m.keys()].map((b) => `${a.split(/[/:]/).pop()} > ${b.split(/[/:]/).pop()}`)).sort();

test("an ID in a body is found in any casing, as a part of it, as a key and as a link", () => {
  const vm = `${RG}/providers/Microsoft.Compute/virtualMachines/vm`, nic = `${RG}/providers/Microsoft.Network/networkInterfaces/nic`, uai = `${RG}/providers/Microsoft.ManagedIdentity/userAssignedIdentities/me`, lb = `${RG}/providers/Microsoft.Network/loadBalancers/lb`;
  assert.deepEqual(pairs([res(vm, "a", { nics: [{ id: nic.toUpperCase() }], identity: { userAssignedIdentities: { [uai]: {} } } }), res(nic, "b", { pool: `${lb}/backendAddressPools/p` }), res(uai, "c"), res(lb, "d", { id: lb })]), ["nic > lb", "vm > me", "vm > nic"]);
  const net = "http://localhost:4703/compute/v1/projects/p/global/networks/net", bucket = "arn:aws:s3:::data";
  assert.deepEqual(pairs([res(net, "n"), res("http://localhost:4703/compute/v1/projects/p/regions/r/subnetworks/sub", "s", { network: "https://www.googleapis.com/compute/v1/projects/p/global/networks/net" }), res(bucket, "b"), res("arn:aws:iam::0:policy/x", "p", { r: `${bucket}/*` }), res("vpc-0a1b2c3d4", "v"), res("i-0a1b2c3d5", "i", { vpcId: "vpc-0a1b2c3d4" })]), ["i-0a1b2c3d5 > vpc-0a1b2c3d4", "sub > net", "x > data"]);
  assert.deepEqual(pairs([res("arn:aws:sqs:r:0:q", "q", { RedrivePolicy: '{"deadLetterTargetArn":"arn:aws:sqs:r:0:dead","maxReceiveCount":3}' }), res("arn:aws:sqs:r:0:dead", "q")]), ["q > dead"], "inside a text");
  assert.equal(plain("//pubsub.googleapis.com/projects/P/topics/T"), "projects/p/topics/t"); assert.equal(plain("arn:aws:logs:r:0:log-group:/a/b:*"), "arn:aws:logs:r:0:log-group:/a/b");
});

test("an address is found whole and never in part, and one that two have is nobody's", () => {
  const db = res(`${RG}/providers/T/db`, "db", { properties: { fullyQualifiedDomainName: "db.postgres.nimbus.localhost" } }), app = (v) => res(`${RG}/providers/T/app`, "app", { settings: [{ value: v }] });
  assert.deepEqual(pairs([db, app("host=db.postgres.nimbus.localhost;user=x")]), ["app > db"]); assert.deepEqual(pairs([db, app("jdbc:postgresql://db.postgres.nimbus.localhost:5432/x")]), [], "another port is not that address");
  for (const no of ["otherdb.postgres.nimbus.localhost", "db.postgres.nimbus.localhost.evil", "postgres.nimbus.localhost"]) assert.deepEqual(pairs([db, app(no)]), [], no);
  assert.deepEqual(pairs([db, res(`${RG}/providers/T/db2`, "db", db.body), app("db.postgres.nimbus.localhost")]), []);
  assert.deepEqual([...addressesOf(res("x", "t", { endpoint: "http://localhost:4702", url: "http://localhost:4702/0/q", uri: "127.0.0.1:80" }))], ["localhost:4702/0/q"]);
});

test("what holds what is no name, and what a copy of a child names is the child's", () => {
  const net = `${RG}/providers/N/virtualNetworks/net`, sub = `${net}/subnets/a`, nsg = `${RG}/providers/N/nsg/g`;
  assert.deepEqual(pairs([res(net, "n", { subnets: [{ id: sub, nsg: { id: nsg } }] }), res(sub, "s", { nsg: { id: nsg }, net }), res(nsg, "g")]), ["a > g"]);
  assert.deepEqual(leaves({ a: [{ id: "I", b: "x" }] }).map((l) => [l.path, l.text, l.within.join()]), [["a.0.id", "I", "i"], ["a.0.b", "x", "i"]]);
  assert.deepEqual(leaves({ p: '{"dead":"arn:x"}', q: "{no" }).map((l) => [l.path, l.text]), [["p.dead", "arn:x"], ["q", "{no"]]);
});

test("a label is the resource's name, whole or cut in the middle", () => {
  const r = res("arn:aws:sqs:r:0:orders-of-the-eastern-provinces", "AWS::SQS::Queue");
  assert.ok(sameName("orders-of-the-eastern-provinces", r) && sameName("orders-of…provinces", r)); for (const no of ["orders", "orders-of…province", "…", ""]) assert.ok(!sameName(no, r), no);
  assert.ok(sameName("queue service", { name: "default", type: "Microsoft.Storage/storageAccounts/queueServices", id: "x/default" }) && !sameName("blob service", { name: "default", type: "Microsoft.Storage/storageAccounts/queueServices", id: "x/default" }));
  assert.ok(sameName("AcrPull", { name: "3f2504e0-4f89-41d3-9a0c-0305e82c3301", type: "Microsoft.Authorization/roleAssignments", id: "x" }) && !sameName("3f2504e0-4f89-41d3-9a0c-0305e82c3301", { name: "3f2504e0-4f89-41d3-9a0c-0305e82c3301", type: "Microsoft.Authorization/roleAssignments", id: "x" }));
});

test("each thing that can be wrong is said, and only that", () => {
  const q = res("arn:aws:sqs:r:0:orders", "AWS::SQS::Queue", { RedrivePolicy: "x", dead: "arn:aws:sqs:r:0:dead" }), dead = res("arn:aws:sqs:r:0:dead", "AWS::SQS::Queue"), list = [q, dead], ctx = { approved, names: namesOf(list), byId: new Map(list.map((r) => [r.id, r])) };
  const good = { asked: "orders", found: true, building: "Βαθμοί, queue", label: "orders", clicked: q.id, connections: [{ to: dead.id, field: "from dead" }] }, wrong = (o) => judge(q, { ...good, ...o }, ctx);
  assert.deepEqual(wrong({}), []);
  for (const [o, says] of [[{ found: false }, /does not reach it/], [{ building: "Ἀποθήκη, storage" }, /was approved/], [{ label: null }, /no label/], [{ label: "order" }, /its label is/], [{ clicked: dead.id }, /a click on it/], [{ clicked: null }, /opens nothing/], [{ connections: [] }, /no connection says so/],
    [{ connections: [...good.connections, { to: "arn:gone", field: "from dead" }] }, /does not have/], [{ connections: [{ to: dead.id, field: "from " }] }, /names no field/], [{ connections: [{ to: dead.id, field: "from body.nosuch" }] }, /which neither has/]]) { const w = wrong(o); assert.equal(w.length, 1, JSON.stringify(o)); assert.match(w[0], says); }
  assert.equal(judge(res("x", "Made.Up/type"), { ...good, clicked: "x", label: "x", connections: [] }, { ...ctx, names: new Map() }).length, 1, "a type nobody approved a building for");
  const none = { unseen: true, connections: [] }; assert.deepEqual(judge(res("x", "Microsoft.Web/sites/config"), none, ctx), []); assert.match(judge(q, none, ctx)[0], /stands nowhere/);
  assert.equal(approved.size, 196); assert.match(buildingOf(res("x", "Microsoft.Web/sites", { kind: "functionapp,linux" }), approved), /function/); assert.match(buildingOf(res("x", "Microsoft.Web/sites", { kind: "app" }), approved), /web app/);
});
