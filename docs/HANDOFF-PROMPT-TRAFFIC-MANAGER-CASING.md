# Handoff: a Traffic Manager profile's type keeps its capitals; what comes next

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

A report-only finding from the resource-show job: Nimbus answered a
Traffic Manager profile's `type` as `Microsoft.Network/trafficmanagerprofiles`,
all lower-case. This job traced it, checked what real Azure returns, and
fixed it.

### Traced

- The hook was not the cause. It registers
  `Microsoft.Network/trafficManagerProfiles` (`internal/azure/trafficmanager.go`).
- `parseTarget` (`internal/azure/ids.go`) builds `t.Type` from the
  REQUEST PATH's own segments, and the PUT stores it as `body["type"]`
  (`internal/azure/arm.go`, in `put`). So every type carried whatever
  casing the client's URL used.
- az's own SDK, `azure-mgmt-trafficmanager` 1.0.0 (bundled in az 2.90.0),
  addresses `.../providers/Microsoft.Network/trafficmanagerprofiles/{name}`
  in lower case, as the spec's own path does.

### Measured with az 2.90.0 before the fix (scratch server, every exit 0)

- `az network traffic-manager profile create` answered type
  `Microsoft.Network/trafficmanagerprofiles`.
- `az network traffic-manager endpoint create --type externalEndpoints`
  answered `Microsoft.Network/trafficmanagerprofiles/externalEndpoints`.
- `az resource show --ids` (no `--api-version`) and `az resource list -g`
  read the same.
- The id carries the lower-case segment too.

### What real Azure returns (the source)

Microsoft's trafficmanager 2022-04-01 examples in `Azure/azure-rest-api-specs`
(main at `8e8e976d905118afc4132737d6ffcadf000a1b3f`, path
`specification/trafficmanager/resource-manager/Microsoft.Network/TrafficManager/stable/2022-04-01/examples/`):
`Profile-GET-WithEndpoints.json`, `Profile-PUT-NoEndpoints.json` and
`Profile-GET-ByResourceGroup.json` all answer
`"type": "Microsoft.Network/trafficManagerProfiles"`. Their endpoints
answer `"type": "Microsoft.Network/trafficManagerProfiles/externalEndpoints"`,
and their ids use `trafficManagerProfiles`. That is so even though the
spec's own path (`trafficmanager.json`) is lower-case. So real ARM
corrects the casing, and this was a bug.

### Other types

A survey compared every hooked type against the URL templates in az's
bundled SDKs. Only Traffic Manager is sent in a different casing.
Management groups also differ, but `ids.go` already sets their type to
the fixed `Microsoft.Management/managementGroups`.

### Decided by Bryan

Option B: the top-level part of the type (namespace and first type
segment) comes from the hook's registered casing, for every type that has
a hook. Only Traffic Manager changes today. The id keeps the path's
casing, recorded as a separate finding for its own job.

### Built

- `Server.hookTypes`, filled by `registerHook` with the casing each hook
  was registered under.
- `canonicalType` (`internal/azure/arm.go`): a hooked type's top-level
  part takes the hook's casing; the rest stays as sent; a type with no
  hook is untouched.
- `put` sets `t.Type = s.canonicalType(t.Type)` just before
  `body["type"]`, so the store's type and the body agree.
- Two guards (first-registration-wins, and recording only top-level types)
  were written and then deleted. Injections removing them broke nothing,
  and a probe found no type registered twice.

## Commits

- `63d64d1` Test: `TestATypeAnswersWithItsRegisteredCasingWhateverThePathSent`
  (`internal/azure/arm_typecasing_test.go`). Cases: the lower-case path az
  sends; an endpoint under it; a lower-cased namespace; the camel-case
  path azurerm sends; a type no hook knows. Each is checked on the PUT
  and on a GET, with the id asserted unchanged. It failed for the first
  three cases only.
- `653d8f4` The fix.
- `791b09f` Docs:
  - ROADMAP: one Shipped entry (74), and an "ARM ids" line under Intake's
    residual gaps.
  - CHANGELOG Unreleased: one paragraph.
  - CLAUDE.md: ARM answers a type in the provider's casing, and az's
    Traffic Manager SDK sends lower case.
- This handoff doc.

