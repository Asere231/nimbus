# Handoff — the SSH key exchange is post-quantum, and what is left after it

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential it names is a lab placeholder that
Nimbus accepts and a real cloud would not.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go (the main module is
stdlib-only) that serves Azure, AWS and GCP from one process, with a live
web visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform (azurerm, aws, google), `az`, `aws`, `gcloud`, `kubectl`,
`docker`, `ssh`. The owner, Bryan, studies enterprise cloud architecture
at work with NO network, which is why it exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 with
  an `## Unreleased` section at the top of `docs/CHANGELOG.md`.
- Mac checkout `/Users/bryananeyrohernandez/nimbus` — this is where Nimbus
  is developed and where CI is pushed from. Windows checkout
  `C:\Users\Bryan\Desktop\nimbus`, for verifying a finished change.
- **Read `CLAUDE.md` first.** It is the ground rules plus every protocol
  fact learned so far, and it is long on purpose. The rules that matter
  most: the main module is stdlib-only; real clients are the spec; write
  the failing test first; check a test's teeth by injecting the bug it is
  meant to catch; prove it with the real client; never claim a step passed
  that was not run; an expired claim in the docs is a defect.
- `docs/ROADMAP.md` says what "finished" means (the five-point enterprise
  offline contract) and holds Shipped / Known limits / Intake.
- Build: `go build -o bin/nimbus ./cmd/nimbus` (`bin/nimbus.exe` on
  Windows). **The module floor is now Go 1.24** — see below.
- Checks before finishing anything: `gofmt -l .`, `go vet ./...`,
  `go test ./...`, `go test -race ./internal/...`.

## What the last session did

Added post-quantum hybrid key exchange to the real sshd in
`internal/sshd`. This had been deferred for several milestones with the
reason recorded in `CLAUDE.md` and `docs/ROADMAP.md`: the hybrids need
`crypto/mlkem`, which is Go 1.24, and the module floor was `go 1.22`.

**What is offered now.** `mlkem768x25519-sha256` — ML-KEM-768 and X25519
together, with `K = SHA-256(K_ML-KEM || K_X25519)` — listed ahead of
`curve25519-sha256`, which stays offered. OpenSSH takes the client's
preference order, so a current client uses the hybrid and a client with no
ML-KEM connects exactly as before. Strict key exchange (the Terrapin fix),
rekeying, publickey-only authentication and the ssh-ed25519 host key are
untouched. `sntrup761x25519-sha512`, the other hybrid OpenSSH offers, is
deliberately NOT offered: NTRU Prime is not in the standard library and
the module takes no cryptographic dependencies.

**The Go floor moved to 1.24.** `go.mod`'s `go` directive, and CI's
`GO_MIN_VERSION`. CI's main toolchain was already `stable`, so the only
1.22 job was `oldest supported Go`, whose stated purpose is to test the
oldest toolchain the project claims to support — so it moved with the
claim rather than being worked around. Two things were fixed in that job
while there: its own comment asked for the toolchain to be CHECKED
(setup-go can hand it a newer Go and the job would pass while testing the
wrong one) and nothing checked it, so it now prints the version and fails
if the major.minor is not `GO_MIN_VERSION`; and its "Linux only" reason
had expired, since that was Go 1.22's Mach-O linker omitting `LC_UUID`,
which 1.24 does not do.

**New code.** `internal/sshd/kexpq.go` holds the hybrid: `hybridSecret`,
`splitHybridInit`, `hybridReply`, and a long comment on why a hybrid
rather than ML-KEM alone. `internal/sshd/kex.go` splits `serverKexAlgos`
(the negotiable algorithms) from `serverKex` (what goes on the wire,
including the strict-KEX marker) and branches `keyExchange` on the
negotiated algorithm. `internal/sshd/kexpq_test.go` holds the tests.

### Two protocol facts that cost the most to establish

Both are now in `CLAUDE.md`; they are repeated here because they are the
reason this was not a half-hour job.

1. **K is written as a STRING, not an mpint, and the wrong choice works
   about half the time.** Every classic method writes the shared secret as
   an mpint; the hybrid's K is a 32-byte hash and goes in as a string. An
   mpint prepends a zero byte when the high bit of the first byte is set
   and strips leading zeros otherwise, so for a random hash the two
   encodings AGREE whenever that bit is clear. Measured with the mpint
   form injected: **4 of 12** real-client handshakes succeeded. An
   intermittent handshake failure is the worst outcome available here and
   strictly worse than one that never works, which is why the encoding is
   chosen per algorithm and `TestTheHybridSecretIsEncodedAsAStringNotAnMpint`
   pins it on a secret chosen to have that bit set, rather than leaving it
   to chance.
2. **Both halves travel in ONE concatenated string, with no length field
   between them.** `KEX_ECDH_INIT` carries the ML-KEM-768 encapsulation
   key (1184 bytes) then the X25519 public key (32); the reply carries the
   ML-KEM ciphertext (1088) then the server's X25519 key (32). They are
   split at the primitives' fixed widths, so a server that split one byte
   early reads a valid-looking X25519 point out of the middle of an ML-KEM
   key — caught here only because `mlkem.NewEncapsulationKey768` validates
   what it is given. The server is the responder and never generates an
   ML-KEM key pair: it encapsulates against the client's. The combination
   ORDER is contract too, ML-KEM first.

OpenSSH 10.3 was the spec for all of it, and it accepted the layout on the
first attempt, which is what settled it.

### How it was proven

Unit tests against the primitives, then the real client. All four
injections were caught by BOTH a unit test and the real client: ML-KEM
half alone, X25519 half alone, halves swapped, and a one-byte-early split.

