# Handoff — Key Vault correctness trio: key_ops defaults, certificate-name refusal, secret bundle kid

Written 2026-12-09 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

Three small Key Vault correctness items, the first group of the
"reported and not fixed" findings — things earlier jobs discovered and
reported rather than fixed, because they were outside those jobs'
scope. They are **not** in the 2026-12-08 Intake measurement report, so
the report could not be cited for any of them and each had to be
measured from scratch.

| Item | Commit |
|---|---|
| key_ops defaults on create without `--ops` | `f5611ab` |
| Refusing a key or secret under a certificate's name | `55af6bc` |
| The secret bundle `kid` field | `cf15489` |
| Docs | `91d60b8` |

All three are **done, committed, pushed and verified with az 2.90.0**.
Nothing from this job remains.

## State at the end

- Head `91d60b8` on `main`, pushed to `origin`. Tree clean.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passes,
  `node --test 'test/ui/*.test.js'` 122 pass / 0 fail, and
  `go test -race` clean on the touched packages.
- CI read on the pushed SHA — see **CI** below.

## The headline: two of the three premises did not survive measurement

This is the part worth reading even if the code is not interesting.
The brief described all three findings as straightforward, and **the
documentation supported neither of the first two**. Saying so, and
finding a sounder basis, was most of the work.

### Phase 1's premise was wrong, and the replacement is stronger

The brief said "Real Azure assigns defaults when none are specified"
and told me to take the defaults from Azure's published documentation.
**No Azure page states a default for an omitted `key_ops`.** Checked
2026-12-09: the Create Key reference leaves `key_ops`' Required cell
empty and gives no default value; `about-keys-details` says only that
operations *can* be restricted with `key_ops`; and there is no
per-key-type table of permitted operations anywhere — only an algorithm
table and a single `oct-HSM` line.

What settles it instead is an oracle on disk. azure-keyvault-keys
(inside az 2.90.0), `crypto/_providers/local_provider.py`:

```python
self._allowed_ops = frozenset(key.key_ops or [])   # absent → empty set
if operation not in self._allowed_ops:
    raise AzureError(f'This key does not allow the "{operation}" operation')
```

An **absent** `key_ops` allows *nothing*. So a key created by
`az keyvault key create` with no `--ops` would be unusable against any
server, real Azure included, unless Azure returns a non-empty set —
otherwise its own CLI's create-then-verify would be broken for
everybody. That is an inference from a client's source rather than a
guess about Azure, and it is a firmer basis than a documentation page
would have been.

**The measurement was also narrower than the earlier handoff claimed**,
which is a correction that matters:

| Key | `sign` | `verify` |
|---|---|---|
| no `--ops` | works | `AzureError: This key does not allow the "KeyOperation.verify" operation` |
| `--ops sign verify` | works | `true` |

`sign` needs the private half so it goes to the **server**; `verify`
only needs the public half and is done **in the client**, where the
gate is. So the symptom is confined to the locally-performed operations
(verify, encrypt, wrapKey) and sign looks healthy. The earlier handoff
recorded "refuses sign/verify" and only half was true.

### Phase 2's premise was unsupported too, and the real harm was worse

The brief said key, secret and certificate names share one namespace so
such a create "is refused", and told me to take the refusal's wording
and code from Azure's documentation. **They are not there.** The docs
say an `object-name` *"must be unique within a key vault"* —
unqualified by object type — and that a certificate creates *"an
addressable key and secret ... with the same name"*, but never that a
standalone create under that name is refused.
`general/common-error-codes` lists exactly **ten codes, with no HTTP
statuses at all**, and nothing about managed objects or name clashes
(its `ConflictError` is about concurrent operations on one item).

But the measured behaviour was worse than the brief described. It does
not merely collide — it **shadows the certificate**:

```
az keyvault secret set -n cert1 --value hijacked   → 200, managed: false
az keyvault secret show -n cert1                   → "hijacked", contentType null
```

The PKCS#12 bundle disappeared from the unversioned read, which is how
a client loads a certificate's private key. The damage is **bounded**,
which is what kept the fix a narrow guard: the certificate itself, its
`kid` and `sid`, and `az keyvault certificate download` were all
intact, so a client following `sid` was unaffected.

