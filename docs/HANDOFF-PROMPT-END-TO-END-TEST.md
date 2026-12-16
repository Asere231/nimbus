# Handoff — end-to-end test of Nimbus, Mac (2026-12-16)

Nimbus was tested as it is actually used, before the shortcomings page is
written. The Mac half ran in full. **The Windows half did NOT run** — that
machine is not reachable from this session (no SSH config, no mounted
volume), so section "Windows: exact steps" below is written as instructions
for Bryan to run, and nothing in it is claimed as done.

**Heads tested.** Mac: the test run was against **`2ebfcc0`**; the fix that
came out of it is **`b860a91`**, with docs in the commit after. Windows:
**nothing tested**, head unknown from here — that machine can lag the Mac
by days, so its head must be pulled and printed before testing.

Disk on `/System/Volumes/Data`: **9.1 GiB free at the start, 7.9Gi at the
end.** Nothing was pruned for space and no step needed room; the drop is
the Functions host image and the test and build caches. `docker system df`
showed 11.71 GB of images (99% reclaimable) and 8.46 GB of build cache
throughout, both left alone.

Before starting, `~/.nimbus/data` held 11 stale resources from 2 December.
A dirty start makes a plan-clean claim meaningless, so it was moved to
**`~/.nimbus/data.bak-20261216`** and left there — it is Bryan's data, not
mine to delete. The trusted CA in `~/.nimbus/certs` was kept, which matters
because azurerm on macOS ignores `SSL_CERT_FILE` and reads the keychain.

---

## Results

| # | What | Result |
|---|---|---|
| 1 | `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race ./...`, `node --test` | **pass** |
| 2 | NovaBank IaC us-a: apply → plan → `--persist` restart → plan → destroy | **pass** |
| 3 | Blob tags and tiers | **pass** |
| 3 | `x-ms-if-tags` | **pass** |
| 3 | Find Blobs by Tags | **pass** |
| 3 | Queue service SAS | **pass** |
| 3 | Table service SAS, key ranges | **pass** |
| 3 | Directory SAS `sr=d` | **pass** |
| 3 | Key Vault import and certificate AutoRenew | **pass** |
| 3 | Function app lifecycle | **pass** |
| 3 | `az functionapp show` | **FAILED — found, fixed, see below** |
| 4 | `aws-serverless` apply / plan / destroy | **pass** |
| 4 | `gcp-run-pubsub` apply / plan / destroy | **pass** |
| 5 | Offline: no outbound call from Nimbus | **pass** |
| — | Windows half | **not run** |

### 1. Suite

Clean on `2ebfcc0`: `gofmt -l .` silent, `go vet ./...` silent, `go test
./...` all packages ok, `go test -race ./...` across the whole tree clean,
`node --test 'test/ui/*.test.js'` 123 pass / 0 fail.

### 2. NovaBank IaC us-a

The acceptance contract in full, against `~/workspace/novabank-iac` with
`-var-file=us-a.tfvars`:

```
apply                     exit 0, 40 resources created
plan -detailed-exitcode   exit 0, "No changes"
restart --persist         clean load, no warnings
plan -detailed-exitcode   exit 0, "No changes"     <- state survived
destroy                   exit 0, 40 destroyed
containers left           0
```

What remained in the store afterwards was three resources, and they are
**not a leak**: the Azure subscription, the AWS account and the GCP
project — the cloud roots every server creates at startup.

### 3. The Azure pieces just shipped, live with az 2.90.0

All against a real storage account over the data-plane hostnames, with the
CA trusted.

**Blob tags and tiers.** `tag set` / `tag list` round-trip
(`dept=eng, tier=gold`). `set-tier Cool` sticks, and **`blob show` and
`blob list` agree** — both report `Cool` — while an untagged blob reports
an **empty** tier rather than an invented `Hot`. That last is the thing a
previous milestone fixed, re-checked here.

**`x-ms-if-tags`.** Matching predicate 200, mismatched 412, and `sp=r`
without `t` refused 403 — the "t is required in addition" rule intact.

**Find Blobs by Tags.** Both the account route and the container route
return the tagged blob; a predicate matching nothing returns nothing.

**Queue service SAS**, six checks, all exact: `sp=r` reads metadata and
peeks, `sp=r` cannot dequeue (403), `sp=p` dequeues, and `sp=raup` can
neither delete the queue nor clear it.

