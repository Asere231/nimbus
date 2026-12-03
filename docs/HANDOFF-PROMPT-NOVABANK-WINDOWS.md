# Handoff — the NovaBank IaC against Nimbus, on Windows

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential below is a lab placeholder that Nimbus
accepts and real Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator in Go (the main module is stdlib-only)
that serves Azure, AWS and GCP from one process, with a live web visualizer
at http://localhost:4700. Real clients drive it unmodified: Terraform
(azurerm), `az`, `aws`, `gcloud`, `kubectl`. The owner, Bryan, studies
enterprise cloud architecture at work with NO network, which is why it
exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 plus an
  `## Unreleased` section in `docs/CHANGELOG.md` (the NovaBank fixes).
- Windows checkout: `C:\Users\Bryan\Desktop\nimbus`. Mac checkout:
  `/Users/bryananeyrohernandez/nimbus`.
- Read `CLAUDE.md` first. It holds the ground rules and every protocol fact
  learned so far; its "Host and platform facts" → "Windows, actually run"
  section is the one that matters on this machine. `docs/ROADMAP.md` says
  what "finished" means. `docs/HANDOFF-PROMPT-NOVABANK.md` is the Mac
  handoff this one follows.
- Build on Windows: `go build -o bin/nimbus.exe ./cmd/nimbus`
- Checks: `gofmt -l .`, `go vet ./...`, `go test ./...`,
  `go test -race ./internal/...`, `node --test 'test/ui/*.test.js'`

## NovaBank IaC v1

A digital-bank design (12M customers, 4 regions). US Region A comes first;
the same code is the template for US-B / EU-A / EU-B. It is a LOCAL git
repo, not on GitHub:

- Mac: `~/workspace/novabank-iac`, last commit `0234f67`.
- Windows: `C:\Users\Bryan\workspace\novabank-iac`, which was unpacked from
  a zip of the Mac repo with its `.git`. It is the Mac history plus ONE
  commit, `7395d1c` (README only: Windows results). **The Mac copy does not
  have `7395d1c` yet.** Carry it over with `git format-patch -1 7395d1c` or
  a `git bundle`; never overwrite the Mac copy with the Windows one.
- `*.tfvars` is git-ignored and only the `.example` files are committed.
  Never commit a real tfvars.
- The README carries the design, how to run it (bash AND PowerShell), both
  test-status tables (Mac and Windows), every IaC change and every gap.

## Mac baseline (measured 2026-12-03, before the Windows run)

Nimbus 0.29.0 + unreleased fixes, azurerm 4.81.0, Terraform 1.16.4, macOS
on Apple Silicon, Docker Desktop. Both us-a and eu-a: 40 to add, 40 added
(~200 s), `plan -detailed-exitcode` 0, restart (same `--home`, `--persist`)
plan 0, Key Vault secret read 200 with the value Terraform wrote, Put
Message on `batch-queue` 201, function logs `NOVABANK-BATCH body=<msg>` and
`Executed 'Functions.batch' (Succeeded)` with no lease errors after the
restart, 40 destroyed (~80 s), nothing left. Known gap kept on purpose:
**no Ledger DB query**, because Nimbus models Postgres flexible servers but
runs no database.

Nimbus gaps 1–8 were fixed test-first on Mac, one commit each: `2f66b63`
Postgres 202 and no password echoed; `06cc7d9` Redis host, ports and keys
(nil values had PANICKED the provider); `e400a84` Key Vault access-policy
merge; `9c23b71` ARM storage queue 200; `afd9ca1` API Management; `d1b1060`
Traffic Manager delete 200; `bce266a` web-site name availability (a nil
value had PANICKED the provider); `7f9c6c8` Event Grid endpoint and keys.
IaC fixes on Mac: `688b691` HCL, `70bf41d` design (HA standby, replicas,
poison queue, archive from the replica, password in Key Vault, Standard,
Static and zonal VPN IP), `1ba10f1` `AzureWebJobsStorage` removed from
`app_settings` (a permanent diff, on real Azure too). Do not revert these,
and do not re-apply them as if they were new.

## What was done on Windows (2026-12-03): the SAME full test, and it PASSES

Machine: Windows 11 Home 10.0.26300; Docker Desktop 29.9.3 (WSL2, kernel
6.18.33.1, linux/amd64); Go 1.27.4 (go.mod says 1.22); Terraform 1.17.1;
azurerm 4.81.0 and archive 2.8.1 (windows_amd64); Python 3.15.2 from the
python.org install manager (`AppData\Local\Python\pythoncore-3.15-64`,
reached through the WindowsApps alias, NOT the Store stub); az 2.92.0; Git
2.54.0. Nimbus `main` at `812082a` (0.29.0), built as `bin\nimbus.exe`.
Smart App Control did NOT block it this time.

