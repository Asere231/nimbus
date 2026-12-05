# Handoff: a deployment reports Running, and a restart fails one it caught mid-run; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-05, on `main`)

Two report-only ARM deployment bugs, measured before anything changed.

### Measured before

Binary at `e9005ed`, scratch server `--persist --clouds azure` on
4830/4831/4835, az 2.90.0 with its own `AZURE_CONFIG_DIR`. The template
holds one AKS cluster plus an output reading its `provisioningState`.

1. `az deployment group create ... --no-wait`, then `az deployment group
   show --query properties.provisioningState` every 3 s read `Creating`,
   `Creating`, then `Succeeded`. `Creating` is the generic state that
   `arm.go` stamps on every `Hook.Provision` type. It is not one of ARM's
   deployment states (Accepted, Running, Succeeded, Failed, Canceled).
2. A second deployment read `Creating`, then Nimbus got a SIGTERM.
   `state.json` held `Creating`, and after the restart every read for
   minutes was `Creating`. The run is a goroutine in `runDeployment`,
   operations are deliberately not persisted, and Azure's `reattach` did
   nothing for deployments.

The first measurement of bug 2 was invalid, and the cause was my script,
not Nimbus. `cd $H && nohup ... &` backgrounds the whole list as a
subshell, so `$!` was the subshell's pid and the SIGTERM never reached
Nimbus. The new process then failed with `port :4830 is busy`. A SIGQUIT
dump showed main still blocked at `<-stop`. Start with `cd` on its own
line, then `nohup ... &`.

### Built

- `Hook.RunningState` (`internal/azure/arm.go`) is the provisioningState a
  `Provision` type reports while it runs. Empty means `Creating`, so every
  other type is unchanged. The deployment hook (`deployments.go`) sets
  `Running`. It never reports `Accepted`: ARM uses that while it validates
  and queues, and Nimbus validates in `BeforePut` and starts at once. That
  choice is Nimbus's.
- `failInterruptedDeployments` (`deployments.go`) runs first in Azure's
  `reattach` (`server.go`). Every Azure deployment still `Running`,
  `Accepted` or `Creating` (the word a store written before this holds)
  becomes `Failed` with `properties.error` code `DeploymentInterrupted`.
  The code and wording are Nimbus's, and the message says to deploy again.
  The state and the error go in ONE `store.Update`.
- Not resumed, because resuming would PUT every resource again and re-run
  the `Provision` of VMs and clusters the restart has just adopted. The
  same `az deployment group create` finishes it, since Incremental mode
  keeps what the first run made.
- Unchanged: how a deployment waits for resources (`awaitProvisioned`
  treats any non-terminal state as "keep waiting", so `Running` works for
  nested deployments), the 30-minute bound, finished deployments, and
  every other type's state.

## Commits

- `95cc6ea` Tests (`internal/azure/deployments_state_test.go`)
- `a7126d0` The fix
- `5930177` Docs: ROADMAP (a paragraph in the "deployment waits for every
  long-running resource" Shipped entry; Intake loses the two deployment
  entries and gains the AKS finding below; heads 54 Shipped, 21 Known
  limits, 12 Intake), CHANGELOG Unreleased, CLAUDE.md (one fact), and the
  stale comment on `TestAWaitedDeploymentSurvivesARestart`
- this handoff doc

CI: run 47545451602 on 5930177d47533df5d1784ae1666febae7922bde8, attempt
1, all 30 jobs success; `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestARunningDeploymentReportsRunning`: a VM container is held
  un-started (`docker.Fake.BlockRun`), the deployment reads `Running`
  while the VM reads `Creating`, and once the VM is released the
  deployment reaches `Succeeded`.
- `TestADeploymentsPutAnswersRunning`: the PUT's own answer says
  `Running`.
- `TestADeploymentCaughtMidRunByARestartFails`: a store holds deployments
  in `Running`, `Creating`, `Succeeded` (with outputs) and `Failed` (with
  its own error), plus a VM in `Creating`. After the cloud's own
  `reattach`, the first two read `Failed` with a coded error saying
  "restart" and "again", and they stay `Failed`. The other three bodies
  are byte-identical.

All three failed before the fix, for the right reason. The existing
deployment tests pass unchanged.

