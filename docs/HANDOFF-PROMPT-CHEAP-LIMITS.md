# Handoff — Known limits that were cheap to lift

Written 2026-12-24 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `77b493d`, level with `origin/main`.
- **Commits:**
  - `36bde45`: a CI check of version 2 signed URLs, made by Google's own library
  - `c4b91a3`: a null in an Azure PATCH removes the field
  - `9c8765d`: a Managed HSM is refused by name
  - `0819a84`: 41 AWS managed policies
  - `28c248c`: a copy from another account is pending, and can be aborted
  - `05775fa`: POSIX ACLs decide, and `suoid` is honoured
  - `36de43e`: three faults of a pending copy, found in review
  - `6ffdf80`: documentation
  - The last two commits: a CI check that did not wait for DNS, and this handoff

## What the job was

Eight Known limits were measured to see which were cheap to lift. Bryan approved six pieces of work for the Mac: V2 signed URLs, an explicit null, a refusal for Managed HSM, more AWS managed policies, the pending copy, and POSIX ACLs. Showing the Kubernetes system namespaces was left for Windows, together with the visualizer redesign. Secret rotation is blocked, and random bytes from a Managed HSM were not built.

## What was built

**V2 signed URLs.** They were already verified: the GCP tier had built them, and the limit had been left on the page by mistake. What was missing was a client that makes one. `test/gcs-sdk/check.py` uses `google-cloud-storage`, which signs version 2 unless told otherwise, and a CI step runs it.

**An explicit null.** In a PATCH, a null removes the field, as Azure's REST API guidelines say. That includes a site's `config/web`. A null for `id`, `name`, `type`, `location` or `properties` is refused. A fault was found with it and fixed: a second patch of `config/web` could write old settings back over newer ones.

**Managed HSM.** Creating one stored a resource that read Succeeded and had no address. It is refused by name now, and so are its children.

**AWS managed policies.** 41 are bundled, from six, each with AWS's own version and dates. `get-policy-version` and `list-policies` answer accordingly.

**Blob copies.** A copy from another account, or from a file, answers `pending`, and its bytes are copied in the background. Nothing is slowed for it. Changes to the destination are 409 while it is pending. Abort Copy Blob works. A normal stop waits for copies, and one that was killed is carried out again at the next start.

**POSIX ACLs.** On an account with a hierarchical namespace, an ACL can grant what no role does, and never takes away what a role gives. `suoid` on a user delegation SAS has that user's ACLs checked before every operation.

## Choices that are Nimbus's

- A copy inside one account finishes before it is answered; any other is pending. Microsoft documents both answers and does not say when each applies.
- Copying a blob that a copy is still writing is 409. No page speaks of it.
- Acts that Microsoft's ACL table does not list (metadata, leases, renames, a recursive listing) follow Nimbus's reading of the same rules. What is not known, an ACL does not grant.
- Microsoft's text and its algorithm disagree about the mask and the "other" entry. The algorithm was followed, which is the stricter one.

## Left out

- Microsoft Entra groups do not exist in Nimbus, so an ACL entry for a group matches nobody. This refuses what Azure might allow, never the reverse.
- `nimbus can` and the visualizer's inspector answer for roles alone, not for ACLs.
- `ReadOnlyAccess`, `SecurityAudit`, `ViewOnlyAccess` and `CloudWatchFullAccessV2` are not bundled, because they are too long for a person to read. An unbundled policy refuses and names itself.
- Every copy of a file into a file share still finishes at once.
- **Seen and not changed:** checking whether an HSM's name is free still gets a general answer.

## Two reasons that were wrong

- "No client here emits V2" was true of gcloud only.
- "`az` has no command for `/rng`" was wrong: az 2.90.0 has `az keyvault key random --hsm-name`, for a Managed HSM alone. The limit stands with a corrected reason.

Both are in the list of wrong claims in `docs/LIMITATIONS.md`.

## Counts

`docs/SHORTCOMINGS.md`: **34** in total, from 38. Known limits **32**, from 36. Deferred work 0 and findings 2, unchanged. The copy limit stays and is shorter: a source must be inside this Nimbus. ROADMAP has 197 Shipped entries, from 192.

## Code review

