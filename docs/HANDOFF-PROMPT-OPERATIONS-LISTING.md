# Handoff — listing Compute operations

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Compute records an operation for every write. The get and wait paths
already read them, but the four list paths did not serve them:

- `GET /compute/v1/projects/{p}/zones/{z}/operations`
- `.../regions/{r}/operations`
- `.../global/operations`
- `.../aggregated/operations`

Two earlier jobs had already made the permissions Google's:

- The grouped-bugs job: get and wait derive
  `compute.{zone,region,global}Operations.get`.
- The small-leftovers job: the lists derive
  `compute.{zone,region,global}Operations.list`, the aggregated list takes
  the global name, and `roles/compute.instanceAdmin.v1` enumerates get and
  list on all three scopes.

So a caller allowed to list got nothing. The job was to serve the
collection: its shape, `filter`, `maxResults`/`pageToken` paging, the
aggregated form, and the order.

## Measurement before any edit

Setup: a scratch Nimbus (`--clouds gcp`, its own `--home`), and gcloud
592.0.0 in an isolated `CLOUDSDK_CONFIG` registered with
`nimbus gcp register --run`. Operations were created by gcloud creates of
a network, a subnetwork and an instance.

- **All four paths answered 404** "Nimbus does not implement the Compute
  collection "operations" yet".
- **`gcloud compute operations list` did not fail outright**, as the job's
  prompt had said. It printed "WARNING: Some requests did not succeed" and
  "Listed 0 items", and exited 0.
- **What gcloud sends** (from `--log-http`):

  | gcloud flag | request |
  |---|---|
  | (none) | `aggregated/operations?alt=json&maxResults=500` |
  | `--zones` | the zone path |
  | `--regions` | the region path |
  | `--global` | the global path |
  | `--page-size=2`, `--limit=2` | `maxResults=2` |
  | `--filter=operationType=insert` | `filter=operationType eq ".*\binsert\b.*"` (the regex form) |
  | `--filter=zone:us-central1-a` | `zone eq ".*\bus\-central1\-a\b.*"` |
  | `--filter="operationType=insert AND targetLink~instances"` | `(operationType eq ".*\binsert\b.*")(targetLink eq ".*(instances).*")` (measured after the first build) |

- **Authorization and the collection are separate facts.** This was
  measured with `--enforce-iam`.
  - A `roles/compute.viewer` member reached the 404 on all four paths.
  - A member with no role got 403 naming
    `compute.zoneOperations.list`, `compute.regionOperations.list` or
    `compute.globalOperations.list`. The aggregated path names the global
    one.
  - The first attempt to set the binding failed silently. The cause was
    zsh's `$P:s` history modifier in `$B/v1/projects/$P:setIamPolicy`, the
    trap already recorded in CLAUDE.md. It worked once written as `${P}`.
- **A bug outside this job.** gcloud trusts the server to filter and does
  not re-check the rows. Two networks, `net1` and `net2`, were created.
  Then `gcloud compute networks list --filter=name=net1` sent `GET
  .../global/networks?alt=json&filter=name eq ".*\bnet1\b.*"&maxResults=500`
  and printed BOTH. `listCompute` (`internal/gcp/compute.go`) ignores
  `filter` for every collection in the kinds table. This was reported and
  not fixed. It is recorded under Intake as its own job.

**Google's side**, from the reference pages for `zoneOperations.list`,
`regionOperations.list`, `globalOperations.list` and
`globalOperations.aggregatedList` and from the Compute discovery document
(`https://compute.googleapis.com/$discovery/rest?version=v1`), all read
2026-12-11:

- **Kinds:**
  - The scoped list's kind is `compute#operationList` in the discovery
    document. The page's prose says `compute#operations`; the schema is
    what clients are generated from, so it was used.
  - The aggregated list is `compute#operationAggregatedList`. Its `items`
    is a map from scope to `{"operations": [...]}` or `{"warning": ...}`,
    and it can carry `unreachables`.
- **Paging:** `maxResults` is "0 to 500, inclusive", default 500. A
  `nextPageToken` comes back while more results remain, and it goes back
  as `pageToken`.
- **Filter:** "two types of filter expressions … cannot be mixed in one
  request".
  - AIP-160 uses `=`, `!=`, `>`, `<`, `<=`, `>=` and `:`, with brackets
    and AND/OR.
  - The regex form is `field eq|ne literal`, "interpreted as a regular
    expression using Google RE2 library syntax", which "must match the
    entire field".
