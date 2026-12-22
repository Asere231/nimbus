# Handoff — four loose ends: queues, badges, help, README

Written 2026-12-22 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `c19bbd2`, level with `origin/main`.
- **Commits:**
  - `2513f9b`: the queue service
  - `9339df9`: the visualizer badges and `docs/RESOURCES.md`
  - `d91480c`: `nimbus help`
  - `a634a3b`: README, CLAUDE.md, ROADMAP, SHORTCOMINGS, IAM and CHANGELOG
  - This handoff's own commit. Its hash is in the final report.

## What the job was

The previous job, a documentation pass, reported four small faults without fixing them. This job fixed those four and nothing else. Bryan approved the plan, including the extra queue faults that the sweep found.

## 1. The queue service

`PUT /{queue}/messages/{id}` answered 400. The sweep of the other queue operations found more, measured before any edit with az 2.90.0, azure-storage-queue 12.16.0b1 (the copy inside az) and azurerm 4.81.0. The rules are from Microsoft's page for each operation, read 2026-12-22.

| Operation | Before | Now |
| --- | --- | --- |
| Update Message | 400 | 204, with a new pop receipt and a new visibility time. The text changes only if the request has a body. An old receipt, or an unknown message, is 404 `MessageNotFound` |
| Set Queue Metadata | 204, changed nothing, and made the queue if it was missing | Replaces the metadata on the data plane and in ARM. A missing queue is 404 |
| Get and Set Queue ACL | Set answered 204 and kept nothing; reading it crashed az and the SDK | Up to five stored access policies, saved with `--persist` |
| A queue SAS with `si` | Refused by name | Its permissions and expiry come from the queue's stored policy |
| `messagettl=-1` | The message was gone at once | It never expires, and reads as the year 9999 |
| Create Queue again with other metadata | 204 | 409 `QueueAlreadyExists`. Identical metadata is still 204 |
| List Queues | Ignored `maxresults`, `marker` and `include=metadata` | Pages, and returns metadata when asked |
| Times and counts outside Azure's limits | Accepted | 400 `OutOfRangeQueryParameterValue` |
| A message over 64 KiB | Accepted | 400 `MessageTooLarge` |
| A bad queue name | Accepted | 400 `OutOfRangeInput` |

The cause of most of it was one line: every PUT on a queue was read as Create Queue, whatever its `comp` said.

The code is in `internal/azure/storage/queue.go` and the new `queuemessages.go`. The stored policies reuse the table service's code. A SAS still needs both `u` and `p` for Update Message, and no SAS reaches the ACL. The two ACL permissions have rows in `internal/azure/testdata/iam_checked.json`.

**Left out:**

- Get Queue Service Stats. The SDK asks the real `{account}-secondary.queue.core.windows.net`, so the request never reaches Nimbus.
- ARM does not check a queue's name.
- The code for a missing `popreceipt` or `visibilitytimeout`, `MissingRequiredQueryParameter`, is Nimbus's choice. Microsoft's page only says that both are required.

## 2. Visualizer badges

Twenty Azure types now have a badge: eleven of Event Grid's, four of Traffic Manager's, and API Management, locks, management groups, diagnostic settings and storage lifecycle policies. The portal settings and tenant access that an API Management service makes for itself are hidden, so a service is one card and not five.

`docs/RESOURCES.md` lists the twenty in its table, in place of the prose list. A new test, `TestEveryHookedTypeHasABadge`, asks for a badge on every Azure type that has a hook, or a stated reason for having none.

## 3. `nimbus help`

It lists `gcp install-auth-plugin`, the only command that was missing. `gcp auth-token` stays out, because only the installed plugin calls it. `TestTheHelpListsEveryCommand` compares the help with the commands the program dispatches, in both directions.

## 4. README

The Permissions section now says that a temporary (`ASIA`) key matching no role has no permissions. Any other unknown key is still the account root.

## Counts

| | Before | After |
| --- | --- | --- |
| Total | 67 | 67 |
| Deferred work | 28, in 12 areas | 28, in 12 areas |
| Known limits | 36 | 36 |
| Findings | 3 | 3 |
| Shipped | 165 | 166 |

None of the four was ever in the 67, so the total does not move.

## Tests and teeth

- The badge test and the help test were run and seen to fail before the fix. The queue tests were written before the code, but they did not compile against the old code, so they were not seen failing one by one. The injections below stand in for that.
- 51 injections on a small copy of the tree, each confirmed in effect, with `-count=1`. 47 broke a test. The other four:
  - Update Message's seven-day limit was hidden behind the check against the message's expiry. A test with a message that never expires was added.
  - Removing the metadata key from ARM when it is empty did nothing, so that code was deleted.
  - Allowing `messagettl=-2` changes nothing, because the check of the delay against the lifetime refuses it anyway.
  - One injection did not compile. It was written again.
- Six more injections after that, and all six broke a test.
- `gofmt -l .` and `go vet ./...` clean, every Go package passed, and all 124 UI tests passed. `go test -race` passed on `internal/azure` and the packages under it.

## Live proof

On the built binary, with `--persist`:

- **SDK and az:** every row of the table above, except that the SDK itself refuses a peek of 33 messages before sending it. Update Message was driven by both, with an account key and with SAS tokens: `up` works, `u` alone is 403, a token with `si` works and stops working when the policy is removed.
- **Terraform:** `azurerm_storage_queue` declared both ways, by account name and by account id. Apply, plan clean, change the metadata, plan clean, restart, plan clean, destroy.
- **Restart:** the metadata, the ACL, the updated text and the 9999 expiry were all still there.
- **Controls:** blob put, get and delete, a snapshot, and a write refused by a lease gave the same results before and after the restart.
- **Badges:** one resource was made of 18 of the 20 types, and the graph was looked at in a browser. Traffic Manager's Azure and nested endpoints were not made.

No container was started by this job.

## Found, reported, not fixed

- The visualizer shows a tab called `azure-http` beside Azure. It is the plain HTTP listener that the container registry's token service needs, not a cloud. `/api/info` lists it among the clouds, and the tabs come from there.

## Disk

**11 Gi** free at the start, 9.7 Gi at the lowest reading, and **11 Gi** at the end, after `go clean -cache` and removing this job's scratch files. `docker volume prune -f` and `docker system prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, kept. No container and no volume is left. The `uv` and `npm` caches and `~/Library/Caches` were not cleared. Trash was not emptied; that is Bryan's.

## CI

The run on the pushed commit is reported in the final message, read by its `headSha`, with each job's conclusion and step count.

## What remains

Nothing that was started is half done. The `azure-http` tab waits for Bryan's decision.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new Azure type with a hook needs a badge in `types-azure.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
