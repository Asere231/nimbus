# Handoff — the last Azure work: Graph, the change feed, point-in-time restore

Written 2026-12-22 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `795edc4`, level with `origin/main`.
- **Commits:**
  - `dd94c9f`: the Microsoft Graph reads az needs for an access-policy vault
  - `d6bcb0f`: an Avro object container writer
  - `280c01b`: the blob change feed
  - `d62c9bb`: point-in-time restore for block blobs
  - `87b69a0`: the docs and counts
  - This handoff's own commit. Its hash is in the final report.

## What the job was

The last workable Azure items. Bryan approved items 1 to 3, in this order, and said item 4 waits:

1. Serve the Microsoft Graph reads `az keyvault create --enable-rbac-authorization false` makes.
2. The blob change feed.
3. Point-in-time restore, which needs the feed.
4. Event Grid namespaces and the refused destinations: keep refusing them by name, and record the measured reason.

| | What it does now |
| --- | --- |
| Graph | `/graph/` has its own token audience. `/v1.0/me` is refused, 403 in Graph's error shape. `/v1.0/servicePrincipals?$filter=servicePrincipalNames/any(c:c eq '…')` answers the object id the caller's tokens carry. Everything else is refused by name |
| Avro | `internal/avro` writes object container files: a header with the schema, then blocks, and blocks alone for an append. A value that does not match the schema is refused |
| Change feed | `changeFeed.enabled` makes `$blobchangefeed`. Each blob created, deleted, re-tiered, snapshotted, or changed in its properties or metadata is appended as an Avro record under an hourly segment. The container is read-only and is not in List Containers. A segment is `Publishing`, then `Finalized` once its hour is over. `retentionInDays` deletes old segments. dfs requests are not recorded. Accounts with a hierarchical namespace, v1 accounts and premium page blob accounts cannot turn it on |
| Point-in-time restore | `restorePolicy` needs soft delete, versioning and the change feed, and none can be turned off under it on either plane. `POST {account}/restoreBlobRanges` restores the account or up to 10 ranges, all or nothing. `$expand=blobRestoreStatus` shows the last one |
| Event Grid namespaces, and Service Bus, Event Hubs, Hybrid Connection and Monitor alert destinations | Still refused by name. Nothing was built |

The code: `internal/azure/graph.go`; `internal/avro/avro.go`; `internal/azure/storage/changefeed.go` and `restore.go`; `internal/azure/storage_restore.go` and `storage_retention.go`; the sweep call is in `internal/azure/keyvault.go`.

## What was measured, and what it corrected

- **The recorded Graph finding was half wrong.** It said az fails because Nimbus serves no Graph. az's Graph token was refused by ARM's audience check, 401, before any path was looked at.
- **az needs `/me` to be refused.** It catches that error and then asks for the service principal. The error must be `{"error":{"code","message"}}`, which is what az reads.
- **The az login on this machine is not the documented one** (`-u` was the tenant id), so an answer only for the server's own client id failed. Every service principal name is answered with its derived id.
- **Two change feed clients find a segment differently.** The Python one parses every manifest it lists, and crashed on a zero-byte initialisation file. The JavaScript one reads `meta/segments.json` first and reports an empty feed, with no error, when it is missing.
- **A previous version needs an end time.** A delete leaves a version just as an overwrite does, so without the end a blob deleted before the restore point came back.
- **The Event Grid destinations.** A Service Bus, Event Hubs or Relay namespace is stored in ARM and has no data plane: the hostname tried, a Service Bus one, is not in the certificate, and nothing listens on port 5671. A subscription naming one could be accepted and could deliver nothing. The first two need an AMQP server, Hybrid Connection a relay, Monitor alert Azure Monitor. None is small.

## Choices no page settles

These are Nimbus's own:

- Graph: 403 `Authorization_RequestDenied` for `/me`.
- Change feed: a record appears at once, and `lastConsumable` covers the current hour; Azure takes minutes and up to an hour. One shard. 1,000 records to a file. The Avro types, since Microsoft prints JSON. A write to the container is 403 `InsufficientAccountPermissions`. Client request ids are empty.
- Restore: it is finished when it is answered, 200 with `Complete`. The change feed names it `RestoreBlobRanges`. The refusals' codes.

