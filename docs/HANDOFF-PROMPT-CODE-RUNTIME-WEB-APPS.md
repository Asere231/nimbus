# Handoff — code-runtime web apps

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. An Azure web app
(`Microsoft.Web/sites`) runs either a container image or **code on a
runtime**, such as `PYTHON|3.11`. The container kind already ran. The code
kind was stored, and its hostname answered 404. This job measured what the
real clients do, showed Bryan a plan, waited for approval, and built it.

| | Commit |
|---|---|
| The build, its tests and the CI step | `b63c2e5` |
| Docs | `ffa9965` |

Clients used: az 2.90.0 and Terraform with azurerm 4.81.0. Everything live
ran on an Apple-silicon Mac with Docker Desktop, on a scratch home and spare
ports.

## Before

| Call | What happened |
|---|---|
| `az webapp create --runtime PYTHON:3.11`, Node and .NET too | created; nothing ran; the hostname answered 404 |
| `az webapp deploy --type zip` | 404 at `POST /api/publish` |
| `az webapp deployment source config-zip` | 404 at `POST /api/zipdeploy` |
| azurerm `zip_deploy_file` | the apply failed waiting for the deployment service |
| `az webapp stop`, `start`, `restart` | 200, and did nothing |
| A startup command | stored, never used |
| A setting changed by az on a function app | stored; the running function kept the old one |

## Now

**Running.** Python 3.10 to 3.13, Node 20 and 22 LTS, and .NET 8 run in
Microsoft's own App Service image for the runtime and answer on
`{site}.azurewebsites.nimbus.localhost`. With no code the image's welcome
page is served. The image's own script picks how to start the app, and a
startup command replaces that. Python listens on 8000, Node and .NET on 8080,
and the `PORT` setting overrides both. App settings are the environment.

**Deploying.** A zip, by either az command or by `zip_deploy_file`. It is
unpacked into the data directory and built into an image with a `COPY`, so
nothing is fetched after the first pull of the runtime's image. Packages have
to be in the zip. Refused by name with a 400: a war or jar, a target path
other than the site root, and a build at deploy
(`SCM_DO_BUILD_DURING_DEPLOYMENT=true`).

**Failing.** An app that cannot start does not fail its site. The hostname
answers 503 with the reason and the last lines the app printed, the deploy
fails with the same, and the stopped container is kept for `docker logs`. A
site whose runtime Nimbus has no image for is created too, and its hostname
names the ones there are.

**Restarts.** With `--persist` a running site keeps its container over a
restart of Nimbus. A deployment is saved as unfinished before anything runs,
and the next start finishes one that was cut short. Without `--persist`,
stopping Nimbus removes the containers, the built images and the code.

**Several changes at once.** az changes a site in several calls, and each
starts it again. Starts of one site take turns, only the newest counts, and
an overtaken one records nothing.

**Also fixed.** `az webapp stop`, `start` and `restart` act on a code site. A
setting changed by az runs a function app again. `nimbus az register` ends
the Resource Manager endpoint in a slash, without which az cannot follow a
web app's deployment; a cloud registered earlier needs
`az cloud update -n nimbus --endpoint-resource-manager https://localhost:4701/`
once.

**Telemetry.** Oryx, inside Microsoft's images, reports home unless told not
to. Every site runs with `ORYX_DISABLE_TELEMETRY=true`.

## Nimbus's choices

Microsoft's pages do not say, so these are ours:

- The wording and codes of the 503s and 400s.
- A second deploy while one is running is refused with a 409.
- A process that ends while it is starting fails the deploy at once, and is
  not started again until a time limit.
- The image tags are fixed. Microsoft publishes these images under dated tags
  only.

## Found on the way

- **A restart policy hid why an app crashed.** With the policy on from the
  start, Docker had begun the app again before its log was read, and the
  message showed the second beginning with exit code 0. The policy is put on
  once the app has answered.
- **A short tail missed the error.** gunicorn prints 34 lines after the app's
  own exception. 45 lines are kept.
- **A runtime with no image left the old one serving.** A Node site changed to
  `PHP|8.3` went on answering with Node. It is stopped now.

All three were in this job's own new code and only the live runs showed them.

## Where the code is

- [webapp_code.go](../internal/azure/webapp_code.go): the images, ports,
  environment, and starting a code site.
- [webapp_deploy.go](../internal/azure/webapp_deploy.go): the deployment
  site's API and `deploymentStatus`.
- [site_turns.go](../internal/azure/site_turns.go): one start at a time, the
  newest counts.
- [webapp_run.go](../internal/azure/webapp_run.go): config changes, stop,
  start and restart, for every kind of site.
