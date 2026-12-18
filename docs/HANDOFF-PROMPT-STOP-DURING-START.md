# Handoff — the stop-during-start race

Written 2026-12-18 on the Mac, assuming zero context.

- **Repo:** `/Users/bryananeyrohernandez/nimbus`, branch `main`.
- **Start of session:** head was `0112f18` (the Event Grid custom topics handoff), and the tree was clean. The first `git fetch` failed with "Failed to connect to github.com port 443". A later fetch worked and showed `origin/main` was still at `0112f18`, so local `main` was level with it.
- **This session added:**
  - `6ecd59c` — the code and tests;
  - `8d254b9` — the docs;
  - `bfe2440` — this handoff;
  - a follow-up commit correcting two counts in the docs and here (five tests in finding 5, not six; three name a readiness limit, not four), whose hash is in the final report.

## What the job was

`TestAStopDuringAStart` (`internal/azure/webapp_code_test.go`) failed on CI's macOS leg in run 50365014527 on `0112f18`: "0 containers; the site reads Stopped, Creating". The job was to:

- fix the race, not document it as a flake;
- reproduce it and find the interleaving;
- sweep the family: every start/stop/restart path that can interleave, function apps and container apps included;
- record anything bigger than small, with its measurement, and split it out.

It was a narrow job. No Intake residual, no WAF and no Fraud decision were touched.

## What was measured before anything was edited

All stress numbers below use the same load: **8 parallel copies of the test binary, `-test.count 50` each**. That is 400 runs for one test and 800 runs for a pair.

### The site race

- **It predates Event Grid.** At `0112f18`, five passes of 400 runs failed 63, 94, 45, 1 and 31 times. At `ada43d6`, before that work, they failed 33, 18, 6, 8 and 21 times. Unloaded, the test passes.
- **It was reproduced with an instrumented copy of the tree.** Log lines were added in `provisionSite` and `stopSite`. It failed 17 times in 400 runs, and every failure was preceded by `stop took turn=3` and then `remark Creating turn=2 superseded=true`.
- **The interleaving:**
  1. The create's provision (turn 1) has finished, and its container exists. The test then waits for "a container", which that container satisfies at once, so the wait guarantees nothing.
  2. The restart takes turn 2, in its handler, and launches a goroutine.
  3. The stop takes turn 3. It gets the run lock, removes the container and settles `Succeeded`.
  4. The restart's goroutine only now reaches `provisionSite`. It runs the pre-lock re-mark, written for "an older start ended between this change's save and its turn", and writes `Creating`. It does not check that its turn has been superseded.
  5. `begin(2)` then fails and the goroutine returns. The site is left `Stopped`/`Creating` with no container, and nothing will settle it.
- **Function apps share the bug.** They use the same hook (`Microsoft.Web/sites`, `NewestOnly`) and the same code path.

### The family sweep

