# Handoff — the NovaBank IaC validation, and what is left after it

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential named below is a lab placeholder that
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
  `node --test 'test/ui/*.test.js'`.

## What the last session did (2026-12-08, Mac)

It ran ONE job: re-validate the whole NovaBank IaC against the current
`main` and change nothing else. The previous full run was 2026-12-03,
about twenty Nimbus changes earlier, so this was the only thing that could
confirm contract item 3, "Terraform tells the truth", after all of them
together. **It passed in both regions and nothing regressed.** No Nimbus
code was changed; the two commits it made are records, not fixes:

- `471d8f6` — `CLAUDE.md`, `docs/CHANGELOG.md`, `docs/ROADMAP.md`.
- `b5dc4fe` in the IaC repo — the new results table in its README.

Measured on macOS 27 on Apple Silicon, Docker Desktop 4.98.0, azurerm
4.81.0, Terraform 1.16.4, Nimbus at `2e2c735`, in a scratch `--home` so
"nothing left" was unambiguous:

| Step | us-a | eu-a |
|---|---|---|
| init / fmt -check / validate | exit 0 / 0 / 0 | same code |
| plan | `Plan: 40 to add, 0 to change, 0 to destroy`, 0 warnings | same |
| apply | 40 added, 261 s (includes the Functions base-image pull) | 40 added, 198 s |
| `plan -detailed-exitcode` | 0 | 0 |
| restart (`--persist`, same home), plan again | 0; 67 resources reloaded, no startup warnings | 0; 67 reloaded |
| Key Vault secret read (data plane, bearer token) | 200, value sha256 equals what Terraform wrote | 200, same sha256 |
| message through `batch-queue` (az, Shared Key) | az exit 0 | az exit 0 |
| function invocation | `NOVABANK-BATCH body=...`, `Executed 'Functions.batch' (Succeeded, Duration=47ms)`, no lease/listener errors after the restart | same, `Duration=124ms` |
| Ledger DB query | not possible — unchanged known limit, Nimbus runs no database | same |
| destroy | 40 destroyed, 82 s | 40 destroyed, 82 s |
| nothing left | state empty, no novabank container, no function-app image, only the subscription in Nimbus | same |
| no US<->EU replication | n/a | 66 eu-a resources, 0 us-a resources in the store |

It also checked the thing those twenty changes touched: all 13 distinct
provider/type pairs in the applied resources' ids came back camel-case,
`Microsoft.Network/trafficManagerProfiles` included, with zero id/type
casing mismatches. `Microsoft.Web/serverfarms` is lower-case in BOTH the
id and the type, which is what azurerm sends and what real Azure returns,
so that is correct rather than a miss.

### The one thing it learned, now in CLAUDE.md

**The Functions host decodes a queue message's text as base64.** Sent as
plain text, `az storage message put` answers 201 and the host then
dequeues the message ONCE, moves it straight to `batch-queue-poison`,
deletes the original, and logs only `Message has reached MaxDequeueCount
of 5` — no invocation, no exception — for a message Nimbus correctly
reports with `DequeueCount` 1 and a 30 s visibility timeout. It reads
exactly like a broken queue trigger or a lost lease and is neither: the
server was right and the measurement was wrong. Any live proof of a queue
trigger must base64 the text:
`--content "$(printf '%s' "$MSG" | base64)"`. This cost several
measurement cycles, which is why it is written down.

## What is left

Nothing is urgent. `docs/ROADMAP.md` says no milestone is current, and the
next one starts from Intake only when a study design needs something there.
These are the three open threads, in the order they are likely to be asked
for:

1. **The Windows leg of this same validation.** It was NOT run — this
   session was on the Mac and cannot reach the Windows machine. A Windows
   run of the *2026-12-03* code passed us-a and eu-a and is recorded in
   `docs/HANDOFF-PROMPT-NOVABANK-WINDOWS.md`, but nothing has re-run it
   against the current `main`. Before running it, see "Syncing the Windows
   IaC copy" below — the Windows IaC copy is stale and must not be
   validated as it stands.
2. **Post-quantum SSH key exchange.** Deliberately left for last. The
   hybrids need `crypto/mlkem`, which is Go 1.24, and this module's floor
   is `go 1.22` with a CI job pinned to it — so it cannot be built without
   first raising the floor, and raising the floor is its own decision with
   its own CI risk. OpenSSH 10 prints
   `** WARNING: connection is not using a post-quantum key exchange
   algorithm` on every connection; that warning is true and harmless.
   Do not start this without asking Bryan first.
3. **The residual Intake items**, which `docs/ROADMAP.md` lists: the Azure
   container lease item and the list of gaps inside shipped entries.

### Syncing the Windows IaC copy (do this before any Windows validation)

The NovaBank IaC is a LOCAL git repo, not on GitHub.

- Mac: `~/workspace/novabank-iac`, now at `b5dc4fe`.
- Windows: `C:\Users\Bryan\workspace\novabank-iac`, which holds the Mac
  history as of 2026-12-03 plus ONE Windows-only commit, `7395d1c`
  (README only: the Windows results table, PowerShell run steps, US-B
  notes). **The Mac copy still does not have `7395d1c`.**

The order matters, and getting it backwards loses work:

