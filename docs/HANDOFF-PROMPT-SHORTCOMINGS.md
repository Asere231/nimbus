# Handoff — the shortcomings page

Written 2026-12-16 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `142f97d`, local `main` was level with `origin/main`
(nothing to pull), and the tree was clean. The commits this session added
are `342ae6b` (the CLAUDE.md correction), `9eab7ed` (the page and its
guard) and the handoff commit itself; the exact head is in the final
report rather than written here before it existed, which an earlier
handoff got wrong by guessing a hash.

## What the job was

Docs only: write `docs/SHORTCOMINGS.md`, the page every brief in this run
deferred to last. Three categories, settled with Bryan on 2026-12-09:
deferred Intake items; Known limits with their decision, reason and
reopening condition; and findings reported and not fixed. Decisions stated
as decisions. Measured total first, then the breakdown.

## What was measured before anything was written

**There were already two files answering "what is wrong".** That is the
finding that shaped the page. `docs/LIMITATIONS.md` (333 lines) answers
what Nimbus **cannot** do — "closing it would break one of the project's
own rules, or the host will not allow it" — and `docs/ROADMAP.md`'s Known
limits subsection answers what it **chose not to** do. Spot-checking ten
subjects, about five of the 45 Known limits also appear in
LIMITATIONS.md, because a structural limitation and a decision not to
build can be the same fact read two ways. So a page that restated either
would be a third copy that drifts, which is the failure this repository
keeps finding in itself. The page **indexes** both instead, and carries
one line per entry.

**The counts, from the repo as it stands:**

- **Category 1, deferred work: 9 areas, 24 items.** ROADMAP's Intake is
  ONE entry with fifteen service sub-bullets, so the head count of "1
  under Intake" is correct and says nothing about how much is deferred.
  Nine sub-bullets still defer work (Key Vault, Storage tables, Cloud
  Run, Pub/Sub, S3, Cloud Storage, GCP OAuth, Lambda, EKS); five say
  "nothing outstanding" (Blob storage, Azure web sites, DynamoDB indexes,
  CloudWatch Logs, Policy evaluation); and one, SAS, holds two residuals
  that the brief placed in category 3. 24 counts a listed GROUP as one
  item — S3's nine forgotten bucket settings are one, Lambda's four event
  source mapping options are one — because the group is what somebody
  would pick up as a job. Counted as individual API surfaces it is nearer
  40. The page states that rule.