- **EC2.** `changeInstances` writes the transient state and then runs `applyInstanceChange` in its own goroutine under `s.vmMu`. Two verbs asked back to back therefore run in whichever order their goroutines reach the lock. A probe of stop-then-start plus start-then-stop failed **337 of 800** runs under load and **0 of 100** unloaded. A re-run in this session's before/after pass gave **394 of 800**.
- **GCE.** `instanceVerb` has the same shape. It failed **516 of 800** runs under load (a re-run gave **544 of 800**) and **1 of 100** unloaded. Every operation read DONE.
- **No verb to interleave.** Azure VMs, AKS, container apps, EKS and GKE have no start or stop verb; grep found none in Azure.
- **Clusters are already safe.** A node pool scale reads the total when its turn comes.
- **A different family, unloaded-green.** Every lifecycle test was run with 8 parallel copies × count 5, at `0112f18`. That covers names matching Stop, Start, Restart, During, Interrupt, Deallocat or Power: 72 tests in azure, 58 in aws and 35 in gcp. Six tests failed: the race itself, and five that are a different family (finding 5):

  | package | test | failures | message |
  |---|---|---|---|
  | gcp | `TestARestartFinishesWhatWasAccepted` | 25 of 40 | `restart_interrupted_test.go:202-209`: "reads FAILED, finished false", the wrong image, "a deployed function still carries a failure" |
  | azure | `TestAStopDuringAStart` | 3 | the race above |
  | azure | `TestARestartFinishesWhatWasAccepted` | 2 | a container app "reads Failed ... context deadline exceeded ... connection refused" |
  | azure | `TestARestartDoesNotCallAnAppThatNeverAnsweredSucceeded` | 2 | `:169`: "fapp reads Succeeded <nil>, want Failed with a reason" |
  | azure | `TestACodeWebAppThatCannotStartIsStillCreated` | 1 | 503, "did not answer within 30s" |
  | aws | `TestARestartFinishesAChangeOfCode` | 1 | `:251`: "did not answer within 2s" |

  - Three of the five messages name a readiness limit (the container app's deadline, 30 s, 2 s).
  - Two do not: the gcp function reads FAILED without saying why, and the function app reads "Succeeded". Both are unclassified.
  - **Root cause not traced.** This was recorded and counted as a finding, as Bryan approved.

## What was built (approved by Bryan before editing)

### Sites — `internal/azure/arm.go` `provisionSite`

- **The re-mark is one `store.Update`.** It writes `Creating` only when all of these hold:
  - the resource is not marked deleting;
  - `turn.superseded(n)` is false, checked inside the closure, under the store's lock;
  - the state is neither `Creating` nor `Deleting`.
- **Why this closes the race.** A stop takes its turn before it settles, so the two can no longer cross:
  - If the stop's turn comes first, the re-mark skips.
  - If the stop's turn comes after, the re-mark's `Creating` is in place before the stop reads it, and the stop settles it.

### EC2 — `internal/aws/ec2_verbs.go` (new) and `ec2_instance.go`

- **`instanceVerbs` numbers every verb on an instance.** `take` increments the count and writes the answer's state under one mutex.
- **Only the newest does anything.** The background work calls `applyNewestInstanceChange(id, action, n)`, which takes `vmMu` and does nothing unless `n` is still the newest. `applyInstanceChange` keeps its old meaning ("always apply") for the restart-finishing path in `restart_interrupted.go`.
- **A reboot that is overtaken is no longer marked as under way.** A non-reboot verb clears `nimbusRebooting` when it is asked. Otherwise a reboot overtaken by a stop would leave the mark set, and a restart of Nimbus would reboot a stopped instance.
- **`Server.instanceWork` is a test seam.** When nil it is `s.background`.

### GCE — `internal/gcp/instance_verbs.go` (new) and `instance.go`

- **The same numbering as EC2.** `applyNewestInstanceVerb` finishes a superseded verb's operation as **DONE with no error**. No Google page says what GCE answers here; that is Nimbus's choice, which Bryan approved, and it is stated in the code.
- **The restart path keeps its old behaviour.** `applyInstanceVerb` still applies the verb unconditionally, for `restart_interrupted.go`.
- **`Server.instanceWork` is the same seam as on EC2.**

## How it was proven

### Tests (written first; each failed against the old code)

- **Azure:**
  - `TestAStopDuringAStart` is rewritten. `BlockRun` holds the restart inside `docker run`, and the test releases it once the stop has taken its turn. Releasing rather than blocking throughout matters: `docker run` is deliberately never cancelled, so blocking for the whole test makes the stop wait out the 30 s timeout.
  - `TestAStartSupersededBeforeItRunsLeavesTheStopsState` runs the late goroutine by hand after a stop. It failed with "Stopped, Creating" before the fix.
  - `TestAStartDoesNotReopenASiteBeingDeleted`.
  - New helper `waitFor`.
- **EC2** (`ec2_verb_order_test.go`):
  - `TestAStartAfterAStopEndsRunningInEitherOrder`;
  - `TestAStopAfterAStartEndsStoppedInEitherOrder`;
  - `TestAStopAfterARebootLeavesNoRebootPending`;
  - `TestAStartAfterAStopEndsRunningInOrderToo`.
- **GCE** (`instance_verb_order_test.go`). These are the same four cases, with reset in place of reboot, and they assert that each operation reads DONE with no error:
  - `TestAGCEStartAfterAStopEndsRunningInEitherOrder`;
  - `TestAGCEStopAfterAStartEndsTerminatedInEitherOrder`;
  - `TestAGCEStopAfterAResetEndsTerminatedInEitherOrder`;
  - `TestAGCEStartAfterAStopEndsRunningInOrderToo`.

### Teeth

- **Method.** Each injection was made on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), confirmed in effect by checking that the old text was gone, and run with `-count=1`.
- **Result: 7 of 7 bite.** The injections were:
  - site: the superseded check removed;
  - site: the Creating/Deleting skip removed. This one bites only through the Deleting test, which is why that test exists;
  - EC2: the newest check removed;
  - EC2: the reboot mark kept;
  - GCE: the newest check removed;
  - GCE: a skipped operation left pending;
  - GCE: a skipped operation failed.

