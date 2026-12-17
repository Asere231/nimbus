# Handoff — CI dumps cluster logs on failure

Written 2026-12-17 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `1ebcfbe`, local `main` was level with `origin/main`
(nothing to pull), and the tree was clean. This session added `e6d34d6`
(the workflow) and `58ed15d` (the docs), plus the handoff commit itself;
the exact head is in the final report rather than written here before it
existed, which an earlier handoff got wrong by guessing a hash.

## What the job was

Workflow only: make the intermittent k3s CI failure answerable next time.
It is recorded in `docs/ROADMAP.md` § Reading CI — on 2026-12-16
`terraform azure-app` failed with `only 0 of 1 nodes joined within 5m0s`,
at `steps=11`, on a diff holding nothing but markdown and `_test.go`
files, having passed on the five runs before it and passing when the job
was rerun on the same commit. It could not be diagnosed, and that was the
point: the refusal names `docker logs <container>` and the workflow never
ran it, so the evidence the message asks for is exactly what CI discards.

## What was measured before anything was edited

- **Five jobs start a k3s cluster**: `aks`, `app`, `eks`, `irsa`,
  `gcp-compute`. **Fourteen jobs run Docker at all.** The other fourteen
  start no container; checked per job, not assumed, and the only apparent
  counter-examples were the next job's name bleeding past an `awk`
  boundary.
- **No `if: failure()` step existed anywhere** in the 4,556-line workflow.
  Nothing dumped anything on failure.
- **The failing pool had ONE container.**
  `internal/engines/k3s/scale.go:68`: "the server container is itself a
  node, so a cluster of N nodes needs N-1 agents." The pool was count 1,
  so `0 of 1 nodes joined` means the SERVER's own node never registered
  and there was never an agent. Confirmed by starting a count-1 AKS
  cluster locally: exactly one container, role `server`.
- **Log volume, from a real cluster**: a k3s server writes **792 lines /
  117 KB in 105 seconds**, so a five-minute failure is nearer 2,000 lines
  and ~300 KB per container. A count-2 cluster (server + agent) came to
  778 and 165 lines.
- **Every Nimbus container carries `nimbus.role`** (`LabelRole` in
  `internal/engines/docker/naming.go`), whatever the cloud and whatever
  the engine, so one filter finds all of them.

## What changed

`.github/workflows/ci.yml` only: a final step in each of the fourteen
Docker jobs — `gcp-functions`, `aks`, `app`, `ec2-instance`, `azure-vm`,
`gce-instance`, `serverless`, `url-shortener`, `eks`, `irsa`,
`gcp-compute`, `restart-docker`, `functions`, `containerapp` — named
**"Nimbus containers and their logs"**, with `if: failure()`. It prints
`docker ps -a`, then each container's log inside a collapsible
`::group::`. 910 inserted lines, zero deletions.

Four decisions, each measured rather than assumed, and each written into
the step's own comment so the next person does not have to find this file:

- **ONE label filter.** `nimbus.role` finds everything, and it has to be
  one filter, because **docker ANDs repeated label filters** — asking for
  two at once matches nothing and prints nothing. The workflow's own "No
  containers left behind" steps already record that trap.
- **Through a FILE, never `docker logs | head`.** Under pipefail that pipe
  fails whenever `head` exits while `docker logs` is still writing, since
  `docker logs` dies of SIGPIPE; the workflow works around the same thing
  in two other places.
- **The first 120 and the last 400 lines** of each container, about 80 KB
  for a k3s pair, with a `... N of M lines omitted ...` marker between
  them; a log under 520 lines is printed whole. **Both ends deliberately**:
  a startup fault is at the START (the version, the flags, a port clash)
  and the giving-up is at the END, so a tail alone would have missed the
  cause of the very failure this exists for. Verified on a real cluster —
  the kept head begins `Starting k3s v1.34.12+k3s1` and the database
  pooling configuration, which is what a "did not join" diagnosis wants.
- **`set +e` first**, and every command tolerant.

## The mistake worth keeping

The first version of the step carried a comment reading "No `set -e`: a
dump that aborts halfway is worse than one that limps". **The proof run's
own log falsified it**: `shell: /usr/bin/bash -e {0}` — GitHub's default
shell for `run:` sets `-e`. So the tolerance the comment asserted was not
there, and a failing `docker inspect` on a container that vanished between
the listing and the inspect would have aborted the dump at the first
container and lost the rest. Fixed with an explicit `set +e`, a `: >` to
create the log file before writing it, and a `[ -n "$total" ] || total=0`,
then re-proven.

This is the same shape as several entries in `CLAUDE.md`: **a comment's
stated reason is a claim like any other.** It was caught only because the
step's log was read line by line rather than skimmed for the output.

## How it is proven

**Locally, against a real cluster.** The exact shell block was run against
a live two-container AKS cluster: 695 lines / 103 KB of output, the agent
(165 lines) printed whole, the server (778) cut to 520 with the omission
marker, and the arithmetic correct (778 − 520 = 258). Also run with no
containers at all, where it prints `docker ps -a` and then "No container
carries the nimbus.role label, so Nimbus started none that outlived the
failure."

