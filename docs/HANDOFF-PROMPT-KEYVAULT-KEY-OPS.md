# Handoff — Key Vault key_ops enforcement

Written 2026-12-11, at the end of the job that did it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

One item from the "reported and not fixed" list. The Key Vault correctness
trio (2026-12-09, `docs/HANDOFF-PROMPT-KEYVAULT-CORRECTNESS.md`) gave a key
created without `key_ops` its type's capabilities (`capableKeyOps` in
`internal/azure/keyvault/crypto.go`: RSA all six operations, EC sign and
verify) and recorded, as a "Leaves out" on its ROADMAP entry, that Nimbus
did not ENFORCE `key_ops` at all. `cryptoOp`, the one function that serves
sign, verify, encrypt, decrypt, wrapKey and unwrapKey, never read
`ver.Ops`, so the field was decorative for everything the server performs.
This job made it decide.

## The measurement (before any edit)

- **The finding, live**, with az 2.90.0 against a scratch Nimbus on
  2026-12-11: `az keyvault key create -n k --ops verify` stored
  `key_ops: ["verify"]`, and `az keyvault key sign -n k -a RS256 --digest …`
  returned a signature. `az keyvault key decrypt` on the same key reached
  the server and was attempted (it failed only on the junk ciphertext
  sent, with `BadParameter … crypto/rsa: decryption error`, not with a
  refusal).
- **Where the operations live.** All six go through `cryptoOp` in
  `crypto.go`, dispatched on the trailing path segment. Each needs its own
  name in `key_ops`: sign→`sign`, verify→`verify`, encrypt→`encrypt`,
  decrypt→`decrypt`, `wrapkey`→`wrapKey`, `unwrapkey`→`unwrapKey`. The
  path spells the last two in lower case and `key_ops` in camelCase.
- **What az decides on its own.** azure-keyvault-keys' local provider
  (`crypto/_providers/local_provider.py`) computes
  `frozenset(key.key_ops or [])` and refuses locally for operations it
  performs with the public half: verify, encrypt, wrapKey. Sign, decrypt
  and unwrapKey need the private half and go to the server, so for those
  the server was the only gate, and there was none. A raw REST client
  reaches the server for all six.
- **Microsoft's documentation, read 2026-12-11** (via a fetch of each
  page):
  - `azure/key-vault/general/common-error-codes`: still exactly ten codes
    (VaultAlreadyExists, VaultNameNotValid, AccessDenied, ForbiddenByFirewall,
    ConflictError, RegionNotSupported, SkuNotSupported, ResourceNotFound,
    ResourceGroupNotFound, CertificateExpired), no HTTP statuses, nothing
    about key operations.
  - `rest/api/keyvault/keys/sign/sign`, `…/encrypt/encrypt`,
    `…/decrypt/decrypt`: each says only "This operation requires the
    keys/<op> permission" and documents "200 OK" and "Other Status Codes:
    KeyVaultError — An unexpected error response". Nothing about `key_ops`.
  - `azure/key-vault/keys/about-keys-details`: "You can restrict any of the
    cryptographic operations on a per-key basis by using the `key_ops`
    property of the JWK object." It does not say what the refusal is.
  - `rest/api/keyvault/keys/create-key/create-key`: `key_ops` is not
    required and no default is stated.
  - **Conclusion: no page states what Azure returns for an operation
    outside `key_ops`.** The refusal's shape is Nimbus's choice.
- **What a key with no `key_ops` does.** At create, absent gets the
  capability defaults and an explicit `[]` is honoured as empty. But an
  explicit `[]` is persisted with `omitempty` (`persistedKeyVersion.Ops`,
  `persist.go`) and reloads as nil after a `--persist` restart or a backup
  and restore, and a key persisted before 2026-12-09 has nil too. So at
  USE time absent and empty are indistinguishable whether we like it or
  not.

## The decisions (approved by Bryan before any edit)

1. **403 `Forbidden`, labelled Nimbus's choice.** No page states a status
   or code. The same function already refuses a disabled key with 403
   `Forbidden`, so the new refusal matches existing Nimbus behaviour in the
   exact same place — a stronger precedent than the certificate-name
   refusal's 409 had.
2. **All six operations, one guard.** Guarding sign alone would leave the
   other five decorative. The comparison ignores case so `wrapkey` matches
   `wrapKey`.
3. **An empty or absent `key_ops` permits nothing.** It matches the SDK
   oracle (absent becomes the empty set), makes the `omitempty` loss
   harmless, and needs no persistence change. The alternative, absent as
   the full capability set, would give a key deliberately restricted to
   nothing every operation after a restart. The cost: a key persisted
   before 2026-12-09 without `key_ops` is refused until its ops are set
   with `az keyvault key set-attributes --ops …`, and the message says why.
4. **The refusal names the operation and the `key_ops` held**, e.g.
   `(Forbidden) Operation "sign" is not permitted on key k: its key_ops are
   [verify].` az prints it as is.

## What was built

- **`crypto.go`**: `permitsOp(ops, op)` and `keyOpsName(op)`, and one check
  in `cryptoOp` right after the disabled-key check. A long comment beside
  `permitsOp` records the measurement, the documentation read and its date,
  and why each decision was made.
- **`keyopsguard_test.go`** (new), written first and seen red:
  - `TestEveryCryptoOperationIsRefusedWhenNotInKeyOps`: for each of the
    six, a key permitting every operation EXCEPT that one (so the setup a
    verify or decrypt needs is permitted on the same key) must answer 403
    `Forbidden` with a message naming the operation and `key_ops`. Before
    the guard, all six answered 200.
  - `TestAKeyWithNoKeyOpsPermitsNothing`: a key created with `key_ops: []`
    and a key stored with nil `Ops` (made through `Vault.CreateKey`
    directly, as an old or reloaded key would be) refuse all six.
