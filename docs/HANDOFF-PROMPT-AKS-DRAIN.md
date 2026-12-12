# Handoff — drain on scale-in (AKS, GKE, EKS)

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

When a node pool scaled in, the shared k3s engine
(`internal/engines/k3s/scale.go`, `ScaleAgents`) removed the last agent
container and deleted its Kubernetes Node, with no cordon and no drain.
Microsoft's scale-cluster page
(`https://learn.microsoft.com/en-us/azure/aks/scale-cluster`, read
2026-12-11) says that on scale-in nodes are "cordoned and drained". The
job was to drain first. The engine is shared, so AKS, GKE and EKS all get
the change.

## Measurement before any edit

Setup:

- azurerm 4.x through a copy of `examples/terraform/azure-aks` in a
  scratch directory.
- A scratch Nimbus with its own `--home`, reusing the trusted CA.
- Six `nginx:alpine` replicas (`kubectl create deployment web
  --replicas=6`), two per node.
- A watcher sampled nodes, the deployment's `readyReplicas` and each web
  pod's node and phase about every 0.7 s.

**The lie, pool scaled from 3 to 2.** Times are seconds from the start of
the watcher, which began about 1 s before `terraform apply`.

- Terraform's apply took 3.4 s.
- The node was gone at +4.1 s.
- The two pods bound to it read `Running`, and `readyReplicas` stayed
  6/6, until +60.4 s.
- Pod garbage collection then removed them. The deployment read 4/6 at
  +60.4 s and 6/6 at about +61.6 s.

That is 56 s of false readiness. The earlier small-leftovers job had
estimated about 40 s.

**Eviction in k3s v1.34.12**, measured with `kubectl drain` run inside the
server container:

- A PodDisruptionBudget (minAvailable 6 over six pods): the Eviction API
  answers `Error from server (TooManyRequests): Cannot evict pod as it
  would violate the pod's disruption budget.` `kubectl drain` retries
  every 5 s until `--timeout`, then exits 1 with "global timeout reached"
  and leaves the node cordoned.
- A pod with an emptyDir: drain refuses without
  `--delete-emptydir-data`. k3s's own `metrics-server` has one, so almost
  every node is refused.
- A pod no controller owns: drain refuses without `--force`. With it, the
  pod is deleted and nothing recreates it.
- A DaemonSet pod: drain refuses without `--ignore-daemonsets`. With it,
  the pod stays on the node.
- Mirror pods: k3s runs none.
- With no budget, three pods were evicted and drain finished in 2 s, with
  the deployment back to 6/6.

**What the clouds document** (all read 2026-12-11):

- AKS scale-cluster: scale-in nodes are "cordoned and drained". It gives
  no timeout and says nothing of a blocking budget for scale-in.
- AKS `upgrade-aks-node-pools-rolling`, for upgrades only: the drain
  timeout defaults to 30 minutes (5 minutes to 24 hours), and when it
  elapses "the upgrade operation stops". The troubleshooting page
  `error-code-poddrainfailure` calls this `UpgradeFailed`.
- GKE `resizing-a-cluster`: on a decrease, "PodDisruptionBudget and
  terminationGracePeriodSeconds are both respected for up to one hour".
- EKS `managed-node-groups`: "Pod disruption budgets aren't respected
  when terminating a node with AZRebalance or reducing the desired node
  count", and after 15 minutes "the node is terminated regardless".

Neighbours, read in the code: scale-up, cluster delete (which stops the
containers and never drains) and restart reattach do not touch the
scale-in path. An EKS node-group delete scales to 1, so it now drains,
which is what EKS documents for terminations. GKE holds its node-pool
mutex for the whole scale, so a drain lengthens that hold.

## Decisions (Bryan, 2026-12-11)

- **Timeout: 60 s, then remove the node anyway.** No cloud's window fits:
  Azure's cluster timeout is 5 minutes, so a 30-minute drain would outlive
  the operation waiting on it. GKE and EKS both remove the node after
  their window. AKS failing the operation is its upgrade behaviour, not
  sourced for scale-in, and it would leave a cordoned node and a Failed
  pool behind.
- **PodDisruptionBudgets respected on all three clouds.** One behaviour in
  the shared engine. This is a recorded divergence on EKS.
- **DaemonSet pods ignored and bare pods deleted**, with emptyDir data
  deleted too: without these flags drain refuses nearly every node.
