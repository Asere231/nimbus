# Handoff: a container app's FQDN carries its environment; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

A container app's FQDN used to be ONE label of app name before a shared
suffix, because a TLS wildcard covers exactly one label and an environment
is created while Nimbus runs. Measured first, with az 2.90.0 against a
scratch Nimbus: an app named `web` in environment `cae-us` and another in
`cae-eu` both reported `web.containerapps.nimbus.localhost:4811`, and four
curls all reached `web-eu`, so the us app was unreachable. A deeper name
failed TLS (`subjectAltName does not match`).

The rule, approved by Bryan:

1. An environment's `defaultDomain` is
   `{envlabel}.{region}.containerapps.nimbus.localhost:{port}`. `envlabel`
   is the environment's name, lower-cased and cut to hostname characters
   (at most 54), then `-` and 8 hex characters derived from its resource
   id. `region` is its location with spaces removed, lower-cased
   (`West Europe` becomes `westeurope`). Derived, never generated
   (`envDomain` in `internal/azure/containerapp.go`).
2. An app's `ingress.fqdn` is `{app}.{defaultDomain}` and
   `latestRevisionFqdn` is `{revision}.{defaultDomain}`, read from the
   environment's STORED `defaultDomain` (`appDomain`).
3. Routing (`server.go` `route` and `appForHost`): any host under
   `.containerapps.nimbus.localhost` goes to the app whose stored fqdn
   equals it, ignoring case and port. Never by name.
4. TLS: `core.Minter` (`internal/core/mint.go`) mints a leaf from the
   Nimbus CA key Nimbus already holds, with the 397-day span rule, cached
   in memory. `azure.Server.GetCertificate` asks it for
   `*.{envlabel}.{region}.containerapps.nimbus.localhost` only when the
   server name is exactly one label under a domain a live environment in
   the store reports. Every other name gets nil, so the server certificate
   is used as before. `cmd/nimbus/main.go` sets `tlsCfg.GetCertificate`.
   No re-trust: the CA is unchanged.
5. An app written before this change keeps its one-label fqdn until it is
   rewritten, and still routes, because routing reads the stored fqdn. An
   environment written before keeps the shared suffix as its domain, and
   its apps keep the one-label shape until it is rewritten. Two old apps
   that already collided still collide.

## Commits

- `3d55d74` Tests: a container app's FQDN carries its environment, which
  nothing does yet (`internal/azure/containerapp_fqdn_test.go`, three
  rewritten tests in `containerapp_test.go`, compile-only stubs)
- `6955b8a` Container apps: the FQDN carries the environment, with a
  certificate per environment (`containerapp.go`, `server.go`,
  `core/mint.go`, `cmd/nimbus/main.go`; `dns_test.go`'s one-label
  expectation updated)
- `d2c26fc` Docs: README, the example's header, the code comment,
  CLAUDE.md, ROADMAP (Intake entry moved into the Shipped Container Apps
  entry; three findings added to Intake), CHANGELOG Unreleased
- this handoff doc

CI: run 47350147572 on `d2c26fc`, 30 of 30 jobs success (macOS leg ran all
12 steps; `terraform azure-containerapp` included).

## Proof

- New tests (`internal/azure/containerapp_fqdn_test.go`):
  `TestTheSameAppNameInTwoEnvironmentsGetsTwoFQDNs`,
  `TestEachFQDNReachesItsOwnApp` (real HTTP stand-ins, upper-case host,
  unknown host is 404), `TestAnAppsFQDNSurvivesARestart` (data directory,
  reload, same fqdn, still routes), `TestAnOldOneLabelFQDNStillRoutes`,
  `TestAMintedCertificateVerifiesForAnEnvironmentsApps` (verifies against
  the CA, span under 398 days), `TestNoCertificateIsMintedForANameUnderNoEnvironment`.
  Rewritten to the new rule: `TestAContainerAppGetsAStableFQDN`,
  `TestAnEnvironmentReportsItsDefaultDomain`, `TestAnAppsHostnameRoutesToTheApp`,
  and the expectation in `TestAContainerAppsFQDNContributesItsHostWithoutThePort`.
  Before the implementation seven failed; the old-one-label and stable-FQDN
  tests passed as guards. After it, all passed twice with
  `go test ./internal/azure/ ./internal/core/ -count=1 -v -run
  'FQDN|Environment|Hostname|Minted|NoCertificate|ContainerAppsFQDN|OneLabel'`.
- Teeth-checks (each over the whole `internal/azure` package): dropping the
  environment label failed six tests; routing by name failed three;
  minting for any name failed `TestNoCertificateIsMintedForANameUnderNoEnvironment`.
