# Handoff — the TagsPredicate parser and Find Blobs by Tags (2026-12-15)

This closes the half that was split out of the blob-storage leftovers
earlier the same day, and it closes the blob sub-bullet of Intake that was
opened for it. `x-ms-if-tags` and `x-ms-source-if-tags` are parsed and
evaluated now, on every one of the twenty operations Microsoft lists them
for, and `Find Blobs by Tags` is served on both of its routes.

Two commits, both pushed to `main`:

- `2b475dc` — The tags predicate decides, and blobs can be found by tags
- `4e63941` — Docs: the tags predicate, and what Microsoft leaves unsaid

Disk on `/System/Volumes/Data`: **8.5 GiB free at the start, 8.7 GiB at the
end.** Nothing was pruned; no step needed room. `docker system df` showed
11.71 GB of images (99% reclaimable) and 8.46 GB of build cache throughout,
both left alone — the App Service and .NET SDK images stay, as the brief
requires, and nothing in this job started a container at all.

---

## The finding that shaped the whole job

**There are TWO grammars, not one, and Microsoft says so outright in a
single sentence on a single page.** On
`learn.microsoft.com/en-us/azure/storage/blobs/storage-manage-find-blobs`,
verbatim:

> There are two additional operators, not equal and logical or, that are
> allowed in the conditional `x-ms-if-tags` header for blob operations but
> do not exist in the `Find Blobs by Tags` operation.

So:

| | `x-ms-if-tags` / `x-ms-source-if-tags` | `where=` on Find Blobs by Tags |
|---|---|---|
| operators | `=` `<>` `>` `>=` `<` `<=` `AND` `OR` | `=` `>` `>=` `<` `<=` `AND` |
| `@container` | not mentioned at all | yes, and only `@container` |
| parentheses | documented | not mentioned |
| logical-op limit | "at most 10 logical operations" | none stated |
| unmet | 412 | n/a |
| invalid | 400 | 400 |
| error code | **none named on any page** | **none named on any page** |

**The handoff written the day before was wrong about this**, and it is
worth recording how: it said the grammar was "`=`, `<>`, `>`, `>=`, `<`,
`<=`, `AND` and `OR`, at most 10 logical operations", which is the
HEADER's grammar given as though it were the whole feature. That claim came
from the conditional-headers page, which is complete about the header and
silent about the filter; the Find Blobs by Tags REST page is complete about
the filter and never mentions the header. Each page looks whole. Reading
only one of them is how a one-grammar belief forms, and it would have
shipped a filter that accepted `<>` and `OR` — expressions that work
against Nimbus and fail against real Azure, which is the one direction this
emulator must not fail in. The ROADMAP entry that carried the claim is
corrected in `4e63941`.

So: **one parser, two dialects.** `internal/azure/storage/tagpred.go`
carries a `tagDialect` with two values, and the filter dialect refuses its
two missing operators **by name**, saying which surface refuses them:

```
the OR operator does not exist in Find Blobs by Tags; Microsoft lists it
for the x-ms-if-tags conditional header only
```

---

## What was measured, before anything was edited

### Microsoft's pages, read in full

Four pages, each fetched and quoted rather than recalled:

- `rest/api/storageservices/specifying-conditional-headers-for-blob-service-operations` —
  the "Tags Conditional Operations" section and its "Tags Predicate Syntax"
  subsection, plus the operations table. Twenty rows carry `x-ms-if-tags`:
  Append Block, Append Block From URL, Copy Blob (destination **and**
  source), Delete Blob, Get Blob, Get Blob Metadata, Get Blob Properties,
  Get Blob Tags, Get Block List, Get Page Ranges, Lease Blob, Put Blob, Put
  Block List, Put Page, Put Page From URL, Set Blob Metadata, Set Blob
  Properties, Set Blob Tags, Set Blob Tier, Snapshot Blob.
- `rest/api/storageservices/find-blobs-by-tags` — the URI, the parameters,
  the response document, the permissions and the Remarks.
- `azure/storage/blobs/storage-manage-find-blobs` — the operator table, the
  `@container` rules, the limits and the permission tables.
- `azure/storage/blobs/storage-blob-index-how-to` — the CLI and PowerShell
  examples.

Three quotations decided design questions on their own:

> The caller must have permission to read the tags on a blob to use the
> `x-ms-if-tags` or `x-ms-source-if-tags` conditional headers.

> Index tags are preserved for soft-deleted blobs and snapshots, but those
> tags aren't passed to the blob index engine, so you cannot use them to
> retrieve soft-deleted blobs and snapshots.

