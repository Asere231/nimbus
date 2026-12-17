# Handoff — blob lease SAS and container service-SAS tightening

Written 2026-12-17 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `9cc1e35`, local `main` was level with `origin/main`
(nothing to pull), and the tree was clean. This session added `9466305`
(the fix) and `cd1fca6` (the docs), plus the handoff commit itself; the
exact head is in the final report rather than written here before it
existed, which an earlier handoff got wrong by guessing a hash.

## What the job was

The two findings the account-SAS sweep of 2026-12-16 left, recorded under
ROADMAP's Intake → SAS and as findings 1 and 2 of
`docs/SHORTCOMINGS.md`'s category 3: a blob lease was unclassifiable for a
SAS, and a blob service SAS could create and delete a container and read
and write its metadata. Both are authorization paths, so the brief asked
for a measured, test-first change, and for the whole blob classifier to be
swept while there — every operation's letter, level and `serviceCannot`
against Microsoft's tables, with each comment checked against the line
numbers.

## What was measured before anything was edited

Both findings reproduced live against a scratch server with az-minted
tokens:

```
container SAS rwdlc, lease a blob   403  "cannot classify this operation"
  control, read the same blob       200

service SAS, create container       201   <- Microsoft forbids
service SAS, set container metadata 200   <- forbids
service SAS, read container meta    200   <- forbids
service SAS, read container props   200   <- forbids
service SAS, delete container       202   <- forbids
```

**The lease question as the brief posed it — keep `w`, or widen to `wd` —
was a false choice, and the pages say so.** Three sources agree once read
carefully, all fetched 2026-12-16:

- `lease-blob`, Service SAS section: "Calling the `Lease Blob` operation
  using a SAS token delegated to a container or blob resource requires the
  **Write (w)** permission as part of the service SAS token."
- `lease-blob`, its own account-SAS table: "Lease Blob | Blob (b) |
  Object (o) | Write (w)" — `w` alone.
- `create-account-sas`: "Lease Blob | Blob (b) | Object (o) | Write (w) or
  Delete (d)^1^", with "^1^ The `Delete` permission allows breaking a
  lease on a blob or container with version 2017-07-29 and later".
- `create-service-sas`, the Delete row: "For version 2017-07-29 and later,
  the Delete permission also allows breaking a lease on a blob."

So **`w` permits every lease action and `d` additionally permits BREAK**.
A flat `wd` lets a delete-only token ACQUIRE a lease, which no page
grants — and that is exactly what `lease container` carried from the day
it was first classified (2026-12-16) until now. **The job that fixed one
over-grant introduced another in the same breath**, and the sweep is what
found it; `lease-container` carries the identical footnote.

**Finding 2 is settled per operation, not by reading the prose list.**
Each container operation's own page states which SAS kinds it supports:

| operation | its own page says | result |
|---|---|---|
| Create Container | "account SAS **only**" | `serviceCannot` |
| Delete Container | "account SAS only" | `serviceCannot` |
| Set Container Metadata | "account SAS only" | `serviceCannot` |
| Get Container Properties | "account SAS only" | `serviceCannot` |
| Get Container Metadata | "account SAS only" | `serviceCannot` |
| **List Blobs** | "supports **three types** of shared access signatures" | **untouched** |
| Get/Set Container ACL | **no SAS section at all** | Nimbus's choice |
| Lease Container | "account SAS only" | already correct |

The container-level Find Blobs by Tags is untouched too: it is not on the
forbidden list, and the find guide grants `f` at container scope to a
service SAS.

**Two more defects came out of the sweep**, neither in the brief:

- `put block` / `put blocklist` carried **`wac`** under a comment
  asserting "real Azure accepts add or create for them as well as write".
  `c` and `w` are sourced — their own pages split create from overwrite —
  and **`a` is sourced nowhere**: `create-service-sas`'s Add row reads
  "Add a block to an append blob", which is Append Block. Measured live,
  an `sp=a` token uploaded a block with **201**.
