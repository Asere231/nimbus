# Handoff: a multi-cloud restart adopts each instance once; three findings; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The report-only bug from `docs/HANDOFF-PROMPT-INSTANCE-SHUTDOWN-LEAK.md` was
fixed as Bryan approved: every cloud's vm engine adopted every cloud's
instances after a `--persist` restart.

### Measured before

Binary at `da697c2`, a scratch `--persist` server (`--clouds
aws,azure,gcp`, ports 5700-5706, absolute `--home`), one instance per cloud,
all with one test RSA key: an EC2 instance via aws-cli 1.40.33
(`run-instances`, `alpine:3.20`), a GCE instance via Terraform google 6.x
(`gcp-instance`), an Azure VM via Terraform azurerm 4.81.0 (`azure-vm`).
SIGTERM, then a restart with `--persist`.

| | EC2 | GCE | Azure VM |
|---|---|---|---|
| Before (port, user) | 63135 `ec2-user` | 63291 `nimbus` | 63255 `nimbus` |
| After (port, user) | 63321 `""` | 63319 `""` | 63320 `nimbus` |
| SSH, old port, real user | denied | works | denied |
| SSH, new port, real user | denied | denied | works |

lsof showed 9 loopback SSH listeners after the restart (3 before); the
same three containers came back. The cause: each cloud's `reattach` passed
the shared store's `Exists` to `vm.Engine.Reattach` as `keep`, and every
cloud's instance containers carry `role=instance`. The first cloud to
reattach bound all three recorded ports with its own key check; the others
found them taken, opened new ones and overwrote `nimbusSSHPort`; each
cloud's Record also rewrote `nimbusSSHUser` (Azure's writes
`adminUsername`, blank on a non-Azure body).

### Built, as Bryan approved

- `core.Store.OwnedBy(cloud)` (`internal/core/store.go`): a `keep` that
  accepts a resource only if it exists and its `Cloud` is `cloud`. No new
  state: every instance record already carries `Cloud`.
- One line per cloud: `s.vms.Reattach(ctx, s.store.OwnedBy("aws"))` in
  `internal/aws/server.go`, and likewise `"azure"` and `"gcp"`. Only the vm
  engine; clusters, functions and apps were left alone.

## Commits

- `41b1368` Tests: a multi-cloud restart adopts only each cloud's own instances
- `ad41806` A multi-cloud restart adopts each instance into its own cloud only
- `e9f2bb4` Docs: ROADMAP (a Shipped entry; the Intake entry removed; three
  new Intake entries; head counts 50 Shipped, 21 Known limits, 12 Intake),
  CHANGELOG Unreleased, CLAUDE.md (the fact updated)
- this handoff doc

CI: run 47453945224 on `e9f2bb4` (which includes both code commits), 30 of
30 jobs success, the macOS leg all 13 steps.

## Proof

### Tests

- `internal/engines/vm/vmtest` (new test support): `AddForeign` stores
  another cloud's instance (its record, with the SSH port and user it
  recorded) and runs its labelled container in the Docker fake -- exactly
  what a reattach reads; `CheckUntouched` asserts it was not adopted
  (`vms.Get(id) == nil`), nothing listens on its recorded port, and its
  recorded port and user are unchanged.
- Per cloud, one shared store and Docker fake, the cloud's own instance
  plus the other two clouds' instances, then a restart through the cloud's
  own `reattach`: the own instance keeps its port and user and answers SSH
  with the right key; the foreign ones are untouched.
  `TestAMultiCloudRestartAdoptsOnlyEC2Instances`,
  `TestAMultiCloudRestartAdoptsOnlyAzureVMs`,
  `TestAMultiCloudRestartAdoptsOnlyGCEInstances`. All three failed before
  the fix, naming the adopted instances and the rewritten user (`ec2-user`
  or `""`), as measured.
- `TestOwnedByKeepsOnlyThatCloudsResources` (`internal/core`).
- The single-cloud restart tests are unchanged and pass.

Divergence from the approved wording, stated: each cloud's test runs ONE
real cloud server and stands in for the other two with `vmtest`, because
`reattach` and the Docker swap are unexported in each package. The real
three-server case is the real-client proof below.

### Teeth-checks

Each injection failed a named test:

- AWS's `keep` back to `store.Exists`: `TestAMultiCloudRestartAdoptsOnlyEC2Instances`
- Azure's: `TestAMultiCloudRestartAdoptsOnlyAzureVMs`
- GCP's: `TestAMultiCloudRestartAdoptsOnlyGCEInstances`
- `OwnedBy` ignoring the cloud: all three, and
  `TestOwnedByKeepsOnlyThatCloudsResources`

### Checks

After the code change: `gofmt -l .` empty, `go vet ./...` 0,
`go test ./...` no failures, `go test -race ./internal/...` no failures,
`node --test 'test/ui/*.test.js'` 122/122.