- **Drain finishes when the evicted pods are gone**, not when their
  replacements are Ready. No cloud sources a wait for that, and a
  `readyReplicas` that drops while replacements start is the truth.
- **The pool stays `Creating` while it drains.** Terraform already waits
  for it, and what real AKS reports during a scale is unsourced.
- **Added mid-job, after the live PDB control:** force-delete the pods
  still on the node after the timeout and before removing it. See below.

## What was built (commits on main)

- **`88ff72d` k3s: drain a node before a scale-in removes it.**
  - New `internal/engines/k3s/drain.go`.
    - `drainArgs` runs `kubectl drain <node> --ignore-daemonsets
      --delete-emptydir-data --force --timeout=<T>` in the server
      container. It is wrapped in `sh -c 'set -o pipefail; ... 2>&1
      >/dev/null | { grep -v '^Warning: ignoring DaemonSet-managed Pods'
      >&2; true; }'`, because the docker client
      (`internal/engines/docker/docker.go`, `run`) reports only the first
      line of a failed command's stderr. With a DaemonSet on the node that
      first line was drain's warning, and the 429 was lost from the
      record. The wrapper was measured to keep drain's exit status: 1
      when blocked, 0 when not.
    - `drainNode` runs it with an exec deadline 30 s past kubectl's own.
      On failure it force-deletes the pods still on the node
      (`forceDeleteCommand`: `kubectl delete pods --all-namespaces
      --field-selector spec.nodeName=<node> --force --grace-period=0
      --wait=false`). It then logs and publishes a 504 event on the bus
      (`Path: "kubectl drain <node>"`). The event says the node was
      removed anyway with its budgets overridden, and names both the
      drain error and the pods deleted.
    - `sweepPods` runs the same force-delete after the Node object is
      deleted. Its failures are logged and not returned.
  - `scale.go`: a RUNNING agent is drained before its container is
    removed. A stopped agent is not drained, since no kubelet would
    confirm a termination and every such scale would wait out the
    timeout. After the node delete comes `sweepPods`. The ghost cleanup,
    the agent bookkeeping and the scale-up branch are unchanged.
  - `engine.go`: `Config.DrainTimeout`, defaulting to
    `DefaultDrainTimeout` (60 s), with the sourced cloud windows in its
    comment.
  - `internal/core/store.go`: `Store.Publish`, so an engine holding the
    store can report on the bus.
  - `internal/engines/docker/fake.go`: `Fake.ExecErr`, a per-command
    error for a command that ran and failed.
  - Tests in `internal/engines/k3s/drain_test.go`:
    - `TestScalingDownDrainsTheNodeBeforeRemovingIt`: the drain comes
      before the container's removal, nothing else is drained, nothing
      is force-deleted before the node delete when the drain finished,
      and the sweep comes after the node delete.
    - `TestTheDrainCarriesItsFlagsAndTheConfiguredTimeout`: every flag,
      pipefail, the warning filter, no `--disable-eviction`, and the
      configured timeout reaching the call.
    - `TestADrainThatDoesNotFinishStillRemovesTheNodeAndSaysSo`: the scale
      succeeds, the leftover pods are force-deleted before the container
      goes, the node is deleted, and the event carries the node, "removed
      anyway", the drain error and the pod names, with status ≥ 400.
    - `TestTheForceDeleteTakesEveryPodOnTheNodeAndNoOther`.
    - `TestAStoppedAgentIsRemovedWithoutADrain`.
    - `TestScalingUpDeletesNoNode` in `scale_test.go` now also asserts
      that no drain runs.
  - Teeth-checks: 22 injections across `scale.go`, `drain.go` and
    `engine.go`, each confirmed in effect (the pattern occurred exactly
    once before replacement) and run with `-count=1 -vet=off`. All were
    caught.
    - One early run was a build failure (an unused variable). It was
      redone with the variable kept in use, and was then caught by the
      stopped-agent test.
    - After the code changed, the `--disable-eviction` injection's
      pattern no longer matched. It was redone against the new text and
      caught.

- **`4d6e60c` Docs.**
  - `docs/ROADMAP.md`: the Intake entry became a Shipped entry. The
    AKS node-pool entry's note about the missing drain was updated.
    Counts are now 101 Shipped, 32 Known limits, 4 Intake, and
    `go test ./internal/core/` passed before the commit.
  - `CLAUDE.md`: a protocol fact.
  - `docs/CHANGELOG.md`: an Unreleased entry.

