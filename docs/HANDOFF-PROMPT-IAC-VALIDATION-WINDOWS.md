# Handoff — the NovaBank IaC validated on Windows, and what is left after it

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
- Checks before finishing anything: `gofmt -l .`, `go vet ./...`,
  `go test ./...`, `go test -race ./internal/...`,
  `node --test 'test/ui/*.test.js'`. **On Windows the `-race` one cannot
  run at all** — see the Windows notes below — so it is CI's job there.

## What the last session did (2026-12-08, Windows)

It ran ONE job: the **Windows leg** of the NovaBank IaC re-validation that
the Mac had passed earlier the same day, and changed nothing else. **It
passed in both regions and nothing regressed.** No Nimbus code was
changed. The commits it made are records, not fixes:

- `35086a6` — `CLAUDE.md`, `docs/CHANGELOG.md`, `docs/ROADMAP.md`.
- `dbd9fd1` in the IaC repo — the Windows results table in its README.

Measured on Windows 11 Home 10.0.26300, Docker Desktop 4.99.0 (engine
29.9.3, amd64), Go 1.27.4, Terraform 1.17.1, azurerm 4.81.0, az 2.92.0,
git 2.54.0, Nimbus at `0000de7`, in a scratch `--home` seeded with the
already-trusted CA so "nothing left" was unambiguous:

| Step | us-a | eu-a |
|---|---|---|
| init / fmt -check -recursive / validate | exit 0 / 0 / 0, lock file unchanged | same code |
| plan | `Plan: 40 to add, 0 to change, 0 to destroy`, 0 warnings, 29/29 `eastus` | 40 to add, 29 `westeurope`, 0 `eastus` |
| apply | 40 added, 201 s | 40 added, 200 s |
| `plan -detailed-exitcode` | 0 | 0 |
| restart (`--persist`, same home), plan again | 0; 67 resources reloaded, no startup warnings, container survived the stop | 0; 67 reloaded |
| Key Vault secret read (bearer token, data plane) | 200, sha256 equals what Terraform wrote | 200, same sha256 |
| message through `batch-queue` (az, Shared Key, base64) | az exit 0, popReceipt returned | same |
| function invocation | `NOVABANK-BATCH body=...`, `Executed 'Functions.batch' (Succeeded, Duration=58ms)`, fired ~1 s; no lease/listener error after the restart | same, `Duration=55ms` |
| Ledger DB query | not possible — unchanged known limit, Nimbus runs no database | same |
| destroy | 40 destroyed, 82 s | 40 destroyed, 82 s |
| nothing left | state empty, no novabank container, no Nimbus-built image, no `nimbus` process, only the subscription in the store | same |
| no US<->EU replication | n/a | 67 eu-a resources, 0 `us-a` and 0 `eastus` references in the store |

**The sync was settled by hashes instead of a folder copy.** The previous
handoff said to copy the Mac IaC folder to Windows before validating. That
turned out to be unnecessary and was replaced by a cheaper, stricter
check: git blob hashes are computed on LF-normalised content, so they are
directly comparable across machines. `main.tf`, `providers.tf`,
`variables.tf`, `outputs.tf`, both `.tfvars.example` and
`.terraform.lock.hcl` were **identical** on both copies; only `README.md`
differed, by design, because each machine keeps its own results table.
`functions/` was not compared by hash and did not need to be — the live
function check IS its verification, since a stale or wrong handler cannot
produce `Executed 'Functions.batch' (Succeeded)` for the exact message
just enqueued.

### The two things it learned, now in CLAUDE.md

- **`go test -race` cannot run on Windows without a C toolchain.** The
  race detector needs cgo; with `CGO_ENABLED=0` and no `gcc` on PATH it
  fails with `go: -race requires cgo` before a single test binary is
  built, and forcing `CGO_ENABLED=1` only moves the error to
  `cgo: C compiler "gcc" not found`. CI's Linux leg is what runs it, and
  that is where all six races in CLAUDE.md were caught. Do not read the
  failure as a regression, and do not report that check as passing on
  Windows when it never ran.
- **`nimbus env azure` emits PowerShell on Windows**, so the documented
  `eval "$(nimbus env azure)"` is a no-op there. It prints
  `$env:ARM_CLIENT_ID = "..."` rather than `export ARM_...=...`, including
  `$env:AZURE_STORAGE_CONNECTION_STRING` for `--storage-account`, and
  there is no format flag. Dot-source it from a `.ps1`. Neither shell
  keeps variables between separate tool invocations, so a driver must
  re-source it for every command.

## What is left

Nothing is urgent. `docs/ROADMAP.md` says no milestone is current, and the
next one starts from Intake only when a study design needs something there.