- **Order:** "By default, results are returned in alphanumerical order
  based on the resource name". The only alternative is
  `orderBy="creationTimestamp desc"`, newest first ("only sorting by
  `name` or `creationTimestamp desc` is supported").
- **Scopes:** zone and region lists hold Operation resources "contained
  within the specified zone/region". The global list's description says
  "within the specified project". The aggregated list is "all operations".
- **Operation names:** the api-requests-responses how-to page shows a
  name of the form `operation-1458856416788-52ed27a803e22-1c3bd86a-9e95017b`,
  epoch milliseconds first, so on Google name order is time order. Nimbus
  named operations `operation-<16 random hex>`.

## Decisions (Bryan, 2026-12-11)

- **Filter:** honour the regex form gcloud sends and AIP-160 `=`/`!=`,
  and refuse anything else with a 400 naming it. Never ignore a filter,
  because gcloud would show wrong rows.
- **Paging:** default and cap 500, above 500 refused, an opaque offset
  token, an unreadable token refused.
- **Aggregated:** list only non-empty scopes, with one warning when all
  are empty. This matches Nimbus's other aggregated lists, and the
  divergence from real Compute's per-scope warnings is stated.
- **Order:** name order as documented, made time order by giving
  operations Google's time-prefixed name shape. `orderBy=creationTimestamp
  desc` is supported, and anything else is refused by name.
- **Global** holds only global operations. That reading is recorded.

## What was built (commits on main)

- **`87ab747` GCP: list Compute operations, with filter, paging and
  order.**
  - New `internal/gcp/operations_list.go`:
    - `operations.list` (copies, oldest first)
    - `opScope` (zone, region or global from the operation's own fields)
    - `listOperations`, which serves a scoped list or the aggregated one
    - `opsPageToken`/`readOpsPageToken` (base64url of `nimbus-ops:<offset>`)
    - `compileOpsFilter`, `closingBracket`, `compileOpsExpr` and `opField`,
      which reads a field through the operation's JSON so field names are
      exactly what a client sees
  - `internal/gcp/compute.go`: a GET with no name under `operations` goes
    to `listOperations(scope)`, and `aggregated/operations` is answered
    before the generic aggregated handler.
  - `internal/gcp/operations.go`: `newOperation` names operations
    `operation-<UnixMilli>-<13 hex>-<8 hex>-<8 hex>`.
  - Tests in `internal/gcp/operations_list_test.go`:
    - `TestEachScopeListsOnlyItsOwnOperations` checks each scope's
      contents, the kind, that each entry equals the single GET, and that
      an empty zone gives `items: []`.
    - `TestTheAggregatedListSpansEveryScope` checks the one warning when
      empty and exactly the three scopes when not.
    - `TestOperationsAreNamedByTimeAndListedInNameOrder` checks the name
      shape, default name order, `orderBy=name`, `creationTimestamp desc`,
      and that another `orderBy` is refused by name.
    - `TestPagingWalksWithoutRepeatsOrGaps` walks scoped and aggregated
      lists with maxResults=2, expecting three pages and no repeats. It
      also checks the default page and refusals of 501, -1, a non-number,
      a garbage token and a token past the end.
    - `TestAFilterNarrowsOrIsRefused` covers the exact gcloud strings,
      quoting, whole-field matching, `ne`, bracketed AND,
      AIP-160 `=`/`!=`, a scoped filter, and refusals naming `>`, `OR`, a
      nested field, mixing, `*`, a bare field, an unbalanced bracket and a
      nested bracket.
  - **Found by the live proof, fixed test-first:** the first build closed
    a bracketed expression at the first `)`. gcloud's
    `(targetLink eq ".*(instances).*")` was therefore refused as "nested",
    and gcloud printed "Listed 0 items" with a warning. `closingBracket`
    now skips quotes. The exact gcloud string is in the test.
  - **Teeth-checks:** 23 injections, each confirmed in effect (its pattern
    occurred exactly once before replacement), run with
    `-count=1 -vet=off`. All were caught.
    - The nested-bracket refusal had no test at first; that injection
      was MISSED. A `((operationType eq insert))` case was added, and the
      injection was then caught.

- **`deafca4` Docs.**
  - `docs/ROADMAP.md`:
    - the Intake entry became a Shipped entry, and the operation
      permissions entry's note was updated;
    - the Compute-lists-ignore-filter bug was added under Intake as its
      own job;
    - counts are now 102 Shipped, 32 Known limits, 4 Intake, and
      `go test ./internal/core/` passed.
  - `CLAUDE.md`: a protocol fact that gcloud pushes filters and does not
    re-check.
  - `docs/CHANGELOG.md`: an Unreleased entry.

## How it was proven (live, gcloud 592.0.0)

- After creating a network, a firewall rule, a subnetwork and an
  instance, `gcloud compute operations list` exited 0 and listed all four
  with the time-prefixed names.
- `--zones=us-central1-a` listed only the instance insert,
  `--regions=us-central1` only the subnetwork insert, and `--global` only
  the network and firewall inserts.
- `--zones=us-central1-b` printed "Listed 0 items" with exit 0 and no
  warning. Raw, it answered 200 with `items: []`.
- `--filter=targetLink~firewalls` listed only the firewall insert. After
  the bracket fix, `--filter="operationType=insert AND
  targetLink~instances"` listed only the instance insert, and
  `--filter=operationType=stop` found the instance stop.
