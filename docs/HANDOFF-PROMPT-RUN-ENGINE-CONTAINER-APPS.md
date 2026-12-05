# Handoff: engine port reservations, container app event streams, provider API versions; what comes next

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

Three report-only run engine / container apps bugs, each measured before
anything changed.

### Measured before

Binary at `295a19e`, scratch server `--clouds azure,aws` (memory only) on
ports 4850-4855, az 2.90.0 with its own `AZURE_CONFIG_DIR`, aws-cli 1.40.33.

- **Event stream.**
  - An app `web` in env1 (group rg1) and an app `web` in env2 (group rg2)
    both reported `https://localhost:4851/_nimbus/containerapps/web/eventstream`.
  - A GET of that URL answered 404 `InvalidResourceType`. Nothing serves it.
- **Ports.**
  - Four `aws lambda create-function` calls 150 ms apart: two ended
    `Failed` with `Bind for 127.0.0.1:9102 failed: port is already
    allocated`. Their containers stayed `Created`.
  - Two calls made at the same instant did NOT collide. Two concurrent
    `FreePort` probes collide on their own `net.Listen`, as CLAUDE.md
    already warns.
  - Two AKS clusters PUT 100 ms apart: the second failed with `listen tcp4
    127.0.0.1:6443: bind: address already in use`.
  - Two registries PUT 100 ms apart both answered loginServer
    `localhost:5001`; the second container failed on `127.0.0.1:5001`.
    `registry:2` was not local, so `nginx:alpine` was tagged as it for the
    measurement, which kept it offline; the tag was removed afterwards.
- **`az resource show` without `--api-version`.**
  - For `.../containerApps/web` it failed with `Resource type containerApps
    not found.` (exit 1). With `--api-version 2024-03-01` it answered
    `Succeeded`.
  - `--debug` showed the one deciding request,
    `GET /subscriptions/{sub}/providers/Microsoft.App?api-version=2024-11-01`,
    answered `"resourceTypes": []`. Every namespace answered that way.
  - So `managedEnvironments` and `virtualNetworks` failed the same way.

### What the sources say (read from the installed az 2.90.0, offline)

- `resource/custom.py`, `resolve_api_version`: az finds the type in the
  provider's `resourceTypes` case-insensitively and takes the first
  version without "preview". For a child, it looks up only the top-level
  type.
- `containerapp/custom.py`, `stream_containerapp_logs`: az keeps everything
  in `eventStreamEndpoint` before `/subscriptions/`. It then appends
  `/subscriptions/{sub}/resourceGroups/{rg}/containerApps/{name}/eventstream`.
  The old value had no `/subscriptions/` in it.

### Built

- **Event stream.** It is now
  `{PublicURL}/_nimbus/containerapps/subscriptions/{sub}/resourceGroups/{rg}/containerApps/{name}/eventstream`
  (`internal/azure/containerapp.go`).
  - It is keyed by what makes an app unique in ARM, in the shape az builds.
    It is not keyed by the FQDN, because an app with no ingress has none.
  - It uses the casing the app was created with, so an update in other
    casing does not move it.
  - It is still not served.
- **Lambda** (`internal/engines/funcs/ports.go`). This is the `run`
  engine's shape:
  - `allocPort` reserves under the engine's lock. It skips reservations in
    flight, registered functions and OS-taken ports.
  - The reservation is released when Start returns.
  - `runPublished` retries once on the next free port after `port is
    already allocated` or `address already in use`. It removes the
    `Created` container first.
- **k3s** (`registry.register` in `internal/engines/k3s/cluster.go`) and
  **ACR** (`registries.register` in `internal/azure/acr.go`).
  - Both already registered a cluster or registry with its port the moment
    they chose it. Now choosing and registering are one locked step that
    skips every registered port, so the registration is the reservation.
  - There is no retry on another port. The port is already in what the
    client was told: a GKE create's endpoint, a registry's loginServer.
  - A registry port recovered from a stored loginServer is kept, as before.
- **Provider listing** (`providerJSON` in `internal/azure/arm.go`).
  - Each namespace lists the spec table's types under it, each with
    `apiVersions: [<the table's version>]`.
  - Names are the table's lower-cased keys. Types outside the table are
    not listed.

## Commits

- `48ae65e` Tests (all failing first, each for the right reason):
  - `internal/engines/funcs/ports_test.go`
  - `internal/engines/k3s/ports_test.go`
  - `internal/azure/acr_ports_test.go`
  - `internal/azure/containerapp_eventstream_test.go`
  - `internal/azure/providers_test.go`
- `1aa933e` Event stream keyed by subscription, group and name.
- `5fa3cf7` Provider resource types.
- `1a1671e` Lambda reservation and retry.
- `44d5a1c` k3s choose-and-register.
- `12dbf43` ACR choose-and-register.
- `ba7ff53` Docs: a Shipped entry (57 now), three Intake entries replaced by
  three, CHANGELOG Unreleased and CLAUDE.md. Its message says "14 Intake
  now", which is wrong.
- `21bd767` Docs fix: the head says 13 under Intake.
  `TestTheRoadmapHeadCountsWhatLaterHolds` caught the miscount, but only
  after `ba7ff53` was already pushed.
- This handoff doc.

CI: run 47584139248, on 21bd76784ce85e268191e840eb03072230d9e103 (the six code commits and both docs commits went in two pushes; CI ran on the last). All 30 jobs passed on the first attempt; `test (macos-latest)` ran 13 steps. `go test ./...` on that tree exited 0.

## Proof

### Teeth-checks

Each injection was run against the whole package, then restored:

