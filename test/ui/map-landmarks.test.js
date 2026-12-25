// Hagia Sophia is the capital's and nothing else's: no resource, no scenery
// and no other city has her model, her picture or her name. And the parish
// churches, which are scenery, cannot be taken for her.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { buildModel as mapModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap } from "../../internal/ui/static/map-layout.js";
import { layoutWorld } from "../../internal/ui/static/world-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { signsOf } from "../../internal/ui/static/world-labels.js";
import { modelOf, topOf } from "../../internal/ui/static/world-models.js";
import { SOPHIA_SCALE } from "../../internal/ui/static/world-sophia.js";
import { MARK_SIZE } from "../../internal/ui/static/world-marks.js";
import { SCENERY } from "../../internal/ui/static/world-scenery.js";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { MARKS } from "../../internal/ui/static/map-art.js";
import { tableOf } from "../../internal/ui/static/map-clouds.js";

const dir = new URL("../../internal/ui/static/", import.meta.url), fixture = JSON.parse(readFileSync(new URL("fixture.json", dir)));
const load = () => mapModel(new Map(fixture.resources.map((r) => [r.id.toLowerCase(), r])));
const model = layoutWorld(load()), town = buildTown(model), cities = model.empire.children;

test("Hagia Sophia stands once, in the capital, and is no resource and no scenery", () => {
  const her = town.items.filter((i) => i.kind === "sophia");
  assert.equal(her.length, 1); assert.equal(her[0].node.cloud, "azure"); assert.equal(her[0].node.kind, "city");
  assert.equal(KINDS.sophia, undefined); assert.equal(SCENERY.sophia, undefined);
  for (const n of everyBuilding(model)) assert.notEqual(n.kind, "sophia");
  assert.deepEqual(["azure", "aws", "gcp"].map((c) => tableOf(c).LANDMARK), ["sophia", "", ""]);
  // Her model is asked for in two places: where it is listed, and nowhere else.
  const users = readdirSync(dir).filter((f) => /^(world|map)-.*\.js$/.test(f) && /import \{[^}]*\bsophia\b[^}]*\} from/.test(readFileSync(new URL(f, dir), "utf8")));
  assert.deepEqual(users, ["world-models.js"]);
});

test("she is many times larger than any church of a parish, and shares nothing with one", () => {
  const near = (k) => modelOf(k, "#6f8fa3"), hers = topOf("sophia") * SOPHIA_SCALE, wide = near("sophia").reach * SOPHIA_SCALE;
  for (const k of ["parish0", "parish1"]) {
    const g = near(k);
    assert.ok(topOf(k) < 13 && hers > topOf(k) * 7, k + " " + topOf(k)); assert.ok(wide > g.reach * 6, k);
    assert.ok(g.triangles < near("sophia").triangles / 8, k + " is a small thing");
    // The capital's lead is on her roofs and not on theirs.
    assert.deepEqual([...modelOf(k, "#6f8fa3").color], [...modelOf(k, "#c4552d").color], k + " takes no city's roof");
  }
});

test("parish churches and baths are scenery: nobody's, without a name, and there are some", () => {
  const small = town.items.filter((i) => /^(parish\d|bathhouse)$/.test(i.kind));
  assert.ok(small.filter((i) => i.kind !== "bathhouse").length > 5, "churches " + small.length); assert.ok(small.some((i) => i.kind === "bathhouse"));
  for (const i of small) assert.ok(!i.node);
  assert.ok(signsOf(model).every((s) => !/parish|church|bath/i.test(s.name)));
});

test("she has a name of her own, and so has the landmark of each other city", () => {
  const names = signsOf(model).map((s) => s.name);
  assert.equal(names.filter((n) => n === "Hagia Sophia").length, 1);
  for (const c of cities.filter((c) => c.mark)) assert.equal(names.filter((n) => n === tableOf(c.cloud).MARK.english).length, 1);
});

test("the other cities have one landmark each at its true size, and it is that city to a click", () => {
  const marked = cities.filter((c) => c.mark); assert.deepEqual(marked.map((c) => c.cloud).sort(), ["aws", "gcp"]);
  for (const c of marked) {
    const it = town.items.filter((i) => i.kind === c.mark.kind); assert.equal(it.length, 1); assert.ok(it[0].node === c, "the landmark is not the city"); assert.equal(it[0].scale, 1);
    const [w, d] = MARK_SIZE[c.mark.kind], g = modelOf(c.mark.kind, "#6f8fa3"); const X = [], Z = [];
    for (let i = 0; i < g.position.length; i += 3) if (g.position[i + 1] > 5) { X.push(g.position[i]); Z.push(g.position[i + 2]); }
    // Its walls and eaves, without the paving round it.
    const x = Math.max(...X) - Math.min(...X), z = Math.max(...Z) - Math.min(...Z); assert.ok(Math.abs(x - w) < 3 && Math.abs(z - d) < 3, `${c.mark.kind} is ${x} by ${z}`);
    assert.ok(town.boxes.some((b) => b.node === c && b.top > 10)); assert.ok(topOf(c.mark.kind) < 30);
  }
  // Procopius: not less than 90 by 280 feet. The Roman foot is 0.296 m; his was a little longer.
  assert.ok(MARK_SIZE.horreum[0] >= 280 * 0.296 && MARK_SIZE.horreum[1] >= 90 * 0.296 - 0.1);
});

test("the 2D map has the same landmarks, and she is the greatest of them", () => {
  const flat = layoutMap(load()).empire.children, her = flat.find((c) => c.landmark).landmark;
  for (const c of flat.filter((c) => c.mark)) {
    const m = c.mark; assert.equal(m.w, MARKS[m.kind].w); assert.ok(m.w * m.h < her.w * her.h);
    assert.ok(m.x >= c.x && m.y >= c.y && m.x + m.w <= c.x + c.w && m.y + m.h <= c.y + c.h, "inside its city");
    for (const k of c.children) if (!k.zone) assert.ok(k.x + k.w <= m.x || m.x + m.w <= k.x || k.y + k.h <= m.y || m.y + m.h <= k.y, k.name + " is under it");
  }
  assert.equal(flat.filter((c) => c.mark).length, 2);
});

test("a building in the world has the form its resource gives it", () => {
  const T = "AWS::Lambda::EventSourceMapping", root = { cloud: "aws", id: "arn:aws:iam::000000000000:root", type: "AWS::Account", name: "a", body: {} };
  const of = (Enabled) => buildTown(layoutWorld(mapModel(new Map([root, { cloud: "aws", id: "m", type: T, name: "m", parentId: root.id, body: { Enabled, State: Enabled ? "Enabled" : "Disabled" } }].map((r) => [r.id.toLowerCase(), r]))))).items.find((i) => i.node && i.kind === "gates").v;
  assert.deepEqual([of(true), of(false)], [0, 1]);
});
