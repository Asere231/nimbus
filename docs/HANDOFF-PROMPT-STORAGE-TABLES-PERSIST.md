# Handoff — storage tables saved as they change

Written 2026-12-15 on the Mac, against `main` at `4ba39da`. Assumes zero
context: everything needed to pick this up is below.

## What this was

The first of five Azure residual jobs Bryan is clearing while studying
for AZ-104 (tables, Key Vault leftovers, web sites, blob leftovers, SAS
leftovers). Only the first was in scope.

**Azure storage tables were not saved as they changed.** With
`--persist`, a table or an entity written after the last blob, container
or queue write was lost over a restart. The gap had been *read in the
code* on 2026-12-12, when the same fault was fixed for queues, and
recorded under Intake as not yet measured with a client. This job
measured it, swept the family for the same shape, and fixed what it
found.

## Done

Two commits, pushed to `main`:

- `48969dd` — Save a storage table, and a service's settings, as they change
- `4ba39da` — Docs: storage tables saved as they change

### What was measured first, before anything was edited

Reproduced live with az 2.90.0 against a `--persist` server on a scratch
`--home`, with **a blob written FIRST as the control and the table
last** — this project's own rule that the write under test must be the
last one, because an earlier version of the blob measurement passed only
because a later upload saved the whole account by the way.

```
before restart:  az storage table list   -> orders
                 az storage entity show  -> 42
after restart :  az storage table list   -> (empty)
                 az storage entity show  -> ErrorCode:TableNotFound
                 az storage blob list    -> b.txt   (the control survived)
```

The blob surviving is what says the account was loading correctly and
only the tables were missing.

### The sweep, and the third gap it found

Every handler in `internal/azure/storage` was read **twice**: once for
the mutation vocabulary it uses (`PutBlob`, `CreateTable`,
`ServiceProps[`, …) and once for the **HTTP write verbs** it answers
(`MethodPut`, `MethodPost`, `MethodDelete`, `MethodPatch`, `"MERGE"`).
The two passes agreed, which is the point of doing both — the verb pass
cannot miss a mutation whose vocabulary you did not think to look for.

| Handler | |
|---|---|
| `table.go tablesOp` | **no persist** — create, delete table |
| `table.go entityOp` | **no persist** — insert, upsert, merge, patch, delete entity |
| `blob.go serviceProperties` | **no persist** — serves blob, queue, table *and* file |
| containerOp, blobOp, putBlob, putBlockList, putPageBlob, putAppendBlob, putPage, appendBlock, copyBlob, leaseOp, deleteBaseBlob, queueOp, messageOp | persist |

So **Set Service Properties had the identical gap**, and it was closed in
the same change as the same family. Measured: `az storage logging update
--services b --log rwd --retention 7` answered, read back as rwd with
seven days, and after a restart read `False/False/False` with no
retention.

Four things the sweep established are **not** gaps, each worth recording
so nobody re-checks them:

- The **model methods** on `Account`, `Container`, `Queue` and `Table`
  (`CreateTable`, `PutBlob`, `DeleteEntity`, …) correctly save nothing.
  Their *handlers* do. A sweep that does not filter to
  `func (h *Handler)` reports every one of them as a gap.
- **`$batch`** is not served for tables at all, so there was no batch
  path to fix. That is a genuine remaining gap and is now recorded under
  Intake (the Table SDK's `submit_transaction` needs it; every
  single-entity operation works and `az storage entity` drives them).
- The **file service** has no data plane — everything but service
  properties goes to `serveOther`, which is unimplemented — so service
  properties is all it had to lose, and that is now covered.
- **`userDelegationKey`** is a POST that derives rather than mutates, and
  its per-account secret is written when the account is created
  (`delegationSecret` is on disk before any other write), because
  `write` calls `a.secret()`, which creates it if absent. Nothing to fix.

### What was built

`Store.SaveTables(a)` and `Store.SaveServiceProps(a)`, siblings of
`SaveQueues`, each a one-liner over `write(a, false)`, each comment
carrying its date and what was lost before it. Six call sites: the five
mutating branches of `tablesOp`/`entityOp` (PUT, MERGE and PATCH share
one) and the `serviceProperties` PUT.

