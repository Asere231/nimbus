# Handoff: blob conditional headers, public access as one setting, and four saved writes; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-05, on `main`)

Three report-only Azure blob bugs, all measured before anything changed.
Bryan approved widening the third to the three other writes that had the
same gap.

### Measured before

Binary at `5bdba71`, scratch server `--persist --clouds azure` on
4840/4841/4845, az 2.90.0 with its own `AZURE_CONFIG_DIR`, account
`stblobcond`.

1. **Conditions ignored.** Each of these exited 0:
   - `az storage blob download --if-match '"0x8D00000000000"'` (a stale
     ETag);
   - `az storage blob upload --overwrite --if-none-match '*'` over an
     existing blob;
   - `az storage blob delete --if-unmodified-since 2020-01-01T00:00Z`,
     which DELETED the blob.

   No code in `internal/azure/storage` read any of the four headers.
2. **Public access split in two.**
   - `az storage container-rm update --public-access blob` answered `blob`,
     and ARM read back `blob`, but `az storage container show` reported no
     public access. The ARM hook called `CreateContainer`, which does
     nothing to a container that already exists, and it never saved.
   - The reverse: `az storage container set-permission --public-access
     container` made the data plane say `container`, while
     `container-rm show` still said `None`.
3. **Writes not saved.**
   - Set Container Metadata to `owner=second`, then a restart: the
     container came back as `owner=bryan`, an OLDER value a later blob
     upload had happened to save. The first measurement passed for exactly
     that reason.
   - Set Blob Metadata (`tier=gold`) and Set Blob Properties
     (`text/x-nimbus`) were both lost on restart.
   - Put Block List, via an az-generated SAS and curl: `PUT ?comp=block`
     201, `PUT ?comp=blocklist` 201, GET `abc`; after the restart, `404
     BlobNotFound`.

### What the sources say (read 2026-12-05)

- **Microsoft, "Specifying conditional headers for Blob service
  operations":**
  - Statuses: on reads, a failed `If-Modified-Since` or `If-None-Match` is
    304 and a failed `If-Unmodified-Since` or `If-Match` is 412; on writes,
    every failure is 412.
  - Reads combine as `If-Match && If-Unmodified-Since && (If-None-Match ||
    If-Modified-Since)`.
  - On writes, `If-None-Match` decides over `If-Modified-Since` and
    `If-Match` over `If-Unmodified-Since`; any other combination is 400.
  - The page names no error code.
- **azure-storage-blob 12.31.1:**
  - `ConditionNotMet` is in `StorageErrorCode` and maps to
    `ResourceModifiedError`.
  - `upload_blob(overwrite=False)` sends `If-None-Match: *` and rewrites a
    `ConditionNotMet` message to `BlobAlreadyExists` itself
    (`_upload_helpers.py:47`). So 412 `ConditionNotMet` is what the client
    expects, not 409.

### Built

- **`internal/azure/storage/conditions.go`, `conditionsHold`.**
  - Applies the four headers on: Get Blob, Get Blob Properties (HEAD), Get
    Page Ranges, Put Blob, Copy Blob (its destination), Put Block List, Put
    Page, Append Block, Set Blob Metadata, Set Blob Properties and Delete
    Blob.
  - Statuses and combination rules as above. `*` works; values are
    compared with or without quotes; a comma-separated list is honoured.
  - Dates are compared at whole seconds, because that is all Last-Modified
    carries.
  - With no blob, `If-Match` fails (412) for a write that would create.
    Every other operation's missing blob is still its own 404.
  - A 304 carries no body, just ETag and Last-Modified.
- **Wiring, in `blobops.go`:**
  - Conditions are checked after the lease check and before the operation
    runs, so a refused write changes nothing.
  - Get Block List is not judged: Azure gives it `x-ms-if-tags` only.
- **Public access as one setting:**
  - `storage.go`: an ARM container PUT/PATCH sets the level of an existing
    container (`Container.SetPublicAccess`) and saves the account.
  - Set Container ACL announces `changed(..., "access")`, and
    `mirrorDataPlaneContainer` writes `properties.publicAccess`
    (`None`/`Blob`/`Container`) into the ARM resource through
    `store.Update`.
  - The mirror of a data-plane create uses the container's real level
    instead of always writing `None`.
- **Saved writes:** Set Container Metadata (`blob.go`), Set Blob Metadata,
  Set Blob Properties and Put Block List (`blobops.go`) now call
  `h.persist`.

