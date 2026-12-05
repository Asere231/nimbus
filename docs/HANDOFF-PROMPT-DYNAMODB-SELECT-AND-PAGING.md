# Handoff: DynamoDB ALL_PROJECTED_ATTRIBUTES needs an index, and index pages carry the index keys; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-05, on `main`)

Two report-only DynamoDB bugs left over from the index projections job.
Both were measured before anything changed.

### Measured before

Binary at `6a9b0b4`, scratch server `--clouds aws` on 4820/4822/4824,
aws-cli 1.40.33. Table `orders`: key `pk` (S) + `sk` (N), a KEYS_ONLY
global index `byStatus` (`status`, `ts`), a KEYS_ONLY local index `byTs`
(`pk`, `ts`), and five items whose `ts` falls as `sk` rises.

1. `aws dynamodb query ... --select ALL_PROJECTED_ATTRIBUTES` and the same
   `scan`, with no `--index-name`: both exit 0 with Count 5.
2. A `--limit 2` page of a Query on `byStatus`, a Query on `byTs` and a
   Scan of `byStatus`: each `LastEvaluatedKey` was `{pk, sk}`, the table's
   keys alone. Paging with that key DID return the right next page (5 4,
   then 3 2, then 1), and the CLI's own `--page-size 2` agreed. So in
   Nimbus the defect was the shape a client was given, not wrong pages.
   The report's "wrong page or no page" did not hold here.

### What the sources say (read 2026-12-05)

- AWS's Query and Scan API references both say, verbatim:
  "`ALL_PROJECTED_ATTRIBUTES` - Allowed only when querying an index."
- No AWS page read (the Query and Scan API references, Query.Pagination,
  the GSI and LSI guides) says what an index read's `LastEvaluatedKey`
  contains. The reference says only "The primary key of the item where the
  operation stopped". The index-key shape is the report's claim. It was
  NOT checked against real DynamoDB (offline).

### Built

- `checkRead` (`internal/aws/dynamodb_index.go`): with no index, a
  `Select` of `ALL_PROJECTED_ATTRIBUTES` is refused with a 400
  `ValidationException`. The message is Nimbus's own wording and says so.
  Any index, local or global, accepts it.
- `writeItemPage` (`internal/aws/dynamodb_item.go`): an index read's
  `LastEvaluatedKey` carries `ix.keyNames()`, the table's keys plus the
  index's own, without repeats. A table read's is unchanged. Paging still
  resumes by the table key, so a start key in the old two-key shape keeps
  working.

## Commits

- `94463cd` Tests (`internal/aws/dynamodb_paging_test.go`)
- `ec64c78` The fix
- `2e44adc` Docs: ROADMAP (a paragraph in the DynamoDB secondary-index
  Shipped entry; Intake's residual DynamoDB line now names only the start
  key), CHANGELOG Unreleased, CLAUDE.md (one fact, with the quote and the
  unverified part marked)
- this handoff doc

CI: run 47542202110 on 2e44adca9deabad12edfab8be314442985b3ea93, attempt
1, all 30 jobs success; `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestAllProjectedAttributesNeedsAnIndex`: Query and Scan with no index
  are refused (400, `ValidationException`, message names the value). A
  Query on the global and on the local index, and a Scan of the global
  index, still answer with Count 5.
- `TestAnIndexPagesLastEvaluatedKeyCarriesTheIndexKeys`: pages through a
  global-index Query, a local-index Query and a global-index Scan with
  Limit 2. Every `LastEvaluatedKey` is `pk,sk,status,ts` (global) or
  `pk,sk,ts` (local), and each value matches the page's last item. The
  pages give every item exactly once, in index order 5 4 3 2 1 for the
  queries.
- `TestATablePagesLastEvaluatedKeyIsOnlyTheTableKeys`: a table Query and
  Scan still page with `pk,sk`.

All three failed before the fix, except the table one, which passed both
before and after, as it should.

