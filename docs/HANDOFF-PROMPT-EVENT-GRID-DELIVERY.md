# Handoff — Event Grid delivery of Key Vault events

Written 2026-12-18 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `1533916`, local `main` was level with `origin/main` after
a fetch, and the tree was clean. This session added `69aac4a` (certificate
DELETE reply), `c6ff2a6` (Key Vault events), `72c2dd6` (Event Grid
delivery) and `723394b` (docs), plus this handoff's own commit, whose hash
is in the final report rather than guessed here.

## What the job was

The last of Bryan's chosen Azure set: a key rotation policy's `Notify` and
a certificate policy's `EmailContacts` stored, round-tripped and never
fired, and Nimbus stored Event Grid topics and delivered nothing. The job
was to measure what Microsoft defines and what clients send, build the
smallest honest delivery, split out anything bigger, and fix the
certificate DELETE reply that carried `recoveryId: null`. Explicitly out of
scope: `newETag`, a Postgres engine, any other Intake residual, WAF, Fraud.

## What was measured before anything was edited

- **Nimbus before:** az 2.90.0 created a Key Vault system topic and a
  vault-scoped event subscription to a storage queue (201 each), and a
  system-topic subscription to `https://example.invalid/hook` was accepted
  too. azurerm 4.x applied a system topic, a system-topic subscription and
  a vault-scoped subscription. All were stored as plain ARM resources;
  nothing delivered anything.
- **A permanent Terraform diff existed already:** the plan after that
  apply wanted to remove a `subject_filter` block from both subscriptions.
  azurerm's `FlattenEventSubscriptionSubjectFilter`
  (`internal/services/eventgrid/helpers/event_subscription_funcs.go`, read
  2026-12-17 through the GitHub API) hides the block only when
  `subjectBeginsWith` and `subjectEndsWith` both come back as empty
  strings; Nimbus omitted them.
- **A custom topic's endpoint is unreachable:**
  `https://egt1.eastus-1.eventgrid.nimbus.localhost/api/events` carries no
  port, curl on port 4701 reports "subjectAltName does not match host
  name", and there is no handler.
- **Microsoft's Key Vault events** (`event-grid/event-schema-key-vault.md`
  from MicrosoftDocs/azure-docs, read 2026-12-17): ten types — New Version
  Created, Near Expiry and Expired for keys, secrets and certificates, and
  Vault Access Policy Changed. Secret and certificate Near Expiry are fixed
  at 30 days before expiry; a key's comes from its rotation policy. Data
  fields `Id`, `VaultName`, `ObjectType`, `ObjectName`, `Version`, `NBF`,
  `EXP` (the table calls NBF/EXP numbers; the page's own example quotes
  them).
- **EmailContacts is email, not Event Grid.** learn.microsoft.com's
  renew-certificate page (read 2026-12-17) says certificate contacts
  "contain contact information to send notifications triggered by
  certificate lifetime events". The brief's premise that it raises an
  Event Grid event was wrong; this was raised before editing and accepted.
- **Offline destinations:** a storage queue works (Nimbus has queues and a
  queue-triggered function was already proven). An Azure Function
  destination needs the Functions host's system key, which Nimbus does not
  model. A webhook needs the validation handshake and any URL off the
  machine is the network. Service Bus, Event Hubs, Hybrid Connections are
  not served.
- **Queue message encoding is not on any page read**
  (`handler-storage-queues.md` shows only the subscription shape).
- **Family swept and split out:** storage blob events (4 core types),
  resource-group and subscription events, custom-topic publishing — each
  medium, recorded in ROADMAP Intake → Event Grid.

## What was built (approved by Bryan before editing)

