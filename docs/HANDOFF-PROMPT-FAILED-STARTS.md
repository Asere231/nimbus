# Handoff: failed starts leave nothing that lies; what comes next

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

Two measured bugs with one shape (a start fails, and what is left behind
lies about it), plus one more found while measuring them. Bryan approved
including it, and keeping the instance `stopped` rather than `terminated`.

### Measured before (aws-cli 1.40.33, scratch server `--clouds aws`, ports 4930-4935)

| Case | Result |
|---|---|
| Lambda, image `python:3.11-slim` (exits at once) | `Failed`, "the function container did not answer within 2m0s". Its `exited` container survived `delete-function` and a Nimbus stop. **Bug 1.** |
| Lambda, image with no shell (`docker run` fails) | `Failed` with the docker error, and no container left. |
| EC2, image with no shell (tag `nimbus:image`) | `describe-instances` gave `stopped None None`, with the error only in the server log. **Bug 2.** The `created` container also survived `terminate-instances` and a Nimbus stop: **the extra finding.** |
| EC2, image that cannot be pulled | `stopped None None`, and no container. |
| Clean Lambda (python3.12 zip) and clean instance (`nginx:alpine`) | `Active` and `running`, with nothing left after delete or terminate. |

### Where

- `funcs.Engine.Start` (`internal/engines/funcs/funcs.go`) registers a
  function only once it answers. `deleteFunction` and
  `stopLambdaQualifiers` (`internal/aws/lambda_config.go`,
  `lambda_versions.go`) stopped only registered ones.
- `bootInstance` (`internal/aws/ec2_instance.go`) logged the error and set
  `stopped`, and the `instance` struct had no `stateReason`.
- `vm.Engine.Start` (`internal/engines/vm/vm.go`) closed the metadata
  listener on a failed `docker run`, but left the container it had
  created.

### Built

- **Lambda.** `funcs.Engine.RemoveFor(ctx, resourceID)` removes every
  container labelled with that resource id and the `function` role,
  registered or not. `stopLambdaContainer` calls it for a function, for a
  qualifier delete, and for each version when the function goes. The
  failed container is kept until the delete on purpose, because the
  failure message tells you to `docker logs` it.
- **EC2 reason.** On a failed start, one store update sets `stopped` and
  `stateReason` `{code: Server.InternalError, message: "Server.InternalError:
  Nimbus could not start the instance's container: <error>"}`.
  - The code is botocore's documented code for a launch that failed on the
    service side. The message wording is Nimbus's.
  - Real EC2 then reports `terminated`; Nimbus keeps `stopped`. This
    divergence is stated in ROADMAP and CLAUDE.md.
  - A clean instance has no `stateReason`, as before.
- **EC2 leftover.** `vm.Engine.Start` removes the container its failed
  `docker run` created. GCE and Azure VMs share this engine, so they get
  the same rule.
- **Test infrastructure.** The Docker Fake gained `FailRunCreated`: a run
  that leaves the container `created` and fails, as the daemon did.

## Commits

- `ab0e2c3` Tests (`internal/aws/ec2_failed_start_test.go`,
  `internal/aws/lambda_failed_start_test.go`) and the Fake option.
- `0dd85a4` The Lambda fix.
- `638394e` The EC2 fix.
- `9a69e6d` Docs:
  - ROADMAP: one Shipped entry, 66 now.
  - ROADMAP Intake: two entries removed and one added (a failed Lambda's
    container survives a Nimbus stop without a delete), so Intake is 7.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact.
- This handoff doc.

CI: run 47603901308, on 9a69e6d68c40216b2d5c4195370efec0c161b955. It passed
all 30 jobs on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestAnInstanceWhoseContainerFailsToStartSaysWhyAndLeavesNothing`: no
  container, Server.InternalError with the docker error, and nothing left
  after terminate.
- `TestAnInstanceWhoseImageCannotBePulledSaysWhy`.
- `TestAnInstanceThatStartsCleanlyHasNoStateReason`: a guard.
- `TestDeletingAFunctionWhoseStartFailedRemovesItsContainer`: the
  container is kept until the delete, then removed, and another function's
  container is untouched.
- `TestDeletingAVersionWhoseStartFailedRemovesItsContainer`: a version's
  failed first-invoke container is removed by a qualifier delete and by a
  whole-function delete.

All but the clean-instance guard failed before the fix, for the right
reason.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| the delete skips `RemoveFor` | both Lambda tests |
| `RemoveFor` matches the wrong role | both Lambda tests |
| `RemoveFor` removes every function | the other-function check |
| versions not swept on a function delete | the whole-function subtest |
| vm keeps the created container | the EC2 leaves-nothing test |
| no `stateReason` | both EC2 failure tests |
| the wrong code | both EC2 failure tests |
| a reason on every instance | the clean-instance guard |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited
0, `go test -race ./internal/...` exited 0, `go test -count=1
./internal/core/` passed after the docs change, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary, same script)

- `f-exits`: `Failed`, its `exited` container present before the delete,
  and `[]` after `delete-function` (exit 0).
- The no-shell instance: `stopped Server.InternalError Server.InternalError:
  Nimbus could not start the instance's container: ...` with the runc error,
  no container before or after terminate, and `terminated` afterwards.
