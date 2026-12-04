# Handoff: the flaky EKS restart test is fixed, and what comes after

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. It contains no secret,
token or password. Every credential below is a lab placeholder that Nimbus
accepts and real AWS or Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go; the main module is
stdlib-only. It serves Azure, AWS and GCP from one process, with a live web
visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform, `az`, `aws`, `gcloud`, `kubectl`, and the vendors' SDKs. The
owner, Bryan, studies enterprise cloud architecture at work with no network,
which is why it exists.

- GitHub is `github.com/Asere231/nimbus`, branch `main`. The version is
  0.29.0, plus an `## Unreleased` section in `docs/CHANGELOG.md`.
- The Mac checkout is `/Users/bryananeyrohernandez/nimbus`. Develop on the
  Mac; Windows is only for verifying a finished change.
- Read `CLAUDE.md` first. It holds the ground rules and every protocol fact
  measured so far. Then read `docs/ROADMAP.md`. Its "Later" section is
  sorted into Shipped, Known limits and Intake. **An Intake item is built
  only when a study design needs it, one item per session, and only with
  Bryan's say-so.**
- The two handoffs before this one are
  `docs/HANDOFF-PROMPT-EKS-ACCESS-ENTRIES.md` and
  `docs/HANDOFF-PROMPT-GLOBAL-VAULT-NAME.md`.
- Build with `go build -o bin/nimbus ./cmd/nimbus`.
- Run these checks before any commit: `gofmt -l .`, `go vet ./...`,
  `go test ./...` and `go test -race ./internal/...`. If the visualizer
  changed, also run `node --test 'test/ui/*.test.js'`.

## What was done (2026-12-03)

**`TestAccessEntriesSurviveARestart` (`internal/aws/eks_access_test.go`)
no longer flakes.** It had failed in CI on `test (windows-latest)` (run
47239520696) and on `oldest supported Go` (run 47239616501). Both times,
t.TempDir's cleanup reported `directory not empty`, and both passed on
rerun.

**The suspected cause was wrong, and measuring showed it.** The earlier
report blamed the restarted (second) server. The second server runs no
EKS background start at all, because the test never calls `Start`.
Measured with the compiled test binary, as eight concurrent copies of 100
runs each:

| Variant | Failures out of 800 |
| --- | --- |
| as it was | 79 |
| second server removed | **227** (more, not fewer) |
| also wait until `state.json` on disk says FAILED | 56 |
| wait for the goroutine itself (the fix) | **0** |

One copy at a time, the test passed 200 of 200. That is why only
concurrent copies, like a loaded CI runner, find it.

**What really happens.** The first server's background start
(`provisionEKSCluster` in `internal/aws/eks.go`) fails, because Docker is
the unavailable Fake, and stores FAILED through `saveEKSCluster` and
`core.Store.Put`. `Store.Put` makes the change visible in memory, releases
the lock, and only then writes `state.json` (`Store.save`, serialised on
`saveMu`). That write queues behind the access-entry and association
handlers' own saves. So `waitForEKSStatus` sees FAILED and the test goes
on, while the goroutine's save is still pending. A throwaway probe showed
`state.json` rewritten 0.3–1.8 ms after the test body ended, in 65 of 400
runs.

Waiting for the disk does not help, because another handler's save can
write FAILED first while the goroutine's own save is still queued. Access
entries are separate resources, not part of the cluster's body, so this is
a test-timing problem and not a lost update.

**The fix** (approved by Bryan as a small runtime change):

- `internal/aws/server.go`: the `Server` struct has an unexported
  `eksStarts sync.WaitGroup`.
- `internal/aws/eks.go`: the create handler does `eksStarts.Add(1)` and runs
  `provisionEKSCluster` in a goroutine with `defer eksStarts.Done()`.
  `waitForEKSStarts()` (unexported) waits on it. Nothing in production waits
  on it: `Shutdown` and every response a client sees are unchanged.
- The restart test calls `s.waitForEKSStarts()` after
  `waitForEKSStatus(... "FAILED")` and before `Shutdown`.
