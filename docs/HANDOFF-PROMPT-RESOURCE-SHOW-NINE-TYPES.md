# Handoff: az resource show resolves eight more hooked types; what comes next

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

The ROADMAP Intake entry said `az resource show` without `--api-version`
still failed for nine hooked top-level types. That list came from reading
the code; this job measured each type with az.

### Measured before (az 2.90.0, scratch server `--clouds azure`, ports 4910-4915)

Each type was created with its own az command, except the registry (see
the table), and then read with `az resource show --ids <id>` and no
`--api-version`.

| Type | Before | Version az sent (`--debug`, create or list, and show) |
|---|---|---|
| user-assigned identity (`az identity`) | Resource type userAssignedIdentities not found. | `2025-05-31-preview` |
| container registry (`az acr show`, not created) | Resource type registries not found. | `2026-03-01-preview` |
| Event Grid topic | Resource type topics not found. | `2021-10-15-preview` |
| Log Analytics workspace | Resource type workspaces not found. | `2025-02-01` |
| Traffic Manager profile | Resource type trafficManagerProfiles not found. | `2024-04-01-preview` |
| API Management service (`az apim`) | Resource type service not found. | `2022-08-01` |
| role assignment | Resource type roleAssignments not found. | `2022-04-01` |
| deployment (`az deployment group`) | Resource type deployments not found. | `2025-04-01` |
| management group | `argument --ids: invalid ResourceId value`, refused by az before any request | `2021-04-01` (not listed) |

- **The resolver** (`resource/custom.py`, `resolve_api_version`) takes the
  first stable version, and the first listed one when there is none. So a
  preview-only type resolves.
- **The management-group refusal** comes from `azure.mgmt.core.tools`:
  its `_ARMID_RE` requires `/subscriptions/` in every id. The resolver
  also reads only the subscription's provider list, so no version Nimbus
  lists would be read.
- **No other type is affected.** A scan of the registered hooks found
  exactly these nine top-level types outside both the spec table and
  `measuredAPIVersions`; the rest are child types, which az resolves
  through their parent.
- **No handler reads the version a request carries**, so listing one
  changes no behaviour.

### Built

- `measuredAPIVersions` (`internal/azure/arm.go`) holds the eight
  versions. The spec table still wins where both hold a type.
- Management groups are not listed. They are recorded under Known limits,
  not Intake, because the refusal is the client's and nothing Nimbus
  returns can change it.

## Commits

- `0799f7f` Test (`TestEightMoreHookedTypesListTheVersionAzSends` in
  `internal/azure/providers_test.go`). The `resolveLikeAz` helper now
  falls back to the first listed version, as az does.
- `7ca9a90` The fix.
- `96d4917` Docs:
  - ROADMAP: one Shipped entry (69).
  - ROADMAP Intake: the nine-types entry removed, so Intake is 5.
  - ROADMAP Known limits: one entry added (22).
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact extended.
- This handoff doc.

CI: run 47683505052, on 96d49170315da94dce218899b9e0c85a83dbfb5c.
- On the first attempt, 29 jobs passed. `test (macos-latest)` ran 13
  steps and failed on the known `TestAnAppsFQDNSurvivesARestart` flake
  (`TempDir RemoveAll cleanup: ... directory not empty`).
- The rerun of the failed job (attempt 2) passed all 13 steps, and the
  run is `success`.

## Proof

### Tests

`TestEightMoreHookedTypesListTheVersionAzSends` resolves each of the
eight to its measured version. It also checks that the four types from
2026-12-05 and a spec-table type (containerApps) are unchanged. It failed
before the fix at the first missing type.

### Teeth-checks

Each was run with `-count=1`, and each was caught by that test:

- deployments dropped;
- the identity version changed;
- role assignments dropped.

### Checks

- `gofmt -l .` was empty, `go vet ./...` was clean, and `node --test
  'test/ui/*.test.js'` passed 122 of 122.
- `go test ./...` and `go test -race ./internal/...` each FAILED once.
  - That run was made while the az proof was loading the machine.
  - Its output went to `/dev/null`, so the failing test is unknown.
- Then `go test ./...` passed, and two `go test -race ./internal/...`
  runs passed, with output kept.
- `go test ./internal/core/` passed after the docs change.

### Real clients (fixed binary, same script)

- `az resource show --ids` without `--api-version` printed the type and
  name for the identity, the Event Grid topic, the workspace, the Traffic
  Manager profile, the API Management service, the role assignment and
  the deployment.
- The registry now resolves its version and answers `(ResourceNotFound)`.
  Before, it stopped at "Resource type registries not found".
- The management group was still refused by az.
- A vnet and a container app gave the same `ResourceNotFound` as before.
- No container was left.

## Found, not fixed (report only)

Nimbus answers a Traffic Manager profile's `type` as
`Microsoft.Network/trafficmanagerprofiles`, all lower-case. The other
types keep their casing, and the hook registers
`Microsoft.Network/trafficManagerProfiles`. This was seen in the `az
resource show` output above. It was not compared with real Azure and not
traced. Measure it before deciding whether it is a bug.

## Out of scope (not built)

- Management groups (Known limits).
- Any change to the four types fixed on 2026-12-05.
- Any behaviour beyond the listed version.
- Creating a container registry, which needs `registry:2` locally.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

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
- **The Traffic Manager `type` casing** above (report only, not measured
  against Azure).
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
  `perl -e 'alarm 40; exec @ARGV' <cmd>` does the same job.
- **Shared role labels.** A Lambda and a GCP Cloud Function both carry
  `nimbus.role=function`; any sweep by label must be filtered by
  `core.Store.OwnedBy(cloud)`, as reattach is.
- **`exit=${PIPESTATUS[0]}` inside `$(...)` reports 0 whatever happened**,
  because the pipe ran in the substitution's subshell. Read the printed
  message as the evidence, or capture the exit code separately.
- **Keep test output.** A `go test` run with output sent to `/dev/null`
  that fails tells you nothing about which test failed; write it to a
  file.
- **Read the WHOLE client path, then run it anyway.** Reading az's
  `_set_ssh_defaults` missed two replica reads in the validators below
  it; only the az run found them, as a 404.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
