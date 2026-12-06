# Handoff: an AKS cluster interrupted by a restart no longer stays Creating; what comes next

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

The ROADMAP Intake recorded, as seen once, an AKS cluster still `Creating`
more than nine minutes after a `--persist` restart, with its container Up.
This was an investigation; it found one reproducible shape and fixed it.

### Measured (az 2.90.0, scratch server `--persist --clouds azure`, ports 4910-4915)

Each try: PUT a one-node managed cluster with `az rest`, wait a chosen
delay, SIGTERM Nimbus, restart it, and read `az aks show` every 10 s.

| SIGTERM after the create answered | Container at SIGTERM | After the restart |
|---|---|---|
| 0 s (2 tries) | none | `Creating` at every read for almost 7 min, past the 5-min timeout; no container ever |
| 0.15 s | `Created` | `Succeeded` after about 11 s |
| 0.2 s | `Created` | `Succeeded` after about 11 s |
| 0.25 s | Up | `Succeeded` at the first read |
| 0.3 s | Up | `Succeeded` after about 11 s |
| 6 s, three nodes (agents joining) | server and 2 agents Up | `Succeeded` at the first read |

- **Why the 0 s case sticks:** with `--persist`, Azure's `Shutdown`
  returns before anything else (`KeepClusters`), so a `Provision`
  goroutine in flight is abandoned where it stands, and operations are not
  persisted. `reattach` (`internal/azure/server.go`) revisited only the
  clusters `k3s.Reattach` (`internal/engines/k3s/reattach.go`) lists a
  `role=server` container for. One abandoned before `docker run` had
  nothing that would ever move it.
- **Why 0.15 s and later recover:** once `docker run` is invoked, the old
  process's `docker` CLI child outlives its parent and finishes the
  container, which the new process adopts.
- **Not reproduced:** the first sighting's shape, `Creating` WITH the
  container Up. No timing tried produced it. That sighting came right
  after a restart script whose SIGTERM never reached Nimbus (recorded in
  `docs/HANDOFF-PROMPT-DEPLOYMENT-STATES.md`), so two processes may have
  overlapped; that was not re-created.

### Decided by Bryan

Fail such a cluster with a reason, rather than resume its creation; AKS
only, with the other Provision types noted and not touched.

### Built

- `failInterruptedClusters` (`internal/azure/aks.go`), called by
  `reattach` right after the cluster adoption loop. That loop sets every
  adopted cluster `Succeeded` or `Failed`, so anything still `Creating` had
  no container. It sets `Failed` and `properties.error` =
  `ProvisioningInterrupted` with a message saying to delete and create
  again, in one `store.Update`.
