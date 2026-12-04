# Handoff: shutdown removes instance containers; two findings; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The report-only bug from `docs/HANDOFF-PROMPT-REAL-SSHD.md` was fixed as
Bryan approved: no cloud's shutdown stopped its instance containers.

### Measured before

Binary at `d4619ee`, a scratch server without `--persist`
(`--clouds aws,azure,gcp`), one instance per cloud: an EC2 instance via
aws-cli 1.40.33 (`run-instances`, `alpine:3.20`), a GCE instance via
Terraform `gcp-instance`, an Azure VM via Terraform `azure-vm`. Then
`kill -TERM`. The server exited in about 1 s, its log ending
`stopping clusters (use --persist to leave them running)...`, and
`docker ps` still showed all three containers Up
(`nimbus-vm-vm-nimbus-3e221f74`, `nimbus-gce-web-06e11595`,
`nimbus-ec2-web-3491a40d`). Removed by hand.

The code: AWS `internal/aws/server.go` `Shutdown`, Azure
`internal/azure/server.go` `Shutdown` and GCP `internal/gcp/server.go`
`Shutdown` stopped clusters, functions, apps and registries, and never
called `vms.Shutdown`. `vm.Engine.Shutdown` existed and nothing called it.

### Built, as Bryan approved

1. **Each cloud's `Shutdown` calls `s.vms.Shutdown(ctx)` LAST**, after the
   `--persist` return (so `--persist` is unchanged) and after clusters,
   functions, apps and registries (nothing depends on an instance, and the
   wait in step 2 then cannot spend the budget the rest needs).
2. **Boots in flight are handled once, in the vm engine**
   (`internal/engines/vm/shutdown.go`). A Shutdown without `KeepRunning`
   sets `closing`, after which `Start` refuses ("Nimbus is shutting
   down"); it then waits, within its context, for boots counted inside
   `Start`; a boot that finishes after closing began removes its own
   container and returns the error. Registered containers are removed even
   if the wait used up the context.
3. `Shutdown` closes each instance's metadata and SSH listeners on that
   path too (it always did, once called).

## Commits

- `f906434` Tests: a shutdown without --persist leaves no instance container
- `731a5f5` Shutdown removes instance containers on every cloud
- `c8fa809` Docs: ROADMAP (a Shipped entry; two Intake entries; head counts
  49 Shipped, 21 Known limits, 10 Intake), CHANGELOG Unreleased, CLAUDE.md
  (one fact)
- this handoff doc

CI: run 47447642315 on `c8fa809` (which includes both code commits), 30 of
30 jobs success, the macOS leg all 13 steps.

## Proof

### Tests

- `internal/engines/vm/shutdown_test.go`:
  `TestShutdownWaitsForABootInFlightAndLeavesNoContainer` (a boot held in
  `docker run` by the Docker fake's `BlockRun`; Shutdown must not return
  until it finishes, and no container is left),
  `TestABootThatOutlastsShutdownRemovesItsOwnContainer`,
  `TestAStartAfterShutdownIsRefused`,
  `TestShutdownClosesEveryInstancesSSHListener`.
- Per cloud, non-persist (no instance container left, SSH port closed) and
  `--persist` (the container stays):
  `TestShutdownRemovesEC2InstancesUnlessPersisting`,
  `TestShutdownRemovesVMsUnlessPersisting`,
  `TestShutdownRemovesGCEInstancesUnlessPersisting`.

All three cloud tests failed before the fix, naming the leftover container
and the open SSH port. The SSH test helpers gained a `keep` parameter.

### Teeth-checks

Each injection failed a named test:

- AWS's call removed: `TestShutdownRemovesEC2InstancesUnlessPersisting`
- Azure's call removed: `TestShutdownRemovesVMsUnlessPersisting`
- GCP's call removed: `TestShutdownRemovesGCEInstancesUnlessPersisting`
- engine Shutdown skipping removal: the EC2 test and
  `TestShutdownHonoursKeepRunning` (the first attempt at this injection did
  not compile and proved nothing; it was rewritten and re-run)
- the in-flight wait dropped:
  `TestShutdownWaitsForABootInFlightAndLeavesNoContainer`
- the late boot's self-removal dropped:
  `TestABootThatOutlastsShutdownRemovesItsOwnContainer`
- the closing check in `beginStart` dropped:
  `TestAStartAfterShutdownIsRefused`

### Checks

After the last code change: `gofmt -l .` empty, `go vet ./...` 0,
`go test ./...` no failures, `go test -race ./internal/...` no failures,
`node --test 'test/ui/*.test.js'` 122/122; the real-daemon vm tests with
`NIMBUS_DOCKER_TESTS=1` passed.

### Real clients

Binary at `731a5f5`, scratch servers with a copied CA, ports 5700-5706:

- **Without `--persist`:** the same three instances (aws-cli, Terraform
  google 6.x, Terraform azurerm 4.81.0), SSH ports 62015, 62031 and 62068;
  `kill -TERM`; the server exited in about 2 s; `docker ps -a --filter
  label=nimbus.role=instance` listed nothing (count 0).
- **With `--persist`:** three instances, then SIGTERM; the same three
  container ids were still Up; restarted with `--persist`; no new
  container was created. Then everything was destroyed through the clients
  and the server stopped, leaving no instance container.

## Real bugs found outside this item: reported, NOT fixed

Both are recorded in ROADMAP Intake.

1. **Every cloud's vm engine adopts every cloud's instances after a
   `--persist` restart.** Each cloud's `reattach` passes `s.store.Exists`
   to `vm.Engine.Reattach` as `keep`, and the store is shared by all three
   clouds. Measured in the `--persist` run above: after the restart the
   process held 9 SSH listeners (lsof) for 3 instances; the recorded ports
   all changed (62151/62113/62097 became 62170/62171/62172);
   `nimbusSSHUser` became `""` for the EC2 and GCE instances (Azure's
   Record writes `adminUsername`); and
   `ssh -n -i key -p 62097 ec2-user@127.0.0.1 'cat /etc/hostname'`
   answered `ec2-user@127.0.0.1: Permission denied (publickey).` (exit
   255) with the right key, as did the Azure VM's
   `nimbus@127.0.0.1 -p 62151`. A single-cloud restart is unaffected,
   which is why the real-sshd restart tests passed. A fix would make each
   cloud's `keep` also check the resource's cloud. Needs its own plan.
2. **Azure's `Shutdown` never stops function apps** (`s.funcapps`, the
   second run engine). Found by reading, not measured; measuring needs a
   function app and its image build. Needs its own plan.

