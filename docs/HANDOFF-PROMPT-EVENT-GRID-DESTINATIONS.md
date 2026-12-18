# Handoff — Event Grid destinations: webhooks, Azure Functions, retries and dead-lettering

Written 2026-12-18 on the Mac, assuming zero context.

- **Repo:** `/Users/bryananeyrohernandez/nimbus`, branch `main`.
- **Start of session:** head was `35e3536` (the previous handoff). After a fetch, local `main` was level with `origin/main`, and the tree was clean.
- **This session added:**
  - `156795e` — the code;
  - `8c9a6f3` — the docs;
  - this handoff's own commit, whose hash is in the final report rather than guessed here.

## What the job was

Nimbus's Event Grid delivered every source (Key Vault, storage blob events, resource-group and subscription events) to a storage queue only. Everything else was refused at create by name, including:

- webhook and Azure Function destinations;
- a dead-letter destination.

A failed delivery was dropped, with a note in the activity feed.

The job was three destinations-side pieces:

1. an Azure Function destination, which needs the Functions host's system key;
2. a webhook destination, which needs the validation handshake and must not reach off the machine;
3. retries and dead-lettering together.

It was a narrow job. Custom-topic publishing, advanced filters, any other Intake residual, WAF and Fraud were out of scope and were not touched.

## What was measured before anything was edited

### Microsoft's pages

Fetched raw from MicrosoftDocs/azure-docs and read 2026-12-18: `event-handlers.md` and its include, `handler-functions.md`, `handler-webhooks.md`, `delivery-and-retry.md`, `manage-event-delivery.md`, `end-point-validation-event-grid-events-schema.md`, `end-point-validation-cloud-events-schema.md`, `receive-events.md` and `security-authentication.md`.

- **Handlers Microsoft lists:** Webhooks, Azure Functions, Event Hubs, Service Bus queues and topics, Relay hybrid connections, Storage queues, Azure Monitor alerts (Key Vault source only) and Event Grid namespace topics.
- "Event Grid only supports HTTPS webhook endpoints", and self-signed certificates are not accepted for validation.
- **Retry schedule:** 10 seconds, 30 seconds, 1 minute, 5 minutes, 10 minutes, 30 minutes, 1 hour, 3 hours, 6 hours, then every 12 hours up to 24 hours.
- **Retry policy:** `maxDeliveryAttempts` 1 to 30 (default 30) and `eventTimeToLiveInMinutes` 1 to 1440 (default 1440). The first to expire decides, and the TTL is "checked only at the next scheduled delivery attempt".
- **No retry on:** 400, 413 and 403 for Azure resources; those plus 401 for webhooks.
- **Dead-letter timing:** there is a five-minute delay before the dead-letter write.
- **Dead-letter blob path:** `{container}/{SUBSCRIPTION NAME UPPER-CASED}/{yyyy}/{M}/{d}/{H}/{guid}.json`, not zero-padded.
- **Dead-letter blob content:** a JSON array of events with `deadLetterReason`, `deliveryAttempts`, `lastDeliveryOutcome`, `publishTime` and `lastDeliveryAttemptTime` added. These are lower-case in the CloudEvents example.
- **Dead-letter reasons:** `MaxDeliveryAttemptsExceeded` is the only one Microsoft names.
- **`lastDeliveryOutcome` values:** NotFound, Disabled, Full, Unauthorized, BadRequest, TimedOut, Probation, Canceled, Aborted, SocketError, ResolutionError, Delivering, SessionQueueNotSupported, Forbidden and InvalidAzureFunctionDestination. The probation table also names Busy.
- **Validation handshake:**
  - EventGridSchema: POST with `aeg-event-type: SubscriptionValidation`, wanting 200 (202 is not valid) with `validationResponse`.
  - CloudEvents: OPTIONS with `WebHook-Request-Origin`, wanting `WebHook-Allowed-Origin` back.
- `aeg-event-type` is the only delivery header those pages name.

### az 2.90.0 against Nimbus before the change (`--debug`)

- **Request shapes az sends:**
  - webhook: `{"endpointType":"WebHook","properties":{"endpointUrl":...}}`;
  - function: `{"endpointType":"AzureFunction","properties":{"resourceId":".../sites/{app}/functions/{fn}"}}`;
  - dead-letter: `{"endpointType":"StorageBlob","properties":{"resourceId":...,"blobContainerName":...}}`.
