// The mapping Bryan approved on 2026-12-25, docs/CONSTANTINOPLE-MAPPING.md, is
// what the code gives every type. The document is the measure, not the code.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { kindOf } from "../../internal/ui/static/map-clouds.js";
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
  assert.equal(looked, 188);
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
