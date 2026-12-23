# Handoff — the Nimbus tier: `nimbus run`, conditions on Azure role assignments, loose bugs

Written 2026-12-23 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `4627599`, level with `origin/main`.
- **Commits:**
  - `afdc1b4`: the visualizer's tabs
  - `cf933f6`: `from_blob_url`, a test and the explanation
  - `8481a61`: `nimbus run`
  - `373e8ad`: the condition language
  - `507ed5a`: conditions on blobs and queues
  - `9b42d52`: conditions on role assignments, and the new role
  - `04ef7c1`: `nimbus can` and the inspector
  - `984a53d`: what the code review found
  - `4950a34`: documentation
  - `996d343`: a role assignment is not a resource of its group
  - The last commit: this handoff

## What the job was

Bryan set the order of the remaining work on 2026-12-23: Nimbus itself first, then AWS, and GCP last. This job was the first tier: the `nimbus run` wrapper, conditions on Azure role assignments, and two loose bugs. He approved the plan as written.

## What was built

**`nimbus run -- terraform apply`.** The timeline used to guess where a run begins and ends from gaps of 30 seconds. The wrapper marks both moments, so a command is exactly one run, with its name and exit status, listed even when it changed nothing. The command keeps its terminal, its input and output, Ctrl-C and its status. If Nimbus is not running, the command is not run. Two wrapped commands at the same time are one run under both names, because nothing says whose request is whose. Everything not wrapped is still inferred. The mark is an ordinary event, so it survives a restart with `--persist`. The code is in `internal/core/runmark.go` and `cmd/nimbus/run.go`.

**Conditions on Azure role assignments.** A grant with a condition used to be refused. It is evaluated now: "this role, but only in container docs", "only blobs tagged Project=Cascade", "may assign these two roles and no others".

- `internal/azure/abac` is the language, from Microsoft's page. All 64 complete example conditions on the Microsoft pages that were read parse; that was a one-time check and is not in the repository.
- `internal/azure/storage/rbacfacts.go` describes a blob or queue request to a condition, on both the blob and the dfs endpoint, for a bearer token, a user delegation SAS and a copy's source.
- `internal/azure/authz_conditions.go` does the same for writing and deleting a role assignment, directly and in a template.
- The built-in role made for this, Role Based Access Control Administrator, is in the catalogue.
- `nimbus can` and the inspector answer from the resource asked about. Where only a request could tell they say UNKNOWN and name the attribute.

`docs/IAM.md` has a section with an example and what surprises people.

**Tabs.** `/api/info` listed two listeners that are not clouds, `azure-http` and `aws-tls`, and each drew an empty tab. They are not listed now, and they still answer.

**`from_blob_url`.** The 403 noted in `docs/HANDOFF-PROMPT-REMAINING-AZURE.md` is the client's doing. The Python SDK (azure-storage-blob 12.31.1) takes any hostname containing `localhost` for the Azurite emulator and sends the container twice. Nimbus cannot correct it, because the doubled path is also the address of a real blob. A SAS for the whole container is the trap: the upload succeeds and writes a stray blob. `docs/TROUBLESHOOTING.md` explains it and a test pins what Nimbus answers. The JavaScript SDK and Python's other `from_..._url` calls build the right URL.

## Choices that are Nimbus's, because no page states them

- A comparison with something that is not there is neither true nor false. A blob without the tag does not meet a condition about the tag, whichever way round it is written. `Exists` allows for it.
- An empty list is a real answer: a listing that includes nothing satisfies "does not include metadata".
- AND and OR mixed without parentheses are refused. Microsoft calls it ambiguous and says to add parentheses.
- A condition that cannot be read is refused when it is written, with 400 `InvalidRoleAssignmentCondition`. The two sentences are Microsoft's; the status, the code and the detail after them are not. `conditionVersion` must be `2.0`.
- Changing the role of an existing assignment answers with the same code as changing its principal.

## Left out

- **Refused by name, where they decide:** a principal's custom security attributes, the subnet and the private endpoint a request came through, and encryption scopes. Nimbus holds nothing to answer them with. They are part of an existing Known limit.
- `isPrivateLink` is always false.
- In a template, a role or a principal that only another resource's outcome could tell meets no condition, so a delegated administrator is refused there.
- Conditions on GCP bindings are still stored and not evaluated. They are the other half of the same Intake item, so Policy evaluation still counts 2.

## Counts

`docs/SHORTCOMINGS.md`: 63 in total, from 64. Deferred work 25, from 26, in 10 areas, from 11. Known limits 36 and findings 2, unchanged.

