# Handoff — Key Vault rotation policies, and what comes after them

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential below is a lab placeholder that Nimbus
accepts and real Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator in Go (the main module is stdlib-only)
that serves Azure, AWS and GCP from one process, with a live web visualizer
at http://localhost:4700. Real clients drive it unmodified: Terraform
(azurerm), `az`, `aws`, `gcloud`, `kubectl`, and Microsoft's Python SDKs.
The owner, Bryan, studies enterprise cloud architecture at work with NO
network, which is why it exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 plus an
  `## Unreleased` section in `docs/CHANGELOG.md`.
- Mac checkout: `/Users/bryananeyrohernandez/nimbus`. Develop on the Mac.
- Read `CLAUDE.md` first: ground rules and every protocol fact so far. Then
  `docs/ROADMAP.md`: "Later" is sorted into Shipped, Known limits and
  Intake, and **Intake is built only when a study design needs it, one item
  per session, with Bryan's say-so.**
- Build: `go build -o bin/nimbus ./cmd/nimbus`
- Checks before any commit: `gofmt -l .`, `go vet ./...`, `go test ./...`,
  `go test -race ./internal/...`, and `node --test 'test/ui/*.test.js'` if
  the visualizer changed.

## What was done (2026-12-03)

Key Vault **rotation policies** are built, and moved out of the Key Vault
residual gaps into Shipped. Rotation only; nothing else in that family.

**Behaviour** (`internal/azure/keyvault/rotation.go`):

- `PUT`/`GET /keys/{name}/rotationpolicy` stores the policy and echoes it
  exactly. Shape, as azurerm 4.81.0 sends it:
  `{"attributes":{"expiryTime":"P90D"},"lifetimeActions":[{"action":{"type":"Notify"},"trigger":{"timeBeforeExpiry":"P29D"}},{"action":{"type":"Rotate"},"trigger":{"timeBeforeExpiry":"P30D"}}]}`.
  The server adds `id` and `attributes.created`/`updated` (unix seconds).
  Each action has exactly one trigger (`timeAfterCreate` or
  `timeBeforeExpiry`), at most one `Rotate`, and every duration must be ISO
  8601; anything else is `400 BadParameter` naming the field. An empty
  `lifetimeActions` clears the policy (that is what azurerm sends when the
  block is removed). A GET before any policy is `404
  RotationPolicyNotFound`, which azurerm tolerates.
- `POST /keys/{name}/rotate` makes a new version with the same type,
  size/curve, operations and tags, sets `exp` from `expiryTime`, and makes it
  current; old versions stay readable by id. A certificate's key is refused
  (it rotates with its certificate); a missing key is 404.
- A one-second sweep (`Store.SweepRotation(now)`, started as
  `go s.rotateKeys(ctx)` in `internal/azure/server.go`) fires a `Rotate`
  action once per version: at `timeAfterCreate` after the current version's
  creation, or `timeBeforeExpiry` before its own `exp`. A version with no
  `exp` never fires on `timeBeforeExpiry`. `Notify` is stored and never
  fires.
- The policy is persisted with `--persist` (`persistedKey.Policy`).
- Data actions: rotate is `Microsoft.KeyVault/vaults/keys/rotate/action`
  (it used to classify as `keys/create`); the policy is
  `keyrotationpolicies/read` / `keyrotationpolicies/write`.

**Tests** (`internal/azure/keyvault/rotation_test.go`): round trip of the
measured azurerm body, empty clears, unreadable policies refused by name,
rotate makes a new current version, the sweep fires at its trigger and not
one second before (both triggers, once per version, Notify never, deleted
key never), reload, data actions. Teeth-checked by injection: a sweep that
never fires, one that fires at once, a rotate that leaves the old version
current, a no-`exp` version that fires, and a policy not persisted each
fail a test.

**Real-client proof** (all on the Mac, local provider cache only):

- azurerm 4.81.0, a vault with two keys (`time_before_expiry` +
  `expire_after` + `notify_before_expiry`, and `time_after_creation`):
  apply 0, plan exit 0, `--persist` restart, plan exit 0, remove one block
  (wire: `{"lifetimeActions":[]}`) then plan exit 0, restore, destroy 0.
