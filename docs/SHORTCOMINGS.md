# Shortcomings

**73 things are wrong with Nimbus, or chosen to stay wrong.** 32 pieces of
deferred work, **36 Known limits**, and 5 findings reported and not fixed.

This page is the index. It does not restate
[ROADMAP.md](ROADMAP.md) or [LIMITATIONS.md](LIMITATIONS.md) — a third
copy of either would drift, which is the failure this repository keeps
finding in itself — so each entry here is one line and a pointer, plus
the one thing neither file carries: **for every known limit, the
condition that would reopen it.** Grepped on 2026-12-16, not one of the
45 states one.

## How to read this, and what it is not

Three files say what is wrong, and they are not interchangeable:

| file | question it answers |
|---|---|
| [LIMITATIONS.md](LIMITATIONS.md) | What Nimbus **cannot** do — closing it would break a project rule, or the host forbids it |
| [ROADMAP.md](ROADMAP.md) § Known limits | What Nimbus **chose not to** do, each with its reason |
| this page | All of it at once, with a count, and when each decision would be revisited |

About five of the 36 known limits also appear in LIMITATIONS.md, because
a structural limitation and a decision not to build can be the same fact
read two ways. Where they overlap, LIMITATIONS.md has the measurement and
this page has the reopening condition.

**A decision is not a gap.** Most of what follows was decided rather than
missed, and the reason is recorded beside it. Reading a refusal as an
unfinished feature is the mistake this page exists to prevent — and so is
the reverse, which this repository has made more often: a limitation
written in the present tense that quietly stopped being true. Read a
"cannot" here sceptically, including ours. One of the five findings in
section 3 is a false claim of exactly that shape, found while measuring
this page.

**How the 73 was counted.** 36 is the count of top-level bullets under
ROADMAP's Known limits, checked against that file by
`TestTheShortcomingsPageCountsWhatTheRoadmapHolds`. 32 counts a *listed
group* as one item — S3's nine forgotten bucket settings are one, not
nine — because the group is what somebody would pick up as a job; counted
as individual API surfaces it would be more. The grouping is written down
per area in the table below, and `TestTheDeferredWorkTableAddsUp` sums
it. 5 is enumerated in full below. The three numbers measure different
kinds of thing and adding them gives a size, not a score.

---

## 1. Deferred work

ROADMAP's Intake section, which is one entry with 21 sub-bullets by area.
**14 areas still defer work; seven are closed.** Intake is built only when a
study design needs one of its items — it is not a backlog to grind
through, and an empty-looking milestone is not a reason to start on it.

**The line between this section and the next** is Bryan's, drawn on
2026-12-18. Deferred work is what a design might need and could be built
offline when chosen. A Known limit is a decision not to, with a reason
that still holds. Every limit was read against it that day and sixteen
moved here; they are marked ◆. Six of those had a recorded reason that was
false or had expired, measured the same day and said in ROADMAP. Nothing
was built that day, so the total did not change. Twelve of the sixteen were
built on 2026-12-19; what they left is limits 33 to 36 and the four Policy
evaluation items.

| area | items | what is deferred |
|---|---|---|
| **Event Grid** | 2 | Namespaces (MQTT and pull delivery) are not built. Service Bus, Event Hubs, Hybrid Connection and Monitor alert destinations are refused, as Nimbus serves none of those services |
| **Blob storage** | 1 | ◆ Soft delete and versioning: turning either on is refused by name since 2026-12-19; about 3 sessions to build, and 0.5 for file shares, whose delete is final while ARM reports Azure's 7 days |
| **Container Apps** | 1 | What scaling and system logs left out on 2026-12-19: TCP ingress and its rule, cpu and memory rules, other KEDA scalers, and a revision's restart, activate and deactivate |
| **Cloud Run** | 5 | Scale-to-zero, concurrency/CPU/memory limits, jobs, `gcloud run deploy`, per-tag hostnames |
| **Pub/Sub** | 4 | Ordering, `seek`, snapshots, and minting the push `oidcToken` |
| **S3** | 2 | Nine bucket settings are accepted and forgotten — CORS, website, logging, notification, object lock, accelerate, request payment, replication, metrics: the PUT answers 200 and the GET after it says nothing is set. No object is lost by it. Separately, a part under 5 MB that is not the last is accepted where AWS refuses with `EntityTooSmall` |
| **Cloud Storage** | 4 | `rewriteTo` and `copyTo` refused with 400 storing nothing; lifecycle rules round-trip and expire nothing; customer-managed keys; signed URLs for PUT, DELETE and resumable uploads |
| **GCP OAuth** | 2 | `generateAccessToken` impersonation, workload identity federation |
| **Lambda** | 2 | `Event` invocations run immediately with no retry and no DLQ; an event source mapping has no filter criteria, no on-failure destination, no bisect-on-error and no parallelisation factor |
| **CloudWatch Logs** | 1 | ◆ A filter pattern's `%regex%` and `$.*` selector are refused by name |
| **EKS** | 2 | Fargate profiles, add-ons |
| **GKE** | 1 | ◆ Workload identity round-trips and nothing acts on it; Autopilot, private clusters and release channels would stay out |
| **Policy evaluation** | 4 | Conditions on Azure role assignments and GCP bindings are stored and not evaluated, so the grant is refused. A Key Vault with access policies is judged by roles. ARM and Key Vault take a token issued for another audience. S3 ACLs that grant anything are refused by name |
| **Nimbus itself** | 1 | ◆ A `nimbus run -- terraform apply` wrapper marking a run's boundaries, which are inferred from gaps |

