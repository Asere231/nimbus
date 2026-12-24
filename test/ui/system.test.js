// The clusters' own namespaces are asked for or they are not there.

import { test } from "node:test";
import assert from "node:assert/strict";

globalThis.location = { search: "" };
const asked = [];
globalThis.fetch = async (url) => { asked.push(url); return { ok: true, json: async () => [] }; };
let stream = null;
globalThis.EventSource = class { constructor(url) { asked.push(url); stream = this; } close() { this.closed = true; } };

const api = await import("../../internal/ui/static/api.js");

test("nothing asks for the system namespaces until it is switched on", async () => {
  await api.getResources("");
  await api.getResources("aws");
  await api.getRun("x");
  const end = api.subscribe({ onEvent() {}, onOpen() {}, onError() {} });
  assert.deepEqual(asked, ["/api/resources", "/api/resources?cloud=aws", "/api/run?id=x", "/api/events"]);
  end();
  assert.ok(stream.closed, "the old stream has to end, or every event would arrive twice");

  asked.length = 0;
  api.includeSystem(true);
  await api.getResources("aws");
  await api.getRun("x");
  api.subscribe({ onEvent() {}, onOpen() {}, onError() {} });
  assert.deepEqual(asked, ["/api/resources?cloud=aws&system=1", "/api/run?id=x&system=1", "/api/events?system=1"]);
});
