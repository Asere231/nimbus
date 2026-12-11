# Handoff — small measurements and docs

Written 2026-12-11, at the end of the job that did it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

The smallest remaining group of the 2026-12-09 "reported and not fixed"
findings, four items in the "only with a reason" tier:

1. Whether logs from a container app created with `az containerapp create`
   reach Log Analytics had never been measured.
2. The two races the 2026-12-06 flaky-test fix closed
   (`docs/HANDOFF-PROMPT-FLAKY-TESTS.md`) had never been looked for in the
   other tests.
3. `docs/CLIENTS.md` did not warn that `AWS_ENDPOINT_URL` breaks EKS tokens
   for `kubectl`.
4. Container-app `command`/`args` replace the image CMD and keep its
   ENTRYPOINT; whether that matches real Azure, and whether the divergence
   is stated where a user will see it, was not settled.

## The measurements (before any edit)

### Item 1 — Log Analytics ingestion

Against a scratch Nimbus (`--clouds azure`) with az 2.90.0 on 2026-12-11:
a resource group, `az monitor log-analytics workspace create`, the
workspace's customer id and shared key, an environment whose
`appLogsConfiguration` names that workspace, and a container app running
`nginx:alpine` with external ingress on port 80.

- **`az containerapp env create` and `az containerapp create` cannot be
  used against Nimbus at all** (see "A bug found outside the four items"
  below), so the environment and the app were created through ARM with
  `az rest`. The app's body carried ONLY `properties.environmentId`, which
  is the shape `az containerapp create` sends; Nimbus filled
  `managedEnvironmentId` from it, which is the field `workspaceForApp`
  (`internal/azure/logstore.go`) reads.
- Three requests to the app's FQDN, then
  `az monitor log-analytics query -w <customerId>`: the app's nginx access
  and error lines were in the workspace. **Ingestion works.**
- **But the documented query did not.** The first query was written the
  way Microsoft documents it, against `ContainerAppConsoleLogs_CL`, and was
  refused: `(BadArgumentError) "Log_s" is not a column this emulator knows
  (known: TimeGenerated)`. Nimbus named the table `ContainerAppConsoleLogs`;
  an unknown table is empty, so the refusal named a column and nothing
  about the table — exactly the "query an empty workspace and not know why"
  case this item was about. Microsoft's page,
  `learn.microsoft.com/en-us/azure/container-apps/log-monitoring` (fetched
  raw with curl, 2026-12-11): "You can view console logs by querying the
  `ContainerAppConsoleLogs_CL` table", and every example query on it starts
  with that name.

### Item 2 — the two race shapes

The flaky fix's two shapes: (a) a port probed with `freePort` and closed
before another process binds it, so a test running beside it can take the
port in the gap; (b) a background provisioning goroutine writing into a
`t.TempDir` data directory after the test has returned, so the directory's
cleanup fails with "directory not empty".

- **Shape (a)**: two helpers. `cmd/nimbus/home_test.go`'s `freePort` is the
  one the flaky fix already made safe (each attempt picks fresh ports and a
  busy-port exit is retried). `internal/engines/vm/vmtest/vmtest.go`'s
  `freePort` is used only by `AddForeign`, which records a port for a
  FOREIGN cloud's instance that the test then asserts is never bound — a
  stolen port changes nothing. Looks similar; cannot flake.
- **Shape (b)**: 24 test files set a short `ClusterTimeout`. Ten of them
  set `DataDir` and do not call `waitForProvisions`, `waitForEKSStarts` or
  `Shutdown`: `internal/azure/functionapp_reattach_test.go`,
  `aks_access_test.go`, `functionapp_restart_test.go`;
  `internal/gcp/gke_access_test.go`; `internal/aws/reattach_test.go`,
  `lambda_credentials_test.go`, `lambda_test.go`, `lambda_delete_test.go`,
  `sts_webidentity_test.go`, `lambda_failed_start_test.go` — 65 tests. Each
  package was compiled with `-race` and those tests run as four concurrent
  copies of `-test.count=20`: **0 failures, no "directory not empty", no
  data race**. Concurrent copies are the recipe that found the original
  races. This closes by measurement.

### Item 3 — the EKS warning

Where it belongs: `docs/CLIENTS.md`, `## Kubernetes`, the EKS paragraph
that already says the `aws` CLI must be on the PATH because the kubeconfig
shells out to it. What breaks (CLAUDE.md, measured 2026-12-03 with
aws-cli 1.40.33): with `AWS_ENDPOINT_URL` set, `aws eks get-token` presigns
its token for that endpoint, the cluster's token webhook refuses a token
not addressed to STS, and `kubectl` prints only `error: You must be logged
in to the server (Unauthorized)`.

### Item 4 — ENTRYPOINT

Nimbus's `run` engine runs `docker run IMAGE command… args…`, so both fields
replace the image's CMD and keep its ENTRYPOINT (recorded in ROADMAP since
2026-12-05). Microsoft's
`learn.microsoft.com/en-us/azure/container-apps/containers` (fetched raw
with curl, 2026-12-11), settings table: `command` — "The container's
startup command. | Equivalent to Docker's entrypoint field."; `args` —
"Start up command arguments. | Entries in the array are joined together to
create a parameter list to pass to the startup command." So real Container
Apps replace the entrypoint. Before this job the divergence was stated only
in ROADMAP; LIMITATIONS, RESOURCES and CLIENTS said nothing.

## A bug found outside the four items (recorded, NOT fixed)

`GET https://localhost:4701/subscriptions/00000000-0000-0000-0000-000000000000/providers/Microsoft.App?api-version=2024-11-01`
answers resource types `containerapps` and `managedenvironments` (each with
`apiVersions` `['2025-07-01']`) and **no `locations` field**. az validates
`--location` against that list client-side, so:

- `az containerapp env create -g rgla -n env1 -l eastus --logs-workspace-id … --logs-workspace-key …`
  → `ERROR: You cannot create a Containerapp environment in location
  eastus. List of eligible locations: .`
- `az containerapp create -g rgla -n web1 --environment env1 --image nginx:alpine …`
  → `ERROR: Location 'eastus' is not currently supported. To get list of
  supported locations, run az provider show -n Microsoft.App --query
  "resourceTypes[?resourceType=='containerApps'].locations"`

Neither sends a create. The ARM path works (`az rest`, Terraform). Per the
job's rule it was stopped on and reported, and Bryan approved recording it
as a ROADMAP Known limit (33 → 34). It looks like a small fix on a core
client path and is the natural next job.

## The decisions (approved by Bryan)

- Item 1: `ContainerAppConsoleLogs_CL` becomes the table and the old name an
  alias, so Microsoft's query works and nothing that worked breaks; docs
  name the `_CL` table with the other as a compatibility alias.
- Item 2: closes by measurement; no test changed.
- Item 3: the sentence as drafted.
- Item 4: a docs note, with the override recorded as not built (it would
  change the `run` engine, which also runs Cloud Run and sidecars).
- The locations bug: a Known limit.

One deviation from the approved plan, reported to Bryan: the item 4 note
was approved for `docs/LIMITATIONS.md`, but that file's opening paragraph
restricts it to structural limitations and sends everything else to the
ROADMAP. A not-built override is work, not structure, so the note went into
`docs/CLIENTS.md`, beside the container-app address, where a user pointing
a client at a container app reads.

## What was built

- **`internal/azure/logquery_tablename_test.go`** (new, written first and
  seen red): Microsoft's own query (`ContainerAppConsoleLogs_CL | where
  ContainerAppName_s == 'album-api' | project TimeGenerated,
  ContainerAppName_s, Log_s | take 100`) and the same with the old name
  must each return both rows — one stored under the new name and one under
  the old, as a `--persist` workspace written before the change holds.
  Before the change it failed: the constant was the old name and the query
  was refused naming `ContainerAppName_s`.
- **`internal/azure/logquery.go`**: `tableContainerAppConsole` is
  `ContainerAppConsoleLogs_CL`; `tableContainerAppConsoleAlias` is
  `ContainerAppConsoleLogs`; `canonicalTable` folds the alias into the
  documented name, and is applied to the query's table AND each row's table
  when rows are selected, and in `columnsForTable`.
- **Teeth-checks**, `-count=1`, each injection confirmed in the file with a
  fixed-string `grep -c` first: canonicalising only the query's table (not
  the row's) fails the test on the persisted row; disabling the alias fails
  it on the alias query. Restored after each; the package passed.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passed,
  `node --test 'test/ui/*.test.js'` 122 pass 0 fail.
- **Live proof**, rebuilt binary, az 2.90.0, 2026-12-11: after two requests
  to the app, `ContainerAppConsoleLogs_CL | where ContainerAppName_s ==
  'web1' and Log_s contains 'GET /probe' | project ContainerAppName_s,
  Log_s` returned the four lines (two access, two error), and
  `ContainerAppConsoleLogs | where Log_s contains 'GET /probe' | summarize
  count()` returned 4. The scratch server was stopped and no Nimbus
  container remained.

## Commits (all on `main`, pushed)

- `73efc05` Log Analytics: the container app console table is
  ContainerAppConsoleLogs_CL (code and test).
- `d023325` Docs: the small measurements group, closed or recorded.
  `go test ./internal/core/` passed before it, with the Known limits head
  count moved from 33 to 34.
- This handoff.

## Docs changed

- `docs/CLIENTS.md`: the EKS `AWS_ENDPOINT_URL` sentence in `## Kubernetes`;
  under "Storage and Key Vault addresses", the container-app ENTRYPOINT
  divergence (sourced) and the `ContainerAppConsoleLogs_CL` table with its
  alias.
- `README.md`: the example query uses `ContainerAppConsoleLogs_CL`.
- `docs/ROADMAP.md`: the head says 34 Known limits; the new Known limit for
  the locations bug; the sources table names `ContainerAppConsoleLogs_CL`
  (alias `ContainerAppConsoleLogs`); the flaky-tests entry's "Leaves out"
  replaced by the audit's result; the command/args entry records the
  divergence as sourced and stated, the override still not built.
- `docs/CHANGELOG.md`, Unreleased: the table rename, and the two CLIENTS
  warnings.
- `CLAUDE.md`: a fact on the table name, the alias, and why
  `canonicalTable` has to be applied to rows as well as the query.

## CI

Run 48807197002 on `d023325`: **success, 30 of 30 jobs green.** One green
run is evidence, not proof.

## What is NOT done, and must not be started from this handoff

The locations bug (now a Known limit) needs its own plan and Bryan's
approval. The ENTRYPOINT override is not built. The other "reported and not
fixed" groups (AKS node pools, expired credentials); every Intake item;
`docs/SHORTCOMINGS.md`; anything in the "do not redo" list of
`docs/HANDOFF-PROMPT-ARM-IDS.md`; no Postgres engine, WAF, or Fraud
decision. If a later job finds a real Nimbus bug outside its scope, it
stops and reports it with the exact client call and response, and fixes
nothing without its own plan and Bryan's approval.

Reading CI means reading the run whose `headSha` is the pushed commit, then
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed. The
known non-failures are in ROADMAP's `## Reading CI`: `test (macos-latest)`
cancelled with `steps=0` (no runner allocated), and the closed pipe chain,
after which a new red from a pipe is a new shape to measure.
`TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are fixed; a new failure in
either is a finding.
