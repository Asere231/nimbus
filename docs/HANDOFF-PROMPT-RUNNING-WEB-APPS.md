# Handoff — running web apps, container path

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

The `az webapp create` job (2026-12-11, `docs/HANDOFF-PROMPT-WEBAPP-CREATE.md`)
made both az create paths complete, and found that Nimbus runs no web app
at all. Every engine step in `internal/azure/functionapp.go` was gated on
`isFunctionApp`, so a web app round-tripped and its `defaultHostName`
answered 404. The Intake entry recorded two sizes. This job is the
container half: a site whose `linuxFxVersion` is `DOCKER|image` runs that
image and answers on its hostname, through az and Terraform alike. Code
runtimes (Python, Node, .NET) stay split out as the bigger half.

## Measurements before any edit

Against a scratch `--persist` Nimbus at `8e7fd78`, with az 2.90.0 and
azurerm 4.81.0:

- `az webapp create --container-image-name nginx:alpine` exited 0 with no
  container. The hostname
  `webimg1.azurewebsites.nimbus.localhost:4701` answered `404
  {"error":{"code":"FunctionAppNotFound",...}}`.
- An `azurerm_linux_web_app` with
  `application_stack { docker_image_name = "nginx:alpine",
  docker_registry_url = "https://index.docker.io" }` applied, also with no
  container, and its hostname answered 404.
  - Its create PUT carried `"linuxFxVersion":"DOCKER|index.docker.io/nginx:alpine"`.
  - Its app settings carried `DOCKER_REGISTRY_SERVER_URL`, `_USERNAME`
    and `_PASSWORD` beside the configured ones.
  - Changing the image applied as `PUT .../sites/tfweb1` with the new
    `linuxFxVersion`, then `PUT .../config/appSettings` and
    `PUT .../config/logs`.
  - The plan afterwards exited 0.
- az updates a site through its config children instead (read from
  `--debug`):
  - `az webapp config container set` sends `PATCH .../config/web`;
  - `az webapp config appsettings set` sends `PUT .../config/appsettings`.

  Both answered 200, and the site still read `DOCKER|nginx:alpine` with
  the old settings. The update was silently lost, for function apps too:
  the config children were stored apart and nothing read them.
- `az webapp stop`, `start` and `restart` POST `.../stop`, `/start` and
  `/restart`. Each answered 200 and changed nothing; the site read
  `Running` after a stop.

Microsoft's "Configure a custom container" page
(`learn.microsoft.com/azure/app-service/configure-custom-container`, read
2026-12-11 with curl as markdown) says three things that decide what runs:

- "By default, App Service assumes your custom container listens on port
  80. If your container listens to a different port, set the
  `WEBSITES_PORT` app setting."
- "the App Service app settings are automatically injected into the
  process as environment variables."
- `DOCKER_REGISTRY_SERVER_URL`, `_USERNAME` and `_PASSWORD` are "reserved
  variable names" and none of them is "exposed to the application".

## Decisions (Bryan, 2026-12-11)

- **Run engine.** Container sites run on the existing function-app run
  engine (`s.funcapps`), reusing its hostname routing, reattach and
  delete.
- **Port and environment.** These follow Microsoft's page exactly:
  - the port is `WEBSITES_PORT`, else 80;
  - app settings are the environment;
  - `DOCKER_REGISTRY_SERVER_*` are withheld.
- **Config fold-in.**
  - **Every site.** `PUT/PATCH config/web` and `PUT config/appsettings`
    fold into the site, so the data is correct everywhere.
  - **Re-running.** Only container sites are re-run. Re-running a
    function app after an az update is recorded as a follow-up, not
    built.
- **Stop, start and restart are in this job.** Stop removes the container
  and records `Stopped`; start runs it again; restart re-runs it.
- **A stopped site's hostname answers 403.**
  - The code is `SiteStopped` and the message is Nimbus's own wording,
    stated as such.
  - Real App Service shows a "stopped" page whose status no source gives.
- **Failures.**
  - A failed image pull reads `provisioningState Failed` with the pull
    error, and the hostname answers 404 "not running".
  - A create cut off by a restart reads `Failed`, as a function app's
    does.
