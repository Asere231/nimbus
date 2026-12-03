# Handoff — the NovaBank IaC against Nimbus

Paste this whole file as the first message of a fresh Claude Code session
opened on `/Users/bryananeyrohernandez/nimbus`. It assumes nothing from
any earlier conversation. No secret, token or password is in it; every
credential below is a lab placeholder Nimbus accepts and real Azure would
not.

## What Nimbus is

Nimbus is an offline cloud emulator in Go (stdlib-only main module) that
serves Azure, AWS and GCP from one process, with a live web visualizer at
http://localhost:4700. Real clients drive it unmodified: Terraform
(azurerm), `az`, `aws`, `gcloud`, `kubectl`. It exists because the owner,
Bryan, studies enterprise cloud architecture at work with NO network.

- Local: `/Users/bryananeyrohernandez/nimbus`; GitHub:
  `github.com/Asere231/nimbus`; branch `main`; version 0.29.0 plus an
  `## Unreleased` section in `docs/CHANGELOG.md` (the NovaBank fixes).
- Read `CLAUDE.md` first: the ground rules and every protocol fact
  learned so far, including the new section "A bank-shaped design,
  applied whole". `docs/ROADMAP.md` head says what "finished" means.
- Build: `go build -o bin/nimbus ./cmd/nimbus`
- Checks: `gofmt -l . && go vet ./... && go test ./... && go test -race ./internal/...`
  and `node --test 'test/ui/*.test.js'`
- Run: `./bin/nimbus start --clouds azure --persist --home DIR`. On macOS
  copy `~/.nimbus/certs/nimbus-ca.pem` and `nimbus-ca-key.pem` into
  `DIR/certs/` first, because azurerm on macOS trusts the KEYCHAIN and
  ignores `SSL_CERT_FILE`.

## The Enterprise Offline Contract (what "finished" means)

1. **Offline, always.** No code path reaches a real cloud or a network
   it does not control.
2. **Coverage follows the study designs, not the service catalogue.**
3. **Terraform tells the truth across a restart.** Apply, a second plan
   exits 0, restart Nimbus, plan still exits 0 AND the resources still
   work, destroy leaves nothing.
4. **A missing type gets a bounded intake**, not an open backlog.
5. **The documentation matches reality.**

## NovaBank IaC v1

A digital-bank design (12M customers, 4 regions), US Region A first; the
same code is the template for US-B / EU-A / EU-B. Files are at
`~/workspace/novabank-iac/` — a LOCAL git repo, not on GitHub. Its
README carries the design, how to run it, the full test-status table,
every IaC change and every gap. `*.tfvars` is git-ignored; only the
`.example` files are committed — never commit a real tfvars.

## Status: the full test PASSES in us-a and eu-a, except the DB query

Measured 2026-12-03 with azurerm 4.81.0, Terraform 1.16.4, macOS, Docker
Desktop:

| Step | us-a | eu-a |
|---|---|---|
| init / fmt -check / validate | pass | pass |
| plan | 40 to add | 40 to add |
| apply | 40 added (~200 s) | 40 added (~200 s) |
| `plan -detailed-exitcode` | 0 | 0 |
| restart Nimbus (same `--home`, `--persist`), plan | 0 | 0 |
| Key Vault secret, data-plane GET with a bearer token | 200, equals the value Terraform wrote | same |
| Put Message on `batch-queue` (Shared Key) | 201 | 201 |
| Function invocation | `NOVABANK-BATCH body=<msg>` + `Executed 'Functions.batch' (Succeeded)` in the container log; no lease errors after restart | same |
| Ledger DB query | **not possible — known gap** (no Postgres engine) | same |
| destroy | 40 destroyed (~80 s) | 40 destroyed |
| leftovers | state empty, no novabank container, no Nimbus image, no process; only the subscription remains in Nimbus | same |

Nimbus commits (one per gap, each test-first and teeth-checked by
injecting the bug):
- `2f66b63` Postgres flexible server: 202 on create AND update, no
  password echoed, derived `fullyQualifiedDomainName`.
- `06cc7d9` Redis: `hostName`, ports, `listKeys` (their absence PANICKED
  the provider, killing every in-flight create).
- `e400a84` Key Vault `accessPolicies/{add,replace,remove}` changes the
  vault, through `core.Store.Update`.
