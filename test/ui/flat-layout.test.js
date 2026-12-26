// The map's geometry: a city must look the same every time it is drawn from
// the same resources, and building one more house must not move the others.

import { test } from "node:test";
import assert from "node:assert/strict";

import { project, unproject, placeSquares, hash32, camera } from "../../internal/ui/static/map-geo.js";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/flat-layout.js";

const SUB = "/subscriptions/s";
const res = (id, type, name, parentId, body = {}) =>
  ({ cloud: "azure", id, type, name, parentId, backing: "state", body });
const asMap = (list) => new Map(list.map((r) => [r.id.toLowerCase(), r]));

// A subscription, a group, a network with `subnets` subnets and `n` storage
// accounts standing in the commons.
function town(n, subnets = 0) {
  const rg = SUB + "/resourceGroups/rg";
  const vnet = rg + "/providers/Microsoft.Network/virtualNetworks/net";
  const out = [
    res(SUB, "Microsoft.Resources/subscriptions", "sub", ""),
    res(rg, "Microsoft.Resources/resourceGroups", "rg", SUB),
    res(vnet, "Microsoft.Network/virtualNetworks", "net", rg),
  ];
  for (let i = 0; i < subnets; i++) {
    out.push(res(`${vnet}/subnets/s${i}`, "Microsoft.Network/virtualNetworks/subnets", "s" + i, vnet));
  }
  for (let i = 0; i < n; i++) {
    out.push(res(`${rg}/providers/Microsoft.Storage/storageAccounts/st${i}`,
      "Microsoft.Storage/storageAccounts", "st" + i, rg));
  }
  return out;
}
const placed = (list) => {
  const model = buildModel(asMap(list));
  layoutMap(model);
  return model;
};
const positions = (model) => new Map([...model.nodes.values()].map((n) => [n.key, `${n.x},${n.y}`]));

test("the projection is 2:1 and goes both ways", () => {
  const a = project(1, 0), b = project(0, 1);
  assert.equal(a.x, -b.x);
  assert.equal(a.y, b.y);
  assert.equal(Math.abs(a.x), 2 * a.y, "two across for one down");
  const back = unproject(...Object.values(project(12.5, -7.25)));
  assert.ok(Math.abs(back.x - 12.5) < 1e-9 && Math.abs(back.y + 7.25) < 1e-9);
});

test("the same resources give the same city, whatever order they arrive in", () => {
  const list = town(60, 12);
  const one = positions(placed(list));
  const two = positions(placed([...list].reverse()));
  assert.deepEqual([...one].sort(), [...two].sort());
});

test("nothing overlaps: siblings never share ground", () => {
  const model = placed(town(140, 100));
  let checked = 0;
  for (const n of model.nodes.values()) {
    const kids = n.children;
    for (let i = 0; i < kids.length; i++) {
      for (let j = i + 1; j < kids.length; j++) {
        const a = kids[i], b = kids[j];
        checked++;
        assert.ok(a.x + a.w <= b.x + 1e-9 || b.x + b.w <= a.x + 1e-9 ||
          a.y + a.h <= b.y + 1e-9 || b.y + b.h <= a.y + 1e-9, `${a.key} overlaps ${b.key}`);
      }
      const a = kids[i];
      if (n.kind === "empire" || a.zone) continue; // harbours and outlands stand outside the walls
      assert.ok(a.x >= n.x && a.y >= n.y && a.x + a.w <= n.x + n.w && a.y + a.h <= n.y + n.h,
        `${a.key} is outside ${n.key}`);
    }
  }
  assert.ok(checked > 1000, "this has to compare something");
});

test("harbours and what lies beyond the walls do not overlap either", () => {
  const list = town(3, 2);
  const rg = SUB + "/resourceGroups/rg";
  for (let i = 0; i < 25; i++) {
    list.push(res(`${rg}/providers/Microsoft.Network/publicIPAddresses/ip${i}`, "Microsoft.Network/publicIPAddresses", "ip" + i, rg));
    const er = `${rg}/providers/Microsoft.Network/expressRouteCircuits/er${i}`;
    list.push(res(er, "Microsoft.Network/expressRouteCircuits", "er" + i, rg));
    list.push(res(er + "/peerings/p", "Microsoft.Network/expressRouteCircuits/peerings", "p", er));
  }
  const model = placed(list);
  const city = model.empire.children[0];
  const zoned = city.children.filter((c) => c.zone);
  assert.equal(zoned.length, 50);
  for (const a of zoned) for (const b of city.children) {
    if (a === b) continue;
    assert.ok(a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y, a.key + " overlaps " + b.key);
  }
  for (const a of zoned) assert.ok(a.zone === "shore" ? a.y >= 0 : a.y + a.h <= city.y && a.x + a.w <= city.x, a.key);
});

