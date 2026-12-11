# Handoff — Microsoft.App provider locations

Written 2026-12-11 at the end of the job that did the work. It assumes no
context: everything needed to understand what was done, what proves it,
and what is still open is in this file.

## What the job was

The previous job (`docs/HANDOFF-PROMPT-SMALL-MEASUREMENTS.md`) found that
`az containerapp env create` and `az containerapp create` could not be used
against Nimbus at all, and recorded it as a Known limit. Measured with az
2.90.0:

- env create failed with `You cannot create a Containerapp environment in
  location eastus. List of eligible locations: .`
- app create failed with `Location 'eastus' is not currently supported.`

This job's goal was to make both commands work end to end, with the app
answering on its FQDN, and to take the Known limit out of the ROADMAP.

## What az actually checks

Source: az 2.90.0, `azure/cli/command_modules/containerapp/_utils.py`,
read 2026-12-11.

`_ensure_location_allowed(cmd, location, resource_provider, resource_type)`
works like this:

1. It calls `GET /subscriptions/{sub}/providers/{resource_provider}`.
2. It walks `resourceTypes` for the entry whose `resource_type ==
   resource_type`. This is Python's `==`, so the match is **exact and
   case-sensitive**.
3. It reads that entry's `locations`.
4. It compares `format_location` of each listed location with the given
   one. `format_location` lower-cases and removes spaces and parentheses.

It is called with four resource types: `managedEnvironments`,
`containerApps` and `jobs` (all `Microsoft.App`), and `workspaces`
(`Microsoft.OperationalInsights`). A miss on `workspaces` is caught, and
the command falls back to `eastus`.

`list_environment_locations` uses the same exact match. No other az module
reads provider locations; every other `.locations` hit in az's source is a
resource field.

Nimbus's `providerJSON` (`internal/azure/arm.go`) had two problems, and
both had to be fixed:

- **No `locations` on any type, in any namespace.** This was the visible
  failure.
- **Lower-cased type names** (`managedenvironments`, `containerapps`).
  Adding `locations` alone would have left both commands failing, because
  the exact match finds no entry. A fix that only added locations would
  have looked complete and changed nothing.

## What was decided (Bryan approved)

- Every listed type in every namespace carries `locations`. The gap was
  general, so the fix is too.
- The locations are the subscription's own 22-region list: the `locations`
  variable in `arm.go`, which is also what `az account list-locations`
  returns. There is one list, so the regions az accepts are the regions
  Nimbus says it has.
- A type that has a hook is named in its hook's registered casing
  (`s.hookTypes`). Types with only a spec entry have no cased source, so
  they stay lower-case rather than having a casing guessed for them.
  `az resource show --ids` matches case-insensitively
  (`resolve_api_version`), so that path is unaffected.
- An unlisted location such as `mars` is refused by az on the client side,
  as real Azure refuses a region a type is not offered in. Nimbus itself
  still accepts any location on a PUT, so ARM and Terraform are unchanged.

## A second fault the live proof found: the null echo

Once locations were fixed, `az containerapp create` got further. It created
the app (`Succeeded`, and the FQDN answered 200), then exited non-zero
with:

```
TypeError: 'NoneType' object is not iterable
```

The cause has three parts:

- az sends every unset model field as an explicit JSON null:
  `"env": null`, `"command": null`, `"args": null`, `"resources": null`,
  `"volumeMounts": null`, `"scale": null`, `"volumes": null` and more. This
  was captured from `--debug`.
- Nimbus stored the body as sent and echoed those nulls back.
- az's own output transformer, `containerapp/_transformers.py`
  `transform_sensitive_values`, runs `if "env" in container: for env in
  container["env"]`. A key that is present with a null value passes the
  `in` check, and iterating `None` raises the TypeError.

The location error had been hiding this fault. Bryan approved fixing it in
this job, because without the fix the command the job set out to make
work still fails.

The fix is `dropNulls` in `internal/azure/containerapp.go`. It is called
first in `beforeContainerAppPut` and removes null-valued members at any
depth before the body is stored.

