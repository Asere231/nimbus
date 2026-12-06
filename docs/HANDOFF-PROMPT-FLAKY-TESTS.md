# Handoff: two flaky tests fixed; what comes next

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

Two tests flaked. Both were TEST bugs; neither behaviour changed.

### 1. `TestAnAppsFQDNSurvivesARestart` (`internal/azure/containerapp_fqdn_test.go`)

- **Measured before:** `go test -race -count=30 -run
  '^TestAnAppsFQDNSurvivesARestart$' ./internal/azure` failed 2 of 30, and
  without `-race` 1 of 30, always `TempDir RemoveAll cleanup: ...
  directory not empty`. On Windows the same race reads `state.json`
  "being used by another process" (recorded earlier, not re-run here).
- **What held the directory:** a temporary probe test, at cleanup, listed
  the temp directory, waited 3 s and listed it again, and dumped the
  goroutines. `state.json` grew from 9126 to 9374 bytes AFTER the test
  returned. The only Nimbus goroutines alive were `azure.(*Server).provision`
  -> `failProvision` -> `core.(*Store).Update` -> `save`. Against the
  Docker Fake a container app can never become ready, so its provisioning
  writes Failed in the background, after the 100 ms `ClusterTimeout`.
- **Why polling would not do:** `Store.Update` makes the new state visible
  before `save` writes `state.json` (already in CLAUDE.md about EKS).
- **Fix:** `provisions sync.WaitGroup` on the Azure `Server` counts each
  `go s.provision(...)` (`internal/azure/arm.go`), and
  `waitForProvisions()` waits on it. Production never waits on it; AWS's
  `waitForEKSStarts` is the same shape. The test calls it before its
  reload loop, which also closes the Windows face. Its assertions are
  unchanged.
- **After:** 30/30 with `-race` and 30/30 without.

### 2. `TestARelativeHomeIsAbsoluteInTheRunningServer` (`cmd/nimbus/home_test.go`)

- **The CI failure** (run 47606371480, attempt 1, macOS): the server's own
  log line `port :49181 is busy: listen tcp :49181: bind: address already
  in use`. `freePort` opens `127.0.0.1:0`, reads the port and CLOSES it,
  then hands the number to the binary; `go test ./...` runs other
  packages at the same time, and one took the port in that gap. The binary
  exited at once (it binds every port and keeps the listeners, in
  `main.go`), and the test polled a dead process for 60 s.
- **Reproduction:** 0 failures in 30 local runs of that package alone.
  Holding the AWS port before the binary starts reproduced CI exactly
  with the old test: 60.8 s, connection refused, "is busy".
- **Fix (test only):** each attempt picks its own ports and watches the
  process. An exit naming a busy port is retried on fresh ports, up to 5
  attempts; any other exit fails at once with the log. The server's
  output is read under a mutex, since exec writes it concurrently. The
  assertion is unchanged.
- **After:** 30/30 with and without `-race`; with the port held, it
  passes in 1.2 s after one retry.

## Commits

- `2d740a8` Tests: `TestWaitingForProvisionsWaitsForTheBackgroundProvision`
  (`internal/azure/provision_wait_test.go`) and the FQDN test's wait,
  against a stub that returned at once (the wait test failed).
- `2cfb662` The WaitGroup and `waitForProvisions`.
- `4aee996` The relative-home test's retry.
- `521cb84` Docs:
  - ROADMAP: one Shipped entry (71); the FQDN flake left Intake (3).
  - CHANGELOG Unreleased: one paragraph.
  - CLAUDE.md: Azure's Provision hooks added to the background-save fact,
    and a new fact that a probed-then-closed port is not reserved.
- This handoff doc.

CI: run 47701731141, on 521cb84 (full sha via `git rev-parse 521cb84`).
- On the first attempt, all three `test` legs passed: ubuntu (with
  `-race`), macOS and Windows, 13 steps each. Only `terraform
  azure-functions` failed, on its known timer race: the timer fired and
  `Executing 'Functions.ticker'` is in the log, but the step reported
  "the host did not record the timer invocation".
- The rerun of that job (attempt 2) passed, and the run is `success`
  with 30 of 30 jobs passing.
- One CI run is evidence, not proof, for a flake that failed about 1 run
  in 15: watch the next few runs' first attempts for either test.

## Proof

### Teeth-checks (each with `-count=1`)

- The WaitGroup's `Add` removed: the wait test fails ("returned while the
  app's provisioning was still running").
- The FQDN test's wait removed: 2 of 30 `-race` runs fail again with the
  same `TempDir` cleanup.
- The retry removed, with the AWS port held: fails in 1.0 s with the log.
- The port held on every attempt: fails after 5 attempts, in 1.7 s.
- A bad flag (an exit that is not a busy port): fails at once, no retry.
- `start` not calling `resolveHome`: fails with `a relative --home
  reached the server as data directory "home3/data"`, so the behaviour is
  still asserted.

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` and `go test
-race ./internal/...` passed with output kept, `node --test
'test/ui/*.test.js'` passed 122 of 122, and `go test ./internal/core/`
passed after the docs change.

## Out of scope (not built)

- Any change to the FQDN or relative-home behaviour, or to `main.go`.
- Other tests that use `freePort` or a 100 ms `ClusterTimeout` were NOT
  audited for the same two races.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (Intake; seen once, not reproduced).
- **A Traffic Manager profile's `type` comes back all lower-case**
  (`Microsoft.Network/trafficmanagerprofiles`) in `az resource show`,
  while the hook registers `trafficManagerProfiles`. Report only: not
  compared with real Azure and not traced.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.
- Possibly: an audit of other tests for the same two races (not asked
  for; mention it to Bryan rather than starting it).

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
- this item (the two flaky tests).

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
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