CI: run 47716111308, on 791b09f9f31d2c3b256f1fe258552018921776e3. All 30
jobs passed on the first attempt, with no reruns. That includes the three
`test` legs (ubuntu with `-race`, macOS, Windows) at 13 steps each, and
every terraform job, `azure-functions` and `azure-app` among them.

## Proof

### Tests and teeth-checks (each with `-count=1`)

- `go test ./internal/azure -run TestATypeAnswersWithItsRegisteredCasing
  -count=1`: FAIL before the fix (6 lines, the three non-canonical
  cases), `ok` after.
- Caught:
  - the `canonicalType` call removed;
  - the child segment rewritten too (the endpoint read
    `.../externalendpoints`);
  - an unhooked type changed.
- Not caught, so deleted: the first-registration guard and the
  top-level-only guard.

### Checks

- `gofmt -l .` empty, and `go vet ./...` clean.
- `go test ./... -count=1` exit 0, and `go test -race ./internal/...
  -count=1` exit 0.
- `node --test 'test/ui/*.test.js'` passed 122 of 122.
- `go test ./internal/core/` passed after the docs change.

### Real client (fixed binary, same script, every exit 0)

- `az network traffic-manager profile create`, `az resource show --ids`
  and `az resource list` read `Microsoft.Network/trafficManagerProfiles`.
- The endpoint reads `Microsoft.Network/trafficManagerProfiles/externalEndpoints`.
- The id is unchanged (lower-case segment), as decided.

## Out of scope (not built)

- The id casing: a profile az creates keeps `.../trafficmanagerprofiles/...`
  in its id, where Microsoft's examples answer `trafficManagerProfiles`.
  It is recorded under Intake's residual gaps ("ARM ids"). An id is a
  store key and part of Terraform state, so it needs its own measured
  plan and Bryan's approval.
- Types with no hook, which are still answered as sent.
- Resources stored before the fix keep their old type until they are
  written again.
- Any change to how a profile is created.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **The full IaC validation on Mac and Windows**, planned for Tuesday
  with fresh tokens. It is a separate job.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.
- The id casing above, if Bryan wants it built.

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
- an AKS cluster interrupted before its container;
- VMs, container apps, function apps and registries interrupted by a
  restart;
- this item (the Traffic Manager type casing).

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. Images a type needs that
  were not local were stood in for by tagging a local image under the
  needed name, and untagged afterwards (tags only):
  `docker tag nginx:alpine alpine:3.20`, `docker tag nginx:alpine
  registry:2`, `docker tag python:3.11-slim
  mcr.microsoft.com/azure-functions/python:4-python3.11`. A stand-in
  proves what Nimbus does with a container, NOT what the real image
  does: the "Functions host" stand-in restart-loops because it is not one.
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
- **Docker says a RESTARTING container is running.** `docker inspect`
  of one in a restart loop reads `Status: restarting`, `Running: true`,
  `Restarting: true` (Docker Desktop 4.98.0). Anything deciding "is it
  up" must read `Status`, not `Running` alone.
- **A test that asserts "another type is untouched" can go stale when
  that type gains its own rule.** The deployment-restart test used a
  containerless `Creating` VM as "another type"; this job's VM rule
  correctly failed it. The intent held, so the stand-in became a storage
  account. Check WHY a test fails before changing anything, and say so in
  the commit.
- **A finding about Azure's answer needs Azure's own words.** Real Azure
  cannot be reached offline, so the evidence here was Microsoft's example
  responses in `Azure/azure-rest-api-specs`, read with `gh api
  repos/Azure/azure-rest-api-specs/contents/<path>?ref=<sha> -H 'Accept:
  application/vnd.github.raw'` and pinned to the commit they were read
  at. Examples recorded against the live service (the
  `azuresdkfornetautorest...` names) are the strongest source available.
  The spec's request PATH is not evidence of the response's casing:
  Traffic Manager's path is lower-case and its responses are not.
- **What az sends is in its bundled SDK.** The URL templates are under
  `/opt/homebrew/Cellar/azure-cli/2.90.0/libexec/lib/python3.14/site-packages/azure/mgmt/<service>/`
  (`metadata = {'url': ...}`), so a survey of every type's casing is a
  grep, not a run per command. In zsh, `grep --include=*.py` fails as a
  glob; use Python's `os.walk` or bash.
- **Timing a restart against a create.** `rt/try.sh` (per type: vm, app,
  fn, acr) and before it `ak/try.sh` in the scratchpad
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
