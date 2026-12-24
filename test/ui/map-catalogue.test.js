// docs/CONSTANTINOPLE-CATALOGUE.md is what the map is built to. Everything the
// code can draw has to have its entry there, and every type Nimbus names has
// to be listed under the building it really gets.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { kindOf } from "../../internal/ui/static/map-clouds.js";
import { SCENERY } from "../../internal/ui/static/world-scenery.js";
import { pictureNames } from "../../internal/ui/static/map-art.js";
import { isRoot, isPassthrough, groupType, networkShape } from "../../internal/ui/static/types.js";
import { TYPES as azure } from "../../internal/ui/static/types-azure.js";
import { TYPES as aws } from "../../internal/ui/static/types-aws.js";
import { TYPES as gcp } from "../../internal/ui/static/types-gcp.js";

const text = readFileSync(new URL("../../docs/CONSTANTINOPLE-CATALOGUE.md", import.meta.url), "utf8").replace(/\r/g, "");
const entries = new Map(text.split(/^### /m).slice(1).map((s) => [(s.match(/^`([a-z]+)`$/m) || [])[1], s.split(/^## /m)[0]]));
const HEADS = ["For", "Form", "Materials and colours", "Roof", "Doors and windows", "Ornament", "Scale", "Animation", "Status", "Zoom", "Modelled on"];

test("every building the map can draw has a whole entry", () => {
  for (const kind of [...Object.keys(KINDS), "sophia", "sea", "coast", "land", "trees", "mese", "people", "ships", "azure", "aws", "gcp", "walls", "districts", "commons"]) {
    const e = entries.get(kind);
    assert.ok(e, kind + " has no entry");
    for (const h of HEADS) assert.match(e, new RegExp(`^- \\*\\*${h}:\\*\\* \\S`, "m"), `${kind} says nothing of its ${h}`);
    if (KINDS[kind]) assert.ok(e.startsWith(KINDS[kind].greek + ", " + KINDS[kind].english), kind + " goes by another name");
  }
});

test("every kind has a picture of its own", () => {
  const drawn = new Set(pictureNames());
  for (const kind of Object.keys(KINDS)) assert.ok(drawn.has(kind), kind + " would be drawn as a plain building");
});

test("every type is listed under the building it gets", () => {
  let looked = 0;
  for (const [cloud, types] of Object.entries({ azure, aws, gcp })) for (const type of Object.keys(types)) {
    const shape = networkShape(cloud);
    if (isRoot(type, cloud) || isPassthrough(type, cloud) || [groupType(cloud), shape.networkType, shape.subnetType].includes(type)) continue;
    const kind = kindOf({ cloud, type });
    assert.ok(entries.get(kind).includes("`" + type + "`"), `${type} is a ${kind}, and the catalogue does not say so`);
    looked++;
  }
  assert.ok(looked > 130, "only " + looked);
});

test("every picture an entry was modelled on is listed with where it is from", () => {
  const cited = new Set([...text.matchAll(/\(#picture-(\d+)\)/g)].map((m) => m[1]));
  assert.ok(cited.size > 100);
  for (const n of cited) assert.match(text, new RegExp(`<a id="picture-${n}"></a>.*https://commons\\.wikimedia\\.org/`), "picture " + n);
});

test("all the scenery of the 3D world is in the catalogue", () => {
  const part = text.split(/^## The 3D world$/m)[1].split(/^## /m)[0];
  for (const kind of [...Object.keys(SCENERY), "wall", "outer", "tower", "bastion", "gate", "sophia"]) assert.ok(part.includes("`" + kind + "`"), kind + " has no entry");
  for (const [, n] of part.matchAll(/\| (W\d+) \|/g)) assert.match(part, new RegExp("^- \\*\\*" + n + "\\.\\*\\* .*https://", "m"), n + " has no source");
});
