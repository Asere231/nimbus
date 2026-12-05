# Handoff: Azure function apps stop at shutdown; one gap recorded; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The report-only bug from `docs/HANDOFF-PROMPT-CROSS-CLOUD-REATTACH.md` was
fixed as Bryan approved: Azure's `Shutdown` never stopped function apps.

### Measured before

Binary at `2d9f2cb`, a scratch server with `--clouds azure` and no
`--persist`, the `examples/terraform/azure-functions` example (azurerm
4.81.0) copied to scratch and pointed at `localhost:5701`.

- **A running function app.** The apply took 2m09s;
  `curl https://fn-nimbus.azurewebsites.nimbus.localhost:5701/api/hello?name=m`
  answered `hello m from azure functions`. After `kill -TERM` the server
  exited in 1 s, and `docker ps` still showed
  `nimbus-fnapp-fn-nimbus-f57ed216` Up, with its built image
  `nimbus-fnapp-fn-nimbus-f57ed216:latest` (3.19 GB) still present.
- **A function app still starting.** SIGTERM the moment its container
  existed (`Up Less than a second`): 21 s after the server exited the
  container was still Up and the image still there; Terraform failed with
  `unimplemented polling status "Unknown"`.
- **The deploy root.** Without `--persist` each run makes
  `$TMPDIR/nimbus-functions-*` with `os.MkdirTemp`, and nothing removed
  it: 931 of them on this Mac, most from test servers.

Code: `internal/azure/server.go` `Shutdown` stopped clusters, container
apps (`s.apps`) and registries and called `s.vms.Shutdown`, but never
touched `s.funcapps`. And `run.Engine.Start` registers a service only after
its readiness probe passes, so a loop over `All()` cannot see a start in
flight. AWS (`shutdownLambdas`) and GCP (`s.functions`, `s.services`)
already stopped their functions: Azure-only.

### Built, as Bryan approved

1. **`run.Engine.Shutdown(ctx)`** (`internal/engines/run/shutdown.go`), the
   vm engine's shape: sets `closing`, after which `Start` refuses ("Nimbus
   is shutting down"); waits, within its context, for starts in flight;
   then stops every registered service, which removes its container group
   and its built image. A start that finishes after closing began removes
   its own containers and image and returns the error; its readiness probe
   gives up as soon as closing is set, so a host still short of ready does
   not hold the shutdown for the whole start timeout.
2. **Only `s.funcapps` calls it.** Container apps, Cloud Run and Cloud
   Functions keep their existing Stop loops.
3. **Azure's `Shutdown`** calls `s.funcapps.Shutdown(ctx)` after the
   container apps, still below the `--persist` return, before registries
   and instances (instances stay last), then `s.removeFunctionRoot()`,
   which removes the deploy root only when this process made it with
   `MkdirTemp` -- never the shared fallback, never one under a data
   directory.

## Commits

- `b9afa55` Tests: a shutdown without --persist leaves no function app
  behind (with an empty `Shutdown` stub so they compile and fail for the
  right reason)
- `17e055c` Azure shutdown removes function apps, their images and the
  deploy root
- `0ae0b1c` Docs: ROADMAP (a Shipped entry; the Intake entry replaced by
  one for the in-flight gap the other three service kinds keep; head
  counts 51 Shipped, 21 Known limits, 12 Intake), CHANGELOG Unreleased,
  CLAUDE.md (one fact)
- this handoff doc

CI: run 47462952259 on `0ae0b1c` (which includes both code commits), 30 of
30 jobs success, the macOS leg all 13 steps, `terraform azure-functions`
success.

## Proof

### Tests

- `internal/engines/run/shutdown_test.go`:
  `TestShutdownWaitsForAStartInFlightAndLeavesNothing` (a start held in
  `docker run` by the Docker fake's `BlockRun`; Shutdown must not return
  until it finishes, and when it returns no container and no built image
  are left), `TestAStartThatOutlastsShutdownRemovesItsOwnContainerAndImage`,
  `TestAServiceStartAfterShutdownIsRefused`,
  `TestShutdownStopsEveryRegisteredServiceAndItsBuiltImage`.
- `internal/azure/functionapp_shutdown_test.go`:
  `TestShutdownRemovesFunctionAppsUnlessPersisting` -- without `--persist`
  no container (function app, container app, registry, instance), no built
  image and no deploy root is left; with `--persist` all four containers,
  the image and the root stay.

