# Handoff — three GCP faults

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Three faults in the GCP emulation had been found by earlier jobs, recorded
in `docs/ROADMAP.md` under Intake, and left alone. This job measured them
with the real clients, read what Google documents, showed Bryan a plan,
waited for approval, and fixed them.

| | Commit |
|---|---|
| Compute: an instance's operation is done when the instance is | `a1f4054` |
| Pub/Sub: a subscription outlives its topic | `b704d7c` |
| Cloud Run: a new revision takes over once it answers | `87752b3` |
| Docs | `81fd242` |

Clients used: gcloud 592.0.0, Terraform with the google provider 6.x, and
curl for Cloud Run's v2 API, because `gcloud run deploy` is not emulated.
Everything ran on a Mac with Docker Desktop, on a scratch home and spare
ports.

## 1. An instance's operation

**Before.** It was recorded as "`instances stop` returns while the instance
reads STOPPING". It was wider than that:

| Call | What the client was told |
|---|---|
| `gcloud compute instances stop` | done, at STOPPING with the container up |
| `create` | done, at PROVISIONING |
| `reset` | done, at STAGING |
| `create` with an image that does not exist | exit 0, no container |
| Terraform `desired_status = "TERMINATED"` | state saved as RUNNING, next plan not clean |

**Cause.** `newPendingOperation` stored the operation and then set it to
RUNNING. The registry keeps a copy, so the answer said RUNNING and every
poll said DONE.

**What the clients wait for.** In every run both waited for the operation
and neither for the instance's state: gcloud with `POST .../wait`, the
provider with a GET about every 10 s.

**What real Compute does.** Google's instance lifecycle page: when an
instance enters TERMINATED, Compute Engine completes the stop operation.

**Now.** The operation is stored RUNNING and finished when the instance
reads TERMINATED or RUNNING. A boot that fails puts its error on the
operation. A delete ends the operations waiting for that instance.

**One thing the plan did not say.** With the error on the operation,
Terraform drops the failed instance from its state, and the record Nimbus
kept then answered 409 to the next apply and blocked the destroy of its
subnetwork. So a create that fails now leaves no instance. A create that a
restart finishes and that fails still keeps its record as TERMINATED,
because no client is waiting for that operation.

## 2. A topic's subscriptions

**Before.** `gcloud pubsub topics delete t1` answered success and the
subscription was then NOT_FOUND, its messages gone.

**What Google says** (the `projects.topics.delete` reference and the
delete-topic guide, read 2026-12-12). Subscriptions are not deleted; their
`topic` reads `_deleted-topic_`; the backlog stays available; a topic created
again under the name is a new one that does not get them back.

**Now.** The same. In the store and the graph the subscription moves from
its topic to the project, in the one step that removes the topic
(`core.Store.DeleteKeeping`). `detached` is a different state and is not
touched.

## 3. A Cloud Run deploy

**Before.** Recorded as the old revision's container left running: one more
container and sidecar per deploy. Measuring it found two more faults:

- an update answered 503 for about 0.6 s, because the traffic moved before
  the new container was up;
- a failed update answered 503 for good, beside an old container that was
  still running.

Deleting a revision that was serving also left its container behind, and the
service's own delete did not find it.

**What Google says** (read 2026-12-12). A revision with no traffic is scaled
in to its minimum, zero by default (container contract). When an update
fails, `trafficStatuses`, `observedGeneration` and `latestReadyRevision` keep
the state of the last serving revision (v2 service reference). A revision
cannot be deleted if it can receive traffic, or is the only or the latest
one (managing revisions).

**Now.**

- The old revision serves until the new one answers. Then requests move.
  Then the old containers go.
- If the new one fails, the old one goes on serving and what the deploy
  started is removed. The error carries the removed container's last lines.
- A first deploy that fails keeps its container, for `docker logs`.
- A revision with any share of the traffic keeps its container, and is not
  restarted by a deploy that does not need to.
- The three fields above say what is serving, and the proxy routes by them.
- A restart finishes a takeover that was cut short. The service reads
  `reconciling` until the old containers are gone, so the existing restart
  rule covers it.
- A revision that can receive traffic, or is the latest, is refused a
  delete.

**Nimbus's choices, not Google's:**

- The old container goes at once. Cloud Run may keep it up to 15 minutes
  and lets a request in progress finish. Here that request is cut: a 6 s
  request answered 502 when a deploy took over during it.
