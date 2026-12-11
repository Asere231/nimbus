# Handoff — `az webapp create`

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

The small-leftovers job (2026-12-11) found that both `az webapp create`
paths fail against Nimbus, with az 2.90.0, and recorded it under Intake in
`docs/ROADMAP.md`. App Service appears throughout the designs this project
exists to run (NovaBank has five Linux web apps), so the az path a user
would take should work. This job made both paths work end to end.

## Measurements before any edit

Reproduced live against a scratch `--persist` Nimbus, with a Linux B1 plan
made by `az appservice plan create --is-linux`:

- `az webapp create --runtime PYTHON:3.11` was refused before any create:
  "Linux Runtime 'PYTHON|3.11' is not supported". Nimbus answered
  `GET /providers/Microsoft.Web/webAppStacks` with `{"value":[]}`, and
  `az webapp list-runtimes --os-type linux` printed nothing.
- `az webapp create --container-image-name nginx:alpine` created the site
  (PUT 202) and then crashed: `POST .../sites/{name}/publishxml` answered
  JSON `{}`, and az parsed it as XML: `ExpatError: not well-formed
  (invalid token): line 1, column 0`.
- A third failure was queued behind these. `az webapp show` crashed with
  the same ExpatError, because it fills `ftpPublishingUrl` from the same
  publishxml call.
- A fourth: `az webapp list` answered `[]` with the site present. az's
  create body (read from `--debug`) carries no `kind`, Nimbus stored a
  null one, and az's `list_webapp` filters out a null kind.
- `az webapp config show` already worked (`DOCKER|nginx:alpine`).

Read from az 2.90.0's own source:

- `_StackRuntimeHelper` (`appservice/custom.py`) walks
  `value[].properties.majorVersions[].minorVersions[].stackSettings
  .linuxRuntimeSettings`. It skips a setting marked `isHidden` or
  `isDeprecated`, and matches `runtimeVersion` against `--runtime` without
  regard to case. It reads `gitHubActionSettings.isSupported` with no null
  check, so that object must be present.
- `list_publish_profiles` parses publishxml with xmltodict as
  `publishData/publishProfile`. `_fill_ftp_publishing_url` takes the
  `publishUrl` of the profile whose `publishMethod` is `FTP`.
- `list_webapp` returns only apps whose `kind` is not null and does not
  contain "function".
- Microsoft's kind table (`Azure/app-service-linux-docs`,
  `Things_You_Should_Know/kind_property.md`, read 2026-12-11) lists
  `app,linux,container` for a Linux container web app, `app,linux` for a
  Linux web app and `app` for a Windows one, and says clients set kind on
  create. az 2.90.0 does not.

The bigger finding framed the job. Nimbus runs no web app at all.
`isFunctionApp` gates every engine step in `internal/azure/functionapp.go`,
and a web app "round-trips and nothing runs". NovaBank's five Python web
apps already live that way through Terraform. So the goal was az parity
with Terraform, not a running app, and Bryan approved it on those terms.

## What was built (commit `e8a2d7e`)

All in `internal/azure/webapp_az.go`, wired from `arm.go` and from the
site's `BeforePut` in `functionapp.go`:

- **The stack listing.** `webAppStacks()` lists a small Linux set: Python
  3.13/3.12/3.11/3.10, Node 22-lts/20-lts and DOTNETCORE 8.0. It uses the
  shape az walks, including `gitHubActionSettings.isSupported: false`.
  `listCollection` answers it before the generic empty listing. Bryan
  chose the small list over listing none. A runtime left out is refused
  by az itself before any request, as real Azure treats a runtime it does
  not offer.
- **publishxml.** `sitePublishXML` answers a `publishData` document with
  an MSDeploy profile (the scm host) and an FTP profile, carrying the lab
  credentials `publishingcredentials` already serves azurerm (`$name`,
  `nimbus`; the FTP user is `name\$name`, as Azure spells it). Nimbus
  serves no FTP; az only prints the URL.
- **`properties.sku` (the fourth failure, found during the live proof).**
  Once publishxml parsed, the container path failed with `KeyError:
  'sku'`. az's `is_flex_functionapp` (`appservice/utils.py`), reached
  through `get_app_settings`, reads `app["properties"]["sku"]` off the raw
  site whenever `serverFarmId` is set. Microsoft's Site schema documents
  that field as read-only: "Current SKU of application based on
  associated App Service Plan". `setSiteSku` sets it to the plan's tier on
  every write.
  - This fix lies on the same create command and serves the approved goal
    (the image path exits 0). It was built test-first like the others and
    is reported here because it was not in the approved plan's list of
    three.
- **kind.** On create only, `deriveSiteKind` fills a missing kind. It uses
  `app,linux,container` when the plan is Linux (or a linuxFxVersion is
  set) and the stack is `DOCKER|`, `app,linux` for any other Linux site,
  and `app` otherwise. A kind the client sent is kept, and an update never
  rewrites it. What real ARM returns for a kind-less create is
  unmeasured.

