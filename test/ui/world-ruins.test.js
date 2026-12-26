// What is left where something was deleted, in the 3D world.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutWorld, fallen } from "../../internal/ui/static/world-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";

const asMap = (list) => new Map(list.map((r) => [r.id.toLowerCase(), r]));
const SUB = "/subscriptions/s", RG = SUB + "/resourceGroups/rg", NET = RG + "/providers/Microsoft.Network/";
const az = (id, type, body = {}, parentId = RG) =>
  ({ cloud: "azure", id, type, name: id.split("/").pop(), parentId, backing: "state", body });
const base = [
  az(SUB, "Microsoft.Resources/subscriptions", {}, ""),
  az(RG, "Microsoft.Resources/resourceGroups", {}, SUB),
];

test("no plain house stands on a ruin, and the city does not change otherwise", () => {
  const rows = Array.from({ length: 12 }, (_, i) => az(RG + "/providers/Microsoft.Cache/redis/r" + i, "Microsoft.Cache/redis")), gone = rows.slice(2, 7);
  const old = layoutWorld(buildModel(asMap([...base, ...rows]))), now = layoutWorld(buildModel(asMap([...base, ...rows.filter((r) => !gone.includes(r))])));
  const left = fallen(old, now, new Set(gone.map((r) => r.id.toLowerCase()))), houses = (town) => town.items.filter((i) => /^(tenement|parish\d|bathhouse)$/.test(i.kind)).map((i) => [i.x, i.y]);
  // One more, put where a house is.
  const plain = houses(buildTown(now)), [x, y] = plain[40]; left.push({ name: "x", world: { x, y }, turn: 0 });
  const after = houses(buildTown(now, left)); assert.ok(after.length < plain.length && after.length > plain.length - 12, plain.length + " " + after.length);
  for (const h of after) for (const r of left) assert.ok(Math.hypot(h[0] - r.world.x, h[1] - r.world.y) > 0.8, "a house on a ruin");
});

test("every deleted building leaves a ruin, on a plot that is empty now", () => {
  const pods = ["a", "b", "c", "d", "e", "f", "g"].map((n) => az(RG + "/providers/Microsoft.Cache/redis/" + n, "Microsoft.Cache/redis")), key = (r) => r.id.toLowerCase();
  const lay = layoutWorld, fell = fallen, at = (n) => [n.at.x, n.at.y];
  for (const gone of [[0], [3], [6], [0, 1, 2], [1, 3, 5], [0, 1, 2, 3, 4, 5], [6, 5, 4, 3, 2]]) {
    const old = lay(buildModel(asMap([...base, ...pods]))), now = lay(buildModel(asMap([...base, ...pods.filter((_, i) => !gone.includes(i))])));
    const left = fell(old, now, new Set(gone.map((i) => key(pods[i])))), where = left.map((r) => (r.spot ? [r.spot.x, r.spot.y] : [r.world.x, r.world.y]));
    assert.deepEqual(left.map((r) => r.name), gone.map((i) => pods[i].name), String(gone));
    const stands = [...now.nodes.values()].filter((n) => n.building).map(at);
    where.forEach((a, i) => { for (const b of [...stands, ...where.slice(0, i)]) assert.ok(Math.hypot(a[0] - b[0], a[1] - b[1]) > 0.85, "a ruin on something: " + a + " and " + b); });
  }
});
