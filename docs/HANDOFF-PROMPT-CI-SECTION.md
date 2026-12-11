# Handoff — CI entries out of Known limits

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

A docs-only reorganisation of `docs/ROADMAP.md`. Two entries describing
how CI behaves had been filed under "Known limits", whose head describes
them as "deliberate, each with its reason" limits of Nimbus. They are not
limits of Nimbus, so they were moved out, and the counts were made honest
again. No Nimbus code, no workflow and no client was touched.

The two entries:

1. **The macOS runner.** `test (macos-latest)` is sometimes `cancelled`
   with `steps=0`: the hosted runner was never allocated and no step ran.
2. **The Windows readiness flake.** `terraform examples (windows)` failed
   at "Start Nimbus" on run 48645228012 (head `828937a`) because its
   readiness wait (about 32 s) gave up roughly 0.3 s before the server was
   ready. Fixed in commit `af020d5` with a 120-second deadline on the
   Windows leg only (see `docs/HANDOFF-PROMPT-WINDOWS-READINESS.md`). That
   job is what put the entry under Known limits and flagged the placement.

## What the measurement found, and how it corrected the prompt

The prompt assumed ROADMAP already had a CI section holding the
documented non-failures. **It does not.** Measured on `f18b4f3`:

- The macOS entry was at line 3012 and the Windows entry at line 3035,
  both under `### Known limits`.
- The `steps=0` diagnostic also lives in `CLAUDE.md`, among the host and
  platform facts.
- The `terraform azure-functions` timer race was written nowhere durable:
  only in handoffs (first recorded in `docs/HANDOFF-PROMPT-FLAKY-TESTS.md`,
  run 47701731141) and in the instructions repeated in prompts.

The guard is `TestTheRoadmapHeadCountsWhatLaterHolds`
(`internal/core/roadmap_test.go`). Inside `## Later` it counts top-level
`- ` bullets under headings beginning `### Shipped`, `### Known limits`
and `### Intake`, and any other `## ` or `### ` heading stops the count.
It then requires the head's `**N entries under Shipped**`,
`**N Known limits**` and `**N under Intake**` to match. So a heading of
any other name is counted by nothing, and a new COUNTED subsection would
have needed the Go test changed, which a docs-only job should not do.

## What was changed

Commit `a46683e`, approved by Bryan:

- A new `## Reading CI` section at the END of `docs/ROADMAP.md`, after
  Intake and outside Later, so the guard counts nothing in it and the
  head's "three subsections" stays true.
- Its intro says what the section is (CI behaviour, not limits of
  Nimbus), and consolidates the rule for reading CI: read the run whose
  `headSha` is the commit you pushed, use `gh api
  repos/<owner>/<repo>/actions/runs/<id>/jobs` for each job's conclusion
  and step count, check the step count before blaming a change, and treat
  any other red as a finding.
- The macOS and Windows entries moved **word for word**. A line-level
  comparison of the diff showed every removed line reappearing except the
  head's count line; the "it is not a failure" framing already fit its new
  home, so nothing was reworded.
- A third entry for the `terraform azure-functions` timer race: the step
  polls for `NIMBUS-TIMER-FIRED`, then greps once for
  `Executed 'Functions.ticker' (Succeeded`, which the host writes after the
  handler returns, so the grep can run first and the step reports "the
  host did not record the timer invocation". It cites run 47701731141
  (commit `521cb84`), where the rerun passed, and says the workflow step is
  unchanged. Its source is the existing handoff and the step itself in
  `.github/workflows/ci.yml`; nothing new was measured for it.
- The head now reads 87 Shipped / **33** Known limits / 1 Intake.
- No CHANGELOG line: this moves words, not behaviour, and the Windows fix
  already has its CHANGELOG entry. This handoff is the record.

`go test ./internal/core/` passed before committing.

## What CI showed

Run **48694086193** on `a46683e560ac2c142d83eeb48c3d08b95e4abd23` (the
pushed commit, checked by `headSha`): **success, 30 of 30 jobs**. The
Windows job logged `nimbus ready after 4s` — a third post-fix startup
sample after 3 s (run 48689321505) and 4 s (run 48690733508).

## What remains

Nothing from this job is outstanding. Open, and NOT done here:

- The timer race itself is unfixed. Polling for the `Executed` line
  instead of grepping once would remove it, but that is a workflow change
  and needs its own plan and approval.
- `CLAUDE.md` still carries its own `steps=0` fact. It was left alone;
  whether CLAUDE.md should point at the new section instead is a separate
  decision.

Not touched, by design: Nimbus runtime code, the workflow, the "reported
and not fixed" groups, every Intake item, `docs/SHORTCOMINGS.md`, and the
"do not redo" list in `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## The instruction for whoever picks this up

Read `CLAUDE.md` first and follow it: stdlib-only main module, real
clients are the spec, test first, check a test's teeth by injecting the
bug, prove with the real client, write only what was measured, never
claim a step passed that was not run. Run `go test ./internal/core/`
before committing docs. Read CI on the commit you pushed (match
`headSha`), and use `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`
to see what failed and how many steps ran. Write a self-contained handoff
at the end.
