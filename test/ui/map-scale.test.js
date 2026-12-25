// How many a resource is of, and how large: read from a field, never guessed.
import { test } from "node:test";
import assert from "node:assert/strict";
import { scaleOf, standing, MOST } from "../../internal/ui/static/map-scale.js";

const az = (type, body) => ({ cloud: "azure", type, body }), aws = (type, body) => ({ cloud: "aws", type, body }), gcp = (type, body) => ({ cloud: "gcp", type, body });
const count = (r) => scaleOf(r).count, size = (r) => scaleOf(r).size;

test("the number of copies comes from the field that says it", () => {
  for (const [r, n, field] of [
    [az("Microsoft.ContainerService/managedClusters/agentPools", { properties: { count: 3 } }), 3, "properties.count"],
    [az("Microsoft.Compute/virtualMachineScaleSets", { sku: { capacity: 4 } }), 4, "sku.capacity"],
    [az("Microsoft.Web/serverFarms", { sku: { capacity: 2 } }), 2, "sku.capacity"],
    [az("Nimbus.Kubernetes/deployments", { properties: { replicas: 5 } }), 5, "properties.replicas"],
    [az("Microsoft.App/containerApps", { properties: { template: { scale: { minReplicas: 2 } } } }), 2, "properties.template.scale.minReplicas"],
    [aws("AWS::EKS::Nodegroup", { scalingConfig: { desiredSize: 3 } }), 3, "scalingConfig.desiredSize"],
    [aws("Nimbus.Kubernetes/replicasets", { properties: { replicas: 2 } }), 2, "properties.replicas"],
    [gcp("container.googleapis.com/NodePool", { initialNodeCount: 2 }), 2, "initialNodeCount"],
    [gcp("run.googleapis.com/Service", { template: { scaling: { minInstanceCount: 3 } } }), 3, "template.scaling.minInstanceCount"],
  ]) { assert.equal(count(r), n, r.type); assert.equal(scaleOf(r).countField, field); }
});

test("a field that is missing, or no whole number, says nothing", () => {
  for (const v of [undefined, null, "three", -1, 2.5, NaN]) assert.equal(count(az("Nimbus.Kubernetes/deployments", { properties: { replicas: v } })), null, String(v));
  assert.equal(count(az("Microsoft.Storage/storageAccounts", { properties: { count: 7 } })), null, "a field of that name on another type is another thing");
  assert.deepEqual(scaleOf(az("Microsoft.Compute/virtualMachines", null)), { count: null, countField: "", size: null, sizeWord: "", sizeField: "" });
  assert.equal(count(gcp("container.googleapis.com/NodePool", { initialNodeCount: "3" })), 3, "Google writes some numbers as words");
});

test("the size comes from the documented name of a machine", () => {
  for (const [v, s] of [["Standard_B1s", 0], ["Standard_D2s_v5", 1], ["Standard_DS2_v2", 1], ["Standard_D8s_v5", 2], ["Standard_E64-16s_v3", 3], ["Standard_NC24ads_A100_v4", 3]]) assert.equal(size(az("Microsoft.Compute/virtualMachines", { properties: { hardwareProfile: { vmSize: v } } })), s, v);
  for (const [v, s] of [["t3.micro", 0], ["t3.medium", 1], ["m5.large", 1], ["m5.2xlarge", 2], ["m5.24xlarge", 3], ["m5.metal", 3]]) assert.equal(size(aws("AWS::EC2::Instance", { instanceType: v })), s, v);
  for (const [v, s] of [["zones/a/machineTypes/e2-micro", 0], ["e2-medium", 1], ["n2-standard-8", 2], ["n2-highmem-64", 3], ["e2-standard-2", 1]]) assert.equal(size(gcp("compute.googleapis.com/Instance", { machineType: v })), s, v);
  for (const v of ["", "huge", "Standard_X", "custom"]) { assert.equal(size(az("Microsoft.Compute/virtualMachines", { properties: { hardwareProfile: { vmSize: v } } })), null, v); assert.equal(size(aws("AWS::EC2::Instance", { instanceType: v })), null, v); }
  assert.equal(size(aws("AWS::Lambda::Function", { MemorySize: 3008 })), 1); assert.equal(size(aws("AWS::Lambda::Function", { MemorySize: 128 })), 0);
});

test("as many stand on the plot as there are, up to nine, and none on another", () => {
  assert.equal(standing(1).length, 1); assert.equal(standing(null).length, 1); assert.equal(standing(0).length, 1);
  for (let n = 2; n <= 40; n++) {
    const s = standing(n);
    assert.equal(s.length, Math.min(n, MOST));
    for (const a of s) {
      assert.ok(Math.abs(a.x) + 12.6 * a.k <= 12.7 && Math.abs(a.y) + 12.6 * a.k <= 12.7, `${n}: off the plot`);
      for (const b of s) if (a !== b) assert.ok(Math.max(Math.abs(a.x - b.x), Math.abs(a.y - b.y)) >= 2 * 9.6 * a.k, `${n}: on one another`);
    }
  }
});
