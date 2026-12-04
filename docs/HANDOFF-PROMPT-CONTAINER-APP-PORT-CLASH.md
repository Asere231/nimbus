# Handoff: two container apps created together get two host ports; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The `run` engine (`internal/engines/run`, behind Azure Container Apps,
Cloud Run and Azure function apps) picked a container's host port with
`docker.FreePort`, which only asks the OS. A port promised to a container
still inside `docker run` is not bound yet, so two starts in flight both
chose 9500. Measured before the fix with azurerm 4.81.0, two container apps
in one apply at default parallelism: 2 of 5 applies failed with `Bind for
127.0.0.1:9500 failed: port is already allocated`.

The rule, approved by Bryan (with the bind retry):

1. `allocPort(base)` (`internal/engines/run/ports.go`) holds the engine's
   lock while it picks a port and marks it reserved. It skips ports
   reserved by a Start still in flight, ports of registered services
   (every replica's port included), and anything the OS refuses (the old
   `net.Listen` check, now `docker.PortFree`).
2. A Start releases all of its reservations when it returns. On success,
   the registered service's own ports cover them. On failure, nothing
   keeps them. Stop and Forget free a service's ports because it is no
   longer registered. `startReplica` uses the same allocation.
3. `runPublished` retries a start ONCE on the next free port when Docker
   says the port is taken (`port is already allocated` or `address already
   in use`). It first removes the container that the failed `docker run`
   left behind in the Created state. Any other error, or a second refusal,
   is reported.
4. Nothing new is saved to disk. Existing apps keep their ports. After a
   restart, Reattach registers what is running, so those ports are skipped
   from then on.

`docker.Fake` gained `FailRunNext []error`, which fails the next runs in
order.

## Commits

- `8ae95f4` Tests: two services started together get two ports, which
  nothing does yet (`internal/engines/run/ports_test.go`,
  `internal/azure/containerapp_ports_test.go`, `docker.Fake.FailRunNext`)
- `5007397` Run engine: reserve each host port it hands out, and retry a
  lost bind once (`run.go`, new `ports.go`, `docker.PortFree` in
  `naming.go`)
- `87d1a9f` Docs: ROADMAP (Intake entry moved into the Shipped Container
  Apps entry; the same flaw elsewhere recorded in Intake), CHANGELOG
  Unreleased, one CLAUDE.md fact
- this handoff doc

CI: run 47356671270 on `87d1a9f`, 30 of 30 jobs success (macOS leg ran all
12 steps; `terraform azure-containerapp` and `terraform azure-functions`,
both on the `run` engine, included).

## Proof

- New tests, all against the Docker Fake:
  - `TestTwoServicesStartedAtOnceGetTwoPorts`: the first start is held in
    `docker run` before the second chooses its port.
  - `TestTwoContainerAppsCreatedTogetherGetTwoPorts`: the same race, driven
    through ARM.
  - `TestASingleServiceGetsTheBasePort`.
  - `TestAPortIsReleasedAfterAFailedStartAndAfterForget`: the base port is
    free again after a failed start; a running service on 19300 with a
    replica on 19301 pushes the next start to 19302; after Forget the next
    start gets 19300 again.
  - `TestAReattachedServiceKeepsItsPort`: adopts 19300, so the new start
    gets 19301.
  - `TestAStartIsRetriedOnceWhenDockerSaysThePortIsTaken`.
  - `TestOnlyATakenPortIsRetriedAndOnlyOnce`: another error is not
    retried, and a second refusal fails.

  Before the fix, five of them failed. After it, all passed, and passed
  again in a second run.
- A trap found while writing them: launching the two starts at the same
  instant PASSED without the fix, because two concurrent `FreePort` probes
  collide on their own `net.Listen` and the second one skips the base by
  accident. The test now staggers them. This is recorded in `CLAUDE.md`.
- Teeth-checks, each over `internal/engines/run` and `internal/azure`:
  - plain `FreePort` fails four tests, the two-at-once ones among them;
  - never recording the reservation fails both two-at-once tests;
  - never releasing it fails the release test;
  - no retry fails both retry tests;
  - retrying any error fails the "other error" subtest.
- Checks: `gofmt -l .` empty, `go vet ./...` 0, `go test ./...` 0,
  `go test -race ./internal/...` 0, `node --test 'test/ui/*.test.js'`
  122/122.
- Real client: Terraform with azurerm 4.81.0, offline. Config: two
  environments `cae` (eastus, westeurope) with an app `web` running
  `traefik/whoami` in each, at DEFAULT parallelism. A scratch Nimbus with
  `--persist`, a scratch `--home`, and ports 4811/4815/4800 plus
  4812/4813/4814. Each of 6 runs started fresh: empty data directory and no
  state. All 6 met every check below:
  - The apply exited 0.
  - The two app containers published 127.0.0.1:9500 and 9501. Which app got
    9500 varied between runs, so the two starts really raced.
  - `curl --cacert nimbus-ca.pem` of each fqdn returned `Name: web-us` and
    `Name: web-eu`.
  - `plan -detailed-exitcode` exited 0 with No changes.
  - After a `--persist` restart: the same ports, the same curl answers, and
    a clean plan again.
  - `destroy` exited 0 and left no Nimbus container.
  - Not seen: whether the bind retry fired in these runs. Nothing logs it.
    The retry is proven by the unit tests only.

## Found and NOT fixed (recorded in ROADMAP Intake)

- Functions (`internal/engines/funcs/funcs.go`), k3s clusters
  (`internal/engines/k3s/engine.go`) and container registries
  (`internal/azure/acr.go`) still use the bare `docker.FreePort`, so they
  have the same flaw. Found by reading, not measured.
- Still open from earlier handoffs:
  - `eventStreamEndpoint` is keyed by app name;
  - `az resource show` without `--api-version` fails for container apps;
  - a running deployment reports `"Creating"`;
  - a deployment caught mid-run by a `--persist` restart stays `Creating`.

## Out of scope (not built)

Any other Container Apps surface; the fixes above; every earlier
report-only finding.

## What remains

The next Intake items named by Bryan:

- **instance-credential minting**
- **EKS / Lambda in-cluster authorization**
- **DynamoDB index projections**
- the **`.*` audit beyond setIamPolicy**
- **real sshd in an instance**

Build one per session, only after Bryan approves a written, measured plan.

Do not redo finished items: blob snapshots/Copy Blob, EKS access entries,
user-delegation SAS, rotation policies, the SDK harness, the global vault
name, module-call plan refs, deployment waiting, the container app FQDN,
and this port clash.

Rules that held:

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers use `--home <scratch>` after copying `nimbus-ca.pem` and
  `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`. Use
  non-default ports for every cloud. Start them from an absolute binary path
  and stop them by PID.
- Run Terraform offline: `TF_CLI_CONFIG_FILE` points at an empty file, and
  run `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- Never stash, reset or switch branches.
- Quote zsh arguments containing `[`, `?` or `*`.
- macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