### Stress, same load, before and after

Each line is two passes of the same command. The "before" binaries were built from `0112f18`, and the "after" binaries from the fixed tree carrying the original racy test as a probe.

| | before | after, pass 1 | after, pass 2 |
|---|---|---|---|
| site (`TestAStopDuringAStart` as it was) | 70 of 400 | 0 of 400 | 0 of 400 |
| EC2 (stop,start + start,stop) | 394 of 800 | 0 of 800 | 0 of 800 |
| GCE (the same) | 544 of 800 | 0 of 800 | 0 of 800 |

The new deterministic tests under the same load all passed: 0 of 1200 for the site, 0 of 1600 for EC2 and 0 of 1600 for GCE.

### Checks

- `gofmt -l .` printed nothing.
- `go vet ./...` and `go test ./...` passed.
- `go test -race` on azure, aws and gcp passed.
- `node --test 'test/ui/*.test.js'` passed.
- `go test ./internal/core/` passed before the docs commit.

### Live (a memory-only server, scratch home with the trusted CA copied in, all three clouds)

- **az 2.90.0.** A Python 3.11 code web app was created, then 3 rounds of `az webapp restart` and `az webapp stop`, the stop 0.3 s after the restart. Each round ended `Stopped` / `Succeeded` with 0 containers, and `az webapp start` brought it back `Running` / `Succeeded` with 1.
- **aws-cli 1.40.33.** An alpine-backed instance ran 5 rounds of `stop-instances` then `start-instances` back to back, which ended `running` with 1 container each time. It then ran 5 rounds of `start` then `stop`, which ended `stopped` with 0 containers each time.
- **gcloud 592.0.0.** A debian-12 instance ran 5 rounds each of `stop` then `start --async`, and `start` then `stop --async`. They ended `RUNNING` with 1 container and `TERMINATED` with 0 containers each time. All 20 operations were DONE.
- **Controls:**
  - `examples/terraform/aws-instance` applied, survived a stop then a start, gave a clean `plan -detailed-exitcode` (exit 0) and destroyed with no container left.
  - Blob put/get, a snapshot, and a lease acquire all worked. A delete without the lease ID was refused with `LeaseIdMissing`. Break and then delete worked, leaving 0 blobs.
- **Cleanup:** everything was deleted, the server was stopped, `docker rm -fv` was run on any leftovers (there were none), and `docker volume prune -f` was run.

## Docs (`8d254b9`)

- **ROADMAP:**
  - a Shipped entry, taking the head from 135 to 136;
  - a "Reading CI" entry for the five load-failing tests, with their numbers and messages.
- **SHORTCOMINGS:** finding 5, the same tests. The total goes from 75 to 76 (23 + 48 + 5). The stale "131 entries" was corrected to 136.
- **CHANGELOG:** an entry under Unreleased.
- **CLAUDE.md:** a fact on deciding "newest" where a request is asked, the check inside the `Update`, and why waiting for "a container" proves nothing.

## CI

Run **50393845697** on `8d254b9` passed all **30 of 30** jobs, macOS included. Run **50395761693** on `bfe2440` (the handoff) also passed 30 of 30. The correction commit's run is in the final report.

## Disk

Free space on `/System/Volumes/Data` was **10 Gi before and 10 Gi after**. Docker had 17 images (11.7 GB), 0 containers and 0 volumes at both points. Nothing was pruned beyond `docker volume prune -f`, which reclaimed 0 B. The scratch test binaries and trees were removed.

## What remains

- **The five load-failing restart and readiness tests** (finding 5).
  - Three of the five messages name a readiness limit (2 s, 30 s, a deadline).
  - Two are unclassified: the gcp function reads FAILED without saying why, and the function-app test reads `Succeeded` for an app that never answered, which is a state that lies.
  - They pass unloaded and have not failed on CI.
  - The next job should start with the gcp `TestARestartFinishesWhatWasAccepted` (25 of 40). Reproduce it at this load, instrument it, and decide whether it is the limit or an ordering.
- **A restart of Nimbus applies an interrupted instance verb whatever was asked since.** This is deliberate: after a restart, nothing newer can be in flight.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (its "Reading CI" section and the top Shipped entry) and `docs/SHORTCOMINGS.md` section 3. Then reproduce finding 5 at the load given above (8 copies × count 5 or more) before editing anything.
