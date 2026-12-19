# Handoff: the five load-failing restart tests (finding 5), closed

Written 2026-12-18, at the end of the job that closed it. Self-contained:
it assumes you have never seen this repository's history.

## What Nimbus is, in two lines

Nimbus (`github.com/Asere231/nimbus`, branch `main`) is an offline cloud
emulator in Go, Azure, AWS and GCP in one process, stdlib-only. Its rules
are in `CLAUDE.md` at the repo root; read that file first.

## What this job was

`docs/SHORTCOMINGS.md` section 3 carried finding 5: five restart and
readiness tests that pass on an idle machine and failed when every
lifecycle test ran as eight parallel copies at once. The job was to
classify each, fix what was Nimbus's, and close the finding if the sweep
reached zero.

## The sweep (how "under load" is measured)

Every test whose name contains Stop, Start, Restart, During, Interrupt,
Deallocat or Power, in `internal/azure` (72), `internal/aws` (58) and
`internal/gcp` (35). Each package's test binary is built once with
`go test -c`, then run as eight concurrent copies with `-test.count=5`,
and all three clouds run at the same time. Per pass: 2880 Azure, 2320
AWS and 1400 GCP runs, 6600 in all.

| | Azure | AWS | GCP | total |
|---|---|---|---|---|
| Before, at `920bb4c` | 10 | 4 | 18 | 32 of 6600 |
| After, pass 1 | 0 | 0 | 0 | 0 |
| After, pass 2 | 0 | 0 | 0 | 0 |
| After, pass 3 | 0 | 0 | 0 | 0 |

The full suite (`go test ./...`, twice), `go test -race ./internal/...`,
`gofmt -l .`, `go vet ./...` and `node --test 'test/ui/*.test.js'` (123
pass) were all clean on the final tree.

## What the failures were, and what changed

Commit `6b4bb80` (code), `c28432c` (docs).

1. **Product fault: memory-only processes shared one directory.** Without
   `--persist`, a Cloud Function's code went to `$TMPDIR/nimbus-gcf`, and
   the AKS, EKS and GKE webhook kubeconfigs under
   `$TMPDIR/nimbus-{azure,aws,gcp}`: one path for every Nimbus process on
   the machine. Eight test copies deploying a function named `fn` rewrote
   each other's `main.py` and Dockerfile; 59 of the 64 failure messages
   from the GCP test named that directory. Fixed with
   `core.ScratchDir(cloud)` (`internal/core/scratch.go`): one root per
   process (`os.MkdirTemp`, absolute), a directory per server under it,
   removed by each cloud's `Shutdown` with `core.RemoveScratch`. Tests:
   `TestTwoMemoryOnlyServersShareNoFiles` (gcp),
   `TestTwoMemoryOnlyServersShareNoWebhooks` (aws, azure), and two in
   `internal/core/scratch_test.go`.
2. **Test-harness fault: `docker.Fake` did not publish ports as Docker
   does.** It bound a port only for a container that answered, and
   skipped a port it could not bind silently. Every engine allocates from
   fixed bases (9100 Lambda, 9400 Cloud Functions, 9500 container apps,
   9700 function apps, 6443 AKS, and so on), so one test process's
   readiness probe was answered by another process's container: an app
   that never answered read `Succeeded` (0 of 480 runs alone, 8 of 160
   beside tests that do answer). The Fake (`internal/engines/docker/fake.go`)
   now holds every running container's published ports, refuses a taken
   one with Docker's own "port is already allocated", releases them on
   exit, stop and remove, and does not count a refused publish as a run.
   Helpers: `docker.NewFakeFor(t)` (shuts its listeners at test end),
   `docker.FreeLoopbackPort()`, `Fake.Serve(addr)`. Tests in
   `fake_ports_test.go`. Tests that had stood in leftover containers on
   hard-coded ports now use free ones.
3. **A real race the honest Fake exposed: the port retry.** An engine
   judges a port free and another process binds it before `docker run`
   does. Real Docker refuses that the same way. The `run` and `funcs`
   engines retried once; under load they lost twice in a row. They now try
   five ports (`publishTries` in `internal/engines/{run,funcs}/ports.go`).
   Approved by Bryan as a change to a documented design. Tests:
   `TestOnlyATakenPortIsRetriedAtMostFiveTimes`,
   `TestAServiceIsStartedOnItsFifthTry` and their function twins.