**No blob content is written**, which is the whole reason these are not
plain `Save`: an entity insert must not rewrite every blob of the
account. The bytes are already on disk, because every blob write path
saves. The tests plant a blob file on disk by hand and require its bytes
to be untouched afterwards — the load-bearing assertion the queue test
already had.

The machinery was otherwise complete: `write` had serialised `tables`
and `load` had read them since tables existed. **Only the Save calls
were missing, which is a gap no test of the serialisation can see** —
`TestASavedTableCarriesItsEntities` passes against the bug, because it
calls `SaveTables` itself. The tests with teeth are the ones that go
through the handler.

### Decisions, and whose they are

- **Siblings rather than one `SaveWithoutBlobs`.** Bryan's call, asked
  and answered: `SaveQueues` names its caller rather than what it does,
  and three such one-liners is the shape that drifts — but the names
  read at the call site, each comment carries its own date and
  measurement, and the brief said to fix tables the way queues were
  fixed.
- **The service-properties gap was fixed in-job**, not deferred, because
  it is the same family and the sweep found it.
- `$batch` was **not** built: it is a missing operation rather than a
  persistence gap, and out of this job's scope.
- `decodeEntity` requiring PartitionKey or RowKey **in the body** on an
  upsert, even when the path carries them, was left alone — existing
  behaviour, and what az and the SDK actually send.

### Teeth-checks

Nine injections, run with `-count=1` on a small copy of the tree
(`internal`, `cmd`, `go.mod`, `docs`, `README.md` — copying `examples/`
fills the disk). **Each was verified in effect before its run**: the
script asserts the pattern matched exactly once, rewrites the file, and
then re-reads it to confirm the old text is gone and the new text is
present, printing `injected=True` before running the test. It also
treats `build failed` as proving nothing. All nine bit, each naming the
right thing:

| Injection | What failed |
|---|---|
| create table: no save | `the table was not saved` |
| delete table: no save | `a deleted table came back` |
| insert entity: no save | `an inserted entity was not saved` |
| upsert/merge: no save | `a replaced entity was not saved` |
| delete entity: no save | `a deleted entity came back` |
| service props: no save | `blob service properties after a restart = ""` |
| `SaveTables` writes blob content | `a table's change wrote the account's blobs again` |
| `SaveServiceProps` writes blob content | `a service-properties change wrote the account's blobs again` |
| `write` reads entities without the table's lock | **DATA RACE** under `-race` |

The last one is how the concurrency test was shown to have teeth: it
would otherwise be a test that asserts nothing, and it catches the lock
removal as a real data race rather than as a failed assertion.

**The tests were written first and failed for the right reason.** The
first run failed to *build*, which proves nothing, so the two Save
functions were added before the handlers were wired — then the tests
failed on their assertions (`the table was not saved`, `blob service
properties after a restart = ""`), and only then were the six call sites
wired.

**One of my own tests was wrong, not the code.** The upsert, merge and
patch cases sent a body with no PartitionKey or RowKey, which
`decodeEntity` refuses with 400 — correctly, and that is what real
clients send. The test was fixed, not the handler.

### A mistake worth keeping

The disk-inspection script read the service-properties field as `props`,
taken from the Go field name. **The JSON tag is `serviceProperties`.** So
the script reported the field absent both before *and* after the fix: it
"confirmed" the gap for the wrong reason and then failed to confirm the
fix. What settled it in both directions was reading back **through the
client across a restart** — `az storage logging show` returning
`False/False/False` with no retention before, and `rwd`/7 after. A
persistence claim is settled by reading it back through the client, not
by reading the file: the file tells you nothing if you are looking at
the wrong key, and it looks exactly like the bug. Both facts are now in
`CLAUDE.md`.

### Live proof

Against a real `--persist` server on a scratch `--home`, az 2.90.0, with
a blob and a queue written first as controls and the writes under test
last each time:

```
after restart:  tables  : orders
                entity  : 42
                logging : rwd = True True True   days = 7
                blob    : b.txt        (control)
                queue   : q           (control)
                message : aGVsbG8=    (control)
```

