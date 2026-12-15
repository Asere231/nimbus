# Handoff — blob storage leftovers

Written 2026-12-15 on the Mac, against `main` at `16d947c` plus the two commits below. Assumes zero
context: everything needed to pick this up is below.

## What this was

The fourth of five Azure residual jobs Bryan is clearing while studying
for AZ-104 (tables — done, Key Vault leftovers — done, web sites — done,
blob leftovers, SAS leftovers). Only the fourth was in scope; SAS
leftovers is the next job, and `docs/SHORTCOMINGS.md` is last of all.

One sub-bullet stood in `docs/ROADMAP.md`'s Intake under **Blob
storage**, naming six things:

- page-blob tiers and sequence-number conditions;
- of snapshots: soft delete, versioning, tags, tiers and `If-*`
  conditions on Snapshot Blob;
- of Copy Blob: asynchronous and cross-account copy, and every From-URL
  operation.

The job was to measure each first, sweep the family (every blob
operation's conditions, tiers on every blob type, every copy shape),
check each refusal's stated reason against the client it names, build
what measured small and record the rest with its measurement.

Bryan approved: *"Build the small ones + tiers + tags, refuse
x-ms-if-tags, split the predicate."*

## Done

Two commits, pushed to `main`:

- `dbb91cc` — Blob tags, tiers, and three families of ignored condition
- `16d947c` — Docs: blob tags, tiers and the ignored conditions

CI on `16d947c`: run `49672233907`, see **CI** below.

### What the measurement found, before anything was edited

Measured on 2026-12-15 with **azure-storage-blob 12.31.1** against a
scratch `--persist` server, not with `az` — see the az note below.

| Residual | Today, before | Outcome |
|---|---|---|
| Set Blob Tier | 400 `InvalidUri` "Unsupported blob operation"; `blob_tier` `None`; the listing claimed `Hot` for every blob | **built** |
| Set Blob Tags | 400 `InvalidUri`, same code | **built** |
| Get Blob Tags | **crashed the SDK** with `DeserializationError` | **built** |
| Snapshot Blob `If-*` | **IGNORED** — a wrong ETag with `IfNotModified` still snapshotted | **built** |
| Page sequence-number conditions | **IGNORED** — `if_sequence_number_lt=0` wrote the page on a blob whose number was 0 | **built** |
| Set Sequence Number | accepted and **inert** — answered OK, read back `None` | **built** |
| Copy `x-ms-source-if-*` | **IGNORED** — a wrong source ETag still copied | **built** |
| `x-ms-if-tags` | **IGNORED** on reads, writes and deletes | **refused by name** |
| Find Blobs by Tags | 400 `InvalidUri` | **split out, 0.5 sessions** |
| Snapshot soft delete, versioning | absent | **Known limit** |
| Cross-account copy | 400 `CopyAcrossAccountsNotSupported`, naming both accounts | **already honest** |
| From-URL operations | 400 `UnsupportedHeader`, named individually | **already honest** |
| Asynchronous copy | a same-account copy finishes at once, `x-ms-copy-status: success` | **already honest, divergence stated** |

The division that mattered is **ignored versus refused**. Three families
of conditional header were silently ignored — the client said "only if"
and Nimbus did it regardless, with nothing failing — and that is strictly
worse than the two operations that were refused, however misleading their
`InvalidUri` code was.

### Two faults no residual named, found by sweeping the family

1. **List Blobs reported `AccessTier: "Hot"`, `LeaseStatus: "unlocked"`
   and `LeaseState: "available"` as CONSTANTS**, so two reads of one blob
   disagreed: `az storage blob show` said a leased blob was
   `locked`/`leased` while the listing beside it said
   `unlocked`/`available`. **List Containers had the same two lease
   constants.** The identical fault had already been fixed once, in Get
   Container Properties, when container leases arrived — the listings were
   missed because nothing read them. Both read the real values now and
   report `LeaseDuration`, which neither sent at all.
2. **`x-ms-blob-content-length` on a block blob was ignored**, where
   Microsoft's Set Blob Properties page states "Setting this property for
   a block blob or an append blob returns status code 400 (Bad Request)".

### What was built

In `internal/azure/storage`, two new files and eight changed:

- **`tags.go`** (new) — the `<Tags>` document, the documented limits,
  `GET`/`PUT ?comp=tags`, Copy Blob's query-string-encoded `x-ms-tags`,
  and `refuseIfTags`.
- **`tier.go`** (new) — `PUT ?comp=tier`, the five block-blob tiers, and
  `Container.setTier`.
- **`conditions.go`** — gained `sourceConditionsHold` (the four
  `x-ms-source-if-*`) and `sequenceConditionsHold` (`le`, `lt`, `eq`).
- **`blobops.go`** — routes `comp=tags` and `comp=tier`, refuses
  `x-ms-if-tags` before anything else, reports the sequence number, the
  tier and `x-ms-tag-count` on every read, and applies Set Sequence
  Number on `comp=properties`.
- **`blobtypes.go`** — `setSequenceNumber`, the sequence conditions on a
  page write, and the 400 for `x-ms-blob-content-length` on a block blob.
- **`snapshot.go`** — a snapshot may be TIERED (the one exception to "a
  snapshot is read-only"), its tags are readable, and `cloneBlob` copies
  them.
- **`copy.go`** — the source conditions, and the destination no longer
  inherits the source's tags or tier.
- **`blob.go`** — both listings read the real tier and lease.
- **`persist.go`** — `tags` and `accessTier` on a blob's manifest entry,
  both `omitempty`.
- **`lease.go`** — `leaseDuration`, for the listings.

Plus one adjacent fix in `cmd/nimbus/main.go`: see **The connection
string** below.

### The decisions, and whose they are

Microsoft's pages were read on 2026-12-15 and the quotes are in the code.

- **Sourced**: 200 for Set Blob Tier and 204 for Set Blob Tags; the tier
  values `Hot, Cool, Cold, Smart, Archive` for a general purpose v2
  account; "Setting a tier on a snapshot is allowed as of REST version
  2019-12-12"; "This operation does not update the blob's ETag" (tier)
  and "doesn't update the ETag or last modified time of the blob" (tags);
  the tag limits and character set; 412 for every Snapshot Blob condition
  failure; `SequenceNumberConditionNotMet` 412 for all three sequence
  conditions; 400 for `increment` sent WITH a value; "Tags are not copied
  from the copy source" and the destination-tier rule; 400 for
  `x-ms-blob-content-length` on a block blob.
- **Nimbus's choices, stated**: 400 `InvalidInput` for a well-formed tag
  document whose tags break the limits and 400 `InvalidXmlDocument` for a
  body that will not parse (Microsoft gives only "400" and names no code);
  400 for `max`/`update` with no value, and for either sequence header on
  a non-page blob (the page is silent, but gives 400 for exactly that
  shape on `x-ms-blob-content-length`, which is the precedent used); 400
  `UnsupportedHeader` for `x-ms-if-tags`; and reporting **no** tier for a
  blob nobody has tiered rather than inventing `Hot`.
- **What a tier DOES here is bookkeeping**, stated rather than hidden:
  stored and reported, with no archive, no rehydration, no latency and no
  cost offline — so the 202 and the 409s real Azure answers for a
  transition out of Archive never arise, and every tier change is 200.
  `x-ms-rehydrate-priority` is accepted and means nothing.

### Three things that only came out of reading the right page

1. **Which conditional headers an operation takes comes from the
   conditional-headers page, not from the operation's own.** None of Set
   Blob Tier's, Set Blob Tags's or Snapshot Blob's request-header tables
   lists a single conditional header. The conditional-headers page lists
   all four plus `x-ms-if-tags` for **Snapshot Blob**, only
   `x-ms-if-tags` for **Set Blob Tier**, and the four only under the
   `x-ms-blob-if-*` spellings and only from version 2025-11-05 for **Set
   Blob Tags**. Reading just the operation pages would have left Snapshot
   Blob unjudged; judging all three alike would have refused tier changes
   real Azure permits.
2. **Set Blob Tier lists no `x-ms-lease-id` at all**, where Set Blob Tags
   requires one "if the blob has an active lease" with 403 otherwise. So
   `comp=tier` is the one blob write exempt from the generic leased-write
   check. **Nothing asserted that until a teeth-check found it** — every
   tier test passed with the exemption removed, because none of them
   leased the blob first.
3. **`x-ms-tags` is query-string-encoded**, not the XML the Set Blob Tags
   body takes. Two spellings of one thing, and the copy's form is held to
   the same limits — otherwise a tag a copy could set would be one Set
   Blob Tags refuses.

## The connection string (the adjacent fix Bryan approved)

`nimbus env azure --storage-account NAME` printed the connection string
BARE. It contains semicolons, so a POSIX shell read each one as the end
of a command: measured, `eval "$(nimbus env azure --storage-account st)"`
left `AZURE_STORAGE_CONNECTION_STRING` holding only
`DefaultEndpointsProtocol=https` and set `AccountName`, **`AccountKey`**
and the three endpoints as stray shell variables of their own. Every `az
storage` command afterwards failed to authenticate with nothing naming
the quoting, and an account key ended up somewhere nobody expects one.

Fixed with single quotes (single rather than double, because a `$` or a
backtick in a key would still be expanded inside double quotes). The
Windows branch was never affected: PowerShell's double quotes already
pass a semicolon.

**The test is the interesting part.** The first version called
`shellQuote` directly and had NO teeth: dropping the quoting from
`printEnv`'s own loop left it green — this repo's "unit-tested and called
by nobody" trap. The loop is now `envScript(vars, goos)`, the test feeds
its OUTPUT to a real `sh`, and the injection reproduces the measured bug
exactly.

## Teeth-checking

Twenty-four injections on a copy of the tree
(`internal`, `cmd`, `go.mod`, `docs`, `README.md` — copying `examples/`
once filled the disk), each **grepped for before the test ran** and each
run with `-count=1`. Two reported NOT IN EFFECT at first and were redone;
one reported BUILD FAILED and was redone with the unused variable
silenced. **Four reported NO TEETH, and three of them were a missing case
rather than a weak test** — each became a new test that then had teeth:

- tiering a **leased** blob with no lease id (nothing leased first);
- a copy inheriting the source's **tags** or **tier** (the copy tests
  predate both);
- a **listing** reporting the real lease (no test read the listing's
  lease at all, for blobs OR containers);
- the **infinite** lease branch of `leaseDuration` (every test takes a
  60-second lease).

The fourth NO TEETH was **the deep copy of a snapshot's tags**, and it is
recorded honestly rather than defended: removing it breaks nothing,
because a struct copy already carries the map reference and every write
REPLACES the map rather than mutating it. It is kept for consistency with
`Metadata` next door, which is defensive for the same reason, and the
comment says so. The test asserts the invariant it is for (retagging the
base leaves the snapshot alone) rather than the copy.

One fixture flake was found and fixed in passing: `newETag` is
`time.Now().UnixNano()`, so two blobs written in one nanosecond bucket
share an ETag, and a test guard fired intermittently. The two ETags are
separated by construction now.

## Live proof

A scratch `--persist` server on port 4701, home
`$SCRATCH/blob/home`, accounts `stblob1` and `stblob2`.

- **29 assertions through azure-storage-blob 12.31.1, all passing** —
  tags round-trip and clear, `x-ms-tag-count`, the ETag and Last-Modified
  unchanged, a disallowed character refused, no tier until one is set,
  the tier reading back, the LISTING agreeing with the properties, an
  untiered blob not claimed as `Hot`, an unknown tier refused, a snapshot
  carrying the base's tags, a snapshot tiered with the base keeping its
  own, a stale `If-Match` on Snapshot Blob refused 412, the sequence
  number reported and `update`/`increment`/`max` all storing, `lt` and
  `eq` refused 412 `SequenceNumberConditionNotMet`, a stale source
  `If-Match` refused 412, a copy not inheriting tags, and `x-ms-if-tags`
  refused 400 on a download, an upload and a get-properties.
- **az 2.90.0**: `az storage blob tag set`/`tag list` round-trip;
  `az storage blob set-tier --tier Cold` reads back `Cold`;
  `az storage blob show` and `az storage blob list` agree on the lease
  (`locked`/`leased` in both, which they did not before);
  `az storage blob filter` still refused `InvalidUri` (Intake).
- **curl with an az-generated SAS** for the two refusals no client wraps:
  Set Sequence Number on a block blob (400) and `increment` with a value
  (400).
- **A restart**: the tier, the per-snapshot tier and the tags all read
  back through az afterwards; on disk, a blob with neither writes no
  `tags` and no `accessTier` key, so a manifest from before this change
  loads unchanged.
- **`eval "$(./bin/nimbus env azure --storage-account stblob1)"`** now
  sets the whole string with no stray `AccountKey`, and
  `az storage container create` succeeds through it.
- **Terraform**: `examples/terraform/azure-storage` and
  `azure-storage-sas` each applied, planned clean
  (`-detailed-exitcode` 0) and destroyed.
- **Controls, unchanged**: a plain blob upload/download round trip, a
  lease acquire/release, and a snapshot listing.

## The one thing the sweep found after the first commit

**A new operation no SAS classifier names is refused to EVERYBODY**, and
that bit the moment `comp=tier` and `comp=tags` became real operations:
`blobSASOperation` fails closed, so all three answered "Nimbus cannot
classify this operation for a SAS". The right direction -- the comment
beside that branch says so -- and still a refusal of something a token
should be able to do. It was caught while writing this handoff, by
checking a claim that the classifier was "worth a look in the next job"
before writing it down, which is the same discipline that found the two
false refusal reasons in the Key Vault job.

The letters:

- **Tags is `t`, ONE letter for both directions.** Microsoft's
  service-SAS table: "Tags | t | Blob | 2019-12-12 and later | Read or
  write the tags on a blob." So Get Blob Tags needs `t` and not the `r`
  the generic read case would have asked for, a token holding `rw` cannot
  touch tags, and one holding `t` can do nothing else. The same asymmetry
  the ADD permission has.
- **Set Blob Tier needs `w`, which is Nimbus's choice.** The table states
  no letter for it: `w` is "Create or write content, properties,
  metadata, or block list. Snapshot or lease the blob. Resize the blob
  (page blob only)", and a tier is none of those. `w` is the stricter of
  the two readings -- a read-only token must not be able to move a blob
  to Archive.

`TestEveryBlobOperationIsClassifiableForASAS` gained three rows and
`TestTheTagsPermissionIsItsOwnLetter` is new, with eight cases driving
real signed tokens through `Serve`. Both injections had teeth.

## The az note, which cost a measurement round

The `storage-blob-preview` extension (1.0.0b3) is installed on this
machine and alters `az storage blob tag` and `set-tier`. The first
measurement concluded it sends nothing for `set-tier`, and **that was
wrong**: with the server answering, `set-tier --tier Cold` works and
reads back. What made it look broken was Nimbus's own 400. The Known
limit in `docs/ROADMAP.md` is narrowed accordingly — the `generate-sas
--as-user` failure stands, because that one really is the extension's
`.blob.core.` host parsing. **The whole measurement was moved to the real
Python SDK** (`test/storage-sdk/.venv`, azure-storage-blob 12.31.1),
which is the right instrument for this surface.

## CI

**Both runs are fully green.** Run `49672233907` on `16d947c` (the
commit carrying every behaviour change) and run `49673513636` on
`ddb4f45` (the SAS classification and this handoff): 30 jobs each, no
failure, no cancellation — including both `--persist` restart jobs, all
three platform legs, and the **Azure SDK for Python harness**, which is
the one that exercises this change's own instrument.

Worth knowing for the next session: the two docs-only commits BEFORE this
job, `ef1771a` and `05d5fa0`, both show `failure`, and both are the
documented non-failure — `test (macos-latest)` `cancelled` with
`steps=0`, meaning no runner was allocated. Check `len(steps)` before
treating a cancelled macOS job as a finding.

Known non-failures are listed under `## Reading CI` in
`docs/ROADMAP.md`: `test (macos-latest)` is sometimes `cancelled` with
`steps=0` (no runner allocated), there is the closed-pipe chain, and
Docker Hub auth outages show as `failed to fetch oauth token ... 504`
(rerun the failed jobs only). A new failure in
`TestAnAppsFQDNSurvivesARestart` or
`TestARelativeHomeIsAbsoluteInTheRunningServer` is a finding to
investigate, not a flake — both are fixed.

Nothing in this change touches Docker, so the Docker-backed jobs are
untouched. The `-race` leg was run locally over `./internal/azure/...`
and was clean, and `node --test 'test/ui/*.test.js'` passes (0 fail).

**One CI trap was hit locally and is worth knowing**: running
`terraform init` in an example rewrites its `.terraform.lock.hcl` for
macOS only, which fails `TestEveryExampleLocksEveryPlatform`. `git
checkout -- examples/` restores it. Always run `go test ./internal/core/`
after touching an example.

## What is left, and where it is written down

`docs/ROADMAP.md`'s blob Intake sub-bullet is now **one thing**: the
**TagsPredicate parser** — the `x-ms-if-tags` and `x-ms-source-if-tags`
conditional headers, and the **Find Blobs by Tags** operation that uses
the same grammar. Measured at **0.5 sessions**. Microsoft documents the
grammar as "a subset of the ANSI SQL WHERE clause grammar" with `=`,
`<>`, `>`, `>=`, `<`, `<=`, `AND` and `OR`, at most 10 logical
operations, values in single quotes and names with special characters in
double quotes. Both halves are refused by name today, which is why
splitting it was safe: there is no silent gap left.

Two new Known limits, each with its measurement:

- **Snapshot soft delete and versioning.** Both left out deliberately
  rather than queued: each is a SECOND history beside the snapshots that
  already exist, with its own addressing, listing include, retention
  clock and undelete, and no client here is waiting on it — no example,
  no SDK call in any harness, and azurerm reads neither.
- **The three copy shapes that are already honest.** A same-account copy
  finishes at once (so `Abort Copy Blob` has nothing to abort, a
  divergence in the harmless direction), a cross-account one is refused
  by name, and every From-URL operation is refused by name.

Head counts in `docs/ROADMAP.md` are now **124 Shipped, 41 Known limits,
1 Intake**, and `go test ./internal/core/` guards them.

## Disk

**8.7 GiB free at the start, 8.1 GiB at the end** on
`/System/Volumes/Data`. `docker system prune -f` reclaimed 13.54 MB (the
8.47 GB build cache the summary reports was almost all non-reclaimable);
`docker volume prune -f` reclaimed 0 B. No containers were started — this
is a data-plane change and needs none — and none were left behind. The
scratch server was stopped at the end.

## The next job

**SAS leftovers**, the fifth and last of the five. `docs/SHORTCOMINGS.md`
comes after all five. Nothing in this change should affect SAS: the SAS
example applied, planned clean and destroyed as a control, and the only
blob-side change a SAS path could see was that `comp=tier` and
`comp=tags` became real operations, and that was closed in this job (see
above): `blobSASOperation` names all three and the letters are tested.