### Real clients

Binary built with the fix, a fresh scratch home, the same three instances
and clients. Before the restart: azure 49158 `nimbus`, gcp 64841 `nimbus`,
aws 64441 `ec2-user`, 3 listeners, SSH working for each. After SIGTERM and
a `--persist` restart: **3** loopback SSH listeners in lsof, the same ports
and users (`diff` empty), `ssh -n -i key -p PORT USER@127.0.0.1 'cat
/etc/hostname'` answered with the container id for all three, and the same
three containers. Then `aws ec2 terminate-instances`, `terraform destroy`
twice (5 destroyed each), server stopped: zero instance containers left.

## Real bugs found outside this item: reported, NOT fixed

All three are in ROADMAP Intake.

1. **Clusters, functions and container apps cross-adopt the same way.**
   Found by reading, not measured. Each cloud's `reattach` still passes
   `s.store.Exists` to its k3s, functions and `run` engines, whose role
   labels are shared across clouds: every k3s engine lists `role=server`
   (and each cloud would write its own status onto another's cluster --
   `setGKEStatus` on an AKS one); Lambda and Cloud Functions both use
   `role=function`; Azure container apps and Cloud Run both use the `run`
   engine's default `role=service`. `OwnedBy` is the shape a fix would use.
2. **A relative `--home` makes every instance fail to start.** Measured:
   with `--home ./home3`, `docker run ... -v
   home3/certs/nimbus-ca.pem:/etc/nimbus/nimbus-ca.pem:ro ...` answered
   `"home3/certs/nimbus-ca.pem" includes invalid characters for a local
   volume name ... use absolute path`; the GCE instance and the Azure VM
   failed to start (the EC2 instance never ran either).
3. **The google provider cannot change GCE metadata in place.** Measured:
   changing `ssh-keys` makes it call `POST .../instances/web/setMetadata`,
   answered `Error 404: Nimbus does not implement the instance verb
   "setMetadata" yet`. `-replace` works around it.

## Out of scope (not built)

- The three findings above.
- Anything `--persist` does beyond the vm adoption filter.
- Every earlier report-only finding: container metadata not saved to
  disk, ARM public access not reaching the data plane, Key Vault keys
  saying `"managed": false`, the bare `FreePort` in functions, k3s and
  ACR, container apps' name-keyed `eventStreamEndpoint`, `az resource show`
  without `--api-version`, DynamoDB `Select=ALL_PROJECTED_ATTRIBUTES` with
  no index, an index query's `LastEvaluatedKey` shape, a running
  deployment reporting Creating, a deployment stuck after a mid-run
  restart, no blob operation honouring conditional headers.
- No Postgres engine, no WAF, no Fraud decision.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **Azure's `Shutdown` never stops function apps** (`s.funcapps`). Found
  by reading; measuring needs a function app and its image build.
- **GKE in-cluster authorization.** GKE's token webhook answers
  `system:masters` for everyone; the design is Google IAM mapped onto
  Kubernetes. Needs its own design.
- **AKS in-cluster authorization.** AKS hands out k3s's own admin
  kubeconfig; the design is Entra ID with Azure RBAC for Kubernetes.
  Needs its own design.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`).
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - DynamoDB: `Select=ALL_PROJECTED_ATTRIBUTES` with no index; an index
    query's `LastEvaluatedKey` shape.
  - Deployments: a running deployment reporting Creating; a deployment
    stuck after a mid-run restart.
  - Storage/blob: no blob operation honours conditional headers; ARM
    public access not reaching the data plane.
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.
  - The three findings of this item (above).

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, the instance shutdown leak, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers use an ABSOLUTE `--home <scratch>` (a relative one breaks
  every instance -- finding 2) after copying `nimbus-ca.pem` and
  `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`, use
  non-default ports, are started from an absolute binary path and stopped
  by PID, and pass `--clouds` explicitly. `azure-vm` hard-codes
  `localhost:4701` and `gcp-instance` defaults `nimbus_endpoint` to 4703,
  so copy them to scratch and point them at the scratch ports. Apply them
  with a real key (`-var "ssh_public_key=..."`,
  `-var "admin_public_key=..."`) from the start: changing GCE `ssh-keys`
  later hits finding 3.
- For a fresh `--persist` run, use a NEW scratch home rather than deleting
  an old data directory: Claude Code's safety check refuses an `rm -rf` on
  a path built from a variable, and commands it cannot parse.
- `ssh` reads stdin: inside a `while read` loop, pass `-n`. In zsh,
  `set -- $t` does not word-split; run such loops under `bash -c`.
- `gh run list --commit` needs the FULL sha; a short one matches nothing,
  so a wait loop on it never ends.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
