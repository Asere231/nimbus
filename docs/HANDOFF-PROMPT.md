# Handoff — Milestone 28, the enterprise offline contract

Paste this whole file as the first message of a fresh session on
`/Users/bryananeyrohernandez/nimbus` (branch `main`). It assumes nothing
from the previous conversation.

Read `CLAUDE.md` first, then `docs/ROADMAP.md`'s head and its `Later`
section. Follow the milestone workflow in CLAUDE.md: **plan first and wait
for approval before editing**, test before implementing, prove it with the
real client, and read CI on the pushed commit before calling anything
finished.

No secrets are in this file and none should be added to it. The storage
account key used while measuring lives only in the running server's memory
and in `/tmp`; regenerate it rather than reusing anything written down.

---

## The contract this milestone is judged against

Five points, agreed with the owner:

1. **Offline always.** No Nimbus code path may reach a real cloud or a
   network it does not control. DNS suffixes stay on `*.nimbus.localhost`.
2. **Coverage follows the study designs, not the service catalogue.** A
   type is built because a design needs it, not because Azure has it.
3. **Terraform tells the truth across a restart.** Apply, restart Nimbus,
   and the resource must still *work* — not merely still be listed. A
   clean `plan -detailed-exitcode` is the assertion, because it proves
   every field round-tripped exactly as sent.
4. **A missing type gets a bounded intake**, not an open-ended backlog.
5. **The documentation matches reality.** A claim with no test behind it
   will drift; an expired claim is a defect.

The recurring defect all three of this milestone's engineering items
shared: **Nimbus accepted something and then quietly did nothing with
it.** An apply succeeds, Terraform reads it back clean, and the thing the
configuration asked for never happens. That shape is worth hunting for
directly.

---

## What is DONE and verified (13 commits, `566011f`..`110c4b3`, pushed)

Every item below was proven against a real client, not only by unit test.

### A1 — a legacy filename could outvote the file that replaced it

`internal/fsname.Decode` is a percent-decoder, so a name written before
that package existed decodes to itself. The S3 store recovers a key from
its path, so legacy `Readme.txt` and encoded `%52eadme.txt` arrived as two
versions of one key **both carrying ordinal -1** ("current"), and the
winner was whichever `filepath.WalkDir` reached last — lexical order,
where `%` sorts before `R`, so the **legacy** file won. Measured: one
write, one restart, and the store served back the copy that had been
replaced.

Fixed by `reconcileLegacyNames()` in `internal/aws/s3store_disk.go`, run
first in `load()`. A legacy file **with** an encoded twin is removed; one
**without** is renamed. Azure's blob store is immune (it reads names from
a manifest, never from a path). Tests in `s3store_legacy_test.go`, both
branches teeth-checked. CI green.

### A2 — a Log Analytics workspace had one way in

Only a container app's console was ingested, so a query against the other
sources came back empty — indistinguishable from "nothing has been logged
yet". Three sources now fill one workspace, measured together on a live
server: `ContainerLogV2` 5 rows (AKS add-on), `AzureActivity` 3
(subscription-scope diagnostic setting), `CareLinkAudit_CL` 3 (Microsoft's
own documented Data Collector sample).

- `internal/azure/loganalytics_ingest.go` — the HTTP Data Collector API.
  Its signature signs the body's **length**, not its content, with the
  base64-**decoded** key.
- `internal/azure/diagnosticsettings.go` — was storable from the start and
  routed nothing. A GET is deliberately not collected.
- `internal/azure/aksmonitoring.go` + `k3s.Engine.PodLogs` — reads pod
  output through the Kubernetes API. `enabled: false` **decides**.

### A3 — Azure Functions: triggers that are not HTTP

An HTTP trigger needs no storage; a timer or queue trigger is built on it.
**Measured end to end through real azurerm**: the timer fires, the HTTP
trigger still answers, the host reports **zero** unhealthy components
where `AzureWebJobsStorage` was repeatedly unhealthy, the plan is clean,
the destroy leaves no container and no image. CI asserts the timer fires
(it fired after 1s on the Linux runner) and that no listener is retrying.

