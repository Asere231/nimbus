# Handoff — Event Grid namespaces, and the services behind its destinations

Written 2026-12-23 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `c1dc9b1`, level with `origin/main`.
- **Commits:**
  - `b05ec79`: a container that dies while it is waited for (finding 3)
  - `698aafa`: Event Grid namespaces, pull and push delivery
  - `89fad76`: Azure Monitor alerts
  - `93f7692`: Service Bus
  - `1aef8f7`: Event Hubs
  - `2cea114`: Relay
  - `37c36a9`: the MQTT broker
  - `2aeca5e`: what the code review found
  - `5cf6e13`, `7f780a6`: two tests that failed under load for reasons of their own, and a third that counted the same way
  - `e15e107`: a Relay fault found by the last race run, and three long files split
  - `9741e45`: documentation
  - `6954d79`: the Windows failure under "CI" below
  - `d73893d` and `6487ec4`: this handoff
  - `60cecf0`: the test ports, under "CI" below
  - The last commit: a session's lock, under "CI" below, and this handoff again

## What the job was

Event Grid was the last Azure area with deferred work: namespaces (pull delivery and MQTT), and four kinds of destination that were refused because nothing stood behind them. Bryan approved building all of it, each at the smallest version a real client can read from, plus finding 3 of `docs/SHORTCOMINGS.md`. The rule was that nothing may be accepted and do nothing: a setting is built or refused by name.

## What was built

| Part | What works now | Clients it was proven with |
| --- | --- | --- |
| Namespace topics | Publish CloudEvents; receive, acknowledge, release, reject and renew locks; push to a webhook or an event hub; dead-lettering; filters; managed identity | azure-eventgrid, az, azurerm |
| MQTT broker | MQTT 3.1.1 and 5.0 on port 8883 and in a WebSocket; clients, groups, topic spaces, permission bindings, CA certificates; Entra tokens; routing to a topic; HTTP publish | paho-mqtt 2.2.0, mqtt.js, az, azurerm |
| Service Bus | Queues, topics, subscriptions, sessions, scheduling, dead-letter queues, duplicate detection, SQL and correlation filters, over AMQP 1.0 | azure-servicebus 7.15.0, @azure/service-bus, az, azurerm |
| Event Hubs | Partitions, consumer groups, offsets, owner levels, retention | azure-eventhub 5.15.1, @azure/event-hubs, az, azurerm |
| Relay | Hybrid connections for WebSockets and HTTP requests | hyco-ws, hyco-https, az, azurerm |
| Azure Monitor alerts | An alert that can be listed, filtered and closed; action groups' webhooks and functions are called | az |

az is 2.90.0 and azurerm is 4.x throughout. Service Bus queues and topics, event hubs, hybrid connections, namespace topics and Monitor alerts are all Event Grid destinations. An approved extra: a basic subscription may name a namespace topic.

The new packages are `internal/amqp`, `internal/mqtt`, `internal/ws`, `internal/sqlfilter`, `internal/journal`, and `internal/azure/servicebus`, `eventhubs` and `relay`. None of the first five knows about Azure.

**Ports.** The Azure SDKs always connect to 5671 and MQTT clients to 8883, so Nimbus opens those two, and only while a namespace needs them. `--azure-amqp-port` and `--azure-mqtt-port` change them. If the port is taken, the create fails with 409 and names it.

**Email and text messages.** An action group's email, text message, voice call or push notification is never sent, nor is a webhook outside this machine. The activity feed says so by name, and `docs/LIMITATIONS.md` records it.

## Finding 3

`WaitForNodes` never looked at the container, so a dead k3s was waited on for five minutes and the nodes were blamed. It now fails within a second and names the container, its exit code and its last lines. The same fault was fixed in the k3s start loops, cluster agents, Lambda, Cloud Functions, container apps, Cloud Run and the container registry.

Why k3s fails was measured. It starts by enabling its container's cgroup controllers, which fails while a `docker exec` has a process in there: 13 of 37 starts with execs running, 0 of 11 without, and 0 of 23 with `docker cp`. Certificates are copied out with `docker cp` now. **The exit itself was not reproduced on this Mac**, so a k3s that dies in CI again is a new finding.

## Left out

Everything here is refused by name unless it says otherwise. ROADMAP's Shipped entries for 2026-12-23 have the full list.

- **Service Bus:** forwarding, partitioning, `autoDeleteOnIdle`, SQL rule actions, geo-recovery, customer-managed keys, private endpoints, and adding or removing a rule over AMQP.
- **Event Hubs:** capture, Kafka, compaction, the schema registry, application groups, dedicated clusters, geo-recovery.
- **Relay:** WCF relays.
- **Event Grid:** custom domains, webhook authentication and custom tokens for MQTT. An MQTT will that is waiting when Nimbus stops is lost, without a refusal.
- **Not built or measured:** Azure Functions triggers and Container Apps scale rules on Service Bus or Event Hubs.
- **Roles:** the SDK's README names "Event Grid Data Receiver" and "Data Contributor". They are on none of Microsoft's role pages, so they are not included.

## Code review

