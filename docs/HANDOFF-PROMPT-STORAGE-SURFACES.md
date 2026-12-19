# Handoff — Azure storage surfaces and management locks

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `cdf5109`, level with `origin/main`.
- **Commits:**
  - `417a561`: management locks decide
  - `b1ede80`: copies from another account and from a URL
  - `7442cb0`: the Data Lake Storage endpoint
  - `8dac657`: the docs and counts
  - The commit that makes ETags always rise, and this handoff's own commits. Their hashes are in the final report, not guessed here.

## What the job was

Four Azure items were measured: the Data Lake Storage (dfs) endpoint, the File service, copies between accounts and from URLs, and management locks. Bryan approved building locks, copies and dfs, and leaving the **File service for the next session**.

| | What it did before | What it does now |
| --- | --- | --- |
| Locks | Stored and ignored. `az lock delete` exited 1 after deleting, and Terraform could not destroy one | `CanNotDelete` refuses deletes; `ReadOnly` refuses deletes, writes and actions. 409 `ScopeLocked`, inherited, strictest wins, always on. A group holding a locked resource is not deleted at all. Deployments are checked first. The data plane passes |
| Copies | Another account's source, and all five From-URL forms, were 400 | All work inside this Nimbus. The source needs its own credential: public, a SAS or a bearer token. Range, MD5, CRC64, size, tag options and source conditions decide. A source outside this Nimbus is refused |
| dfs | `{account}.dfs...` answered `InvalidResourceType` from ARM | Filesystems, files, append and flush on any account. With `isHnsEnabled`: real directories, rename, recursive delete, owners and ACLs. The blob endpoint sees the same data. A SAS and roles decide |

ACLs are stored, inherited and returned, and **never grant**. File expiry, undelete and listing deleted paths are refused by name.

Fixed along with dfs, because the two endpoints share the code: a blob's content encoding, language and disposition were lost over a `--persist` restart, and the first two were never returned; and `showonly=deleted` on List Blobs listed the live blobs.

## Choices no page settles

These are Nimbus's own, and are stated in the code or in ROADMAP:

- 409 and `ScopeLocked` for a locked resource, `InvalidLockLevel` and `InvalidLockScope`.
- For copies: `CopySourceTooLarge`, `Crc64Mismatch`, the code for a source outside Nimbus, and refusing the synchronous form's headers on Copy Blob.
- For dfs: `HierarchicalNamespaceNotEnabled`, the status and code of what the blob endpoint may not do on such an account, and the role actions per operation, since no Microsoft table gives them.
- A rename does not replace a directory that has something in it. A recursive delete stops at a file with snapshots. Naming another owner on a create needs what changing the owner needs.

## How it was proven

- **Tests**, then injected faults on a small copy of the tree with `-count=1`, each confirmed to be in the file before its run. For dfs, the tests were written right after the code, not before it, and passed the first time, so the injections are the evidence: 63, of which four broke no test and one did not compile. The tests that were missing were added and all five were rerun and caught. One of them showed that a Contributor could create a file in another principal's name; that now needs the ownership permission. Locks and copies were treated the same way.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the azure and storage packages, and 123 UI tests all pass.
- **Live, locks:** az 2.90.0 and azurerm 4.81.0 (applied, planned clean, destroyed).
- **Live, copies:** azure-storage-blob 12.31.1, `az storage blob copy start` and `start-batch`, and `azurerm_storage_blob` with `source_uri` (applied, planned clean).
- **Live, dfs:** azure-storage-file-datalake 12.26.1 including a 10 MB parallel upload, recursive ACLs, renames, and directory and filesystem SAS; `az storage fs`; azurerm 4.81.0 with a filesystem and two paths with ACLs (applied, planned clean, changed, planned clean, destroyed); Reader, Contributor, Owner and a principal with no role under `--enforce-iam`; and a `--persist` restart.
- **One live step failed and was not rerun:** `az storage fs file download -d down.txt`. az itself treated the missing `down.txt` as a directory and failed on the local disk. The same read works with the SDK.
- **The first Terraform destroy failed** with `DirectoryNotEmpty`. azurerm deletes a path without `recursive`, so a declared `d1/x/y` had left `d1/x`. That is what Microsoft documents. The leftover was deleted by hand and the destroy then finished. Declare each level.
- **Controls unchanged:** `test/storage-sdk` (blob, snapshots, SAS, queue and table) passes, and a copy of `examples/terraform/azure-storage` applies, plans clean and destroys.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 74 | 73 |
| Deferred work | 36, in 16 areas | 34, in 15 areas |
| Known limits | 34 | 35 |
| Findings | 4 | 4 |
| Shipped | 141 | 144 |

The new limit is that a copy finishes at once and its source must be inside this Nimbus. Limit 33, about `suoid`, now says that ACLs are kept and not evaluated.

## What remains

Nothing that was started is half done. **The File service is the next item**, estimated at about 1.1 sessions. Measured 2026-12-19:

- `az storage share-rm create` and `azurerm_storage_share` with `storage_account_id` succeed and plan clean, with nothing behind them.
- On the data plane, every share, directory and file operation is 501.
- `azurerm_storage_share` with `storage_account_name` fails its apply, on `GET {account}.file.../{share}?restype=share`.
- The file SAS waits for the same work.
- az's share commands need `--connection-string`; with a name and key they fail before sending anything.

Left out of dfs, uncounted and in ROADMAP's Shipped entry: the Event Grid events for renames and directories, `x-ms-lease-action` on an append (refused), and structured bodies (refused).

`azurerm_management_lock` takes about 1m50s to destroy, because azurerm reads the missing lock ten times, ten seconds apart. Nothing here can shorten it.

## Disk

**13 Gi** free at the start and **14 Gi** at the end, after `go clean -cache`. `docker volume prune -f` reclaimed 0 B. No container is left, and every server this job started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`8dac657`**, run `50534660584`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **`594b42a`**, the first version of this handoff, run `50535717163`: **failure**, 29 of 30 jobs. `test (windows-latest)` failed on `TestSetPropertiesReplacesThemAll`, "the ETag did not change". It is a fault in Nimbus, not a flake: an ETag was the clock's value, the Windows clock is coarse, and two writes inside one tick got the same ETag, so a stale `If-Match` would have passed. The run before it had passed by timing. An ETag now always rises, pinned by a test that holds the clock still and fails without the fix.
- **The fix and this version of the handoff** are pushed together. Their run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page. The dfs operations have none, because no page gives their actions.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