Against a live EC2 instance on the Mac, OpenSSH_10.3p1:

- default KEX: `debug1: kex: algorithm: mlkem768x25519-sha256`, command
  ran, exit 0.
- `-o KexAlgorithms=mlkem768x25519-sha256`: exit 0.
- `-o KexAlgorithms=curve25519-sha256`: exit 0 — the fallback promise.
- hybrid under `-c aes128-ctr -m hmac-sha2-256`: exit 0, so strict KEX
  still resets the sequence numbers (under GCM nothing on the wire carries
  them, so only this half can tell).
- a 3 MiB transfer with `RekeyLimit=256K`: **7** key exchanges, so
  rekeying works over the hybrid.
- `nimbus ssh pq -- sh -c '...'`: ran the command over the hybrid.
- OpenSSH 10's "WARNING: connection is not using a post-quantum key
  exchange algorithm" is **gone** — zero occurrences in a `-vvv` log where
  it appeared on every connection before.

`gofmt -l .` clean, `go vet ./...` exit 0, `go test ./...` exit 0 (19
packages), `go test -race ./internal/...` exit 0.

### One thing that came with the floor bump and was NOT a bug

Worth reading before trusting a similar diagnosis. Go 1.24's `go vet`
added a non-constant-format-string check, and it found
`notFound(fmt.Sprintf(...))` in `internal/gcp/server.go`. The first
conclusion — that a path carrying a percent sign would come back as
`%!e(MISSING)` — was **wrong**, and wrong by this repo's own documented
trap: the standalone demo that "proved" it used a stand-in `errorf` that
always formats, where the real `sprintf` in that file returns its format
verbatim when there are no args. Measured both ways against the real
handler, `/nosuchapi/v1/100%` came back intact under either spelling.

So vet is right about the SHAPE and the behaviour was already correct. The
call was collapsed to one format to satisfy vet, its comment says plainly
that it is not a fix, and the test written to guard it was **deleted**,
because it passed with the bug injected and a test with no teeth is worse
than none. Two incidental things learned: `go test` runs vet, so an
injection of that kind fails at "build failed" rather than at an assertion
(use `go test -vet=off` to teeth-check one); and after the change nothing
in `internal/gcp` hands those helpers a dynamic string, so `sprintf`'s
`len(args) == 0` guard is unreferenced — recorded, not acted on.

## What is left

**Nothing is in flight.** The repo is clean, pushed, and CI was read.

`docs/ROADMAP.md` holds the remaining work under **Intake**, which is two
entries: the Azure container lease, and one list of the residual gaps
inside Shipped entries. **Intake is built only when a study design needs
one of them** — it is not a backlog to grind through, and an empty-looking
milestone is not a reason to start on it. Do not start an Intake item
unless Bryan asks for it.

A measurement of every Intake sub-item (60 of them, across 13 areas) was
made on 2026-12-08 and written OUTSIDE the repo, at
`~/workspace/nimbus-triage/intake-measurement-report.md`. It sizes the
work and deliberately does not schedule it. Four of its findings are worth
knowing before touching Intake:

- `GET /cluster-access-policies` is unimplemented, so the four EKS access
  policies that DO work cannot be listed.
- An event source mapping silently DROPS `FilterCriteria`,
  `DestinationConfig`, `BisectBatchOnFunctionError` and
  `ParallelizationFactor` — not stored, not echoed. Whether the aws
  provider reads `filter_criteria` back is **unverified**; if it does,
  that is a permanent diff.
- Five settings round-trip cleanly and do nothing: Pub/Sub's
  `deadLetterPolicy`, Cloud Storage's `lifecycle` and
  `encryption.defaultKmsKeyName`, Cloud Run's `scaling` and
  `resources.limits`.
- Intake's "Policy evaluation … both stored, neither evaluated" is wrong
  about the trust policy: it IS evaluated for
  `AssumeRoleWithWebIdentity` and for EC2 instance credentials. The gap is
  plain `sts:AssumeRole` only.

Also outstanding, and not a code task: the NovaBank IaC repo at
`~/workspace/novabank-iac` is local-only (no remote). Its README now holds
four results tables — Mac and Windows, 2026-12-03 and the 2026-12-08
re-validation. Both platforms passed on 2026-12-08.

## Rules for the next session

- Do not re-run the NovaBank IaC validation: it passed on Mac and Windows
  on 2026-12-08.
- Do not re-do the stray `NUL` files fix (`docs/HANDOFF-PROMPT-NUL-FILES.md`)
  or anything in the "do not redo" list of
  `docs/HANDOFF-PROMPT-ARM-IDS.md`.
- No Postgres engine. No WAF. The Fraud service's fail-open vs
  fail-closed question is **undecided in the design** — do not invent an
  answer.
- Plan first and wait for Bryan's approval before editing. Ask rather than
  guess on anything a plan marks for him.
- If the work finds a real Nimbus bug outside the task, STOP and report it
  with the exact client call and response. Do not fix it unless it is a
  one-line test expectation — a runtime fix needs its own plan and Bryan's
  approval.
- Reading CI is part of finishing: `gh run list`, and
  `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed.
  Two known non-failures: the macOS leg is sometimes `cancelled` with
  `steps=0`, which means the runner queue gave up and no step ran (check
  the step count before blaming a change); and the `terraform
  azure-functions` job has a known timer race where a rerun is the first
  fix, not a code change. `TestAnAppsFQDNSurvivesARestart` and
  `TestARelativeHomeIsAbsoluteInTheRunningServer` are FIXED — a new
  failure in either is a finding to investigate, not a flake to rerun.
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
