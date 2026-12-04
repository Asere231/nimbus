# Handoff: a DynamoDB secondary index returns what it projects; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

A Query or Scan that named a DynamoDB secondary index returned the whole
item whatever the index projected, and a Scan with `IndexName` read the
whole table. Measured before the fix with aws-cli 1.40.33 against a scratch
Nimbus. The table `proj` has key `pk`/`sk` and these indexes:

- `g_keys`: global, KEYS_ONLY, keys `gpk`/`gsk`
- `g_inc`: global, INCLUDE `["a"]`, keys `gpk`/`gsk`
- `g_all`: global, ALL, keys `gpk`/`gsk`
- `l_keys`: local, KEYS_ONLY, keys `pk`/`lsk`

It holds two items: `p1/s1`, which has every attribute (`a b gpk gsk lsk pk
sk`), and `p1/s2`, which has only `pk sk a b`. Every call below exited 0.

- A Query on `g_keys` and a Query on `g_inc` each returned all 7
  attributes of `p1/s1`.
- A Scan of every index returned both items, the sparse `p1/s2` included.
- A Query and a Scan of `l_keys` did the same.
- `--index-name nosuch` answered from the base table.
- `--select ALL_ATTRIBUTES` and `--projection-expression b` on `g_keys`
  returned attributes the index does not hold.

The rule, approved by Bryan with the refusals. It comes from the botocore
model's `Projection` and `Select` shapes:

1. **One shared lookup.** `lookupIndex` (`internal/aws/dynamodb_index.go`)
   is used by both Query and Scan. An unknown `IndexName` is refused.
2. **An index is sparse.**
   - A global index holds only items that have its partition key, and its
     sort key if it has one.
   - A local index holds only items that have its sort key.
   - A Scan of an index reads only those items, and `ScannedCount` counts
     those.
3. **What each projection returns.**
   - KEYS_ONLY: the index keys plus the table's keys.
   - INCLUDE: those keys plus `NonKeyAttributes`.
   - ALL: the whole item.
   - A read that names an index defaults to `ALL_PROJECTED_ATTRIBUTES`.
   - The index projection is applied before any `ProjectionExpression`
     (`dynamoIndex.view`, called from `writeItemPage`).
4. **A GLOBAL index cannot fetch from the table**, so it refuses with
   `ValidationException` (400):
   - `Select=ALL_ATTRIBUTES` unless the index projects ALL;
   - a `ProjectionExpression` that names an attribute the index does not
     project.
5. **A LOCAL index** answers both of those from the whole item, as AWS
   fetches them from the table.