1. **Carry the two Windows IaC commits to the Mac.** This is the only
   open action from the last session, and it needs the Mac. The NovaBank
   IaC is a LOCAL git repo, not on GitHub: Mac `~/workspace/novabank-iac`,
   Windows `C:\Users\Bryan\workspace\novabank-iac` (now at `dbd9fd1`).
   The Mac copy does not have either Windows commit. Both are README-only
   and were exported as patches to `C:\Users\Bryan\workspace\`:
   - `0001-README-Windows-test-results-for-us-a-and-eu-a-alongs.patch`
   - `0002-README-Windows-test-results-for-the-2026-12-08-re-va.patch`

   On the Mac, `git am` them in that order. **Never overwrite the Mac copy
   with the Windows copy, or vice versa** — each holds results the other
   lacks. After they are applied, the Mac README holds all four result
   tables (Mac Dec 3, Windows Dec 3, Mac Dec 8, Windows Dec 8) and the two
   copies differ only in which machine committed what.
2. **The stray `NUL` files the test suite leaves on Windows.** A
   `go test ./...` there leaves five untracked files --
   `internal/sshd/NUL`, `internal/engines/vm/NUL`, `internal/aws/NUL`,
   `internal/azure/NUL`, `internal/gcp/NUL` -- because `devNull()` returns
   `"NUL"` and OpenSSH on Windows writes a real file of that name instead
   of discarding the output. See `CLAUDE.md` for the measurement. It
   dirties the tree, so a close-out `git status` can read it as real
   changes, and it means host keys are REMEMBERED between runs, which is
   the opposite of the intent. Delete them with Git Bash `rm`; PowerShell
   and .NET cannot, because the name resolves to the device. The fix needs
   a decision rather than a guess: there is no drop-in Windows spelling of
   `NUL` that ssh honours, so the likely answer is a per-test temporary
   file. Found on 2026-12-08 and deliberately NOT fixed in that session,
   to keep the validation job narrow.

3. **Post-quantum SSH key exchange.** Deliberately left for last. The
   hybrids need `crypto/mlkem`, which is Go 1.24, and this module's floor
   is `go 1.22` with a CI job pinned to it — so it cannot be built without
   first raising the floor, and raising the floor is its own decision with
   its own CI risk. OpenSSH 10 prints
   `** WARNING: connection is not using a post-quantum key exchange
   algorithm` on every connection; that warning is true and harmless.
   Do not start this without asking Bryan first.
4. **The residual Intake items**, which `docs/ROADMAP.md` lists: the Azure
   container lease item and the list of gaps inside shipped entries.

## How to re-run the validation (Windows)

Terminal 1 — Nimbus, offline. A scratch `--home` keeps the run clean, and
it needs the already-trusted CA copied in or azurerm will not trust it
(the server certificate is reissued from that CA on start, so no
re-trust):

```powershell
mkdir C:\Users\Bryan\.nimbus-novabank-val\certs
copy C:\Users\Bryan\.nimbus\certs\nimbus-ca.pem C:\Users\Bryan\.nimbus-novabank-val\certs\
copy C:\Users\Bryan\.nimbus\certs\nimbus-ca-key.pem C:\Users\Bryan\.nimbus-novabank-val\certs\
cd C:\Users\Bryan\Desktop\nimbus
go build -o bin\nimbus.exe .\cmd\nimbus
.\bin\nimbus.exe start --clouds azure --persist --home C:\Users\Bryan\.nimbus-novabank-val
```

Terminal 2 — PowerShell, because the env output is PowerShell:

```powershell
cd C:\Users\Bryan\workspace\novabank-iac
C:\Users\Bryan\Desktop\nimbus\bin\nimbus.exe env azure > azenv.ps1   # lab values, not secrets
. .\azenv.ps1
copy us-a.tfvars.example us-a.tfvars        # *.tfvars is git-ignored
terraform init ; terraform fmt -check -recursive ; terraform validate
terraform plan "-var-file=us-a.tfvars" "-out=us-a.tfplan"   # must be 40 to add
terraform apply -auto-approve us-a.tfplan
terraform plan "-var-file=us-a.tfvars" -detailed-exitcode   # must be 0
# restart Nimbus with the same --home and --persist, then the same plan again,
# then the three live checks below, then:
terraform destroy "-var-file=us-a.tfvars" -auto-approve     # must be 40 destroyed
# repeat the whole cycle with eu-a.tfvars
```

The three live checks, which are the half that matters — "still listed" is
not the assertion, "still works" is:

1. **Key Vault secret**: POST
   `https://localhost:4701/{ARM_TENANT_ID}/oauth2/v2.0/token` (form
   `grant_type=client_credentials`, `client_id`, `client_secret`,
   `scope=https://vault.azure.net/.default`), then GET
   `{key_vault_uri}secrets/postgres-admin-password?api-version=7.4` with
   `Authorization: Bearer`. Expect 200 and a value equal to what Terraform
   wrote — compare a sha256, do not print the value. On Windows,
   PowerShell's `Invoke-WebRequest` uses the certificate store, so no CA
   bundle argument is needed.
