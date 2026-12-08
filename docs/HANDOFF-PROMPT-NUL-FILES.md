# Handoff — the NUL files are fixed, and what is left after it

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential it names is a lab placeholder that
Nimbus accepts and real Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go (the main module is
stdlib-only) that serves Azure, AWS and GCP from one process, with a live
web visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform (azurerm, aws, google), `az`, `aws`, `gcloud`, `kubectl`,
`docker`. The owner, Bryan, studies enterprise cloud architecture at work
with NO network, which is why it exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 with
  an `## Unreleased` section at the top of `docs/CHANGELOG.md`.
- Mac checkout `/Users/bryananeyrohernandez/nimbus`. Windows checkout
  `C:\Users\Bryan\Desktop\nimbus`.
- **Read `CLAUDE.md` first.** It is the ground rules plus every protocol
  fact learned so far, and it is long on purpose. The rules that matter
  most: the main module is stdlib-only; real clients are the spec; write
  the failing test first; check a test's teeth by injecting the bug it is
  meant to catch; prove it with the real client; never claim a step passed
  that was not run; an expired claim in the docs is a defect.
- `docs/ROADMAP.md` says what "finished" means (the five-point enterprise
  offline contract) and holds Shipped / Known limits / Intake.
- Build: `go build -o bin/nimbus ./cmd/nimbus` (`bin/nimbus.exe` on
  Windows).

## What the last session did

A bounded, Windows-only job: the stray `NUL` files that `go test ./...`
left in the repository there. It was found during the NovaBank IaC
validation on 2026-12-08, recorded in `CLAUDE.md` and deliberately not
fixed in that session, to keep the validation narrow. It is fixed now.

**The bug.** `devNull()` in `internal/sshd/sshd_test.go` and
`internal/sshd/sshdtest/sshdtest.go` returned `"NUL"` on Windows and
handed it to the OpenSSH client as `UserKnownHostsFile=` and
`GlobalKnownHostsFile=` — the Unix `/dev/null` idiom for "do not remember
this host". `ssh.exe` does not resolve that as the null device: it writes
a real file of that name in its working directory, which under `go test`
is the package directory. Five untracked files resulted
(`internal/sshd/NUL` and the same in `internal/engines/vm`, `internal/aws`,
`internal/azure`, `internal/gcp`), each holding real `known_hosts` lines.
Two consequences, the second being the one that can bite: the tree was
dirty after a test run, which a close-out `git status` reads as real
changes; and the host keys really were REMEMBERED between runs, which is
the opposite of the isolation the option was set for. Each test server
mints a fresh host key and takes an ephemeral port, so a reused port with
a changed key is the one case `StrictHostKeyChecking=no` does not wave
through.

**The fix, and why that one.** Bryan chose to delete the platform fork
rather than spell the device differently: `knownHostsFile` now gives each
run an empty `known_hosts` under `t.TempDir()`, which the framework
removes with the rest of the directory, and `devNull()` is deleted from
both helpers so nothing can reach for it again. Unix changes from
`/dev/null` to a discarded temporary file — identical isolation, no
functional difference. His reasoning, worth keeping: *the bug survived
because the Windows path was a fork that only one CI leg ever exercised;
one code path, exercised on all three legs, is the fix for that class of
bug, not just this instance.* Every ssh option is otherwise untouched, no
runtime code changed, the two helpers stay separate (`runSSH` takes an
`extra []string` that `sshdtest.Run` does not), and
`TestAShellAtATerminalCarriesOnWithoutAPTY` was left alone — it has its
own inline `/dev/null` and skips on Windows.

**The guards** are three tests in `internal/sshd/knownhosts_test.go`,
written first and watched fail. The load-bearing assertion is that the
known_hosts path is a REGULAR file: `NUL` and `/dev/null` both `Stat`
successfully, as devices (mode `Dcrw-rw-rw-`), so one assertion catches
both spellings and has teeth on every leg. Teeth-checked by pointing the
helpers back at the device, and then a second time through an absolute
device path (`C:/NUL`) to prove the regular-file gate fires and not only
the absolute-path gate — the Windows run would otherwise never exercise
the gate the Linux legs depend on.

