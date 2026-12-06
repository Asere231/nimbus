# Handoff: two az reads that failed now work; what comes next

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

Two measured bugs. Bryan chose:

- list API versions for four types only, each the version az sends;
- refuse `--type system` with a 501;
- serve a tail, not a stream, for `--follow`.

### Measured before (az 2.90.0, scratch server `--clouds azure`, ports 4910-4915)

| Call | Result |
|---|---|
| `az containerapp logs show` (console) | app 200, environment 200, `GET .../revisions/{latest}/replicas` 200 `{"value":[]}`, then "Could not find a replica for this app", exit 3. |
| `az containerapp logs show --type system` | `POST .../getAuthToken` 200 `{}`, then `KeyError: 'properties'`, exit 1. |
| `az resource show --ids` (no `--api-version`) for a virtual network, storage account, vault, managed cluster, subnet | "Resource type X not found." The subnet fails on virtualNetworks. A container app (spec table) worked. |

The api-versions az sends, captured with `--debug`: `az network vnet`
2025-07-01, `az storage account` 2025-08-01, `az keyvault` 2026-02-01,
`az aks show` 2026-05-01.

### Built

- **`internal/azure/containerapp_logs.go`** (new):
  - The revision read, the replica list and the replica read are VIEWS on
    the running app, dispatched from `handleARM` before its switch.
  - There is one replica per running copy of the container group
    (`run.Service.Container` plus `Extra`). Names are derived
    (`{revision}-{StableHex}`), and there are none when the engine is not
    running the app. Only the latest revision exists.
  - `getAuthToken` (in `containerAppAction`) answers a token: an HMAC of
    the app id under a per-process random key.
  - The log stream route is `/_nimbus/containerapps/...`, in `server.go`
    BEFORE authorization, because its credential is that bearer (401
    without it).
    - It serves the main container's `docker logs`.
    - It answers the last `tailLines` lines, as one `{"Log": line}` JSON
      object per line (Nimbus's shape) or as text, then closes.
    - The eventstream answers 501 naming system logs.
    - An unknown revision, replica or container answers 404.
- **`internal/azure/arm.go`**: `measuredAPIVersions` adds the four types
  to `providerJSON`. The spec table wins where both hold a type.
- **Found by the az run, not by reading the source:** az reads the replica
  it picked twice more, by name WITH a trailing slash
  (`_validate_replica_exists`, `_validate_container_exists`), and matches
  the container name against `properties.containers`. That answered 404
  until it was served.

## Commits

- `f0db383` Tests (`internal/azure/containerapp_logs_test.go`, a test in
  `providers_test.go`).
- `8315bdd` Test: the replica read by name.
- `ed75ef5` The fix.
- `bfc5fca` Docs:
  - ROADMAP: one Shipped entry, 67 now.
  - ROADMAP Intake: two entries rewritten, so Intake stays at 7.
  - CHANGELOG Unreleased.
  - CLAUDE.md: two facts extended.
- This handoff doc.

CI: run 47606371480, on bfc5fca2f178be3fa07122dbf123f630c18a3fda. On the
first attempt 29 jobs passed and `test (macos-latest)` failed after
running all 13 steps. The failure was in
`TestARelativeHomeIsAbsoluteInTheRunningServer` (`cmd/nimbus`): "the server
never answered /api/info ... connect: connection refused" after 60 s. That
test starts the real binary and is untouched by this work. The rerun of
the failed job (attempt 2) passed all 13 steps, and the run is `success`.

## Proof

### Tests

- `TestARunningContainerAppListsItsReplicas`
- `TestAContainerAppsReplicaCanBeReadByName`
- `TestAContainerAppWithNothingRunningListsNoReplica`
- `TestAContainerAppsRevisionCanBeRead`
- `TestGetAuthTokenAnswersAToken`
- `TestTheLogstreamAnswersTheReplicasOwnOutput`
- `TestTheLogstreamRefusesWithoutTheToken`
- `TestTheLogstreamRefusesWhatItCannotServe`
- `TestTheSystemEventStreamRefuses`
- `TestHookedTypesOutsideTheSpecTableListTheVersionAzSends`: also checks
  that containerApps is unchanged.

All failed before the fix, for the stated reason.

The stand-in replicas need the Docker Fake to have started their
containers, because the Fake's `Logs` answers only for a container it
holds. The server is built with `ClusterTimeout` 100ms, so the app's own
start fails fast against the Fake.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| no replicas | the replica tests |
| the vault version dropped | the provider test |
| no token check | the 401 test |
| `tailLines` ignored | the logstream test |
| eventstream 200 | the system test |
| any container accepted | the cannot-serve test |
| any revision accepted | the revision and no-replica tests |
| text served as JSON | the logstream test |
| `getAuthToken` unwired | four tests |
| the replica read never matches | the read-by-name test |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited
0, `go test -race ./internal/...` exited 0, `node --test
'test/ui/*.test.js'` passed 122 of 122, and `go test ./internal/core/`
passed after the docs change.

### Real clients (fixed binary)

Run with azurerm's apply of an nginx:alpine app, then az 2.90.0.

- `logs show`: exit 0, printing nginx's own lines as JSON.
- `--format text`: exit 0 with the raw lines.
- `--follow --tail 2`: printed 2 lines and exited 0.
- `--type system`: "Got bad status from the logstream API: 501", exit 1.
- `az resource show --ids` without `--api-version` answered for the
  vnet, its subnet, the storage account, the vault, the managed cluster
  and the container app.
- The destroy left 0 containers.

No other real Nimbus bug was found.

## Out of scope (not built)

- Streaming new lines for `--follow`.
- Sidecars' logs.
- System events.
- Replicas of a revision other than the latest.
- The other nine hooked top-level types outside the spec table. They are
  in Intake, read from the code and not measured.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **A failed Lambda's container survives a Nimbus stop without a delete**
  (Intake). The failed-starts pair itself was fixed in the previous job;
  do not redo it.
- **`az resource show` for the nine other hooked top-level types** (Intake).
- **`logs show` gaps**: `--follow` is a tail, sidecars are not served, and
  system events are refused (Intake).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **`TestARelativeHomeIsAbsoluteInTheRunningServer` failed once on macOS
  CI** (run 47606371480, attempt 1). The binary it started never answered
  `/api/info` within 60 s, and it passed on the rerun. This was seen once
  and not investigated; the server log in that job's output is the place
  to start.
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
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
- the container app command and args;
- the Key Vault managed secret;
- the container app environmentId;
- the failed starts (Lambda container on delete, EC2 `stateReason`);
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. The failing images were
  local: `nimbus-nosh:test`, built offline from `FROM scratch` plus one
  file, so it has no shell, and `python:3.11-slim`, which exits at once
  as a Lambda. The pull failure used `localhost:1/nimbus-nope:x`, which
  fails on loopback without reaching the internet.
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
  installed as an extension, but `containerapp` is a core module of az
  2.90.0 (`azure/cli/command_modules/containerapp`), so `az containerapp
  logs show` works; container apps are created with azurerm.
- **aws against a scratch server.** `export AWS_ACCESS_KEY_ID=nimbus
  AWS_SECRET_ACCESS_KEY=nimbus AWS_DEFAULT_REGION=us-east-1
  AWS_ENDPOINT_URL=http://localhost:<aws-port>`. An EC2 instance's image
  is chosen with the tag `nimbus:image`. A container-image Lambda takes
  `--package-type Image --code ImageUri=<image>`, but Nimbus still wants a
  zip, so add `--zip-file fileb://h.zip`. Docker labels are
  `nimbus.resource-id` and `nimbus.role` (`docker ps -a --filter
  label=nimbus.resource-id=<id>`).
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
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`;
  `perl -e 'alarm 40; exec @ARGV' <cmd>` does the same job.
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