- `lease container`'s flat `wd`, above.

## Four Microsoft conflicts, one pattern

The operation's own page splits cases that `create-account-sas` flattens,
and it differs **in both directions**: Put Block's own page is WIDER
(it allows `c` for the create case where the table gives `w`), Lease
Blob's is NARROWER (`w` where the table gives "w or d"). So a letter taken
from the account-SAS table alone may be wrong either way, and a footnote
on either page can carry the whole distinction. That generalisation is now
a CLAUDE.md fact, because it is the thing that will matter next time.

The container ACL is the fourth conflict and resolves by what the pages
do NOT say: it is in neither SAS table, and `get-container-acl` and
`set-container-acl` have no SAS section at all, naming only Shared Key. So
there is no sourced letter for it anywhere. It is read as container
PROPERTIES — `r`/`w` at container level, `serviceCannot` — which is
**Nimbus's choice**, taken from the forbidden list's "Container metadata
and properties can't be read or written", and chosen over refusing it to
every SAS because that would lose `az storage container set-permission`,
which has no other route here.

## What changed

All of it in `internal/azure/storage/sasauth.go`:

- `leasePerms(r)` — one function, shared by the blob and the container
  lease, returning `wd` for a break and `w` otherwise, matched without
  regard to case. An unreadable or absent action takes the strict letter,
  because the action is what decides whether `d` is enough.
- A blob lease case at blob level, `level: 'o'`, with **no**
  `serviceCannot` — a service SAS may lease a blob, which is the whole
  difference from a container.
- `serviceCannot` on create container, delete container, set container
  metadata/ACL, read container properties/metadata/ACL, and (as
  belt-and-braces) list containers.
- `put block` / `put blocklist` from `wac` to `wc`.

Two existing tests changed deliberately rather than being weakened:
`sasauth_test.go`'s pinned `wac` rows became `wc` with the source quoted,
and `sasaccount_test.go`'s "lease a container with delete" case — written
by the 2026-12-16 job — **asserted the over-grant** and is corrected in
place, with the history in its comment.

## How it is proven

**Test-first.** `internal/azure/storage/saslease_test.go` was written
before the implementation and failed 41 subtests. Six tests: the lease
matrix (every action × `w`, `d`, `r`), the container lease's same letters,
the five container operations each with an **account-SAS control**, List
Blobs and container-scope Find Blobs by Tags staying available, Put Block
taking `c` or `w` and not `a`, the whole classifier as a sourced table,
and an unreadable lease action taking the strict letter.

**Seventeen injections**, on a copy holding only `internal`, `cmd`,
`go.mod`, `docs`, `README.md` and `CLAUDE.md`, each confirmed in effect by
the OLD text's absence before its run. All bite.

**The harness had a bug worth recording.** Its absence check was
`grep -qF -- "$OLD"`, and **grep matches per LINE**, so a multi-line
pattern is treated as one pattern per line and a single surviving line
reads as the whole block surviving. Two injections reported NOT IN EFFECT
for that reason when they were in effect. The check is a Python substring
test now. This is a fifth form of the "an injection that proved nothing"
trap after the restore-before-running one, the `-run` pattern that matches
no test, the injection that does not compile, and the deletion verified by
the new text's presence.

**Live, with az-minted tokens** against a scratch server:

```
sp=w acquire 201   renew 200   change 200   release 200   break 202
sp=d acquire 403   renew 403   change 403   release 403   break 202
sp=r acquire 403   renew 403   change 403   release 403   break 403
```

and:

```
OPERATION                  service SAS   account SAS (control)
create container           403           201
set container metadata     403           200
read container metadata    403           200
read container properties  403           200
set container acl          403           200
read container acl         403           200
lease container            403           201
delete container           403           202
list blobs                 200  (stays)
find blobs by tags         200  (stays)

put block / put block list: sp=w 201/201  sp=c 201/201  sp=a 403  sp=r 403
```

