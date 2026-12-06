# Handoff: a relative --home works; what comes next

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

One measured bug: a relative `--home` made every instance fail to start.
It was measured again before anything changed.

### Measured before

Binary at `dd07d93`, started from a scratch directory as `nimbus start
--home home3 --clouds azure,aws,gcp` on ports 4860-4865, with aws-cli
1.40.33, on Docker Desktop 4.98.0 (engine 29.9.2).

- **The server itself started normally.**
- **EC2 instance.**
  - `aws ec2 run-instances --image-id ami-12345678 --tag-specifications
    'ResourceType=instance,Tags=[{Key=nimbus:image,Value=nginx:alpine}]'`
    exited 0.
  - `describe-instances` then read `stopped`, with `StateReason`
    `None`.
  - The server log held the reason: `docker run ... -v
    home3/certs/nimbus-ca.pem:/etc/nimbus/nimbus-ca.pem:ro ...: create
    home3/certs/nimbus-ca.pem: "home3/certs/nimbus-ca.pem" includes invalid
    characters for a local volume name, only "[a-zA-Z0-9][a-zA-Z0-9_.-]"
    are allowed. If you intended to pass a host directory, use absolute
    path`.
- **Lambda.** `aws lambda create-function` ended `Failed`, with the same
  message.
- **AWS alone, with `--persist`.**
  - Without Azure, Nimbus does not mount the CA, so the EC2 instance ran.
  - The Lambda still failed, on `-v home3/data/lambda/...:/var/task:ro`.
  - So the flaw was every path derived from the home, not only the CA.

### Built

- **`resolveHome` in `cmd/nimbus/main.go`.** It runs `filepath.Abs`, which
  does not follow symlinks.
  - `start` calls it right after parsing its flags, so every later use is
    absolute: the CA mount, the data directory, Lambda code, the k3s
    webhook files and the registry token certificate.
  - `NIMBUS_HOME` feeds the flag's default, so it is covered too.
  - A clean absolute home comes back unchanged.
- **Not refused.** A relative home is a legitimate thing to type. Only
  Docker could not use it.

## Commits

- `96d1947` Tests (`cmd/nimbus/home_test.go`), with a no-op `resolveHome`
  stub so they compile. Both new tests failed for the right reason.
- `18f47ab` The fix.
- `e54011c` Docs:
  - ROADMAP: a Shipped entry, 58 now.
  - ROADMAP: the relative `--home` Intake entry replaced by the one finding
    beside it, so Intake is still 13.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact.
- `5f9de7c` Tests: the wiring test cleans up on Windows.
  - CI run 47586492615, on `e54011c`, failed only `test (windows-latest)`
    in that test's `t.TempDir` cleanup: `unlinkat ...: The process cannot
    access the file because it is being used by another process`. A
    directory that is a process's working directory cannot be removed on
    Windows.
  - The test now makes its own temp directory, retries removal for 10 s,
    and then only logs.
  - CI is not verbose, so whether the Windows run needed the retry, or the
    log, cannot be seen from its output.
- This handoff doc.

CI: run 47587373537, on 5f9de7cec4a3b6a887b801797afc0088f5e7a3da. All 30
jobs passed on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestResolveHomeMakesARelativePathAbsolute`
- `TestResolveHomeLeavesAnAbsolutePathAlone`
- `TestARelativeHomeIsAbsoluteInTheRunningServer`. This one builds the
  real binary and starts it from a temp directory with `--home home3
  --persist --clouds aws`. It requires `/api/info`'s `dataDir` to be
  absolute and equal to `<dir>/home3/data`. It tests the WIRING, because a
  test of `resolveHome` alone would pass with `start` never calling it.

### Teeth-checks

Each was run against `./cmd/nimbus/`:

| Injected bug | Caught by |
|---|---|
| `start` never assigns the resolved home | `TestARelativeHomeIsAbsoluteInTheRunningServer` |
| `resolveHome` returns its input | both relative tests |
| a relative home is refused | both relative tests (the server never answers) |

The first injection first printed `ok ... (cached)`, which ran nothing.
Why the cache matched was not investigated. Rerun with `-count=1`, it
failed as it should. Always teeth-check with `-count=1`.

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test -count=1 ./...`
exited 0, `go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary, same relative `home3`)

| Setup and command | Result |
|---|---|
| `--clouds azure,aws,gcp`: `aws ec2 run-instances` (nimbus:image nginx:alpine) | `running`; `docker inspect` shows the CA mounted from `<scratch>/work/home3/certs/nimbus-ca.pem` |
| same: `aws lambda create-function`, then `aws lambda invoke` | `Active`, 200, `{"ok": true}` |
| `--clouds aws --persist`: `/api/info` | `dataDir` = `<scratch>/work/home3/data` |
| same: Lambda create and invoke | `Active`, 200; code mounted from `<scratch>/work/home3/data/lambda/...` |
| absolute `--home <scratch>/work/home3`, `--clouds azure,aws`: EC2 instance | `running` |
| server log | no `invalid characters` line |
| after deleting everything | no `nimbus-*` container left |

## Real bug found outside this item (recorded in ROADMAP Intake, not fixed)

**An EC2 instance whose container fails to start reads `stopped`, with no
reason.**

- `aws ec2 describe-instances --query
  'Reservations[0].Instances[0].[State.Name,StateReason.Message]'`
  answered `stopped None`, while the server log held the `docker run`
  failure.
- The cause measured here is fixed. Any other start failure would look the
  same.

## Out of scope (not built, not measured)

- `--home` on `nimbus cert`, `nimbus az register` and `nimbus env`.
- How the CA is generated or stored.
- Every other path flag.

## The "absolute --home" rule

Earlier handoffs told every session to start scratch servers with an
ABSOLUTE `--home`. The fix makes that unnecessary for `nimbus start`. A
relative one now works, and that was measured. The rule is dropped below.
Old handoffs still contain it, and they are left as written, because they
are dated records.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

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
- **Three run engine / container apps findings:**
  - `az containerapp logs show` fails with `KeyError: 'name'`, because
    Nimbus returns only `managedEnvironmentId` and az parses
    `properties.environmentId`; nothing serves the event stream either.
  - A Lambda whose container failed to start stays `Created` after `aws
    lambda delete-function`.
  - `az resource show` without `--api-version` still fails for types
    outside the spec table.
- **An EC2 instance whose start failed reads `stopped` with no reason**
  (above).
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
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** No image was pulled. An instance runs
  `nginx:alpine` through the `nimbus:image` tag, because the image is
  local.
- **Scratch servers.**
  - Use a scratch `--home` (relative or absolute), after copying
    `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
    `<home>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <dir>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <home> --azure-port <port> --run`.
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
- **Docs.**
  - Run `go test ./internal/core/`, which holds
    `TestTheRoadmapHeadCountsWhatLaterHolds`, before committing docs.
  - Do not end a check with `| tail` before `&& git commit`, because the
    pipe hides the failure.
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
