# Handoff — the account SAS on queue and table

Written 2026-12-16 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `e216ba0`; local `main` was three commits behind
`origin/main` and was pulled with `--ff-only` before anything else. The
tree was clean. Head at the end is `0a4a1a8` (`Handoff: the account SAS
on queue and table`), with `9e06cb0` the fix and `6d76753` the docs.

## What the job was

One defect, carried open out of the Windows end-to-end test
(`docs/HANDOFF-PROMPT-END-TO-END-TEST-WINDOWS.md`, Finding 2): an
az-minted **account** SAS was judged as a **service** SAS on the queue and
table services and refused 403, while the identical token shape on blob
answered 200.

The handoff's diagnosis was right as far as it went — in
`internal/azure/storage/sas.go` the layout switch put the queue/table case
above the `hasAcct` case — and it was one quarter of the problem.

## What was actually wrong: four defects, plus two more in the sweep

All six were reproduced live with az 2.90.0 against a running server
before anything was edited, and all six are fixed.

**1. The layout switch was ordered wrongly.** `case svc == ServiceQueue ||
svc == ServiceTable` sat above `case hasAcct`, so a queue or table token
carrying `ss`/`srt` and no `sr` never reached the account branch. Measured:

```
az storage account generate-sas --permissions rl --services q \
    --resource-types sco --expiry <t> --account-name stacct --account-key <k>
→ se=...&sp=rl&sv=2026-04-06&ss=q&srt=sco&sig=...

blob  GET /?comp=list                  200   ← the control
queue GET /?comp=list                  403  Layout queue/2015-04-05
queue GET /q1?comp=metadata            403  Layout queue/2015-04-05
queue GET /q1/messages?peekonly=true   403  Layout queue/2015-04-05
queue GET /?restype=service&comp=...   403
table GET /Tables                      403  Layout table/2015-04-05
table GET /t1()                        403  Layout table/2015-04-05
table GET /?restype=service&comp=...   403
```

That arm's own comment read "An account SAS is caught by the hasAcct case
above, so reaching here means a token with no account fields either" —
and only the both-fields refusal is above it. **The false comment is the
evidence the order was never intended**, and it is why the bug survived
being read: anyone reading the branch is told the case cannot arise. The
general lesson is in CLAUDE.md: check a comment claiming a case is handled
elsewhere against the line numbers, because a switch is order-dependent
and prose is not.

**2. `sasForbidden` refused an account SAS too, and said so itself.**
Microsoft's "a service SAS can't grant access to" list was expressed as
`sasCannot`, a permission set no token can hold, and `checkPermission`
refused it **without regard to the token's kind** — so an account SAS,
which may perform every operation on that list, was refused by a message
reading *"Use an account SAS, or the account key."* Reordering the switch
would have left List Queues, Create/Delete Queue, Set Queue Metadata,
Clear Messages, Create/Delete Table and Query Tables all refused.

`sasOp` now carries `serviceCannot bool`, with the real letter and
resource type beside it; `checkPermission` takes the kind and refuses only
when `kind != sasAccount`. A **user delegation SAS counts as a service
SAS** there — Microsoft, on create-account-sas: "All of the operations
available via a service or user delegation SAS are also available via an
account SAS", so the availability runs one way.

**3. Every queue and table operation carried resource type `'c'`.**
`checkScope` reads `op.level` only for an account SAS, so nothing had ever
exercised it: List Queues was not service-level and a message was not
object-level. The letters and levels now come from Microsoft's own
per-operation tables on `create-account-sas` (fetched 2026-12-16), which
that page introduces as "the various APIs for each service and the signed
resource types and signed permissions that are supported for each
operation":

| operation | srt | sp |
|---|---|---|
| Get / Set Queue Service Properties | s | r / w |
| List Queues | s | l |
| Create / Delete Queue | c | c-or-w / d |
| Get / Set Queue Metadata | c | r / w |
| Put / Get / Peek / Delete / Clear / Update Message | o | a / p / r / p / d / u |
| Get / Set Table Service Properties | s | r / w |
| **Query Tables** | **c** | l |
| Create / Delete Table | c | c-or-w / d |
| Query / Insert / Update / Merge / Delete Entity | o | r / a / u / u / d |