**Controls unchanged**: plain put (201), get (200), snapshot (201), set
blob metadata (200), an `az` blob lease acquire (returns an id), delete of
an unleased blob (202), delete of a leased blob (412 `LeaseIdMissing`
without the id, 202 with it), `az storage blob upload` and `download`
(round-trips "hi"), `az storage container list` and `blob list`. And
`examples/terraform/azure-storage`: apply, `plan -detailed-exitcode`
exit **0**, destroy 4 — which is the control that matters most here, since
azurerm creates a container through ARM and writes a blob with Shared Key,
so `serviceCannot` must never touch it.

**Whole suite**: `gofmt -l .` clean, `go vet ./...` clean,
`go test ./... -count=1` all pass, `node --test 'test/ui/*.test.js'` 123
pass / 0 fail, and `go test ./internal/core/` green before each docs
commit.

## The docs, and the guard

`docs/SHORTCOMINGS.md`: category 3 from eight findings to five, total
from 77 to 74. Three closed — findings 1 and 2, and finding 3 (Lease Blob
keeping `w` where the row read "w or d"), which the per-action letters
**settle** rather than widen.

`internal/core/shortcomings_test.go` gains
`TestTheShortcomingsPageAddsUp`. The original guard compared only the
Known-limits claim, so a stale total or a stale category-3 count would
have sat there unnoticed — the exact drift the page exists to record about
other files. It now checks the breakdown adds to the total, and that the
numbered entries under category 3's own heading match the claimed number.
The deferred-work count is deliberately NOT checked: it counts a listed
GROUP as one item by a judgement the page states in prose and no test can
make. Numbers are read over collapsed whitespace, for the same reason the
reopening-condition count already is.

**Stated plainly: the page was corrected before the guard was written, so
the guard never failed on the real defect.** Injection 14, which restores
the stale 77/8, is the equivalent evidence, and three more bite (the total
alone, the claim alone, a dropped entry).

ROADMAP: a Shipped entry, the count 129 → 130, Intake's SAS sub-bullet
back to nothing outstanding. CHANGELOG: an Unreleased entry, and the
shortcomings entry above it now says 77 "at the time" with 74 in
parentheses, so the record stays true without being rewritten.

## Housekeeping

- **Disk**: 7.5 GiB free at the start and **7.0 GiB at the end** -- about
  half a gigabyte to Go's build cache (4.2 GB now) and the Terraform plugin
  cache (1.2 GB), both of which this job's test and apply cycles grew. An
  earlier draft of this line said 7.4, which was the reading taken before
  the last two commits; the final figure is the one that counts, and
  correcting it here rather than leaving it is the point of the rule about
  stale claims. `docker system
  df` showed 11.69 GB of reclaimable IMAGES, deliberately kept (the App
  Service and .NET SDK images stay, per the standing instruction), and
  8.46 GB of build cache with 0 B reclaimable. `docker volume prune -f`
  reclaimed 0 B. Nothing needed deleting.
- **No containers were started** by this job and `docker ps -aq` is empty.
- The scratch server was stopped and the teeth-check tree deleted.
- `examples/terraform/azure-storage/terraform.tfstate` was removed before
  the Terraform control and left absent. It is **gitignored** and it held
  **zero resources** when it was removed (checked, not assumed), so
  nothing was lost; a copy is at the scratchpad path below until a reboot
  clears it.
- The scratch home reuses the **trusted** CA, copied from
  `~/.nimbus/certs/`, because azurerm on macOS verifies through the
  keychain and ignores `SSL_CERT_FILE` — the CLAUDE.md fact. Copy
  `nimbus-ca.pem` and `nimbus-ca-key.pem` (note the `-key` spelling, not
  `nimbus-ca.key`) and delete `nimbus-server.pem` and
  `nimbus-server-key.pem` so they reissue.
- `~/.nimbus/data.bak-20261216` is still Bryan's to keep or delete, from
  the Mac end-to-end session.

