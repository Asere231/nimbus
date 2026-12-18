# Handoff — Event Grid custom topics and advanced filters

Written 2026-12-18 on the Mac, assuming zero context.

- **Repo:** `/Users/bryananeyrohernandez/nimbus`, branch `main`.
- **Start of session:** head was `ada43d6` (the Event Grid destinations handoff). After a fetch, local `main` was level with `origin/main`, and the tree was clean.
- **This session added:**
  - `d399b24` — the code;
  - `2acd31e` — the docs;
  - this handoff's own commit, whose hash is in the final report rather than guessed here.

## What the job was

This was the last of Event Grid's deferred row, which held two items:

1. **Custom-topic publishing.** A custom topic's endpoint was `https://{topic}.{region}-1.eventgrid.nimbus.localhost/api/events`, with no port, no certificate name and no handler, so nothing could publish to it.
2. **Advanced filters.** These were refused by name at create.

The job also included measuring the rest of the family: domains, partner topics and namespaces. Anything bigger than small was to be recorded and split out. It was a narrow job: no other Intake residual, no WAF and no Fraud decision were touched.

## What was measured before anything was edited

### Microsoft's pages

Fetched raw from MicrosoftDocs/azure-docs and read 2026-12-18: `post-to-custom-topic.md`, `authenticate-with-access-keys-shared-access-signatures.md`, `event-filtering.md` and its include `includes/event-filtering.md`, `event-schema.md`, `cloud-event-schema.md`, `event-schema-compatibility.md`, `input-mappings.md`, `custom-topics.md`, `event-domains.md`, `partner-events-overview.md` and `concepts.md`.

**Publishing:**
- POST to `{endpoint}?api-version=2018-01-01`.
- Key in the `aeg-sas-key` header or query parameter.
- Answers: 200 success, 400 incorrect format, 401 invalid key, 404 incorrect endpoint, 413 past the size limits. The limits are 1 MB per array, 1 MB per event, and 5,000 events.
- The error body is `{"error":{"code","message","details"}}`, with codes shown only as the placeholder "<HTTP status code>".

