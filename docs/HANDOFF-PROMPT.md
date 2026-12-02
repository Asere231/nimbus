# Handoff: continuing Nimbus from a cold start

You are picking up an in-progress project from another Claude session that
has run out of credits. You have **no context**. Everything you need is in
this repository. Read this file to the end before doing anything.

## 1. What Nimbus is

A from-scratch, **offline** cloud emulator written in Go. Azure, AWS and GCP
all run on the same core, in one process, with a live web visualizer. The
owner is learning cloud engineering by building it, so code is explained in
comments and non-obvious protocol details are written down rather than
merely worked around.

Repository: `github.com/Asere231/nimbus` (branch `main`). Module path
`github.com/Asere231/nimbus`.

## 2. Read these first, in this order

1. **`CLAUDE.md`** — the ground rules AND the accumulated protocol findings.
   It is long and it is the most valuable file in the repo. It is not
   optional reading: most of the ways to get this wrong are already recorded
   in it. In particular it tells you that the main module is **stdlib-only**,
   that the visualizer has **no build step and no CDN**, that **real clients
   are the spec** (match what the azurerm provider / `az` / `aws` /
   `gcloud` / `kubectl` actually send, not what the docs say), and that you
   must **never call real cloud endpoints**.
2. **`docs/ROADMAP.md`** — what is done, what is open. The "Later" section
   near the bottom is the backlog.
3. **`docs/prompts/m28-enterprise-offline-contract.md`** — the owner's own
   brief for the work that remains. This is your task list.
4. **`docs/prompts/m28-triage-report.md`** — an audit of the backlog that
   sorts it into A/B/C/D buckets. **Treat it as a lead, not as truth** — see
   §7.

## 3. Current state, as of 2026-12-02

- **Released: 0.28.0.** `TestTheVersionIsTheSameEverywhere` pins the version
  in three places (`cmd/nimbus/main.go`, `README.md`, `docs/CHANGELOG.md`).
- **Working tree is clean and everything is committed and pushed.**
- **All checks pass locally**: `gofmt -l .`, `go vet ./...`, `go test ./...`,
  and `node --test 'test/ui/*.test.js'`.
- **CI**: the last fully green run is commit `8747916` — all 29 jobs success,
  including both Windows legs, macOS, Linux, and the Terraform example jobs
  for `azure-app` and `aws-irsa`. The release commit `3856fd0` shows one
  **cancelled** job, `test (macos-latest)`, with `steps=0`. That is a hosted
  runner that was never allocated, not a test failure — `CLAUDE.md` records
  this condition and how to tell it apart. It has been rerun; **confirm the
  rerun went green before you trust it**, because nobody has read the result.

## 4. What the previous session did, and how well it is proven

| Change | Verification | Confidence |
|---|---|---|
| EKS Pod Identity Webhook — a pod declaring only a service-account name gets AWS credentials | Proven by hand on Docker Desktop AND exercised by CI on Linux (`examples/terraform/aws-irsa/verify.sh` step 5 asserts the injected env and volume) | **High** |
| ACR token realm host is probed rather than hard-coded (`docker.DaemonHostAddress`) | Docker Desktop by hand: anonymous pull refused, `docker login` succeeded, push/pull round trip. Docker Engine via CI | **High** — but note it is a *probe with a fallback*, and one green run previously fooled the last session into calling it confirmed when it was not. It has since passed repeatedly |
| A startup could delete the write it was racing (`writeMu` in the AWS stream and log stores) | Reproduced only with 8 concurrent copies (6 of 8 failed before the fix); 200 sequential runs all passed. Fixed and green | **High** on the fix; the bug is **not reproducible singly**, so do not expect a single test run to demonstrate it |
| The network view draws a subnet whose network is missing, on the orphan strip | `test/ui/network.test.js`, two rewritten tests | **High** |
| Three stale `docs/ROADMAP.md` claims corrected; two accidentally-tracked Azure Functions build directories removed | Checks pass; nothing references the directories | **High** |

**Nothing in the Enterprise Offline Contract brief (§2 item 3) has been
started.** Do not assume otherwise.

## 5. The one correction that was already applied, so you do not redo it

The triage report tells you to strike stale EKS OIDC / `Federated` principal
sentences from the "Later" section. **Do not.** That entry is already
self-corrected in the roadmap — it says in its own text that it was wrong and
why. The previous session verified this and flagged the triage as mistaken on
that point. This is a worked example of §7.

## 6. How to work here

