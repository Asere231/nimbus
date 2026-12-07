# Handoff: a new resource's id takes its hooked type's casing; what comes next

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

The previous job made a Traffic Manager profile's `type` answer
`Microsoft.Network/trafficManagerProfiles` (`canonicalType`, from the
casing each hook was registered under, in `Server.hookTypes`). It left the
id alone and recorded it under Intake's residual gaps ("ARM ids"): a
profile az creates through `trafficmanagerprofiles` kept that segment in
its id. This job fixed that gap and removed the line from Intake.

### Traced and measured before deciding

- **Where an id comes from:** `parseTarget` (`internal/azure/ids.go`)
  builds it from the request path. On create, `put`
  (`internal/azure/arm.go`) stores it as `Resource.ID` and `body["id"]`.
  On a later write, `put` deliberately keeps the existing id, so a client
  using different casing cannot rename a resource.
- **How it is looked up:** the store keys every id lower-cased
  (`internal/core/store.go`, `key()`). `Get`, `Exists`, `Update`,
  `Delete`, the delete cascade (prefix match on the key) and the parent
  walk all compare that key. The visualizer lower-cases `parentId`
  (`internal/ui/static/graph.js`).
- **So:** no lookup, list or delete could miss whatever casing a stored id
  carries. Only the returned id string differed. That made "canonicalise
  the key" and "canonicalise the returned id" the same safe change when
  done on the stored id.
- **Re-verified source:** Microsoft's trafficmanager 2022-04-01 examples
  in `Azure/azure-rest-api-specs`, at commit
  `8e8e976d905118afc4132737d6ffcadf000a1b3f`, at
  `specification/trafficmanager/resource-manager/Microsoft.Network/TrafficManager/stable/2022-04-01/examples/`.
  `Profile-GET-WithEndpoints`, `Profile-PUT-NoEndpoints` and
  `Profile-GET-ByResourceGroup` hold 8 ids, all `trafficManagerProfiles`,
  none lower-case.
- **Terraform, before:** azurerm 4.x addresses `trafficManagerProfiles`
  (and `ExternalEndpoints`). A scratch apply of a profile and an external
  endpoint put camel-case ids in state, and the plan was clean (exit 0).
  So only profiles az creates were affected.

### Decided by Bryan

Option A: correct the type segment of the id when a resource is created.
An id is stable once created: a pre-fix id keeps its casing, with no
response-only rewriting and no correction on a later write. Only deleting
and re-creating the resource changes it.

### Built

- `canonicalID` (`internal/azure/arm.go`) gives the id's OWN provider-type
  pair (the last `providers/{namespace}/{type}`) the hook's casing. It
  leaves the name, child segments, unhooked types, and an extension
  resource's scope (another resource's id) as sent.
- `put` calls it on `t.ID` and `t.ParentID` in an `else` branch of the
  existing-resource check, so only on create.
- A first version rewrote EVERY `providers` pair. That would also have
  changed a diagnostic setting's scope on an az-created profile, which is
  another type's id. It was narrowed to the last pair before committing,
  and the test pins the extension case.

## Commits

- `3bb1d8c` Test: `TestAnIDTakesItsHookedTypeCasingAtCreate`
  (`internal/azure/arm_idcasing_test.go`). Cases:
  - the lower-case path az sends, with a mixed-case name kept;
  - an endpoint under it (parent segment corrected, child segment as
    sent);
  - a lower-cased namespace;
  - an unhooked type;
  - a GET by the returned id and by the creation path;
  - the stored `Resource.ID`, and the endpoint's `ParentID`;
  - a pre-fix id staying stable on a re-PUT;
  - a delete by the corrected id cascading to the endpoint.

  It failed for the first three cases and the `ParentID`. The previous
  type test's "id unchanged" assertion, which pinned the old decision, was
  removed from `arm_typecasing_test.go` in this commit.
