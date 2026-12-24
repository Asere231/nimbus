# Handoff — the AWS tier: SQS, S3, Lambda, CloudWatch Logs, EKS

Written 2026-12-23 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `73c2744`, level with `origin/main`.
- **Commits:**
  - `019c47f`: SQS standard queues
  - `b84adde`: Lambda mappings, asynchronous invocation, settings
  - `082ae40`: CloudWatch Logs regular expressions and wildcard selectors
  - `676b8c8`: S3 settings, CORS, websites
  - `410aa7f`: S3 notifications, access logs, Object Lock, replication, ACLs
  - `21e6cee`: S3 listings
  - `dcaacc5`: EKS node groups, updates, add-ons, Fargate
  - `fcd00f6`: two EKS waits found on a real cluster
  - `fabaff8`: S3 conditional reads
  - `68ba9d3`: Lambda function URLs, and tests for guards that had none
  - `44b2ca0`: what the code review found
  - `ae647c3`: documentation
  - `b3d61a5`: one CI step that expected a legal hold to be refused
  - `d0ecfc7`: one documentation line, about Terraform's `website_endpoint`
  - `ae1f6f1`: EKS node groups keep their order, found by CI
  - `6d81e4f`: a Relay listener leaves the list before its senders are told, found by CI
  - The last commit: this handoff

## What the job was

Bryan set the order of the remaining work on 2026-12-23: Nimbus itself (done), then AWS, and GCP last. This job was the AWS tier: every deferred item of S3, Lambda, CloudWatch Logs and EKS, and S3's access control lists. He approved the plan with one addition, small SQS queues first, because Lambda and S3 needed somewhere to send to.

## What was built

**SQS.** Standard queues with long polling, delays, retention, visibility timeouts, dead-letter queues, batches and queue policies. Messages survive a restart with `--persist`.

**Lambda.**
- An `Event` invocation waits in a queue, is tried again after one minute and after two more, and then goes to a dead-letter queue or a destination (a queue, a function or a bucket). A success can have a destination too.
- An event source mapping filters, bisects, reports failed items, waits for a window, runs in lanes, has an on-failure destination, and retries for as long as AWS does.
- `DryRun` no longer runs the handler. A setting with nothing behind it is refused by name.

**CloudWatch Logs.** `%regex%` in all three kinds of filter pattern and wildcard selectors in JSON ones. An expression is checked against the list on AWS's page first, so what CloudWatch refuses is refused here.

**S3.** CORS, websites, event notifications to queues and functions, access logs, Object Lock, replication, requester pays, and access control lists that decide. Listings page past 1,000 names. Reads honour `If-Match`, `If-None-Match` and the two dates. A part under 5 MiB that is not the last is refused.

**EKS.** A node group's labels, taints and size are real on its nodes. CoreDNS and metrics-server can be installed, configured and removed. A Fargate profile gives the pods it selects to a tainted node of its own. Cluster settings, updates and tags are served.

## Choices that are Nimbus's

- Replication happens before the upload is answered, so a copy is never behind. In AWS it arrives later.
- Access logs are written every five seconds. Lines still waiting when Nimbus is killed are lost; a clean stop writes them.
- Transfer acceleration, metrics, analytics and intelligent tiering are kept, checked and returned, and change nothing. So are EKS control plane logging, secrets encryption, endpoint access and the upgrade policy.
- One Fargate profile is one node, shared by its pods. In AWS each pod has its own.
- kube-proxy and the VPC CNI are a record, because both jobs are part of k3s. Each add-on has one version.
- One Lambda function is one container, so calls at the same moment wait for each other. AWS's runtime emulator exits when it is called twice at once.

## Left out

**Refused by name:**
- SQS: FIFO queues, and the old Query protocol.
- Lambda: SNS and EventBridge destinations, KMS keys, EFS, code signing, active tracing, SnapStart, durable functions, tenancy, managed instances. A mapping reads DynamoDB streams only, so an SQS queue starts no function.
- S3: inventory, MFA delete, customer encryption keys, SNS and EventBridge notifications, event holds, replicating what a bucket already holds, grants to another account.
- EKS: Auto Mode, hybrid nodes, Outposts, IPv6, launch templates, SSH access, node repair, and every other add-on.

**Seen and not served:** CloudWatch metric and subscription filters, Insights queries and deleting one log stream; Lambda runtime-management and recursion settings; EKS version upgrades and pod identity associations. No example needs them. The shipped entries in ROADMAP name most of them.

## Counts

`docs/SHORTCOMINGS.md`: 55 in total, from 63. Deferred work 17, from 25, in 6 areas, from 10. Known limits 36 and findings 2, unchanged: no choice above needed an entry of its own. All the deferred work that is left is GCP's.

## Code review

The review ran twice over the whole diff, about 15,000 added lines, before the documentation. It found 8 faults, all real, all fixed test-first in `44b2ca0`. The tool reports no token cost, so none is given.