- The revision-delete refusal is a 400. Google's page gives no status.

## Where the code is

- [operations.go](../internal/gcp/operations.go) and
  [instance.go](../internal/gcp/instance.go): the operation, its error, the
  failed create.
- [pubsub.go](../internal/gcp/pubsub.go) (`releaseSubscription`) and
  [store.go](../internal/core/store.go) (`DeleteKeeping`).
- [run_takeover.go](../internal/gcp/run_takeover.go): the whole takeover.
  [run_proxy.go](../internal/gcp/run_proxy.go) routes by what serves, and
  [run_revision.go](../internal/gcp/run_revision.go) has the refusal.

## How it was checked

**Tests.** Each fix has its own file: `instance_operation_test.go`,
`pubsub_topicdelete_test.go`, `run_takeover_test.go` and
`store_keeping_test.go`. Each fix was then broken on a copy of the tree, 37
ways, with `-count=1` and a check that the break was in the file when the
test ran. All 37 are caught. Two were not at first, and the tests were made
stricter for them; a third did not compile and was written again.

**Live, after the fix.**

| What | Result |
|---|---|
| gcloud create, stop, start, reset | return at RUNNING, TERMINATED, RUNNING, RUNNING |
| gcloud and Terraform create with a bad image | exit 1 with the reason, no instance left, the next apply works |
| Terraform stop and start | state TERMINATED and RUNNING, plan clean after each |
| `kill -9` during a gcloud stop | gcloud exits 1; the instance reads TERMINATED after the restart |
| Topic deleted, made again, Nimbus restarted | the old message is pulled, the new one is not |
| 25 requests through a Cloud Run update | all 200 |
| A failed Cloud Run update, curl and Terraform | still 200, old containers only, the next deploy works |
| Three Terraform deploys in a row | one container and one sidecar after each, plan clean |
| A 50/50 split | two containers |
| `kill -9` at 0.02, 0.2, 0.35, 0.5, 0.6, 0.7, 0.8 and 1.0 s into an update | each restart ends with the new revision serving and its two containers alone |
| A normal `--persist` restart | same containers, plan clean |
| Every delete and destroy | nothing left |

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the visualizer's tests,
and the GCP package eight times under `-race`.

**CI.** Run 49024126028, on `81fd242` (all the code and the docs): 30 of 30
jobs passed, Linux, macOS and Windows included. One job, azure-keyvault,
needed a second try: GitHub could not download its own `setup-go` action,
so none of this repository's code had run.

**A flaky test fixed on the way.** `TestARestartFinishesWhatWasAccepted`,
from the job before this one, failed once in three runs under `-race`: it
gave a container 50 ms to answer, and the readiness probe's second try comes
after 250 ms. It has 2 s now.

## What remains

Nothing from this job. Stated limits:

- Operations do not survive a restart, so a client waiting through one gets
  a 404. The work itself finishes. Bryan accepted this.
- Not built, as agreed: minimum instances, tag URLs, the 15-minute idle
  wait.
- A revision's own `Ready` condition says SUCCEEDED even when its container
  failed. The service and the operation say FAILED.
- A Cloud Run update that changes only the traffic still makes a new
  revision record. It gets no container unless it has a share.
- `topics.detachSubscription` is not emulated.

`docs/ROADMAP.md` now counts 109 Shipped, 32 Known limits and 3 Intake. The
three Intake entries are Container Apps jobs, code-runtime web apps, and the
list of residual gaps. None was touched. Build one only when Bryan asks.

Do not redo anything in the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md), nor what the later
handoffs finished. `docs/SHORTCOMINGS.md` is Bryan's to ask for.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind; never
merge, never force, never over a dirty tree. Measure before editing, show
the plan and wait for approval. Test first, and break each fix on a small
copy of the tree (`internal`, `cmd`, `docs`, `go.mod`, `README.md`) with
`-count=1`, confirming the break is in effect. Write only what was measured.
Remove containers with `-v`, and run `docker volume prune -f` at the end.
Run `go test ./internal/core/` before committing docs. After the push, read
CI for the run whose `headSha` is the pushed commit, docs-only commits
included; `test (macos-latest)` cancelled with no steps is a queue flake and
not a failure. Speak to Bryan like a caveman, in as few words as possible;
documents, comments and commits are normal prose.
