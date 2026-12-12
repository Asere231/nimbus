# Handoff — Container Apps jobs

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. A Container Apps **job**
(`Microsoft.App/jobs`) is a set of containers that run to an end, by hand, on
a schedule or on events, where a container app serves requests until it is
taken away. Nimbus stored one and ran nothing. This job measured what the
real clients do, showed Bryan a plan, waited for approval, and built it.

Bryan added one thing to the plan: container apps had the same faults with
**secrets** as jobs, and were to be fixed here too.

| | Commit |
|---|---|
| The build, its tests, the example and CI | `b5157ec` |
| Docs | `38963cc` |
| Executions ordered by number | `cd756a1` |

Clients used: az 2.90.0 and Terraform with azurerm 4.81.0. Everything live
ran on a Mac with Docker Desktop, on a scratch home and spare ports.

## Before

| Call | What happened |
|---|---|
| `az containerapp job create` | refused by az: `Location 'eastus' is not currently supported` |
| `job start` | `{}`, exit 0, nothing ran |
| `job execution list` | empty |
| `job stop --job-execution-name` | 405 |
| `job delete`, `az containerapp delete` | deleted, then exit 1: no `Location` header |
| `secret set`, jobs and apps | az crashed |
| A plain GET, jobs and apps | had the secrets' values in it |
| Terraform with a `secret` block | the plan was never clean |
| A container variable with `secretRef` | missing from the container, with nothing said |

## Now

**Running.** `az containerapp job start`, or a cron schedule, starts an
execution. It runs `parallelism` replicas. Each replica runs its init
containers one after another, then its containers together in one network
namespace. A replica succeeds when all its containers exit 0, and is tried
again up to `replicaRetryLimit` times, all inside one `replicaTimeout`. The
execution succeeds when `replicaCompletionCount` replicas have. A start can
carry a template that replaces the job's for that run. Executions can be
listed, shown and stopped.

**Schedules.** Five cron fields, in UTC, with lists, ranges, steps and
names. A bad expression is refused with a 400.

**Restarts.** An execution is saved before anything runs. After a restart
Nimbus looks for the container of the attempt it was on: running, it waits
for it, with the clock it had; ended, its exit code counts; gone, that
attempt runs again. A stop or a delete that was cut short is finished.
Without `--persist`, stopping Nimbus removes its job containers.

**Logs.** Output goes to the Log Analytics workspace the environment names,
in `ContainerAppConsoleLogs_CL`, with the columns `ContainerGroupName_s` and
`_timestamp_d`. The query on Microsoft's tutorial page works as written. With
no workspace the output is in `docker logs` only.

**Secrets, jobs and apps.** One code path. The values are answered by
`listSecrets` and by no other read, and are saved beside the resource. A
`secretRef` gets its value in the container. One that names a secret there is
not is refused with a 400. Values an older Nimbus had saved in the resource
are moved out at the first start.

**Deletes.** Under `Microsoft.App`, a delete answers with a `Location`
header. `az containerapp delete`, `env delete` and `job delete` exit 0.

## Nimbus's choices

Microsoft's pages do not say, so these are ours:

- A schedule that came round while Nimbus was not running is skipped, and the
  log says once how many were. Waking from sleep is written to do the same;
  that path was not exercised.
- A retry is immediate.
- A replica fails as soon as one of its containers does. The others are
  stopped.
- The reason for a failure is in `nimbusError`, a field Azure does not have.
- A manual job keeps its last 100 ended executions. The documentation says so
  of scheduled and event-based jobs only.
- Only the newest ended execution keeps its containers, for `docker logs`.
- More than 8 replicas in one execution is refused with a 400. It is the
  limit container apps already had.
- The wording and codes of the 400s.

## Found on the way

- **Only the live Terraform run found the last secret fault.** azurerm sends
  `keyVaultUrl: ""`, and reads any secret that has a `keyVaultUrl` as having
  no value. Nimbus echoed the empty string, so the plan was not clean while
  every unit test passed. Empty ones are dropped now.
- **One Nimbus removed another's containers.** Stopping one that ran without
  `--persist` removed the job containers of a second one on the same machine.
  It now removes only those its own store knows. This was in this job's own
  new code, and never shipped.

- **Two starts can share one timestamp on Windows.** Executions were ordered
  by creation time, so which one was newest came out either way there. The
  newest heads the list and keeps its containers. Each execution has a number
  now, and that is the order. The live runs below were made before this
  change; it has its own test, and CI's `azure-containerapp` job ran with it.

## Where the code is

- [batch.go](../internal/engines/batch/batch.go): the engine. It knows no
  cloud. The HTTP engine in `internal/engines/run` is untouched.
