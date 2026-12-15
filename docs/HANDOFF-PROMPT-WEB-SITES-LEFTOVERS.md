# Handoff — Azure web sites leftovers

Written 2026-12-15 on the Mac, against `main` at `27c4a22`. Assumes zero
context: everything needed to pick this up is below.

## What this was

The third of five Azure residual jobs Bryan is clearing while studying
for AZ-104 (tables — done, Key Vault leftovers — done, web sites, blob
leftovers, SAS leftovers). Only the third was in scope.

Two residuals stood in Intake under **Azure web sites**:

- `az functionapp stop`, `start` and `restart` answer 200 and do nothing.
  Code and container sites were fixed on 2026-12-12; function apps were
  left.
- A config write cannot clear a field with an explicit null.

The job was to measure each first, sweep the family — every lifecycle
verb on every site kind, config writes that clear, app settings that
clear — build what measured small, and record the rest with its
measurement.

## Done

Two commits, pushed to `main`:

- `e909138` — Stop a function app, and let az create one
- `27c4a22` — Docs: the web sites leftovers

### What the measurement found, before anything was edited

| Residual | Client | Today, before | Outcome |
|---|---|---|---|
| Function app stop/start/restart | `az functionapp stop` | exit 0, state `Running`, container Up, hostname 200 | **built** |
| `az functionapp create` *(found by the sweep)* | `az functionapp create --runtime python` | refused client-side, nothing sent | **built** |
| `softRestart` / `synchronous` *(found by the sweep)* | `az rest` | not honoured | **built** |
| Explicit-null clear | `az rest` | null skipped, field kept | **Known limit** |

**The lifecycle contrast, measured side by side** against the
`azure-functions` example with its real container running, az 2.90.0:

| kind | `stop` → state | hostname | container |
|---|---|---|---|
| container | Stopped | 403 | gone |
| code | Stopped | 403 | gone |
| **function** | **Running** | **200** | **Up** |

Every verb exited 0. So the verb was accepted and did nothing, which this
project keeps finding to be worse than a refusal: the configuration says
the app is off and the app is serving.

**The null-clear residual turned out not to be a defect any client
meets**, and that took three measurements to establish:

- `az webapp config set --startup-file ""` **drops the empty value
  client-side** and sends the OLD one straight back —
  `"appCommandLine":"gunicorn app:app"`. The server never sees a clear.
  The fault is the client's and nothing server-side can fix it.
- **azurerm clears with an EMPTY STRING.** Removing `app_command_line`
  from an `azurerm_linux_web_app` sent `"appCommandLine":""`, which is
  not nil and passes straight through the merge: the field cleared and
  the next plan was clean (exit 0).
- App settings are **replaced wholesale**, so they need no null;
  `appsettings delete` works, and a null *value* stores as empty.
- Only a hand-written `az rest` null is affected.

And the reason the skip was first given is **false for the current
clients**: the comment said az "sends whole SiteConfig objects full of
nulls for fields it did not mean to touch", and az 2.90.0's `config set`
and `config container set` each send **zero** nulls, as does azurerm
4.81.0. That is the second time in six days a refusal's stated reason had
never been checked against the client it names — the first was the key
import claiming a PEM parser was needed when az parses the PEM itself.

### Sourced from Microsoft, read 2026-12-15