**The row a guess gets wrong is Query Tables**: container level, where
List Queues and List Containers are both service level. The three
services do not agree about their own listing operation's resource type.

**4. Get and Set Service Properties were unclassifiable on both
services**, so the document Nimbus serves for all four was reachable by no
SAS at all — the blob classifier has had a `restype == "service"` case
since it was written, and neither of these did. A **documented conflict**,
and the choice is stated in the code: `Get Queue Service Properties` says
only "Only the storage account owner may call this operation" and has no
SAS section at all, while create-account-sas's queue table lists it as
Service (s), Read (r). The queue page carries one sentence where
`Get Blob Service Properties` carries a full Authorization section with
RBAC and SAS subsections, so it is read as stale and the page
specifically about the account SAS wins — which is what the blob
classifier already did with those same two sources. Marked
`serviceCannot`, so the owner-only reading still holds for a service or
delegation SAS.

**5. Create Container took `c` alone**, where Microsoft's row reads
"Create(c) or Write (w)". Measured live: an account SAS with
`--permissions w` was refused *"This SAS grants sp=\"w\" and create
container needs c (create)."* Create Queue and Create Table had the same
under-grant.

**6. Lease Container was unclassifiable**, so it was refused to every SAS
including the account one that may perform it — measured, *"Nimbus cannot
classify this operation for a SAS"*. The account-SAS page: "Lease
Container | Blob (b) | Container (c) | Write (w) or Delete (d)", with
`serviceCannot` because the service-SAS list says "Containers can't be
leased".

## The other Microsoft conflict, resolved the other way

`Find Blobs by Tags` at account level: its **own** REST page gives
`Service (s) | Filter (f)`, and `create-account-sas`'s blob table gives
`Object (o) | Filter (f)`. Nimbus keeps `s`, from the operation's own
page, because `GET /?comp=blobs` is structurally an account-root call —
and it was already `s` before this change, so nothing moved. Proven still
working live with `srt=s` + `sp=rlf` (200).

So **two conflicts resolved in opposite directions, each for a stated
reason**. That is the honest answer when the documentation does not agree
with itself, rather than picking one page as authoritative for
everything. Both are recorded in CLAUDE.md.

## What changed

- `internal/azure/storage/sas.go` — `case hasAcct` moved above the
  queue/table case; that case's comment corrected and the history put in
  it.
- `internal/azure/storage/sasauth.go` — `sasOp.serviceCannot`;
  `checkPermission(kind, op)`; the refusal text now names Microsoft's
  whole list; create container `cw`; a `comp == "lease"` case at container
  level.
- `internal/azure/storage/sasops.go` — `sasCannot` deleted;
  `sasForbidden(name, perms, level)`; the queue and table letters and
  levels from the table above; a `restype == "service"` case for both.
- `internal/azure/storage/sasaccount_test.go` — new, 9 tests.
- `internal/azure/storage/sasauth_test.go` — the pinned create-container
  letters go `c` → `cw`, and a container-lease row is added, both with
  the sourced quote beside them.

## How it is proven

**Tests, test-first.** The new file was written before any production
change and failed 35 subtests, with the blob control passing — which is
what said the fault was the queue and table paths and not the fixture.
Nine tests:
`TestAnAccountSASIsAcceptedOnQueueAndTable`,
`TestTheAccountStringToSignDoesNotDependOnTheService`,
`TestEachQueueAndTableOperationHasItsSourcedResourceType`,
`TestWhatOnlyAnAccountSASMayDo`,
`TestAUserDelegationSASCannotDoWhatOnlyAnAccountSASMay`,
`TestAnAccountSASServiceLetterIsCheckedOnEveryService`,
`TestEveryArmOfTheSASLayoutSwitchIsReachable`,
`TestAnAccountSASNamingAStoredPolicyIsRefusedAsAnAccountSAS`,
`TestCreatingAContainerTakesEitherCreateOrWrite`.