- [cron.go](../internal/cron/cron.go): the schedule expressions.
- [jobs.go](../internal/azure/jobs.go): the job as ARM has it, its
  validation, and the routes.
- [job_executions.go](../internal/azure/job_executions.go): starting,
  stopping, restarts, the schedule, history and logs.
- [containerapp_secrets.go](../internal/azure/containerapp_secrets.go):
  secrets, for both types.
- `core.Resource.Secrets` in [store.go](../internal/core/store.go). Anything
  that serialises a whole resource must go through `Redacted`.

## How it was checked

**Tests.** `batch_test.go`, `cron_test.go`, `jobs_test.go` and
`containerapp_secrets_test.go`, and a test against a real Docker daemon that
CI asks for by name. The fixes were then broken on a copy of the tree, 42
ways, with `-count=1` and a check that the break was in the file. All 42 are
caught. Two were not at first, and tests were made stricter for them.

**Live, after the build.**

| What | Result |
|---|---|
| create, start, list, show, update, stop, delete with az | all work |
| A job that exits 1, retry limit 2 | ran three times, Failed |
| A job of 60 s with a timeout of 3 s | stopped at 3 s, Failed |
| `*/1 * * * *` for two minutes | ran at 22:18:00 and 22:19:00 |
| Nimbus off over three firings | none made up, `missed 3 scheduled run(s)` |
| `kill -9` and SIGTERM 1 s into an execution, back after 1 s | Running, then Succeeded, same container |
| The same, back after the container had ended | Succeeded, same container |
| `kill -9`, and the container removed too | the attempt ran again, Succeeded |
| `kill -9` 0.5 s into a stop | Stopped after the restart, container stopped |
| `kill -9` 50 ms into a delete | job and containers gone after the restart |
| Terraform: seven resources, three jobs and one app with secrets | plan clean after the apply, after runs and after a restart; a changed secret reached the container; destroy left nothing |
| Microsoft's log query | the output of both replicas |
| Stop without `--persist`, two executions running | its containers gone, another's left |

**Controls.** A container app still applies, answers 200 on its hostname,
survives a restart, updates and is deleted.

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the visualizer's tests,
and the Azure package and the engines under `-race`.

**CI.** Run 49036456325, on `cd756a1` (all the code and the docs): 30 of 30
jobs passed, Linux, macOS and Windows included. The run before it, on
`38963cc`, passed 29: its Windows leg found the ordering fault described
under "Found on the way".

The `azure-containerapp` job now starts a job, restarts Nimbus under it, and
requires it to succeed in the same container with its output and its secret
in the workspace.

## What remains

Not built, as agreed:

- **Events never start an event-based job.** It is stored, plans clean and
  can be started by hand, and the activity feed says it will not fire. This
  is the new entry under Intake in `docs/ROADMAP.md`.
- Volumes and probes are stored and ignored.
- `az containerapp job logs show`, and system logs.
- The two built-in Container Apps Jobs roles. The permissions themselves are
  checked, under the names Microsoft documents.
- A secret that refers to Key Vault is kept as a reference. Its variable is
  left out of the container.

`docs/ROADMAP.md` now counts 111 Shipped, 32 Known limits and 3 Intake. The
three Intake entries are event-based jobs, code-runtime web apps, and the list
of residual gaps. Build one only when Bryan asks.

One test is sensitive to how it is run:
`TestARestartWithDockerDownWaitsForIt`, from an earlier job, fails now and
then when many copies of the package's test binary run at once, 3 of 640 on
the code before this job. The copies compete for the same port numbers. It
was not seen to fail on its own, and was left as it is.

Do not redo anything in the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md), nor what the later
handoffs finished. `docs/SHORTCOMINGS.md` is Bryan's to ask for.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind; never
merge, never force, never over a dirty tree. Measure before editing, show
the plan and wait for approval. Test first, and break each fix on a small
copy of the tree (`internal`, `cmd`, `docs`, `go.mod`, `README.md`) with
`-count=1`, confirming the break is in effect. Write only what was measured.
Remove containers with `-v`, and run `docker volume prune -f` at the end.
Run `go test ./internal/core/` before committing docs. After the push, read
CI for the run whose `headSha` is the pushed commit, docs-only commits
included; `test (macos-latest)` cancelled with no steps is a queue flake and
not a failure. Speak to Bryan like a caveman, in as few words as possible;
documents, comments and commits are normal prose. End with a handoff like
this one: full prose, self-contained, no secrets, no progress that was not
verified; commit it, push it, read its CI, and print it in full.
