# Handoff — every Compute list honours filter, order and paging

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Nimbus's Compute lists ignored `filter`, `maxResults`, `pageToken` and
`orderBy`. Only the operations lists, built earlier the same day, read
them. gcloud sends a `--filter` to the server and, for some lists, prints
whatever comes back, so a filtered list could show rows the filter
excluded with no warning. The job was to honour all of it on every Compute
collection, reusing the operations lists' shape.

## Measurement before any edit

Setup: a scratch Nimbus (`--clouds gcp`, its own `--home`), gcloud 592.0.0
in an isolated `CLOUDSDK_CONFIG` registered with `nimbus gcp register
--run`, and Terraform with the google provider 6.50.0. The project held
networks net1 and net2, three subnetworks in two regions, two firewall
rules, two routers and two instances.

**The bug was narrower in gcloud than the Intake entry said.**

| List | Filter sent to the server? | What was printed |
|---|---|---|
| networks, firewall-rules | yes | wrong rows |
| regions, zones | yes | wrong rows (`zones list --filter=region:us-east1` printed all 18) |
| routes | yes | nothing existed to list |
| instances, subnets, routers, no scope flag | no, the aggregated list is fetched whole | right rows, filtered by gcloud |
| instances, subnets, with one `--zones`/`--regions` | yes | right rows, because gcloud re-checks |
| Terraform `google_compute_subnetworks` with `filter = "name eq sub-a"` | yes | wrong: sub-a and sub-b |

`maxResults` and `pageToken` were ignored on every list. Besides
`listCompute`, five other paths ignored all the parameters: zonal
instances, aggregated instances, the other aggregated lists, regions and
zones.

**Order.** `listCompute` sorted by the raw JSON body. Networks made as
net1, net2, aaa, auto9 listed in that order.

**What gcloud really sends**, all measured, with its own source
(`api_lib/compute/filter_rewrite.py`) read to confirm the grammar:

- names: `name eq ".*\bnet1\b.*"`, `name ne ...`, `name eq ".*(^net1$).*"`
- nested fields: `routingConfig.routingMode eq REGIONAL`
- bare numbers, booleans and enums: `priority eq 500`,
  `autoCreateSubnetworks eq false`, `direction eq EGRESS`
- list fields: `sourceRanges eq ".*\b0\.0\.0\.0/0\b.*"`,
  `allowed.IPProtocol eq ".*\btcp\b.*"`
- an escaped quote inside a quoted value: `\"`
- two clauses as `(a)(b)`, and three as `(a)((b)(c))`
- never `labels.*`, `<`, `>`, OR, or a value list such as `name=(a b)`;
  gcloud applies those to the rows itself

**The shipped operations filter refused two of those.** A three-clause
`gcloud compute operations list --filter="operationType=insert AND
status=DONE AND targetLink~vm-web"` answered `nested "(" in
"((status eq DONE)" is not supported`, and gcloud printed a warning and no
rows. Nested fields were refused as well.

**Google's rules**, from the Compute discovery document
(`https://compute.googleapis.com/$discovery/rest?version=v1`, read
2026-12-11). The `filter` and `orderBy` descriptions were compared across
four lists and are the same text.

- `maxResults` is 0 to 500, default 500.
- Results are "in alphanumerical order based on the resource name". Only
  `name`, `name asc` and `creationTimestamp desc` are supported.
- "For aggregatedList requests, orderBy sorts resources within each
  individual location."
- "For non-aggregated list requests, filter and orderBy cannot be combined
  in the same request."
- `field:*` tests whether a key is defined, as in `labels.owner:*`.
- No rule was found for how a page is cut across scopes.

**A bug outside this job.** `gcloud compute instances list
--zones=us-central1-a,us-central1-b` sends one `POST /batch/compute/v1`
(`multipart/mixed`, one `application/http` GET per zone). Nimbus answers
404 "Nimbus does not emulate POST /batch/compute/v1 yet". It was reported,
not fixed, and recorded under Intake.

## Decisions (Bryan, 2026-12-11)

1. **Fields:** top-level, nested, numbers, booleans, labels, and lists. A
   list matches when any element does, and an absent field reads as empty.
   The any-element rule is Nimbus's choice: gcloud's source says real
   Compute does not filter lists, while gcloud sends `sourceRanges`
   anyway. What real Compute answers is unmeasured.
2. **Grammar:** `eq`/`ne`, `=`/`!=`, `field:*` and nested AND brackets.
   Everything else is a 400 naming it.
3. **Aggregated:** filter inside each scope, page across the merged rows,
   omit empty scopes, one warning when all are empty.
4. **Order:** by name, or `creationTimestamp desc`.
5. **Paging:** default and maximum 500, an opaque offset token, anything
   unreadable refused.
6. **`filter` with `orderBy`** is refused on a non-aggregated list,
   operations included. An aggregated list may combine them.

## What was built (commits on main)

