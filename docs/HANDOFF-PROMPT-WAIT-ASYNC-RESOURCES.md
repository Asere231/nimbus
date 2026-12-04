# Handoff: ARM deployments wait for every long-running resource; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

An ARM deployment (`Microsoft.Resources/deployments`) used to wait only for
NESTED deployments. Every other long-running resource answered its PUT with
`provisioningState: "Creating"` and the deployment moved straight on.

Measured first, with az 2.90.0 against a scratch Nimbus and a template
holding a VNet, a NIC and a VM (image `ubuntu:24.04`, already local):

- `az deployment group create` exited 0 with the deployment `Succeeded`,
  while the template's own output, `reference(vm).provisioningState`, read
  `"Creating"`.
- Polled directly: deployment `Succeeded` at 0.07 s, VM `Creating` until
  0.24 s.
- az's wall time was about 31 s either way. That is its own poller, not the
  server.

The rule, approved by Bryan (option A), in `internal/azure/deployments.go`
`runDeployment`:

1. After each template resource's PUT, if its type has a `Hook.Provision`
   (VMs, AKS clusters and agent pools, container registries, container
   apps, function apps, nested deployments), `awaitProvisioned` blocks
   until its `provisioningState` is Succeeded, Failed or Canceled. That set
   is exactly the types that answer `Creating`; no list of type names.
2. Every other type is synchronous and is not waited for.
3. Resources are awaited ONE AT A TIME, in dependency order. ARM runs
   independent resources in parallel, so a template with several VMs takes
   their sum here. That divergence is recorded in the ROADMAP's Shipped
   entry.
4. A failure fails the deployment with the resource's own reason
   (`Microsoft.Compute/virtualMachines vm-w: ...`), through the existing
   `failProvision` single write. Resources created before stay, the failed
   resource stays Failed, and later resources are never attempted.
5. The safety bound is 30 minutes (or `ClusterTimeout` + 5 min if that is
   longer). It is above every Provision's own timeout and only stops a
   resource stuck for some other reason from hanging the deployment.
6. `--no-wait` is client-side; nothing was added.

`awaitDeployment` and `nestedDeploymentTimeout` are gone; `awaitProvisioned`
replaces them.

## Commits

- `8a09d39` Tests: a deployment waits for every long-running resource, which
  nothing does yet (`internal/azure/deployments_wait_test.go`)
- `3514620` Deployments: wait for every long-running resource, not just
  nested ones (`internal/azure/deployments.go`)
- `ffeaa02` Docs: ROADMAP (Intake entry moved into the Shipped deployments
  entry; two new Intake findings, below), CHANGELOG Unreleased, one
  CLAUDE.md fact
- this handoff doc

CI: run 47341615041 on `ffeaa02`, 30 of 30 jobs success (macOS leg ran all
12 steps).

## Proof

- New tests in `internal/azure/deployments_wait_test.go`, all using
  `docker.Fake.BlockRun` / `FailRun` to put the VM in a state rather than
  racing its goroutine:
  - `TestADeploymentWaitsForASlowResource`: VM held, the deployment is not
    terminal and the resource after the VM is not created; once released,
    the output reads the VM as Succeeded.
  - `TestADeploymentWithOnlyFastResourcesDoesNotWait`: a VNet-only template
    finishes even while every container start is held.
  - `TestADeploymentFailsWhenAWaitedForResourceFails`: deployment Failed
    naming `virtualMachines`, `vm-w` and the reason; VNet kept; VM Failed;
    the public IP after it never created.
  - `TestAWaitedDeploymentSurvivesARestart`: with a data directory, a
    reloaded store still has the deployment and the VM Succeeded and the
    output reading Succeeded.
  - The existing nested case, `TestANestedDeploymentsOutputsReachTheOuterTemplate`
    in `deployments_scope_test.go`, still passes.
  Before the fix three of the four new tests failed; the fast one is the
  guard. Run twice after the fix with `go test ./internal/azure/ -run
  'TestADeployment|TestAWaitedDeployment|TestANestedDeployment' -count=1 -v`:
  all five PASS both times.
- Teeth-checks (each run over the whole `internal/azure` package):
  - awaiting only nested deployments: fails the slow, failing and restart
    tests;
  - never awaiting (`awaitProvisioned` returns nil): fails those three and
    the nested-outputs test.
  - A guard treating an empty `provisioningState` as finished broke no test
    when removed, because `handleARM` always writes `Creating` first, so it
    was deleted and a comment says why.
- Checks: `gofmt -l .` empty, `go vet ./...` 0, `go test ./...` 0,
  `go test -race ./internal/...` 0, `node --test 'test/ui/*.test.js'`
  122/122. `TestTheRoadmapHeadCountsWhatLaterHolds` needed the Intake count
  updated to 10, which was done.
- Real client, scratch Nimbus (`--azure-port 4811 --azure-http-port 4815
  --ui-port 4800 --persist`, scratch `--home` with the CA copied in, a
  separate `AZURE_CONFIG_DIR`, `nimbus az register --run`, az 2.90.0):
  - `az deployment group create -g rg-wait -n d1 --template-file vm.json`:
    exit 0, `{"out": "Succeeded", "state": "Succeeded"}` (it read
    `"Creating"` before the fix); `az vm show` Succeeded.
  - Direct PUT and poll every 20 ms: `0.01s deployment=Creating
    vm=Creating`, then `0.29s deployment=Succeeded vm=Succeeded`; zero
    polls saw the deployment Succeeded while the VM was Creating.
  - Killed and restarted with `--persist`: `az deployment group show`
    exit 0, still `Succeeded` with the output `Succeeded`; the VM
    Succeeded. `az group delete` exit 0 and no Nimbus container left.
  - Not measured: a VM whose image must be pulled (the no-network rule),
    and a failing VM through az (covered by the unit test only).

## Out of scope, and findings not fixed

Not built, by instruction: container app FQDN, instance-credential minting,
EKS/Lambda in-cluster authorization, DynamoDB index projections, a `.*`
audit, real sshd, any other ARM/deployment surface.

Found while measuring, recorded in ROADMAP Intake and NOT fixed (each needs
its own plan and approval):

- A running deployment reports `provisioningState: "Creating"`, which is
  not an ARM deployment state (Accepted, Running, Succeeded, Failed,
  Canceled). It comes from the generic `Hook.Provision` path.
- A deployment caught mid-run by a `--persist` restart stays `Creating`
  for ever: the run is a goroutine and nothing resumes it. Pre-existing;
  waiting for VMs makes the window longer.

## What remains

The next Intake items named by Bryan are **container app FQDN** and
**instance-credential minting**. Build one per session, only after Bryan
approves a written, measured plan. Do not redo finished items (blob
snapshots/Copy Blob, EKS access entries, user-delegation SAS, rotation
policies, the SDK harness, the global vault name, module-call plan refs,
this deployment wait).

Rules that held this session: lab credentials only (Azure tenant
`00000000-0000-0000-0000-000000000001`, client
`00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and secret
`nimbus`); no network at runtime; scratch servers with `--home <scratch>`
after copying `nimbus-ca.pem` and `nimbus-ca-key.pem` from
`~/.nimbus/certs` into `<scratch>/certs`, non-default ports, started from an
absolute binary path and stopped by PID; never stash, reset or switch
branches; quote zsh arguments containing `[`, `?` or `*`; macOS has no
`timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains. No secrets, nothing unverified.