- The pull-failure instance: `stopped Server.InternalError ...` naming the
  pull.
- The clean Lambda and clean instance were unchanged.
- After Nimbus stopped, no Nimbus container was left.

The EC2 message is long, because the failed `docker run` command line
carries the boot script.

No other real Nimbus bug was found.

## Out of scope (not built, not measured)

- A failed Lambda's container when Nimbus stops without a delete (Intake).
- Starting a failed instance again. From the code, `StartInstances` finds
  no registered container and does nothing; this was not measured.
- Moving a failed instance to `terminated`, as real EC2 does.
- Any change to how a Lambda or an instance is started.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **A failed Lambda's container survives a Nimbus stop without a delete**
  (new Intake entry, measured before this fix).
- **`az containerapp logs show` still shows no logs**: replicas, revision
  read, `getAuthToken` and the logstream.
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **`az resource show` without `--api-version` still fails for types
  outside the spec table.**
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
- the relative `--home`;
- GCE `setMetadata`;
- the Azure auth fix (limited-principal login, the `.default` audience);
- the in-flight shutdown fix;
- the container app command and args;
- the Key Vault managed secret;
- the container app environmentId;
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled. The failing images were
  local: `nimbus-nosh:test`, built offline from `FROM scratch` plus one
  file, so it has no shell, and `python:3.11-slim`, which exits at once
  as a Lambda. The pull failure used `localhost:1/nimbus-nope:x`, which
  fails on loopback without reaching the internet.
- **Scratch servers.**
  - Use a scratch `--home` (relative or absolute), after copying
    `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
    `<home>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <dir>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
  - Check that no other scratch server holds the ports (`pgrep -f
    <binary>`) before starting one. A second server fails to bind, writes
    a dead pid, and your readiness check then reaches the OLD one -- this
    cost a measurement round in the in-flight shutdown job.
  - Start the server with `cd <dir>` on a line of its own. `cd <dir> &&
    nohup <binary> ... &` backgrounds a SUBSHELL, so `$!` is the subshell's
    pid, and killing it leaves Nimbus running. That happened once here.
- **gcloud against a scratch server.**
  - Use its own `CLOUDSDK_CONFIG` directory.
  - Set `auth/disable_credentials true` and `core/project nimbus-local`.
  - Set `api_endpoint_overrides/compute
    http://localhost:<gcp-port>/compute/v1/`.
  - `--log-http` shows exactly what gcloud sends.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <home> --azure-port <port> --run`.
  - A principal's object id is its client id when that is a GUID, so a
    role is granted with `az role assignment create --assignee-object-id
    <client-id> --assignee-principal-type ServicePrincipal ...`.
  - Give each principal its own `AZURE_CONFIG_DIR`, with `clouds.config`
    and `config` copied in from the registered one.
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
  - An injection that does not compile proves nothing either.
- **Holding a start in flight.** A readiness probe that never succeeds
  holds a `run` engine start: a container app whose ingress
  `target_port` the image does not listen on, a Cloud Run service whose
  `command` is `sleep`, and a Cloud Function whose module sleeps at
  import. `gcloud run deploy` is not implemented (the Knative API is
  read-only), so Cloud Run is driven with Terraform's
  `google_cloud_run_v2_service`. The `az containerapp` extension is not
  installed as an extension, but `containerapp` is a core module of az
  2.90.0 (`azure/cli/command_modules/containerapp`), so `az containerapp
  logs show` works; container apps are created with azurerm.
- **aws against a scratch server.** `export AWS_ACCESS_KEY_ID=nimbus
  AWS_SECRET_ACCESS_KEY=nimbus AWS_DEFAULT_REGION=us-east-1
  AWS_ENDPOINT_URL=http://localhost:<aws-port>`. An EC2 instance's image
  is chosen with the tag `nimbus:image`. A container-image Lambda takes
  `--package-type Image --code ImageUri=<image>`, but Nimbus still wants a
  zip, so add `--zip-file fileb://h.zip`. Docker labels are
  `nimbus.resource-id` and `nimbus.role` (`docker ps -a --filter
  label=nimbus.resource-id=<id>`).
- **Docs.**
  - Run `go test ./internal/core/`, which holds
    `TestTheRoadmapHeadCountsWhatLaterHolds`, before committing docs.
  - Do not end a check with `| tail` before `&& git commit`, because the
    pipe hides the failure.
  - Write only what was measured. A number from documentation you did not
    check stays out.
- **CI.**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
  - `terraform azure-functions` has a known timer race, and
    `TestAnAppsFQDNSurvivesARestart` is a known flake. Rerun both
    (`gh run rerun <id> --failed`) before changing code.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
