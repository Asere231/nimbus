# Handoff — the azure-functions log-check "timer race", and the CLAUDE.md pointer

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

Two small CI items:

1. **The `terraform azure-functions` "timer race".** The job's step
   "apply, call the function, RESTART, destroy" sometimes failed with
   `::error::the host did not record the timer invocation` while the
   container log it printed showed the timer had fired. Its record was
   `docs/HANDOFF-PROMPT-FLAKY-TESTS.md`, run 47701731141, and it was
   described in `docs/ROADMAP.md`'s `## Reading CI` section as the grep
   running before the Functions host had written its `Executed` line. The
   proposed fix was to make the step wait for that line.
2. **The CLAUDE.md pointer.** `CLAUDE.md` kept its own copy of the
   `steps=0` fact (a macOS CI job cancelled because no runner was ever
   allocated) under the host facts, although the CI-section job had moved
   that guidance into ROADMAP's `## Reading CI`. The copy was to become a
   one-line pointer.

## The measurement, and what it corrected

The prompt's diagnosis did not survive measurement. From the log of run
47701731141, attempt 1 (job 146247074032, commit `521cb84`), read on
2026-12-10:

- The step runs under `set -euo pipefail`.
- The failing check was
  `docker logs "$C" 2>&1 | grep -q "Executed 'Functions.ticker' (Succeeded" || { ...error...; docker logs "$C" 2>&1 | tail -60; exit 1; }`.
- The error was logged at **21:08:44.93**. The last 60 log lines printed
  immediately afterwards contain
  `Executed 'Functions.ticker' (Succeeded, Id=27879135-..., Duration=61ms)`
  for the firing at **21:08:30** — the line had been in the log for about
  14 seconds. A later firing shows `Duration=5ms`.

So "the host had not yet written the line" cannot explain the failure. The
explanation that fits is **SIGPIPE under pipefail**: `grep -q` exits on its
first match, `docker logs` is still writing and dies of SIGPIPE, and with
`pipefail` the pipeline's status is the failure, so the `||` branch fires
with the match found. `CLAUDE.md` already records the same trap for
`cmd | grep | head`. This is inferred from that log, not reproduced in CI.
The mechanism was reproduced locally on the Mac with a stand-in `docker`
script that prints the matching line first and then 2 MB of filler: under
`set -euo pipefail` the pipe form reported the line missing in 20 of 20
tries, and reading the output into a file and grepping the file in 0 of 20,
while a genuinely absent line was still reported absent.

The same `docker logs ... | grep -q` shape appeared six times in that step
(the timer-fired loop, the ticker `Executed` check, the "was unable to
start" check, the queue-fired loop, the queueproc `Executed` check, and the
after-restart queue loop). In the `if docker logs | grep -q "was unable to
start"` check, a SIGPIPE makes the `if` false, so that check could
silently PASS a real listener failure — worse than a flake. The two loops
only retried, so they were harmless but used the same shape. One more
instance exists in the `terraform gcp-functions` job (`.github/workflows/ci.yml`
line 441, the `hello called for ci` check); it was left alone by decision.

## What was changed (approved by Bryan)

- **`63c59c6`** — `.github/workflows/ci.yml`, the one step only. Two shell
  functions are defined right after `C` is set: `logs_have PATTERN` writes
  `docker logs "$C"` to `$RUNNER_TEMP/functionapp.log` and greps the file;
  `logs_settle PATTERN` calls it once a second for up to 30 seconds. All six
  checks now use them: the four presence checks and loops use `logs_have`,
  and the ticker and queueproc `Executed` checks use `logs_settle`. The
  30-second deadline is about three periods of the 10-second timer schedule,
  against a measured gap of milliseconds between the handler's line and the
  host's `Executed` line. On expiry the step fails exactly as before — the
  same error and the last 60 log lines — so a dead host fails after 30 s
  rather than hanging, and what counts as a failure is unchanged. A comment
  in the step records the cause. (The `hello` check already grepped a file,
  `logs.txt`, and was not touched.)
- **`77ba04d`** — `docs/ROADMAP.md`: the `## Reading CI` entry was
  rewritten. It now says the failure was SIGPIPE under `pipefail`, not the
  host, with the timestamps above, the local reproduction, the fix, that a
  red there is now a finding rather than a rerun-first flake, and that the
  gcp-functions instance was left as it is.
- **`2dd924c`** — `CLAUDE.md`: the `steps=0` fact under the host facts was
  replaced by one line: "CI behaviour — a `steps=0` macOS cancel, the
  Windows readiness budget, the Functions log-check race — is in
  `docs/ROADMAP.md` § Reading CI." The fact itself is unchanged in the
  ROADMAP entry it points to.

No Nimbus code changed and no other workflow step changed. No CHANGELOG
line, since only CI and documentation changed; this handoff is the record.
`go test ./internal/core/` passed before the docs commits.

## What CI showed

Run **48698643687** on `2dd924c42d21cff53b3deb10078a244c54109a7d` (the
pushed HEAD, checked by `headSha`): **success, 30 of 30 jobs**. The job
`terraform azure-functions (Functions host, built image)` passed, logging
"the timer fired after 1s", "the queue trigger fired after 2s" and "the
queue trigger fired after the restart in 2s".

**What that proves, honestly:** the rewritten step works end to end on a
real runner. It does not prove the intermittent failure is gone — it was a
flake that failed occasionally, and one green run is evidence, not proof.
The stronger argument is structural: a file cannot SIGPIPE, so the fix
removes the failure class whatever the exact trigger was.

## What remains

Nothing from this job is outstanding. Open, and NOT done here:

- Line 441 in the `terraform gcp-functions` job
  (`docker logs ... | grep -q "hello called for ci"`) has the same shape.
  Whether that step runs under `pipefail` was not checked; it was left as
  it is by decision.
- Other `docker logs | grep -q` or `| head` pipes elsewhere in `ci.yml`
  were not audited beyond counting the `| grep -q` form (seven in all, six
  of them fixed here).

Not touched, by design: Nimbus runtime code, any other workflow step (the
Windows 120-second readiness fix included), the "reported and not fixed"
groups, every Intake item, `docs/SHORTCOMINGS.md`, and the "do not redo"
list in `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## The instruction for whoever picks this up

Read `CLAUDE.md` first and follow it: stdlib-only main module, real
clients are the spec, test first, check a test's teeth by injecting the
bug, prove with the real client, write only what was measured, never
claim a step passed that was not run. Run `go test ./internal/core/`
before committing docs. Read CI on the commit you pushed (match
`headSha`), and use `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`
to see what failed and how many steps ran; the known CI behaviours are in
`docs/ROADMAP.md` § Reading CI. Write a self-contained handoff at the end.
