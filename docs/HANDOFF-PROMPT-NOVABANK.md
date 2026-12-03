# Handoff — test the NovaBank IaC against Nimbus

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
  `github.com/Asere231/nimbus`; branch `main`; version 0.29.0.
- Read `CLAUDE.md` first: the ground rules and every protocol fact
  learned so far. `docs/ROADMAP.md` head says what "finished" means.
- Build: `go build -o bin/nimbus ./cmd/nimbus`
- Checks: `gofmt -l . && go vet ./... && go test ./... && go test -race ./internal/...`
- Run: `./bin/nimbus start --clouds azure --persist` (add `--home DIR`
  for a scratch home; on macOS copy `~/.nimbus/certs/nimbus-ca.pem` and
  `nimbus-ca-key.pem` into `DIR/certs/` first, because azurerm on macOS
  trusts the KEYCHAIN and ignores `SSL_CERT_FILE`).

## The Enterprise Offline Contract (what "finished" means)

1. **Offline, always.** No code path reaches a real cloud or a network
   it does not control.
2. **Coverage follows the study designs, not the service catalogue.**
3. **Terraform tells the truth across a restart.** Apply, a second plan
   exits 0, restart Nimbus, plan still exits 0 AND the resources still
   work, destroy leaves nothing.
4. **A missing type gets a bounded intake**, not an open backlog.
5. **The documentation matches reality.**

## What NovaBank IaC v1 is, and where

A digital-bank design (12M customers, 4 regions), US Region A first;
the same code is the template for US-B / EU-A / EU-B. Files are at
`~/workspace/novabank-iac/` — a LOCAL git repo, not on GitHub:
`providers.tf`, `variables.tf`, `main.tf`, `outputs.tf`, `README.md`,
`functions/` (a queue-triggered batch function, dependencies vendored),
`us-a.tfvars.example`, `eu-a.tfvars.example`. Its README carries the
design, how to run it, the test status and every gap with its exact
error — read it.

The full test procedure the owner asked for: init/fmt/validate; review
the code against the design; plan; apply; `plan -detailed-exitcode` = 0;
restart Nimbus, plan = 0 again AND exercise a Key Vault secret read, a
message through the Batch Queue, a Function invocation and a Ledger DB
query; destroy and confirm nothing is left (state, containers, images,
processes); repeat with `eu-a` (is_eu=true, no US<->EU replication). Do
NOT decide Fraud fail-open vs fail-closed, and do NOT invent a WAF /
Application Gateway — record both as open.

## What the previous session did (verified)

IaC repo commits:
- `a530fd8` the draft as received.
- `688b691` fixed invalid HCL (Traffic Manager single-line blocks with
  two arguments) — init, fmt -check and validate now pass. A copied lock
  file pins azurerm 4.81.0, resolved from the local plugin cache.
- `70bf41d` design-proven fixes: HA standby for Ledger/Payment
  Rails/Fraud/Card Lifecycle; read replicas for Payment Rails and Fraud;
  the DLQ renamed `batch-queue-poison` (the Functions host dead-letters
  to `<queue>-poison` itself); a queue-triggered batch function deployed
  by zip; archive settings pointing at the reporting REPLICA; the
  Postgres password stored in Key Vault with a deployer access policy;
  a Traffic Manager endpoint on the client APIM; the VPN public IP made
  Standard/Static/zonal; `storage_account_id` on queues;
  `required_version >= 1.9`.
- `eb5427a` README: run instructions, test status, gaps.

Results: `plan` passes (40 to add, none dropped, no warnings). **The
first apply FAILS on Nimbus gaps**, so nothing after it (clean re-plan,
restart, exercise, destroy, eu-a) has been run. A targeted apply proved
these round-trip: resource group, VNet, 5 subnets, Log Analytics, Key
Vault, two storage accounts, the archive container, Event Grid topic,
service plan, public IP, VPN gateway, Traffic Manager profile.

The Nimbus gaps, with the exact errors (azurerm 4.81.0):
1. Postgres flexible server create answers 201; the provider wants 202
   (`performing CreateOrUpdate: unexpected status 201`). It also echoes
   `administratorLoginPassword`, which Azure never returns. Spec-only:
   no database runs, so a Ledger query cannot be exercised at all.