- `--page-size=1` sent four requests, the first with `maxResults=1` and
  then `pageToken`s for offsets 1, 2 and 3. It printed four pages of one
  operation each, in name order, with no repeats.
- `gcloud compute operations describe <op> --zone` answered `DONE stop`.
  A raw `POST .../operations/<op>/wait` answered DONE for the same
  operation. gcloud has no `operations wait` command; `instances stop`
  exercises the wait path itself.
- Controls under `--enforce-iam`:
  - A member with no role was refused 403 on all four paths and on an
    empty zone, naming `compute.zoneOperations.list`.
  - The `roles/compute.viewer` member got 200 on all of them and on an
    operation GET.
  - The same viewer was refused `compute.networks.create` when creating a
    network.
  - `testIamPermissions` for `compute.zoneOperations.list` and
    `compute.networks.create` returned only the first.
- `--filter="progress>5"`, which gcloud cannot push, was not sent to the
  server. gcloud filtered it client-side.
- Full checks before the push: `gofmt -l .` clean, `go vet ./...` ok,
  `go test ./...` all ok, and `node --test 'test/ui/*.test.js'` 122 pass
  and 0 fail.
- The scratch server was stopped by its pid, and no Nimbus container was
  left.

## What it leaves out

- The aggregated list shows only scopes with operations, plus one
  `NO_RESULTS_ON_PAGE` warning when none have any. Real Compute lists
  every visible scope with a warning each.
- Two operations created in the same millisecond are ordered by their
  random part.
- Operations are still in memory, capped at 512, and lost on a restart.
- `returnPartialSuccess` and `includeAllScopes` are not read.
- AIP-160 beyond `=`/`!=`, OR, nested fields and wildcards are refused.
- Every other Compute list still ignores `filter`, `maxResults` and
  `pageToken`, and gcloud prints whatever comes back. This is recorded
  under Intake as its own job, with `compileOpsFilter` as the shape to
  reuse.

## What remains

Nothing in this job. Do not start the following without Bryan:

- the Compute-lists filter job;
- the other Intake items (code-runtime web apps, Container Apps jobs,
  and the rest);
- expired credentials, certificate backup, the unaudited IAM pages and
  `docs/SHORTCOMINGS.md`, which are separate jobs.

## Instruction for the next session

1. Read `CLAUDE.md` first.
2. Fetch `origin`. Pull with `--ff-only` only when local `main` is behind;
   stop if local has commits `origin` lacks.
3. Measure before editing, present one plan, and wait for Bryan's
   approval.
4. Test first and teeth-check with `-count=1`, confirming each injection
   is in effect.
5. Prove with the real client and a control.
6. Run `go test ./internal/core/` before committing docs.
7. Push `main` only at the end, then read CI on the run whose `headSha` is
   the commit you pushed (`gh api
   repos/Asere231/nimbus/actions/runs/<id>/jobs`). Known non-failures are
   in ROADMAP's `## Reading CI`.

Write only what was measured.

## CI

CI run 48914561740, `headSha` `deafca4` (the docs commit, on top of the fix
`87ab747`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
