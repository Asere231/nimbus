# Handoff — SAS leftovers: the queue and table service SAS (2026-12-15)

This is the last of the five Azure residual jobs cleared while studying for
AZ-104 (storage tables, Key Vault leftovers, Azure web sites, blob
leftovers, the TagsPredicate split-out from blob, and now this). The queue
and table service SAS are built and enforced; `sr=d` is split out with its
measurement recorded; the file service closes as a Known limit.

Two commits, both pushed to `main`:

- `5a1f28d` — The queue and table service SAS are enforced
- `e5c9a04` — Docs: the queue and table SAS, and what `sr=d` turned out to be

Disk on `/System/Volumes/Data`: **8.3 GiB free at the start, 8.1 GiB at the
end.** Nothing was pruned; no step needed room. `docker system df` showed
11.71 GB of images (99% reclaimable) and 8.46 GB of build cache throughout,
both left alone as the brief requires — the App Service and .NET SDK images
stay, and nothing in this job started a container at all.

---

## What the sweep found, before anything was edited

**No silent grant anywhere in the SAS family.** Checked all four of the
shapes the brief asked about:

| | state before the change | honest? |
|---|---|---|
| `sr=d` | 403 `SAS signed resource sr="d" is not implemented; Nimbus supports sr=b (one blob) and sr=c (one container)` | **yes** |
| queue service SAS | 403 `SAS token has neither a signed resource (sr) nor account fields (ss/srt)` | **no — misleading** |
| table service SAS | the same message | **no — misleading** |
| file service SAS | the service itself answers 501 | n/a |

Also swept, and all sound: `authorizeSAS` refuses a non-blob service by
name rather than ignoring the token; `authorizeAnonymous` refuses a
non-blob service by name, so omitting the credential is not a way past it;
and a SAS is decided in `service.go`, the one place every storage request
passes, rather than inside each handler. Expiry, start time, `sip` and
`spr` all live in `checkWindow` and `checkRequestBound`, which are reached
only once the shape and the signature are settled — so for queue and table
they were never reached, but the whole request was refused anyway.

**The one real defect was the MESSAGE**, and it is the expensive kind: a
real queue or table service SAS carries **no `sr` at all**, so the refusal
blamed a field the token is not supposed to have. Somebody reading it would
add an `sr`, which would then be refused as not implemented. The gate that
names the real reason — the service — was never reached, because
`parseSAS` rejected the shape first.

### Microsoft's pages, read in full

`create-service-sas` (read 2026-12-15) was the decisive one. Its `sr` table
has values for blob (`b`, `bv`, `bs`, `c`, `d`) and, in a separate Azure
Files section, `f` and `s`. **There is no `q` or `t` value, and the queue
and table sections do not mention the field.** The per-service permission
tables, the string-to-sign layouts, the `startpk`/`endpk` constraint table
and the "can't grant access to" list all come from that page and are quoted
verbatim in the code.

### The layouts, settled by oracle

Reproduced offline from the account key against real tokens, trying the
documented candidates in turn, before a line was written:

```
QUEUE   8 fields, no trailing newline
        sp|st|se|/queue/{account}/{queue}|si|sip|spr|sv
TABLE  12 fields, no trailing newline
        sp|st|se|/table/{account}/{table}|si|sip|spr|sv|spk|srk|epk|erk
```

Two independent clients agree on each, **at two different service versions
apiece** — four client/version pairs for two layouts, which is what rules
out a newer version adding a field:

| | az 2.90.0 | SDK |
|---|---|---|
| queue | `sv=2026-04-06` | azure-storage-queue 12.18.1, `sv=2026-10-06` |
| table | `sv=2019-02-02` | azure-data-tables 12.7.0, `sv=2019-02-02` |

So neither carries the `sr`/`sst`/`ses` fields or the five response-header
overrides the **blob** layout has. The table's four key-range fields are
present **even when unset** — Microsoft: "String-to-sign for a table must
include the additional parameters, even if they're empty strings" — which is
why the field **count** is the assertion: a trailing-newline check cannot
tell twelve fields from eight followed by blanks. The table name is
lower-cased in the canonical resource, which the page does state.