2. Redis: the provider PANICS at `redis_cache_resource.go:796` —
   `hostName`, `sslPort` and the `listKeys` keys are nil. The panic kills
   the shared provider, failing every in-flight create ("Plugin did not
   respond") and orphaning them in Nimbus (wipe the data dir and state
   after one).
3. Key Vault access policy: `PUT .../accessPolicies/add` is never merged
   into the vault's `properties.accessPolicies`; the provider polls the
   vault every 10 s until its 30-minute timeout.
4. ARM storage queue create answers 201; the provider wants 200.
5. API Management: `portalsettings/signin` PUT answers 201 (wants 200);
   refresh 404s on `portalsettings/signup`; delete 404s purging
   `locations/{loc}/deletedServices/{name}`; `gateway_url` is unfilled.
6. Traffic Manager profile delete answers an empty 202; the provider
   wants 200.
7. Never reached, so unknown: 5 web apps, the function app, Postgres
   replicas, the Traffic Manager endpoint, the Key Vault secret.

Everything was cleaned up: no Nimbus process, no container, no state.

## What remains, in order

1. **Ask Bryan whether to fix gaps 1–6 in Nimbus.** The previous session
   stopped here because the test prompt says a Nimbus change follows the
   milestone workflow: plan first, wait for approval. The recommendation
   was to fix them: each is small (a `Hook.CreateStatus`, a delete status,
   server-filled fields derived from the resource id, a parent/child
   merge through `core.Store.Update`), and without them the design cannot
   apply at all. Running Postgres for real is a far bigger job (an
   engine); recommend recording "no DB query" as a known gap rather than
   building it.
2. For each approved fix, in `internal/azure`: write a failing test that
   replays the provider's calls first, implement, then
   `gofmt/vet/test/-race`, and add the protocol fact to `CLAUDE.md`.
   Add any new type's badge in `internal/ui/static/types-azure.js`
   (`TestEverySpecTypeHasABadge`). The provider source is a sparse clone
   at `/tmp/claude-501/azurerm-src` (tag v4.81.0, redis and postgres
   only) — re-clone if it is gone.
3. Re-run the full apply for us-a. Expect gap 7's resources to need their
   own fixes; repeat 2 for each. Then: `terraform plan
   -detailed-exitcode -var-file=us-a.tfvars` must exit 0; restart Nimbus
   (same `--home`, `--persist`), plan again = 0; exercise the Key Vault
   secret (`az keyvault secret show` or a data-plane GET), enqueue a
   message on `batch-queue` and find `NOVABANK-BATCH body=` in the
   function container's `docker logs`; destroy; confirm `terraform state
   list` is empty, `docker ps -a | grep -i novabank` is empty, and no
   Nimbus image is left.
4. Repeat 3 with `cp eu-a.tfvars.example eu-a.tfvars` (never commit a
   real tfvars).
5. Update the IaC README's test-status table with every result, commit
   in the IaC repo; commit and push Nimbus changes on `main`, then read
   CI (`gh run list`) and fix anything red.

Environment for terraform against Nimbus (lab values):

```bash
export ARM_METADATA_HOSTNAME=localhost:4701
export ARM_TENANT_ID=00000000-0000-0000-0000-000000000001
export ARM_CLIENT_ID=00000000-0000-0000-0000-000000000002
export ARM_CLIENT_SECRET=nimbus
export ARM_RESOURCE_PROVIDER_REGISTRATIONS=none
```

## Rules

- Main module stdlib-only; the visualizer has no build step and no CDN.
- Real clients are the spec: match what azurerm actually sends and
  expects, read its source when unsure. Never call real cloud endpoints.
- Test first; prove with the real client; do not claim anything passes
  that was not run. If a step fails, say so with the exact error.
- Do not edit the IaC's design decisions; fix only what the test proves
  wrong, and record every change.

## When you stop

End with a short summary (each test step pass/fail with the exact
command and error; commits; what is blocked and why). Then write an
updated version of THIS file — what you did, what remains — commit and
push it in the Nimbus repo, and print it in full, so the next session
can pick up the same way.
