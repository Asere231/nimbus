# Handoff — AKS node pools and cluster-before-agents

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Two things had never been checked:

- **The AKS node-pool Provision hook.** It had never been examined. The
  2026-12-06 restart entry in `docs/ROADMAP.md` said "AKS node pools also
  have a Provision hook and were not looked at".
- **The cluster-before-agents suspicion.** It was recorded with the
  2026-12-06 interrupted-cluster fix: a cluster "interrupted before its
  agents started may read `Succeeded` with fewer nodes than asked (not
  measured)". If true, a client that trusts `Succeeded` (Terraform, az, a
  script) would carry on against a cluster with fewer nodes than it asked
  for.

The job was to measure first. It would close by measurement if both were
sound, and otherwise fix what Bryan approved.

## Measurement (before any edit)

**Setup:**

- azurerm 4.x through a copy of `examples/terraform/azure-aks` in a scratch
  directory.
- A `--persist` scratch server with its own `--home`, reusing the trusted
  CA.
- A watcher sampled three things about every half second: the cluster's
  provisioningState and pool counts (ARM GET), the agent containers
  (`docker ps --filter label=nimbus.role=agent`), and registered/Ready
  nodes (`docker exec <server> kubectl get nodes`).

The times below are seconds after the `terraform apply` started.

**Create, 3 nodes: honest.** All three nodes were Ready at +31.4 s,
Terraform finished at +31.8 s, and `Succeeded` was first read at +32.1 s.
The cluster's Provision (`internal/azure/aks.go`) calls `ScaleAgents` and
then `WaitForNodes`, which waits for the nodes to register.

**Scale 3 → 5: early.** Terraform finished at +3.8 s with 3 of 5 nodes
registered. All 5 were Ready at +6.3 s. The pool's Provision called
`ScaleAgents`, which starts containers, and returned without waiting for
the nodes.

**Scale 5 → 1: ghosts.** The four agent containers were removed, but
`kubectl get nodes` still listed five nodes. The four removed ones were
`NotReady` from about 40 s and still listed past two minutes. k3s never
deletes a Node whose kubelet simply went away.

**Second pool of 2 (`azurerm_kubernetes_cluster_node_pool`): early.**
Terraform said "Creation complete after 1s" with neither new node
registered. Both were Ready at +5.1 s.

**Restart with a settled cluster: consistent.** The cluster read pools 1+2,
3 Ready nodes and 2 agent containers, and the plan was clean. The stale
`NotReady` nodes from the earlier scale-down were still there.

**Restart mid-create: the suspicion is real.**

- A 3-node cluster was PUT through ARM with curl, and the server was sent a
  SIGTERM 0.5 s after the cluster's server container appeared and before
  any agent started.
- After the restart the cluster read `Succeeded` with **1 node of 3**, at
  +3 s and still at +30 s, with no agent container.
- The cause: `reattach` in `internal/azure/server.go` set `Succeeded`
  whenever `k3s.Reattach` reported the server's API ready, and never
  compared the nodes present with the nodes asked.

**Real Azure.** Microsoft's scale-cluster page
(`https://learn.microsoft.com/en-us/azure/aks/scale-cluster`, read
2026-12-11) says:

- On scale-in, nodes are "cordoned and drained".
- On scale-out, "AKS waits until nodes are marked Ready by the Kubernetes
  cluster before pods are scheduled on them".
- It does not state when the scale operation itself completes.

## What Bryan approved

1. **Restart.** An adopted cluster with fewer nodes than its pools ask for
   is `Failed` with `ProvisioningInterrupted`, not resumed. This matches
   his choice for a cluster interrupted before its container existed.
2. **Stale nodes, fixed in the shared k3s engine** rather than AKS-only,
   because the bug lives there. GKE and EKS scale-downs therefore change
   too. They are covered by the engine's unit test, with live proof on AKS
   only.
3. **Wait for nodes to register, not Ready**, as the create already does.

## What was built

**Fix 3: `internal/engines/k3s/scale.go` `ScaleAgents`, scale-down branch.**

- It reads the removed agent's hostname with `docker inspect`. The
  hostname is the node name; Docker's default is the first 12 characters
  of the container ID. Inspect is used because it answers for a stopped
  container too.
- It removes the container.
- It then runs `kubectl delete node <hostname> --ignore-not-found
  --wait=false` in the server container. This happens AFTER the container
  is removed, because a kubelet that is still running re-registers a Node
  deleted under it.
- `docker.Container` gained `Hostname`. The CLI reads it from
  `Config.Hostname`; the Fake sets it to the container's 12-character ID.
- Two existing tests (`TestAScaleReachesTheRegistry` in
  `internal/engines/k3s/registry_test.go` and
  `TestScalingAgentsAddsAndRemovesContainers` in
  `internal/azure/aks_test.go`) now set `f.ExecAny = true`, because their
  Fakes refused the new exec.

**Fix 2: the AKS node-pool Provision in `internal/azure/aks.go`** calls
`WaitForNodes(ctx, cl, want)` after `ScaleAgents`. This is correct after a
scale-down only because of fix 3; otherwise the ghosts would count as
registered.

**Fix 1: `reattach` in `internal/azure/server.go`.**

- For a ready adopted cluster, it compares `len(Agents)+1` (agents plus the
  server) with `desiredNodeCount`.