| Injected bug | Caught by |
|---|---|
| event stream keyed by name alone | `TestSameNamedAppsInTwoEnvironmentsHaveTwoEventStreams` |
| `resourceTypes` empty | both provider tests |
| wrong API version | `TestAProviderListsItsTypesWithAnAPIVersion` |
| ACR ignores registered ports | `TestTwoRegistriesGetTwoLoginServers` |
| k3s ignores registered ports | `TestTwoNewClustersGetTwoPorts` |
| Lambda never reserves | `TestTwoFunctionsStartedTogetherGetTwoPorts` |
| Lambda ignores registered functions | `TestAFunctionPortIsHeldWhileRegisteredAndReleasedAfterAFailedStart` |
| Lambda never releases | the same test |
| Lambda no retry | both retry tests |

The wrong-API-version run also tripped the known flaky
`TestAnAppsFQDNSurvivesARestart`. That failure is unrelated to this
change.

`TestAnAppsEventStreamIsStableAcrossReadsAndUpdates` passed before and
after the fix, as it should: it guards the single-app case.

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited 0,
`go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary, same scratch setup)

| Command | Result |
|---|---|
| two apps `web` in rg1/env1 and rg2/env2 | `.../resourceGroups/rg1/containerApps/web/eventstream` and `.../rg2/...`, distinct |
| `az resource show --ids <app>` (no api-version), both apps | `web Succeeded <its own stream>`, exit 0 |
| same with `--api-version 2024-03-01` | `Succeeded`, exit 0 |
| `az resource show --ids <env1>` (no api-version) | `env1`, exit 0 |
| `az resource show --ids <vnet>` (no api-version) | `Resource type virtualNetworks not found.`, exit 1 (expected, outside the spec table) |
| four Lambdas created 150 ms apart | all `Active` on 9100-9103; every `aws lambda invoke` returned 200 |
| two registries PUT 100 ms apart | `localhost:5001` and `localhost:5002`; both containers Up |
| two AKS clusters PUT 100 ms apart | 6443 and 6444; both `Succeeded` |
| destroy everything | no `nimbus-*` container left |

## Real bugs found outside this item (recorded in ROADMAP Intake, not fixed)

- **`az containerapp logs show` fails with `KeyError: 'name'`** for an app
  with external ingress.
  - `_ping_containerapp_if_need` (`containerapp/_validators.py`) parses
    `properties.environmentId`.
  - Nimbus returns only `managedEnvironmentId`:
    `az rest ... --query "properties.[environmentId,managedEnvironmentId]"`
    printed `None` and the environment id.
  - Measured on the fixed binary. Even past that, nothing serves the event
    stream (404).
- **A Lambda whose container failed to start stays `Created` after
  `aws lambda delete-function`.**
  - Measured on the binary before the port fix: `nimbus-lambda-f4-...` and
    `nimbus-lambda-f6-...` had to be removed by hand.
  - A refused publish now removes its container before the retry. Other
    `docker run` failures were not re-measured.
- **`az resource show` without `--api-version` still fails for types
  outside the spec table** (virtual networks, storage accounts, vaults,
  managed clusters). Nimbus records no API version for them.

## Out of scope (not built)

- Serving the event stream or log stream.
- `environmentId` on container apps.
- API versions for types outside the spec table.
- Revisions, scaling, replicas, Log Analytics.
- The bare `docker.FreePort` itself. It is still exported, and nothing in
  production calls it now.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **A relative `--home` makes every instance fail to start** (measured):
  Docker refuses the CA bind mount.
- **The google provider's `setMetadata` 404** (measured): changing GCE
  `ssh-keys` in place fails.
- **The in-flight shutdown gap** for container apps, Cloud Run and Cloud
  Functions still starting at shutdown.
- **`az login` as a limited service principal fails under
  `--enforce-iam`**: `GET /subscriptions` is evaluated at scope `/`.
- **The `.default` audience keeps a trailing slash** (`aud:
  "6dae42f8-.../"`; Entra v2 gives the bare GUID).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`, 12/30 with `-race`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **A certificate's secret carries no `managed` field** (measured).
- **The three new Intake entries above.**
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
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Every source above was read from installed
  packages. No image was pulled.
- **Scratch servers.**
  - Use an ABSOLUTE `--home <scratch>`, after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <home>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <scratch> --azure-port <port> --run`.
  - Then `az login --service-principal -u
    00000000-0000-0000-0000-000000000002 -p nimbus --tenant
    00000000-0000-0000-0000-000000000001 --allow-no-subscriptions`.
  - A container app with an inline body works with `az rest --method put`.
    The `containerapp` commands are in core az 2.90.0.
- **Port races.**
  - Stagger creates: about 150 ms for Lambda, 100 ms for clusters and
    registries.
  - Creates made at the same instant collide on their own `net.Listen`
    probes and hide the bug.
- **Shell.** The tool shell is zsh, which does not word-split variables, so
  put multi-argument commands in a file and run them under `bash`. Python
  one-liners with nested quotes are safer as files. macOS `sed` has no
  `\b`; use `perl -pi -e` or Python.
- **Teeth-checks.** Copy the file aside and restore it. Never use `git
  checkout`, which would discard uncommitted work.
- **Run the docs tests before committing docs.**
  `go test ./internal/core/` holds `TestTheRoadmapHeadCountsWhatLaterHolds`.
  Do not chain `| tail` before `&& git commit`: the pipe hides the failure.
- **CI.**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
  - `terraform azure-functions` has a known timer race, and
    `TestAnAppsFQDNSurvivesARestart` is a known flake. Rerun both first.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
