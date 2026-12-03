# Handoff — the Key Vault SDK for Python harness, and what comes after it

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

The Intake item "No Key Vault SDK harness" is built and moved to Shipped.

**1. `test/keyvault-sdk/` — a harness like `test/storage-sdk`.**
`check.py`, `run.sh`, `requirements.txt`, `README.md`. It drives the Key
Vault data plane with `azure-keyvault-secrets==4.12.0` and an
`azure-identity==1.27.1` `ClientSecretCredential`, **unmodified** (no
`verify_challenge_resource=False`). Run it:

```bash
./bin/nimbus start --enforce-iam              # terminal 1
cd test/keyvault-sdk && ./run.sh              # terminal 2
```

- `--enforce-iam` is required: one check proves a principal with no role is
  refused, and the harness FAILS (saying why) against a server that refuses
  nothing.
- It creates its own vault through ARM (`rg-kvsdk/kvsdkcheck`), takes the
  data-plane address from `properties.vaultUri`, and deletes and purges
  everything it writes, so it can run repeatedly against one server.
- Credentials: tenant `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus` (placeholders).
  Authority `https://localhost:4701`, MSAL instance discovery off, CA
  `~/.nimbus/certs/nimbus-ca.pem` given to both the SDK and MSAL.
- Checks: the challenge sequence read from Nimbus's own request log
  (`/api/events`: `PUT /secrets/...` 401 → OpenID config 200 → `POST
  /{tenant}/oauth2/v2.0/token` 200 → the PUT retried 200); set/get; two
  versions with the old one read by version id; list secrets and versions;
  per-version property updates (enabled, tags, content type); a missing
  secret is `404 SecretNotFound` (exactly what `az keyvault secret show`
  prints); soft delete, recover (all versions), delete + purge; a wrong
  client secret ACCEPTED (Nimbus verifies no secrets — `az login
  --service-principal` with a wrong password is accepted too); a client id
  with no role refused `403 Forbidden` naming the principal and `getSecret`.
- Dependencies: NOT vendored, same as `test/storage-sdk` — pinned
  `requirements.txt`, `run.sh` creates `.venv` once (that needs the network
  once; Bryan approved one PyPI install on 2026-12-03). The `.venv` is
  git-ignored. Runtime is offline: the SDK talks only to Nimbus.
- CI: job `keyvault-sdk` in `.github/workflows/ci.yml` builds Nimbus,
  starts it with `--enforce-iam`, and runs `./run.sh` twice.

**2. A real Nimbus bug the harness found, fixed with Bryan's approval.**
The 401 challenge named `resource="https://vault.azure.net"`.
`azure-keyvault-secrets` requires the vault's `host:port` to end with
`"." +` the challenge scope's `host:port` (only 443 is dropped), so an
unmodified `SecretClient` raised `ValueError: The challenge resource
'vault.azure.net' does not match the requested domain` before fetching a
token. Now it is `https://vault.nimbus.localhost:{port}`, derived in
`internal/azure/keyvault.go` `keyVaultAudience()`. The bare suffix WITHOUT
the port is refused too (checked against the SDK's own function).
`TestTheVaultChallengeNamesAResourceItsHostEndsWith` in
`internal/azure/keyvault_test.go` pins it. `az` never saw the bug
(azure-cli passes `verify_challenge_resource=False`) and azurerm does not
check; both were re-proven after the fix (azurerm 4.81.0: the
`azure-keyvault` example plus a secret applied, planned clean, destroyed;
`az keyvault secret` set/show/list/list-versions/delete/purge).

**Teeth-checks done:** the harness failed without the fix and passes with
it; a vault returning a wrong secret value fails it; a vault that skips the
challenge fails it (and showed the SDK's first request has its body
stripped — now a CLAUDE.md fact).

**Commits:** `62ba557` (the fix, its Go test, CLAUDE.md, CHANGELOG),
`defe01e` (harness + CI job), then a docs commit (ROADMAP + this file).
CI: see "CI" below.

## CI

Run **47124799122** on `defe01e` (fix + harness): **success, every job**.
The `Key Vault SDK for Python harness` job ran `./run.sh` twice and its log
shows `PASS: azure-keyvault-secrets works against Nimbus` twice. The
`terraform azure-functions` job that failed on the docs-only run before it
(47117334591, timer invocation not recorded) passed here unchanged — treat
it as flaky until shown otherwise. Read the CI run of the docs commit that
follows before trusting it is still green.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **Key Vault rotation policies** (Intake). Today `GET
   /keys/{name}/rotationpolicy` is answered only so azurerm's read after a
   create gets an answer; there is no rotation. Scope it to rotation only.
2. **Key import** (`PUT /keys/{name}` with a JWK). Not implemented. Same
   family as rotation; HSM types, P-256K, backup and `storage`/`rng` are
   NOT part of it.
3. **User-delegation SAS / stored access policy** (Intake, Azure storage).
   Service and account SAS are verified since Milestone 22; these two are
   not.
4. **A Key Vault name that is not global** (Intake, recorded 2026-12-03):
   Nimbus accepted a second vault of the same name in another resource
   group, and the data plane keys vaults by name.
5. Optional extension of this harness: `KeyClient`/`CertificateClient`
   (keys and certificates are proven through azurerm and `az` only).

Do NOT build: a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly: stdlib-only main module, real clients are the
  spec, test first, check a test's teeth by injecting the bug, prove it with
  the real client, never claim a step passed that was not run.
- If a test finds a real Nimbus bug, STOP and report the exact client call
  and response; a runtime fix needs its own plan and Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Commit test-first; push `main`; read CI with `gh run list` /
  `gh run view --log-failed` and fix what is red before calling it done.
  Note: the `terraform azure-functions` job failed once on 2026-12-03
  ("the host did not record the timer invocation") on a docs-only commit —
  check whether it is flaky before blaming your change.

## When you stop

Write your own handoff the same way: a self-contained
`docs/HANDOFF-PROMPT-<TOPIC>.md` for a zero-context session, saying what
you did (with commits and the CI run id), what remains, and this same
instruction to write its own handoff. No secrets in it. Do not claim
progress you did not verify. Commit and push it, and print it in full.
