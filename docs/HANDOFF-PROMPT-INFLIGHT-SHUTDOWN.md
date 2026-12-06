# Handoff: services still starting at shutdown leave nothing; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly:

- the main module is stdlib-only;
- real clients are the spec;
- test first, and teeth-check a test by injecting the bug;
- prove with the real client;
- never claim a step passed that was not run.

Then read `docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake
section).

## What was done (2026-12-05, on `main`)

One recorded bug, the in-flight shutdown gap. It had been found by
reading, and it was measured first.

### Measured before

A scratch server with `--clouds azure,gcp` and no `--persist`, on ports
4890-4895. Each start was held in its readiness probe, Nimbus was sent
SIGTERM, and `docker ps -a --filter label=nimbus.role` was read after it
exited:

| Service | How it was held in the probe | Left after Nimbus exited |
|---|---|---|
| `azurerm_container_app` on `nginx:alpine` | ingress `target_port = 8081`, where nginx does not listen | `nimbus-aca-slow-...` Up |
| `google_cloud_run_v2_service` on `nginx:alpine` | `command = ["sleep", "3600"]` | `nimbus-run-slow-...` Up |
| `gcloud functions deploy --gen2 --runtime python311` (gcloud 592.0.0) | a `main.py` that sleeps at import | `nimbus-gcf-slowfn-...` Up, plus its built image `nimbus-gcf-slowfn-...:latest` |

In each case the client then failed, because Nimbus's port had closed.

### Why

- The `run` engine registers a service only once it answers.
- Azure's `Shutdown` (`internal/azure/server.go`) stopped container apps
  with a loop over `s.apps.All()`.
- GCP's `Shutdown` (`internal/gcp/server.go`) did the same over
  `s.functions.All()` and `s.services.All()`.
- So a start in flight was in nobody's list.
- Azure's function apps had already been fixed by calling
  `run.Engine.Shutdown` (`internal/engines/run/shutdown.go`):
  - it sets `closing`, so `Start` refuses from then on;
  - it waits for starts in flight within its context;
  - `waitReady` gives up once closing;
  - a late start `discard`s its containers and built image.

  The instance engine has the same shape. The other three run engines
  never called it.

### Built

- Azure's `Shutdown` calls `s.apps.Shutdown(ctx)`.
- GCP's calls `s.functions.Shutdown(ctx)` and `s.services.Shutdown(ctx)`.
- All three calls replace the loops, still AFTER the `--persist` return.
- The engine needed no change, only its comment. One shared mechanism
  covers all three, and each cloud needed its own wiring.
- **The budget** is the existing 2-minute shutdown context in
  `cmd/nimbus/main.go`, shared by every cloud, which are stopped one
  after another.
  - A start held in its readiness probe gives up at its next probe.
  - A start stuck in a slow pull or build is not interrupted. It
    removes its own when it gets there, and can still leak if the process
    exits first. That is the same as for instances and function apps.

## Commits

- `9c0f875` Tests:
  - `internal/azure/containerapp_shutdown_test.go`;
  - `internal/gcp/run_shutdown_test.go`.
- `001df81` The fix.
- `62a9c05` Docs:
  - ROADMAP: a Shipped entry, 62 now.
  - ROADMAP: the in-flight Intake entry replaced by the finding below, so
    Intake is still 10.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact updated.
- This handoff doc.

CI: run 47595570247, on 62a9c0590ff6a84875bee642f6f4d2d34f96ec9c. All 30
jobs passed on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- **`TestAContainerAppStillStartingAtShutdownLeavesNothing`** (azure) and
  **`TestAServiceStillStartingAtShutdownLeavesNothing`** (gcp, with Cloud
  Run and Cloud Functions as subtests).
  - A test client wraps the Docker Fake and signals when `Run` is entered,
    so the test knows the start is in flight. `BlockRun` then holds it.
  - `Shutdown` must not return while the start is held.
  - After `BlockRun` is released, the start must fail with "shutting
    down", and no container may be left.
- **`TestAContainerAppCannotStartAfterShutdown`**: a start after
  `Shutdown` is refused and creates nothing.
- **`TestShutdownStopsStartedServicesUnlessPersisting`** (gcp):
  - Without `--persist`, a started Cloud Run service and Cloud Function
    are stopped, the function's built image too.
  - With `--persist`, both stay. The existing
    `TestShutdownRemovesFunctionAppsUnlessPersisting` covers Azure's
    container app the same way.

All new tests failed for the right reason before the fix, except the
started-service and `--persist` guards, which pass both before and after.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| container apps loop over registered apps again | both container app tests |
| Cloud Functions loop again | the Cloud Functions subtest |
| Cloud Run loops again | the Cloud Run subtest |
| a late start keeps its container (no `discard`) | every in-flight test |
| `Shutdown` does not wait for starts | every in-flight test |
| GCP shuts the engines down before the `--persist` return | the GCP `persist=true` subtest |
| Azure shuts container apps down before the `--persist` return | the function-apps `persist=true` subtest |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test -count=1 ./...`
exited 0, `go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary)

| Setup | Result |
|---|---|
| each of the three, held in its probe, then SIGTERM | Nimbus exited and no container was left. The function left no image. The clients failed because the port closed, as expected. |
| `--persist`, a Cloud Run service on `nginx:alpine` that answers | 200 before; after SIGTERM the container stayed Up; after a restart it answered 200 and `terraform plan -detailed-exitcode` exited 0 |
| `terraform destroy`, then stop | no container left |

## Real bug found outside this item (recorded in ROADMAP Intake, not fixed)

**A container app's main-container `command` and `args` are ignored.**

- An `azurerm_container_app` with `command = ["sleep", "3600"]` on
  `nginx:alpine` applied.
- `docker inspect` showed `Cmd=["nginx","-g","daemon off;"]`, and the app
  answered 200.
- `containerAppSidecars` (`internal/azure/containerapp.go`) reads
  `command`/`args` for sidecars only. `provisionContainerApp` builds the
  main service without them.
- Cloud Run honours both.

## Out of scope (not built, not measured)

- A start that outlasts the 2-minute budget (a slow pull or build).
- Containers left by older Nimbus runs.
- How a service is started.
- The shutdown of anything already covered: instances, function apps,
  registries, clusters.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **A container app's main-container `command` and `args` are ignored**
  (above, measured).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **A certificate's secret carries no `managed` field** (measured).
- **Three run engine / container apps findings:**
  - `az containerapp logs show` fails with `KeyError: 'name'`. Nimbus
    returns only `managedEnvironmentId`, while az parses
    `properties.environmentId`, and nothing serves the event stream either.
  - A Lambda whose container failed to start stays `Created` after `aws
    lambda delete-function`.
  - `az resource show` without `--api-version` still fails for types
    outside the spec table.
- **An EC2 instance whose start failed reads `stopped` with no reason.**
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items:

- blob snapshots and Copy Blob;
- EKS access entries;
- user-delegation SAS;
- rotation policies;
- the SDK harness;
- the global vault name;
- module-call plan refs;
- deployment waiting;
- the container app FQDN and the container app port clash;
- DynamoDB index projections and DynamoDB select-and-paging;
- the GCP role audit;
- instance credentials;
- Lambda execution roles;
- real sshd;
- the instance shutdown leak and the cross-cloud reattach of instances;
- the Azure function-apps shutdown;
- GKE and AKS in-cluster authorization;
- clusters, functions and services cross-adopting;
- the deployment states;
- the storage/blob conditions;
- the Key Vault managed keys;
- the run engine / container apps fix (ports, event stream, provider
  versions);
- the relative `--home`;
- GCE `setMetadata`;
- the Azure auth fix (limited-principal login, the `.default` audience);
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nimbus pulled nothing. One base image,
  `python:3.11-slim`, was pre-pulled by hand before the Cloud Functions
  measurement, which is what Nimbus's own error tells a user to do while
  online. The other two used the local `nginx:alpine`.
- **Scratch servers.**
  - Use a scratch `--home` (relative or absolute), after copying
    `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
    `<home>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <dir>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
  - Check that no other scratch server holds the ports (`pgrep -f
    <binary>`) before starting one. A second server fails to bind, writes
    a dead pid, and your readiness check then reaches the OLD one -- this
    cost a measurement round here.
- **gcloud against a scratch server.**
  - Use its own `CLOUDSDK_CONFIG` directory.
  - Set `auth/disable_credentials true` and `core/project nimbus-local`.
  - Set `api_endpoint_overrides/compute
    http://localhost:<gcp-port>/compute/v1/`.
  - `--log-http` shows exactly what gcloud sends.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <home> --azure-port <port> --run`.
  - A principal's object id is its client id when that is a GUID, so a
    role is granted with `az role assignment create --assignee-object-id
    <client-id> --assignee-principal-type ServicePrincipal ...`.
  - Give each principal its own `AZURE_CONFIG_DIR`, with `clouds.config`
    and `config` copied in from the registered one.
  - Then `az login --service-principal -u
    00000000-0000-0000-0000-000000000002 -p nimbus --tenant
    00000000-0000-0000-0000-000000000001 --allow-no-subscriptions`.
- **Shell.** The tool shell is zsh, which does not word-split variables, so
  put multi-argument commands in a file and run them under `bash`. Python
  with nested quotes is safer as a file. macOS `sed` has no `\b`; use
  `perl -pi -e` or Python.
- **Teeth-checks.**
  - Copy the file aside and restore it. Never use `git checkout`, which
    would discard uncommitted work.
  - Run with `-count=1`: a cached `ok` proves nothing.
  - An injection that does not compile proves nothing either.
- **Holding a start in flight.** A readiness probe that never succeeds
  holds a `run` engine start: a container app whose ingress
  `target_port` the image does not listen on, a Cloud Run service whose
  `command` is `sleep`, and a Cloud Function whose module sleeps at
  import. `gcloud run deploy` is not implemented (the Knative API is
  read-only), so Cloud Run is driven with Terraform's
  `google_cloud_run_v2_service`. The `az containerapp` extension is not
  installed, so container apps are driven with azurerm.
- **Docs.**
  - Run `go test ./internal/core/`, which holds
    `TestTheRoadmapHeadCountsWhatLaterHolds`, before committing docs.
  - Do not end a check with `| tail` before `&& git commit`, because the
    pipe hides the failure.
  - Write only what was measured. A number from documentation you did not
    check stays out.
- **CI.**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
  - `terraform azure-functions` has a known timer race, and
    `TestAnAppsFQDNSurvivesARestart` is a known flake. Rerun both
    (`gh run rerun <id> --failed`) before changing code.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
