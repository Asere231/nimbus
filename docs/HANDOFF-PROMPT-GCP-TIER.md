# Handoff — the GCP tier: Cloud Run, Pub/Sub, Cloud Storage, KMS, OAuth, GKE and IAM

Written 2026-12-24 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `462df25`, level with `origin/main`.
- **Commits:**
  - `7803969`: policies, public access, signed URLs, invoker checks, service account keys, 28 roles
  - `2dd3b5e`: Cloud Storage preconditions, holds, soft delete, ranges, resumable uploads, lists
  - `cb04411`: conditions on bindings
  - `8110ce0`: Cloud Storage ACLs, copies, lifecycle, notifications, CORS, signed writes
  - `43ff3bf`: Cloud KMS, and encrypted objects
  - `b35bf62`: Pub/Sub
  - `9f4f86b`: impersonation and signing
  - `a7a5fff`: workload identity federation
  - `e1dc1f5`: Cloud Run services
  - `70ee9ca`: Cloud Run jobs
  - `ae8a3a6`: GKE workload identity, and metadata servers in containers
  - `abc361b`: a CI check of workload identity
  - `fe58158`, `12fb34f`, `5c034ea`: what the code review and the live clients found
  - `06f33e7`: a test that did not wait for a container
  - `2dd2e77`: documentation
  - The last commit: this handoff

## What the job was

The last tier of deferred work. After Nimbus itself and AWS, only GCP's 17 items were left: Cloud Run (5), Pub/Sub (4), Cloud Storage (4), GCP OAuth (2), GKE (1) and conditions on bindings (1). Bryan approved a plan of 12 parts, access faults first, with a small Cloud KMS added because customer-managed keys need one.

## What was built

**Access.** A role granted on one service account had replaced the project's whole policy; each policy now stays on its own resource. `publicAccessPrevention` prevents. A signed URL reads only what its account may read. Changing a service account no longer deletes its keys. Conditions on bindings are evaluated.

**Cloud Storage.** Preconditions, holds, retention, soft delete, ACLs, `copyTo`, `rewriteTo`, `moveTo`, lifecycle rules, notifications, CORS, and signed URLs that write.

**Cloud KMS.** Key rings, symmetric software keys, versions, rotation, encrypt and decrypt. An object encrypted with a key cannot be read once the key's version is disabled.

**Pub/Sub.** Filters, ordering keys, retry policies, retention, exactly-once, seek, snapshots, detaching, and ID tokens on a push. A push waits until its endpoint takes it.

**OAuth.** Impersonation, signing as a service account, and workload identity federation with OpenID Connect providers.

**Cloud Run.** Instances between a minimum and a maximum, down to none; concurrency, CPU, memory and time limits; probes, ingress, a URL for each tag; jobs; and `gcloud run deploy`. Cloud Functions have the same settings.

**GKE.** A pod of a cluster with a workload pool has an identity in IAM. Cloud Run services, jobs and functions have a metadata server too.

## Choices that are Nimbus's

Approved with the plan:
- With `--enforce-iam`, a Cloud Run or function URL asked with no token is asked by nobody, so a private one answers 403. The API asked with no token stays unrestricted.
- A tag's URL is `http://{tag}---{service}.run.nimbus.localhost:4703`.
- Federation is OpenID Connect only.

Made while building:
- At most 8 instances of a revision, and 8 tasks of a job, run at once. A minimum above 8 is refused. The last instance goes after five idle minutes.
- A job's task ends when its first container does. Google does not say what ends it.
- 100 ended executions of a job are kept, and only the newest ended one keeps its containers.
- The bytes of an encrypted object are not encrypted on Nimbus's own disk. The key decides who may read.
- Two of Google's pages disagree about deleting a revision that has a tag. The page about rollouts was followed.
- Where no page gives a refusal its status, the status is Nimbus's.

**Kept with no effect:** storage classes and Autoclass, CPU boost, idle CPU, VPC access, the execution environment, a Pub/Sub subscription's expiration policy, and Autopilot, private clusters and release channels.

## Left out

**Refused by name:**
- Pub/Sub: schemas, transforms, BigQuery and Cloud Storage subscriptions.
- Cloud Run: Secret Manager values, Cloud SQL, GCS FUSE and NFS volumes, GPUs, service mesh, IAP, Binary Authorization, building from source.
- Cloud KMS: asymmetric, MAC, raw, imported, HSM and external keys.
- Federation: AWS, SAML and X.509 providers.
- Conditions: tags, access levels, destinations, forwarding rules.
- Cloud Storage: objects over 512 MiB.

