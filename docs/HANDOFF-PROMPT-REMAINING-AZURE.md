# Handoff — the remaining Azure work, grouped

Written 2026-12-20 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `2891b3c`, level with `origin/main`.
- **Commits:**
  - `6150d76`: storage lifecycle management policies run
  - `d038221`: tables honour `Prefer: return-no-content`, and Get and Set Table ACL
  - `e25e748`: a premium account holds only its own blob types
  - `a975475`: a SAS's response-header overrides are honoured
  - `33ba482`: blob soft delete on a hierarchical namespace
  - `12d576c`: Container Apps revision verbs, TCP ingress, cpu/memory/tcp/blob scale rules
  - `c4ff7bb`: Key Vault access policies decide, and ARM and Key Vault check a token's audience
  - `dfc9059`: an Event Grid namespace is refused by name
  - `c9abd21`: a namespace's children are refused by name too
  - `e9bce5c`: the docs and counts
  - This handoff's own commit. Its hash is in the final report.

## What the job was

The Azure items still open after 2026-12-19, grouped. Bryan approved items 1 to 4, 7, all of 8, Key Vault access policies and token audience from 9, and the Event Grid namespace refusal, in that order, with the change feed, point-in-time restore, both condition languages, MQTT and pull delivery split out.

| | What it does now |
| --- | --- |
| Lifecycle policies | `managementPolicies/default` is validated (200 on create and delete, as both clients want) and swept with the key rotation ticker: tier and delete actions on base blobs, snapshots and versions, by days since modification, creation or last access, filtered by blob type, prefix and index tags; the cheapest action wins |
| Tables | Create Table and Insert Entity honour `Prefer: return-no-content` (204, `Preference-Applied`); Get and Set Table ACL; a table SAS may name a stored policy with `si`. `azurerm_storage_table` can be created |
| Premium accounts | Premium StorageV2 holds page blobs only, BlockBlobStorage block and append blobs only; other types are 409 `InvalidBlobType` |
| SAS header overrides | `rscc`, `rscd`, `rsce`, `rscl`, `rsct` replace the response headers of a blob or file read; nothing stored changes |
| HNS soft delete | A directory delete soft-deletes its contents; `showonly=deleted` lists with `DeletionId`; Undelete Path restores a path and everything under it; a rename over a path soft-deletes what it replaced; overwrites are not kept; it survives `--persist` |
| Container Apps revisions | `restart` replaces every replica, `deactivate` removes them and leaves no active revision (404 at the address, nothing scales or restarts it), `activate` starts it; a write activates it |
| TCP ingress | Listens on `exposedPort` (or `targetPort`) on loopback and copies each connection to a replica in turn, following the stored apps each scaling pass; HTTP to the fqdn is 400 `ContainerAppTCPIngress` |
| Scale rules | `tcp` (open connections), `cpu` and `memory` (KEDA Utilization against the template's request, 0.5 cores and 1Gi by default, or AverageValue; read by a new `docker.Client.Stats`), `azure-blob` against Nimbus's own storage |
| Key Vault access policies | A vault with `enableRbacAuthorization` false is judged by its access policies alone under `--enforce-iam`: oid in the vault's tenant, `applicationId` as a compound identity, permissions in azure-mgmt-keyvault's vocabulary with get and list apart, `all` and `manageissuers` |
| Token audience | ARM refuses a token for another resource, 401 `InvalidAuthenticationTokenAudience`; Key Vault answers one with its challenge. No `aud` is accepted |
| Event Grid namespaces | The whole `Microsoft.EventGrid/namespaces` tree is refused by name, 400 `NamespaceNotSupported`, ahead of the parent check; nothing is stored |

The code: `internal/azure/storage/lifecycle.go`, `premiumtypes.go`, `sasoverride.go`, `softdelete.go`, `table.go`; `internal/azure/storage_lifecycle.go`, `containerapp_revisions.go`, `containerapp_tcp.go`, `containerapp_resource_scale.go`, `tokenaudience.go`, `authz_data.go`, `keyvault/policyperms.go`, `eventgrid.go`; `internal/engines/docker/docker.go` (`Stats`).

## Still refused by name, or not built

- Lifecycle: `daysAfterLastTierChangeGreaterThan` and `enableAutoTierToHotFromCool`.
- Blob rule: `globPattern`. Every other KEDA type names a service Nimbus does not have and is said so in the app's system log.
- Nimbus keeps one revision per app, so multiple-revision mode is not modelled.
- Split out as jobs of their own: the change feed, point-in-time restore, the condition languages on Azure assignments and GCP bindings, Event Grid namespaces with MQTT and pull delivery.

## Choices no page settles

These are Nimbus's own:

- 409 `InvalidBlobType` as the premium refusal's status; a copy-with-snapshots premium rule no current page states was not built.
- The access-policy permission for each request (Microsoft tabulates no request-to-permission map), certificate contacts left open as under RBAC.
- ARM's allowed audiences: the registered cloud's own Resource Manager and Azure's two spellings. The refusal message follows what ARM is widely reported to send.
- A tcp rule's count is open connections over `concurrentConnections`.
- What a container requested when the template says nothing: 0.5 cores, 1Gi.
- The namespace refusal's status, code and wording; the TCP-HTTP refusal's too.

## Findings, not built

- **`az keyvault create --enable-rbac-authorization false` fails**: az asks Microsoft Graph (`/graph/v1.0/servicePrincipals`) for the caller's object id to write a default policy, and Nimbus serves no Graph. Make such a vault with `az rest` or Terraform. In ROADMAP's Shipped entry, not in the counts.
- `BlobClient.from_blob_url` with an az-minted URL answered 403 where curl with the same token and `BlobClient(url, container, blob, credential=sas)` answered 200. A client-side path difference; not investigated. (Traced on 2026-12-23: the SDK sends the container twice. See `docs/TROUBLESHOOTING.md`.)

## How it was proven

- **Teeth.** 101 faults were injected on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`) with `-count=1`, each confirmed in the file before its run. Those that broke no test, or did not build, led to sharper tests or corrected injections, and all 101 are caught now. Three that broke no test showed real gaps in the tests: a restart that did not replace containers, an inactive revision whose readiness path was untested, a TCP check that read instead of dialling.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...` split across packages, `go test -race` on `internal/azure`, `internal/azure/storage`, `internal/azure/keyvault` and `internal/engines/docker`, and 123 UI tests all pass. `TestARealContainersStatsAreRead` ran against the real daemon.
- **Live, az 2.90.0:** management-policy create, show and delete, with 0-day rules deleting and cooling the right blobs; premium refusals; SAS overrides on blob and file; HNS undelete; revision deactivate (0 containers, 404), activate (2, 200), restart (both container ids replaced); a TCP app answering 200 over its exposed port and its fqdn refusing HTTP by name; a 50% cpu rule going 1 to 3 replicas within 20 s of a burned core; an azure-blob rule starting 3 replicas for 3 blobs; `az keyvault set-policy`; `az group list` under enforcement; an az vault token refused at ARM and an ARM token challenged at the vault; `az eventgrid namespace create` refused.
- **Live, SDKs:** azure-storage-blob 12.31.1 (premium, overrides), azure-data-tables (table and ACL), azure-storage-file-datalake (HNS delete, list deleted, restart, undelete), azure-keyvault-secrets 4.12.0 under `--enforce-iam` (a get/list policy read and was refused set; a Secrets Officer role on the policy vault was refused).
- **Live, azurerm 4.81.0:** lifecycle policy and table, an HNS account with `delete_retention_policy`, and the Key Vault example: each applied, planned clean and destroyed.
- **Live, `--persist` restart:** a lifecycle tier and deleted HNS paths were still there.
- **Controls unchanged:** `test/storage-sdk/check.py` passes; a copy of `examples/terraform/azure-storage` applies, plans clean and destroys; blob put, get, snapshot, lease (delete refused `LeaseIdMissing`) and delete work.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 71 | 68 |
| Deferred work | 32, in 14 areas | 29, in 13 areas |
| Known limits | 36 | 36 |
| Findings | 3 | 3 |
| Shipped | 154 | 162 |

Container Apps is closed; Policy evaluation went from 4 items to 2; Blob storage keeps one item, now the change feed and point-in-time restore.

## What remains

Nothing that was started is half done. The split-out jobs above are recorded in ROADMAP's Intake.

## Disk

**12 Gi** free at the start and **9.3 Gi** at the end. The containers this job started were removed with their server; none is left, and `docker volume prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, not pruned. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`e9bce5c`**, run `50732327538`: success, 30 of 30 jobs, every one with 7 to 18 steps; none was cancelled or ran zero steps.
- **This handoff's commit**: its run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
