# Handoff — Key Vault leftovers

Written 2026-12-15 on the Mac, against `main` at `15f0955`. Assumes zero
context: everything needed to pick this up is below.

## What this was

The second of five Azure residual jobs Bryan is clearing while studying
for AZ-104 (tables — done, Key Vault leftovers, web sites, blob
leftovers, SAS leftovers). Only the second was in scope.

Five Key Vault residuals stood in Intake: key **import**, `storage` and
`rng`, non-`Self` certificate **issuers**, rotation **Notify** actions,
and rotation of **secrets and certificates**. The job was to measure each
first, build what measured small, and record the rest with its
measurement.

## Done

Three commits, pushed to `main`:

- `24802c8` — Import a key, and keep certificate issuer records
- `15fde6b` — Renew a certificate on its own policy
- `15f0955` — Docs: the Key Vault leftovers

### What the measurement found, before anything was edited

Every residual was already refused by name — so the question was never
"does it fail", it was "what would it take". Two of the refusals' stated
reasons did not survive being checked.

| Residual | Client | Today, before | Outcome |
|---|---|---|---|
| Key import | `az keyvault key import --pem-file` | 501 | **built** |
| Issuer record | `az keyvault certificate issuer *`, `azurerm_key_vault_certificate_issuer` | 405, and `issuer list` reported a missing *certificate* named `issuers`; TF apply failed | **built** |
| Certificate AutoRenew | `azurerm_key_vault_certificate` `lifetime_action` | applied, planned clean, round-tripped, never fired | **built** |
| `storage` | **az command group gone**; `azurerm_key_vault_managed_storage_account` fails the apply on the 501 | 501 | **Known limit** |
| `rng` | **`az keyvault key random-bytes` does not exist** | 501 | **Known limit** |
| Secret rotation | — | nothing to refuse | **Known limit** |
| `Notify` / `EmailContacts` delivery | azurerm sends them | stored, inert | **Intake** |

**The import refusal's reason was wrong.** It said importing meant
parsing PEM and PKCS#12, "and the latter is not comfortably stdlib-only".
Reading one file settled it: azure-cli 2.90.0's
`command_modules/keyvault/custom.py` `import_key` calls
`load_pem_private_key` **itself** and then `_private_rsa_key_to_jwk` or
`_private_ec_key_to_jwk`, so what reaches the vault is a plain JWK of
base64url big-endian integers — RSA `n,e,d,p,q,dp,dq,qi`, EC
`crv,x,y,d`. Nimbus never sees a PEM. This is the same shape as
"Microsoft publishes no Functions host image": a claim that survived
several milestones because nobody tried the thing.

**The issuer path fell through to the certificate handler**, so a request
about issuers was answered about a certificate named `issuers` — an error
pointing nowhere near the problem. And an issuer RECORD needs no network
at all: the CA is reached only when a certificate is issued through it.

### Sourced from Microsoft, read 2026-12-15

- **Import Key**: `PUT {vault}/keys/{key-name}`, body `key` required
  (plus optional `Hsm`, `attributes`, `release_policy`, `tags`), success
  **200**. No error code or status is stated for an unsupported key type,
  so every refusal is Nimbus's choice. Permission
  `Microsoft.KeyVault/vaults/keys/import/action`, a **DataAction** —
  which `DataActions()` had returned for that path since before it was
  served, so the authorization was ready and only the handler refused.