Closed, listed so a reader does not go looking: **Azure web sites**,
**DynamoDB indexes**, **Storage tables**, **SAS**, **ADLS Gen2** and **Key
Vault** have nothing outstanding.

**Sizing is outside this repository.** `~/workspace/nimbus-triage/intake-measurement-report.md`
(61,988 bytes, dated 8 December 2026) counted 60 sub-items at 21.5–34
sessions if every one were built, of which ROADMAP records 14 closed —
seven by deciding, on 2026-12-08, and seven by building, on 2026-12-09.
Those figures are cited as ROADMAP states them and were **not re-counted
here**. They cover neither the Event Grid row nor the sixteen marked ◆.

---

## 2. Known limits

All 36, in ROADMAP's own order so the two can be compared line for line.
Each carries a one-word **blocker** and the condition that would reopen
it. The blocker vocabulary is fixed: *evidence* (no offline source
exists), *ground rule* (stdlib-only, offline, or never calling a real
cloud), *no client* (nothing available here can reach it), *architecture*
(a container is not a machine; a cluster is k3s), *by design* (a property
Nimbus deliberately does not model), *client bug*, *curation* (a
transcription that can go stale), and *scope* (deliberately untested
rather than unbuilt).

Every reopening condition below is **derived from that entry's own stated
reason** — if the reason is "no page gives the number", the condition is
a page giving the number. None is invented, and none is a promise.

1. **`x-ms-tags`'s SIZE limit is unenforced** — Microsoft's five pages
   disagree by a factor of eight (2 KB, 2 KiB, 2 kilobits). Per-tag
   limits are enforced. *evidence* | reopens: when Microsoft's pages
   agree, or a client enforces one side.
2. **The blob index is IMMEDIATE**, where Azure's is eventually
   consistent — there is no index, `where` walks the blobs.
   *architecture* | reopens: when a client must see the stale window.
3. **A config write cannot clear a field with an explicit NULL** — an
   empty string clears it, which is what every client sends; az cannot
   clear at all and azurerm sends `""`. *no client* | reopens: when a
   client sends a null meaning clear.
4. **`az resource show --ids` cannot read a management group** — az
   validates ids against a pattern requiring `/subscriptions/` before
   sending. *client bug* | reopens: when az accepts the id.
5. **The `storage-blob-preview` az extension cannot drive the blob data
   plane** — it derives the account name by splitting the host on
   `.blob.core.`. *client bug* | reopens: when the extension stops
   parsing the host. Core az works.
6. **Which roles exist is a curation** — any role not in a catalogue
   refuses and names itself; the catalogues are transcriptions and
   nothing detects a provider revising one. *curation* | reopens: on
   re-reading each provider's page, which no test can do offline.
7. **Bundling more AWS managed policies is not a to-do** — six are
   bundled, chosen because their documents are short enough to
   transcribe exactly, and nothing in the examples attaches another. *no
   client* | reopens: when an example needs one.
8. **An instance is a container** — no kernel, block device, systemd,
   cloud-init or guest agent; instance types are recorded and nothing
   limits CPU or memory. *architecture* | reopens: only with a
   hypervisor, which the project does not have.
9. **Cloud Routers and their NAT round-trip and nothing routes**, as
   does every GCP networking object implying traffic handling.
   *architecture* | reopens: when Nimbus carries traffic.
10. **EKS node groups are k3s agent containers, not instances** — they
    do not appear in `DescribeInstances`, so a cluster's nodes and an
    account's instances are two worlds. *architecture* | reopens: when a
    node must be an instance.
11. **A presigned URL's signature is not verified** — its expiry and its
    identity are. Nimbus holds no secret for a base credential, so there
    is nothing to recompute against. *by design* | reopens: never for a
    base key; an assumed-role key could be verified and deliberately is
    not, because verifying one form and not the other makes a failure
    mean two things.