- **Stop, Start, Restart**: `POST .../sites/{name}/{verb}`, success
  **200 OK** "Azure operation completed successfully.", and only
  `api-version` — except **Restart**, which also documents `softRestart`
  ("Specify true to apply the configuration settings and restarts the app
  only if necessary. By default, the API always restarts and reprovisions
  the app.") and `synchronous` ("Specify true to block until the app is
  restarted. By default, it is set to false, and the API responds
  immediately (asynchronous)."). **None of the three says what a stopped
  app's hostname serves** — so the 403 `SiteStopped` stays Nimbus's own
  choice.
- **Update Configuration** (`PATCH .../config/web`): success **200**, and
  **nothing whatever** about null values, merge semantics, JSON Merge
  Patch, or whether omitted or null fields are cleared. That absence is
  the single most important fact in the job: it is why honouring a null
  would be a guess about ARM rather than a match to it.
- **RBAC**: `Microsoft.Web/sites/stop/Action` "Stop a Web App",
  `.../start/Action` "Start a Web App", `.../restart/Action` "Restart a
  Web App", `.../config/Write` "Update Web App's configuration settings",
  `.../config/list/Action`. All three lifecycle rows were **already** in
  `internal/azure/testdata/iam_checked.json`, so no new row was needed.

### What was built

**The lifecycle verbs** (`internal/azure/webapp_run.go`). One bail-out —
`isFunctionApp(body)` in `siteLifecycleAction` — was the whole exclusion.
Almost nothing else had to change, which is both why the gap was cheap
and why it survived: `siteRuns` already answered yes for a function app,
`reprovisionSite` already goes through the shared `Microsoft.Web/sites`
hook, and the 403 `SiteStopped` is decided by the **stored state** rather
than by the kind, so it came free the moment the stop recorded one.

Two neighbours came with it, both found by the test rather than by
reading:

- **A stopped function app was provisioned again by the next update**, so
  it read Stopped and served — the same lie turned round.
  `provisionContainerSite` had guarded exactly that since it was built;
  the function-app branch of `provisionFunctionApp` had not.
- **The 403 told a person holding a function app to run `az webapp
  start`**, which is not the command they reach for. It names the one for
  the kind now, because the message is the whole of the diagnosis.

**`functionAppStacks`** (`internal/azure/webapp_az.go`). The shape is what
`_FunctionAppStackRuntimeHelper` walks (`appservice/custom.py`, read
rather than guessed): the runtime NAME from
`appSettingsDictionary.FUNCTIONS_WORKER_RUNTIME` falling back to the
stack's name, the VERSION from the minorVersion's `value` with every
non-digit and non-`.` stripped, `isHidden`/`isDeprecated` skipped, a
version with an empty `supportedFunctionsExtensionVersions` dropped
entirely, and `appInsightsSettings.is_supported` and
`gitHubActionSettings` dereferenced **with no null check** — so both
objects must be present even though Nimbus has neither. `~4` is what the
listing carries and az strips it to `4` before matching
`--functions-version 4`.

It is **derived from `functionImages`** rather than written beside it. A
listing is a promise: a stack az accepts because Nimbus offered it, and
`functionImageFor` then refuses, is a create that fails after the site
exists. One source means the advertised set and the hostable set cannot
drift — the rule a Key Vault key's advertised `key_ops` already follow —
and `TestEveryAdvertisedFunctionRuntimeCanBeHosted` fails by name if they
ever disagree.

**`softRestart` and `synchronous`.** In Nimbus a configuration change is
applied by the write that makes it, so a running site has nothing left
for a restart to apply and a soft restart does nothing to it. Reading
"only if necessary" that way is **Nimbus's own**, stated in the code,
because the page says what the parameter asks for and not what makes a
restart necessary. It still DECIDES — a plain restart reprovisions the
same site — which is what the test and the live run both assert.
`synchronous` is accepted and changes nothing observable, since the
restart is awaited by its caller either way.

### Decisions, and whose they are

- Building 1, 3 and 4 and recording 2 was Bryan's call on a plan sized
  from the measurement.
- **The stopped function app's hostname answers 403 `SiteStopped`**, the
  same as the other two kinds. Microsoft states nothing, so it is
  Nimbus's choice — now made once for all three kinds rather than twice.
- **"Necessary" for `softRestart` means "the configuration has not been
  applied yet, which here is never."** Stated as Nimbus's reading.
- **The null clear is left exactly as it is.** Not because it is right in
  Azure — nobody knows what Azure does — but because no client needs it,
  and guessing would be a guess in the one direction that costs
  something.
- A site kind Nimbus does **not** run keeps the old 200, because stopping
  nothing while reporting Stopped would be the same lie turned round.

### Teeth-checks

**13 injections, each verified in effect before its run** (the script
asserts the pattern matched once, rewrites, re-reads to confirm, prints
`injected=True`, and treats `build failed` as proving nothing). Run with
`-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`,
`docs`, `README.md` — copying `examples/` fills the disk). **All 13
bite.**