> Same sided range operations on the same key are invalid (for example,
> `"Rank" > '10' AND "Rank" >= '15'`)

### The clients, on the wire

Measured with az 2.90.0 and azure-storage-blob 12.31.1 against a scratch
server, before a line was written:

- `az storage blob filter --tag-filter "\"Status\"='In Progress'"` sends
  `GET /?comp=blobs&where=%22Status%22%3D%27In%20Progress%27`.
- `BlobServiceClient.find_blobs_by_tags` sends the identical path.
- **`az storage blob filter -c docs` and
  `ContainerClient.find_blobs_by_tags` send
  `GET /docs?restype=container&comp=blobs&where=...`** — a container-level
  URI the REST page does not document at all. The SDK's own
  `_container_client.py` calls `self._client.container.filter_blobs`. Real
  clients are the spec, so both routes are served.
- Before the change, the account route answered 400 `InvalidUri` "The
  request URI is not valid." (it fell into `serveBlob`'s `container == ""`
  default) and the container route fell through `containerOp` to its own
  400.

One more page-versus-reality note: the REST page's parameter table calls
the parameter **`expression`**, while its own URI template and both clients
spell it **`where`**. The page does not reconcile this.

### The response shape, from the SDK model rather than the page

`azure/storage/blob/_generated/models/_models_py3.py` in 12.31.1:

- `FilterBlobSegment`: `ServiceEndpoint` as an **attribute**, then `Where`,
  `Blobs` (wrapped, `itemsName: "Blob"`) and `NextMarker` — with
  `service_endpoint`, `where` and `blobs` all **required** in its
  `_validation`.
- `FilterBlobItem`: `Name` and `ContainerName` both required, plus `Tags`
  (type `BlobTags`, so `<Tags><TagSet><Tag>`), `VersionId` and
  `IsCurrentVersion`.

The model is what will refuse a document, so it is the oracle, not the
page's example.

### The refusal list, pinned before it was replaced

`TestEveryOperationThatTakesIfTagsIsDecidedByIt`
(`internal/azure/storage/ifTagsreach_test.go`) was written **first**,
against the refusal that was standing at the time, with all twenty rows
from Microsoft's table plus the copy source. It asserts *reach* rather than
outcome: each request must be decided by the header, whatever the decision
is. It passed against the refusal, and teeth-checked by deleting the
`refuseIfTags` call it reported nineteen failures. That is what made
replacing the refusal safe — a dropped operation would have shown up as a
success rather than as a silence.

All twenty are blob-level and all go through `blobOp`, so one call covers
them, which is the claim the test exists to keep true.

---

## What was built

### `internal/azure/storage/tagpred.go` (new)

A hand-written lexer and recursive-descent parser over
`or := and ('OR' and)*`, `and := primary ('AND' primary)*`,
`primary := '(' or ')' | comparison`. Stdlib only, like the `hosts.toml`
writer and the aws-auth ConfigMap reader before it.

- `tagDialectHeader` and `tagDialectFilter`.
- `maxTagLogicalOps = 10`, counted as the `AND`/`OR` operators themselves:
  eleven comparisons joined by ten ANDs is ten. Stated for the header only;
  applied to the filter too, because an unbounded predicate is nobody's
  intent and a client that stays inside it for one surface stays inside it
  for the other.
- `AND` and `OR` are matched **without regard to case**, because
  Microsoft's own CLI examples use a lowercase `and` while its REST tables
  use `AND`; a tag NAME keeps the case it was written in, because "Tag keys
  and values are case-sensitive".
- `checkSameSidedRanges` enforces Microsoft's one named invalidity, for the
  filter only. An equality is not a range operation and is not counted; the
  same side on two different keys is an ordinary conjunction.

### `internal/azure/storage/tagfilter.go` (new)

Both routes, real paging. The marker is base64 of the
`{container}/{blob}` the next page starts at — "opaque to the client", as
the page requires, and readable enough to resume from without a
server-side cursor a restart would lose. An **unreadable** marker is
refused rather than read as "start from the beginning", which would
re-serve a page the client already had and never terminate for a client
that pages until the marker stops changing.

`matchedTags` returns only the tags the predicate actually compared, which
is what "the blob's matching tags are encapsulated within a `Tags` element"
means: a blob with ten tags matched on one does not hand back the other
nine, or a filter would be a way of reading tags the caller may not be
permitted to read.

### The three choices Microsoft does not make

Each is in the code with its reasoning, and each is named as Nimbus's:

1. **Precedence.** `AND` binds tighter than `OR`. The page gives no
   precedence at all, only that parentheses "control canonical order of
   operation". This is the **third** time in this repo: DynamoDB's
   condition parser and CloudWatch's filter patterns were both silently
   wrong items before, because a flat left-to-right fold computes
   `(A OR B) AND C` where SQL computes `A OR (B AND C)`. The test case is
   chosen so the two readings disagree.
2. **An absent tag.** Every comparison is false, `<>` included — SQL's
   three-valued UNKNOWN collapsed to false, and what "perform the operation
   only if the predicate evaluates to `true` against the blob's tags" reads
   as. Reading `<>` as true would make a predicate *about* a tag match a
   blob that has never heard of it.
3. **The codes.** 412 `ConditionNotMet`, which is what every other
   conditional header here already answers, so it is consistent with
   Nimbus's own vocabulary rather than invented. 400 `InvalidHeaderValue`
   for a header that cannot be parsed against 400
   `InvalidQueryParameterValue` for a `where` that cannot — the same split
   as `InvalidXmlDocument` against `InvalidInput` on Set Blob Tags, because
   a person sent to look at the wrong thing loses the afternoon. Both codes
   are in azure-storage-blob's own `StorageErrorCode` enum.

### The SAS half: the first AND in the classifier

`sasOp` gained an `also byte` field — a letter required **in addition** to
one of `perms`, where the rest of that file is "any one of these letters".
It is set from the **request** rather than from the operation, because the
header rides on twenty operations whose own letters are `r`, `w`, `d`, `a`
and `c`, and the rule is about the header.

The refusal distinguishes the two cases deliberately:

```
This SAS grants sp="r" and read blob also needs t.
```

versus the existing `... and read blob needs r.` The first says the
operation is permitted and the condition on it is not; the second says the
operation is wrong for this token. They send a person to two different
places.

This is not a technicality. The condition's **outcome** discloses the tags:
a caller who may not read a blob's tags can otherwise learn them a
comparison at a time by watching which predicates answer 412.

Find Blobs by Tags needs `f` on both routes — "Find Blobs by Tags | Blob
(b) | Service (s) | Filter (f)" on the REST page, and "The blob list (`i`)
permission isn't enough to allow filtering blobs by their index tags" in
the guide. Both rows are in
`TestEveryBlobOperationIsClassifiableForASAS`, because **a new operation no
classifier names is refused to everybody** and that bit again the moment
these routes existed.

---

## Teeth-checking

Seventeen injections, each **verified in effect** before its run (the
harness greps for the injected text and prints the site count, and reports
`BUILD FAILED -- proves nothing` rather than a clean pass). Fifteen bit on
the first attempt. Two did not, and neither was a weak test:

- **`matchedTags` returning every tag** reported no teeth because the
  injection I wrote still filtered to the same key the test's predicate
  named. A bad injection. Redone to return all tags: two failures.
- **Walking snapshots in the find** reported no teeth for a real reason
  worth keeping: a snapshot keeps its base's **name**, so the walk produced
  the same `{container}/{blob}` key the base had already consumed and the
  paging marker dropped it. The dedup was accidental. The test was
  rewritten so it can discriminate — the base is **retagged after** the
  snapshot is taken, so the snapshot alone carries the old value and a
  query for that value must find nothing, with the base's new value as the
  control so an empty answer cannot be the query failing. It then bit.
- A third, **untagged blobs as results**, reported no teeth and turned out
  to be a **missing case**, exactly as the code's own comment had
  predicted: every ordinary predicate names a tag, and an untagged blob
  fails every comparison against one anyway, so the skip is unreachable —
  *except* for a `@container`-only predicate, which names no tag at all and
  would otherwise match every blob in the container.
  `TestAContainerOnlyPredicateStillSkipsUntaggedBlobs` was added and the
  injection then bit. That is the third missing-case-not-weak-test in two
  days.

One shell note: the first teeth run failed with `no such file or directory:
python3 .../inject.py`, because **zsh does not word-split an unquoted
parameter expansion** — `I="python3 $T/inject.py"; $I arg` runs a command
literally named `python3 .../inject.py`. CLAUDE.md records this exact trap
about `kubectl`; it was walked into anyway. Use a function.

---

## Live proof, all on 2026-12-15

**az 2.90.0** (`az storage blob filter`, which needs the
`storage-blob-preview` extension):

- across containers: `['docs/a.txt', 'media/v.mp4']`
- through the undocumented container route (`-c docs`): `['docs/a.txt']`
- `@container='docs' AND "Priority">='05'`: `['docs/a.txt', 'docs/b.txt']`
- nothing matches: `[]`
- the untagged blob is in no result, under any predicate
- `OR`, `<>`, a same-sided range pair and an unparseable expression: each
  400 `InvalidQueryParameterValue`