A review of the whole diff ran before the push. It reported 16 findings. All 16 were fixed test-first, and none was judged to be wrong. The most serious three let a client crash Nimbus or use up its memory; the full list is in ROADMAP. The review tool did not report a token cost.

Proving those fixes live found one more: azure-servicebus detaches links after ending their session, and Nimbus closed the connection for it.

## Found by the last race runs

`go test -race` over the whole of `internal/azure` failed three times, on three different tests, before it passed:

- **A fault in Nimbus.** Deleting a hybrid connection could tell one end of a joined WebSocket of an ordinary close (1000) instead of the delete (1001). It is fixed with a test that failed first, and proven live with hyco-ws.
- **A fault in a test.** A client that subscribes to what it publishes may get the message before its acknowledgement. The test failed 90 times in 240 under load, and 0 in 240 now.
- **A fault in a test.** A start refused for a taken port is retried, and the test counted it twice. It failed 31 times in 360 under load, and 0 in 360 now. A GCP test that counted the same way was changed too.

## Counts

| | Before | After |
| --- | --- | --- |
| Total | 67 | 64 |
| Deferred work | 28, in 12 areas | 26, in 11 areas |
| Known limits | 36 | 36 |
| Findings | 3 | 2 |
| Shipped | 166 | 174 |

## Tests and proof

- **Checks on the final code:** `gofmt` and `go vet` clean, every Go package passed, 818 tests passed in `internal/azure` with and without `-race`, all 124 UI tests passed, and the real-Docker engine tests passed. After the last fixes, `internal/azure` was run whole under `-race`, with the packages those fixes touch and the ones that read the docs. The UI tests, the Docker tests and the other packages were not run again on the Mac; CI ran them on `d73893d`.
- **Teeth:** injections were run for each part on a small copy of the tree, with `-count=1`, each confirmed in effect. For the review fixes, five of 68 broke no test at first. The tests or the injections were corrected, and all of them break a test now.
- **Live:** each part with the clients in the table, across a `--persist` restart, and under `--enforce-iam`. Four Terraform stacks planned clean after the restart. The controls (blob put, get and delete, snapshots, leases) were unchanged, and the AKS example applied. Those runs came before the review fixes. After the fixes, Service Bus and Event Hubs were driven again, and Relay's delete.

## Disk

**6.8 Gi** free at the start, 4.5 Gi at the lowest, and **8.1 Gi** at the end. `go clean -cache` was used several times. `docker volume prune -f` and `docker system prune -f` reclaimed 0 B. Docker holds 11.7 GB of images and 8.5 GB of build cache, kept. No container and no volume is left, and this job's scratch files are gone. Trash was not emptied; that is Bryan's. The disk rule is in `CLAUDE.md` now, under "Disk space: check it, every session".

## CI

The run on `9741e45` (`51391330508`) failed on Windows, in five tests of the new code. Each stands for a restart by making a second broker on the first one's directory, while the first still holds its files, and Windows deletes no open file. A real restart has one process, so Nimbus itself was not affected. The brokers have a `Close` now, used at shutdown and in those tests. The cause was reproduced on the Mac by giving the journal Windows' rule: three of the five failed there before the change, and all five passed after it. The other two failed only where Windows would not delete a file outside the journal's own code. All five pass on Windows in the next run.

The run on `d73893d` (`51392447983`): 29 of 30 jobs passed, Windows among them. `test (macos-latest)` was cancelled with `steps=0` in both runs, which is the runner shortage that ROADMAP's "Reading CI" describes. Rerun alone, it passed, so every job of that run is green.

The run on `6487ec4` (`51395877182`), which changed only this file, failed one Azure test on Linux: a namespace's MQTT port was already taken. The test asked the system for a free port, closed it and used it later, and that number comes from the range the system also gives to outgoing connections. Test ports for the messaging services are chosen below that range now, and never twice in a process.

The run on `60cecf0` (`51399623710`) passed 29 of 30 jobs and failed on macOS, in the step that runs the SSH tests again by a name filter, which also matches some of the new tests. **It was a small fault in Nimbus:** a client's detach was confirmed before the link had let go of what it held, so a client that closed a Service Bus session and opened it again at once could be told that somebody had it. It is fixed with a test that failed first. The AMQP session test failed now and then under load before, and passed 360 times in 360 after. With azure-servicebus 7.15.0, two clients in turn opened one session 60 times and were never refused. CI printed only the last 100 lines of that step, which hid the test's name; it prints every failure first now. That the CI failure was this test is an inference: it is the only one of the step's Azure tests that failed here within that step's two seconds.

The final message reports the run on the last commit.

## What remains

Nothing that was started is half done. No Azure area has deferred work except conditions on role assignments, which are under "Policy evaluation".

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space at the start, at each part and at each commit, by the rule in `CLAUDE.md`, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Run a code review on the whole diff before the push, fix true findings test-first, and report what it found.
- Run `go test -race` on the whole of `internal/azure`, not only on the tests you wrote. Splitting it into parallel parts finds more, because the load finds ordering faults.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new Azure type with a hook needs a badge in `types-azure.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