**Table service SAS.** `sp=r` queries, `sp=a` cannot, `sp=raud` cannot
delete the table. With a key range `spk=a srk=1 epk=m erk=5` over five
entities, the **query returned exactly `['a/1', 'm/5']`**, and the four
boundary reads were right: `a/1` 200, `a/0` 403, `m/5` 200, `m/6` 403,
`z/9` 403.

**Directory SAS `sr=d`**, seven checks with a real az-minted token: inside
the directory 200, sibling directory 403, too-shallow path 403, list with
`prefix=d1/d2/` 200, list with no prefix 403, tampered `sdd` 403, removed
`sdd` 403. Controls unchanged — blob, container and account SAS all 200.

**Key Vault.** `key import` from a throwaway PEM returned a versioned
`kid`; the imported key **signs and verifies** (`isValid=true`), and a
wrong digest gives `isValid=false`, which is what proves the material was
really imported rather than accepted and discarded. A certificate created
with an `AutoRenew` policy round-trips that policy
(`daysBeforeExpiry: 30`) and has **one version** — no spurious renewal. Its
secret is the PKCS#12 bundle (`application/x-pkcs12`), its key reports
`managed: true`, and a plain `key list` hides it.

**Function app lifecycle.** `list-runtimes` offers exactly python 3.11,
which is the one host image Nimbus has, so the listing is derived rather
than advertised. Stop, start and restart genuinely **act**, not merely exit
0: `Running` → `Stopped` with the container gone and the hostname
answering 403 `SiteStopped` → `Running` with the container back.

### 4. One example per other cloud

**`aws-serverless`** — 6 resources applied; the Lambda was then invoked for
real and returned `{"written": "1797430323", "table": "nimbus-items"}`,
with `dynamodb scan` reporting `Count: 1`, so a real Python handler ran in
a container and wrote through Nimbus's own DynamoDB. Plan clean, 6
destroyed, no containers left.

**`gcp-run-pubsub`** — 5 resources applied, plan clean, the Cloud Run
service's URL answered **200** from its real container, 5 destroyed, no
containers left.

### 5. Offline

**How it was checked, not just that it was.** A sampler ran
`lsof -nP -i -a -p <nimbus pid>` every two seconds for the whole session —
through NovaBank's apply, plan, restart and destroy, the entire az matrix,
and the AWS apply and Lambda invoke. **23,222 socket lines** were
collected. Every peer address in the set was reduced and judged:

```
127.0.0.1   loopback
[::1]       loopback
non-loopback, non-private peers: 0
```

All sockets were **TCP**; zero UDP, so no DNS lookup was made (a resolver
query would appear as UDP to port 53). No peer on 53, 80 or 443. Nimbus's
own outbound connections were to `127.0.0.1:9100`, `:9700`, `:9705`,
`:9706` — its engine ports, which is Nimbus talking to containers published
on loopback.

**The distinction that matters:** `docker pull` does reach the network when
an image is not local. That is the Docker daemon fetching an image, not
Nimbus making a call, and it is build/image-fetch time rather than runtime.
The measurement above is of Nimbus's own process and says nothing about
docker's; it is not a claim that the machine was offline.

---

## The finding, and the fix

`az functionapp show -g rge2e -n fne2etest` **crashed**:

```
File ".../azure/cli/command_modules/appservice/utils.py", line 236,
    in is_flex_functionapp
    sku = app["properties"]["sku"]
KeyError: 'sku'
```

Nimbus answered the site GET with **200** and a body whose `properties`
carried no `sku` at all (`kind: 'functionapp,linux'`, `state: 'Running'`).

**Scope, measured:** only that command. `functionapp list`, `webapp show`
and `stop`/`start`/`restart` were all fine. But `is_flex_functionapp` has
**thirteen callers** in `custom.py`, so the surface was wider than the one
command that was run.

**The cause.** `az functionapp create --plan planE2E` sends
`"serverFarmId": "planE2E"` — the bare name — while `az webapp create
--plan planE2E` sends the **full ARM id** for the same plan, created
moments earlier by the same CLI. azurerm sends a full id for both.
`sitePlan` looked the reference up with `store.Get` verbatim, and the store
keys by full lowercased ARM id, so the bare name missed, the plan read as
nil, `setSiteSku` returned early, and the field was never set.

