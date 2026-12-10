# Handoff — three small gaps: DynamoDB index validation, Azure container leases, Key Vault backup

Written 2026-12-09 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

Three Intake sub-items from the 2026-12-08 measurement report
(`~/workspace/nimbus-triage/intake-measurement-report.md`), sized at
1.25 sessions together and done in one job because each was small on
its own. They share nothing but size — three independent items in three
different services.

| Item | Report § | Size | Commit |
|---|---|---|---|
| 9.1 An index read's `ExclusiveStartKey` without the index's keys | §9 | 0.25 | `a782405` |
| 13.1 Container leases | §13 | 0.5 | `e220bad` |
| 1.4 / 1.5 Key and secret backup | §1 | 0.5 together | `17656e8` |
| Docs | — | — | `42d97ac` |

All three are **done, committed, pushed and verified with real
clients**. Nothing from this job remains.

## State at the end

- Head `42d97ac` on `main`, pushed to `origin`. Tree clean.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passes,
  `go test -race ./...` passes, `node --test 'test/ui/*.test.js'`
  122 pass / 0 fail.
- CI read on the pushed SHA — see **CI** below.

## What was built, and the measurement behind each

### 1. An index read's `ExclusiveStartKey` must carry the index's keys

Measured with aws-cli 1.40.33 before the guard: a table `t` (pk HASH)
with a global index `gsi` (gpk HASH), one item, then a Query with
`IndexName: gsi` and `ExclusiveStartKey: {"pk":{"S":"a"}}` — the
table's key alone — answered **200 with `Count: 0` and
`ScannedCount: 1`**, resuming past the only item on a token no index
page could have produced, and refusing nothing.

`writeItemPage` took the index it was handed (`ix *dynamoIndex`) and
never consulted it for the start key; `itemKey(t, start)` reads
`t.KeySchema` alone.

**This is strictness, not correctness.** The resume compares the TABLE
key, which an index key always contains, so nothing ever paged wrongly.
What was missing is the refusal.

The compatibility fact that makes the guard safe, and it is not a
coincidence: an index page's `LastEvaluatedKey` already carries the
index's keys beside the table's, and the guard checks `ix.keyNames()`
— *the same function that builds that key* — so the two cannot drift.
`pageThrough` in the existing tests feeds every `LastEvaluatedKey`
straight back as an `ExclusiveStartKey`, so those tests are themselves
the compatibility check.