- New test, `TestWaitingForEKSStartsWaitsForTheBackgroundStart`. It holds a
  start inside its container run (`docker.Fake.BlockRun`, with `FailRun` set
  so the start fails at once when released), checks the cluster is still
  CREATING, and requires the wait not to return until the start is released.

**Teeth-check:**

- With the restart test's wait removed, under the same eight-copy load:
  84 of 800 failed, all `directory not empty`. Restored: 0 of 800.
- With `eksStarts.Done()` called before the start runs, instead of
  deferred, the new test fails with "waitForEKSStarts returned while the
  cluster's background start was still running".
- In the first commit, `waitForEKSStarts` was a stub that returned at once,
  and the new test failed with that same message.

**Local checks:** `gofmt -l .` listed 0 files, `go vet ./...` was clean,
and `go test ./...` and `go test -race ./internal/...` both exited 0. The
`internal/aws` package was then run again uncached (`go test -count=1
./internal/aws`) and exited 0.

**Real-client proof that access entries are unchanged.** This was run on
the Mac against a scratch `--persist --clouds aws` server, with aws-cli
1.40.33, kubectl and k3s v1.34.12, using tokens from `aws eks get-token`.

- `aws eks` calls, all exit 0: `create-cluster --access-config
  authenticationMode=API` (ACTIVE), `create-access-entry` for role `viewer`,
  `associate-access-policy` (AmazonEKSViewPolicy, cluster scope),
  `list-access-entries` (viewer and root), and `describe-access-entry`
  (STANDARD).
- kubectl, before the restart and again after restarting Nimbus on the
  same store (the k3s container was adopted, and `describe-cluster` and
  `list-associated-access-policies` both exited 0 afterwards):

  | Request | Exit | Result |
  | --- | --- | --- |
  | creator `get nodes` | 0 | |
  | viewer `get pods -A` | 0 | |
  | viewer `create namespace` | 1 | Forbidden |
  | viewer `delete pods` | 1 | Forbidden |
  | viewer `get secrets` | 1 | Forbidden |
  | role `outsider`, no entry | 1 | `Unauthorized` |

  Each Forbidden reason named `AmazonEKSViewPolicy (cluster)`.
- `delete-cluster` exited 0, no EKS container was left, and the server was
  stopped.

**A trap hit during the proof, now in CLAUDE.md.** With `AWS_ENDPOINT_URL`
set in kubectl's environment, every principal, the creator included, got
`Unauthorized`. `aws eks get-token` presigns for the configured endpoint,
and k3s logged `the token's URL is not STS: localhost`. get-token signs
offline, so unset the variable for kubectl (`env -u AWS_ENDPOINT_URL
kubectl ...`) and keep it for `aws eks`. Also note that an access key that
names no IAM entity resolves to the account root, which has the creator's
entry. To test "no entry", use a REAL role that has no entry.

**Commits:**

- `a1f0df0`: the failing test, with a stub wait.
- `630e215`: the WaitGroup.
- `7bc98f6`: two CLAUDE.md facts (a status is visible before its save, and
  `AWS_ENDPOINT_URL` breaks EKS tokens).
- The commit carrying this file.

ROADMAP and CHANGELOG were not changed, because no shipped behaviour or
known limit changed.

## CI

- **47248723537**, on `7bc98f6` (which also carries `a1f0df0` and
  `630e215`): 29 of 30 passed at first. `test (windows-latest)` and
  `oldest supported Go`, the two legs that had flaked, both passed. The one
  failure was `terraform azure-functions`, the known timer race: its log
  says "the timer fired after 1s", then `the host did not record the timer
  invocation`. Only that job was rerun, and the run went to **30 of 30**.
- Read the run for the commit carrying this file as well.

The `test (macos-latest)` leg is sometimes `cancelled` with `steps=0`,
which means the runner queue gave up and nothing ran. Check a job's step
count before blaming a change. When `gh run view` answers HTTP 502, which
happened often on 2026-12-03, `gh api
repos/Asere231/nimbus/commits/<sha>/check-runs` and `gh api
repos/Asere231/nimbus/actions/jobs/<id>/logs --allow-escape-sequences`
still work. Rerun one job with `gh api -X POST
repos/Asere231/nimbus/actions/jobs/<id>/rerun`.

