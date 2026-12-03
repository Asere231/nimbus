# Handoff — blob snapshots and a narrow Copy Blob, and what comes after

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

The Blob snapshots intake item, plus a narrow Copy Blob that Bryan approved
in the same job because restoring a snapshot IS a Copy Blob call. Blob
service only. Code: `internal/azure/storage/snapshot.go` and `copy.go`, wired
through `blobops.go`, `blob.go` (listing), `blobtypes.go` (page list),
`persist.go` and `sasauth.go`.

**What was wrong before, measured with az 2.90.0 and azure-storage-blob
12.31.1:** `PUT ?comp=snapshot` was 400 "Unsupported blob operation";
`?snapshot=` was IGNORED, so a snapshot read served the base's bytes and a
snapshot delete deleted the base; `--delete-snapshots only` deleted the
base; and any PUT carrying `x-ms-copy-source` replaced its destination with
ZERO bytes and answered 201 (`az storage blob copy start` from a missing
source: exit 0, destination 2 bytes -> 0).

**Snapshots now:**

- `PUT ?comp=snapshot` -> 201, `x-ms-snapshot` in UTC with seven fractional
  digits (`2026-12-03T22:35:10.3235580Z`), unique per blob (a collision moves
  one 100 ns tick later). A FULL, read-only copy of bytes, properties and
  metadata; request metadata REPLACES the base's; the lease is not copied;
  a lease on the base does not block it unless a wrong lease id is sent
  (412).
- `?snapshot=T` (compared by instant) reads it: Get Blob, HEAD, page list,
  block list. Missing -> 404 `BlobNotFound`; unreadable time -> 400. Any
  write to a snapshot -> 400.
- Delete: one snapshot with `DELETE ?snapshot=T` (no lease needed); the base
  with snapshots and no header -> 409 `SnapshotsPresent`; `include` deletes
  both; `only` deletes the snapshots and KEEPS the base; the header on a
  snapshot delete -> 400; an unknown value -> 400. Overwriting the base keeps
  its snapshots; deleting the container takes them.
- `include=snapshots` lists snapshots oldest to newest, before their base,
  with `<Snapshot>`; without it they are invisible.
- `prevsnapshot` on a page list answers `<PageRange>` for pages changed since
  (bytes compared) and `<ClearRange>` for pages cleared since.
- Persisted with `--persist` as extra manifest entries with a `snapshot`
  field; older manifests load unchanged.

**Copy Blob now:** a PUT with `x-ms-copy-source` and no `x-ms-blob-type`
copies a blob or snapshot from the SAME account and finishes at once: 202,
`x-ms-copy-status: success`, `x-ms-copy-id`, ETag; Get Blob reports
`x-ms-copy-*`, persisted. Request metadata replaces the source's. A copy onto
a leased blob needs the lease id. A missing source -> 404
`CannotVerifyCopySource`, destination untouched. Another account -> 400
`CopyAcrossAccountsNotSupported`; a non-blob host or unreadable URL -> 400
`InvalidHeaderValue`. Shared Key or OAuth authorize a same-account source; a
SAS or anonymous caller must be able to read the source by its own URL (a
source SAS or a public container), else 403 `CannotVerifyCopySource`. Copy
Blob From URL, Put Blob From URL and Put Block / Put Page / Append Block
From URL are refused by name (400 `UnsupportedHeader`).

**Error codes that are Nimbus's own choices**, checked against the
`StorageErrorCode` list in azure-storage-blob 12.31.1
(`azure/storage/blob/_shared/models.py`, 188 codes): a write to a snapshot
(400 `InvalidQueryParameterValue`; Microsoft documents the refusal, the list
has no code for it); `x-ms-delete-snapshots` on a snapshot delete (400
documented, `InvalidHeaderValue` ours); an unreadable snapshot time (400
`InvalidQueryParameterValue`); a missing `prevsnapshot` (`PreviousSnapshotNotFound`
from the list, status 409 ours); the From-URL refusals (400 `UnsupportedHeader`).
`SnapshotsPresent`, `CannotVerifyCopySource` and `CopyAcrossAccountsNotSupported`
are codes from the list; Microsoft's pages do not tie them to these exact
cases. Also recorded in `CLAUDE.md` and the ROADMAP Shipped entry.

**Tests:** `snapshot_test.go` (24 + a collision test) and `copy_test.go` (10)
in `internal/azure/storage`. The old `TestAPrevsnapshotDiffIsRefused`
asserted a refusal of what now works; it became
`TestAnUnreadablePrevsnapshotIsRefused`. Teeth: 23 injected bugs, run one at
a time, each fail a named test -- shared snapshot bytes, `?snapshot=`
ignored, metadata merged, no timestamp bump, `only` deleting the base, no
`SnapshotsPresent`, listing ignoring include, snapshots not persisted, the
diff ignoring bytes or clears, the header on a snapshot delete, the lease
exemption removed, a wrong lease id ignored, an unreadable time ignored, the
SAS classifier missing snapshot; for copy: a missing source truncating, a
restore copying the current blob, the source authorization skipped, the
From-URL refusals removed, cross-account allowed, copy properties not
persisted, copy not dispatched, the copy dropping its bytes. Three needed a
second try (one test had no teeth and was replaced by a deterministic one;
two injections did not compile and were redone).