- **Set Certificate Issuer**: `PUT {vault}/certificates/issuers/{name}`,
  `provider` required, success **200**. No list of provider values is
  given, so none is enforced. Permissions
  `Microsoft.KeyVault/vaults/certificatecas/{write,read,delete}`, all
  DataActions, with their verbatim descriptions ("Write Certificate
  Issuer" and so on). **The page names no list action**, so the
  collection read is served on `certificatecas/read` — Nimbus's choice,
  recorded, because refusing a list would break `az keyvault certificate
  issuer list` and azurerm's own refresh.
- **Get Random Bytes**: `POST {vault}/rng`, `count` 1–128, described as
  getting bytes "from a managed HSM" with a `managedhsm.azure.net`
  sample. An explicit "Managed HSM only" sentence is **not stated**, and
  the Microsoft.KeyVault permissions table has **no row for it at all**.
- **Secret rotation**: Azure's own tutorial uses "a function that's
  triggered by an Azure Event Grid notification" — Key Vault publishes a
  "near expiry" event thirty days out and somebody else's code writes the
  new version. `azure-keyvault-secrets` in az 2.90.0 mentions rotation
  nowhere.
- **Managed storage accounts are deprecated by Microsoft**, in its own
  words on the Key Vault What's New page: "Managed storage account keys
  (deprecated) … This feature is now deprecated; use Microsoft Entra ID
  authorization for Azure Storage instead". No retirement date is given.

### What was built

**Key import** (`internal/azure/keyvault/keyimport.go`). RSA and EC
rebuilt from the JWK, stored as any other key version, never returned.
Refused by name: BYOK (`key_hsm`), symmetric (`k`), `RSA-HSM`, `EC-HSM`,
`oct`, `oct-HSM`, `P-256K`/`SECP256K1`, and an RSA size the create path
would not make. The type and curve checks reuse `normaliseKeyType` and
`curveFor`, so import and create cannot drift about which types exist.
`dp`, `dq` and `qi` are **derived** with `Precompute` rather than
trusted, and an EC public point is **computed from `d`** rather than read
from `x` and `y`: a client whose values disagreed with its own key would
otherwise have the vault publish one public key and sign with another,
which nothing can detect until a signature fails somewhere else.
`rsa.Validate` refuses an inconsistent key at the import instead of at
the first signature.

**Certificate issuer records** (`certissuer.go`). PUT, PATCH, GET, DELETE
and LIST on `/certificates/issuers`, routed **before** certificates so
the fall-through cannot come back. The CA password is write-only in every
response and persisted beside the keys, which already carry a private
half. A missing issuer is its own `IssuerNotFound`. An empty list is an
empty list, never a 404. **Storing an issuer does not make it able to
issue** — pinned by a test, because a client that could store one and
then have certificates silently self-signed under its name would be told
its corporate CA had signed something it never saw.

**Certificate auto-renewal** (`certrenew.go`). `AutoRenew` issues a new
version of all three objects — certificate, key and secret — signed Self
with a fresh key for the same subject and SANs, carrying the same policy
so the next renewal is still scheduled. Triggered on `daysBeforeExpiry`
or `lifetimePercentage`, swept every second beside the key rotation
sweep. `addCertVersionLocked` is extracted from `AddCertificate` so a
renewal adds its version exactly as a create does.

### The runaway, which only the live run found

`daysBeforeExpiry: 400` on a twelve-month certificate took it from 1
version to **6 in four seconds** with az 2.90.0 — every renewal also
expires in twelve months and is therefore also due the moment it is
issued, so the sweep generated an RSA key per tick without bound. The
self-triggering shape a Lambda reading the table it writes to already has
in this project.

Such a policy is **refused at create**, naming both numbers ("cannot
renew 400 days before expiry on a certificate valid for 12 months (360
days)"), and the sweep also declines a due instant at or before the
certificate was issued, for one stored before that check existed, which
no create can revisit. Microsoft gives no bound for either trigger
against the validity period, so both the refusal and its 400 are Nimbus's
choices; they err toward refusing, because accepting it is destructive
where refusing something Azure may permit is not.

A second finding came out of the same place: **`selfSign` now takes the
instant as a parameter.** Reading the clock itself issued a renewal
expiring exactly when the old certificate did, so the trigger stayed met
and the sweep renewed on every pass. In production the two instants
agree, which is why nothing had shown it; a test renewing at a chosen
instant and asserting the new expiry had moved is what did.

### Decisions, and whose they are

- The three builds and the four Known limits were Bryan's call on a plan
  that sized each against its measurement.
- **Issuer `list` is served on `certificatecas/read`**, stated as
  Nimbus's choice because the page names no list action.
- **`storage` is a Known limit, not a queued job**: Microsoft deprecated
  the feature and az dropped the command group, and a stored record that
  never regenerates a key would be the "accepted and inert" state this
  project keeps finding.
- **An RSA size the create path would not make is refused on import
  too**, erring toward refusing: accepting a 1024-bit key here when Azure
  may not would be works-locally-fails-in-production.
- The reader-copy fault for keys and secrets (a reader is handed the
  stored object, which a write can change meanwhile) was left untouched
  as its own Intake entry.

### Teeth-checks

**22 injections, each verified in effect before its run** (the script
asserts the pattern matched once, rewrites, re-reads to confirm the old
text is gone, prints `injected=True`, and treats `build failed` as
proving nothing). Run with `-count=1` on a small copy of the tree
(`internal`, `cmd`, `go.mod`, `docs`, `README.md` — copying `examples/`
fills the disk). **21 bite. The 22nd found dead code.**

Four reported nothing on the first pass, and each was investigated rather
than dismissed — which is the part worth reading:

1. **The missing-field check** broke no test, because `rsa.Validate`
   refuses the same bodies with a different reason and the test only
   asked whether the message mentioned `d` — which "not self-consistent
   (`d`, `p` and `q` …)" also does. The test now asserts that a missing
   field is blamed on the **field** and explicitly **not** on
   consistency, and the injection bites.
2. **Trusting `x` and `y`** broke no test, because no test sent a wrong
   point. A case now puts another key's `x` and `y` beside this key's
   `d`, and it bites. *A guard against a wrong value needs a test that
   sends a wrong value.*
3. **The soft-deleted check in the sweep** broke no test because it is
   **unreachable**: `DeleteCertificate` removes the certificate from
   `v.Certs`, so the loop never sees one. The guard was **deleted** and
   the reasoning put in its place, as this project did for the `az`
   CA-bundle newline and the traffic-split zero-share guard. The test
   stays — "a deleted certificate is not renewed" is a true statement
   about behaviour whether a map or a branch guarantees it.
4. **The `onlyIfLatest` guard** broke no test, because the sweep's second
   pass legitimately finds nothing due. A timing test cannot reach it, so
   the invariant is asserted **directly**: a renewal conditional on a
   version that is no longer current must do nothing and say so.

### Live proof

Against a real `--persist` server, az 2.90.0 and azurerm 4.81.0:

- **Import.** `az keyvault key import --pem-file` returned a kid for RSA
  and `EC` for an EC key. The decisive check: `az keyvault key sign -a
  RS256`, then **`openssl dgst -sha256 -verify` against the public half
  of the PEM that was imported** — `Verified OK`. A third-party tool, not
  the response, says the vault holds that key.
- **Issuers, with az.** create → `DigiCert`, list → `DigiCert`, show →
  `acct1`, the password does not appear in any response, a stored issuer
  still cannot issue ("network call to a public CA"), delete returns the
  record, and the list is then empty.
- **Issuers and AutoRenew, with Terraform.** Both resources applied —
  `azurerm_key_vault_certificate_issuer` failed the apply that morning —
  plan clean, and clean again after a `--persist` restart, with the
  imported key, the issuer's account id and the certificate's AutoRenew
  action all surviving. Destroy clean.
- **The runaway refusal**, verbatim, naming both numbers.
- **A valid policy** (`daysBeforeExpiry: 30`) applies, stays at one
  version after five seconds, and round-trips as `30`. `EmailContacts`
  is accepted and inert.
- **Controls unchanged:** a plain key create, a secret set, key backup →
  delete → purge → restore, a certificate backup (7211 bytes), a plain
  certificate create, and the key list still hiding a certificate's
  managed key.

**A renewal itself is proven at a chosen instant by its tests and not by
a live client, and that is forced rather than a gap.** No certificate a
live client can create is due the moment it is made: every satisfiable
trigger is inside the validity period by the time the certificate exists,
and an unsatisfiable one is now refused. There is no clock seam to drive
the ticker through, so a live run would have to wait out a real day. The
same reasoning makes the sweeps' **wiring** a source guard on
`rotateKeys` — the `saveEKSCluster` precedent, where no deterministic
test could reach the window either. Neither sweep had a wiring test
before this job.

### Checks

`gofmt -l .` clean, `go vet ./...` clean, `go test ./... -count=1` all
packages ok, `go test -race ./internal/azure/... -count=1` ok (azure
32.2s, keyvault 14.8s, deployments, storage), `node --test
'test/ui/*.test.js'` 123 pass / 0 fail, `go test ./internal/core/` ok
(the head counts) — run before committing the docs, as the project
requires.

Roadmap head counts: **121 Shipped** (was 120), **38 Known limits** (was
34), **1 Intake**.

### Disk

Free space on `/System/Volumes/Data`: **10Gi before, 10Gi after** (228Gi
total, 95% used throughout). Nothing needed deleting: the tree copies
were 10M each, no images were pulled and no containers were started —
this job touches no engine. `docker system df` showed 16 images /
11.63GB and 0 containers / 0 volumes at the start and the same at the
end. Emptying Trash is Bryan's.

## What remains

**Three more Azure residual jobs**, each its own job and none started
here: web sites, blob leftovers, SAS leftovers.

**Then the shortcomings page**, `docs/SHORTCOMINGS.md` — last of all.

From this job specifically:

- **Under Intake:** `Notify` (keys) and `EmailContacts` (certificates)
  **delivery**. Both are stored, round-trip and never fire. Each raises
  an Event Grid event in Azure; Nimbus stores Event Grid topics and
  delivers nothing, so both need a delivery mechanism that does not exist
  here — and it is the same mechanism Azure's own secret rotation uses,
  which is why that is a Known limit rather than an item. Also still
  there: a key or a secret is handed to readers as the stored object,
  which a write can change meanwhile (certificates had the same fault
  until 2026-12-13); read in the code, and three `-race` runs of twelve
  concurrent writes and reads did not show it.
- **Under Known limits**, with their measurements: vault-managed storage
  accounts, `POST /rng`, secret rotation, and issuing a certificate
  through a non-Self issuer.

## CI

**Run 49610067380 on `15f0955` is GREEN: all 30 jobs success**, read on
the pushed commit. The jobs that exercise what changed all passed —
`terraform azure-keyvault (keys, certs, az crypto)` with `steps=14`, the
`Key Vault SDK for Python harness`, `terraform azure-app (ACR + Key Vault
+ AKS)`, and `test (macos-latest)` with `steps=13`, so it really ran
rather than being the `steps=0` no-runner cancel.

**Read the run on the commit you pushed** — `gh run list` shows several;
check the `headSha`.

Known non-failures are in `docs/ROADMAP.md` § `Reading CI`: `test
(macos-latest)` sometimes `cancelled` with **`steps=0`** (no runner
allocated); the closed-pipe chain, after which a new red from a pipe is a
new shape to measure; the Windows `waitSettled` failure seen once on
2026-12-11, recorded unmeasured — a recurrence is a finding to measure,
not a flake to rerun past; and Docker Hub auth outages (`failed to fetch
oauth token ... 504`), which fail image pulls before Nimbus runs — rerun
only the failed jobs. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed** — a new
failure in either is a finding to investigate, not a flake to rerun.

## For whoever picks this up

Read `CLAUDE.md` first — the ground rules and every protocol fact so far,
including the seven this job added. Follow it exactly, especially: write
only what was measured, and never claim a step passed that was not run.
Then `docs/IAM.md` and `docs/ROADMAP.md` for the head counts and the
Intake residual list.

Work on the **Mac**, not on Windows: the Mac is where Nimbus is
developed, where this work was done and where CI runs from. Windows is
for verifying a finished change afterwards.

Measure before designing, and **check a refusal's stated reason against
the client it names** — two of the three things built here were refused
for reasons that were simply false, and one file settled each. Present
findings and the plan and wait for approval before editing. Test-first,
and check the first failure is an *assertion* rather than a build error.
Teeth-check every test with `-count=1` on a small copy of the tree, and
**verify each injection is in effect before running**; when one bites
nothing, find out which of the three it is — a weak test, dead code, or
an invariant no timing can reach — rather than assuming the first. Prove
each finding live with the real client, and say plainly where a live
proof is impossible and why. Remove containers with `-v` and run `docker
volume prune -f` after. Check disk before starting (`df -h
/System/Volumes/Data`, `docker system df`) and report free space before
and after. Push only at the very end, then read CI **on the commit you
pushed**, including a docs-only one. Write a handoff, commit and push it,
and print it in full. No secrets. Do not invent progress you did not
verify.
