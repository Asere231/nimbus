// What is left where something was deleted, on the 2D map.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { layoutMap, fallen } from "../../internal/ui/static/flat-layout.js";

const asMap = (list) => new Map(list.map((r) => [r.id.toLowerCase(), r]));
const SUB = "/subscriptions/s", RG = SUB + "/resourceGroups/rg", NET = RG + "/providers/Microsoft.Network/";
const az = (id, type, body = {}, parentId = RG) =>
  ({ cloud: "azure", id, type, name: id.split("/").pop(), parentId, backing: "state", body });
const base = [
  az(SUB, "Microsoft.Resources/subscriptions", {}, ""),
  az(RG, "Microsoft.Resources/resourceGroups", {}, SUB),
];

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

test("every deleted building leaves a ruin, on a plot that is empty now", () => {
  const pods = ["a", "b", "c", "d", "e", "f", "g"].map((n) => az(RG + "/providers/Microsoft.Cache/redis/" + n, "Microsoft.Cache/redis")), key = (r) => r.id.toLowerCase();
  const lay = layoutMap, fell = fallen, at = (n) => [n.spot.x, n.spot.y];
  for (const gone of [[0], [3], [6], [0, 1, 2], [1, 3, 5], [0, 1, 2, 3, 4, 5], [6, 5, 4, 3, 2]]) {
    const old = lay(buildModel(asMap([...base, ...pods]))), now = lay(buildModel(asMap([...base, ...pods.filter((_, i) => !gone.includes(i))])));
    const left = fell(old, now, new Set(gone.map((i) => key(pods[i])))), where = left.map((r) => (r.spot ? [r.spot.x, r.spot.y] : [r.world.x, r.world.y]));
    assert.deepEqual(left.map((r) => r.name), gone.map((i) => pods[i].name), String(gone));
    const stands = [...now.nodes.values()].filter((n) => n.building).map(at);
    where.forEach((a, i) => { for (const b of [...stands, ...where.slice(0, i)]) assert.ok(Math.hypot(a[0] - b[0], a[1] - b[1]) > 0.85, "a ruin on something: " + a + " and " + b); });
  }
});