## Code review

The review ran on the whole diff, about 3,400 added lines, twice over, and found 11 faults. The tool reports no token cost, so none is given. All 11 were real, and all are fixed test-first. None was judged not to be a bug.

1. Writing over a role assignment could give it another role or principal, which removed an Owner from under a condition on deleting. Azure refuses it, and now Nimbus does (400 `RoleAssignmentUpdateNotPermitted`).
2. A copy that takes its source's tags got round a condition on tags being written.
3. A second `include` parameter of a listing was not seen by a condition.
4. A blob prefix's leading slash was hidden from a condition.
5. Extra slashes hid a dfs directory from a condition.
6. The inspector's first three checks ignored what the resource says, and disagreed with `nimbus can`.
7. `nimbus can` answered for attributes that a table or file action does not have.
8. An Event Grid delivery made with an identity gave conditions nothing to go on, and was refused as "not met".
9. `nimbus run` undid `nohup`, so closing the terminal killed the command.
10. Copying a blob's tags needed no permission to read or write tags. This one was older than the job.
11. The default name of a run could hold a password given as a plain word. It stops after one word now.

**Found by the live proof, and fixed:** a role assignment was listed as a resource of its group. azurerm waits for that list to be empty before it deletes a group, so an assignment made with az held a `terraform destroy` for ever. It was older than the job. That Azure keeps the two apart is taken from Microsoft's Resource Graph reference, which has role assignments in a table of their own; it was not measured against Azure.

## What was checked

- **Tests:** `gofmt` and `go vet` are clean, `go vet` for Windows too. Every Go package passed. The whole of `internal/azure` passed under `-race` in four parallel parts, and so did `internal/core`, `internal/ui`, `internal/authz` and `cmd/nimbus`. All 126 UI tests passed. The tests that need a real Docker daemon were not run on the Mac; CI runs them.
- **Teeth:** injections for each part on a small copy of the tree, with `-count=1`, each confirmed in effect. Those that broke no test at first led to a new assertion or a corrected injection, and all of them break a test now.
- **Live, under `--enforce-iam`,** with az 2.90.0, azurerm 4.81.0 and azure-storage-blob 12.31.1:
  - Terraform applied an assignment with a condition and planned clean, created it again with another condition, planned clean after a `--persist` restart, and destroyed to nothing with an extra az-made assignment on the group.
  - A limited principal read the container it was allowed and was refused the other, with az and with the SDK. Reads by tag, listings and tagged uploads were decided by their conditions.
  - A delegated administrator could assign Storage Blob Data Reader and not Owner, and could delete what it had assigned.
  - Both kinds of unreadable condition were refused through az with Microsoft's sentences.
  - `nimbus run` wrapped the applies and the destroy, passed on Ctrl-C from a real terminal once and kept the command's exit status, and refused with Nimbus down. The timeline and the tabs were looked at in the browser.
  - The two hidden listeners still answered.
- **The controls are unchanged:** blob put, get and delete, snapshots and leases, with a key.
- **Not proven live:** conditions on queues, a condition inside a template, and an Event Grid delivery under a condition. Tests cover them.

## Disk

**10 Gi** free at the start, 7.9 Gi at the lowest, and **11 Gi** when the work was pushed. `go clean -cache` was used, and `docker volume prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, kept. This job started no container and made no volume. Trash was not emptied; that is Bryan's.

## CI

The run on `996d343` (`51432101845`), which holds all the code and documentation of this job: 30 of 30 jobs passed, `test (macos-latest)` and Windows among them. Nothing was rerun.

The final message reports the run on the last commit.

## What remains

Nothing that was started is half done. The Nimbus tier is finished. No Azure area has deferred work. The tiers left, in Bryan's order:

1. **AWS:** S3 (2 items), Lambda (2), CloudWatch Logs (1), EKS (2), and S3 ACLs under Policy evaluation.
2. **GCP:** Cloud Run (5), Pub/Sub (4), Cloud Storage (4), GCP OAuth (2), GKE (1), and conditions on bindings under Policy evaluation.

`docs/SHORTCOMINGS.md` has the table and `docs/ROADMAP.md`, under Intake, the detail.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space at the start, at each part and at each commit, by the rule in `CLAUDE.md`, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Run a code review on the whole diff before the push, fix true findings test-first, and report what it found. A second look found four faults that the first had missed.
- Run `go test -race` on the whole of `internal/azure`, in parallel parts.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new Azure type with a hook needs a badge in `types-azure.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
