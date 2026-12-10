# Handoff — GCP settle-on-restart

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it cost, and what is still open is here.

## What the job was

One item, recorded as the 35th Known limit by the restart-gaps job
(2026-12-10) and NOT fixed there:

> **GCP settles nothing a restart interrupted.** `internal/gcp/server.go`'s
> reattach adopts every engine's containers and settles no resource, so an
> instance, a Cloud Run service or a Cloud Function whose creation a
> `--persist` restart interrupted keeps whatever transient state it had,
> for ever.

It was read from the code while measuring the AWS half, not measured
against gcloud, which is why it was recorded rather than fixed. The rule
itself was already settled twice — Azure 2026-12-06
(`settleAdopted`/`failInterrupted`), AWS 2026-12-10
(`internal/aws/restart_interrupted.go`) — so the work was a third
application rather than a decision:

- a container that is **running**: the work finished;
- a container that is **stopped or restarting**: it failed;
- **no container at all**: it was interrupted before one was made.

A restarting container counts as NOT up, because Docker reports one as
`Running` true with `Status` `"restarting"`.

All three kinds are now settled, measured, teeth-checked and pushed.
**Nothing from this job is outstanding.**

## The measurement, and what it corrected

Measured 2026-12-10 with gcloud 592.0.0 and Docker Desktop 4.98.0
(engine 29.9.2) against `--persist` scratch servers.

**The three kinds are three different shapes**, which the Known limit's
single sentence did not capture.

### A GCE instance — stuck in a transient state

Transient state is `status: "PROVISIONING"`, written by `fillInstance`;
`bootInstance` moves it to RUNNING or TERMINATED in a goroutine. Pinned to
a non-local image and SIGTERMed during the pull, so no container was ever
made:

```
gcloud compute instances describe vm2 --zone us-central1-a --format="value(status)"
  -> PROVISIONING      immediately after the restart
  -> PROVISIONING      sixty seconds later
  with no container at all

gcloud compute instances list
  NAME   STATUS
  vm1    RUNNING          (adopted container — the control)
  vm2    PROVISIONING
```

And the non-transient control, in the same run: an instance stopped by
hand read TERMINATED before the restart and TERMINATED after it.

### A Cloud Run service — stuck in a transient state

Transient state is `reconciling: true` with
`terminalCondition.state: "CONDITION_RECONCILING"`, written by
`fillService`. Created with `command: ["sleep"], args: ["3600"]` so the
readiness probe can never succeed, SIGTERMed with the start in flight:

```
GET /v2/projects/nimbus-local/locations/us-central1/services/svc1
  -> reconciling: True,  CONDITION_RECONCILING
  -> the same fifty seconds later, container still running
```

Run genuinely has a transient state, because the provisioning goroutine
writes `reconciling: false` with `CONDITION_SUCCEEDED` or
`CONDITION_FAILED` when it finishes — the resource itself records whether
the deploy completed.

### A Cloud Function — NOT stuck, and worse

`fillFunction` writes `state: "ACTIVE"` **at the create**, before anything
is built, and `provisionFunction` writes nothing to the body on success —
it calls `s.lros.finish(...)`, and operations live in memory. SIGTERMed
during the build:

```
GET .../functions/fn1    right after the create, nothing built
  -> state ACTIVE
GET .../functions/fn1    after the restart, container exited
  -> state ACTIVE, stateMessages absent
GET its url              -> 502
```

So there is no transient state to be stuck in: it keeps a **false
success**, and a client is told the function is ready while every call
fails. "Keeps whatever transient state it had" was wrong about this kind,
and the error mattered — applying the rule literally settles nothing and
the lie stands.

### The start window was already closed

Both `vm.Found` and `run.Found` already carry Docker's `Status`, and
`internal/gcp/server.go`'s `Shutdown` already calls `s.functions`,
`s.services` and `s.vms`, each of which waits for starts in flight.
Nothing to build — a result, not a skipped item.

## What was built

### Phase 1 — `internal/gcp/restart_interrupted.go`

`settleInstances(found []vm.Found)`, called from `reattach` as
`s.settleInstances(s.vms.Reattach(ctx, mine))`.

- **Only `PROVISIONING` is settled.** It is what a create writes, the GCE
  twin of EC2's `pending`. `STAGING` and `STOPPING` are what a reset and a
  stop write, and what a restart should do with one of those is
  unmeasured, so they are left exactly as they are.
