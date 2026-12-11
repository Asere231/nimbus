# Handoff — the pipe audit across the whole workflow

Written 2026-12-11, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

The fourth and last of a chain of CI jobs about one mechanism. Under
`set -euo pipefail`, `cmd | grep -q PATTERN` can fail with the pattern
found: `grep -q` exits on its first match, `cmd` is still writing and dies
of SIGPIPE, and `pipefail` makes the pipeline's status a failure. Inside an
`if`, that failure reads as "absent", so a must-be-absent check can pass
silently. The earlier jobs fixed every `| grep -q` that could be cut off:

- `docs/HANDOFF-PROMPT-TIMER-RACE.md`: six checks in the
  `terraform azure-functions` step, where the mechanism was established
  (run 47701731141; a local stand-in reproduced it 20 of 20 times with the
  pipe and 0 of 20 with a file).
- `docs/HANDOFF-PROMPT-GCP-FUNCTIONS-PIPE.md`: four checks in
  `terraform gcp-functions`.
- `docs/HANDOFF-PROMPT-PIPE-REMAINING.md`: the keyvault job's two PFX checks
  and the aws-serverless wait for "stream saw INSERT".

Those jobs left two shapes unaudited: pipes into `head`, which exits early
just like `grep -q`, and pipes into `grep` without `-q`. This job audited
both across all of `.github/workflows/ci.yml`. It was an audit only; no
workflow change, no Nimbus code.

## The measurement

Swept at `42b2df4` (line numbers below are from that commit, and unchanged
at `6cb6abb`, which touched only `docs/ROADMAP.md`). Every pipe whose
consumer is `head` or a `grep` without `-q` was listed. There are 26, and
each was judged on its own facts. The rule for each: can the consumer exit
before the producer has finished writing, and if it can, does the
resulting failure change a verdict?

### Pipes into `head` (7)

- **1476, 3634, 4006** (`aws-instance`, `azure-functions`, `azure-app`):
  `docker ps … | head -1`, picking a container. `docker ps` prints a short
  table in one write, far below the 64 KB pipe buffer, so it has finished
  writing before `head` exits. No window. This extends the earlier jobs'
  argument for `echo "$var"` to a small command output.
- **4057, 4094** (`azure-app`, the log query): `echo "$out" | head -c 400`
  and `head -c 200`, display only. `$out` is the answer to a `take 5` or
  `take 3` query, a few KB, written once. No window, and no verdict reads
  it.
- **3699** (`azure-functions`): `docker logs "$C" 2>&1 | grep -A6 "was
  unable to start" | head -40`. It runs only on the failure branch, which
  already exits 1. A cut-off could only shorten the diagnostic.
- **3859** (`azure-functions`, after the restart): `docker logs --since … |
  grep -E 'LeaseNotPresent|LeaseIdMismatch|was unable to start|Singleton
  lock renewal failed' | head -5 || true`, whose result must be empty. This
  one needed real analysis, and it holds. `grep` reads all of `docker
  logs`, so `docker logs` cannot be cut off. `head` can cut off `grep`
  only after five matches, and by then the captured result is non-empty
  and the check still fails correctly. `|| true` means a SIGPIPE cannot
  fail the step either.

### Pipes into `grep` without `-q` (18)

A plain `grep` reads all of its input and never exits early, whatever its
other flags, so nothing feeding it can be cut off.

- **127**: `go list -m all | grep -v …`.
- **2526, 2553** (`gcp-run` traffic split): `curl … | grep -i '^server:'`.
- **2696–2699 and 3535–3538**: two `grep -o` / `grep -v` chains over the
  visualizer's resource list, each four pipes, ending in `|| true`.
- **3295**: `… | tr -d '\r' | grep -i '^x-nimbus-denied:' || true`.
- **3851, 3854, 4020, 4035**: `grep -c` counts.
- **3699 and 3859**: the `grep -A6` and `grep -E` stages inside the two
  `head` pipelines above.

### `grep -m1` (1)

- **1503** (`gcp-instance`): `grep -o -m1 'ya29\.…' /tmp/metatoken.txt`. It
  reads a file, not a pipe, so there is no producer to cut off.

## The result

26 instances; none at risk. **No workflow change was made**, because
changing lines that are safe is churn. The earlier jobs followed the same
rule, fixing what was at risk and leaving safe lines alone; this audit
applies that rule to the whole workflow. There were no deadlines to
choose, no expiry behaviour to define and no change to what counts as
failure, because nothing was edited.

**The pipe chain is closed.** A new red from a pipe would be a new shape,
not one of these, and is a finding to measure rather than a rerun.

## A side finding, recorded and not fixed

At **3859**, `|| true` also hides a failing `docker logs`. If the container
were gone, the result would be empty and the must-be-empty check would
pass. This is a different mechanism from SIGPIPE. It is also not a hole in
practice: the fired-timer check just before it (3851–3854, which needs the
fire count to rise after the restart) already proves the container is
alive and its logs are readable. It is recorded here and not fixed, the
same boundary the previous jobs kept.

## What changed

- `docs/ROADMAP.md`, `## Reading CI`, the azure-functions entry: the
  sentence "Pipes into `head`, or into `grep` without `-q`, have not been
  audited across the workflow" was replaced by the audit's result (26
  instances, none at risk, why each shape is safe, and that the chain is
  closed). `## Reading CI` sits outside `## Later`, so the head counts are
  unchanged; `go test ./internal/core/` passed.
- Commit `6cb6abb`, "Docs: Reading CI records the pipe audit and closes the
  chain".
- This handoff.

## CI

Read on the run whose `headSha` is `6cb6abb`: run 48784977615,
conclusion: **success, 30 of 30 jobs green**. It is a docs-only commit, so a green run
shows only that nothing else regressed; the audit itself is a reading of
the workflow, not something a run can prove.

## What is NOT done, and must not be started from this handoff

Nothing in the pipe chain remains. The groups listed as out of scope in
every one of these jobs are still out of scope: any runtime change to
Nimbus; the "reported and not fixed" groups (AKS node pools, expired
credentials, Key Vault key_ops enforcement, the GCP getLogs under-grant,
the small measurements and docs group); every Intake item;
`docs/SHORTCOMINGS.md`; anything in the "do not redo" list of
`docs/HANDOFF-PROMPT-ARM-IDS.md`; no Postgres engine, WAF, or Fraud
decision.
