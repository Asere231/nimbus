# Handoff — seven Intake items closed by deciding, and what is left

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go (the main module is
stdlib-only) that serves Azure, AWS and GCP from one process, with a live
web visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform (azurerm, aws, google), `az`, `aws`, `gcloud`, `kubectl`,
`docker`, `ssh`. The owner, Bryan, studies enterprise cloud architecture
at work with NO network, which is why it exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 with
  an `## Unreleased` section at the top of `docs/CHANGELOG.md`.
- Mac checkout `/Users/bryananeyrohernandez/nimbus` — where Nimbus is
  developed and where CI is pushed from. Windows checkout
  `C:\Users\Bryan\Desktop\nimbus`, for verifying a finished change.
- **Read `CLAUDE.md` first.** It is the ground rules plus every protocol
  fact learned so far, long on purpose. The rules that matter most: the
  main module is stdlib-only; real clients are the spec; write the failing
  test first; check a test's teeth by injecting the bug it is meant to
  catch; prove it with the real client; never claim a step passed that was
  not run; an expired claim in the docs is a defect.
- `docs/ROADMAP.md` says what "finished" means (the five-point enterprise
  offline contract) and holds Shipped / Known limits / Intake.
- Build: `go build -o bin/nimbus ./cmd/nimbus`. The module floor is **Go
  1.24** (`crypto/mlkem`, for the SSH hybrid key exchange).
- Checks before finishing anything: `gofmt -l .`, `go vet ./...`,
  `go test ./...`, `go test -race ./internal/...`. A docs-only change still
  runs `go test ./internal/core/`, because the documentation guards live
  there.

## What the last session did

Two jobs, in order.

**1. The SSH key exchange is post-quantum.** `internal/sshd` offers
`mlkem768x25519-sha256` ahead of `curve25519-sha256`, which stays offered.
The module floor moved from 1.22 to 1.24 for `crypto/mlkem`, and CI's
`oldest supported Go` job moved with it and now asserts its own toolchain.
The full account is in `docs/HANDOFF-PROMPT-POST-QUANTUM-SSH.md`; read it
rather than re-deriving it. Two protocol facts from it are in `CLAUDE.md`:
K is written as an SSH **string**, not an mpint (the wrong choice works
about half the time — 4 of 12 real handshakes), and both halves of the
hybrid travel in **one** concatenated string split at fixed widths.

**2. Seven Intake sub-items are closed by DECIDING rather than coding.**
Docs only — no code changed, no test added, and every refusal and
unenforced limit is exactly what it was. They are in `docs/ROADMAP.md`
under Known limits with their reasoning, following the 0.25.0 precedent of
writing the argument down so it is not re-litigated:

- **HSM key types** (`keys.go:225-229`). There is no hardware module, and
  a key claiming HSM backing it does not have would misrepresent where its
  private half lives, which is the one thing the service is about.
- **P-256K / secp256k1** (`keystore.go:293-295`). The standard library has
  no such curve — the stdlib-only ground rule, the same blocker that
  closed `registry:2`'s bcrypt htpasswd route in 0.25.0. Hand-rolling the
  curve would be this project's first hand-rolled cryptographic primitive,
  for a curve no client here uses.
- **Cloud Storage V2 signing** (`signedurl.go:115-118`). Deprecated, and
  no client here emits it: `gcloud storage sign-url` produces GOOG4, which
  was the oracle that settled the GOOG4 layout.
- **SAS layouts older than a real client signs** — service versions before
  2015-04-05 (`sas.go:218-220`) and user-delegation versions before
  2026-04-06 (`delegation.go:282-285`). One entry for both, because they
  share one version ladder and one oracle. Conditional on evidence.
- **Azure's numeric rotation-policy minimums** (`rotation.go:37-39`). The
  numbers cannot be measured offline and a guessed minimum would refuse
  configurations Azure takes. Conditional on evidence.
- **A premium account's snapshot cap** (`snapshot.go:108`). Same blocker.
  The entry records the cap as "reported as 100, NOT verified here",
  because the entry's own point is that the number cannot be obtained
  offline — stating it as fact would be the drift the file warns about.

Counting: seven items, **six** entries, because the two SAS layouts are one
entry rather than two saying the same thing — Milestone 28's lesson is that
a claim stated twice is how one of them comes to be wrong. Known limits
went 23 → 29, the roadmap head count with it, and Intake's two top-level
entries are unchanged (the seven were nested sub-bullets).