**Event Grid schema** (event-schema.md's table):
- Required: id, subject, eventType, eventTime and data.
- `topic`, if sent, must match the topic's ARM id exactly.
- `metadataVersion`, if sent, must be "1".
- `dataVersion` is stamped empty when absent.
- Events are sent "in an array".

**SAS tokens:**
- Format: `r={resource}&e={expiry}&s={signature}`.
- Sent in `aeg-sas-token` or `Authorization: SharedAccessSignature`.
- "A SAS token is valid for all resources prefixed with the resource URI".
- The page's prose says the signature is SHA-256 over the resource and expiry separated by CRLF, but its own C# and Python samples HMAC the key over `r=...&e=...`.

**`disableLocalAuth`:** when true, only Microsoft Entra tokens authenticate.

**Schema compatibility** (event-schema-compatibility.md):

| Input | Can be delivered as |
| --- | --- |
| Event Grid | Event Grid, CloudEvents |
| CloudEvents | CloudEvents only |
| Custom | Event Grid, CloudEvents, CustomInputSchema (the event as sent) |

**Custom-schema mapping** (input-mappings.md): mapped fields and default values. The example output has a generated id and time, `data` holding the whole original event, and `topic` stamped.

**Advanced filters:**
- Eighteen operators. Single-value operators use `value`; the rest use `values`; ranges are `[[lo,hi]]`.
- String comparisons ignore case.
- A key value of a mismatched type is ignored.
- Array keys are examined only when `enableAdvancedFilteringOnArrays` is true.
- A missing key is not matched, except for NumberNotIn and StringNotIn, which it matches.
- Values within one filter are ORed; separate filters are ANDed.
- Limits: 25 filters, 25 values, 512 characters per string value.
- Keys: `ID`/`Topic`/`Subject`/`EventType`/`DataVersion` for the Event Grid schema; `id`/`source`/`type`/`dataschema`/extensions for CloudEvents; `data.*` for both.

### az 2.90.0, with `--debug`

- **Topic create bodies:**
  - Event Grid: `{"location","sku":{"name":"Basic"},"identity":{"type":"None"},"kind":"Azure","properties":{"inputSchema":"EventGridSchema","disableLocalAuth":false}}`.
  - CloudEvents: the same, with `CloudEventSchemaV1_0`.
  - Custom: `CustomEventSchema` with `inputSchemaMapping {"inputSchemaMappingType":"Json","properties":{"id":{},"topic":{"sourceField":...},"eventTime":{},"eventType":{"sourceField":...},"subject":{"defaultValue":...},"dataVersion":{"defaultValue":...}}}`.
- **Key regenerate was broken:** `az eventgrid topic key regenerate` answered `key1: null, key2: null`.
- **Advanced filters from az:** `--advanced-filter` sent `{"operatorType":"StringIn","key":"data.make","values":[...]}`, `NumberInRange` with `[[1.0,5.0],[9.0,10.0]]`, `IsNotNull` with no value, and `BoolEquals` with `"value": true`, plus `enableAdvancedFilteringOnArrays`.
- **Bug found:** `az eventgrid topic event-subscription create` (path `topics/{t}/eventSubscriptions/{n}`) to `https://example.com` succeeded, because that ARM type had no hook. So the off-machine-webhook refusal shipped the day before did not hold on that path. The same was measured for `domains/{d}/eventSubscriptions` and `domains/{d}/topics/{t}/eventSubscriptions`.
- **Domains:** `az eventgrid domain create` answered Succeeded with `endpoint: null`, and `domain key list` answered both keys null.
- **Partner registrations:** `az eventgrid partner registration create` failed with "Operation returned an invalid status 'Created'".
- **Namespaces:** `az eventgrid namespace` needs the `eventgrid` extension. A raw PUT of `Microsoft.EventGrid/namespaces` answered Succeeded and nothing runs.

### azurerm 4.81.0, with `TF_LOG=DEBUG`

- `azurerm_eventgrid_topic` sends `inputSchema`.
- `azurerm_eventgrid_event_subscription`'s `advanced_filter` blocks send the same JSON shape az sends, plus `enableAdvancedFilteringOnArrays`.
- It reads the topic back and POSTs `listKeys`. A plan after apply was clean for the topics.

### azure-eventgrid 4.22.1, the publisher SDK

Installed in a scratch venv and recorded against a local listener:

- **Every send:** POST `/api/events?api-version=2018-01-01`.
- **`EventGridEvent`:** an array with `application/json; charset=utf-8` and `aeg-sas-key`.
- **`CloudEvent`:** an array with `application/cloudevents-batch+json; charset=utf-8`.
- **A dict:** an array with `application/json`.
- **`AzureSasCredential`:** sends `aeg-sas-token`.
- **`generate_sas`** builds `r=quote(endpoint + "?apiVersion=2018-01-01")&e=quote(str(datetime))` and signs it with HMAC-SHA256 under the base64-decoded key, then base64-encodes and quotes the signature.

## What was built (approved by Bryan before editing)

### `internal/azure/eventgrid_topics.go` — the custom-topic data plane

- **Endpoint:** `https://{topic}.{region}-1.eventgrid.nimbus.localhost:{port}/api/events`.
- **Certificate:** a certificate for `*.{region}-1.eventgrid.nimbus.localhost` is minted at handshake time, only for a region that holds a topic. This extends `GetCertificate` in `containerapp.go`.
- **Container hosts:** the name is added to `DataPlaneHosts` for containers.
- **Routing:** `server.go` routes any host under the suffix to `serveTopic`. An unknown topic answers 404 and names it.
- **Auth:**
  - The key in the header or query, compared in constant time with key1/key2.
  - A SAS token in `aeg-sas-token` or `Authorization: SharedAccessSignature`, verified in this order:
    1. the signature, as the SDK signs it;
    2. the token's resource, with its query dropped, must be a prefix of the endpoint;
    3. the expiry, read as Python's `str(datetime)`, RFC 3339, Python's naive `isoformat`, or .NET en-US.
  - `disableLocalAuth` refuses both.
  - A bearer token is refused, naming Entra.
- **Events:**
  - Event Grid: an array, validated against the table above.
  - CloudEvents: a batch or one object; needs id, source, type and specversion "1.0"; extensions are kept.
  - Custom: an array, mapped through `inputSchemaMapping` as Microsoft's example shows.
- **Answers:** 200, 400, 401, 404, 405 for a non-POST (Nimbus's choice), and 413 past 1 MB or 5,000 events.
- **Delivery:** each event goes through `publish` with source type `Microsoft.EventGrid.Topics`.
- **Keys:** `regenerateKey` moves a per-key generation stored in the body as `nimbusKeyGeneration`. Keys stay derived from the id, so generation 0 is the old key. A re-apply keeps the generation.

### `internal/azure/eventgrid_filters.go` — advanced filters

- All eighteen operators, validated at create with the limits above.
- Evaluated at delivery against the event as it will be delivered. A CustomInputSchema subscription is evaluated against the Event Grid form, whose `data` is the original event.
- **Three readings are Nimbus's, stated in the file:**
  - NumberNotInRange on a missing key matches.
  - An array key with arrays off is ignored.
  - Key segments match without regard to case, an exact spelling preferred.

### `internal/azure/eventgrid_delivery.go`

- **Paths:** a hook on `topics/{t}/eventSubscriptions` makes it checked and delivered like any other subscription. `sourceSubscriptions` finds those children, and a scoped subscription on a custom topic needs the topic to exist.
- **Refused by name:** subscriptions under `domains/`, `domains/{d}/topics/`, `partnerTopics/` and `namespaces/{n}/topics/`.
- **`checkDeliverySchema`** applies the compatibility table: a CloudEvents topic's subscription defaults to CloudEvents and is refused Event Grid; CustomInputSchema is allowed only from a custom-schema topic.
- **System topics:** a system topic over a custom topic is refused.
- **Undeliverable schemas:** an event that cannot be built in a subscription's schema is skipped, rather than delivered as an empty message.

## How it was proven

### Tests

The tests are in `eventgrid_filters_test.go` and `eventgrid_topics_test.go`. The endpoint test in `eventgrid_test.go` now expects the port, and the refusal table in `eventgrid_delivery_test.go` now expects an unknown operator to be refused.

- **Filters:** every operator, true and false; Microsoft's case-differing keys; type mismatch; the missing-key rule for all eighteen; arrays on and off; AND/OR; the create-time limits; filters deciding on a Key Vault source.
- **Topics:**
  - endpoint with port and region;
  - publishing reaching scoped and child subscriptions;
  - key in header and query, key2, wrong key, no key, bearer;
  - SAS in both headers, with the C# expiry, refused when tampered, expired, for another topic, unreadable or partial;
  - `disableLocalAuth`;
  - nine malformed bodies, with nothing delivered;
  - the PowerShell sample's zone-less time accepted;
  - 413 by size and by count;
  - 404 and 405;
  - a CloudEvents topic (default schema, Event Grid refused, batch and single, extension kept);
  - Event Grid delivered as CloudEvents;
  - Microsoft's custom mapping example (Event Grid and CustomInputSchema delivery, filtered on `data.resource`);
  - filters on a topic;
  - key regeneration;
  - the unserved parents refused by name;
  - a system topic over a custom topic refused;
  - an undeliverable schema delivering nothing;
  - the certificate and the host alias.

### Teeth

66 injections were run on a small copy of the tree (internal, cmd, go.mod, docs, README.md), each confirmed in effect (old text absent) and run with `-count=1`. All 66 bite in the end.

- **Six needed work on the first pass:**
  - The StringNotIn case could not tell equality from containment; a substring case was added.
  - Three injections had been run against the whole package, where unrelated example tests fail in the small copy. New targeted tests were written for them: CustomInputSchema filtering against the Event Grid form, a system topic over a custom topic, and an undeliverable schema.
  - Two injections did not compile (an unused variable) and were rewritten.

### Checks

`gofmt -l .` is clean, `go vet ./...` and `go test ./...` pass, and `go test -race ./internal/azure/` passes.

### Live, with a `--persist` server

The server ran with az 2.90.0, azurerm 4.81.0 and azure-eventgrid 4.22.1.

**az:**
- Created an Event Grid, a CloudEvents and a custom-schema topic. The endpoint was `https://aztopic.eastus-1.eventgrid.nimbus.localhost:4701/api/events`.
- Created a scoped subscription and, through `topic event-subscription`, one with three advanced filters plus arrays on, a CloudEvents one (stored as `CloudEventSchemaV1_0` with no schema asked for) and a CustomInputSchema one.
- Was refused, each by name:
  - an off-machine webhook on a topic;
  - Event Grid delivery from the CloudEvents topic;
  - a 513-character filter value;
  - domain and domain-topic subscriptions.
- Key regenerate moved key2 and left key1.

**SDK:**
- Published four events with key1 and one with a `generate_sas` token over verified TLS.
- Was refused, both with 401: an expired token ("The SAS token expired at ...") and a wrong key.
- Published a CloudEvent with an extension.

**curl:**
- Published a custom event (200).
- Was refused a non-array (400).

**Certificate:** `openssl s_client` showed `DNS:*.eastus-1.eventgrid.nimbus.localhost` on the topic's name.

**Queues:**
- The unfiltered queue had all five events.
- The filtered one had exactly the one that passed: an event with `make` "ducati" in another case, `cc` 1100 and tags `["tour"]` was correctly excluded by StringContains `sport`.
- The CloudEvents queue had the event with `comexampleext`.
- The raw queue had the custom event as sent.

**azurerm:**
- Applied a storage account, queue, Event Grid topic, CloudEvents topic and a subscription with five advanced filter blocks and arrays on.
- The plan after was clean.
- Of three curl-published events, exactly the one that passed was delivered.

**Restart:** after a `--persist` restart, the regenerated key2 was unchanged, a publish with it answered 200 and was delivered, and the Terraform plan was still clean.

**Controls:** blob put/get/delete, a snapshot, and a lease acquire/release behaved.

**Cleanup:** Terraform destroy removed all 6. The server was stopped by pid, 0 containers were left, and `docker volume prune -f` was run.

## Docs

- **ROADMAP:**
  - a Shipped entry (head 134 → 135), saying what it leaves out;
  - a Known limit (47 → 48): partner topics are not served;
  - the Intake Event Grid sub-bullet now holds domain publishing, namespaces, Entra publishing, and the partner registration 201 bug.
- **SHORTCOMINGS:** 23 deferred + 48 Known limits + 4 findings = 75, with item 48 added. The Event Grid deferred row was reworded to what remains.
- **CHANGELOG:** an entry under Unreleased.
- **CLAUDE.md:** two facts: an unhooked Event Grid subscription path skips every check, and how an Event Grid SAS is really signed (the page's prose against the SDK).

## CI

Pushed `2acd31e` (code `d399b24` + docs). Run `50362217671` on `headSha` `2acd31edd5f12c79863cc7943b2fe59481740913` concluded `failure` only because `test (macos-latest)` was cancelled with `steps=0`, the known no-runner cancel that is not a failure; the other 29 jobs passed. The handoff commit triggers its own run, reported in the final message.

## Disk

Free space on `/System/Volumes/Data` was 11Gi at the start and 10Gi at the end. No deletions were needed beyond `docker volume prune -f`. The scratch venv for the SDK is under the session scratchpad.

## What remains

Under ROADMAP Intake → Event Grid, each a job of its own:

- **Domain publishing.** Medium: the custom-topic data plane plus routing on the event's `topic` to a domain topic, plus the domain endpoint and keys.
- **Namespaces.** Big: MQTT and pull delivery.
- **Microsoft Entra publishing to a custom topic.**
- **The partner registration 201 bug.**

Partner topics are a Known limit. Nothing in this job is half done.

## Instruction for the next session

Read `CLAUDE.md`, `docs/ROADMAP.md` (Intake) and this file. Do not start any of the items above unless Bryan picks one. Measure before building, present a plan, and wait for approval.
