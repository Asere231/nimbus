// ?fixture keeps the same promise as the server: a cluster's own objects are
// left out until they are asked for.

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const doc = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url)));
globalThis.location = { search: "?fixture" };
globalThis.fetch = async () => ({ ok: true, json: async () => doc });
const api = await import("../../internal/ui/static/api.js");
const events = () => new Promise((done) => {
  const got = [];
  api.subscribe({ onEvent: (e) => got.push(e), onOpen: () => setTimeout(() => done(got), 0), onError() {} });
});

test("the fixture leaves the system objects out unless asked", async () => {
  const all = doc.resources.length, own = doc.resources.filter((r) => !r.system).length;
  assert.ok(own < all, "the fixture has to have one");
  assert.equal((await api.getResources("")).length, own);
  assert.ok((await events()).every((e) => !e.system));
  api.includeSystem(true);
  assert.equal((await api.getResources("")).length, all);
  assert.ok((await events()).some((e) => e.system));
});
