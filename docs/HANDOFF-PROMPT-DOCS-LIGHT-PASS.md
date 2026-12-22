# Handoff — a light documentation pass

Written 2026-12-22 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `a89177a`, level with `origin/main`.
- **Commits:**
  - `5d43f34`: every documentation change
  - This handoff's own commit. Its hash is in the final report.

## What the job was

A light pass over the documentation, not a rework. The docs are kept current job by job, and this checked for what had expired anyway. Bryan approved a list for the first part, and asked for `CLAUDE.md` and `docs/ROADMAP.md` to be read through, with anything extra reported before it was changed. The read found 16 more items, and Bryan approved all of them.

No code was changed, and nothing was run live against Nimbus.

## What was fixed

Each claim was checked against the code, or against the later ROADMAP entry that replaced it.

| File | What changed |
| --- | --- |
| `README.md` | The Go version (1.24), the data planes, GCP OAuth, Cloud Functions, the example lists and the KQL paragraph. The "Not yet" list is now a link to SHORTCOMINGS. The diagram has GCP. The documentation table has LIMITATIONS and SHORTCOMINGS. "Verifies no signatures" now says that Nimbus does not verify who a caller is |
| `CLAUDE.md` | About 35 facts corrected or dated, among them: data actions, the ADLS endpoint and its directories, container app system logs and scaling, DynamoDB expressions, S3 history, log events across a restart, the engine list, role counts, lifecycle rules, Microsoft Graph, copies between accounts and from a URL, and that jobs since M28 arrive as pasted briefs |
| `docs/LIMITATIONS.md` | The post-quantum key exchange, the claim about one image, and the list of what is verified. Two wrong claims are kept in its last section, "Claims that were wrong" |
| `docs/ROADMAP.md` | Six claims that were false are corrected in the text. "Leaves out" items that were built later carry a date. An empty bullet in Phase 5 is gone |
| `docs/SHORTCOMINGS.md` | Finding 3 is swapped; see "Counts" |
| `docs/prompts/README.md` | Its table stopped at M17 and now goes to M28 |
| `examples/bicep/README.md` | It uses the combined CA bundle, after the command that writes it |
| `docs/CHANGELOG.md` | An entry under Unreleased |
| `docs/` ARCHITECTURE, CLI, CLIENTS, CROSS-CLOUD, GCLOUD, IAM, INSTALL, OFFLINE, README, RESOURCES and TROUBLESHOOTING | Smaller corrections of the same kind |

The six false claims in ROADMAP:

1. OAuth scopes were "recorded, never checked". They have been checked since 2026-12-08.
2. Importing a Key Vault key was refused. It has been served since 2026-12-15.
3. A page blob's sequence number was never used in a condition. It has been since 2026-12-15.
4. The file service had no SAS. It has had one since 2026-12-19.
5. An Azure principal with no role assignments was unrestricted. Under `--enforce-iam` only the default identity is.
6. Credential expiry was not enforced. It has been since 2026-12-15, except for a Lambda's own credentials, which carry no deadline.

Handoffs, older CHANGELOG entries and dated measurements were left as they were, because they are history.

## How far the reading went

- The pages a reader starts from, `CLAUDE.md`, and ROADMAP's Shipped, Known limits, Intake and "Reading CI" sections were read in full.
- A claim was checked against the code when it looked doubtful, not every claim one by one. Some may still be out of date.

## Counts

Nothing was built, so the totals are unchanged.

| | Before | After |
| --- | --- | --- |
| Total | 67 | 67 |
| Deferred work | 28, in 12 areas | 28, in 12 areas |
| Known limits | 36 | 36 |
| Findings | 3 | 3 |
| Shipped | 165 | 165 |

One of the three findings was swapped, as Bryan approved. The stale "still unfixed" note in `CLAUDE.md` went out, because it had been fixed. In its place is a fault in the k3s engine: `WaitForNodes` (`internal/engines/k3s/reattach.go`) does not notice that the cluster's container has exited, so it waits five minutes and blames the nodes. It was seen twice in CI, on 2026-12-16 and 2026-12-22.

## Found, reported, not fixed

- **Queue Update Message is not served.** `PUT /{queue}/messages/{id}` answers 400. ROADMAP says so inside the queue SAS entry, but SHORTCOMINGS does not list it, so it is not in the 67.
- **Some Azure types have no visualizer badge:** Event Grid, Traffic Manager, API Management, locks, management groups, diagnostic settings and storage management policies. `docs/RESOURCES.md` lists them as prose, because its tables must match the badge tables.
- **`nimbus help` omits `gcp install-auth-plugin`**, though `docs/CLI.md` says it is listed.
- **`README.md`, Permissions section**, says that any access key that is not a session key or a name is the account root. A temporary (`ASIA`) key that matches no role is not: it has no permissions. This was noticed after the approval, so it was not changed.

## Checks

- `go test ./internal/core/` and `go test ./internal/aws/`, which hold the documentation guards, passed before the commit.
- `gofmt -l .` and `go vet ./...` were clean, the full `go test ./...` passed, and all 123 UI tests passed.
- One date in ROADMAP was corrected after the full run. The whole of `internal/core` was run again after it, and a selection of tests in `internal/aws`.
- `go test -race` was not run locally. No Go file changed, and CI runs it.

## Disk

**11 Gi** free at the start and **11 Gi** at the end, after `go clean -cache` and removing this job's scratch files. `docker volume prune -f` and `docker system prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, kept. No container and no volume is left. The `uv` and `npm` caches and `~/Library/Caches` were not cleared. Trash was not emptied; that is Bryan's.

## CI

The run on the pushed commit is reported in the final message, read by its `headSha`, with each job's conclusion and step count.

## What remains

Nothing that was started is half done. The four items under "Found, reported, not fixed" wait for Bryan's decision.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them. Most of what this pass found in ROADMAP had expired that way.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