- [failed.go](../internal/engines/run/failed.go): what the engine does with a
  start that failed.

## How it was checked

**Tests.** Mostly `webapp_code_test.go`, with `restart_test.go` in the engine
and `az_register_test.go`. The code was then broken on a copy of the tree, 56
ways, with `-count=1` and a check that the break was in the file. All 56 are
caught on the final code. Fourteen were not at first. For thirteen, tests
were added or made stricter; one showed a check that did nothing, which was
deleted.

**Live, after the build.**

| What | Result |
|---|---|
| Python and Node: az create, then a deploy | welcome page, then the app's own answer; az reports `RuntimeSuccessful` |
| .NET: the same | az reports `RuntimeSuccessful`, and the container's log shows the deployed dll running from `/home/site/wwwroot` |
| `config-zip`, a setting, a startup command with two workers, `PORT` | all took effect |
| stop, start | 403 and no container, then 200 |
| An app that imports a package it lacks | deploy exits 1; hostname 503 naming the failure |
| A war; a build at deploy | refused, with the reason |
| Terraform, three apps | applied, plan clean, zip deployed, plan clean, changed, a broken zip failed the apply, destroyed |
| SIGTERM and back with three apps running | the same containers, all answering |
| `kill -9` at 0.15, 0.6, 3, 8 and 20 s into a deploy | each finished by the next start, the new code answering |
| `kill -9` just after a settings change | the new setting in the running app |
| Delete during a deploy | no container, no image; the deploy says the site was deleted |
| Stop without `--persist`, one app running, one crashed, one deploying | no container, no image |

An app answers 25 to 40 seconds after each change, because the images are
amd64 only and this Mac emulates them.

**NovaBank** (a scratch copy of the IaC, region `us-a`): 40 resources applied
in 207 s, its five Python apps answered 200 with the welcome page, since the
design deploys no code to them, and the function app answered too. The plan
was clean before and after a `--persist` restart and after a zip was deployed
to one of the five. 40 destroyed, with no container and no image left.

**Controls.** A container web app was created, changed image twice, stopped
and started by az as before. The function app ran in NovaBank.

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the visualizer's tests,
and the Azure package and the engines under `-race`.

**CI.** Run 49048238526, on `ffa9965` (all the code and the docs): 30 of 30
jobs passed, Linux, macOS and Windows included. The `azure-functions` job now
deploys a Python web app with Terraform, restarts Nimbus, requires the same
container and a clean plan, deploys an app that crashes and requires the
failure, and destroys. That step was also run on this Mac before the push.

## What remains

Not built, as agreed. The first three are the new entry "What a code web app
still lacks" under Intake in `docs/ROADMAP.md`:

- A build at deploy (pip, npm, dotnet), and `az webapp up`, which asks for it.
- `az webapp log tail`.
- `/home` kept over a redeploy or a restart of the site.
- `az functionapp stop`, `start` and `restart` still answer 200 and do
  nothing.
- A config write cannot clear a field with an explicit null. Separately,
  `az webapp config set --startup-file ""` changes nothing, because az drops
  the empty value before sending.
- Runtimes other than the seven above, `--src-url`, and the history of
  deployments before the latest.
- A startup command with quotes inside it on Node. The image's own script
  breaks on it.

Only Python 3.11, Node 22 and .NET 8 were run. The .NET app deployed was
Microsoft's own sample out of the image, because no .NET SDK 8 was at hand to
build another (this Mac has SDK 3.1 only). It serves the same welcome page as a site with no code, so the
log is the proof there and not the page. No self-written .NET app was tried. The images for Python 3.10,
3.12 and 3.13 and Node 20 are named in the code with tags read from
Microsoft's registry, and were not pulled.

`docs/ROADMAP.md` now counts 112 Shipped, 32 Known limits and 3 Intake. The
three Intake entries are event-based Container Apps jobs, what a code web app
still lacks, and the list of residual gaps. Build one only when Bryan asks.

The three App Service images stay on this Mac, about 5 GB. `docker rmi` takes
them away, and Nimbus pulls one again when a site needs it.

Do not redo anything in the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md), nor what the later
handoffs finished. `docs/SHORTCOMINGS.md` is Bryan's to ask for.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind; never
merge, never force, never over a dirty tree. Measure before editing, show
the plan and wait for approval. Ask before any download. Test first, and
break each fix on a small copy of the tree (`internal`, `cmd`, `docs`,
`go.mod`, `README.md`) with `-count=1`, confirming the break is in effect.
Write only what was measured. Run Terraform with the lock file of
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