- **Zip deploy stays failing for container sites, recorded, and Kudu is
  not touched.** App Service does not deploy code into a custom
  container.

## What was built (commit `d5cf67a`)

`internal/azure/webapp_run.go` (new):

- **Detection and container settings.**
  - `isContainerSite` is true for a site that is not a function app and
    whose `linuxFxVersion` starts with `DOCKER|`. The comparison ignores
    case; the image is kept as written, because its tag is
    case-sensitive.
  - `containerSiteEnv` is the app settings minus `DOCKER_REGISTRY_SERVER_*`.
  - `containerSitePort` is `WEBSITES_PORT`, else 80.
- **Running.** `provisionContainerSite` runs the image with
  `RestartOnExit`, unless the site is stopped. `provisionFunctionApp`
  dispatches to it first.
- **Config fold-in.** `afterSiteConfigPut`, registered as the config
  child's `AfterPut`, does the fold through `core.Store.Update`:
  - `web` merges into `siteConfig`, skipping explicit nulls, because az
    sends whole SiteConfig objects full of them.
  - `appsettings` replaces `siteConfig.appSettings`, sorted by name.
  - A container site is re-run only when its image or environment
    changed. That keeps azurerm's second, identical `config/appSettings`
    PUT from restarting it a second time.
- **Re-running.** `reprovisionSite` re-runs a container site in the
  background, with an operation, the way a PUT's `Provision` does.
- **Stop, start and restart.**
  - `siteLifecycleAction` answers the three on a container site only.
    Every other site keeps the old 200 that changes nothing, because
    reporting `Stopped` while a function app keeps serving would be the
    same lie turned round.
  - `stopSiteContainer` sweeps the container by its resource-id label.
  - `stoppedSiteNamed` lets the hostname answer 403.

Changes elsewhere:

- **`functionapp.go`**:
  - `beforeFunctionAppPut` keeps a stopped site `Stopped` through an
    update.
  - `deprovisionFunctionApp` now sweeps by label even when nothing is
    registered. Before, a container whose start never reached readiness
    leaked.
  - `serveFunctionApp` answers 403 `SiteStopped` for a stopped site.
- **`arm.go`**: routes the lifecycle actions.
- **`server.go`**: `failInterrupted` also covers container sites.
- **`webapp_az.go`**: a stale comment, which said no web app runs, was
  corrected.

Tests:

- `internal/azure/webapp_run_test.go`:
  - `TestAContainerWebAppRunsItsImage` (image, environment, reserved
    settings withheld, `WEBSITES_PORT`, restart policy);
  - `TestAContainerWebAppDefaultsToPort80`;
  - `TestACodeRuntimeWebAppStillStartsNothing`;
  - `TestConfigWritesFoldIntoTheSite` (a container site and a function
    app);
  - `TestAConfigUpdateReRunsAContainerWebApp`;
  - `TestStopStartRestartAContainerWebApp` (including the 403, and an
    update not restarting a stopped site);
  - `TestDeletingAContainerWebAppRemovesItsContainer`.
- `internal/azure/restart_interrupted_test.go`:
  `TestARestartFailsAContainerWebAppCutOffBeforeItsContainer`.

All failed before the fix. Twelve injections were each confirmed in effect
before the run: the file was changed by a script asserting that the
original text occurred exactly once. Each failed at least one test:

- container sites never provisioned;
- registry settings exposed;
- default port 8080;
- `WEBSITES_PORT` ignored;
- config fold removed;
- re-run removed;
- an update starting a stopped site;
- the 403 removed;
- stop leaving the container;
- delete consulting only the registry;
- no restart policy;
- the `failInterrupted` line for container sites removed.

## How it was proven live

Against a scratch `--persist` Nimbus built from the fix, on Docker
Desktop:

- **az create.** `az webapp create --container-image-name nginx:alpine`
  exited 0 in about 31 s. The site read `Succeeded`, and its hostname
  answered 200 with nginx's welcome page.
- **az update.** `az webapp config container set --container-image-name
  httpd:alpine` exited 0, and the hostname then answered httpd's "It
  works!" page. `docker ps` showed the container on `httpd:alpine`.