- If the cluster is short, `failShortCluster` (in `aks.go`) sets `Failed`
  and `error` `ProvisioningInterrupted` in one `store.Update`, with the
  message "Nimbus restarted and found 1 of 3 nodes for this cluster; a
  restart does not resume a creation or a scale. Delete the cluster and
  create it again (Nimbus's wording)."
- This applies to every adopted cluster, not only to one that was
  `Creating`. A scale that a restart interrupted leaves a `Succeeded`
  cluster short in the same way.

## Tests and teeth-checks

All injections were confirmed in the file with `grep -c` before running,
and all runs used `-count=1`.

**`internal/engines/k3s/scale_test.go`**

- `TestScalingDownDeletesTheRemovedAgentsNode`: the delete names the
  removed agent's hostname, comes after its `remove`, and deletes no other
  node.
- `TestScalingUpDeletesNoNode`.
- Teeth-check, skipping the delete: caught.
- Teeth-check, adding a delete before the remove: NOT caught at first,
  because the test took the last delete call, so a later legitimate delete
  hid the early one. The test was fixed to take the FIRST delete call, and
  then caught it.

**`internal/azure/aks_poolwait_test.go`**

- `fakeNodesAPI` is a TLS stand-in for `/readyz` and `/api/v1/nodes`, with
  a node count the test sets.
- `TestANodePoolIsNotSucceededUntilItsNodesJoin`: with 1 of 3 nodes
  registered the pool must not read `Succeeded` after 2.5 s, and it must
  reach `Succeeded` once 3 register.
- Teeth-check, removing the wait: caught.

**`internal/azure/aks_restart_nodes_test.go`**

- `TestARestartDoesNotCallAClusterWithMissingAgentsSucceeded` asks for 3
  nodes. With 0 agents it expects `Failed`, `ProvisioningInterrupted` and a
  message that says "1 of 3". With 2 agents, the control, it expects
  `Succeeded`.
- Teeth-check, disabling the comparison: caught.

**Full checks:** `gofmt -l .` (empty), `go vet ./...`, `go test ./...` (all
ok), and `go test ./internal/core/` before the docs commit. `go test -race`
was not run locally; CI's Linux leg runs it.

## Live proof after the fixes

Same method as the measurement, with a fresh scratch home and a rebuilt
binary:

- **Create, 3 nodes:** all 3 registered and Ready at +30.5 s, `Succeeded`
  at +31.3 s.
- **Scale 3 → 5:** Terraform said "Modifications complete after 5s" (it was
  2 s before the fix). 5 of 5 nodes were registered at +5.4 s, and
  Terraform finished at +6.5 s.
- **Scale 5 → 1:** `kubectl get nodes` went 5 → 2 → 1 by +3.0 s, and
  Terraform finished at +3.5 s. No ghosts.
- **Second pool of 2:** "Creation complete after 4s", with all 3 nodes
  registered by +5.0 s. The plan was clean.
- **Restart mid-create** (same method as before): `Failed` with the
  message "found 1 of 3 nodes", at +3 s and +30 s. The settled cluster
  beside it stayed `Succeeded`, with pools 1+2, 3 Ready nodes and a clean
  plan.
- Everything was destroyed afterwards, and no `aks` container was left.

## Commits (pushed to main)

- `6f829f1` k3s: a scale-down deletes the removed agent's Node
- `ee9b886` AKS: a node pool is Succeeded only once its nodes register
- `8359d2a` AKS: a restart does not call a cluster with missing agents
  Succeeded
- `241fab0` Docs: AKS node counts tell the truth. This commit:
  - adds a Shipped entry (Shipped goes from 88 to 89; Known limits stay at
    33, Intake at 1);
  - closes the "not measured" and "were not looked at" clauses in the two
    2026-12-06 restart entries;
  - adds a CHANGELOG entry and a CLAUDE.md fact.

CI on `241fab0` (run 48824036869): 29 jobs succeeded. `test
(macos-latest)` was `cancelled` with `steps=0`, which means no runner was
allocated; ROADMAP's "Reading CI" lists this as a known non-failure. Every
job that ran the code, including the Linux `-race` leg and Windows, passed.
This handoff's own commit triggers another run, and its result is in the
job's final report.

## Still open (recorded, not built)

- **Registered, not Ready.** Nimbus waits for nodes to register, where
  Microsoft says AKS waits for Ready before scheduling pods. At create,
  Ready arrived within the same half-second sample.
- **No cordon or drain on scale-in.** The Node is deleted, and Kubernetes
  garbage-collects the pods that were on it.
- **GKE and EKS scale-downs** use the same engine code. They are covered by
  the engine's unit test and were not measured live.
- **Stopped agent containers count as nodes.** The restart check counts
  adopted agent containers, so a stopped one still counts.
- **Old ghosts are not cleaned up.** Nodes left behind by scale-downs before
  this change stay.

## Do not redo

- Re-measuring the create timeline. It was honest before and after.
- Deleting the Node before removing its container. A running kubelet
  re-registers it.
- Counting registered nodes from the API to decide the restart state.
  Pre-change ghosts would inflate it; the check counts containers on
  purpose.

## The instruction for the next session

Measure before editing. Present one plan and wait for Bryan's approval
before building. Build test-first and teeth-check with `-count=1`,
confirming each injection is in effect. Prove with the real client. Run
`go test ./internal/core/` before committing docs. Commit per change, push
`main` only at the end, and read CI on the run whose headSha is the pushed
commit. Write a handoff, commit and push it, and print it in full.
