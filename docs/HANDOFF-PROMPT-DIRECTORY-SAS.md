# Handoff — the directory service SAS, `sr=d` (2026-12-16)

`sr=d` is built and enforced. It was the last SAS shape and the last of
the five Azure residual jobs cleared while studying for AZ-104 (storage
tables, Key Vault leftovers, Azure web sites, blob leftovers, the
TagsPredicate split-out, the queue and table service SAS, and now this).
The shortcomings page, `docs/SHORTCOMINGS.md`, is what follows, and it has
been deferred by every brief in this run.

Two commits, both pushed to `main`:

- `afc184e` — The directory service SAS, sr=d, is enforced
- `60abfdd` — Docs: the directory SAS, and what sdd turned out to need

Disk on `/System/Volumes/Data`: **8.4 GiB free at the start, 9.2 GiB at
the end.** Nothing was pruned and no step needed room; the gain is the
test and build caches turning over. `docker system df` showed 11.71 GB of
images (99% reclaimable) and 8.46 GB of build cache throughout, both left
alone as the brief requires. No container was started by this job at all.

---

## What the measurement settled, before anything was edited

### `sr=d` is not an ADLS Gen2 feature

This is the correction that shaped the whole job, and it had been carried
in the roadmap for several milestones. Microsoft's `sr` table says nothing
about a hierarchical namespace in the `d` row — the only HNS mentions on
`create-service-sas` are the `e`, `o` and `p` permission letters — and a
real token from `az storage fs directory generate-sas` verifies against
the **ordinary blob string-to-sign**, reproduced offline from the account
key on 2026-12-16:

```
'rl\n\n2026-12-20T00:00Z\n/blob/stdsas/docs/d1/d2\n\n\n\n2026-04-06\nd\n\n\n\n\n\n\n'
```

No trailing slash on the resource, and **`sdd` is not among the signed
fields** — candidate layouts with it appended, and with the container
alone as the resource, were both tried and both failed. So it is a
prefix-scoped container SAS.

The page's own words, read 2026-12-16: "A service SAS supports directory
scope (`sr=d`) when the authorization version (`sv`) is 2020-02-10 or
later. The semantics for directory scope (`sr=d`) are similar to those for
container scope (`sr=c`), except that access is restricted to a directory
and any files and subdirectories within it." And on the depth: "you must
also specify the `signedDirectoryDepth` (`sdd`) field to indicate the
number of subdirectories under the root directory. The value of the `sdd`
field must be a non-negative integer" — with the example that the root has
a depth of 0 and `{container}/d1/d2` a depth of 2. The real token confirms
it: `sdd=2` for `d1/d2`.

### `sdd` does not need to be trusted, and the earlier handoff was wrong about why

`docs/HANDOFF-PROMPT-SAS-LEFTOVERS.md` split this job out saying `sdd`
"cannot be trusted and must be checked against the path", and the check it
needs is far narrower than that. **`sdd` is unsigned, and it is an INPUT
to the signed string.** The directory is reconstructed as the first `sdd`
segments of the path the request addresses, so a client presenting any
other depth builds a different canonical resource and fails the signature.
Computed against the real token before any code was written:

```
inside   d1/d2/inside.txt     sdd=2 -> docs/d1/d2            VERIFIES
nested   d1/d2/sub/deeper.txt sdd=2 -> docs/d1/d2            VERIFIES
sibling  d1/d2x/sibling.txt   sdd=2 -> docs/d1/d2x           mismatch
other    d1/other/elsewhere   sdd=2 -> docs/d1/other         mismatch
tampered d1/d2/inside.txt     sdd=1 -> docs/d1               mismatch
tampered d1/d2/inside.txt     sdd=3 -> docs/d1/d2/inside.txt mismatch
shallow  top.txt              sdd=2 -> (cannot reconstruct)
```

So there is **no prefix matching anywhere in this change**, and the
boundary between `d1/d2` and a sibling `d1/d2x` is structural rather than
a trailing-slash convention — which is the trap a `strings.HasPrefix`
implementation walks into, since `d1/d2x/sibling.txt` does begin with
`d1/d2`. A nested blob deeper down verifies, which is correct.

### Today's behaviour, recorded before the change

Both a read and a list with a real directory token answered **403
`AuthenticationFailed`**, refused honestly by name: "SAS signed resource
sr=\"d\" is not implemented". Unlike the queue and table refusal fixed the
day before, this one named the right thing.

### `az` miscounts the root directory