- **A failure settles to `TERMINATED`.** GCE has no status for a failed
  create — the states are PROVISIONING, STAGING, RUNNING, STOPPING,
  TERMINATED and a few more, none of them a failure. TERMINATED is what a
  machine that is not running reads as, and it keeps the instance
  **startable**, which is what the 2026-12-10 retry decision needs:
  starting a failed instance boots it again.
- The reason rides in a `nimbusStateReason` field of Nimbus's own, named
  like `nimbusContainer` and `nimbusSSHPort`, and goes in the **same**
  `store.Update` as the status, so no reader sees a stopped instance with
  no explanation.

### Phase 2 — `internal/gcp/restart_interrupted_run.go`

`settleServices(found []run.Found)` and `settleFunctions(found []run.Found)`,
both called from `reattach`.

**Cloud Run** touches only `reconciling: true`, and writes the condition
and the flag in one `store.Update`.

**Cloud Functions** has a THREE-condition guard, approved on 2026-12-10:
`state == "ACTIVE"`, **no running container**, AND **no `nimbusDeployed`
marker**.

### The marker — its exact name and where it is written

- **Name**: `nimbusDeployed`, the constant `functionDeployedField` in
  `internal/gcp/restart_interrupted_run.go`. Top-level on the function's
  body, the convention `nimbusContainer`, `nimbusSSHPort` and
  `nimbusSubscriptions` follow; clients ignore it, where a field invented
  under `buildConfig` or `serviceConfig` would sit among fields the Cloud
  Functions API defines.
- **Written**: in `provisionFunction` (`internal/gcp/cloudfunctions.go`),
  in a `store.Update` placed immediately **after** `s.functions.Start(ctx,
  svc)` returns without error and **before** the `loadFunction` that feeds
  `s.lros.finish`. Every failure path above it returns through
  `failFunction`, so an interrupted deploy can never carry it.
- **Read**: only by `settleFunctions`. A test asserts that
  `restart_interrupted_run.go` is its only reader.
- **Also written by the settle itself**, when a marker-less function's
  container is found running: the deploy did finish, so the marker is
  recorded then, and a later restart that finds the container gone leaves
  it alone.

**Why the marker exists.** Bryan approved a two-condition guard —
"ACTIVE + no running container + the operation never finished" — and the
second half of that could not be read: operations live in memory, so after
a restart there is no operation record for any function, finished or not.
The two implementable choices were put back to him:

- **(a)** one condition, `ACTIVE` + no running container. It would settle
  `FAILED` a function that deployed fine and whose container later exited
  — a crash, an OOM, a host restart. Its url 502s in the moment, so it
  reads honest, but it rewrites history: the deployment succeeded and the
  function later stopped. It also breaks the rule, which touches only
  transient states and nowhere else acts on a runtime condition.
- **(b)** persist the success, so the third condition becomes readable.

He chose **(b)**: the marker IS the transient/settled distinction this kind
lacks, which is the real root cause. The CREATE still writes ACTIVE,
untouched — see "what was deliberately not done" below.

**Migration**: a function deployed by an older Nimbus carries no marker,
so it is settled only if its container is also not running — and then its
url really does 502, so FAILED is true of it. A healthy adopted function
is never touched, marker or not, because its container is running.

**A function already `FAILED`** keeps its own recorded reason: the settle
must not overwrite a cause with its own.

### The defect the live measurement caught, that the unit tests could not

**A Cloud Run service's container is labelled with its REVISION's resource
id, not the service's.** `run.go` starts one container per revision, so
the adoption reports

```
projects/nimbus-local/locations/us-central1/services/svcbad/revisions/svcbad-00001-942
```

and a settle asking `up[serviceID]` can never be true. Measured: a service
whose container was plainly `running` settled to `CONDITION_FAILED`. The
unit test had labelled its container with the **service's** id and so
could not fail — this repo's weak-test trap, found by a real client rather
than by injection.

Two consequences for the code and the test:

- The lookup asks about **`latestCreatedRevision`**, the revision the
  interrupted deploy was bringing up. With traffic split across revisions
  an older one may also be running, and that says nothing about whether
  THIS deploy finished. A body with no latest revision — one written
  before revisions existed — falls back to the service's own id, and a
  test covers that.
- The test's container now carries the revision id, **and the revision is
  stored as its own resource**, as `run.go` stores it. Without that the
  adoption's `keep` filter (`store.OwnedBy("gcp")`) drops the container
  before it is ever reported, and the Found list comes back empty.

## Proven live

**Phase 1**, one restart:

```
vmcut  TERMINATED  reason: "Nimbus restarted while this instance was starting,
                            and a restart does not resume one. Start it again
                            (Nimbus's wording)."
vmbad  RUNNING     reason: None        (adopted container)
vmok   STOPPING    reason: None        (untouched, a stop's own state)

gcloud compute instances start vmcut  -> answered, status STAGING
```