- Two filters were written and then deleted because injections showed
  them doing nothing: a list of adopted ids, and a cloud check (the ARM
  type is Azure's alone).

## Commits

- `c341dbe` Test: `TestAClusterInterruptedBeforeItsContainerFailsAfterARestart`
  (`internal/azure/aks_restart_test.go`), against a no-op stub; it failed
  with the cluster still `Creating`.
- `1e1dd6e` The fix.
- `32f8901` Docs:
  - ROADMAP: one Shipped entry (72); the AKS entry left Intake (2).
  - CHANGELOG Unreleased: one paragraph.
  - CLAUDE.md: reattach that starts from containers cannot see a resource
    whose container was never made.
- This handoff doc.

CI: run 47706412074, on 32f89019d98ea0cc8c636f0669ccd5de753aae98. All 30
jobs passed on the first attempt, no reruns: the three `test` legs
(ubuntu with `-race`, macOS, Windows) at 13 steps each, and every
terraform job, `azure-functions` included. The two tests fixed in the
previous job passed on all three legs too.

## Proof

### Tests and teeth-checks (each with `-count=1`)

The test covers: a `Creating` cluster with no container becomes `Failed`
with the code and a message naming the restart, the container and
"again"; a `Creating` cluster WITH a container gets no such error;
`Succeeded` and `Failed` clusters and an EKS cluster in `CREATING` are
byte-for-byte unchanged. Caught: the call removed; the state check dropped
(the settled clusters change); the call moved before the adoption loop
(the adopted cluster gets the error).

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` and `go test
-race ./internal/...` passed with output kept, `node --test
'test/ui/*.test.js'` passed 122 of 122, and `go test ./internal/core/`
passed after the docs change.

### Real client (fixed binary, same script)

- SIGTERM at 0 s: `Failed` at the first read, 0.4 s after the restart,
  with the `ProvisioningInterrupted` error. A plain re-PUT (no delete)
  then reached `Succeeded` in about 6 s.
- SIGTERM at 0.3 s: `Succeeded`, unchanged.
- No container was left after either.

## Out of scope (not built)

- Resuming an interrupted creation, and any change to how a cluster is
  created.
- VMs, container apps, function apps and registries: reattached
  container-first in the same way, so probably the same bug. NOT
  measured; Bryan scoped this job to AKS.
- A cluster interrupted after its server started but before its agents:
  it may read `Succeeded` with fewer nodes than asked. NOT measured.
- The first sighting's container-Up shape (not reproduced).

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **The same restart gap for other Provision types** (VMs, container
  apps, function apps, registries): measure each with its real client
  first.
- **A Traffic Manager profile's `type` comes back all lower-case**
  (`Microsoft.Network/trafficmanagerprofiles`) in `az resource show`,
  while the hook registers `trafficManagerProfiles`. Report only: not
  compared with real Azure and not traced.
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
- the Lambda stop without delete;
- `az resource show` for eight more types;
- the `logs show` gaps (`--follow` streams, sidecars served, system
  events a Known limit);
- the two flaky tests;
- this item (an AKS cluster interrupted before its container).

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. No container registry
  was created, because Nimbus would start `registry:2`, which is not
  local; `az acr show` against a registry that does not exist still shows
  the api-version az sends.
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
  - `terraform azure-functions` has a known timer race: rerun it
    (`gh run rerun <id> --failed`) before changing code.
    `TestAnAppsFQDNSurvivesARestart` and
    `TestARelativeHomeIsAbsoluteInTheRunningServer` are FIXED as of this
    handoff: if either fails again, that is a new finding to investigate
    and report, not a flake to rerun.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`;
  `perl -e 'alarm 40; exec @ARGV' <cmd>` does the same job -- EXCEPT for
  `az`: see the next rule.
- **A timeout on `az` kills only its wrapper.** `/opt/homebrew/bin/az` is
  a bash script that runs Python without `exec`. An alarm or `timeout`
  kills the bash wrapper (exit 142) and leaves the Python child running,
  holding the pipe open, so a `--follow` measurement hangs for ever.
  `pgrep "az containerapp"` finds nothing, because the survivor's command
  line starts with the Python path; `lsof` on the reader's stdin shows
  who holds the pipe. Signal the Python process, or the whole process
  group. This cost one measurement round here.
- **A start script that `cd`s before running `$1` needs an ABSOLUTE
  binary path.** `./nimbus-after` was resolved in the script's own
  directory, where a stale binary of the same name from an earlier job
  sat, and the first "after" run silently measured the old code. Check
  that "after" differs from "before" before believing either.
- **Shared role labels.** A Lambda and a GCP Cloud Function both carry
  `nimbus.role=function`; any sweep by label must be filtered by
  `core.Store.OwnedBy(cloud)`, as reattach is.
- **`exit=${PIPESTATUS[0]}` inside `$(...)` reports 0 whatever happened**,
  because the pipe ran in the substitution's subshell. Read the printed
  message as the evidence, or capture the exit code separately.
- **Keep test output.** A `go test` run with output sent to `/dev/null`
  that fails tells you nothing about which test failed; write it to a
  file.
- **A streaming handler needs `Flush` to reach the real writer.** Azure's
  `statusRecorder` wraps every response; it now has `Unwrap`, so
  `http.NewResponseController(w).Flush()` works. A test of a stream that
  never ends hangs until the binary's own timeout, because
  `httptest.Server.Close` waits for the handler: register
  `srv.CloseClientConnections` as a cleanup in the helper (it runs before
  the server's `Close`) and give the headers a deadline.
- **A flaky test's late writer is found by probing, not reading.** A
  temporary test that, at cleanup, lists the temp directory, waits three
  seconds, lists it again and dumps `runtime/pprof`'s goroutine profile
  shows what wrote after the test returned and which goroutine did it.
  Remove the probe before committing.
- **A failure that needs other packages beside it will not reproduce in
  one package.** The relative-home failure was 0/30 locally; forcing its
  cause (holding the port) reproduced it exactly, which is the stronger
  evidence anyway.
- **Timing a restart against a create.** `ak/try.sh` in the scratchpad
  did it: PUT the cluster with `az rest --method put --url
  "<arm-id>?api-version=2024-02-01"` (a path relative to the registered
  cloud), sleep a chosen delay with `perl -e "select(undef,undef,undef,D)"`,
  SIGTERM by PID, record `docker ps -a --filter label=nimbus.role` and the
  state.json value, restart, and read `az aks show` every 10 s for longer
  than the 5-minute cluster timeout. On this Mac with `rancher/k3s` local,
  the server container appears between 0.26 and 0.56 s after the create
  answers.
- **An injection that breaks nothing can mean the guard is redundant.**
  Two filters in this job's fix were deleted for that reason, with the
  reasoning left in the comment.
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
