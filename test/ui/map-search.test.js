// What a search and the filters find: every kind of resource, networks too.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { searchOf } from "../../internal/ui/static/map-search.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const model = buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])));
const named = (name) => [...model.nodes.values()].find((n) => n.name === name);
const find = (f) => searchOf(model, { text: "", groups: new Set(), states: new Set(), ...f });

test("a network and a subnet are found by name", () => {
  const nets = [...model.nodes.values()].filter((n) => n.r && n.name.includes("vnet"));
  assert.ok(nets.some((n) => n.kind === "network"));
  const s = find({ text: "vnet" });
  for (const n of nets) assert.ok(s.hits.has(n.key), n.name);
  assert.ok(s.hits.size >= nets.length);
});

test("the place a match stands in stays bright, and a place without one does not", () => {
  const vm = named("vm-web"), s = find({ text: "vm-web" });
  assert.ok(s.hits.has(vm.key));
  for (let p = vm.parent; p; p = p.parent) assert.ok(s.bright(p), p.name + " holds it");
  const other = [...model.nodes.values()].find((n) => n.kind === "network" && !s.hits.has(n.key) && !n.children.some((c) => s.bright(c)));
  assert.equal(s.bright(other), false);
  assert.equal(s.bright(named("aks-nimbus")), false);
});

test("a found network is bright, and what stands in it is found only by itself", () => {
  const net = [...model.nodes.values()].find((n) => n.kind === "network" && n.cloud === "azure"), s = find({ text: net.name.toLowerCase() });
  assert.ok(s.bright(net));
  for (const c of net.children) if (c.building && !c.name.toLowerCase().includes(net.name.toLowerCase())) assert.equal(s.hits.has(c.key), false, c.name);
});

test("a filter by group or state is about buildings, and what is not a resource is never counted", () => {
  const s = find({ states: new Set(["failed"]) });
  assert.ok(s.hits.size > 0);
  for (const k of s.hits) { const n = model.nodes.get(k); assert.ok(n.building && n.r && n.status.state === "failed"); }
  assert.equal(find({ text: "empire" }).hits.has("empire"), false);
  for (const k of find({ text: "a" }).hits) assert.ok(model.nodes.get(k).r);
});

test("with nothing asked for there is no search", () => assert.equal(find({}), null));
