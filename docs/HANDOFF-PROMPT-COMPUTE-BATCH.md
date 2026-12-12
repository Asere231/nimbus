# Handoff — Compute's batch endpoint

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

`gcloud compute instances list --zones=us-central1-a,us-central1-b` failed
against Nimbus. gcloud puts the two lists into one `POST
/batch/compute/v1`, and Nimbus answered 404 "Nimbus does not emulate POST
/batch/compute/v1 yet". The job was to serve that endpoint: parse the
multipart request, run each part through the existing handlers as the same
caller, and answer in kind.

## Measurement before any edit

Setup: a scratch Nimbus (`--clouds gcp`, its own `--home`) and gcloud
592.0.0 in an isolated `CLOUDSDK_CONFIG`. To see what gcloud does after a
batch succeeds, a throwaway proxy outside the repo unbatched requests onto
Nimbus. The proxy was for measurement only; the final proof did not use it.

**gcloud batches writes as well as reads.** It batches whenever one command
makes two or more calls, and sends a single call on its own.

| Command | What is batched |
|---|---|
| `list` with two `--zones` or `--regions` (instances, subnetworks, routers, operations) | one GET per scope |
| `delete a b` (networks, firewall rules, subnetworks, instances) | one DELETE per name |
| `instances stop a b` | one POST per name |
| `instances create a b` | the POSTs, then the waits, then the GETs |

Before the fix, `firewall-rules delete fa fb` failed and deleted neither.
Under `--enforce-iam` the batch was refused whole with a 403, as a
permission Nimbus could not name.

**The request's shape:**

- The outer Content-Type is `multipart/mixed` with a quoted boundary, and
  lines end in a bare newline.
- Each part has `Content-Type: application/http`,
  `Content-Transfer-Encoding: binary` and `Content-ID: <uuid+N>`, then a
  whole HTTP request with its own Host and headers.
- The caller's token is on the outer request only.
- gcloud splits anything over 1000 parts (`_BATCH_SIZE_LIMIT`).

**Google's rules.** Compute's own batch page no longer exists; its address
redirects to an index. The discovery document gives only `batchPath:
batch/compute/v1`. The format is documented on the Cloud Storage page
(`docs.cloud.google.com/storage/docs/batch`) and the Gmail page
(`developers.google.com/workspace/gmail/api/guides/batch`), both read
2026-12-11:

- The response is 200 even when some or all parts fail. Each part has its
  own status, headers and body. A batch that cannot be parsed is a 400
  (Cloud Storage page).
- Responses are in request order. Running order is not promised.
- A part's Content-ID comes back with `response-` in front of it.
- The outer request's headers apply to every part except `Content-*`, and
  a part's own header wins.
- A part names a path, not a full URL.
- Cloud Storage allows 100 calls and 10 MB. No Compute figure was found.

**Two costs are gcloud's own.**

- It retries a batched 403 five times, five seconds apart, because a 403
  can mean the API is not enabled. A refused batch takes about 20 seconds
  where a refused single delete takes 1.
- A list whose parts were refused exits 0 with a warning.

`gcloud beta` could not be measured: the component was not installed.

## Decisions (Bryan, 2026-12-11)

1. Reads and writes.
2. A failing part answers its own error, and the rest are served.
3. A malformed batch is refused whole and nothing in it runs.
4. At most 1000 parts and 10 MB.
5. Run and answered in request order, with `response-` before the
   Content-ID.
6. The batch needs no permission of its own; each part is judged alone, as
   the same caller.
7. One activity-feed line per part, and one for the batch.

## What was built (commits on main)

- **`5150cc0` GCP: serve Compute's batch endpoint.**
  - `internal/gcp/compute_batch.go` (new):
    - `serveComputeBatch` parses everything, runs each part through
      `ServeHTTP`, and writes the multipart response.
    - `readBatchParts` and `readBatchPart` parse. The inner request is read
      by hand, because `http.ReadRequest` refuses a request line with no
      HTTP version, which Google's example uses.
    - `partRecorder` holds a part's response.
  - `internal/gcp/server.go`: the endpoint is routed before authorization.
  - `internal/gcp/operations.go`: `waitOperationTimeout` is now a variable,
    so a test can shorten it. The waits in one batch share one such bound
    (30 seconds). This was not in the plan; without it a batch of N stuck
    waits would hold the client for N timeouts.
  - Tests: `internal/gcp/compute_batch_test.go` (new), nine tests. Run
    before the endpoint was routed, eight failed. The ninth checks that a
    GET is not a batch, which was already true.
  - Teeth-checks: 34 injections, each confirmed to match exactly once and
    run with `-count=1 -vet=off`. All are caught. The first pass had 35
    and did not catch 4: one did not compile and was rewritten, two showed
    missing test cases, which were added or sharpened, and one showed a
    redundant check, which was deleted.