**The web app was the oracle, and not for the reason it looked like.** The
brief said to match `webapp show`'s shape because it works. It works
because az happened to send the other shape, not because its body carried
anything extra — which is the kind of difference that reads as "the other
command is fine" until somebody asks why.

**The fix** (`b860a91`): a bare name resolves against the site's own
resource group, which is the only place a plan named without a scope can
be. `serverFarmId` is still echoed as the client sent it — az only checks
it for `None` and azurerm sends a full id, so normalising it would change a
value clients read for no measured gain.

**Proven:** test-first (the test failed on the bare name and passed on the
full id, isolating the bug), three injections each verified in effect and
each biting, and live — `az functionapp show` now returns
`{"kind": "functionapp,linux", "sku": "BASIC", "state": "Running"}`. All
seven az commands answer, both site kinds report `sku` as the plan's tier,
and the `examples/terraform/azure-functions` apply and re-plan are clean,
which is the azurerm control.

**One method note worth keeping.** The first injection reported **NO
TEETH** and the guard was fine: the harness verified an injection with
`new in file`, which is vacuously true when `new` is the empty string, so a
*deletion* could not be verified at all. Re-checked by the old text's
**absence**, it bit. That is the fourth form of this trap in the repo,
after restore-before-running, a `-run` pattern matching no test, and an
injection that does not compile.

---

## Windows: exact steps, NOT run

Run these on the Windows machine. Nothing below has been executed.

```powershell
# 0. Head. Print it and say which head was tested -- Windows can lag by days.
cd C:\Users\Bryan\Desktop\nimbus
git fetch origin
git status --short              # must be clean before anything else
git log --oneline -1            # record this
git pull --ff-only              # only if behind; never a merge or force-pull
go build -o bin\nimbus.exe .\cmd\nimbus

# 1. Suite. -race needs a C toolchain and will NOT run without gcc --
#    that is expected on Windows, not a regression. Say it was skipped.
gofmt -l .
go vet ./...
go test ./...
node --test "test/ui/*.test.js"

# 2. NovaBank. Note PowerShell 5.1 splits an unquoted -name=value at a DOT,
#    so -var-file MUST be quoted.
Start-Process -NoNewWindow bin\nimbus.exe "start --clouds azure,aws,gcp --persist"
cd C:\Users\Bryan\workspace\novabank-iac
terraform init
terraform apply -auto-approve "-var-file=us-a.tfvars"
terraform plan -detailed-exitcode "-var-file=us-a.tfvars"   # want exit 0
#   restart Nimbus, then plan again -- want exit 0
terraform destroy -auto-approve "-var-file=us-a.tfvars"

# 3. The CA must be in the certificate store, not SSL_CERT_FILE: on Windows
#    the store is the mechanism, and the azurerm provider ignores the
#    variable. nimbus cert prints the CurrentUser\Root line.
bin\nimbus.exe cert

# 4. One AWS and one GCP example, apply / plan / destroy.
#    gcloud in Git Bash finds the Microsoft Store python stub and dies --
#    use gcloud.cmd, or PowerShell.
```

Three Windows traps already recorded in `CLAUDE.md`, worth re-reading
before blaming a result: Git Bash rewrites anything shaped like a Unix path
(`MSYS_NO_PATHCONV=1`), `local-exec` runs under `cmd /C` where a newline
ends the command, and Smart App Control can block an unsigned Go binary
unpredictably with no exclusion mechanism.

---

## What remains

- **The Windows half.** Not run. The steps above are what to run.
- **`~/.nimbus/data.bak-20261216`** is Bryan's to keep or delete.
- Three mistakes in this session were mine and not Nimbus's, all recorded
  rather than quietly fixed: zsh does not word-split an unquoted parameter
  (hit twice — a table fixture went in with the wrong keys, and a whole
  control matrix returned empty tokens), and `az keyvault key
  sign`/`verify` report `signature` and `isValid`, which CLAUDE.md states
  and which I queried as `result` and `value` anyway.

## What is next

`docs/SHORTCOMINGS.md`, the shortcomings page, which every brief in this
run has deferred. This test was the thing that had to come before it, and
it found one real defect, now fixed.