### Teeth-checks (whole `./internal/azure/` package each time)

- Running state removed (back to `Creating`):
  `TestARunningDeploymentReportsRunning`,
  `TestADeploymentsPutAnswersRunning`.
- `failInterruptedDeployments` not called from `reattach`:
  `TestADeploymentCaughtMidRunByARestartFails`.
- The legacy `Creating` not matched: the same test.
- `Succeeded`/`Failed` deployments failed too: the same test.
- The error code dropped: the same test.

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` exit 0,
`go test -race ./internal/...` exit 0, `node --test 'test/ui/*.test.js'`
122/122.

### Real client (az 2.90.0, fixed binary at `a7126d0`, fresh scratch home)

- `az deployment group create -g rgd -n dep1 --template-file aks.json
  --no-wait` exited 0. Shows every 3 s read `Running`, `Running`,
  `Succeeded`.
- `dep2`, the same template with another cluster name, read `Running`.
  The SIGTERM stopped it (`stopped 83897`), and `state.json` held
  `Running`. After the restart, reads at 10, 20 and 30 s gave
  `dep2=Failed`, and `dep1` stayed `Succeeded`. `properties.error` was
  `{"code": "DeploymentInterrupted", "message": "Nimbus restarted while
  this deployment was running, and a restart does not resume a run.
  Resources it created before the restart are kept; deploy it again to
  finish (Nimbus's wording)."}`.
- `az deployment group create -g rgd -n dep2 --template-file aks2.json`
  (the redeploy) exited 0 with state `Succeeded` and output `Succeeded`.
- `az group delete -n rgd --yes` left no `nimbus-aks` container.

## Real bug found outside this item (recorded in ROADMAP Intake, not fixed)

**An AKS cluster being created when Nimbus restarts can stay `Creating`.**
Seen once, before the fix, during the bug-2 measurement. After the
restart, `az aks show -g rgd -n aksr --query provisioningState -o tsv`
answered `Creating` at every read from 16:49:59 to 16:57:57 UTC. That is
more than 9 minutes after the restart at about 16:48:40, and past the
5-minute cluster timeout. Its container `nimbus-aks-aksr-6f418535` was Up
throughout. A SIGQUIT dump showed no `reattach` goroutine left, only the
k3s watchers, so the restart had finished without moving the cluster's
state. The second run of the same steps, with the fixed binary, did NOT
reproduce it: `aksr` came back `Succeeded`. That points at timing,
probably a container started while the old process shut down. Not
investigated further.

## Out of scope (not built)

Resuming or retrying an interrupted deployment; reporting `Accepted`;
any change to how a deployment waits, to the 30-minute bound, or to
other types' running state; the AKS finding above.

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
  (above; seen once, not reproduced).
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - Storage/blob: no blob operation honours conditional headers; ARM
    public access not reaching the data plane; container metadata not
    saved to disk.
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, the instance shutdown leak, the cross-cloud reattach of
instances, the Azure function-apps shutdown, GKE in-cluster authorization,
AKS in-cluster authorization, clusters/functions/services cross-adopting,
DynamoDB select-and-paging, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime; the k3s image was already local.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly. To start
  one, put `cd <home>` on its own line, then `nohup <binary> start ... &`
  and `echo $! > pid`. Never write `cd X && nohup ... &`, whose `$!` is a
  subshell. Check that the stop worked (`kill -0`) before restarting.
- az against a scratch server: `export AZURE_CONFIG_DIR=<scratch>/azcfg`,
  `nimbus az register --home <scratch> --azure-port <port> --run`,
  `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca.pem`, then `az login
  --service-principal -u 00000000-0000-0000-0000-000000000002 -p nimbus
  --tenant 00000000-0000-0000-0000-000000000001 --allow-no-subscriptions`.
- The tool shell is zsh: `[ a \> b ]` string comparison fails there, and
  `eval` of a URL with `?` globs. Put such scripts in a file and run them
  under `bash`. macOS `sed` has no `\b`; use `perl -pi -e`.
- Wait on CI with an until-loop under the 10-minute tool timeout, or with
  `run_in_background`; `gh run list --commit` needs the FULL sha. A bare
  `sleep N` followed by more commands is refused by the tool.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