It is scoped to the container-app hook. The neighbouring rule ("an empty
object echoed back is not the same as absent") exists only as a one-field
case in `vm.go`. There was no general helper to extend, and no other type
has been measured failing this way.

Real ARM's exact response is **unmeasured**. It cannot be the null echo,
because az works against real Azure. Nimbus returns the fields as absent,
which invents nothing.

## Tests and teeth-checks

**`internal/azure/providers_locations_test.go`**

- `ensureLocationAllowedLikeAz` reproduces az's check: exact type name,
  then `format_location` on both sides.
- `TestAzContainerAppLocationChecksPass` checks `managedEnvironments`,
  `containerApps` and `workspaces` with `eastus`, `East US` and
  `westeurope`, and checks that `mars` is refused.
- `TestEveryListedTypeCarriesTheSubscriptionsLocations` checks that every
  type in the full provider list carries the 22 regions.
- Both failed before the fix.
- Teeth-check 1, renaming the `locations` key: 74 failure lines.
- Teeth-check 2, skipping the hook casing: `containerApps` and
  `managedEnvironments` failed 3 times each. `workspaces` still passed,
  which is expected because its hook casing is already all lower-case. The
  other two types carry the casing assertion.

**`internal/azure/containerapp_nulls_test.go`**

- `TestAContainerAppDoesNotEchoTheNullsAzSends` PUTs the exact body from
  az's `--debug`. The PUT response and the GET must contain no null at any
  path, and the image and ingress values must survive.
- It failed before the fix, listing every echoed null.
- Teeth-check 1, removing the `dropNulls(body)` call: 42 null paths
  reported.
- Teeth-check 2, making `dropNulls` non-recursive: the nested nulls
  (`containers[0].volumeMounts`, `.args` and so on) were reported.

Each injection was confirmed in the file with `grep -c` before its test
ran. All tests were run with `-count=1`.

## Checks run

These were run on the Mac after each code change: `gofmt -l .` (empty),
`go vet ./...` (clean), `go test ./...` (all ok) and
`go test ./internal/core/` before the docs commit.

`go test -race` was not run locally. CI's Linux leg runs it.

## Live proof

Run on 2026-12-11 with az 2.90.0 against a rebuilt `./bin/nimbus start
--clouds azure` and `REQUESTS_CA_BUNDLE=~/.nimbus/certs/nimbus-ca-bundle.pem`:

- `az group create` and `az monitor log-analytics workspace create`.
- `az containerapp env create -g rgca -n env1 -l eastus --logs-workspace-id
  ... --logs-workspace-key ...`: exit 0, "Container Apps environment
  created."
- `az containerapp create -g rgca -n web1 --environment env1 --image
  nginx:alpine --ingress external --target-port 80`: exit 0, no traceback,
  `Succeeded`, FQDN
  `web1.env1-0d737f5f.eastus.containerapps.nimbus.localhost:4701`.
- `curl` to that FQDN: **200**.
- Control, `az containerapp env create ... -l mars`: refused with `You
  cannot create a Containerapp environment in location mars. List of
  eligible locations: eastus, eastus2, ...`, naming all 22 regions.
- Terraform, using copies of the examples in a scratch directory:
  `azure-containerapp` (after both fixes) and `azure-basic` (after the
  locations fix). For each, `terraform apply` added every resource (4 and
  7), `terraform plan -detailed-exitcode` exited 0 (clean), and
  `terraform destroy` removed everything.

## Commits (pushed to main)

- `4ce657b` ARM: provider listings carry locations and hooked types'
  casing
- `a3429f6` Container apps: drop the nulls az sends instead of echoing
  them
- `2ba5522` Docs: az containerapp env create and create work. This
  commit:
  - removes the Known limit (Known limits go from 34 to 33);
  - adds a Shipped entry (Shipped goes from 87 to 88);
  - adds a CHANGELOG entry under Unreleased;
  - adds a CLAUDE.md protocol fact next to the `az resource show`
    resolver fact. The two describe the same listing read by two clients
    with two matching rules.

CI on `2ba5522` (run 48814670898) passed 29 of 30 jobs. The one failure
was `test (windows-latest)`, in
`TestAnUntrustedOrMissingRoleGivesTheHandlerAKeyThatIsRefused`
(`internal/aws`), with `probe-missing never left Pending`. This job did not
touch that code, and the Windows test job passed in the other 39 of the
last 40 runs. The failure is recorded in `docs/ROADMAP.md` under "Reading
CI" as unmeasured, together with the condition for a recurrence. The test
helper was left alone, on Bryan's decision. This handoff's own commit
triggers another CI run, and its result is in the job's final report.

## Still open (recorded, not built)

- **`Microsoft.App/jobs` is not modelled**, so `az containerapp job
  create` still fails. Its location check would now pass if the type were
  listed, but it is not listed.
- **Real ARM lists display names** (`East US`); Nimbus lists short names.
  az normalises both to the same value, so nothing observable differs for
  az.
- **What real ARM returns in place of the nulls is unmeasured.**
- **Spec-only types keep lower-case names** in the provider listing. If a
  future az module matches one of them exactly, it will need a hook or a
  cased source.
- **Null-dropping is container-app only.** If another type is found
  echoing client nulls into a client crash, measure it first and then
  decide whether a general rule is warranted.

## Do not redo

- Adding `locations` without fixing the casing. It does not work, as
  explained above.
- Re-measuring whether Terraform reads provider locations. It does not;
  both examples apply cleanly before and after.
- Treating the TypeError as a CLI bug to work around in docs. It was
  Nimbus echoing nulls, and it is fixed.