**Three findings that cost a draft each**, all now in `CLAUDE.md`:
- `os.Stat("NUL")` succeeds on Windows whether or not a file of that name
  exists, because the name resolves to the device. A test asking whether
  the file exists has to list directory entries by NAME.
- The first version of the directory check diffed the package directory
  before against after, and **passed against the bug**: the two tests
  above it in the same file had already created the file by the time the
  "before" snapshot was taken. It asserts absolutely now, against the
  whole set of reserved device names (`NUL`, `CON`, `PRN`, `AUX`,
  `COM1`–`COM9`, `LPT1`–`LPT9`) rather than `NUL` alone.
- `filepath.ToSlash` was in the first version of the fix, because a
  backslash is the client's own escape character in a configuration value.
  Measured: OpenSSH 10.3 accepts the plain `C:\...` form, so the
  conversion was doing nothing and was deleted with the reasoning put in
  its place — the repository's standing rule for a guard an injection
  cannot break.

**Proof on Windows** (Windows 11 Home, Go 1.27.4): `gofmt -l .` clean,
`go vet ./...` exit 0, `go test -count=1 ./...` exit 0, `node --test
'test/ui/*.test.js'` 122 pass / 0 fail, and after a full run no file named
after a reserved device anywhere in the tree with `git status` clean. Run
twice in a row to confirm nothing accumulates. `-count=1` matters: Go
caches test results, so a second plain `go test ./...` reports `(cached)`,
the tests never execute, and the side effect never happens — which is why
a session can run the suite twice and see the files once.

**CI is green and the guards are proven BY NAME on the two legs that
never had the bug.** Run 48099032468 on the fix was 30/30 success at the
first attempt. A follow-up run, 48101239606, added the three tests to the
workflow step that re-runs the ssh tests with `-v` and greps
`--- PASS: <name>` for each -- they matched neither its `-run` pattern nor
its name list, so until then the ubuntu and macOS legs had run them only
inside the plain `go test ./...`, where a skip prints nothing and both
helpers skip themselves when `ssh` is missing. It is also 30/30, and that
step now shows all three passing against OpenSSH_10.2p1 on ubuntu and
OpenSSH_10.5p1 on macOS. Windows is excluded from that step by design --
its `ssh.exe` is a different port and the by-name claim is unmeasured
there -- so the Windows proof is the local measurement above.

One macOS job needed a rerun, and the reason is worth knowing because it
looks like a failure and is not: its first attempt concluded `success`
while returning INCOMPLETE telemetry -- the API was missing step records
1 and 7 to 10 and 21, two present steps had `null` conclusions, and the
log stopped at the same point with no trace of the step or its `ssh -V`.
Re-fetching gave an identical partial view, so it was not logs still
being assembled. Nothing could be proven from it either way; attempt 2
was complete and passed. **A step absent from the API's list is not a
step that was skipped**: the API lists skipped steps explicitly, with
conclusion `skipped`, which is how Windows's exclusion and the Linux-only
`go test -race` both appear.

**`go test -race` was not run, and that is not a gap.** It needs cgo, and
on this Windows machine `CGO_ENABLED=0` with no `gcc` on PATH makes it
fail with `go: -race requires cgo` before a single test binary is built.
CI's Linux leg is what runs `-race`, and all six races recorded in
`CLAUDE.md` were caught there. Do not report it as passing on Windows and
do not read its failure as a regression.

## What is left

**No milestone is current.** `docs/ROADMAP.md` says the next one starts
from Intake only when a study design needs something there.