**Phase 2**, Cloud Run, two restarts:

```
svcbad  CONDITION_SUCCEEDED   container running — the rule as designed
svcok   CONDITION_SUCCEEDED   healthy throughout
svccut  CONDITION_FAILED      interrupted before a container existed,
                              message "Nimbus restarted while this revision
                              was being deployed..."
```

**Phase 2**, Cloud Functions, one restart, four cases:

```
fncut2  state=FAILED  marker=None  msg="Nimbus restarted while this function
                                        was being deployed..."
fnstop  state=ACTIVE  marker=True  container EXITED — stopped by hand
fnok3   state=ACTIVE  marker=True  container running
fncut   state=ACTIVE  marker=True  container running
```

`fnstop` is the decisive control: marker plus an exited container, left
ACTIVE. That is exactly the history option (a) would have rewritten.

A healthy function also deploys and answers end to end: `GET
/_nimbus/functions/fnok3` returned `hi` with **200**, and
`nimbusDeployed: True` appeared on its body.

## Teeth-checked

Twelve injections in all, each **grep-verified in effect before the test
ran**.

Phase 1, five, all failing by name: the settle not wired at all; Docker's
`Status` ignored so a restart loop reads as a success; the transient gate
dropped so every status is settled; the cloud filter dropped so another
cloud's instance is settled; and the reason not written. A sixth attempt
**did not compile** and was redone — an injection that does not build
reports a clean pass indistinguishable from a toothless test.

Phase 2, seven: neither settle wired; the `reconciling` gate dropped so a
settled service is settled again; `reconciling` not cleared; the marker
ignored so a deployed function is settled; the marker never written on the
success path; a FAILED function overwritten; and the marker written
*before* `Start` succeeds.

**One of those passed at first, and it was a real gap.** "The marker never
written" passed every test, because every test puts the marker in the
stored body itself — none exercised the write. It cannot be driven end to
end either: `provisionFunction` reaches `functions.Start`, whose readiness
probe is a real HTTP GET against the published port, and that can never
succeed against `docker.Fake` — deliberately, so a Cloud Run service
cannot report ready before anything is listening. So the invariant is read
off the **source**, exactly as
`TestTheEKSClusterBodyIsOnlyWrittenThroughSetFields` reads
`saveEKSCluster`: `TestTheDeployedMarkerIsWrittenOnTheSuccessPath` asserts
the field is written exactly once in `cloudfunctions.go`, after the `Start`
call, and that `restart_interrupted_run.go` is its only reader. Both the
deleted write and the before-`Start` placement fail it by name.

## Where the code is

- `internal/gcp/restart_interrupted.go` — the rule's comment,
  `containerUp`, `errSettled`, `settleInstances`, `instanceSettleReason`.
- `internal/gcp/restart_interrupted_run.go` — `settleServices`,
  `settleFunctions`, `upByResource`, `functionDeployedField`, the two
  messages.
- `internal/gcp/server.go` — `reattach` now settles each engine's
  adoption.
- `internal/gcp/cloudfunctions.go` — the marker write in
  `provisionFunction`.
- `internal/gcp/restart_interrupted_test.go` — the GCE tests.
- `internal/gcp/restart_interrupted_run_test.go` — the Run and Function
  tests, the revision-labelled helper, and the source guard.

## State at the end

- Branch `main`, pushed, head `9e5859c` (plus this handoff).
- **CI run `48673597608` on `9e5859c`: success, 30 jobs, 0 non-success.**
- Three commits: `ec5d36e` (Phase 1), `f76b3aa` (Phase 2), `9e5859c`
  (docs).
- All five close-out checks pass locally: `gofmt -l .`, `go vet ./...`,
  `go test ./...`, `go test ./internal/core/` (the documentation guards),
  `node --test 'test/ui/*.test.js'` (122 pass, 0 fail).
- `docs/ROADMAP.md`: the Known limit is removed and a Shipped entry added;
  the head counts move to **87 Shipped** and **34 Known limits**.
- `docs/CHANGELOG.md`: a new section under Unreleased. The restart-gaps
  section's "found and not fixed" line now points at the entry that closed
  it, since both are in the same unreleased release.
- `CLAUDE.md`: four new protocol facts.

## What is still open

Nothing from this job. Three things it deliberately did not do, each
recorded in the roadmap entry's "Leaves out":

