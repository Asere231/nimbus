# Handoff — work cut short is finished by the next start

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

With `--persist`, the containers Nimbus starts outlive it. The two jobs
before this one fixed cluster deletes that a stop had cut short (GKE, then
AKS and EKS) and recorded three things they did not fix: two EKS node group
faults, and a container registry whose delete left its container behind.
This job audited every type that runs something, for every operation on it,
and fixed what the audit found.

## How it was measured

One harness, driven over the HTTP APIs, against a scratch home on spare
ports with real Docker. A cell is one operation, sent to a Nimbus that was
then killed (`kill -9` at 0.05, 0.1, 0.2 and 0.6 s after the request was
sent) or stopped normally (SIGTERM at 0.1 and 0.6 s), and started again. The
harness then read the resource's state, every container, the version each
container runs, the cluster's nodes as Kubernetes lists them, and whether a
function answers. Without `--persist` the same was done for SIGTERM at 0.1
and 0.6 s and `kill -9` at 0.2 s.

The types: container registry, Container App (with a sidecar), function app,
container web app, Azure VM, AKS cluster and its node pools; EC2 instance,
Lambda (and a Lambda with a published version), EKS cluster and its node
groups; GCE instance, Cloud Run service (with a sidecar), Cloud Function,
GKE cluster and its node pools.

Images were stand-ins where the real one needs a network or minutes: the
Cloud Function runs used a small stand-in `functions_framework`. The function
app ran Microsoft's real host image.

## The matrix, with `--persist`

"Before" is commit `f2ab79b`. "After" is the same cells on the new code; all
six kill points read the same unless it says otherwise.

| Type, operation | Before | After |
|---|---|---|
| Registry create | Failed, or recovered, by timing | Succeeded, running |
| Registry delete | 404 with an exited container left (0.05 s, SIGTERM 0.1 s) | 404, nothing left |
| Registry update | clean | clean |
| Container App create | Failed or recovered | Succeeded, app and sidecar running |
| Container App delete | 404 with app and sidecar left (0.05, 0.1, SIGTERM 0.1) | 404, nothing left |
| Container App update | Succeeded with the OLD version (up to 0.2 s; at 0.2 s the sidecar was gone too); Failed with nothing running at 0.6 s | Succeeded, new version |
| Container App scale 1 to 3 | Succeeded with 1; Failed at 0.6 s | Succeeded, 3 apps and 3 sidecars |
| Function app create | Failed; its image left at SIGTERM 0.6 s | Succeeded, running |
| Function app delete | record gone, image left (0.05 to 0.2 s, unanswered) | 404, no container, no image |
| Function app settings update | Succeeded with the OLD settings (up to 0.2 s); Failed at 0.6 s | Succeeded, new settings |
| Function app zip deploy, never answered | at 0.6 s Succeeded with no container | Succeeded, running the app as it was |
| Web app create | Failed or recovered | Succeeded, running |
| Web app delete | 404 with its container left (0.05 s) | 404, nothing left |
| Web app image update, app settings, restart | OLD version serving, or Failed | Succeeded, new version |
| Web app stop | clean at every point measured | Stopped, nothing running (see F15) |
| Web app start | not measured | Succeeded, running |
| Azure VM create | Failed or recovered | Succeeded, running |
| Azure VM delete | clean | clean |
| Azure VM update | Failed or recovered | Succeeded, running |
| AKS create | Failed, its server container up from 0.2 s | Succeeded, 2 of 2 nodes |
| AKS delete | clean | clean |
| AKS pool up, pool down | pool stuck `Creating`; wrong node count at some points | Succeeded, right count |
| AKS pool add | the same | Succeeded, right count |
| AKS pool delete | not measured; a whole one removed no node | pool gone, its nodes gone |
| EC2 launch | `stopped`, or recovered | `running` |
| EC2 terminate | clean, but the record stayed `terminated` for ever | `terminated`, and gone two minutes later |
| EC2 stop, start | clean | clean |
| EC2 reboot | `running` with its container EXITED, at every point | `running`, running |
| Lambda create | Failed or recovered | Active, answers |
| Lambda delete, with and without a version | `Active` with no container (0.05 to 0.2 s, unanswered) | 404, nothing left |
| Lambda configuration update | `Active` with no container | Active, new environment, answers |
| Lambda code update | Failed or recovered | Active, the NEW code answers |
| Lambda version, first invoke | clean | clean |
| EKS create | stuck `CREATING` (0.05, 0.1, SIGTERM 0.1) | ACTIVE |
| EKS delete | clean | clean |
| EKS node group create | stuck `CREATING`, at every point | ACTIVE, right node count |
| EKS node group delete | clean | clean |
| GCE create | `TERMINATED` or recovered | RUNNING |
| GCE delete | `RUNNING` with no container (0.05, 0.1, unanswered) | 404, nothing left |
| GCE stop, start, reset | clean | clean |
| Cloud Run create | FAILED or recovered | SUCCEEDED, service and sidecar running |
| Cloud Run delete | `SUCCEEDED` with none or half of its containers (all `kill -9` points) | 404, nothing left |
| Cloud Run update | FAILED (up to 0.2 s); recovered at 0.6 s | SUCCEEDED, new revision serving; the old revision's container is also up, as after ANY update (see "What remains") |
| Cloud Function create | FAILED | ACTIVE, answers 200 |
| Cloud Function delete | `ACTIVE` with no container (0.05 to 0.2 s) | 404, no container, no image |
| Cloud Function update | `ACTIVE` with the OLD version (up to 0.2 s), or with no container (0.6 s) | ACTIVE, new version, answers 200 |
| GKE create | stuck `PROVISIONING` (up to 0.2 s, SIGTERM 0.1); at 0.6 s RUNNING with 1 of 2 nodes | RUNNING, 2 of 2 |
| GKE delete | clean | clean |
| GKE pool up, pool down | RUNNING with the wrong node count at some points | RUNNING, right count |
| GKE pool add | clean | clean |
| GKE pool delete | not measured; a whole one was right | pool gone, its nodes gone |

