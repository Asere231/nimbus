# Handoff: clusters, functions and services stay with their own cloud across a restart; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-05, on `main`)

The Intake item "Clusters, functions and container apps cross-adopt after
a `--persist` restart, as instances did". It was found by reading, so it
was measured before anything changed. It needed no new state:
`core.Store.OwnedBy(cloud)` already existed for the vm engine.

### Measured before

Binary at `223a687`, scratch `--persist` server with `--clouds
azure,aws,gcp` on ports 4810 to 4815. Resources created through each
cloud's REST API: one AKS, one EKS and one GKE cluster, a Lambda, an Azure
container app and a Cloud Run service. Then a SIGTERM and a restart.

- Before the restart, each cluster's stored body carried only its own
  cloud's fields, and each mirrored `Nimbus.Kubernetes/*` object carried
  its own cloud.
- After the restart, every cluster's body carried all three clouds'
  fields: `status`, `endpoint`, `masterAuth`, `certificateAuthority` and
  `properties.provisioningState`. The GKE cluster's API read
  `status: ACTIVE` and endpoint `https://127.0.0.1:6700`, which is EKS's
  wording; before the restart it read `RUNNING` and `127.0.0.1:6700`.
- Every mirrored Kubernetes object, including AKS's and GKE's nodes and
  services, now said `cloud: aws`. Each cloud's k3s watcher re-mirrored
  the others' pods as its own.
- The Lambda, the container app and the Cloud Run service still answered
  (`{"ok": true}`, 200, 200), because each proxy is built from its own
  engine. The other clouds' engines held them silently.

Cause: the k3s, functions and `run` engines' role labels are shared across
clouds. Every cluster's server is `role=server`; Lambda and Cloud Functions
are both `role=function`; Azure container apps and Cloud Run are both
`role=service`. Each cloud's `reattach` passed `s.store.Exists` as `keep`.

### Built

Each cloud's `reattach` (`internal/{aws,azure,gcp}/server.go`) computes
`mine := s.store.OwnedBy("<cloud>")` once and passes it to every engine
whose label is shared: k3s, vm and lambda on AWS; k3s, vm and apps on
Azure; k3s, vm, services and functions on GCP. Azure's registries
(`registry`) and function apps (`functionapp`) still use `Exists`, because
no other cloud uses those labels.

## Commits

