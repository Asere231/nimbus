# Handoff — soft delete, versioning, listing pages, queue and table mirror

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `8d45e23`, level with `origin/main`.
- **Commits:**
  - `0b2c50c`: queues and tables are in ARM whichever side made them
  - `522cac0`: List Blobs and List Containers answer in pages
  - `1a66303`: blob soft delete
  - `363c4c8`: container and share soft delete
  - `b6026d1`: blob versioning
  - `0857343`: last access time tracking
  - `9e98c55`: empty SMB settings are not echoed
  - `b729dd8`: the docs and counts
  - `cdbfda0`, "Tests: cluster ports off the engines' own, and a wait for console lines": two test faults CI showed
  - This handoff's own commit. Its hash is in the final report.

## What the job was

Azure storage refused soft delete, versioning and last-access tracking by name, deleted file shares for good, and left queues and tables made on the data plane out of ARM. Bryan approved building all of it, with the change feed and point-in-time restore still refused.

| | What it does now |
| --- | --- |
| Queues and tables | Mirrored both ways between the data plane and ARM. Those an older Nimbus made are taken in at start. A role can be assigned at one |
| Listing | `maxresults`, `marker` and `include` work for blobs and containers. A blob with only staged blocks is a 404 and is listed only with `uncommittedblobs` |
| Blob soft delete | Deleted blobs and snapshots, and overwritten content, are kept for 1 to 365 days. Undelete and permanent delete work. One setting, over ARM or the data plane |
| Container and share soft delete | Kept with everything inside and restored by either side. Shares: on for 7 days by default, as in Azure |
| Versioning | Each whole write, copy, snapshot or metadata write makes a version. `versionid` reads, copies, tiers, tags and deletes one. A SAS for one version (`sr=bv`) and the permissions `x` and `y` decide |
| Last access | Writes, and one read in 24 hours, are noted on block blobs |

**Fixed along the way:** azurerm sends each SMB setting it was not given as `""`. Echoed back, every plan after a `share_properties` block wanted to remove an `smb` block.

The code is in `internal/azure/storage/`: `softdelete.go`, `trash.go`, `versions.go`, `access.go`, `listing.go`; and in `internal/azure/`: `storage_retention.go`, `storage_names.go`.

## Still refused by name

- The change feed and point-in-time restore.
- Blob soft delete on an account with a hierarchical namespace. Versioning there is refused too, as Azure has none.
- The dfs endpoint, on a flat account that has blob soft delete on (409).
- `sr=bs`, a SAS for one snapshot.

## Choices no page settles

These are Nimbus's own:

- How long a thing is kept is fixed when it is deleted.
- A deleted container's or share's name can be used again at once. Azure makes a client wait at least 30 seconds.
- A version is a full copy.
- A write of another blob type over a name with versions is 409 `InvalidBlobType`. Deleting the current version by its id is 403.
- A name listed only for its versions shows the newest one's properties.
- Whatever changes a blob's Last-Modified counts as an access. Being the source of a copy does not. Snapshots and previous versions have no last access time.

## Lifecycle policies: measured, not built

`managementPolicies` is stored and nothing runs its rules. Neither client can create one: `az storage account management-policy create` (2.90.0) fails with `invalid status 'Created'`, and `azurerm_storage_management_policy` (4.81.0) with `unexpected status 201`. Both want 200. `az ... management-policy delete` fails too, on the 202. ROADMAP's entry for last access says so; it is not in any count.

## How it was proven

- **Teeth.** 143 faults were injected on a small copy of the tree with `-count=1`, each confirmed in the file before its run. Those that broke no test led to sharper tests, or to removing a check that did nothing, and all are caught now.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the azure and azure storage packages, and 123 UI tests all pass.
- **Live, azure-storage-blob 12.31.1:** pages, soft delete and undelete, versions (list, read, SAS, delete, undelete, restore by copy), last access. Two `sr=bv` tokens the SDK made offline are test fixtures.
- **Live, az 2.90.0:** the settings, delete, list and undelete of blobs; container restore; `container-rm` and `share-rm` with `--include-deleted` and `share-rm restore`; a role assignment at a data-plane queue.
- **Live, azurerm 4.81.0:** an account with versioning, permanent delete, container, blob and share retention, then last access turned on: each applied and planned clean, and destroyed.
- **Live, `--persist` restart:** deleted blobs, containers, shares, versions and last access times were all still there.
- **Controls unchanged:** `test/storage-sdk/check.py` passes; a copy of `examples/terraform/azure-storage` applies, plans clean and destroys; blob put, get, snapshot, lease and delete work.

Retention ending, and the 24 hours between counted reads, are proven by tests with a set clock.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 73 | 71 |
| Deferred work | 32, in 14 areas | 32, in 14 areas |
| Known limits | 36 | 36 |
| Findings | 5 | 3 |
| Shipped | 148 | 154 |

## What remains

Nothing that was started is half done.

- **Blob storage, one Intake item:** the change feed (about one session), point-in-time restore (about one more, and it needs the change feed), and blob soft delete with a hierarchical namespace.
- **Lifecycle policies**, as measured above. Bryan may want them as an Intake item.
- **`azurerm_storage_table` cannot be created** with azurerm 4.81.0, as before this job. It is in ROADMAP and not in the counts.

## Disk

**13 Gi** free at the start and **13 Gi** at the end, after `go clean -cache`. This job started no containers, and `docker volume prune -f` reclaimed 0 B. The server it started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`b729dd8`**, run `50579624877`: 28 of 30 jobs passed and two failed, both on faults in the tests and not in this job's code.
  - `test (windows-latest)`: three port tests of the `run` engine found `127.0.0.1:19300` taken. Holding that port reproduces the three failures exactly. The likely holder is another package's test process, whose cluster ports could start there; they cannot now.
  - `terraform azure-containerapp`: the wait for console lines accepted any line in the workspace, and an app's system events arrive first. It now waits for the console table.
- **`cdbfda0`**, run `50580808641`, with both fixed: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff's commit**: its run is read after the push and reported in the final message.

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