2. **Queue**: `nimbus env azure --storage-account stnovabank<rc>queue`
   sets `AZURE_STORAGE_CONNECTION_STRING`; dot-source it, then
   `az storage message put --queue-name batch-queue --content <base64>`.
   **Base64 is not optional.** The Functions host decodes a queue
   message's text as base64; sent as plain text, `az` answers 201 and the
   host dequeues it ONCE, moves it straight to `batch-queue-poison`,
   deletes the original and logs only `Message has reached
   MaxDequeueCount of 5` — no invocation, no exception. It reads exactly
   like a broken queue trigger or a lost lease and is neither. In
   PowerShell:
   `[Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($msg))`.
   `az` also needs `REQUESTS_CA_BUNDLE` pointed at the run's
   `certs\nimbus-ca.pem`.
3. **Function**: `docker logs` the
   `nimbus-fnapp-func-novabank-<rc>-lab-*` container and expect
   `NOVABANK-BATCH body=<msg>` and
   `Executed 'Functions.batch' (Succeeded)`, plus NO `LeaseNotPresent`,
   `LeaseIdMismatch`, `was unable to start` or
   `Singleton lock renewal failed` after the restart. **The lease grep is
   the load-bearing half**: the trigger can fire once more after a restart
   even when the lease was lost, so a count that went up is not proof on
   its own. The handler logs at WARNING, and `host.json` sets
   `maxPollingInterval` to 2 s, so it fires in about a second.

The Ledger DB query is a known limit, not a failure: Nimbus models
Postgres flexible servers and runs no database, so the FQDN resolves to
loopback and 5432 is actively refused. Do not build a Postgres engine to
close it without being asked.

## Windows notes that will otherwise cost a cycle each

All of these are in `CLAUDE.md` under "Host and platform facts"; these are
the ones this job runs into.

- Check `git config --show-origin --get-all core.autocrlf` — Git for
  Windows sets `core.autocrlf=true` in the SYSTEM config, which `--global`
  never shows. This repo has a `.gitattributes` pinning LF, so do not
  reformat Go files on Windows unless `gofmt -l .` proves they need it.
  A fresh pull of this repo is gofmt-clean.
- Trust: run `nimbus cert` and follow what it prints; on Windows the
  certificate STORE is the mechanism (`CurrentUser\Root`, no elevation).
  Do not set `SSL_CERT_FILE` and expect azurerm to honour it — it does
  not, on Windows or macOS.
- PowerShell: `&&` does not chain as in bash/zsh — use `;`. PowerShell 5.1
  splits an unquoted `-name=value` argument at a dot, so write
  `"-var-file=us-a.tfvars"` in quotes. A native command's stderr (such as
  `az`'s preview warning) surfaces as a `NativeCommandError` even on exit
  0 — read the exit code, not the error record.
- **Git Bash rewrites anything shaped like a Unix path, and a `/tmp` path
  written by bash is NOT visible to a Windows binary** such as `python` or
  `go`: inside a script or heredoc it is looked up on the current drive
  (`C:\tmp`). This cost a step in the last session. Use absolute
  `C:/...` paths when a Windows program will read them;
  `MSYS_NO_PATHCONV=1` turns the argument rewriting off. Suspect the shell
  FIRST when a Windows result is almost right.
- Use `gcloud.cmd`, not `gcloud`, from Git Bash (not needed for this job,
  but it is the same trap).
- Smart App Control on Windows 11 Home can block unsigned Go binaries
  unpredictably and cannot be excluded from. It did not interfere in the
  last two runs.

## Rules for the next session

- Plan first, and wait for Bryan's approval before editing. Ask rather
  than guess on anything the prompt marks for him.
- Do not widen the job. If a validation finds a real regression, STOP and
  report it with the exact command, the exit code and the first failing
  line. A Nimbus runtime fix needs its own plan and his approval; a
  one-line IaC expectation error may be fixed in place.
- Bryan runs anything that needs his machine (Docker, trusting a
  certificate, installing a tool, anything on the other machine). Tell him
  exactly what to run and what to paste back.
- Reading CI is part of finishing: `gh run list`, `gh run view
  --log-failed`. Two things to know before blaming a change: the macOS leg
  is sometimes cancelled with `steps=0` (the hosted-runner queue gave up
  and no step ran — check the step count via
  `gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`), and the
  `terraform azure-functions` job has a known timer race where a rerun is
  the first move, not an investigation. `TestAnAppsFQDNSurvivesARestart`
  and `TestARelativeHomeIsAbsoluteInTheRunningServer` are FIXED — if
  either fails again that is a new finding to report, not a flake to
  rerun.
- Close out the same way every session does: all checks green, any new
  protocol fact added to `CLAUDE.md` WITH its evidence, `docs/ROADMAP.md`
  and `docs/CHANGELOG.md` updated if what is shipped or known changed, one
  clear commit, pushed, CI read and fixed if red.
- **As your last step, generate a new self-contained handoff prompt for a
  fresh Claude account with zero context**, the way this file was
  generated: write it to `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push
  it, print it in full, and include that same instruction so the session
  after you does it too. Put no secret in it, and do not invent progress
  you did not verify.
