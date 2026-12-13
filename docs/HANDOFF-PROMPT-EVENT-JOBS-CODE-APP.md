# Handoff — event jobs, and what code web apps lacked

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. Two things were stored
and did nothing:

1. An **event-driven Container Apps job** (`triggerType: Event`) was never
   started by its events.
2. A **code web app** refused a build at deploy, had no log stream, and lost
   its `/home` at every change.

Bryan approved a plan with a fixed scope first. This job built it.

| | Commit |
|---|---|
| Event jobs | `f22dd0a` |
| Storage queues are saved as they change | `e0695c1` |
| Build at deploy, `/home`, log stream, and the CI steps | `30f8d87` |
| Docs | `68a512f` |

Clients used: az 2.90.0 and Terraform with azurerm 4.81.0, on an
Apple-silicon Mac with Docker Desktop, on a scratch home and spare ports.

## Now: event jobs

- **An `azure-queue` scale rule starts the job** when messages are on one of
  Nimbus's own storage queues. The rule reads the queue with a connection
  string in a secret, or with a managed identity the job holds.
- **The arithmetic is KEDA's**: messages divided by `queueLength`, rounded
  up, no more than `maxExecutions`, minus those running. `minExecutions` are
  always kept running. Defaults: 5, 100 and 0, polled every 30 seconds.
- **A queue that is not there, a wrong key or an identity the job does not
  hold** starts nothing. The activity feed says why, once.
- **Every other scaler** (Service Bus, Event Hubs, Kafka and the rest) is
  stored, plans clean and never fires. The feed says so. Nimbus calls nothing
  outside itself.
- **Running executions are counted from the store**, so a restart does not
  start one twice.

## Now: code web apps

- **A build at deploy.** With `SCM_DO_BUILD_DURING_DEPLOYMENT` as `true` or
  `1`, a zip deploy runs pip, npm or `dotnet publish`, with the site's own
  pre- and post-build commands. `az webapp up` works. The build container has
  no network. Packages come from `~/.nimbus/packages/pip`, `npm` and `nuget`,
  filled once while online; `docs/TROUBLESHOOTING.md` has the commands.
- **A package that is missing** fails the deploy and is named. The app that
  was running goes on. Poetry, uv and Yarn are refused by name.
- **`/home` is one docker volume for each site**, kept over a redeploy, a
  restart and a stop. It goes with the site, or when a Nimbus without
  `--persist` stops. A deploy replaces `/home/site/wwwroot` only. No image is
  made for a deploy any more. A container site has the volume only with
  `WEBSITES_ENABLE_APP_SERVICE_STORAGE=true`.
- **`az webapp log tail`** sends the last ten lines and then each new one,
  through a redeploy, for code sites, container sites and function apps.
- **Also fixed:** app settings sent as JSON `true` or a number reach the app,
  where they were empty; and a site reports its `resourceGroup`.

## Nimbus's choices

Microsoft's pages do not say, so these are ours:

- Which of KEDA's strategies is used: its default.
- A stopped site's log stream says the site is stopped, and closes.
- A site goes on serving its old code while the new is built.

## Found on the way

- **Storage queues were never saved.** With `--persist`, a queue and its
  messages were lost unless a blob was written after them. Found by the
  restart proof of event jobs. Fixed.
- **Storage tables have the same gap. Not fixed**, because it is outside this
  job. Read in the code, not measured with a client. It is on the residual
  list under Intake in `docs/ROADMAP.md`.
- **A second `az webapp up` crashed inside az**, because a site had no
  `resourceGroup`. Fixed.
- **A stop could miss a start.** Placing the code and starting the app are two
  containers. A stop that came between them called off neither, and the app
  went on starting for up to its time limit. Seen once under `-race`, in this
  job's own code. Fixed: the site's turn now holds the cancel for both.
- **An account SAS for the queue service got a 403** from Nimbus, in a test
  worker of this job's. The worker was changed to use the account key. It was
  not looked into.

Two wrong lines in the docs were corrected: that `az webapp up` is refused,
and that this Mac has no .NET SDK. It has 3.1, which cannot build .NET 8.

## Where the code is

- [job_events.go](../internal/azure/job_events.go): polling, the arithmetic,
  and which queue a rule may read.
- [persist.go](../internal/azure/storage/persist.go): `SaveQueues`.
- [webapp_home.go](../internal/azure/webapp_home.go): the volume, and the
  script that places code in it.
- [webapp_build.go](../internal/azure/webapp_build.go): what a build runs.
- [webapp_logs.go](../internal/azure/webapp_logs.go): the log stream.
- [site_turns.go](../internal/azure/site_turns.go): one start of a site at a
  time, and how it is called off.
