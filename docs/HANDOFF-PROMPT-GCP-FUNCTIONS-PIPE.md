# Handoff — gcp-functions pipe-into-grep fix

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

A follow-up from the timer-race job (`docs/HANDOFF-PROMPT-TIMER-RACE.md`).
That job found that the `terraform azure-functions` step failed
intermittently because of `docker logs ... | grep -q ...` under
`set -euo pipefail`: `grep -q` exits on its first match, the command
feeding it is still writing and dies of SIGPIPE, and `pipefail` makes the
pipeline fail with the text found. The evidence was run 47701731141, whose
printed log held the matched line about 14 seconds before the check
failed, and a local stand-in that reproduced the mechanism 20 of 20 times
with the pipe and 0 of 20 with a file. It fixed that step and left one
check of the same shape in the `terraform gcp-functions` job (then line
441) alone. This job fixes the gcp-functions job the same way. Workflow
only; no Nimbus code.

## The measurement

The gcp-functions job is `.github/workflows/ci.yml` lines 372–524 (as of
`606e2e8`). Every step that runs checks starts with `set -euo pipefail`, so
the SIGPIPE reading applies. Every pipe into `grep` in the job:

| line | step | check | kind | producer |
|---|---|---|---|---|
| 434 | Apply, curl the function, and plan clean | `echo "$body" \| grep -q "hello ci from a cloud function"` | must appear | echo |
| 437 | same | `echo "$body" \| grep -q '"port": "8080"'` | must appear | echo |
| 438 | same | `echo "$body" \| grep -q '"target": "hello"'` | must appear | echo |
| 441 | same | `docker logs "$(docker ps … nimbus-hello -q)" 2>&1 \| grep -q "hello called for ci"` | must appear, read once | external command |
| 486 | gcloud functions deploy, list and delete | `if echo "$hosts" \| grep -q 'googleapis.com'` | must be ABSENT | echo |
| 493 | same | `gcloud functions describe … --format="value(state)" \| grep -q ACTIVE` | must appear | external command |
| 495 | same | `curl -sf …/nimbus-gcloud \| grep -q "cloud function"` | must appear | external command |
| 507 | same | `gcloud functions runtimes list … \| grep -q python311` | must appear | external command |

The reasoning that decided the scope: SIGPIPE needs the producer to still
be writing when `grep -q` exits. An `echo "$var"` writes a variable already
in memory, in one small write, which completes before `grep` can read and
exit, so the echo-fed checks have no window. The external commands can
still be writing after the match, and the risk grows with the output that
follows it — highest for 507 (gcloud is Python, the runtimes list has many
rows, `python311` is in the middle), then 441 (a container log), and low
for 493 and 495, which print very little.

**No silent hole here.** In the azure-functions step, an
`if docker logs | grep -q "was unable to start"` check could silently pass
a real failure, because a SIGPIPE makes the `if` false. The one "must be
absent" check in this job, 486, is fed by `echo`, so it could not miss that
way. This job removed flake risk; it did not close a hole.

No historical failure of these four checks was looked up; the fix is
preventive, on the same mechanism.

## What was changed (approved by Bryan)

- **`c7ac10a`** — `.github/workflows/ci.yml`, gcp-functions job only:
  - 441 now sets `C` to the container, then polls once a second for up to
    30 seconds, writing `docker logs "$C"` to `$RUNNER_TEMP/function.log`
    and grepping the file. On expiry it fails with
    `::error::the handler's print is not in the container console` and the
    last 60 lines of the log, so a dead container fails after 30 s rather
    than hanging. The 30 s matches the azure-functions fix; the print is the
    handler's own and precedes its response, so it should already be there.
  - 493, 495 and 507 capture the command's output into a variable
    (`state`, `answer`, `runtimes`) and then `grep -q … <<<"$var"`. They are
    single answers already produced, so they get no poll.
  - A comment beside each records the cause and run 47701731141.
  - What counts as a failure is unchanged: each check fails only when its
    text is genuinely absent (or, as before, when the command itself
    fails, since `set -e` still applies to the capture).
  - The four echo-fed checks were left exactly as they were.
- **`29f43f0`** — `docs/ROADMAP.md`, `## Reading CI`: the timer-race entry
  said the gcp-functions job had "one check of the same shape that was left
  as it is". It now says the four checks were fixed the same way on
  2026-12-10 and why the echo-fed ones were left. `go test ./internal/core/`
  passed before committing.

No CHANGELOG line, since only CI and documentation changed; this handoff
is the record.

## What CI showed

Run **48701827940** on `29f43f0925b90ace8869672b5d80c101b1686bca` (the
pushed HEAD, checked by `headSha`): **success, 30 of 30 jobs**. The job
`terraform gcp-functions (Cloud Functions + gcloud)` passed with 13 steps.

**What that proves, honestly:** the rewritten checks work on a real runner.
One green run is evidence, not proof, that the intermittent failure cannot
happen here — these checks were not seen failing before, so there is no
before-and-after rate to compare. The argument for the fix is structural:
a captured value or a file cannot SIGPIPE.

## What remains

Nothing from this job is outstanding. The same shape exists in other jobs
and was NOT fixed here, by design:

- Lines 660 and 663 (keyvault job): multi-line pipelines ending in
  `| grep -q 'BEGIN CERTIFICATE'` and `| grep -q 'BEGIN PRIVATE KEY'`
  (line numbers as of `606e2e8`; they shift with edits above them).
- Line 1735: a multi-line pipeline ending in
  `| grep -q "stream saw INSERT"; then`, inside an `if` — worth checking
  first, because in an `if` a SIGPIPE reads as "absent".

Whether each of those runs under `pipefail` and what feeds them was not
checked. Pipes into `grep` without `-q` (into `head`, for example) were not
audited.

Not touched, by design: Nimbus runtime code, every other workflow job (the
azure-functions fix and the Windows 120-second readiness fix included), the
"reported and not fixed" groups, every Intake item, `docs/SHORTCOMINGS.md`,
and the "do not redo" list in `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## The instruction for whoever picks this up

Read `CLAUDE.md` first and follow it: stdlib-only main module, real
clients are the spec, test first, check a test's teeth by injecting the
bug, prove with the real client, write only what was measured, never
claim a step passed that was not run. Run `go test ./internal/core/`
before committing docs. Read CI on the commit you pushed (match
`headSha`), and use `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`
to see what failed and how many steps ran; the known CI behaviours are in
`docs/ROADMAP.md` § Reading CI. Write a self-contained handoff at the end,
and note — do not fix — anything of the same pattern found outside the
job's scope.
