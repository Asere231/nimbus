// The mapping Bryan approved on 2026-12-25, docs/CONSTANTINOPLE-MAPPING.md, is
// what the code gives every type. The document is the measure, not the code.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { kindOf } from "../../internal/ui/static/map-clouds.js";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { TYPES as azure } from "../../internal/ui/static/types-azure.js";
import { TYPES as aws } from "../../internal/ui/static/types-aws.js";
import { TYPES as gcp } from "../../internal/ui/static/types-gcp.js";

const text = readFileSync(new URL("../../docs/CONSTANTINOPLE-MAPPING.md", import.meta.url), "utf8").replace(/\r/g, "");
const LAND = /^(Πόλις|Τείχη|Ῥεγεών|Γειτονία),/;
const approved = new Map();
for (const [, type, cells] of text.matchAll(/^\| `([^`]+)` \| (.*) \|$/gm)) approved.set(type, cells.split(" | ").find((c) => /^[\u0370-\u03ff\u1f00-\u1fff]/.test(c)));
const cloudOf = (t) => (t.startsWith("aws::") ? "aws" : /googleapis/.test(t) ? "gcp" : "azure");

test("every type stands as the building that was approved for it", () => {
  let looked = 0;
  for (const [type, building] of approved) {
    if (LAND.test(building)) continue;
    const k = KINDS[kindOf({ cloud: cloudOf(type), type })];
    assert.equal(k.greek, building.split(", ")[0], `${type} is a ${k.english}`); looked++;
    // What runs in a cluster is the same in all three clouds.
    if (type.startsWith("nimbus.")) for (const cloud of ["aws", "gcp"]) assert.equal(KINDS[kindOf({ cloud, type })].greek, k.greek, cloud + " " + type);
  }
  assert.equal(looked, 186);
});

test("no type Nimbus names was left out of the mapping", () => {
  for (const types of [azure, aws, gcp]) for (const type of Object.keys(types)) assert.ok(approved.has(type), type);
});

test("every kind is used by some type, or is no resource at all", () => {
  const used = new Set([...approved.keys()].map((type) => kindOf({ cloud: cloudOf(type), type })));
  for (const k of Object.keys(KINDS)) if (k !== "inn" && k !== "building") assert.ok(used.has(k), k + " stands for nothing");
});

test("a church is never a resource, and Hagia Sophia is no kind at all", () => {
  for (const k of ["church", "basilica", "sophia", "baths"]) assert.equal(KINDS[k], undefined, k);
});

test("the services of a storage account are offices on the map, by their own names", () => {
  const A = "/subscriptions/s/resourceGroups/g/providers/Microsoft.Storage/storageAccounts/st", T = "Microsoft.Storage/storageAccounts";
  const list = [{ id: A, type: T, name: "st" }, ...["blob", "queue", "table", "file"].map((s) => ({ id: `${A}/${s}Services/default`, type: `${T}/${s}Services`, name: "default", parentId: A })),
    { id: `${A}/blobServices/default/containers/docs`, type: `${T}/blobServices/containers`, name: "docs", parentId: `${A}/blobServices/default` }];
  const m = buildModel(new Map(list.map((r) => [r.id.toLowerCase(), { cloud: "azure", body: {}, ...r }])));
  assert.equal(m.unseen.length, 0);
  const yard = m.nodes.get(A.toLowerCase()).children;
  assert.deepEqual(yard.filter((n) => n.kind === "clerk").map((n) => n.name).sort(), ["blob service", "file service", "queue service", "table service"]);
  assert.ok(yard.some((n) => n.name === "docs"), "a container stands in the account's yard, not in the office's");
});
test("a layer's version does not say that its own layer is missing", () => {
  const id = "arn:aws:lambda:us-east-1:000000000000:layer:common:1";
  const m = buildModel(new Map([[id, { cloud: "aws", id, type: "AWS::Lambda::LayerVersion", name: "common:1", body: { LayerArn: id.slice(0, -2), Other: "arn:aws:lambda:us-east-1:000000000000:layer:comm" } }]]));
  assert.deepEqual((buildLinks(m).missing.get(id) || []).map((x) => x.field), ["Other"]);
});