- **Category 2: 45 Known limits**, the count of top-level bullets in that
  subsection, by the same rule the existing head-count guard uses. Note
  one of the 45 does not begin with `**` ("Table `$filter` supports `eq`
  joined by `and`"), which matters for the counting rule and is why an
  injection against it bites.
- **Not one of the 45 states a reopening condition.** Grepped
  `reopen|revisit` over the section: zero hits. That is what the page
  adds, and it is the reason the page is worth having rather than being a
  table of contents.
- **Category 3: 8 findings.** Enumerated below.

**Every "found and not fixed" line in the CHANGELOG was checked and is
historical.** Five such lines exist; each is a dated record inside its own
release entry and each has since been closed — the GCE instance verbs
(fixed 2026-12-10), the two permission names (2026-12-11), `key_ops`
server-side enforcement (2026-12-11), the GCP restart settling (fixed in
the same release), and the Viewer (Legacy) `getLogs` under-grant
(2026-12-11). A changelog recording what was true at a release is not
stale. Only a PRESENT-TENSE claim can be, which is how finding 8 was
caught.

## The eight findings in category 3

1. **A blob LEASE is unclassifiable for a SAS**, so
   `PUT /{container}/{blob}?comp=lease` is refused to every token.
2. **A blob SERVICE SAS can create and delete a container and read and
   write its metadata**, which Microsoft's service-SAS list forbids.
3. **Lease Blob keeps `w`** where Microsoft's row reads "Write (w) or
   Delete (d)" — a stated divergence.
4. **Key Vault hands a key or a secret out as the stored object**, which
   a write can change meanwhile. Read in the code, not reproduced.
5. **`newETag` is `time.Now().UnixNano()`**, so two blobs written in one
   nanosecond bucket share an ETag. **Verified still true this session**
   at `internal/azure/storage/blobdata.go:206`.
6. **No Postgres server runs** — an engine rather than a hook, recorded
   rather than faked. From the NovaBank IaC work, in CLAUDE.md.
7. **Windows cannot run two of the checks**, and neither is a Nimbus
   defect: `go test -race` needs cgo and there is no C toolchain, and az
   2.92.0 cannot mint a queue, table or directory SAS against Nimbus's
   hostname. Stated as **verification gaps**, which is what the brief
   asked for.
8. **A "still unfixed" that had been false for five days.** CLAUDE.md's
   GCE verb-permissions note ended "Still unfixed and recorded:
   `operations/{op}/wait` gives `compute.wait.create` and Cloud Storage's
   `b/{bucket}/iam` gives `storage.iam.list`". Both were fixed on
   2026-12-11, one day after the note was written; the correction landed
   in `docs/ROADMAP.md` (see its entry at the 2026-12-11 Shipped block)
   and nothing propagated it back. Found only because this page's
   measurement checked each claim against the code — nothing reads prose.

Findings 1–3 come from the account-SAS job on 2026-12-16 and are also
recorded under ROADMAP's Intake → SAS. Finding 4 is also under Intake →
Key Vault. The page says where each lives, so neither file becomes the
only copy.

## What changed

- `CLAUDE.md` — finding 8 corrected, in **its own commit** (`342ae6b`).
  The false sentence is kept as a quotation inside its correction, the
  same way `docs/LIMITATIONS.md` keeps the Azure Functions claim that
  expired in place: the genre is what the note is about.
- `docs/SHORTCOMINGS.md` — new. Total, then how to read it and what it is
  not, then the three categories, then what is deliberately not on it.
- `internal/core/shortcomings_test.go` — new, the guard.
- `docs/README.md` — a row in the "I want to…" table and an entry in the
  full set, or nobody would find the page.
- `docs/ROADMAP.md` — one paragraph in the head pointing at it, and the
  Shipped/Known-limits/Intake counts untouched.
- `docs/CHANGELOG.md` — an Unreleased entry.

## The page's own shape, and why

**Known limits are listed in ROADMAP's order**, so the two can be
compared line for line, rather than regrouped by subject — a regrouping
would be a judgement that cannot be checked. What is added per entry is
two things: a one-word **blocker** from a fixed vocabulary (*evidence*,
*ground rule*, *no client*, *architecture*, *by design*, *client bug*,
*curation*, *scope*, *shipped*), and the **reopening condition**.

**Every reopening condition is derived from that entry's own stated
reason.** Where the reason is "no Microsoft page gives the number"
(Azure's rotation minimums, the premium snapshot cap), the condition is a
page giving the number. Where it is "the standard library has no such
curve" (P-256K), the condition is the standard library gaining it. Where
the reason makes reopening impossible — a forged credential being
accepted, because an emulator refusing a credential for inauthenticity
would be checking something it issued — the condition says "never" and
why. **None is invented and none is a promise.** Eleven of the 45 say
"never" or "not applicable", which is itself information.

## How it is proven

**Test-first.** `TestTheShortcomingsPageCountsWhatTheRoadmapHolds` was
written before the page existed and failed on `no such file or
directory`. It checks four things: the stated Known-limits count against
ROADMAP's own section, counted by the same rule the head-count guard uses
so the two tests cannot disagree about what an entry is; that the number
of reopening conditions equals the number of Known limits; that the three
category headings are present; and that the page still points at both
files it indexes.

**Seven injections**, on a copy holding only `internal`, `cmd`, `go.mod`,
`docs`, `README.md` and `CLAUDE.md`, each confirmed in effect by the old
text's ABSENCE before its run. All bite:

| injection | what it proves |
|---|---|
| the stated count drifts to 44 | the count is compared, not parsed |
| one reopening condition removed | 44 of 45 is caught |
| category 3's heading renamed | a lost category is caught |
| every mention of LIMITATIONS.md removed | the page cannot stop indexing |
| the roadmap GAINS a limit | drift from the other side |
| the roadmap LOSES a limit | and the other direction again |
| the guard's counting rule tightened to `- **` | the rule matters: the one non-bold Known limit is dropped |

**Two of those are worth keeping in mind**, and both are recorded in the
test's own comments.

The reopening marker is counted over **collapsed whitespace**. The first
version counted the raw text and reported "38 reopening conditions for 45
Known limits" — seven rows were present and had merely wrapped across a
line break, splitting `| reopens:`. The fix was to the GUARD, not to the
prose: a guard that breaks on reflow teaches people to fight the
formatter.

The pointer check is **the weakest assertion in the file**, and its
comment says so. An injection that removed the comparison table's
LIMITATIONS.md link reported NO TEETH — correctly, because the page still
pointed at the file three other times, and the claim is "points at it",
not "points at it from a particular place". Removing every mention does
bite. A stronger claim would pin a layout nobody promised. This is the
distinction between a weak test and an injection that tests something the
test does not claim, and it was only visible by running both.

**Whole suite**: `gofmt -l .` clean, `go vet ./...` clean,
`go test ./... -count=1` all pass, `node --test 'test/ui/*.test.js'` 123
pass / 0 fail, and `go test ./internal/core/` green before each docs
commit — the head counts still match, and the Shipped/Known
limits/Intake numbers were not touched by this change.

## What was deliberately NOT done

- **No runtime code**, apart from the guard test. Nothing was built, no
  Known limit was re-decided, no Intake residual was closed.
- **WAF and Fraud are left out.** Both are named in briefs and appear in
  **no file in the repository** — grepped. They are Bryan's own queue
  rather than part of the record, so putting them on a page sourced from
  the repo would be inventing an entry.
- **The external sizing report was not re-counted.**
  `~/workspace/nimbus-triage/intake-measurement-report.md` exists (61,988
  bytes, dated 8 December 2026) and its figures — 60 sub-items at
  21.5–34 sessions, 14 closed — are cited as ROADMAP states them, with
  that provenance written on the page.
- **One claim checked and dropped as not a finding.** CLAUDE.md says
  `sprintf`'s `len(args) == 0` guard in `internal/gcp` is unreferenced.
  `internal/gcp/run.go:484` calls `sprintf` with an argument and
  `rest.go:31` calls it variadically, so the guard is reachable; the note
  is about a *dynamic format string* specifically, which is narrower than
  "unreferenced" and too marginal to put on the page. Mentioned here so
  nobody re-derives it.

## Housekeeping

- **Disk**: 7.4 GiB free at the start and 7.4 GiB at the end — a
  docs-only job moved nothing. `docker system df` showed 11.69 GB of
  reclaimable IMAGES, deliberately kept (the App Service and .NET SDK
  images stay, per the standing instruction), and 0 B of reclaimable
  build cache. `docker volume prune -f` reclaimed 0 B.
- **No containers were started** and `docker ps -aq` is empty.
- The teeth-check tree copy was deleted.
- `~/.nimbus/data.bak-20261216` is still Bryan's to keep or delete, from
  the Mac end-to-end session.

## CI on the pushed commit, and the one red

Run `49962252917` on `fb3a836` came back **failure**: 29 of 30 jobs
success, and `terraform azure-app (ACR + Key Vault + AKS)` failed at
`steps=11` with `ProvisioningFailed: only 0 of 1 nodes joined within
5m0s`. It is **not** one of the documented non-failures, so it was read
to the end rather than rerun past:

- The pushed diff holds **zero files that are not markdown or a
  `_test.go`** (`git diff --name-only 142f97d..fb3a836`), so the change
  provably cannot have caused it.
- It is **not** the Docker Hub auth shape: `rancher/k3s:v1.34.12-k3s1`
  pulled and completed in two seconds in that same job's log.
- Every other k3s job in the same run passed — `aws-irsa`, `azure-aks`,
  and the GCP ones.
- The same job passed on each of the five runs before it.
- The failed job was **rerun on the same commit and passed**, so it is
  intermittent rather than a regression. The rerun was evidence, not a
  verdict, and both results are stated here.

**It could not be diagnosed, and that is the useful part.** The refusal
names `docker logs nimbus-aks-aks-app-dev-d360d50f` and the workflow
never runs it, so the agent's own output is gone by the time the job
ends — the evidence the message asks for is exactly what CI does not
keep. It is recorded in `docs/ROADMAP.md` § Reading CI with all of the
above, deliberately WITHOUT a claim about the cause, and with the note
that the first thing a second occurrence needs is that log. Dumping the
cluster containers' logs on failure would make the next one answerable;
that is a change to `.github/workflows`, outside this docs-only job.

After that entry was added, CI was read again on the commit carrying it.

## What is next

Nothing is queued. The Azure residuals are closed, the end-to-end test
ran on both platforms, its last open defect is fixed, and the
shortcomings page — which every brief in this run deferred — is written.
The eight findings in category 3 are the obvious candidates, and the
first two are the only ones that are plainly work rather than a decision:
classifying a blob lease for a SAS, and deciding whether to tighten the
four container operations a service SAS should not reach. Both are
authorization paths and both narrow or widen what a token can do, so each
wants its own measured job rather than being tacked on.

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
copy of the tree. Prove it live with the real client where there is
anything to run, controls unchanged. Remove containers with `-v` and run
`docker volume prune -f` afterwards. Run `go test ./internal/core/`
before committing docs, as the project requires — the head counts must
still match. Commit test-first, one commit per change, push `main` only
at the very end, then read CI **on the commit you pushed**, checking the
`headSha`; the known non-failures are in `docs/ROADMAP.md` § Reading CI.
No secrets. Do not invent progress you did not verify.
