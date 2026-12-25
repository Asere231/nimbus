// A building's form says something only when a field says it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { formOf } from "../../internal/ui/static/map-forms.js";
import { kindOf } from "../../internal/ui/static/map-clouds.js";
import { formFact, markFact } from "../../internal/ui/static/map-panel.js";
import { modelOf } from "../../internal/ui/static/world-models.js";

const node = (cloud, type, body = {}, more = {}, parent) => { const r = { cloud, type, body, ...more }; return { cloud, kind: kindOf(r), building: true, r, parent }; };
const v = (...a) => formOf(node(...a)).v;

test("gates are shut only for a mapping that is off", () => {
  const T = "AWS::Lambda::EventSourceMapping";
  assert.equal(v("aws", T, { State: "Enabled" }), 0); assert.equal(v("aws", T, {}), 0);
  const f = formOf(node("aws", T, { State: "Disabled" })); assert.equal(f.v, 1); assert.equal(f.field, "State"); assert.match(f.word, /shut/);
});

test("an alias has a second banner as long as the second version's share", () => {
  const T = "AWS::Lambda::Alias", w = (x) => ({ RoutingConfig: { AdditionalVersionWeights: { 2: x } } });
  assert.equal(v("aws", T, {}), 0); assert.equal(v("aws", T, { RoutingConfig: {} }), 0); assert.equal(v("aws", T, w(0)), 0);
  assert.equal(v("aws", T, w(0.1)), 1); assert.equal(v("aws", T, w(0.01)), 1); assert.equal(v("aws", T, w(0.5)), 5); assert.equal(v("aws", T, w(1)), 9);
});

test("a container's door is open when anybody may read it", () => {
  const T = "Microsoft.Storage/storageAccounts/blobServices/containers", p = (publicAccess) => ({ properties: { publicAccess } });
  assert.equal(v("azure", T, {}), 0); assert.equal(v("azure", T, p("None")), 0); assert.equal(v("azure", T, p("Blob")), 1); assert.equal(v("azure", T, p("Container")), 1);
});

test("a stream has a channel for each partition, six at most, and says how many", () => {
  const T = "Microsoft.EventHub/namespaces/eventhubs", p = (partitionCount) => ({ properties: { partitionCount } });
  assert.equal(v("azure", T, {}), 0); assert.equal(v("azure", T, p(1)), 0); assert.equal(v("azure", T, p(4)), 4);
  const f = formOf(node("azure", T, p(32))); assert.equal(f.v, 6); assert.match(f.word, /32/);
});

test("a beacon is unlit only when the API says that nobody listens", () => {
  const T = "Microsoft.Relay/namespaces/hybridConnections";
  assert.equal(v("azure", T, {}), 0); assert.equal(v("azure", T, { properties: { listenerCount: 2 } }), 0); assert.equal(v("azure", T, { properties: { listenerCount: 0 } }), 1);
});

test("a galley is out while an execution runs, and an execution is under way, home or wrecked", () => {
  const J = "run.googleapis.com/Job", E = "run.googleapis.com/Execution";
  assert.equal(v("gcp", J, {}), 0); assert.equal(v("gcp", J, { latestCreatedExecution: { completionStatus: "EXECUTION_SUCCEEDED" } }), 0); assert.equal(v("gcp", J, { latestCreatedExecution: { completionStatus: "EXECUTION_RUNNING" } }), 1);
  assert.equal(v("gcp", E, { runningCount: 1 }), 0); assert.equal(v("gcp", E, { completionTime: "t", succeededCount: 1, failedCount: 0 }), 1); assert.equal(v("gcp", E, { completionTime: "t", failedCount: 1 }), 2);
});

test("a revision sails with its service's traffic and stands on the stocks without", () => {
  const T = "run.googleapis.com/Revision", service = (list) => ({ r: { body: { trafficStatuses: list } } }), me = { name: "web-00002-abc" };
  assert.equal(v("gcp", T, {}, me), 0); assert.equal(v("gcp", T, {}, me, service([{ revision: "web-00001-xyz", percent: 100 }])), 0);
  const f = formOf(node("gcp", T, {}, me, service([{ revision: "projects/p/x/web-00002-abc", percent: 30 }, { revision: "web-00001-xyz", percent: 70 }]))); assert.equal(f.v, 1); assert.match(f.word, /30%/);
});

test("a fountain is dry when nothing runs behind it", () => {
  const T = "Microsoft.Cache/redis";
  assert.equal(formOf(node("azure", T, {}, { backing: "real" })).v, 0); assert.equal(formOf(node("azure", T, {}, { backing: "state" })).v, 1);
});

test("one rule is one guard, and a snapshot one sealed jar", () => {
  assert.equal(v("azure", "Microsoft.Network/networkSecurityGroups/securityRules"), 1); assert.equal(v("azure", "Microsoft.Network/networkSecurityGroups"), 0);
  assert.equal(v("azure", "Microsoft.Compute/snapshots"), 1); assert.equal(v("azure", "Microsoft.Compute/disks"), 0);
});

test("every form is drawn differently from the ordinary one, near and far", () => {
  for (const [kind, forms] of Object.entries({ gates: [1], factions: [1, 5, 9], bay: [1], aqueduct: [2, 4, 6], signalfire: [1], dromon: [1], voyage: [1, 2], hull: [1], nymphaeum: [1], guard: [1], pithos: [1] }))
    for (const f of forms) {
      const a = modelOf(kind, 0x7b93a4, 0), b = modelOf(kind, 0x7b93a4, f); assert.notDeepEqual([...a.position], [...b.position], kind + f);
      assert.ok(b.reach <= 12.61 && b.triangles < 2600 && b.normal.every(Number.isFinite), kind + f);
      assert.ok(modelOf(kind, 0x7b93a4, f, false).triangles < 760, kind + f + " far");
    }
});

test("a watchtower's fire is lit only when its alert has fired, and a body that is gone has the ordinary form", () => {
  const tower = (text) => formOf({ cloud: "azure", kind: "watchtower", building: true, r: { type: "x", body: {} }, status: { text, field: "properties.state" } });
  assert.deepEqual([tower("Fired").v, tower("Resolved").v, tower("").v], [1, 0, 0]); assert.equal(tower("Resolved").word, "");
  assert.equal(v("aws", "AWS::Lambda::EventSourceMapping", null), 0);
});

test("the inspector says the form in words with its field, and what a landmark is", () => {
  const off = node("aws", "AWS::Lambda::EventSourceMapping", { State: "Disabled", Enabled: false }), [what, word, from] = formFact(off);
  assert.equal(what, "Drawn"); assert.equal(word, formOf(off).word); assert.equal(from, "read from " + formOf(off).field);
  assert.equal(formFact(node("aws", "AWS::Lambda::EventSourceMapping", { State: "Enabled", Enabled: true })), null); assert.equal(formFact({ building: false }), null);
  assert.match(markFact({ cloud: "aws" }).join(" "), /^Landmark .*Tenedos/); assert.match(markFact({ cloud: "gcp" }).join(" "), /^Landmark .*[Bb]asilike/);
});