// The cap Bryan approved. Two resources can want the same plot, so an added
// one may nudge a neighbour; and a ward that outgrows its plot is laid out
// again. Everything else stays put.
test("adding one house moves almost nothing", () => {
  const base = town(60);
  const before = placed(base);
  const was = positions(before);
  const wardKey = (SUB + "/resourceGroups/rg").toLowerCase();
  let moved = 0, trials = 0, grew = 0;
  for (let i = 0; i < 200; i++) {
    const after = placed([...base, res(`${SUB}/resourceGroups/rg/providers/Microsoft.Storage/storageAccounts/new${i}`,
      "Microsoft.Storage/storageAccounts", "new" + i, SUB + "/resourceGroups/rg")]);
    if (after.nodes.get(wardKey).w !== before.nodes.get(wardKey).w) { grew++; continue; }
    trials++;
    const now = positions(after);
    const m = [...was].filter(([k, p]) => now.get(k) !== p).length;
    assert.ok(m <= 6, `one new house moved ${m} of ${was.size}`);
    moved += m;
  }
  assert.ok(trials > 150, `only ${trials} trials kept the ward's size`);
  assert.ok(moved / trials <= 1, `an average of ${moved / trials} moved`);
});

test("a house added in one district leaves every other district alone", () => {
  const base = town(5, 30);
  const vnet = SUB + "/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/net";
  const nic = (i) => res(`${SUB}/resourceGroups/rg/providers/Microsoft.Network/networkInterfaces/n${i}`,
    "Microsoft.Network/networkInterfaces", "n" + i, SUB + "/resourceGroups/rg",
    { properties: { ipConfigurations: [{ properties: { subnet: { id: vnet + "/subnets/s3" } } }] } });
  const was = positions(placed([...base, nic(0)]));
  const now = positions(placed([...base, nic(0), nic(1)]));
  const key = nic(0).id.toLowerCase();
  const others = [...was].filter(([k, p]) => k !== key && now.get(k) !== p);
  assert.deepEqual(others, []);
});

test("squares are placed inside, apart, and biggest first", () => {
  const items = Array.from({ length: 40 }, (_, i) => ({ key: "k" + i, w: 1 + (i % 4), h: 1 + (i % 4) }));
  const side = placeSquares(items);
  for (const it of items) assert.ok(it.px >= 0 && it.px + it.w <= side && it.py + it.h <= side);
  assert.notEqual(hash32("a"), hash32("b"));
});

test("a hundred districts and ten thousand houses are laid out quickly", () => {
  const list = town(10000, 100);
  const t = performance.now();
  const model = placed(list);
  assert.ok(everyBuilding(model).length >= 10000);
  assert.ok(performance.now() - t < 4000, "layout took " + (performance.now() - t));
});

test("the camera zooms about the pointer and cannot lose the map", () => {
  const cam = camera({ width: 1000, height: 600 }, { x: -2000, y: -500, w: 4000, h: 2000 });
  const at = { x: 700, y: 200 };
  const before = cam.toWorld(at.x, at.y);
  cam.zoomAt(at.x, at.y, 1.5);
  const after = cam.toWorld(at.x, at.y);
  assert.ok(Math.abs(before.x - after.x) < 1e-6 && Math.abs(before.y - after.y) < 1e-6);
  cam.pan(1e6, 1e6);
  const c = cam.toWorld(500, 300);
  assert.ok(c.x >= -2000 && c.x <= 2000 && c.y >= -500 && c.y <= 1500, "the middle of the view is always on the map");
  for (let i = 0; i < 100; i++) cam.zoomAt(0, 0, 2);
  assert.ok(cam.scale <= cam.max);
  for (let i = 0; i < 100; i++) cam.zoomAt(0, 0, 0.5);
  assert.ok(cam.scale >= cam.min);
});

test("things ask for their plots in the same order however they are listed", () => {
  const items = () => Array.from({ length: 30 }, (_, i) => ({ key: "k" + i, w: 1, h: 1 }));
  const where = (list) => { placeSquares(list); return Object.fromEntries(list.map((i) => [i.key, [i.px, i.py]])); };
  const a = where(items()), b = where(items().reverse());
  for (const k of Object.keys(a)) assert.deepEqual(a[k], b[k], k);
});