All failed before the fix; the Azure one showed that only the function
app's container, image and deploy root were left.

### Teeth-checks

Each injection failed a named test:

- `s.funcapps.Shutdown` call removed: `TestShutdownRemovesFunctionAppsUnlessPersisting`
- deploy-root removal removed: `TestShutdownRemovesFunctionAppsUnlessPersisting`
- the wait for starts removed: `TestShutdownWaitsForAStartInFlightAndLeavesNothing`
- the late start's self-removal removed: that test and
  `TestAStartThatOutlastsShutdownRemovesItsOwnContainerAndImage`
- the readiness probe ignoring closing:
  `TestShutdownWaitsForAStartInFlightAndLeavesNothing` (timed out)
- `Start` not refusing once closing: `TestAServiceStartAfterShutdownIsRefused`

### Checks

After the code change: `gofmt -l .` empty, `go vet ./...` 0,
`go test ./...` no failures, `go test -race ./internal/...` no failures,
`node --test 'test/ui/*.test.js'` 122/122.

### Real clients

Binary with the fix, fresh scratch homes, the same example:

- **A, running, no `--persist`:** the function answered
  `hello a from azure functions`; SIGTERM; the server exited in 1 s; 0
  function-app containers, 0 `nimbus-fnapp-*` images, and this run's deploy
  root gone.
- **B, still starting, no `--persist`:** SIGTERM with the container
  `Up Less than a second`; the server exited in 1 s; 0 containers and 0
  images, then and 20 s later.
- **C, `--persist`:** apply, answer, SIGTERM: the same container id still
  Up, the image and the deploy dir under the data directory still there;
  restart with `--persist`: `hello after-restart from azure functions`;
  `terraform destroy` (4 destroyed) and stop: nothing left.

The three deploy roots the pre-fix measurements left were removed by hand.

## Real bugs found outside this item

None new. One gap of the same shape was recorded, by decision, in ROADMAP
Intake: a container app, Cloud Run service or Cloud Function still
STARTING at shutdown can outlive Nimbus (the run engine registers a
service only once it answers, and those three are stopped by a loop over
registered services). Found for them by reading, not measured.

## Out of scope (not built)

- That in-flight gap for container apps, Cloud Run and Cloud Functions.
- Containers, images and deploy roots left by older Nimbus runs, or the
  temporary directories left by test servers (which never call Shutdown).
- A start that outlasts the 2-minute shutdown budget (a slow build) can
  still leak if the process exits first.
- Everything else on the do-not-build list below.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **GKE in-cluster authorization.** GKE's token webhook answers
  `system:masters` for everyone; the design is Google IAM mapped onto
  Kubernetes. Needs its own design.
- **AKS in-cluster authorization.** AKS hands out k3s's own admin
  kubeconfig; the design is Entra ID with Azure RBAC for Kubernetes. Needs
  its own design.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`).
- **Clusters, functions and container apps cross-adopting after a
  `--persist` restart** (found by reading): each cloud still passes the
  shared store's `Exists` to its k3s, functions and `run` engines, whose
  role labels are shared across clouds. `core.Store.OwnedBy` is the shape.
- **A relative `--home` makes every instance fail to start** (measured):
  Docker refuses the CA bind mount `-v home3/certs/nimbus-ca.pem:...`.
- **The google provider's `setMetadata` 404** (measured): changing GCE
  `ssh-keys` in place fails with `Nimbus does not implement the instance
  verb "setMetadata" yet`.
- **The in-flight shutdown gap** for container apps, Cloud Run and Cloud
  Functions (above).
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
roles, real sshd, the instance shutdown leak, the cross-cloud reattach,
and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime. The Functions host image
  (`mcr.microsoft.com/azure-functions/python:4-python3.11`, about 3 GB) and
  the example's vendored `handler/.python_packages` were already local;
  on a fresh machine pull and vendor while online, as the CI job does.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly. Copy an
  example to scratch and point it at the scratch port
  (`-var nimbus_host=localhost:5701` for `azure-functions`); give each run
  its own `-state=` file.
- To find THIS run's deploy root among `$TMPDIR/nimbus-functions-*`, look
  for the app's own directory inside it (`app-nimbus-f57ed216` for the
  example): concurrent `go test` runs create these directories too.
- Wait on a background command with `run_in_background`, not a sleep
  loop; `gh run list --commit` needs the FULL sha.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