- Every create carries `retryPolicy {"maxDeliveryAttempts":30,"eventTimeToLiveInMinutes":1440}`.
- ServiceBusQueue, ServiceBusTopic, EventHub and HybridConnection were refused by name. Nimbus serves none of those services, so they stay refused.

### azurerm source

azurerm's `event_subscription_funcs.go` reads a webhook URL back through `getFullUrl` (`EventSubscriptionFullURL.EndpointURL`), and its `endpointBaseUrl` from the GET.

### The Functions host

Measured against `mcr.microsoft.com/azure-functions/python:4-python3.11`, emulated on this Mac, with a Python `eventGridTrigger` function:

- **Where the keys live:** the host writes its keys to `azure-webjobs-secrets/{hostId}/host.json` in its AzureWebJobsStorage account, which is Nimbus's storage. They are unencrypted JSON: masterKey, functionKeys and systemKeys.
- **Host id:** without a host id set, the id came from the container's hostname.
- **When the keys appear:** the keys are written only when a request presents a key. Measured on a fresh host:
  - GET and POST `/admin/host/status` with no key answered 401 and 404 and wrote nothing;
  - POST `/runtime/webhooks/eventgrid?functionName=egfn&code=x` answered 401 and the secrets container appeared.
- **The `eventgrid_extension` key:**
  - It is absent at first: GET `/admin/host/systemkeys/eventgrid_extension` answered 404.
  - POST to the same path with the master key in `x-functions-key` answered 201 with `{name, value, links}` and wrote the key into host.json.
  - A PUT with no Content-Type answered 415.
