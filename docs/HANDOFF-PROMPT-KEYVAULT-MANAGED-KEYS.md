# Handoff: a certificate's key reports "managed": true; what comes next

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

One report-only Key Vault bug, measured before anything changed.

### Measured before

Binary at `b94574d`, scratch server `--persist --clouds azure` on
4840/4841/4845, az 2.90.0 with its own `AZURE_CONFIG_DIR`, vault
`kvmanaged`.

- `az keyvault key create -n plain`: `"managed": false`.
- `az keyvault certificate create -n cert1 -p @<default policy>`: completed.
- `az keyvault key show -n cert1 --query managed`: `false`. So did
  `key list` and `key list-versions -n cert1`.
- Every key bundle was built with a literal `"managed": false` in
  `keyAttributesJSON`, in `internal/azure/keyvault/keys.go`.

### What the sources say

- The SDK models, in azure-cli 2.90.0's bundled
  `azure/keyvault/keys/_generated/models/_models.py`, say:
  "True if the key's lifetime is managed by key vault. If this is a key
  backing a certificate, then managed will be true." The secrets models
  say the same of a secret backing a certificate.
- azure-cli 2.90.0's `list_keys` (`keyvault/custom.py`) drops managed keys
  unless `--include-managed` is passed. `secret list` does the same for
  secrets.

### Built

- **`Vault.BacksCertificate(name, keyVersion)`** in `certstore.go` returns
  true when a certificate of that name, live or in the recycle bin, has a
  version whose `KeyVersion` is this key version. `keyAttributesJSON` uses
  it, so every key bundle, list entry and deleted-key read reports it.
- **Derived, not stored.** `CertVersion.KeyVersion` has been persisted since
  certificates existed, so a store written before the fix reads correctly
  after a restart, with no migration.
- **The rule is per VERSION.** A plain `key create` on a certificate's name
  adds a version that reads `false`; the certificate's own version stays
  `true`. Nimbus allows that create. Whether real Key Vault does was not
  checked.
- **Imported, restored and rotated keys.**
  - Key import and key backup are refused by name, so imported and restored
    keys never arise.
  - A certificate's key cannot be rotated on its own; that is refused, as
    before.
  - A rotated plain key stays `false`.

## Commits

- `c4faea4` Tests (`internal/azure/keyvault/managed_test.go`)
- `74d6c0c` The fix
- `483d2cb` Docs:
  - ROADMAP: a new Shipped entry, 56 Shipped now.
  - ROADMAP: an Intake entry for the secret half, 13 Intake now.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact.
- This handoff doc.

CI: run 47565248646, on 483d2cbeb41fc2b1a752be7938ab90d817f86dc5. The
three commits went in one push, so CI ran on the docs commit, which
contains the fix.

- Attempt 2 passed all 30 jobs. `test (macos-latest)` ran 13 steps.
- Attempt 1 failed only `test (windows-latest)`, on the known flaky
  `TestAnAppsFQDNSurvivesARestart`: `open ...\state.json: The process
  cannot access the file because it is being used by another process`.
  That is the Windows face of the `state.json` write race recorded in
  Intake, and it is not related to Key Vault.
- Rerunning that one job passed.

## Proof

### Tests

- `TestAPlainKeyIsNotManaged`: the create response, GET and list entries
  all say `false`.
- `TestACertificatesKeyIsManaged`: GET, GET by version, the list entry and
  the version entries say `true`, and so does the `/deletedkeys` read after
  the certificate is deleted. The plain key beside it in the list stays
  `false`.
- `TestOnlyTheVersionsACertificateNamesAreManaged`: a plain version created
  under the certificate's name is `false`, and the certificate's version is
  still `true`.
- `TestManagedIsRightAfterARestart`: after a reload, the certificate's key
  is `true` and the plain key is `false`.

The three that involve a certificate failed before the fix. The plain-key
test passed before and after, as it should.

### Teeth-checks

Each was run against the whole `./internal/azure/keyvault/` package:

| Injected bug | Caught by |
|---|---|
| always `false` | three tests |
| always `true` | all four tests |
| decided per key rather than per version | `TestOnlyTheVersionsACertificateNamesAreManaged` |
| deleted certificates ignored | `TestACertificatesKeyIsManaged` |

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test ./...` exited 0,
`go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real client (az 2.90.0, fixed binary, fresh scratch home)

| Command | Result |
|---|---|
| `key create -n plain ... --query managed` | `false`, exit 0 |
| `certificate create -n cert1` | `completed`, exit 0 |
| `key show -n plain --query managed` | `false` |
| `key show -n cert1 --query managed` | `true` |
| `key list-versions -n cert1` | `true` |
| `key list` | only `plain` (az hides the managed key) |
| `key list --include-managed` | `cert1 True`, `plain False` |
| `certificate delete -n cert1`, then `key show-deleted -n cert1` | `true` |
| `certificate recover` | exit 0 |
| restart with `--persist`, then `key show` | `plain=false cert1=true` |

## Real bug found outside this item (recorded in ROADMAP Intake, not fixed)

**A certificate's SECRET carries no `"managed"` field.**

- `az keyvault secret list --vault-name kvmanaged` listed
  `.../secrets/cert1` with `managed` `None`.
- `az keyvault secret show -n cert1 --query managed` printed nothing.

Real Key Vault says `true` there, and az would hide that secret from a
plain `secret list`.

One more observation, not claimed as a bug: a plain `key create` on a
certificate's name succeeds in Nimbus. Whether real Key Vault refuses it
was not checked, and that is left alone.

## Out of scope (not built)

- `managed` on secrets.
- Refusing a key create on a certificate's name.
- Any change to how certificates are stored or reported.
- Key Vault import, HSM, P-256K and backup. These are still residual gaps
  in Intake.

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
  (seen once, not reproduced).
- **A certificate's secret carries no `managed` field** (above, measured).
- **The grouped report-only bug, run engine / container apps:**
  - the name-keyed `eventStreamEndpoint`;
  - the bare `FreePort` in functions, k3s and ACR;
  - `az resource show` without `--api-version`.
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
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** The sources above were read from installed
  packages.
- **Scratch servers.**
  - Use an ABSOLUTE `--home <scratch>`, after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <home>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <scratch> --azure-port <port> --run`.
  - Then `az login --service-principal -u
    00000000-0000-0000-0000-000000000002 -p nimbus --tenant
    00000000-0000-0000-0000-000000000001 --allow-no-subscriptions`.
  - `az keyvault certificate get-default-policy > pol.json` gives a policy
    that `certificate create -p @pol.json` accepts.
- **Shell.** The tool shell is zsh, which does not word-split variables, so
  put multi-argument commands in a file and run them under `bash`. macOS
  `sed` has no `\b`; use `perl -pi -e` or Python.
- **Teeth-checks.** Copy the file aside and restore it. Never use `git
  checkout`, which would discard uncommitted work.
- **CI.**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
  - `terraform azure-functions` has a known timer race; rerun it first.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