- **Blob leases** (`internal/azure/storage/lease.go`). A timer trigger is
  a distributed lock: the listener takes a lease on a blob under
  `azure-webjobs-hosts/locks/` before it will start. The lease **decides**
  — a second acquire is `LeaseAlreadyPresent`, a write without the id is
  `LeaseIdMissing`.
- **The connection string** (`internal/azure/functionapp.go`). azurerm
  builds it from the metadata storage suffix, which carries our port, and
  the .NET client validates that suffix as a DNS name and refuses the
  colon. Nimbus rewrites the **addressing** only, for every app setting.
- **A HEAD error must carry neither Content-Length nor Content-Type.**
  Zeroing the length alone was not enough: the .NET parser branches on the
  content type. Narrowly — only where the handler set no length itself,
  because a successful blob HEAD is Get Blob Properties and reports the
  **blob's** size there.

### A3(b) — an expired documentation claim

Azure Functions **run emulated on Apple Silicon now**. M21 measured the
opposite soundly; the image has changed (`sha256:5ba1aed559fb` →
`sha256:440baf2374e3`). Re-measured on macOS 27 / Docker Desktop 4.98.0:
applies, answers, timer fires, clean plan, clean destroy. "An amd64 host
is the requirement" had been copied into four places.

### The mistake worth reading before you touch leases

**The lease was first shipped NOT persisted, and that was wrong.** The
reasoning — a lease describes a live holder, so after a restart nobody
holds it — covered a restarted *host* and missed the case that happens:
with `--persist` the **container** outlives the Nimbus process, so the
holder is still running and renewing a lock the store forgot. Measured:
the host's renew is refused and **the timer stops firing permanently**,
while the apply reports success and the container sits plainly Up. The
unit test written alongside asserted the wrong behaviour confidently, so
it could only confirm the mistake — the bug needed a restart and a wait.

Both obvious answers are wrong. Restored verbatim, an infinite lease could
never be reclaimed if its holder died meanwhile. So a loaded lease is held
**on probation**: term restarted at load, capped at `LeaseProbation` (60s).
A live holder renews inside that; a dead one's lock frees itself. Proven
live both ways: stopped at 5 before, 7→8 within five seconds after, zero
renew refusals.

### Docs-truth items closed

- Two ROADMAP contradictions settled by measuring: `az bicep install` does
  **not** need a shell without `REQUESTS_CA_BUNDLE` — it needs one without
  a bundle trusting only the Nimbus CA, and `nimbus az register` writes a
  combined one (measured both ways via `az bicep list-versions`, which
  really leaves the machine). And an activity-feed sentence that collided
  with two correct entries.
- **0.28.0 is named Milestone 27.** It had shipped with no number, which is
  what let ROADMAP and CHANGELOG disagree about whether M27 existed.
  CLAUDE.md's "the minor version tracks the milestone number" is itself
  corrected: true to 0.20.0, broken at 0.25.0 (a backlog release), +1
  offset since. **Name the milestone in the changelog's prose.**
- M27 gets **no prompt file**, deliberately: composing one now would invent
  a document that never existed.
- A **Phase 6** table (M21–M28) — the tables stopped at M20.
- `Later` now has framing saying it holds three different kinds of thing.
- Fixed an unrelated pre-existing flake: `TestAFreshWriteReportsReconciling`
  raced its own provisioning goroutine and failed on the Windows runner.

---

## Where to pick up

### 1. Finish the `Later` restructure (the only half-done item)

62 entries, triaged per-entry in `docs/prompts/m28-triage-report.md`:
**~31 D (shipped — strike), 18 C (documented limits — keep as a limits
list, not a backlog), 12 B (intake)**.