1. **Carry the two Windows IaC commits to the Mac.** Still open, and it
   needs the Mac. The NovaBank IaC is a LOCAL git repo, not on GitHub:
   Mac `~/workspace/novabank-iac`, Windows
   `C:\Users\Bryan\workspace\novabank-iac` (at `dbd9fd1`). The Mac copy
   has neither Windows commit. Both are README-only and were exported as
   patches to `C:\Users\Bryan\workspace\`:
   - `0001-README-Windows-test-results-for-us-a-and-eu-a-alongs.patch`
   - `0002-README-Windows-test-results-for-the-2026-12-08-re-va.patch`

   On the Mac, `git am` them in that order. **Never overwrite the Mac copy
   with the Windows copy, or vice versa** — each holds results the other
   lacks. After they are applied the Mac README holds all four result
   tables (Mac Dec 3, Windows Dec 3, Mac Dec 8, Windows Dec 8).
2. **Post-quantum SSH key exchange.** Deliberately left for last. The
   hybrids need `crypto/mlkem`, which is Go 1.24, and this module's floor
   is `go 1.22` with a CI job pinned to it — so it cannot be built without
   first raising the floor, and raising the floor is its own decision with
   its own CI risk. OpenSSH 10 prints `** WARNING: connection is not using
   a post-quantum key exchange algorithm` on every connection; that
   warning is true and harmless. **Do not start this without asking Bryan
   first.**
3. **The residual Intake items**, which `docs/ROADMAP.md` lists: the Azure
   container lease item, and the list of gaps inside shipped entries.

## How to verify the fix on either platform

```bash
cd <checkout>
go test -count=1 ./internal/sshd/...          # the three guards
git status --short                            # must be clean
find . -name 'NUL' -not -path './.git/*'      # must print nothing
```

On Windows, if a `NUL` file is already in the tree from an older build,
delete it with **Git Bash `rm`**. PowerShell and .NET cannot: the name
resolves to the device and they report `Access to the path '\.\NUL' is
denied`. Git Bash can because MSYS bypasses Win32 reserved-name
resolution.

## Windows notes that will otherwise cost you time

All measured, all in `CLAUDE.md`:

- **Git Bash rewrites anything shaped like a Unix path.** `MSYS_NO_PATHCONV=1`
  fixes it. Suspect it FIRST when a Windows result is strange. Git Bash's
  `/tmp` is also invisible to Windows binaries — a Python or Go program
  given `/tmp/x` looks on `C:\tmp`.
- **Windows PowerShell 5.1 splits an unquoted `-name=value` at a dot**, so
  `terraform plan -var-file=us-a.tfvars` arrives as two arguments. Quote
  it. `&&` is also not a chain operator there; use `;` with `if ($?)`.
- **`core.autocrlf=true` lives in Git for Windows's SYSTEM config**, which
  `git config --global` never shows. This repo is safe because
  `.gitattributes` pins LF; a repo without one is not.
- **The certificate STORE is the trust mechanism**, not `SSL_CERT_FILE`:
  the azurerm provider ignores that variable on Windows. `nimbus cert`
  prints the `CurrentUser\Root` command, which needs no elevation but
  raises a confirmation dialog, so it fails outright from a
  non-interactive shell.
- **`nimbus env azure` emits PowerShell on Windows**, so the documented
  `eval "$(nimbus env azure)"` is a no-op there. Dot-source a `.ps1`
  instead, and re-source it for each separate tool invocation — shell
  state does not persist between them.

## Rules for the next session

- Read `CLAUDE.md` and `docs/ROADMAP.md` before touching anything.
- Measure first, present a plan, and **wait for Bryan's approval before
  editing**. That rule has held for every job so far.
- Test first, and check the test's teeth by injecting the bug it is meant
  to catch. An injection that does not COMPILE proves nothing, and a
  `-run` pattern that matches no test reports a clean pass.
- Close out with `gofmt -l .`, `go vet ./...`, `go test ./...` and
  `node --test 'test/ui/*.test.js'`. Then read CI with `gh run list` and
  `gh run view --log-failed` on the pushed commit, and fix what is red.
  Local green is not CI green.
- Two CI failures that are not regressions: a macOS job marked `cancelled`
  with `steps: 0` after about 15 minutes is the hosted-runner queue giving
  up — rerun it; and the azure-functions timer job has a known race —
  rerun it once before investigating.
- Never claim a step passed that was not run, and never invent progress.
  An expired claim in the documentation is a defect: correct it rather
  than leaving it, but keep a dated measurement with provenance as the
  record of what was true then.
- As your last step, generate a new self-contained handoff prompt for a
  fresh Claude account with zero context, write it to
  `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push it, and print it in
  full in the chat. No secrets in it.