- `9c23b71` ARM storage queue: 200, mirrored to the data plane.
- `afd9ca1` API Management: portal settings, `listSecrets`, URLs,
  soft-delete purge and restore.
- `d1b1060` Traffic Manager: delete 200, derived `fqdn`.
- `bce266a` `Microsoft.Web/checknameavailability` answers (a nil
  `nameAvailable` PANICKED the provider at `linux_web_app_resource.go:363`).
- `7f9c6c8` Event Grid topic `endpoint` and `listKeys` (the endpoint was
  empty, so the function's `EVENTGRID_TOPIC_ENDPOINT` was "").
- `3ebbbeb` CLAUDE.md facts + changelog; plus this file.

IaC commits: `a530fd8` as received; `688b691` HCL fix; `70bf41d` design
fixes; `eb5427a` README; `1ba10f1` removed `AzureWebJobsStorage` from the
function's `app_settings` (azurerm moves it out on every read — a
permanent diff against real Azure too); `0234f67` README results.

## How the exercises were done (reproduce exactly)

Environment for terraform (lab values):

```bash
export ARM_METADATA_HOSTNAME=localhost:4701
export ARM_TENANT_ID=00000000-0000-0000-0000-000000000001
export ARM_CLIENT_ID=00000000-0000-0000-0000-000000000002
export ARM_CLIENT_SECRET=nimbus
export ARM_RESOURCE_PROVIDER_REGISTRATIONS=none
```

- Key Vault: POST client credentials to
  `https://localhost:4701/{tenant}/oauth2/v2.0/token` with scope
  `https://vault.azure.net/.default`, then GET
  `https://kv-novabank-<region>.vault.nimbus.localhost:4701/secrets/postgres-admin-password?api-version=7.4`
  with `--cacert DIR/certs/nimbus-ca.pem`. Compare with
  `terraform show -json`; do not print the value.
- Queue: `az storage queue generate-sas` FAILS client-side here
  ("Unable to determine account name for shared key credential" — az's
  own client, before any request). Sign Put Message with Shared Key
  instead: a ~30-line stdlib Python script, the account key read from
  `terraform show -json` into an env var and never printed, body
  `<QueueMessage><MessageText>BASE64</MessageText></QueueMessage>` to
  `https://<account>.queue.storage.nimbus.localhost:4701/batch-queue/messages`.
  Then `docker logs nimbus-fnapp-func-novabank-<region>-lab-*`.

## What remains

1. **Read CI** on the pushed commits (`gh run list`, `gh run view
   --log-failed`) and fix anything red. If this file was handed over
   before that was done, start there.
2. Known gap, recorded and deliberately NOT built (owner's decision): no
   Postgres engine, so no Ledger DB query or connection. Building one is
   an engine-sized job and needs its own milestone prompt.
3. Open design items, recorded and NOT decided (see the IaC README): no
   WAF / Application Gateway in front of APIM (do not invent one); Fraud
   fail-open vs fail-closed (do not decide it); partner mTLS + IP
   allowlist not encoded; ledger immutability not enforced; no diagnostic
   settings; no managed identities; no VNet integration or storage/Key
   Vault network rules.
4. US-B and EU-B have no tfvars examples yet; the same code should apply
   with a new `region_code`/`location`.
5. Do not build any "B intake" item from the earlier triage without the
   owner asking.

## Rules

- Main module stdlib-only; the visualizer has no build step and no CDN.
- Real clients are the spec: match what azurerm actually sends and
  expects; read its source when unsure (sparse clone of
  `hashicorp/terraform-provider-azurerm` at tag v4.81.0, e.g. in
  `/tmp/claude-501/azurerm-src` — re-clone if it is gone). Never call
  real cloud endpoints.
- Test first; teeth-check by injecting the bug; prove with the real
  client; never claim a step passed that was not run.
- After a provider PANIC, wipe the Nimbus data dir and the tfstate
  together: the panic orphans in-flight creates in Nimbus.
- Do not edit the IaC's design decisions; fix only what a test proves
  wrong, and record every change.

## When you stop

End with a short summary (each step pass/fail with the exact command and
error; commits; what is blocked and why). Then update THIS file, commit
and push it in the Nimbus repo, and print it in full.