## What is next

`docs/SHORTCOMINGS.md`'s category 3 now holds five, and none is plainly
work: two are decisions (the `newETag` nanosecond collision, judged not
worth a change; no Postgres engine), one is read-in-code and not
reproduced (Key Vault handing out the stored object), one is a pair of
Windows verification gaps that are not Nimbus defects, and one is the
CLAUDE.md claim already corrected. ROADMAP's Intake → SAS is empty.

The one thing this session names and does not do is the CI workflow
log-dump: a `terraform azure-app` job failed on 2026-12-16 with
`only 0 of 1 nodes joined within 5m0s` and could not be diagnosed, because
the refusal names `docker logs <container>` and the workflow never runs
it. Dumping the cluster containers' logs on failure would make the next
occurrence answerable. That is a change to `.github/workflows`, and it was
outside both this job and the one before it.

## The standing instruction for the next session

Pull if needed before anything else: fetch `origin`, and if local `main`
is behind, pull with `--ff-only` — never a merge, never a force-pull,
never over a dirty tree. If local `main` has commits `origin` lacks, stop
and say so. Verify the tree is clean before starting. Check disk with
`df -h /System/Volumes/Data` and `docker system df`, and if space runs low
delete what is safe without asking (`docker system prune -f` and
`docker volume prune -f`, both WITHOUT `-a`, plus `uv cache clean`,
`go clean -cache`, `npm cache clean --force`,
`rm -rf ~/Library/Caches/*`); emptying Trash is Bryan's, and if it is
still short, stop and say what is big. Measure before editing and wait for
Bryan's approval on the plan. Write only what was measured, and never
claim a step passed that was not run. Test-first, teeth-checked with
`-count=1`, each injection confirmed in effect before its run — by the OLD
text's ABSENCE, checked in a way that handles a multi-line pattern — on a
small copy of the tree. Prove it live with the real client, controls
unchanged. Remove containers with `-v` and run `docker volume prune -f`
afterwards. Run `go test ./internal/core/` before committing docs, as the
project requires — the head counts must still match. Commit test-first,
one commit per change, push `main` only at the very end, then read CI **on
the commit you pushed**, checking the `headSha`; the known non-failures
are in `docs/ROADMAP.md` § Reading CI. No secrets. Do not invent progress
you did not verify.

## CI on the pushed commits

Three runs, all read on the commit they were pushed on:

- `9466305` and `cd1fca6` went out together as one push, so the run on
  **`cd1fca6`** (`49971930736`) is the one that covers the fix: **29 of 30
  jobs success**, with `terraform azure-containerapp` failing at `steps=12`
  in its "Docker and the app images" step -- `unknown: failed to copy:
  httpReadSeeker: failed open: unexpected status from GET request to
  https://registry-1.docker.io/v2/library/redis/blobs/sha256:...: 502 Bad
  Gateway`. A Docker Hub outage, before Nimbus starts.
- **`c7f5788`** (the handoff, `49972282374`): **30 of 30 success**, which
  includes the same `terraform azure-containerapp` job. That is what
  settled the one above without a rerun -- a later run over the same tree
  plus docs is cheaper evidence than rerunning the failed job, and it is
  stronger, because it is a fresh pull rather than a retry of one.
- **`97b4521`** (the § Reading CI entry below): **30 of 30 success**.

The outage shape was already documented at `auth.docker.io/token`; this
occurrence hit the LAYER host instead, after several layers of the same
image had already downloaded, which reads nothing like an auth failure. One
sentence was added to `docs/ROADMAP.md` § Reading CI saying to match on
`docker.io` and on the step being the image pull rather than on the endpoint
or the status, and recording that a later run covering the same job is the
cheaper answer. That is `97b4521`, its own commit.

Scratchpad for this session (cleared by a reboot):
`/private/tmp/claude-501/s/352343293704/scratchpad/lease`