12. **A run recorded before snapshots existed replays without its
    baseline** — nothing can recover what was never recorded. *by
    design* | reopens: never, for those runs.
13. **The Kubernetes view is untested at scale** — checked against the
    fixture and a real cluster on each cloud, not against a big one, and
    nothing paginates. *scope* | reopens: when somebody runs a big
    cluster.
14. **A mid-apply restart fails the apply** — Terraform polls a closed
    port; the request never arrives, so nothing Nimbus returns can
    change it. *architecture* | reopens: only by holding the listener
    open across a restart.
15. **The system namespaces are hidden** from the graph — `kube-system`,
    `kube-public`, `kube-node-lease`; k3s runs about ten pods of its own
    and drawing them would bury the one deployment somebody made. *by
    design* | reopens: if somebody needs to see them.
16. **`examples/multicloud` is not in CI** — it wants Docker for three
    k3s clusters at once. Verified on the owner's machine instead.
    *scope* | reopens: if a runner can carry it.
17. **The Docker-stopped path is only unit-tested** — stopping Docker
    mid-session would disrupt the machine. *scope* | reopens: if that
    can be done without disruption.
18. **Key Vault refuses the HSM key types** — `RSA-HSM`, `EC-HSM`,
    `OCT`, `OCT-HSM`: a key claiming to be HSM-backed and not being so
    would misrepresent where its private half lives. *by design* |
    reopens: never, without an HSM.
19. **P-256K (secp256k1) is refused** — the standard library has no such
    curve. *ground rule* | reopens: if the standard library gains it.
20. **Cloud Storage signs GOOG4 only; V2 is refused** — V2 is deprecated
    and no client here emits it. *no client* | reopens: if one does.
21. **SAS layouts older than a real client signs are refused** — the
    blocker is an oracle, not effort: every layout Nimbus implements was
    settled by reproducing a real signature. *evidence* | reopens: if a
    client emitting an older version appears to sign against.
22. **AmazonEKSClusterInsightsPolicy is refused when associated** — AWS
    describes it in prose and publishes no permission table, where the
    other six have one. *evidence* | reopens: when AWS publishes the
    table.
23. **Access entry types other than STANDARD are refused** — they exist
    to give a node's role bootstrap groups automatically, and a Nimbus
    EKS node is a k3s agent that presents no IAM token, so the groups
    would be granted to a principal nothing consults. *architecture* |
    reopens: if a node authenticated with IAM.
24. **A Lambda's execution-role credentials carry no deadline**, nor
    does a container app's `getAuthToken` — Docker cannot change a
    running container's environment, so a deadline would stop a function
    that merely stayed up. *architecture* | reopens: if credentials
    could be refreshed in place.
25. **A forged credential is still accepted; only the deadline is
    checked** — Nimbus signs with a literal string and derives every AWS
    key from a role's ARN, so a client can mint its own. *by design* |
    reopens: never; an emulator refusing a credential for inauthenticity
    would be checking something it issued.
26. **Key Vault's vault-managed storage accounts are not served** —
    Microsoft deprecated the feature and the az command group is gone.
    *no client* | reopens: never.
27. **`POST /rng` is not served** — Microsoft describes it as a Managed
    HSM operation, `az` has no command for it, and the permissions table
    has no row for it. *no client* | reopens: if Nimbus emulated a
    Managed HSM.
28. **Secrets do not rotate** — Key Vault has no endpoint for it;
    Azure's own tutorial implements it with an Event Grid-triggered
    function. Since 2026-12-18 `SecretNearExpiry` reaches a storage
    queue, so the pattern runs with a queue-triggered function. *no
    client* | reopens: if Key Vault gained a secret rotation endpoint.
29. **A certificate policy's `EmailContacts` sends no mail** — it is
    email to the vault's certificate contacts, not an Event Grid event,
    and Nimbus calls no mail server. *ground rule* | reopens: never.
30. **A certificate cannot be issued through a non-Self issuer** —
    issuing needs a network call to a public CA, which Nimbus will not
    make. The issuer record is kept and storing one deliberately does
    not make it able to issue. *ground rule* | reopens: never.
31. **An Event Grid webhook off this machine is refused** — Event Grid
    would POST to it, which is the network. A webhook must be https on a
    `*.nimbus.localhost` name Nimbus serves. *ground rule* | reopens:
    never.
32. **Event Grid partner topics are not served** — their events come
    from a third-party SaaS provider, which is the network. A
    subscription on one is refused by name. *ground rule* | reopens:
    never.
33. **POSIX ACLs on Azure storage are kept and not evaluated**, so `suoid`
    on a user delegation SAS is refused. An ACL never grants here, where
    Azure lets it help a caller whose roles said no. *by design* | reopens:
    if a design depends on an ACL granting access.