## How it was proven

Live on AKS, a fresh scratch server for each build, the same six-pod
workload:

- **Scale 3→2, no budget (first build).** Cordon by +5.9 s, pods evicted,
  `readyReplicas` 4/6 then 6/6 at +7.2 s with all six pods on live nodes,
  node gone at +7.9 s. Terraform's apply took 7.2 s and waited for it.
- **PDB-blocked control (first build).** This is what found the gap.
  The drain timed out at about 61 s and the node was removed. Then the
  two blocked pods read `Running` on the gone node, with 6/6, for the
  rest of the 120 s watch — the original lie behind a budget. The
  force-delete was added with Bryan's approval.
- **Second build.** The force-deleted DaemonSet pod was recreated on the
  still-existing node and left `ContainerCreating` on the deleted one, at
  least 39 s later. The logged reason was the DaemonSet warning rather
  than the 429. That led to the sweep after the node delete and to the
  `sh` wrapper.
- **Final build, PDB (minAvailable 6) plus a DaemonSet.**
  - The apply took 64 s.
  - The blocked web pods went at +63.1 s, and the node went at +63.8 s.
  - `readyReplicas` read 4/6, then 5/6, then 6/6 by +65.1 s. No web pod
    read `Running` on the gone node at any sample, and no pod at all was
    bound to it 3 s after the apply.
  - The server log read: "draining node 48727c039fff did not finish
    within 1m0s, so it was removed anyway, its PodDisruptionBudgets
    overridden: ... error when evicting pods/"web-…" -n "default" (will
    retry after 5s): Cannot evict pod as it would violate the pod's
    disruption budget.; force-deleted what was left on it: pod
    "ds-22kj6" force deleted ...; pod "web-…" force deleted ..."
  - With the first build, the 504 event was read from `/api/events`.
- **Final build, no budget, DaemonSet present, 3→2.** Cordon at +2.7 s,
  `readyReplicas` 4/6 then 5/6 at +3.4 s, and 6/6 at +4.1 s with the node
  gone. No pod was bound to the dead node afterwards, and `terraform plan
  -detailed-exitcode` exited 0.
- **Controls:**
  - Scale-up 2→3 took about 5 s with no drain, on both builds.
  - A hand-made ghost Node (`ghost0001`, then `ghost0002`) was removed by
    the next scale.
  - `terraform destroy` left no Nimbus container, on every build.
- **Full checks before the push:** `gofmt -l .` clean, `go vet ./...` ok,
  `go test ./...` all ok, and `node --test 'test/ui/*.test.js'` 122 pass
  and 0 fail.
- **CI** on the pushed docs commit `4d6e60c`: see the end of this file.

## What it leaves out (recorded in ROADMAP's Shipped entry)

- EKS documents that reducing the desired count does NOT respect budgets.
  Nimbus respects them on all three clouds.
- The 60 s is fixed. AKS has a per-pool
  `upgradeSettings.drainTimeoutInMinutes`, documented for upgrades, which
  Nimbus does not read.
- A bare pod is lost, not refused.
- The pool reads `Creating` while it drains. Real AKS's scale state is
  unsourced.
- GKE and EKS are covered by the engine's unit tests and were not run
  live.
- A Nimbus restart in the middle of a drain is not measured. It would
  leave the node cordoned with its container.

## What remains

Nothing in this job. The other Intake items stay untouched:
code-runtime web apps, listing Compute operations, Container Apps jobs,
and the rest. Expired credentials, certificate backup, the unaudited IAM
pages and `docs/SHORTCOMINGS.md` are separate jobs. Do not build them
without Bryan.

## Instruction for the next session

Read `CLAUDE.md` first. Fetch `origin`, and pull with `--ff-only` only
when local `main` is behind; stop if local has commits `origin` lacks.
Measure before editing, present one plan, and wait for Bryan's approval.
Test first and teeth-check with `-count=1`, confirming each injection is
in effect. Prove with the real client and a control. Run
`go test ./internal/core/` before committing docs. Push `main` only at the
end, and read CI on the run whose `headSha` is the commit you pushed
(`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`). Known
non-failures are in ROADMAP's `## Reading CI`. Write only what was
measured.

## CI

CI run 48910558194, `headSha` `4d6e60c` (the docs commit, on top of the fix
`88ff72d`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
