# Handoff — Key Vault certificates can be backed up and restored

Written 2026-12-13, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, what remains and the
instruction for the next job are all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. Its Key Vault could back up
and restore a key or a secret since 2026-12-09, and not a certificate, because a
certificate is three objects under one name and needed its own design. The job
was to measure what clients send and what they got, show Bryan the plan, and
build it once approved. Bryan approved the plan and asked for the faults found
on the way to be fixed in the same job.

| | Commit |
|---|---|
| Certificate backup and restore, the name guard, the fixes, tests, the CI step | `0981316` |
| Docs | `5a6a955` |

## What was measured first

With az 2.90.0 against the code as it was:

- `az keyvault certificate backup` sends `POST /certificates/{name}/backup` with
  no body, and `certificate restore` sends `POST /certificates/restore` with
  `{"value": "<unpadded base64url>"}`. Both got 405. Key and secret backup
  worked.
- The azurerm provider 4.81.0 has no backup or restore in the schema of any Key
  Vault resource or data source, and sent neither during an apply. Terraform can
  therefore only show that a restored certificate is the one in its state.
- `az keyvault certificate create` over a plain secret's name, and over a plain
  key's, answered `completed` and added a version to the plain object. An
  unversioned read of the secret then returned a certificate bundle, and the
  current version of the key could only sign and verify.
- `nimbus can` said that a Contributor may back up and restore a certificate and
  that a Key Vault Certificates Officer may not. The server did the opposite of
  each.
- az can delete a certificate's key or secret on its own, and the certificate
  then names an object that is not there.

## What it does now

- **A backup holds all three objects**: the certificate, its key and its secret,
  with every version and its identifier, the policy with its issuer name, and
  the tags. The vault's certificate contacts are not in it, because they belong
  to the vault.
- **The blob is sealed** with AES-256-GCM under a secret derived from this
  Nimbus's signing key, as a key's backup is. Another Nimbus cannot restore it,
  and the refusal says so. A backup made before a restart opens after it.
- **A restore puts back all three objects under one lock, or none of them.** The
  identifiers are rebuilt for the vault it is restored into, and the versions are
  kept.
- **A taken name is refused** with 409 `CertificateNameUnavailable`, and the
  message names what holds it: a certificate, a key or a secret, live, or
  deleted and not purged. If both a key and a secret hold it, both are named.
- **A certificate whose key or secret is missing is not backed up.** The answer
  is 409 `Conflict` and names the missing half. A half that is there but lacks a
  version the certificate uses counts as missing.
- **A restore may be 32 MiB.** A certificate with 500 versions, Microsoft's
  limit, makes a blob of 4,445,954 bytes, which is over the old limit of 4 MiB.

Fixed with it, as Bryan asked:

- **A certificate cannot be created over a plain key or secret**, live or
  deleted: 409 `Conflict`, naming it, with nothing changed. A new version of a
  certificate is also refused while its own key or secret is in the recycle bin.
  The create now stores its three objects in one step, so a create that fails
  leaves nothing behind and two first creates of one name both succeed.
- **`nimbus can` answers as the server does** for both actions. They were missing
  from the data plane's own list of actions, and the test that would have shown
  it skipped them by name as not served yet. The skip is gone.
- **A certificate that was read while a create added a version to it was a data
  race.** A new test showed it under `-race`. Readers get a copy now.

The code is in `internal/azure/keyvault`: `certbackup.go` (backup and restore),
`certname.go` (who holds a name, from both sides), `certs.go` and `certstore.go`
(the one-step create), `backup.go` (the blob) and `dataactions.go`.

## What Microsoft says, and what Nimbus chose

Read on 2026-12-13.

| Question | Source |
|---|---|
| All versions, in the backup and in the restore | The REST reference for Backup Certificate and Restore Certificate |
| A name in use fails the restore | The text of `azure-keyvault-certificates` inside az 2.90.0 |
| A deleted object holds its name | Microsoft's soft-delete overview |
| At most 500 past versions; same subscription and geography | Microsoft's Key Vault backup page |
| `Microsoft.KeyVault/vaults/certificates/backup/action` and `restore/action` | Microsoft's permissions reference for security. Both were already in `internal/azure/testdata/iam_checked.json` |

No page states the following, so they are Nimbus's choices, and the code and the
roadmap say so:

- that the key and the secret are in the backup. It is inferred: without them a
  restored certificate cannot be used;
- that a certificate's version identifiers are kept. az's help says it of keys;
- the 409 status and the `CertificateNameUnavailable` code;
- refusing a certificate, created or restored, over a live plain key or secret;
- refusing a backup when a half is missing.

None of this was compared with a real Azure vault.

## How it was proven

**Tests first.** Run against the old code, thirteen new tests of the package and
two of the permission layer failed. `certbackup_test.go` covers the round trip
of two versions read back through eight endpoints, a second vault, a restart, a
name taken in seven ways, a missing half, blobs of the wrong kind, an edited and
a foreign blob, and 500 versions.