- **The delivery endpoint, POST `/runtime/webhooks/eventgrid?functionName=egfn&code={key}` with `aeg-event-type: Notification`:**
  - with the right key: 202, and the function ran;
  - unknown function: 404 ("cannot find function");
  - no `aeg-event-type`: 400;
  - wrong key: 401;
  - a validation event: 200 with `validationResponse`;
  - a CloudEvent array: accepted (the 500 seen was the test handler's own AttributeError).

## What was built (approved by Bryan before editing)

### `internal/azure/eventgrid_webhook.go`

- **Allowed targets:** a webhook must be `https://` on a `*.nimbus.localhost` hostname at Nimbus's own port. Anything else is refused at create, naming the rule.
- **Handshake:** synchronous at create, and whenever the URL is sent again:
  - EventGridSchema: POST validation event, then require 200 and the echoed code;
  - CloudEvents: OPTIONS, then require 200 and `WebHook-Allowed-Origin`.

  A failure is 400 "Webhook validation handshake failed for ...", in Nimbus's wording.
- **URL storage:** the full URL is kept in `core.Resource.Secrets`. A read shows `endpointBaseUrl` (no query), and POST `.../getFullUrl` answers `endpointUrl`.
- **Delivery:**
  - EventGridSchema: an array, `application/json`.
  - CloudEvents: one event, `application/cloudevents+json`.
  - Both carry `aeg-event-type: Notification`.
- **Transport:** requests go to Nimbus's own handler in process (`localCall`), with a 30-second timeout. Tests replace it through `Server.egLocal`.

### `internal/azure/eventgrid_function.go`

- **At create:** the site must exist and be a function app.
- **Delivery:**
  1. Read the master key from the host's secrets blob.
  2. If the blob is not there yet, nudge the host with the measured key-presenting request.
  3. Create `eventgrid_extension` through the admin API when it is missing.
  4. POST to `/runtime/webhooks/eventgrid`.

  A 404 is `InvalidAzureFunctionDestination`, which is retried.
- **ARM listkeys:** `POST .../sites/{app}/host/default/listkeys` is answered from the same blob.
- **Host id:** `functionapp.go` sets `AzureFunctionsWebHost__hostid` to the site name (lower case, at most 32 characters, no trailing dash). The host logs "Host id explicitly set in configuration" and starts with `HostId=fn3-nimbus`.

### `internal/azure/eventgrid_retry.go`

- **Schedule:** the retry queue runs on Microsoft's schedule at real times. A worker started in `Server.Start` runs every second, and is also kicked when an event is queued.
- **Limits:** `maxDeliveryAttempts`, the TTL (checked at the next attempt) and the no-retry statuses are honoured.
- **Dead-letter:** a dead-letter blob is written at once, in Microsoft's path and shape. With no dead-letter destination the event is dropped and the activity feed says so.
- **Persistence:** under `--persist` the queue is persisted to `eventgrid-retries.json` in the data directory. An event stays in the queue, and on disk, while its attempt is in flight, so a kill mid-attempt does not lose it.
- **First attempts:**
  - a queue destination gets its first attempt synchronously, as before;
  - a webhook or function gets its first attempt from the worker, so a slow endpoint never holds up the write that raised the event.

### `internal/azure/eventgrid_delivery.go`

- **Create-time checks:**
  - validates the retry policy against Microsoft's ranges;
  - a dead-letter destination must be StorageBlob with a container;
  - accepts the three destinations;
  - still refuses Service Bus, Event Hubs, Hybrid Connection, Monitor alert and namespace-topic destinations, and `deliveryWithResourceIdentity` / `deadLetterWithResourceIdentity`.
- **Update shape:** it lifts an update's top-level fields into `properties`.
- **Status:** it answers 201 on update.
- **Expiry:** it drops an empty `expirationTimeUtc`.

### Two existing gaps found by the live run, fixed

- **`az eventgrid event-subscription update`:** az sends `EventSubscriptionUpdateParameters` with `destination`, `filter` and `retryPolicy` at the top level. Its SDK accepts only 201 from both `_create_or_update_initial` and `_update_initial`, for both subscription types. The result was that updates changed nothing and failed with "invalid status 'OK'".
- **azurerm's empty `expirationTimeUtc`:** azurerm sends `"expirationTimeUtc": ""`. Echoed back, it broke every `az ... show` with "Invalid datetime string".

### Stated divergences

- Microsoft's five-minute dead-letter delay is skipped.
- `TimeToLiveExceeded` and `NonRetriableError` are Nimbus's wording.
- There is no asynchronous `validationUrl` handshake.
- Events go one per request, whatever `maxEventsPerBatch` says.
- There is no probation.
- A dead-letter blob raises no blob event.
- Only `aeg-event-type` is sent among the `aeg-*` headers.
- Microsoft Entra-protected webhooks are not supported.

## How it was proven

### Tests

The tests are in `internal/azure/eventgrid_destinations_test.go`, plus updated cases in `eventgrid_delivery_test.go`:

- retry schedule;
- a missing queue retried then delivered;
- max attempts dead-letters, with the blob path and fields;
- TTL at the next attempt;
- CloudEvents dead-letter in lower case;
- drop without a dead-letter destination;
- retry queue read back from disk;
- the queue's path in the data directory;
- the worker delivering on its own within 700 ms, well inside its one-second tick;
- in-flight events staying on disk;
- retry policy and dead-letter validation;
- webhook off-machine refusals;
- handshake success, URL hidden, `getFullUrl`, URL kept on update;
- handshake failures (wrong code, 404, 202);
- CloudEvents OPTIONS handshake;
- the handshake reaching Nimbus itself (a blob hostname answers 4xx);
- webhook delivery, retried on 500 and dead-lettered on 400;
- CloudEvents one event per request;
- function destination must be a function app;
- function delivery with key creation;
- an existing system key used;
- nudge of a host with no secrets yet;
- unknown function retried as `InvalidAzureFunctionDestination`;
- listkeys;
- stable host id;
- the no-retry outcome table;
- empty expiry not stored;
- updates answer 201;
- top-level update fields applied.

### Teeth

42 injections were run on a small copy of the tree (internal, cmd, go.mod, docs, README.md). Each had the old text confirmed absent and was run with `-count=1`, and every one bit in the end.

- **Weak tests found and fixed along the way:**
  - The worker's kick showed no teeth with a five-second deadline, because the tick also delivers; it now uses a 700 ms deadline.
  - The dead-letter-type case matched another message.
  - The suffix rule needed a URL at Nimbus's own port.
  - The unknown-function test passed before its first attempt had been made; it now asserts the attempt.
- **Redundant code removed:** the keep-URL-on-update code was redundant, because `core.Store.Put` already keeps secrets a write says nothing about. It was deleted rather than defended.
- **Build failures:** one injection built-failed and was rewritten.

### Checks

`gofmt -l .` is clean, `go vet ./...` and `go test ./...` pass, and `go test -race` passes on `internal/azure` and `internal/azure/storage`.

### Live, with a `--persist` server

The server ran from a fresh `--home`, with azurerm 4.81.0 and az 2.90.0.

- **Terraform apply:** azurerm applied 10 resources:
  - a function app with an `eventGridTrigger` function `egfn` and an anonymous HTTP trigger `hook` that answers the handshake;
  - containers;
  - a storage system topic;
  - three system-topic subscriptions: `azure_function_endpoint`, `webhook_endpoint`, and a missing queue with `retry_policy { max_delivery_attempts = 1 }` plus `storage_blob_dead_letter_destination`.

  The webhook handshake ran during the apply, and the plan after was clean.
- **Delivery from Terraform's subscriptions:** a blob upload fired the webhook (`NIMBUS-WEBHOOK-FIRED`) and wrote `NOWHERE-SUB/2026/12/18/16/{guid}.json` (MaxDeliveryAttemptsExceeded, 1, NotFound).
- **The nudge fix:** the first function delivery failed because the first nudge (GET `/admin/host/status`) never made the host write its keys. That is what led to the key-presenting measurement above. After the fix and a restart, the held function events were delivered (`NIMBUS-EG-FIRED`).
- **listkeys** answered the master key, `default` and `eventgrid_extension`.
- **az create and refusals:**
  - az created a webhook and a function subscription;
  - az was refused `https://example.com/hook`;
  - az was refused an HTTP trigger that does not answer the handshake ("the validation POST answered 500").
- **az update and delivery:** az updated all three subscriptions (201), and `getFullUrl` still answered the URL. A later upload then fired both function subscriptions and both webhooks, and wrote `AZDL/...`.
- **Expiry fix:** after `-replace` of the Terraform subscriptions, `az ... show` worked and the plan stayed clean.
- **Retry persistence:** an event for a missing queue was held as attempt 3 across a `--persist` restart, and again across two more. Once the queue existed it was delivered on its scheduled retry.
- **Controls:** blob put/get/delete, a snapshot, and a lease acquire/release all behaved.
- **Cleanup:** destroy removed all 10. Containers were removed with `-v` and the count was 0. `docker volume prune -f` was run, and the server was stopped by pid.

## Docs

- **ROADMAP:**
  - a Shipped entry at the top (head 133 → 134), saying what it leaves out;
  - a Known limit (46 → 47): a webhook off this machine is refused;
  - the Intake Event Grid sub-bullet now holds only custom-topic publishing and advanced filters, and notes the refused destination types.
- **SHORTCOMINGS:** 23 deferred + 47 Known limits + 4 findings = 74, with item 47 added. The Event Grid deferred row names what is still refused.
- **CHANGELOG:** an entry under Unreleased.
- **CLAUDE.md:** two facts: where the Functions host keeps its keys and when it writes them, and az's unwrapped, 201-only update.

## CI

Pushed `8c9a6f3` (code `156795e` + docs). Run `50340482228` on `headSha` `8c9a6f31739211f2ae8bb98421b11bc3c47875ee` concluded `failure` only because `test (macos-latest)` was cancelled with `steps=0`, the known runner-queue cancel that is not a failure; the other 29 jobs passed. The handoff commit triggers its own run, reported in the final message.

## Disk

Free space on `/System/Volumes/Data` was 12Gi at the start and 12Gi at the end; it dipped to 11Gi during the function-app measurement. No deletions were needed beyond `docker volume prune -f`.

## What remains

Under ROADMAP Intake → Event Grid, each a job of its own:

- **Custom-topic publishing.** A topic's endpoint has no port, no certificate SAN and no handler.
- **Advanced filters.**

The other destination types (Service Bus, Event Hubs, Hybrid Connection, Monitor alerts, namespace topics) stay refused, because Nimbus serves none of those services. Nothing in this job is half done.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (Intake) and this file. Do not start any of the items above unless Bryan picks one. Measure before building, present a plan, and wait for approval.