Arithmetic, reconciled against the measurement report before it was
written: the three rule-blocked items were already sized **0, decide**, and
the four evidence-blocked ones carried 0.25 + 0.25 + 0.5 (the SAS set) +
0.25 = **1.25 sessions**. So the measured total falls from 21.5 – 34 to
about **20.25 – 32.75 sessions across the 53 sub-items that remain**. None
of the seven was entangled in a shared-work credit.

## What is left

**Nothing is in flight.** The repo is clean and pushed.

`docs/ROADMAP.md`'s **Intake** is two entries: the Azure container lease,
and one list of the residual gaps inside Shipped entries. **Intake is built
only when a study design needs one of them** — it is not a backlog to grind
through, and an empty-looking milestone is not a reason to start on it. Do
not start an Intake item unless Bryan asks for it.

The full sizing of all 60 sub-items lives OUTSIDE the repo, at
`~/workspace/nimbus-triage/intake-measurement-report.md` (2026-12-08). Four
of its findings are worth knowing before touching Intake, and none is
closed by the decisions above:

- `GET /cluster-access-policies` is unimplemented, so the four EKS access
  policies that DO work cannot be listed.
- An event source mapping silently DROPS `FilterCriteria`,
  `DestinationConfig`, `BisectBatchOnFunctionError` and
  `ParallelizationFactor` — not stored, not echoed. Whether the aws
  provider reads `filter_criteria` back is **unverified**; if it does, that
  is a permanent diff.
- Five settings round-trip cleanly and do nothing: Pub/Sub's
  `deadLetterPolicy`, Cloud Storage's `lifecycle` and
  `encryption.defaultKmsKeyName`, Cloud Run's `scaling` and
  `resources.limits`.
- Intake's "Policy evaluation … both stored, neither evaluated" is wrong
  about the trust policy: it IS evaluated for `AssumeRoleWithWebIdentity`
  and for EC2 instance credentials. The gap is plain `sts:AssumeRole` only.

Also outstanding, and not a code task: the NovaBank IaC repo at
`~/workspace/novabank-iac` is local-only (no remote). Its README holds four
results tables — Mac and Windows, 2026-12-03 and the 2026-12-08
re-validation. Both platforms passed on 2026-12-08.

## Rules for the next session

- Do not re-decide the seven items above. They are decided and the
  reasoning is in the ROADMAP; reopening one of the four conditional ones
  needs real evidence (a measured number, or a client that emits the old
  layout), not a second opinion.
- Do not re-run the NovaBank IaC validation: it passed on Mac and Windows
  on 2026-12-08.
- Do not re-do the stray `NUL` files fix
  (`docs/HANDOFF-PROMPT-NUL-FILES.md`), the post-quantum KEX
  (`docs/HANDOFF-PROMPT-POST-QUANTUM-SSH.md`) or anything in the "do not
  redo" list of `docs/HANDOFF-PROMPT-ARM-IDS.md`.
- No Postgres engine. No WAF. The Fraud service's fail-open vs
  fail-closed question is **undecided in the design** — do not invent an
  answer.
- Plan first and wait for Bryan's approval before editing. Ask rather than
  guess on anything a plan marks for him.
- If the work finds a real Nimbus bug outside the task, STOP and report it
  with the exact client call and response. Do not fix it unless it is a
  one-line test expectation.
- **Reading CI means reading the run on the commit you pushed.** `gh run
  list` shows several; check the `headSha`. The last session read a run on
  the commit before HEAD and called CI green, and the run on HEAD itself
  had two jobs red. Both were the documented non-failures, so the
  conclusion survived — but it was luck, not method. Then:
  `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed.
  Two known non-failures: `test (macos-latest)` sometimes `cancelled` with
  **`steps=0`**, which means the hosted runner was never allocated and no
  step ran (check the step count before blaming a change); and `terraform
  azure-functions` has a timer race where the step's grep for the host's
  record of an invocation can run before the host flushes its log — the
  container log shows `NIMBUS-TIMER-FIRED` while the step reports "the host
  did not record the timer invocation", and a rerun is the first fix, not
  a code change. `TestAnAppsFQDNSurvivesARestart` and
  `TestARelativeHomeIsAbsoluteInTheRunningServer` are FIXED — a new failure
  in either is a finding to investigate, not a flake to rerun.
- Usage: Bryan may set a usage guard on a job. `/usage` is a command the
  USER types; an agent cannot run it, so if a prompt makes a usage
  threshold a precondition, say so and ask for the figures rather than
  guessing at them.

## Your last step

Before you finish, generate a handoff prompt of your own the same way:
self-contained, assuming zero context, written to
`docs/HANDOFF-PROMPT-<TOPIC>.md` in this repo, committed, pushed, and
printed in full in the session. Include what you did, what remains, and
this same instruction. No secrets. Do not invent progress you did not
verify.