Measured by reproducing each signature: `-n ""` gives `sdd=1` over a
resource with a **trailing slash** (`docs/`), `-n "/"` gives `docs//`, and
`-n "."` gives `docs/.` — all three claiming depth 1, where Microsoft's own
example says the root has depth 0. az signs whatever string it is handed
and counts segments naively, so **its root token is inconsistent with the
depth rule and cannot work against real Azure either.** That is az's bug,
recorded rather than worked around. `sdd=0` is legal and makes the
canonical resource the container itself, identical to an `sr=c` token; it
has to be signed by hand.

### The ADLS endpoint is not served at all

`{account}.dfs.{suffix}` maps to no storage service — `targetFor` knows
blob, queue, table and file — so the request falls through to ARM and
answers `InvalidResourceType`, naming the path and nothing about ADLS.
Measured live. The hostname is in the certificate's SANs and the account's
`primaryEndpoints` advertises a `dfs` URL, so the endpoint looks present
and answers nothing. The consequence is specific: every client that MINTS
a directory SAS is an ADLS client, and those clients send their requests
to the dfs endpoint, so they can mint a token Nimbus honours and then not
reach it. The token itself is ordinary blob-endpoint material, so it is
exercised with the blob SDK, `az storage blob`, or a URL built by hand.
Recorded as a Known limit in its own right.

---

## What was built

- `sasVerDirectory = "2020-02-10"`, the floor Microsoft states for `sr=d`.
- `sr=d` accepted; `sdd` parsed and held as the raw string so a malformed
  one can be named.
- The canonical resource is the container plus the first `sdd` segments of
  the path — in both string-to-sign composers, the service layout and the
  user-delegation one, since `sr` is among the delegation layout's 28
  fields too.
- Everything the signature cannot decide refused **by name**: an absent
  `sdd` (blamed on its absence, not its format), a non-integer or negative
  one, a service version below the floor, a path with fewer segments than
  the depth, and an account-level operation.
- A listing's directory comes from the `prefix` parameter, because a
  container-level request carries no blob. Microsoft documents no
  blob-endpoint directory listing, so this is **Nimbus's choice**; it is
  tamper-proof by the same mechanism, and an absent or too-shallow prefix
  is refused by name — except at depth 0, where the root is the directory
  the token names and there is nothing for a prefix to say.
- Microsoft's Resource column decides which letters a directory may carry:
  `r a c w d l m e o p`, not `x y t f i`. Of the five, Nimbus serves the
  tag operations and Find Blobs by Tags, so those are refused at directory
  scope whatever the token carries — judged by the OPERATION rather than by
  a gate on `sp`, since a token may legitimately carry `t` for use
  elsewhere.

New files: `internal/azure/storage/sasdir.go`, `sasdir_test.go`. Changed:
`sas.go`, `sasauth.go`, `delegation.go`.

### Three stated choices

1. **A blob named exactly like the directory is reachable.** Its path
   reconstructs to the signed resource, so the signature already says yes
   for the exact path its holder signed for. ADLS has a real directory
   object; Nimbus has none, so such a blob is an ordinary one.
   Microsoft's `d` row says "any blob in the directory", which arguably
   excludes the directory's own marker — so this is Nimbus's reading, and
   refusing it would refuse a request whose signature verifies.
2. **`sdd=0` is accepted as legal**, since Microsoft's own example gives
   the root a depth of 0. Such a token is identical to a container SAS.
3. **A listing derives its directory from `prefix`**, as above.

---

## Teeth-checking

Sixteen injections on a copy of the tree, each **verified in effect**
before its run (the harness refuses to report a pass when the text did not
apply or the build failed). Thirteen bit first time. The three that did
not were all worth the time:

- **A missing `sdd` accepted** reported NO TEETH, and it was a **weak
  test**: with the absent check removed, `strconv.Atoi("")` errors and the
  *format* branch refuses it instead — also 403, also naming `sdd`, also
  not a signature mismatch, so an assertion on any of those three could
  not tell the two apart. The test now asserts the absent case is blamed
  on its absence. This is exactly the imported-key missing-field shape
  already in CLAUDE.md.
- **An absent list prefix accepted** reported NO TEETH for the same
  reason: an empty prefix splits into no segments and the depth check
  refuses it as "only 0 deep", which also mentions the prefix. Fixed the
  same way, and a control was added — a depth-0 token listing with no
  prefix at all — which also makes the `n > 0` condition load-bearing.
- **The account-level refusal for `sr=d`** reported NO TEETH, and it was a
  **missing case rather than redundant code**. With `sdd=2` the account
  path `/` carries no segments, so the depth check refuses it first and
  says nothing about the service. At depth 0 the directory resolves to the
  container root with nothing to refuse it and `l` is present, so only
  that guard stands between the token and a listing of every container in
  the account. The test uses a depth-0 token now and asserts the word
  "account-level". Same recipe as the table SAS's boundary partition and
  the blob index's `@container`-only predicate: the case that
  distinguishes two readings has to be constructed deliberately.