The refusal is a `ValidationException` with a 400 (DynamoDB's only
validation code; every DynamoDB error is 400). The **message text is
Nimbus's wording and says so** — `(Nimbus's wording)`, the idiom
already in `dynamodb_index.go` — because the measurement report records
AWS's behaviour here as reported rather than verified.

Verified live: the probe now answers
`ValidationException ... a read of index gsi needs the index's key
attributes in ExclusiveStartKey, and these are missing: gpk (Nimbus's
wording)`, and a real `LastEvaluatedKey` still pages.

Files: `internal/aws/dynamodb_item.go`,
`internal/aws/dynamodb_paging_test.go`.

### 2. A container can be leased

Measured with az 2.90.0 before this: `az storage container lease
acquire` answered `Unsupported container operation.
ErrorCode:InvalidUri`, while `az storage blob lease acquire` on a blob
**in that same container** returned a lease id. That control is what
proves the refusal was the container path and not the signature or the
endpoint, and the same pair afterwards proves the generalisation left
the blob path alone.

The five actions have **one implementation, not two copies**. The blob
lease's mechanism is type-agnostic — `Lease`, `expired`, `held`,
`leaseStatus`, `leaseState`, `setLeaseHeaders`, `newLeaseID` and
`loadedLease` all take a `*Lease` — so `leaseOp`, `requireLease`,
`checkLeaseForWrite` and `writeLeaseResponse` now take a `leased`
interface carrying only what differs: where the lease lives, how it is
saved, the ETag and Last-Modified to echo, and which code a refused
WRITE uses. Two adapters (`blobLease`, `containerLeased`) are in
`lease.go`.

`LeaseIdMismatchWithContainerOperation` is the container's write code,
from azure-storage-blob 12.31.1's `StorageErrorCode` enum, which
carries the container counterpart of every blob lease code. The
lease-OPERATION refusals (`LeaseAlreadyPresent`,
`LeaseNotPresentWithLeaseOperation`,
`LeaseIdMismatchWithLeaseOperation`) are shared, because they are
about the operation rather than the thing leased.

Three things beyond the five actions:

- The write guard covers **Delete Container, Set Container Metadata
  and Set Container ACL** — the three Azure documents as honouring a
  container lease — and deliberately **not** the reads (which include
  List Blobs, what a client is most likely to be doing while somebody
  holds the lock) **nor the blobs inside**, because Azure leases a
  container and its blobs separately and a container lock that froze
  every blob would be far more than the client asked for.
- Get Container Properties had `x-ms-lease-status: unlocked` and
  `x-ms-lease-state: available` **hard-coded**, true only while a
  container could not be leased. They are derived now. This was the one
  existing response the feature had to change.
- The lease is **persisted and comes back on probation**
  (`loadedLease`, capped at `LeaseProbation` = 60s), for the reason a
  blob's is: with `--persist` the container outlives the process, so a
  live holder is still renewing a lock the store would otherwise have
  forgotten, and a refused renew stops a Functions host firing for ever
  while everything reads back clean.

The blob lease's "a write by the holder keeps the lease" trap is
**milder** here: a container's writes mutate it in place rather than
building a fresh object, so there is no `PutBlob`-style carry to
forget. Tested anyway.

Verified with az: acquire returns an id, delete without it is
`LeaseIdMissing`, renew then delete with it succeeds; and the blob path
is unchanged — a blob lease still refuses a write without its id, and a
blob uploads normally inside a leased container.

Files: `internal/azure/storage/lease.go`, `blob.go`, `blobdata.go`,
`persist.go`, `blobops.go`, `snapshot.go`,
`containerlease_test.go` (new).

### 3. A key and a secret can be backed up and restored

Both backups were 501. **Restore was worse than unimplemented**:
`POST /keys/restore` and `POST /secrets/restore` answered **405
MethodNotAllowed** with no route, and `DataActionFor` classified
`POST /keys/restore` as **`keys/create`** — there was no restore case
in the keys branch at all, where secrets had one, so a role that could
create keys could restore one. That is a latent authorization gap
activated by the feature that made the path reachable, a shape
`CLAUDE.md` already records twice.

**The wire shape came from the SDK, not the docs.** azure-keyvault
inside az 2.90.0 declares `BackupSecretResult.value` and
`SecretRestoreParameters.secret_bundle_backup` with the wire key
`value` and `"type": "base64"`, and `_serialization.py`'s
`serialize_base64` is
`b64encode(...).strip("=").replace("+","-").replace("/","_")` —
**base64url without padding**, Go's `RawURLEncoding`. Its deserializer
re-pads, so padding is tolerated inbound and unpadded is what a client
sends.

**The semantics came from `az keyvault key restore --help`**, an
oracle sitting on disk: backup covers "all versions"; the key is
"restored in its entirety with the same key name" and "Individual
versions of a key cannot be restored"; "Restore will restore all
versions and preserve version identifiers"; "If the key name is not
available in the target Key Vault, the RESTORE operation will be
rejected"; "the final key identifier will change if the key is
restored to a different Vault"; "The target Vault must be owned by the
same Microsoft Azure Subscription as the source." A soft-DELETED name
counts as taken, because it can be recovered.

**The blob IS the persistence form** — `persistedKey` or
`persistedSecret`, which already carry every version with its
identifier and a key's PKCS#8 — so "all versions, identifiers
preserved" falls out of reusing what `--persist` writes rather than
being implemented twice. That is why 1.4 and 1.5 were one job and the
second type was a copy.

Which means the plaintext holds the private key, so it is **sealed
with AES-256-GCM** under a secret from the new
`core.SigningKey.Derive(label)` = `SHA-256(SignRS256(label))`. It must
involve the private half because **JWKS serves `RSAPublicKey()`**, so a
derivation from the public key would be computable by anybody who
fetched the key set. RSA PKCS#1 v1.5 is deterministic, so signing a
fixed label is a PRF nobody without the key can evaluate. Stable
across restarts even without `--persist`, because the key lives in
`--home`; with no signing key at all — a real configuration, per
`TestWithNoSigningKeyTheRegistryRunsOpen` — `NewHandler` leaves a
per-process random secret, which is the right lifetime because the
vault does not survive a restart either.

**So a backup from one Nimbus cannot be restored into another, and
that is not a convenience choice.** Sealing is required to keep "the
private half never leaves", there is no secret shared between two
installs to seal with, and the only per-install secret is the signing
key — non-portability falls out of the only correct design, and it
reproduces Azure's own subscription boundary. Sealing with a constant
would make blobs portable and is deliberately not done: both less
faithful and weaker. The refusal says so in those terms, and it cannot
distinguish "another Nimbus" from "edited since" (both fail the GCM
tag), so it names both.

Verified with az 2.90.0 end to end:

1. `az keyvault key sign` before the backup
2. `az keyvault key backup` writes the sealed blob (magic `NIMBUSKV1`)
3. delete + purge
4. `az keyvault key restore`
5. **the pre-backup signature verifies against the restored key
   (`isValid: true`)** — the proof the private half round-tripped
6. a tampered blob is refused naming the install boundary

`az keyvault secret backup`/`restore` likewise, and the conflict
refusal reads through az verbatim.

Files: `internal/core/signingkey.go` (`Derive`),
`internal/core/signingkey_test.go`, `internal/azure/keyvault/backup.go`
(new), `backup_test.go` (new), `keys.go`, `secrets.go`,
`keystore.go`, `store.go`, `dataactions.go`, `keys_test.go`,
`internal/azure/server.go`.

## Fourteen injections, and the five that first reported no teeth

Fourteen distinct injections across the three phases (4 / 5 / 5). Five
of them reported a clean pass at first, and each was **diagnosed rather
than papered over** — which is the discipline `CLAUDE.md` asks for,
because the tempting response each time is to weaken a test to match a
bug that is not there.

**Two were never in effect, and that is the trap to check for first.**
One did not compile — the first attempt at removing the backup seal
produced a Go build error, and `go test` reported `[build failed]`
rather than an assertion failure. One did not match its own pattern:
the `sed`/`python` replacement for the container's mismatch code found
nothing, because `gofmt` had re-aligned the line. **Both were caught by
`grep`-ing for the injected text before running the test**, which is
the only reliable guard; redone properly, both bit.

**Two were missing test cases, not weak tests.**

1. *Asking for the index's own keys alone, dropping the table's.* Both
   readings refuse the same requests with a 400, because `itemKey`
   requires the table's keys too — so only the MESSAGE separates them,
   and the weaker one reads "One of the required keys was not given a
   value: pk", naming a table attribute without saying an index read
   wanted it. A case about the message was added; it now bites.
2. *`backupDoc.Kind` was decorative.* Removing its check broke nothing,
   correctly: `sealBackup` only ever fills one of `Key` and `Secret`,
   so the nil checks beside it already separated a key blob from a
   secret blob. The claim that the *authenticated* kind governs needs a
   blob where kind and payload DISAGREE, which only an in-package test
   can seal. With that case it bites. **An injection that breaks no
   test is sometimes a missing case only the implementer can construct
   — neither dead code nor a weak test.**

**One was genuinely untested code, and it was deleted.** A `plural()`
helper choosing "is" or "are" survived being made to always say "are",
rightly, since a test asserting that would be a test about English. The
message is phrased to read either way and the helper is gone.

And one injection found a defect **in a test of my own**: the backup
blob's DER assertion missed the key entirely, because the blob is JSON
and `encoding/json` marshals a `[]byte` as **base64**, so an unsealed
blob contains no raw PKCS#8 DER anywhere. It caught only the secret's
value, which happens to be a plain string. It checks both encodings
now, and catches the key.

That DER assertion exists at all because
**`TestNoResponseEverCarriesPrivateKeyMaterial` structurally cannot
catch an unsealed backup**: it searches for the JWK member NAMES (`d`,
`p`, `q`, …) at any depth, and a backup's body is
`{"value": "<base64>"}` with no members. Demonstrated by injection —
with the seal removed, that test is **green** and the new one fails.
The backup path is in its probe list anyway, with a comment saying what
it cannot assert.

## Docs

- **ROADMAP**: container lease moved Intake → Shipped; a Shipped entry
  for key and secret backup; the DynamoDB Intake bullet now reads
  "nothing outstanding". Head counts 77 → **79 Shipped**, 2 → **1
  Intake**, Known limits unchanged at **33**. Buildable total now about
  **14.0 – 26.0 sessions across the 38 sub-items that remain**.
- **Five expired claims corrected**, each inside a Shipped entry: the
  index entry's "still left out"; the Key Vault residual-gaps list; the
  managed-key entry's "key import and key backup are refused by name,
  so imported and restored certificate keys do not arise" (a restored
  one does arise now); the container lease entry's "No client measured
  here leases a container"; and the Intake head count.
- **CHANGELOG**: a block under `## Unreleased`.
- **CLAUDE.md**: thirteen protocol facts.
- `go test ./internal/core/` passes, so the documentation guards agree.