## Commits

- `920de56` Tests: `internal/azure/storage/conditions_test.go`,
  `internal/azure/storage/writepersist_test.go`,
  `internal/azure/storage_access_test.go`
- `1b6969b` The fix
- `68c74ac` Docs:
  - ROADMAP: a new Shipped entry (55 Shipped now; Intake is unchanged at
    12, because these three were never Intake entries), and the two
    "no blob operation honours `If-*`" claims corrected.
  - CHANGELOG Unreleased.
  - CLAUDE.md: two facts.
- this handoff doc

CI:
- Run 47561836687 on the fix commit
  1b6969bcc63f9f0d23b15fd1abfa5d831d0452e4: all 30 jobs success, on
  attempt 1.
- Run 47561987865 on the docs commit
  68c74acfa7869cdf5a4fae1e710c81d908ecfb5a: all 30 jobs success on
  attempt 2, and `test (macos-latest)` ran 13 steps. Attempt 1 failed
  only `terraform azure-functions`, with "the host did not record the
  timer invocation". The log shows the timer had fired
  (`NIMBUS-TIMER-FIRED`, `Host lock lease acquired`), so the step looked
  for the host's "Executed" line before the handler finished. That is the
  known timer race on a docs-only diff, and the identical code had passed
  the job one run earlier. The rerun of that one job passed.

## Proof

### Tests

- `TestAFailedConditionRefusesTheBlobOperation`: 16 cases (304 or 412
  with `ConditionNotMet`); a refused operation leaves the blob unchanged.
- `TestAConditionThatHoldsLetsTheOperationThrough`: 16 cases, including
  unquoted ETags, `*`, an ETag list, the read OR rule, an unreadable date
  ignored, and both write precedence pairs.
- `TestAConditionOnAnAbsentBlob`.
- `TestCopyBlobHonoursItsDestinationConditions`.
- `TestALastModifiedEchoedBackComparesEqual`.
- `TestSetContainerMetadataSurvivesARestart`.
- `TestSetBlobMetadataSurvivesARestart`.
- `TestSetBlobPropertiesSurvivesARestart`.
- `TestABlobCommittedFromBlocksSurvivesARestart`.
- `TestAnARMPublicAccessChangeReachesTheDataPlane`: PUT Blob, PATCH
  Container, PUT None.
- `TestADataPlanePublicAccessChangeReachesARM`.
- `TestAnARMPublicAccessChangeIsSaved`.

Each failed before the fix. The exceptions are the success cases, which
passed both before and after, as they should.

### Teeth-checks

Each injection ran against the whole package and was caught by a named
test:

- conditions always hold;
- no check on reads, on deletes, or on writes;
- an absent blob not judged on create;
- a read's 304 sent as 412, in both the single and the combined branch;
- no whole-second truncation;
- quotes not trimmed;
- only the first ETag in a list read;
- the read OR turned into AND;
- an unreadable date refusing;
- each write-precedence rule dropped;
- each of the four `persist` calls removed;
- the ARM write-through removed;
- the ARM save removed;
- the ACL change not announced;
- the create mirror writing `None`;
- the `access` action ignored.

Three injections first survived and each got a test:

- the combined 304 branch;
- the write precedence, both pairs;
- the quote trim (the first injection did not compile).

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `go test ./...` exit 0,
`go test -race ./internal/...` exit 0, `node --test 'test/ui/*.test.js'`
122/122.

### Real client (az 2.90.0 and curl, fixed binary, fresh scratch home)

Conditions:

| Call | Result |
|---|---|
| download with a stale `--if-match` | `ERROR: The condition specified using HTTP conditional header(s) is not met. ErrorCode:ConditionNotMet`, exit 1 |
| download with its own ETag | exit 0, content `hello` |
| `upload --overwrite --if-none-match '*'` | `ConditionNotMet`, exit 1 |
| `upload` without `--overwrite` | `ErrorCode:BlobAlreadyExists`, exit 1 (the SDK's rewrite of our 412) |
| `delete --if-unmodified-since 2020-01-01T00:00Z` | `ConditionNotMet`, exit 1; the blob still exists |
| `delete --if-match <own etag>` | exit 0; the blob is gone |
| curl `If-None-Match: <etag>` | `304`, 0 bytes |
| curl `If-Modified-Since: <its Last-Modified>` | `304` |
| curl `If-Modified-Since` 2020 | `200` |

Public access:

- `container-rm update --public-access blob`: the data plane says `blob`.
- `container set-permission --public-access container`: ARM says
  `Container`.

Saved writes:

- After container metadata, blob metadata, blob properties and a Put Block
  List commit, with the container metadata as the last write, a restart
  read back:
  - container `owner=second`;
  - blob `tier=gold`;
  - content type `text/x-nimbus`;
  - the block blob `abc` (200).
- After the restart, c2 still read `blob` on the data plane, c3 `Container`
  through ARM, and an anonymous read of a blob in c2 answered 200.

## Real bugs found outside this item

None besides the three extra unsaved writes, which were in this job by
Bryan's choice.

One observation, not investigated and not claimed as a bug: an anonymous
LIST of a `blob`-level container answered 403. Microsoft's `blob` level
does not allow listing, so a refusal is expected. Whether the status
should be 403 or 404 was not checked.

## Out of scope (not built)

- `x-ms-if-tags`.
- The `x-ms-source-if-*` conditions on a copy's source.
- Page sequence-number conditions.
- Container-level conditions: Delete Container, Set Container Metadata,
  Set Container ACL.
- Conditions on lease, Snapshot Blob and snapshot reads.
- Azure's 400 for a write that combines conditions outside the two pairs,
  or that names several ETags. Nimbus evaluates them all instead.
- An unreadable date is ignored (RFC 9110), not refused.

## What remains

Each item needs Bryan's approval of a written, measured plan before
anything is built, one per session:

- **A relative `--home` makes every instance fail to start** (measured):
  Docker refuses the CA bind mount.
- **The google provider's `setMetadata` 404** (measured): changing GCE
  `ssh-keys` in place fails.
- **The in-flight shutdown gap** for container apps, Cloud Run and Cloud
  Functions that are still starting at shutdown.
- **`az login` as a limited service principal fails under
  `--enforce-iam`**: `GET /subscriptions` is evaluated at scope `/`.
- **The `.default` audience keeps a trailing slash** (`aud:
  "6dae42f8-.../"`; Entra v2 gives the bare GUID).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`, 12/30 with `-race`).
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items:

- Blob snapshots / Copy Blob.
- EKS access entries.
- User-delegation SAS.
- Rotation policies.
- The SDK harness.
- The global vault name.
- Module-call plan refs.
- Deployment waiting.
- The container app FQDN.
- The container app port clash.
- DynamoDB index projections.
- The GCP role audit.
- Instance credentials.
- Lambda execution roles.
- Real sshd.
- The instance shutdown leak.
- The cross-cloud reattach of instances.
- The Azure function-apps shutdown.
- GKE in-cluster authorization.
- AKS in-cluster authorization.
- Clusters/functions/services cross-adopting.
- DynamoDB select-and-paging.
- The deployment states.
- This item.

## Rules that held

- **Lab credentials only:** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`. Storage account keys are generated per scratch server
  and are not recorded here.
- **No network at runtime.** Microsoft's documentation was read while
  planning, which is research, not runtime.
- **Scratch servers:**
  - Use an ABSOLUTE `--home <scratch>`, after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by
    PID, and pass `--clouds` explicitly.
  - Start one with `cd <home>` on its own line, then `nohup <binary> start
    ... &` and `echo $! > pid`. Check that the stop worked (`kill -0`)
    before restarting.
- **az against a scratch server:**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca.pem`.
  - `nimbus az register --home <scratch> --azure-port <port> --run`.
  - `az login --service-principal -u 00000000-0000-0000-0000-000000000002
    -p nimbus --tenant 00000000-0000-0000-0000-000000000001
    --allow-no-subscriptions`.
  - Storage data-plane commands take `--account-name` and `--account-key`.
    curl needs `--cacert <scratch>/certs/nimbus-ca.pem` and an
    az-generated SAS.
- **A persistence test must make the write under test the LAST write**
  before the restart. Any later write that does save hides the gap.
- **The tool shell is zsh**, which does not word-split `$A`. Put
  multi-argument commands in a file and run them under `bash`. macOS
  `sed` has no `\b`; use `perl -pi -e` or Python.
- **Teeth-check by copying the file aside and restoring it**, never with
  `git checkout`: that would discard uncommitted work.
- **CI:**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
- **Never stash, reset or switch branches.** macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
