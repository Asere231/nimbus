# Handoff: Azure auth -- a limited principal can az login; a .default audience has no slash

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

Two recorded Azure auth bugs. Both were measured again before anything
changed.

### Bug 1: `az login` as a limited principal failed under `--enforce-iam`

**Measured before.** A scratch server with `--clouds azure --enforce-iam`
on ports 4880-4885, and az 2.90.0. A service principal
(`11111111-1111-1111-1111-111111111111`) held Reader at
`/subscriptions/00000000-0000-0000-0000-000000000000` and nothing at `/`.

- `az login --service-principal ...` exited 1 with `(AuthorizationFailed)
  ... does not have authorization to perform action
  'Microsoft.Resources/subscriptions/read' over scope '/'`.
- `--allow-no-subscriptions` failed the same way, because a 403 is an
  error and not an empty list.
- With `--enforce-iam` off, the same principal logged in (exit 0).

**Where.**
- `authorize` (`internal/azure/authz.go`) judged `GET /subscriptions` as
  `armAction`'s `Microsoft.Resources/subscriptions/read` at `/`.
- `listSubscriptions` (`internal/azure/arm.go`) listed every
  subscription.
- The AKS in-cluster proof had worked around this with Reader at `/`,
  which grants every subscription. That workaround existed only in the
  docs (CLAUDE.md and the ROADMAP Intake). No script or example granted
  it.

**Built.**
- `authorize` no longer refuses `GET`/`HEAD /subscriptions`; the listing
  decides.
- `listSubscriptions` lists each subscription the caller holds a role
  assignment at, above (`/`) or below (a resource group, a resource),
  whatever the role (`subscriptionVisible`, `assignmentScopes`).
- A caller with no assignment gets an empty list, never a 403.
- An unrestricted caller, and a server without enforcement, see every
  subscription.
- `armAction` is unchanged, so the explainer is unchanged.
- **The "below" rule is Nimbus's choice.** Real ARM lists "the
  subscriptions a caller can see", and that case was not measured
  against it.

### Bug 2: a `.default` audience kept a trailing slash

**Measured before**, against `/{tenant}/oauth2/v2.0/token` with
`client_credentials`, as MSAL calls it. EVERY `.default` scope gained a
slash:

| Scope | aud before |
|---|---|
| `6dae42f8-.../.default` | `6dae42f8-.../` |
| `https://management.core.windows.net//.default` | `https://management.core.windows.net//` |
| `https://vault.azure.net/.default` | `https://vault.azure.net/` |
| `api://myapp/.default` | `api://myapp/` |

The v1 `resource=` form already gave the bare value.

**Where.** `handleToken` (`internal/azure/identity.go`) trimmed `.default`
and kept the slash before it.

**Built.**
- The audience is the scope with `/.default` removed.
- A non-`.default` scope, the v1 form, and a request with neither are
  unchanged, because the suffix `/.default` is not on them.
- The only reader of `aud` is AKS token review (`aks_access.go`). It still
  accepts the slashed form, because az caches a token for up to an hour.

## Commits

- `34ff786` Tests: `subscriptions_visible_test.go` and
  `token_audience_test.go`. They failed for the right reasons before the
  fix.
- `b730d95` The subscription listing.
- `5ad5d9e` The audience.
  - It also changes one expectation in `arm_test.go`
    (`TestClientSecretTokenHasParsableClaims`), which pinned the old
    slashed audience. That was a test asserting the bug.
- `330d29a` Docs:
  - ROADMAP: two Shipped entries, 61 now.
  - ROADMAP: both Intake entries removed, so Intake is 10.
  - CHANGELOG Unreleased.
  - CLAUDE.md: two facts replace the recorded bug.
- This handoff doc.

CI: run 47592956559, on 330d29a0a923e059995a1a12f30fc00e30fcc1e4. All 30
jobs passed on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestReaderAtTheSubscriptionListsIt`
- `TestARoleBelowTheSubscriptionMakesItVisible`
- `TestNoRoleAnywhereListsNoSubscription`: 200 and an empty list.
  Somebody else's assignment does not count.
- `TestAnAssignmentInAnotherSubscriptionDoesNotShowThisOne`
- `TestTheSubscriptionListIsUnchangedForTheUnrestrictedAndWithoutEnforcement`:
  also covers reading ONE subscription, which is still refused without a
  role.
- `TestADefaultScopeAudienceIsTheResourceItNames`
- `TestANonDefaultAudienceIsUnchanged`
- `TestAKSTokenReviewAcceptsTheBareAndTheSlashedAudience`

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| the list is judged at `/` again | three listing tests |
| no visibility filter | the no-role and other-subscription tests |
| "below" not counted | the resource-group test |
| any assignment counts | the other-subscription test |
| scopes ignore the principal | the no-role test |
| trim `.default` only | the audience tests |
| trim every slash | the audience test (ARM's `https://management.core.windows.net/` keeps its own) |
| AKS review refuses the slashed form | the review test |
| a non-`.default` scope is trimmed too | the non-default test |

The first "no visibility filter" injection did not compile (an unused
variable), and that proves nothing. It was redone so that it built.

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test -count=1 ./...`
exited 0, `go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

`TestAnAppsFQDNSurvivesARestart`, the known flake, failed once in five
local runs of `./internal/azure/`.

### Real clients (fixed binary, `--enforce-iam`, az 2.90.0)

| Principal | Command | Result |
|---|---|---|
| Reader at the subscription | `az login --service-principal ...` | exit 0; `az account list` lists `00000000-...0000`; `az group list` answers |
| Reader of resource group `team` only | `az login ...` | exit 0; the subscription is listed; `az group show -n team` answers |
| same | `az group list` | refused at the subscription for `Microsoft.Resources/subscriptions/resourceGroups/read`, as its role says |
| no role anywhere | `az login ...` | exit 1, `No subscriptions found for 3333...` |
| same | `az login ... --allow-no-subscriptions` | exit 0, tenant-level account |
| each of them | `az account get-access-token --resource 6dae42f8-4368-4678-94ff-3960e28e3630` | aud `6dae42f8-4368-4678-94ff-3960e28e3630` |
| each of them | `--resource https://management.core.windows.net/` | aud `https://management.core.windows.net/` |
| each of them | `--resource https://vault.azure.net` | aud `https://vault.azure.net` |

The server was stopped and no `nimbus-*` container was left.

No real Nimbus bug outside these two was found.

## Out of scope (not built, not measured)

- Reading ONE subscription (`GET /subscriptions/{id}`) is still decided
  by its own action, so a group-only principal is refused it.
- Management-group membership is not modelled. An assignment at a
  management group does not make a subscription visible.
- What real Entra puts in `aud` for each Microsoft URI resource. Nimbus
  uses the resource as the client named it.
- Any other token claim, and how roles are assigned.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **The in-flight shutdown gap**: container apps, Cloud Run services and
  Cloud Functions still starting when Nimbus shuts down.
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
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
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. This item ran no
  container at all.
- **Scratch servers.**
  - Use a scratch `--home` (relative or absolute), after copying
    `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
    `<home>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <dir>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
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