**Real-client proof (all on the Mac, `--persist` server):**

- az 2.90.0, core only (the `storage-blob-preview` extension removed --
  see below): upload, `blob snapshot` (exit 0), overwrite, `blob list
  --include s` (snapshot 11 bytes + base 6), `blob download --snapshot`
  ("version one"), `blob delete` -> exit 1 `SnapshotsPresent`, `blob copy
  start` from the snapshot URL -> `success`, base reads "version one",
  `blob show` copy status `success`; copy from a missing source -> exit 3
  `CannotVerifyCopySource` with the destination still 11 bytes; `blob
  delete --snapshot` and `--delete-snapshots only` -> exit 0 with the base
  kept; an ordinary upload/download round-trips. After a restart: the
  snapshot still listed and reads its old bytes after the base was
  overwritten, and a plain delete is still `SnapshotsPresent`.
- `test/storage-sdk/check.py` has a new **SNAPSHOTS** section
  (azure-storage-blob 12.31.1): passed on a clean `--persist` server (exit
  0) and again after a restart (exit 0). Against the previous binary
  (`ced6ba9`) it fails at its first step: `HttpResponseError: Unsupported
  blob operation. ErrorCode:InvalidUri` (exit 1).

**Commits:** `d4ad0e9` (snapshots + Copy Blob, with tests), `196a6bc`
(harness), then the docs commit carrying this file.

## CI

Run **47219520418** on `196a6bc`: every one of its 31 jobs **success**,
including `test (macos-latest)` (12 steps), the Windows legs and the Azure
SDK for Python harness job. The docs commit carrying this file runs
separately; read it. The `test (macos-latest)` leg is sometimes `cancelled` with
`steps=0` (runner queue, nothing ran): check a job's step count before
blaming a change, and rerun with `gh run rerun <id> --failed`.

## Found, not fixed (report-only)

- **The `storage-blob-preview` az extension (1.0.0b3) cannot drive
  Nimbus's blob data plane.** Without a key it fails to fetch one ("'method'
  object is not subscriptable") and sends requests with NO credentials
  (Nimbus's anonymous 403 is correct); with `--account-key` it fails before
  sending ("Unable to determine account name for shared key credential") --
  the `.blob.core.` host parsing that also breaks `generate-sas --as-user`.
  Core az works. Recorded under Known limits. Not a Nimbus bug.
- **No blob operation honours `If-Match` / `If-None-Match` /
  `If-Modified-Since` / `If-Unmodified-Since`**, so Snapshot Blob does not
  either. Read from the code, not measured with a client.
- Still open from earlier sessions: Set Container Metadata is not persisted
  (`containerOp`'s `comp == "metadata"` PUT never calls `h.persist`); an ARM
  container update does not reach the data plane's public access level; az
  `--as-user` fails client-side; every Key Vault key bundle says
  `"managed": false`; the Key Vault SDK harness's CHALLENGE check fails
  after a `--persist` restart.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **EKS access entries** (Known limits / Intake): EKS has no access
   entries; every request authorizes as `system:masters`.
2. **A Key Vault name that is not global** (Intake): Nimbus accepted a
   second vault of the same name in another resource group, and the data
   plane keys vaults by name.
3. Left out of this job, refused by name or absent: asynchronous and
   cross-account copy, the From-URL operations, Abort Copy, `sr=bs` SAS,
   soft delete, blob versioning, tags, tiers, premium snapshot limits.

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
  `./bin/nimbus az register --run`, `az config set
  core.instance_discovery=false`, then `az login --service-principal` with
  the lab credentials. Remove the `storage-blob-preview` extension if it is
  installed.
- To run a server without touching `~/.nimbus`, use `--home <scratch>` after
  copying `nimbus-ca.pem` and `nimbus-ca-key.pem` into `<scratch>/certs`, so
  the CA stays the trusted one.
- macOS has no `timeout` command; `/api/events` streams and never ends; zsh
  does not word-split `$var` (use `${=var}` or an array).
- Commit test-first; push `main`; read CI with `gh run list` /
  `gh run view --log-failed` and fix what is red before calling it done.

## When you stop

Write your own handoff the same way: a self-contained
`docs/HANDOFF-PROMPT-<TOPIC>.md` for a zero-context session, saying what
you did (with commits and the CI run id), what remains, and this same
instruction to write its own handoff. No secrets in it. Do not claim
progress you did not verify. Commit and push it, and print it in full.