Framing has been added that tells a reader the section holds three kinds
of thing. The **split itself was deliberately not applied**, because
misfiling an entry would put shipped work under "not built" and make the
docs worse. The triage's line numbers have **drifted** (this session
edited the file), so match entries by their bold title text, not by line.

Suggested end state: three labelled subsections; D entries' descriptive
content and their B sub-gaps preserved rather than deleted. The B
sub-gaps hidden inside D items are listed at the end of the triage report
and **must not be lost when striking** — e.g. Cloud Run scale-to-zero,
Pub/Sub ordering/DLQ/seek, GCS lifecycle expiry, OAuth scope enforcement,
EKS authorization, Lambda async retry, CloudWatch JSON filter patterns.

### 2. The B intake queue (12, build when a design needs one)

Line numbers are from the triage report and have drifted; the titles are
stable. `L415` container-app FQDN has one label so app names must be
unique across environments; `L548` the `.*` over-grant audit covers only
`setIamPolicy`; `L622` EKS/Lambda/k3s authorize the API call, not what is
behind it (token webhook answers `system:masters`); `L642` no real sshd;
`L663` AWS/Azure mint no instance credentials (GCP does, since M26);
`L938` DynamoDB index projections — a `KEYS_ONLY` index returns the whole
item; `L979` EKS Fargate / add-ons / access entries; `L1067` plan overlay
cannot resolve references into a **module call** (root_module only);
`L1078` a deployment waits for a nested deployment but not for every other
async resource; `L1161` Key Vault import / rotation / HSM; `L1268` blob
snapshots; `L1286` user-delegation SAS and stored access policies. Plus
`L292` — no Key Vault SDK harness (`test/storage-sdk` covers blob, queue
and table only).

### 3. Remaining M27 close-out bookkeeping

Items 1, 2, 3 and 6 of the triage's close-out list are done. What is left
is item 4's consolidation work and item 5, which is §1 above.

---

## Not verified / known open

- **The queue trigger is not in CI.** It was proven by hand (a signed Put
  Message; the handler logged `NIMBUS-QUEUE-FIRED body=hello-from-nimbus`
  and the host recorded `Executed 'Functions.queueproc' (Succeeded)`), and
  that rig has been torn down. Only the **timer** is asserted in CI. Adding
  a queue trigger to `examples/terraform/azure-functions` would close it —
  and per this project's own rule, a claim with no test behind it will
  drift.
- **Container leases are not implemented.** `PUT /{c}?restype=container&comp=lease`
  falls through to "Unsupported container operation". The Functions host
  does not need it; a client that leases a container would fail.
- **Lease probation across a restart is covered by a unit test and a live
  measurement, not by CI.** The CI functions job restarts Nimbus but checks
  only that the HTTP trigger answers afterwards; it does not check that the
  **timer keeps firing**. That is the exact bug that got through, so it is
  the most valuable CI assertion still missing. Add it.
- A stray `fntrig` container / `fntrig:v1` image and a `b2mj32f4j`
  background Nimbus may still be running on the machine; cleanup was
  refused by the permission classifier, so remove them by hand.
- CI: `566011f`..`cb9e590` are green except one `test (macos-latest)` job
  that was **cancelled with `steps=0`** — the documented hosted-runner
  queue timeout, not a defect; a rerun was requested. `70fa391` and
  `110c4b3` were still queued at handoff, so **check them**.

## How to run any of this

```bash
gofmt -l . && go vet ./... && go test ./... && go test -race ./internal/...
```

```bash
go build -o bin/nimbus ./cmd/nimbus && ./bin/nimbus start --clouds azure --persist
```

```bash
cd examples/terraform/azure-functions && terraform apply -auto-approve
```

The function app needs Docker and pulls
`mcr.microsoft.com/azure-functions/python:4-python3.11` (amd64 only,
emulated on Apple Silicon). `SSL_CERT_FILE=$HOME/.nimbus/certs/nimbus-ca.pem`
is what makes Terraform trust Nimbus on macOS and Linux; on Windows the
certificate store is the mechanism and `nimbus cert` prints the command.
