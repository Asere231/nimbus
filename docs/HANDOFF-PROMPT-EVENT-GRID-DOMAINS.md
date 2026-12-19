# Handoff — Event Grid domains, Microsoft Entra publishing, and the partner registration bug

Written 2026-12-18 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. It uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start of the session:** HEAD was `5ba4472`. After a fetch, local `main` was level with `origin/main` and the tree was clean.
- **Commits this session:**
  - `87f884d`: the code.
  - `441c7c1`: the docs.
  - This handoff's own commit. Its hash is in the final report, not guessed here.

## What the job was

The Event Grid deferred row in `docs/SHORTCOMINGS.md` held four items. This job built three of them:

1. Domain publishing.
2. Microsoft Entra publishing.
3. The `az eventgrid partner registration create` failure on a 201.

Namespaces (MQTT and pull delivery) stayed out on purpose; they are a product surface of their own. The job was narrow: no other Intake residual, no WAF and no Fraud decision were touched.

## What was measured before anything was edited

### Microsoft's pages

Fetched raw from MicrosoftDocs/azure-docs and read 2026-12-18.

**`event-domains.md` and `how-to-event-domains.md`:**
- A domain is published to "the same way you would for a custom topic", at an endpoint of the same shape.
- "The only difference is that you must specify the topic":
  - the `topic` property in the Event Grid schema;
  - the `source` property in CloudEvents;
  - or a field mapped to `properties.topic` in a custom schema.
- There is no broadcast.
- A domain-scope subscription "receives all events sent to the event domain, regardless of which topic".
- "A domain topic is an auto-managed resource": a subscription creates it. "When the last subscription to a domain topic is deleted, the domain topic is also deleted, regardless of whether the domain topic was manually created or auto-created."

**`authenticate-with-microsoft-entra-id.md`:**
- The publisher's principal needs `Microsoft.EventGrid/events/send/action`, carried by the built-in role EventGrid Data Sender.
- `disableLocalAuth` disables key and SAS authentication.

**The role:** EventGrid Data Sender (`d5a91429-5739-47e2-a06b-3470a27159e7`) comes from `built-in-roles/integration.md`. Its section is identical on `main` and at the commit `testdata/iam_checked.json` is pinned to (`56b41e87`).

### az 2.90.0, with `--debug`