- **`keys_test.go`**: `TestAnUnsupportedAlgorithmIsRefused` created an EC
  key with default ops (sign, verify) and asked it to encrypt, expecting
  the EC arithmetic refusal "do not encrypt". The guard now answers first,
  correctly, so the test's key names `encrypt` explicitly in `key_ops` to
  still reach the algorithm check it is about.
- **Teeth-checks, each with `-count=1` and with the injection confirmed in
  the file by `grep -c` before the run**:
  - guard removed (`if false && …`): 18 assertion failures across both
    tests;
  - unwrapKey alone left unguarded: exactly the three unwrapKey cases fail;
  - absent treated as the capability set (`if ops == nil { return true }`):
    the absent-key cases fail.
  The file was restored after each and the package passed again.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passed.
- **Live proof**, az 2.90.0 against a rebuilt scratch Nimbus on 2026-12-11:
  - `--ops verify` key: `az keyvault key sign` →
    `ERROR: (Forbidden) Operation "sign" is not permitted on key k: its
    key_ops are [verify].`; `az keyvault key decrypt` →
    `(Forbidden) Operation "decrypt" is not permitted on key k: its key_ops
    are [verify].`
  - Control key `--ops sign verify`: sign returned a 344-character
    signature and `az keyvault key verify` returned `true`.

## A CI consequence, found and fixed in the job

The first push's CI (run 48790047088, on `25a925a`) failed exactly one job,
`terraform azure-keyvault (keys, certs, az crypto)`, at step "The vault
signs, and the private half never leaves". That step ran `az keyvault key
encrypt` on the example's `ec-key`, whose `key_opts` in
`examples/terraform/azure-keyvault/main.tf` are `["sign", "verify"]`, and
expected the EC arithmetic refusal "do not encrypt". With the guard the
key's own `key_ops` refuse first — the correct answer, the same case Bryan
had already ruled on for certificate keys ("if a test relies on encrypting
with a certificate key, the test is wrong, not the guard"). The step now
captures az's output and requires
`Operation "encrypt" is not permitted on key ec-key` (the capture-then-grep
form, so no pipe), and the example's step-3 comment says the key permits
only sign and verify. The same check was run locally with az 2.90.0 first:
`MATCH`. The EC arithmetic refusal stays pinned by the unit test above.

## Commits (all on `main`, pushed)

- `ffe313e` Key Vault: key_ops decides what a key may do, on the server
  (guard, new tests, the EC test change).
- `25a925a` Docs: key_ops enforcement closes the trio job's Leaves out
  (ROADMAP, CHANGELOG, CLAUDE.md). `go test ./internal/core/` passed before
  it; the ROADMAP change rewrites a line inside an existing Shipped bullet,
  so the head counts (87 Shipped / 33 Known limits / 1 Intake) are
  unchanged.
- `0c85023` CI: the keyvault EC encrypt check expects the key_ops refusal
  (workflow step and example comment).
- This handoff.

## Docs changed

- `docs/ROADMAP.md`: the Key Vault correctness entry's "Leaves out: key_ops
  is still not ENFORCED server-side…" now records the gap as closed on
  2026-12-11, with the refusal's shape and that absent permits nothing.
- `docs/CHANGELOG.md`, Unreleased: "A Key Vault key does only what its
  `key_ops` permit".
- `CLAUDE.md`: a protocol fact after the existing absent-`key_ops` fact —
  `key_ops` decides on the server, the refusal is Nimbus's choice with the
  pages and date read, absent and `[]` are the same at use and why that is
  forced, and the certificate-key and EC-test consequences.

## CI

- Run 48790047088 on `25a925a`: failure, 29 of 30 green; the one red job is
  the keyvault step described above, caused by this change and fixed.
- Run 48791676111 on `0c85023`: **success, 30 of 30 jobs green.** That is
  the last code-bearing commit. One green run is evidence, not proof.

## Consequences worth knowing

- A certificate's key is created with `key_ops` `[sign, verify]`
  (`certs.go`), so encrypting or wrapping with a certificate's key is now
  refused by its own `key_ops`. That is correct by the field's meaning.
- A `--persist` data directory written before 2026-12-09 may hold keys with
  no `key_ops`; those keys now refuse every operation until
  `az keyvault key set-attributes --ops …` sets them. The refusal text says
  `its key_ops are []`.
- The refusal's status and code are not sourced from Microsoft; if a page
  ever documents them, this is the place to correct.

## What is NOT done, and must not be started from this handoff

Certificate backup (a certificate is three objects under one name and
needs its own design); the other "reported and not fixed" groups (the GCP
getLogs under-grant, AKS node pools, expired credentials, the small
measurements and docs group); every Intake item; `docs/SHORTCOMINGS.md`;
anything in the "do not redo" list of `docs/HANDOFF-PROMPT-ARM-IDS.md`; no
Postgres engine, WAF, or Fraud decision. If a later job finds a real Nimbus
bug outside its scope, it stops and reports it with the exact client call
and response, and fixes nothing without its own plan and Bryan's approval.

Reading CI means reading the run whose `headSha` is the pushed commit, then
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed. The
two known non-failures are in ROADMAP's `## Reading CI`: `test
(macos-latest)` cancelled with `steps=0` (no runner allocated), and the
closed pipe chain, after which a new red from a pipe is a new shape to
measure. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are fixed; a new failure in
either is a finding.
