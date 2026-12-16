# Handoff — end-to-end test of Nimbus, Windows (2026-12-16)

The Windows half of the end-to-end test. The Mac half ran the same day
(`docs/HANDOFF-PROMPT-END-TO-END-TEST.md`) and found one defect, `az
functionapp show` crashing on a missing `properties.sku`, fixed in
`b860a91`. This leg verified that the same ground holds on Windows,
against different client versions, before the shortcomings page is
written.

**Head tested: `89081c0`** ("Docs: the site SKU fix, and the end-to-end
test run"), which contains the Mac fix. Local `main` was **207 commits
behind** `origin/main` at the start — Windows had last been driven on
2026-12-08 — so it was fast-forwarded with `git pull --ff-only` before
anything else. The tree was clean before and after the pull. The work of
this session is two commits on top: `7192b82` (the fix and its tests) and
`16eb9ff` (docs), plus this handoff.

**Client versions, which are most of the point of running this leg
twice.** Windows had **az 2.92.0**, **aws-cli 2.40.0** and **Docker
Desktop 4.99.0 (245822)**; the Mac had 2.90.0, 1.40.33 and 4.98.0. Also
go 1.27.4, node 26.13.1, Terraform 1.17.1, Windows 11 Home 10.0.26300.

**Disk on C:** **284.86 GiB free at the start, 277.37 GiB at the end.**
Nothing was pruned for space and no step needed room. `docker volume
prune -f` at the end reclaimed 461.5 MB. The ~7.5 GiB drop is the Go
build and test caches, Terraform provider downloads and container images
pulled during the run.

**Before starting, `~/.nimbus/data` held a store from 2 December** (a
21 KB `state.json` and blobs under `storage/stnimbusdata`). A dirty start
makes a plan-clean claim meaningless, so it was moved to
**`~/.nimbus/data.bak-20261216`** and left there — it is Bryan's data, not
mine to delete. `~/.nimbus/certs` was kept, which matters on Windows
because the CA there (`CN=Nimbus Local CA`, thumbprint
`66886D0043EB24A5926F563D8C51E47BF27207B2`) is the one already trusted in
`Cert:\CurrentUser\Root`, and azurerm on Windows reads the certificate
store and ignores `SSL_CERT_FILE`. Nimbus therefore ran on the DEFAULT
home: a fresh store behind an already-trusted CA.

---

## Results

| # | What | Result |
|---|---|---|
| 1 | `gofmt -l .`, `go vet ./...`, `go test ./...`, `node --test` | **pass** |
| 1 | `go test -race ./...` | **not run** — no cgo, no gcc. Expected on Windows |
| 2 | NovaBank IaC us-a: apply → plan → `--persist` restart → plan → destroy | **pass** |
| 3 | Blob tiers (`set-tier`, `show`/`list` agreement, empty tier when unset) | **pass** |
| 3 | Blob tags | **FAILED — found, fixed, see below** |
| 3 | `x-ms-if-tags` (REST header and az `--tags-condition`) | **pass** |
| 3 | Find Blobs by Tags, account and container routes | **pass** |
| 3 | Queue **service** SAS | **not run** — az 2.92.0 cannot mint one here |
| 3 | Table **service** SAS | **not run** — same |
| 3 | Directory SAS `sr=d` | **not run** — same |
| 3 | Account SAS on queue and table | **FAILED — OPEN, not fixed** |
| 3 | Key Vault import, sign/verify, certificate AutoRenew, `managed` hiding | **pass** |
| 3 | `az functionapp show` (the Mac defect), both site kinds | **pass** |
| 3 | Function app stop / start / restart, `list-runtimes` | **pass** |
| 4 | `aws-serverless` apply / invoke / plan / destroy | **pass** |
| 4 | `gcp-run-pubsub` apply / 200 / plan / destroy | **pass** |
| 5 | Offline: no outbound call from Nimbus | **pass** |
| — | Follow-up: `x-ms-tags` honoured on Put Blob | **built, proven** |

### 1. Suite

Clean on `89081c0`: `gofmt -l .` silent, `go vet ./...` silent, `go test
./...` all 22 packages ok, `node --test "test/ui/*.test.js"` 123 pass / 0
fail. The tree was still clean afterwards and **no `NUL` files appeared**
anywhere, which is the fix from 2026-12-08 holding on the platform it was
written for.

`go test -race` was **not run**: it fails before building any test binary
with `go: -race requires cgo; enable cgo by setting CGO_ENABLED=1`, and
there is no `gcc` on PATH. `go env CGO_ENABLED` is `0`. This is the
documented Windows condition, not a regression; CI's Linux leg is what
covers that check.

### 2. NovaBank IaC us-a

The acceptance contract in full, against `C:\Users\Bryan\workspace\
novabank-iac` with `"-var-file=us-a.tfvars"` — quoted, because Windows
PowerShell 5.1 splits an unquoted `-name=value` at a dot.

```
apply                     exit 0, 40 resources created, 212s
plan -detailed-exitcode   exit 0, "No changes"
restart --persist         clean load, no warnings, 6 containers survived
plan -detailed-exitcode   exit 0, "No changes"     <- state survived
destroy                   exit 0, 40 destroyed
containers left           0
```

What remained in the store afterwards was the three cloud roots — the
Azure subscription, the AWS account and the GCP project — exactly as on
the Mac. Not a leak.

**How the restart was done, because Windows has no SIGTERM.** CI stops
Nimbus with `kill`, which does not exist here. A real console
**CTRL_BREAK** was sent instead, from a throwaway child process that
calls `FreeConsole`, `AttachConsole(pid)` and
`GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, 0)` — Go maps that to SIGINT,
so it is the graceful path. Two notes for anyone repeating it: the
process-group argument must be **0**, not the pid, because `Start-Process`
does not create a process-group leader (with the pid it returns FALSE and
nothing happens); and `GenerateConsoleCtrlEvent` returned FALSE even in
the working form while the process exited immediately, so the return
value is not a reliable signal here. The helper is throwaway because
`FreeConsole` detaches the caller's own console.

### 3. The Azure pieces just shipped, live with az 2.92.0

All against a real storage account (`ste2ewin`) and vault (`kve2ewin`) in
a resource group `rge2e`, over the data-plane hostnames with the CA
trusted. `rge2e` was deleted at the end and left nothing behind.

**Blob tiers.** `set-tier Cool` sticks and **`blob show` and `blob list`
agree** — both report `Cool` — while an untagged, untiered blob reports
an **empty** tier in both rather than an invented `Hot`. That is the
earlier milestone's fix, re-checked here.

**Blob tags: the defect.** See the next section. Once fixed, tags set on
an upload round-trip, `x-ms-tag-count` reports them and Find Blobs by
Tags finds the blob.

**`x-ms-if-tags`.** Matching predicate 200, mismatched 412
`ConditionNotMet`, and `sp=r` without `t` on a tags read refused 403
`AuthorizationPermissionMismatch` with the message "This SAS grants
sp="r" and get blob tags needs t." — the "t is required in addition" rule
intact. az's own client path agrees: `--tags-condition` matching exits 0,
mismatched exits 1 with `ErrorCode:ConditionNotMet`.

**Find Blobs by Tags.** Both the account route (`GET /?comp=blobs&where=`)
and the container route (`GET /docs?restype=container&comp=blobs&where=`)
return the tagged blob, carrying only the MATCHED tag as real Azure does;
a predicate matching nothing returns an empty `<Blobs>` with 200.

**Key Vault.** `key import` from a throwaway 2048-bit RSA PEM returned a
versioned `kid`; the imported key **signs and verifies** (`isValid` true),
and a wrong digest gives `false`, which is what proves the material was
really imported rather than accepted and discarded. A certificate created
with an `AutoRenew` policy round-trips it exactly
(`daysBeforeExpiry: 30`) and has **one version** — no spurious renewal.
Its secret's content type is `application/x-pkcs12`, its key reports
`managed: true`, a plain `key list` hides it while `--include-managed`
shows it, and a plain `secret list` hides it too.

**Function app lifecycle.** `list-runtimes --os linux` offers exactly
`python 3.11`, the one host image Nimbus has, so the listing is derived
rather than advertised. Stop, start and restart genuinely **act**:
`Running` (HTTP 200) → `Stopped` with the container gone and the hostname
answering 403 `SiteStopped` → `Running` with the container back and 200
again; the restart replaced the container ("Up 23 seconds").

**`az functionapp show`, the Mac defect, both shapes.** On the
**az-created** app the body carries `serverFarmId: "planE2E"` — the bare
name — and reports `sku: "BASIC"`, so the fix resolves it against the
site's own resource group as intended. On the **azurerm-created**
NovaBank app the reference is a full ARM id and it reports
`sku: "PremiumV3"`. Both exit 0.

### 4. One example per other cloud

**`aws-serverless`** — 6 resources applied; the Lambda was then invoked
for real and returned `{"written": "win-e2e", "table": "nimbus-items"}`,
with `dynamodb scan` reporting `Count: 1`, so a real Python handler ran
in a container and wrote through Nimbus's own DynamoDB. Plan clean, 6
destroyed, no containers left. Note this ran under **aws-cli 2.40.0**
where the Mac had 1.40.33, and `--payload fileb://` worked on both, which
is the portable spelling CLAUDE.md records. The response was written to a
file, not `/dev/stdout`, which on Windows invokes the function and then
fails.

**`gcp-run-pubsub`** — 5 resources applied, the Cloud Run service's URL
answered **200** from its real container, plan clean, 5 destroyed, no
containers left.

**`azure-storage` and `azure-storage-sas`** were also run, as the azurerm
control for the SAS code the fix touches: both apply, re-plan clean and
destroy (4 and 6 resources). `azure-storage` failed on its FIRST attempt
with `ResourceNotFound` for `stnimbusdata` — a **stale `terraform.tfstate`
from a run against the data directory moved aside at the start of this
session**, which is the documented trap and not a defect. Its state was
removed and it passed from clean.

### 5. Offline

**How it was checked, not just that it was.** A sampler ran every two
seconds for the whole session, finding the Nimbus process by NAME each
tick so it followed the `--persist` restart, and recording
`Get-NetTCPConnection -OwningProcess <pid>` and `Get-NetUDPEndpoint
-OwningProcess <pid>`. It covered NovaBank's apply, plan, restart, plan
and destroy, the whole az matrix, and both other clouds' examples.
**26,326 sample lines** were collected and every distinct peer was
reduced and judged:

```
127.0.0.1, ::1        loopback
0.0.0.0:0, :::0       listening sockets, no peer
non-loopback, non-private peers: 0
peers on 53, 80 or 443:          0
UDP endpoints:                   0
```

All sockets were **TCP**; **zero UDP**, so no DNS lookup was made by
Nimbus (a resolver query would appear as a UDP endpoint). Nimbus's own
outbound connections were to `127.0.0.1:9100`, `:9700`, `:9701` and
`:9706` — its engine ports, which is Nimbus talking to containers
published on loopback.

**The distinction that matters, same as the Mac's:** `docker pull` does
reach the network when an image is not local. That is the Docker daemon
fetching an image, not Nimbus making a call. The measurement above is of
Nimbus's own process and is not a claim that the machine was offline.

---

## Finding 1 — `x-ms-tags` was accepted and discarded (FIXED)

Put Blob and Put Block List answered **201** to a request carrying
`x-ms-tags` and stored no tags at all.

**The exact call** (SAS `sp=rwt`, so the tags permission was granted):

```
PUT https://ste2ewin.blob.storage.nimbus.localhost:4701/docs/t4.txt?<sas>
     x-ms-blob-type: BlockBlob
     x-ms-tags: dept=eng&tier=gold
→ HTTP 201

GET .../docs/t4.txt?comp=tags&<sas>
→ 200  <Tags><TagSet></TagSet></Tags>
```

**Through the real client:**

```
az storage blob upload -c docs -n t3.txt -f t3.txt \
    --tags dept=eng tier=gold --overwrite
→ exit 0
```

`--debug` shows exactly one request, `PUT /docs/t3.txt → 201`, with no
`?comp=tags` call; the tags afterwards were empty. Put Block List behaved
identically: `PUT ?comp=blocklist` with the header → 201, no tags.

**It was not the tag store.** REST `PUT ?comp=tags` answered 204, `GET
?comp=tags` returned both tags and a read reported
`X-Ms-Tag-Count: 2`. So this was the accepted-and-inert shape this
project treats as worse than a refusal: the client's own configuration
asked for tags, it was told the write succeeded, and it got none.

**The sweep, verified against Microsoft before building.** The pages,
read 2026-12-16, list `x-ms-tags` for **five** operations: Put Blob, Put
Block List, Put Blob From URL, Copy Blob and Copy Blob From URL. It is
**absent** from Append Block, and from Set Blob Tags itself, which takes
an XML body instead. Of the five, Nimbus serves three — Copy Blob already
honoured the header, and the two From URL operations are refused **by
name** in `refuseCopyCousin`, so they could never silently drop anything.
That left exactly two to fix, and both were confirmed broken live first.

**The fix** (`7192b82`). One shared `requestTags` helper, which Copy Blob
now uses too, so a tag set one operation takes and another refuses cannot
arise. Three things worth keeping:

- **Every caller parses BEFORE it writes.** A 400 beside a stored blob is
  the worst of both answers. For Put Block List that ordering is
  load-bearing rather than tidy, because `CommitBlocks` mutates the blob
  in place: the injection that moves the parse after it fails with "a
  refused commit wrote the content anyway". Put Blob is safe by
  construction — it builds a fresh `Blob` — which is why only one of the
  two needed the explicit guard.
- **Setting tags on a write needs the `t` permission.** Put Blob's
  Authorization section: "If a request specifies tags with the
  `x-ms-tags` request header, the caller must meet the authorization
  requirements of the Set Blob Tags operation." Put Block List, Copy Blob
  and Copy Blob From URL carry the identical sentence. It is the
  `x-ms-if-tags` rule from the other side and is decided the same way,
  from the REQUEST rather than from the operation, through the `op.also`
  hook that already existed. Without it `t` would be required to set tags
  through `?comp=tags` and not required to set the same tags through the
  upload beside it, which makes the permission decorative.
- **`parseQueryTags`'s comment denied a limit that exists.** It said
  Microsoft "documents no separate limits" for the header. The pages
  document a size limit and **disagree about it by a factor of eight**:
  2kb (Put Blob), 2 KiB (Put Block List, Put Blob From URL), 2 kilobits
  (Copy Blob, Copy Blob From URL) — the last being 256 bytes, which
  contradicts the other three. Ten tags at the documented per-tag maxima
  come to 3840 bytes, so a set can pass those and exceed every reading of
  the size one. It is **not enforced**, because guessing which number is
  real risks refusing a tag set real Azure accepts — the
  works-locally-fails-in-production rule inverted. The comment now says
  so, and the limit is under Known limits in the roadmap (count 44 → 45).

**Proven.** Five tests, each of which failed first for the right reason.
**Five injections, each verified in effect before its run and each
biting**: Put Blob dropping the tags; `requestTags` ignoring a bad set
(both refusal tests fail); Put Block List dropping the tags; the Put
Block List parse moved after the commit (fails naming the leaked
content); and the SAS rule removed (the `sp=w` case answers 201 instead
of 403). Verification was by the OLD text's **absence** plus the new
text's presence, not by "new in file" — which is vacuously true for a
deletion and is how an injection reported no teeth on the Mac leg. The
teeth-check ran on a copy of the tree (`internal`, `cmd`, `go.mod`,
`docs`, `README.md`, 11 MB), which was deleted afterwards; the real tree
was never injected.

Live: `az storage blob upload --tags dept=eng tier=gold` now stores the
tags, `GET ?comp=tags` returns both, `X-Ms-Tag-Count: 2`, and Find Blobs
by Tags finds the blob. **That live pass is also the only evidence that
az sends the header at all** — its `--debug` output does not log
data-plane request headers, so the client side could not answer the
question. Controls unchanged: plain blob put/get/delete, snapshot, lease
acquire/release, and the `azure-storage` and `azure-storage-sas` examples
apply, re-plan clean and destroy.

## Finding 2 — an ACCOUNT SAS is refused on queue and table (OPEN)

**Not fixed.** Found while trying to drive the queue SAS matrix, reported
rather than repaired because this session's brief was to test and because
Bryan's call comes first.

An az-minted **account** SAS is judged as a **service** SAS on the queue
and table services and refused:

```
az storage account generate-sas --permissions rl --services q \
    --resource-types sco --expiry <t> --account-name ste2ewin --account-key <k>
→ se=...&sp=rl&sv=2026-04-06&ss=q&srt=sco&sig=...

GET https://ste2ewin.queue.storage.nimbus.localhost:4701/?comp=list&<sas>
→ 403 AuthenticationFailed
   "SAS signature did not match. Layout queue/2015-04-05, string-to-sign
    used was: "rl\n\n2026-12-17T00:27:34Z\n/queue/ste2ewin/\n\n\n\n2026-04-06""
```

The table service answers the same way (`Layout table/2015-04-05`). **The
control is blob:** the identical token shape with `ss=b` answers **200**
(`GET /?comp=list` on the blob endpoint, and a `sp=rlf` account SAS drove
Find Blobs by Tags successfully in this very session).

**The cause, from the code.** In
`internal/azure/storage/sas.go`, the switch that chooses a layout is
ordered:

1. `t.resource != "" && hasAcct` → refuse (both schemes)
2. `t.resource != ""` → service SAS
3. **`svc == ServiceQueue || svc == ServiceTable` → service SAS**
4. `hasAcct` → account SAS

Case 3 precedes case 4, so a queue or table token with `ss`/`srt` and no
`sr` never reaches the account branch. Case 3's own comment reads "An
account SAS is caught by the hasAcct case above, so reaching here means a
token with no account fields either" — and the `hasAcct` case is
**below** it, not above. Only case 1 is above, and that one requires
`sr`. **The false comment is the evidence this was never intended**, and
it is why the bug survived: anyone reading the branch is told the case
cannot arise.

Recorded in the head of `docs/ROADMAP.md` as a defect rather than a
limit, and the general lesson is in CLAUDE.md: a comment claiming a
switch case is handled "above" is worth checking against the line
numbers.

## Three checks that could NOT be run, and the refusal is client-side

These are **not passes and not Nimbus failures**. az 2.92.0 refuses
before any request leaves the machine.

- **Queue service SAS**, **table service SAS** and **directory SAS
  `sr=d`** — `az storage queue generate-sas`, `az storage table
  generate-sas` and `az storage fs directory generate-sas` all fail with
  `ValueError: Unable to determine account name for shared key
  credential`, raised in `azure/storage/*/\_shared/base_client.py`'s
  `_format_shared_key_credential`. Every az command that builds a storage
  *service client* derives the account name by splitting the host on
  `.{service}.core.`, and `ste2ewin.queue.storage.nimbus.localhost` has no
  `.core.` in it. Reproduced with `--account-name` and `--account-key`
  passed explicitly, and again with
  `AZURE_STORAGE_CONNECTION_STRING`, `AZURE_STORAGE_ACCOUNT` and
  `AZURE_STORAGE_KEY` all removed from the environment. `az storage blob
  generate-sas` takes a different path and works, which is how every blob
  and account SAS in this run was minted.
- The same az has **no `az storage blob tag` subgroup and no blob
  `filter` command**, where the Mac's 2.90.0 had both (`az storage blob
  --help` lists neither, and no storage preview extension is installed —
  `az extension list` shows only `amg 3.0.0`). Blob tags and Find Blobs by
  Tags were therefore driven over REST with az-minted SAS, which CLAUDE.md
  already establishes as the legitimate route for calls az does not wrap.

Those three SAS layouts remain covered on Windows by the unit tests that
carry **real az-minted token fixtures**, and those tests pass here. What
is missing is the live leg. Worth knowing before a missing Windows
measurement is read as a server gap.

## Windows traps met, for the record

Every one of these is already in CLAUDE.md; all were met and none cost
more than one round.

- **The Microsoft Store `python.exe` stub.** `python -c ...` prints an
  install advert instead of running, so JSON was parsed with `node`. The
  same stub is why `nimbus az register` printed "could not find the CA
  bundle az already trusts, so REQUESTS_CA_BUNDLE will point at the
  Nimbus CA alone" — correct behaviour, saying so rather than writing a
  misleading file, and fine here because Nimbus is the only TLS endpoint
  that bundle needs to reach.
- **`nimbus env azure` emits PowerShell on Windows**, so it was written
  to a `.ps1` and dot-sourced rather than `eval`-ed, and re-sourced in
  every tool call because environment variables do not persist between
  them.
- **PowerShell 5.1 splits an unquoted `-name=value` at a dot**, so
  `"-var-file=us-a.tfvars"` was quoted throughout.
- **`aws` needed `AWS_DEFAULT_REGION`** and credentials in the
  environment; without them it answers `NoRegion` and the invoke never
  happens.
- **A new one, worth adding:** in PowerShell, `$LASTEXITCODE` after
  `native | Select-String | ForEach-Object` is not reliably the native
  command's code. Two `terraform plan -detailed-exitcode` runs reported
  `-1` while printing "No changes." and "3 to add"; re-measured with
  `Tee-Object` and a plain `Select-Object` they were the real `0`.
  Terraform never returns `-1`, which is the tell. Suspect the pipeline
  before the tool.

---

## What remains

- **Finding 2 is open**: the account SAS on queue and table. Bryan's
  call. The fix looks small — move the `hasAcct` case above the
  queue/table case, or test `hasAcct` first — but it is an authorization
  path and deserves its own test-first change with the account-SAS
  layouts for both services, plus the blob control, rather than being
  tacked onto a test session.
- **`~/.nimbus/data.bak-20261216`** is Bryan's to keep or delete. The
  live `~/.nimbus/data` now holds the three cloud roots and one Lambda
  log group (`/aws/lambda/nimbus-writer`), which outlives its function in
  real AWS too and is the one deliberate survivor CLAUDE.md names.
- **`docs/SHORTCOMINGS.md`**, the shortcomings page, which every brief in
  this run has deferred. Both halves of the end-to-end test have now run;
  this was the thing that had to come before it.

## What is next

The shortcomings page, with Finding 2 either fixed first or listed in it
as a known open defect.