Historical `docs/HANDOFF-PROMPT-*.md` files that mention the container
lease or backup as unbuilt were **left alone**: they are dated records
of the sessions that wrote them, which `CLAUDE.md` says not to
"correct".

## One thing found and NOT fixed, deliberately

`az keyvault key create` without `--ops` sends no `key_ops`, and Nimbus
stores none — so the SDK then refuses `sign`/`verify` **client-side**
("This key does not allow the KeyOperation.verify operation"). Real
Azure assigns defaults when none are specified.

**This is pre-existing and outside the three items**, and the control
proves it: a key created the same way and *never backed up* behaves
identically. Restore preserves `key_ops` correctly (`sign verify`
before and after, measured). Reported rather than fixed, per the job's
own rule that a runtime fix outside scope needs its own plan.

## Notes for whoever is next

- An `az` cloud named `nimbus` is already registered on this machine
  and active, pointing at the default port 4701. That is why
  `az keyvault` worked with no config change: run the probe server on
  the default ports. `az cloud register` is not idempotent, so do not
  re-register.
- `az config set core.instance_discovery=false` is set (a documented
  Nimbus prerequisite — MSAL otherwise validates an unknown authority
  against the real `login.microsoftonline.com`).
- `nimbus env azure --storage-account` reads ARM on the **default**
  port with no flag to change it, so on a non-default port get the
  account key from ARM `listKeys` directly.