A fourth injection — the user-delegation composer left behind — reported
NO TEETH because **nothing tested a delegated directory token**. Rather
than revert that change or refuse a delegated `sr=d` as unmeasured, a test
was added pinning that the two composers agree: a delegated directory
token verifies against the directory and not against the container. It
bites.

---

## Live proof, all 2026-12-16

With a **real az-minted token** for directory `d1/d2`, `sdd=2`, `sp=rl`:

```
read INSIDE d1/d2                200
read NESTED deeper               200
read SIBLING d1/d2x              403  signature did not match
read another dir d1/other        403  signature did not match
read top.txt (too shallow)       403  scoped to a directory 2 deep ... only 1 segment(s) deep
read the directory path itself   200
tampered sdd=1                   403  signature did not match
tampered sdd=3                   403  signature did not match
sdd removed                      403  requires the signed directory depth (sdd)
list prefix=d1/d2/               200  -> d1/d2/inside.txt d1/d2/sub/deeper.txt  (and nothing else)
list NO prefix                   403  the listing names no prefix
list prefix=d1/ (too shallow)    403  the listing prefix "d1/" is only 1 deep
```

Two cases **az cannot mint** were signed by hand from the account key. A
token carrying `t` and `f` — az refuses those letters client-side — is
refused naming the letter and Microsoft's table, while a plain read with
the same token answers 200 as the control. A depth-0 token reads
`top.txt` and a nested blob, lists the whole container with no prefix,
and is refused `list containers` as "an account-level operation".

**Controls, unchanged**: a blob SAS reads its blob, a container SAS lists
and reads, an account SAS lists containers and finds blobs by tags, and
`x-ms-if-tags` still needs `t` in addition — 403 with `sp=r`, 412 with
`sp=rt`, which is the previous day's work and must not have been undone.

**A `--persist` restart**: the whole directory matrix answers identically
afterwards, with the same token against the same key loaded from disk.

**Terraform**: `examples/terraform/azure-storage-sas` and
`examples/terraform/azure-storage` each applied, planned clean
(`-detailed-exitcode` 0) and destroyed — 6 and 4 resources. One `exit=1`
during this was an apply overlapping a server restart of mine; it was
re-run and is clean, and that is recorded rather than quietly dropped.
`examples/` was reverted afterwards, because `terraform init` rewrites the
lock files for macOS only.

### Two traps paid for again

- **azurerm on macOS ignores `SSL_CERT_FILE`** — already in CLAUDE.md, and
  walked into anyway. A scratch `--home` has a fresh CA the keychain does
  not hold, so Terraform fails with `x509: certificate signed by unknown
  authority`. The fix is CLAUDE.md's own: copy the trusted CA and its key
  into the scratch home and let the server certificate reissue.
- **zsh does not word-split an unquoted parameter.** `E="--expiry ... -o
  tsv"; az ... $E` passes one argument, so every `generate-sas` returned
  empty and a whole control matrix read `000`. CLAUDE.md records this about
  `kubectl`, and the previous session hit it with an injection script. Use
  a function.

---

## Checks

`gofmt -l .` clean · `go vet ./...` clean · `go test ./...` clean ·
`go test -race ./internal/azure/...` clean ·
`node --test 'test/ui/*.test.js'` 123 pass, 0 fail ·
`go test ./internal/core/` ok, so the ROADMAP head counts match
(**127 Shipped, 44 Known limits, 1 Intake**).

CI on the pushed commits: see the section appended below.

---

## What remains

**Nothing under the SAS Intake bullet.** Every signed resource is served
(`sr=b`, `sr=c`, `sr=d`), all three services that have a service-SAS
layout are enforced (blob, queue, table), the file service has none
because it has no operations to authorize, and user delegation, stored
access policies, `srh`/`srq` and the account SAS were all built earlier.
What is left there is Known limits only: the `saoid`/`suoid`/`skdutid`/
`sduoid` fields refused by name, and the older service and
user-delegation layouts.

Two things this job deliberately did not touch, each recorded:

- **The ADLS endpoint**, a Known limit of its own now. Serving it is a data
  plane in its own right — a real directory object, POSIX ACLs, atomic
  rename — which is why the `e`, `o`, `p` and `m` permission letters name
  operations Nimbus serves nothing for. Not planned.
- **Nimbus does not validate permission letters against the resource type
  anywhere else.** A container SAS carrying `t` is still accepted, where
  Microsoft's Resource column says tags is Blob-only. Noted during this
  job's measurement and left alone as outside its scope; it is a
  consistency question across the whole classifier rather than a directory
  one.

## What is next

`docs/SHORTCOMINGS.md`, the shortcomings page, which every brief in this
run has put last of all. All five Azure residual jobs are now closed.