**Not served:** soft delete of a bucket itself, managed folders (the list is always empty), Pub/Sub's StreamingPull (gRPC), Cloud Scheduler, and Cloud Logging. A resumable upload does not survive a restart. A tag's hostname does not resolve inside a container.

**Seen and not changed:** `gcloud container clusters create` returns while the cluster still reads `PROVISIONING`.

## Counts

`docs/SHORTCOMINGS.md`: **38** in total, from 55. Deferred work **0**, from 17, in 0 areas, from 6. Known limits 36 and findings 2, unchanged: no choice above needed an entry of its own, since each is in its Shipped entry in ROADMAP. ROADMAP has 192 Shipped entries, from 183.

## Code review

The review looked twice at the whole diff, before the documentation and before the push. With the live runs that went with it, it found 7 faults. All are fixed, each with a test that failed first. The tool reports no token cost, so none is given.

1. **Security.** An old generation of an object was judged by the newest one's ACL, so a public new version opened a private old one.
2. A GKE cluster deleted and made again under one name was not told its metadata names.
3. `moveTo` with a `sourceGeneration` copied first and refused afterwards.
4. gcloud's impersonation was refused for its scope with `--enforce-iam`.
5. `gcloud storage rm -r` removed nothing. This one was older than the job.
6. Terraform's bucket notification was refused for the way it writes the topic.
7. `terraform destroy` of a KMS key failed, because the provider writes the version twice.

**Judged not a bug:**
- Resumable uploads are in memory only.
- An object's file on disk is found by pattern before it is rewritten. The name is a decimal digest, so the pattern can match nothing else. Older than this job.
- An XML write answers `md5=` also for an object with no digest, which none that is written that way is.
- Two Cloud Run services of one name in two regions share a URL; older than this job.
- A notification is refused when Cloud Storage's agent may not publish to the topic, as in Google Cloud.

## What was checked

- **Tests:** `gofmt` and `go vet` are clean, for Windows too in the changed packages. All 526 tests of `internal/gcp` pass, also under `-race`. So do the engines, the core, the command, AWS (without `-race`) and all 126 UI tests. The Azure tests were last run for part 9 (836 passed); CI runs them all.
- **One flaky test was mine:** `TestWhatAJobRequestSays` failed in 78 of 600 runs because it did not wait for a container. It waits now, and failed in none of 600.
- **Teeth:** the guards in the new code were switched off one at a time while the tests ran, on a small copy of the tree. Those that no test noticed got a test, or were judged equivalent.
- **Live, with gcloud 592.0.0:** Cloud Run deploys, tags, traffic, scaling, timeouts, a memory kill, probes, several containers, h2c and jobs; KMS keys, an encrypted bucket that cannot be read while its key is disabled; copies, versions and `rm -r`; impersonation refused and then allowed; a filtered subscription; and a GKE cluster made, deleted and made again, whose pod had its identity both times.
- **Live, with Terraform and google provider 6.50.0:** 16 resources applied, a clean plan, all destroyed. Earlier parts had runs of their own.
- **The controls are unchanged:** blob put, get and delete, snapshots and leases with az.
- **Nothing reached Google:** gcloud and Terraform ran behind a proxy address where nothing listens, so only Nimbus could answer.

## Disk

**9.4 Gi** free at the start, 5.1 Gi at the lowest, and **9.4 Gi** at the end. `docker volume prune -f` reclaimed 0 B at the end. No container of this job is left. Trash was not emptied; that is Bryan's.

## CI

The run on `2dd2e77` (`51609731213`), which holds all the code and documentation of this job: 29 of 30 jobs passed, Windows among them. `test (macos-latest)` was cancelled with 0 steps, the known shortage of runners. It was rerun alone and cancelled with 0 steps again, so on that commit no macOS runner has run the tests. They pass on this Mac.

The final message reports the run on the last commit.

## What remains

No deferred work is left on any cloud. What stays on the page is 36 decisions, each with the condition that would reopen it, and 2 findings: no Postgres server runs, and two checks cannot run on Windows.

Bryan has set aside three things, which are not to be started without him: the visualizer redesign (on Windows), a Postgres engine, and the WAF and Fraud decisions.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space at the start, at each part and at each commit, by the rule in `CLAUDE.md`, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Set `HTTPS_PROXY=http://127.0.0.1:9` around gcloud and Terraform for GCP, so that no call can leave the machine, and never run `gcloud run services logs read`. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- When something refused becomes served, look in `.github/workflows/ci.yml` for a step that expects the refusal.
- Run a code review on the whole diff before the push, fix true findings test-first, and report what it found. Look twice.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new type needs a badge in its cloud's `types-*.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- If work is deferred again, give its area a row in SHORTCOMINGS' table (`| **Area** | items | what |`) and change the totals and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