- **`STAGING` and `STOPPING` across a restart.** The GCE twin of AWS's
  unsettled `stopping`/`shutting-down`: a reset's and a stop's own
  transient states, unmeasured. The brief said to report it rather than
  build it, and the live run showed one — `vmok` read `STOPPING` after a
  restart that interrupted its stop, and the settle left it alone.
- **`fillFunction` writing `ACTIVE` at the create.** This is the root
  cause, and `DEPLOYING` there is the more faithful shape — but the
  provider reads a function's state once while it is still deploying and
  never looks again, so DEPLOYING could stick in Terraform state for ever.
  That trades a restart-time lie the settle fixes for a state lie nothing
  fixes. Left in place on Bryan's decision.
- **The two unsettled permission derivations** (`operations/{op}/wait`,
  Cloud Storage's `/iam`) are a separate Known limit and a separate job.

## A CI finding, reported not fixed

The run on `828937a` — the commit this job started from, a **docs-only**
handoff commit from the previous job — was `failure`, with two
non-success jobs:

- `test (macos-latest)`, `cancelled` with **`steps=0`**: the documented
  non-failure, the hosted runner never allocated.
- **`terraform examples (windows)`, `failure` at the `Start Nimbus`
  step, exit code 7.** This is a THIRD flake shape, not one of the two
  documented ones. Nimbus started perfectly well — its banner printed at
  20:56:52 with every listener — but the step's `curl -sf
  http://localhost:4700/api/info` readiness loop had already exhausted its
  retries, and exit 7 is curl's connect failure. The runner took about
  thirty seconds to get the server listening. Since the commit changed
  only documentation, it cannot be a code regression.

Not fixed here, per the brief's rule about work outside the items. The
plausible fix is to widen that step's readiness budget on the Windows leg.
**The same job passed on this job's own commit**, which is what makes the
environmental reading likely rather than certain.

## Working notes worth keeping

- **A vendored Cloud Function's packages go at the ZIP ROOT.**
  `writeFunctionDockerfile` sets `PYTHONPATH=/workspace`, which is where
  the archive is unpacked — so `pip install --target <zip root>` works and
  `--target .python_packages/lib/site-packages` does not, failing with
  `No module named functions_framework` from the container console and
  nothing naming the path. The comment beside that Dockerfile mentions
  `.python_packages` "the same arrangement azure-functions uses", which is
  about Azure and not about this path. Cost two deploy cycles.
- **Interrupting a create needs the window to be real.** A pull of an
  image Docker has cached in a build layer finishes in under a second, so
  `docker image rm` first and SIGTERM within about a second; or use an
  image whose pull is genuinely slow. Two measurement attempts reached
  RUNNING before the SIGTERM landed and proved nothing.
- **`gcloud run deploy` speaks the Knative API**, not the v2 one the
  Terraform provider uses, and pointing `api_endpoint_overrides/run` at a
  nested `*.localhost` name did not get a deploy through in this session.
  The v2 path (`POST /v2/projects/{p}/locations/{l}/services?serviceId=`)
  is the provider's own and is what the settle has to handle, so the Run
  measurements were taken there. `gcloud compute` worked throughout.
- **`timeout` does not exist on macOS** by default; background the command
  and poll instead.
- **The macOS `test` job is sometimes `cancelled` with `steps=0`** — the
  runner was never allocated, not a test failure. Check the step count
  from `gh run view <id> --json jobs` before blaming a change.
- **Read CI on the commit you pushed**: `gh run list --json headSha`,
  never the newest run.

## The instruction this handoff carries forward

Same as the sessions before it:

- Measure before building, with the real client, and record what the
  measurement corrected. Here it corrected the item itself: a Cloud
  Function has no transient state, so the limit's own description of the
  symptom was wrong, and that changed what the fix had to be.
- Present one plan with questions and wait for approval before editing.
  Ask again mid-job if a decision turns out to rest on something the code
  cannot do — the approved two-condition guard had a condition that could
  not be read, and saying so is what produced the marker.
- Test first, then teeth-check by injection — and **grep-verify the
  injection is in effect before running the test**. An injection that does
  not compile, or does not match its own pattern, reports a clean pass
  indistinguishable from a toothless test. If one passes, ask whether the
  test is weak before assuming the code is redundant: here it was weak,
  and the answer was a source guard rather than a new assertion.
- Drive the real client even when the unit tests are green. The
  revision-label defect was invisible to every test and obvious on the
  first live restart.
- Commit locally as you go; push once, at the end.
- Read CI on the pushed SHA, and run `go test ./internal/core/` before
  committing documentation — the documentation guards live there.
- Write only what was measured.