| Step | us-a | eu-a |
|---|---|---|
| `terraform init` (offline) / `fmt -check` / `validate` | exit 0 / 0 / 0; lock file unchanged | same |
| `terraform plan "-var-file=X.tfvars"` | 40 to add, no warnings, exit 0 | 40 to add, all `westeurope` |
| `terraform apply <planfile>` | 40 added, 198 s, exit 0 | 40 added, 196 s |
| `terraform plan "-var-file=X.tfvars" -detailed-exitcode` | 0 | 0 |
| restart Nimbus (same `--home`, `--persist`), plan | 0 | 0 |
| Key Vault: token 200, GET secret | 200, equals the value Terraform wrote | same |
| Put Message on `batch-queue` (Shared Key) | 201 | 201 |
| function | `NOVABANK-BATCH body=windows-us-a-after-restart-072434`, `Executed 'Functions.batch' (Succeeded, Duration=69ms)`; only lease line: `Host lock lease acquired` | same, 54 ms |
| Ledger DB query | not possible: the FQDN resolves to loopback and 5432 is refused | same |
| `az storage queue generate-sas` | fails client-side as on Mac: `Unable to determine account name for shared key credential` | same |
| `terraform destroy` | 40 destroyed, 82 s, exit 0 | 40 destroyed, 82 s |
| leftovers | state empty; no Nimbus/novabank container or image; no `nimbus` process; only the subscription in the store | same |
| no US↔EU replication | n/a | every replica's source is an eu-a server; nothing in eu-a state names us-a or eastus |

**No Nimbus code changed and no IaC code changed.** The only Nimbus commits
are documentation: CLAUDE.md gained three Windows host facts (below) and
this file was added. So Mac cannot regress through this work. The CI run on
the pushed commit is still the check: read it (`gh run list`), and do not
claim it is green without looking.

### Windows-only findings (setup, not Nimbus or IaC bugs)

1. **Windows PowerShell 5.1 splits an unquoted `-var-file=us-a.tfvars` at
   the dot.** Terraform then says `Too many command line arguments` /
   `Failed to read variables file`. Quote it: `"-var-file=us-a.tfvars"`.
   The same applies to `-out=...`. Now in CLAUDE.md and in the IaC README.
2. **`core.autocrlf=true` lives in the SYSTEM gitconfig**
   (`C:\Program Files\Git\etc\gitconfig`), so `git config --global
   core.autocrlf` reads empty. Use `--show-origin --get-all`. Nimbus is
   safe through `.gitattributes` (`gofmt -l .` gave 0 files). The IaC copy
   has no `.gitattributes`, so `core.autocrlf=false` is set locally in the
   Windows copy only.
3. **Trusting the CA:** `nimbus cert` prints
   `Import-Certificate -FilePath "C:\Users\Bryan\.nimbus\certs\nimbus-ca.pem" -CertStoreLocation Cert:\CurrentUser\Root`.
   That was run in a visible terminal and the Yes/No dialog was accepted
   (thumbprint `66886D0043EB24A5926F563D8C51E47BF27207B2`). From a
   non-interactive shell it fails at once: `UI is not allowed in this
   operation`. `SSL_CERT_FILE` is NOT used on Windows (azurerm ignores it;
   see CLAUDE.md). Verified before applying with
   `Invoke-WebRequest https://localhost:4701/metadata/endpoints?api-version=2022-09-01`
   → 200, with no certificate bypass.
4. A copy of the IaC repo made on a Mac shows the vendored `.so` as
   modified on Windows (exec bit only). `git config core.filemode false` in
   the Windows copy.

### How it was run (reproduce exactly)

Scratch homes: `C:\Users\Bryan\workspace\nimbus-home-us-a` and
`...-eu-a`, each with `certs\nimbus-ca.pem` and `certs\nimbus-ca-key.pem`
copied from `~\.nimbus\certs`, so the CA that is already trusted is reused.
Nimbus ran in its own terminal:
`.\bin\nimbus.exe start --clouds azure --persist --home <home>`. Ctrl+C
and the same command again counted as the restart.