So both the refusal and its status are **Nimbus's choices**, labelled
as such in a comment and in `docs/ROADMAP.md`. 409 `Conflict` was
chosen because both create paths already answer 409 `Conflict` for a
name held by a soft-deleted object — consistent with Nimbus's own
vocabulary rather than freshly invented. This is the `VaultAlreadyExists`
precedent, except that there the *code* was sourced from Microsoft and
only the status was Nimbus's; here neither is.

### Phase 3 was fully sourced, with no judgement needed

azure-keyvault-secrets' generated models settle it exactly:

| Model | `kid` |
|---|---|
| `SecretBundle` | **yes** |
| `DeletedSecretBundle` (extends Bundle) | **yes** |
| `SecretItem` | **no** |
| `DeletedSecretItem` (extends Item) | **no** |

with the meaning verbatim: *"If this is a secret backing a KV
certificate, then this field specifies the corresponding key backing
the KV certificate."* So it names the certificate's **key**, a
different object from the one being read, and it belongs on bundles
only — decided per version like `managed`.

## What was built

**Phase 1.** `capableKeyOps(kty)` in `crypto.go`, beside the operations
themselves so the advertised set and the performable set cannot drift —
that file's own rule is that a vault advertising six capabilities and
refusing four lies about itself. RSA gets all six, EC sign and verify.
A test drives *every* advertised operation against the real crypto
endpoints for both key types, so giving EC the RSA set fails by name.
Create is the only site: there is no key import path, and rotation
already copies ops forward. An explicit `key_ops` is never widened, and
an explicitly **empty** one is honoured rather than defaulted — absent
is "I did not say" and `[]` is "no operations", the unset/zero
distinction this project already has a rule about.

**Phase 2.** `certificateHoldsName` in `certs.go`, called from the
`createKey` and `setSecret` handlers.

**Phase 3.** `CertificateKeyForSecret` in `certstore.go` (the companion
of `BacksCertificateSecret`, decided the same way), and `addSecretKID`
called from the two bundle builders only.

## Two pre-existing tests had to change, and they said so themselves

`TestOnlyTheVersionsACertificateNamesAreManaged` and
`TestOnlyTheSecretVersionsACertificateNamesAreManaged` both arranged an
unmanaged version with the write Phase 2 now refuses — and each carried
its own comment admitting the gap: *"Nimbus allows that set; whether
real Key Vault does was not checked"*. It has been checked. Their
property — that `managed` is per **version** — is unchanged and still
pinned; they now arrange the unmanaged version through the store, which
is the only route that can still make one and is also how a certificate
makes its own.

## Twelve injections, and the one that did not bite

Every injection was **verified to be in effect by grepping for the
injected text before running the test**, which is the guard this repo
learned the hard way: an injection that does not compile, or whose
pattern no longer matches after gofmt, reports a clean pass
indistinguishable from a toothless test.

Eleven bit. The useful ones:

- Giving EC the RSA capability set failed naming each operation EC
  cannot perform — that is the drift guard working.
- Putting `kid` on the shared **item** builder failed three assertions:
  both list paths and a plain secret's bundle.
- Refusing *every* name, not just a certificate's, failed the free-name
  control — without that control the refusal tests would pass against a
  guard that blocks everything.

**One did not bite, and the comment it was meant to defend was wrong
rather than the test weak.** I had written that the guard belongs in the
handler because a store-level guard "would block the thing it is
protecting". Injecting exactly that left every test green, because
`createCertificate` registers the certificate **last** — so during a
certificate's own create `v.Certificate(name)` is still nil and a
store-level guard never fires. That is a property of the *order*, not
of the design. Both comments now say what is actually true, and the
test is described as what it really is: a regression guard on the
*composite* hazard — a store-level guard plus a reorder, which panics
on the nil version, and which does fail the test.

One test of mine caught a real mistake while being written:
`deletedBundleJSON` serves **both** the single deleted read and the
deleted list, which are precisely the two SDK models that differ over
`kid`, so adding the field there leaked it into the list. It takes an
`asBundle` flag now — the shape `secretBundleJSON`'s `withValue`
already has, and for the same reason.

## Verified with the real client