- `d06654e` Tests: a multi-cloud restart adopts only each cloud's own
  clusters, functions and services (new helper package
  `internal/engines/foreigntest`, vmtest's sibling)
- `c42bbea` Each cloud reattaches only its own clusters, functions and
  services
- `d766bb6` Docs: ROADMAP (the Intake item is now a Shipped entry; heads
  54 Shipped, 21 Known limits, 13 Intake), CHANGELOG Unreleased, CLAUDE.md
  (the vm fact updated with the measurement)
- this handoff doc

CI: run 47539881649 on d766bb6401ba776fbd045c89b06f6c61ba7e123a
attempt 1 failed only on `test (ubuntu-latest)`, with the known
`TestAnAppsFQDNSurvivesARestart` flake (`TempDir RemoveAll cleanup: ...
directory not empty`). After rerunning the failed job, attempt 2 passed:
all jobs success, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestAMultiCloudRestartAdoptsOnlyAWSClustersAndFunctions`
  (`internal/aws/reattach_test.go`)
- `TestAMultiCloudRestartAdoptsOnlyAzureClustersAndContainerApps`
  (`internal/azure/functionapp_reattach_test.go`)
- `TestAMultiCloudRestartAdoptsOnlyGCPClustersFunctionsAndServices`
  (`internal/gcp/reattach_test.go`)

Each one puts the cloud's own resources beside the other clouds'
resources in one store and one Docker `Fake`. It then requires that the
cloud's own resources are adopted, that no foreign one is in any engine,
and that every foreign body is byte-identical afterwards. All three failed
before the fix, for the right reason (foreign clusters adopted with
`status: FAILED` written into them, a Cloud Function in the Lambda engine,
Cloud Run in the container-app engine and the reverse). The single-cloud
restart tests (`TestARestartAdoptsEveryEnginesContainers`,
`TestARestartAdoptsAFunctionAppIntoItsOwnEngine`, the SSH restart tests)
pass unchanged.

### Teeth-checks

Each of the seven call sites was swapped back to `s.store.Exists` on its
own, and the whole package was run each time. Each swap failed exactly
that cloud's new test and nothing else:
AWS k3s, AWS lambda, Azure k3s, Azure apps, GCP k3s, GCP services, GCP
functions.

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` and
`go test -race ./internal/...` all ok locally (the `TestAnAppsFQDNSurvivesARestart`
flake showed once on CI, not locally; see CI above), `node --test 'test/ui/*.test.js'` 122/122.

### Real clients

Fixed binary, fresh absolute scratch home with the CA copied in,
`--persist --clouds azure,aws,gcp` on 4810 to 4815. Clients: az 2.90.0
(own `AZURE_CONFIG_DIR`, `nimbus az register --run`, the lab service
principal), gcloud (own `CLOUDSDK_CONFIG`, `nimbus gcp register --run`),
aws-cli, kubectl.

- Created: `az group create`, `az aks create`, the container app through
  `az rest`, `gcloud container clusters create`, `aws lambda
  create-function`, `aws eks create-cluster`. Cloud Run was created
  through its Admin API with curl, because `gcloud run deploy` speaks
  Knative, which Nimbus serves read-only (it answered the documented 501).
- After the SIGTERM all 6 containers were kept. After the restart, the
  state was identical to before: each cluster's body had only its own
  fields, and the mirrored objects stayed 2 per cloud with their own cloud.
- `gcloud container clusters describe`: `RUNNING 127.0.0.1:6700`. `aws eks
  describe-cluster`: `ACTIVE https://127.0.0.1:6600`. `az aks show`:
  `Succeeded`.
- `kubectl get nodes` was Ready on AKS (admin credential) and EKS
  (`env -u AWS_ENDPOINT_URL`).
- After the restart, the Lambda invoke returned `{"ok": true}`, and the
  container app FQDN and the Cloud Run URL both answered 200.
- Deleting everything (`aws lambda delete-function`, `aws eks
  delete-cluster`, `gcloud container clusters delete`, the Cloud Run
  DELETE, `az group delete`) left zero `nimbus` containers.

### An interruption worth knowing

The first live attempt failed with `no space left on device`, writing the
EKS webhook file. After Bryan freed space, Docker had been cleared: no
containers and no images. The images (k3s, lambda python 3.12,
nginx:alpine) were pulled again with `docker pull` before the proof was
rerun from a fresh home.

## Real bugs found outside this item

None.

## Out of scope (not built)

Repairing a store that a pre-fix restart already rewrote: the foreign
fields stay until something rewrites them (by reading, not measured).

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`).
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
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - DynamoDB: `Select=ALL_PROJECTED_ATTRIBUTES` with no index; an index
    query's `LastEvaluatedKey` shape.
  - Deployments: a running deployment reporting Creating; a deployment
    stuck after a mid-run restart.
  - Storage/blob: no blob operation honours conditional headers; ARM
    public access not reaching the data plane; container metadata not
    saved to disk.
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, the instance shutdown leak, the cross-cloud reattach of
instances, the Azure function-apps shutdown, GKE in-cluster authorization,
AKS in-cluster authorization, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime. The three images were re-pulled with `docker
  pull` after Docker had been cleared, which is setup, not Nimbus at
  runtime.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly.
- az against a scratch server: `export AZURE_CONFIG_DIR=<scratch>/azcfg`,
  `nimbus az register --home <scratch> --azure-port <port> --run`,
  `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca.pem`, then `az login
  --service-principal` with the lab principal. gcloud: `export
  CLOUDSDK_CONFIG=<scratch>/gccfg`, `nimbus gcp register --gcp-port
  <port> --run`.
- The tool shell is zsh: `eval` of a curl with `?` in the URL globs and
  fails. Put such scripts in a file and run them under `bash`. macOS
  `sed` has no `\b`; use `perl -pi -e`.
- Wait on a background command with `run_in_background`, not a sleep
  loop; `gh run list --commit` needs the FULL sha.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
