# Handoff — ARM requests that did nothing and answered success

Written 2026-12-18 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start of the session:** HEAD was `f60b900`, level with `origin/main`, with a clean tree.
- **Commits this session:**
  - `dd010b6`: the code and its tests.
  - `51f4822`: the docs.
  - This handoff's own commit. Its hash is in the final report, not guessed here.

## What the job was

The previous session recorded that `az resource update -n X --resource-type Microsoft.EventGrid/topics` addresses `.../providers/Microsoft.EventGrid//topics/X`, with a double slash, and that Nimbus answered with an empty list, so az changed nothing and exited 0. This job was to measure which commands and types do that, sweep every malformed path that answers success while doing nothing, and fix it. It was narrow on purpose: no reclassification pass, no Intake residual, no WAF and no Fraud decision.

## What was measured before anything was edited

### az 2.90.0, with `--debug`

The SDK's URL template is `providers/{ns}/{parentResourcePath}/{resourceType}/{name}`. A top-level resource has no parent, so the middle is empty. It happens for any top-level type given as `-n X --resource-type NS/type`, and for the `--namespace` form. It was measured on Event Grid topics and virtual networks. `--ids` and `--parent` build clean paths.

| Command | Result before the change |
| --- | --- |
| `az resource show`, `update`, `tag`, `create` | 200 with an empty list, exit 0, nothing done |
| `az resource delete` | 200, exit 0, **the resource stayed** |
| `az resource invoke-action` | 405, exit 1 |
| `az lock create --resource-name` | 404 `ParentResourceNotFound`, exit 3 |
| `az lock list --resource-name` | an empty list, exit 0 |

### The router, with every method on 33 path shapes

There were two causes:

1. **The empty segment was kept.** The segments after `providers/{ns}` are type and name pairs. One extra segment makes the count odd, and an odd count reads as a collection.
2. **A collection answered any method except POST with its list.** This needed no slash: `DELETE .../virtualNetworks` answered 200 and did nothing. The subscription, `/resources`, `/locations`, `/providers`, `/resourceGroups` and management group listings did the same.

Also found: `PUT /subscriptions//resourceGroups/x` answered 201 and stored a group with no subscription.

What real ARM does with these paths was **not** measured, because Nimbus never calls real cloud endpoints. az's own help documents `az resource delete -g ... -n MyVm --resource-type "Microsoft.Compute/virtualMachines"`, which is the form that builds the double slash.

## What was built (approved by Bryan before editing)

- **`internal/azure/ids.go`:** `armSegments` drops the one empty segment directly after `providers/{ns}`, at each `providers` in the path. `parseTarget` uses it, so routing, authorization, the activity log and Event Grid resource events all see the same resource. `hasEmptySegment` finds any other empty segment, and `parseTarget` refuses those paths.
- **`internal/azure/arm.go`:**
  - Any other empty segment is **400** `InvalidResourcePath`, naming the path. It is not closed up, because it is a name that was left out: `virtualNetworks//subnets/s` would otherwise address a network called "subnets".
  - `readOnlyPath` makes a PUT, PATCH or DELETE on a collection **405** `MethodNotAllowed`, naming the method and the path. On listings that take no action, POST is refused too. POST actions on collections, groups and providers stay.
- Leading and trailing slashes are still trimmed, as before.
- Both statuses are Nimbus's choices.

## How it was proven

- **Tests:** four new tests in `internal/azure/armpath_test.go`, seen to fail before the fix.
- **Teeth-checks:** ten injections on a small copy of the tree, with `-count=1`, each confirmed in effect. All ten fail a test. On the first run one did not compile and one (HEAD on a list) broke nothing; the first was rewritten, a HEAD case was added to the test, and both then failed as they should.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race ./internal/azure/` and the 123 visualizer tests all passed.
- **Live, az 2.90.0:** create, show, update, tag, lock create, lock list and delete worked on an Event Grid topic, a virtual network and a key vault, all by `-n` and `--resource-type`. `invoke-action --action listKeys` exited 0 on the topic. A show after each delete answered `ResourceNotFound`.
- **Live, Terraform:** `azure-basic` applied 7 resources, the plan after was clean, and it destroyed all 7.
- **Controls, unchanged:** blob upload and download, snapshot, lease, a delete refused with `LeaseIdMissing`, and a delete with the lease id.
- **Cleanup:** no containers were left, and `docker volume prune -f` reclaimed 0 B.

## Found and NOT fixed

All of these are in ROADMAP's Shipped entry.

- **Management locks are stored and never enforced.** A virtual network holding a `CanNotDelete` lock was deleted.
- **`az lock delete` and `az group lock delete` exit 1** with "Operation returned an invalid status 'Accepted'". The group lock was confirmed gone afterwards. The clean path does the same, so this is older than the job.
- **A list under a missing group or parent** answers 200 and empty rather than 404.
- **`az group export`** exits 0 with nothing, because an unknown action answers `{}` by design.
- **`az resource move`** fails on that 200. It is loud, not silent.

## Counts after

- **ROADMAP:** 139 Shipped (was 138).
- **SHORTCOMINGS:** the total stays 75. Only its Shipped count changed.
- **CHANGELOG:** one entry under Unreleased.
- **`CLAUDE.md`:** the double-slash fact was rewritten to say what it was and how it is handled.

## What remains

Nothing in this job is half done. The reclassification pass is the next job Bryan named. The two management-lock faults above are small and have no job of their own yet.

## Disk

`/System/Volumes/Data` had **12 Gi** free at the start and **13 Gi** at the end. No cleanup was needed beyond `docker volume prune -f`. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`51f4822`** (which includes `dd010b6`), run `50431259937`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff's commit:** docs only. Its run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with az and Terraform, with the controls unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, run `go test ./internal/core/` before committing docs, and push only at the end.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
