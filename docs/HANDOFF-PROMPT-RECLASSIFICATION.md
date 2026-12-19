# Handoff — the shortcomings reclassification pass

Written 2026-12-18 on the Mac and updated 2026-12-19 with the red CI job and its fix. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start of the session:** HEAD was `93b1ace`, level with `origin/main`, with a clean tree.
- **Commits this session:**
  - `b8d5d2f`: the docs and the new guard test, in one commit, because the guard fails without the docs.
  - `6fea7ff`: the first version of this handoff. One CI job failed on it; see "The red job" below.
  - `3b26cc9`: the fix for that failure, in two engine test files, approved by Bryan separately on 2026-12-19.
  - This updated handoff's own commit. Its hash is in the final report, not guessed here.

## What the job was

Bryan's line, drawn 2026-12-18: **deferred work** (ROADMAP's Intake) is what a design might need and could be built offline when chosen. A **Known limit** is a decision not to build, with a reason that still holds. The job was to read all 48 Known limits, on every cloud, against that line and move the ones that were unbuilt work. It built no feature and changed no behaviour.

## What was measured before anything was edited

Every limit's recorded reason was read. Where a reason could be checked, it was checked against a running Nimbus or the provider's own page. Six of the sixteen moved entries had a reason that was false:

| Limit | Recorded reason | What was found |
| --- | --- | --- |
| Azure Storage `dataActions` | Shared Key carries no principal, so it cannot be done | The blob data plane also accepts an Entra bearer token. Under `--enforce-iam`, a token with no role got 403 from ARM, then 200, 201 and 202 reading, writing and deleting a blob |
| Table `$filter` | Anything but `eq` and `and` matches everything | With az 2.90.0, `gt` and `ne` returned all three entities and `or` returned **none** |
| Blob soft delete and versioning | No client needs it; azurerm reads neither | azurerm 4.81.0's schema has both. Turning them on through ARM answered 200 and did nothing; `az storage blob undelete` failed |
| Key rotation minimums | No page states them | Microsoft's key-rotation page gives seven days |
| Premium snapshot cap | The number could not be verified | Microsoft's Snapshot Blob page gives 100 per page blob, with a 409 |
| Delegation SAS identity fields | No source states the check | Microsoft's create-user-delegation-sas page does: the bearer token's `oid` must match `sduoid` |

Also measured, with aws-cli 1.40.33 under `--enforce-iam`, and not written down anywhere before:

- **A role's permissions boundary is dropped in silence.** `create-role --permissions-boundary` succeeded, the role read back with no boundary, and the role then created an S3 bucket the boundary did not allow. `put-role-permissions-boundary` is refused by name.
- **An `sts assume-role --policy` session policy is ignored in silence.** The credentials created a bucket the session policy did not allow.

`AmazonEKSClusterInsightsPolicy` was re-checked: AWS still publishes no permission table for it, so it stays a limit.

## What moved (approved by Bryan before editing)

**Reason false:** the six above.

**Simply unbuilt:**

- the ADLS Gen2 `dfs` endpoint;
- the file service;
- Container Apps scaling under load and to zero;
- Container Apps system logs;
- a CloudWatch filter pattern's `%regex%` and `$.*`;
- a `nimbus run` wrapper marking run boundaries.

**Mixed, moved whole, with what stays out said inside each:**

- Copy Blob across accounts and the From-URL forms. A same-account copy finishing at once remains a decision.
- Policy evaluation: permission boundaries, session policies and S3 ACLs are the work. SCPs, deny assignments and cross-account rules stay out.
- Condition keys: the tag keys are the work. The organisation and MFA keys stay out.
- GKE: workload identity is the work. Autopilot, private clusters and release channels stay out.

**Close calls that stayed Known limits:** AWS managed policies, an instance being a container, the Kubernetes view at scale, `examples/multicloud` outside CI, the Docker-stopped path, and the EKS insights policy.

## What was written