- `az keyvault key rotation-policy show` / `update --value file.json`, and
  `az keyvault key rotate`: new current version, `expires` 28 days out for a
  `P28D` policy; a `"30 days"` trigger refused naming it. Policy and
  versions survived a `--persist` restart.
- `test/keyvault-sdk`: a new ROTATION check through
  `azure-keyvault-keys==4.12.0` (pinned): set, read back, `rotate_key`,
  new version current with the policy's expiry. It fails against a server
  whose rotate leaves the old version current. Passed twice on a
  memory-only server, and the check alone passed before and after a
  `--persist` restart.

**Commits:** `9f7d53b` (rotation + Go tests), `f25ce52` (harness
ROTATION check), `6c2c9ff` (ROADMAP, CHANGELOG, CLAUDE.md), then this file.

## CI

Run **47134404722** on `f25ce52` (rotation + harness): **success, every
job**. The `Key Vault SDK for Python harness` job's log shows `ROTATION`
and `PASS: azure-keyvault-secrets and -keys work against Nimbus` twice.
Run **47134667495** on `6c2c9ff` (docs): **success, every job**. Read the
run for this handoff commit before trusting it is still green. (The rerun
of the earlier docs run 47126714898 ended `failure` only because its macOS
leg was `cancelled` with `steps=0` again: the runner queue, no step ran.)

## Found, not fixed (report-only)

- **Every key bundle says `"managed": false`**, certificate keys included
  (`internal/azure/keyvault/keys.go`, the key bundle builder). Real Azure
  marks a certificate's key and secret `managed: true`. Not touched; no
  client here has been seen to read it.
- **The SDK harness's CHALLENGE check fails after a `--persist` restart.**
  Not a server bug: `internal/core/events.go` documents that event `seq`
  restarts at 1 in a new process, while `/api/events` replays the old
  journal with the old numbers, so "events after the highest seq" finds
  nothing. Recorded in `test/keyvault-sdk/README.md`; the check was left
  alone on purpose. CI runs memory-only and is unaffected.
- **A key with no policy answers 404**; real Azure may report a default
  Notify policy instead. Not measured against real Azure (no network);
  azurerm tolerates the 404.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **Key import** (`PUT /keys/{name}` with a JWK). Not implemented. HSM
   types, P-256K, backup and `storage`/`rng` are NOT part of it and stay in
   Intake.
2. **User-delegation SAS / stored access policy** (Intake, Azure storage).
   Service and account SAS are verified since Milestone 22; these two are
   refused by name.
3. **A Key Vault name that is not global** (Intake, recorded 2026-12-03):
   Nimbus accepted a second vault of the same name in another resource
   group, and the data plane keys vaults by name.
4. Still out of rotation's scope: Notify actions, rotation of secrets and
   certificates, Azure's numeric policy minimums.

Do NOT build: a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly: stdlib-only main module, real clients are the
  spec, test first, check a test's teeth by injecting the bug, prove it with
  the real client, never claim a step passed that was not run.
- If a test finds a real Nimbus bug, STOP and report the exact client call
  and response; a runtime fix needs its own plan and Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Lab credentials only: tenant `00000000-0000-0000-0000-000000000001`,
  client `00000000-0000-0000-0000-000000000002`, secret `nimbus`.
- Terraform offline: `TF_CLI_CONFIG_FILE` pointing at an empty file, then
  `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- `az` against Nimbus: a throwaway `AZURE_CONFIG_DIR`,
  `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca-bundle.pem`,
  `./bin/nimbus az register --run`, then `az login --service-principal`
  with the lab credentials.
- Commit test-first; push `main`; read CI with `gh run list` /
  `gh run view --log-failed` and fix what is red before calling it done.
  The macOS leg is sometimes `cancelled` with `steps=0` (runner queue gave
  up, no step ran); check the step count before blaming a change. The
  `terraform azure-functions` job failed once on 2026-12-03 on a docs-only
  commit and passed on rerun.

## When you stop

Write your own handoff the same way: a self-contained
`docs/HANDOFF-PROMPT-<TOPIC>.md` for a zero-context session, saying what
you did (with commits and the CI run id), what remains, and this same
instruction to write its own handoff. No secrets in it. Do not claim
progress you did not verify. Commit and push it, and print it in full.