4. **k3s cannot retry**, because its port is already in what the client was
   told (a GKE endpoint is filled at create). So each cloud package's tests
   search cluster ports from a base of their own process's:
   `clusterPortBase`, set by a `TestMain` in
   `internal/{azure,aws,gcp}/testmain_test.go`; production keeps
   `DefaultClusterPortBase`. Test-only, approved by Bryan.
5. **Product fault: an async deployment could start a stopped site.** Its
   goroutine read the site, a stop landed, and the goroutine then took the
   newest turn, so nothing called it off, and started the stopped site from
   what it had read. The result was `Stopped`, `Succeeded`, and a running
   container. It happened once in 120 runs, then was reproduced
   deterministically by `TestAStartThatReadTheSiteBeforeAStopDoesNotStartIt`.
   `provisionSite` (`internal/azure/arm.go`) now starts from the body saved
   when its turn begins.

Teeth-checks: every guard was injected out on a copy of the tree and the
test was run with `-count=1`, each injection confirmed in effect first.
All 23 bit: 8 for the scratch directories, 6 for the Fake's ports, 1 for a
refused publish, 5 for the retry count, 2 for the cluster base, and 1 for
the fresh body. One first attempt did not bite (`New` ignoring the
per-process cluster base): the test read only the variable, so it was
extended to build a server and read the base `New` gave it, after which the
injection bit.

## Live proof (2026-12-18, macOS, Docker Desktop)

- **Two memory-only processes, one function name.** Two `nimbus start`
  processes (one on the default ports, one on 4810-4815) each applied
  `examples/terraform/gcp-functions` at the same moment. Each served its
  own `nimbus-hello` (`hello A`, `hello B`) from its own
  `$TMPDIR/nimbus-<pid>-*/gcp-N/functions` on its own port (9400, 9401).
  Both `plan -detailed-exitcode` returned 0, both destroys completed, and
  both scratch roots were gone after the processes stopped.
- **gcloud**: `gcloud functions deploy gcdeploy --gen2` went `ACTIVE` and
  answered, then was deleted.
- **az**: three rounds of `az webapp deploy --async true` followed at
  once by `az webapp stop` each ended `Stopped` / `Succeeded` with no
  container, and `az webapp start` brought it back each time.
- **Controls (unchanged)**: blob put and get, snapshot, lease acquire, a
  delete refused with `LeaseIdMissing` while leased, and a delete with
  the lease id.
- **Cleanup**: no containers left, `docker volume prune -f`, and no
  `nimbus-gcf-*` images.

## Counts after

- ROADMAP: **137** Shipped (was 136), 48 Known limits, 1 Intake.
- SHORTCOMINGS: **75** total (was 76) = 23 deferred + 48 Known limits +
  **4** findings. Checked by `TestTheShortcomingsPageAddsUp` and
  `TestTheShortcomingsPageCountsWhatTheRoadmapHolds`.
- ROADMAP "Reading CI": the finding entry became the clean baseline. A
  lifecycle-test failure on CI is now a finding, not a flake.

## What is left, stated plainly

- Two real Nimbus processes starting k3s clusters from the same base at
  the same instant can still lose a port. Only that situation meets it; it
  is recorded in the Shipped entry and is not counted as a finding.
- No other part of finding 5 is open.

## Disk

`/System/Volumes/Data` free: **9.1 Gi** at the start of the job, **13 Gi**
at the end, after `docker system prune -f`, `docker volume prune -f`,
`go clean -cache` and removing the sweep scratch. Trash was not emptied;
that is Bryan's.

## CI

Read on the pushed `headSha` with `gh run list`, then the per-job
conclusions and step counts. The results are recorded below as they were
read.

- `c28432c` (code `6b4bb80` + docs), run `50420856066`: **success, 30 of 30
  jobs**, every one with its full step count (`test` on ubuntu, macOS and
  Windows at 13 steps each; no cancelled or zero-step job).
- This handoff's own commit is docs-only; its run is read after the push.