- **`docs/ROADMAP.md`:** the sixteen entries are sub-items under Intake, with their false reasons corrected and dated. Intake is still one top-level bullet, now with 21 sub-bullets. Pointers from Shipped entries were updated.
- **`docs/SHORTCOMINGS.md`:** the deferred table has an items column and 19 areas. Moved items are marked ◆. The remaining 32 limits are renumbered.
- **`docs/LIMITATIONS.md`, `docs/IAM.md`, `docs/CROSS-CLOUD.md`, `docs/RESOURCES.md` and `README.md`:** none of them says any more that storage `dataActions` cannot be enforced. LIMITATIONS lists the old claim among the claims that were wrong. RESOURCES and the README were not named in the plan; they carried the same false sentence. The README also listed a role's trust policy as unevaluated, which had been untrue since 2026-12-08.
- **`CLAUDE.md`:** the `dataActions` fact is corrected, and one new fact says a limit's recorded reason expires like any other claim.
- **`docs/CHANGELOG.md`:** one entry under Unreleased.
- **`internal/core/shortcomings_test.go`:** `TestTheDeferredWorkTableAddsUp` sums the items column, checks the number of areas, and requires an Intake sub-bullet for each area. It cannot check whether a reason is still true; nothing can.

Some comments in the Go code still give the old reasons, for example in `internal/azure/storage/table.go`. The plan was to touch no code, so they were left for whoever builds each item.

## How it was proven

- The guard was seen to fail before the docs were changed.
- Six injections on a small copy of the tree, with `-count=1`, each confirmed in effect. All six failed the guard.
- `gofmt -l .`, `go vet ./...`, `go test ./...` and `go test ./internal/core/` passed.
- There was nothing to prove live, because no behaviour changed. The measurements ran against Nimbus processes started for them, which were then stopped. No container was started.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 75 | 75 |
| Deferred work | 23, in 8 areas | 39, in 19 areas |
| Known limits | 48 | 32 |
| Findings | 4 | 4 |
| Shipped | 139 | 139 |

The job's prompt said 137 Shipped; the files already said 139.

## What remains

Nothing in this job is half done. Every item under Intake waits until Bryan picks it. Four of them give a wrong or over-generous answer in silence, which is worth knowing when choosing:

- the role-less bearer token on blobs;
- the permissions boundary and the session policy;
- the table `$filter`;
- soft delete and versioning that turn on and do nothing.

Two older faults in Azure management locks are recorded in ROADMAP's Shipped entry of 2026-12-18 and are not counted in the 75: a lock is never enforced, and `az lock delete` works but exits 1.

## Disk

`/System/Volumes/Data` had **13 Gi** free at the start and **13 Gi** at the end of the reclassification, and **12 Gi** when the test fix began on 2026-12-19. `docker volume prune -f` reclaimed 0 B, and no other cleanup was needed. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`b8d5d2f`**, run `50441937957`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **`6fea7ff`**, run `50443057164`: 29 of 30. `test (ubuntu-latest)` failed; see below. It was not rerun.
- **`3b26cc9` and this updated handoff** are pushed together, so CI runs on the handoff's commit, which contains both. That run is read after the push and reported in the final message.

### The red job: a test that deleted too early

`TestADeleteCallsOffAStartInFlight` in `internal/engines/run` failed in the `go test -race` step with "the start of a deleted service succeeded". The race detector reported no data race. The commit was docs only, so it did not cause it.

- **Cause:** the test waited until the engine had counted the start, then deleted the service. The engine counts a start a moment before it registers it as one a delete can cancel. The delete landed between the two, found nothing to cancel, and the start went on. The same test in `internal/engines/funcs`, the Lambda engine, had the same gap.
- **Not a fault in the servers:** every cloud gives the engine a `Wanted` check, made right after the start is registered, which asks the store whether the resource still exists. With that check set and the gap held open, the delete worked 3 times of 3 in the `run` engine.
- **Fix:** both tests wait for the engine to make that `Wanted` check before they delete. The check answers yes in the tests, so they still prove that the delete itself calls the start off. Only the two `shutdown_test.go` files changed.
- **Proof, on a scratch copy, in both engines:** with a 20 ms gap injected, the old tests failed 3 of 3 and the new ones passed 3 of 3. With the delete's cancel removed, the new tests failed 3 of 3. In the repository, 20 runs of each under `-race` passed, as did `gofmt`, `go vet ./...` and `go test ./...`.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with az and Terraform, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, run `go test ./internal/core/` before committing docs, and push only at the end.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