- `dbbe9c9` The fix, plus the extension-resource case in the test.
- `575dd5e` Docs:
  - ROADMAP: one Shipped entry (75), the type entry points to it, and the
    "ARM ids" residual gap is removed from Intake.
  - CHANGELOG Unreleased: the Traffic Manager paragraph extended.
  - CLAUDE.md: the casing fact updated, including that the store keys ids
    lower-cased.
- This handoff doc.

CI: run 47720452286, on 575dd5ec9cfa560a85236cff6797744291f02590. All 30
jobs passed on the first attempt, with no reruns. That includes the three
`test` legs (ubuntu with `-race`, macOS, Windows) at 13 steps each, and
every terraform job, `azure-functions` and `azure-app` among them.

## Proof

### Tests and teeth-checks (each with `-count=1`)

- `go test ./internal/azure -run TestAnIDTakesItsHookedTypeCasingAtCreate
  -count=1`: FAIL before the fix, `ok` after.
- Caught:
  - the create branch emptied;
  - the rewrite applied to existing resources too (the pre-fix id moved);
  - `ParentID` left as sent;
  - every `providers` pair rewritten (the extension resource's scope
    changed).

### Checks

- `gofmt -l .` empty, and `go vet ./...` clean.
- `go test ./... -count=1` exit 0, and `go test -race ./internal/...
  -count=1` exit 0.
- `node --test 'test/ui/*.test.js'` passed 122 of 122.
- `go test ./internal/core/` passed after the docs change.

### Real clients (scratch `--persist` server)

az 2.90.0, every exit 0:

- A profile created on the OLD binary, read with `az network
  traffic-manager profile show` after a restart onto the new one, still
  reads `.../trafficmanagerprofiles/tmold`, as decided.
- `az network traffic-manager profile create` on the new binary returns
  `.../trafficManagerProfiles/tmnew`, and the endpoint `.../trafficManagerProfiles/tmnew/externalEndpoints/ep1`.
- `az resource show --ids` finds the profile by the returned id and by the
  lower-case spelling, and the endpoint by its id.
- `az resource list -g` lists all three ids.
- `az resource delete --ids <returned id>` removed the profile and its
  endpoint, leaving `tmold`; the group delete then cleared it.

Terraform (azurerm 4.x, from the plugin cache):

- A `terraform plan` of the old binary's state, served by the new binary,
  reported no changes (exit 0), and `terraform destroy` succeeded.
- A fresh `terraform apply` on the new binary, then `terraform plan`:
  no changes (exit 0).

So the id change shows as nothing to Terraform: azurerm already sends the
canonical casing.

## Out of scope (not built)

- An id created before the fix keeps its casing for good.
- An extension resource's scope, which is another resource's id.
- An id's child segments (azurerm sends `ExternalEndpoints`, az
  `externalEndpoints`); both stay as sent.
- Types with no hook.
- Any change to how a profile is created.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **The full IaC validation on Mac and Windows**, planned for Tuesday
  with fresh tokens. It is a separate job.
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
- an AKS cluster interrupted before its container;
- VMs, container apps, function apps and registries interrupted by a
  restart;
- the Traffic Manager type casing;
- this item (ARM ids take their hooked type's casing at create).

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
- **Check how the STORE compares before designing around a key.** The
  prompt for this job framed the design as "canonicalise the store key, or
  only the returned id"; reading `core/store.go` first showed the key is
  already lower-cased, which collapsed both options into one and removed
  the risk the prompt was worried about. Read the comparison before
  weighing designs that depend on it.
- **A Terraform measurement against a scratch server.** A scratch config
  with `metadata_host = "localhost:<azure-port>"` and the lab credentials
  works offline from `~/.terraform.d/plugin-cache` (set in
  `~/.terraformrc`). The scratch `--home` reuses the CA that is already in
  the macOS keychain, so azurerm trusts it. `ids/apply.sh` (fresh
  `--persist` server, apply, plan, stop with the data kept) and
  `ids/plan.sh` (restart a given binary on the kept data, then plan) in
  the scratchpad measure "what does a new binary do to an old state".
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