Every cell of "After" was run. No cell was split out. They were not all run
on the last build: F15 and F16 were found and fixed during the rerun. After
F15 the web app's stop, start, update and settings cells were run again;
after F16 only the no-pause restarts under "The faults" were.

## The matrix, without `--persist`

A normal stop leaves nothing, for every type and operation. Before, three
cells did not: a registry create, a registry delete and a Container App
delete, each stopped at 0.1 s.

`kill -9` leaves containers on every cloud, before and after. Nothing is
saved to find them by, so this cannot be fixed. It includes the cell that
had not been measured, `kill -9` during an AKS pool add: the server and the
agents are left.

## Beyond the matrix

| Case | Before | After |
|---|---|---|
| Resource group delete, `kill -9` at 0.05, 0.1, 0.3 s | apps, sidecars, registry and web app left | all gone |
| Create right after the server starts (0, 0.2, 1, 3 s) | read Failed for a moment, then recovered, on all but EKS and GKE | straight to its final state, 13 types, with and without `--persist` |
| Delete 0.05, 0.2, 0.4 s into a create | a container left on registry, Container App, web app, Lambda, Cloud Run | nothing left, 13 types, function app included |
| An app that never answers, then a restart | read Succeeded (Container App, web app, Cloud Run, Lambda image) | still not ready |
| Docker down at the restart | a running registry, VM, Cloud Run service and EC2 instance marked Failed or stopped | nothing settled; finished when Docker answered, 12 cases |
| EKS node groups of 2 and 3 | 3 nodes; deleting the first left 1, the other still ACTIVE | 5 nodes; deleting the first leaves 3 |
| EKS node groups of 3 and 2 created together | the second CREATE_FAILED | both ACTIVE, 5 nodes |
| AKS pool of 2 added, then deleted | its nodes stayed | 4 nodes, then 2 |
| Restart, then scale 4 to 2 to 4 (AKS, GKE) | failed: the name of agent 3 was taken | right both times |
| GKE pool status after a resize | stayed PROVISIONING | RUNNING |

## The faults and what fixed them

1. **F1** EKS node group create stuck after a restart.
2. **F2** EKS node groups shared nodes; an AKS pool delete removed none.
3. **F3** Azure deletes dropped the record before the container.
4. **F4** An accepted update was lost and the old version read Succeeded.
5. **F5** Clusters and pools stuck, or short of nodes.
6. **F6** A rebooted EC2 instance left exited; a terminated one kept for ever.
7. **F7** A delete cut short before its answer left a resource reading
   healthy with nothing running.
8. **F8** A normal stop did not wait for a registry or app in flight.
9. **F9** A create in the first moment after a start was read as something
   the restart had interrupted. **Likely, not proven,** to be the cause of
   the odd Failed create in the job before this one.
10. **F10** A delete during a create left a container.
11. **F11** Docker down at a restart was read as "no container".
12. **F12** An agent's name was its position, and clashed after a restart.
13. **F13** An app that never answered read Succeeded after a restart.
14. **F14** A GKE pool stayed PROVISIONING after a resize.

Three more turned up in the rerun, all in this family, and were fixed here:

15. **F15** A container web app's stop, killed at 0.05 s, read Stopped with
    its container running after the restart. The stop is saved first, and
    the restart adopted the container. It did not show in the first audit.
    Found by reading beside it: a web app's start, and a change of its
    configuration, were saved in one write and marked unfinished in a
    second, so a kill between the two would have lost them. That window was
    closed and is pinned by a test; it was not hit live.
16. **F16** A create cut short could fail on its own container's name. A
    killed Nimbus's `docker run` goes on, and Docker holds the name before
    there is a container to remove, so three quick tries were over too soon
    on a busy machine: one GCE instance came back TERMINATED. It waits up to
    30 s now. After: 120 of 120 restarts with no pause after the kill, over
    nine types, six at a time.