- [step.go](../internal/engines/run/step.go): a container run to its end,
  with no network.

## How it was checked

**Tests.** Written with the code, then the code was broken on a copy of the
tree, with `-count=1` and a check that the break was in the file. 166 breaks
are caught, the older ones of the code web apps included. Fifteen were not at
first: for eleven, tests were added or made stricter, and four showed code
that did nothing, which was deleted.

**Live, event jobs.**

| What | Result |
|---|---|
| Empty queue; one message; five messages with a maximum of three | 0 executions; 1; 3 and then 2 |
| `kill -9` during an execution, SIGTERM, `kill -9` just before the firing poll | each message run once |
| Terraform: one job with a connection secret, one with a managed identity | both fired; plan clean; destroyed |
| Manual and scheduled jobs (controls) | still work |

**Live, code web apps.**

| What | Result |
|---|---|
| Python wheel, npm package, NuGet package that the images lack | built, and used by the app |
| A missing package | deploy exits 1 and names it; the old app still answers |
| `az webapp up`, twice | both exit 0; the second version served |
| Log tail | last lines, new lines, through a redeploy; ends at a stop |
| A file in `/home` | kept over redeploy, restart, stop and start, and a Nimbus restart |
| A file outside `/home` | reset |
| `kill -9` while placing code, and in the middle of a build | both deploys finished by the next start |
| Container site without and with the storage setting | file lost; file kept |
| Terraform, three apps with the build setting | applied; the Python app answered from its wheel; plan clean; a broken zip failed the apply; destroyed |
| SIGTERM without `--persist`, in the middle of a build | no container, no volume |
| `kill -9` without `--persist` | the volume is left; the next site of that name starts empty |
| Plain zip with no setting, and a function app (controls) | still work |

**The packages commands** in `docs/TROUBLESHOOTING.md` were run against local
sources only, since nothing was to be downloaded. They were not run against
pypi.org, npmjs.org or nuget.org.

**Not run in this job:** the NovaBank design; a build on Python versions other
than 3.11 or on Node 20.

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the visualizer's tests,
and the Azure package and the engines under `-race`.

**CI.** Run 49064123109, on `68a512f` (all the code and the docs): 30 of 30
jobs passed, Linux, macOS and Windows included. Two steps are new or longer: the `containerapp` job starts an
event job from a message and kills Nimbus under it, and the `functions` job
builds a web app from a wheel, checks a missing package, `/home` and the log
stream. Both were run on this Mac before the push. The script that places code
has a real-daemon test, which CI asks for by name.

## What remains

- Storage tables are not saved as they change (above).
- `/home/LogFiles` and `az webapp log download`.
- `maxReplicas` on a container app still does nothing.
- `az functionapp stop`, `start` and `restart` still answer 200 and do
  nothing, and a config write cannot clear a field with an explicit null.

`docs/ROADMAP.md` now counts 115 Shipped, 32 Known limits and 1 Intake, which
is the list of residual gaps. Build from it only when Bryan asks.

## Disk

| | Free |
|---|---|
| Before | 2.8 GiB |
| After the safe deletes | 11 GiB |
| After | 12 GiB |

The deletes were Go's build cache, uv's cache and `docker system prune -f`.
The .NET SDK image (`mcr.microsoft.com/dotnet/sdk:8.0`, 1.29 GB) was pulled
once, with approval. It and the App Service images stay: they are needed
offline.

Do not redo anything in the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md), nor what the later
handoffs finished. `docs/SHORTCOMINGS.md` is Bryan's to ask for.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind; never
merge, never force, never over a dirty tree. Measure before editing, show
the plan and wait for approval. Ask before any download. Check the disk
before starting (`df -h /System/Volumes/Data`, `docker system df`); if it is
short, `docker system prune -f` and `docker volume prune -f`, both without
`-a`, and the Go, uv and npm caches may go without asking, and nothing else.
Test first, and break each fix on a small copy of the tree (`internal`, `cmd`,
`docs`, `go.mod`, `README.md`) with `-count=1`, confirming the break is in
effect. Write only what was measured. Run Terraform with the lock file of
`examples/terraform/azure-basic` and never with `-plugin-dir`, which leaves a
link in the shared plugin cache. Remove containers with `-v`, and run
`docker volume prune -f` at the end. Run `go test ./internal/core/` before
committing docs. After the push, read CI for the run whose `headSha` is the
pushed commit, docs-only commits included; `test (macos-latest)` cancelled
with no steps is a queue flake and not a failure. Speak to Bryan like a
caveman, in as few words as possible; documents, comments and commits are
normal prose. End with a handoff like this one: full prose, self-contained,
no secrets, no progress that was not verified; commit it, push it, read its
CI, and print it in full.