They are: function apps excluded again; a stopped function app
provisioned anyway; `softRestart` ignored; every restart treated as soft;
the stacks listing empty again; `appInsightsSettings` dropped;
`gitHubActionSettings` dropped; `supportedFunctionsExtensionVersions`
emptied; `linuxFxVersion` dropped from the site-config dictionary; a
runtime advertised that cannot be hosted; a worker-runtime name az cannot
match; the stacks route not served; and the 403 message not kind-aware.

The `every restart treated as soft` case is the one worth keeping: without
it, a soft restart that simply never does anything passes, which is the
opposite failure and just as wrong — the parameter says "only if
necessary", not "never".

**One of my own tests failed for a reason that was not the code's**, and
it is recorded because it will happen again: `doReq` appends its own
`?api-version=`, so a path carrying `?softRestart=true` arrived with two
`?` and `Get("softRestart")` read `true?api-version=2025-05-01`. The
server was right and the request was malformed. A `doReqQuery` helper
exists now and says so in its comment.

### Live proof

Against a real `--persist` server, az 2.90.0 and azurerm 4.81.0, with the
`azure-functions` example running its real container:

- **Stop**: state `Stopped`, container gone, hostname **403
  `SiteStopped`** naming `az functionapp start`.
- **An app-settings write does not revive it**: still Stopped, still no
  container.
- **Start**: `Running`, container back, `hello nimbus from azure
  functions`.
- **Plain restart replaces the container** (CreatedAt 12:47:20 →
  12:51:18); **a soft restart leaves it untouched** (same CreatedAt). Both
  measured with the state settled on either side — the first attempt was
  ambiguous because the plain restart's reprovision was still in flight,
  and that ambiguity is why the second run waits.
- **`az functionapp list-runtimes --os linux`** → `python 3.11`;
  **`az functionapp create --runtime python --runtime-version 3.11
  --functions-version 4`** → `Running`, `functionapp,linux` (it refused
  before any request that morning); **`--runtime node`** → refused by az
  itself, `Supported runtimes for os linux are: ['python']`.
- **A `--persist` restart leaves a stopped function app stopped**:
  `Stopped` before and after, no container, 403 — and `start` afterwards
  brings it back answering, with the plan clean.
- **Terraform**: `plan -detailed-exitcode` → **0** on the example, and
  **0** again after the restart. `destroy` → "Destroy complete! Resources:
  4 destroyed."
- **Controls unchanged**: container site stop → Stopped/403/no container
  and start → Running/container; code site stop → Stopped/403 and start →
  Running; `az webapp list-runtimes` still lists PYTHON 3.13/3.12/3.11;
  the null skip still skips, the empty string still clears, and the
  azurerm clear still plans clean (exit 0).

One live reading needed care and is worth repeating: the first
plain-vs-soft comparison reported "soft ignored" because the previous
plain restart had not settled. **A restart measurement has to settle on
both sides**, or it measures the previous one.

### Checks

`gofmt -l .` clean, `go vet ./...` clean, `go test ./... -count=1` all
packages ok, `go test -race ./internal/azure/... -count=1` ok (azure
32.9s, deployments 1.1s, keyvault 15.7s, storage 1.3s), `node --test
'test/ui/*.test.js'` 123 pass / 0 fail, `go test ./internal/core/` ok —
run before committing the docs, as the project requires.

Roadmap head counts: **122 Shipped** (was 121), **39 Known limits** (was
38), **1 Intake**.

### Disk

