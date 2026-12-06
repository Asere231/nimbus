# Handoff: az containerapp logs show --follow streams and serves sidecars; what comes next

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

The ROADMAP Intake entry listed three gaps in `az containerapp logs show`.
Two were built; Bryan decided the third stays as it is.

### Measured before (az 2.90.0, scratch server `--clouds azure`, ports 4910-4915)

One container app from azurerm: container `main` (nginx:alpine) and a
sidecar `side` (nginx:alpine running `echo side-$i` once a second),
external ingress on port 80.

| Call | Before |
|---|---|
| `logs show --tail 3 --format text` | the nginx lines (worked) |
| `--container side --tail 3` | `Could not find container` -- az refuses client-side, because the replica's `properties.containers` listed only `main` |
| `--follow --tail 1 --format text`, with requests at +3, +5, +7 s | one line, then exit 0; the three requests never appeared |
| `--type system` | `Got bad status from the logstream API: 501` |
| `terraform destroy` | 0 containers left |

az's stream reader (`containerapp/custom.py`, `stream_containerapp_logs`)
GETs with `stream=True` and reads with `iter_lines` until the server
closes, so a stream that closes after the tail ends `--follow`.

### Decided by Bryan

`--type system` keeps its 501 and moved from Intake to Known limits.
Serving it honestly would need Nimbus to record Container Apps platform
events, which it does not, and real Azure's event shape cannot be checked
offline. An empty stream would read as "nothing happened".

### Built (`internal/azure/containerapp_logs.go`, `internal/azure/server.go`)

- **Follow.** After the tail, the stream re-reads the container's whole
  log every second and sends the lines past the COUNT already sent. A
  count, because a repeated line is new output; matching on the last line
  would drop it. A log that shrinks starts the count again. Polling, the
  interval and the counting rule are Nimbus's choices.
- **The stream ends** when the client goes, when the container can no
  longer be read (removed), or when Nimbus begins to stop: `stopStreams`
  closes a channel, and the function `Start` returns now calls it.
  `main` calls that before `http.Server.Shutdown`, which would otherwise
  wait 3 s on an open stream.
- **`statusRecorder.Unwrap`.** Without it `Flush` was hidden and not even
  the headers left; the first test run hung inside `Do`.
- **Sidecars.** A replica lists its main container and that replica's own
  sidecars by template name, and the stream serves the sidecar's Docker
  container for that replica. Any other name is 404.

## Commits

- `daec22c` Tests, in `internal/azure/containerapp_logs_test.go`:
  `TestTheLogstreamFollowSendsLinesWrittenAfterTheTail`,
  `TestAFollowedLogstreamEndsWhenTheContainerOrNimbusStops` and
  `TestASidecarsLogsAreServed`. Also `docker.Fake.AppendLog`. The commit
  carried an empty `stopStreams` stub so it compiled.
- `485d9c1` The fix. It also made the stream test helpers drop their
  connections at cleanup, so a stream that never ends fails a test in
  seconds instead of hanging it.
- `5423a61` Docs:
  - ROADMAP: one Shipped entry (70), the Intake entry removed (4), and
    `--type system` added to Known limits (23).
  - CHANGELOG Unreleased: the logs show paragraph rewritten.
  - CLAUDE.md: the logs show fact extended (follow, `Unwrap`, sidecars,
    and the az-wrapper trap).
- This handoff doc.

CI: run 47699118673, on 5423a61507bfb89eaf95306492b324230b9cf8cc.
- On the first attempt, `test (ubuntu-latest)` ran 13 steps and failed in
  `go test -race` on the known `TestAnAppsFQDNSurvivesARestart` flake
  (`TempDir RemoveAll cleanup: ... directory not empty`).
- The rerun of the failed job (attempt 2) passed, and the run is
  `success` with 30 of 30 jobs passing.

## Proof

### Tests

Before the fix, the follow test got no line "zero four", and the sidecar
test got replica containers `["main"]` and a 404 stream. After it, the
targeted run and `go test -race ./internal/azure` passed.

### Teeth-checks

Each was run with `-count=1` and caught:

- closing after the tail (the follow test);
- sidecars not listed, and a sidecar stream refused (the sidecar test);
- `stopping` ignored (the "nimbus stopping" subtest);
- a Logs error ignored (the "container removed" subtest);
- last-line de-duplication instead of the count (the follow test, on the
  repeated `zero five`);
- `Unwrap` removed (the follow test, on its header deadline).

The three that hung the binary at first (`stopping`, Logs error,
`Unwrap`) now fail within seconds, naming the reason.

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` and `go test
-race ./internal/...` passed with output kept, `node --test
'test/ui/*.test.js'` passed 122 of 122, and `go test ./internal/core/`
passed after the docs change.

### Real clients (same script, fixed binary, absolute path)

- `--container side --tail 3`: `side-3`, `side-4`, `side-5`.
- `--follow --tail 1`: the tail line, then `hit-a`, `hit-b` and `hit-c`
  as they were sent at +3, +5 and +7 s. The stream stayed open until az
  was stopped.
- `--container side --follow`: `side-6497` to `side-6521`, one a second.
- `--type system`: the same 501.
- The destroy left no container, and the server stopped.

## Out of scope (not built)

- `--type system` (Known limits).
- Sidecars' output in a Log Analytics workspace, and anything about app
  creation or revision lists.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`; Intake).
- **`TestARelativeHomeIsAbsoluteInTheRunningServer` failed once on macOS
  CI** (run 47606371480, attempt 1). The binary it started never answered
  `/api/info` within 60 s, and it passed on the rerun. Seen once, not
  investigated.
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (Intake; seen once, not reproduced).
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
- this item.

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
  - `terraform azure-functions` has a known timer race, and
    `TestAnAppsFQDNSurvivesARestart` is a known flake. Rerun both
    (`gh run rerun <id> --failed`) before changing code.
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
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
