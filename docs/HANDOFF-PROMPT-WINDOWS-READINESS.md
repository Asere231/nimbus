# Handoff — Windows readiness budget (terraform examples flake)

Written 2026-12-10, at the end of the job that closed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

A CI flake fix, not a runtime change. The `terraform examples (windows)`
job failed at its "Start Nimbus" step on run **48645228012** (head
`828937a`, a docs-only commit): curl exited 7, connection refused, while
the server's own banner showed it had started. The same job passed on the
neighbouring commits (runs 48640788265, 48673597608, 48675490435). The GCP
settle handoff diagnosed it as a readiness budget too short for Windows;
that was a hypothesis, and this job measured it before changing anything.

It is a third flake shape, distinct from the two documented non-failures:
`test (macos-latest)` cancelled with `steps=0` (a hosted runner never
allocated), and the `terraform azure-functions` timer race (the step's grep
runs before the Functions host flushes its log).

## The measurement

The old step, in `.github/workflows/ci.yml`:

```
./bin/nimbus.exe start --clouds azure,aws,gcp &
for i in $(seq 1 30); do curl -sf http://localhost:4700/api/info >/dev/null && break; sleep 1; done
curl -sf http://localhost:4700/api/info
```

- **The budget** was 30 tries of curl plus a one-second sleep, about 32
  seconds in practice.
- **Startup to banner**, read from the job logs' timestamps (step start to
  the `Nimbus 0.29.0` line): 4.7 s (48640788265), 9.4 s (48675490435),
  11.4 s (48673597608) on passing runs, and **32.3 s** on the failing one.
- In the failing run the banner was logged at 20:56:52.5 and the step
  completed at 20:56:57.2. Passing runs show the same ~5 s gap between
  the shell exiting and the step completing (the runner waits on the
  background process), so the shell gave up at about 52.5 — roughly
  0.3 s before the server was ready.

Alternatives ruled out from the workflow file and `cmd/nimbus/main.go`:

- **Wrong port or endpoint: no.** `main.go` binds every listener before it
  serves and prints the banner after, with the visualizer port bound
  first, so `/api/info` answering means every port is up. It is the right
  signal; it was just late.
- **Build still running: no.** The build is the step before ("Build Nimbus
  and write its CA").
- **Why the start took 32 s: unknown.** Nothing prints before the banner,
  so the log holds no evidence, and 4.7–32.3 s on unchanged code points at
  the runner (an antivirus scan of a fresh executable, a slow probe) rather
  than at Nimbus. Not chased, because there is nothing to chase it with.

## What was changed

Commit `af020d5`, Windows leg only (approved by Bryan): the step now

- waits on a **120-second deadline** (about 3.7× the slowest measured
  startup) rather than a count of tries — it costs nothing when startup is
  fast, since the loop breaks on first success;
- bounds each probe with `curl --max-time 2`, so a hung connection cannot
  eat the budget;
- writes the server's output to `$RUNNER_TEMP/nimbus.log` and **fails at
  once with that log** if `nimbus.exe` exits before answering, or after
  120 s;
- prints `nimbus ready after Ns`, so every run now leaves a startup-time
  sample in its log, and then prints the log.

The Linux and macOS legs were deliberately left alone: the flake has never
been seen there, and changing every job's identical loop would be churn
with no evidence behind it.

Docs in the same commit: an entry in `docs/ROADMAP.md` (beside the macOS
`steps=0` entry, under Known limits, whose head count went from 34 to 35 so
`TestTheRoadmapHeadCountsWhatLaterHolds` passes) and an Unreleased entry in
`docs/CHANGELOG.md`. `go test ./internal/core/` passed before committing.
No Go code changed.

## What CI showed

Run **48689321505** on `af020d533595d663a84279cfa2189d0c514788d9` (the
pushed commit, checked by `headSha`): **success, 30 of 30 jobs**, no
cancelled macOS leg. The Windows job's log reads `nimbus ready after 3s`.

**What that proves, honestly:** the new step works — it waits, detects
readiness and passes. It does not prove the flake is gone. The failure was
one in the four runs examined, and a single fast startup (3 s) never came
near the old budget. The evidence that matters will accumulate in the
`nimbus ready after Ns` lines: a run that reports more than ~32 s and
passes is a run the old step would have failed.

## What remains

Nothing from this job is outstanding. Worth doing later, not in this job:

- Read `nimbus ready after` across future Windows runs. If startups keep
  approaching 120 s, find the cause rather than widening again.
- One small judgement to revisit: the entry sits under ROADMAP's Known
  limits because that is where the macOS CI entry already lives, though a
  fixed flake is not strictly a limit. Moving both to a dedicated CI
  section would need the head count adjusted again.

Not touched, by design: Nimbus runtime code, the "reported and not fixed"
groups, every Intake item, `docs/SHORTCOMINGS.md`, and the "do not redo"
list in `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## The instruction for whoever picks this up

Read `CLAUDE.md` first and follow it: stdlib-only main module, real
clients are the spec, test first, check a test's teeth by injecting the
bug, prove with the real client, never claim a step passed that was not
run. Read CI on the commit you pushed (match `headSha`), and use
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` to see what failed
and how many steps ran. Write a self-contained handoff at the end.