### Teeth-checks (whole `./internal/aws/` package each time)

- Accept `ALL_PROJECTED_ATTRIBUTES` without an index:
  `TestAllProjectedAttributesNeedsAnIndex` failed.
- Build an index `LastEvaluatedKey` from the table keys only:
  `TestAnIndexPagesLastEvaluatedKeyCarriesTheIndexKeys` failed.
- Build it from the index keys without the table's: the same test failed.

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` exit 0,
`go test -race ./internal/...` all ok, `node --test 'test/ui/*.test.js'`
122/122.

### Real client (aws-cli 1.40.33, fixed binary, fresh scratch home)

- `query --select ALL_PROJECTED_ATTRIBUTES` (no index) and `scan --select
  ALL_PROJECTED_ATTRIBUTES` both exit 255 with: `An error occurred
  (ValidationException) when calling the Query operation: Select
  ALL_PROJECTED_ATTRIBUTES needs an IndexName: it returns what an index
  projects, and a read of the table names none (Nimbus's wording)` (Scan
  says "Scan operation"). With `--index-name byStatus` it exits 0, Count 5.
- Paging on `byStatus` with `--limit 2 --no-paginate`: page 1 gives
  items 5 4 and `LastEvaluatedKey` pk c1, sk 4, status open, ts 96 (type wrappers omitted here).
  Paging with that key gives 3 2, then 1.
- On `byTs`, page 1's key is `{pk, sk, ts}`. On a Scan of `byStatus`,
  page 1's key is `{pk, sk, status, ts}`. A table query's key is still
  `{pk, sk}`.
- The CLI's auto paging (`--page-size 2`) gives 5 4 / 3 2 / 1, exit 0.
- `--exclusive-start-key '{"pk":{"S":"c1"},"sk":{"N":"4"}}'` (the old
  shape) on `byStatus` resumes at 3 2, exit 0.

## Real bugs found outside this item

None.

## Out of scope (not built)

Refusing an index read's `ExclusiveStartKey` that lacks the index keys
(it is accepted; recorded in Intake's residual gaps). Any change to what an
index projects or to sparseness. Checking the index-key shape against
real DynamoDB, which cannot be done offline.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **A relative `--home` makes every instance fail to start** (measured):
  Docker refuses the CA bind mount.
- **The google provider's `setMetadata` 404** (measured): changing GCE
  `ssh-keys` in place fails.
- **The in-flight shutdown gap** for container apps, Cloud Run and Cloud
  Functions still starting at shutdown.
- **`az login` as a limited service principal fails under
  `--enforce-iam`**: `GET /subscriptions` is evaluated at scope `/`.
- **The `.default` audience keeps a trailing slash** (`aud:
  "6dae42f8-.../"`; Entra v2 gives the bare GUID).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`, 12/30 with `-race`; it showed once on
  CI on 2026-12-05 and passed on rerun).
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - Deployments: a running deployment reporting Creating; a deployment
    stuck after a mid-run restart.
  - Storage/blob: no blob operation honours conditional headers; ARM
    public access not reaching the data plane; container metadata not
    saved to disk.
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, the instance shutdown leak, the cross-cloud reattach of
instances, the Azure function-apps shutdown, GKE in-cluster authorization,
AKS in-cluster authorization, clusters/functions/services cross-adopting,
and this item.

## Rules that held

- Lab credentials only: AWS key and secret `nimbus`; Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`.
- No network at runtime. AWS's documentation was read from
  docs.aws.amazon.com while planning, which is research, not runtime.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly.
- The tool shell is zsh: put scripts with `?` in URLs or JSON quoting in a
  file and run them under `bash`. macOS `sed` has no `\b`; use `perl -pi -e`.
- Wait on CI with an until-loop under a 10-minute tool timeout, or with
  `run_in_background`; `gh run list --commit` needs the FULL sha.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
