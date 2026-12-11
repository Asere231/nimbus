# Handoff — the remaining pipe-into-grep checks

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

The third of three CI jobs about one mechanism. Under `set -euo pipefail`,
`cmd | grep -q PATTERN` can fail with the pattern found: `grep -q` exits on
its first match, `cmd` is still writing and dies of SIGPIPE, and `pipefail`
makes the pipeline's status a failure. The timer-race job
(`docs/HANDOFF-PROMPT-TIMER-RACE.md`) established it from run 47701731141,
whose printed log held the matched `Executed` line about 14 seconds before
the check failed, and from a local stand-in that reproduced it 20 of 20
times with the pipe and 0 of 20 with a file; it fixed the
`terraform azure-functions` step. The gcp-functions job
(`docs/HANDOFF-PROMPT-GCP-FUNCTIONS-PIPE.md`) fixed four checks in the
`terraform gcp-functions` job and left `echo "$var" | grep -q` alone,
because echo writes a variable already in memory in one small write and
leaves no window. It noted three more instances elsewhere; this job fixed
them. Workflow and ROADMAP only; no Nimbus code.

## The measurement

All three found by content in `.github/workflows/ci.yml` on `dc26d68`; the
numbers had shifted by about 25 since the previous handoff.

- **Line 1760**, `terraform aws-serverless (Lambda + DynamoDB)`, step
  "apply, invoke, scan, destroy" (under `set -euo pipefail`). A positive
  check: `aws $E logs filter-log-events … --output text 2>/dev/null | grep -q
  "stream saw INSERT"`, as the condition of an `if` inside a wait loop of 40
  tries 0.5 s apart. A match breaks the loop; a miss loops again. The
  prompt's concern was the shape of the azure-functions "was unable to
  start" check, where a SIGPIPE in an `if` silently passed a real failure.
  **It does not apply here.** The verdict comes after the loop: the logs are
  captured into `fnlogs.txt` and `grep "stream saw" fnlogs.txt || error`
  decides on a file. So a cut-off could only read a present line as a miss
  and cost up to the loop's 20 seconds; it could never pass falsely.
- **Lines 685 and 688**, `terraform azure-keyvault (keys, certs, az crypto)`,
  step "A certificate is three objects under one name" (under
  `set -euo pipefail`). Two positive checks:
  `openssl pkcs12 … -clcerts -nokeys -nodes | grep -q 'BEGIN CERTIFICATE' || FAIL`
  and `openssl pkcs12 … -nocerts -nodes | grep -q 'BEGIN PRIVATE KEY' || FAIL`.
  openssl writes about 1–2 KB with the BEGIN line early, so the risk is low
  but real, and a cut-off gives a false red, never a false pass.
- **Nothing else in those two steps.** Their other pipes feed `tee`, `wc`,
  `tr` or `base64 -d`, which read all their input and never exit early, plus
  one echo-fed `grep`, which cannot be cut off.

**No hole was closed by this job**: none of the three could pass a real
failure. It removes false reds and, for 1760, wasted retries.

## What was changed (approved by Bryan)

- **`cd3d17b`** (1760, built first): each loop iteration captures the events
  into `events=$(aws … || true)` and then `grep -q "stream saw INSERT"
  <<<"$events"`. The `|| true` keeps a failing `aws` call counting as a miss,
  as it did inside the `if`, rather than aborting the step under `set -e`.
  The loop (40 × 0.5 s) and the verdict after it are unchanged; no new
  deadline was introduced, because the loop already sets one.
- **`fc4cefd`** (685 and 688): `clcert=$(openssl … ) || clcert=""` and
  `pkey=$(openssl … ) || pkey=""`, then `grep -q 'BEGIN …' <<<"$var" ||
  { FAIL }`. The `|| var=""` keeps an openssl that fails reaching the same
  FAIL message as before rather than aborting under `set -e`. No poll, since
  the output already exists.
- **`6f06fbe`** (`docs/ROADMAP.md`, `## Reading CI`): the timer-race entry
  now records these three fixes, that 1760 could only waste a retry and
  never pass falsely, and that pipes into `head` or into `grep` without `-q`
  have not been audited. `go test ./internal/core/` passed before committing.

What counts as a failure is unchanged for all three. Each workflow change
was checked with a YAML parse and `bash -n` over the step's script before
committing; neither runs the steps, which only CI does. No CHANGELOG line,
since only CI and documentation changed; this handoff is the record.

## What CI showed

Run **48708600522** on `6f06fbe17e76e9591c6266933bf62bc77b64ddfa` (the
pushed HEAD, checked by `headSha`): **success, 30 of 30 jobs**, including
`terraform azure-keyvault (keys, certs, az crypto)` (13 steps) and
`terraform aws-serverless (Lambda + DynamoDB)` (11 steps).

**What that proves, honestly:** the rewritten checks run and pass on a
real runner. None of these three was seen failing before, so one green run
is evidence, not proof, and there is no before-and-after rate. The argument
for the fix is structural: a captured value cannot be cut off mid-write.

## What remains

Nothing from this job is outstanding. Not done, and worth a job of its own:

- **Pipes into `head`, and into `grep` without `-q`, across the whole
  workflow have not been audited.** `cmd | head` under `pipefail` is the
  trap `CLAUDE.md` already records (it once cut `verify.sh` off silently),
  and a `grep` that exits early for another reason (`-m1`, say) has the same
  shape. The `| grep -q` form is now fixed everywhere a non-echo command fed
  it, as far as a search for `| *grep -q` finds; multi-line pipelines were
  found by reading, so a differently formatted instance could remain.

Not touched, by design: Nimbus runtime code, every other workflow step
(the azure-functions and gcp-functions fixes and the Windows 120-second
readiness fix included), the "reported and not fixed" groups, every Intake
item, `docs/SHORTCOMINGS.md`, and the "do not redo" list in
`docs/HANDOFF-PROMPT-ARM-IDS.md`.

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