6. **The message text is Nimbus's own** and ends `(Nimbus's wording)`. Real
   DynamoDB's wording could not be checked offline. Only the type and
   status follow AWS.
7. **Unchanged:** the base table, how items are stored, and paging. The
   projection is part of the stored table definition (`indexDescriptions`),
   so it survives a `--persist` restart with no storage change.

## Commits

- `c3ca158` Tests: a DynamoDB index answers with what it projects, which
  nothing does yet (`internal/aws/dynamodb_index_test.go`)
- `cbf3b38` DynamoDB: a Query or Scan on an index returns what the index
  projects (new `dynamodb_index.go`, `dynamodb_item.go`)
- `926ffcc` Docs: ROADMAP (the Intake entry is now a Shipped entry; two
  findings added to Intake's residual gaps; head counts 44 Shipped and
  11 Intake), CHANGELOG Unreleased, CLAUDE.md (the measured rule, and a
  stale fact corrected)
- this handoff doc

CI: run 47361194467 on `926ffcc`, 30 of 30 jobs success (macOS leg ran all
12 steps).

## Proof

- Tests in `internal/aws/dynamodb_index_test.go`, on the measured table plus
  a hash-only global index `g_hash` and an item `p2/s1` that has `gpk` but
  no `gsk`:
  - `TestAKeysOnlyIndexReturnsOnlyKeys`
  - `TestAnIncludeIndexAddsOnlyItsNonKeyAttributes`
  - `TestAnAllIndexReturnsTheWholeItem`
  - `TestAnIndexHoldsOnlyItemsWithItsKeys`
  - `TestALocalIndexProjectsAndFetchesFromTheTable`
  - `TestAProjectionExpressionNarrowsAGlobalIndex`
  - `TestTheBaseTableStillReturnsWholeItems`
  - `TestWhatAnIndexCannotAnswerIsRefused` (six cases)
  - `TestAProjectionSurvivesARestart` (data directory, through the cloud's
    own `reattach`)

  Before the fix all but the base-table test failed. After it all passed,
  and passed again in a second run.
- Teeth-checks, each over `internal/aws` and each failing named tests:
  - returning the whole item for every projection fails 5 tests;
  - returning only keys for ALL fails `TestAnAllIndexReturnsTheWholeItem`;
  - removing the sparse filter fails 7 tests;
  - accepting an unknown index fails both unknown-index cases.
- Checks: `gofmt -l .` empty, `go vet ./...` 0, `go test ./...` 0,
  `go test -race ./internal/...` 0, `node --test 'test/ui/*.test.js'`
  122/122.
- Real client: aws-cli 1.40.33 against a scratch Nimbus (`--clouds aws
  --persist`, aws port 4912, a scratch `--home`). Same table and items as
  above. Every result below held both before and after a `--persist`
  restart.
  - `query`/`scan --index-name g_keys` exit 0 returned `p1/s1:gpk,gsk,pk,sk`
    with Count 1.
  - `g_inc` returned `a,gpk,gsk,pk,sk`, and `g_all` returned all 7
    attributes.
  - `l_keys` returned `lsk,pk,sk`; with `--select ALL_ATTRIBUTES` it
    returned all 7.
  - The base Query and Scan returned both items whole, with Count 2.
  - These exited 255 with `ValidationException`:
    - `--index-name nosuch` (Query and Scan);
    - `--select ALL_ATTRIBUTES` on `g_keys`;
    - `--projection-expression b` on `g_keys`.
  - `--projection-expression a,pk` on `g_inc` exit 0 returned `a,pk`.

## Recorded in Intake, NOT fixed (ROADMAP, residual gaps: "DynamoDB indexes")

- `Select=ALL_PROJECTED_ATTRIBUTES` is accepted on a read that names no
  index. AWS allows it only with one.
- An index query's `LastEvaluatedKey` carries only the table's keys. AWS
  adds the index's keys too. Paging still works within Nimbus; only the
  shape differs.

No Nimbus bug was found outside DynamoDB indexes.

## Out of scope (not built)

- DynamoDB streams, TTL, condition expressions and item storage.
- Everything outside DynamoDB.
- Every earlier report-only finding:
  - container metadata not saved to disk;
  - ARM public access not reaching the data plane;
  - the az `--as-user` crash;
  - Key Vault keys saying `"managed": false`;
  - the SDK harness CHALLENGE check after a restart;
  - a running deployment reporting `Creating`, and one stuck after a
    mid-run restart;
  - container apps' name-keyed `eventStreamEndpoint`;
  - `az resource show` without `--api-version`;
  - the bare `FreePort` in functions, k3s and ACR.

## What remains

The next Intake items named by Bryan:

- the **`.*` audit beyond setIamPolicy**
- **instance-credential minting**
- **EKS / Lambda in-cluster authorization**
- **real sshd in an instance**

Build one per session, only after Bryan approves a written, measured plan.

Do not redo finished items: blob snapshots/Copy Blob, EKS access entries,
user-delegation SAS, rotation policies, the SDK harness, the global vault
name, module-call plan refs, deployment waiting, the container app FQDN,
the container app port clash, and these index projections.

Rules that held:

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers:
  - use `--home <scratch>` after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`;
  - use non-default ports;
  - start them from an absolute binary path and stop them by PID;
  - pass `--clouds aws` (or `gcp`) explicitly: the default is `azure` only.
- aws-cli v1 has no `--no-cli-pager`, and `--max-items` cannot be combined
  with `--no-paginate`.
- Never stash, reset or switch branches.
- Quote zsh arguments containing `[`, `?` or `*`.
- macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
