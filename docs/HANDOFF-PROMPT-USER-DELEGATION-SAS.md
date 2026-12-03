# Handoff — user delegation SAS and stored access policies, and what comes after

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. No secret, token or
password is in it; every credential below is a lab placeholder that Nimbus
accepts and real Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator in Go (the main module is stdlib-only)
that serves Azure, AWS and GCP from one process, with a live web visualizer
at http://localhost:4700. Real clients drive it unmodified: Terraform
(azurerm), `az`, `aws`, `gcloud`, `kubectl`, and Microsoft's Python SDKs.
The owner, Bryan, studies enterprise cloud architecture at work with NO
network, which is why it exists.

- GitHub `github.com/Asere231/nimbus`, branch `main`, version 0.29.0 plus an
  `## Unreleased` section in `docs/CHANGELOG.md`.
- Mac checkout: `/Users/bryananeyrohernandez/nimbus`. Develop on the Mac.
- Read `CLAUDE.md` first: ground rules and every protocol fact so far. Then
  `docs/ROADMAP.md`: "Later" is sorted into Shipped, Known limits and
  Intake, and **Intake is built only when a study design needs it, one item
  per session, with Bryan's say-so.**
- Build: `go build -o bin/nimbus ./cmd/nimbus`
- Checks before any commit: `gofmt -l .`, `go vet ./...`, `go test ./...`,
  `go test -race ./internal/...`, and `node --test 'test/ui/*.test.js'` if
  the visualizer changed.

## What was done (2026-12-03)

The Azure Storage SAS intake item: **user delegation SAS** and **stored
access policies**, plus a bug found on the way in **Set Container ACL**.
Blob service only.

**Set Container ACL** (`internal/azure/storage/acl.go`) used to answer 200
and keep nothing -- measured with azure-storage-blob 12.31.1:
`set_container_access_policy(..., public_access="blob")` then
`get_container_access_policy()` returned `{'public_access': None,
'signed_identifiers': []}`. It now replaces both halves, as Azure does: up
to five `SignedIdentifier`s (Id 1..64 characters, times readable) and the
`x-ms-blob-public-access` level, where an ABSENT header means private (that
is how azurerm turns public access off: no header, no body). A refused call
changes neither half. Both persist with `--persist`. Get Container ACL
returns them.

**Stored access policies** (`withStoredPolicy` in `sasauth.go`): a service
SAS naming `si` takes `sp`, `st` and `se` from the container's policy, read
on every request, so expiring, narrowing or deleting the policy revokes
tokens already issued. A field in both the token and the policy is 400
`InvalidQueryParameterValue`; a missing policy, or `sp`/`se` in neither, is
403 `AuthenticationFailed`. Those codes are Nimbus's choices (Microsoft
documents the 400 status only). `si` on an account SAS or a user delegation
SAS is refused by name.

**User delegation keys and SAS** (`internal/azure/storage/delegation.go`):

- `POST /?restype=service&comp=userdelegationkey` with a bearer token issues
  a key: `SignedOid`/`SignedTid` are the token's `oid`/`tid`; Start and
  Expiry must both be within seven days, expiry after start and in the
  future (400 `InvalidXmlNodeValue` otherwise -- code ours). Shared Key and
  SAS callers are refused (403 `AuthenticationFailed`, code ours).
- The key Value is DERIVED: HMAC over (oid, tid, skt, ske as unix seconds,
  sks, skv) with a per-account secret (`delegationSecret` in
  `account.json`), persisted, separate from the account keys. So a key
  survives a restart and an account-key regeneration, and a token claiming
  another principal or a longer key window cannot verify even if re-signed
  with a genuine key value.
- A user delegation SAS is checked in the 28-field layout of sv 2026-04-06
  and later (no trailing newline), then the key's window, the token's
  window, `sip`/`spr`, `sp`, and last the principal's RBAC. Older versions,
  `si`, `saoid`, `suoid`, `skdutid`, `sduoid`, `srh`, `srq` and `sks`
  other than `b` are refused by name; `scid` is accepted.
- RBAC (`authorizeStorage` in `internal/azure/authz_data.go`), only under
  `--enforce-iam`: minting needs
  `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`
  at the account; using the SAS needs the skoid principal's blob DataAction
  (`blobs/read|write|delete`) at the container. The four Storage Blob roles
  are now Microsoft's published definitions and Storage Blob Delegator
  (`db58b8e5-c6ad-4a2a-8342-4190687cbf4a`) is added.

**Tests:** `acl_test.go`, `policy_test.go`, `delegation_test.go` in
`internal/azure/storage`, and `internal/azure/storage_delegation_test.go`
(real role assignments through the stack). Real-client tokens are fixtures:
four stored-policy tokens and four user delegation tokens from
azure-storage-blob 12.31.1 (sv 2026-10-06) and az 2.90.0's 12.29.0b1
(sv 2026-04-06). About 25 injected bugs each fail a test (any signature,
SAS or key expiry ignored, oid or key expiry left out of the derivation,
RBAC ignored at mint or use, secret not persisted, policy permission or
expiry ignored, an ACL that stores nothing, the public-access header
ignored, ...).

**Real-client proof (all on the Mac):**