- Checks: `gofmt -l .` empty, `go vet ./...` 0, `go test ./...` 0,
  `node --test 'test/ui/*.test.js'` 122/122. `go test -race ./internal/...`:
  9 runs, 8 exited 0; the FIRST run exited 1 and its output was discarded,
  so its cause is unknown. Not reproduced in 8 further runs.
- Real clients, scratch Nimbus (`--azure-port 4811 --azure-http-port 4815
  --ui-port 4800 --persist`, scratch `--home` with the CA copied in, a
  separate `AZURE_CONFIG_DIR`, az 2.90.0; `az containerapp` is an
  extension that is not installed and needs the network, so core az was
  used):
  - `az resource create` of two environments named `cae` (eastus and
    `West Europe`), exit 0, domains `cae-ee9272ac.eastus...:4811` and
    `cae-0f280014.westeurope...:4811`; an app `web` running
    `traefik/whoami` in each, exit 0, fqdns
    `web.cae-ee9272ac.eastus.containerapps.nimbus.localhost:4811` and
    `web.cae-0f280014.westeurope.containerapps.nimbus.localhost:4811`.
  - `az resource show --api-version 2024-03-01` exit 0 for both;
    `curl --cacert nimbus-ca.pem` three times each: `Name: web-us` and
    `Name: web-eu`, exit 0. TLS: `subject: CN=*.cae-ee9272ac.eastus...`,
    `issuer: CN=Nimbus Local CA`, `SSL certificate verify ok`. A name under
    no environment got the server certificate (`CN=localhost`,
    `subjectAltName does not match`).
  - After a `--persist` restart: the same fqdns, each still answering its
    own app. `az group delete` exit 0, no container left.
  - Terraform 1.x with azurerm 4.81.0 offline: two environments `cae`
    (eastus, westeurope), an app `web` in each.
    `terraform apply -parallelism=1` exit 0 (6 added); outputs
    `default_domain` and `fqdn` show the two domains; curl reaches
    `web-us` and `web-eu`; `plan -detailed-exitcode` exit 0, No changes,
    before and after a `--persist` restart; `destroy` exit 0, no container
    left. `-parallelism=1` is there because of the port race below.

## Found and NOT fixed (recorded in ROADMAP Intake)

- **Two container apps created at the same time can be given the same
  host port.** With default parallelism both `docker run`s asked for
  `-p 127.0.0.1:9500:80`; the second failed with `Bind for
  127.0.0.1:9500 failed: port is already allocated` (or `bind: address
  already in use`). On `f6cf5b1`, the commit before this work, 2 of 3
  applies exited 1 and the first one's log shows the port clash, so it is
  pre-existing and timing-dependent. On the new binary 5 of 6 applies
  exited 1; only the last log was kept, and it shows the same clash. A runtime fix needs its own plan and
  Bryan's approval.
- **`eventStreamEndpoint` is keyed by app name**, so it collides the way
  the FQDN did. Not measured.
- **`az resource show --id .../containerApps/web` without
  `--api-version`** fails with `Resource type containerApps not found`.
  With `--api-version` it works. Not investigated.
- Also still open from the previous handoff: a running deployment reports
  `provisioningState: "Creating"` instead of an ARM deployment state, and
  a deployment caught mid-run by a `--persist` restart stays `Creating`.

## Out of scope (not built)

Revisions, scaling, replicas, Log Analytics and any other Container Apps
surface; DynamoDB index projections, the `.*` audit beyond setIamPolicy,
instance-credential minting, EKS/Lambda in-cluster authorization, real
sshd; every earlier report-only finding.

## What remains

The next Intake items named by Bryan: **instance-credential minting**,
**EKS / Lambda in-cluster authorization**, **DynamoDB index projections**,
the **`.*` audit beyond setIamPolicy**, and **real sshd in an instance**.
Build one per session, only after Bryan approves a written, measured plan.
Do not redo finished items (blob snapshots/Copy Blob, EKS access entries,
user-delegation SAS, rotation policies, the SDK harness, the global vault
name, module-call plan refs, deployment waiting, this FQDN).

Rules that held: lab credentials only (Azure tenant
`00000000-0000-0000-0000-000000000001`, client
`00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
secret `nimbus`); no network at runtime; scratch servers with
`--home <scratch>` after copying `nimbus-ca.pem` and `nimbus-ca-key.pem`
from `~/.nimbus/certs` into `<scratch>/certs`, non-default ports, started
from an absolute binary path and stopped by PID; a separate
`AZURE_CONFIG_DIR` keeps az's real configuration untouched; Terraform
offline with `TF_CLI_CONFIG_FILE` pointing at an empty file and
`terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`; never stash,
reset or switch branches (an old commit can be built with `git archive
<sha> | tar -x -C <scratch>`); quote zsh arguments containing `[`, `?` or
`*`; macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