And the deletes, which are the direction where a missed save resurrects
data, each made as the last write before its own restart:

```
entity deleted -> after restart: not found, and the table still there
table  deleted -> after restart: table list empty
```

### Checks

`gofmt -l .` clean, `go vet ./...` clean, `go test ./... -count=1` all
packages ok, `go test -race ./internal/azure/... -count=1` ok (azure
32.4s, storage 1.3s, deployments, keyvault), `node --test
'test/ui/*.test.js'` 123 pass / 0 fail, `go test ./internal/core/` ok
(the head counts) — run before committing the docs, as the project
requires.

Roadmap head counts: **120 Shipped** (was 119), **34 Known limits**,
**1 Intake**, all unchanged but the first.

### Disk

Free space on `/System/Volumes/Data`: **10Gi before, 10Gi after** (228Gi
total, 95% used throughout). Nothing needed deleting: the small tree copy
was 10M, no images were pulled, and no containers were started — this
job touches no engine. `docker system df` showed 16 images / 11.63GB and
0 containers / 0 volumes at the start, unchanged at the end. Emptying
Trash is Bryan's.

## What remains

**Four more Azure residual jobs**, each its own job and none started
here: Key Vault leftovers, web sites, blob leftovers, SAS leftovers.

**Then the shortcomings page**, `docs/SHORTCOMINGS.md` — last of all.

From this job specifically, one thing is recorded rather than fixed:
**`$batch` (the entity group transaction) is not served for tables**, so
a client that batches entity writes cannot. It is under Intake. It is a
missing operation, not a persistence gap, and was out of scope.

## CI

**Run 49563781024 on `4ba39da` is GREEN: all 30 jobs success**, read on
the pushed commit. `test (macos-latest)` shows `steps=13`, so it really
ran rather than being the `steps=0` no-runner cancel; the Azure jobs that
exercise what changed all passed — `terraform azure-functions (Functions
host, built image)`, which is the job that drives storage queues and
tables through a real Functions host, `terraform azure-containerapp`,
`terraform azure-keyvault`, `terraform azure-aks`, `terraform azure-app`,
`terraform azure-vm`, the `go-azure-sdk` and Azure SDK for Python
harnesses, and both `restart with --persist` jobs.

Read the run on the commit you pushed — `gh run list` shows several;
check the `headSha`. Known non-failures are in `docs/ROADMAP.md` §
`Reading CI`: `test (macos-latest)` sometimes `cancelled` with
**`steps=0`** (no runner allocated); the closed-pipe chain, after which a
new red from a pipe is a new shape to measure; the Windows `waitSettled`
failure seen once on 2026-12-11, recorded unmeasured — a recurrence is a
finding to measure, not a flake to rerun past; and Docker Hub auth
outages (`failed to fetch oauth token ... 504`), which fail image pulls
before Nimbus runs — rerun only the failed jobs.
`TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed** — a new
failure in either is a finding to investigate, not a flake to rerun.

## For whoever picks this up

Read `CLAUDE.md` first — the ground rules and every protocol fact so
far, including the two this job added. Follow it exactly, especially:
write only what was measured, and never claim a step passed that was not
run. Then `docs/ROADMAP.md` for the head counts and the Intake residual
list.

Work on the **Mac**, not on Windows: the Mac is where Nimbus is
developed, where this work was done and where CI runs from. Windows is
for verifying a finished change afterwards.

Measure before designing. Present the findings and the plan and wait for
approval before editing. Test-first, and check the first failure is an
*assertion* rather than a build error. Teeth-check every test with
`-count=1` on a small copy of the tree, and **verify each injection is
in effect before running** — an injection that did not apply, or did not
compile, reports a clean pass indistinguishable from a toothless test.
Prove each finding live with the real client, and for a persistence
claim read it back through the client across a restart rather than
inspecting the file. Make the write under test the **last** write.
Remove containers with `-v` and run `docker volume prune -f` after.
Check disk before starting (`df -h /System/Volumes/Data`, `docker system
df`) and report free space before and after. Push only at the very end,
then read CI **on the commit you pushed**, including a docs-only one.
Write a handoff, commit and push it, and print it in full. No secrets.
Do not invent progress you did not verify.