- The container lease leaves out `LeaseIsBreakingAndCannotBeAcquired`
  and the other finer lease-state refusals, which the blob lease does
  not model either.
- Certificate backup is not built. A certificate is three objects
  under one name, so it is its own design rather than a copy.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list`
shows several and the `headSha` is what identifies the right one.

> **Run `48436498290` on `42d97ac`: completed / success, 30 of 30
> jobs, no non-success job at all** — not even the two documented
> flakes below.

Two known non-failures to recognise before blaming a change:
`test (macos-latest)` is sometimes `cancelled` with **`steps=0`**,
meaning the hosted runner was never allocated and no step ran (check
the step count first); and `terraform azure-functions` has a timer race
where the step's grep can run before the host flushes its log — a rerun
is the first fix, not a code change. `TestAnAppsFQDNSurvivesARestart`
and `TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed**, so a
new failure in either is a finding, not a flake.

While reading this run I also checked the run on `d0e5553`, the
previous job's handoff commit, which that session pushed without
re-reading CI: it shows `failure`, and the single non-success job is
`test (macos-latest)` with **`steps=0`** — the unallocated runner, so
29 of 30 passed and that job's conclusion survives. Worth repeating as
a habit: **read CI on the commit you pushed, including a docs-only
one.**

## This same instruction, for the next handoff

Write a handoff to `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push
it, and print it in full. Self-contained, assuming zero context: what
was done, what remains, and this same instruction. No secrets. Do not
invent progress you did not verify.