1. A bucket's website answered `?versionId=` with an old version, which is another permission than the one it had asked about.
2. A browser's preflight for a presigned URL was refused.
3. An XML document that ended in a newline was refused as malformed.
4. A listing that started at a key inside a folder left the folder out.
5. A permission or a reserved limit set at the same moment as a function's asynchronous settings could erase them.
6. Shutdown wrote the queues and logs before the last event had finished writing to them.
7. An EKS add-on whose configuration the cluster had refused read `ACTIVE` again.
8. A regular expression class holding only an escaped `[` was called empty.

Candidates that turned out not to be bugs were dropped during the review and not listed one by one.

**Found by the live runs and fixed before the review:** two calls to one function at once killed its container; `force_destroy` never ended on a key with a plus sign; a listing over 1,000 names had no next page; S3 reads ignored conditional headers; a function kept its old role's credentials after a change; a published version ran without its layers; the runtime was never told the function's timeout; CoreDNS could not be left out while k3s was still writing its manifest; a second function URL was accepted and changing one lost what it did not name.

## What was checked

- **Tests:** `gofmt` and `go vet` are clean, `go vet` for Windows too. On the final code: all 732 tests of `internal/aws` and all 836 of `internal/azure` under `-race`, and the other Azure packages, the engines, the core and GCP under `-race` too. The remaining Go packages and all 126 UI tests passed after the review's fixes. The tests that need a real Docker daemon were not run on the Mac; CI runs them.
- **Teeth:** every guard in the new files, 959 of them, was given a switch, and the tests were run once with each switched off. Guards no test noticed got a test, or were judged equivalent or unreachable. The code review's fixes were not swept this way; each has a test that failed before its fix.
- **Live, with aws-cli 1.40.33 and aws provider 5.100.0:**
  - SQS with Terraform, planned clean.
  - Lambda: a filtered mapping, retries and destinations. An accepted event survived a restart, was retried and reached its queue. A function URL was created, changed in part and destroyed, with clean plans.
  - S3 with `--enforce-iam`: settings, notifications, logs, locks, ACLs and replication through Terraform, clean plans before and after a restart, and a destroy of keys such as `a+b` and `é/ü`.
  - EKS: a cluster, a node group, a Fargate profile and three add-ons through Terraform (6 resources), changed, planned clean twice and destroyed. On another cluster kubectl showed selected pods on the Fargate node, a privileged one Pending, and CoreDNS moved to the profile.
  - The scripts of six of CI's jobs that use AWS, run here before the push: `iam-enforced` (its AWS steps), `serverless`, `eks`, `irsa`, `url-shortener` and `restart-docker`, and the big-file step of `terraform`. This is what showed that a CI step still expected a legal hold to be refused.
- **The controls are unchanged:** blob put, get and delete, snapshots and leases with az.
- **Not proven live:** an S3 website and CORS in a real browser.

**One mistake to know about.** aws-cli v1 ignores `AWS_ENDPOINT_URL` for SQS, so three SQS commands (GetQueueUrl, SendMessage, ListQueues) went to the real AWS before I noticed. They carried the made-up key `nimbus`, the queue name `q` and the text `hi`. AWS answered `InvalidClientTokenId` to the two whose answer I saw, and nothing was made. Every later `aws sqs` call used `--endpoint-url`, and `docs/CLIENTS.md` and `CLAUDE.md` say why.

## Disk

**10 Gi** free at the start, 5.2 Gi at the lowest, and **6.7 Gi** at the end. My own scratch copies were removed, and `docker volume prune -f` reclaimed 0 B at the end. No container of this job is left. Trash was not emptied; that is Bryan's.

## CI

The run on `6d81e4f` (`51508092769`), which holds all the code and documentation of this job: 30 of 30 jobs passed, `test (macos-latest)` and Windows among them. Nothing was rerun. Two runs before it failed, and each found a real, small fault in Nimbus:

- **`b3d61a5` (`51502784840`), Windows.** Two EKS node groups made in the same tick of Windows' clock had the same time, so the second could be lent the server's node. Each group keeps a number now.
- **`ae1f6f1` (`51505272337`), Ubuntu under `-race`.** A Relay listener that left told its senders before it was off the list, so a sender that tried again at once could be given to it. It was older than this job. A new test failed in 10 of 16 copies run at once before the fix, and in none after.

In both, `test (macos-latest)` was cancelled with 0 steps, the known shortage of runners.

The final message reports the run on the last commit.

## What remains

Nothing that was started is half done. Azure, AWS and Nimbus itself have no deferred work. The last tier is **GCP**: Cloud Run (5), Pub/Sub (4), Cloud Storage (4), GCP OAuth (2), GKE (1), and conditions on bindings under Policy evaluation (1).

`docs/SHORTCOMINGS.md` has the table and `docs/ROADMAP.md`, under Intake, the detail.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space at the start, at each part and at each commit, by the rule in `CLAUDE.md`, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Check that a client's endpoint setting really reaches Nimbus before sending anything that matters. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- When something refused becomes served, look in `.github/workflows/ci.yml` for a step that expects the refusal.
- Run a code review on the whole diff before the push, fix true findings test-first, and report what it found. Look twice.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- When something is built, look for the older ROADMAP entries that list it under "leaves out" and date them.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- A new type needs a badge in its cloud's `types-*.js` and a row in `docs/RESOURCES.md`; tests ask for both.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
