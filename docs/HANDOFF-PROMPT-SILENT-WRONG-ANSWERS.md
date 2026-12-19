# Handoff — Azure silent wrong answers

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `c9476c9`, level with `origin/main`, with a clean tree.
- **Commits:**
  - `015bdbb`: Key Vault rotation minimums
  - `d4fa020`: blob soft delete and versioning refused by name
  - `ce32b1e`: table `$filter`, types, paging and `$select`
  - `7738f5e`: premium page blob snapshot rules
  - `523079f`: the SAS beside a bearer token, and the identities a SAS names
  - `77817a2`: the docs and counts
  - This handoff's own commit. Its hash is in the final report, not guessed here.

## What the job was

Five Azure features answered success and did nothing, or answered wrongly, with no error. Bryan approved refusing the first by name and building the other four. Each was measured before any edit, with az 2.90.0, azurerm 4.81.0, azure-storage-blob 12.31.1 and azure-data-tables 12.7.0.

| # | What it did before | What it does now |
| --- | --- | --- |
| 1 | Six blob settings (blob and container soft delete, versioning, change feed, point-in-time restore, last-access tracking) answered 200 and did nothing. `DELETE ?versionid=` deleted the live blob | Turning one on is 400, naming it, on ARM and on the data plane. Off still passes. `versionid` and `comp=undelete` are 400 |
| 2 | Table `$filter` knew `eq` and `and`. `gt` and `ne` returned everything, `or` nothing | The whole documented grammar. A bad filter, or more than 15 comparisons, is 400 |
| 3 | A key rotation policy of one second was accepted | Seven days from creation, seven before expiry, 28 days of validity; 400 under them. Notify is untouched and saved policies still load |
| 4 | 101 snapshots of a premium page blob were taken and read | 100 at most and one per ten minutes (409), and no Get Blob on a snapshot (400). Page blobs in Premium accounts only |
| 5 | Any bearer token made Nimbus ignore the SAS in the URL: the wrong user got in, and so did an altered signature | The SAS is always judged. `sduoid`, `skdutid` and `saoid` decide; `suoid` is refused by name and is a Known limit |

Found beside item 2 and fixed with it, as approved: property types were lost on read, and `$top`, `$select` and the filter on the list of tables were ignored. One more was fixed there: a key that was empty, or held a comma or a quote, made a read of one entity return the whole table.

## Choices no page settles

These are Nimbus's own, and are stated in the code and in ROADMAP:

- A property an entity lacks matches nothing, `ne` included. So `x ne 1` skips an entity without `x`, while `not (x eq 1)` matches it.
- A constant of another type matches nothing. Int32, Int64 and Double compare as numbers.
- `not n eq 1` without brackets is refused, and so is any `$` option Nimbus does not know.
- The premium interval runs from the newest snapshot still there, so deleting that one also clears the wait.
- The error codes for the SAS identity checks, and `FeatureNotImplementedByNimbus` on ARM.

## How it was proven

- **Tests first**, then injected faults on small copies of the tree with `-count=1`, each confirmed to be in the file before its run. Every injection kept in the final set is caught. Ten or so were missed on the first pass; the tests were strengthened, or the code was found to be redundant and removed.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the storage and keyvault packages, 123 UI tests and `go test ./internal/core/` all pass.
- **Live, Python SDKs:** every row above, before and after, including the right user, the wrong user, no bearer token, an altered signature, and a user of another tenant with the account setting off and then on. Under `--enforce-iam`, a `saoid` token was refused for a Storage Blob Data Contributor and honoured for a Data Owner. No client option makes a `saoid`, so that token was signed by hand.
- **Live, az:** table queries with `gt`, `ne`, `or` and `not`, a bad operator, `--num-results`, and the refusals of soft delete and undelete.
- **Live, Terraform:** an apply with versioning on fails, naming the setting. With the settings off, a typed table entity and a rotation policy, the apply succeeds and the next plan has no changes.
- **Controls unchanged:** blob upload, download and delete, snapshots, copy, leases and table batches. Both repository harnesses, `test/storage-sdk` and `test/keyvault-sdk`, pass.
- **Not shown live:** the cap of 100 premium snapshots. At one every ten minutes it takes over sixteen hours, so a unit test with a set clock proves it. The live run met the ten-minute rule.

## Found and not built

All are recorded in ROADMAP's Shipped entry for this job and none is in the count of 72:

- **`azurerm_storage_table` cannot be created.** azurerm refuses Nimbus's 201. The line that answers it is older than this job, and no example uses the resource. The likely cause is a `Prefer: return-no-content` header that Nimbus never reads; that was not measured. It looks like a small job.
- **A bearer token with no SAS beside it is not judged** on blob, queue or table. An expired one and the word `junk` both read a blob. It belongs with the storage `dataActions` item.
- **A Premium account takes a block blob**, and a copy onto a premium page blob that has snapshots is not refused.
- **azurerm drops an `Edm.DateTime` property** when it reads an entity back, so a configuration with one never plans clean. That is the provider's behaviour; its own log text says `unexpected @odata.type`.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 75 | 72 |
| Deferred work | 39, in 19 areas | 35, in 16 areas |
| Known limits | 32 | 33 |
| Findings | 4 | 4 |
| Shipped | 139 | 140 |

## What remains

Nothing in this job is half done. Soft delete and versioning stay deferred, and are about three sessions to build: blob soft delete 1, container soft delete 0.5, versioning 1.5. They can be built one at a time. Every other Intake item waits until Bryan picks it. Two still give an over-generous answer in silence:

- the bearer token with no role on the storage data plane;
- an AWS role's permissions boundary and an `AssumeRole` session policy.

## Disk

**12 Gi** free at the start and **12 Gi** at the end. `docker volume prune -f` reclaimed 0 B. No container was started, and every server this job started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`77817a2`**, run `50494664126`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff** is pushed as its own commit. Its run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with az, Terraform and the SDKs, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, run `go test ./internal/core/` before committing docs, and push only at the end.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
