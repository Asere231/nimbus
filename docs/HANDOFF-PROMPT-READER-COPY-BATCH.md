# Handoff — Key Vault reader copies and table `$batch`

Written 2026-12-17 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `43218de`, local `main` was level with `origin/main`, and
the tree was DIRTY on purpose: an earlier session had built both items and
run out of weekly usage before committing. This session verified that work,
committed it, documented it and pushed. Commits added: `d9a7409` (Key Vault
reader copies), `895d4ef` (table `$batch`), `385db16` (docs), plus this
handoff's own commit, whose hash is in the final report rather than guessed
here.

## What the job was

A narrow resume, not new work. Two items had been built in the working tree
by the previous session and reported done; the job was to verify that claim,
diagnose a `secret set` failure that session reported in a truncated form,
run the Key Vault live check in full, update the docs' counts, commit, push
and read CI. Explicitly out of scope: Key Vault `Notify`/`EmailContacts`,
`newETag`, a Postgres engine, any other Intake residual, WAF, Fraud.

## What was verified before anything was edited

- **Tree**: 13 modified files and 3 untracked ones
  (`internal/azure/keyvault/snapshot_test.go`,
  `internal/azure/storage/tablebatch.go`,
  `internal/azure/storage/tablebatch_test.go`), 202 insertions and 33
  deletions in the tracked files, matching the previous report. Local
  `main` was 0 ahead and 0 behind `origin/main` after a fetch.
- **Checks on the dirty tree**: `gofmt -l .` empty, `go vet ./...` clean,
  `go test ./...` green, and `go test -race -count=1` green on
  `internal/azure/keyvault` and `internal/azure/storage`.
- **The `secret set` failure did NOT reproduce.** A fresh server built from
  the dirty tree, on alternate ports (UI 4810, ARM 4811, HTTP 4815) with its
  own `--home` (the trusted CA copied in) and its own `AZURE_CONFIG_DIR`,
  answered `az keyvault secret set --vault-name kvsecret1 -n s1 --value
  hello` with the full bundle and `"value": "hello"`. Its cause is
  **unproven**. The likely one: the previous session's server
  (`--home .../kvrace/home`) had its own CA, and its server log shows TLS
  handshake failures from a client presenting another CA's bundle. That is
  a reading, not a measurement. No code was changed for it.
- **A leftover Nimbus was running**: pid 56091, started by the previous
  session, holding ports 4700, 4701 and 4705. It was left alone until Bryan
  approved stopping it, then stopped.

## What was done

1. **Full race leg**: `go test -race -count=1 ./...` printed no failing
   package. The Bash wrapper lost the exit status under zsh, so the evidence
   is the absence of any `FAIL`/`---` line rather than an exit code.
2. **Key Vault live check, in full, az 2.90.0** against the fresh server —
   every command answered successfully: secrets (set twice, show, list,
   list-versions = 2, set-attributes `--enabled false`, delete with a
   `recoveryId`, list-deleted = 1, recover, show after recover), keys
   (create, set-attributes, show, list, delete with a `recoveryId`,
   recover), certificates (create with the default policy, show, list,
   delete, recover) and issuers (create, list = 1, show).
3. **Blob controls, live**: container create, blob upload, download
   (`hi`), snapshot (`2026-12-18T02:47:46.1229920Z`), lease acquire, a
   delete under the lease refused `LeaseIdMissing` as designed, lease
   release, delete with `--delete-snapshots include`, `exists` = False.
4. **Table `$batch`, live, azure-data-tables 12.7.0**: two upserts in one
   `submit_transaction`; a mixed create/replace/delete (rows
   `['1','2','4']`, row 1's `v` = 99); a transaction whose second create
   collides, refused with `TableTransactionError | 1:The specified entity
   already exists.` and the rows identical before and after; and the SDK's
   own cross-partition guard refusing before sending.
5. **Commits**, one per change, each with its tests: `d9a7409` and
   `895d4ef`.
6. **Docs** (`385db16`), with `go test ./internal/core/` green first:
   - `docs/SHORTCOMINGS.md`: **72** = 23 deferred + 45 Known limits + 4
     findings. Bryan's brief said 73; 23 + 45 + 4 is 72, which was raised
     before editing and confirmed. The Storage tables row is gone from
     Deferred work and the area is listed as closed ("Eight still defer
     work; six are closed"); finding 1 (the reader copy) is removed and the
     rest renumbered. Stale lines fixed: "How the 77 was counted" → 72,
     "8 is enumerated" → 4, "One of the eight findings" → four, "not
     counted in the 77" → 72, "129 entries" → 131. These counts were
     updated BY HAND; only the total-equals-breakdown, findings-listed and
     Known-limits checks are mechanical.
   - `docs/ROADMAP.md`: a Shipped entry (Shipped is now 131, and the head
     count had to move from 130 — `TestTheRoadmapHeadCountsWhatLaterHolds`
     caught it); Intake → Storage tables now says "nothing outstanding";
     Intake → Key Vault drops the reader-copy sentence and records the
     finding below.
   - `docs/CHANGELOG.md`: an entry under Unreleased.

## A finding recorded and not fixed

**A certificate DELETE answers with the ordinary certificate bundle, not
the deleted one.** `az keyvault certificate delete` prints `"recoveryId":
null` and `"scheduledPurgeDate": null`, where key and secret deletes print
both. `internal/azure/keyvault/certs.go` writes `certBundleJSON` on DELETE
while `deletedCertJSON` exists beside it; HEAD before this job had the same
line, so it predates the reader-copy change. The recovery id IS stored. In
ROADMAP Intake → Key Vault and in the SHORTCOMINGS Key Vault row. Its own
job later.

## What could not be re-measured

The previous session reported its reproduction test showed 18 races and 4
failures against the old code; the test file's own comment says ELEVEN for
the key case. This session tried to re-measure by running the new tests
against HEAD's keyvault code in a copy of the tree, and it does not build:
the tests use the new `DeleteSecret`/`DeleteKey`/`DeleteCertificate`
signatures (recovery id passed in). So the race count is the previous
session's claim, not a measurement made here. The previous session's
teeth-check (18 injections, 17 bite, the one without teeth being the issuer,
which never raced) was likewise not repeated.

## CI

Run `50212503913` on `headSha` `385db1657a6fcf4ccf26224e2449d723f4c53e58`
(the docs commit, which carries both code commits beneath it):
**conclusion `success`, 30 of 30 jobs `success`** — read with
`gh api repos/Asere231/nimbus/actions/runs/50212503913/jobs`, filtering for
any conclusion other than success, which returned none. The CI run on this
handoff's own commit is reported in the final message, not here.

## Disk

`df -h /System/Volumes/Data`: **6.9 GiB free at the start**, 14 GiB after
`docker system prune -f`, `docker volume prune -f`, `uv cache clean`,
`npm cache clean --force` and `rm -rf ~/Library/Caches/*`; **13 GiB at the
end**. Trash was not touched. No Nimbus containers left (`docker ps -aq
--filter label=nimbus.role` = 0). The az config this session used was its
own (`AZURE_CONFIG_DIR` in the scratchpad), so Bryan's `~/.azure` is
untouched.

## What remains

Nothing of this job. Next, when chosen: the certificate delete response
above. Everything else in Intake stays as it was.

## Instruction for the next session

Verify before trusting: `git status`, `git log --oneline -5`, run the
suite. This handoff is a claim, not proof. Write only what was measured;
never claim a step passed that was not run. Read CI on the pushed commit's
`headSha`, including a docs-only one; known non-failures are in ROADMAP's
`## Reading CI`.
