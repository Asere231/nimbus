# Handoff — Container Apps scaling, system logs, container list

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `cb1c590`, level with `origin/main`.
- **Commits:**
  - `39ca984`: container apps scale
  - `5408470`: container app system logs
  - `46aee77`: ARM lists containers made on the data plane
  - `a160032`: the docs and counts
  - `0148d0b`: two sharper tests, no change in behaviour
  - This handoff's own commit. Its hash is in the final report.

## What the job was

`maxReplicas` was stored and did nothing, `az containerapp logs show --type system` answered 501, and `az storage container-rm list` left out containers made by `az storage container create`. Bryan approved building all three as measured.

| | What it does now |
| --- | --- |
| Scaling | HTTP, `azure-queue` and `cron` rules decide, on Microsoft's numbers, between `minReplicas` and `maxReplicas`, down to none. The next request starts an app again. Any other rule is stored, named in the activity feed and the system log, and keeps one replica |
| System logs | The app's stream and the environment's, with `--tail` and `--follow`, and the table `ContainerAppSystemLogs_CL`. Kept with `--persist`, 2,000 lines for an environment |
| Container list | A data-plane container is in ARM's list. Those an older Nimbus stored are moved at the start |

**Fixed along the way**, each measured first:

- An app with no ingress failed after five minutes with its container running.
- Only one replica's console reached the workspace.
- A failed app's containers outlived Nimbus.
- `minReplicas` above `maxReplicas` was accepted. It is 400.
- `stop` and `start` answered 200 and did nothing.
- `az containerapp env logs show` crashed, and `az containerapp revision list` was empty.

The code is in `internal/engines/run/scale.go` and, in `internal/azure/`, `containerapp_scale.go` (the rules and the decision), `containerapp_replicas.go` (carrying it out), `containerapp_syslog.go`, and `containerParent` in `storage.go`.

## Choices no page settles

These are Nimbus's own:

- At most 8 replicas run. A rule that asks for more is noted in the log.
- A request still open counts as load.
- A request starts an app at zero whatever its rules are.
- A stopped app's hostname answers 403.
- An app with no ingress is ready when its container is still running after one second.
- Every `Reason` in the system log but `AssigningReplica`, and the messages about scaling and stopping.

**A change for anybody upgrading:** an app with no `minReplicas` loses its container after five minutes without a request, as in Azure.

## How it was proven

- **Teeth.** 64 faults were injected on a small copy of the tree with `-count=1`, each confirmed in the file before its run. 56 were caught the first time. Three did not compile and were rewritten. Five broke no test. Seven of those eight are caught now, after sharper tests and, for the cap of 8, a clearer order in the code. The eighth cannot be caught alone: two guards keep a stopped app stopped, and with both removed the test fails.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the azure, azure storage, run and batch packages, and 123 UI tests all pass.
- **Live, azurerm 4.81.0:** two apps applied and planned clean. One at zero answered six requests that came together with one container, went to 4 replicas under 40 clients within 12 seconds, all four answering, and back to none. A worker with no ingress went 0, 3, 0 with five queue messages. Both destroyed cleanly.
- **Live, `--persist` restart:** three replicas stayed the same three, an app at zero stayed at zero until a request (0.9 seconds), and the system log was still there.
- **Live, az 2.90.0:** `containerapp create` and `update` with scale flags, `replica list`, `revision list`, `logs show --type system` with and without `--follow`, `env logs show`, and `container-rm list` before and after.
- **Controls unchanged:** `test/storage-sdk/check.py` passes; a copy of `examples/terraform/azure-storage` applies, plans clean and destroys; blob put, get, snapshot, lease and delete work.

`cron` rules, the cap of 8 and the 300-second waits are proven by tests with a set clock. The live runs used short cooldowns.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 73 | 73 |
| Deferred work | 33, in 14 areas | 32, in 14 areas |
| Known limits | 36 | 36 |
| Findings | 4 | 5 |
| Shipped | 145 | 148 |

## What remains

Nothing that was started is half done.

- **Container Apps, one Intake item:** TCP ingress and its rule, cpu and memory rules, other KEDA scalers, and a revision's restart, activate and deactivate.
- **New finding:** queues and tables made on the data plane are not in ARM, neither in a list nor by name.
- **Finding 1 in SHORTCOMINGS is out of date.** `newETag` was fixed earlier on 2026-12-19. The page says so, and it still counts, because the approved counts included it. Bryan may want it removed, which makes 4 findings and a total of 72.
- **A test that failed about once in 1,200 runs was found and fixed**: `TestScalingDownRemovesTheExtraReplicas` lost its port to other test processes. The code from before this job failed the same way.

Client note: az ignores `PYTHONUNBUFFERED`, so `--follow` written to a file or a pipe shows nothing until it ends. Use a terminal.

## Disk

**13 Gi** free at the start and **13 Gi** at the end, after `go clean -cache`. Every container this job started was removed, and `docker volume prune -f` reclaimed 0 B. The server it started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`a160032`**, run `50561304734`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff's commit** is pushed together with `0148d0b`, which changes one test file. Their run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
