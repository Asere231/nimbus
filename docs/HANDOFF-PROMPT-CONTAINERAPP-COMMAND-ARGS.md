# Handoff: a container app runs its command and args; what comes next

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

One measured bug: a container app's main container ignored its `command`
and `args`. It was measured again before anything changed.

### Measured before

A scratch server with `--clouds azure` on ports 4900-4905, and azurerm
4.x. Four `azurerm_container_app`s ran on `nginx:alpine`, each meant to
write its own page and then `exec nginx -g 'daemon off;'`:

| App | Template |
|---|---|
| `app-cmd` | `command = ["sh", "-c", "echo from-command > ... && exec nginx ..."]` |
| `app-args` | `args = ["sh", "-c", "echo from-args > ... && exec nginx ..."]` |
| `app-both` | `command = ["sh", "-c"]`, `args = ["echo from-both > ... && exec nginx ..."]` |
| `app-none` | neither |

- Every container's `docker inspect` Cmd was `["nginx","-g","daemon off;"]`.
- Every app served nginx's default page.
- `terraform plan -detailed-exitcode` exited 0, so nothing said the
  configuration had been dropped.
- In the previous session, `command = ["sleep", "3600"]` had likewise run
  nginx and answered 200.

### Where

- `provisionContainerApp` (`internal/azure/containerapp.go`) built the
  main `run.Service` with the image, environment, port, sidecars and
  replicas, but no `Command` or `Args`.
- `containerAppSidecars` reads `command`/`args` for every container after
  the first.
- Cloud Run reads both for its main container with `containerCommand`
  (`internal/gcp/run.go`).
- The `run` engine runs a service as `docker run IMAGE command...
  args...` (`internal/engines/run/run.go`, `start`).

### Built

- `containerAppCommand(props, field)` reads the FIRST container's
  `command` or `args`.
- `provisionContainerApp` sets `Command` and `Args` from it, the shape
  Cloud Run uses.
- With neither, nothing is appended and the image's own command runs.
- Sidecars are untouched.
- There is one construction site. A restart adopts the running container
  rather than rebuilding the service.

**A stated divergence.** Both fields replace the image's CMD and keep its
ENTRYPOINT, because that is the engine's shape, shared with Cloud Run.
Real Container Apps follow Kubernetes, where `command` replaces the
entrypoint. The two agree for `args` alone, and for an image whose
entrypoint ends in `exec "$@"`, as nginx:alpine's does. It is written in
ROADMAP, CLAUDE.md and the code comment.

## Commits

- `3dda663` Tests (`internal/azure/containerapp_command_test.go`).
- `f274070` The fix.
- `c3490d3` Docs:
  - ROADMAP: a Shipped entry, 63 now.
  - ROADMAP: the Intake entry removed, so Intake is 9.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact.
- This handoff doc.

CI: run 47597321729, on c3490d30ac3e268b03b98adae2373e613b617ddd.
- The first attempt failed only `test (ubuntu-latest)`, on the known flake
  `TestAnAppsFQDNSurvivesARestart` (`TempDir RemoveAll cleanup: ...
  directory not empty`).
- After `gh run rerun --failed`, attempt 2 passed all 30 jobs, and
  `test (macos-latest)` ran 13 steps.

## Proof

### Tests

All of them go through `provisionContainerApp` against the Docker Fake and
read the recorded `docker run` options.

- **`TestAContainerAppsMainContainerRunsItsCommandAndArgs`**, with three
  subtests:
  - command only gives `sleep 3600`;
  - args only gives the args;
  - both gives command followed by args.
- **`TestAContainerAppWithNoCommandRunsTheImagesOwn`**: nothing is
  appended.
- **`TestASidecarsCommandIsItsOwn`**: the sidecar keeps its own, and the
  main container does not get it.

The three subtests failed for the right reason before the fix. The other
two are guards that pass both before and after.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| command dropped | the command-only and both subtests |
| args dropped | the args-only and both subtests |
| command and args swapped | the both subtest |
| read from the last container instead of the first | the sidecar test |
| a default command when none is given | the no-command test and the args-only subtest |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test -count=1 ./...`
exited 0, `go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary, azurerm 4.x)

| App | `docker inspect` Cmd | Body |
|---|---|---|
| `app-cmd` | `["sh","-c","echo from-command > ... && exec nginx -g 'daemon off;'"]` | `from-command` |
| `app-args` | `["sh","-c","echo from-args > ..."]` | `from-args` |
| `app-both` | `["sh","-c","echo from-both > ..."]` | `from-both` |
| `app-none` | `["nginx","-g","daemon off;"]` | nginx's default page |

- The apply exited 0, `terraform plan -detailed-exitcode` exited 0, and
  the destroy left no container.
- The prompt's own `command = ["sleep", "3600"]` ran `["sleep","3600"]`.
  It answered nothing (curl status 000), and the app stayed `Creating`.
  A SIGTERM then left no container, so the in-flight shutdown fix held.

No real Nimbus bug outside this one was found.

## Out of scope (not built, not measured)

- An ENTRYPOINT override in the engine. It would also change Cloud Run
  and sidecars.
- Everything else about a container app: image, environment, ingress,
  revisions, scaling, replicas and Log Analytics.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`). It failed CI's first attempt on
  `c3490d3`.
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
- the in-flight shutdown fix;
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled; every app ran the local
  `nginx:alpine`.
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
    cost a measurement round in the in-flight shutdown job.
  - Start the server with `cd <dir>` on a line of its own. `cd <dir> &&
    nohup <binary> ... &` backgrounds a SUBSHELL, so `$!` is the subshell's
    pid, and killing it leaves Nimbus running. That happened once here.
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
