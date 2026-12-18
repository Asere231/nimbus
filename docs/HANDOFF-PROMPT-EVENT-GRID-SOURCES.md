# Handoff — Event Grid sources: blob and resource events

Written 2026-12-18 on the Mac, assuming zero context. Repo at
`/Users/bryananeyrohernandez/nimbus`, branch `main`. Head at the start of
this session was `96a85b7` (the previous handoff), local `main` was level
with `origin/main` after a fetch, and the tree was clean. This session
added `0ace771` (the code) and `b54f93c` (docs), plus this handoff's own
commit, whose hash is in the final report rather than guessed here.

## What the job was

Nimbus's Event Grid delivery (built the job before, see
`docs/HANDOFF-PROMPT-EVENT-GRID-DELIVERY.md`) delivered Key Vault events to
a storage queue and refused every other source at create. This job fed the
same delivery from two more sources:

1. storage blob events, from a subscription scoped to a storage account or
   under its system topic, delivered to a storage queue and filtered as
   Key Vault subscriptions are;
2. resource-group and subscription events (`ResourceWriteSuccess` and its
   kin) when ARM resources change.

It was a narrow job. Function/webhook destinations, dead-lettering,
retries, custom-topic publishing, advanced filters, any other Intake
residual, WAF and Fraud were all out of scope and were not touched.

## What was measured before anything was edited

- **Microsoft's blob event page** (`event-schema-blob-storage.md`, fetched
  raw from MicrosoftDocs/azure-docs, read 2026-12-18) gives four core
  types:
  - `BlobCreated` fires on `PutBlob`, `PutBlockList` and `CopyBlob`, "when
    the Block Blob is completely committed".
  - `BlobDeleted` fires on `DeleteBlob`.
  - `BlobTierChanged` fires on Set Blob Tier "after the tier change
    completes".
  - `AsyncOperationInitiated` reports an archive-to-hot/cool rehydration,
    or a copy that does not complete immediately.

  The subject is `/blobServices/default/containers/{c}/blobs/{name}`, the
  topic is the account's ARM id, and `dataVersion` is `""` in every
  example. The `$logs` and `$blobchangefeed` containers raise nothing.