**The private key cannot be read from the blob.** A certificate's blob holds it
twice, as the key and inside the secret's PFX, so the test looks for the key's
DER, the same DER in base64, the PFX, and the PFX in base64.
`TestNoResponseEverCarriesPrivateKeyMaterial` cannot see any of these.

**Teeth.** Thirty-four changes were each injected into a copy of the tree,
confirmed to be in the file, and run with `-count=1`. Three were not caught at
first, because the tests accepted a refusal that named the wrong object and one
never gave the source a recovery id. Those tests were made stricter and all
thirty-four are caught; the two about the data race need `-race`.

**Live**, with az 2.90.0 and azurerm 4.81.0 against a scratch server:

- backup, delete, purge, restore: the same three ids, thumbprint, issuer and
  bundle, byte for byte;
- openssl opened the restored PFX, and a signature made by the restored key
  verified against the restored certificate;
- `terraform plan` was empty after the restore, and again after a `--persist`
  restart. A backup made before that restart restored after it;
- refusals over a live certificate, over a plain secret, of a create over a plain
  key and a plain secret, of a backup with the secret deleted, and of a blob from
  another Nimbus;
- with `--enforce-iam`, a Certificates Officer's backup succeeded and a
  Contributor's was refused naming the action;
- the controls: a key and a secret made the same trip.

`gofmt`, `go vet`, `go test ./...`, the 123 browser tests, and `-race` on the two
Azure packages this touches passed before the push.

## CI

Run 49164044035, on `5a6a955` (the docs commit, which contains the fix): all 30
jobs succeeded. The commit that adds this handoff is documentation only; its run
is read after the push and reported to Bryan, because a file cannot name the run
of its own commit.

The job "terraform azure-keyvault (keys, certs, az crypto)" has a new step, "A
certificate survives backup, purge and restore", which is the live trip above
with its refusals and controls.

## What remains

- **A key or a secret is still handed to readers as the stored object**, which a
  write can change meanwhile. This is the fault certificates had. It was read in
  the code; three `-race` runs of twelve concurrent writes and reads did not
  show it, so it is recorded under Key Vault in the Intake section of
  `docs/ROADMAP.md` and not fixed.
- The other Key Vault residuals in Intake were left alone, as the job said: key
  import, issuers other than `Self`, `storage` and `rng`, Notify actions, and
  rotation of secrets and certificates.

The next job is **expired credentials**. `docs/SHORTCOMINGS.md` comes last of
all, and is Bryan's to ask for. `docs/ROADMAP.md` counts 118 Shipped, 32 Known
limits and 1 Intake. Build from Intake only when Bryan asks.

Do not redo this job, the S3 data-loss job
([HANDOFF-PROMPT-S3-DATA-LOSS.md](HANDOFF-PROMPT-S3-DATA-LOSS.md)), the
permissions audit ([HANDOFF-PROMPT-IAM-AUDIT.md](HANDOFF-PROMPT-IAM-AUDIT.md)),
nor anything in the "Do not redo finished items" list of
[HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md).

## Disk

| | Free |
|---|---|
| Before | 11 GiB |
| After | 12 GiB |

The Go, uv and npm caches were emptied at the end, and `docker volume prune -f`
found nothing to remove. Docker's images are the same 11.6 GB and its build cache
the same 8.5 GB as before. This job started no container, and none is left, nor
any volume. Nothing was downloaded but documentation.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and push
only at the end. Fetch first, pull `--ff-only` only if behind; never merge,
never force, never over a dirty tree. Measure before editing, show the plan and
wait for approval. Ask before any download other than documentation. Check the
disk before starting (`df -h /System/Volumes/Data`, `docker system df`); if it
is short, `docker system prune -f` and `docker volume prune -f`, both without
`-a`, and the Go, uv and npm caches and `~/Library/Caches` may go without
asking, and nothing else. The Trash is Bryan's to empty. Still short: stop and
say what is big.

Test first, and break each fix on a small copy of the tree (`internal`, `cmd`,
`go.mod`, `docs`, `README.md`), with the break confirmed and `-count=1`. Prove
it live with the real client, controls included. A new request, role or managed
policy needs a row in its cloud's checked table, read from the provider's page
and not from what Nimbus answers. Remove containers with `-v`, and run
`docker volume prune -f` after the session. Stop only what you started. Run
`go test ./internal/core/` before committing docs, because it guards the counts
at the head of "Later" in the roadmap.

One commit per change, pushed to `main` at the very end. Then read CI on the run
whose `headSha` is the pushed commit, docs-only commits included, with
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`. The reds that are not
failures are in "Reading CI" in `docs/ROADMAP.md`. Write only what was measured,
and never claim a step that was not run.

Messages to Bryan are as short as possible, like a caveman's. The handoff is
not: full sentences, complete, self-contained, with this same instruction and no
secrets, committed, pushed, and printed in full.
