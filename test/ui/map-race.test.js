// A chariot goes round a function's course when the function ran, and not
// otherwise.
import { test } from "node:test";
import assert from "node:assert/strict";
import { lapAt, startOf, LAPS, RACE_MS } from "../../internal/ui/static/map-race.js";
import { raceFor, courierFor, wayOf } from "../../internal/ui/static/map-traffic.js";
import { buildModel } from "../../internal/ui/static/map-model.js";
import { modelOf } from "../../internal/ui/static/world-models.js";

test("a race is seven laps, on the track, in one direction, without a jump", () => {
  let turned = 0, last = null, far = 0;
  for (let ms = 0; ms < RACE_MS; ms += 10) {
    const p = lapAt(ms); assert.ok(p, "at " + ms);
    // Inside the seats, outside the spine, and before the gates.
    assert.ok(p.x > -7.8 && p.x < 6.5 && Math.abs(p.z) < 3.6, JSON.stringify(p)); assert.ok(Math.abs(p.z) > 0.9 || p.x < -5.9 || p.x > 2.9, "through the spine " + JSON.stringify(p));
    assert.ok(Math.abs(Math.hypot(p.dx, p.dz) - 1) < 1e-6);
    if (last) {
      const d = Math.hypot(p.x - last.x, p.z - last.z); assert.ok(d < 0.8, "a jump of " + d); far += d;
      if (d > 0.05) assert.ok((p.x - last.x) * p.dx + (p.z - last.z) * p.dz > 0, "it runs backwards");
      let a = Math.atan2(p.z, p.x + 1.5) - Math.atan2(last.z, last.x + 1.5); if (a > Math.PI) a -= 2 * Math.PI; if (a < -Math.PI) a += 2 * Math.PI; turned += a;
    }
    last = p;
  }
  assert.equal(LAPS, 7, "a day at the Hippodrome had races of seven laps");
  assert.equal(Math.round(Math.abs(turned) / (2 * Math.PI)), LAPS); assert.ok(far > 200);
  assert.equal(lapAt(RACE_MS), null); assert.equal(lapAt(-1), null); assert.equal(lapAt(NaN), null);
});

const FN = "arn:aws:lambda:us-east-1:000000000000:function:hello", Q = "arn:aws:sqs:us-east-1:000000000000:q", ROOT = "arn:aws:iam::000000000000:root";
const model = buildModel(new Map([{ cloud: "aws", id: ROOT, type: "AWS::Account", name: "000000000000" }, { cloud: "aws", id: FN, type: "AWS::Lambda::Function", name: "hello", parentId: ROOT }, { cloud: "aws", id: Q, type: "AWS::SQS::Queue", name: "q", parentId: ROOT }].map((r) => [r.id.toLowerCase(), r])));

test("only the record of a run starts one", () => {
  const ran = { kind: "request", action: "invoke", cloud: "aws", resourceId: FN, path: FN, status: 200 };
  assert.equal(raceFor(ran, model), FN.toLowerCase());
  assert.equal(courierFor(ran, model), null, "the run itself is no rider: the call that asked for it is");
  assert.equal(raceFor({ ...ran, resourceId: Q }, model), null, "a queue has no race");
  assert.equal(raceFor({ ...ran, resourceId: "" }, model), null); assert.equal(raceFor({ ...ran, resourceId: "gone" }, model), null);
  assert.equal(raceFor({ kind: "resource", action: "update", cloud: "aws", resourceId: FN }, model), null, "a change to it is no run");
  assert.equal(raceFor({ kind: "request", action: "call", cloud: "aws", method: "GET", path: "/2015-03-31/functions/hello" }, model), null, "a read of it is no run");
});

test("a request that was passed on to running code goes to that building, not to the gate", () => {
  const e = { kind: "request", action: "call", cloud: "aws", method: "GET", path: "/api/x", status: 200 };
  assert.equal(courierFor(e, model).to, null); assert.equal(courierFor({ ...e, resourceId: FN }, model).to, FN.toLowerCase());
});

test("a call goes on from the function that made it, and only where the record names one", () => {
  const e = { kind: "request", action: "call", cloud: "aws", method: "POST", path: "/", status: 200, resourceId: Q }, by = courierFor({ ...e, callerId: FN }, model);
  assert.deepEqual([by.from, by.to, by.caller, by.delivery], [FN.toLowerCase(), Q.toLowerCase(), FN.toLowerCase(), false]);
  assert.deepEqual(wayOf(by), [FN.toLowerCase(), Q.toLowerCase()]);
  assert.deepEqual(wayOf(courierFor({ ...e, resourceId: "", callerId: FN }, model)), [FN.toLowerCase(), "gate"], "what it called is not known: it leaves by the gate, and does not come in by it");
  // With no caller on record it comes from outside, whatever else is known.
  for (const x of [e, { ...e, callerId: "" }, { ...e, callerId: "arn:aws:lambda:us-east-1:0:function:gone" }]) { const c = courierFor(x, model); assert.deepEqual([c.from, c.caller, wayOf(c)[0]], [null, null, "sea"]); }
  assert.equal(raceFor({ ...e, callerId: FN }, model), null, "that it called something is no run of its own");
});

test("the track is empty until then", () => {
  const g = modelOf("racecourse", 0x7b93a4); let low = 0;
  // Nothing stands where the team runs, between the sand and its driver's head.
  for (let i = 0; i < g.position.length; i += 3) { const [x, y, z] = [g.position[i], g.position[i + 1], g.position[i + 2]]; if (y > 0.4 && y < 3 && x > -5 && x < 2 && Math.abs(z) > 1.7 && Math.abs(z) < 5) low++; }
  assert.equal(low, 0);
});

test("a call to an account's data goes to the account", () => {
  const A = "/subscriptions/s/resourceGroups/g/providers/Microsoft.Storage/storageAccounts/st", root = { cloud: "azure", id: "/subscriptions/s", type: "Microsoft.Resources/subscriptions", name: "s" };
  const m = buildModel(new Map([root, { cloud: "azure", id: A, type: "Microsoft.Storage/storageAccounts", name: "st", parentId: root.id }].map((r) => [r.id.toLowerCase(), r])));
  assert.equal(courierFor({ kind: "request", action: "call", cloud: "azure", method: "PUT", path: "/docs/a.txt", status: 201, resourceId: A }, m).to, A.toLowerCase());
});

test("a call while the team is out keeps it out, without a jump, and later starts a new race", () => {
  assert.equal(startOf(undefined, 5000), 5000); assert.equal(startOf(1000, 1000 + RACE_MS), 1000 + RACE_MS);
  for (const ran of [10, 1300, RACE_MS / 2, RACE_MS - 1]) {
    const since = 1000, now = since + ran, next = startOf(since, now), lap = RACE_MS / LAPS;
    assert.ok(next > now - lap && next <= now, "a whole race is still to come, less the lap it is in");
    assert.ok(Math.abs(((now - next) - (ran % lap))) < 1e-9, "as far round the course as it was");
  }
});
