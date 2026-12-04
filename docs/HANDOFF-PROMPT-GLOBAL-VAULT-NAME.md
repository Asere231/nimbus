# Handoff: a global Key Vault name, and what comes after

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. It contains no secret,
token or password. Every credential below is a lab placeholder that Nimbus
accepts and real AWS or Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go; the main module is
stdlib-only. It serves Azure, AWS and GCP from one process, with a live web
visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform, `az`, `aws`, `gcloud`, `kubectl`, and the vendors' SDKs. The
owner, Bryan, studies enterprise cloud architecture at work with no network,
which is why it exists.

- GitHub is `github.com/Asere231/nimbus`, branch `main`. The version is
  0.29.0, plus an `## Unreleased` section in `docs/CHANGELOG.md`.
- The Mac checkout is `/Users/bryananeyrohernandez/nimbus`. Develop on the
  Mac; Windows is only for verifying a finished change.
- Read `CLAUDE.md` first. It holds the ground rules and every protocol fact
  measured so far. Then read `docs/ROADMAP.md`. Its "Later" section is
  sorted into Shipped, Known limits and Intake. **An Intake item is built
  only when a study design needs it, one item per session, and only with
  Bryan's say-so.**
- Build with `go build -o bin/nimbus ./cmd/nimbus`.
- Run these checks before any commit: `gofmt -l .`, `go vet ./...`,
  `go test ./...` and `go test -race ./internal/...`. If the visualizer
  changed, also run `node --test 'test/ui/*.test.js'`.

## What was done (2026-12-03)

**A Key Vault name is now global.** A vault's name is its data-plane
hostname (`{name}.vault...`), so real Azure allows one vault per name across
every resource group and subscription. Nimbus used to accept a second one,
and because the data plane finds a vault by name alone
(`keyvault.ParseHost`, then `Store.Vault`), the two ARM resources shared one
vault's secrets, and purging either one destroyed the other's data.

Measured before the fix, on a scratch `--persist` server:

- `az keyvault create -n kvdupcheck` in `rg-a`, then in `rg-b`: both exited
  0, both with `vaultUri` `https://kvdupcheck.vault.nimbus.localhost:4701/`.
- Terraform, two `azurerm_key_vault` named `kvtfdup` in two groups: the
  apply exited 0 with 4 resources added.
- Neither client checks first. `az` 2.90.0 (`custom.py`) GETs the vault in
  its own resource group only, then PUTs. azurerm GETs its own group's vault
  and `locations/{loc}/deletedVaults/{name}`, then PUTs, and never calls
  `checkNameAvailability`. Only the server can decide.

**What the fix does**, in `internal/azure/keyvault.go` plus one call in
`internal/azure/server.go`:

- The vault create (the hook's `BeforePut` when `existing == nil`) refuses a
  name that a live vault holds anywhere: any resource group, any
  subscription, any casing. The answer is **409 `VaultAlreadyExists`** with
  Microsoft's message: "The vault name '...' is already in use. Vault names
  are globally unique so it is possible that the name is already taken."
  - The code comes from Microsoft's Key Vault "common error codes" page, and
    the message from the `Test-AzKeyVaultNameAvailability` docs.
  - **No Microsoft page states the HTTP status.** 409 is Nimbus's choice,
    and the code comment says so.
- `checkNameAvailability` now reports a live vault's name as taken
  (`nameAvailable: false`, `reason: AlreadyExists`, the same message).
  Before, it knew only soft-deleted vaults.
- Unchanged: an update in any casing, the soft-deleted conflict (409
  `ConflictError`), `createMode: recover`, and the whole data plane.
- A `--persist` store that already holds duplicates loads unchanged. Both
  vaults keep working and still share one data-plane vault, and startup logs
  one warning per duplicated name, naming every vault id, for example:
  `nimbus: warning: 2 Key Vaults share the name 'kvdupcheck', which Azure
  forbids (vault names are global); they are loaded unchanged and share one
  vault's data: <id>, <id>`.

**Tests:** eight, in `internal/azure/keyvault_globalname_test.go`. They were
committed first (`5b1f2ee`), and every one failed for the intended reason.

- `TestASecondVaultWithTheSameNameIsRefusedInAnotherGroup` (also covers a
  different casing)
- `TestAVaultNameIsTakenAcrossSubscriptions`
- `TestAVaultWithADifferentNameIsStillCreated`
- `TestUpdatingAVaultInAnyCasingIsNotRefused`
- `TestTheFirstVaultStillWorksAfterTheRefusal` (its data plane too)
- `TestCheckNameAvailabilitySaysALiveVaultsNameIsTaken`
- `TestTheRefusalSurvivesARestart` (a second server on the same data
  directory)
- `TestAPersistedStoreWithDuplicateVaultsLoadsAndWarns`

**Teeth-check:** six bugs were injected one at a time, and the whole
`internal/azure` package was run each time. Each made a named test fail:

| Injected bug | Tests that failed |
| --- | --- |
| check removed | the four refusal tests |
| same resource group only | the same four |
| case-sensitive compare | the refusal test and the check-name test |
| updates checked too | the update test, the persisted-duplicates test and the existing `TestUnknownTypesAreAcceptedAndPatchMerges` |
| check-name fix removed | the check-name test |
| startup warning removed | the persisted-duplicates test |

**Local checks:** all passed. `gofmt -l .` listed 0 files, `go vet ./...`
was clean, and `go test ./...` and `go test -race ./internal/...` both
exited 0. The eight new tests were then run again uncached (`-count=1`),
and all 8 passed.

**Real-client proof**, on the Mac against a `--persist` scratch server:

- Restarting the fixed binary on the store that already held the two
  pre-fix duplicates printed one warning for `kvdupcheck` and one for
  `kvtfdup`, and `az keyvault show -n kvdupcheck -g rg-b` still exited 0.
- `az keyvault create -n kvglobalproof`:
  - in `rg-a`: exit 0;
  - in `rg-b`: exit 1, first line `ERROR: (VaultAlreadyExists) The vault
    name 'kvglobalproof' is already in use. Vault names are globally unique
    so it is possible that the name is already taken.`;
  - as `KVGlobalProof` in `rg-b`: exit 1, the same error;
  - a secret set on the first vault: exit 0;
  - `kvglobalother` in `rg-b`: exit 0.
- Terraform 1.16.4, azurerm 4.81.0, two `azurerm_key_vault` named `kvtfglobal`
  in `rg-tf2-a` and `rg-tf2-b`: the apply exited 1. The first vault was
  created (2m2s). The first error line was `Error: creating Key Vault
  (Subscription: "00000000-0000-0000-0000-000000000000"`, followed by
  `performing CreateOrUpdate: unexpected status 409 (409 Conflict) with
  error: VaultAlreadyExists: The vault name 'kvtfglobal' is already in use.
  ...`.
- After restarting the server on the same store:
  - the second `az` create still exited 1 with `VaultAlreadyExists`;
  - the first vault's secret still read back (exit 0);
  - with the second vault removed from the config, `terraform plan
    -detailed-exitcode` exited 0;
  - `terraform destroy` exited 0 ("3 destroyed").

The ~2-minute "Waiting for Key Vault" during every azurerm vault create
happened before the fix too, on both vaults. It is not part of this item,
and it was deliberately not touched.

**Commits:**

- `5b1f2ee`: the failing tests.
- `e48ace6`: the fix.
- `2dd1427`: ROADMAP (Intake to Shipped), CHANGELOG and the CLAUDE.md fact.
- The commit carrying this file.

## CI

Two runs, each 30 jobs. Both were red on the first attempt, on jobs that
use no Key Vault code, and both went **green on all 30 jobs** after
rerunning only the failed jobs. (`gh run view` answered HTTP 502 for most
of the evening; `gh api repos/Asere231/nimbus/commits/<sha>/check-runs`
worked when the runs API did not.)

- **47239520696**, on the fix commit `e48ace6`: 28 of 30 passed at first.
  - `test (windows-latest)` failed on `TestAccessEntriesSurviveARestart`
    in `internal/aws`: `TempDir RemoveAll cleanup: ... The directory is not
    empty.` (see Found, not fixed).
  - `terraform azure-functions` failed with "the host did not record the
    timer invocation". The step's own log says "the timer fired after 1s",
    and the step grepped the container log for `Executed
    'Functions.ticker'` about 20 ms later, before the host had written it.
    This is a timing race in the CI step, and this job has flaked before.
  - After the rerun: 30 of 30.
- **47239616501**, on the docs commit `2dd1427`: 29 of 30 passed at first.
  - `oldest supported Go` failed on the same
    `TestAccessEntriesSurviveARestart`: `unlinkat /tmp/...: directory not
    empty`.
  - After the rerun: 30 of 30.

Read the run for the commit carrying this file as well.

The `test (macos-latest)` leg is sometimes `cancelled` with `steps=0`,
which means the runner queue gave up and nothing ran. Check a job's step
count before blaming a change, and rerun with `gh run rerun <id> --failed`.
The terraform azure-functions job has flaked once before.

## Out of scope (none of it built)

- Sovereign clouds, where the same vault name is legal on another suffix.
- Any other vault-name validation, and what a soft-deleted name in another
  group answers (still 409 `ConflictError`, unchanged).
- The 2-minute azurerm vault wait, and every other Key Vault surface:
  import, HSM, P-256K, backup.

## Found, not fixed (report-only)

One new problem was found outside the vault name, and it is not fixed:

- **`TestAccessEntriesSurviveARestart` (`internal/aws/eks_access_test.go`)
  is flaky in CI.** It failed on `test (windows-latest)` in run 47239520696
  and on `oldest supported Go` in run 47239616501, both with t.TempDir's
  cleanup reporting `directory not empty`, and passed on rerun. The
  previous session's fix (`b72d890`) waits for the FIRST server's
  background start to save FAILED. The SECOND server, the one started after
  the "restart", is never waited for, and its EKS background start can
  still write into the data directory after the test has returned. Fixing
  it means changing that test's synchronisation, so it needs its own plan
  and Bryan's approval.

These are still open from earlier sessions:

- Set Container Metadata is not persisted.
- An ARM container update does not reach the data plane's public access
  level.
- `az ... --as-user` fails client-side.
- Every Key Vault key bundle says `"managed": false`.
- The Key Vault SDK harness's CHALLENGE check fails after a `--persist`
  restart.
- The `storage-blob-preview` az extension cannot drive the blob data plane.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **Module-call plan refs** (Intake, under "Residual gaps of shipped
   entries"). The plan overlay reads `configuration.root_module` references
   only, so it cannot relate pending resources declared inside a `module`
   call.
2. **Wait for every async resource** (Intake). A deployment waits for a
   nested deployment but not for every other long-running resource it
   creates. Measure first: a template with a VM would then take as long as
   the VM.

Do NOT build a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly:
  - keep the main module stdlib-only;
  - real clients are the spec;
  - test first;
  - check a test's teeth by injecting the bug;
  - prove it with the real client;
  - never claim a step passed that was not run.
- Present a plan and wait for Bryan's approval before editing.
- If a test finds a real Nimbus bug outside your item, STOP. Report the
  exact client call and response. A runtime fix needs its own plan and
  Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Use lab credentials only:
  - Azure: tenant `00000000-0000-0000-0000-000000000001`, client
    `00000000-0000-0000-0000-000000000002`, secret `nimbus`;
  - AWS: access key `nimbus`, secret `nimbus`.
- For `az`, set `REQUESTS_CA_BUNDLE=$HOME/.nimbus/certs/nimbus-ca-bundle.pem`.
  The `nimbus` cloud is already registered at `https://localhost:4701`.
- To run Terraform offline, point `TF_CLI_CONFIG_FILE` at an empty file,
  then run `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- To run a server without touching `~/.nimbus`, use `--home <scratch>`.
  First copy `nimbus-ca.pem` and `nimbus-ca-key.pem` into
  `<scratch>/certs`, so the CA stays the trusted one.
- Shell traps on the Mac:
  - macOS has no `timeout` command.
  - `/api/events` streams and never ends.
  - zsh does not word-split `$var`; use a function or an array.
- Commit test-first, one commit per piece. End each message with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Commit only
  files you changed. Never stash, reset or switch branches.
- Push `main`. Read CI with `gh run list` and `gh run view --log-failed`,
  and fix what is red before calling the work done.
- **When you finish, write your own handoff the same way:** a
  self-contained `docs/HANDOFF-PROMPT-<ITEM>.md` that covers what was done
  (commits, CI run id), the proof, what is out of scope, what remains, and
  these rules. It must contain no secrets. Commit it, push it, and print it
  in full.