- **Microsoft's resource-group and subscription pages**
  (`event-schema-resource-groups.md`, `event-schema-subscriptions.md`,
  same day) give nine types: `Microsoft.Resources.Resource{Write,Delete,Action}{Success,Failure,Cancel}`.
  The pages say they are "created for PUT, PATCH, POST, and DELETE
  operations that are sent to management.azure.com. GET operations don't
  create events. Operations sent to the data plane ... don't create
  events."
  - The subject is the resource id.
  - The data carries `authorization`, `claims`, `correlationId`,
    `httpRequest` ("only included when updating an existing resource or
    deleting a resource"), `resourceProvider`, `resourceUri`,
    `operationName`, `status`, `subscriptionId` and `tenantId`.
  - `dataVersion` is `"2"`.
- **az 2.90.0 against Nimbus before the change** sent the subscription PUT
  to our hook for each source shape:
  - storage account: `{acct}/providers/Microsoft.EventGrid/eventSubscriptions/{n}`;
  - resource group: `{rg}/providers/...`;
  - subscription: `/subscriptions/{s}/providers/...`.

  Each was refused "Nimbus delivers Event Grid events from a Key Vault
  only". `az eventgrid system-topic create` of each of the three topic
  types answered 201.
- **The sweep of Nimbus's write paths:**
  - Blob writes reach the end of `putBlob`, `putPageBlob`,
    `putAppendBlob`, `putBlockList`, `copyBlob`, `deleteBaseBlob` (and the
    snapshot delete in `snapshot.go`) and `setBlobTier`.
  - ARM requests all pass `ServeHTTP` (`server.go`), which already knows
    the status (it feeds `ingestActivity` for diagnostic settings).
  - The one exception is a template deployment, whose inner PUTs call
    `handleARM` directly (`deployments.go`).
  - Internal churn writes the store with no client request: the
    data-plane container mirror (`mirrorDataPlaneContainer`), provisioning
    goroutines and parent/child mirrors.

## What was built (approved by Bryan before editing)

- **`internal/azure/storage/blobevents.go`**: `BlobEvent` and a new
  `Handler.OnBlobEvent` hook beside `OnChange`, called after the write is
  stored.
  - `BlobCreated` fires on Put Blob of any type, Put Block List and Copy
    Blob.
  - `BlobDeleted` fires only when the base blob goes. An
    `x-ms-delete-snapshots: only` delete keeps it and raises nothing.
  - `BlobTierChanged` fires only when the tier actually changes and the
    blob is a base blob. Re-tiering a snapshot raises nothing, because the
    subject has no place for a snapshot time; that is Nimbus's reading.
- **`internal/azure/eventgrid_sources.go`**:
  - `sourceTopicType` maps a source id to its system-topic type: vault,
    storage account, resource group, subscription.
  - `deliverBlobEvent` builds the blob event. The `sequencer` is 32 hex
    digits from a counter seeded by the clock, so it rises across a
    restart.
  - `resourceEvent` builds the resource event from the request and status,
    and delivers it to the resource's group and to its subscription, each
    as the topic.
  - `gridEventJSON` is the shared EventGridSchema / CloudEventSchemaV1_0
    builder; Key Vault now uses it too.
- **`eventgrid_delivery.go`** is generalized:
  - `subscriptionSource` accepts any of the four source kinds, scoped or
    under a system topic whose `topicType` names the source's kind.
  - `sourceSubscriptions` and `publish` replace the vault-only versions.
  - Other sources are still refused, with a message that names all four
    kinds.
- **`server.go`** calls `s.resourceEvent(r, rec.status)` after
  `ingestActivity`. **`deployments.go`** calls it after each inner
  `handleARM`.
- **Status rule:** a 4xx or 5xx is `Failure`, which is Nimbus's reading.
- **Never fires:** `Cancel`, and `AsyncOperationInitiated`.

## How it was proven

- **Tests**, in `internal/azure/eventgrid_sources_test.go`, with old
  refusal cases moved in `eventgrid_delivery_test.go`:
  - blob events through every operation, with the operations that should
    raise nothing beside them;
  - Put Blob's own event;
  - page and append blobs raise at create only;
  - snapshot-only deletes and include deletes;
  - a storage system topic hears only its own account;
  - re-tiering a snapshot raises nothing, with a base-blob control;
  - resource events for PUT, GET (none), POST `listKeys`, a failing PUT
    and DELETE;
  - resource-group versus subscription scope, filters, and that the data
    plane and the container mirror raise nothing;
  - both resource system topics;
  - a deployment's inner write;
  - other sources and mismatched topic types still refused;
  - the sequencer rises when the clock does not.
- **Teeth:** 20 injections on a small copy of the tree (internal, cmd,
  go.mod, docs, README.md), each with the old text confirmed absent and
  run with `-count=1`; every one bit.
  - Three first attempts proved nothing and were fixed:
    - one injection matched two sites;
    - one failed to build;
    - the sequencer guard showed no teeth, because the clock rises on its
      own.

    The sequencer now has a test that sets the counter ahead of the
    clock.
  - Two missing cases were added after injections exposed them: snapshot
    tier, and a topic type that does not match its source.
- **Checks:** `gofmt -l .` is clean, `go vet ./...` and `go test ./...`
  pass, and `go test -race` passes on `internal/azure` and
  `internal/azure/storage`.
- **Live with az 2.90.0** against a fresh `--home`, through an
  account-scoped subscription and an RG-scoped one:
  - Upload, copy, set-tier Cool and delete delivered exactly
    `BlobCreated PutBlob`, `BlobCreated CopyBlob`,
    `BlobTierChanged SetBlobTier Cool` and `BlobDeleted DeleteBlob`.
  - None of these delivered anything: a second set-tier to Cool, a
    metadata update, a snapshot, a lease acquire and release, a download,
    or a snapshot-only delete.
  - `az network vnet create` and `delete` delivered `ResourceWriteSuccess`
    and `ResourceDeleteSuccess`; the GETs between them delivered nothing.
  - The controls worked: snapshot, lease and download all behaved.
- **Two client quirks met along the way:**
  - `az storage queue` commands need a connection string; with
    `--account-name`/`--account-key` they fail inside az with "Unable to
    determine account name". This is already a CLAUDE.md fact.
  - zsh does not word-split `$A`, so the run went through a bash script.
- **Live with azurerm 4.81.0:**
  - It applied 8 resources: a resource group, a storage account, two
    queues, a container, a storage system topic, a system-topic
    subscription with `included_event_types` and `subject_filter`, and an
    RG-scoped `azurerm_eventgrid_event_subscription`.
  - The plan after had exit code 0, and the destroy removed all 8.
  - Through those subscriptions:
    - an az upload and delete in `docs` delivered `BlobCreated` and
      `BlobDeleted`;
    - the tier change was filtered out by type;
    - the upload in `other` was filtered out by subject;
    - the data-plane `container create` raised no ARM event;
    - an az vnet create delivered `ResourceWriteSuccess` with the
      resource group as topic.

    The apply's own writes after the RG subscription existed also
    delivered (the two subscription writes).
- **Cleanup:** no containers were started (Azure ARM and data plane
  only), the count was 0 at the end, `docker volume prune -f` was run, and
  the server process was stopped by pid.

## Docs

- **ROADMAP:** a new Shipped entry at the top, taking the head count from
  132 to 133 Shipped. It lists what it leaves out:
  - `AsyncOperationInitiated`;
  - the `Cancel` types;
  - 4xx/5xx as `Failure`;
  - settle-time reporting;
  - `httpRequest` and `claims` limits;
  - the omitted blob data fields;
  - Data Lake events.

  The Intake Event Grid sub-bullet now lists only custom-topic publishing,
  Function and webhook destinations, dead-lettering, advanced filters and
  retries. Known limits are unchanged at 46.
- **SHORTCOMINGS:** the Event Grid deferred row says what is delivered.
  The counts are unchanged: 23 deferred + 46 Known limits + 4 findings =
  73.
- **CHANGELOG:** an entry under Unreleased.
- **CLAUDE.md:** one fact, on where resource events are raised and why a
  deployment needs a second call.

## CI

Pushed `b54f93c` (code `0ace771` + docs). Run `50313886816` on that
`headSha` concluded `failure` only because `test (macos-latest)` was
cancelled with `steps=0` -- the known no-runner non-failure; the other 29
jobs passed. The handoff commit triggers its own run, read in the final
report.

## Disk

Free space on `/System/Volumes/Data` was 13Gi at the start and 12Gi at
the end. No deletions were needed. `docker volume prune -f` was run after
the live proof.

## What remains

Under ROADMAP Intake -> Event Grid, each a job of its own:
- custom-topic publishing (the endpoint has no port, no certificate SAN
  and no handler);
- Function destinations (these need the host's system key);
- webhook destinations (these need the validation handshake and must not
  leave the machine);
- dead-lettering, retries and advanced filters.

Nothing in this job is half done.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (Intake) and this file. Do not start
any of the items above unless Bryan picks one. Measure before building,
present a plan, and wait for approval.
