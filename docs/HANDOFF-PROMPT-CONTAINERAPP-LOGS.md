# Handoff: a container app reports environmentId; what comes next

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

One measured bug: `az containerapp logs show` failed with `KeyError:
'name'`. It was measured again before anything changed, and it is fixed
NARROWLY: logs show still does not show logs (see "Where it stops now").

### Measured before (az 2.90.0, azurerm 4.x, scratch server `--clouds azure`, ports 4910-4915)

An environment `cae-logs` and two `azurerm_container_app`s on
`nginx:alpine`: `app-ext` (external ingress) and `app-int` (internal).

- `az rest ... --query "properties.[environmentId,managedEnvironmentId]"`
  printed `None` and the environment id for both.
- `az containerapp logs show -g rg-logs -n app-ext --tail 5` exited 2 with
  `KeyError: 'name'`, raised in `_ping_containerapp_if_need`
  (`containerapp/_validators.py` line 149), after a single GET of the app.
- **The internal app failed the same way.** The validator means to skip
  internal apps (`... ingress.external") is False`), but az's `safe_get`
  (`containerapp/_utils.py`) returns its default for any falsy value, so
  `false` reads as `None` and the check never matches. That is az's
  behaviour and would be the same against real Azure.

### Where

- `beforeContainerAppPut` (`internal/azure/containerapp.go`) filled every
  read-back field but never `environmentId`. azurerm sends only
  `managedEnvironmentId`; `az containerapp create` sends only
  `environmentId` (`containerapp_decorator.py` line 464).
- The 2025-07-01 spec (`tools/specgen/.cache/.../ContainerApps.json`) has
  both: `managedEnvironmentId` "Deprecated. Resource ID of the Container
  App's environment." and `environmentId` "Resource ID of environment."
  Microsoft's example responses are not in the cache, so what real Azure
  returns for each was NOT checked.

### Built

- `mirrorEnvironmentID(props)` fills whichever of the two fields is
  missing from the other. A field the client sent is kept as sent, even
  if the two disagree. Returning both is Nimbus's choice, stated in
  ROADMAP, CLAUDE.md and the code comment.
- Nothing else about a container app changed.

### Where it stops now (measured on the fixed binary)

For both apps, az reads the app (200) and its environment (200), then
`GET .../containerApps/{app}/revisions/{latestRevisionName}/replicas`
answers 200 `{"value":[]}`, and az exits 3 with `Could not find a replica
for this app`. Past that, read from az's source and NOT reached:

- a revision read, `.../revisions/{name}`;
- `POST .../getAuthToken`, from which az reads `properties.token`;
- a GET of `{eventStreamEndpoint cut at /subscriptions/}/subscriptions/{sub}/resourceGroups/{rg}/containerApps/{app}/revisions/{rev}/replicas/{replica}/containers/{container}/logstream`
  for the default console logs, or `.../eventstream` for `--type system`.
  Neither is served; the event stream answers 404.

Serving these was out of scope, because the run engine / container apps
fix left the event stream out explicitly. It is the rewritten Intake entry
and needs Bryan's approval of its own plan.

## Commits

- `e89c610` Tests (`internal/azure/containerapp_envid_test.go`).
- `f0c2bc2` The fix.
- `cd354c4` Docs:
  - ROADMAP: a Shipped entry, 65 now.
  - ROADMAP: the Intake entry rewritten to where logs show stops now, so
    Intake stays at 8.
  - CHANGELOG Unreleased.
  - CLAUDE.md: the logs show fact corrected. Console logs use the
    `.../logstream` path and only `--type system` uses `/eventstream`.
    The fact also records the `safe_get` behaviour and the two field names.
- This handoff doc.

CI: run 47601194872, on cd354c4d0f6d8849c6ad4685684cc6c2cba434c5. It passed
all 30 jobs on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- **`TestAContainerAppReportsEnvironmentIdAsWellAsManagedEnvironmentId`**:
  azurerm's shape. The PUT response and a GET both carry both fields,
  and `environmentId` is a full managed-environment id that az can parse.
- **`TestAnInternalAppReportsBothAndStaysInternal`**: the same for
  internal ingress, and `ingress.external` stays `false`.
- **`TestAnAppCreatedWithEnvironmentIdReportsManagedEnvironmentIdToo`**:
  az's shape.
- **`TestBothEnvironmentFieldsAreKeptAsSent`**: two different values are
  both kept.

The first three failed before the fix. The fourth is a guard that passed
both before and after.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| `environmentId` dropped again | the first three tests |
| only `environmentId` filled | the az-shape test |
| `environmentId` always overwritten | the kept-as-sent test |
| the environment's name instead of its id | the azurerm-shape and internal tests |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited
0, `go test -race ./internal/...` exited 0, `go test -count=1
./internal/core/` passed after the docs change, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary)

- `terraform apply` exited 0 (4 added), and `terraform plan
  -detailed-exitcode` exited 0, so the extra field caused no diff.
- `az rest ... --query "properties.[environmentId,managedEnvironmentId]"`
  printed the environment id twice for both apps.
- `az containerapp logs show` exited 3 with `Could not find a replica for
  this app` for both apps, after the three 200s above. No KeyError.
- `terraform destroy` removed 4, and no container was left.

No real Nimbus bug outside this one was found.

## Out of scope (not built, not measured)

- Replica listing, revision reads, `getAuthToken`, and serving the console
  logstream or the system event stream (the Intake entry).
- Whether real Azure returns both environment fields.
- Whether Log Analytics ingestion works for an app created by `az
  containerapp create`. `workspaceForApp` (`logstore.go`) reads only
  `managedEnvironmentId`, which such an app now also carries. This was
  not measured.
- Any other container app behaviour.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **`az containerapp logs show` still shows no logs**: replicas, revision,
  `getAuthToken` and the logstream (the rewritten Intake entry).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **A Lambda whose container failed to start stays `Created`** after
  `aws lambda delete-function`.
- **`az resource show` without `--api-version` still fails for types
  outside the spec table.**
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
- the container app command and args;
- the Key Vault managed secret;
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
  installed as an extension, but `containerapp` is a core module of az
  2.90.0 (`azure/cli/command_modules/containerapp`), so `az containerapp
  logs show` works; container apps are created with azurerm.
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