- `test/storage-sdk/check.py` has a new **SAS** section (azure-storage-blob
  12.31.1, no new dependency: a small TokenCredential asks Nimbus's own
  token endpoint). Passed on a clean `--persist` server and again after a
  restart, where tokens minted BEFORE the restart still decided. It fails
  against the pre-change binary at the ACL step.
- `az storage container policy create` / `policy list`, and
  `az storage container generate-sas --policy-name`: the policy SAS reads
  (200) and a write is refused (403 `AuthorizationPermissionMismatch`).
- azurerm 4.81.0, `azurerm_storage_container` with `storage_account_name`
  (the data-plane path), `container_access_type` private -> container ->
  blob -> private: every apply 0 and every plan clean, with anonymous
  listing 404 / 200 / 403 / 404.

**Commits:** `782e658` (ACL + stored policies), `0a2c915` (delegation
keys and SAS), `e9625a6` (harness SAS check), then the docs commit and this
file.

## CI

Run **47160609121** on `e9625a6`: every job **success**. Its
`test (macos-latest)` leg was `cancelled` with `steps=0` twice (runner
queue, no step ran) and passed on the second rerun with 12 steps. The docs
commit carrying this file runs separately; read it, and check a job's step
count before blaming a change.

## Found, not fixed (report-only)

- **`az storage blob generate-sas --as-user --auth-mode login` cannot work
  against Nimbus, and it is the client.** az mints the key through Nimbus
  (`POST /?restype=service&comp=userdelegationkey` -> 200), then crashes
  in `add_resource_signature` with `can only concatenate str (not
  "NoneType") to str`: the storage SDK's `base_client.py` derives
  `account_name` from the host only by splitting on `.blob.core.`, and
  Nimbus's host is `{acct}.blob.storage.nimbus.localhost`. With an account
  key the name comes from the credential, which is why everything else
  works. The same flow through az's own library, naming the account, reads
  (200) and is refused a write (403). Fixing it would mean a storage suffix
  containing `.core.`, which touches the metadata document and certificates
  -- its own plan.
- **Set Container Metadata is not persisted**: `containerOp` updates
  `c.Metadata` and never calls `h.persist(a)`
  (`internal/azure/storage/blob.go`, the `comp == "metadata"` PUT).
- **An ARM container update does not reach the data plane**:
  `registerContainerHooks`' `AfterPut` calls `CreateContainer`, which does
  nothing for an existing container, so changing `publicAccess` through ARM
  (azurerm with `storage_account_id`) leaves the data plane's level as it
  was. Not measured with azurerm; read from the code.
- **One azurerm storage-account create took about ten minutes** during the
  proof, against a server that had been running a while. It did not
  reproduce: a fresh account then created in 51 s, and the pre-change
  binary takes the same 51 s on the same config, so this change did not
  cause it. Unexplained; worth timing again if it recurs.
- Still open from the rotation session: every Key Vault key bundle says
  `"managed": false`; the Key Vault SDK harness's CHALLENGE check fails
  after a `--persist` restart (event `seq` restarts at 1).

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **Blob snapshots** (Intake residual gap under Blob storage): so a
   `prevsnapshot` page diff can be answered rather than refused.
2. **EKS access entries** (Known limits / Intake): EKS has no access
   entries; every request authorizes as `system:masters`.
3. **A Key Vault name that is not global** (Intake, recorded 2026-12-03):
   Nimbus accepted a second vault of the same name in another resource
   group, and the data plane keys vaults by name.
4. Still inside SAS, refused by name: queue/table/file service SAS, `sr=d`,
   user delegation sv before 2026-04-06 and the delegated-user fields.

Do NOT build: a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly: stdlib-only main module, real clients are the
  spec, test first, check a test's teeth by injecting the bug, prove it with
  the real client, never claim a step passed that was not run.
- If a test finds a real Nimbus bug, STOP and report the exact client call
  and response; a runtime fix needs its own plan and Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Lab credentials only: tenant `00000000-0000-0000-0000-000000000001`,
  client `00000000-0000-0000-0000-000000000002`, secret `nimbus`.
- Terraform offline: `TF_CLI_CONFIG_FILE` pointing at an empty file, then
  `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- `az` against Nimbus: a throwaway `AZURE_CONFIG_DIR`,
  `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca-bundle.pem`,
  `./bin/nimbus az register --run`, `az config set
  core.instance_discovery=false`, then `az login --service-principal` with
  the lab credentials.
- To run a server without touching `~/.nimbus`, use `--home <scratch>` after
  copying `nimbus-ca.pem` and `nimbus-ca-key.pem` into `<scratch>/certs`, so
  the CA stays the trusted one.
- macOS has no `timeout` command; `/api/events` streams and never ends.
- Commit test-first; push `main`; read CI with `gh run list` /
  `gh run view --log-failed` and fix what is red before calling it done.

## When you stop

Write your own handoff the same way: a self-contained
`docs/HANDOFF-PROMPT-<TOPIC>.md` for a zero-context session, saying what
you did (with commits and the CI run id), what remains, and this same
instruction to write its own handoff. No secrets in it. Do not claim
progress you did not verify. Commit and push it, and print it in full.