## Out of scope (none of it done)

- Any change to access entries, the webhooks or the EKS API.
- **The terraform azure-functions timer race.** It is a known flake and was
  left alone deliberately. The CI step prints "the timer fired after 1s",
  then greps the container log for `Executed 'Functions.ticker'` about
  20 ms later, before the host has written that line. It failed this way on
  runs 47239520696 and 47248723537 and passed on rerun. Fixing it means
  changing that CI step to wait for the line, which needs its own session
  and Bryan's say-so.
- A one-sentence warning in `docs/CLIENTS.md` (Kubernetes section) about
  `AWS_ENDPOINT_URL` and `get-token`. It is recorded in CLAUDE.md, not in
  the user-facing doc.

## Found, not fixed (report-only)

No new Nimbus bug was found. These are still open from earlier sessions:

- Set Container Metadata is not persisted.
- An ARM container update does not reach the data plane's public access
  level.
- `az ... --as-user` fails client-side.
- Every Key Vault key bundle says `"managed": false`.
- The Key Vault SDK harness's CHALLENGE check fails after a `--persist`
  restart.
- The `storage-blob-preview` az extension cannot drive the blob data plane.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **Module-call plan refs** (Intake, under "Residual gaps of shipped
   entries"). The plan overlay reads `configuration.root_module` references
   only, so it cannot relate pending resources declared inside a `module`
   call.
2. **Wait for every async resource** (Intake). A deployment waits for a
   nested deployment but not for every other long-running resource it
   creates. Measure first: a template with a VM would then take as long as
   the VM.

Do NOT build a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly:
  - keep the main module stdlib-only;
  - real clients are the spec;
  - test first;
  - check a test's teeth by injecting the bug;
  - prove it with the real client;
  - never claim a step passed that was not run.
- Present a plan and wait for Bryan's approval before editing. If the
  measurements contradict what you were told the cause is, stop and report
  what they show.
- To reproduce a flake, compile the test binary once (`go test -c`), then
  run eight concurrent copies with `-test.count=100`. A single loop may
  never fail.
- If a test finds a real Nimbus bug outside your item, STOP. Report the
  exact client call and response. A runtime fix needs its own plan and
  Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Use lab credentials only:
  - Azure: tenant `00000000-0000-0000-0000-000000000001`, client
    `00000000-0000-0000-0000-000000000002`, secret `nimbus`;
  - AWS: access key `nimbus`, secret `nimbus`;
  - an IAM role or user NAME also works as an access key.
- For `aws`, export `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`,
  `AWS_DEFAULT_REGION=us-east-1` and `AWS_ENDPOINT_URL=http://localhost:4702`.
  Unset that last one for kubectl.
- For `az`, set `REQUESTS_CA_BUNDLE=$HOME/.nimbus/certs/nimbus-ca-bundle.pem`.
- To run Terraform offline, point `TF_CLI_CONFIG_FILE` at an empty file,
  then run `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- To run a server without touching `~/.nimbus`, use `--home <scratch>`.
  First copy `nimbus-ca.pem` and `nimbus-ca-key.pem` into
  `<scratch>/certs`, so the CA stays the trusted one.
- Shell traps on the Mac:
  - macOS has no `timeout` command.
  - `/api/events` streams and never ends.
  - zsh does not word-split `$var`; use a function or an array.
  - zsh refuses an unmatched glob (`rm -f x*.log` errors when nothing
    matches).
- Commit test-first, one commit per piece. End each message with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Commit only
  files you changed. Never stash, reset or switch branches.
- Push `main`. Read CI and fix what is red before calling the work done.
- **When you finish, write your own handoff the same way:** a
  self-contained `docs/HANDOFF-PROMPT-<ITEM>.md` that covers what was done
  (commits, CI run id), the proof, what is out of scope, what remains, and
  these rules. It must contain no secrets. Commit it, push it, and print it
  in full.