**Before the change:**
- **Domain create** answered 201, and az accepted it.
- **Domain show and keys:** `endpoint: null`, and `domain key list` answered `key1: null, key2: null`.
- **Domain subscriptions** were all refused (Nimbus's own refusal from the previous job), on all four paths:
  - `event-subscription create --source-resource-id .../domains/d` (scoped);
  - `.../domains/d/topics/t` (scoped);
  - `domain event-subscription create` (`domains/d/eventSubscriptions/s`);
  - `domain topic event-subscription create` (`domains/d/topics/t/eventSubscriptions/s`).
- **A missing domain topic:** `--source-resource-id .../topics/t2` answered 404 `ParentResourceNotFound`.
- **Partner registration create** answered 201, and az failed with "Operation returned an invalid status 'Created'".
- **Re-running a create** failed with "invalid status 'OK'" for `az eventgrid topic create`, `domain create` and `domain topic create`. Nimbus answers 200 on an update.

**The generated client** (`azure/mgmt/eventgrid/operations` inside az's install) accepts these statuses on `create_or_update`:

| Type | Accepted statuses |
| --- | --- |
| Topics, domains, domain topics, partner namespaces | `[201]` only |
| Partner registrations | `[200, 202]` |
| Domain subscriptions and domain topic subscriptions | `[200, 201]` on create, `[201]` on update |

### azurerm 4.81.0, with `TF_LOG=DEBUG`

- **Domain PUT body:** `{"location","properties":{"autoCreateTopicWithFirstSubscription":true,"autoDeleteTopicWithLastSubscription":true,"disableLocalAuth":false,"inputSchema":"EventGridSchema","inputSchemaMapping":null,"publicNetworkAccess":"Enabled"},"tags":{}}`, with api-version 2025-02-15.
- **Domain topic:** an empty-body PUT.
- **Subscriptions:** both are SCOPED, on the domain topic and on the domain.
- **Keys:** `listKeys` is POSTed on the domain.

### azure-eventgrid 4.22.1

`_configuration.py` uses `credential_scopes = ["https://eventgrid.azure.net/.default"]` and a `BearerTokenCredentialPolicy`. That means a bearer token is sent on the first request, with no challenge.

## What was built (approved by Bryan before editing)

**`internal/azure/eventgrid.go`**
- Topic and domain hooks share `beforeEventGridPublisherPut`: an endpoint of the shape `https://{name}.{region}-1.eventgrid.nimbus.localhost:{port}/api/events`, and the key generation carried across a re-apply.
- Topics, domains, domain topics and partner namespaces answer **201** on update.
- A partner registration's create answers **200**.

**`internal/azure/eventgrid_domains.go`** (new)
- **Paths and ids:**
  - `domainOf` gives the domain a domain or domain-topic id belongs to.
  - `domainTopicID` turns the name an event gives into the domain topic's id. An empty name, or one containing `/`, `?` or `#`, is refused with 400.
- **Auto-management:**
  - `autoCreatesDomainTopic` is the exception in `arm.go`'s generic parent check.
  - `ensureDomainTopic` (AfterPut) creates the domain topic.
  - `retireDomainTopic` (AfterDelete) removes it when no subscription on it remains, on either path.
  - Both are governed by the domain's flags. An absent flag counts as true.

**`internal/azure/eventgrid_topics.go`**
- **One handler** serves topics and domains.
- **Each domain event** goes to two places:
  - `publish` on its domain topic's id;
  - `publish` on the domain id, for the domain-scope subscriptions.
- **Authorization** now returns a status. A bearer token goes to `entraPublishAuthorized`.
- **`disableLocalAuth`** refuses keys and SAS tokens and leaves Entra.
- **`listKeys` and `regenerateKey`** serve domains too.

**`internal/azure/eventgrid_entra.go`** (new)
- **Token checks:** the token must be within its window (`checkBearerWindow`) and its audience must be `https://eventgrid.azure.net`, with or without a trailing slash. Otherwise the answer is 401.
- **Under `--enforce-iam`:** `Microsoft.EventGrid/events/send/action` is evaluated on the data axis at the topic's or domain's ARM id. A refusal is 403 Forbidden.

**`internal/azure/eventgrid_delivery.go` and `eventgrid_sources.go`**
- Domain and domain-topic ids are a source type of their own: `Microsoft.EventGrid.Domains`.
- All four subscription paths are hooked with the ordinary checks.
- A domain's `inputSchema` decides the delivery schema check.
- A system topic over a domain is refused.

**Other changes**
- `authorization.go` and `testdata/iam_checked.json`: EventGrid Data Sender is added.
- `dns.go`: a domain's hostname is a container alias.
- `server.go` `readBody`: a JSON `null` body is the empty object. It used to panic every ARM PUT, and the client saw only EOF. This was found by a test of mine sending a nil map.

### Three readings that are Nimbus's, stated in the code

1. A delivered Event Grid event's `topic` is the domain topic's full ARM id.
2. A CloudEvent's `source` is delivered as published.
3. An event for a domain topic that does not exist reaches only the domain-scope subscriptions and creates nothing.

The two Entra statuses are also Nimbus's: Microsoft's pages give none.

### Approved decisions

- **A.** Entra on a domain is judged at the domain's id, not per domain topic.
- **B.** 401 for a bad token; 403 for a missing role.

## How it was proven

### Tests

`internal/azure/eventgrid_domains_test.go` covers:
- endpoint and keys;
- Microsoft's two-event example over all four paths;
- the topic name a domain event must carry;
- an unknown domain topic;
- CloudEvents `source`;
- auto-create and auto-delete on both paths, and with both flags off;
- SAS and `disableLocalAuth` on a domain;
- Entra tokens: audience, expiry, an unreadable token, and a trailing slash;
- Data Sender under `--enforce-iam` (Contributor refused; topic scope does not reach the domain);
- every create and update status;
- a system topic over a domain;
- the null body.

`TestUnservedSubscriptionParentsAreRefused` now expects domain subscriptions to get the ordinary checks; it still refuses partner and namespace topics by name.

### Teeth-checks

Run on a copy of `internal`, `cmd`, `go.mod`, `docs` and `README.md`, with `-count=1`, each injection confirmed in effect (the old text absent) before its run.

**All 26 bit.** Two first attempts did not compile, which proves nothing. They were rewritten to keep their variables in use, and then bit.

### Checks

`gofmt -l .`, `go vet ./...` and `go test ./...` were clean twice. `go test -race ./internal/azure/` was clean. `node --test 'test/ui/*.test.js'` passed 123.

### Live (2026-12-18)

**az:**
- Each of these ran twice, and every run exited 0: domain, domain topic, topic and partner registration create.
- The domain endpoint is `https://dom1.eastus-1.eventgrid.nimbus.localhost:4701/api/events`, and keys were set.
- A scoped subscription on a missing `t2` created `t2`.
- All four subscription paths were created.
- A curl publish with the key, of events for `t1`, `t2` and `ghost`, answered 200:
  - the domain-topic queue got `1111@t1` and `2222@t2`;
  - the domain-scope queue got each event twice (two subscriptions);
  - `ghost` was not created.
- A publish with no topic answered 400 with the reason.
- Deleting `t2`'s last subscription removed `t2`.

**SDK** (azure-eventgrid 4.22.1 and azure-identity 1.27.1 `ClientSecretCredential`, authority `https://localhost:4701`):
- The token's `aud` was `https://eventgrid.azure.net`.
- On a `disableLocalAuth` topic, `AzureKeyCredential` was refused with 401 and the token was sent.
- On the domain, both the key and the token were sent.

**SDK under `--enforce-iam`** (setup through unauthenticated ARM calls, which act as the default identity):

| Principal holds | Topic publish | Domain publish |
| --- | --- | --- |
| No role | 403 | — |
| Contributor at the resource group | 403 | — |
| Data Sender at the topic | sent | 403 |
| Data Sender at the domain | — | sent |

**Terraform:**
- Domain, domain topic, both scoped subscriptions, a storage account and a queue: applied 7.
- `plan -detailed-exitcode` returned 0.
- A curl publish to `orders` put 2 messages in the queue.
- A tag change on the domain applied as one change (the 201 update), and the plan after was 0.
- A topic with a tag change behaved the same way.
- Destroy completed.

**Controls (unchanged):** blob put and get, snapshot, lease, a delete refused with `LeaseIdMissing`, and a delete with the lease id.

**Cleanup:** no containers left, and `docker volume prune -f` was run. Only the Nimbus processes started for the measurement were stopped.

## Found in passing and NOT fixed

`az resource update -n X --resource-type Microsoft.EventGrid/topics --set ...` addresses `.../providers/Microsoft.EventGrid//topics/X`, with a double slash. Nimbus answers that GET as an empty list, so az changes nothing and exits 0.

- `--ids` works.
- What real ARM does with that path was not measured.
- It is recorded in ROADMAP's Shipped entry and in `CLAUDE.md`. It is a generic ARM path question, not an Event Grid one.

## Counts after

- **ROADMAP:** 138 Shipped (was 137), 48 Known limits, 1 Intake. The Event Grid Intake bullet now holds namespaces alone.
- **SHORTCOMINGS:** total stays 75 (23 deferred + 48 Known limits + 4 findings). The Event Grid row is reworded to namespaces, plus the refused destinations it already carried.
- **CHANGELOG:** one entry under Unreleased.
- **`CLAUDE.md`:** five facts:
  - the one-status-per-PUT rule for Event Grid;
  - auto-managed domain topics versus the parent check;
  - the Entra audience;
  - the null body;
  - the double-slash path.

## What remains

- **Event Grid namespaces** (MQTT and pull delivery): big, and a job of its own.
- **The double-slash ARM path above:** small, unmeasured against real ARM.

Nothing in this job is half done.

## Disk

`/System/Volumes/Data` free space was **13 Gi** at the start and **12 Gi** at the end. No cleanup was needed beyond `docker volume prune -f`. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`441c7c1`** (code `87f884d` plus docs), run `50427440046`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **This handoff's commit:** docs only. Its run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree.
- Measure first, present a plan, and wait for Bryan's approval.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree.
- Prove it live, with the controls unchanged.
- Make one commit per change and push only at the end.
- Read CI on the pushed `headSha`, including a docs-only commit.
- Write a handoff in full prose.

Write only what was measured, and never claim a step that was not run.
