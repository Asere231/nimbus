# Handoff: a certificate's secret says "managed"; what comes next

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

One measured bug: no Key Vault secret response carried a `"managed"`
field, so a certificate's secret looked like a plain one. It was measured
again before anything changed.

### Measured before (az 2.90.0, scratch server, `--clouds azure`, ports 4910-4915)

A vault `kvmanaged`, a plain secret `plain1`, and a certificate `cert1`
made with `az keyvault certificate get-default-policy`.

- `az keyvault secret show -n plain1 --query managed` and `-n cert1` both
  printed nothing.
- `az keyvault secret list` showed `cert1: None` and `plain1: None`. az
  drops a managed secret from a plain list unless `--include-managed` is
  given (azure-cli `keyvault/custom.py`), so `cert1` should not have been
  there.
- `secret list --include-managed` showed the same two.
- After deleting both, `show-deleted` and `list-deleted` said `None` for
  both.

### Where

- `secretItemJSON` (`internal/azure/keyvault/secrets.go`) builds the
  secret bundle, both list entries (the list and `versions`) and, through
  `deletedBundleJSON`, the deleted read and the deleted list. It set no
  `managed`.
- The key half was fixed earlier the same day with
  `Vault.BacksCertificate` (`certstore.go`), which checks
  `CertVersion.KeyVersion`.
- `CertVersion.SecretVersion` has been stored and persisted since
  certificates existed.

### Built

- `Vault.BacksCertificateSecret(name, secretVersion)` in `certstore.go`:
  true when a certificate of the same name, live or in the recycle bin,
  has a version whose `SecretVersion` is this one.
- `secretItemJSON` sets `"managed"` from it, so every read agrees.
- Per version. A plain `secret set` on a certificate's name (which Nimbus
  allows; whether real Key Vault does was not checked) adds a version
  reading `false`. Once that version is the latest, the unversioned read
  and the deleted read say `false` too, while the certificate's own
  version stays `true`.
- **A secret stored before the fix** reads `true` after a restart when a
  certificate names its version and `false` otherwise. Nothing new is
  stored, so there is nothing to migrate.

## Commits

- `d116b31` Tests (`internal/azure/keyvault/managed_secret_test.go`).
- `f15e128` The fix.
- `822bc6a` Docs:
  - ROADMAP: a Shipped entry, 64 now; the key entry no longer lists the
    secret as left out.
  - ROADMAP: the Intake entry removed, so Intake is 8.
  - CHANGELOG Unreleased.
  - CLAUDE.md: the managed-keys fact now covers the secret.
- This handoff doc.

CI: run 47599349604, on 822bc6a447b717548b9460ec9f41ec1b2c16ca4d. It passed
all 30 jobs on the first attempt, and `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- **`TestAPlainSecretIsNotManaged`**: the set, the read, the list and the
  deleted read all say `false`.
- **`TestACertificatesSecretIsManaged`**: the read, the read by version,
  the list (true for `cert1`, false for `plain1`) and the versions list
  say `true`; after the certificate is deleted, `/deletedsecrets/cert1`
  and the deleted list agree.
- **`TestOnlyTheSecretVersionsACertificateNamesAreManaged`**: a plain set
  on the certificate's name reads `false`, and the certificate's version
  stays `true`.
- **`TestAManagedSecretIsRightAfterARestart`**: through `--persist`'s
  store, the certificate's secret reads `true` and the plain one `false`.

All four failed before the fix (`no boolean managed field`).

### Teeth-checks

Each was run with `-count=1`, and each was caught:

| Injected bug | Caught by |
|---|---|
| always `false` | certificate, per-version and restart tests |
| always `true` | all four |
| check `KeyVersion` instead of `SecretVersion` | certificate, per-version and restart tests |
| ignore deleted certificates | certificate test |
| any version of a certificate's name | per-version test |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited
0, `go test -race ./internal/...` exited 0, `go test -count=1
./internal/core/` passed after the docs change, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real client (fixed binary, az 2.90.0)

- `show plain1` gave `false`; `show cert1` gave `true`.
- `secret list` gave only `plain1: False`.
- `secret list --include-managed` gave `cert1: True` and `plain1: False`.
- A plain `secret set -n cert1` exited 0. After it, `show cert1` gave
  `false`, and `list-versions` gave the certificate's version `True` and
  the new one `False`.
- In a second vault without that plain set, after deleting both:
  `show-deleted plain1` gave `false`, `show-deleted cert1` gave `true`,
  and `list-deleted` gave `cert1: True` and `plain1: False`.

No real Nimbus bug outside this one was found.

## Out of scope (not built, not measured)

- Refusing a plain `secret set` (or `key create`) on a certificate's name.
- The secret bundle's `kid` field, which real Key Vault sets on a
  certificate's secret.
- Key import, HSM key types, P-256K, key and secret backup, and how
  certificates are stored.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **Three run engine / container apps findings:**
  - `az containerapp logs show` fails with `KeyError: 'name'`. Nimbus
    returns only `managedEnvironmentId`, while az parses
    `properties.environmentId`, and nothing serves the event stream either.
  - A Lambda whose container failed to start stays `Created` after `aws
    lambda delete-function`.
  - `az resource show` without `--api-version` still fails for types
    outside the spec table.
- **An EC2 instance whose start failed reads `stopped` with no reason.**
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
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** Nothing was pulled; this item ran no
  containers at all.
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
  installed, so container apps are driven with azurerm.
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