The milestone workflow is in `CLAUDE.md` and you are expected to follow it:

1. **Plan first.** Read the prompt, `CLAUDE.md` and `docs/ROADMAP.md`, inspect
   the code, then present a short plan and wait for approval before editing.
2. **Ask, do not guess**, on anything the prompt marks "ask the owner".
   Offer 2-3 options with a recommendation.
3. **Test first.** For every client call you support, write a test that
   replays it before implementing.
4. **Prove it with the real client.** The owner runs anything that needs their
   machine (Docker, trusting certificates, installing tools) — tell them
   exactly what to run and what output to paste back.
5. **Stop at the done-criteria.** Do not start the next milestone.
6. **Close out**: all checks green; add new protocol facts to `CLAUDE.md`;
   update `docs/ROADMAP.md` and `docs/CHANGELOG.md`; commit.
7. **Then read CI** (`gh run list`, `gh run view --log-failed`) and fix what is
   red. Local green is not CI green. A job added in your own change has never
   run before — check it specifically.

Build and test:

```bash
gofmt -l . && go vet ./... && go test ./... && node --test 'test/ui/*.test.js'
go build -o bin/nimbus ./cmd/nimbus
```

The visualizer's static files are embedded with `go:embed`, so **rebuild
before checking a UI change in a browser.**

## 7. The two habits that matter most in this repo

**A claim with no test behind it will drift.** This repository has produced
the same defect over and over: a comment, a roadmap entry or a CLAUDE.md
sentence that was accurate on the day it was written and false a milestone
later, surviving because nothing read it. Several were found and fixed
recently. So: **verify before you act on any statement in the docs, including
the triage report and including this file.** A measurement with provenance
("measured on macOS 27, 824 days passes") is a dated record and stays true —
do not "correct" those.

**A weak test drifts like no test, and looks safer doing it.** Before you
believe a test you wrote, **inject the bug it exists to catch and watch it
fail**. Several tests in this repo passed for reasons unrelated to their
names. Note also: an injection that does not compile reports a clean pass on
the previous binary, and a `-run` pattern that matches nothing reports a
clean pass too. Make sure your injection actually selects and builds.

## 8. Constraints you must not break

- **Main module is stdlib-only.** No third-party Go dependencies in
  `github.com/Asere231/nimbus`. Test harnesses needing SDKs live in their own
  module under `test/`.
- **No build step and no CDN** in the visualizer. Plain HTML/CSS/JS in
  `internal/ui/static`. It must work offline.
- **Never call real cloud endpoints.** DNS suffixes stay on
  `*.nimbus.localhost`.
- **Never commit secrets, credentials or `.env` files**, and never hardcode
  an API key, token or password in a source file.
- **Read a file before editing it.**
- **Never save working files, notes or tests to the repository root.** Use
  `/src`, `/tests`, `/docs`, `/config`, `/scripts`, `/examples`.
- Keep files under about 500 lines.

## 9. A known platform limit, so you do not chase it

Azure Functions **does not work on Apple Silicon**. The only image Nimbus
pulls with no arm64 build is
`mcr.microsoft.com/azure-functions/python`; it pulls and builds under
emulation and then the .NET script host faults and sits at 503 forever.
**Rosetta does not fix it** — that was tried properly and the failure merely
changed. An amd64 host is required, which is why CI exercises that example on
`ubuntu-latest`. `docs/TROUBLESHOOTING.md` says so. If the brief asks you to
fix it, the honest outcome may be to prove and document the limit rather than
to work around it, and a shortcut that bypasses the real Functions host is
specifically the wrong lesson to draw here — see the Milestone 20 notes in
`CLAUDE.md`.

## 10. Where to start

1. Confirm the rerun of `test (macos-latest)` on `3856fd0` is green.
2. Read `CLAUDE.md`, then `docs/ROADMAP.md`, then
   `docs/prompts/m28-enterprise-offline-contract.md`.
3. The cheapest high-value item in that brief is the **Milestone 27
   close-out**, which is purely documentation and is genuinely outstanding:
   `docs/ROADMAP.md`'s opening paragraph still says "0.27.0 is Milestone 26"
   even though 0.28.0 has shipped, there is no `docs/prompts/m27-*.md`, the
   Phase 6 tables do not cover M21-M27, and the `0.28.0` entry in
   `docs/CHANGELOG.md` does not name its milestone.
4. Then present a plan for the implementation items and wait for the owner.

Good luck. Write down what you learn.