1. **`internal/azure/keyvault/events.go`** — the package reports events to
   a sink (`Store.SetEventSink`). `NewVersionCreated` on a key's create,
   import, on-demand and swept rotation, a secret's set, a certificate's
   create and renewal; not on restore or recover; a certificate reports
   itself and not its key and secret (Nimbus's choice). `SweepExpiry(now)`
   reports `NearExpiry` (30 days before a secret's or certificate's expiry;
   a key's at its rotation policy's Notify trigger, none without one) and
   `Expired`, for the current version only, once per version, with the
   fired set persisted in the vault file (`notified`) so a `--persist`
   restart does not repeat one. A key or secret backing a certificate
   reports nothing of its own.
2. **`internal/azure/eventgrid_delivery.go`** — a subscription scoped to a
   vault, or under a `Microsoft.KeyVault.vaults` system topic whose source
   is the vault, delivers to the storage queue it names; filtered by
   `includedEventTypes`, `subjectBeginsWith`/`subjectEndsWith`,
   `isSubjectCaseSensitive` and `expirationTimeUtc`; `EventGridSchema` or
   `CloudEventSchemaV1_0`; one JSON object per message, base64 (Nimbus's
   reading, stated as unsourced). Refused at create by name: any
   destination but StorageQueue, any source but a vault, `advancedFilters`,
   dead-lettering, `deliveryWithResourceIdentity`, `CustomInputSchema`. A
   missing queue drops the event and publishes it to the activity feed.
   Empty subject fields are filled when a filter is sent. Access-policy
   writes and vault updates that change access or the RBAC model raise
   `VaultAccessPolicyChanged`. `SweepExpiry` runs in `rotateKeys` beside
   the rotation and renewal sweeps.
3. **Certificate DELETE** answers with the bundle plus `recoveryId`,
   `deletedDate` and `scheduledPurgeDate`.

## How it was proven

- **Tests first:** `events_test.go` (keyvault) and
  `eventgrid_delivery_test.go` (azure) and a certificate-delete test, all
  failing before the code. The wiring test now also requires
  `SweepExpiry(now)` in `rotateKeys`.
- **Teeth:** 29 injections on a small tree copy (`internal`, `cmd`,
  `go.mod`, `docs`, `README.md`), each verified in effect by the old text
  being absent before running `go test -vet=off -count=1`. 28 bit on the
  first run; the managed-key skip had no teeth because a certificate's key
  carries no expiry as created, so the test now PATCHes an expiry onto the
  certificate's key and secret, after which that injection and a matching
  one for the managed secret both bite: 29 of 29 plus 1.
- **Whole suite:** `gofmt -l .` empty, `go vet ./...` clean,
  `go test -count=1 ./...` green, `go test -race -count=1
  ./internal/azure/...` green, `node --test` 123 pass.
- **Live, on a fresh Nimbus (default ports, scratch `--home` with the
  trusted CA):** a scratch copy of `examples/terraform/azure-functions`
  plus a vault, the `nimbus-jobs` queue, a system topic with a
  subscription for `SecretNearExpiry`/`SecretNewVersionCreated`, and a
  vault-scoped subscription with `subject_begins_with = "never-"`. azurerm
  applied 9 resources; `terraform plan -detailed-exitcode` returned 0.
  `az keyvault secret set ... --expires <5 days out>` put
  `SecretNewVersionCreated` and `SecretNearExpiry` on the queue and the
  function app's container logged `NIMBUS-QUEUE-FIRED body={...}` for both
  and `Executed 'Functions.queueproc' (Succeeded ...)` twice — Microsoft's
  secret-rotation pattern with a queue between event and function. The
  `never-` subscription delivered nothing. az created a vault-scoped
  subscription that delivered `KeyNewVersionCreated k1` (and not a secret
  set beside it), and was refused a webhook and an advanced filter with
  the messages named. `az keyvault certificate delete` returned
  `recoveryId .../deletedcertificates/c1` and a purge date.
- **Controls unchanged:** secrets set/show/list/set-attributes/delete/
  recover, keys create/show/delete/recover, certificate recover, issuer
  create/list; blob container create, upload, download (`hi`), snapshot,
  lease acquire, delete refused `LeaseIdMissing`, lease release, delete
  with snapshots, exists False.
- Terraform destroy removed all 9; no Nimbus containers or images were
  left; `docker volume prune -f` ran.

## Docs

`go test ./internal/core/` green before the docs commit.
`docs/SHORTCOMINGS.md`: **73** = 23 deferred + **46** Known limits + 4
findings. The Key Vault deferred row was replaced by an Event Grid row
(deferred stays 23; "Eight still defer work; seven are closed", Intake now
sixteen sub-bullets); EmailContacts is Known limit 45 (blocker *ground
rule*, reopens never) and the old 45 is 46; the secret-rotation limit now
notes that `SecretNearExpiry` reaches a queue. A stale "nine areas above"
was corrected to eight. These counts were updated by hand; the tests check
the total against the breakdown, the Known-limits count against ROADMAP
and the findings list. `docs/ROADMAP.md`: Shipped 131 → 132 and Known
limits 45 → 46 in the head (both caught by `TestTheRoadmapHeadCountsWhatLaterHolds`),
a Shipped entry, Intake Key Vault "nothing outstanding", a new Intake Event
Grid entry with the split-out measurements. `docs/CHANGELOG.md` under
Unreleased. `CLAUDE.md` gained one fact (the subject-filter empty strings,
EmailContacts being email, the queue encoding being Nimbus's reading).

## CI

Run `50302678010` on `headSha` `723394b106894cf7c006cf15653a3adb3546b36a`
(the docs commit, carrying the three code commits beneath it):
**conclusion `success`, 30 of 30 jobs `success`** — read with
`gh api repos/Asere231/nimbus/actions/runs/50302678010/jobs`, filtering for
any conclusion other than success, which returned none. The run on this
handoff's own commit is reported in the final message, not here.

## Disk

`df -h /System/Volumes/Data`: **13 GiB free at the start**, 12 GiB at the
end. No cleanup was needed beyond `docker volume prune -f`. Trash was not
touched. The az configs this session used were its own
(`AZURE_CONFIG_DIR` in the scratchpad), so Bryan's `~/.azure` is untouched.

## What remains

Recorded in ROADMAP Intake → Event Grid, each a job of its own: storage
blob events, resource-group and subscription events, custom-topic
publishing (port, SAN, `aeg-sas-key`, handler), an Azure Function
destination (host system key), a webhook destination (validation
handshake, local only), dead-lettering, advanced filters, retries.
`EmailContacts` is a Known limit. Unmeasured and stated as Nimbus's
choices: whether Azure also reports the key and secret a certificate
makes, the queue message encoding, and Near Expiry for an object first
seen inside its window (it fires at the next sweep).

## Instruction for the next session

Verify before trusting: `git status`, `git log --oneline -6`, run the
suite. This handoff is a claim, not proof. Write only what was measured;
never claim a step passed that was not run. Read CI on the pushed commit's
`headSha`, including a docs-only one; known non-failures are in ROADMAP's
`## Reading CI`.
