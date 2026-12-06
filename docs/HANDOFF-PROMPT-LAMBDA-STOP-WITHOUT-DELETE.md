# Handoff: a failed Lambda's container no longer outlives a plain stop; what comes next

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

## What was done (2026-12-06, on `main`)

One measured bug: a Lambda whose start failed kept its container after
Nimbus stopped without `--persist`.

### Measured before (aws-cli 1.40.33, scratch server `--clouds aws`, ports 4940-4945)

Three functions: `f-ok` (python3.12 zip, clean), `f-nosh` (image with no
shell, so `docker run` fails) and `f-exits` (`python:3.11-slim`, which
exits at once; `Failed` after the 2-minute readiness timeout). None was
deleted before the stop.

| Stop | Function containers before | After |
|---|---|---|
| plain | `f-exits`=exited, `f-ok`=running | `f-exits`=exited. **The bug.** |
| `--persist` | the same | both kept. The restart adopts both, `f-ok` invokes, and `delete-function` on all three leaves none. Already right. |

`f-nosh` never had a container: the previous job's fix removes what a
failed `docker run` created.

### Where

- `aws.Server.Shutdown` (`internal/aws/server.go`) returns early on
  `KeepClusters` (what `--persist` sets), then calls `shutdownLambdas`
  (`internal/aws/lambda.go`).
- `shutdownLambdas` stopped only `s.lambda.All()`, the registry, and
  `funcs.Engine.Start` registers a function only once it answers.
- On delete, `stopLambdaContainer` (`internal/aws/lambda_config.go`)
  already calls `funcs.Engine.RemoveFor`, which removes by label.

### Built

- `funcs.Engine.RemoveOwned(ctx, owned)` (`internal/engines/funcs/funcs.go`)
  removes every `nimbus.role=function` container whose resource id `owned`
  accepts, registered or not.
- `shutdownLambdas` calls it with `s.store.OwnedBy("aws")` after stopping
  the registered ones.
  - Versions are stored resources, so a failed version's container is
    covered.
  - A Cloud Function's container carries the same role, and is left alone.
- `--persist` is unchanged: `Shutdown` returns before the sweep. The
  failed container is kept, the restart adopts it, and a delete removes
  it.
- Removing the `docker logs` container on a plain stop is Nimbus's own
  choice. Without `--persist`, nothing would ever adopt or delete it.

## Commits

- `45e4f26` Tests (`internal/aws/lambda_stop_test.go`).
- `be62385` The fix.
- `68dc571` Docs:
  - ROADMAP: one Shipped entry, 68 now.
  - ROADMAP Intake: this entry removed, so Intake is 6.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact extended.
- This handoff doc.

CI: run 47664805841, on 68dc5714a26b72bf4755d11fbbc0363ee10676e4. It
passed all 30 jobs on the first attempt, and `test (macos-latest)` ran 13
steps.

## Proof

### Tests

- `TestAPlainStopRemovesAFailedFunctionsContainer`. After a plain stop,
  no container is left for:
  - a failed function;
  - a failed version (published, then invoked);
  - a clean, registered function.

  A Cloud Function's container (from `foreigntest.Add`, cloud `gcp`) is
  still there.
- `TestAPersistStopKeepsAFailedFunctionsContainerAndTheRestartAdoptsIt`:
  - after a `--persist` stop, the failed and the clean container are both
    kept;
  - a second server on the same store and Fake adopts the failed one in
    `reattach`;
  - `delete-function` removes it.

The first failed before the fix, naming the failed function's and the
version's containers. The second passed before the fix; it is the guard
on `--persist`.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| no sweep | the plain-stop test |
| sweep every cloud's | the plain-stop test (the Cloud Function check) |
| sweep before the `--persist` return | the `--persist` test |
| wrong role label | the plain-stop test |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited
0, `go test -race ./internal/...` exited 0, `node --test
'test/ui/*.test.js'` passed 122 of 122, and `go test ./internal/core/`
passed after the docs change.

### Real clients (fixed binary, same script)

- Plain stop: no function container after the stop.
- `--persist` stop: `f-exits`=exited and `f-ok`=running were both kept.
  After the restart, `get-function-configuration` read the same states,
  `invoke f-ok` answered `{"ok": true}` (exit 0), the three
  `delete-function` calls exited 0, and no container was left.
- After the final stop, no Nimbus container of any role was left.

No other real Nimbus bug was found.

## Out of scope (not built)

- A Lambda start still in flight when Nimbus stops (not measured).
- Starting a failed function again.
- Any change to delete.
- The GCP and Azure engines' own shutdown.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **`az resource show` for the nine other hooked top-level types** (Intake).
- **`logs show` gaps**: `--follow` is a tail, sidecars are not served, and
  system events are refused (Intake).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **`TestARelativeHomeIsAbsoluteInTheRunningServer` failed once on macOS
  CI** (run 47606371480, attempt 1). The binary it started never answered
  `/api/info` within 60 s, and it passed on the rerun. This was seen once
  and not investigated.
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
- the Azure reads (`logs show`, `az resource show` for four types);
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. The images were local:
  `public.ecr.aws/lambda/python:3.12` (the clean function),
  `python:3.11-slim` (exits at once as a Lambda) and `nimbus-nosh:test`
  (built offline from `FROM scratch` plus one file, so `docker run` fails).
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
- **Shared role labels.** A Lambda and a GCP Cloud Function both carry
  `nimbus.role=function`; any sweep by label must be filtered by
  `core.Store.OwnedBy(cloud)`, as reattach is.
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