Note that `TestTheAccountStringToSignDoesNotDependOnTheService` asserts
something stronger than "two layouts": the account string-to-sign carries
`ss`, so it is ONE string whatever service the request addresses, and the
test passes the real service through to prove that rather than assume it.

**Seventeen injections**, on a copy of the tree holding only `internal`,
`cmd`, `go.mod`, `docs` and `README.md` (copying `examples/` has filled
the disk before). Every one printed "old text absent: confirmed" before
its run, and every one bit. The switch order, `serviceCannot` ignoring the
kind, `serviceCannot` never firing, message level back to `c`, entity
level back to `c`, Query Tables at service level, List Queues at container
level, queue service properties unclassified, table service properties
unclassified, create container `c` alone (twice, unit and request level),
create container `w` alone, container lease unclassified, create queue `c`
alone, create table `c` alone, the account layout made service-dependent,
and `ss` checked against a constant rather than the endpoint's service.

**Live, az-minted tokens, all three services.** A scratch server on
`--home <scratch>/acct`, a storage account created through ARM, the key
read from `listKeys`, and every token minted by
`az storage account generate-sas`. The eight calls that were 403 all
answer 200. Then, each with the narrowest token the table allows:

```
create queue   (sp=c srt=c)   201     create table   (sp=w srt=c)   201
create queue   (sp=w srt=c)   201     delete table   (sp=d srt=c)   204
set q metadata (sp=w srt=c)   204     lease container(sp=w srt=c)   201
clear queue    (sp=d srt=o)   204     create cont.   (sp=w srt=c)   201
delete queue   (sp=d srt=c)   204
```

**Controls, live and unchanged.** A blob service SAS still cannot lease a
container — 403 `AuthorizationPermissionMismatch`, *"A service SAS cannot
grant lease container"*, which is the one `serviceCannot` refusal a real
client can show (see the note below). `ss=b` on the queue endpoint and
`ss=q` on the table endpoint are both 403 `AuthorizationServiceMismatch`
naming the endpoint's service. Each of `srt=s`, `srt=c` and `srt=o`
refuses the two levels that are not its own, 403
`AuthorizationResourceTypeMismatch`. Through an `az`-minted container SAS:
put 201, get 200, snapshot 201, list blobs 200, delete with
`x-ms-delete-snapshots: include` 202. A blob-scoped SAS reads its own blob
(200) and is refused a container listing (403). Find Blobs by Tags at
`srt=s` 200.

**Whole suite**: `gofmt -l .` clean, `go vet ./...` clean,
`go test ./... -count=1` all pass, `go test -race ./internal/azure/...`
clean, `node --test 'test/ui/*.test.js'` 123 pass / 0 fail,
`go test ./internal/core/` green after each docs edit — the head-count
guard caught the Shipped count and it went 128 → 129.

## Two things a reader should not re-derive

**A service-level refusal on queue or table cannot be driven by a real
client.** `az storage queue generate-sas -n q1` signs the canonical
resource `/queue/{account}/q1`, and `GET /?comp=list` addresses the
account root — so the signature fails first and the refusal is
`AuthenticationFailed`, not the `serviceCannot` message. That is correct,
and it means the live run can prove only the account-SAS side of those
operations; the service-SAS refusal is proven by signing for the root
resource, which only a test can do. Lease Container is the exception,
because a container SAS and the container lease address the same resource
— which is why it is the one live `serviceCannot` proof above.

**Two live results that look like defects and are not.** A blob delete
answered 409 `SnapshotsPresent` — correct, the snapshot two lines above it
in the same control run. And a blob-scoped SAS answered 404 on `a.txt` —
the server is memory-only and the fixture had not been re-uploaded after
a restart; it answers 200 once it is.