The three real tokens are now fixtures in `sas_test.go`
(`sasFixtureQueue`, `sasFixtureTable`, `sasFixtureTableRange`) and
`TestARealQueueOrTableSASVerifies` is what pins the layout — the other
tests build their own tokens with the same function they are testing, so
they cannot catch a layout error.

---

## What was built

### Per-service layouts and classifiers

`parseSAS` now takes the **service**, because a token's shape cannot be
judged without it: a blob service SAS always carries `sr`, and a queue or
table one carries none, so "neither `sr` nor `ss`/`srt`" could only be read
as malformed. `stringToSign` branches per service. `sasops.go` is new and
holds `queueSASOperation` and `tableSASOperation`.

**The letters are per service and share nothing**, because the same letter
means different things:

```
queue   r read metadata, properties and PEEK · a add · u update · p PROCESS
table   r QUERY · a add · u update · d delete
blob    …and p is PERMISSIONS here, r is READ
```

A single table keyed by letter would have to pick one meaning and would be
wrong on the other service — the CloudWatch-tag trap. **A peek is `r` and a
get is `p`, separated by one query parameter** (`peekonly=true`): reading
them alike would let a token holding `r` alone dequeue, which is the whole
difference between looking at a queue and consuming it.

### The "can't grant access to" list

Verbatim from the page: containers, queues and tables cannot be created,
deleted or listed; a queue cannot be cleared and its metadata cannot be
written. Expressed as a permission set no token can hold (`sasCannot`), so
one check in `checkPermission` covers the whole list and nothing has to
remember a second branch. The refusal quotes the list.

### The table key ranges

The table SAS's own mechanism, with no equivalent on any other service.
Both halves are enforced as Microsoft describes them:

> Table queries return only results that are within the range, and attempts
> to use the shared access signature to add, update, or delete entities
> outside this range will fail.

A **named entity** outside the range is 403. A **query** answers 200 with
fewer rows, because a query names no entity to refuse and refusing it would
error where the page says it should succeed. **Filtering the query is the
half that is easy to skip and silently wrong**: a token scoped to one
partition would otherwise read the whole table with nothing failing
anywhere — the `FilterExpression` trap on an authorization boundary.

Two halves cannot be decided where the token is: an **insert** names its
entity in the body, which only the handler has decoded, and a query names
none at all. The range rides on the request's **context** from the one
place that has the token to the one place that has the entities, and a
token with no range puts nothing there, so every other path is
byte-for-byte unchanged.

The comparison is Microsoft's own constraint table, so a range naming only
the partition keys bounds the partition and says nothing about the row, and
both ends are inclusive.

### `si` refused by name

Nimbus serves no Set Queue ACL or Set Table ACL, so a stored access policy
could never have been created for a token to name. Refused rather than
resolved to nothing: a policy resolving to nothing would silently supply no
permissions, so a token that deliberately omits `sp` because its policy
carries it would read as granting nothing — a refusal whose reason points
nowhere. The refusal names the ACL operation that would have created one.

---

## Teeth-checking

Sixteen injections, each **verified in effect** before its run (the harness
greps for the injected text and reports `BUILD FAILED -- proves nothing`
rather than a clean pass). Fourteen bit first time. The two that did not:

- **`si` resolving to nothing** reported no teeth, and it was a **weak
  test**: the token carried no `sp`, so `checkPermission` refused it for an
  entirely different reason and the test passed either way. It carries a
  permission now, asserts the ACL operation is named, and has a control
  checking the same token *without* `si` is accepted.
- **The compound key comparison** reported no teeth and was a **missing
  case**: the fixture's entities were `a/1`, `m/5` and `z/9`, so no entity
  sat in the start partition *below* the start row and a partition-only
  comparison gave the same answer for all three. Adding `a/0` and `m/6`
  made both halves bite. Same shape as the blob index's `@container`-only
  predicate a day earlier — the case that distinguishes two readings has to
  be constructed deliberately.