- **`131d357` GCP: every Compute list honours filter, order and paging.**
  - `internal/gcp/compute_list.go` (new): `listRow`, `pageOf` (filter,
    then order, then cut a page), `answerList` and `answerAggregated`, and
    the page token.
  - `internal/gcp/compute_filter.go` (new): `compileFilter`, a recursive
    parser over nested brackets, and `fieldValues`, which walks a dotted
    path through maps and lists. Numbers are decoded with `UseNumber`, or
    1000000 would read as 1e+06.
  - `compute.go`, `instance.go` and `operations_list.go` now build rows
    and hand them to the helper. The operations lists' own filter and
    paging code is gone.
  - Tests: `internal/gcp/compute_list_test.go` (new) and additions to
    `operations_list_test.go`. Run against the old code in a separate
    worktree, nine of the new file's tests and the changed operations
    filter test failed. `TestOperationsNewestFirstReadsTheInsertTime` was
    added later and was not run against the old code.
  - Teeth-checks: 46 injections, each confirmed to match exactly once and
    run with `-count=1 -vet=off`. All are caught. The first pass had 47
    and did not catch 8: two did not compile and were rewritten, five
    showed missing test cases, which were added, and one showed a
    redundant tie-break, which was deleted.
- **`f31268a` Docs.**
  - ROADMAP: a Shipped entry, the filter Intake entry removed, the batch
    endpoint added to Intake. Counts are 103 Shipped, 32 Known limits,
    4 Intake.
  - `CLAUDE.md`: the gcloud filter fact corrected to the measured scope,
    and a note on the raw-JSON sort.
  - `docs/CHANGELOG.md`: an Unreleased entry.

**What changed for the operations lists.** Nested brackets and fields now
work, and `filter` with `orderBy` is refused on the non-aggregated lists.
Both were approved. Three smaller changes come from sharing the code:

- two clauses with no brackets (`name eq a AND name eq b`) are refused,
  where they were read as one long value that matched nothing;
- `orderBy=name asc` is accepted, as Google documents;
- `field:*` is accepted.

## How it was proven (live, gcloud 592.0.0)

- The sweep was rerun with 31 filters, and each printed the rows it should.
  `networks --filter=name=net1` printed only net1, `zones
  --filter=region:us-east1` its three zones, and the three-clause
  operations filter the one instance insert.
- `sourceRanges:0.0.0.0/0` at first printed nothing. The rule had been
  created without `--source-ranges` and stored no such field. A rule
  created with the ranges was then found.
- One regional and one zonal list: `networks subnets list
  --regions=us-central1 --filter=name=nosuch` listed 0 items, and
  `instances list --zones=us-central1-a --filter=name=vm-web` listed
  vm-web.
- Paging: `instances list --page-size=1` made two requests, the second
  with the token. A raw `maxResults=2` walk of four networks gave
  [aaa, auto9] and [net1, net2].
- Refusals: `>`, OR, `name:net`, `orderBy=name desc`, `maxResults=501` and
  `pageToken=zzz` each answered 400 by name on six list paths.
- Terraform's `google_compute_subnetworks` returned only sub-a. Its zones
  and regions data sources, which send an empty `filter=`, still work.
- Controls:
  - Every unfiltered list kept its top-level fields, and every row that
    existed before the change is the same, apart from timestamps and an
    instance's published ports, which differ between two server runs.
    Operations have new names each run, so their rows were not compared.
  - Single reads of a network and an instance are unchanged.
  - With `--enforce-iam`, a `roles/compute.viewer` member got 200 and a
    member with no role got 403 on eight list paths. The viewer was still
    refused a network create.
- Full checks: `gofmt -l .` clean, `go vet ./...` ok, `go test ./...` all
  ok, `node --test 'test/ui/*.test.js'` 122 pass and 0 fail, and `go test
  ./internal/core/` ok before the docs commit.
- Both scratch servers were stopped by pid, and no Nimbus container was
  left.

## What it leaves out

- `>`, `<`, `>=`, `<=`, OR, `:` with a value, `*` inside a value.
- Scopes with no rows are omitted from an aggregated list, where real
  Compute lists each with a warning.
- A region or zone has no stable creation time in Nimbus, so
  `creationTimestamp desc` lists those by name, descending.
- A page token is an offset, so a resource created or deleted during a
  walk shifts the next page.
- `returnPartialSuccess` and `includeAllScopes` are not read.
- A misspelt field matches nothing rather than being refused.

## What remains

Nothing in this job. Do not start the following without Bryan:

- the Compute batch endpoint (`POST /batch/compute/v1`), under Intake;
- the other Intake items (code-runtime web apps, Container Apps jobs and
  the rest);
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
6. If the work finds a real bug outside its scope, report it with the
   exact call and response, and do not fix it.
7. Run `go test ./internal/core/` before committing docs.
8. Push `main` only at the end, then read CI on the run whose `headSha` is
   the commit you pushed (`gh api
   repos/Asere231/nimbus/actions/runs/<id>/jobs`). Known non-failures are
   in ROADMAP's `## Reading CI`.

Write only what was measured.

## CI

CI run 48919807835, `headSha` `f31268a` (the docs commit, on top of the fix
`131d357`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