## Stated divergences (also in ROADMAP)

- A boot that outlasts the 2-minute shutdown budget can still leak if
  the process exits before it finishes.
- Containers orphaned by an older Nimbus are not looked for.

## Out of scope (not built)

- The two findings above.
- Any other shutdown behaviour; anything `--persist` does.
- GKE and AKS in-cluster authorization; post-quantum SSH key exchange.
- Every earlier report-only finding: container metadata not saved to
  disk, ARM public access not reaching the data plane, Key Vault keys
  saying `"managed": false`, the bare `FreePort` in functions, k3s and
  ACR, container apps' name-keyed `eventStreamEndpoint`, `az resource
  show` without `--api-version`, DynamoDB `Select=ALL_PROJECTED_ATTRIBUTES`
  with no index, and an index query's `LastEvaluatedKey` shape.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **GKE in-cluster authorization.** GKE's token webhook answers
  `system:masters` for everyone; the design is Google IAM mapped onto
  Kubernetes.
- **AKS in-cluster authorization.** AKS hands out k3s's own admin
  kubeconfig; the design is Entra ID with Azure RBAC for Kubernetes.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`).
- The two findings above, if Bryan schedules them.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers use `--home <scratch>` after copying `nimbus-ca.pem` and
  `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`, use
  non-default ports, are started from an absolute binary path and stopped
  by PID, and pass `--clouds` explicitly. `azure-vm` hard-codes
  `localhost:4701`, so copy it to scratch and edit `metadata_host` there.
- For a fresh `--persist` run, use a NEW scratch home rather than deleting
  an old data directory: Claude Code's safety check refuses an `rm -rf` on
  a path built from a variable, and also refuses commands it cannot parse
  (zsh-only expansions such as `${=var}` or nested `${${x#a}%b}`). Write
  plain syntax both bash and zsh read.
- `ssh` reads stdin: inside a `while read` loop, pass `-n`, or it eats the
  rest of the input.
- Never stash, reset or switch branches. Quote zsh arguments containing
  `[`, `?` or `*`. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