34. **Service control policies, deny assignments, cross-account rules, and
    the organisation and MFA keys are not modelled** — there is no
    organisation, no second account and no MFA here, and no client creates a
    deny assignment. The keys are refused by name. *by design* | reopens: if
    Nimbus ever held more than one account per cloud.
35. **An Azure blob copy finishes at once, and its source must be inside
    this Nimbus** — a client finds it done on the first poll; a source at
    any other host is the network. *ground rule* | reopens: never for the
    source; if a client must see a pending copy, for the rest.
36. **No Azure file share can be mounted**: files are served over REST, with
    no SMB or NFS server, so attributes, permissions, links, NFS shares and
    provisioned throughput are refused by name. *ground rule* | reopens: if
    the standard library gained an SMB or NFS server, or the stdlib-only rule
    were dropped.

---

## 3. Reported and not fixed

Five findings a session surfaced and deliberately left, open as of
2026-12-19. Two are not defects in Nimbus at all and say so.

Closed on 2026-12-18: the restart and readiness tests that failed under
load. Two causes were in Nimbus -- every memory-only process shared one
temporary directory, and an async deployment could start a site stopped
after it read it -- and the rest was the test harness; see ROADMAP's
Shipped entry for 2026-12-18.

Three left on 2026-12-17: a blob lease is classifiable for a SAS, the five
container operations only an account SAS may perform are refused to a service
SAS, and Lease Blob's letters are decided per lease action, which settles the
divergence the third named. See ROADMAP's Shipped entry for 2026-12-17.

1. **`newETag` is `time.Now().UnixNano()`**, so two blobs written in one
   nanosecond bucket share an ETag — verified still true in
   `internal/azure/storage/blobdata.go:206`. Harmless for a client, which
   compares an ETag only between reads of one blob, and it was found by a
   test's own guard rather than by a client. Open, judged not worth a
   change. **No longer true:** `newETag` has added one when the clock has not moved
   since earlier on 2026-12-19. It leaves the count at the next recount.
2. **No Postgres server runs.** A flexible server's
   `fullyQualifiedDomainName` is derived and nothing listens on it, so a
   design's database query cannot be exercised. That is an engine rather
   than a hook, and it is recorded rather than faked. From the NovaBank
   IaC work; in CLAUDE.md.
3. **Windows cannot run two of the checks**, and neither is a Nimbus
   defect. `go test -race` needs cgo and there is no C toolchain, so the
   race leg runs on CI's Linux leg instead. And az 2.92.0 cannot mint a
   queue, table or directory SAS against Nimbus's hostname — every az
   command building a storage *service client* derives the account name
   by splitting the host on `.{service}.core.` — so those three live legs
   were not run there; the layouts are covered on Windows by unit tests
   carrying real az-minted token fixtures, which pass. **Stated as
   verification gaps, not as behaviour.**
4. **A "still unfixed" that had been false for five days.** CLAUDE.md's
   GCE verb-permissions note ended "Still unfixed and recorded:
   `operations/{op}/wait` gives `compute.wait.create` and Cloud Storage's
   `b/{bucket}/iam` gives `storage.iam.list`". Both were fixed on
   2026-12-11, one day after the note was written; the correction landed
   in ROADMAP and nothing propagated it back. Found while measuring this
   page, which is the only reason it surfaced — nothing reads prose. It
   is **fixed in the same commit series as this page**, and listed here
   because the genre is the point: a present-tense "still unfixed" is the
   most perishable sentence a note can carry, and this file is made of
   them.
5. **A queue or a table made on Azure's data plane is not in ARM.** Measured
   on 2026-12-19 with az 2.90.0: one made by `az storage queue create` or `az
   storage table create` is in no ARM list and answers 404 by its ARM name,
   where a container and a file share made that way are in both. So a role
   assignment at such a queue names nothing. One made through ARM is on the
   data plane. The fix is the mirror containers and shares already have.

---

## What is not here

**Shipped work and what each entry leaves out** is in
[ROADMAP.md](ROADMAP.md) under Shipped — 141 entries, each stating its
own gaps. Those per-entry gaps are not counted in the 74: an entry that
works and says what it does not cover is not a shortcoming.

**How CI behaves** — the runner starvation, the Docker Hub auth outage —
is in ROADMAP under "Reading CI". Those are facts about CI, not limits
of Nimbus.

**Claims that turned out to be wrong** are kept, not deleted, in
LIMITATIONS.md's last section. Five were found false in a single audit,
all the same shape: a limitation written in the present tense and then
shipped, or an absent Go *package* read as an absent *capability*.
Finding 4 above is another, and the reclassification of 2026-12-18 found
six more among the Known limits themselves.