Two of my own tests also failed for a reason that turned out to be **the
server being right**: a token signed for `q1` used on `q3`, and one signed
for `t1` used on `/Tables`, each fail the SIGNATURE first, because the
canonical resource names the queue or table. Each test now signs for the
resource its own request addresses, and says so.

---

## Live proof, all on 2026-12-15

**Real az-minted tokens** against a live server:

```
QUEUE   r reads metadata 200 · a cannot 403 · r peeks 200
        r cannot dequeue 403 -> sp="r" and get messages needs p
        p dequeues 200
        raup cannot delete the queue 403 -> A service SAS cannot grant
          deleting a queue. Microsoft's own list: …
        raup cannot clear it 403
TABLE   r queries 200 · a cannot query 403
RANGES  spk=a srk=1 epk=m erk=5 over five rows -> the query returns
          exactly ['a/1', 'm/5']
        a/1 200 · a/0 (below srk) 403 · m/6 (above erk) 403 · z/9 403
```

**Both SDKs — 13/13 assertions**: azure-storage-queue 12.18.1 (`r` reads
properties and peeks, cannot dequeue; `p` dequeues; no combination of
letters deletes the queue) and azure-data-tables 12.7.0 (`r` queries all
five rows, `a` cannot; a ranged token's query is filtered to the two
in-range rows; an in-range entity reads; the three out-of-range reads and an
out-of-range **insert** all refused).

**Controls, unchanged**: a blob SAS reads, a container SAS lists, an account
SAS lists containers, the `f` letter finds blobs by tags, `x-ms-if-tags`
still needs `t` in addition (403 with `sp=r`, 200 with `sp=rt`) — that last
is yesterday's work and this job must not undo it — and `sr=d` is still
refused by name.

**A `--persist` restart**: every queue and table check above answers
identically afterwards.

**Terraform**: `examples/terraform/azure-storage` applied, planned clean
(`-detailed-exitcode` 0) and destroyed (4 resources);
`examples/terraform/azure-storage-sas` the same (6 resources). `examples/`
was reverted afterwards, because `terraform init` rewrites the lock files
for macOS only.

### Two client traps found on the way

- **`az storage queue generate-sas` needs a CONNECTION STRING**, where the
  table and blob commands take `--account-name`/`--account-key`. With the
  flags it fails inside az: `ValueError: Unable to determine account name
  for shared key credential` — the same `.blob.core.` host parsing that
  breaks `generate-sas --as-user`, because the queue client derives the
  account from the endpoint.
- **`timeout` is not on macOS.** A `terraform destroy` wrapped in it did not
  run at all (`(eval):1: command not found: timeout`), and everything after
  the `&&` was skipped — so the stack was left standing and an earlier draft
  of this handoff would have claimed a destroy that never happened. Caught
  by reading the output rather than the exit status; the destroy was run
  again and really did report `Destroy complete! Resources: 6 destroyed.`
  Use `gtimeout`, or nothing.

---

## Checks

`gofmt -l .` clean · `go vet ./...` clean · `go test ./...` clean ·
`go test -race ./internal/azure/storage/` clean ·
`node --test 'test/ui/*.test.js'` 123 pass, 0 fail ·
`go test ./internal/core/` ok, so the ROADMAP head counts match
(**126 Shipped, 43 Known limits, 1 Intake**).

## CI

Both pushed runs are **green**, read on their own `headSha`:

- `e5c9a04` (code + docs) — run `49723523622`, **30 jobs, 0 failed**.
- `1909632` (handoff, docs-only) — run `49723721811`, **30 jobs, 0 failed**.

Neither showed the `steps=0` macOS cancellation, the closed-pipe chain, or
the Windows `waitSettled` failure.

### A method error in the PREVIOUS job's CI report, found here

While waiting, `gh run list` showed `c72eb31` — the last commit of the
TagsPredicate job, "Handoff: record the CI results" — as **failure**. That
job's report called CI green on the strength of the two runs that existed at
the time (`49713681179` and `49714177643`) and never looked at the run for
the commit pushed after them. That is the exact mistake this brief warns
about, and it is recorded here rather than left as luck.