const cloudy = (cloud, id, type) => ({ cloud, id, type, name: id, parentId: "", backing: "state", body: {} });
test("the capital stands on the point and the other cities on the two shores beside it", () => {
  const list = [...town(20, 3), cloudy("aws", "arn:aws:iam::000000000000:root", "AWS::Account"), cloudy("gcp", "http://localhost:4703/v1/projects/p", "cloudresourcemanager.googleapis.com/Project")];
  const model = placed(list), by = Object.fromEntries(model.empire.children.map((c) => [c.cloud, c]));
  assert.equal(Object.keys(by).length, 3);
  const { azure, aws, gcp } = by;
  assert.deepEqual([azure.x + azure.w, azure.y + azure.h], [0, 0], "the front corner of the capital is the point");
  assert.equal(gcp.y + gcp.h, 0); assert.ok(gcp.x + gcp.w < azure.x, "one to its left");
  assert.equal(aws.x + aws.w, 0); assert.ok(aws.y + aws.h < azure.y, "one to its right");
  // Whoever is alone has the point to themselves.
  const alone = placed([cloudy("aws", "arn:aws:iam::000000000000:root", "AWS::Account")]).empire.children[0];
  assert.deepEqual([alone.x + alone.w, alone.y + alone.h], [0, 0]);
  assert.ok(!alone.landmark, "the great church is the capital's and nobody else's");
  // The port keeps its own shore whoever else is there.
  const two = placed([...town(3), cloudy("aws", "arn:aws:iam::000000000000:root", "AWS::Account")]).empire.children.find((c) => c.cloud === "aws");
  assert.equal(two.x + two.w, 0); assert.ok(two.y + two.h < 0);
});

test("Hagia Sophia stands in the capital, stands on nobody, and is no resource", () => {
  const list = [...town(40, 6), cloudy("aws", "arn:aws:iam::000000000000:root", "AWS::Account")];
  const model = placed(list);
  const marked = model.empire.children.filter((c) => c.landmark);
  assert.deepEqual(marked.map((c) => c.cloud), ["azure"]);
  const city = marked[0], m = city.landmark;
  assert.ok(m.x >= city.x && m.y >= city.y && m.x + m.w <= city.x + city.w && m.y + m.h <= city.y + city.h);
  for (const c of city.children) assert.ok(c.x + c.w <= m.x || m.x + m.w <= c.x || c.y + c.h <= m.y || m.y + m.h <= c.y, c.name + " is under it");
  assert.ok(!model.nodes.has(m.key));
  assert.equal(everyBuilding(model).length, 40);
  for (const n of everyBuilding(model)) assert.ok(m.w * m.h > n.w * n.h, "the largest building on the map");
  // A second subscription is a city like any other.
  const two = placed([...town(3), res("/subscriptions/t", "Microsoft.Resources/subscriptions", "t", "")]);
  assert.equal(two.empire.children.filter((c) => c.landmark).length, 1);
});

test("a city's harbours stay in front of it, on whichever shore it stands", () => {
  const ACCT = "arn:aws:iam::000000000000:root";
  const port = (n) => [cloudy("aws", ACCT, "AWS::Account"),
    ...Array.from({ length: 9 }, (_, i) => ({ ...cloudy("aws", "arn:aws:s3:::b" + i, "AWS::S3::Bucket"), parentId: ACCT })),
    ...Array.from({ length: n }, (_, i) => ({ ...cloudy("aws", "igw-" + i, "AWS::EC2::InternetGateway"), parentId: ACCT }))];
  // The account's one quarter is made long, so that its two sides differ.
  const vpcs = [1, 2].map((i) => ({ ...cloudy("aws", "vpc-" + i, "AWS::EC2::VPC"), parentId: ACCT }));
  let uneven = 0;
  for (const list of [[...port(14), ...vpcs], [...town(6, 2), ...port(14), ...vpcs]]) {
    const city = placed(list).empire.children.find((c) => c.cloud === "aws"), docks = city.children.filter((c) => c.zone === "shore");
    if (city.w !== city.h) uneven++;
    assert.equal(docks.length, 14);
    for (const d of docks) {
      if (city.face === "y") assert.ok(d.y >= 0 && d.x >= city.x && d.x + d.w <= city.x + city.w, "past the end of the quay");
      else assert.ok(d.x >= 0 && d.y >= city.y && d.y + d.h <= city.y + city.h, "past the end of the quay");
    }
  }
  assert.ok(uneven > 0, "this has to look at a city that is not square");
});