- **Stop, start and restart.**
  - `az webapp stop`: 403 `SiteStopped`, state `Stopped`, and no
    container.
  - `az webapp start`: 200 again, state `Running`.
  - `az webapp restart`: 200.
- **Restart.** A `--persist` restart of Nimbus (SIGTERM by pid, start
  again) kept the hostname answering 200 with httpd's page.
- **Delete.** `az webapp delete` left no container, and the hostname
  answered 404.
- **Code-runtime control.** `az webapp create --runtime PYTHON:3.11`
  exited 0. Its hostname answered 404, and no container was created.
- **Terraform** (a scratch `azurerm_linux_web_app` with a Docker
  `application_stack`, run under `nimbus env azure`):
  - apply: 3 added, nginx's page;
  - `plan -detailed-exitcode`: 0;
  - image changed to `httpd:alpine`: 1 changed, httpd's page;
  - plan: 0;
  - destroy: no container left.
- **NovaBank control.** A scratch copy of `~/workspace/novabank-iac`
  (config only) with `us-a.tfvars`:
  - 40 added;
  - `plan -detailed-exitcode` 0;
  - its five Python web apps had no container, and the AML app's hostname
    answered 404;
  - 40 destroyed, with no Nimbus container left.

Every scratch server was stopped by its own pid. Its home directory and
scratch state were removed.

The full checks passed before the push: `gofmt -l .`, `go vet ./...`,
`go test ./...` and `node --test 'test/ui/*.test.js'` (122 pass).

## Docs (commit `c62504e`)

- **`docs/ROADMAP.md`**:
  - **New Shipped entry** for container web apps, the az config fold-in
    and stop/start/restart.
  - **Counts.** Now 100 Shipped, 32 Known limits and 5 Intake, checked by
    `go test ./internal/core/`.
  - **Intake entry.** "Running web apps" is narrowed to **Code-runtime web
    apps, its own job**.
  - **Correction.** The `az webapp create` entry's "leaves out" now says
    only code-runtime apps do not run.
- **`docs/CHANGELOG.md`**: an entry under Unreleased.
- **`CLAUDE.md`**: a protocol fact. az updates a site through its config
  children while azurerm PUTs the site. It also records the
  custom-container port and reserved settings, and the two `DOCKER|`
  spellings: azurerm writes `index.docker.io/nginx:alpine`, az writes
  `nginx:alpine`.

## What remains

- **Code-runtime web apps** (Intake).
  - A `PYTHON|`, `NODE|` or `DOTNETCORE|` site still runs nothing and
    serves 404, whoever made it.
  - `az webapp deploy --type zip` still fails at Kudu's `/api/publish`.
- **Recorded divergences and follow-ups**, in the Shipped entry's
  "leaves out":
  - A function app is not re-run after an az config update; its data now
    changes and its container does not.
  - A `config/web` write cannot clear a field with an explicit null.
  - Private-registry credentials are not used to pull.
  - A stopped site answers 403 in Nimbus's wording.
  - Stop, start and restart on any non-container site still answer 200
    and change nothing.
- **Not touched:** the other Intake jobs (expired credentials, Container
  Apps jobs, AKS drain on scale-in, listing Compute operations).

## CI

Run 48883746778, whose `headSha` is `c62504e` (the docs commit, pushed
together with the fix `d5cf67a`), was 30 of 30 jobs successful. That
includes all three `test` legs and the azure-functions job, which drives
the same run engine and site hook this change touched. CI for this
handoff commit is read after it is pushed.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (Intake) and this file first.

Fetch `origin`. Pull with `--ff-only` only if local `main` is behind;
never merge, never force-pull, and never pull over a dirty tree. If local
`main` has commits `origin` lacks, stop and tell Bryan.

Measure first, then present one plan and wait for Bryan's approval before
editing. Build test-first, and teeth-check each fix with `-count=1`,
confirming every injection is in effect before the run. Prove each fix
with the real client and a control.

Run `go test ./internal/core/` before committing docs. Make one commit per
change, and push `main` only at the end. Then read CI on the run whose
`headSha` is the pushed commit, using
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`.

Write a self-contained handoff, then commit it, push it and print it.
Never commit secrets. Stop only programs you started, by their pid.