The conclusion survives: the job was `terraform azure-aks (k3s)` with
`steps=12` — so it really ran, not a no-runner cancellation — and the log
reads

```
Error response from daemon: failed to resolve reference
"docker.io/library/alpine:3.20": failed to authorize: failed to fetch oauth
token: Post "https://auth.docker.io/token": read tcp
10.1.0.68:57076->172.64.144.78:443: read: connection reset by peer
```

— an image pull failing before Nimbus runs, on a docs-only commit that could
not have caused it. Rerunning that job alone made run `49715811489`
**success**.

**And the entry for it was not in the repo.** The brief described Docker Hub
auth outages as a known non-failure already recorded in ROADMAP's `## Reading
CI`, and a draft of this handoff repeated that; checking the file found four
known reds there and none of them this. It is recorded now, with this
occurrence's own text — note that the shape usually quoted is a **504** and
this one was a **connection reset** on the same `auth.docker.io/token`
endpoint, which is the same cause and a wider symptom than "504" suggests.
The same edit corrects that section's prose, which said "the three reds
below" above four of them.

---

## What remains

### `sr=d`, split out — with its measurement

**It is not an ADLS Gen2 feature, and the brief's framing was contradicted
by the measurement.** Microsoft's `sr` table says nothing about a
hierarchical namespace in the `d` row — the only HNS mentions on
`create-service-sas` are the `e`, `o` and `p` permission letters. And a real
token from `az storage fs directory generate-sas` **verifies against the
ordinary blob string-to-sign**, 16 fields, with the canonical resource
`/blob/{account}/{container}/{dirpath}` and **`sdd` not among the signed
fields** — reproduced offline from the account key:

```
r||2026-12-16T06:40Z|/blob/stsas/docs/d1/d2||||2026-04-06|d|||||||
```

The page's own layouts imply the `sdd` part ("The string-to-sign format for
authorization version 2020-02-10 is unchanged") and the signature proves it.
So `sr=d` is a **prefix-scoped container SAS**, and the work is: accept
`sr=d` in `parseSAS`, require `sdd` as a non-negative integer, sign the
directory path as the resource, and scope the token to blobs beneath that
prefix.

**What makes it its own job is not size but two design choices.** Nimbus has
no directories, so "directory" becomes a name-prefix convention; and because
`sdd` is unsigned a client may change it freely, so it cannot be trusted as
a scope and must be checked against the path. Both are decisions rather than
transcriptions, which is why it was split rather than squeezed in. Measured
at **0.5 sessions** and recorded in `docs/ROADMAP.md` under Intake.

Today it is refused by name and accurately, which is the state the brief
said an honest refusal should reach.

### The file service — a Known limit, not work

Nimbus serves the file service's `restype=service` properties document —
azurerm reads it alongside the blob and queue ones and will not finish an
apply without it — and answers 501 `FeatureNotYetImplemented` for every
other file operation. So a SAS classifier there would be deciding about
shares, directories and files that do not exist, and the letters Microsoft
documents for them would govern nothing. The gap is the file service itself;
a SAS over it would be the authorization half of a feature whose other half
is absent.

### Update Message

**Nimbus does not serve it.** `PUT /{queue}/messages/{id}` answers 400
"Unsupported message operation", because `messageOp` handles POST, GET and
DELETE only. Measured while writing the test for it. The operation is
**classified anyway** — `u` with `p` in addition — because the classifier
fails closed, so an Update Message added later would otherwise be refused to
everybody holding a SAS, which is the shape this project has now hit three
times. The letters are therefore asserted against the classifier rather
than driven through `Serve`, and the test also asserts the path really is
unserved, so nothing above it claims otherwise. If it is ever served, that
test says to drive it through `Serve` instead.

### One accepted limit

A queue or table token used on the **wrong** queue or table fails the
SIGNATURE rather than a scope check, so the message is about the signature.
That is correct — the canonical resource names the queue — and it is the
same limit `sr=b` has for the same reason: the only evidence of the intended
scope is the signature that just failed.

## What is next

`docs/SHORTCOMINGS.md`, the shortcomings page, which every brief in this run
has put last of all. All five Azure residual jobs are now closed.