1. On Windows, export that one commit: `git format-patch -1 7395d1c`, or a
   `git bundle`.
2. On the Mac, apply it to `~/workspace/novabank-iac`. **Never overwrite
   the Mac copy with the Windows copy** — the Mac copy holds the test
   fixes and both results tables.
3. Only then copy the Mac folder to Windows, replacing the stale Windows
   copy, and verify before running Terraform: same `main.tf` (40 resources
   in the plan), same `functions/` with its vendored dependencies (no pip,
   no network).

### Windows notes that will otherwise cost a cycle each

All of these are in `CLAUDE.md` under "Host and platform facts" →
"Windows, actually run"; these are the ones this job runs into.

- Check `git config --show-origin --get-all core.autocrlf` — Git for
  Windows sets `core.autocrlf=true` in the SYSTEM config, which `--global`
  never shows. This repo has a `.gitattributes` pinning LF, so do not
  reformat Go files on Windows unless `gofmt -l .` proves they need it.
- Trust: run `nimbus cert` and follow what it prints; on Windows the
  certificate STORE is the mechanism. Do not set `SSL_CERT_FILE` and
  expect azurerm to honour it — it does not, on Windows or macOS.
- PowerShell: `&&` does not chain as in bash/zsh — run commands one at a
  time or use `;`. And PowerShell 5.1 splits an unquoted `-name=value`
  argument at a dot, so write `"-var-file=us-a.tfvars"` in quotes.
- Git Bash rewrites anything shaped like a Unix path; `MSYS_NO_PATHCONV=1`
  turns it off. Suspect the shell FIRST when a Windows result is almost
  right.
- Use `gcloud.cmd`, not `gcloud`, from Git Bash (not needed for this job,
  but it is the same trap).

## How to re-run the validation

```bash
# terminal 1 -- Nimbus, offline. A scratch --home keeps the run clean; it
# needs the already-trusted CA copied in, or azurerm will not trust it:
#   mkdir -p ~/.nimbus-novabank-val/certs
#   cp ~/.nimbus/certs/nimbus-ca.pem ~/.nimbus/certs/nimbus-ca-key.pem ~/.nimbus-novabank-val/certs/
# (the server certificate is reissued from that CA on start, so no re-trust)
cd ~/nimbus && go build -o bin/nimbus ./cmd/nimbus
./bin/nimbus start --clouds azure --persist --home ~/.nimbus-novabank-val

# terminal 2
cd ~/workspace/novabank-iac
eval "$(~/nimbus/bin/nimbus env azure)"      # lab values, not secrets
cp us-a.tfvars.example us-a.tfvars           # *.tfvars is git-ignored
terraform init && terraform fmt -check -recursive && terraform validate
terraform plan -var-file=us-a.tfvars         # must be 40 to add
terraform apply -var-file=us-a.tfvars
terraform plan -detailed-exitcode            # must be 0
# restart Nimbus with the same --home and --persist, then:
terraform plan -detailed-exitcode            # must be 0 again
# then the live checks (see below), then:
terraform destroy -var-file=us-a.tfvars      # must be 40 destroyed
# repeat the whole cycle with eu-a.tfvars
```

The three live checks, which are the half that matters — "still listed" is
not the assertion, "still works" is:

1. **Key Vault secret**: get a token from
   `POST https://localhost:4701/{tenant}/oauth2/v2.0/token` (form
   `grant_type=client_credentials`, `client_id`, `client_secret`, `scope`)
   and `GET {key_vault_uri}secrets/postgres-admin-password?api-version=7.4`
   with `Authorization: Bearer`. Expect 200 and a value equal to what
   Terraform wrote — compare a sha256, do not print the value.
2. **Queue**: `nimbus env azure --storage-account stnovabank<rc>queue`
   prints a connection string; then
   `REQUESTS_CA_BUNDLE=~/.nimbus/certs/nimbus-ca-bundle.pem az storage
   message put --queue-name batch-queue --content "$(printf '%s' "$MSG" |
   base64)" --connection-string "$CS"`. **Base64 is not optional** — see
   the finding above.
3. **Function**: `docker logs` the `nimbus-fnapp-func-novabank-<rc>-lab-*`
   container and expect `NOVABANK-BATCH body=$MSG` and
   `Executed 'Functions.batch' (Succeeded)`, plus NO
   `LeaseNotPresent`, `LeaseIdMismatch`, `was unable to start` or
   `Singleton lock renewal failed` after the restart. The lease grep is
   the load-bearing half: the timer/queue trigger can fire once more after
   a restart even when the lease was lost, so a count that went up is not
   proof on its own.

The Ledger DB query is a known limit, not a failure: Nimbus models
Postgres flexible servers and runs no database, so no DB connection can be
exercised. Do not build a Postgres engine to close it without being asked.

## Rules for the next session

- Plan first, and wait for Bryan's approval before editing. Ask rather
  than guess on anything the prompt marks for him.
- Do not widen the job. If a validation finds a real regression, STOP and
  report it with the exact command, the exit code and the first failing
  line. A Nimbus runtime fix needs its own plan and his approval; a
  one-line IaC expectation error may be fixed in place.
- Bryan runs anything that needs his machine (Docker, trusting a
  certificate, installing a tool). Tell him exactly what to run and what
  to paste back.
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