The review looked twice at the whole diff before the push. It found 3 faults, all in the pending copy. All are fixed, each with a test that failed first. The tool reports no token cost, so none is given.

1. A copy that ended after its account was deleted wrote the account back to disk, so it was there again after a restart.
2. A restart left a copy in a soft-deleted container pending for ever.
3. A blob that a copy was still writing could be copied itself, as an empty blob and a success.

**Judged not a bug:** the bytes of a source page blob are taken when the copy starts, because pages are written in place; a changed source fails the copy anyway.

## What was checked

- **Tests:** `gofmt` and `go vet` are clean, for Windows too. `internal/azure` (839 tests), `internal/azure/storage` and `internal/aws` (736 tests) pass, also under `-race`. So do the core, the command, GCP, authorization, SSH, PKCS#12 and UI tests (126).
- **Teeth:** the guards in the new code were switched off one at a time while the tests ran, on a small copy of the tree. Those that no test noticed got a test, or were judged equivalent or defensive.
- **Live, with az 2.90.0 and its own SDKs:** a null through `az rest`; a refused Managed HSM; copies in one account and between two; a 200 MiB copy seen pending, one aborted, and one killed with `kill -9` that ended whole after the restart; ACLs and `suoid` under `--enforce-iam`, each allowed and refused.
- **Live, with azurerm 4.x:** a blob whose `source_uri` is in another account was applied, planned clean and destroyed.
- **Live, with aws-cli 1.40.33 and aws provider 5.x:** two managed policies found and attached, a clean plan, a read allowed and a write refused through them, and all destroyed.
- **Live, with google-cloud-storage:** all 20 checks of signed URLs passed.
- **The controls are unchanged:** blob put, get and delete, snapshots and leases with az.
- **Not run live:** the three review fixes, which have unit tests only; nothing was run on Windows.

## Disk

**9.5 Gi** free at the start, 7.8 Gi at the lowest seen, and **8.4 Gi** at the end. `docker volume prune -f` reclaimed 0 B. No container of this job is left, and its scratch servers and files were removed. The uv cache was not cleared, as asked. Trash was not emptied; that is Bryan's.

## CI

The run on `6ffdf80` (`51629820472`), which holds all the code and documentation of this job: 28 of 30 jobs passed, Windows and the new signed-URL step among them.

- `test (macos-latest)` was cancelled with 0 steps, the known shortage of runners. It was left as it is, as Bryan asked.
- `terraform gcp-gke` failed. A pod asked for `metadata.google.internal` about a second after the new cluster's CoreDNS had started, and got no answer. This job changed no GCP or k3s code, and the check had passed on the two runs before. The check now asks until the name is there. The new loop was tried on the Mac in a container whose name appeared late; the whole job runs only in CI. The steps after the failed one (Cloud Run, Pub/Sub and traffic splitting) were skipped on that run.

The final message reports the run on the last commit.

## What remains

- **On Windows, with the visualizer redesign:** a switch that shows the Kubernetes system namespaces. Size small to medium. The server filters them in `internal/engines/k3s/watchstream.go` and `watch.go`. While hidden they must also stay out of the activity feed, the replay and the counts. It would bring Known limits to 31.
- **The macOS CI job** is to be rerun when Bryan says so.
- No deferred work is left on any cloud. The page holds 32 decisions, each with the condition that would reopen it, and 2 findings: no Postgres server runs, and two checks cannot run on Windows.

Bryan has set aside three things, which are not to be started without him: the visualizer redesign (on Windows), a Postgres engine, and the WAF and Fraud decisions.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space at the start, at each part and at each commit, by the rule in `CLAUDE.md`, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Set `HTTPS_PROXY=http://127.0.0.1:9` around gcloud and Terraform for GCP, so that no call can leave the machine, and never run `gcloud run services logs read`. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- When something refused becomes served, look in `.github/workflows/ci.yml` for a step that expects the refusal.
- Run a code review on the whole diff before the push, fix true findings test-first, and report what it found. Look twice.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, take its Known limit off the page in the same job, and look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new type needs a badge in its cloud's `types-*.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- If work is deferred again, give its area a row in SHORTCOMINGS' table (`| **Area** | items | what |`) and change the totals and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