## What was deliberately NOT done

Two residuals from the same sweep are under Intake in `docs/ROADMAP.md`
rather than fixed, because each changes behaviour on an authorization path
beyond what this job approved:

- **A blob LEASE is unclassifiable for a SAS.** `PUT
  /{container}/{blob}?comp=lease` is refused to every token — measured
  live under an `az`-minted container SAS carrying `rwdlc`. The blob-level
  classifier matches `comp == "metadata" || comp == "properties"` and not
  `lease`. It fails closed, which is the right direction, and Microsoft
  gives "Lease Blob | Blob (b) | Object (o) | Write (w) or Delete (d)", so
  a token should be able to. **This also corrects a claim made earlier in
  this session**: the plan said Lease Blob was under-granted at `w`, and
  it is not granted at all. Bryan's approval line read "Lease Blob w",
  written against that wrong claim, so nothing was changed there.
- **A blob SERVICE SAS can create and delete a container and read and
  write its metadata**, which Microsoft's service-SAS list forbids:
  "Containers, queues, and tables can't be created, deleted, or listed.
  Container metadata and properties can't be read or written." Those four
  operations carry real letters and no `serviceCannot`, where Lease
  Container gained one here. Tightening them NARROWS a service SAS, so it
  wants its own change rather than a passing edit.

One stated divergence inside the change: **Microsoft's row for Lease Blob
reads "Write (w) or Delete (d)" and Nimbus keeps `w`.** Bryan's approval
said `w`; it is recorded in the Shipped entry as a divergence rather than
left silent, and widening it to `wd` is one edit.

Also not done, as the brief said: the shortcomings page
(`docs/SHORTCOMINGS.md`), any other Intake residual, the Postgres engine,
the WAF, the Fraud decision.

## Housekeeping

- **Disk**: 7.4 GiB free at the start, 7.3 GiB at the end.
  `docker system prune -f` reclaimed 13.56 MB (the 11.69 GB of reclaimable
  IMAGES is deliberately kept — the App Service and .NET SDK images stay,
  per the standing instruction) and `docker volume prune -f` 0 B.
- **No containers were started** by this session, and `docker ps -aq` is
  empty. `docker volume prune -f` was run at the end regardless.
- The scratch server was stopped; the teeth-check tree copy was deleted.
- `~/.nimbus/data.bak-20261216` is still Bryan's to keep or delete, from
  the Mac end-to-end session.

## What is next

`docs/SHORTCOMINGS.md`, the shortcomings page, which every brief in this
run has deferred. The end-to-end test on both platforms is done and its
last open defect is closed, so nothing stands before it now.

## The standing instruction for the next session

Pull if needed before anything else: fetch `origin`, and if local `main`
is behind, pull with `--ff-only` — never a merge, never a force-pull,
never over a dirty tree. If local `main` has commits `origin` lacks, stop
and say so. Verify the tree is clean before starting. Check disk with
`df -h /System/Volumes/Data` and `docker system df`, and if space runs
low delete what is safe without asking (`docker system prune -f` and
`docker volume prune -f`, both WITHOUT `-a`, plus `uv cache clean`,
`go clean -cache`, `npm cache clean --force`,
`rm -rf ~/Library/Caches/*`); emptying Trash is Bryan's, and if it is
still short, stop and say what is big. Measure before editing and wait
for Bryan's approval on the plan. Write only what was measured, and never
claim a step passed that was not run. Test-first, teeth-checked with
`-count=1`, each injection confirmed in effect before its run, on a small
copy of the tree. Prove it live with the real client, controls unchanged.
Remove containers with `-v` and run `docker volume prune -f` afterwards.
Run `go test ./internal/core/` before committing docs, as the project
requires — the head counts must still match. Commit test-first, one
commit per change, push `main` only at the very end, then read CI **on
the commit you pushed**, checking the `headSha`; the known non-failures
are in `docs/ROADMAP.md` § Reading CI. No secrets. Do not invent progress
you did not verify.