17. The test stand-in for Docker could hold a port after its container had
    stopped, which failed one registry test now and then. Not a product
    fault. 160 of 160 after.

**The rule now**, on every type that runs something. A delete is marked and
saved, then what runs is removed, then the record goes, then the answer is
sent, or after 20 s a 202 with a running operation, on Azure. A create or a
change is recorded as unfinished before it starts. A restart takes a picture
of what it found before it serves the first request, waits for Docker if it
has to, finishes the marked deletes, and carries out the unfinished work
again from the saved record.

**This replaces the rule of 2026-12-06**, by which a create cut short became
`Failed` and the client had to delete and create again. Bryan's decision,
2026-12-12. The reasons: the cloud had accepted the work and its client was
still waiting for it; `Failed` was also written over creates whose container
came up a moment later; and a container that is up says nothing about which
version it is or whether it answers, so updates had to be finished anyway.

## Where the code is

- `internal/core/store.go`: `MarkDeleting`, `Wanted`, `OwnedNow`.
- `internal/engines/inflight`: starts in flight, which a delete calls off
  and a stop waits for.
- `internal/engines/docker/docker.go`: `Run` and the name wait.
- `internal/engines/k3s/scale.go`: `Scale`, one at a time per cluster.
- `internal/azure`, `internal/aws`, `internal/gcp`: `restart_interrupted.go`
  in each, and `adopt` in each `server.go`.

Three commits: deletes, finishing work, node counts.

## How it was checked

- Test-first. Each fix was then broken on a copy of the tree, the break
  confirmed to be in effect, and a test seen to fail with `-count=1`. One
  break was caught by nothing: a guard in the AKS pool delete. The guard did
  nothing, so it was removed.
- `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the
  three clouds, the engines and the core, and `node --test`: clean.
- Terraform, each applied, Nimbus restarted with `--persist`, planned with
  no diff, and destroyed with nothing left: aws-basic,
  aws-instance, aws-eks, aws-serverless, azure-basic, azure-containerapp,
  azure-vm, azure-aks, azure-keyvault, azure-functions, azure-app,
  gcp-basic, gcp-instance, gcp-gke, gcp-run-pubsub, gcp-functions.
  Destroying aws-eks took 44 to 111 s, on the old code as on the new: the
  cluster is gone in under a second, and the rest is the provider waiting
  before it deletes the cluster and reading a 404 three times, ten seconds
  apart. The count of what was left read one container after azure-keyvault
  and after gcp-basic, which start none. Another harness was running beside
  them, and a sidecar's name does not say which harness made it, so that is
  the likely owner; it was not looked up at the time. Docker held no
  container when all the runs had ended.
- CI on `d29746d`, the push that carried the code: all 30 jobs passed,
  Linux, macOS and Windows included.

## What remains

Nothing from this job. Stated limits:

- `kill -9` without `--persist` leaves containers.
- Containers an OLDER Nimbus stranded are not found by a new one: nothing
  tells them from another Nimbus's. Remove them by hand, with Nimbus
  stopped or after checking that none is in use. This lists them:

  ```bash
  docker ps -a --filter label=nimbus.resource-id --format '{{.Names}}  {{.Status}}'
  ```

  and `docker rm -f -v NAME` removes one.
- An ARM deployment cut short stays `Failed` with `DeploymentInterrupted`,
  though every resource it had sent is finished. Deploying again completes
  it.
- A zip deploy killed before it was answered, while the archive was being
  unpacked, is the client's to send again.
- Which node goes when a pool shrinks is not tied to the pool.
- A cluster whose agents were removed outside Nimbus still reads Failed.

Recorded in `docs/ROADMAP.md` under Intake and not built:

- **A Cloud Run redeploy leaves the old revision's container running.** New,
  found here. It happens with nothing interrupted, and on the commit before
  this job, so it is not this family: one container and one sidecar before
  an update, two of each after. The new revision serves. Deleting the
  service removes them all.
- `gcloud compute instances stop` returns while the instance still reads
  STOPPING. Measured, and not this family.
- The other Intake items are unchanged.

## A note on disk

An audit like this fills a disk with anonymous Docker volumes: 695 of them,
20.9 GB, stopped Docker in the middle of the rerun, because the harness
removed containers without `-v`. Nimbus itself removes a container's volumes
with it. The cells that ran while the disk was full were thrown away and run
again. After a heavy session:

```bash
docker volume prune -f
```

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind. Measure
before editing, show the plan and wait. Test first, and break each fix on a
small copy of the tree with `-count=1`, confirming the break is in effect.
Write only what was measured. Run `go test ./internal/core/` before
committing docs. After the push, read CI for the run whose `headSha` is the
pushed commit, docs-only commits included; `test (macos-latest)` cancelled
with no steps is a queue flake and not a failure. Write to Bryan in very few
words; documents, comments and commits are normal prose.