**azure-storage-blob 12.31.1 — 11/11 assertions**, including that the SDK
parses the document at all (its model requires three fields), that only the
**matched** tag comes back, that `if_tags_match_condition` lets a download
through when it holds and raises `ResourceModifiedError` with
`StorageErrorCode.CONDITION_NOT_MET` when it does not, that a forbidden
**write** leaves the bytes untouched, and that an unparseable predicate is
`INVALID_HEADER_VALUE` rather than the same error as an unmet one.

**Real az-minted SAS tokens**, built by hand from the bare token:

```
sp=r    plain read 200; with x-ms-if-tags 403
        -> This SAS grants sp="r" and read blob also needs t.
sp=rt   predicate holds 200; does not hold 412
sp=t    plain read 403
account sp=f  find 200
account sp=l  find 403
        -> This SAS grants sp="l" and find blobs by tags needs f.
```

**A `--persist` restart**: both filters answer afterwards and the tags are
still on the blob.

**Controls, all unchanged**: download, upload, list, snapshot, lease
acquire, set-tier, delete.

**Terraform**: `examples/terraform/azure-storage` and
`azure-storage-sas` each applied, `plan -detailed-exitcode` exited 0, and
each destroyed clean (4 and 6 resources). `examples/` was reverted
afterwards, because `terraform init` rewrites the lock files for macOS
only.

### One client trap found on the way

**`az storage blob generate-sas --full-uri` is unusable against Nimbus, and
the fault is az's.** It produced
`https://sttags.blob.storage.nimbus.localhost:4701/%2Fdocs%2Fa.txt?...` —
az joins the connection string's blob endpoint, which already ends in `/`,
with another separator and then URL-encodes the pair, so the path becomes
one segment whose name begins with a slash. Nimbus's SAS classifier
correctly refuses it (`Nimbus cannot classify this operation for a SAS`),
and the signature would not match a corrected path either, because the
wrong resource was signed. Build the URL by hand from the bare token, which
is what this repo's other SAS proofs already do. Worth knowing before
concluding that a SAS feature is broken.

---

## Checks

`gofmt -l .` clean · `go vet ./...` clean · `go test ./...` clean ·
`go test -race ./internal/azure/...` clean · `node --test 'test/ui/*.test.js'`
123 pass, 0 fail · `go test ./internal/core/` ok, so the ROADMAP head counts
match (**125 Shipped, 42 Known limits, 1 Intake**).

## CI

Both pushed runs are **green**, read on their own `headSha` as the brief
requires:

- `4e63941` (code + docs) — run `49713681179`, **30 jobs, 0 failed**, no
  cancellation. Includes both `--persist` restart jobs, all three platform
  legs and the Azure SDK for Python harness.
- `a3a008b` (handoff, docs-only) — run `49714177643`, success. Worth noting
  because a docs-only commit is exactly where this repo's documented
  non-failure shows up: `test (macos-latest)` sometimes reports `cancelled`
  with `steps=0`, meaning no runner was allocated. It did not this time.

Neither run showed the Windows `waitSettled` failure recorded once on
2026-12-11, and neither hit a Docker Hub auth outage.

---

## What this deliberately leaves out

- **`NOT`**, which neither of Microsoft's grammars has.
- **The immediate index.** Microsoft's is "eventually consistent"; Nimbus
  walks the blobs, so a tag set a moment ago is found at once. The prompter
  direction, and now a Known limit rather than a surprise — what it costs
  is that a client written to *retry* a find until its tags appear cannot
  be observed retrying here, so a bug in that retry stays hidden.
- **The RBAC data action** `Microsoft.Storage/.../blobs/filter/action` is
  recorded and not enforced, for the standing reason that storage's Shared
  Key carries no principal to judge. The SAS letters `t` and `f` *are*
  enforced, because a SAS carries its own authorization.
- **Same-sided ranges** are refused for the filter and not for the header,
  because only the find-blobs page states the rule.
- Hierarchical namespace and blob soft delete are not modelled, so "Find
  Blobs by Tags is not supported" for HNS accounts cannot arise and the
  soft-deleted half of the snapshot exclusion is vacuous. Snapshots are
  excluded for real.

## What is next

**SAS leftovers** is the last of the five Azure residuals Bryan is clearing
while studying for AZ-104. After that, `docs/SHORTCOMINGS.md` — the
shortcomings page — which the briefs have consistently put last of all.
