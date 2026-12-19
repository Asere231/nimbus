# Handoff — Azure File service

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `c427f6f`, level with `origin/main`.
- **Commits:**
  - `6c5989c`: shares, directories and files
  - `5ba7fda`: who may use a file share
  - `3ca5cb2`: the docs and counts
  - This handoff's own commit. Its hash is in the final report.

## What the job was

Every File service request answered 501, and a share existed only as an ARM record. Bryan approved building the service as measured.

| | What it does now |
| --- | --- |
| Shares | Create, list, properties, metadata, quota, tier, stored policies, usage, snapshots (200 at most), leases, delete. One share whether ARM or the data plane made it. `az storage share-rm` also reads, makes and deletes snapshots |
| Directories and files | Create, list in pages, properties, metadata, ranges, range differences since a snapshot, rename, copy, leases, delete. Names ignore case. A file is kept as the ranges written |
| Copies | File to file, blob to file, file to blob, and Put Range From URL |
| Access | Service SAS for a file or a share, stored policy, account SAS, user delegation SAS (also bound to one user), bearer token with `x-ms-file-request-intent: backup`. Roles decide under `--enforce-iam`. Nine Storage File roles added |
| Persistence | Everything survives a `--persist` restart |

**Refused by name:** NFS, root squash, provisioned throughput, file attributes and permissions other than the defaults, hard and symbolic links, Create and Get Permission, Restore Share, structured bodies. The defaults pass, because azurerm and the SDK send them on every request.

The code is in `internal/azure/storage/` (`share.go`, `files.go`, `fileops.go`, `filerange.go`, `filecopy.go`, `filelease.go`, `fileauth.go`, `filepersist.go`, `sparse.go`, `smbheaders.go`, `filepath.go`) and `internal/azure/storage_shares.go`.

## Choices no page settles

These are Nimbus's own:

- A share made with no quota has 5120 GiB.
- Explicit creation and write times are kept. List Handles is empty and closing handles closes none.
- A wrong or missing lease id on a write is 412. Reading a wrong kind is 404 and changing one is 409.
- The SAS tables leave out leases, handles, ACLs, permissions, setting properties and Rename Directory: reading needs `r` and writing needs `w`. A rename asks for the source as well as the destination.
- A missing backup intent is 400 `MissingRequiredHeader`.
- A copy finishes at once, as a blob's does.

## How it was proven

- **Tests.** The first half's tests were written after its code, not before it. 51 faults were then injected on a small copy of the tree with `-count=1`, each confirmed in the file before its run. 47 were caught the first time. One did not compile and was rewritten. Three broke no test; those tests were sharpened and all three were then caught.
- **SAS layouts** are checked against six tokens that azure-storage-file-share 12.27.1 signed with keys the tests know.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the azure and storage packages, and 123 UI tests all pass.
- **Live, SDK** (azure-storage-file-share 12.27.1): a 9 MB parallel round trip, snapshots and range differences, leases, rename, copies both ways with blobs, quota, tier, policies; then every kind of SAS and five principals under `--enforce-iam`.
- **Live, az 2.90.0:** `storage share`, `directory`, `file` (with `upload-batch`), `share-rm`, the three SAS commands, and a listing with `--auth-mode login`.
- **Live, azurerm 4.81.0:** a share by `storage_account_id` and one by `storage_account_name`, two directories, two files. Applied, planned clean after a `--persist` restart, changed, planned clean, destroyed. A smaller copy with `storage_use_azuread = true` applied, planned clean and destroyed.
- **Controls unchanged:** `test/storage-sdk/check.py` passes; a copy of `examples/terraform/azure-storage` applies, plans clean and destroys; blob put, get, snapshot, lease and delete work.

Two faults were found by running it live: List Handles without an `Entries` element crashes the SDK (Microsoft's page calls it `HandleList`), and ARM accepted share names the data plane refuses. Two were found by tests: data-plane shares were missing from ARM's list, and `PUT /{share}/{file}?restype=share` made a share.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 73 | 73 |
| Deferred work | 34, in 15 areas | 33, in 14 areas |
| Known limits | 35 | 36 |
| Findings | 4 | 4 |
| Shipped | 144 | 145 |

The new limit is that no share can be mounted: there is no SMB or NFS server. Share soft delete is now part of the Blob storage item, at about 0.5 sessions: ARM reports Azure's default of 7 days while a delete is final.

## What remains

Nothing that was started is half done. Three things were seen and not built:

- **ARM's container list misses containers made on the data plane.** Measured: `az storage container list` shows two containers and `az storage container-rm list` none. The mirror parents them to the account, not to `blobServices/default` (`mirrorDataPlaneContainer` in `internal/azure/storage.go`). Shares had the same fault while being built and do not now. It is about one line and a test. It is in CLAUDE.md and not in SHORTCOMINGS' counts; Bryan has not decided on it.
- **A SAS's response-header overrides** (`rscc`, `rscd`, `rsce`, `rscl`, `rsct`) are checked as part of the signature and change nothing in the answer, for blobs and files. Said in ROADMAP.
- **No example uses a file share.** The live Terraform ran from a scratch directory.

Client notes:

- azurerm takes 40 seconds for each `azurerm_storage_share_directory`. All of it is its own wait.
- The Mac's old `storage-preview` az extension makes every share and file command crash. The extension was left alone; the measurements set `AZURE_EXTENSION_DIR` to an empty directory.
- az's share and file commands need `--connection-string`, or `--auth-mode login` with `--enable-file-backup-request-intent`.

## Disk

**13 Gi** free at the start and **13 Gi** at the end, after `go clean -cache`. `docker volume prune -f` reclaimed 0 B. The job started no container, and every server it started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`3ca5cb2`**, run `50551428310`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff's commit** is docs only. Its run is read after the push and reported in the final message.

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