**In CI, on a throwaway branch**, because **a green run SKIPS the step, so
main's CI can never show that it works.** The branch forced one failure in
`ec2-instance` immediately after the apply, with the instance container
up. Note the workflow's `push` trigger is `branches: [main]`, so a branch
push runs nothing — `gh workflow run CI --ref <branch>` is the way, and
`workflow_dispatch` takes the workflow file from that ref, so the forced
failure and the dump both came from the branch.

Twice, because the hardening above changed the block:

- Run `50057462383` (first version): step 7 `failure`, step 8 `skipped`,
  **step 9 "Nimbus containers and their logs" `success`**, printing
  `docker ps -a` with `nimbus-ec2-web-b5bd832f` and then
  `docker logs nimbus-ec2-web-b5bd832f [instance] running` with the
  container's whole seven-line boot log.
- Run `50060188664` (hardened): the same, with `set +e` in the step's
  echoed script and `nimbus-ec2-web-28dbae67`'s log printed.

The branch `ci-dump-proof` was deleted locally and on `origin` after the
second run. Neither of its commits is in `main`'s history: the workflow
file was taken from the branch onto `main` and the four forced-failure
lines removed, which the diff confirms — 910 insertions, zero deletions,
fourteen occurrences of the step and zero of the forced failure.

**The YAML was parsed**, not eyeballed: `yaml.safe_load` in a scratch
venv, asserting that the step appears exactly once per job, that it is the
LAST step of each, that its `if` is `failure()`, and that its body
contains `set +e`.

**Whole suite**: `gofmt -l .` clean, `go vet ./...` clean,
`go test ./... -count=1` all pass, `node --test 'test/ui/*.test.js'` 123
pass / 0 fail, and `go test ./internal/core/` green before the docs
commit — the head counts are untouched by this change.

## What this job deliberately did NOT do

- **No Go changes**, so no injections and no teeth-check. The brief's
  section 2 carried the usual boilerplate about teeth-checking, `az` and
  blob controls; it does not fit a workflow-only job, and that was said
  rather than quietly skipped.
- **No Intake residual, no Postgres engine, no WAF, no Fraud decision.**
- **No claim about the cause of the k3s failure.** The ROADMAP entry still
  refuses to say why the agent did not join, and still says a second
  occurrence is a finding to measure rather than a flake to rerun past.
  What changed is only that the first thing such a finding needs is now in
  the run.

## Housekeeping

- **Disk**: 8.5 GiB free at the start, **7.3 GiB at the end** (an earlier
  draft of this line said 7.6, which was the reading taken before the last
  commit and before the CI waits; the final figure is the one that counts). The difference
  is Go's build cache and the k3s cluster this job started locally; the
  containers were removed with `-v` and `docker volume prune -f`
  reclaimed 0 B. `docker system df` shows 11.71 GB of reclaimable IMAGES,
  deliberately kept (the App Service and .NET SDK images stay, per the
  standing instruction). Nothing needed deleting.
- `docker ps -aq` is empty and the scratch Nimbus server is stopped.
- A scratch venv with pyyaml lives at
  `/private/tmp/claude-501/s/352343293704/scratchpad/cilog/v`, cleared by
  a reboot. Nothing was installed into the system Python — `pip3` refused
  (PEP 668) and was not forced.
- `~/.nimbus/data.bak-20261216` is still Bryan's to keep or delete, from
  the Mac end-to-end session.

## What is next

Nothing is queued. `docs/SHORTCOMINGS.md`'s category 3 holds five findings
and none is plainly work: two are decisions (the `newETag` nanosecond
collision, judged not worth a change; no Postgres engine), one is
read-in-code and not reproduced (Key Vault handing out the stored object),
one is a pair of Windows verification gaps that are not Nimbus defects,
and one is a CLAUDE.md claim already corrected. ROADMAP's Intake → SAS is
empty.

The obvious thing to watch for is the k3s failure recurring. When it does,
the failing job's last step now holds `docker ps -a` and the k3s server's
first 120 and last 400 lines, and THAT is the measurement to take —
whether the server's own node registered, and what it said while failing
to. Only then is there anything to claim about the cause.

## The standing instruction for the next session

Pull if needed before anything else: fetch `origin`, and if local `main`
is behind, pull with `--ff-only` — never a merge, never a force-pull,
never over a dirty tree. If local `main` has commits `origin` lacks, stop
and say so. Verify the tree is clean before starting. Check disk with
`df -h /System/Volumes/Data` and `docker system df`, and if space runs low
delete what is safe without asking (`docker system prune -f` and
`docker volume prune -f`, both WITHOUT `-a`, plus `uv cache clean`,
`go clean -cache`, `npm cache clean --force`,
`rm -rf ~/Library/Caches/*`); emptying Trash is Bryan's, and if it is
still short, stop and say what is big. Measure before editing and wait for
Bryan's approval on the plan. Write only what was measured, and never
claim a step passed that was not run. Test-first, teeth-checked with
`-count=1`, each injection confirmed in effect before its run — by the OLD
text's ABSENCE, checked in a way that handles a multi-line pattern — on a
small copy of the tree. Prove it live with the real client, controls
unchanged. Remove containers with `-v` and run `docker volume prune -f`
afterwards. Run `go test ./internal/core/` before committing docs, as the
project requires — the head counts must still match. Commit test-first,
one commit per change, push `main` only at the very end, then read CI **on
the commit you pushed**, checking the `headSha`; the known non-failures
are in `docs/ROADMAP.md` § Reading CI. No secrets. Do not invent progress
you did not verify.