Offline providers: a filesystem mirror at
`C:\Users\Bryan\workspace\tf-mirror\registry.terraform.io\hashicorp\{azurerm\4.81.0,archive\2.8.1}\windows_amd64\`,
copied from `examples\terraform\azure-functions\.terraform\providers\` in
the Nimbus repo, plus `tf-mirror\offline.tfrc`:

```hcl
provider_installation {
  filesystem_mirror {
    path    = "C:/Users/Bryan/workspace/tf-mirror"
    include = ["registry.terraform.io/hashicorp/*"]
  }
  direct {
    exclude = ["registry.terraform.io/hashicorp/*"]
  }
}
```

Environment (lab values):

```powershell
$env:ARM_METADATA_HOSTNAME = "localhost:4701"
$env:ARM_TENANT_ID = "00000000-0000-0000-0000-000000000001"
$env:ARM_CLIENT_ID = "00000000-0000-0000-0000-000000000002"
$env:ARM_CLIENT_SECRET = "nimbus"
$env:ARM_RESOURCE_PROVIDER_REGISTRATIONS = "none"
$env:TF_CLI_CONFIG_FILE = "C:\Users\Bryan\workspace\tf-mirror\offline.tfrc"
```

Data-plane checks used a stdlib Python script (`python -I`). It takes its
inputs from environment variables, which PowerShell filled from
`terraform show -json`, and it never printed a key or the secret value:

- Key Vault: POST `grant_type=client_credentials` with the lab client id
  and secret and `scope=https://vault.azure.net/.default` to
  `https://localhost:4701/{tenant}/oauth2/v2.0/token`, then GET
  `{key_vault_uri}secrets/postgres-admin-password?api-version=7.4` with the
  bearer token. Check 200, and that `value` equals the state's
  `azurerm_key_vault_secret.postgres_admin_password` value (print only
  True or False). Verify TLS against `<home>\certs\nimbus-ca.pem`.
- Queue: POST
  `<QueueMessage><MessageText>BASE64(msg)</MessageText></QueueMessage>` to
  `https://<queues account>.queue.storage.nimbus.localhost:4701/batch-queue/messages`
  with `x-ms-date`, `x-ms-version: 2021-08-06`,
  `Content-Type: application/xml` and
  `Authorization: SharedKey <acct>:<sig>`. The string to sign is
  `POST\n\n\n<len>\n\napplication/xml\n\n\n\n\n\n\n` (12 standard lines),
  then `x-ms-date:...\nx-ms-version:...\n`, then
  `/<acct>/batch-queue/messages`, signed HMAC-SHA256 with the
  base64-decoded account key. Expect 201.
- Then
  `docker logs nimbus-fnapp-func-novabank-<region>-lab-<hash>`, grepping
  `NOVABANK-BATCH|Executed 'Functions.batch'`, and grep
  `lease|listener|Exception|fail` for errors.

## What remains

1. **Read CI on the pushed commit** (`gh run list`,
   `gh run view --log-failed`) and fix anything red. Only docs changed, but
   a docs change can still trip `TestEveryTestNamedInTheDocsExists`.
2. **Carry `7395d1c` to the Mac IaC repo** (see above).
3. **Known gap, deliberately NOT built:** no Postgres engine, so no Ledger
   DB query or connection. It is an engine-sized job and needs its own
   milestone prompt and the owner's decision.
4. **US-B / EU-B:** there are no tfvars examples yet. Design-review note
   from Windows: the subnet prefixes are hard-coded `10.0.x.0/24` while
   `vnet_address_space` is a variable. A US-B that sets a non-overlapping
   space, as the variable's description requires, would put every subnet
   outside its VNet. Fix that when US-B is added, not before.
5. The vendored `markupsafe` speedups are a macOS binary
   (`cpython-314-darwin.so`) that the Linux function host cannot load. It is
   harmless today, since the function ran on both OSes. A Linux build of the
   dependencies would be cleaner.
6. **Open design items, recorded and NOT decided** (IaC README): no WAF /
   Application Gateway in front of APIM (do not invent one); Fraud
   fail-open vs fail-closed (do not decide it); partner mTLS + IP allowlist
   not encoded; ledger immutability not enforced; no diagnostic settings;
   no managed identities; no VNet integration or storage/Key Vault network
   rules.

## Rules

- Main module stdlib-only; the visualizer has no build step and no CDN.
- Real clients are the spec: match what azurerm actually sends; read its
  source when unsure (tag v4.81.0). Never call real cloud endpoints.
- Test first; check a test's teeth by injecting the bug; prove it with the
  real client; never claim a step passed that was not run.
- A fix that makes Windows pass and Mac fail is a failure. Keep
  Windows-only fixes Windows-only (paths, cert store, line endings, shell
  quoting).
- After a provider PANIC, wipe the Nimbus data dir and the tfstate
  together.
- Do not edit the IaC's design decisions; fix only what a test proves
  wrong, and record every change.

## When you stop

End with a short report: each step pass or fail, with the exact command,
exit code and first failing line; commits; and what is blocked and why.
Then generate your OWN handoff the same way: a new self-contained file in
`docs/` of the Nimbus repo, with no secrets and no progress you did not
verify. Commit it, push it, and print it in full.