Free space on `/System/Volumes/Data`: **9.9Gi before, 9.6Gi after**
(228Gi total, 96% used throughout). Nothing needed deleting and nothing
was pulled: every image this job uses was already local, including the
3.18GB Functions host. `docker system df` showed 16 images / 11.63GB and
0 containers / 0 volumes at the start; at the end, 0 containers, 0
volumes, `docker volume prune -f` reclaimed 0B. The tree copy for
teeth-checking was 10M. Emptying Trash is Bryan's.

## What remains

**Two more Azure residual jobs**, each its own job and neither started
here: **blob leftovers** and **SAS leftovers**.

**Then the shortcomings page**, `docs/SHORTCOMINGS.md` — last of all.

From this job specifically:

- **Under Known limits**, with its full measurement: a config write
  cannot clear a field with an explicit null, and no client needs it to.
- **Under Intake**, rewritten: `az functionapp create` offers **one**
  runtime, python 3.11, because that is the one Functions host image
  Nimbus has. The listing is derived from `functionImages`, so a runtime
  it cannot host is never advertised and az refuses it by name — the
  honest shape, and a real limit all the same.
- **Not measured and not claimed**: deployment slots. No site kind other
  than the three Nimbus runs was examined, and those keep the old 200
  deliberately.

## CI

**Run 49623212899 on `27c4a22` is GREEN: all 30 jobs success**, read on
the pushed commit. The jobs that exercise what changed all passed —
`terraform azure-functions (Functions host, built image)` with
`steps=15`, `terraform azure-app (ACR + Key Vault + AKS)`, and `test
(macos-latest)` with `steps=13`, so it really ran rather than being the
`steps=0` no-runner cancel.

**Reading CI means reading the run on the commit you pushed.** `gh run
list` shows several; check the `headSha`. Then `gh api
repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed.

Known non-failures are in `docs/ROADMAP.md` § `Reading CI`: `test
(macos-latest)` sometimes `cancelled` with **`steps=0`** (no runner
allocated — this happened on the previous job's docs-only commit
`05d5fa0` and is why that run reads `failure` with nothing wrong); the
closed-pipe chain, after which a new red from a pipe is a new shape to
measure; the Windows `waitSettled` failure seen once on 2026-12-11,
recorded unmeasured — a recurrence is a finding to measure, not a flake
to rerun past; and Docker Hub auth outages (`failed to fetch oauth token
... 504`), which fail image pulls before Nimbus runs — rerun only the
failed jobs. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed** — a new
failure in either is a finding to investigate, not a flake to rerun.

The jobs that exercise what changed here are `terraform azure-functions`
(the example this was measured against) and `test (macos-latest)`.

## For whoever picks this up

Read `CLAUDE.md` first — the ground rules and every protocol fact so far,
including the five this job added. Follow it exactly, especially: write
only what was measured, and never claim a step passed that was not run.
Then `docs/ROADMAP.md` for the head counts and the Intake residual list.

Work on the **Mac**, not on Windows: the Mac is where Nimbus is
developed, where this work was done and where CI runs from. Windows is
for verifying a finished change afterwards.

Measure before designing, and **check a refusal's or a guard's stated
reason against the client it names** — that is now twice in six days that
a comment in this repository was simply false, and one file settled each.
Sweep the family rather than only the named gap: the most useful thing
built here (`az functionapp create`) was not in the residual at all.
Present findings and the plan and wait for approval before editing.
Test-first, and check the first failure is an *assertion* rather than a
build error. Teeth-check every test with `-count=1` on a small copy of
the tree, and **verify each injection is in effect before running**; when
one bites nothing, find out which of the three it is — a weak test, dead
code, or an invariant no timing can reach — rather than assuming the
first. Prove each finding live with the real client, let the state settle
on both sides of a timing comparison, and keep the controls. Remove
containers with `-v` and run `docker volume prune -f` after. Check disk
before starting (`df -h /System/Volumes/Data`, `docker system df`) and
report free space before and after. Push only at the very end, then read
CI **on the commit you pushed**, including a docs-only one. Write a
handoff, commit and push it, and print it in full. No secrets. Do not
invent progress you did not verify.