```
# Phase 1 — the command that failed before
az keyvault key create --vault-name V -n noops --kty RSA   → key_ops: all six
az keyvault key verify ... -n noops                        → true
az keyvault key create -n ecnoops --kty EC --curve P-256   → [sign, verify]
az keyvault key create -n narrow --kty RSA --ops sign      → [sign]   (not widened)

# Phase 2
az keyvault secret set -n cert1 --value hijacked
  → (Conflict) The name cert1 is held by a certificate in this vault …
az keyvault key create -n cert1 --kty RSA
  → (Conflict) … a standalone key cannot be created under that name …
az keyvault secret show -n cert1  → contentType application/x-pkcs12, managed true
az keyvault certificate download -n cert1 → still works

# Phase 3
certificate kid  : …/keys/cert1/4762fc12…
cert secret kid  : …/keys/cert1/4762fc12…   (equal)
plain secret kid : ''
secret list --include-managed --query "[].kid" → []
```

## Reported and NOT fixed — a finding for a future job

**`key_ops` is not enforced server-side at all.** `crypto.go` contains
no reference to `ver.Ops`, so a key whose `key_ops` is `["verify"]`
will still sign:

```
az keyvault key create -n k --ops verify      → key_ops: ["verify"]
az keyvault key sign -n k -a RS256 --digest … → returns a signature
```

Real Azure must refuse that, or the field would be decorative. It is
**pre-existing**, separate from Phase 1 (which is about what a create
*stores*), and Phase 1 does not depend on it. It is undocumented in the
pages read for this job, so a future job should establish the refusal's
code and status the same way Phase 2's were — from the nearest sourced
precedent, labelled as Nimbus's choice if nothing states it. Recorded
as a "Leaves out" on the new ROADMAP entry.

## Docs

- **ROADMAP**: one new Shipped entry covering all three fixes, head
  count **79 → 80**. The Intake counts are deliberately **unchanged**,
  because none of the three was an Intake item.
- **Two expired claims corrected**, the same sentence in two places: the
  managed-key and managed-secret Shipped entries each said a plain
  create under a certificate's name is something "Nimbus allows and
  real Key Vault may not, unchecked". Both now describe the refusal, and
  their two "Leaves out: refusing that plain set" lines are gone.
- **CHANGELOG**: a block under `## Unreleased`.
- **CLAUDE.md**: four protocol facts.
- `go test ./internal/core/` passes, so the documentation guards agree.
- The historical `docs/HANDOFF-PROMPT-KEYVAULT-MANAGED-*.md` files still
  list these three as unbuilt and were **left alone**: they are dated
  records of the sessions that wrote them, which `CLAUDE.md` says not to
  "correct".

## Notes for whoever is next

- An `az` cloud named `nimbus` is registered on this machine and active,
  pointing at the default port 4701, and the CA is already trusted. So
  run a probe server on the **default** ports and `az keyvault` works
  with no config change. `az cloud register` is not idempotent — do not
  re-register.
- **`REQUESTS_CA_BUNDLE` must point at the COMBINED bundle**
  (`~/.nimbus/certs/nimbus-ca-bundle.pem`), not at `nimbus-ca.pem`.
  Without it every `az` call fails with `CERTIFICATE_VERIFY_FAILED` and
  a message blaming a proxy.
- **Quote URLs in zsh.** An unquoted
  `https://host/metadata/endpoints?api-version=…` is glob-expanded and
  fails with `no matches found`, which looks like the server being down.
  It cost one readiness loop here — the "suspect the shell first" lesson
  again.
- Phase 2's guard covers a key or secret created under a **certificate's**
  name. The reverse — creating a *certificate* over an existing key or
  secret name — is not guarded and was not asked for.
- `az`'s output always shows a `kid` key for a secret, because the SDK
  model always has the attribute (absent deserializes to `None`). So a
  live check of Phase 3 has to compare the **value**, not test for the
  key's presence.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list` shows
several and the `headSha` is what identifies the right one.

> **Run `48466479001` on `91d60b8`: completed / success, 30 of 30
> jobs, no non-success job at all** — not even the two documented
> flakes below.

Two known non-failures to recognise before blaming a change:
`test (macos-latest)` is sometimes `cancelled` with **`steps=0`**,
meaning the hosted runner was never allocated and no step ran (check
the step count first); and `terraform azure-functions` has a timer race
where the step's grep can run before the host flushes its log — a rerun
is the first fix, not a code change. `TestAnAppsFQDNSurvivesARestart`
and `TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed**, so a
new failure in either is a finding, not a flake.

## This same instruction, for the next handoff

Write a handoff to `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push
it, and print it in full. Self-contained, assuming zero context: what
was done, what remains, and this same instruction. No secrets. Do not
invent progress you did not verify.