Tests (`internal/azure/webapp_az_test.go`) read each response the way az
does:

- `TestWebAppStacksListTheLinuxRuntimesAzMatches`
- `TestPublishXMLIsAPublishProfileDocument`
- `TestASiteWithoutAKindGetsOneDerived`
- `TestASiteReportsItsPlansTierAsItsSku`

All four failed before the fix. Each was teeth-checked with `-count=1`,
with the injection confirmed present by `grep -cF` before running:

| Injection | Test that failed |
|---|---|
| Stacks list emptied | stacks test |
| publishxml returning JSON `{}` | publishxml test, run with `-vet=off`; a first attempt did not compile and proved nothing |
| kind derivation skipped | kind test |
| `setSiteSku` call removed | sku test |

## How it was proven live

Against a scratch Nimbus rebuilt with the fix:

- `az webapp list-runtimes --os-type linux` printed all seven runtimes.
- `az webapp create --runtime PYTHON:3.11` exited 0, returning
  `kind: app,linux`, `state: Running` and `linuxFxVersion: PYTHON|3.11`.
- `az webapp create --container-image-name nginx:alpine` exited 0. Its
  stderr held only az's own tip line, with no traceback, and it returned
  `kind: app,linux,container`.
- The control: `az webapp create --runtime PYTHON:2.7` was refused by az
  ("Linux Runtime 'PYTHON|2.7' is not supported"), with no request sent
  for the site.
- `az webapp show` answered, with kind and sku `BASIC`.
- `az webapp list` listed both apps with their kinds.
- `az webapp config show` answered `PYTHON|3.11`.
- `az webapp deployment list-publishing-profiles` answered `MSDeploy FTP`.
- `curl` of the app's `defaultHostName` answered 404. Nothing runs, as
  planned.

Terraform control: a scratch copy of `~/workspace/novabank-iac` (config
only, no state), run with `nimbus env azure` and `us-a.tfvars`:

- `apply`: 40 added, in 3 min 19 s.
- `plan -detailed-exitcode`: exit 0.
- `destroy`: 40 destroyed.
- Between apply and destroy, `az webapp list` showed its five web apps as
  `app,linux` with sku `PremiumV3`.

Measured, not built: `az webapp deploy --type zip` against the runtime
app. It POSTs Kudu's `/api/publish?type=zip`, which answers 404 for a web
app because Kudu serves only function apps. az reports "This API isn't
available in this environment yet!". This is recorded with the
running-web-apps job.

The full checks passed before the push: `gofmt -l .`, `go vet ./...`,
`go test ./...` and `node --test 'test/ui/*.test.js'` (122 pass). The
scratch server was stopped by its pid, and its home directory and scratch
copies were removed.

## Docs (commit `d654eae`)

- `docs/ROADMAP.md`:
  - A Shipped entry for `az webapp create`. The counts are now 99 Shipped,
    32 Known limits and 5 Intake, checked by `go test ./internal/core/`.
  - The Intake entry for this job is replaced by **Running web apps, its
    own job**, in two sizes. The container path (`DOCKER|image`) is about
    0.5 sessions on the run engine, like container apps. Code runtimes are
    bigger, needing App Service base images and a build step, the way
    function apps have one.
- `docs/CHANGELOG.md`: an entry under Unreleased.
- `CLAUDE.md`: a protocol fact covering the four things
  `az webapp create` reads that azurerm never does.

## What remains

- **Running web apps** (Intake, above). Until it is built, a web app made
  either way serves 404, and `az webapp deploy` fails at `/api/publish`.
- **Unmeasured:**
  - what real ARM returns as `kind` when a client sends none;
  - Windows web app stacks (the list is Linux only);
  - whether real Azure ever lists `ftpPublishingUrl` on `az webapp show`'s
    output (Nimbus's shows none, and nothing crashes).
- **The other Intake jobs are untouched:** expired credentials, Container
  Apps jobs, AKS drain on scale-in, and listing Compute operations.

## CI

Run 48874243353, whose `headSha` is `d654eae` (the docs commit, pushed
together with the fix `e8a2d7e`), was 30 of 30 jobs successful. That
includes all three `test` legs, the azure-functions job (the function-app
`BeforePut` that now also derives kind and sku), and the Azure SDK
harnesses. CI for this handoff commit is read after it is pushed.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (Intake) and this file first.

Fetch `origin`. Pull with `--ff-only` only if local `main` is behind;
never merge, never force-pull, and never pull over a dirty tree. If local
`main` has commits `origin` lacks, stop and tell Bryan.

Measure first, then present one plan and wait for Bryan's approval before
editing. Build test-first, and teeth-check each fix with `-count=1`,
confirming every injection is in effect with `grep -cF`. Prove each fix
with the real client and a control.

Run `go test ./internal/core/` before committing docs. Make one commit per
change, and push `main` only at the end. Then read CI on the run whose
`headSha` is the pushed commit, using
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs`.

Write a self-contained handoff, then commit it, push it and print it.
Never commit secrets. Stop only programs you started, by their pid.