- **`0a25385` Docs.**
  - ROADMAP: a Shipped entry, and the Intake entry removed. Counts are 104
    Shipped, 32 Known limits, 3 Intake.
  - `CLAUDE.md`: two protocol facts.
  - `docs/CHANGELOG.md`: an Unreleased entry.

## How it was proven (live, gcloud 592.0.0, straight at Nimbus)

- Two-zone and two-region lists of instances, subnetworks, routers and
  operations each sent one batch and printed both scopes. Filters by label
  and by name narrowed them, and `--page-size=1` walked all three
  subnetworks.
- `instances create m1 m2` sent three batches, and both containers were
  running. `stop`, `start` and `delete` of both worked, and their
  containers were gone after the delete.
- `networks subnets delete sub-a sub-zz` deleted one and reported the other
  not found, exit 1. `firewall-rules delete fw-in fw-out` deleted both.
- Authorization, with `--enforce-iam`:
  - A `roles/compute.viewer` member's two-region list answered.
  - Its two-network delete was refused per network, and both survived.
  - In one raw batch its list was 200 beside a 403 delete.
  - A member with no role was refused.
- Malformed: a good delete followed by a full-URL part, and a batch cut
  short, each answered 400, and the network survived.
- The activity feed showed each part and then `batch of 2, 1 failed`.
- Controls: a list of one zone, an unscoped list, a filtered global list
  and a single create and delete sent no batch and worked.
- Full checks: `gofmt -l .` clean, `go vet ./...` ok, `go test ./...` all
  ok, the batch tests ok under `-race`, `node --test 'test/ui/*.test.js'`
  122 pass and 0 fail, and `go test ./internal/core/` ok before the docs
  commit.
- The scratch servers were stopped by pid, and no Nimbus container was
  left.

## Found outside this job: reported, not fixed, not in ROADMAP

**Deleting a subnetwork deletes the instances in it, and leaves their
containers running.** It happens without any batch:

1. `gcloud compute instances create vx --subnet=sub-x ...` gives a RUNNING
   instance with a container.
2. `gcloud compute networks subnets delete sub-x --region=us-central1
   --quiet` sends `DELETE .../regions/us-central1/subnetworks/sub-x`.
   Nimbus answers 200, and gcloud prints "Deleted".
3. `gcloud compute instances list` prints "Listed 0 items", and `GET
   .../zones/us-central1-a/instances/vx` answers 404, while the container
   `nimbus-gce-vx-...` is still Up.

`deleteCompute` (`internal/gcp/compute.go`) calls `store.Delete`, which
takes every resource beneath the one deleted, and `instanceParent`
(`internal/gcp/instance.go`) nests an instance under its subnetwork. Nothing checks for an instance first. The
containers were removed when Nimbus stopped. What real Compute answers was
not checked.

**`instances stop` finishes while the instance still reads STOPPING.** An
`instances list` straight after a stop printed STOPPING, for one instance
or two, because the stop's operation is already DONE. It is also older
than this job.

Both need Bryan's decision.

## What it leaves out

- Other APIs' batch endpoints, such as `/batch/storage/v1`: not measured.
- `/batch/compute/beta`: not measured.
- Query parameters on the outer request. Google applies them to every
  part; Nimbus does not read them, and gcloud sends none.
- Parts run one after another, so a batch takes the sum of its parts.

## What remains

Nothing in this job. Do not start the following without Bryan:

- the two findings above;
- the Intake items (code-runtime web apps, Container Apps jobs and the
  residual gaps);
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

CI run 48923158756, `headSha` `0a25385` (the docs commit, on top of the fix
`5150cc0`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