## Not covered

- A restore does not put back index tags, or what Set Blob Properties changed. Microsoft's page says nothing of either.
- `minRestoreTime` reads as the moment the policy was turned on, also once that is further back than its days. A restore itself is judged by both.
- A container deleted for good since the restore point is not known, so it does not fail a restore. A soft-deleted one does.
- Two writes to one blob at the same moment may be recorded in either order.
- The change feed's .NET and Java clients were not run.
- This job was not run on Windows.

## How it was proven

- **Teeth.** 79 faults were injected on a small copy of the tree with `-count=1`, each confirmed in the file before its run: 9 for Graph, 8 for Avro, 26 for the change feed, 36 for the restore. All 79 fail a test now. Those that first broke nothing led to new tests, or to code that did nothing being removed. They also exposed one real bug: a blob with no version id was taken to have always existed.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on `internal/azure/...` and `internal/avro`, and 123 UI tests all pass.
- **Avro:** azure-storage-blob 12.31.1's own reader read the writer's files, and a test pins the bytes it accepted.
- **Live, change feed:** azure-storage-blob-changefeed 12.0.0b5 and @azure/storage-blob-changefeed 12.0.0-preview.4 each read the same 6 changes in order, and 12 after a `--persist` restart and 6 more.
- **Live, restore, az 2.90.0:** after a `--persist` restart, one range and then the whole account. An overwritten blob went back, a deleted one returned and a new one went away. A time before the policy, and turning versioning off under it, were refused.
- **Live, azurerm 4.81.0:** `change_feed_enabled` with a retention, and `restore_policy`: applied, planned clean, planned clean again after the restores and a restart, and destroyed.
- **Live, Key Vault:** `az keyvault create --enable-rbac-authorization false` made a vault with a policy for the caller; a secret was set and read; `set-policy` works.
- **Controls unchanged:** `test/storage-sdk/check.py` passes. It needs an account with public access on, which `az` turns off by default. A copy of `examples/terraform/azure-storage` applies, plans clean and destroys. Blob put, snapshot, lease (delete refused `LeaseIdMissing`) and delete work.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 68 | 67 |
| Deferred work | 29, in 13 areas | 28, in 12 areas |
| Known limits | 36 | 36 |
| Findings | 3 | 3 |
| Shipped | 162 | 165 |

**This differs from what Bryan approved**, which was findings 3 to 2 and a total of 66. The Graph failure was never one of the three counted findings: ROADMAP recorded it as "found, not counted". Closing it changes no count.

## What remains

Nothing that was started is half done. Event Grid namespaces (the MQTT broker and pull delivery) and the four destinations are in ROADMAP's Intake.

## Disk

**8.4 Gi** free at the start and **11 Gi** at the end, after `go clean -cache` and removing this job's scratch files. `docker volume prune -f` and `docker system prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, kept. No container is left. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`87b69a0`**, run `51065653718`: success, 30 of 30 jobs, every one with 7 to 18 steps; none was cancelled or ran zero steps.
- **`3646f51`**, this handoff's first commit, run `51068020282`: 28 of 30 jobs passed. `test (macos-latest)` was cancelled with 0 steps, the known no-runner case. `terraform azure-app` failed at 12 steps with `only 0 of 1 nodes joined within 5m0s`. Only those two jobs were rerun; the result is in the final message.
- **The commit that adds this section**: its run is reported in the final message.

## A finding from CI, not fixed

`terraform azure-app` failed the same way once before, on 2026-12-16, when its log was not kept. This time it was. The k3s container exited three seconds after starting, because it could not enable any cgroup controller (`cgroup.subtree_control: device or resource busy`). Nimbus's own `docker exec`, which reads the certificates in a loop from the moment the container is up (`internal/engines/k3s/cluster.go`), is the suspect and is not proven. Separately and certainly, `WaitForNodes` does not notice that the container has exited, so it waits five minutes and blames the nodes. Both are in ROADMAP under "Reading CI". No commit of this job touches the k3s engine.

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
