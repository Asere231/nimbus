# Roadmap

**What "finished" means: the enterprise offline contract.** Nimbus is a
lab for running study designs' infrastructure-as-code locally, at work,
with no network, and it is judged against five points. **Offline always**
-- no code path reaches a real cloud or a network it does not control, and
DNS suffixes stay on `*.nimbus.localhost`. **Coverage follows the study
designs, not the service catalogue** -- a type is built because a design
needs it, not because a cloud has it. **Terraform tells the truth across
a restart** -- apply, restart Nimbus, and the resource still WORKS, with a
clean `plan -detailed-exitcode` as the assertion. **A missing type gets a
bounded intake**, not an open-ended backlog. **The documentation matches
reality** -- a claim with no test behind it drifts, and an expired claim
is a defect.

"Later", at the end of this file, is sorted against that contract into
three subsections: **198 entries under Shipped** (each saying what it
leaves out), **31 Known limits** (deliberate, each with its reason) and
**1 under Intake**, the list of residual gaps inside shipped
entries and of unbuilt work. **Intake is built only when a study design needs one of
them.** It is not a backlog to grind through, and an empty-looking
milestone is not a reason to start on it.

[SHORTCOMINGS.md](SHORTCOMINGS.md) indexes all three of those against
`LIMITATIONS.md` in one place, with a count, and adds for every Known
limit the condition that would reopen it -- which no entry here states.

**Terraform tells the truth, last re-measured 2026-12-08.** The whole
NovaBank IaC -- 40 resources, `us-a` and `eu-a` -- applied, re-planned
with no diff, survived a `--persist` restart with the Key Vault, queue and
function still working, and destroyed to nothing, on macOS against the
current `main`. See `docs/CHANGELOG.md` for the numbers. **The Windows
leg of that same run passed too, on 2026-12-08**, against the same
commit: both regions, 40 added and 40 destroyed each, both post-restart
plans clean, and the Key Vault, queue and function all still working. So
the contract item holds on both platforms the project is driven from. The
Terraform code was verified byte-identical to the Mac copy by git blob
hash before the run, and no Nimbus or IaC change was needed. The one
defect that leg turned up was in the test suite rather than the server --
OpenSSH wrote a real file named `NUL` wherever a test asked it to discard
a host key -- and it is fixed: one code path on all three platforms, with
three guards behind it.

**Nimbus was tested end to end as it is actually used, Mac on 2026-12-16
and Windows the same day**, before the shortcomings page is written. Both
halves passed the acceptance contract: the whole NovaBank IaC `us-a`
applied, re-planned clean, survived a `--persist` restart, re-planned
clean and destroyed to nothing (40 and 40), and one example per other
cloud -- `aws-serverless`, whose Lambda really ran and wrote through
Nimbus's own DynamoDB, and `gcp-run-pubsub`, whose service answered 200
from its container -- applied, re-planned clean and destroyed. The
Windows leg ran against **az 2.92.0, aws-cli 2.40.0 and Docker Desktop
4.99.0** where the Mac had 2.90.0, 1.40.33 and 4.98.0, which is most of
the point of running it twice. Offline was judged on Nimbus's own sockets
rather than asserted: 26,326 samples over the whole session, every peer
loopback, **zero UDP** so no DNS query was made, and nothing on 53, 80 or
443. `-race` did not run on Windows -- it needs cgo and there is no gcc
-- which is expected there and is what CI's Linux leg covers.

**Three defects came out of it, and all three are now fixed.** The Mac found
`az functionapp show` crashing on a site whose `properties.sku` was
missing, because `az functionapp create` sends `serverFarmId` as a bare
plan NAME where `az webapp create` and azurerm send a full ARM id; fixed
in `b860a91` and re-proven on Windows, where the bare name now resolves
and both site kinds report their plan's tier. Windows found `x-ms-tags`
accepted with 201 and discarded by Put Blob and Put Block List, so `az
storage blob upload --tags` exited 0 and stored no tags at all -- fixed,
with the header now honoured by every operation Microsoft lists it for
that Nimbus serves. **The third was an ACCOUNT SAS refused on the
queue and table services**, and it was not one defect but FOUR -- fixed on
2026-12-16, with two more found in the same sweep. An az-minted token
carrying `ss=q&srt=sco` was judged as a queue SERVICE SAS -- measured, 403
`AuthenticationFailed` naming `Layout queue/2015-04-05` -- because in
`sas.go` the `svc == ServiceQueue || svc == ServiceTable` case preceded the
`hasAcct` case, and its own comment claimed the account case was "above"
when it was below. The identical token shape worked on blob (200), which
is the control, and the comment that misdescribed the ordering is why it
survived. **Reordering the switch alone would have fixed none of the
rest**: `sasForbidden` marked Microsoft's "a service SAS can't grant
access to" list as a permission set no token can hold and `checkPermission`
refused it without regard to the token's KIND, so an account SAS -- which
may do every one of them -- was refused by a message telling it to use an
account SAS; every queue and table operation carried resource type `'c'`,
never exercised because only an account SAS reads the level, so List Queues
was not service-level and a message was not object-level; and Get and Set
Service Properties were unclassifiable on both services, so the document
Nimbus serves was reachable by no SAS at all. The sweep then found Create
Container refusing `--permissions w` where Microsoft's row reads
"Create(c) or Write (w)", and Lease Container unclassifiable, so it was
refused to every SAS including the account one that may perform it. All six
are fixed and proven live with az-minted tokens; two further residuals the
same sweep turned up are under Intake rather than fixed, because tightening
or widening them was outside what was approved.

**Three live checks could not be run on Windows at all, and the refusal
is CLIENT-side.** az 2.92.0 cannot mint a queue service SAS, a table
service SAS or a directory SAS against Nimbus's hostname: every az
command that builds a storage *service client* derives the account name
by splitting the host on `.{service}.core.`, and
`ste2ewin.queue.storage.nimbus.localhost` has no `.core.` in it, so it
fails with `Unable to determine account name for shared key credential`
before any request is sent -- with the account name and key passed
explicitly and with nothing in the environment. The same az has no
`az storage blob tag` subgroup and no blob `filter` command either, where
the Mac's 2.90.0 had both, so blob tags were driven over REST with
az-minted SAS instead. Those layouts are still covered on Windows by the
unit tests that carry real az-minted token fixtures, which pass; what is
missing is the live leg, and that is worth knowing before anyone reads a
missing Windows measurement as a server gap.

**No milestone is current.** The next one starts from Intake, when a
study design needs something there -- not before.

**0.29.0 is Milestone 28: the enterprise offline contract, and it is
done.** Four gaps where Nimbus accepted something and then quietly did
nothing with it. A persisted store written before Milestone 18 could let a LEGACY
filename outvote the encoded file that replaced it, because both decode
to the same key and the winner was whichever the directory walk reached
last -- measured as a write that was silently served back as its
predecessor. A Log Analytics workspace had exactly ONE way in, so the
documented Data Collector API, a diagnostic setting and the AKS
monitoring add-on all recorded nothing and a query came back empty, which
is indistinguishable from "nothing has been logged yet". And Azure
Functions could not run a TIMER or QUEUE trigger: both are built on
storage, and the listener takes a blob LEASE for its singleton lock,
which Nimbus had no implementation of at all. And the fourth, found while
closing out: after a storage outage the Functions host shuts itself down
and exits 0, expecting the platform to restart it, and Nimbus ran it with
no restart policy -- so a function app could sit Exited while it read back
clean. All four fixed and measured against real clients. CI asserts the
timer and queue triggers fire, and that the timer KEEPS firing across a
restart, which is the bug that got through once. "Later" was then sorted
against the contract, as the head of this file describes.

**0.28.0 is Milestone 27: registry credentials decide.** `docker login`
succeeds with the right password and an anonymous pull is refused, with
the EKS Pod Identity Webhook and a real PKCS#12 certificate secret
alongside. The release shipped without a number, which is what let this
file and `docs/CHANGELOG.md` disagree about whether M27 existed -- the
roadmap had no "Milestone 27" string in it anywhere. Named in Milestone
28, along with the rule that follows: NAME the milestone in the
changelog's prose, because the minor version stopped tracking the
milestone number at 0.25.0 and cannot be relied on to say which one it
was.

**0.27.0 is Milestone 26: GCP speaks OAuth, and the signature decides.** A
service-account key Nimbus issued signs a JWT assertion; Nimbus verifies it
against the public half it kept and mints an opaque `ya29.` access token;
and that token is subject to the service account's IAM bindings. Code
running inside Nimbus gets a token from the GCE metadata server with no key
file at all. Proven with real `gcloud` and the real provider: a forged key
is refused, a `compute.viewer` token lists networks and cannot create one,
and an identity token minted inside a container verifies against the JWKS
Nimbus publishes.

**Every cloud's credentials now decide something.** Azure enforces a SAS
(M22), AWS verifies a projected service-account token (M25), GCP verifies a
service-account assertion (M26). That was the last place a credential was
taken purely on faith, and it closes the comparison this project exists to
make.

**0.26.0 is Milestone 25: a pod gets AWS credentials from its Kubernetes
service account, and the signature decides.** An EKS cluster has an OIDC
issuer served over TLS; its API server signs projected tokens with a key
Nimbus publishes as a JWKS; and `sts:AssumeRoleWithWebIdentity` verifies
one before handing out credentials, so a forged token is refused here
exactly as it would be in real AWS. Proven on macOS with Docker, and
exercised in CI on Linux every push: the pod reports its role, reads the bucket its role grants, and
is refused the one it does not, with `--enforce-iam` on.

**Milestone 26 is done.** Prompt in `docs/prompts/m26-gcp-oauth.md`.

**Milestone 27 has no prompt file**, and one is deliberately not written
after the fact. M25 and M26 each have the prompt that drove them; M27's
work was done and released without a number, so no prompt was ever filed,
and composing one now would be inventing a document that did not exist.
What M27 did is in `docs/CHANGELOG.md` under 0.28.0, which is the record
that is real. Milestone 28's prompts are
`docs/prompts/m28-enterprise-offline-contract.md` and the per-entry
triage beside it.

What is NOT in it, and why. **`gcloud auth login` is out of reach and
always will be**: it needs a browser and a round trip to real Google.
`gcloud auth activate-service-account --key-file` is the offline path, and
it is what the example uses. **Scopes DECIDE since 2026-12-08**, under
`--enforce-iam`: a token carries the scopes it was minted with, the
metadata server reports them, and a request outside them is refused
naming the scope set. Additive, as OAuth is -- any scope that permits the
permission is enough, an unknown scope grants nothing and an empty set
grants nothing, which is what a real GCE instance with no scopes can do.
The table is keyed on Google's own scope list with each scope's published
description beside it, because that page states no scope-to-permission
rule, so the derivation is ours and has to stay auditable. What a fuller
table would still drift the
way this project's other hand-maintained tables have, and every real
client asks for `cloud-platform` anyway, so it would mostly be a no-op
that looked like a feature. **Impersonation (`generateAccessToken`) and
workload identity federation** were left out then: WIF's credential
config is a different file format that had not been measured, and an
unmeasured unknown inside a milestone is how one stops finishing. Both were
built on 2026-12-24.

**0.25.0 cleared the "Later" backlog of everything that was not a milestone
in its own right.**

Done in 0.25.0, newest first: **CloudWatch filter patterns and retention**;
a **combined CA bundle** so `az` can reach Nimbus and the internet at once;
**S3 lifecycle rules** (whose apply used to fail outright); **nested ARM
deployments**; **DynamoDB TTL**; **ghost bodies in the plan overlay**;
**Lambda event source mappings**, so a DynamoDB stream really invokes a
function; the plan overlay's type tables, which had never worked for GCP at
all; ARM deployments at **subscription scope**; **DynamoDB streams**;
**Lambda published versions and aliases**; **object versioning as a real
history in both S3 and Cloud Storage**; **presigned-URL expiry and
identity**; and a GCP role catalogue that no longer grants `setIamPolicy`
by accident.

Five stale claims in this file were corrected along the way, every one of
them a sentence nobody had read because nothing failed.

**Milestone 25 is done.** Prompt in
`docs/prompts/m25-eks-irsa.md`. Both owner decisions were taken: the issuer
has AWS's own TLS listener (`--aws-tls-port`, 4704), because
`data.tls_certificate` refuses an `http://` url and AWS is served over
plain HTTP by design; and the pod end is wired, not just the control
plane.

Built and measured: the OIDC discovery document and JWKS, the
`aws_iam_openid_connect_provider` resource, `Federated` principals and
`<issuer>:sub`/`:aud` conditions in a trust policy,
`sts:AssumeRoleWithWebIdentity` verifying RS256 against the published key,
and the k3s arguments that make a cluster sign with it. Proven with the
real `aws` CLI by minting a token with that key and presenting it
unsigned: credentials come back, they resolve to the ROLE, the granted
bucket reads and the other is refused naming `s3:GetObject`, and a wrong
subject, a wrong audience and a tampered signature are each refused for
their own reason. And then with a real pod in a real k3s cluster, where
boto3 -- given no credentials at all, finding only `AWS_ROLE_ARN` and the
projected token file -- did the same. CI runs that every push.

**Nimbus runs the EKS Pod Identity Webhook.** A pod that declares nothing
but a service account name gets AWS credentials: the webhook injects the
projected-token volume, its mount and `AWS_ROLE_ARN`,
`AWS_WEB_IDENTITY_TOKEN_FILE` and `AWS_STS_REGIONAL_ENDPOINTS` into any
pod whose service account carries the `eks.amazonaws.com/role-arn`
annotation. A pod that declares them itself still works and is the
CONTROL in `examples/terraform/aws-irsa/verify.sh`, which exercises both
paths -- so the mechanism is proven with and without the convenience. An
`AWS_ROLE_ARN` a container already has is left alone, as real EKS leaves
it, or a pod written before the webhook existed would silently start
assuming a different role.

**Registry authentication DECIDES**, since 0.28.0: the registry runs with
`REGISTRY_AUTH=token` against a realm Nimbus serves, verifying RS256 JWTs
it signs. An anonymous pull and a wrong password are both refused. What
stays closed is the htpasswd route (bcrypt-only, and the stdlib has no
bcrypt), and `admin_enabled = false` is still deliberately not refused.
This paragraph used to say the whole thing was "deliberately skipped",
which was true when written and false the moment 0.28.0 shipped.

Milestone 24 is done: **all three clouds run code.** Cloud Functions Gen 2
applies, `curl` of its URL returns what the handler returned, the plan is
clean, it survives a restart still answering, and the destroy leaves no
container and no image. `gcloud functions deploy --gen2` works too, with
nothing leaving the machine.

The three clouds turn out to have three completely different answers to
one problem, which is most of why this project exists:

| | how the handler is run |
|---|---|
| **Lambda** | the base image ships the Runtime Interface Emulator; the code is MOUNTED into somebody else's runtime |
| **Azure Functions** | a .NET host negotiates with a language worker over gRPC, and finds nothing in a bind mount — the code must be BAKED IN |
| **Cloud Functions** | the contract is a LIBRARY the code brings, served by an ordinary HTTP server reading `$PORT` |

The third asks the least of the platform, which is why it runs on the
same `run` engine as Cloud Run and Azure Container Apps, unchanged.

Two clients were needed again, as they were for Key Vault. The provider
exercises the resource; `gcloud` exercises the service, and it needed
four endpoints the provider never asks for — including two that were
silently reaching the **real Google** until `nimbus gcp register` pointed
them at Nimbus.

## Phase 1 — Azure

| # | Milestone | Done when |
|---|---|---|
| 1 | ~~**ARM core + visualizer** (scaffold)~~ **done** | `azure-basic` applies and destroys on Mac; graph and feed update live |
| 2 | ~~**Storage data plane** (Blob, Queue, Table)~~ **done** | `azurerm_storage_account` + container + blob apply; `az storage blob upload` works; files visible in the inspector |
| 3 | ~~**AKS on k3s** (Docker)~~ **done** | `azurerm_kubernetes_cluster` creates a k3s container; `kube_config` output works with `kubectl`; pods and services appear under the cluster in the graph |
| 4 | ~~**Identity and secrets**: Key Vault secrets, managed identities, ACR on `registry:2`, Log Analytics stub~~ **done** | An app on AKS pulls an image from the emulated ACR and reads a Key Vault secret |
| 5 | ~~**Breadth**: spec-driven defaults from `azure-rest-api-specs`, ARM/Bicep deployments, `az` CLI as a custom cloud~~ **done** | `az group create` and a Bicep deployment work; 50+ resource types round-trip in Terraform |
| 6 | ~~**Visualizer v2**: apply timeline, plan/diff view, Kubernetes view, export diagram as SVG/PNG~~ **done** | A `terraform apply` can be replayed step by step in the UI |

## Phase 2 — AWS (port 4702)

| # | Milestone | Done when |
|---|---|---|
| 7 | ~~Core: SigV4-tolerant auth, STS, IAM, S3, VPC/EC2 networking~~ **done** | The `aws` provider creates a VPC, subnets and an S3 bucket via `endpoints {}` overrides |
| 8 | ~~EKS on k3s, Lambda in Docker, DynamoDB on a local store~~ **done** | An EKS cluster is reachable with `kubectl` |

## Phase 3 — GCP (port 4703)

| # | Milestone | Done when |
|---|---|---|
| 9 | ~~Core: OAuth, Resource Manager projects, Compute networks, GCS~~ **done** | The `google` provider creates a VPC and a bucket via `*_custom_endpoint` settings |
| 10 | ~~GKE on k3s, Pub/Sub, Cloud Run in Docker~~ **done** | A GKE cluster is reachable with `kubectl` |

## Phase 4 — making it functional

| # | Milestone | Done when |
|---|---|---|
| 11 | ~~**Compute instances** on a new `vm` engine, all three clouds~~ **done** | `nimbus ssh` into an instance Terraform created, and its boot-script output is in the console log |
| 12 | ~~**Correctness pass**: AKS node resource group, namespaces, S3 multipart, the feed after a restart~~ **done** | A >8 MB `aws s3 cp` round-trips byte for byte, a destroy leaves no `MC_*` group, and a pod outside `default` is drawn |
| 13 | ~~**Authorization core + AWS IAM**, opt-in via `--enforce-iam`~~ **done** | An apply fails with a legible `AccessDenied` and succeeds once the policy grants the action |
| 14 | ~~**Azure RBAC, GCP IAM, and explaining a decision**~~ **done** | The inspector says why the current principal is allowed or denied, on all three clouds |

Milestone 11 is first because it is the clearest gap and the `vm` engine
follows a pattern that has now worked twice (`k3s`, `run`). Authorization
comes last because it is the largest, and because refusing access is easier
to demonstrate once there are instances to refuse it to.

- `examples/terraform/aws-instance`, `gcp-instance` and `azure-vm` each boot a
  real container: an EC2 instance on the lifecycle states the provider waits
  for, a GCE instance whose image comes from `debian-cloud/debian-12` and
  really runs Debian, and an Azure VM that provisions asynchronously so the
  apply does not finish before the machine is up. All three apply, plan clean,
  stop and start keeping their filesystem, and destroy leaving no containers.
  `nimbus ssh NAME` gives a shell on any of them without knowing which cloud.

- Milestone 12 was the correctness pass, and one of its four defects turned
  out not to exist: the k3s watcher had never filtered to `default`, so a
  custom namespace already appeared — proven on all three clouds and now
  covered by tests, with the stale claim corrected here and in CLAUDE.md.
  The other three were real. The AKS node resource group now dies with its
  cluster; S3 multipart upload works, and implementing it uncovered a worse
  bug on the DOWNLOAD side, where ignoring `Range` while advertising
  `Accept-Ranges` silently corrupted every large file; and the activity feed
  is seeded from the journal, so it no longer claims nothing has happened
  after a restart.

- Milestone 13 turned the project's most-repeated limitation into a
  feature: `internal/authz` decides whether a request is allowed and knows
  no cloud's policy language, and AWS IAM compiles its documents down to
  it. Behind `--enforce-iam`, an apply now fails with a legible
  `AccessDenied` naming the action, the principal and the statement that
  decided, and succeeds once the policy grants it — both directions proven
  in `examples/terraform/aws-iam-enforced` and in CI. The flag costs
  nothing when off, and nothing when on either: an unmapped caller is the
  account root, so `aws-basic` applies, plans clean and destroys against an
  enforcing server unchanged. Measured along the way: a denied read fails a
  plan rather than being mistaken for a missing object, which is what made
  enforcement safe to build at all.

- Milestone 14 finished authorization. Azure RBAC and GCP IAM now run on
  the engine Milestone 13 built — which needed **no change** for either,
  the question M13 left open. `examples/terraform/azure-rbac-enforced`
  proves scope inheritance: a role assignment made at a resource group
  governs a VNet created inside it, and the app module's second apply
  succeeds with no change to its own configuration, because what changed
  was the permission. `examples/terraform/gcp-iam-enforced` does the same
  for a bucket through a project-level binding. The inspector explains, for
  any selected resource, which of that type's actions the principal may
  perform and which rule decided; `nimbus can ACTION RESOURCE` asks the
  same endpoint, so the answer cannot drift from the behaviour. All three
  clouds enforce in ONE process, verified against `examples/multicloud`
  with the flag on.

## Phase 5 — finishing what is started

| # | Milestone | Done when |
|---|---|---|
| 15 | ~~**Finishing Azure**: Container Apps on the `run` engine, Log Analytics that ingests and queries~~ **done** | `curl` reaches a container Terraform created, and its stdout comes back out of a Log Analytics query |
| 16 | ~~**A network view for AWS and GCP**~~ **done** | An EC2 and a GCE instance each appear in the subnet they belong to |
| 17 | ~~**Resource-level policies**~~ **done** | A principal reads a bucket ONLY because of the bucket policy, and an explicit deny in it wins |
| 18 | ~~**Windows, properly**~~ **done** | Terraform, a data plane and a container all work on Windows, and what is different is written down |
| 19 | ~~**Surviving a restart**~~ **done** | CI applies, restarts Nimbus, and proves the resource still WORKS — then destroys it with nothing left behind |
| 20 | ~~**Azure Functions**~~ **done** | `curl` of a function app's hostname returns what the handler returned, and the host's own log records the invocation |

Milestone 15 was first because Azure was the one cloud that could not run
code, and it was indeed the cheapest: `internal/engines/run` already did
the work and Azure simply was not using it, and
`microsoft.app/containerapps` was already in the spec table with
`ingress.fqdn` declared and unfilled.

- `examples/terraform/azure-containerapp` runs a real container on Azure:
  an image pulled, a container started, and `curl` against the FQDN from
  the output returning what it serves — through Nimbus, so the request is
  in the activity feed. Applies, plans clean, destroys, leaves nothing.
  Its console lands in the Log Analytics workspace its environment names,
  and `az monitor log-analytics query` returns the rows: a workspace is no
  longer a shell whose comment said queries "would find nothing".
  Measured along the way: azurerm polls the RESOURCE for a container app
  rather than an operation, which is GKE's behaviour and the opposite of
  Cloud Run's.

- The network view draws all three clouds. One drawing, one layout, and a
  `NETWORK` descriptor per cloud saying which type is a network, which is
  a subnet, how a subnet names its network, what hangs off it and how to
  reach an instance's subnet — the same dispatch `identityLinks` already
  used. Verified against real applies rather than the fixture:
  `aws-basic` draws a VPC with its CIDR and region, both subnets and the
  route table associated with the public one; `gcp-basic` draws a
  custom-mode network with no CIDR and no per-subnet chips, because a GCP
  firewall attaches to the network and matches on tags; `aws-instance`
  draws the EC2 instance inside `nimbus-instance-a`, which is the thing
  the milestone existed for. `network.js` is off the Azure exemption list
  in `test/ui/clouds.test.js`, so a single cloud's type name left in the
  shared drawing now fails the build — and that guard grew a GCP arm,
  which it had never had.

- `examples/terraform/aws-bucket-policy-enforced` proves the half
  identity-based evaluation could not express: a role whose own policy
  grants nothing but `sts:GetCallerIdentity` reads an object, and the
  only reason is the bucket's policy. An explicit `Deny` in that policy
  beats an `Allow` in the caller's own; `Principal: "*"` makes the bucket
  readable with no credentials at all (`aws --no-sign-request`), and
  `restrict_public_buckets` takes that away while the policy still says
  `*` — which the visualizer's "Public" badge follows, because the badge
  is derived by the evaluator rather than read off the document.
  `examples/terraform/gcp-iam-enforced` grows a member granted only by a
  bucket's own IAM policy, and `azure-rbac-enforced` a secret readable
  only with "Key Vault Secrets User". All measured against aws 5.100.0,
  google 6.50.0 and azurerm 4.x.

## Phase 6 — the clouds, as an enterprise would use them

These seven were closed in prose and in `docs/CHANGELOG.md` and never got
a table row, which is how Milestone 27 came to be shipped without a
number -- the roadmap had no "Milestone 27" string in it at all while
0.28.0 was already released. The rows exist now so that the table is the
place to look.

| # | Milestone | Done when |
|---|---|---|
| 21 | ~~**Apple Silicon and macOS, actually run**~~ **done** | Everything Milestones 18–20 built on one Windows machine is driven from a Mac, and what differs is written down |
| 22 | ~~**A Shared Access Signature that decides**~~ **done** | A token `az` generated is honoured, one with a changed character is refused, and an anonymous request to a private container is refused |
| 23 | ~~**A Key Vault that does cryptography**~~ **done** | `az keyvault key sign` round-trips through Nimbus, and a certificate's secret is a PKCS#12 `openssl` can read |
| 24 | ~~**GCP runs code**~~ **done** | A Cloud Functions Gen 2 function deployed by Terraform answers, so all three clouds run code |
| 25 | ~~**EKS OIDC and IRSA**~~ **done** | A pod holding only a service-account token calls AWS as its role, and is refused what the role may not do |
| 26 | ~~**GCP speaks OAuth**~~ **done** | `gcloud` and Terraform authenticate with a Nimbus-issued service-account key, and a forged key is refused |
| 27 | ~~**Registry credentials decide**~~ **done** | `docker login` succeeds with the right password and an anonymous pull is refused, with the EKS Pod Identity Webhook and a real PKCS#12 certificate secret alongside |
| 28 | ~~**The enterprise offline contract**~~ **done** | A stale persisted filename cannot outvote the file that replaced it; a Log Analytics workspace is filled by all three of its sources; timer and queue triggers fire, and the timer keeps firing across a restart; and "Later" is sorted into Shipped, Known limits and Intake |

Milestone 23 is the one worth reading the changelog entry for: three
milestones shipped in one release (0.23.0), which is why 0.21.0 and
0.22.0 do not exist, and the version has carried a one-ahead offset ever
since 0.25.0 -- a release of backlog items rather than a milestone. The
rule that follows from it is in CLAUDE.md: NAME the milestone in the
changelog's prose, because the number cannot be relied on to say which
one it was.

## Design decisions still open

None. Both entries that stood here were DECIDED and never struck off --
found in Milestone 21 by someone asking "is there anything else?", which
is the only thing that ever finds these. Recorded rather than silently
deleted, because the decisions themselves are worth knowing:

- **Data-plane DNS (M2) is settled: there is none, and none is needed.**
  Nested `*.localhost` names resolve to loopback on macOS and Windows with
  nothing installed, so `nimbus dns` was never built and must not be. See
  CLAUDE.md's protocol facts; proven end to end on Windows in Milestone 18
  and on macOS in Milestone 21.
- **Engine lifecycle (M3) is settled by `--persist`.** Containers survive a
  stop when it is set and are torn down when it is not. Milestone 18 pinned
  the half that was genuinely wrong: `--persist` is about SHUTDOWN, not
  about delete, so a destroyed resource always loses its container.

## Left to confirm

Nothing. The two entries below were settled and are kept as the record of
how; the Key Vault SDK harness moved to Intake (and was then built) and the two deliberate
test-coverage exceptions (`examples/multicloud`, the Docker-stopped path)
moved to Known limits in Milestone 28.

- ~~**`az bicep install` needs a shell without `REQUESTS_CA_BUNDLE`** set~~ --
  **confirmed stale, and corrected.** It needs a shell without a bundle that
  trusts ONLY the Nimbus CA, which is a different claim: `nimbus az register`
  writes a COMBINED bundle, and with that set `az` reaches the internet
  normally. Measured both ways on macOS with az 2.90.0, by a fetch that really
  leaves the machine (`az bicep list-versions`, which reads aka.ms):
  the combined bundle lists the versions, and the Nimbus CA alone fails with
  `CERTIFICATE_VERIFY_FAILED ... self-signed certificate in certificate
  chain`. The combined-bundle entry under Later, Shipped, is the one that
  survives. `main.json` is the compiler's own output either way.
- **Windows is no longer the gap to trust least** — Milestone 18 ran it. What
  was exercised there, on Windows 11 Home with Terraform 1.17.1, azurerm 4.x,
  aws 5.100.0, az 2.92.0, aws-cli **2**.40.0 and Docker Desktop 29.9.3:
  `azure-basic`, `aws-basic`, `gcp-basic`, `azure-storage`, `aws-serverless`,
  `azure-containerapp`, `aws-eks` and `aws-instance` all apply, plan clean
  (`-detailed-exitcode` = 0) and destroy; `az` registers through
  `nimbus az register --run` and drives the blob data plane; `kubectl` reaches
  an EKS cluster through the token webhook; `nimbus ssh` works from Git Bash,
  PowerShell and cmd.exe. `nimbus cert`'s `CurrentUser\Root` advice is
  verified rather than assumed.
  `gcloud` works too, after `nimbus gcp register --run`, and the
  visualizer's 109 `node --test` cases pass there. gcloud found a real gap
  nothing else had: `compute networks subnets list` — without the
  `--regions` that `docs/GCLOUD.md` documents — reads the AGGREGATED
  collection, which was implemented for instances only.
  Since then, also verified on Windows: **all four `--enforce-iam`
  examples**, including `azure-rbac-enforced`'s full five-step sequence —
  the app module denied with `AuthorizationFailed`, granted from the
  platform module, then succeeding with no change to its own configuration;
  **`az deployment`** with a real local Bicep compile (az 2.92.0, Bicep
  0.49.2), outputs resolving and a second what-if reporting `NoChange` for
  every resource; and **`gcp-gke`**, where `nimbus gcp kubeconfig` wrote a
  config `kubectl` used to see both nodes Ready.
  Also verified: **`azure-aks`** — applies, the kubeconfig Terraform writes
  drives `kubectl get nodes` to two Ready nodes, destroys clean; and the
  **`test/storage-sdk` Python harness**, which passes in full against
  Python 3.15 and the pinned Azure SDKs — blob including a 2 MB block
  upload, a ranged read and metadata casing, queue including visibility
  timeouts and pop receipts, and table including an OData filter and a
  merge. Note `run.sh` is **Unix-only** (`$VENV/bin/python`); on Windows a
  venv puts the interpreter in `Scripts/`, so run `check.py` directly:
  `.venv/Scripts/python.exe check.py --account stnimbusdata`.
  **Interactive `nimbus ssh` works on Windows**, run by hand from
  PowerShell because a TTY cannot be driven by a tool: the shell opens on
  the container, Ctrl+C interrupts both at the bare prompt and during a
  `sleep` without killing the terminal, and `exit` returns cleanly. Arrow
  keys were not checked and are not a Nimbus property anyway — alpine's
  busybox `sh` has no line editing compiled in.
  **`az aks get-credentials` works** — the earlier failures were a wrong
  resource group guessed by hand, not a bug; `az aks list` names it.
  **`azure-app` works too, and found a real Windows bug**: its push
  provisioner was a two-line `local-exec`, whose default interpreter is
  `/bin/sh -c` on Unix but `cmd /C` on Windows, where a NEWLINE ends the
  command. So `docker tag` ran, `docker push` silently did not, the
  provisioner reported success, and the failure surfaced minutes later and
  somewhere else as a pod in `ImagePullBackOff` with `localhost:5001/app:v1:
  not found`. Joined with `&&` on one line, which both interpreters
  understand, the whole chain works: image pushed to the emulated ACR, k3s
  pulling it through the containerd mirror, pod `Running`, and
  `DB_PASSWORD=hunter2` in its environment read from the emulated Key Vault.
  **Every item on the Windows list has now been run.**

## Later




Everything not built into a milestone, in three subsections, because that
is what this section holds -- and for a long time it held them mixed,
under bold titles a reader took as "missing" when several begin "X
works". It was triaged entry by entry in Milestone 28
(`docs/prompts/m28-triage-report.md` is the per-entry classification and
the record of the reasoning), and regrouped here the same milestone.

- **Shipped, with what it leaves out** -- behaviour that exists, usually
  with the measurement that proved it and the residual gap beside it.
- **Known limits** -- decided against, each with a reason that still
  holds: not buildable offline, a client's bug, or a refusal better than
  anything that could be faked. Not a backlog: nothing waits on them.
- **Intake** -- bounded work that is not built, plus a list of the
  residual gaps inside shipped entries. **Built only when a study design
  needs one**, by the contract at the top of this file; not a queue to
  grind through.

**Nothing here is a promise, and an entry can expire.** Two did in
Milestone 28 alone -- Azure Functions on Apple Silicon, and `az bicep
install` needing a shell without `REQUESTS_CA_BUNDLE` -- so a "cannot" in
this file is worth re-measuring before it is believed, including ours.
`docs/LIMITATIONS.md` makes the same point about itself.

### Shipped, with what it leaves out

- **The visualizer: a map of the whole empire, and the system namespaces
  (2026-12-24).** The page opens on a map of all three clouds as one Byzantine
  empire: a subscription, account or project is a city, a network its walls, a
  subnet a district and a resource a building, with the real name and type
  beside every Greek word. Every line names the field it was read from. A
  courier moves only for a call or a delivery the server recorded. The layout
  comes from resource ids alone, so adding one resource moves little. The three
  views from before are "Classic", one click away and unchanged. PixiJS 8.24.0
  is a file in the repo; nothing is fetched. A cluster's own namespaces
  (`kube-system`, `kube-public`, `kube-node-lease`) are mirrored and marked,
  and left out of the graph, the feed, the runs and the counts until "system
  namespaces" is ticked. Measured on Windows: 4,981 resources laid out in
  0.19 s, and 5,000 drawn in 12.7 ms a frame, where a 2D canvas took 124.
  - **Leaves out:** the outside world shows only what the server holds. The AWS
    and GCP servers refuse VPN gateways, transit gateways and interconnects, so
    those are drawn for Azure alone, where a hub, a circuit and a connection are
    stored and not modelled. No packet is routed, so no traffic is shown and the
    page says so. The map exports PNG and not SVG. System objects are never in
    ARM's list of resources nor in a workspace's logs.

- **Azure storage: POSIX ACLs decide, and `suoid` is honoured (2026-12-24).** On
  an account with a hierarchical namespace a principal whose roles do not allow
  a request is judged by the ACLs: owner, then named user, then other, under the
  mask, with execute on every directory above. A role's grant is never taken
  away. Each row of Microsoft's permissions table is a test, tried with exactly
  those permissions and with each one missing. The sticky bit holds for a delete
  and a rename. A user delegation SAS with `suoid` has that user's ACLs checked
  before every operation, and what such a SAS makes belongs to the user it
  names, or else to the principal its key was issued to. Proven with
  azure-storage-file-datalake 12.24.0b1 (inside az 2.90.0) under
  `--enforce-iam`.
  - **Leaves out:** Microsoft Entra groups, which Nimbus does not have: an entry
    for a group matches nobody, and `x-ms-group` in a request with `saoid` or
    `suoid` is refused. An ACL grants no index tags, snapshots, versions or
    undelete. Acts that Microsoft's table does not list (metadata, leases, a
    rename, a recursive listing) follow Nimbus's reading of the same rules.
    `nimbus can` and the inspector answer for roles alone.
- **Azure storage: a copy from another account is pending, and can be aborted
  (2026-12-24).** The answer is `x-ms-copy-status: pending` and the bytes are
  copied afterwards, in pieces, with their progress; nothing is slowed for it.
  Until it ends the destination is empty with the new metadata, every change of
  it is 409 `PendingCopyOperation`, and a changed source fails the copy. Abort
  Copy Blob leaves the empty blob. A stop waits for copies, and one that was
  killed is carried out again at the next start. A finite lease on the
  destination refuses the copy. Measured with az 2.90.0,
  azure-storage-blob from the same install, and azurerm (a blob with
  `source_uri` in another account: applied, planned clean, destroyed): 200 MiB
  was pending for 0.04 s, and one killed with `kill -9` ended whole after the
  restart.
  - **Leaves out:** a copy inside one account, and every file copy, still
    finishes before it is answered. Microsoft does not say which copies are
    pending; that line is Nimbus's choice.
- **Azure: a null in a PATCH removes the field (2026-12-24).** ARM's rule for
  every PATCH, from Azure's REST API guidelines, and for a site's `config/web`
  too. A null for `id`, `name`, `type`, `location` or `properties` is refused.
  Found with it and fixed: a second `config/web` patch wrote back what an
  earlier one had sent, over newer settings of the site. Measured with
  `az rest`.
  - **Leaves out:** a null in a PUT is still what each type makes of it. No
    client here sends a null to clear: az and azurerm send an empty string.
- **Azure: a Managed HSM is refused by name (2026-12-24).** Making one stored a
  resource that read Succeeded and had no address. It and its children are a 400
  that names `Microsoft.KeyVault/vaults`.
  - **Leaves out:** the Managed HSM itself, by design. One stored by an older
    Nimbus can still be deleted.
- **AWS: 41 managed policies are bundled (2026-12-24).** It was six. Each is
  AWS's own document with its real version and dates, read that day; none of the
  six had changed. `get-policy-version` refuses a version that is not there,
  and `list-policies` honours its scope, path and `OnlyAttached` and counts
  attachments. Proven with aws-cli 1.40.33 and the aws provider.
  - **Leaves out:** `ReadOnlyAccess` (3,327 actions), `SecurityAudit`,
    `ViewOnlyAccess` and `CloudWatchFullAccessV2`, too long to be read by a
    person. An unbundled one refuses, names itself and lists what there is. They
    are transcriptions, so they go stale when AWS revises one. Older versions of
    a policy are not kept.
- **GCP: a policy decides on what it was set on, and nothing else
  (2026-12-24).** A role granted on one service account used to replace the
  project's whole policy, so the member held it on everything. Each policy
  stays on its own resource now, refuses a role or a member that cannot exist,
  and refuses a stale etag. `publicAccessPrevention` refuses a public binding
  and stops one made before it. A signed URL reads only what its account may
  read. Changing or disabling a service account no longer deletes its keys.
  With `--enforce-iam`, a Cloud Run or function URL asks for
  `run.routes.invoke` from an ID token made for that URL. 28 predefined roles
  were added from Google's pages. This entry and the eight below were measured
  with gcloud 592.0.0 and the google provider 6.50.0.
  - **Leaves out:** nothing known. Where no page of Google's gives a refusal its
    status, the status is Nimbus's choice.
- **GCP: conditions on bindings are evaluated (2026-12-24).** `internal/cel`
  reads the part of the Common Expression Language that Google documents for
  IAM: the resource's name, type and service, the time with its date functions,
  a request's path and host, `extract()`, and
  `api.getAttribute` with `modifiedGrantsByRole`. An attribute a request does
  not have grants nothing. `nimbus can` and the inspector see conditions too.
  - **Leaves out**, refused by name when the policy is set: tags, access
    levels, destination addresses and ports, and forwarding rules.
- **Cloud Storage: preconditions, holds, ACLs, copies, lifecycle, notifications,
  CORS and signed writes (2026-12-24).** `ifGenerationMatch` and its siblings
  were ignored, so a write that must only create overwrote; they are checked in
  the step that writes. Holds, retention policies and per-object retention stop
  a delete, and soft delete keeps an object until its date. ACLs decide beside
  IAM until uniform access is on, each generation by its own. `copyTo`,
  `rewriteTo` and `moveTo` work, all twelve lifecycle conditions act, and a
  bucket's events reach a Pub/Sub topic. A signed URL may be for a PUT, a DELETE
  or the start of a resumable upload, in either signature version.
  - **Leaves out:** soft delete of a bucket itself; managed folders, of which
    the list is always empty; an object over 512 MiB, which is refused; the XML
    API for buckets. A resumable upload does not survive a restart. A rewrite
    ends in one request. A storage class and Autoclass are kept and move
    nothing.
- **Cloud KMS: symmetric keys, and objects encrypted with them (2026-12-24).**
  Key rings, software keys, versions and their states, rotation, encrypt and
  decrypt, and IAM on a ring or a key. An object is encrypted with the key its
  request names, the bucket's default, or one the client sends in headers.
  Disable the version, or take Cloud Storage's agent off the key, and the object
  cannot be read or copied.
  - **Leaves out**, refused by name: asymmetric, MAC, raw, imported, HSM and
    external keys. Lists take no filter and no order. The object's bytes on
    Nimbus's own disk are not encrypted: the key decides who may read, not what
    a file looks like. A client's own key is accepted over plain HTTP.
- **Pub/Sub: filters, ordering, retry, retention, seek, snapshots and push
  tokens (2026-12-24).** A subscription's settings decide. A push waits in the
  subscription and is tried until the endpoint takes it; it was sent three times
  and then lost. It can carry an ID token of a service account, and go without
  Pub/Sub's envelope. A subscription can be detached, and a stale
  acknowledgement is refused with exactly-once delivery.
  - **Leaves out**, refused by name: schemas, transforms, and BigQuery and Cloud
    Storage subscriptions. There is no StreamingPull, which is gRPC. An
    expiration policy is kept and expires nothing. A push whose endpoint is off
    this machine stays queued.
- **GCP OAuth: impersonation and workload identity federation (2026-12-24).**
  `generateAccessToken`, `generateIdToken`, `signBlob` and `signJwt` are served,
  with delegation chains, and what is signed verifies against the account's
  published keys. Pools and OpenID Connect providers are served, and the
  Security Token Service exchanges a provider's token for an access token, after
  its signature, issuer, audience, times, mapping and condition.
  - **Leaves out:** AWS, SAML and X.509 providers, refused by name; actor
    tokens; a token for longer than an hour; and an issuer that is not on this
    machine, unless its keys are given in `jwksJson`, because asking it is the
    network. Without `--enforce-iam` nothing refuses an impersonation.
- **Cloud Run services: instances, limits, probes, tags and gcloud deploys
  (2026-12-24).** A revision has between its minimum and its maximum number of
  instances, down to none. Each takes as many requests as its concurrency; one
  that nobody can take waits ten seconds and is a 429. CPU and memory limits,
  the request timeout, session affinity, startup order, the three probes, shared
  volumes and h2c decide. A tag has a URL,
  `http://{tag}---{service}.run.nimbus.localhost:4703`. `gcloud run deploy`,
  `services update`, `replace`, `update-traffic` and `delete` work. Cloud
  Functions have the same instances and settings.
  - **Leaves out**, refused by name: more than 8 instances of a revision, Secret
    Manager values, Cloud SQL, GCS FUSE and NFS volumes, GPUs, service mesh, IAP,
    Binary Authorization and building from source. CPU use does not start an
    instance. The last one goes after five idle minutes, where Google says up to
    fifteen. CPU boost, idle CPU, VPC access and the execution environment are
    kept and change nothing. A tag's hostname does not resolve inside a
    container.
- **Cloud Run jobs (2026-12-24).** A job is made, changed, run, cancelled and
  deleted, by Terraform and by gcloud. An execution has up to 10,000 tasks, each
  with its index, attempt and count, a timeout for each attempt and
  `maxRetries`. Overrides and execution tokens work, and sidecars start in
  the order `dependsOn` says. What was running when Nimbus stopped is finished by
  the next one.
  - **Leaves out:** at most 8 tasks run at once. A task ends when its first
    container does, which is Nimbus's choice; Google does not say. Probes have no
    effect in a job. The newest ended execution alone keeps its containers, and
    100 ended ones are kept. Cloud Scheduler is not served. An operation from
    before a restart is 404.
- **GKE: workload identity, and a metadata server for every container
  (2026-12-24).** A pod of a cluster with a workload pool asks
  `169.254.169.254` or `metadata.google.internal` and is told who its Kubernetes
  service account is: a federated principal, or the Google account it is
  annotated with, if that account's policy allows it. Cloud Run services, jobs
  and functions have a metadata server as well. A cluster or node pool update
  now changes what a client reads. CI checks a pod on each node.
  - **Leaves out:** Autopilot, private clusters and release channels, whose
    fields are kept and change nothing, since a k3s container has none of them.
    All of a cluster's pools share its nodes, so the setting is the cluster's
    unless every pool says `GCE_METADATA`. A pod still has to be told where the
    API is, `http://host.docker.internal:4703`. A pod whose account is not
    linked to a Google one gets no ID token, and a brand-new pod's first request
    may wait about a second. A cluster without a workload pool has no metadata
    server in its pods.

- **SQS standard queues (2026-12-23).** Create, read, change, list, purge, tag
  and delete a queue; send, receive, delete and change visibility, one message
  at a time or ten. Long polling, delays, retention, the visibility timeout, a
  redrive policy with its dead-letter queue, and the queue's own policy all
  decide. Messages survive a `--persist` restart (`internal/aws/sqs.go`,
  `sqs_store.go`). It was built first because everything below needed somewhere
  to send to. This entry and the six below were measured with aws-cli 1.40.33
  and aws provider 5.100.0.
  - **Leaves out**, refused by name: FIFO queues, and the Query protocol SDKs
    spoke before late 2023. Encryption settings are kept and encrypt nothing.
- **Lambda: asynchronous invocation, mapping options and settings
  (2026-12-23).**
  - **An `Event` invocation is queued.** It is tried again a minute after a
    failure and two minutes after the second, as AWS does, within the attempts
    and age `PutFunctionEventInvokeConfig` allows, and is then given to the
    function's dead-letter queue or its on-failure destination: a queue, a
    function or a bucket. A success can have a destination too. The events wait
    on disk with `--persist`.
  - **An event source mapping** filters (Lambda's pattern language, ten
    patterns), blocks its shard on a failure for as long as AWS does, and can
    be told to bisect, to stop after so many tries or so long, to report the
    items that failed, to wait for a batching window, to run in lanes, and to
    say on a queue or in a bucket what it gave up. It skipped a batch after
    three attempts before.
  - **`DryRun` answers 204 and runs nothing.** It used to run the handler.
  - Timeout, memory, architecture, network, ephemeral storage, logging and the
    dead-letter queue are checked. What has nothing behind it is refused by
    name: KMS keys, EFS, code signing, active tracing, SnapStart, durable
    functions, tenancy and managed instances. A function URL's CORS decides, a
    second URL is a conflict, and changing one keeps what is not named.
  - Found beside it and fixed: two calls at once crashed AWS's runtime
    emulator, so calls to one function take turns; the emulator was never told
    the function's timeout; a published version ran without its layers; and a
    function whose role changed kept the old role's credentials.
  - **Leaves out:** a mapping reads DynamoDB streams only, so an SQS queue
    starts no function; an SNS or EventBridge destination is refused. There is
    one container per function, so calls that AWS would run side by side wait
    for each other.
- **CloudWatch Logs: regular expressions and wildcard selectors
  (2026-12-23).** `%4[0-9]{2}%` works in all three kinds of filter pattern, and
  `{ $.*.level = "ERROR" }` and `[*]` in a JSON one, inside the numbers AWS
  allows. An expression is read against the list on AWS's page before Go sees
  it: a group, a lazy quantifier or an escape the page does not list is refused
  here because CloudWatch refuses it. A log group's class is kept and decides
  what may read it, and a KMS key is refused; both had been dropped.
  - **Leaves out:** metric and subscription filters, Insights queries and
    deleting one stream, which answer that they are not served.
- **S3: the bucket settings that were accepted and forgotten, CORS, websites,
  listings and conditional reads (2026-12-23).** A PUT of nine settings had
  answered 200 and kept nothing.
  - **CORS** answers a browser's preflight and marks its responses. A
    **website** is at `http://{bucket}.s3-website.nimbus.localhost:4702`, with
    index and error documents, redirects and routing rules. A **requester
    pays** bucket takes no anonymous request.
  - Transfer acceleration, metrics, analytics and intelligent tiering are kept,
    checked and returned, and change nothing: each is about AWS's own network,
    dashboards or storage.
  - Every part of a multipart upload but the last needs 5 MiB
    (`EntityTooSmall`). A junk versioning status, ownership, policy, encryption
    or tag set is refused.
  - **Listings page.** One over 1,000 names was cut and said so without saying
    where the next page starts. `encoding-type=url` is honoured; without it the
    aws provider could not delete a key with a plus sign, and `force_destroy`
    never ended.
  - **A read honours** `If-Match`, `If-None-Match` and the two dates, which
    were ignored.
  - **Leaves out**, refused by name: inventory reports, MFA delete and a
    customer's own encryption key.
- **S3: event notifications, access logs, Object Lock and replication
  (2026-12-23).** Every change to an object goes through one place now
  (`internal/aws/s3_change.go`).
  - **Notifications** reach queues and functions, with prefixes, suffixes and
    the test message. The queue's or the function's own policy must let S3 in,
    which is asked when the configuration is written.
  - **Access logs** are written in AWS's format to the target bucket every five
    seconds, on a best-effort basis: lines still waiting when Nimbus is killed
    are lost, and a clean stop writes them.
  - **Object Lock** has both retention modes, legal holds, a bucket default and
    the governance bypass, and protects versions rather than keys.
  - **Replication** keeps the version id, metadata, tags, ACL and lock, copies
    delete markers when asked, and does not copy a replica on. Nimbus copies
    before it answers, so a copy is never behind; in AWS it arrives later.
  - **Leaves out**, refused by name: SNS topics and EventBridge, event holds,
    and replicating what a bucket already holds.
- **S3 ACLs are evaluated (2026-12-23).** Where Object Ownership is
  `BucketOwnerPreferred` or `ObjectWriter`, a grant to everybody, to anybody
  who signs, to the owner or to log delivery decides, ranked with the policies,
  so an explicit Deny still wins. `BlockPublicAcls` and `IgnorePublicAcls`
  decide too, and policies can ask about `s3:x-amz-acl` and
  `s3:x-amz-grant-*`. With the default ownership one that grants anything is
  still 400 `AccessControlListNotSupported`, which is AWS's answer.
  - **Leaves out:** a grant to another account or to an email address, since
    there is one account, and `aws-exec-read`.
- **EKS: node group settings, add-ons and Fargate profiles (2026-12-23).**
  - **A node group is a pool** of the cluster's nodes, with its labels and
    taints on each, and `UpdateNodegroupConfig` changes them and the number.
    Until now they were stored and no node had them.
  - **Add-ons:** CoreDNS and metrics-server are installed, configured and
    removed; kube-proxy and the VPC CNI are part of k3s, so those two are a
    record. Each has one version. Every other add-on is refused by name.
  - **A Fargate profile** is one tainted node and an admission webhook that
    gives the profile's pods to it. In AWS each pod has a node of its own. A
    pod Fargate cannot run stays Pending, and the activity feed says why.
  - `UpdateClusterConfig` takes a cluster's other settings, every change is an
    update a client can read, and everything has tags. The service address
    range, deletion protection and leaving CoreDNS out decide; control plane
    logging, secrets encryption, endpoint access and the upgrade policy are
    kept and change nothing.
  - Proven with aws-cli, kubectl and Terraform on real clusters.
  - **Leaves out**, refused by name: Auto Mode, hybrid nodes, Outposts, IPv6,
    launch templates, SSH access and node repair. Upgrading a cluster's version
    and pod identity associations are not served.
- **Conditions on Azure role assignments decide (2026-12-23).** "This role, but
  only in container docs", "only blobs tagged Project=Cascade", "may assign
  these two roles and no others". The language is Microsoft's whole page
  (`internal/azure/abac`): every operator with its cross-product forms,
  `ActionMatches`, `SubOperationMatches`, `Exists`, and the attributes of blobs,
  queues, role assignments and the environment. Blob and queue requests are
  judged on both endpoints, for a bearer token, a user delegation SAS, a copy's
  source and an Event Grid delivery made with an identity; writing and deleting
  a role assignment directly and in a template. The built-in role made for it,
  Role Based Access Control Administrator, is in the catalogue. `nimbus can` and
  the inspector answer from the resource, and UNKNOWN with the attribute's name
  where only a request could tell. A condition that cannot be read is refused
  when it is written (400 `InvalidRoleAssignmentCondition`: the sentences are
  Microsoft's, the status and code Nimbus's). Measured with az 2.90.0, azurerm
  4.81.0 and azure-storage-blob 12.31.1.
  - **Nimbus's choices**, no page stating them: a comparison with something that
    is not there is neither true nor false, so a condition about a tag is not
    met by a blob without it, whichever way round it is written (`Exists`
    allows for it); an empty list is a real answer; AND and OR mixed without
    parentheses are refused, which the page calls ambiguous.
  - **Leaves out**, refused by name and only where they decide: custom security
    attributes of a principal, the subnet and the private endpoint a request
    came through, and encryption scopes. `isPrivateLink` is always false here.
    In a template, a role or principal that only another resource's outcome
    could tell meets no condition.
  - Found beside it and fixed: a role assignment could be turned into another
    one by writing over it, which real Azure refuses
    (`RoleAssignmentUpdateNotPermitted`); copying a blob's tags asked for no
    permission on tags at either end; and a role assignment was listed as a
    resource of its group, so one made with az held a `terraform destroy` of
    the group for ever.
- **`nimbus run -- COMMAND` (2026-12-23)** marks where a command begins and
  ends, so the timeline has exactly one run for it whatever the gaps, with its
  name and exit status, listed even when it changed nothing. The command keeps
  its terminal, its input and output, Ctrl-C and its status. The inference from
  gaps stays for everything not wrapped. Without a running Nimbus the command is
  not run. **Leaves out:** two wrapped commands at once are one run under both
  names, because nothing says whose request is whose.
  - The same day the visualizer stopped drawing a tab for the two listeners that
    stand beside a cloud (`azure-http`, `aws-tls`), which still answer; and the
    Python SDK's `from_blob_url`, which sends the container twice to a hostname
    with `localhost` in it, was traced and written into
    `docs/TROUBLESHOOTING.md`. Nimbus cannot correct it.

- **What a code review of the messaging work found (2026-12-23).** The whole
  diff was read once more before the push, and sixteen faults in it were fixed
  test-first. Three let a client end Nimbus or use up its memory: a WebSocket
  length that wrapped a 64-bit sum, an AMQP array of any but five types, and
  arrays whose elements take no bytes. The others: a `$management` link kept
  its rights after its token ended; deleting the last namespace could close
  the port of the next one; whole numbers past 2^53 in an event lost digits,
  which custom topics had done since 2026-12-18; a topic answered "accepted"
  for a message a full subscription never got; one message without a
  SessionId cost a subscription its whole batch; disabling an entity did not
  reach clients already attached; a rule on an unknown `sys.` property
  matched nothing; a receiver that had lost a session could still change it;
  a write cut short by a full disk took the next one with it; a stop during a
  delete could give a queue's messages to the next queue of its name; a
  registry made while an AKS scale failed was never mirrored; `LIKE` with
  several wildcards could take exponential time; and a misspelled
  `defaultAction` left a namespace open. Two more were found while
  proving them: azure-servicebus 7.15.0 detaches links after it has ended their
  session, and Nimbus closed the connection for it; and deleting a hybrid
  connection could tell one end of a joined WebSocket of an ordinary close
  (1000) instead of the delete (1001). A third came from CI: a link's end was
  confirmed before it had let go of its session, so reopening one at once could
  be refused.
- **Event Grid's MQTT broker (2026-12-23).** A namespace whose
  `topicSpacesConfiguration.state` is `Enabled` serves MQTT 3.1.1 and 5.0 at
  `{namespace}.{region}-1.ts.eventgrid.nimbus.localhost`, over TLS on port
  8883 (`--azure-mqtt-port`) and in a WebSocket at `/mqtt` on Nimbus's Azure
  port. `internal/mqtt` is the protocol and the broker, standard library only
  and with no Azure in it. Clients, client groups, topic spaces, permission
  bindings and CA certificates decide who may connect and what each may use; a
  client proves itself with a certificate or a Microsoft Entra token. Sessions
  that outlive their connection, retained messages and queued ones survive a
  `--persist` restart. Messages are routed to a custom topic or a namespace
  topic as CloudEvents with enrichments, the broker's own life-cycle events
  are a source, and a message can be published, and retained ones read, over
  HTTP. Measured with az 2.90.0, paho-mqtt 2.2.0, mqtt.js and azurerm 4.81.0.
  - **Leaves out**, each refused by name: custom domains (Azure proves one
    with a public DNS record), webhook authentication and custom JSON web
    tokens. Quality of service 2 is not served, as in Azure. A will that is
    waiting out its delay when Nimbus stops is lost. Reading a retained
    message over HTTP asks for the subscribe action, which is Nimbus's
    choice: the page names none.
- **Relay hybrid connections (2026-12-23).** A listener keeps a control
  channel open at `wss://{namespace}.servicebus.nimbus.localhost:4701/$hc/{path}`
  and Nimbus joins it to a sender's WebSocket, or hands it a sender's HTTP
  request, on the channel when it is small and on a connection of its own when
  it is over 64 KB. Shared access signatures, Entra tokens and the Relay roles
  decide. Before this azurerm could not create a Relay namespace. A hybrid
  connection is an Event Grid destination. Measured with hyco-ws, hyco-https,
  az 2.90.0 and azurerm 4.81.0.
  - **Leaves out** WCF relays, refused by name: they speak net.tcp to .NET
    Framework. An answer is passed on whole and not as it arrives,
    permessage-deflate is not agreed to, and the status for a sender with no
    listener (502) and for a 26th listener (403) are Nimbus's choices, since
    Microsoft's pages disagree or are silent.
- **Event Hubs over AMQP (2026-12-23).** A hub keeps one log per partition,
  read from an offset, a sequence number or a time by any consumer group until
  the retention passes, and across a `--persist` restart. Partition keys, owner
  levels and the `$management` node work as azure-eventhub 5.15.1 and
  @azure/event-hubs use them, over TLS on 5671 or in a WebSocket. Before this
  azurerm CRASHED reading an Event Hubs namespace back. An event hub is an
  Event Grid destination, from topics and namespace topics.
  - **Leaves out**, refused by name: capture, Kafka, compaction, the schema
    registry, application groups, dedicated clusters, geo-recovery, publisher
    policies and private endpoints. An offset counts events where Azure's
    counts bytes; clients only compare them. Throughput units limit nothing.
- **Service Bus over AMQP (2026-12-23).** Queues, topics and subscriptions
  with peek-lock and receive-and-delete, settling, deferring, scheduling,
  dead-letter queues, expiry, duplicate detection and sessions; SQL and
  correlation filters decide which subscriptions hear. `internal/amqp` is an
  AMQP 1.0 server on the standard library, on port 5671 (`--azure-amqp-port`)
  and in a WebSocket at `/$servicebus/websocket`. Shared access signatures and
  Entra tokens are checked, and under `--enforce-iam` the data roles decide.
  Messages and their locks survive a `--persist` restart. Queues and topics
  are Event Grid destinations with the delivery properties Microsoft lists.
  Measured with azure-servicebus 7.15.0, @azure/service-bus, az 2.90.0 and
  azurerm 4.81.0.
  - **Leaves out**, refused by name: forwarding, partitioning,
    `autoDeleteOnIdle`, SQL rule actions, geo-recovery, migration,
    customer-managed keys, private endpoints, regenerating a key to a value of
    your own, the HTTP (Atom) operations, and adding or removing a rule over
    AMQP, which `@azure/service-bus`'s rule manager does: use Azure Resource
    Manager. A filter may read the nine system properties Nimbus has and is
    refused for any other. A Functions Service Bus or Event Hubs trigger, and
    a Container Apps scale rule on either, have not been built or measured.
- **Azure Monitor alerts from Event Grid (2026-12-23).** A `MonitorAlert`
  destination on a Key Vault event fires an alert that
  `Microsoft.AlertsManagement` lists, filters, summarises, gives a history and
  closes. Its action groups' webhooks and functions are called with the common
  alert schema when they are on a hostname Nimbus serves.
  - **Leaves out** every message that would leave this machine: an email, a
    text message, a voice call, a push notification or a webhook anywhere else
    is **never sent**, and the activity feed says so by name. az 2.90.0's
    own `--endpoint-type monitoralert` crashes before it sends anything, so
    the subscription is made with `az rest`. Metric and log alert rules are
    not evaluated.
- **Event Grid namespaces: pull and push delivery (2026-12-23).** CloudEvents
  are published to a namespace topic in all three content modes. A `Queue`
  subscription is received from with lock tokens that are acknowledged,
  released, rejected or renewed; a `Push` subscription delivers to a webhook or
  an event hub on the namespace tier's own retry schedule. What ends is
  dead-lettered, filters decide, a basic subscription can forward to a
  namespace topic, and a delivery or a dead letter can use a managed identity,
  whose roles decide under `--enforce-iam`. Queues survive a `--persist`
  restart, their locks included. Three faults in what was there before were
  fixed beside it: a webhook under a topic or a domain kept its URL, secret
  included, readable and was delivered nowhere; custom delivery headers were
  never sent; and a topic's `publicNetworkAccess` and `inboundIpRules` decided
  nothing.
  - **Leaves out** custom domains and private endpoints, refused by name. The
    SDK's README names the roles "Event Grid Data Receiver" and "Data
    Contributor", which are on none of Microsoft's role pages, so they are not
    bundled.
- **A container that dies while it is waited for fails at once (2026-12-23).**
  `WaitForNodes` never looked at the container, so a k3s that had exited after
  three seconds was waited on for five minutes and the nodes were blamed. It
  fails within a second now and names the container, its exit code and the last
  lines it printed. The same fault was in the k3s start loops, a cluster's
  agents, Lambda, Cloud Functions, container apps, Cloud Run and the container
  registry, and was fixed in each. Why k3s dies was measured too, and is under
  "Reading CI": certificates are copied out with `docker cp` now, and a new
  registry is not announced to a cluster that is starting or scaling.
  - **Leaves out** a retry: a k3s that dies fails its cluster.
- **The rest of the queue service (2026-12-22).** Update Message answered
  400, and a sweep of the other operations found worse beside it: every PUT
  on a queue was read as Create Queue, so Set Queue Metadata and Set Queue
  ACL answered 204, changed nothing, and made the queue if it was missing.
  azurerm planned the same metadata change for ever, and az and the SDK
  crashed reading an ACL. `messagettl=-1`, which means "never expires", made
  a message that was gone at once. Now Update Message is served, with its
  one-use pop receipts; metadata is replaced on both sides, the data plane
  and ARM; a queue holds up to five stored access policies, and a queue
  SAS's `si` is decided by them; creating a queue again with other metadata
  is 409; List Queues pages and returns metadata; and names, sizes, counts
  and times outside Microsoft's limits are refused. The rules are from
  Microsoft's page for each operation, read that day. Measured with az
  2.90.0, azure-storage-queue 12.16.0b1 and azurerm 4.81.0, across a
  `--persist` restart.
  - **Leaves out** Get Queue Service Stats: the SDK asks the real
    `{account}-secondary.queue.core.windows.net`, so the request never
    reaches Nimbus. ARM does not check a queue's name. The errors for a missing `popreceipt` or `visibilitytimeout`
    are Nimbus's choice of code; Microsoft's page only says that both are
    required.
- **Point-in-time restore for block blobs (2026-12-22).** `restorePolicy`
  was refused by name. It can be turned on now, beside soft delete,
  versioning and the change feed, which it needs, and `POST
  {account}/restoreBlobRanges` puts the block blobs of the account, or of up
  to ten ranges, back to an earlier moment, all of them or none. The rules
  are Microsoft's overview page, read that day. Each previous version now
  records when it ENDED as well as when it began: a delete leaves a version
  just as an overwrite does, so without the end a blob deleted before the
  restore point came back. A tier changes a version in place, so its moves
  are recorded beside it. Measured with azurerm 4.81.0 (`restore_policy`,
  clean plan before and after the restores) and az 2.90.0 (`az storage blob
  restore`, one range and then the account, after a `--persist` restart).
  - **Leaves out**: index tags and what Set Blob Properties changed are not
    put back, as Microsoft's page says nothing of either. A restore is
    finished when it is answered, so there is never one `InProgress`.
    `minRestoreTime` reads as the moment the policy was turned on, also once
    that is further back than its days; a restore is judged by both. A
    container deleted for good since the restore point is not known, so it
    does not fail a restore, where a soft-deleted one does.
- **The blob change feed (2026-12-22).** `changeFeed` was refused by name.
  Turned on, it makes `$blobchangefeed`, and each blob created, deleted,
  re-tiered, changed in its properties or metadata, or snapshotted is
  appended there as an Avro record under an hourly segment. `internal/avro`
  is the writer, standard library only, pinned to bytes that
  azure-storage-blob's own reader read back. The container is read-only and
  not in List Containers, requests to the dfs endpoint are not recorded, a
  segment is `Publishing` until its hour is over, and `retentionInDays`
  deletes, all as Microsoft's page says. Read back by both clients,
  azure-storage-blob-changefeed 12.0.0b5 and @azure/storage-blob-changefeed
  12.0.0-preview.4, across a `--persist` restart: twelve changes, in order.
  - **Leaves out**: a record appears at once and `lastConsumable` covers the
    current hour, where Azure takes minutes and up to an hour. There is one
    shard. Client request ids are empty, and the Avro types are Nimbus's
    reading of the JSON the page prints. Two writes to one blob at the same
    moment may be recorded in either order.
- **The Microsoft Graph reads az makes to find its own object id
  (2026-12-22).** `az keyvault create --enable-rbac-authorization false`
  failed, and the recorded reason, that Nimbus serves no Graph, was half of
  it: Nimbus's audience check refused az's Graph token before any path was
  looked at. Graph has its own audience now. `/v1.0/me` is refused in Graph's
  error shape, as real Graph refuses a service principal, which is what makes
  az go on to `/v1.0/servicePrincipals`; that answers the object id the
  caller's tokens carry. Measured with az 2.90.0: the vault is created with a
  default access policy for the caller.
  - **Leaves out** everything else of Graph, refused by name. Nimbus keeps no
    directory, so any service principal name is answered with its derived id.
- **Event Grid namespaces are refused by name (2026-12-20).** A PUT of
  `Microsoft.EventGrid/namespaces` answered 201 and stored a resource that
  could deliver nothing. The whole tree -- the namespace, its topics and
  their subscriptions -- is now refused ahead of the parent check with 400
  `NamespaceNotSupported`, naming what is served instead; the status, code
  and wording are Nimbus's. Measured with az 2.90.0: `az eventgrid
  namespace create` and `az rest` both print the refusal.
  - **Built on 2026-12-23**, above: the namespace, its MQTT broker and pull
    delivery.
- **Key Vault access policies decide, and ARM and Key Vault check a token's
  audience (2026-12-20).** A vault with `enableRbacAuthorization` false is
  judged by its access policies alone under `--enforce-iam`: an entry
  applies to the token's `oid` in the vault's tenant, one naming an
  `applicationId` only through that application, and the permission is
  derived from the request in azure-mgmt-keyvault's vocabulary (get and list
  told apart, `all` and `manageissuers` as Microsoft names them). Certificate
  contacts stay open, as under RBAC. ARM refuses a token issued for another
  resource with 401 `InvalidAuthenticationTokenAudience`; Key Vault answers
  one with its challenge, which names the resource to ask for. A token with
  no `aud` is accepted. Measured with azure-keyvault-secrets 4.12.0, az
  2.90.0 and azurerm's Key Vault example.
  - **Found, not counted**: `az keyvault create --enable-rbac-authorization
    false` failed on Microsoft Graph. Fixed on 2026-12-22, see above.
  - **Leaves out** the vault-level `enabledForDeployment` switches, which
    govern other Azure services reading the vault.
- **Container Apps: revision verbs, TCP ingress and four more scale rules
  (2026-12-20).** `az containerapp revision restart|activate|deactivate`
  act: deactivate removes the replicas and leaves the app with no active
  revision (404 at its address; scaling and a restart of Nimbus start
  nothing), activate starts it, restart replaces every replica, and a write
  activates it again. TCP ingress listens on `exposedPort` (or `targetPort`)
  and copies each connection to a replica in turn; an HTTP request to such
  an app is refused by name. Scale rules now evaluated: `tcp` (open
  connections), `cpu` and `memory` (KEDA's Utilization against the
  template's request, 0.5 cores and 1Gi when none, or AverageValue; read
  with `docker stats`), and `azure-blob` against Nimbus's own storage.
  Measured: a 50% cpu rule went from 1 to 3 replicas within 20 s of a
  burned core, three blobs with `blobCount` 1 started three replicas.
  - **Leaves out** `globPattern` on a blob rule, refused by name, and every
    other KEDA type, which names a service Nimbus does not have and is said
    in the app's system log. Nimbus still keeps one revision per app, so
    multiple-revision mode is not modelled.
- **Blob soft delete on a hierarchical namespace (2026-12-20).** Deleting a
  directory soft-deletes it with everything under it, `showonly=deleted`
  lists deleted paths with their `DeletionId`, and Undelete Path on the dfs
  endpoint restores a path and its contents; a rename over a path
  soft-deletes what it replaced, and an overwrite keeps nothing, as Azure
  documents. Deleted paths survive `--persist`. Measured with
  azure-storage-file-datalake and az, and an azurerm HNS account with
  `delete_retention_policy` applied, planned clean and destroyed.
- **A SAS's response-header overrides are honoured (2026-12-20).** `rscc`,
  `rscd`, `rsce`, `rscl` and `rsct` replace Cache-Control,
  Content-Disposition, Content-Encoding, Content-Language and Content-Type on
  a successful read of a blob or a file, and change nothing stored.
  Measured with az-generated and SDK-generated tokens.
- **A premium account holds only its own blob types (2026-12-20).** A
  premium StorageV2 account takes page blobs only, and a BlockBlobStorage
  account block and append blobs only; anything else is refused 409
  `InvalidBlobType` (Nimbus's status) on Put Blob, Put Block, Put Block List
  and Copy Blob. Measured with az and the SDK.
  - **Leaves out** a rule about copies with snapshots that no current
    Microsoft page states.
- **Tables: Prefer return-no-content, and Get and Set Table ACL
  (2026-12-20).** Create Table and Insert Entity honour `Prefer:
  return-no-content` with 204 and `Preference-Applied`, which azurerm sends
  and which left `azurerm_storage_table` impossible to create; the next call
  it makes, Set Table ACL, is served with Get, and a table SAS may name a
  stored policy with `si`. Measured: azurerm applied, planned clean and
  destroyed; azure-data-tables set and read a policy.
- **Storage lifecycle management policies run (2026-12-20).**
  `managementPolicies/default` is validated and swept with the key rotation
  ticker: tierToCool, tierToCold, tierToArchive, tierToHot and delete on
  base blobs, snapshots and versions, by days since modification, creation
  or last access, filtered by blob type, prefix and index tags, the
  cheapest action winning. Measured with az and azurerm; a tier set by a
  rule survived a `--persist` restart.
  - **Leaves out** `daysAfterLastTierChangeGreaterThan` and
    `enableAutoTierToHotFromCool`, refused by name.

- **Blob versioning (2026-12-19).** `isVersioningEnabled` was refused by name.
  Every Put Blob, Put Block List, copy, snapshot and Set Blob Metadata now
  makes a version, named by its time, and keeps the one before it. Pages,
  appends, properties, tier and tags change the version that is there.
  - **A previous version** is read, copied, tiered, tagged and deleted with
    `?versionid=`, and nothing else is done to it. Deleting the blob leaves its
    versions and no current one; copying a version over the name brings it
    back. `include=versions` and `deletedwithversions` list them.
  - **A blob from before versioning** becomes a previous version, with its
    creation time as the id, at its next write. Turning versioning off keeps
    the versions there are, and later writes make a blob without one.
  - **With soft delete**, an overwrite makes a version and not a deleted
    snapshot, a deleted version is kept for the retention, and Undelete Blob
    brings deleted versions back and makes none of them current.
  - **A name holds one blob type** while it has versions: another type is 409.
  - **A SAS for one version (`sr=bv`)**, the permission `x`, and the data
    actions `deleteBlobVersion` and `permanentDelete` decide. The SDK leaves
    the version out of the token, so it is taken from the request and a token
    for one version fails its signature on another. Checked against two tokens
    azure-storage-blob 12.31.1 made offline.

  Proven with that SDK, az 2.90.0 and azurerm 4.81.0 (`versioning_enabled`,
  applied, planned clean, destroyed), and after a `--persist` restart.

  **Leaves out:** versioning on an account with a hierarchical namespace, which
  Azure does not have either; `sr=bs` SAS, refused as before. Nimbus's choices
  where no page decides: the codes for another blob type (`InvalidBlobType`)
  and for deleting the current version by its id (403); that a version is a
  full copy; and that a name listed only for its versions shows the newest
  one's properties.
- **Blob soft delete (2026-12-19).** `deleteRetentionPolicy` was refused by
  name. A deleted blob or snapshot is now kept for 1 to 365 days, and an
  overwritten blob is kept as a deleted snapshot. Undelete Blob brings all of
  them back, `include=deleted` lists them with the days left, and a write to a
  deleted name keeps what was deleted as a snapshot.
  - **One setting, two sides**: set over ARM or with Set Blob Service
    Properties, which now merges instead of replacing the document whole.
  - **Permanent delete** (`deletetype=permanent`) takes a deleted snapshot or
    version where the account allows it, and needs the SAS permission `y`.
  - Blobs also report `x-ms-creation-time`, which they did not.

  Proven with azure-storage-blob 12.31.1, az 2.90.0 and azurerm 4.81.0, and
  after a `--persist` restart.

  **Leaves out:** accounts with a hierarchical namespace (built 2026-12-20,
  above; until then the setting was 400 there), and the dfs endpoint on a flat account with soft delete is
  409. How long a thing is kept is fixed when it is deleted; a changed number
  of days reaching nothing already deleted is Nimbus's reading.
- **Container and file share soft delete (2026-12-19).** Deleting either was
  final, while ARM reported a share retention of 7 days. A deleted container
  (`containerDeleteRetentionPolicy`) or share (`shareDeleteRetentionPolicy`,
  on for 7 days by default, as in Azure) is now kept with everything in it.
  Restore Container, Restore Share and ARM's share `restore` bring it back, and
  the listings show deleted ones on request, on the data plane and in ARM.
  Fixed with it: azurerm sends every SMB setting it was not given as `""`, and
  echoing them back made every plan after a `share_properties` block want to
  remove an `smb` block.

  Proven with az 2.90.0 across a `--persist` restart, and azurerm 4.81.0.

  **Leaves out:** Azure's wait of at least 30 seconds before a deleted name can
  be used again; here it can be at once.
- **Last access time tracking (2026-12-19).** `lastAccessTimeTrackingPolicy`
  was refused by name. A block blob now remembers when it was last written or
  read with Get Blob, one read in 24 hours, and reports it on reads and in List
  Blobs. Proven with azure-storage-blob 12.31.1, az 2.90.0 and azurerm 4.81.0,
  and after a `--persist` restart.

  **Leaves out:** the lifecycle rules that would use it (closed 2026-12-20,
  above). Measured and not
  built: a `managementPolicies` document is stored and nothing runs it, and
  neither client can create one, because `az storage account management-policy
  create` and `azurerm_storage_management_policy` refuse the 201 they are
  answered (Azure answers 200). Being the source of a copy does not count as a
  read, and a snapshot or a previous version has no last access time; both are
  Nimbus's readings.
- **List Blobs and List Containers answer in pages (2026-12-19).** `maxresults`
  and `marker` were ignored: every blob came back at once. Both now page, up to
  5,000 at a time, and `include` adds metadata, tags and copies as asked. A
  blob that only has staged blocks is a 404 and is listed only with
  `uncommittedblobs`; it had been listed as an empty blob.
- **Queues and tables are in ARM whichever side made them (2026-12-19).** One
  made by `az storage queue create`, `az storage table create` or an SDK was in
  no ARM list and answered 404 by its ARM name, so a role could not be assigned
  at it. Creates and deletes are mirrored both ways, as containers' and shares'
  were, and those an older Nimbus made are taken in at start. Proven with az
  2.90.0, a role assignment at such a queue included.
- **A container app scales, out under load and in to nothing (2026-12-19).**
  `maxReplicas` was recorded and inert and `minReplicas: 0` ran one replica:
  with `max_replicas = 4`, twelve requests of five seconds each were answered
  by one container (az 2.90.0, azurerm 4.81.0).
  - **The numbers are Microsoft's** ("Set scaling rules in Azure Container
    Apps", read 2026-12-19). An HTTP rule counts the requests of the last 15
    seconds, divided by 15, every 15 seconds. The other rules are asked every
    `pollingInterval` (30). Scaling out goes from 0 to 1 and then in steps of
    the larger of 4 and double; scaling in waits 300 seconds, and scaling to 0
    the `cooldownPeriod` (300). An app with no rule has the default one, 10
    requests a second for each replica, between 0 and 10.
  - **HTTP, azure-queue and cron rules decide.** A queue rule reads the length
    of a Nimbus storage queue, as an event-driven job's does.
  - **A request to an app at zero waits for it to start** and is then
    answered: 0.7 to 0.9 seconds measured with nginx.
  - **Any other rule** (Service Bus, Kafka and the rest; tcp, cpu, memory and
    azure-blob are evaluated since 2026-12-20, above) is stored, plans clean and is named in the activity feed and the system log.
    An app with one keeps at least one replica.
  - Fixed with it, each measured first: an app with no ingress was asked for an
    answer on port 8080 and read `Failed` after five minutes with its container
    running; only one replica's console reached the workspace; a failed app's
    containers outlived Nimbus; `minReplicas` above `maxReplicas` was accepted
    and is 400; `stop` and `start` answered 200 `{}` and did nothing.

  Proven live with azurerm 4.81.0: an app at zero answered six requests that
  came together with one container, went to its `max_replicas` of 4 within 12
  seconds of 40 clients at once, all four answering, and back to none; a worker
  with no ingress went 0, 3, 0 as five queue messages came and were cleared;
  the plan stayed clean. Over a `--persist` restart an app with three replicas
  kept the same three, and one at zero stayed there until a request.

  **Nimbus's choices, where no page says:** it runs at most 8 replicas and says
  so when a rule asks for more; a request still open counts as load, so a slow
  app is not scaled in under its callers; a request starts an app at zero
  whatever its rules are; and a stopped app's hostname answers 403. **What
  changes for somebody upgrading:** an app with no `minReplicas` loses its
  container after five quiet minutes, as in Azure. **Leaves out:** see Intake.
- **A container app's system logs (2026-12-19).** `az containerapp logs show
  --type system` answered 501 and `az containerapp env logs show` crashed with
  `KeyError: 'properties'`. What the platform does is recorded now: a revision
  created, provisioned or failed (with `ErrImagePull`, `Timeout` or
  `ContainerCrashing`), its traffic weight, every replica scheduled, scaling,
  and stopping.
  - Read from the app's stream or its environment's, with `--tail` and
    `--follow`, and as `ContainerAppSystemLogs_CL` in the environment's
    workspace. Kept with `--persist`, 2,000 lines for an environment.
  - An environment has an `eventStreamEndpoint` now, and one stored without
    gets it at the start. Without it az builds an address at
    `azurecontainerapps.dev`, which is a real one.
  - `az containerapp revision list` was empty and lists the app's one revision.

  This page said the streamed line's JSON was undocumented. It is not: the
  scaling tutorial shows one, with `TimeStamp`, `Type`, `ContainerAppName`,
  `RevisionName`, `ReplicaName`, `Msg`, `Reason`, `EventSource` and `Count`.
  **Nimbus's own:** every `Reason` but `AssigningReplica`, and the wording of
  what it says about scaling and stopping, as no page lists them. **Leaves
  out:** messages about Dapr, volumes, custom domains and authentication, none
  of which Nimbus does. An app's events start with the first thing that happens
  to it under this version.
- **ARM lists the containers made on the data plane (2026-12-19).** One made by
  `az storage container create` could be read through ARM by its name and was
  in no list, so `az storage container-rm list` showed only those ARM had made.
  It was stored under the account instead of its blob service. Those an older
  Nimbus stored are moved at the start: measured, the same data directory
  listed `arm1` before and `arm1` and `dp1` after. **Left out**
  here and closed later the same day, above: queues and tables made on the
  data plane were not in ARM at all, neither in a list nor by name.
- **Azure Files is served over REST (2026-12-19).** Every File service request
  answered 501 `FeatureNotYetImplemented`, so `azurerm_storage_share` with
  `storage_account_name`, `az storage share` and `az storage file`, and the SDK
  all failed, and a share made through ARM was a record with nothing in it.
  - **A share is one share, whichever side made it.** Quota, tier, metadata and
    stored access policies read the same through ARM and on
    `{account}.file.{suffix}`, and `az storage share-rm` reads, makes and
    deletes its snapshots and reads its usage. A share an older Nimbus stored
    gets its data plane on the next start.
  - **Directories and files**: create, list in pages, properties, metadata,
    ranges, rename, copy and delete. Names ignore case and keep it. A file is
    kept as the ranges written, so 4 TiB costs nothing until written to, and
    zeros that were written are listed where never-written ones are not. The
    quota counts file sizes and refuses what would pass it.
  - **Snapshots** (200 a share) are read through `sharesnapshot`, and List
    Ranges says what changed since one. **Leases** on a share, a snapshot or a
    file keep out every write without the id.
  - **Copies** go file to file, blob to file and file to blob, and Put Range
    reads from a URL, under the rules the blob copies have.
  - **Who may**: a service SAS for a file or a share, a stored access policy,
    an account SAS, a user delegation SAS (also bound to one user) and a bearer
    token. A token needs `x-ms-file-request-intent: backup`, as Azure's does,
    and under `--enforce-iam` its roles decide by Microsoft's actions. The nine
    Storage File roles are in the catalogue. The SMB Share roles hold no backup
    semantics, so over REST they grant nothing.
  - Found on the way: `az` 2.90.0's share and file commands crash with the old
    `storage-preview` extension installed (`disallow_trailing_dot`); and the
    page calls List Handles' list `HandleList` where every client reads
    `Entries`.

  Proven live with azure-storage-file-share 12.27.1 (a 9 MB parallel round
  trip, snapshots, range diffs, every SAS, five principals), az 2.90.0 (shares,
  files, batch upload, `share-rm`, SAS, `--auth-mode login`), azurerm 4.81.0 (a
  share by each of its two ways, two directories and two files: applied, planned
  clean after a `--persist` restart, changed, destroyed; and again with
  `storage_use_azuread`) and the existing storage checks unchanged.

  **Leaves out:** mounting a share and all that only a mount would use, one
  Known limit; undelete, built later the same day; Create and Get
  Permission, and structured bodies, refused by name. A copy finishes at once,
  as a blob's did until 2026-12-24. The response-header overrides of a SAS (`rscc` to `rsct`)
  were checked as part of the signature and changed nothing in the answer,
  here and for blobs, until 2026-12-20 (above). Choices of Nimbus's where no page decides: a share made with
  no quota has 5120 GiB; a wrong lease id is 412; an operation the SAS tables
  leave out needs `r` to read and `w` to write; and the codes the comments mark.

- **Azure Data Lake Storage has its endpoint, with real directories
  (2026-12-19).** `{account}.dfs.{suffix}` fell through to ARM and answered
  `InvalidResourceType`, so `azurerm_storage_data_lake_gen2_filesystem`
  failed its apply and no datalake SDK or `az storage fs` command worked,
  while the certificate and `primaryEndpoints` advertised the host.
  - **Filesystems and paths are the blob service's containers and blobs.**
    Create, list (paged, recursive or not, `beginFrom`), read, append and
    flush, properties, leases and delete work on any account. What one
    endpoint writes the other reads, except where Microsoft says otherwise: a
    blob the blob endpoint made cannot be appended to
    (`InvalidFlushOperation`), and Put Block cannot write a file dfs made.
  - **With `isHnsEnabled` directories exist.** A write makes the ones above
    it, they outlive their last file, a rename moves one with everything in
    it, also to another filesystem of the account, and deleting a full one
    needs `recursive=true`. The blob endpoint lists them and may delete an
    empty one only; it refuses page blobs and any delimiter but `/`. Without
    `isHnsEnabled`, directories, renames and access control are 400
    `HierarchicalNamespaceNotEnabled`.
  - **Owners, groups and POSIX ACLs** are stored, inherited from the parent's
    default ACL or made from the permissions and umask, changed one path at a
    time or recursively, and returned. They never grant (a Known limit).
  - **A SAS and the caller's roles decide**: the letters `m`, `e`, `o` and `p`
    have operations now, a directory SAS lists its own `directory`, a rename
    needs permission on its source as well, and under `--enforce-iam` Storage
    Blob Data Contributor changes the ACLs of what it owns and the Owner role
    anybody's.
  - Found on the way and fixed: a blob's `Content-Encoding`,
    `Content-Language` and `Content-Disposition` were lost over a `--persist`
    restart, and the first two were never returned; and `showonly=deleted` on
    List Blobs listed the live blobs. It is refused by name.

  Proven live with azure-storage-file-datalake 12.26.1 (a 10 MB parallel
  upload, recursive ACLs, renames, directory and filesystem SAS, three roles),
  `az storage fs` 2.90.0, azurerm 4.81.0 (a filesystem and two paths with
  ACLs: applied, planned clean, changed, planned clean, destroyed) and a
  restart.

  **Leaves out:** file expiry, refused by name (undelete and listing
  deleted paths were too, until 2026-12-20, above); `x-ms-lease-action` on an append and structured bodies,
  refused by name; `upn=true`, which changes nothing because Nimbus has no
  user names to show; the events BlobRenamed, DirectoryCreated,
  DirectoryRenamed and DirectoryDeleted (BlobCreated and BlobDeleted are
  raised); block uploads to a dfs file. Where a page gives no status or code
  the choice is Nimbus's and the comment says so, and so are three rules: a
  rename does not replace a directory that has something in it, a recursive
  delete stops at a file with snapshots, and naming another owner on a create
  needs what changing the owner needs. One client note: azurerm deletes a
  path without `recursive`, so `azurerm_storage_data_lake_gen2_path` for
  `a/b/c` leaves `a/b` and the destroy of a declared `a` then answers
  `DirectoryNotEmpty`. Declare each level.

- **Azure blobs copy from another account and from a URL (2026-12-19).** Every
  one of these was 400: a Copy Blob whose source is another account, Copy Blob
  From URL, Put Blob From URL, and Put Block, Put Page and Append Block From
  URL. All six now read any account of this Nimbus.
  - **The source authorizes itself**: a public container, a SAS on its URL or
    `x-ms-copy-source-authorization`. The request's own key or token opens a
    source only in its own account, and only for the two whole copies, as
    Microsoft's tables have it. A refused caller learns nothing about whether
    the source exists.
  - `x-ms-source-range`, the four source conditions, the source's MD5 and
    CRC64, the documented size limits, and `x-ms-copy-source-tag-option` all
    decide. CRC64 is checked against Microsoft's own extension module.

  Proven live with azure-storage-blob 12.31.1, `az storage blob copy start`
  (with a source key, with a SAS, with `--requires-sync`) and `start-batch`,
  and `azurerm_storage_blob` with `source_uri`, which plans clean.

  **Leaves out:** a source outside this Nimbus and a copy that stays pending,
  one Known limit; and `x-ms-copy-source` is returned as it was sent, SAS
  included, because Terraform compares it. Error codes no page gives are marked
  as Nimbus's choice.

- **Azure management locks decide (2026-12-19).** A lock was stored and
  ignored. `CanNotDelete` now refuses deletes and `ReadOnly` refuses deletes,
  writes and actions, 409 `ScopeLocked`, on the resource it names and on everything
  below it, whichever lock is strictest winning. Deleting a resource group
  with a locked resource in it deletes nothing. A deployment is checked before
  it creates anything. It is always on, as in Azure, where a lock binds an
  Owner too. The data plane passes: a lock on an account does not stop a blob
  being deleted. Deleting a lock answers 200, where the 202 had made `az lock
  delete` exit 1 and every Terraform destroy fail; listing locks at a group
  includes those on its resources.

  Proven live with az 2.90.0 and azurerm 4.81.0 (applied, planned clean,
  destroyed). `ReadOnly` refuses every POST action, `listKeys` included, as
  Microsoft's page says. `ScopeLocked` is on no page read, so the status and
  code are Nimbus's choice.
  `azurerm_management_lock` takes about 1m50s to destroy, because azurerm
  reads the missing lock ten times, ten seconds apart.

- **Policies that were ignored now limit, and what cannot be evaluated no
  longer grants (2026-12-19).** Everything here was measured over-granting
  first, with az 2.90.0, aws-cli 1.40.33, curl and the Python SDKs, under
  `--enforce-iam`; every page cited in the code was read that day.
  - **A bearer token on Azure's blob, queue and table endpoints is judged.**
    Always: it must be a JWT, current, from this tenant and for
    `https://storage.azure.com` (401 `InvalidAuthenticationInfo` with the
    challenge). Under `--enforce-iam` a role must hold the data action, at
    the container, the account or above (403
    `AuthorizationPermissionMismatch`); `.../blobs/filter/action` too. Shared
    Key and SAS are unchanged. The word `junk` had read a blob.
  - **`allowSharedKeyAccess: false`** refuses Shared Key and every SAS signed
    with an account key (403 `KeyBasedAuthenticationNotPermitted`), and
    **`allowBlobPublicAccess: false`** refuses anonymous reads and turning a
    container public (409 `PublicAccessNotPermitted`). Both had answered 200
    and changed nothing. Enforced always, as they need no principal.
  - **A condition on an Azure role assignment or a GCP binding** is stored,
    read back and not evaluated, so that grant no longer decides by itself: a
    request that needs it is refused, naming the condition. Until now it was
    an unconditional grant. Azure's are evaluated since 2026-12-23 (above).
  - **AWS permissions boundaries** on roles and users, and **session
    policies** (inline and by ARN) on `AssumeRole` and
    `AssumeRoleWithWebIdentity`. Each can only take away: the grants must say
    yes and every limit must say yes. As AWS documents, a bucket policy that
    names a USER steps over a boundary's implicit deny and one that names the
    role does not; an explicit Deny is final. A session's policies and tags
    travel in its signed session token, so nothing is stored.
  - **Policy variables** (`${aws:username}`, with defaults, and `${*}`,
    `${?}`, `${$}`) in Resource, NotResource and string comparisons. A Deny
    using one had matched nothing.
  - **Tag keys**: `aws:RequestTag`, `aws:ResourceTag`, `ec2:ResourceTag`,
    `aws:PrincipalTag` and `aws:TagKeys`, with `ForAllValues:` and
    `ForAnyValue:`, and session tags with transitive ones, which need
    `sts:TagSession`.
  - **S3 ACLs are refused by name** where they grant anything (until
    2026-12-23, when they became evaluated where Object Ownership switches
    them on): 400
    `AccessControlListNotSupported`, AWS's own answer for a bucket with the
    default ownership. `private` and `bucket-owner-full-control` pass. An
    upload as `public-read` had answered 200, read back as public and been
    refused to everybody.

  Proven live with az, aws-cli, Terraform (azurerm 4.81.0 with
  `storage_use_azuread` on an account with no shared key, aws 5.100.0 through
  a tagged, narrowed session of a role with a boundary), boto3 1.45.5 and
  azure-storage-blob; the four enforced examples plan clean. Where no page
  states an error code, the code is Nimbus's and the comment beside it says
  so. Set Queue Service Properties asks for `queueServices/write`, where
  Microsoft's table says read.

  **Leaves out:** the four items under Intake, Policy evaluation, and one
  Known limit. Also, uncounted: a create
  that carries tags does not also ask for the tagging permission AWS wants
  (`docs/IAM.md` lists it with `iam:PassRole`); the condition keys
  `iam:PermissionsBoundary`, `sts:ExternalId` and the like are refused by
  name; a bucket's tags are never `aws:ResourceTag`, which is AWS's default;
  a policy that names a role SESSION's ARN matches nobody; and two Cloud
  Storage settings are accepted and do nothing: `publicAccessPrevention`,
  measured letting an `allUsers` binding keep a bucket public, and
  `predefinedAcl` on an upload, which grants nothing.
- **Five Azure settings and queries that answered success and did nothing
  now decide, or are refused by name (2026-12-19).** All measured first, with
  az 2.90.0, azurerm 4.81.0, azure-storage-blob 12.31.1 and azure-data-tables
  12.7.0; every page cited was read that day.
  - **Blob soft delete, container soft delete, versioning, change feed,
    point-in-time restore and last-access tracking** each answered 200 and
    changed nothing, on ARM and on the data plane. Turning one on is **400**
    naming the setting (`FeatureNotImplementedByNimbus` on ARM,
    `UnsupportedXmlNode` on the data plane); leaving it off, as every client
    does by default, still passes. `?versionid=` and `comp=undelete` are 400
    too: a DELETE with a version id had deleted the live blob. Soft delete,
    versioning and last-access tracking were built later the same day, and
    the change feed and point-in-time restore on 2026-12-22 (above).
  - **Table `$filter`** is the whole documented grammar: six comparisons,
    `and`, `or`, `not`, brackets, every constant type, 15 comparisons at
    most, and 400 `InvalidInput` for anything else. Found beside it and
    fixed: a property's `@odata.type` was dropped, so an Int64, DateTime,
    Guid or Binary came back as a string; `$top` with its continuation
    headers and `$select` were ignored; Query Tables ignored its filter; and
    a key that was empty or held a comma or a quote read the whole table.
    Nimbus's choices, no page stating them: a property an entity lacks
    matches nothing, `ne` included (so `not (x eq 1)` matches it); a constant
    of another type matches nothing; Int32, Int64 and Double compare as
    numbers. Other `$` options are refused.
  - **A key rotation policy's minimums**: seven days from creation, seven
    days before expiry for a Rotate, and 28 days of validity; 400 under them.
    Notify has no stated minimum and none is applied. A policy saved before
    this loads and runs unchanged.
  - **A page blob in a Premium account**: 100 snapshots (409
    `SnapshotCountExceeded`), one every ten minutes (409
    `SnapshotOperationRateExceeded`), and no Get Blob on a snapshot (400
    `InvalidOperation`). The cap is proven by a unit test that sets the
    clock, as it takes over sixteen hours to reach.
  - **A SAS beside a bearer token was not looked at**, so any token read
    through a SAS bound to somebody else, or one with an altered signature. A
    SAS is judged whenever there is one. `sduoid` needs that user's own,
    unexpired token; `skdutid` their tenant, with the key asked for for that
    tenant and the account's `allowCrossTenantDelegationSas` true; `saoid`,
    under `--enforce-iam`, an owner holding `runAsSuperUser` or
    `manageOwnership`. The page gives no error codes for these; the codes are
    Nimbus's.

  Proven live with all four clients, including a clean plan after an apply
  with the settings off, a typed table entity and a rotation policy. Leaves
  out: `suoid` (honoured since 2026-12-24); a Premium account still takes a block blob,
  which real Azure is not expected to for that kind (not checked); Copy Blob onto a
  premium page blob that has snapshots is not refused; and a bearer token
  with NO SAS beside it is still not judged for expiry or sense on blob, queue
  and table -- an expired one and the word `junk` both read a blob. That last
  one was closed later the same day ("Policies that were ignored now limit",
  above), and a premium account holds only its own blob types since
  2026-12-20.
  Also found and not built: **`azurerm_storage_table` cannot be created**
  (fixed 2026-12-20).
  Measured with azurerm 4.81.0: it refuses Nimbus's 201 (`table.go`; that
  line predates this entry), so the apply
  fails with `unexpected status 201 (201 Created) with EOF`. No example uses
  it, and az and the Python SDK accept the 201. The likely cause, not
  measured, is a `Prefer: return-no-content` that Nimbus never reads; its
  request is not in the provider's debug log. Small. And azurerm itself drops
  an `Edm.DateTime` property when it reads an entity back (it logs `unexpected
  @odata.type`), so a configuration with one never plans clean.
- **An ARM request that changes nothing no longer answers success: az's
  double slash, other empty segments, and writes on lists (2026-12-18).**
  Found on Event Grid the same day and measured with az 2.90.0 to be every
  top-level type: `az resource ... -n X --resource-type NS/type` (or with
  `--namespace`) fills the SDK's `{parentResourcePath}` with nothing and
  asks for `providers/NS//type/X`. Nimbus read that as a collection, so
  `show`, `update`, `tag`, `create` and `delete` each got 200 with an empty
  list and exited 0 -- **a delete reported success and the resource
  stayed**. `invoke-action` got 405, `az lock create --resource-name` 404
  and `az lock list` nothing. `--ids` and `--parent` build clean paths.
  - That one empty segment, right after `providers/{ns}`, is dropped, at
    each `providers` in the path: the same resource and the same permission.
  - Any other empty segment is **400** `InvalidResourcePath` naming the path.
    It is not closed up, because it is a name left out: `virtualNetworks//
    subnets/s` would address a network called "subnets". `PUT
    /subscriptions//resourceGroups/x` had created a group with no
    subscription. Outer slashes are still trimmed.
  - A PUT, PATCH or DELETE on a collection, or any write on another path
    that only reads (`/subscriptions`, `/resources`, `/locations`,
    `/providers`, ...), is **405** naming the method and the path. Each had
    answered 200 with its list, so `DELETE .../virtualNetworks` did nothing
    with no slash involved. POST actions stay.
  Live: create, show, update, tag, lock, lock list and delete on an Event
  Grid topic, a virtual network and a key vault, and `invoke-action` on the
  topic; `azure-basic` applied, planned clean and destroyed.
  **What it leaves out**: 400 and 405 are Nimbus's choices; real ARM's
  answer to any of these was not measured, though az's own help documents
  the form that builds the double slash. A list under a missing group or
  parent answers 200 and empty rather than 404. `az group export` exits 0
  with nothing, because an unknown action answers `{}` by design, and `az
  resource move` fails on that 200. Two older faults in management locks
  showed up on the clean path too: `az lock delete` and `az group lock
  delete` remove the lock and then exit 1, "invalid status 'Accepted'"; and
  a lock is stored and never enforced -- a virtual network with
  `CanNotDelete` was deleted. Both were fixed on 2026-12-19.

- **Event Grid domains publish, a topic or domain takes a Microsoft Entra
  token, and every Event Grid create answers what its client accepts
  (2026-12-18).** Measured first with az 2.90.0 and azurerm 4.81.0: a
  domain answered `endpoint: null` and null keys, every subscription on a
  domain or domain topic was refused, a bearer token was refused naming
  Entra, `az eventgrid partner registration create` failed "invalid status
  'Created'", and -- found by the sweep -- re-running `az eventgrid topic
  create`, `domain create` or `domain topic create` failed "invalid status
  'OK'", because azure-mgmt-eventgrid accepts ONLY 201 from those PUTs,
  update included (and 200 or 202 from a partner registration's create).
  - **Domains** have an endpoint of the topic's shape and keys, and are
    published to by the topic's handler with keys, SAS tokens and
    `disableLocalAuth`. An event names its domain topic (`topic`, CloudEvents
    `source`, or a custom schema's mapped `topic`; none is a 400) and
    reaches that domain topic's subscriptions and the domain-scope ones,
    which Microsoft says get every event. All four subscription paths are
    delivered: scoped on the domain or a domain topic (azurerm, az
    `--source-resource-id`) and the two child paths (`az eventgrid domain
    [topic] event-subscription`). A domain topic is auto-managed as
    Microsoft describes -- the first subscription creates it and the last
    one's delete removes it -- each only while the domain's flag is on.
    Live: az created and re-created all of it, an event for `t1`, `t2` and
    an unknown `ghost` reached the right queues, `ghost` was not created,
    and `t2` went with its last subscription; Terraform applied a domain,
    domain topic and both scoped subscriptions, planned clean, changed a
    tag (the 201 update), and destroyed.
  - **Entra**: a bearer token is accepted when it is within its window and
    its audience is `https://eventgrid.azure.net` (401 otherwise); with
    `--enforce-iam` its principal needs `Microsoft.EventGrid/events/send/action`
    on the data axis at the topic or domain (403 otherwise), so Contributor
    alone cannot publish. EventGrid Data Sender is bundled. Live with
    azure-eventgrid 4.22.1 and azure-identity 1.27.1: a `disableLocalAuth`
    topic refused the key and took the token; under `--enforce-iam` no role
    and Contributor were refused, Data Sender at the topic published to the
    topic and not to the domain, and Data Sender at the domain published.
  **What it leaves out**: Microsoft's pages give no status for an Entra
  refusal, so 401 and 403 are Nimbus's; three domain readings are Nimbus's
  (a delivered event's `topic` is the domain topic's id, a CloudEvent's
  `source` is delivered as sent, an event for an unknown domain topic
  reaches only the domain scope); a send assignment at a single DOMAIN
  TOPIC does not reach the domain endpoint, which is judged at the domain;
  namespaces stay unbuilt (Intake). Found in passing and fixed: a JSON
  `null` request body panicked every ARM PUT. The double-slash path `az
  resource update` sends, also found then, is the entry above.

- **The five restart tests that failed under load pass, and two causes were
  in Nimbus (2026-12-18).** Eight parallel copies of every lifecycle test,
  five runs each, all three clouds at once, failed **32 of 6600** at the
  commit before: 18 in `internal/gcp`, 10 in `internal/azure`, 4 in
  `internal/aws`. Three passes after: **0, 0 and 0**. What the 32 were:
  - **Memory-only processes shared one directory.** Without `--persist`, a
    Cloud Function's code went to `$TMPDIR/nimbus-gcf` and the AKS, EKS and
    GKE webhook kubeconfigs under `$TMPDIR/nimbus-{azure,aws,gcp}` -- one
    path for every Nimbus on the machine, so eight processes deploying a
    function called `fn` rewrote each other's `main.py` and Dockerfile (59
    of 64 failure messages in the GCP test). `core.ScratchDir` gives each
    process a root under the temporary directory and each server its own
    directory there, removed by `Shutdown`; two memory-only servers are
    asserted to share nothing. Proven live with two processes deploying
    `nimbus-hello` at once: each served its own, from its own directory,
    and both directories were gone after each stopped.
  - **An async deployment could start a site stopped after it read it.**
    Its goroutine read the site, a stop landed, and the goroutine then took
    the newest turn and started the stopped site from what it had read:
    `Stopped`, `Succeeded`, and a container -- once in 120 runs, then
    reproduced by running that start by hand. `provisionSite` starts from
    the body saved when its turn begins. Live, three rounds of `az webapp
    deploy --async true` followed at once by `az webapp stop` each ended
    `Stopped` with no container.
  - **The rest was the test harness.** `docker.Fake` bound a port only for a
    container that answered and skipped a taken one silently, so with every
    engine allocating from fixed bases, one test process's readiness probe
    was answered by another's container -- an app that never answered read
    `Succeeded` (0 of 480 alone, 8 of 160 beside answering tests) -- or by
    nothing. The Fake now publishes every running container's ports as
    Docker does and refuses a taken one with Docker's own message.
  - **That exposed a real race two processes on one machine also meet.**
    An engine judges a port free and another process binds it before
    `docker run` does. The `run` and `funcs` engines retried once; they try
    five ports now. k3s cannot retry -- the port is already in what the
    client was told -- so each cloud package's tests search cluster ports
    from a base of their own process's.
  **What it leaves out**: a k3s cluster started by two Nimbus processes at
  once from the same base can still lose its port, as before; the test fix
  is not a product fix for that, and it is recorded here rather than
  counted, because nothing but two Nimbus processes on one machine meets
  it.

- **A stop during a start leaves the state the stop asked for, on web apps,
  function apps, EC2 and GCE (2026-12-18).** `TestAStopDuringAStart`
  failed under load on CI's macOS leg (run 50365014527) and at the commit
  before Event Grid's, so it predated that work. Reproduced with eight
  parallel copies of 50 runs: **70 of 400** ended `Stopped` and `Creating`
  with no container. Instrumented, every failure had the same order: the
  restart took turn 2, the stop took turn 3, removed the container and
  settled `Succeeded`, and only then did the restart's goroutine run
  `provisionSite`'s re-mark -- written for "an older start ended between
  this change's save and its turn" -- and write `Creating` for a turn it was
  about to find superseded. Nothing was left to settle it. The test itself
  could not see this reliably: it waited for "a container", which the
  create's container satisfied at once, so whether the stop landed before,
  during or after the restart's start was timing. **Fixed** by making the
  re-mark one `store.Update` that writes only while the turn is still the
  newest; a stop takes its turn before it settles, so the two can no longer
  cross. Function apps share the hook and the fix. The test now holds the
  restart inside `docker run` and lets it go once the stop has taken its
  turn, and a second test runs the late goroutine by hand after a stop --
  the order the scheduler chose for those 70.
  **The same shape, swept:** an EC2 stop, start, reboot or terminate answers
  at once and does the work in a goroutine, and two asked back to back ran
  in either order -- a stop then a start ended stopped for **394 of 800**
  (8 copies, 50 runs, two orderings), and **0 of 100** unloaded. GCE's
  stop, start and reset had it worse, **544 of 800**, every operation
  reading DONE. Each verb is now numbered where it is asked, in the same
  step as writing the state its answer gave, and the background work of all
  but the newest does nothing: an older EC2 verb's answer stands, an older
  GCE operation finishes DONE with no error (no Google page says what GCE
  answers here; that is Nimbus's choice), and a reboot a later verb
  overtakes no longer reads as under way. **After, at the same load: 0 of
  400, 0 of 800 and 0 of 800**, twice. Tests hold the background work and
  run it newest first and in order. Azure VMs, AKS, container apps, EKS and
  GKE have no stop or start verb to interleave; a node pool's size is
  already read when its turn comes. **Left out:** a restart of Nimbus
  finishing an interrupted verb still applies it whatever was asked since,
  because after a restart nothing newer can be in flight; and the
  load-dependent restart test failures the same sweep found were a separate
  job, fixed the same day (the entry above).
- **Event Grid custom topics publish, and advanced filters decide
  (2026-12-18).** A topic's endpoint,
  `https://{topic}.{region}-1.eventgrid.nimbus.localhost/api/events`, had no
  port, no certificate name and no handler, and `filter.advancedFilters` was
  refused by name. Measured first with az 2.90.0, azurerm 4.81.0 and
  azure-eventgrid 4.22.1 (the publisher SDK, recorded against a listener):
  topic creates carry `inputSchema` (EventGridSchema, CloudEventSchemaV1_0,
  or CustomEventSchema with `inputSchemaMapping`) and `disableLocalAuth`;
  the SDK POSTs `/api/events?api-version=2018-01-01`, Event Grid events as
  an array with `application/json`, CloudEvents with
  `application/cloudevents-batch+json`, the key in `aeg-sas-key`, a SAS in
  `aeg-sas-token`; and az and azurerm send advanced filters as
  `{operatorType, key, value|values}`, a range as `[[lo, hi]]`. **Endpoint**:
  Nimbus's port added, a certificate for `*.{region}-1.eventgrid...` issued
  at handshake time for a region that holds a topic (as a container app
  environment's is), and the name added to the hosts containers get.
  **Auth**: the key in the header or query; a SAS in `aeg-sas-token` or
  `Authorization: SharedAccessSignature`, verified as the SDK's
  `generate_sas` and Microsoft's C# and Python samples sign it --
  HMAC-SHA256 with the decoded key over `r=...&e=...` as sent, where the
  page's prose describes something else -- signature first, then the
  resource the endpoint must lie under ("valid for all resources prefixed
  with the resource URI"), then the expiry, read in the formats the SDK,
  Python's isoformat and .NET's en-US write. `disableLocalAuth` refuses both.
  **Events**: Microsoft's answers (200, 400, 401, 404, 413 past 1 MB or
  5,000 events); an Event Grid event needs id, subject, eventType,
  eventTime and data, `topic` if sent must be the topic's id and
  `metadataVersion` "1"; a CloudEvent needs id, source, type and
  specversion "1.0" and keeps its extensions; a custom event is mapped as
  input-mappings.md shows (generated id and time, fields or defaults,
  `data` the whole original). **Delivery** through the existing queue,
  webhook and function machinery, retries and dead-letters included, to
  scoped subscriptions and az's `topics/{t}/eventSubscriptions`, with
  event-schema-compatibility.md's table deciding the delivery schema (a
  CloudEvents topic's subscription defaults to CloudEvents and cannot ask
  for Event Grid; CustomInputSchema only from a custom-schema topic).
  `regenerateKey` answered both keys null; it now moves the named key on and
  a re-apply keeps it. **Advanced filters**: all eighteen operators, on
  every source, with Microsoft's rules for case, missing keys, arrays
  (`enableAdvancedFilteringOnArrays`) and limits (25 filters, 25 values,
  512 characters). **A gap closed on the way**: subscriptions under
  `topics/`, `domains/` and `domains/{d}/topics/` went through with no
  check at all, so yesterday's off-machine-webhook refusal did not hold
  there -- measured, az created domain and topic subscriptions to
  `https://example.com`. A topic subscription is now checked like any
  other; domain, domain-topic, partner-topic and namespace-topic
  subscriptions are refused by name. Measured live: az created three
  topics and filtered, CloudEvents and CustomInputSchema subscriptions and
  was refused an off-machine webhook, an Event Grid delivery from a
  CloudEvents topic, a 513-character filter value and domain
  subscriptions; the SDK published with key1 and with a `generate_sas`
  token over verified TLS and was refused an expired token and a wrong
  key (401); curl published a custom event and was refused a non-array
  (400); the filtered queue held exactly the one event that passed three
  filters, the CloudEvent kept its extension and the CustomInputSchema
  queue held the event as sent; azurerm applied a topic, a CloudEvents
  topic and a subscription with five advanced filters, planned clean, and
  delivered one of three published events; a regenerated key and
  publishing survived a `--persist` restart. Blob put/get/delete,
  snapshots and leases unchanged. **Leaves out**: Microsoft Entra
  publishing and domain subscriptions, both built later the same day
  (above); the Event Grid to CloudEvents field mapping is Nimbus's (the
  system sources' one), as no page read gives one; three filter readings
  the page leaves open (NumberNotInRange on a missing key matches, an
  array key with arrays off is ignored, key segments match without regard
  to case); the error codes' spelling; two topics of one name in one
  region are not refused; and what stays under Intake -> Event Grid.

- **Event Grid delivers to webhooks and Azure Functions, and retries and
  dead-letters (2026-12-18).** Only a storage queue received events; every
  other destination was refused at create, a failed delivery was dropped,
  and `deadLetterDestination` was refused. az 2.90.0 sends a webhook as
  `{"endpointType":"WebHook","properties":{"endpointUrl":...}}`, a function
  as `AzureFunction` with `resourceId` `.../sites/{app}/functions/{fn}`, a
  dead-letter as `StorageBlob` with `blobContainerName`, and
  `retryPolicy {30, 1440}` on every create; azurerm reads a webhook URL
  back through POST `getFullUrl` (measured and read 2026-12-18).
  **Webhooks** must be `https://` on a `*.nimbus.localhost` name at
  Nimbus's own port -- a web app, a function app's HTTP trigger, a
  container app -- because "Event Grid only supports HTTPS webhook
  endpoints" and anything else would be the network (a Known limit). The
  validation handshake is synchronous at create: EventGridSchema POSTs a
  `SubscriptionValidationEvent` with `aeg-event-type: SubscriptionValidation`
  and wants 200 (not 202) echoing `validationResponse`; CloudEvents sends
  the OPTIONS abuse-protection request and wants `WebHook-Allowed-Origin`.
  A failure is 400, worded by Nimbus. The full URL is kept beside the
  body, a read shows `endpointBaseUrl`, and `getFullUrl` answers the URL.
  Delivery is served by Nimbus's own handler in process. **Functions**:
  measured against mcr.microsoft.com/azure-functions/python:4-python3.11,
  the host keeps its keys itself in `azure-webjobs-secrets/{hostId}/host.json`
  in its AzureWebJobsStorage (Nimbus's storage), writes them only once a
  request PRESENTS a key, and took its host id from the container's
  hostname. Nimbus sets `AzureFunctionsWebHost__hostid` to the site name,
  reads the master key from that blob, creates `eventgrid_extension`
  through `POST /admin/host/systemkeys/eventgrid_extension` (201, then kept
  by the host) and posts to `/runtime/webhooks/eventgrid?functionName=...&code=...`;
  a 404 there is `InvalidAzureFunctionDestination`, retried. ARM's
  `sites/{app}/host/default/listkeys` is answered from the same blob; at
  create the site must exist and be a function app. **Retries and
  dead-lettering**, for every destination: Microsoft's schedule (10s, 30s,
  1m, 5m, 10m, 30m, 1h, 3h, 6h, every 12h) at real times;
  `maxDeliveryAttempts` 1-30 and `eventTimeToLiveInMinutes` 1-1440 enforced
  at create; the TTL checked at the next attempt; no retry on 400, 413 or
  403, nor 401 for a webhook. A dead-letter is a blob
  `{SUBSCRIPTION UPPER-CASED}/{yyyy}/{M}/{d}/{H}/{guid}.json` holding a JSON
  array with `deadLetterReason`, `deliveryAttempts`, `lastDeliveryOutcome`,
  `publishTime` and `lastDeliveryAttemptTime` (lower case for CloudEvents).
  The retry queue persists under `--persist`, and an event stays on disk
  while its attempt is in flight. **Two existing gaps went with it**: az's
  `event-subscription update` PATCHes its fields UNWRAPPED at the top level
  and accepts only 201 (azure-mgmt-eventgrid: create_or_update and update
  both `[201]`), so every update changed nothing and failed with "invalid
  status 'OK'"; and azurerm's empty `expirationTimeUtc` was echoed back and
  broke every `az ... show` ("Invalid datetime string"). Measured live:
  azurerm applied a function app with an Event Grid trigger and an HTTP
  trigger plus three system-topic subscriptions (function, webhook, and a
  missing queue with `max_delivery_attempts = 1` and a dead-letter
  container), the plan after was clean, and a blob upload ran the function,
  fired the webhook and wrote a `NOWHERE-SUB/...` dead-letter; az created a
  webhook and a function subscription, was refused `https://example.com`
  and an HTTP trigger that does not answer the handshake (500), updated all
  three, and wrote an `AZDL/...` dead-letter; `listkeys` answered the
  master, `default` and `eventgrid_extension` keys; and an event held for a
  missing queue survived two `--persist` restarts and was delivered once
  the queue existed. Blob put/get/delete, snapshots and leases unchanged.
  **Leaves out:** Microsoft's five-minute delay before a dead-letter write
  (skipped); `TimeToLiveExceeded` and `NonRetriableError` are Nimbus's
  wording, as Microsoft names only `MaxDeliveryAttemptsExceeded`; the
  asynchronous handshake through `validationUrl`; batching (one event per
  request whatever `maxEventsPerBatch` says); probation; a dead-letter blob
  raises no blob event; the extra `aeg-*` delivery headers no page names;
  Microsoft Entra-protected webhooks; and what stays under Intake -> Event
  Grid.

- **Event Grid delivers storage blob events and resource events
  (2026-12-18).** A subscription on a storage account, a resource group
  or a subscription, or under a `Microsoft.Storage.StorageAccounts`,
  `Microsoft.Resources.ResourceGroups` or `Microsoft.Resources.Subscriptions`
  system topic, was refused as "Key Vault only" -- az 2.90.0 reached the
  hook for all three scopes and created all three system topics (measured
  2026-12-18). Both now feed the storage-queue delivery Key Vault events
  use, with the same filters and both schemas. **Blob events**, from
  event-schema-blob-storage.md (read 2026-12-18): `BlobCreated` on Put
  Blob (block, page or append), Put Block List and Copy Blob;
  `BlobDeleted` when a base blob goes, and not on an
  `x-ms-delete-snapshots: only` delete, which leaves it; `BlobTierChanged`
  when Set Blob Tier CHANGES a base blob's tier -- re-tiering a snapshot
  raises nothing, since the subject has no place for its time (Nimbus's
  reading). Staged blocks, page writes, appends, metadata, snapshots and
  leases raise nothing, as Microsoft names only those operations. The
  subject is `/blobServices/default/containers/{c}/blobs/{name}`, the
  topic the account, `dataVersion` empty, the data per type as
  Microsoft's examples carry it, and `sequencer` a 32-hex counter seeded
  from the clock so it keeps rising across a restart. **Resource events**,
  from event-schema-resource-groups.md: `ResourceWrite`, `Delete` and
  `Action` `Success` or `Failure` for a client's ARM PUT, PATCH, POST and
  DELETE, raised in `ServeHTTP` where the status is known, and for the
  writes a template deployment makes for its caller (which skip
  `ServeHTTP`). "GET operations don't create events" and neither does the
  data plane, so a container made through the data plane and mirrored
  into ARM, a provisioning goroutine and a parent/child mirror raise
  nothing: no client asked ARM for them. Delivered to the resource's
  group and to its subscription, each as the topic. Measured live with az:
  upload, copy, re-tier, delete delivered exactly four blob events, while
  a second same-tier call, a metadata update, a snapshot, a lease, a
  download and a snapshot-only delete delivered none; a vnet create and
  delete delivered `ResourceWriteSuccess` and `ResourceDeleteSuccess` and
  the GETs between them nothing. With azurerm 4.81.0 a storage system
  topic, its subscription (`included_event_types`, `subject_filter`) and
  an RG-scoped `azurerm_eventgrid_event_subscription` applied with a
  clean plan after, delivered only the filtered blob events and an az
  vnet write, and destroyed. Snapshots, leases and plain put/get/delete
  unchanged. **Leaves out:** `AsyncOperationInitiated`, which never fires
  (Nimbus has no archive rehydration and no unfinished copy); the
  `Cancel` resource types, since nothing is cancelled; a 4xx or 5xx is
  `Failure`, which is Nimbus's reading as the page does not say how ARM
  decides; a write answered while its resource still provisions is
  reported then, not when it settles; `httpRequest` is omitted on a PUT,
  which cannot be told from a create once answered, and `claims` carries
  only the object id; the blob data omits `requestId`,
  `clientRequestId` and `storageDiagnostics`; Data Lake events; and what
  stays under Intake -> Event Grid.

- **Event Grid delivers Key Vault events to a storage queue, and a key's
  `Notify` fires (2026-12-18).** A system topic and an event subscription
  were stored and delivered nothing -- az 2.90.0 and azurerm 4.x both
  created them cleanly (measured 2026-12-17), and a webhook to
  `https://example.invalid` was accepted in silence. The keyvault package
  now reports Microsoft's events (event-schema-key-vault.md, read
  2026-12-17) to a sink: `NewVersionCreated` on a key's create, import and
  rotation (on demand and swept), a secret's set and a certificate's
  create and renewal -- not a restore or a recover, and a certificate
  reports itself rather than its key and secret, which is Nimbus's
  choice; `NearExpiry` thirty days before a secret's or certificate's
  expiry ("The event is triggered 30 days before the expiration date")
  and at a key's rotation-policy Notify trigger, and not at all for a key
  without one; `Expired` at expiry. Only the CURRENT version, once per
  version, persisted so a `--persist` restart does not repeat one; a new
  `SweepExpiry` runs on the existing one-second ticker. Access-policy
  writes, and vault updates that change access or the RBAC model, raise
  `VaultAccessPolicyChanged`. A subscription scoped to a vault, or under a
  `Microsoft.KeyVault.vaults` system topic whose source is the vault,
  delivers to the storage queue it names, filtered by
  `includedEventTypes` and the subject filters, in `EventGridSchema` or
  `CloudEventSchemaV1_0`. **The message is one JSON object, base64**:
  neither half is stated on any Microsoft page read; base64 is what the
  Functions queue trigger decodes and a single object is what it binds,
  so both are Nimbus's reading. A missing queue drops the event, as Event
  Grid does with no dead-letter destination, and says so in the activity
  feed. Refused at create by name: any destination but `StorageQueue`, any
  source but a vault, `advancedFilters`, dead-lettering,
  `deliveryWithResourceIdentity` and `CustomInputSchema`. **A permanent
  Terraform diff went with it**: azurerm's
  `FlattenEventSubscriptionSubjectFilter` hides `subject_filter` only when
  the read carries `subjectBeginsWith` and `subjectEndsWith` as EMPTY
  STRINGS, so every plan after a clean apply wanted to remove a block
  nobody wrote; they come back empty now. **And a certificate DELETE
  answers with the deleted bundle**, so `recoveryId` and
  `scheduledPurgeDate` are no longer null in `az keyvault certificate
  delete`. Measured live: azurerm applied a function app, a vault, a
  system topic and two subscriptions with a clean plan after; `az
  keyvault secret set` with an expiry five days out put
  `SecretNewVersionCreated` and `SecretNearExpiry` on the queue and the
  function app's queue trigger ran on both (`NIMBUS-QUEUE-FIRED`,
  `Executed 'Functions.queueproc' (Succeeded)`) -- Microsoft's
  secret-rotation pattern with a queue between event and function; the
  scoped subscription's `subjectBeginsWith = "never-"` delivered nothing;
  az created a vault-scoped subscription that delivered
  `KeyNewVersionCreated` and was refused a webhook and an advanced filter
  by name. Key Vault and blob controls unchanged. **Leaves out:** what is
  listed under Intake -> Event Grid, and `EmailContacts`, which is email
  and a Known limit.

- **Storage tables serve `$batch`, and Key Vault hands readers a snapshot
  (2026-12-17).** Two items, one Intake residual and one reported finding.
  **`$batch`**: `POST /$batch` is routed before the entity path and a
  multipart changeset is applied atomically, rolled back if any part
  fails; the envelope answers 202 and a failing part answers 400 naming its
  zero-based index. Each part is authorized for a SAS through the same
  `authorizeSAS` a single request uses (the `copy.go` precedent), with
  `tn` read as an unsigned input to the signed string, so a token for one
  table cannot write another by batching. Parts with and without
  `Content-Length` are both read. Measured with azure-data-tables 12.7.0's
  `submit_transaction`: two upserts, then a mixed insert/replace/delete,
  then a transaction whose second insert collides -- refused with
  `TableTransactionError` naming part 1, and the rows before and after
  identical. The client's own cross-partition guard refuses a mixed batch
  before sending it. **Reader copies**: keys, secrets and issuers were
  returned by their accessors as the STORED objects, so a concurrent
  `UpdateKey` or `UpdateVersion` changed a version a reader was
  serialising; certificates had been fixed on 2026-12-13. The accessors
  and the delete, recover and rotate mutators now return copies, one level
  deeper for keys and secrets because their versions are mutated in place,
  and the recovery id is set inside the locked mutator rather than by the
  handler on what came back. `snapshot_test.go` asserts it under `-race`;
  the earlier reading that issuers raced too was wrong, since the issuer
  handler already copied. A full live run with az 2.90.0 against a fresh
  server passed for secrets (set, show, list, list-versions,
  set-attributes, delete, list-deleted, recover), keys (create,
  set-attributes, show, list, delete, recover), certificates (create,
  show, list, delete, recover) and issuers (create, list, show); blob
  put, get, snapshot, lease and delete were unchanged. A `secret set`
  failure reported by the session that built this did not reproduce;
  its cause is unproven -- that session's server had its own CA, which
  is the likely one. **Leaves out:** the certificate delete response's
  `recoveryId`, recorded under Intake -> Key Vault.

- **A blob LEASE is classifiable for a SAS, the five container operations
  only an account SAS may perform are refused to a service SAS, and a
  lease's letters are decided per ACTION.** Three findings closed and one
  over-grant of this project's own undone, all on the blob SAS
  classifier, all reproduced live with `az`-minted tokens first. A blob
  lease was unclassifiable, so `PUT /{container}/{blob}?comp=lease` was
  refused to every token -- measured under a container SAS carrying
  `rwdlc`. A blob SERVICE SAS could create a container (201), delete one
  (202) and read and write container metadata and properties (200 each),
  which Microsoft's service-SAS list forbids. **The letters are per lease
  action**, which is what neither earlier reading of the question got
  right: `lease-blob`'s Service SAS section says the operation "requires
  the **Write (w)** permission as part of the service SAS token" and its
  own account-SAS row gives "Write (w)" alone, while `create-account-sas`
  gives "Write (w) or Delete (d)" with the footnote "The `Delete`
  permission allows breaking a lease on a blob or container with version
  2017-07-29 and later", which `create-service-sas`'s Delete row repeats.
  All three agree once read carefully -- `w` permits every action, `d`
  additionally permits BREAK -- so a flat "wd" lets a delete-only token
  ACQUIRE, which no page grants. That is exactly what `lease container`
  carried from the day it was first classified (2026-12-16) until now, an
  over-grant introduced by the job that classified it, and one assertion
  from that job is corrected rather than deleted. The five container
  operations are refused per operation rather than by reading the prose
  list: `create-container`, `delete-container`,
  `set-container-metadata`, `get-container-properties` and
  `get-container-metadata` each say "supports authorization using an
  account SAS only. Service SAS and user delegation SAS aren't supported
  for this operation" on its own page. **What it leaves out**: List Blobs
  is untouched, because its own page says it "supports three types of
  shared access signatures", and so is the container-level Find Blobs by
  Tags. The container ACL is in NEITHER SAS table and has no SAS section
  on either of its own pages, which name only Shared Key, so there is no
  sourced letter for it at all; it is read as container PROPERTIES --
  **Nimbus's choice**, from the forbidden list's "Container metadata and
  properties can't be read or written" -- which keeps
  `az storage container set-permission` working under an account SAS
  where refusing it to every SAS would not. Put Block and Put Block List
  now take `c` or `w` and not `a`: their own pages split the case
  `create-account-sas` flattens ("Put Block (create new block blob) |
  Create (c) or Write (w)", "(overwrite existing block blob) | Write
  (w)"), and `a` is sourced nowhere, `create-service-sas`'s Add row
  reading "Add a block to an append blob", which is Append Block -- an
  over-grant measured live at 201 under an `sp=a` token. List Containers
  gains `serviceCannot` as belt-and-braces, changing no behaviour, since
  level `'s'` is already outside an `sr=c` or `sr=b` token's scope.
  Seventeen injections, each confirmed in effect by the old text's
  absence, all bite. Live: every lease action by every letter (`w` does
  all five, `d` only break, `r` nothing), the five refused to a service
  SAS carrying `racwdl` and permitted to an account SAS, put block 201
  for `w` and `c` and 403 for `a` and `r`, and the controls -- plain put,
  get, delete, snapshot, metadata, blob leases, `az` upload and download,
  and a `terraform` apply, clean plan and destroy -- unchanged.
- **An instance's operation is DONE when the instance is (2026-12-12).**
  Measured first, with gcloud 592.0.0 and the google provider 6.x: a create,
  stop, start or reset answered an operation that said RUNNING and stored
  one that said DONE (`put` keeps a copy, and the status was set after it),
  so `instances stop` returned at STOPPING with the container up, create at
  PROVISIONING, reset at STAGING, and a create whose image does not exist
  exited 0. Terraform saved `current_status = "RUNNING"` after a stop and
  its next plan stopped the instance again. Both clients wait for the
  operation and neither for the state; Google's lifecycle page has the stop
  complete when the instance enters TERMINATED. Now the operation is stored
  RUNNING and finished with the state, so gcloud returns at TERMINATED or
  RUNNING and the plan after a Terraform stop and start is clean. A boot
  that fails puts its error on the operation and a delete ends the
  operations waiting for the instance. **A create that fails leaves no
  instance**: the provider drops it from its state, and one left behind
  answered 409 to the next apply and held its subnetwork against the
  destroy. One finished by a restart and failing keeps its record, reading
  TERMINATED, because nobody is waiting for that operation. Leaves out:
  operations do not survive a restart, so a client waiting through one gets
  a 404 while the stop itself finishes (measured: gcloud exits 1, the
  instance reads TERMINATED); and the error code (`INTERNAL_ERROR`, 500) is
  Nimbus's choice.
- **A Pub/Sub subscription outlives its topic (2026-12-12).** Google's
  reference for `projects.topics.delete` says existing subscriptions are
  not deleted, their `topic` reads `_deleted-topic_`, and a topic created
  again under the name is a new one with none of the old subscriptions; the
  delete-topic guide says the backlog stays available. Nimbus deleted the
  subscription and its messages, because the graph nests it under its topic
  and a delete takes what is nested. It now moves to the project in the
  same step that removes the topic (`core.Store.DeleteKeeping`). Proven with
  gcloud across a `--persist` restart: the message published before the
  delete is pulled, the one published to the new topic is not delivered.
  `detached`, which is another state with no backlog, is not touched.
  Leaves out: `topics.detachSubscription`, and the brief error real Pub/Sub
  gives when a name is created again at once.
- **A Cloud Run revision takes over once it answers (2026-12-12).** Found
  as one more container and sidecar left running by every deploy; measuring
  it found two more faults in the same place. An update answered 503 for
  0.6 s, because the traffic moved before the new container was up, and a
  FAILED update answered 503 for good beside the old container, still
  running. Now the revisions serving go on serving until the new ones
  answer, then requests move, then the other containers go; a failed deploy
  leaves what was serving alone and removes what it started, putting that
  container's last lines in the error. `trafficStatuses`,
  `latestReadyRevision` and `observedGeneration` say what is serving, as
  Google's reference has them do, and the proxy routes by them. Measured
  after: 25 requests through an update all 200, and 200 after a failed one.
  A revision with any share keeps its container and is not restarted. The
  service reads `reconciling` until the old containers are gone, so a
  `--persist` restart finishes a takeover cut short: eight `kill -9` from
  0.02 to 1.0 s after the request, on both sides of the takeover, each ended
  with the new revision serving and its two containers alone. A revision
  that can receive traffic, or is the latest, can no longer be deleted;
  deleting one that was serving left a container not even the service's
  delete found. **Nimbus's choices, both stated:** the old container goes
  at once, where Cloud Run may keep an idle instance up to 15 minutes and
  lets a request in progress finish, so a request still running on it is
  cut (measured: a 502 naming the service); and the refusal's status is 400, which Google's page does not give.
  Leaves out: `minInstanceCount`, tag URLs and the idle wait; a revision's
  own `Ready` condition still says SUCCEEDED when its container failed, and
  only the service and the operation say otherwise; and a traffic-only
  update still makes a new revision record.
- **AKS node counts tell the truth (2026-12-11).** Measured first with
  azurerm 4.x against a `--persist` scratch server, sampling the cluster,
  the agent containers and `kubectl get nodes` about every half second.
  A CREATE was already honest: a 3-node cluster had all three nodes Ready
  at +31.4 s, Terraform finished at +31.8 s and `Succeeded` was first read
  at +32.1 s, because the cluster's Provision waits for every node to
  register. Three things were not. (1) A pool's Provision started agent
  containers and returned without waiting: a scale from 3 to 5 nodes
  finished at +3.8 s with 3 of 5 registered (5 of 5 Ready at +6.3 s), and
  a second pool of 2 reported "Creation complete after 1s" with neither
  node there (Ready at +5.1 s). (2) A scale from 5 to 1 removed the agent
  containers and left `kubectl get nodes` listing five, the four removed
  ones NotReady from about 40 s and still listed past two minutes: k3s
  never deletes a Node whose kubelet went away. (3) A SIGTERM after a
  3-node cluster's server container started and before any agent did
  read `Succeeded` with ONE node of three after the restart, at +3 s and
  still at +30 s, because `reattach` set `Succeeded` once the server's API
  answered. A restart with a settled cluster agreed (pools 1+2, three
  Ready nodes, two agents, clean plan). Bryan approved three fixes. The
  shared k3s engine's `ScaleAgents` reads a removed agent's hostname (its
  node name) with inspect, removes the container, and THEN deletes the
  Node with kubectl in the server container, since a running kubelet
  re-registers a Node deleted under it. An AKS pool's Provision waits for
  its nodes to register, as the create does. And `reattach` compares the
  adopted nodes (agents plus the server) with the pools' total and marks
  a short cluster `Failed` with `ProvisioningInterrupted`, naming the
  counts -- Bryan's choice, as for a cluster interrupted before its
  container existed. (Since 2026-12-12 a cluster cut short is finished
  instead; one whose agents were removed from outside still reads Failed.) After, same method: scale 3 to 5 finished at +6.5 s
  with 5 of 5 registered at +5.4 s; scale 5 to 1 ended with
  `kubectl get nodes` at one node; the second pool took 4 s with its nodes
  registered; the interrupted 3-node cluster read `Failed` ("found 1 of 3
  nodes") at +3 s and +30 s while the whole cluster beside it stayed
  `Succeeded` with a clean plan. Leaves out: Nimbus waits for nodes to
  REGISTER where Microsoft's scale-cluster page (read 2026-12-11) says AKS
  waits until nodes are Ready before scheduling pods on them -- Ready came
  within the same half-second sample at create, and a node that registers
  and never readies cannot hang the hook; a scale-in deleted the Node
  without cordoning or draining it, where Microsoft says nodes are
  "cordoned and drained" (drained since 2026-12-11, its own entry
  below); and the engine change applies to GKE and EKS scale-downs
  too, covered by the engine's unit test and not measured live on those
  clouds. A stopped agent counting as a node, and ghost Nodes left by a
  scale-down before this change, are both fixed since 2026-12-11 (below).
- **`az containerapp env create` and `az containerapp create` work
  (2026-12-11).** Both refused every location: az checks `--location`
  against `GET /subscriptions/{sub}/providers/Microsoft.App`
  (containerapp/_utils.py `_ensure_location_allowed`, az 2.90.0) and no
  resourceType in any namespace carried `locations` ("List of eligible
  locations: ."). az also finds the type with an exact, case-sensitive
  `==`, so the lower-case `managedenvironments` would have failed even
  with locations. Every listed type now carries the subscription's own
  22-region list (what `az account list-locations` shows), and a hooked
  type is named in its hook's casing. With that fixed the create ran and
  az then exited non-zero with `TypeError: 'NoneType' object is not
  iterable`: az sends every unset field as an explicit null, Nimbus echoed
  them, and az's output transformer iterates `container["env"]` when the
  key is present. The container-app hook now drops null-valued members at
  any depth. After, with az 2.90.0: both commands exit 0, the app answers
  200 on its FQDN, `-l mars` is refused naming the 22 regions, and the
  `azure-containerapp` and `azure-basic` Terraform examples apply,
  re-plan clean and destroy. Leaves out: real ARM lists display names
  ("East US") where Nimbus lists short names, which az normalises to the
  same thing; what real ARM returns in place of the nulls is unmeasured
  (it cannot be the null echo, or az would crash against Azure too);
  spec-only types keep lower-case names (the null-dropping stays scoped to
  container apps on evidence: on 2026-12-11, of eleven `az ... create`
  commands run with `--debug` -- storage account, key vault, vnet, nsg,
  identity, acr, eventgrid topic, app service plan, webapp, Log Analytics
  workspace and container app environment -- only the environment sent
  explicit nulls, six of them, and its echo crashes nothing: `env create`,
  `show -o json` and `-o table` all exit 0); and `Microsoft.App/jobs` was not
  modelled then (it runs since 2026-12-12, in an entry of its own below).
- **GCP settles what a restart interrupted, in all three kinds
  (2026-12-10).** (Replaced on 2026-12-12: a restart finishes what it interrupted, see
  "Work cut short is finished by the next start".) `internal/gcp/server.go`'s reattach adopted every
  engine's containers and settled no resource -- the shape AWS had until
  2026-12-10 and Azure until 2026-12-06. Recorded as a Known limit from
  reading the code while measuring the AWS half; measured against gcloud
  592.0.0 now, and the three kinds turned out to be three different
  shapes.

  **A GCE instance** stays `PROVISIONING`. Measured, a create pinned to a
  non-local image and SIGTERMed during the pull so no container was ever
  made: `gcloud compute instances describe` answered PROVISIONING
  immediately after the restart and PROVISIONING sixty seconds later,
  beside a healthy RUNNING one. A failure settles to **TERMINATED**,
  because GCE has no status for one and TERMINATED is what a machine that
  is not running reads as -- and it keeps the instance startable, which
  is what the retry decision above needs. The reason rides in a
  `nimbusStateReason` field, written in the same store.Update as the
  status. PROVISIONING is the status settled from the container; STOPPING
  and STAGING have been finished since 2026-12-11 (below).

  **A Cloud Run service** stays `reconciling: true` with
  CONDITION_RECONCILING. Measured with `command: ["sleep"], args:
  ["3600"]` so the readiness probe can never succeed: the same fifty
  seconds after the restart, container still running. Run HAS a transient
  state and `reconciling` is it, since the provisioning goroutine writes
  `reconciling: false` with SUCCEEDED or FAILED when it finishes. A
  running container settles it SUCCEEDED even though that probe never
  succeeded -- the rule working as designed, and what Azure's container
  apps, on the same engine and the same probe, already do.

  **A Cloud Function has no transient state at all**, which is worse than
  being stuck in one, and the Known limit's "keeps whatever transient
  state it had" was wrong about it. `fillFunction` writes
  `state: "ACTIVE"` at the CREATE, before anything is built, and
  `provisionFunction` writes nothing to the body on success. Measured, a
  create SIGTERMed during the build: ACTIVE right after the create with
  nothing built, ACTIVE again after the restart with its container
  exited, and a **502** from its own url. A client is told the function
  is ready and every call fails.

  So the function settle has THREE conditions: ACTIVE, no running
  container, AND no `nimbusDeployed` marker, which `provisionFunction`
  writes once `Start` succeeds. The marker IS the transient/settled
  distinction this kind lacks. Without it the settle would fire on
  "ACTIVE and nothing running", calling a function that deployed fine and
  whose container later crashed a FAILED DEPLOYMENT -- rewriting history,
  and touching a settled state on a runtime condition, which the rule
  does nowhere else. The create still writes ACTIVE: a DEPLOYING there
  could stick in Terraform state for ever, since the provider reads the
  state once while the function is deploying and never looks again. A
  function deployed by an older Nimbus carries no marker, so it is
  settled only if its container is also not running -- and then its url
  really does 502.

  **The live measurement caught a defect the unit tests could not.** A
  Cloud Run service's container is labelled with its REVISION's resource
  id, not the service's, because `run.go` starts one container per
  revision -- so `up[serviceID]` could never be true and a service whose
  container was plainly running settled CONDITION_FAILED. The test had
  labelled its container with the service id and so could not fail. The
  lookup asks about `latestCreatedRevision`, the revision the interrupted
  deploy was bringing up, since with traffic split across revisions an
  older one may also be running and that says nothing about this deploy.

  Proven live: an interrupted service settled FAILED with its message
  while healthy ones kept SUCCEEDED; an interrupted function settled
  FAILED with `stateMessages`; a function with the marker whose container
  had been STOPPED BY HAND stayed ACTIVE, which is the history the
  single-condition version would have rewritten; and a settled instance
  started again, reaching STAGING.

  Nothing was needed for the start window: both `Found` types already
  carry Docker's `Status`, and `Shutdown` already waits on the functions,
  services and vms engines.

  Leaves out: nothing further across a restart -- `STOPPING`, `STAGING`
  and AWS's `stopping`/`shutting-down` are finished since 2026-12-11,
  below. And
  `fillFunction` writing ACTIVE at the create is the root cause, left in
  place deliberately for the Terraform-state reason above.
- **A restart settles what it interrupted, and an instance keeps its
  metadata port (2026-12-10).** (Replaced on 2026-12-12: a restart finishes what it interrupted, see
  "Work cut short is finished by the next start".) Four restart and lifecycle gaps, three of
  them recorded as "Leaves out" lines on earlier work and one found while
  measuring them. **Starting a failed instance again** was worse than the
  guess recorded for it: `applyInstanceChange` returned early when the
  engine had no container and only Terminate had a branch there, so the
  transient state the handler had already written stayed -- measured with
  aws-cli 1.40.33, `start-instances` answered 200 "pending" and was still
  `pending` 110 minutes later, and `stop-instances` stuck on "stopping"
  the same way, which the report did not mention. A start now boots it
  again (real EC2 says `terminated` and refuses a start; Nimbus keeps it
  `stopped`, so a stopped instance that would not start is a third state
  matching neither), a stop lands on `stopped`, and a successful boot
  clears the `stateReason` a previous failure left. **Starting a failed
  function again** was already correct and closes by measurement: the
  invoke refuses with `ResourceConflictException` naming the docker error,
  twice over, with the state left `Failed`, which is what real Lambda does
  too. **A metadata listener after a `--persist` restart** was dead and
  silent: the address is baked into the container's environment at start,
  so only the old port is any use, and `reattach.go`'s comment said that
  port "would be a different one" -- true only because nothing recorded
  it, where SSH has recorded `nimbusSSHPort` since Milestone 11.
  Measured: before a restart the host listened on *:51551 and a request
  from inside the container returned the role name; after it nothing
  listened there and the same request answered "Network is unreachable",
  while the instance read `running`. `vm.MetadataConfig` records the port
  and the listener comes back on it, in all three clouds, since the bug is
  in the shared engine -- and a stop/start had the same fault by a third
  route. **A start in flight when Nimbus stops** leaked nothing in the
  ordinary case, because the shutdown sweeps function containers by label
  rather than from the registry; what it left was the resource itself,
  stuck `Pending` for ever, and the invoke path then bypassed its own
  Pending gate (reattach adopts the container, so `lambda.Get` is not
  nil) and answered `ServiceException ... EOF` after four retries.
  `restart_interrupted.go` applies Azure's settle rule to AWS -- a
  container that is up means the work finished, stopped or restarting
  means it failed, none at all means it was interrupted -- and the funcs
  engine joins run and vm in waiting for starts in flight, for the
  `docker run` window the label sweep cannot cover. Leaves out: GCP
  settles nothing either, below; `stopping` and `shutting-down` across a
  restart (finished since 2026-12-11, below); and the `docker run` window
  itself is pinned by a test rather than by a live measurement, being too
  narrow to hit on purpose.

- **A persisted store written before Milestone 18 may hold a stale file.**
  `fsname.Encode` is the identity for ordinary lowercase keys, so existing
  data loads unchanged, but a key that previously collided or failed to write
  can leave one orphan file from the broken era. Startup SAYS how many such
  files it is ignoring, so the orphan no longer sits there unmentioned.

  **Reconciled in Milestone 28.** It used to be left to walk order, which was
  silent data loss rather than untidiness: a legacy path and an encoded one
  decode to the same key, so both arrived as current versions and the lexical
  winner was the legacy one — a write after the upgrade went to the encoded
  name and the next start served the bytes it replaced. The S3 store now
  canonicalises every path before reading any of it: a legacy file with an
  encoded twin is stale and removed, one without a twin is renamed, and both
  are logged. Azure's blob store never had it, because it reads a blob's name
  from its manifest rather than from the path.
- **A workspace's logs are bounded** at 10,000 lines per workspace, and
  they DO survive a restart with `--persist` — see the entry below, which
  this one contradicted for several milestones by saying they were "NOT
  persisted even with --persist". Two entries twenty lines apart said
  opposite things about the same store, and nothing failed because
  nothing read either. Ingestion
  polls each running app's console every three seconds, so a line can be
  up to three seconds late.

  **All four sources now reach a workspace** (since Milestone 28), where for
  several milestones only a container app's output did:

  | source | table | mechanism |
  |---|---|---|
  | container app console | `ContainerAppConsoleLogs_CL` (alias `ContainerAppConsoleLogs`) | the environment's `appLogsConfiguration` |
  | AKS monitoring add-on | `ContainerLogV2` | `addonProfiles.omsagent`, pod logs through the Kubernetes API |
  | diagnostic settings | `AzureActivity` | ARM control-plane operations within the setting's scope |
  | agent ingestion API | `{Log-Type}_CL` | `POST /api/logs`, signature verified against the workspace's shared keys |

  What is NOT modelled: the monitoring agent's inventory tables
  (`KubePodInventory`, `KubeNodeInventory`, `Perf`), which need a metrics
  pipeline Nimbus has nothing to fill from; a resource's own diagnostic
  CATEGORIES, since the only platform log here is the ARM request, so a
  resource-scoped setting collects those into `AzureActivity` rather than
  into a resource-specific table; and a setting naming a storage account or
  an event hub instead of a workspace, which collects nothing rather than
  guessing a workspace was meant.
- **The KQL subset is `where`, `project`, `summarize`, `order by`,
  `sort by`, `top`, `distinct`, `take`, `limit` and `count`.** `where` is
  a real recursive-descent parser now: **parentheses group**, `not`
  works, `and` still binds tighter than `or`, and a quoted value may
  contain brackets and the words `and`/`or`/`not` without being read as
  syntax. It understands `ago(10m)`, `ago(7d)` and `datetime(...)`, and
  `contains` is case-insensitive as KQL's is. An expression that does not
  parse as a WHOLE is refused rather than partly applied.

  **`summarize` takes `count()`, `countif(<condition>)`,
  `dcount(<col>)`, `min(<col>)` and `max(<col>)`, several at a time, with
  `name =` renaming the output column and `by` grouping on several
  columns.** `countif` reuses the `where` parser, so it understands
  exactly what a `where` does. `sum()` and `avg()` are refused for a
  REASON rather than as unimplemented: **this table has no numeric
  column** — every one is a string or a datetime — so there is nothing to
  add up, and parsing digits out of a log line would be inventing a
  number the column does not have.

  Everything else is refused and named rather than guessed at: sorting on
  more than one column, `extend`, `join`, `mv-expand`, `parse`, `render`
  and every other function. An aggregation is also
  TERMINAL here — after `summarize`, `distinct` or `count` only `take` and
  `limit` still apply, because carrying groups and numbers on through the
  rest of a pipeline would mean inventing semantics.
- **A workspace's rows survive a restart** with `--persist` — as
  CloudWatch Logs' events, Pub/Sub's backlogs and DynamoDB's stream
  records all do now too. It was the first of the four, and the reason it
  was given is the one that eventually moved the other three. They used not to, and the failure was
  quiet rather than loud: a query against a reloaded workspace simply
  returned nothing, which is indistinguishable from a workspace nobody has
  used. They are still bounded at 10,000 lines per workspace.
- **Azure Functions WORK**, since Milestone 20: an
  `azurerm_linux_function_app` with `zip_deploy_file` applies, `curl` of
  its hostname returns what the handler returned, the plan afterwards is
  clean, it survives a restart, and the destroy leaves no container and no
  built image. See `examples/terraform/azure-functions`.

  **On Apple Silicon they run EMULATED**, and once did not run at all.
  Microsoft publishes the Functions host for linux/amd64 only, so Nimbus
  falls back to `--platform linux/amd64`. In Milestone 21 the emulated
  host faulted and served 503 for ever (Rosetta included); re-measured in
  Milestone 28 on the same hardware with a newer image digest it applies,
  answers, fires a timer, plans clean and destroys clean. Slower than
  native, and dependent on an image Nimbus does not control.
- **A site reports its SKU whatever shape the plan reference takes.** Fixed
  2026-12-16, found by an end-to-end test run rather than by a unit test --
  which is the point worth keeping: every unit test for sites passed,
  because they all send a full ARM id.

  `az functionapp show` crashed with **`KeyError: 'sku'`**. az 2.90.0's
  `is_flex_functionapp` (`appservice/utils.py`, read 2026-12-16) reads
  `app["properties"]["sku"]` with no default once `serverFarmId` is
  non-nil, and the field was absent.

  *The cause is that ONE client sends the plan reference in two shapes.*
  `az functionapp create --plan planE2E` sends `"serverFarmId":
  "planE2E"`, the bare name, while `az webapp create --plan planE2E`
  sends the full ARM id for the same plan, created moments earlier by the
  same CLI; azurerm sends a full id for both. `sitePlan` looked the
  reference up with `store.Get` verbatim, and the store keys by full
  lowercased ARM id, so the bare name missed, the plan read as nil and
  `setSiteSku` returned early. A bare name now resolves against the
  site's own resource group, which is the only place a plan named without
  a scope can be.

  **The web app was the oracle, and not for the reason it looked like.**
  `az webapp show` worked throughout -- not because the web app's body
  carried something the function app's lacked, but because az happened to
  send the other shape. That is the kind of difference that reads as "the
  other command is fine" until somebody asks why, and it is why the fix
  pins both shapes with the full id as the control.

  `is_flex_functionapp` has **thirteen callers** in `custom.py`, so the
  surface was wider than the single command that was run. Measured after
  the fix: `functionapp show`, `list`, `config appsettings list`, `stop`,
  `start`, `restart` and `webapp show` all answer, and both site kinds
  report `sku` as the plan's tier. `serverFarmId` is still echoed as the
  client sent it -- az only checks it for `None` and azurerm sends a full
  id, so normalising it would change a value clients read for no
  measured gain.

- **Stop, start and restart act on a FUNCTION APP, and `az functionapp
  create` works (2026-12-15).** Code and container sites were fixed on
  2026-12-12 and function apps were left out, by one bail-out. Measured
  with az 2.90.0 against the azure-functions example with its real
  container running: `az functionapp stop` exited 0, the site read
  Running, the container was Up and the hostname answered 200, while the
  same verb on the other two kinds left each Stopped with a 403 and no
  container -- so the verb was accepted and did nothing, which is the
  state this project keeps finding to be worse than a refusal.

  Nothing else had to change for them: `siteRuns` already answered yes,
  `reprovisionSite` already goes through the shared
  `Microsoft.Web/sites` hook, and the 403 `SiteStopped` a stopped
  hostname answers is decided by the stored state rather than by the
  kind. Two things did. A stopped function app was provisioned again by
  the next update, where a container site had been guarded since it was
  built -- so it read Stopped and served. And the refusal told a person
  with a function app to run `az webapp start`, which is not the command
  they reach for; it names the one for the kind now. Measured after:
  stop leaves it Stopped with no container and a 403 naming
  `az functionapp start`, an app-settings write does not revive it,
  start brings it back answering, a plain restart REPLACES the
  container, and a `--persist` restart leaves a stopped app stopped with
  the plan clean.

  **`az functionapp create` created nothing before this**, which the
  sweep found rather than the residual: `GET
  /providers/Microsoft.Web/functionAppStacks` answered `{"value":[]}`
  from the ordinary empty-collection path while `webAppStacks` was
  populated, so az refused every runtime client-side -- "Supported
  runtimes for os linux are: []" -- with nothing reaching the server. The
  same shape as `az containerapp env create` refusing every region
  against a provider listing carrying no locations. The listing is
  DERIVED from `functionImages` rather than written beside it, so the
  advertised set and the hostable set cannot drift: `az functionapp
  list-runtimes` reports python 3.11, a create with it answers Running,
  and `--runtime node` is refused by az itself naming `['python']`.

  **A restart honours `softRestart` and `synchronous`**, the two query
  parameters Microsoft's Restart page documents (read 2026-12-15).
  Measured live with the state settled on both sides: a plain restart
  replaced the container and a soft one left it untouched. In Nimbus a
  configuration change is applied by the write that makes it, so a
  running site has nothing left for a restart to apply and a soft restart
  does nothing to it -- reading "only if necessary" that way is Nimbus's
  own, since the page says what the parameter asks for and not what makes
  a restart necessary. `synchronous` is accepted and changes nothing
  observable, because Nimbus's restart is awaited by its caller either
  way. What this leaves out: deployment slots, and any site kind Nimbus
  does not run, which keeps the old 200 because stopping nothing while
  reporting Stopped would be the same lie turned round.
  `docs/LIMITATIONS.md` and `docs/TROUBLESHOOTING.md` have the detail and
  both digests.

  **Timer and queue triggers work too** (Milestone 28), which needed blob
  leases: a timer must fire once however many host instances are running,
  so its listener takes a lease on a blob before it will start. The
  example carries a `ticker` timer and a `queueproc` queue trigger fed by
  `enqueue`'s queue output binding, and CI asserts both fire -- and that
  the timer keeps firing across a Nimbus restart, which is the bug that
  got through once. The container runs with `--restart unless-stopped`,
  because the host SHUTS ITSELF DOWN after a storage outage and expects
  the platform to start it again; without that, a thirty-second outage
  left a function app Exited while it read back clean.

  The host is Microsoft's own image, so the programming model is the real
  one -- both the classic `function.json` model and the v2 decorators were
  measured. Nimbus BUILDS an image per deployment, because the host finds
  zero functions in a bind mount and loads them from an identical tree
  baked in with a `COPY`; that stays offline, since a local base image
  plus a `COPY` touches no network.

  Two limits worth knowing. **Dependencies must be vendored** into
  `.python_packages`: the image ships the host and the Python worker but
  not `azure-functions`, and real Azure installs `requirements.txt` with a
  remote build that needs the network. Nimbus REFUSES a deploy without
  them rather than letting every invocation fail on an import. And
  **Python 3.11 is the only runtime**: each is its own image of about
  1.5 GB, the table is keyed by `linuxFxVersion`, and an unknown stack is
  refused by name rather than run on the nearest image.

  A function app's logs are in its container console, NOT in Log
  Analytics. Real Azure routes them through Application Insights, which
  Nimbus does not model -- so there is no workspace for them to reach, and
  the console carries both the handler's own output and the host's
  `Executed 'Functions.hello' (Succeeded...)` record.

  There are no slots and no durable functions, and only the timer, queue
  and HTTP triggers have been measured -- a blob or Event Grid trigger may
  well work on the same storage, and has not been tried. The deployment
  (Kudu) site implements the zip deploy and the deployment history and
  nothing else of its large surface.

  Written up with the measurements in `docs/prompts/m20-functions.md`.
- **EC2 actions that name an existing resource now authorize against its
  ARN**, so a narrow EC2 policy can be proven narrow. Instance lifecycle,
  VPC and subnet deletes and modifies, security-group rules, routing,
  gateways, key pairs, and tagging — whose resources are of mixed kinds,
  read off each id's own prefix. A request naming SEVERAL needs permission
  on every one, as real AWS requires: terminating two instances with
  access to one terminates neither, and the refusal names the forbidden
  id rather than the first in the list.

  **The entry here had the direction backwards**, and it mattered. It said
  authorizing against `"*"` meant a narrow policy "grants it on all of
  them — too much rather than too little, which is the direction a client
  cannot be hurt by". Measured: a policy pattern is matched AGAINST the
  request's resource, so a policy naming
  `arn:aws:ec2:…:instance/i-mine` against a request resource of `"*"`
  does **not** match. The old behaviour therefore REFUSED a narrow EC2
  policy outright — a failed apply, not a silent over-grant. `"*"` as a
  request resource is the strictest option available, not the widest,
  which is also why it is the right answer for an id whose kind Nimbus
  cannot name: guessing one would compose an ARN a broad policy happens
  to match, and allow something nobody granted.

  Every Describe still authorizes against `"*"`, because AWS itself
  requires that for a filter-based query. IAM's resources were already
  named; what stays `"*"` there is what AWS requires too.
- **All three clouds enforce**, since Milestones 14 and 17: AWS IAM, Azure
  RBAC and GCP IAM, plus resource policies and Azure `dataActions`. This
  entry used to say the opposite — that only AWS was enforced — and stayed
  wrong for four milestones after that stopped being true. It was caught by
  running the `--enforce-iam` examples rather than by reading, which is the
  same lesson the rest of Milestone 18 kept teaching.
- **Cloud Functions Gen 2 runs** since Milestone 24, built from source on
  the `run` engine, so all three clouds run code. `python310` through
  `python313`; a runtime Nimbus has not been measured against is refused
  BY NAME rather than served by the nearest interpreter. **Gen 1 is not
  emulated** -- a different API with a different resource -- and its list
  answers empty while a gen 1 deploy refuses naming Gen 2, because
  `gcloud functions list` reads both and merges them.
  - The source archive has to CARRY its dependencies, installed by one
    documented `pip install --target` step, because real Cloud Functions
    installs `requirements.txt` during a remote build and a remote build
    is the one thing an offline emulator cannot have. The same bargain the
    `azure-functions` example makes.
  - `gcloud functions deploy --gen2` works, and needed four endpoints the
    Terraform provider never asks for. Two are Cloud Functions' own -- a
    runtime catalogue and `functions:generateUploadUrl`, gcloud's own
    route for getting the source in. The other two are not: gcloud reads
    Service Usage and Cloud Build before deploying, and without endpoint
    overrides those requests go to the REAL Google. `nimbus gcp register`
    points them here; neither product is emulated and anything beyond the
    pre-flight is refused by name.
  - **Cloud Build is not emulated at all.** Images are built with the
    local Docker daemon, so there is no build to submit or poll.
- **GCP IAM is enforced**, behind `--enforce-iam`: the project policy since
  Milestone 14 and a resource's own bindings — a bucket's, a topic's, a
  Cloud Run service's — since Milestone 17. This entry used to end by
  saying resource-level policies were "recorded and not evaluated", which
  had been false for two milestones, while the AWS entry fifty lines above
  said the opposite.
- **Cloud Run SPLITS TRAFFIC across revisions.** `traffic` is honoured:
  one container per serving revision, and the proxy picks a revision per
  request by weight -- random, as real Cloud Run's is, so 90/10 is a 10%
  chance rather than every tenth request. Proven live with two different
  nginx images, told apart by their `Server` header: 91 and 9 out of 100
  at 90/10, and pinning to one revision sends everything there. A
  revision with 0% gets NO container, which is what keeps "a redeploy
  leaves a history" from meaning "everything you ever deployed is
  running", and a named revision serves what IT was deployed as rather
  than what the service looks like now. A set of percentages that does
  not sum to 100, a negative share, or an allocation type nobody
  implemented is refused by the WRITE with a 400, as real Cloud Run
  refuses it. Sidecars share a network namespace as they do on Azure,
  since both clouds sit on the same `run` engine. What it does NOT have
  is Azure's replica count: `scaling.minInstanceCount` round-trips and
  one copy of each serving revision runs. A `tag` on a traffic target
  round-trips and serves no per-tag hostname, which would need DNS the
  GCP port deliberately does not have. There is no scale-to-zero, no
  concurrency limit, no CPU or memory limit, and no Cloud Run jobs.
  `gcloud run deploy` is not implemented — the Knative API is served
  read-only, for `list` and `describe`. (All of these were built on 2026-12-24,
  and a tag's hostname needs no DNS: `*.localhost` resolves by itself.)
- **Pub/Sub messages are bounded and SURVIVE a restart** with `--persist`,
  as CloudWatch Logs' events, Log Analytics' rows and DynamoDB's stream
  records do. This entry used to
  say they did not, and that "if a restart loses something it should lose,
  it is one of these two" — a hedge rather than a measurement. Real
  Pub/Sub keeps an unacknowledged message for seven days, so publishing,
  restarting and pulling nothing is indistinguishable from never having
  published. **A LEASE is deliberately not persisted**: it says somebody
  is holding a delivery, and after a restart nobody is, which is the case
  real Pub/Sub redelivers. The delivery COUNT does carry over, being a
  property of the message rather than of whoever held it. A dead-letter policy
  DECIDES since 2026-12-08: after `maxDeliveryAttempts` attempts the
  message is forwarded to the dead-letter topic and leaves the
  subscription, and a dead-letter topic that does not exist keeps the
  message rather than dropping it. There is no ordering guarantee, no
  `seek` and no snapshots;
  an `oidcToken` on a push subscription is recorded and never minted or
  verified. Push only reaches endpoints on this machine, by design. (All
  three, and the token, were built on 2026-12-24.)
- **An AKS cluster's node resource group dies with its cluster** — this
  entry used to say it outlived one, and that stopped being true when
  `deleteNodeResourceGroup` was written. The group is parented to the
  SUBSCRIPTION, because that is where a resource group really lives, so
  `Store.Delete`'s cascade can reach it neither by ID prefix nor by
  `ParentID`; it has to be deleted by name, by the thing that made it.
  Pinned by `TestTheNodeResourceGroupDiesWithTheCluster`.
- **GCS object versioning is a real history now; what it still lacks is
  lifecycle.** A write against a versioned bucket ARCHIVES the generation it
  replaces — stamping `timeDeleted` on it rather than laying a marker, which
  is how GCS differs from S3 — a delete archives the live generation, a
  `generation=` parameter reads or removes one, and `?versions=true` lists
  every generation oldest-first. A generation number is never reused, even
  after the newest is deleted, and the counter survives a restart. What is
  NOT modelled: no lifecycle rule ever expires a noncurrent generation, so a
  history only shrinks when something deletes a generation by number; and
  **composite objects work** --
  `POST .../o/{dest}/compose` joins up to 32 sources in the order given,
  which is what `gcloud storage cp` uses for a parallel composite upload
  -- and there are still no customer-managed keys. A composite object
  reports its `componentCount` and has NO `md5Hash`, because real GCS
  cannot compute one for a composition and omits it; the 1024-component
  ceiling on a RESULT is counted but not enforced. (Lifecycle rules and
  customer-managed keys were built on 2026-12-24.)

  **Signed URLs are VERIFIED, signature and all.**
  A URL `gcloud storage sign-url` produced with a Nimbus-ISSUED
  service-account key is honoured; one whose signature is tampered with,
  whose object is swapped for a neighbour, whose expiry has passed or
  which was signed by a key Nimbus never issued is refused naming the
  reason. The GOOG4 canonical request and string-to-sign were settled by
  reproducing a real one byte for byte — the oracle method the SAS work
  used — which settled four things the documentation gets wrong or omits:
  gcloud LOWER-CASES the query parameter names (`x-goog-signature`),
  where the documentation capitalises them; the signature is HEX, where a
  SAS's is base64; the canonical request ends in the literal
  `UNSIGNED-PAYLOAD`; and the signed host and path are Google's
  VIRTUAL-HOSTED `{bucket}.storage.googleapis.com` and `/{object}`, which
  gcloud emits even with a storage endpoint override pointing at Nimbus.

  That last one decides the design, twice over. The signed host can never
  be the host a request arrives on, so verification RECONSTRUCTS Google's
  name for the bucket the path addresses — which costs nothing in
  strictness, since the bucket and object still come from the path. And a
  signed URL targets the XML API, where the bytes come back with no
  `alt=media`: adding that parameter changes the canonical query and
  breaks the signature, as it would in real GCS. So honouring one means
  serving the XML download shape, at `/{bucket}/{object}`, matched only
  when a request carries `x-goog-signature` — the same narrow dispatch
  rule the unsigned AWS `AssumeRoleWithWebIdentity` POST needed. Using a
  real signed URL against Nimbus therefore takes replacing the HOST and
  nothing else.

  `x-goog-signedheaders` beyond `host` works since 2026-12-08: the
  canonical header block is built from the request's own headers, with
  `host` still reconstructed, so a URL signed over `content-type;host`
  verifies only when the request carries what was signed. A signed header
  the request lacks is refused by name.

  What is NOT implemented: a signed URL for a PUT, DELETE or resumable
  upload, refused by name rather than ignoring the verb it was signed
  for; and the V2 signing scheme. (The first was built on 2026-12-24.)

  Worth knowing why this one CAN be verified where S3's cannot: an S3
  presigned URL is HMAC'd with a secret Nimbus does not hold, so only its
  expiry is enforceable; a GCS signed URL is RSA-signed with a service
  account key Nimbus issues and keeps the public half of, like an Azure
  SAS. An emulator can honestly check what it issued.
- **OAuth works, since Milestone 26, and here is its shape.** A
  service-account key Nimbus issued signs a JWT assertion, the signature is
  VERIFIED against the public half Nimbus kept, and a `ya29.` token comes
  back and resolves to that account. The GCE metadata server mints one too,
  for code inside Nimbus. A member-shaped `access_token` still works
  exactly as before, which is what keeps every other example unchanged.
  A token's OAuth scopes limit it since 2026-12-08: this entry used to say
  they were recorded and never checked.

  Not implemented: `gcloud auth login` (needs a browser and real Google),
  `generateAccessToken` impersonation, and workload identity federation (both
  built on 2026-12-24).
  Google's older `/oauth2/v1/certs` document is not served either; the JWKS
  lives at `/oauth2/v3/certs`, and nothing in either measured client flow
  fetches the v1 shape.
- **Every example's lock file now covers four platforms, and a test keeps
  it that way.** This entry said four examples had no committed lock file
  and that every other one carried all four platform hashes. **Both halves
  were wrong.** `azure-rbac-enforced` had two all along -- one per root
  module, and the check had looked in the directory above them -- so it
  was two examples, not four; and of the twenty-five lock files that were
  committed, seventeen carried a single platform, because a plain
  `terraform init` records only the one it ran on.

  The cause of the one genuinely missing file was a per-example
  `.gitignore` containing `.terraform*`, which also matches
  `.terraform.lock.hcl`: `azure-functions`' lock file was invisible for
  several milestones because of that glob, and `examples/apps/url-shortener`
  had the same line. Both say `.terraform/` now.

  `TestEveryExampleLocksEveryPlatform` walks `examples/` for root modules
  rather than listing them, which is how it immediately found
  `examples/multicloud` -- a directory the hand survey that preceded it
  had missed. It checks three things, each teeth-checked: a lock file
  exists, it carries four platforms per provider, and no `.gitignore`
  between the repository root and the module swallows it.
- **Lambda publishes versions, has aliases and has LAYERS.** `publish = true` snapshots the configuration AND the code, an
  alias is a stable name with a qualified ARN of its own, and invoking a
  pinned version really runs that version's handler — proved by changing
  the handler, re-applying, and watching version 1 answer with the old code
  while `$LATEST` answered with the new. A version's container is started on
  the FIRST invoke rather than at publish time, so a `publish = true` on
  every apply does not leave a container per version running for versions
  nobody calls. Lambda also has **event source mappings** now, so a
  DynamoDB stream really invokes a function. A weighted alias's
  `routing_config` IS honoured: the split
  is random per request, as real Lambda's is, which is why
  `X-Amz-Executed-Version` names the version that really ran rather than
  the alias. **Function URLs work**: `create-function-url-config` returns a
  URL, `curl` of it invokes the handler with a payload format 2.0 event --
  `rawPath`, `requestContext.http.method`, headers lower-cased -- and the
  handler's `{statusCode, headers, body}` becomes the HTTP response, while
  a plain value comes back verbatim as 200 JSON. A thrown handler is a 502
  with a generic body, because there is no `X-Amz-Function-Error` header
  for a browser to read. The URL is a path on Nimbus's AWS port rather
  than `{id}.lambda-url.{region}.on.aws`, which would need DNS and TLS
  that AWS here deliberately does not have -- the same bargain the Cloud
  Run proxy makes. **Layers work**: a published layer version
  is a zip unpacked into one merged `/opt` tree, read-only, and the AWS
  base image already has `/opt/python` on `sys.path` -- so a handler
  imports a module it does not ship with no runtime wiring at all,
  proved with the real CLI. Several layers merge in the order the
  function lists them, later winning, because `/opt` is a single path and
  Docker cannot overlay two bind mounts there. Clearing the list
  unmounts it. A version's resource policy is
  recorded and round-trips (`AddLayerVersionPermission`,
  `GetLayerVersionPolicy`, `RemoveLayerVersionPermission`), and is NOT
  enforced -- it exists because a client reads it back, and there is only
  one account here for it to let in. `Principal: "*"` without an
  `OrganizationId` is refused by name, because a layer shared with the
  world by accident is the one mistake that API can make.
  `Content.Location` is empty because there is no presigned URL to hand
  out rather than a URL that would 404. A thrown handler is reported as
  one: `FunctionError=Unhandled`, a 502 at a function URL, and a
  `PollingError` on an event source mapping -- which needed a fix,
  because RIE sends no `X-Amz-Function-Error` header and all three
  silently read as success until now. **Reserved concurrency is ENFORCED**: an
  invocation beyond the ceiling is refused with the 429
  `TooManyRequestsException` real Lambda sends, carrying
  `Reason: ReservedFunctionConcurrentInvocationLimitExceeded` and a
  `Retry-After`, so `reserved_concurrent_executions = 0` really does
  switch a function off. The count is per FUNCTION, shared by every
  version and alias, and it is checked BEFORE anything looks at a
  container, because the throttle is the service refusing rather than
  the environment being busy. **Provisioned concurrency round-trips and
  reserves nothing**: Nimbus runs one container per function and has no
  cold start to avoid, so there is nothing to pre-warm -- it reports
  `READY` and allocated in full, which is honest about there being
  nothing to wait for rather than leaving a client polling an
  `IN_PROGRESS` that never completes. An
  `Event` invocation ran immediately, with no queue and no retry, until
  2026-12-23.
- **DynamoDB streams work, and an event source mapping consumes them.** Every write
  to a stream-enabled table is recorded, `StreamViewType` decides what each
  record carries, `LatestStreamArn` and `LatestStreamLabel` are on the table
  description, and `aws dynamodbstreams` reads the records back. **One shard
  per table**, which is a simplification with a useful property: real
  DynamoDB only orders records within a shard, so one shard gives a total
  order — more than real DynamoDB promises. Records are in memory and bounded
  at 10,000, and they SURVIVE a restart with --persist. They used not to,
  defended as "what a real stream's 24-hour expiry produces anyway" --
  which a five-second process restart is not. The sequence counter is
  seeded from the highest number on disk, never from zero, so no number is
  ever issued twice: a consumer resuming with AFTER_SEQUENCE_NUMBER would
  otherwise skip new records or replay old ones, silently. Same rule as a
  GCS generation number. Nothing splits a shard and nothing expires
  a record. An **event source mapping** polls a stream and invokes a Lambda
  with the records — the poller is a goroutine per mapping, restarted on a
  restart, and it is the only emulated source: Kinesis, SQS and Kafka are
  refused by name. Filter criteria, bisecting, an on-failure destination, a
  parallelisation factor and AWS's own retry rule were built on 2026-12-23;
  until then a failed batch was skipped after three attempts.
- **DynamoDB TTL expires items, and the removal reaches the stream.** A
  background sweeper deletes items whose TTL attribute has passed, stamped
  with the service principal that distinguishes an expiry from a client's own
  delete — which is what a consumer archiving expired items reads. Reads are
  NOT filtered, because DynamoDB's own model is a background deletion and
  filtering would make an item vanish with no record of it going. Nimbus
  sweeps every second where real DynamoDB takes up to 48 hours: prompter is
  the useful direction for an emulator and cannot hide a bug. An attribute
  that is not a readable unix time leaves the item alone, as real DynamoDB
  does — deleting too much is the one mistake here that cannot be undone.
- **A DynamoDB secondary index answers with what it PROJECTS, and holds
  only the items that carry its keys** (since 2026-12-04). Measured
  before, with aws-cli 1.40.33: a Query on a KEYS_ONLY global index
  returned all seven attributes of an item where DynamoDB returns the four
  keys, INCLUDE did the same, a Scan of any index returned an item with no
  index key at all, and an unknown `IndexName` answered from the base
  table. Now, from the botocore model's `Projection` and `Select`:
  KEYS_ONLY is the index keys plus the table's keys, INCLUDE adds
  `NonKeyAttributes`, ALL is the whole item, and a read naming an index
  defaults to `ALL_PROJECTED_ATTRIBUTES`. Query and Scan share one lookup
  (`lookupIndex`, `internal/aws/dynamodb_index.go`); a global index holds
  items with its partition key and its sort key if it has one, a local
  index items with its sort key. A GLOBAL index refuses, with
  `ValidationException` (400), `Select=ALL_ATTRIBUTES` unless it projects
  ALL and a `ProjectionExpression` naming an attribute it does not
  project, since it cannot fetch from the table; a LOCAL index answers
  both from the whole item, as AWS fetches them from the table. An
  unknown `IndexName` is refused the same way. **The refusals' message
  text is Nimbus's own** -- real DynamoDB's wording could not be checked
  offline -- and says so. The base table is unchanged, and the projection
  lives in the stored table definition, so it survives a `--persist`
  restart with no storage change. Proven with the AWS CLI on a table with
  one global index of each type, a KEYS_ONLY local index and a sparse
  item, before and after a restart. What it leaves out is under Intake's
  residual gaps.

  **Two leftovers were closed on 2026-12-05.** Measured with aws-cli
  1.40.33: a Query and a Scan with `Select=ALL_PROJECTED_ATTRIBUTES` and no
  `IndexName` both exited 0 with every item. AWS's Query and Scan
  references say the value is "Allowed only when querying an index", so
  both are now refused with `ValidationException` (400, Nimbus's wording);
  any index, local or global, still accepts it. And a page of a
  global-index Query, a local-index Query and a global-index Scan each
  returned `LastEvaluatedKey` `{pk, sk}`, the table's keys alone. An index
  read's `LastEvaluatedKey` now also carries the index's own keys
  (`{pk, sk, status, ts}` on the global index, `{pk, sk, ts}` on the local
  one), and a table read's is unchanged. **That shape is not stated in
  AWS's API reference**, which says only "the primary key of the item
  where the operation stopped", and it could not be checked against real
  DynamoDB offline. It is the shape the report described, and it costs
  nothing if wrong: paging still resumes by the table key, which both
  shapes contain, so a start key in the old two-key shape keeps working.
  Measured before the fix, paging with the two-key form already returned
  the right next page, so the defect was only the shape a client was
  given. Proven with the AWS CLI: both refusals exit 255 naming
  `ALL_PROJECTED_ATTRIBUTES`; pages 5 4, 3 2, 1 with the four-key
  `LastEvaluatedKey`; the CLI's own `--page-size 2` paging gives the same
  order; and the old shape still resumes at 3 2. **An index read's
  `ExclusiveStartKey` must carry the index's keys since 2026-12-09**, where
  before it was accepted: measured with aws-cli 1.40.33, a Query naming a
  global index with the table's key alone answered 200 with Count 0 and
  ScannedCount 1, resuming past the only item on a token no index page
  could have produced. Strictness rather than correctness -- the resume
  goes by the table key, which an index key always contains -- and safe
  against Nimbus's own tokens, because an index page's `LastEvaluatedKey`
  already carries the index's keys and the guard checks the same set that
  emits them. The refusal's TEXT is Nimbus's wording and says so, because
  AWS's exact behaviour here is reported rather than verified; what is
  faithful is the `ValidationException` and the 400.

  **Condition expressions have real precedence, parentheses, `NOT`,
  `size()` and nested attribute paths.** The old parser held a FLAT list
  of terms and evaluated them left to right, which is not DynamoDB's
  grouping -- measured against an item where a=1, b=9, c=9,
  `a = 1 OR b = 2 AND c = 3` returned FALSE where DynamoDB returns true,
  because it computed `(a OR b) AND c`. Silently wrong items, which is
  worse than the parenthesis refusal beside it, because it looked like it
  worked. Now `OR` < `AND` < `NOT` as in DynamoDB, brackets group,
  `profile.address.city` and `tags[1]` resolve (through maps and lists,
  with every `#name` component substituted), and `size()` is an operand
  defined on the types real DynamoDB defines it on -- a binary's size is
  its DECODED byte count, and a type it is not defined on reports absent
  rather than zero. Proven with the real CLI. An expression that does not
  parse as a WHOLE is still refused rather than partly applied.
- **CloudWatch Logs keeps 10,000 events per stream, and they SURVIVE a
  restart with `--persist`.** They used not to, defended in the code as
  deliberate: "logs are the one thing nobody expects to survive a restart
  of the service that wrote them, and a file per stream would be a lot of
  small writes". Neither half held. With `--persist` the container that
  wrote the lines outlives the process, so it is Nimbus that restarted
  rather than the service; and a file per GROUP on a three-second timer is
  what Log Analytics already did for a workspace's rows. The deciding
  argument is the one that made those rows persist: a query coming back
  empty is indistinguishable from "nothing has run yet". Two stores of the
  same kind were answering differently, which was an inconsistency rather
  than a decision. `filterPattern` now implements the
  TEXT language — required terms, `?optional`, `-excluded`, quoted phrases,
  case-sensitively as CloudWatch is — and since 2026-12-09 **all three
  forms**: a JSON pattern (`{ $.level = "ERROR" }`) selecting on the fields
  of a JSON message, and a space-delimited one
  (`[ip, ..., status_code = 4*, bytes]`) naming a line's columns
  positionally. Both were refused by name until then, and before that
  compared literally against each message, which matched nothing and came
  back empty — indistinguishable from "nothing has been logged yet". The
  two structured forms share ONE condition evaluator, because they differ
  in exactly one thing: where the left-hand side of a comparison comes
  from. A `%regex%` and a `$.*` wildcard
  selector were refused until 2026-12-23. A retention policy is applied by a
  sweeper, though CloudWatch's smallest retention is a DAY, so nothing
  expires in a session you are watching; the sweep takes a time, so a test
  pins the behaviour rather than leaving it hypothetical.
- **S3 lifecycle rules are stored, served and applied; what nothing does is
  fire one in a session you are watching.** S3's own minimum is a DAY —
  `Days` and `NoncurrentDays` are whole days and the API refuses 0 — so no
  rule a client can write expires anything while somebody is looking. The
  sweep is implemented faithfully and takes `now` as an argument, so a test
  asks what happens eight days out and the behaviour is pinned rather than
  hypothetical. A rule Nimbus does not apply is REFUSED by name rather than
  stored and ignored: storage-class transitions, tag and object-size filters,
  `Date`, `ExpiredObjectDeleteMarker` and aborting incomplete multipart
  uploads. A lifecycle rule deletes data, so one accepted but not applied is
  a backup that silently is not running. Expiring the CURRENT version of a
  versioned object means laying a delete marker, which is a different
  operation and is not approximated. Cloud Storage's rules round-trip on the
  bucket document and nothing expires there either.
- **S3 object versioning is a real history now.** A lifecycle rule's
  `NoncurrentVersionExpiration` does expire old versions (see the
  lifecycle entry; this one used to say nothing ever did). An overwrite against an Enabled bucket keeps what it
  replaced, a delete lays a delete MARKER whose removal undeletes, `Suspended`
  keeps the history and stops adding to it, and `?versions` reports every
  version and marker newest-first with `IsLatest`. A bucket that has never
  had versioning is unchanged, down to the absent `x-amz-version-id`. What
  is NOT modelled: MFA delete
  is not implemented; and a batch delete whose body names version ids is
  authorized as `s3:DeleteObject` alone, because S3's bodies are
  deliberately not buffered for the permission check. An upload in flight is
  held in memory and bounded at 512 MB,
  so it does not survive a restart — real S3 keeps an incomplete upload
  until a lifecycle rule reaps it, and `ListMultipartUploads` here only ever
  shows what this process started. **Deliberate, not a gap:** losing an
  upload to a restart costs a client a retry, which every client here is
  already written to do, so persisting parts would add a disk format to
  support a resume nothing performs. A ranged GET honours one range; a
  multi-range request is answered with the whole object rather than a
  `multipart/byteranges` body, because no client Nimbus serves sends one.
- **The activity feed is seeded from the JOURNAL when there is one**, so it
  no longer starts empty after a restart. This entry used to say the opposite
  and to propose the fix as "a small change if it ever grates" -- the change
  was made, in `core.Bus.RecentEvents`, which reads the journal and falls back
  to the in-memory ring, excluding `kind: "snapshot"` records so a restart
  does not look like somebody recreating the world. What remains true is that the
  journal lives in the DATA DIRECTORY, so without `--persist` there is none
  and the feed falls back to the ring: an empty feed on a fresh data
  directory means nothing has run yet, which is accurate. This used to read
  "log EVENTS are not persisted", which collided with two other entries --
  CloudWatch Logs' events and Log Analytics' rows both survive a restart
  now -- by using "log events" for the journal, a term that since Milestone
  19 names something else that does persist.
- **The plan overlay's type tables are complete for the examples, and a test
  keeps them that way.** They used to be "deliberately partial: add a line
  when an example needs one", which is how a table drifts — measured when the
  test was written, **every** `google_*` type was missing, so the overlay had
  never placed a single change on a GCP graph, and eight AWS and six Azure
  types the examples use had no line either. An unmapped change still draws,
  labelled with its Terraform address, which is why nothing failed and nobody
  noticed. `TestEveryExampleTypeIsAccountedForInThePlanOverlay` now reads the
  examples' own `.tf` files, so a type nobody considered fails a test; a type
  with no Nimbus resource behind it (a bucket's `?versioning` sub-resource, a
  `kubernetes_*` object) is listed with its reason instead.
- **Plan overlays reach the network view, pending subnets included.** A ghost
  still carries no body, so a relationship derived from one is lost — but the
  relationship that matters is carried another way. A pending subnet's
  `vpc_id` is listed under `after_unknown` exactly as its own id is, because
  the network does not exist yet either; the plan keeps it in its
  `configuration` section as a Terraform ADDRESS, which `PlanChange.References`
  now carries. The network view resolves those against the other ghosts,
  picking the one whose type is that cloud's network — addresses rather than
  per-provider field names, so it needs no table to keep up to date.
  **References inside MODULE CALLS are resolved too** (2026-12-03): inside a
  module Terraform writes addresses and references module-relative and
  keyless (`aws_vpc.main.id`) while the change is `module.app["a"].…`, so a
  reference is qualified by the change's `module_address`; a `var.` is
  followed to the caller's module-call expression and a `module.N[k].out`
  into that module's output, and the result is still kept only if it is a
  pending change. A counted referrer (`aws_subnet.x[0]`) finds its
  configuration with the key stripped. Measured with Terraform 1.16.4 on a
  config with a nested module, a for_each module and a count module: all
  six module resources were unrelated before and link after. Not followed:
  `local.*` (the plan carries no locals expressions), `data.*`, `each.*`,
  `count.*`.
- **`REQUESTS_CA_BUNDLE` replaces the trust store rather than adding to it,
  and `nimbus az register` now writes a COMBINED bundle** — the CAs `az`
  already trusted plus ours, at `~/.nimbus/certs/nimbus-ca-bundle.pem` — so
  `az bicep install` and `az upgrade` keep working while it is set. Measured
  both ways against pypi.org: 200 with the combined bundle, a TLS failure
  with the Nimbus CA alone. The base store is certifi's, found by asking a
  Python interpreter, falling back to the platform's PEM bundle; **Windows
  keeps its roots in a certificate store rather than a file**, so there
  certifi is the only route and without it the fallback says so rather than
  writing a bundle that trusts only us.
- **Deployments work at ALL FOUR ARM scopes**: resource group,
  subscription, management group and tenant. Proven with real `az`:
  `az account management-group create/list`, and
  `az deployment mg|tenant create/show/list/validate/what-if`. Each
  scope's own function resolves (`managementGroup()` reports the id,
  name and display name; `tenant()` answers the fuller object above a
  subscription and `tenantId` alone below), `deployment().location`
  comes from the request's top-level `location` at every scope above a
  group, and every WRONG-scope function is refused by name --
  `resourceGroup()` and `subscription()` above a subscription,
  `managementGroup()` anywhere but its own scope. `tenant()` is
  deliberately available everywhere, because a tenant contains all of
  them. The four listings stay apart, since a deployment's scope is part
  of its identity. **Management groups are FLAT**: real ARM nests them
  under a tenant root group, and Nimbus keeps one level because a
  nesting nothing consults would be a claim it cannot honour. They DO
  hold subscriptions since 2026-12-10, and an assignment at one reaches
  them -- see the Shipped entry on management-group membership; what
  stays unmodelled is a group inside a group. Its
  `create` answers **200**, not 201 -- `az` refuses a 201 outright while
  quoting a correct body back, the fourth time that confusion has come
  up here.
  `az deployment sub create/validate/what-if/show/list` all work, a
  subscription template creates resource groups (and anything else at that
  scope), `deployment().location` comes from the request's own `location`,
  and `resourceGroup()` is REFUSED there by name rather than answering with
  an id for a group with no name. The two listings are kept apart, because a
  deployment's scope is part of its identity. Still unimplemented:
  `templateLink` (which would fetch over the network) and Complete mode. **Nested deployments work**: the resources
  always did, because a nested deployment is an ordinary
  `Microsoft.Resources/deployments` resource going through the same PUT, and
  what did not was reading its OUTPUTS — `reference('inner').outputs.x.value`
  needed a bare NAME to resolve within the template, and the outer deployment
  to wait for the inner one.
  **A deployment waits for every long-running resource it creates** (since
  2026-12-04), not just for nested deployments: any type with a
  `Hook.Provision` (VMs, AKS clusters and agent pools, container
  registries, container apps, function apps, nested deployments) is
  awaited until it is Succeeded, Failed or Canceled before the next
  resource starts. Measured before, with az 2.90.0: a VM template's
  deployment was Succeeded at 0.07 s while the VM was Creating until
  0.24 s, and the template's own `reference()` output read "Creating".
  A failure fails the deployment with the resource's own reason; what
  was created before stays, the failed resource stays Failed, and what
  comes after is never attempted. What it leaves out: resources are
  awaited ONE AT A TIME, where ARM runs independent ones in parallel, so a
  template with several VMs takes their sum. `--no-wait` is client-side
  and needs nothing here.

  **A deployment reports ARM's own states, and a restart cannot strand
  one (2026-12-05).** Measured with az 2.90.0 and a template holding one
  AKS cluster: `az deployment group show` read `Creating` while the
  deployment ran. That is the generic state every `Hook.Provision` type
  shares, and it is not one of ARM's deployment states (Accepted, Running,
  Succeeded, Failed, Canceled). A deployment caught mid-run by a
  `--persist` SIGTERM read `Creating` in `state.json` and at every read
  for minutes after the restart, because the run is a goroutine and
  nothing resumes it.

  Now `Hook.RunningState` lets a type report its own in-progress word, and
  a deployment reports `Running`. It never reports `Accepted`: ARM uses
  that while it validates and queues, and Nimbus validates in `BeforePut`
  and starts at once. That is Nimbus's choice. On startup, Azure's
  `reattach` marks every deployment still `Running`, `Accepted` or
  `Creating` (the word a store written before this holds) as `Failed`. The
  state and the reason go in one write, with code `DeploymentInterrupted`
  (Nimbus's code and wording) saying a restart does not resume a run and
  to deploy again.

  It is failed rather than resumed, because resuming would PUT every
  resource again and re-run the `Provision` of VMs and clusters the
  restart has just adopted. Finished deployments and every other type's
  state are untouched.

  Proven with az: `Running`, `Running`, then `Succeeded` while one ran.
  One caught mid-run read `Running` before the SIGTERM and in
  `state.json`, then `Failed` with `DeploymentInterrupted` from the first
  read after the restart, and still `Failed` 30 s later. A finished
  deployment stayed `Succeeded`. The same `az deployment group create`
  then exited 0 with `Succeeded`.

  What it leaves out: nothing is resumed or retried. Deploying again is
  the client's step, and a nested deployment caught mid-run is failed like
  any other.
- **A resource group's location is immutable now, as it is in real ARM.**
  A write that changes it is refused 409 naming both locations; a write
  that omits it carries the existing one forward, because an immutable
  field that is absent has only one value it could be.

  This entry used to say a location change was "silently kept", and
  **measurement showed the opposite**: the group really moved. It also
  missed a worse bug beside it — a PUT carrying only tags WIPED the
  location, since a PUT replaces the body and nothing carried the old
  value forward, and the store's Location field is what the visualizer
  draws from. Found by the test written for the first bug.

  The objection recorded here — that refusing "would fail an
  otherwise-idempotent re-deploy" — does not hold, and measuring it is
  what settled the item. `location` on `azurerm_resource_group` is
  ForceNew: azurerm 4.x plans `must be replaced` / `# forces replacement`
  and never sends a changing PUT, so Terraform cannot reach the refusal
  at all. Proven end to end afterwards: clean apply, clean re-plan, and
  the ForceNew replace still moves the group by destroying and recreating
  it. The paths that CAN reach it, `az group create` on an existing group
  and an ARM template redeploy, are refused by real Azure too.

  The comparison is on NORMALISED locations, so re-deploying with the
  display name "West Europe" against a group stored as "westeurope" is
  not a change — a raw comparison would refuse an apply that asks for
  nothing, which is the failure the old objection feared.
- **Two spec types have nothing to fill**: `Microsoft.Compute/sshPublicKeys`
  and `Microsoft.Sql/servers/firewallRules` genuinely declare no read-only
  field and no default, so the table skips them.
- **Key Vault emulates secrets, keys and certificates** since Milestone 23,
  including the cryptographic operations: sign, verify, encrypt, decrypt,
  wrapKey and unwrapKey for RSA, and sign/verify for EC, which cannot encrypt.
  No response carries private key material and a test walks every response
  body to prove it. What is refused BY NAME rather than approximated: HSM
  key types (a key made in
  software must not claim an HSM holds its private half), the P-256K curve
  (the standard library has no secp256k1),
  `storage` and `rng`, and any certificate issuer other than
  `Self` — DigiCert and GlobalSign need a network call. (Key rotation
  policies were on this list until 2026-12-03; see "Key Vault rotation
  policies" below; backup was on it until 2026-12-09 for keys and secrets and
  2026-12-13 for certificates; key IMPORT until 2026-12-15, because az parses
  the PEM itself and sends a plain JWK.) Reading an arbitrary PKCS#12 file is
  still not done: files from real tooling commonly use the legacy PKCS#12 KDF
  and RC2-40, and the stdlib has neither. That is the opposite direction from
  WRITING one, where every primitive is present.
- **A certificate's SECRET is a real PKCS#12**, base64-encoded with an empty
  password, which is what `application/x-pkcs12` means and what azurerm's
  policy asks for. `internal/pkcs12` is the encoder, written from the
  primitives the standard library does have; a policy that explicitly asks
  for `application/x-pem-file` still gets PEM, because the policy is the
  client's own document. Verified with openssl 4.1.0 against a PFX served
  live by the Key Vault endpoint: the MAC verifies, `-clcerts` yields the
  certificate, `-nocerts` yields the key, and the two are a pair.

  This item used to say the standard library "has no PKCS#12 encoder", which
  is true of the PACKAGE and was wrong about the consequence — the same
  inference, "no package for it" read as "impossible", that this project
  keeps catching elsewhere. Note that the correction itself then named
  `crypto/pbkdf2`, which arrived in **Go 1.24** while this module's floor was
  `go 1.22` (1.24 since 2026-12-08) and CI has a job pinned to it, so PBKDF2 is hand-written. The
  remaining gap is PKCS#12 IMPORT (see above): reading an arbitrary file
  from real tooling needs RC2-40 and the legacy KDF, which writing one does
  not.
- **The registry's credentials DECIDE now** (Nov 2026), through
  `REGISTRY_AUTH=token`: `registry:2` is given a `rootcertbundle` holding a
  certificate Nimbus issues from its own signing key, and it verifies RS256
  JWTs Nimbus signs at a token realm of its own. `listCredentials` stopped
  being decorative -- an anonymous pull is refused, a wrong password is
  refused, and `docker login` with either of the account's two passwords
  succeeds. The easy route stays closed and the note is kept because the
  reason is a project rule rather than effort: htpasswd auth on registry
  2.8.3 accepts **bcrypt only** (MD5-crypt and SHA-1 lines both answer 401
  "authentication failure", naming no format), and Go's standard library has
  no bcrypt.
  - **The token realm must be plain HTTP on `host.docker.internal`.** Neither
    the Docker daemon nor k3s's containerd trusts the Nimbus CA, and the
    daemon's VM cannot reach a host process at `localhost` or at the bridge
    gateway -- only at that name. So Azure gets a second, plain-HTTP listener
    (`--azure-http-port`, 4705), which mirrors the extra TLS listener AWS
    already runs for its OIDC issuer.
  - `admin_enabled = false` is **not** refused: such a registry issues a token
    to any caller, so the default configuration stays usable -- the same rule
    as "an unmapped caller is unrestricted" under `--enforce-iam`. Refusing
    would be more faithful and would make most real configurations unable to
    push.
  - With no signing key the registry runs **open**, exactly as before, so
    nothing that worked stops working.
- **Azure role assignments ARE enforced** since Milestone 14, behind
  `--enforce-iam`, including scope inheritance from a subscription or
  resource group — and since Milestone 17 that includes `dataActions` on
  **Key Vault's data plane**, so a "Key Vault Secrets User" assignment
  decides and a Contributor can delete a vault without reading a secret
  out of it. Storage's data plane followed on 2026-12-19, for a
  bearer token. **It was not open before that** — since Milestone 22 a
  SAS is verified (signature, expiry, `sp`, `sr`, `sip`, `spr`) and a
  container's `PublicAccess` decides what an anonymous request may do, both
  unconditionally rather than behind the flag, because neither needs a
  principal. Saying only the RBAC half is what made this read as "storage's
  data plane cannot be enforced", which is the over-generalisation
  Milestone 22 corrected in CLAUDE.md.
- **Cluster contents come from the Kubernetes WATCH API**, not from
  polling, and the reason was measured rather than reasoned. Against k3s
  v1.34.12, creating one deployment: the watch reported four events
  (`ADDED Pending`, `MODIFIED PodScheduled`, `MODIFIED Initialized`,
  `MODIFIED Running`) where a three-second poll observed **two** states.
  The scheduling sequence never reached the store at all, so the feed
  said "a pod appeared, then it was running" -- the interesting part
  dropped, in a project whose purpose is showing what a cloud does. A pod
  living less than one interval was never seen. Measured through Nimbus
  itself afterwards: three published events for one pod, a delete
  reflected in under two seconds, and a pod that lived about two seconds
  captured. The sequence is LIST then WATCH from the list's
  `resourceVersion` (a watch with no version starts from *now*, so
  anything already there would never be reported); a 410 Gone, a dropped
  connection or an unreadable line all re-LIST, which is also the only
  thing that can notice a deletion missed while nothing was listening.
  Only the SET of clusters is still scanned on a timer, never their
  contents.
- **Certificates expire yearly now** (397 days, forced by Apple's limit).
  `EnsureCerts` reissues the leaf automatically within 30 days of expiry and
  keeps the trusted CA, so no re-trust is needed — but this has only been
  tested by deleting the leaf, never by actually waiting a year.
- **All three blob types work.** A **page blob** is created empty at a
  declared, 512-aligned length and written in place by range (`comp=page`,
  `update` and `clear`), with `comp=pagelist` reporting the written spans;
  an **append blob** takes `comp=appendblock`, reports the offset each
  block landed at, and honours both conditional headers
  (`x-ms-blob-condition-appendpos` and `-maxsize`) with the 412s real
  Azure sends. Proven with the real `az` CLI: a 1 MiB page blob uploaded,
  downloaded byte for byte and its page list read through an
  `az`-generated SAS, and an append through a SAS carrying only the ADD
  permission -- which a page write with that same SAS is refused, because
  `a` means "may extend, may not overwrite" rather than a weaker `w`.
  The written ranges are TRACKED rather than derived from the bytes: a
  page of real zeros is written and a sparse page is not, and the two are
  byte-identical. Snapshots, and with them the `prevsnapshot` page diff,
  were built on 2026-12-03 (see the entry below). Not modelled: page-blob
  tiers. The sequence number decides in the `x-ms-if-sequence-number-*`
  conditions since 2026-12-15.
- **A SAS is enforced in full** since Milestone 22 — signature, window,
  permissions, scope, `sip` and `spr` — and unconditionally, not behind
  `--enforce-iam`. The **blob, queue, table and file** services each have a
  measured service-SAS layout and are enforced, the file service since
  2026-12-19, when it was first served. On blobs `sr=b` is one blob, `sr=c`
  one container, `sr=d` one directory and `sr=bv` one version; `sr=bs`, one
  snapshot, is refused by name. A service version older than `2015-04-05` is refused by name.
  An **account** SAS covers every service, its layout being
  service-independent.
- The **visualizer re-renders on `requestAnimationFrame`**, which browsers
  pause in a hidden tab — and coming forward with a render outstanding now
  draws immediately, through a `visibilitychange` listener. Browsers do
  fire a pending animation-frame callback when a tab returns, so the
  queued render probably always arrived; the listener removes the
  dependence on a behaviour that is a convention rather than a guarantee.

  Deliberately NOT a timer fallback: drawing into a tab nobody is looking
  at is work for nothing, and a layout cannot be stale to a reader who
  cannot see it.

  Verified in a real browser rather than by a unit test, because
  `render.js` is not importable under `node --test` — it reaches
  `location` through a transitive import — and a test asserting the
  listener appears in the SOURCE is the weak kind this file warns about.
  Measured by stubbing `requestAnimationFrame` to swallow callbacks,
  emptying the SVG, scheduling a render (nothing drew, one frame
  swallowed) and then firing `visibilitychange` (redrawn).

- **A Key Vault SDK for Python harness: `test/keyvault-sdk`.** Drives the
  data plane with `azure-keyvault-secrets` 4.12.0 and an `azure-identity`
  1.27.1 `ClientSecretCredential`, unmodified, under `--enforce-iam`: the
  challenge sequence read from Nimbus's own request log, set/get, versions,
  list, per-version property updates, `404 SecretNotFound` as `az` reports
  it, soft delete with recover and purge, a wrong client secret accepted
  (as `az` accepts it -- Nimbus checks no secrets), and an unassigned
  principal refused with `403 Forbidden`. In CI as `keyvault-sdk`, twice
  per run (first green run: 47124799122). **The Intake entry it replaces said "runtime behaviour is not
  in doubt", and that was wrong**: the first run found that the challenge
  named `https://vault.azure.net`, which this SDK refuses for a Nimbus
  vault host, so an unmodified `SecretClient` could not use a Nimbus vault
  at all. Fixed in the same change (see CLAUDE.md). Leaves out: keys and
  certificates through `KeyClient`/`CertificateClient` (proven through
  azurerm and `az` only) apart from key rotation, which it now covers; key
  import (served since 2026-12-15, not driven by this harness), and everything else under the Key Vault entries here.

- **Key Vault rotation policies (2026-12-03).** `PUT`/`GET
  /keys/{name}/rotationpolicy` stores a policy and echoes it exactly:
  `lifetimeActions` (each one trigger, `timeAfterCreate` or
  `timeBeforeExpiry`, and an action, `Rotate` or `Notify`) and
  `attributes.expiryTime`, all ISO 8601 durations, with `id` and
  `created`/`updated` filled by the server. `POST /keys/{name}/rotate` makes
  a new current version (same type, size, operations and tags; `exp` from
  `expiryTime`) and keeps the old ones. A one-second sweep fires `Rotate`
  once per version when its trigger is reached; `timeBeforeExpiry` is
  measured from the current version's own `exp`, so a version without one
  never fires. Persisted with `--persist`. Rotate and the policy have their
  own data actions (`keys/rotate/action`, `keyrotationpolicies/read|write`).
  Proven with azurerm 4.81.0 (apply, plan clean, `--persist` restart, plan
  clean, block removed and plan clean, destroy), `az keyvault key
  rotation-policy show/update` and `az keyvault key rotate`, and the SDK
  harness's ROTATION check. Leaves out: **Notify** is stored and never
  fires (no Event Grid delivery); **secrets and certificates** do not
  rotate by policy, and rotating a certificate's key is refused; Azure's
  numeric minimums (a 7-day floor, expiry at least 28 days) are not
  enforced; a key with no policy answers 404 where real Azure may report
  a default Notify policy -- not measured, and azurerm tolerates the 404.
  Closed since: certificates renew by policy (2026-12-15), Notify fires
  through Event Grid (2026-12-18) and the minimums are enforced
  (2026-12-19). Secrets still do not rotate.

- **A container app's main container runs its `command` and `args`
  (2026-12-05).** `provisionContainerApp` built the main service without
  them. Only sidecars read theirs (`containerAppSidecars`), so the image's
  own command ran whatever the template said, and the plan after the
  apply was clean, so nothing said so. Measured with azurerm 4.x on
  `nginx:alpine`, with four apps meant to write their own page before
  starting nginx (`command` only, `args` only, both, neither): every
  container's `docker inspect` Cmd was `["nginx","-g","daemon off;"]`,
  and every one served nginx's default page.

  They are now read from the first container (`containerAppCommand`) into
  `run.Service.Command` and `Args`, as Cloud Run's `containerCommand`
  does. The engine runs them as `docker run IMAGE command... args...`.
  With neither, nothing is appended and the image's own command runs.
  Sidecars are untouched.

  After, the same apply:
  - each of the three served its own page (`from-command`, `from-args`,
    `from-both`), and the one without a command served nginx's default;
  - the plan was clean;
  - the prompt's own `command = ["sleep", "3600"]` ran `["sleep","3600"]`,
    answered nothing, and the app stayed `Creating`.

  **A stated divergence.** Both fields replace the image's CMD and keep
  its ENTRYPOINT, which is the engine's shape, shared with Cloud Run. Real
  Container Apps follow Kubernetes, where `command` replaces the
  entrypoint. The two agree for `args` alone, and for an image whose
  entrypoint ends in `exec "$@"`, as nginx:alpine's does. An image whose
  entrypoint ignores its arguments would differ.

  The divergence is CLOSED since 2026-12-11: the engine now passes
  `command[0]` as `--entrypoint` for container apps, Cloud Run and both
  clouds' sidecars -- see the entry below.
- **A container app, Cloud Run service or Cloud Function still STARTING
  at shutdown leaves nothing behind (2026-12-05).** The `run` engine
  registers a service only once it answers. Azure's and GCP's `Shutdown`
  stopped these three by looping over the registered ones, so a start in
  flight when the signal came was in nobody's list. Measured before, each
  held in its readiness probe and sent SIGTERM, without `--persist`:
  - an `azurerm_container_app` whose ingress targets a port nginx does
    not listen on left `nimbus-aca-slow-...` Up after Nimbus exited;
  - a `google_cloud_run_v2_service` running `sleep 3600` left
    `nimbus-run-slow-...` Up;
  - `gcloud functions deploy --gen2` of a function whose module sleeps at
    import left `nimbus-gcf-slowfn-...` Up, and its built image too.

  Each now goes through `run.Engine.Shutdown`, the path Azure's function
  apps already took. It closes the engine, so no new start begins. It
  waits for starts in flight within the 2-minute shutdown budget, and a
  start stuck in its readiness probe gives up at its next probe. A start
  that finishes after shutdown began removes its own containers, and a
  built image. One engine change covers all three; each cloud needed its
  own one-line wiring. It still runs after the `--persist` return, so a
  persisted server keeps them.

  After, with the same clients: all three left no container, and the
  function left no image. A `--persist` restart kept a running Cloud Run
  service; it answered 200 after the restart and the plan was clean.

  Leaves out: a start that outlasts the 2-minute budget can still leak.
  That is a slow pull or build, which is not interruptible here; the
  same is true of instances and function apps. Containers left by older
  Nimbus runs are not looked for. How a service is started is unchanged.
- **A limited service principal can `az login` under `--enforce-iam`
  (2026-12-05).** `GET /subscriptions` was judged as
  `Microsoft.Resources/subscriptions/read` at scope `/`, so only a
  root-scope assignment satisfied it. Measured with az 2.90.0: a principal
  holding Reader at its subscription got `AuthorizationFailed ... over
  scope '/'` and exit 1, with `--allow-no-subscriptions` too, because a
  403 is an error and not an empty list. The AKS in-cluster proof had
  worked around it with Reader at `/`, which grants every subscription.
  With enforcement off, the same principal logged in.

  The listing is no longer refused. It answers with each subscription the
  caller holds an assignment AT, ABOVE (`/`) or BELOW (a resource group, a
  resource); which role it is does not matter. An unrestricted caller, or
  a server without enforcement, sees every subscription. A caller with no
  assignment gets an empty list. **The "below" rule is Nimbus's choice**:
  real ARM lists "the subscriptions a caller can see", and that case has
  not been measured against it.

  After, measured with az 2.90.0:
  - a subscription Reader: `az login` exit 0, the subscription listed,
    `az group list` answered;
  - a Reader of one resource group: `az login` exit 0, the subscription
    listed, `az group show -n team` answered, and `az group list` still
    refused at the subscription, as its role says;
  - no role anywhere: `az login` exit 1 with `No subscriptions found`, and
    `--allow-no-subscriptions` logs in at tenant level (exit 0).

  Both of this entry's "leaves out" items are closed, by the two entries
  below.
- **Reading ONE subscription follows the same rule as listing them
  (2026-12-10).** The exemption above named only the LISTING -- `t.Kind`
  is "subscriptions" for the collection and "subscription" for one -- so
  a single read stayed judged by `Microsoft.Resources/subscriptions/read`
  at the subscription's own scope, and a principal whose only assignment
  is BELOW the subscription was refused the very subscription the listing
  had just shown it. Measured with az 2.90.0, authenticated, for a
  service principal holding Reader at one resource group: `az rest GET
  /subscriptions` listed `00000000-...` and `az rest GET
  /subscriptions/00000000-...` answered `ERROR: Forbidden
  (AuthorizationFailed) ... 'Microsoft.Resources/subscriptions/read' over
  scope '/subscriptions/00000000-...'`, with the resource group itself
  answering 200 as the control.

  What settles the direction is not consistency for its own sake: the
  LISTING already returns the whole subscription object -- id,
  displayName, state, tenantId, subscriptionPolicies and
  authorizationSource, read off that same run -- so it discloses every
  byte the single read would. Refusing the read protects nothing; it only
  makes two calls disagree about one subscription.

  One function decides both now. It stays a READ rule, so a write still
  goes through the action and a DELETE is refused; a caller with no
  assignment anywhere is not visible to it, so an empty listing and a
  refused read agree; and an assignment in another subscription reads
  neither. Proven live: the group-only principal lists AND reads the
  subscription through `az rest` while a delete of it is still Forbidden,
  and a principal with no assignment gets an empty listing and 403.
- **A management group holds subscriptions, and an assignment there
  reaches them (2026-12-10).** Management groups have existed since
  Milestone 25, and nothing recorded their MEMBERSHIP -- so the scope
  above a subscription governed only the group object itself. Measured
  with az 2.90.0: `az account management-group subscription add` sends
  `PUT /providers/Microsoft.Management/managementGroups/{g}/subscriptions
  /{sub}?api-version=2021-04-01` (and `remove` the same path with
  DELETE), which answered 404; the group's read carried displayName,
  provisioningState and tenantId with no `children` and no `details`; and
  a principal holding Reader AT the group saw `subscriptions listed: []`,
  403 on the subscription, 403 on a resource group inside it, and 200 on
  the group itself.

  Membership is recorded on the group in a top-level
  `nimbusSubscriptions` field, for the reason `nimbusContainer` and
  `nimbusSSHPort` are top-level. A subscription has exactly ONE parent,
  so joining a group leaves whichever group held it before -- otherwise
  it would be reachable from two groups and an assignment at either would
  govern it. `children` appears only on `$expand=children`, which is what
  real ARM gates it on.

  **Groups stay FLAT**, which is the existing stated choice unchanged:
  one level, each holding subscriptions. A nesting nothing consults would
  be a claim the emulator cannot honour.

  The reach is the same scope-inheritance shape a subscription has over
  its resource groups: an assignment at a group stands at each member
  subscription and so at everything under one, for the visibility rule
  and the permission check alike, read from the store per request.

  Routing the new path opened a gap the same change closes: an action
  Nimbus cannot name is REFUSED rather than allowed, so until the mapping
  existed the membership call answered 403 "Nimbus cannot yet work out
  which permission ... needs" to everybody, Owners included. The three
  action strings are verbatim from Microsoft's RBAC reference
  (`role-based-access-control/permissions/management-and-governance`,
  Microsoft.Management table, read 2026-12-10):
  `.../subscriptions/read` "Lists subscription under the given management
  group", `.../write` "Associates existing subscription with the
  management group", `.../delete` "De-associates subscription from the
  management group". **The SCOPE is a stated divergence**: neither page
  gives a scope for these strings alone, and the management-groups guide
  says a MOVE needs permission "at each of the following layers", putting
  `.../subscriptions/write` at the child subscription with
  `.../managementgroups/write` at BOTH the target and current parent
  group -- three scopes for one call, where `armAction` returns one. So
  Nimbus checks the subscription, the layer that page assigns to this
  exact string, and not the two group layers, which errs toward allowing.

  Proven live through az: add, remove and `show --expand` all work; a
  management-group Reader lists the subscription, reads it, reads a
  resource group inside it, is refused a write and is refused the
  membership delete by name; and once the membership is removed the
  listing is empty and the subscription read is 403 while the group still
  answers 200.

  Leaves out: nesting, as above. Real Azure also evaluates a move at the
  two group layers, which Nimbus does not.
- **A `.default` scope's audience is the resource it names (2026-12-05).**
  The token endpoint trimmed `.default` and kept the slash before it, so
  EVERY `.default` audience gained one. Measured against the
  `/{tenant}/oauth2/v2.0/token` endpoint as MSAL calls it:
  `6dae42f8-.../.default` gave `6dae42f8-.../`, where a real Entra v2
  token carries the bare app id; az's
  `https://management.core.windows.net//.default` gave a double slash;
  and `https://vault.azure.net/.default` gave `https://vault.azure.net/`.
  The v1 `resource=` form already gave the bare value.

  The audience is now the scope with `/.default` removed. A scope that is
  not `.default`, the v1 form and a request with neither are unchanged.
  AKS token review, the only reader of `aud`, still accepts the slashed
  spelling, because az caches a token for up to an hour. After, measured
  with `az account get-access-token --resource X`: `6dae42f8-...` gave
  `6dae42f8-...`, `https://management.core.windows.net/` gave
  `https://management.core.windows.net/`, and `https://vault.azure.net`
  gave `https://vault.azure.net`.

  Leaves out: the audience of a URI resource is the resource as the client
  named it. What real Entra puts there for each Microsoft resource has not
  been measured.
- **GCE `setMetadata` changes an instance's metadata in place
  (2026-12-05).** Changing `metadata.ssh-keys` on a
  `google_compute_instance` made google provider 6.50.0 POST
  `.../instances/web/setMetadata`, and Nimbus answered 404 `Nimbus does not
  implement the instance verb "setMetadata" yet`, failing the apply.
  Measured: the provider sends EVERY item, unchanged ones included, plus
  the fingerprint it read. Google's own description (gcloud's generated
  `compute_v1` client) is the rule Nimbus follows. The call "Sets metadata
  for the specified instance to the data included in the request", so the
  items are REPLACED. The fingerprint is "essentially a hash of the
  metadata's contents ... used for optimistic locking", and a stale one
  fails with "412 conditionNotMet". So a missing or stale fingerprint is
  refused with 412 `conditionNotMet`. The new fingerprint is derived from
  the link and the new items, and the answer is a DONE operation. The check
  and the write are one `store.Update`, which saves under `--persist`.
  gcloud sends the fingerprint it read in the URL-SAFE base64 alphabet
  (read `a28+4ER7HE8=`, sent `a28-4ER7HE8=`), so the comparison is on the
  bytes. The SSH login and the instance's metadata server read the store on
  every request, so new keys apply at once with no restart. After, measured
  against `--persist` with provider 6.50.0 and gcloud 592.0.0:
  - the in-place apply reported `Modifications complete`, and the plan
    after it was clean, before and after a restart;
  - `gcloud compute instances add-metadata` and `remove-metadata` worked;
  - a freshly generated key set with `add-metadata --metadata-from-file
    ssh-keys=...` logged in over SSH straight away.

  All four of this entry's "leaves out" items were closed on
  2026-12-10 (see below), and two of them were recorded WRONGLY here: a
  changed `startup-script` was not merely "not re-run until the next
  boot" -- it never ran at all, and the ORIGINAL re-ran in its place --
  and a changed `nimbus-image` did not take effect at any boot rather
  than just not replacing a running container.
- **A relative `--home` works (2026-12-05).** Docker reads a relative `-v`
  source as a NAMED VOLUME, so with `nimbus start --home home3` every
  container Nimbus asked for was refused. Measured with aws-cli 1.40.33 on
  `--clouds azure,aws,gcp`: an EC2 instance read `stopped` and a Lambda
  `Failed`, on `docker run ... -v home3/certs/nimbus-ca.pem:/etc/nimbus/nimbus-ca.pem:ro`
  answered `"home3/certs/nimbus-ca.pem" includes invalid characters for a
  local volume name ... use absolute path`. It was not only the CA: with
  `--clouds aws --persist` (no CA mount) the instance ran and the Lambda
  still failed on `-v home3/data/lambda/...:/var/task:ro`. The server
  itself always started. `nimbus start` now makes the home absolute with
  `filepath.Abs` right after parsing its flags, so every path derived from
  it -- the CA mount, the data directory, Lambda code, the k3s webhook
  files, the registry token certificate -- is absolute. `NIMBUS_HOME`
  feeds the flag's default, so it is covered too. Symlinks are not
  followed, and a clean absolute home is unchanged. After, with the same
  relative `home3`: the EC2 instance ran with its CA mounted from the
  absolute path, a Lambda answered 200, `/api/info` reported an absolute
  `dataDir` under `--persist` and the Lambda there answered 200 too; an
  absolute `--home` still ran an instance. CI run 47587373537 passed 30/30
  (the run before it failed only the new wiring test's temp-directory
  cleanup on Windows, fixed in the test). Leaves out: `--home` on
  `nimbus cert`, `nimbus az register` and `nimbus env`, which were not
  measured. An EC2 instance whose container failed to start read
  `stopped` with no `StateReason`; that was fixed separately on
  2026-12-05.
- **Ports are reserved in every engine, a container app's event stream is
  its own, and a provider lists its types (2026-12-05).** Three report-only
  bugs, each measured first against a scratch server. **Ports:** Lambda,
  k3s and ACR picked a host port with a bare `docker.FreePort`, which asks
  the OS, so a create while another's container was still starting got
  the same port. Measured: four `aws lambda create-function` calls 150 ms
  apart, two failed with `Bind for 127.0.0.1:9102 failed: port is already
  allocated`; two AKS clusters PUT 100 ms apart both got 6443, and two
  registries both answered loginServer `localhost:5001`, the second of each
  failing with `bind: address already in use`. Lambda now copies the `run`
  engine's shape: the port is reserved under the engine's lock (skipping
  starts in flight, registered functions and OS-taken ports), released when
  Start returns, and a refused publish is retried once on the next free
  port. k3s and ACR already registered a cluster or registry with its port
  the moment they chose it, so the fix there is to choose and register in
  one locked step, skipping every registered port: the registration is the
  reservation. Neither retries on another port, because the port is
  already in what the client was told (a GKE create's endpoint, a
  registry's loginServer). After: four Lambdas 150 ms apart got 9100-9103
  and all invoked 200; the two clusters got 6443 and 6444 and both reached
  Succeeded; the two registries got 5001 and 5002. **Event stream:**
  `eventStreamEndpoint` was `/_nimbus/containerapps/{name}/eventstream`, so
  two apps called `web` in two environments shared it. It is now
  `/_nimbus/containerapps/subscriptions/{sub}/resourceGroups/{rg}/containerApps/{name}/eventstream`,
  the shape az 2.90.0's `az containerapp logs show` builds itself after
  cutting the field at `/subscriptions/` (`containerapp/custom.py`,
  `stream_containerapp_logs`) -- the old value had no `/subscriptions/` in
  it at all. **`az resource show` without `--api-version`:** az reads
  `GET /subscriptions/{sub}/providers/{namespace}` and looks the type up in
  `resourceTypes` (case-insensitively, the top-level type for a child),
  taking the first stable version (`resource/custom.py`,
  `resolve_api_version`). Nimbus answered every namespace with an empty
  list, so it failed `Resource type containerApps not found.` for EVERY
  type, `managedEnvironments` and `virtualNetworks` included. Each
  namespace now lists the spec table's types with the version the table
  records; `az resource show` for a container app or an environment answers
  with and without `--api-version 2024-03-01`. Leaves out: nothing serves
  the event stream (it answers 404, as before); types outside the spec
  table (virtual networks, storage accounts, vaults, managed clusters) are
  still not listed, so az still cannot resolve a version for them; type
  names are the table's lower-cased keys, which az compares
  case-insensitively; reservations are memory only, as the `run`
  engine's are. The stream has been served since later the same day, and
  the hooked types listed since then and 2026-12-06 (both below).
- **`az resource show` resolves eight more hooked types (2026-12-06).**
  Measured with az 2.90.0 before: `az resource show --ids` without
  `--api-version` said "Resource type X not found." for user-assigned
  identities, container registries, Event Grid topics, Log Analytics
  workspaces, Traffic Manager profiles, API Management services, role
  assignments and deployments -- the hooked top-level types the 2026-12-05
  entry left out. Each is now listed under its provider with the version
  its own az command sent, captured with `--debug` on its create (or list)
  and show: `2025-05-31-preview`, `2026-03-01-preview` (from `az acr show`
  alone, against a registry that does not exist, since creating one would
  pull `registry:2`), `2021-10-15-preview`, `2025-02-01`,
  `2024-04-01-preview`, `2022-08-01`, `2022-04-01` and `2025-04-01`. az's
  resolver takes the first stable version and, with none, the first
  listed, so a preview-only type resolves. After, same script: each answers
  with its type and name, a role assignment included; the registry now
  resolves and answers `ResourceNotFound`; a vnet and a container app are
  unchanged. A scan of the hooks found no other top-level type outside both
  tables. Leaves out: management groups (Known limits).
- **A plain stop removes a failed Lambda's container (2026-12-06).**
  Measured with aws-cli 1.40.33 before: a function whose image
  (`python:3.11-slim`) exits at once read `Failed`, and its `exited`
  container was still in `docker ps -a` after Nimbus stopped without
  `--persist`, while a clean function's container was removed. `Shutdown`
  walked only the registry, and a start registers a function only once it
  answers. The failed container is kept for `docker logs` until the
  function is deleted (Shipped, 2026-12-05); without `--persist` nothing
  will ever adopt or delete it, so a plain stop now removes it with the
  rest -- Nimbus's own choice. `funcs.Engine.RemoveOwned` sweeps every
  `function`-role container whose resource the store holds as AWS's
  (versions included, since they are stored resources), so a Cloud
  Function's container, which carries the same role, is left alone.
  `--persist` is unchanged: `Shutdown` returns before the sweep, the
  restart adopts the container, and `delete-function` removes it. After,
  same script: a plain stop left no function container; a `--persist` stop
  kept the failed and the clean container, the restart answered
  `get-function-configuration` as before, `f-ok` invoked, and deleting all
  three left none. A function whose `docker run` itself failed never had a
  container, before or after. Both were closed on 2026-12-10: a start still
  in flight when Nimbus stops (the sweep is by label, so the container was
  already removed; the engine now waits for the `docker run` window the
  sweep cannot cover), and starting a failed function again, which was
  measured to be correct already -- the invoke refuses with
  `ResourceConflictException` naming the reason, twice over, and real
  Lambda does not retry a Failed function on invoke either.
- **`az containerapp logs show --follow` streams, and sidecars' logs are
  served (2026-12-06).** Measured with az 2.90.0 before: `--follow --tail
  1` printed one line and exited 0, and requests sent to the app at +3, +5
  and +7 seconds never appeared; `--container side` failed with `Could not
  find container` before any stream request, because a replica's
  `properties.containers` listed only the main container, which az checks
  `--container` against. A followed stream now stays open: after the tail
  it re-reads the container's log every second and sends the lines past
  the count already sent -- a count, so a line repeated word for word is
  new output rather than a duplicate -- and it ends when the client goes,
  when the container can no longer be read, or when Nimbus begins to stop,
  before the HTTP server's shutdown waits for open requests. Polling, the
  one-second interval and the counting rule are Nimbus's choices.
  `statusRecorder` gained `Unwrap`: without it `Flush` was hidden and not
  even the headers left. A replica now lists its main container and its
  own sidecars by their template names, and the stream serves that
  replica's sidecar. After, same script: the three requests appeared live,
  the sidecar's tail and a followed sidecar printed its own `side-N`
  lines, one a second, and the destroy left no container. Leaves out:
  `--type system` (Intake).
- **Two flaky tests no longer flake (2026-12-06).** Both were test bugs;
  neither behaviour changed. `TestAnAppsFQDNSurvivesARestart` failed
  t.TempDir's cleanup with "directory not empty" -- 2 of 30 runs under
  `-race` and 1 of 30 without, measured that day (12 of 30 on 2026-12-05)
  -- and on Windows the same race read `state.json` "being used by another
  process". A probe at the test's return found `state.json` growing after
  it, while the only Nimbus goroutines alive were the container app's
  `provision` -> `failProvision` -> `Store.Update` -> `save`: against the
  Fake an app cannot become ready, so it is marked Failed in the
  background. Azure now counts those goroutines in an unexported
  WaitGroup and a test can call `waitForProvisions`; production never
  waits on it, as with AWS's `waitForEKSStarts`. After: 30/30 and 30/30;
  without the wait, 2/30 fail again. `TestARelativeHomeIsAbsoluteInTheRunningServer`
  failed once on macOS CI (run 47606371480): its log has the server's own
  `port :49181 is busy`. `freePort` closes its probe before the binary
  binds, and other packages' tests running at the same time can take the
  port in that gap; the binary exited at once and the test polled it for
  the full minute. It did not reproduce in 30 local runs, which do not
  run other packages beside it. Holding the AWS port reproduces it
  exactly (60.8 s, connection refused, "is busy"). Each attempt now picks
  its own ports and watches the process: a busy-port exit is retried on
  fresh ports, up to five times, and any other exit fails at once with the
  log. After: 30/30 with and without `-race`, and the held port passes in
  1.2 s. The other tests were audited for the same two races on
  2026-12-11 and none can flake: `freePort`'s only other caller,
  `vmtest.AddForeign`, records a port for a FOREIGN instance that the test
  asserts is never bound, so a stolen port changes nothing; of the 24 test
  files with a short `ClusterTimeout`, the 10 that set `DataDir` without
  waiting on the provisioning goroutines (65 tests, in azure, gcp and aws)
  ran four concurrent copies of 20 runs each under `-race` with 0
  failures and no "directory not empty".
- **A restart fails an AKS cluster interrupted before its container
  existed (2026-12-06).** (Replaced on 2026-12-12: a restart finishes what it interrupted, see
  "Work cut short is finished by the next start".) Recorded on 2026-12-05 as seen once: `Creating`
  for more than nine minutes after a `--persist` restart. Measured with az
  2.90.0 against a `--persist` scratch server: a managed cluster PUT with
  `az rest`, a SIGTERM at a chosen delay, a restart, and `az aks show`
  every 10 s. A SIGTERM the instant the create answered left it `Creating`
  at every read for almost seven minutes, past the 5-minute cluster
  timeout, with no container at any point (2 of 2). SIGTERMs at 0.15,
  0.2, 0.25, 0.3 and 6 s (the last on a three-node cluster, agents
  joining) all came back `Succeeded`, because the container already
  existed or the old process's `docker run` finished it. The cause: with
  `--persist`, `Shutdown` returns before anything else, so a provisioning
  goroutine is abandoned where it stands, and `reattach` revisits only
  clusters `k3s.Reattach` finds a container for. Now `reattach` fails any
  cluster still `Creating` after its adoption loop, with
  `ProvisioningInterrupted` and a message saying to delete and create
  again, in one write -- Bryan's choice over resuming the creation. After,
  same script: `Failed` with that error at the first read; a plain re-PUT
  then reached `Succeeded` in about six seconds; the 0.3 s timing was
  unchanged; no container was left. Leaves out: the first sighting's
  shape, `Creating` with the container Up, did NOT reproduce at any timing
  tried, so its cause is unknown; a cluster interrupted before its agents
  started read `Succeeded` with fewer nodes than asked (measured and fixed
  2026-12-11, see "AKS node counts tell the truth");
  VMs, container apps, function apps and registries are reattached the
  same way and probably share the bug (not measured; Bryan scoped this to
  AKS). They did; see the next entry.
- **A restart settles an interrupted VM, container app, function app or
  registry (2026-12-06).** (Replaced on 2026-12-12: a restart finishes what it interrupted, see
  "Work cut short is finished by the next start".) Measured with az 2.90.0 against a `--persist`
  scratch server, the AKS script per type: `az rest` PUT, a SIGTERM, a
  restart, then `az vm show`, `az containerapp show`, a GET of the site
  and `az acr show` every 10 s. A SIGTERM the instant the PUT answered left
  all four `Creating` for over two minutes: the registry, container app
  and function app with no container, the VM with its container Up the
  whole time. At later SIGTERMs (VM 0.1 s, container app and registry
  0.3 s, function app 1.5 s) the registry recovered as `Succeeded`, the
  AKS shape, while the other three stayed `Creating` with a container Up,
  or restarting for the function app. The cause for those three is wider
  than AKS's: their engines adopted the containers and `reattach`
  discarded the result, so nothing set a state at all. Bryan chose to
  settle from what the restart finds, for a resource still `Creating`:
  a running container is `Succeeded`; a stopped or restarting one is
  `Failed`; none is `Failed` with `ProvisioningInterrupted` and a message
  saying to delete and create again. A restarting container counts as not
  running, and Docker reports one with `Running` true and Status
  `restarting` (measured), so the engines' `Found` carries Docker's
  `Status` now. After, same script: the registry, container app and
  function app at 0 s read `Failed` with that error at the first read;
  the VM at 0 s and 0.1 s, the container app at 0.3 s and the registry at
  0.3 s read `Succeeded`; the function app at 1.5 s, restarting, read
  `Failed`. A plain web app, which shares the function app's type and
  needs no container, is left alone. Leaves out: offline, the images were
  stand-ins (`nginx:alpine` tagged as `alpine:3.20` and `registry:2`,
  `python:3.11-slim` as the Functions host), so the function app's
  restart loop came from a stand-in that is not a Functions host, though
  the stuck state came from `reattach`; a VM with no container was not
  caught live (the old process's `docker run` finished it both times) and
  is covered by the unit test; AKS node pools also have a Provision hook,
  examined on 2026-12-11 (see "AKS node counts tell the truth").
- **A hooked type answers with its registered casing (2026-12-06).**
  Recorded on 2026-12-06 as seen once: a Traffic Manager profile's `type`
  came back `Microsoft.Network/trafficmanagerprofiles`. Measured with az
  2.90.0 before: `az network traffic-manager profile create`, `az
  resource show --ids` and `az resource list` all read the lower-case
  type, and an endpoint read `.../trafficmanagerprofiles/externalEndpoints`
  (every exit 0). The cause was not the hook: `parseTarget` builds a type
  from the request path, so it carries the client's casing, and az's
  `azure-mgmt-trafficmanager` 1.0.0 sends `trafficmanagerprofiles`, as the
  spec's own path spells it. Real ARM corrects it: Microsoft's
  trafficmanager 2022-04-01 examples (azure-rest-api-specs at `8e8e976d`:
  Profile-GET-WithEndpoints, Profile-PUT-NoEndpoints,
  Profile-GET-ByResourceGroup) answer `Microsoft.Network/trafficManagerProfiles`
  and `.../trafficManagerProfiles/externalEndpoints`. Now the top-level
  part of a hooked type -- namespace and first type segment -- takes the
  casing its hook was registered under, and the rest stays as sent
  (Bryan's option B). A survey of every hooked type against the paths
  az's SDKs send found Traffic Manager the only one that differs
  (management groups already had a fixed type), so only it changes. After,
  same script: `Microsoft.Network/trafficManagerProfiles` and
  `.../trafficManagerProfiles/externalEndpoints` in all three commands.
  Leaves out: the `id` kept the path's lower-case segment (fixed in the
  next entry); a type with no hook is answered as sent; a resource stored
  before the fix keeps its old type until it is written again.
- **A new resource's id takes its hooked type's casing (2026-12-06).** The
  residual gap the type fix left: a profile az creates through
  `trafficmanagerprofiles` kept that segment in its id, where Microsoft's
  trafficmanager 2022-04-01 examples (re-read at `8e8e976d`) answer
  `trafficManagerProfiles` in all 8 ids. Measured first: the store keys
  every id lower-cased (`core/store.go` `key()`), so `Get`, `Delete`, the
  cascade and the visualizer's parent links never depended on the casing,
  and only the returned id string differed; azurerm 4.x already addresses
  `trafficManagerProfiles`, so a Terraform apply's ids were camel-case and
  its plan clean (exit 0). Now, at CREATE only, the id's own
  `providers/{namespace}/{type}` pair -- and the ParentID's -- take the
  hook's casing (Bryan's option A: an id is stable once created). After,
  with az 2.90.0: a new profile and endpoint answer `trafficManagerProfiles`;
  `az resource show --ids` finds the profile by the returned id and by the
  lower-case spelling; `az resource delete --ids` removes it and its
  endpoint; a profile created on the old binary still reads its
  lower-case id after a `--persist` restart onto the new one. Terraform: a
  plan of the old binary's state on the new binary and a fresh apply's
  plan both reported no changes (exit 0). Leaves out: an id created before
  the fix keeps its casing for good (delete and create again changes it);
  an extension resource's SCOPE is another resource's id and is left as
  sent; the child segment of an id (azurerm's `ExternalEndpoints`, az's
  `externalEndpoints`) is as sent; types with no hook.
- **`az containerapp logs show` reads a running app's console, and `az
  resource show` resolves four more types (2026-12-05).** Measured with az
  2.90.0 before: `logs show` stopped at `Could not find a replica for this
  app` (exit 3) because the replica list was empty, `--type system` failed
  with `KeyError: 'properties'` on getAuthToken's `{}`, and `az resource
  show --ids` without `--api-version` said "Resource type X not found." for
  virtual networks (and so their subnets), storage accounts, vaults and
  managed clusters. Now a container app's revision and its replicas are
  views on the running app: one replica per running copy of its container
  group, with derived names (`{revision}-{suffix}`) that stay the same
  between az's list and its reads by name; none for an app the engine is
  not running, which makes az's own "Could not find a replica" true.
  `getAuthToken` answers a token, an HMAC of the app id under a key made
  when the process starts, and the log stream at `eventStreamEndpoint`
  takes it as a bearer (401 without it) and answers the replica's main
  container's output, the last `tailLines` lines, as one JSON object per
  line (`{"Log": ...}`, Nimbus's shape, since az `json.loads` each line and
  Microsoft documents none) or as text. The four types are listed under
  their providers with the api-version az sends for each, from `--debug`.
  **Found by the az run, not by reading the source:** az reads the replica
  it picked twice more, by name and with a trailing slash, to check it
  exists and to match the container name; that answered 404 until it was
  served. After: `logs show`, `--format text` and `--follow` exit 0 with
  the nginx container's own lines; `--type system` exits 1 on the 501;
  `az resource show` answers for all four types, a subnet and a container
  app; the destroy leaves no container. Leaves out: `--follow` is a tail,
  not a stream, and sidecars' logs (both closed 2026-12-06, in the
  `--follow` entry); system events (501, Intake); the other hooked
  types outside the spec table (closed 2026-12-05 and 2026-12-06).
- **A failed start leaves nothing that lies about it (2026-12-05).** Two
  measured bugs and one found while measuring them, with aws-cli 1.40.33
  against a scratch server. **Lambda:** a function whose image
  (`python:3.11-slim`) exits at once read `Failed` ("the function
  container did not answer within 2m0s") and its `exited` container
  survived `aws lambda delete-function`, because the delete stopped only
  what the engine had registered and a start registers a function only
  once it answers. `funcs.Engine.RemoveFor` removes every container
  labelled with the function's (or a version's) resource id and the
  function role, and the delete, a qualifier delete and the version sweep
  all call it. The failed container is kept until then on purpose,
  because the failure message says to read `docker logs` on it. **EC2:**
  an instance whose `docker run` failed (an image with no shell) or whose
  image could not be pulled answered `describe-instances` with `stopped
  None None`, the docker error only in the server log. It now carries
  `stateReason` `Server.InternalError`, EC2's code for a launch that
  failed on the service side (botocore's StateReason documentation), with
  Nimbus's message naming the docker error, written in one update with
  the state. Real EC2 then reports the instance `terminated`; Nimbus keeps
  it `stopped`, a stated divergence chosen to change only the reason. A
  clean instance has no `stateReason`, as before. **Found while
  measuring:** the failed `docker run` left its container `created`, and
  it survived `terminate-instances` and a Nimbus stop. `vm.Engine.Start`
  now removes the container its failed run created, which applies to GCE
  and Azure VMs as well, since they share the engine. After: the same
  script left no Nimbus container at any point, and the clean Lambda and
  instance were unchanged. Leaves out: a failed Lambda's container when
  Nimbus stops without a delete (Intake). Starting a failed instance
  again was closed on 2026-12-10, and the unmeasured guess recorded here
  understated it: a start did not merely do nothing, it left `pending` --
  measured at 110 minutes -- and a stop left `stopping` the same way.
- **A container app reports `environmentId` as well as
  `managedEnvironmentId` (2026-12-05).** `az containerapp logs show` failed
  with `KeyError: 'name'` for every app, internal ingress included:
  `_ping_containerapp_if_need` (az 2.90.0 `containerapp/_validators.py`)
  parses `properties.environmentId`, and Nimbus returned only
  `managedEnvironmentId`, the name azurerm sends and the 2025-07-01 spec
  marks "Deprecated". It means to skip internal apps, but its `safe_get`
  returns its default for any falsy value, so `external: false` never
  matches the `is False` check. Now each field is filled from the other
  when a client sent only one (`az containerapp create` sends only
  `environmentId`), and a field the client sent is kept as sent. Returning
  both is Nimbus's choice: Microsoft's example responses were not checked.
  Measured after: both apps report both fields, `logs show` reads the
  environment and gets as far as the replica list, `terraform plan
  -detailed-exitcode` after the apply exits 0, and the destroy leaves no
  container. Leaves out: everything `logs show` needs after that (Intake).
- **A certificate's key says `"managed": true` (2026-12-05).** Every key
  bundle used to say `"managed": false`, so a certificate's key looked like a
  plain one: measured with az 2.90.0, `az keyvault key show -n cert1 --query
  managed` answered `false` for a certificate's key, and `key list` and
  `key list-versions` said the same. The SDKs' own models give the rule
  ("If this is a key backing a certificate, then managed will be true"). Now
  a key VERSION is managed exactly when a certificate version of the same
  name, live or in the recycle bin, was signed with it
  (`CertVersion.KeyVersion`); every other version, a plain key's included,
  is `false`. It is derived, not stored, so a store written before the fix
  reads correctly after a restart with no migration. The rule is per
  version, so a version no certificate names reads `false` while the
  certificate's own version stays `true`. The standalone `key create` that
  used to arrange that is REFUSED since 2026-12-09 (see the entry below), so
  such a version now comes only from the store. Visible in az:
  `az keyvault key list` hides managed keys unless `--include-managed` is
  passed (azure-cli 2.90.0 `keyvault/custom.py` `list_keys`), so a
  certificate's key no longer appears in a plain listing, as in Azure.
  Imported and rotated certificate keys do not arise: a key imported over
  a certificate's name is refused (import itself was refused by name until
  2026-12-15), a certificate's key cannot be rotated on its own, and a
  rotated plain key stays `false`. A RESTORED one does arise since
  key backup was built on 2026-12-09, and it keeps whatever `managed` its
  versions carried, because the blob is the persistence form.
- **A certificate's secret says `"managed": true` (2026-12-05).** No secret
  response carried a `managed` field: measured with az 2.90.0, `az keyvault
  secret show -n cert1 --query managed` printed nothing, and `secret list`
  showed a certificate's secret beside a plain one, where az hides a
  managed secret unless `--include-managed` is passed (`keyvault/custom.py`).
  The SDK models give the rule ("If this is a secret backing a certificate,
  then managed will be true"). Now a secret VERSION is managed exactly when
  a certificate of the same name, live or in the recycle bin, names it as
  its secret (`CertVersion.SecretVersion`), and every other version,
  including all of a plain secret's, says `false`. One builder makes the
  bundle, both lists and the deleted reads, so they agree; measured after
  the fix, `secret list` shows only `plain1`, `--include-managed` adds
  `cert1: True`, and `show-deleted`/`list-deleted` say `true` for the
  deleted certificate's secret. Derived, not stored, so a store written
  before the fix reads the same after a restart with no migration. Per
  version: a version no certificate names reads `false` while the
  certificate's own stays `true`. The standalone `secret set` that used to
  arrange that is REFUSED since 2026-12-09, because it did not merely add a
  version -- it SHADOWED the certificate, and the unversioned read then
  answered the plain value where the PKCS#12 bundle had been (see the entry
  below). A bundle also carries the certificate's `kid` now.
- **Three Key Vault correctness fixes (2026-12-09).** All three were
  reported by earlier jobs and left unfixed as out of scope, and two of the
  three premises did not survive measurement. **A key created with no
  `key_ops` now gets its type's capabilities** -- RSA all six, EC sign and
  verify. `az keyvault key create` without `--ops` sends no `key_ops` and
  Nimbus stored none, and azure-keyvault-keys computes
  `frozenset(key.key_ops or [])` (`crypto/_providers/local_provider.py`,
  read 2026-12-09), so an ABSENT list is an empty set that permits nothing.
  Measured with az 2.90.0 and a control: `sign` succeeded, because it needs
  the private half and goes to the server, while `verify` failed in the
  client with `AzureError: This key does not allow the
  "KeyOperation.verify" operation`; the same key created `--ops sign verify`
  verified. So the symptom hides in the locally-performed operations and
  sign looks healthy -- an earlier handoff recorded it as "refuses
  sign/verify", and only half was true. **No Microsoft page states a
  default**, checked 2026-12-09, so WHICH operations is Nimbus's choice and
  the code says so; the set is what the key type can perform, shared with
  `crypto.go` so advertised and performable cannot drift, with a test that
  drives every advertised operation against the real endpoints. An explicit
  `key_ops` is never widened and an explicitly EMPTY one is honoured, since
  absent and `[]` are different statements. **A certificate now holds its
  name** against a standalone key or secret, 409 `Conflict`. The harm was
  worse than a collision: `az keyvault secret set -n cert1` answered 200 and
  `secret show -n cert1` then returned the plain value with a null
  contentType, where the PKCS#12 bundle had been -- and that unversioned
  read is how a client loads a certificate's private key. Bounded, which is
  what kept the guard narrow: the certificate, its `kid` and `sid`, and
  `certificate download` were all intact. **Both the refusal and the status
  are Nimbus's choices** and the code says so: the docs state only that an
  object-name "must be unique within a key vault", unqualified by type, and
  `common-error-codes` lists ten codes with NO HTTP statuses and nothing
  about managed objects; 409 `Conflict` matches what both create paths
  already answer for a soft-deleted name. **And a secret bundle carries the
  certificate's `kid`**, which is fully sourced rather than chosen: the SDK
  declares it on `SecretBundle` and `DeletedSecretBundle` and NOT on
  `SecretItem` or `DeletedSecretItem`, meaning "the corresponding key
  backing the KV certificate" -- so it names the certificate's KEY and
  belongs on bundles only, decided per version like `managed`. Left out
  at the time and CLOSED on 2026-12-11: `key_ops` was not enforced
  server-side, so Nimbus signed with a verify-only key (measured with az
  2.90.0). One guard in `cryptoOp` now refuses any of the six operations
  outside a key's `key_ops` with 403 `Forbidden` (Nimbus's choice: no
  Microsoft page states the refusal, and the same function already
  answers a disabled key that way), naming the operation and the
  `key_ops` held. An empty or absent `key_ops` permits nothing.
- **User delegation SAS and stored access policies (2026-12-03).** Set
  Container ACL now stores both halves it carries, as Azure replaces them:
  up to five stored access policies and the `x-ms-blob-public-access` level,
  absent meaning private (it used to answer 200 and keep neither, so
  azurerm's data-plane public-access change did nothing). Both persist. A
  service SAS naming `si` takes `sp`, `st` and `se` from the policy, read on
  every request, so expiring, narrowing or deleting it revokes tokens
  already issued. `POST ?restype=service&comp=userdelegationkey` issues a
  key to the bearer token's `oid`/`tid` within the documented seven-day
  window; its value is DERIVED from the key fields and a per-account secret
  that persists and is separate from the account keys, so a token claiming
  another principal or a longer window cannot verify. A user delegation SAS
  is checked in the 28-field layout of sv 2026-04-06+, against the key's
  window and its own, and under `--enforce-iam` against the `skoid`
  principal's RBAC. Since 2026-12-08 `srh` and `srq` DECIDE: the query
  parameter carries the signed NAMES and the signature covers `name:value`
  lines read off the request, so the string grows past 28 fields -- the
  header slot being its lines then a blank line and the query slot a blank
  line then its lines, which is the SDK's own asymmetry. A signed header
  the request lacks is refused by name, and the value is taken verbatim,
  unlike GOOG4's. The RBAC check: mint needs
  `generateUserDelegationKey/action`, use needs the blob DataAction at the
  container. The Storage Blob roles are the
  published definitions, and Storage Blob Delegator is added. Proven with
  four real-client tokens per form as fixtures, the storage SDK harness's
  SAS check (clean, and after a `--persist` restart with tokens minted
  before it), `az storage container policy create/list` plus
  `generate-sas --policy-name`, and an azurerm container whose
  `container_access_type` changes. Leaves out: the error CODES for a field
  in both SAS and policy, a missing policy and a refused mint are not
  documented, so they are Nimbus's choices; a policy change applies at once
  where Azure allows up to 30 s; **`az storage blob generate-sas --as-user`
  mints the key (200) and then fails inside az** -- the storage SDK reads
  the account name from the host only when it contains `.blob.core.`, which
  Nimbus's suffix does not, so with a login credential it is None. The same
  flow through az's own library, naming the account, works.

- **Blob snapshots, and a narrow Copy Blob to restore them (2026-12-03).**
  `PUT ?comp=snapshot` answers 201 with `x-ms-snapshot` in UTC with seven
  fractional digits; the snapshot is a FULL, read-only copy of the bytes,
  properties and metadata (request metadata REPLACES the base's), unique
  per blob, and carries no lease. `?snapshot=` reads it (Get Blob, HEAD,
  page and block lists) and deletes it; every write to one is 400.
  `include=snapshots` lists them oldest to newest, before their base.
  Deleting a blob that has snapshots is 409 `SnapshotsPresent` unless
  `x-ms-delete-snapshots` says `include` (both) or `only` (the snapshots,
  keeping the base); the header on a snapshot delete is 400. A
  `prevsnapshot` page list answers `<PageRange>` for pages changed since
  and `<ClearRange>` for pages cleared since, comparing bytes. Snapshots
  persist with `--persist`. **Copy Blob** (a PUT with `x-ms-copy-source`)
  copies a blob or snapshot from the SAME account and finishes at once: 202,
  `x-ms-copy-status: success`, `x-ms-copy-id`, the copy properties on Get
  Blob, persisted. Restoring a snapshot is a copy from its URL over the base.
  A missing source is 404 `CannotVerifyCopySource` and leaves the
  destination untouched; another account is 400
  `CopyAcrossAccountsNotSupported`; a SAS caller must be able to read the
  source by its own URL (a source SAS or a public container), or 403
  `CannotVerifyCopySource`. Before this, three snapshot calls were silently
  wrong (a snapshot read and a snapshot delete hit the BASE, and
  `--delete-snapshots only` deleted the base), and any PUT with
  `x-ms-copy-source` replaced its destination with ZERO bytes and answered
  201. Proven with az 2.90.0 (core, no extension) and a new SNAPSHOTS check
  in the storage SDK harness, clean and after a `--persist` restart; the
  harness fails at its first snapshot step on the previous binary. Leaves
  out (all but Abort Copy, `sr=bs` and an asynchronous copy closed by
  2026-12-19, and Abort Copy with the asynchronous one on 2026-12-24): asynchronous and cross-account copy, Copy Blob From URL, Put Blob /
  Put Block / Put Page / Append Block From URL (each refused by name), Abort
  Copy, `sr=bs` SAS (refused by name, as before), soft delete, versioning,
  tags, tiers, premium snapshot limits, and conditional (`If-*`) headers on
  Snapshot Blob, which is outside the conditions added on 2026-12-05 (next
  entry). Error codes that
  are Nimbus's choices, checked against the `StorageErrorCode` list in
  azure-storage-blob 12.31.1 (`azure/storage/blob/_shared/models.py`): a
  write to a snapshot (`InvalidQueryParameterValue`, status 400 documented),
  `x-ms-delete-snapshots` on a snapshot delete (`InvalidHeaderValue`, 400
  documented), an unreadable snapshot time (`InvalidQueryParameterValue`),
  `PreviousSnapshotNotFound` with status 409, and `UnsupportedHeader` for
  the From-URL operations. `SnapshotsPresent`, `CannotVerifyCopySource` and
  `CopyAcrossAccountsNotSupported` are codes from that list whose use here
  is not documented by Microsoft for these exact cases either.
  The `storage-blob-preview` az extension cannot drive Nimbus (see Known
  limits).
- **Blob conditional headers, public access as one setting, and four
  writes saved (2026-12-05).** Three report-only findings, each measured
  with az 2.90.0 before the fix. **Conditions**: `If-Match`,
  `If-None-Match`, `If-Modified-Since` and `If-Unmodified-Since` are
  honoured on Get Blob, Get Blob Properties, Get Page Ranges, Put Blob, Copy
  Blob (its destination), Put Block List, Put Page, Append Block, Set Blob
  Metadata, Set Blob Properties and Delete Blob, with Microsoft's statuses:
  on a read a failed `If-None-Match` or `If-Modified-Since` is 304 and the
  rest 412; on a write every failure is 412; the code is `ConditionNotMet`,
  which azure-storage-blob 12.31.1 rewrites to `BlobAlreadyExists` for an
  `overwrite=False` upload. Reads combine as `If-Match && If-Unmodified-Since
  && (If-None-Match || If-Modified-Since)`; on a write `If-Match` decides
  over `If-Unmodified-Since` and `If-None-Match` over `If-Modified-Since`;
  `*` works; a date is compared at whole seconds, as Last-Modified is sent.
  Before, a stale `--if-match` download, an `--if-none-match '*'` upload over
  an existing blob and an `--if-unmodified-since 2020-01-01` delete all
  exited 0, and the delete removed the blob. **Public access**: an ARM
  container PUT or PATCH sets the data-plane level of a container that
  already exists and saves it (before, `container-rm update --public-access
  blob` left the data plane private), and Set Container ACL or a data-plane
  create carries the level into ARM's `properties.publicAccess` (before, ARM
  said `None` for ever). **Saved writes**: Set Container Metadata, Set Blob
  Metadata, Set Blob Properties and Put Block List now persist; before, a
  `--persist` restart brought back whatever the previous saved write had
  left, and a blob committed from blocks was 404. Proven with az and curl
  against a scratch server, across a restart. Leaves out, by decision:
  `x-ms-if-tags`, the `x-ms-source-if-*` conditions on a copy's source,
  page sequence-number conditions, container-level conditions, conditions
  on lease, Snapshot Blob and snapshot reads, and Azure's 400 for a write
  that combines conditions outside the two pairs or names several ETags
  (Nimbus evaluates them all). An unreadable date is ignored, as RFC 9110
  says, rather than refused. Built on 2026-12-15: `x-ms-if-tags`, the source
  conditions, the sequence-number conditions and Snapshot Blob's.
- **EKS access entries decide who reaches a cluster and what they may do
  there (2026-12-03).** The token webhook used to answer `system:masters`
  for every token, so in-cluster authorization did not exist. Now each
  cluster calls ITS OWN pair of webhooks, `/_nimbus/eks/{cluster}/token-review`
  and `/_nimbus/eks/{cluster}/authorize`, because nothing in a `get-token`
  token or a SubjectAccessReview says which cluster is asking.
  - **Who:** the token's access key is mapped to an IAM principal by the
    resolver every AWS call uses, and the principal needs an access entry,
    which gives it the entry's username (default
    `arn:aws:sts::{acct}:assumed-role/{role}/{{SessionName}}`, with
    `{{SessionName}}` filled by the access key, since Nimbus keeps no session
    name) and its `kubernetesGroups`. No entry means `Unauthorized`.
  - **What:** k3s runs `Node,RBAC,Webhook`, and the webhook grants what the
    entry's associated access policies allow, transcribed row for row from
    AWS's published tables -- ClusterAdmin, Admin, Edit and View, and since
    2026-12-08 AdminView (which reads everything, Secrets included) and
    Hybrid (`list` on `nodes`) -- at `cluster` or `namespace` scope (with
    `*` in namespace names). AmazonEKSClusterInsightsPolicy is refused
    when it is associated, because AWS publishes no table for it. It never answers an explicit deny, so RBAC bound to
    an entry's groups still adds to it, as AWS documents.
  - **Modes:** a cluster with no `accessConfig` is `CONFIG_MAP`, the EKS API
    default and what the aws provider 5.100.0 sends when the block is left
    out (measured); there the creator is `system:masters`, everyone else
    comes from the aws-auth ConfigMap (built 2026-12-09, below), and the
    access-entry API refuses with `InvalidRequestException`.
    In `API`/`API_AND_CONFIG_MAP` the creator gets a visible ClusterAdmin
    entry when `bootstrapClusterCreatorAdminPermissions` is on; the provider
    sends `false` whenever `access_config` is present without it.
  - **IAM:** all nine access-entry calls are classified for `--enforce-iam`.
    An entry grants only in-cluster rights; kubectl needs no IAM permission,
    as on real EKS.
  - Webhook caches are one second, so deleting an entry revokes it at once.
    Entries persist with `--persist` and go with their cluster.
  - Proven with aws-cli 1.40.33, kubectl and Terraform (`aws_eks_access_entry`,
    `aws_eks_access_policy_association`, clean plan before and after a
    restart). Leaves out: non-STANDARD entries and
    AmazonEKSClusterInsightsPolicy, refused by name; Fargate and add-ons
    were built on 2026-12-23. The aws-auth
    ConfigMap and mode changes were in this list until 2026-12-09 and are
    built; AdminView and Hybrid were transcribed on 2026-12-08. A cluster started before this change still calls the
    old shared webhook, which refuses with a reason to recreate it.

- **A CONFIG_MAP cluster reads its aws-auth ConfigMap, and a cluster's
  authentication mode moves forward.** Built 2026-12-09. Classic EKS maps
  IAM principals into a cluster through `kube-system/aws-auth`, and
  aws-iam-authenticator reads it on every token review; Nimbus did not
  read it, so a CONFIG_MAP cluster -- which is what a cluster created with
  no `accessConfig` is -- admitted its creator and nobody else.
  - **The ConfigMap:** `mapRoles`, `mapUsers` and `mapAccounts` are all
    honoured, parsed by a narrow hand parser (stdlib-only, the `hosts.toml`
    precedent). Read on EVERY review rather than cached, as
    aws-iam-authenticator does, so an edit takes effect at once. A 404
    means "no mappings"; any other error is REFUSED saying why, because a
    cluster that cannot be read must not read as a cluster that mapped
    nobody. A `mapAccounts` match grants the ARN as the username and no
    groups, which is all that field says. Usernames go through the same
    `expandUsername` the access-entry path uses, so `{{SessionName}}`
    works.
  - **Mode changes:** `UpdateClusterConfig` answers an `AccessConfigUpdate`
    with status `Successful` (the shape read from botocore's own EKS
    model), and the transition is ONE WAY -- CONFIG_MAP ->
    API_AND_CONFIG_MAP -> API -- derived from two sentences AWS states
    verbatim rather than invented. The one-way check sits inside
    `store.Update` with the write, because read-decide-write is the
    get-then-put this project has a rule about.
  - **`API_AND_CONFIG_MAP` now means something.** The webhook branched on
    CONFIG_MAP alone, so the middle mode consulted only access entries --
    the one thing that mode exists to avoid. Both decide now, entries
    first, which AWS states verbatim on exactly one page.
  - Proven live with aws-cli 1.40.33 and kubectl against a real k3s
    cluster: a role named only in `mapRoles` authenticated as
    `viewer-from-configmap` in group `view-only`, an unmapped role was
    refused with a reason naming the ConfigMap, both forward moves
    answered `Successful`, both backward moves were refused, and the
    ConfigMap stopped deciding once the cluster reached API. Leaves out:
    writing the ConfigMap through Nimbus (real EKS has you `kubectl apply`
    it, which works here because the cluster is real), `DescribeUpdate`
    and `ListUpdates`, and every other `UpdateClusterConfig` field
    (logging, VPC config, upgrade policy), refused by name rather than
    accepted and ignored.

- **GKE in-cluster access follows each member's IAM role (2026-12-04).**
  The token webhook used to answer `system:masters` for every token, so a
  service account holding only `roles/container.viewer` could exec into
  pods, read secrets and create objects (measured with gcloud-minted
  tokens). Each cluster now calls its own
  `/_nimbus/gke/{location}/{cluster}/token-review` and `/authorize`, and k3s
  runs `Node,RBAC,Webhook` with one-second caches.
  - **Who** (with `--enforce-iam`): a `ya29.` token Nimbus minted is its
    service account, a member string is that member, and the username is
    the member's email, so a RoleBinding names it as on GKE. A member
    without `container.clusters.get` gets `Unauthorized`, as GKE requires;
    so does a `ya29.` token Nimbus did not issue. Any other token --
    `nimbus-gke-token`, which `nimbus gcp kubeconfig` and the auth-plugin
    shim write -- is still `system:masters`.
  - **What:** RBAC first, then IAM, either one enough, as GKE documents.
    Requests map to `container.*` permissions by Google's published table
    (`docs/reference/api-permissions`); where it is silent Nimbus decides,
    and says so in `gke_access_map.go`: `watch` is `list`, `impersonate` is
    `container.clusters.impersonate`, `escalate` is
    `container.{roles,clusterRoles}.escalate`, an unlisted subresource is
    refused, and IAM never grants a non-resource URL. The webhook answers
    "not allowed", never "denied".
  - **Roles:** `container.viewer` no longer reads secrets (it did, by the
    catalogue's `*.get`/`*.list`); `container.developer` and
    `container.clusterViewer` are transcribed from Google's lists
    (`how-to/iam`, read 2026-12-04); `container.admin` is still
    `container.*`.
  - Without `--enforce-iam` every token is still `system:masters`.
  - Proven with gcloud-minted tokens and kubectl 1.34 on a two-node
    cluster: admin reads, writes, execs and creates roles; viewer reads
    pods and is refused secrets, writes, logs and exec, naming the
    permission; developer writes, reads secrets and execs, and is refused
    roles; a clusterViewer with a RoleBinding writes in `team-a` and is
    refused in `default`; a member with no container role and a made-up
    `ya29.` token get `Unauthorized`; a removed binding answered
    `Unauthorized` within about five seconds.
  - The basic `roles/viewer` no longer reads a cluster's secrets
    (2026-12-09, see below); the basic `roles/editor` DOES hold them in
    Google's own rows, so it is unchanged. Leaves out: Google Groups as
    RBAC subjects; IAM deny policies;
    Autopilot, workload identity (built on 2026-12-24) and private clusters.
    A cluster started
    before this change keeps the shared webhook, `system:masters` for
    every token, until it is recreated.

- **GCE instance verbs derive the permission Google publishes, and
  Compute Instance Admin (v1) is bundled (2026-12-10).** Every instance
  verb asked for a permission no role grants: `shapeOf` walks a Google
  path as scope segments followed by strictly alternating collection/name
  pairs, so a trailing verb became a collection with no name and the
  method rule made it `create` -- `compute.stop.create`,
  `compute.setMetadata.create`, and so on for all seven. Measured live
  with `--enforce-iam`, a caller holding `roles/compute.viewer` was
  refused `start` with "nothing grants compute.start.create on the
  project". **Masked by exactly one wildcard**: `roles/compute.admin` is
  `compute.*`, which matches the malformed name too, so the only bundled
  role anybody would use for this passed and nothing ever failed. The
  RESOURCE was wrong in the same way and for the same reason -- a verb
  reported "the project" rather than the instance, so a binding scoped to
  one instance could never match and every refusal named the wrong thing.
  **Not fixable by shape**: `/instances/{i}/disks` has the identical shape
  and `disks` genuinely is a collection, so `resourceVerbs` joins
  `compositeCollections` as a table, for the reason that file already
  gives -- there is no rule, and guessing which segments are plural is how
  a Cloud Run service named `s` once came out as `run.s.list`. The names
  are sourced from each verb's own REST reference page ("IAM Permissions")
  and from the Compute Admin role block, both read 2026-12-10, because the
  malformed names are exactly what guessing produces.
  `roles/compute.instanceAdmin.v1` is bundled in the same change, as an
  approximation derived from Google's verbatim description, and is what
  makes the fix provable at all -- without a narrower role, only
  `compute.*` could work an instance. It is declared as granting IAM,
  sourced: Google's list for it names `compute.instances.setIamPolicy`.
  `roleReaches` in the guard no longer counts a READ as reach, which was a
  real defect rather than an accommodation: it demanded
  `compute.subnetworks.setIamPolicy` from a role whose networking access
  is read-only, so the test written to prevent over-grants was requiring
  one. Proven live: the v1 caller stopped, started, reset and labelled the
  instance, while the viewer caller read it and was refused naming
  `compute.instances.stop`, "on web" rather than "on the project".
  Leaves out, measured then and fixed on 2026-12-11 (entry below):
  `operations/{op}/wait` derived `compute.wait.create` and Cloud Storage's
  `b/{bucket}/iam` derived `storage.iam.list`/`storage.iam.create`, both
  the same shape.
  `roles/compute.instanceAdmin` (beta) is considered and left out: how it
  differs from v1 could not be verified. And the description's last
  sentence is not modelled -- Nimbus has no notion of "granted at an
  instance level means no create".

- **GCE instance verbs, and a boot that reads the instance's current
  metadata (2026-12-10).** `setLabels`, `setTags` and `setMachineType`
  answer, an instance always carries `tags`, a changed `startup-script` or
  `nimbus-image` takes effect at the next boot, and the documented metadata
  size limits are enforced. Each was measured with gcloud 592.0.0 and
  `--log-http` first, and two were worse than this file recorded.
  **`setTags` was not a 404**: gcloud crashed client-side with
  `AttributeError: 'NoneType' object has no attribute 'items'` and sent
  nothing, because it reads `instance.tags.items` off the GET and Nimbus's
  instance body carried no `tags` object at all -- the fill set a tags
  fingerprint only if one was already there, so an instance created without
  tags could never be given any. **A changed `startup-script` never ran**:
  it is baked into container env at `docker run`, a container's environment
  cannot be changed, and `Resume` is `docker start` of the same container,
  so a stop/start re-ran the original while the metadata server (which
  reads the store on every request) answered the new one. Google's Linux
  startup-script page puts `startup-script` in an order-of-execution table
  as running "First during each boot after the initial boot", so the
  bootstrap now leaves a marker and skips the baked copy on any later boot
  while the engine execs the current script. The container is **replaced
  only when the image changed**, because `Resume` is deliberately not
  `Start` and an ordinary stop/start must keep the instance's filesystem --
  verified live, a file written into an instance survived a reset that
  changed its script. Proven with gcloud: `add-labels` then `add-tags`
  succeeded and `describe` read back `env=dev;team=a | ssh;webserver`;
  `remove-labels` left `env=dev`, which is the replace semantics through
  gcloud's own pair; `set-machine-type` was refused while RUNNING and moved
  e2-micro to e2-small once TERMINATED; a script changed through
  `add-metadata` ran once at the next boot with the old one not re-running;
  and `nimbus-image=nginx:alpine` left the running container on debian:12
  and came up on nginx:alpine. Nimbus's choices, each labelled as such in
  the code because no Google page states them: 412 `conditionNotMet` for a
  stale or missing label/tag fingerprint; the 400 and wording refusing
  `setMachineType` on a running instance; the 400 and wording for the size
  limits (the limits themselves are Google's -- 512 KB total, 128 bytes a
  key, 256 KB a value); and `nimbus-image` taking effect at the next boot.
  Leaves out: the machine type is COSMETIC, since Nimbus models no CPU or
  memory limits, so `setMachineType` changes what the API reports and
  nothing about the container; a restart's script output reaches the
  console only best-effort, through `/proc/1/fd/1`, because an exec's
  stdout does not go to the container's PID 1; and **every GCE instance
  verb derives a permission no role grants** -- see the Intake note below.

- **The basic `roles/viewer` no longer reads a cluster's secrets, and the
  container role audit is a checked table (2026-12-09/10).** In-cluster the
  GKE webhook turns a Kubernetes request into
  `container.<resource>.<action>` and asks IAM, so `roles/viewer`'s
  unexcluded `*.get`/`*.list` was not a spare `get` -- it was read access to
  every Secret in every cluster in the project.
  `roles/container.viewer` has carried `Excluded: ["container.secrets.*"]`
  since 2026-12-05; the BASIC viewer now does too. Measured from Google's
  per-permission rows at
  `docs.cloud.google.com/iam/docs/roles-permissions/container`: the five
  `container.secrets.*` permissions list Owner (Legacy) and Editor (Legacy)
  and NOT Viewer (Legacy), while Viewer (Legacy) IS listed for
  `container.clusters.list`, `container.configMaps.get`,
  `container.serviceAccounts.get`/`.list`, `container.limitRanges.get`/
  `.list`, `container.componentStatuses.get`,
  `container.managedCertificates.get`/`.list`, `container.pods.get`/`.list`
  -- which is what makes the exclusion provably not too wide. **Only viewer
  was narrowed, and that is a finding**: the work was briefed as two
  over-grants, and Editor (Legacy) genuinely holds all five secrets
  permissions, so excluding them there would have been an under-grant
  invented to fix a claim the measurement contradicts. A per-ROLE block
  earlier on the same page lists a bare "Editor" for
  `container.pods.exec`, but that is the PREDEFINED Kubernetes Engine
  Editor (`roles/container.editor`), a different role. Proven live on a
  two-node k3s cluster with kubectl 1.34: a caller holding only the basic
  `roles/viewer` listed configmaps and was refused secrets naming
  `container.secrets.list`, while a caller holding the basic `roles/editor`
  listed secrets on the same cluster at the same instant. The audit's
  record is now a TABLE carrying role, permission, Google's verdict,
  Nimbus's, and the source with its read date, with guards that the
  catalogue matches it, that every divergence carries a reason, and that
  the set of divergences is exactly the declared one. Leaves out, each
  named rather than implied: **nothing detects Google revising a role**,
  and nothing in-repo can -- a test may not reach the network, so
  re-reading the URL and updating the table is the only drift check there
  is. About 315k of that page's 1,521,684 characters were read verbatim
  (offsets 0-120k, 300k-340k, 700k-740k, 900k-1,040k, 1,100k-1,140k,
  1,185k-1,240k), so `container.pods.attach`, `.evict`, `.getStatus` and
  `.initialize` stay unaudited, as does every other service's page. One
  divergence was declared and not fixed here: Google lists Viewer
  (Legacy) for `container.pods.getLogs` and Nimbus's `*.get`/`*.list` did
  not match `.getLogs`, so a basic viewer could not read pod logs -- an
  UNDER-grant. **Fixed 2026-12-11**: the whole page was then fetched raw
  and all 31 `container.*.get<X>` rows read (`.getStatus` included);
  Viewer (Legacy) is listed on every one except
  `container.deployments.getScale` and `container.clusters.getCredentials`,
  so viewer's catalogue ENUMERATES `container.pods.getLogs` rather than
  widening a pattern that would grant those two, two negative rows pin
  them, and the declared divergence set is empty. Proven live under
  `--enforce-iam`: a basic viewer's `kubectl logs` returns the pod's
  output, while `get secrets` and `exec` are still refused naming
  `container.secrets.list` and `container.pods.exec`. Viewer's catalogue
  still does not name the `getStatus`/`getScale` rows Google lists for it,
  because in-cluster those reads accept plain `get`, which viewer holds.

- **AKS in-cluster access follows each principal's Azure RBAC data actions
  (2026-12-05).** Every AKS credential used to be k3s's own admin
  certificate: a principal holding only the Cluster User Role got the same
  certificate as the Cluster Admin Role and was `system:masters` inside
  (measured with `cmp`). With `--enforce-iam` each NEW cluster calls its own
  `/_nimbus/aks/{stem}/token-review` and `/authorize` over TLS (the Nimbus
  CA embedded), and k3s runs `Node,RBAC,Webhook` with one-second caches.
  - **Who:** a Nimbus Entra token for the AKS server application
    `6dae42f8-4368-4678-94ff-3960e28e3630` and this tenant is its `oid`
    (username and uid), in `system:authenticated`. An ARM-audience token,
    another tenant's, a non-JWT or one with no `oid` gets `Unauthorized`.
    The default identity is `system:masters`, as it is unrestricted in ARM.
    The token is not verified, exactly as ARM's enforcement does not verify
    it; audience and tenant are what is checked.
  - **What:** guard's own mapping (`kubeguard/guard`,
    `checkaccessreqhelper.go`):
    `Microsoft.ContainerService/managedClusters/{group/}{resource}/{read|write|delete}`,
    `{verb}/action` for bind, escalate, use and impersonate, and only
    `pods/exec` keeps its subresource -- so reading a log is `pods/read`
    and RBAC Reader can do it. Evaluated as a DATA action at the cluster,
    or at `{cluster}/namespaces/{ns}` for a namespaced request; role
    assignments at that scope are accepted now (they 404'd). The webhook
    answers "not allowed", never "denied", so a RoleBinding still grants:
    guard itself answers `denied`, and Microsoft does not say which AKS
    consults first, so letting either grant is **Nimbus's choice**.
    `system:` users get no opinion and stay out of the activity feed.
  - **Credentials:** when a cluster has `aadProfile.enableAzureRBAC` AND
    Nimbus enforces, `listClusterUserCredential` is a kubelogin exec
    config with no certificate. It says `--login azurecli`, not the
    `devicecode` real AKS writes: device code would send whoever ran it to
    login.microsoftonline.com, and azurecli is exactly what Microsoft's
    documented `kubelogin convert-kubeconfig -l azurecli` produces. The
    admin credential keeps the certificate -- Azure's documented backdoor.
  - **Roles,** transcribed from Microsoft's JSON (built-in roles reference,
    MicrosoftDocs commit `56b41e87`, 2026-11-26): RBAC Reader, Writer and
    Admin added; RBAC Cluster Admin had one ARM action and NO data actions,
    so it granted nothing in a cluster; Cluster User and Cluster Admin had
    actions missing. `notDataActions` are compiled and served now (RBAC
    Admin is the first role with any).
  - Without `--enforce-iam`, or on a cluster without Azure RBAC, nothing
    changes: the user credential is the certificate and `system:masters`.
  - Proven with az 2.90.0 (`az aks create --enable-aad
    --enable-azure-rbac`, role assignments by object id, tokens from `az
    account get-access-token --resource 6dae42f8-...`) and kubectl 1.34
    against a live cluster: RBAC Cluster Admin reads, writes, execs and
    creates cluster roles; RBAC Reader reads pods and logs and is refused
    secrets, writes, exec and roles, the refusal naming the data action and
    scope; RBAC Writer at `namespaces/team-a` writes, reads secrets and
    execs there and is refused in `default`; Cluster User Role alone is
    refused everything; an ARM-audience token and a made-up one get
    `Unauthorized`; a `view` RoleBinding granted on its own; a removed
    assignment was refused within one second. The proof needed Reader at
    `/` for each principal so `az login` could list subscriptions (see
    Intake); Reader carries no data actions, so it changes nothing inside.
  - Leaves out: Entra groups (Nimbus tokens carry no `groups` claim), ABAC
    conditions and subresource attributes, guard's custom-resource bucket
    (a CRD maps through its group and resource like anything else), deny
    assignments, `disableLocalAccounts`, managed namespaces and Fleet,
    Azure's up-to-five-minute propagation (Nimbus applies a change within
    about a second), and token signatures. A cluster created before this
    change keeps the certificate and `system:masters` until it is recreated.

- **A Key Vault name is global (2026-12-03).** A vault's name is its
  data-plane hostname, so Azure allows one vault per name across every
  resource group and subscription. Nimbus used to answer 201 to a second
  one (measured: two `az keyvault create -n kvdupcheck` in two groups both
  exited 0 with the same `vaultUri`, and Terraform applied two
  `azurerm_key_vault` named `kvtfdup`), and since the data plane finds a
  vault by name alone the two ARM resources shared one vault's secrets.
  - **The refusal:** the vault create (and only the create) refuses a name a
    live vault holds anywhere, in any casing, with **409
    `VaultAlreadyExists`** and Microsoft's message "The vault name '...' is
    already in use. Vault names are globally unique so it is possible that
    the name is already taken." The code and message are Microsoft's; no
    Microsoft page states the status, so 409 is Nimbus's choice. Neither
    client can catch it first: `az` checks only the same resource group, and
    azurerm reads only its own group's vault and the deleted-vault entry.
  - **checkNameAvailability** now reports a live vault's name as taken
    (`AlreadyExists`, same message); it knew only soft-deleted vaults.
  - **Unchanged:** updates in any casing, the soft-deleted conflict (409
    `ConflictError`) and `createMode: recover`; the data plane.
  - **An existing `--persist` store with duplicates** loads unchanged --
    both vaults keep working and still share one data-plane vault -- and
    startup logs one warning per duplicated name, naming every vault id.
  - Proven with az 2.90.0 (the second create exits 1 with
    `VaultAlreadyExists`, also after a restart) and Terraform with azurerm
    4.81.0 (the apply exits 1 on the second vault with `unexpected status 409
    (409 Conflict) with error: VaultAlreadyExists`; the first plans clean
    after a restart and destroys). Leaves out: sovereign clouds, where the
    same name is legal on another suffix, and any other name validation.

- **The GCP role catalogue is held to Google's published lists on 27
  permissions, not only `setIamPolicy`** (since 2026-12-04). The
  catalogue writes each role as the wildcards it amounts to, and a
  wildcard grants more than the role. `TestNoBundledRoleGrantsIAMByAccident`
  already declared, per role, whether Google's role holds `setIamPolicy`
  (it found `roles/cloudfunctions.developer` granting it). The audit now
  extends to the permissions where an over-broad wildcard does real harm:
  acting as and minting tokens for a service account (`actAs`,
  `getAccessToken`, `getOpenIdToken`, `signJwt`, `signBlob`,
  `implicitDelegation`), `serviceAccountKeys.create`, `delete` on every
  collection the catalogue covers, `compute.instances.setMetadata` and
  `compute.projects.setCommonInstanceMetadata` (how SSH keys reach an
  instance), `container.clusters.getCredentials`, `iam.roles.create` and
  `update`, and `resourcemanager.projects.delete`.
  `TestEveryBundledRoleMatchesGooglesListOnTheAuditedPermissions` declares
  for every bundled role which of them Google's role holds; everything
  else must be refused, and a role with no declaration fails.
  - **Source:** Google's role pages, read verbatim on 2026-12-04 at
    `docs.cloud.google.com/iam/docs/roles-permissions/{iam, compute,
    container, storage, pubsub, run, cloudfunctions, resourcemanager}`.
    Predefined roles were read from their full lists; the basic roles from
    each permission's "included in roles" entry, where they appear as
    Owner (Legacy), Editor (Legacy) and Viewer (Legacy). Read at
    development time and committed as test data; nothing is fetched at
    runtime.
  - **It found six over-grants, all fixed:**
    `roles/iam.serviceAccountAdmin` held all six impersonation permissions;
    `roles/compute.networkAdmin` could create, update and delete firewalls
    (Google's are read-only); `roles/owner` and `roles/editor` could mint
    tokens for and sign as any service account; `roles/editor` could delete
    the project; Owner and Editor could delete objects
    (`storage.objects.delete` lists no basic role); and Editor could create
    and update custom roles. **Two were live through ordinary requests**:
    a Network Admin could write firewalls, and an Owner or Editor could
    delete objects, both of which Nimbus serves. The other four were
    latent -- Nimbus served none of the impersonation verbs until 2026-12-24,
    derived no `actAs`, and has no custom-role or project-delete endpoint -- but
    `nimbus can` and `/api/authz` said yes to them, and they would have gone
    live the moment such an endpoint existed. Proven with
    `nimbus can` against a scratch `--enforce-iam` server: Compute Admin
    may `setMetadata` and Network Admin may not, Owner may create a custom
    role and Editor may not, Editor may `actAs` and Compute Admin may not.
  - **What stays unchecked:** every permission outside the 27, so a role
    granting one `get` or `list` too many is still possible and not
    detected; the basic roles stay approximations (Google's are enormous
    explicit lists); and the lists can drift as Google revises a role,
    which nothing detects -- the date beside each declaration is the only
    record of when it was true.

- **An instance with an identity gets credentials for it from its own
  metadata endpoint, on all three clouds** (AWS and Azure since
  2026-12-04; GCP since Milestone 26). The metadata service is not at
  169.254.169.254 -- a container cannot reach that address without root --
  so each instance's is served on its own port and named in the variable
  its SDKs read: `AWS_EC2_METADATA_SERVICE_ENDPOINT`, `GCE_METADATA_HOST`,
  or on Azure `AZURE_POD_IDENTITY_AUTHORITY_HOST`, which msal (1.39.0, and
  the 1.36.0 inside az 2.90.0) and azure-identity (1.27.1) read in place of
  the address. This entry used to say Azure had no such override at all;
  it does, and reading the SDK source settled it. Code written against the
  literal address still cannot work.
  - **AWS.** `RunInstances` records `IamInstanceProfile` (Name or Arn; an
    unknown one is refused with `InvalidParameterValue`, Nimbus's
    wording) and `DescribeInstances` echoes it -- measured before, with
    the aws provider 5.x, a plan after a clean apply wanted
    `+ iam_instance_profile` for ever. IMDS answers `iam/info`,
    `iam/security-credentials/` (the role name) and
    `iam/security-credentials/{role}` with the document AWS documents and
    botocore requires (`AccessKeyId`, `SecretAccessKey`, `Token`,
    `Expiration`, plus `Code`, `LastUpdated`, `Type`). The role is read
    through the profile on each request, so one added or removed later is
    seen at the next read. The key is the one `sts:AssumeRole` derives for
    the role, so `principal.go` maps calls made with it back to the role
    and `--enforce-iam` evaluates its own policies, in full, as on EC2. A
    role whose trust policy does not let `ec2.amazonaws.com` assume it
    answers 200 with a `Code` and a `Message`, which botocore reads as "no
    credentials" (the Code string is Nimbus's wording). An instance with
    no profile, or a profile with no role, answers 404 there: Nimbus's
    choice, since the page that would say otherwise did not load.
  - **Azure.** Every VM gets a metadata listener, so a VM with no identity
    is refused the way Azure refuses it rather than finding nothing.
    `GET /metadata/identity/oauth2/token` with `Metadata: true` answers
    Microsoft's documented fields (string-typed numbers included) with the
    identity's `principalId` as `oid` and its `clientId` as `appid`,
    through the same claims the token endpoint issues, so ARM RBAC decides
    by the identity's own assignments. `client_id`, `object_id` or
    `msi_res_id` picks among identities; none or no match is 401
    `unauthorized_client`, no header 400 `bad_request_102`, no `resource`
    400 `invalid_request` (Nimbus's wording). A system identity's client id
    is derived, because ARM never returns one. Only the token path is
    served; a VM's other details stay `NIMBUS_VM_*` environment variables.
  - **Proven with real clients inside the instances.** On an EC2 instance
    (python:3.12-slim, aws-cli 1.46.3, boto3): the CLI's credential source
    is `iam-role`, `aws sts get-caller-identity` returns the role, `aws s3
    ls` is allowed and a write is refused naming `s3:PutObject`; an
    instance whose role trusts only Lambda gets "Unable to locate
    credentials". On an Azure VM (ubuntu:24.04, azure-identity 1.27.1,
    msal 1.39.0): `ManagedIdentityCredential` returns a token whose `oid`
    is the VM's principal, an ARM read under Reader is 200, and a write is
    403 `AuthorizationFailed` naming that object id. Terraform with
    `iam_instance_profile` plans clean after the apply.
  - **What it leaves out.** Expiry was not enforced until 2026-12-15 ("An
    expired credential stops working", below); this entry also said that an
    Azure principal with NO assignments is unrestricted, which is wrong:
    under `--enforce-iam` only the default identity is; no
    `AssociateIamInstanceProfile`; IMDSv2's token is not enforced; Azure's
    non-identity IMDS paths and the App Service identity endpoint are not
    served. The `--persist` restart gap recorded here was closed on
    2026-12-10: the port is recorded and the listener comes back on it,
    so the credential path survives a restart.

- **A Lambda handler calls AWS as its execution role (2026-12-04).** The
  runtime is given `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and
  `AWS_SESSION_TOKEN` for the role, derived exactly as `sts:AssumeRole`
  and EC2 instance metadata derive them, so `principal.go` maps the
  handler's calls back to the role and `--enforce-iam` decides them by
  its policies as they are at the time of the call -- editing a policy
  needs no redeploy. Measured before: a function whose role allowed only
  S3 reads ran as the account root, and its `PutObject` was allowed.
  Whether Lambda may assume the role is decided when the container
  starts, by the role's trust policy with `lambda.amazonaws.com` as the
  principal (the same evaluation as an instance profile's); a role that
  does not exist or does not trust Lambda gives the handler a temporary
  key matching no role.
  - **A temporary (`ASIA`) key that matches no role is refused, not
    root.** It is a principal with no policies, and the refusal says the
    key matches no role. This covers a deleted role's `AssumeRole`,
    instance-metadata and Lambda keys, and EKS token review, which
    resolves keys through the same rule. Plain keys such as `nimbus`
    still resolve to root, so the examples behave as before.
  - **EKS was measured and needed no change.** With aws-cli 1.40.33,
    kubectl v1.36.1 and k3s v1.34.12: ClusterAdmin may do everything;
    Edit may write, read secrets and exec but not create a Role; View may
    read but not write, list secrets or exec; Edit scoped to `team-a` is
    refused in `team-b`; a role with no entry is `Unauthorized`. Each
    Forbidden names the policy and scope that decided.
  - **Proven with a real handler** (python3.12, boto3, `--enforce-iam`):
    `GetCallerIdentity` is the role, a list is allowed, a put is refused
    naming `s3:PutObject`; after the policy gained `s3:PutObject` the same
    container's put was allowed; after the role was deleted every call
    was refused naming the key; a function whose role trusts only EC2 was
    refused the same way.
  - **What it leaves out.** Real Lambda refuses a create whose role it
    cannot assume ("The role defined for the function cannot be assumed
    by Lambda"); Nimbus accepts it and the handler's calls are refused
    instead, because many configurations and tests name a role they never
    create. A trust policy changed after the container started is not
    seen until it restarts. `GetCallerIdentity` reports the role's ARN,
    not an `assumed-role/...` session ARN, as for any `AssumeRole` key.
    These credentials carry no deadline (a Known limit), though expiry is
    enforced elsewhere since 2026-12-15.

- **An instance answers real SSH, on all three clouds (2026-12-04).**
  `ssh -i key.pem user@127.0.0.1 -p PORT` with the unmodified OpenSSH
  client. `internal/sshd` is an SSH server on the standard library alone
  (curve25519-sha256 with strict key exchange and EXT_INFO, an ed25519
  host key, AES-GCM and AES-CTR with HMAC-SHA2, client keys ed25519, RSA
  with SHA-2 and ECDSA). The vm engine runs one per instance on loopback,
  and each session is `docker exec -i` into the instance, so nothing is
  installed in the image. Who may log in is each cloud's rule: AWS, the
  key pair as it was at launch, as `ec2-user`, `root`, `ubuntu` or
  `admin`; Azure, `adminUsername` with `linuxConfiguration`'s keys; GCP,
  each `ssh-keys` line's key as that line's user only. Azure's and GCP's
  keys are read at each login. The port is recorded on the instance
  (`nimbusSSHPort`, `nimbusSSHUser`) and kept across stop/start and a
  `--persist` restart; one host key per Nimbus home keeps `known_hosts`
  quiet. `nimbus ssh NAME --print` prints the command; `nimbus ssh NAME`
  itself is unchanged.
  - **Proven** with aws-cli 1.40.33, Terraform's google 6.x and azurerm
    4.81.0 providers, and OpenSSH_10.3p1: a command's output, stdin and
    exit status; another cloud's user and a stranger's key refused; a
    line-mode shell at a terminal; stop refuses and start answers on the
    same port; a `--persist` restart answers on the same port with the
    same host key; plans clean; destroys leave no container.
  - **What it leaves out.** No PTY: `docker exec -t` refuses piped
    input, so a plain `ssh` at a terminal gives a line-mode shell (no
    prompt, no line editing) and `ssh -t` fails, as OpenSSH makes a
    refused PTY it insisted on fatal. No SFTP or `scp`, no port, agent or
    X11 forwarding, no password or certificate login, no environment
    requests. No chacha20-poly1305. Not port 22, and EC2's
    `PublicIpAddress` stays empty. Sessions run as the image's own user whichever name logged
    in. GCE project-wide `ssh-keys` are not read.

- **The key exchange is post-quantum (2026-12-08).**
  `mlkem768x25519-sha256` -- ML-KEM-768 and X25519 together, SHA-256 over
  both shared secrets -- is offered ahead of `curve25519-sha256`, which
  stays, so a client without ML-KEM connects exactly as before. The module
  floor moved to **Go 1.24** for `crypto/mlkem`; the main module is still
  stdlib-only and CI's `oldest supported Go` job now tests 1.24 and
  asserts the toolchain it was handed. Strict key exchange, rekeying,
  publickey-only auth and the ed25519 host key are unchanged.
  - **Proven** with OpenSSH_10.3p1 against a live EC2 instance: the
    client's default negotiates `mlkem768x25519-sha256` and runs a
    command (exit 0); `-o KexAlgorithms=curve25519-sha256` still connects;
    the hybrid works under `aes128-ctr`+`hmac-sha2-256`, so strict KEX
    still resets the sequence numbers; a 3 MiB transfer rekeyed seven
    times over the hybrid; and `nimbus ssh` runs a command over it. The
    OpenSSH 10 warning that the exchange is not post-quantum is gone --
    zero occurrences in a `-vvv` log where it used to appear on every
    connection.
  - **What it leaves out.** `sntrup761x25519-sha512`, the other hybrid
    OpenSSH offers: NTRU Prime is not in the standard library and the
    module takes no cryptographic dependencies. ML-KEM-1024 is in
    `crypto/mlkem` and no client here asks for it.

- **Shutting down without `--persist` removes every instance container
  (2026-12-04).** No cloud's `Shutdown` called `vms.Shutdown`, so a
  SIGTERM left instance containers running with nothing to remove them;
  measured on all three clouds at once (an EC2, a GCE and an Azure
  instance, all still Up after the server exited). Each cloud now calls it
  LAST, after clusters, functions, apps and registries, and after the
  `--persist` return, so `--persist` is unchanged. The vm engine refuses a
  new start once a removing shutdown begins, waits within the shutdown
  budget for boots still in `docker run`, and a boot that finishes after
  closing began removes its own container. Proven: the same three-cloud
  SIGTERM left zero instance containers; with `--persist` the three
  survived and the next start created none.
  - **What it leaves out.** A boot that outlasts the 2-minute shutdown
    budget (a very slow image pull) can still leak if the process exits
    before it finishes. Containers orphaned by an older Nimbus are not
    looked for. Azure function apps were a separate gap, fixed the same
    day (below).

- **A multi-cloud `--persist` restart adopts each instance once, into its
  own cloud (2026-12-04).** Every cloud's `reattach` passed the shared
  store's `Exists` to `vm.Engine.Reattach`, and every cloud's instance
  containers carry `role=instance`, so each cloud adopted all three
  clouds' instances. Measured with one EC2, one GCE and one Azure
  instance: 9 SSH listeners for 3 instances, every recorded port moved,
  `nimbusSSHUser` blanked for the EC2 and GCE instances, and EC2 refusing
  its own key on every port. Each cloud now keeps only resources whose
  `Cloud` is its own (`core.Store.OwnedBy`). Proven on the same
  three-cloud restart: 3 listeners, the ports and users unchanged, SSH
  working for each.
  - **What it leaves out.** Only the vm engine. Clusters, functions and
    container apps had the same shape, fixed the next day (below).

- **A multi-cloud `--persist` restart adopts each cluster, function and
  service once, into its own cloud (2026-12-05).** The k3s, functions and
  `run` engines' role labels are shared across clouds -- every cluster's
  server is `role=server`, Lambda and Cloud Functions are both
  `role=function`, and Azure container apps and Cloud Run are both
  `role=service` -- and each cloud's `reattach` still kept anything the
  store held. Measured on a three-cloud restart with one AKS, EKS and GKE
  cluster, a Lambda, a container app and a Cloud Run service: every
  cluster's body came back carrying all three clouds' fields (the GKE
  cluster read `status: ACTIVE` and endpoint `https://127.0.0.1:6700`,
  EKS's wording, where it had read `RUNNING` and `127.0.0.1:6700`), and
  every mirrored Kubernetes object said it was AWS's. The functions and
  services still answered, because each proxy is built from its own
  engine; the other clouds' engines held them silently. Each cloud now
  passes its own `core.Store.OwnedBy` to every engine but the two whose
  labels nobody else uses (Azure's registries and function apps). Proven
  on a fresh three-cloud restart with az, gcloud, aws and kubectl: each
  cluster's body byte-identical across it, each cloud's mirrored objects
  its own, both clusters' `kubectl get nodes` Ready, the Lambda, container
  app and Cloud Run service answering, and every delete leaving zero
  containers.
  - **What it leaves out.** A store that a restart before this fix
    already rewrote keeps the foreign fields: nothing removes them (by
    reading, not measured). Cloud Run was created through its Admin API, because
    `gcloud run deploy` speaks Knative, which Nimbus served read-only until
    2026-12-24.

- **Shutting down without `--persist` removes Azure function apps, their
  built images and the deploy root (2026-12-04).** Azure's `Shutdown`
  stopped container apps and never `s.funcapps`, so a SIGTERM left the
  function app's container Up and its 3.19 GB built image behind --
  measured, and also for one whose container was still short of ready,
  which a Stop loop cannot see because the `run` engine registers a
  service only once it answers. `run.Engine.Shutdown`, the vm engine's
  shape: `Start` refuses once closing, in-flight starts are waited for
  within the shutdown budget, registered services go with their built
  images, and a start that finishes after closing removes its own (its
  readiness probe gives up at once). Azure calls it after the container
  apps, below the `--persist` return, then removes this run's temporary
  deploy root (`$TMPDIR/nimbus-functions-*`, only one this process made).
  Proven with azurerm 4.81.0 and the `azure-functions` example: a running
  function app and one still starting both left no container, no image
  and no deploy root; with `--persist` the container stayed Up and served
  after a restart.
  - **What it leaves out.** Only function apps: container apps, Cloud Run
    and Cloud Functions still stopped just their registered services, so
    one still starting could outlive Nimbus (closed 2026-12-05, in the
    in-flight shutdown entry). A start that outlasts the
    2-minute shutdown budget (a slow build) can still leak. Containers,
    images and deploy roots left by older Nimbus runs, or by test servers,
    are not looked for.
- **A container can be leased (2026-12-09).** Before this, `az storage
  container lease acquire` answered `Unsupported container operation.
  ErrorCode:InvalidUri` while `az storage blob lease acquire` on a blob in
  that same container returned a lease id -- the control that proves the
  refusal was the container path and not the signature or the endpoint.
  The five actions have ONE implementation, not two copies: `leaseOp` and
  the write guard take a `leased` interface carrying only what differs,
  which is where the lease lives, how it is saved, the ETag to echo, and
  which code a refused write uses -- `LeaseIdMismatchWithContainerOperation`
  rather than the blob's, both real codes in azure-storage-blob 12.31.1's
  `StorageErrorCode`. The write guard covers Delete Container, Set
  Container Metadata and Set Container ACL, and deliberately not the
  reads (which include List Blobs) nor the blobs inside, because Azure
  leases a container and its blobs separately. Get Container Properties
  had its lease headers HARD-CODED to unlocked/available, true only while
  a container could not be leased; they are derived now. The lease is
  persisted and comes back on probation, as a blob's is. Verified with az:
  acquire returns an id, delete without it is `LeaseIdMissing`, renew then
  delete with it succeeds, and the blob path is unchanged. Leaves out
  `LeaseIsBreakingAndCannotBeAcquired` and the other finer lease-state
  refusals, which the blob lease does not model either.
- **A key and a secret can be backed up and restored (2026-12-09).** Both
  were 501, and restore was worse than unimplemented: `POST /keys/restore`
  and `/secrets/restore` answered 405, and `DataActionFor` classified
  `POST /keys/restore` as `keys/create` -- there was no restore case in the
  keys branch at all, where secrets had one, so a role that could create
  keys could restore one. The wire shape comes from the SDK rather than the
  docs: azure-keyvault inside az 2.90.0 declares both ends with the wire
  key `value` and `"type": "base64"`, and its `serialize_base64` is
  base64url WITHOUT padding (Go's `RawURLEncoding`); its deserializer
  re-pads, so padding is tolerated inbound. The semantics come from `az
  keyvault key restore --help`, which states them: all versions, the same
  name, identifiers preserved, a name that is not available rejected, the
  identifier rebuilt from the target vault. A soft-DELETED name counts as
  taken, because it can be recovered. The blob IS the persistence form, so
  "all versions with their identifiers" falls out of reusing what
  `--persist` writes. It is sealed with AES-256-GCM under a secret from
  `core.SigningKey.Derive` -- SHA-256 over `SignRS256(label)`, which must
  involve the private half because JWKS serves the public one. So **a
  backup cannot be restored into a different Nimbus**, and that is not a
  convenience choice: sealing is required to keep the private half
  unreadable, there is no secret shared between two installs, and the only
  per-install secret is the signing key, so non-portability falls out of
  the only correct design -- and it reproduces Azure's own subscription
  boundary. The refusal says so. Verified with az: both backups write the
  sealed blob, both restores work, the conflict refusal reads through
  verbatim, and a signature made BEFORE the backup verifies against the
  restored key. Certificate backup followed on 2026-12-13 and has its own
  entry. A restore cannot merge into an existing name because real Key Vault
  rejects that too.

- **The permissions Google names for an operation and a bucket's IAM
  policy (2026-12-11).** Two paths derived a permission no role grants,
  the shape the GCE instance verbs had: `POST
  .../zones/{z}/operations/{op}/wait` derived `compute.wait.create` on "the
  project", and Cloud Storage's `GET`/`PUT .../b/{bucket}/iam` derived
  `storage.iam.list`/`storage.iam.create`, with `.../iam/testPermissions`
  deriving `storage.iam.get` on a resource named `testPermissions`. The
  names are now SOURCED, from each method's reference page fetched with
  curl on 2026-12-11: zoneOperations `wait` and `get` require
  `compute.zoneOperations.get` (regionOperations and globalOperations the
  same with their own prefix), and buckets `getIamPolicy`/`setIamPolicy`
  require `storage.buckets.getIamPolicy`/`setIamPolicy` on the bucket,
  while `testIamPermissions` says "Permissions are not required". A plain
  operation GET is corrected too: it derived `compute.operations.get`.
  `namedPermission` (`internal/gcp/authz_perm.go`) answers these before the
  path walk, because no shape rule tells them apart. Proven live with
  `--enforce-iam` against the pre-fix binary as the control: a
  `roles/compute.viewer` member's wait went from 403 to 200, and a
  `roles/storage.objectViewer` member is still refused the bucket's policy,
  now naming `storage.buckets.getIamPolicy` on the bucket where it named
  `storage.iam.list` on the project. Listing operations is fixed too,
  since 2026-12-11 (below).
- **A PackageType Image Lambda needs no zip (2026-12-11).** `aws lambda
  create-function --package-type Image --code ImageUri=...` was refused
  "Code must contain either ZipFile or S3Bucket and S3Key" (aws-cli
  1.40.33). An Image function's image is its code, so the create needs
  only `Code.ImageUri`, unpacks nothing, mounts nothing over `/var/task`
  (which would hide the image's own code) and passes no handler, so the
  image's own CMD runs. The image is recorded on the live function, so a
  restart, an `update-function-code --image-uri` and a version can start
  it again. Proven live: an image built FROM
  `public.ecr.aws/lambda/python:3.12` with `CMD ["app.handler"]` created
  without a zip, invoked with 200 and the handler's answer, and its
  container mounted nothing at `/var/task` and ran `[app.handler]`.
  `ImageConfig` and GetFunction's `Code` followed on 2026-12-11 (below).
  Leaves out: `CodeSha256` is derived from the image reference where real
  Lambda reports something tied to the image digest -- what exactly is not
  sourced offline, and a locally built image has no registry digest.
- **A restart finishes the stop or terminate it interrupted
  (2026-12-11).** Measured against a `--persist` server: a SIGTERM 0.3 s
  after `aws ec2 stop-instances` answered left the instance `stopping` for
  good, one the instant `terminate-instances` answered left it
  `shutting-down` with its container gone, and one 0.3 s after a GCE
  `instances/stop` left it `STOPPING` for good. Only a create's transient
  state was settled. The restart now finishes the action the cloud had
  accepted -- a container still running is stopped or removed -- and
  records `stopped`, `terminated` or `TERMINATED`, Bryan's choice over
  reporting a running container as running, which would bring back a
  machine somebody deliberately stopped. Proven live both ways, with the
  instance's container started by hand before the restart to exercise the
  still-running case (the docker child had already finished the stop):
  the container was Up before and Exited after, and the state read
  `stopped` / `TERMINATED`. An Azure VM delete interrupted the same way
  was measured sound, as the control. GCE `STAGING` (a start or a reset)
  followed on 2026-12-11 (below).
- **A container's `command` replaces the image's ENTRYPOINT
  (2026-12-11).** The run engine ran `docker run IMAGE command... args...`,
  which kept the image's ENTRYPOINT, where both clouds it serves define
  `command` as the entrypoint: Cloud Run's v2 Container reference
  ("Entrypoint array ... The docker image's ENTRYPOINT is used if this is
  not provided", read 2026-12-11) and Container Apps ("Equivalent to
  Docker's entrypoint field"). `docker.RunOptions` gains `Entrypoint`
  (`--entrypoint`, before the image); the engine passes `command[0]` there
  and the rest of the command, then `args`, after the image, for main
  containers, replicas and sidecars. `args` alone still keeps the image's
  ENTRYPOINT. Proven live with an image whose own ENTRYPOINT exits 3: a
  Cloud Run service and a container app (through `az rest`) given
  `command ["nginx"]`, `args ["-g","daemon off;"]` both reached Succeeded,
  `docker inspect` showed entrypoint `[nginx]` and cmd `[-g daemon off;]`,
  and both served nginx's page. Note `az containerapp create --args "-g"`
  cannot express that: az parses `-g` as its resource-group flag. Leaves
  out nothing new.

- **Listing Compute operations, and Instance Admin's operation
  permissions (2026-12-11).** Listing operations derived
  `compute.operations.list` at every scope. Google's method pages (read
  2026-12-11) name `compute.{zone,region,global}Operations.list`, and the
  aggregated list requires `compute.globalOperations.list`;
  `namedPermission` answers them. The catalogue's Compute Instance Admin
  (v1) carried `compute.zoneOperations.*` and `compute.globalOperations.*`
  and no regionOperations at all, where Google's role block on the
  roles-permissions/compute page lists get and list on all three scopes
  and nothing else -- so a v1 caller was refused a regional wait, get and
  list, and was granted delete. The six are enumerated now. Proven live
  with `--enforce-iam` against the pre-fix binary: a v1 member's regional
  wait and all four lists went from 403 to allowed, `roles/compute.viewer`
  was unchanged (the control), and a `roles/storage.objectViewer` member
  is refused naming `compute.regionOperations.list`. Leaves out: the
  collection itself was not served -- an allowed list answered 404
  "Nimbus does not implement the Compute collection "operations" yet"
  (served since 2026-12-11, its own entry below).
- **An Image Lambda honours its ImageConfig, and Terraform plans it clean
  (2026-12-11).** `--image-config Command=app.other,WorkingDirectory=/tmp`
  was dropped (aws-cli 1.40.33): `ImageConfigResponse` came back null and
  the container ran the image's `app.handler` in `/var/task`. botocore
  1.38.34 says the fields "override the container image Dockerfile
  settings" and returns them in `ImageConfigResponse.ImageConfig`. They
  are stored and returned; EntryPoint's first element becomes docker
  `--entrypoint` and the rest lead the arguments, followed by Command;
  WorkingDirectory becomes docker `-w`; an update restarts the container.
  The same measurement found the plan still dirty: `get-function` answered
  `Code` as `{"RepositoryType":"S3","Location":""}`, so the provider wanted
  `image_uri` back on every plan. An Image function's `Code` is now
  `RepositoryType` ECR with `ImageUri` and `ResolvedImageUri`. Proven live:
  the function ran `app.other` in `/tmp`, a control with no ImageConfig ran
  the image's CMD in `/var/task`, an update back to `app.handler` applied,
  and an `aws_lambda_function` with an `image_config` block applied and
  re-planned with exit 0. Leaves out: an EntryPoint with no Command runs no
  CMD, which is Docker's rule and not sourced for Lambda;
  `ResolvedImageUri` is the reference as given, where real Lambda resolves
  a digest; and `CodeSha256` as above.
- **A restart finishes a GCE start or reset it interrupted (2026-12-11).**
  Measured against a `--persist` server: a SIGTERM 0.2 s after `POST
  .../instances/gs1/reset` answered left the instance `STAGING` at +5 s and
  +10 s with its container exited. A start was already `RUNNING` 0.2 s
  after its call, so its window was not hit; it writes the same status and
  takes the same path. The settle now boots it again, by Bryan's rule that
  an accepted action completes. The first fix used a start, and the live
  proof caught it lying: the new process's `docker start` was a no-op on a
  container still running, and the OLD process's orphaned `docker stop`
  (the reset it had begun -- a docker CLI child outlives its parent)
  finished about ten seconds later and left the container Exited under
  `RUNNING`. So a container that is up is RESET (stop, then start), which
  waits that stop out; one that is not is started; and with no container,
  or a boot that fails, the instance reads `TERMINATED` with a
  `nimbusStateReason`. Proven live after the change: the interrupted reset
  read `RUNNING` with its container Up at +5 s through +20 s. Leaves out:
  an interrupted start whose container is already up is rebooted, which
  costs a boot and tells no lie.
- **An AKS restart does not count a stopped agent as a node
  (2026-12-11).** Measured: a 2-node cluster whose agent was stopped with
  `docker stop`, then a restart, read `Succeeded` with count 2 while
  `kubectl` showed that node `NotReady`; k3s Reattach lists agents with
  `docker ps -a`. Reattach now reports the agents that are really up, and
  Azure compares that count, plus the server, with the nodes asked for.
  The stopped agent stays in the cluster's agent list, so a delete or a
  scale still removes it. No Nimbus path stops an agent on purpose (the
  only stop is the cluster delete), so a stopped one is never a node to
  count -- Bryan's choice. Proven live: a 3-node cluster with one agent
  stopped read `Failed`, "found 2 of 3 nodes", after the restart.
- **Ghost Nodes are removed at reattach and after a scale (2026-12-11).**
  A ghost is a Node no container of the cluster stands behind: what a
  scale-down left before 2026-12-11. Every node of a Nimbus cluster is
  registered under one of its containers' hostnames -- server or agent,
  running or stopped -- so `RemoveGhostNodes` deletes the nodes matching
  none of them, best-effort, at reattach (where a pre-fix cluster comes
  back) and at the end of every scale (Bryan's option A). A container that
  has gone entirely makes its node a ghost; any other failure to read a
  hostname abandons the cleanup, so a live node is never mistaken for one.
  Proven live: a ghost made by removing an agent container behind Nimbus
  was gone from `kubectl get nodes` after a restart, and a second one was
  gone after a pool scale. Leaves out: a node registered by something
  other than a Nimbus container -- an agent joined by hand with the
  cluster's token -- would be deleted as a ghost; a local lab has no
  reason to do that, so it is recorded rather than guarded against.
- **`az webapp create` reaches the state Terraform reaches, on both
  paths (2026-12-11).** Measured with az 2.90.0, both paths failed and
  two more failures were queued behind them. `--runtime PYTHON:3.11` was
  refused client-side ("Linux Runtime 'PYTHON|3.11' is not supported")
  because `GET /providers/Microsoft.Web/webAppStacks` answered an empty
  list; it now lists a small Linux set -- Python 3.10 to 3.13, Node 20
  and 22 LTS, .NET 8 -- in the shape az's `_StackRuntimeHelper` walks,
  including the `gitHubActionSettings.isSupported` it reads with no null
  check. A runtime left out is refused by az itself before any request,
  which is how real Azure treats one it does not offer (proven with
  `PYTHON:2.7`). `--container-image-name` created the site and crashed
  parsing `POST .../publishxml` as XML (`ExpatError`), which also killed
  `az webapp show`; it now answers a `publishData` document with an
  MSDeploy and an FTP profile carrying the lab credentials
  `publishingcredentials` already serves azurerm. Behind that, the same
  command failed with `KeyError: 'sku'`, because az's
  `is_flex_functionapp` reads the raw site's `properties.sku`; it is now
  the plan's tier, the "Current SKU of application based on associated
  App Service Plan" of Microsoft's Site schema. And `az webapp list`
  answered `[]` with sites present: az sends no `kind` on create and its
  `list_webapp` drops a null one, so a missing kind is derived on create
  from Microsoft's kind table (`app,linux,container`, `app,linux`,
  `app`) while a client-sent kind is kept. Proven live: both creates exit
  0, `show`, `list`, `config show` and `list-publishing-profiles` answer,
  and NovaBank's 40 resources applied, planned clean (exit 0) and
  destroyed with its five web apps now visible to `az webapp list`.
  Leaves out: running the site, which was built since, for containers on
  2026-12-11 and for code on 2026-12-12 (both have entries below); Nimbus
  serves no FTP, so the FTP profile's URL is a shape; what real ARM
  returns for a kind-less create is unmeasured; and the stack list is
  Linux only.
- **A container web app runs, and az's site updates stick
  (2026-12-11).** A `Microsoft.Web/sites` that is not a function app and
  whose `linuxFxVersion` is `DOCKER|image` runs that image on the
  function-app run engine and answers on its `defaultHostName`. Before
  this every engine step was gated on `isFunctionApp`, so such a site --
  from `az webapp create --container-image-name` or from
  `azurerm_linux_web_app` with `application_stack.docker_image_name` --
  answered `404 FunctionAppNotFound`. What runs follows Microsoft's
  "Configure a custom container" page (read 2026-12-11): port 80 unless
  the `WEBSITES_PORT` app setting says otherwise, app settings injected as
  environment variables, and `DOCKER_REGISTRY_SERVER_URL`, `_USERNAME`
  and `_PASSWORD` withheld as reserved; the container restarts if it
  exits. Measured alongside it: az updates a site through its config
  CHILDREN -- `PATCH .../config/web` for `az webapp config container set`,
  `PUT .../config/appsettings` for `az webapp config appsettings set` --
  and both answered 200 while the site kept its old image and settings,
  for function apps too. Those writes now fold into the site for every
  site (`web` merges into `siteConfig`, skipping the nulls az sends;
  `appsettings` replaces the list), and a container site is re-run when
  what it runs changed. `az webapp stop`, `start` and `restart` answered
  200 and did nothing (state stayed `Running`); on a container site stop
  now removes the container and records `Stopped`, start runs it again
  and restart re-runs it, and an update keeps a stopped site stopped. A
  delete sweeps the container by its label, a `--persist` restart adopts
  it, and a create cut off by a restart reads `Failed`. Proven live with
  az: create answered nginx's page, `config container set httpd:alpine`
  changed it to httpd's, stop gave 403 and no container, start and
  restart answered 200 again, a `--persist` restart kept it answering,
  and a delete left no container. With Terraform: nginx, then httpd after
  an image change, `plan -detailed-exitcode` 0 after each, and a destroy
  left no container. NovaBank's five Python web apps were unchanged: 40
  applied, plan exit 0, 40 destroyed, no container, 404. Leaves out:
  code-runtime sites, built on 2026-12-12 with an entry of their own; a
  stopped site's
  hostname answers 403 `SiteStopped` in Nimbus's own wording, where real
  App Service shows a "stopped" page whose status no source gives;
  `az webapp deploy` still fails at Kudu's `/api/publish`, which is right
  for a custom container, since App Service does not deploy code into
  one; a `web` write
  cannot clear a field with an explicit null; private-registry
  credentials are not used to pull; and stop, start and restart on any
  other kind of site still answer 200 and change nothing (code sites act
  since 2026-12-12 and function apps since 2026-12-15).

- **A scale-in drains the node first (2026-12-11).** The shared k3s
  engine's `ScaleAgents` removed an agent container and deleted its Node
  with no cordon and no drain, where Microsoft's scale-cluster page (read
  2026-12-11) says scale-in nodes are "cordoned and drained". Measured on
  AKS with azurerm, six nginx pods and a pool scaled from 3 to 2:
  Terraform reported done at +3.4 s, the node was gone at +4.1 s, and its
  two pods read `Running` with `readyReplicas` at 6/6 until +60.4 s --
  56 seconds of a workload claiming replicas on a node that no longer
  existed. A running agent is now drained in the server container before
  it is removed, with `kubectl drain --ignore-daemonsets
  --delete-emptydir-data --force --timeout=60s`, which cordons the node
  and evicts through the Eviction API, so a PodDisruptionBudget is
  respected: a budget that would be violated answers 429 "Cannot evict
  pod as it would violate the pod's disruption budget" and drain retries
  until the timeout (measured against k3s v1.34.12). Each of the three
  other flags stops drain refusing outright, measured the same day: a
  DaemonSet pod (it dies with its node), an emptyDir (k3s's own
  metrics-server has one, so almost every node), and a pod no controller
  owns (deleted, not recreated). The drain finishes when the evicted pods
  are gone, not when replacements are Ready, which no cloud documents.
  Sixty seconds, because the clouds' windows cannot be copied -- AKS's
  upgrade drain defaults to 30 minutes and "the upgrade operation stops"
  on expiry (upgrade-aks-node-pools-rolling, read 2026-12-11), GKE
  respects a budget "for up to one hour" (resizing-a-cluster), EKS
  terminates the node after 15 minutes "regardless" (managed-node-groups)
  -- and Azure's cluster timeout is 5 minutes. On expiry the scale does not
  fail: the pods still on the node are force-deleted, the node is removed
  anyway, and the override is logged and published as a 504 naming the
  pods. Bryan's choices, 2026-12-11. Two things only the live run showed:
  removing the node with budget-blocked pods still on it brought the lie
  back (both read `Running`, 6/6, after the node went), which is why they
  are deleted first; and a force-deleted DaemonSet pod is put back on a
  node that still exists and was left `ContainerCreating` on the deleted
  one, which is why whatever is bound to the node is force-deleted again
  once the Node is gone. And the docker client reports only the first line
  of a failed command's stderr, which was drain's DaemonSet warning rather
  than the 429, so the drain runs under `sh` with pipefail and the warning
  filtered. A stopped agent is not drained. After, same setup: cordon at
  +2.7 s, `readyReplicas` 4/6 and back to 6/6 at +4.1 s with the node gone
  and no pod left on it, `plan -detailed-exitcode` 0; with a budget of
  minAvailable 6, the apply took 64 s, the blocked pods went at +63.1 s,
  the node at +63.8 s, and `readyReplicas` (4/6, then 6/6 by +65.1 s) never
  counted a pod on a dead node. Controls: scale-up took 5 s with no drain,
  a hand-made ghost Node was removed by the next scale, and a destroy left
  no container. Leaves out: EKS documents that a desired-count reduction
  does NOT respect budgets ("Pod disruption budgets aren't respected"),
  where Nimbus respects them on all three clouds; the 60 s is fixed,
  where AKS has a per-pool `upgradeSettings.drainTimeoutInMinutes`
  (documented for upgrades); a bare pod is lost rather than refused; the
  pool reads `Creating` while it drains, and what real AKS reports during
  a scale is unsourced; GKE and EKS are covered by the engine's unit
  tests, not run live; and a restart mid-drain leaves the node cordoned
  with its container (not measured).

- **Compute operations are listed, with filter, paging and order
  (2026-12-11).** `GET .../zones/{z}/operations`, `.../regions/{r}/operations`,
  `.../global/operations` and `.../aggregated/operations` answered 404
  "Nimbus does not implement the Compute collection "operations" yet",
  while their permissions were already Google's: under `--enforce-iam` a
  `roles/compute.viewer` member reached the 404 on all four and a member
  with no role was refused 403 naming
  `compute.{zone,region,global}Operations.list`. `gcloud compute
  operations list` (gcloud 592.0.0) printed "WARNING: Some requests did
  not succeed" and "Listed 0 items" with exit 0 rather than failing
  outright. gcloud reads `aggregated/operations?maxResults=500` by
  default, the zone, region and global paths for `--zones`, `--regions`
  and `--global`, `maxResults=N` for `--page-size`/`--limit`, and sends a
  `--filter` it can express to the server in the regex form
  (`operationType eq ".*\binsert\b.*"`). The four paths now serve the
  operations already recorded, from Google's reference pages and the
  Compute discovery document (read 2026-12-11): a scoped list is
  `compute#operationList` (the discovery document's default; the page's
  prose says `compute#operations`), the aggregated one
  `compute#operationAggregatedList` keyed by scope, and each entry is
  byte-for-byte the single read. Each scope lists its own operations --
  zone, region and global are parallel scopes and aggregated spans them;
  the global list's description says "within the specified project",
  which alone is ambiguous (Bryan's reading). A `filter` is honoured or
  refused, never ignored, because gcloud does not re-check the rows (the
  next entry, whose shared helper replaced this one's own the same day and
  takes nested fields and nested brackets too): the regex form (`field eq|ne
  literal`, an RE2 match on the whole field, one expression or several
  bracketed side by side, brackets inside quotes skipped -- gcloud sends
  `(targetLink eq ".*(instances).*")`) and AIP-160 `=`/`!=` are taken;
  other operators, OR, nested fields, `*`, mixed forms and nested or
  unbalanced brackets are a 400 naming them. `maxResults` is 0 to 500,
  default 500, outside refused; `pageToken` is an opaque offset, refused
  when unreadable or past the end. Results are in name order as
  documented, and operations now carry Google's name shape
  (`operation-<epoch ms>-<hex>-<hex>-<hex>`, from the
  api-requests-responses how-to page) so name order is time order;
  `orderBy=creationTimestamp desc` gives newest first by `insertTime`, and
  any other `orderBy` is refused. Bryan's choices, 2026-12-11. Proven live
  with gcloud: network, firewall, subnet and instance creates listed in
  the right scopes, the default and `--zones`/`--regions`/`--global` lists
  exit 0, `--filter=targetLink~firewalls` and `--filter="operationType=insert
  AND targetLink~instances"` narrowed to one, `--filter=operationType=stop`
  found the stop, and `--page-size=1` walked four pages with no repeat.
  Controls: a member with no role refused 403 on all four paths, the
  viewer listing (200) and refused `compute.networks.create`, describe
  and a raw wait unchanged, `testIamPermissions` unchanged, and an empty
  zone listing 200 with `items: []` (gcloud "Listed 0 items", exit 0).
  Leaves out: the aggregated list holds only scopes with operations and
  one `NO_RESULTS_ON_PAGE` warning when none do, where real Compute lists
  every visible scope with a warning each (a stated divergence); two
  operations in one millisecond are ordered by their random part;
  operations are still in memory, capped at 512 and lost on a restart;
  `returnPartialSuccess` and `includeAllScopes` are not read.

- **Every Compute list honours `filter`, `orderBy`, `maxResults` and
  `pageToken` (2026-12-11).** All but the operations lists ignored the
  four. Measured first with gcloud 592.0.0, and narrower than the Intake
  entry had it: gcloud prints wrong rows only for lists it does not
  re-check, which are the GLOBAL ones plus regions and zones. `networks
  list --filter=name=net1` printed net1 and net2, `firewall-rules list
  --filter=direction=EGRESS` both rules, and `zones list
  --filter=region:us-east1` all 18 zones. Instances, subnetworks and
  routers are fetched aggregated with no filter sent, and with one
  `--zones`/`--regions` the filter is sent and re-checked, so those
  printed correctly. Terraform re-checks nothing: google 6.50.0's
  `google_compute_subnetworks` with `filter = "name eq sub-a"` returned
  sub-a and sub-b. One helper (`compute_list.go`, `compute_filter.go`) now
  answers every list: the kinds table, zonal and aggregated instances, the
  other aggregated lists, regions, zones, and operations, whose own copy
  is gone. The filter takes `eq`/`ne` (RE2 on the whole field), `=`/`!=`
  and `field:*`, over nested fields, numbers, booleans and lists, with
  nested AND brackets -- all of it but `=`/`!=`/`:*` sent by gcloud in
  ordinary use (`routingConfig.routingMode eq REGIONAL`, `priority eq
  500`, `allowed.IPProtocol eq ...`, and three clauses as `(a)((b)(c))`).
  That last shape was refused by the operations lists as shipped, so a
  three-clause `operations list --filter` printed "Listed 0 items" and a
  warning; it works now. A list field matches when ANY element does and an
  absent field reads as empty: Nimbus's choices, since gcloud's source
  (`filter_rewrite.py`) says real Compute does not filter lists while
  sending `sourceRanges` anyway, and what real Compute answers is
  unmeasured. `>`, `<`, `>=`, `<=`, OR, any other `:`, `*` in a value,
  mixed forms, unbalanced brackets and two clauses with no brackets are a
  400 naming them; gcloud sent none of these in any filter tried, applying
  `<` and OR to the rows itself. Results are in name order as Google documents
  (`listCompute` had sorted by raw JSON body: net1, net2, aaa, auto9), or
  `creationTimestamp desc`; `filter` with `orderBy` is refused on a
  non-aggregated list, operations included, because the discovery document
  forbids it, and allowed on an aggregated one. An aggregated list filters
  inside each scope and pages across all of them; no page found states a
  cross-scope rule. Bryan's choices, 2026-12-11. Proven live: the same
  sweep reran with the right rows each time, Terraform returned only sub-a,
  `--page-size=1` walked the aggregated instances in two requests, and a
  raw `maxResults=2` walk of four networks gave two pages with no repeat.
  Controls: unfiltered rows and single reads the same as before the
  change, a viewer 200 and a member with no role 403 on eight list paths.
  Leaves out: the refused forms; scopes with no rows are still omitted
  from an aggregated list; a region or zone has no stable creation time,
  so `creationTimestamp desc` lists those by name, descending; a page
  token is an offset, so a resource created or deleted during a walk
  shifts the next page; `returnPartialSuccess` and `includeAllScopes` are
  not read; `GET global/images` is still not a list Nimbus serves.

- **Compute's batch endpoint is served, writes included (2026-12-11).**
  gcloud 592.0.0 sends one `POST /batch/compute/v1` whenever a command
  makes two or more calls, and Nimbus answered 404 "Nimbus does not emulate
  POST /batch/compute/v1 yet" -- 403 under `--enforce-iam`. Found with
  `instances list --zones=us-central1-a,us-central1-b`, and wider than that
  when measured: `delete` of two networks, firewall rules, subnetworks or
  instances, `instances stop a b`, and `instances create a b`, which
  batches its waits and its reads too. All of them failed at once having
  done nothing; a command making one call never batches. Each part now goes
  through the ordinary handlers as a request of its own, so it is
  authorized as the batch's caller (gcloud's token is on the outer request
  only), answered, and shown in the activity feed, with one more line for
  the batch. The batch itself needs no permission. The format is from
  Google's Cloud Storage and Gmail batch pages (read 2026-12-11), because
  Compute's own page now redirects to an index: 200 even when parts fail,
  each part with its own status, headers and body, in request order, under
  `response-` and the part's Content-ID. Every part is parsed before any
  runs, so a batch that cannot be read is a 400 and NOTHING in it runs: no
  parts, a part cut short, a full URL, a path outside Compute, more than
  1000 parts (gcloud's own cap) or more than 10 MB (Cloud Storage's
  documented bound; none was found for Compute). The waits in one batch
  share one 30-second bound. Bryan's choices, 2026-12-11. Proven live with
  gcloud straight at Nimbus: two-zone and two-region lists of instances,
  subnetworks, routers and operations, filtered and paged; create, stop,
  start and delete of two instances, their containers coming and going; and
  `networks subnets delete sub-a sub-zz` deleting one and reporting the
  other not found. Controls: one scope or one name still sends no batch;
  under `--enforce-iam` a viewer's two-region list answered and its
  two-network delete was refused per network, and in one raw batch its list
  was 200 beside a 403 delete; a good delete beside a full URL, and one in
  a batch cut short, did not run. Two costs are gcloud's own: it retries a
  batched 403 five times, so a refused batch takes about 20 s where a
  refused single call takes 1 s, and a list whose parts were refused still
  exits 0 with a warning. Leaves out: other APIs' batch endpoints
  (`/batch/storage/v1` and the rest), not measured; `/batch/compute/beta`,
  since the beta component was not installed; query parameters on the outer
  request, which Google applies to every part and Nimbus does not read; and
  parts run one after another, so a batch takes the sum of its parts.

- **A subnetwork or a network in use is not deleted (2026-12-11).**
  `gcloud compute networks subnets delete` answered 200 with an instance on
  the subnetwork, took the instance out of the store and left its container
  running; a running, a stopped and a just-created instance were all
  measured. `networks delete` was wider: it took every subnetwork, firewall
  rule, route, router, instance and GKE cluster on the network, two k3s
  containers included. With `--persist` a stranded container outlived every
  later start and stop. Both deletes now answer 400
  `resourceInUseByAnotherResource`, "The subnetwork resource 'projects/...'
  is already being used by 'projects/...'", and change nothing. A
  subnetwork is held by an instance on any of its interfaces and by a GKE
  cluster; a network by those and by its subnetworks, firewall rules,
  routes and routers. One user is named, instances and clusters first. What
  must go first is from Google's "Create and manage VPC networks" page
  (read 2026-12-11); the error's code, reason and text are from field
  reports, because no Google page found carries them, and the `status` enum
  is Nimbus's choice. A stopped instance holds its subnetwork, since that
  page says to delete the instances and no page found says stopping is
  enough. The check and the removal are one step under the store's lock
  (`core.Store.DeleteIf`). A cluster being deleted still holds its
  network. Its delete is answered once its containers are gone, or after
  20 s with a RUNNING operation that terraform and gcloud both poll, and it
  cancels a start still in flight. For part of 2026-12-11 the delete
  answered at once and a stopping cluster held nothing, so that Terraform
  could go on to the network; the network's delete then took the cluster's
  record, and a `--persist` Nimbus stopped at that moment stranded two k3s
  containers for good. Holding the answer takes `terraform destroy` of
  `examples/terraform/gcp-gke` from about 1 s to 2 to 7 s. A restart now
  finishes a delete it finds under way instead of adopting the cluster as
  RUNNING, and keeps the cluster STOPPING if Docker is down. The partial
  URLs Compute's v1 schema lists as valid (`global/networks/n`,
  `regions/r/subnetworks/s`; revision 20261204, read 2026-12-11) are stored
  in full, where Nimbus used to take one for the name of a network and the
  guard missed it; and an instance or a firewall rule that names no network
  is on `global/networks/default`, in the same schema's words. Nimbus does
  not require that network to exist, as real Compute does of an instance.
  **The k3s engine now waits for a cluster still starting when Nimbus
  stops**, on all three clouds: before, a stop 0.1 s after the create left
  the container behind on GKE, AKS and EKS, with no `--persist`. Bryan's
  choices, 2026-12-11. Proven live with gcloud 592.0.0: every case above
  refused with the instance or cluster and its container still there;
  instance, then subnetwork, then network all deleted; in one batch an
  empty subnetwork deleted beside a used one refused; the refusal and the
  instance both survived a `--persist` restart; and the gcp-basic,
  gcp-instance and gcp-gke examples applied and destroyed with no container
  left. Leaves out: a Cloud NAT, which Google's page says holds a
  subnetwork and Nimbus only records; containers already stranded by an
  older Nimbus, which need `docker rm`, except that deleting a cluster
  created again under the same name now takes them too; and links an older
  `--persist` Nimbus already stored wrongly. There is no sweep for stray containers at startup, because
  nothing tells a stranded one from another Nimbus's.
  Killed live with `kill -9` and `--persist`: 0.1 s into a cluster's
  delete, two containers were left and the restart alone removed them; at
  four points of a `terraform destroy`, a restart and at most one more
  destroy left nothing.
  **AKS and EKS finish an interrupted cluster delete too (2026-12-12).**
  Measured before, with `--persist` and a stop 0.1 or 0.2 s after the
  delete was answered: AKS had dropped the record first, so a restart
  answered 404 with up to two containers and their network left, and
  deleting the resource group did the same; EKS came back ACTIVE or FAILED,
  or read DELETING for ever. An AKS delete now marks the cluster Deleting,
  removes the containers and then the record, and holds its answer until
  then, or for 20 s, after which it answers 202 with a running operation.
  azurerm 4.x takes 11 s for the cluster instead of 10, because it reads the
  cluster every ten seconds until a 404 and ignores the operation; `az aks
  delete` takes 1.4 s instead of 0.5, with the containers gone. EKS answers
  as before. A restart finishes a delete it finds on either cloud, never
  adopts that cluster, and keeps its record when Docker is down. **An EKS
  node group's delete is finished the same way**: cut short, it read
  DELETING for ever, and `terraform destroy` was still waiting at 30
  minutes. And **deleting a cluster waits for its own start**, in the
  shared engine: a delete 0.05 s after the create left a Created container
  on AKS and EKS that a normal stop did not remove. Leaves out: without
  `--persist`, `kill -9` still leaves containers, because nothing is saved
  to find them by. The two node group faults and the resource group this
  entry left out are fixed in the next one.
- **Work cut short is finished by the next start, on every type that runs
  something (2026-12-12).** An audit killed a `--persist` Nimbus at 0.05,
  0.1, 0.2 and 0.6 s into each operation, and stopped it at 0.1 and 0.6 s,
  over fifteen types on three clouds; the whole matrix, before and after,
  is in `docs/HANDOFF-PROMPT-INTERRUPT-AUDIT.md`. Sixteen faults came out
  of it. The wide ones: a delete cut short left a container running with no
  record of it (registry, Container App, web app), or a resource reading
  Active or SUCCEEDED with no container (Lambda, Cloud Run, Cloud Function,
  GCE); an accepted update was lost while the resource read Succeeded with
  the old version serving; an EKS cluster read CREATING, or a GKE one
  PROVISIONING, for ever; a rebooted EC2 instance read running with its
  container exited; an app that never answered read Succeeded after a
  restart; and with Docker down at startup, running things were marked
  Failed. **There is one rule for all of it now.** A delete is marked and
  saved, then what runs is removed, then the record goes, then the answer
  is sent -- or after 20 s a 202 with a running operation, on Azure. A
  create or a change is recorded as unfinished before it starts, and a
  restart carries it out again from the saved record. A restart that cannot
  reach Docker decides nothing and waits for it.
  Two of the sixteen showed only in the rerun after the fixes: a stopped web
  app whose container a restart brought back, and a create that lost its
  container's name to the old process's own `docker run` on a busy machine.
  **This replaces the rule of 2026-12-06**, which marked a create cut short
  as Failed and asked the client to delete and create again. Three reasons:
  the cloud had accepted the work and its client was still waiting for it;
  Failed was also written over creates whose container came up a moment
  later, from the old process's own `docker run`; and no rule that reads
  the container can tell an old version from a new one, so the updates
  needed finishing anyway. Bryan's choice, 2026-12-12.
  **Node pools add up.** Two EKS node groups each brought the cluster to
  their own size, so groups of 2 and 3 made 3 nodes and deleting one took
  the other's; deleting an AKS pool removed no node; and after a restart a
  scale from 4 to 2 and back failed on a container name already taken. One
  scale runs at a time per cluster now, and asks for the total when its
  turn comes. Deleting something still being created calls the create off
  and waits for it, on every engine. Leaves out: `kill -9` WITHOUT
  `--persist` leaves containers, because nothing is saved to find them by;
  containers an older Nimbus already stranded, which need `docker rm -f`;
  an ARM deployment cut short stays `Failed` with `DeploymentInterrupted`
  though the resources it had sent are finished, and deploying again
  completes it; a zip deploy killed before it was answered, while the
  archive was being unpacked, is the client's to send again; which node
  goes when a pool shrinks is not tied to the pool; and a cluster whose
  agents were removed from outside Nimbus still reads Failed.

- **Container Apps jobs run (2026-12-12).** `Microsoft.App/jobs`, with
  manual and scheduled triggers, through a new engine,
  `internal/engines/batch`, for containers that end; the HTTP engine is
  untouched. Before, `az containerapp job create` was refused by az itself,
  `job start` answered `{}` and ran nothing, and Terraform applied a job that
  did nothing. Now an execution runs `parallelism` replicas, each a group of
  containers in one namespace after its init containers; it succeeds when
  `replicaCompletionCount` of them end with exit code 0; a replica is tried
  again up to `replicaRetryLimit` times inside one `replicaTimeout`; a start
  may replace the template for itself; and executions can be listed, shown
  and stopped. Cron expressions have five fields, in UTC. Output reaches the
  environment's workspace with `ContainerGroupName_s` and `_timestamp_d`, so
  the query on Microsoft's tutorial page works as written.

  Proven live on macOS with az 2.90.0 and azurerm 4.81.0: create, start,
  list, show, stop (both the path az sends and the spec's), update, secret
  commands and delete; a failing job run three times with a retry limit of
  2; a job stopped at its 3 s timeout; a `*/1 * * * *` job at 22:18:00 and
  22:19:00; plans clean after the apply, after the runs and after a restart.
  Nimbus was killed with -9 and with SIGTERM one second into an execution,
  and started again while the container ran and after it had ended: each
  time the one container was taken up and its exit code counted. With the
  container removed as well, the attempt ran again. A kill half a second
  into a stop and 50 ms into a delete were both finished by the next start.

  **Nimbus's choices, where no Microsoft page was found that says:** a
  schedule that came round while Nimbus was down, or the machine asleep, is
  skipped and counted in one log line; a retry is immediate; a replica fails
  as soon as one of its containers does, and the others are stopped; a
  failure's reason is in `nimbusError`, since the documented execution has no
  field for one; a manual job keeps its last 100 ended executions, as the
  documentation says of the other two kinds; only the newest ended execution
  keeps its containers, for `docker logs`.

  **Leaves out:** event triggers, which have an entry of their own below;
  volumes and probes, which
  are stored and ignored; `az containerapp job logs show` and system logs;
  the two built-in Jobs roles, though the permissions are checked under their
  documented names; more than 8 replicas in one execution, refused with a
  400 as it is for a container app.
- **A Container Apps secret is served by `listSecrets` and by nothing else
  (2026-12-12).** For container apps and jobs, by one code path. Before, the
  values were in every plain GET of the resource and in the browser's copy of
  it, `listSecrets` answered an empty list, `az containerapp secret set`
  crashed, a Terraform plan after an apply with a `secret` block was never
  clean, and a container's `secretRef` left its variable out with nothing
  said. The values are saved beside the resource and not in it; ones an older
  version saved are moved at the first start. A `secretRef` to a secret there
  is not is refused with a 400, in Nimbus's wording. **Leaves out:** a secret
  that refers to Key Vault comes back as the reference it is, and its variable
  is left out of the container.
- **A code-runtime web app runs, and a zip deploys to it (2026-12-12).** A
  site whose `linuxFxVersion` is Python 3.10 to 3.13, Node 20 or 22 LTS, or
  .NET 8 runs in Microsoft's own App Service image for that runtime and
  answers on its hostname. Before this it answered 404, and both az deploy
  commands and azurerm's `zip_deploy_file` failed. With no code deployed the
  image's own welcome page is served. A deploy unpacks the zip into the data
  directory, bakes it into an image with a `COPY` and runs that, so nothing
  is fetched after the first pull; the image's own script decides how to
  start it, and a startup command replaces that. Python listens on 8000 and
  the other two on 8080 unless the `PORT` setting says otherwise. The image
  tags are fixed, because Microsoft publishes these images under dated tags
  only, and Oryx's telemetry is off.

  `az webapp deploy --type zip`, `az webapp deployment source config-zip` and
  `zip_deploy_file` all work, and az's polling ends with
  `RuntimeSuccessful`. That needed the Resource Manager endpoint
  `nimbus az register` gives az to end in a slash, as Azure's does: az joins
  a path straight onto it. A war, a jar, a target path and a build at deploy
  are refused by name.

  An app that cannot start does not fail its site, as on App Service. The
  hostname answers 503 with the reason and the last lines the app printed,
  and the deploy that brought it fails with the same. A runtime Nimbus has no
  image for is created too, and its hostname names the ones there are.

  The interrupt rule holds from the start: a deployment is recorded as
  unfinished before anything runs, and the next start finishes it. Sites
  changed in several quick calls, which is how az works, run the newest
  change only and never two starts at once.

  Also fixed here: `az webapp stop`, `start` and `restart` act on a code
  site, and a config change by az re-runs a function app, which had kept
  running with its old settings.

  Proven live on an Apple-silicon Mac with az 2.90.0 and azurerm 4.81.0, all
  three runtimes emulated and answering 25 to 40 seconds after a change:
  create, both deploys, a setting, a startup command, `PORT`, stop, start, a
  crash, a runtime changed to one with no image, and a delete in the middle
  of a deploy. Terraform applied, planned clean, deployed a zip, changed it
  and destroyed. Nimbus was killed with -9 at 0.15, 0.6, 3, 8 and 20 seconds
  into a deploy, and each time the next start finished that deploy; killed
  during a settings change, the new setting was there. NovaBank's 40
  resources applied with its five Python apps answering, planned clean
  before and after a restart, and destroyed to no container and no image.

  **Nimbus's choices, where no Microsoft page was found that says:** the
  503's wording; a second deploy while one is running is refused with a 409;
  a process that ends while starting fails the deploy at once, instead of
  being started again until the time limit.

  **Leaves out:** a build at deploy, the log stream and a kept `/home`, all
  built the same day with an entry of their own below; runtimes outside the list above; `--src-url` and the ARM
  `onedeploy` extension, refused; a startup command with quotes inside it on
  Node, which the image's own script breaks; deployment history beyond the
  latest; and `az webapp config set --startup-file ""`, which az drops before
  sending.
- **An event-driven Container Apps job is started by its queue
  (2026-12-12).** The `azure-queue` scale rule is evaluated against Nimbus's
  own storage queues, read with the connection secret the rule names or with
  a managed identity the job holds. The arithmetic is KEDA's for a
  ScaledJob: messages divided by `queueLength`, rounded up, no more than
  `maxExecutions`, minus the executions already running, with
  `minExecutions` always running; the longest queue of several rules
  decides, and `activationQueueLength` and `queueLengthStrategy` count. The
  defaults are 5, 100 and 0, polled every 30 seconds. What a poll counts is
  what is in the store, so a restart never starts a message's execution
  twice.

  Proven live with az 2.90.0 and azurerm 4.81.0: an empty queue starts
  nothing, one message starts one execution, and five with a maximum of three
  start three and then two. Killed with -9 in the middle of an execution,
  stopped with SIGTERM and killed just before the poll that would fire, each
  message was run once. Terraform applied a job with a connection secret and
  one with a managed identity, both fired, the plan was clean and the destroy
  left nothing. Manual and scheduled jobs went on working.

  **Nimbus's choices:** which of KEDA's strategies Container Apps uses is not
  documented, so KEDA's default is used. A queue that is not there, a wrong
  key or an identity the job does not hold starts nothing, and the activity
  feed says so once, not at every poll.

  **Leaves out:** every other scaler (Service Bus, Event Hubs, Kafka and the
  rest). They are stored, plan clean and never fire, because the service they
  read is not here and Nimbus calls nothing outside itself; the feed says
  which. Container apps scale too since 2026-12-19 (above).
- **Storage queues survive a restart (2026-12-12).** With `--persist`, a
  queue and its messages were lost unless a blob was written afterwards: no
  queue operation saved anything. Found by restarting under an event job.
  Every change is saved now. **Leaves out:** nothing of queues. Storage
  tables had the same gap, and it was closed on 2026-12-15; see the entry
  below.
- **A code web app is built as it is deployed, keeps its `/home`, and streams
  its log (2026-12-12).**

  *The build.* `SCM_DO_BUILD_DURING_DEPLOYMENT`, as `true` or `1`, makes a
  zip deploy run `pip install`, `npm install` or `dotnet publish`, with the
  site's own pre- and post-build commands around it. `az webapp up` sets it
  and works. The container that builds has no network: packages come from
  `~/.nimbus/packages/{pip,npm,nuget}`, filled once while online
  (`docs/TROUBLESHOOTING.md` has the commands). Python and Node build in the
  image they run in, .NET in Microsoft's SDK image. A package that is not
  there fails the deploy, the tool's message names it, and the app that was
  running goes on. Poetry, uv and Yarn are refused by name.

  *`/home`.* One docker volume for each site, kept over a redeploy, a restart
  and a stop; removed with the site, and by a stop of Nimbus without
  `--persist`. A deploy replaces `/home/site/wwwroot` and nothing else. The
  code goes into the volume, so a deploy no longer makes an image. A
  container site has it only with `WEBSITES_ENABLE_APP_SERVICE_STORAGE=true`,
  as on App Service.

  *The log.* `az webapp log tail` sends the last ten lines and then each new
  one, and goes on through a redeploy, for code sites, container sites and
  function apps. Its source is what the container prints.

  Also fixed here: an app setting sent as JSON `true` or as a number is the
  text a client means instead of an empty string, on every kind of site; and
  a site reports its `resourceGroup`, without which a second `az webapp up`
  crashed in az.

  Proven live on an Apple-silicon Mac with az 2.90.0 and azurerm 4.81.0: a
  Python wheel, an npm package and a NuGet package that the images lack, each
  built and used by its app; a missing package, with the old app still
  answering; `az webapp up` twice; a log followed through that second deploy
  and to a stop; a file in `/home` kept over a redeploy, a restart, a stop
  and a restart of Nimbus, while one outside it was reset; a container site
  with and without the setting. Nimbus killed with -9 in the middle of a
  build and of placing the code finished both deploys at its next start.
  Terraform built with `zip_deploy_file`, planned clean and destroyed to no
  container, image or volume; a stop without `--persist` in the middle of a
  build left none either.

  **Nimbus's choices:** the stream of a stopped site says so and closes; a
  site goes on serving its old code while the new is built.

  **Leaves out:** `/home/LogFiles` and `az webapp log download`; a `/home`
  shared between two sites of one plan; a `package-lock.json` is used only as
  npm itself uses one offline; only Python 3.11, Node 22 and .NET 8 were
  built. A volume survives a `kill -9` of a Nimbus without `--persist`, and
  the next site of that name starts by emptying it.

- **Every permission Nimbus asks for was checked against its provider's
  documentation** (2026-12-12). Twenty-nine findings, twenty-eight fixed and
  one recorded.

  *Allowed and should not have been.* A Contributor could deploy a template
  that made it Owner, because a template's resources were created by Nimbus
  itself; each is now authorized as whoever sent the template, before any is
  created, and a nested template's as it is reached. `iam:AttachRolePolicy`
  was judged on the policy and not the role, so a caller could attach to
  itself. A grant on a DynamoDB table covered its indexes. Storage Object
  Creator could write over an object. GCP's editor could write a cluster's
  RBAC objects, mint its service accounts' tokens and impersonate. Found while
  fixing: a request could carry a parameter that its action ignores and be
  judged by it (`DELETE key?uploads` was judged as `s3:PutObject`), so the
  action now decides which field is read.

  *Refused and should not have been.* Attaching any AWS managed policy; event
  source mappings; `eks:UpdateClusterConfig`; S3's configuration deletes; IAM
  roles with a path; most EC2 creates under a narrow policy; Pub/Sub pulls; GKE
  node pools; `gcloud run services list`; GCP's narrower roles, which lacked
  `resourcemanager.projects.get` and more; Azure's narrower roles, which could
  not read their resource group; and following a deployment, for a caller whose
  role is on one resource group.

  The evidence is `internal/{aws,azure,gcp}/testdata/iam_checked.json`, one
  table per cloud with its source and read date, and a test for each that
  fails on drift. Proven live with aws-cli 1.40.33, az 2.90.0, gcloud and
  kubectl. The container role table's tests and those of the enforcement gaps
  closed on 2026-12-09 pass unchanged.

  **Leaves out:** what `docs/IAM.md` lists as different on purpose, as a check
  that does not exist, and as undocumented. A binding on one GCP resource is
  matched by its bare name, so a bucket and an instance of one name share it.
  `gcloud run services list` with no `--region` uses a path Nimbus does not
  serve.

- **A certificate can be backed up and restored, and its name has one owner
  (2026-12-13).** az 2.90.0's `certificate backup` and `certificate restore`
  send `POST /certificates/{name}/backup` and `POST /certificates/restore`, and
  both answered 405. The blob is the one keys and secrets use: sealed with
  AES-256-GCM under a secret derived from this Nimbus's signing key, so another
  Nimbus cannot open it and the refusal says so. A certificate is three objects
  under one name, so the blob holds the certificate, its key and its secret,
  with every version and its identifier, the policy with its issuer name, and
  the tags. The vault's certificate contacts are not in it, because they belong
  to the vault. What Microsoft states: all versions, both ways (the REST
  reference), and a name in use fails the restore (the SDK inside az). **What is
  Nimbus's choice, because no page says it:** that the key and the secret travel
  too, without which the certificate is unusable; that a certificate's version
  identifiers are kept, which az's help says only of keys; and 409
  `CertificateNameUnavailable`. A name is taken if a certificate, a key or a
  secret holds it, live or deleted, and the refusal names which. All three
  objects are stored under one lock or none is. A certificate whose key or
  secret was deleted on its own is refused a backup (409, naming the half). A
  restore may be 32 MiB: 500 versions, Microsoft's limit, measured 4,445,954
  bytes, over the old 4 MiB.

  Fixed with it. **Creating a certificate over a plain key's or secret's name**
  answered `completed` and added a version to the plain object, so an
  unversioned read of the secret returned a PFX, and the key's current version
  could only sign and verify; it is 409 `Conflict` now, and a create stores its
  three objects in one step. **`nimbus can` had both backup actions backwards**,
  a Contributor allowed and a Certificates Officer denied, because the two paths
  were missing from the data plane's list; the server was right. **A certificate
  read while a create added a version** was a data race, found by `-race` on a
  new test. Proven with az: backup, delete, purge, restore, then the same ids,
  thumbprint and bundle, a PFX openssl opens, a signature by the restored key
  that verifies against the certificate, and an empty `terraform plan`; the
  backup also restored after a `--persist` restart. Key and secret backup were
  the controls. CI runs that trip. azurerm 4.81.0 has no backup or restore at
  all. Leaves out merging into a name that is taken, as for keys and secrets,
  and a restore into a different Nimbus.
- **S3 does what a request asks for, or refuses it and changes nothing**
  (2026-12-13). Measured first with aws-cli 1.40.33 and the aws provider
  5.100.0: fifteen ways to lose or damage an object while the answer was
  success, or to read one as something else. The cause of most was one line of
  routing: an object had PUT, GET, HEAD and DELETE, and a query parameter or a
  header that Nimbus did not know was ignored.

  *Copies.* `x-amz-copy-source` was ignored, so every copy wrote 0 bytes,
  `aws s3 mv` then deleted the source, and a copy of an object onto itself
  emptied it. CopyObject and UploadPartCopy are served: from a version, with the
  source's conditions, with a part's range, and with metadata and tags copied
  unless the request says REPLACE. The caller needs to read the source, and is
  refused before anything says whether it exists.

  *Sub-resources.* `put-object-tagging` replaced the content with the tag XML
  and `delete-object-tagging` deleted the object. `?tagging`, `?acl` and
  `?attributes` are served, per version. A write with any other parameter is
  refused by name, on an object and on a bucket, where an unknown DELETE
  deleted the bucket.

  *Writes that should have failed.* `If-Match` and `If-None-Match` are checked
  in one step with the write or the delete. An upload over 256 MiB is refused
  where it was cut to fit. A wrong `Content-MD5` is refused. A multipart
  upload is made of the parts the client lists, where it took every part it
  had been sent.

  *On disk, with `--persist`.* Keys `a` and `a/b` cannot both be files, and the
  second was gone after a restart; so was a key too long for a file name.
  Either is now kept under a digest of its key. Writing `app` also deleted the
  older versions and the metadata of `app.v1`, which no measurement had found:
  a test of the first did.

  *And* a lifecycle filter that adds a tag or a size to a prefix is refused,
  where it would have deleted everything under the prefix; and an upload's
  tags, `Cache-Control`, `Content-Encoding`, storage class and similar headers
  are kept, so a Terraform plan after an apply is empty.

  The permission each request needs is in the checked table, from AWS's pages.
  CI copies, moves and tags with aws-cli v2.

  **Leaves out:** restore, select, torrent, rename,
  annotations and changing an object's encryption are refused by name. Legal
  hold and retention were built on 2026-12-23. An ACL
  that grants anything was refused from 2026-12-19, and is evaluated since
  2026-12-23; before that it was stored and never evaluated. A storage class and an encryption header are echoed and change
  nothing. A batch delete with an ETag per object is authorized without
  `s3:GetObject`, because S3's bodies are not read for the permission check.
  Azure's blob store was not checked for the same faults.
  What AWS answers to a copy onto itself that changes nothing (400
  `InvalidRequest`) is from memory: no page of AWS's was found that says it.

- **An expired credential stops working (2026-12-15).** Measured first, on
  the live server, which is how the size of the hole was established: an
  Azure access token whose `exp` claim read December **2016** was accepted,
  and with Owner assigned to its `oid` it authorized an ARM read byte for
  byte as a fresh one did; and `aws sts assume-role` handed back a key with
  a fifteen-minute `Expiration` that -- sent with a WRONG secret and a
  GARBAGE session token -- still reported its role from
  `get-caller-identity` and still listed S3. Both claims were issued,
  echoed and read by nothing.

  Azure now refuses a token outside its `exp`/`nbf` window with **401
  `ExpiredAuthenticationToken`** (or `InvalidAuthenticationToken` for a
  window that has not opened), naming the instant. AWS puts the deadline
  in the **session token**, `nimbus/<session>.<deadline>.<mac>`, where
  real AWS puts it, and refuses an expired one with **403
  `ExpiredTokenException`** and AWS's own sentence. The access key is
  deliberately unchanged -- still a pure function of the role's ARN -- so
  `callerForKey`, `--profile rolename` and restart survival cost nothing
  and no registry had to be reattached. The deadline is MAC'd with a
  secret derived from the process's signing key, so whoever holds a token
  cannot move it; that is the one half of an AWS credential Nimbus can
  honestly verify, because it minted the token and holds the secret.

  Both are **authentication, not authorization**: refused before any
  policy check and whether or not `--enforce-iam` is on, as a storage
  SAS's `se` and a presigned URL's deadline already were, because real
  ARM and real AWS have no mode in which an expired credential is
  honoured. GCP already did this -- its token registry reports an expired
  token as absent -- and was the template.

  Measured safe before it was built, which is what settled the design:
  with the token lifetime cut to **60 seconds** and the check on, an
  82-second `terraform apply` presented **zero** expired tokens, and `az`
  at t+80 presented a fresh one -- both clients refresh. botocore
  refreshes a refreshable credential 15 minutes before expiry and refuses
  `DurationSeconds` below 900, so it can never present an expired one
  from a refreshable source; the case this bites is a credential pasted
  into a shell's environment, which is exactly the one a learner hits.

  **Leaves out:** a Lambda's execution-role credentials and a container
  app's `getAuthToken` carry no deadline, each for a reason of its own --
  both under Known limits. Absent is not expired: a credential with no
  deadline in it has none, which is what keeps every example and every
  pre-2026-12-15 credential working. Nothing is verified about WHO a
  caller is, which is unchanged. The Azure code and status are **Nimbus's
  choices** -- checked 2026-12-15, Microsoft's Entra reference gives the
  codes for a token outside its window (AADSTS500133, AADSTS50013,
  AADSTS50173) and **no HTTP status for any of them**, and never mentions
  ARM, `management.azure.com` or either code spelling; the REST overview
  describes no error body. AWS's `ExpiredTokenException` / 403 / wording
  are sourced, from the STS CommonErrors page and botocore's own `sts`
  model on disk; the bare `ExpiredToken` that S3 is reported to send
  could NOT be sourced -- it appears in one unrelated service model in
  botocore's whole data directory -- so the sourced spelling is used on
  every service here.
- **Storage tables are saved as they change (2026-12-15).** With
  `--persist`, a table and its entities were lost unless a blob,
  container or queue write followed them: no table operation saved
  anything, while `write` had serialised `tables` and `load` had read
  them all along -- only the Save calls were missing. Measured with az
  2.90.0 before it was built, with a blob written FIRST as the control
  and the table last, which is this project's own rule that the write
  under test must be the last one: before, `az storage table list` came
  back empty after the restart and `az storage entity show` answered
  `TableNotFound` while the blob survived; after, the table, the entity,
  and an entity delete and a table delete each made as the last write all
  survive. `Store.SaveTables` is a sibling of `SaveQueues` and writes no
  blob content, because an entity insert must not rewrite every blob of
  the account.

  The same sweep -- every handler, read twice, once by the mutations it
  makes and once by the HTTP verbs it answers -- found **Set Service
  Properties** with the identical gap, and it was closed in the same
  change (`Store.SaveServiceProps`). One handler serves that document for
  all four services, so all four were lost: measured, logging set to
  `rwd` with seven days' retention read back correctly and was off again
  after a restart.

  **Leaves out:** nothing of tables' persistence; `$batch` is still not
  served (closed 2026-12-17). The sweep found no other gap -- every container, blob,
  lease, copy, snapshot and queue handler already saved, and the model
  methods on `Account`, `Container`, `Queue` and `Table` correctly do
  not, since their handlers do. The file service had no data plane to
  lose then, and a user-delegation key's secret is written when the account is
  created.

- **A key is imported, a certificate issuer is kept, and a certificate
  renews itself (2026-12-15).** Three Key Vault residuals, each refused by
  name before, and two of the refusals' stated reasons did not survive
  measurement.

  *Import.* `PUT /keys/{name}` answered 501 under a comment saying importing
  meant parsing PEM and PKCS#12. Reading one file settled it: `az keyvault
  key import` parses the PEM ITSELF (azure-cli 2.90.0,
  `command_modules/keyvault/custom.py` `import_key` calls
  `load_pem_private_key`, then `_private_rsa_key_to_jwk` or
  `_private_ec_key_to_jwk`), so what arrives is a plain JWK of base64url
  integers -- RSA n, e, d, p, q, dp, dq, qi, or EC crv, x, y, d -- which the
  standard library assembles. Proven live: an imported key's RS256 signature
  verified with `openssl dgst -verify` against the public half of the very
  PEM that was imported. `dp`, `dq` and `qi` are DERIVED rather than trusted
  and an EC public point is computed from `d`, so a client whose values
  disagreed with its own key cannot have the vault publish one public key and
  sign with another; `rsa.Validate` refuses an inconsistent key at the import
  rather than at the first signature. Success is **200**, which Microsoft's
  Import Key reference gives, not the 201 a create-shaped guess would use.

  *Issuers.* `/certificates/issuers` fell through to the certificate handler,
  so `az keyvault certificate issuer create` answered "PUT is not supported"
  and `issuer list` answered "A certificate with (name/id) ISSUERS was not
  found" -- blaming a certificate named `issuers`. azurerm's
  `azurerm_key_vault_certificate_issuer` failed the apply on the same 405.
  A record is stored metadata and needs no network, which is what makes it
  servable offline, and it now round-trips through both clients with its
  CA password write-only. Permissions are `certificatecas/write`, `/read`
  and `/delete`, DataActions, transcribed from Microsoft's page.

  *Renewal.* A certificate policy's `lifetime_actions` were stored, echoed
  back verbatim and never fired. `AutoRenew` now issues a new version of all
  three objects -- certificate, key and secret -- signed Self with a fresh
  key for the same subject, carrying the same policy so the next renewal is
  still scheduled. Triggered on `daysBeforeExpiry` or `lifetimePercentage`,
  swept every second beside the key rotation sweep.

  **Leaves out:** a certificate issued THROUGH a non-Self issuer, `storage`,
  `rng`, secret rotation and `EmailContacts` delivery -- all under
  Known limits now. BYOK, `oct`, any `*-HSM` type and
  `P-256K` are refused by name on import, as they are on create. A renewal is
  proven at a CHOSEN instant by its tests and not by a live client, and that
  is forced: no certificate a live client can create is due the moment it is
  made, so there is nothing for a live run to watch. What the live run did
  prove is the refusal below, that a valid policy round-trips and does not
  renew spuriously, and that all three features survive a `--persist`
  restart with a clean plan.

  A trigger a renewal could never satisfy is **refused at create**, naming
  both numbers. Found by measuring: `daysBeforeExpiry: 400` on a twelve-month
  certificate took it from 1 version to 6 in four seconds with az 2.90.0,
  because every renewal is also due at once -- an unbounded loop generating
  an RSA key per tick. Microsoft's pages give no bound for either trigger
  against the validity period, so the refusal and its 400 are Nimbus's
  choices, and they err toward refusing: accepting it is destructive, where
  refusing something Azure may permit is not.

- **The directory service SAS, `sr=d`.** Built 2026-12-16, the last SAS
  shape and the last of the five Azure residual jobs. It was refused by
  name until then, and the refusal was HONEST -- unlike the queue and
  table one, which blamed a missing `sr` a real token is not supposed to
  carry.

  **It is not an ADLS Gen2 feature, which is how it had been carried here
  for several milestones.** Microsoft's `sr` table says nothing about a
  hierarchical namespace in the `d` row -- the only HNS mentions on
  create-service-sas are the `e`, `o` and `p` permission letters -- and a
  real token from `az storage fs directory generate-sas` verifies against
  the ORDINARY blob string-to-sign, reproduced offline from the account
  key on 2026-12-16:

  ```
  sp|st|se|/blob/{account}/{container}/{dirpath}|si|sip|spr|sv|
    sr|sst|ses|rscc|rscd|rsce|rscl|rsct
  ```

  with no trailing slash on the resource and **`sdd` NOT among the signed
  fields**. So it is a prefix-scoped container SAS.

  *The design turns on one observation, and it corrects the handoff this
  job was split out with.* That handoff said `sdd` "cannot be trusted and
  must be checked against the path", and the check it needs is narrower
  than that: `sdd` is unsigned and does not need to be trusted, because it
  is an **input to the signed string**. The directory is reconstructed as
  the first `sdd` segments of the path the request addresses, so a client
  presenting any other depth builds a different canonical resource and
  fails the signature. Measured against the real token:

  ```
  inside   d1/d2/inside.txt     sdd=2 -> docs/d1/d2            VERIFIES
  nested   d1/d2/sub/deeper.txt sdd=2 -> docs/d1/d2            VERIFIES
  sibling  d1/d2x/sibling.txt   sdd=2 -> docs/d1/d2x           mismatch
  tampered d1/d2/inside.txt     sdd=1 -> docs/d1               mismatch
  tampered d1/d2/inside.txt     sdd=3 -> docs/d1/d2/inside.txt mismatch
  ```

  So there is no prefix matching anywhere, and the boundary between
  `d1/d2` and a sibling `d1/d2x` is **structural** rather than a
  trailing-slash convention -- which is the trap a `strings.HasPrefix`
  implementation walks into, since `d1/d2x/sibling.txt` does begin with
  `d1/d2`. A nested blob deeper down verifies, which is correct: Microsoft
  grants the directory "and any files and subdirectories within it".

  *What the signature cannot decide is refused BY NAME.* A path with fewer
  segments than the depth cannot name a directory that deep, and a
  signature mismatch there would blame the account key for what is a scope
  error. `sdd` itself is required and must be a non-negative integer --
  Microsoft's own words -- and an ABSENT one is blamed on its absence
  rather than on its format, because an absent field reported as malformed
  sends somebody to correct a value they never wrote.

  *A LISTING takes its directory from the `prefix` parameter*, because a
  container-level request carries no blob to reconstruct from. Microsoft
  grants `l` at directory scope ("the list of blobs in the directory") and
  documents no blob-endpoint form of a directory listing at all, so this
  is **Nimbus's choice**; it is tamper-proof by the same mechanism, since
  the prefix feeds the signed string. An absent or too-shallow prefix is
  refused by name, except at depth 0, where the root IS the directory the
  token names and there is nothing for a prefix to say.

  *Which letters a directory SAS may carry comes from Microsoft's Resource
  column*, and `az` independently agrees: `r a c w d l m e o p`, not
  `x y t f i`. Measured 2026-12-16 -- `az storage fs directory
  generate-sas --permissions rwdltf` is refused CLIENT-side, naming
  exactly "(a)dd (c)reate (d)elete (e)xecute (l)ist (m)ove (o)wnership
  (p)ermissions (r)ead (w)rite". Of the five it may not carry, Nimbus
  serves the tag operations (`t`) and Find Blobs by Tags (`f`), so those
  two are refused at directory scope whatever the token carries.

  **Proven live** with a real az-minted token: a read inside the directory
  and a nested one answer 200, the sibling directory and another directory
  at the same depth are refused, a one-segment blob is refused naming the
  depth, a tampered `sdd` is refused in both directions, a removed `sdd`
  is refused naming the field, and a list with `prefix=d1/d2/` returns
  exactly the two blobs in the directory and nothing else. Two cases az
  cannot mint -- a token carrying `t`/`f`, and a depth-0 token -- were
  signed by hand from the account key: the first is refused naming the
  letter and Microsoft's table, the second reads the whole container and
  is refused `list containers` as account-level. Everything again after a
  `--persist` restart, with the controls unchanged: blob, container and
  account SAS, the `f` letter for Find Blobs by Tags, and `x-ms-if-tags`
  still needing `t` in addition.

  **Leaves out (closed 2026-12-19, when the endpoint and real directories
  were built):** the ADLS endpoint itself. `{account}.dfs.{suffix}` maps
  to no storage service at all -- measured 2026-12-16, it falls through to
  ARM and answers `InvalidResourceType` -- so a directory SAS can only
  ever arrive on the blob endpoint, which is where every client that
  mints one would NOT send it. Nimbus also has no directories, so
  "directory" is a name-prefix convention over a flat key space; that is
  the one place this diverges from ADLS, where a directory is a real
  object, and it is why a blob named exactly `d1/d2` is reachable with a
  token scoped to that directory (its path reconstructs to the signed
  resource, so the signature already says yes). Stated rather than
  refused, since refusing it would refuse a request whose signature
  verifies for the exact path its holder signed for.

- **The ACCOUNT SAS on queue and table.** Built 2026-12-16, from the one
  defect the Windows end-to-end test left open -- and it was four defects
  rather than one, with two more in the same sweep. Each was measured live
  with az-minted tokens before anything was changed, and the blob control
  answering 200 to the identical token shape is what made the first one
  findable.

  1. **The layout switch was ordered wrongly.** `case svc == ServiceQueue
     || svc == ServiceTable` sat above `case hasAcct`, so a queue or table
     token with `ss`/`srt` and no `sr` never reached the account branch and
     was judged against the service layout: 403 `AuthenticationFailed`
     naming `Layout queue/2015-04-05`. That case's own comment said the
     account case was above it; only the both-fields refusal was.
  2. **`sasForbidden` refused an account SAS too.** Microsoft's "a service
     SAS can't grant access to" list was expressed as a permission set no
     token can hold, and `checkPermission` refused it without regard to the
     token's KIND -- so an account SAS, which may do every one of them, was
     refused by a message reading "Use an account SAS". `sasOp` carries
     `serviceCannot` now, with the real letter and resource type beside it,
     and the refusal fires only when `kind != sasAccount`. A user
     delegation SAS counts as a service SAS there: Microsoft, on
     create-account-sas, "All of the operations available via a service or
     user delegation SAS are also available via an account SAS" -- the
     availability runs one way.
  3. **Every queue and table operation carried resource type `'c'`.** Only
     an account SAS reads the level, so nothing had ever exercised it. The
     letters and levels now come from create-account-sas's own
     per-operation tables (fetched 2026-12-16), which that page introduces
     as "the various APIs for each service and the signed resource types
     and signed permissions that are supported for each operation". The row
     a guess gets wrong: **"Query Tables | Table (t) | Container (c) | List
     (l)"** -- container level, where List Queues and List Containers are
     both service level.
  4. **Get and Set Service Properties were unclassifiable on both
     services**, so the document Nimbus serves for all four was reachable
     by no SAS at all, where the blob classifier has had a
     `restype == "service"` case since it was written. A documented
     CONFLICT, and the choice is stated: the operation's own REST page says
     only "Only the storage account owner may call this operation" and has
     no SAS section, while create-account-sas tabulates "Get Queue Service
     Properties | Queue (q) | Service (s) | Read (r)". The queue page
     carries one sentence where the blob page carries a full Authorization
     section with RBAC and SAS subsections, so it is read as stale and the
     page specifically about the account SAS wins -- which is what the blob
     classifier already did with those same two sources. Marked
     `serviceCannot`, so the owner-only reading still holds for a service
     or delegation SAS.

  Two more from the sweep. **Create Container took `c` alone** where
  Microsoft's row reads "Create(c) or Write (w)", so an account SAS minted
  with `--permissions w` was refused "create container needs c (create)";
  Create Queue and Create Table had the same under-grant. And **Lease
  Container was unclassifiable**, so it was refused to every SAS including
  the account one -- "Lease Container | Blob (b) | Container (c) | Write
  (w) or Delete (d)", with `serviceCannot` because the service-SAS list
  says "Containers can't be leased".

  Seventeen injections, each confirmed in effect by the old text's ABSENCE
  before the run, all biting. Proven live on all three services: the eight
  calls that were 403 answer 200, create and delete a queue and a table,
  set queue metadata, clear a queue and lease a container all succeed under
  an account SAS, and the controls are unchanged -- a blob service SAS
  still cannot lease a container (403, naming it), `ss=b` on the queue
  endpoint is `AuthorizationServiceMismatch`, each of `srt=s`, `srt=c` and
  `srt=o` refuses the two levels that are not its own, and put, get,
  snapshot, list and delete through a container SAS are byte-for-byte what
  they were.

  **Leaves out:** Get Queue Service Stats and Get Table Service Stats,
  which Nimbus does not serve, so there is nothing for a token to reach.
  Two residuals the sweep turned up are under Intake rather than here,
  both because they change behaviour outside what this job approved: a
  blob LEASE is still unclassifiable for a SAS, and a blob service SAS can
  still create and delete a container and read and write its metadata,
  which Microsoft's list forbids. Microsoft's row for Lease Blob reads
  "Write (w) or Delete (d)" and Nimbus keeps `w`, a stated divergence
  rather than a silent one. Both residuals were closed later the same day, the
  lease letters included (above).

- **The queue and table service SAS.** Built 2026-12-15, the last of the
  five Azure residual jobs. Both were refused wholesale until then, and the
  refusal was MISLEADING rather than merely absent: a real queue or table
  service SAS carries **no `sr` at all**, so Nimbus answered "SAS token has
  neither a signed resource (sr) nor account fields (ss/srt)" — blaming a
  field the token is not supposed to have, with the gate that names the real
  reason never reached. Measured against a live server with az 2.90.0 before
  anything was changed.

  *The layouts were settled by ORACLE before a line was written*,
  reproducing each real signature offline from the account key and trying
  the documented candidates in turn. Two independent clients agree on each,
  at two different service versions apiece — four client/version pairs for
  two layouts:

  ```
  QUEUE   8 fields, no trailing newline
          sp|st|se|/queue/{account}/{queue}|si|sip|spr|sv
          az 2026-04-06 · azure-storage-queue 12.18.1 2026-10-06
  TABLE  12 fields, no trailing newline
          sp|st|se|/table/{account}/{table}|si|sip|spr|sv|spk|srk|epk|erk
          az 2019-02-02 · azure-data-tables 12.7.0 2019-02-02
  ```

  So neither takes the `sr`/`sst`/`ses` fields or the five response-header
  overrides the blob layout carries, and the table's four key-range fields
  are present **even when unset** — Microsoft: "String-to-sign for a table
  must include the additional parameters, even if they're empty strings."
  The table name is lower-cased in the canonical resource, which the page
  states.

  *The letters are PER SERVICE and share nothing, because the same letter
  means different things.* `p` is Process on a queue (get and delete
  messages) and Permissions on a blob; `r` is Query on a table and Read on a
  blob. A single table keyed by letter would have to pick one meaning and
  would be wrong on the other service — the CloudWatch-tag trap, where two
  vocabularies describe one idea and each is invisible to the other's
  client. Queue: `r` read and peek, `a` add, `u` update, `p` process.
  Table: `r` query, `a` add, `u` update, `d` delete. A PEEK is `r` and a GET
  is `p`, separated by one query parameter — reading them alike would let a
  token with `r` alone dequeue.

  *Microsoft's "can't grant access to" list is enforced*, verbatim:
  containers, queues and tables cannot be created, deleted or listed, a
  queue cannot be cleared and its metadata cannot be written. Expressed as a
  permission set no token can hold, so one check covers the whole list and
  nothing has to remember a second branch; the refusal quotes the list.

  *The table KEY RANGES are the table SAS's own mechanism and have no
  equivalent on any other service*, and both halves are enforced as
  Microsoft describes them: "Table queries return only results that are
  within the range, and attempts to use the shared access signature to add,
  update, or delete entities outside this range will fail." A named entity
  outside the range is 403; a QUERY answers 200 with fewer rows, because a
  query names no entity to refuse and refusing it would error where the page
  says it should succeed. Filtering the query is the half that is easy to
  skip and silently wrong — a token scoped to one partition would otherwise
  read the whole table with nothing failing anywhere. The comparison is
  Microsoft's own constraint table, so a range naming only the partition
  keys bounds the partition and says nothing about the row, and both ends
  are inclusive.

  Two halves cannot be decided where the token is: an INSERT names its
  entity in the body, which only the handler has decoded, and a query names
  none at all. The range rides on the request's context from the one place
  that has the token to the one place that has the entities, and a token
  with no range puts nothing there, so every other path is unchanged.

  *`si` is refused by name on a queue, and was on a table until Set Table
  ACL was served on 2026-12-20, and Set Queue ACL on 2026-12-22.* Nimbus
  served neither ACL when this was built, so a policy could never have been
  created for a token to name.
  Refused rather than resolved to nothing, because a policy that resolved to
  nothing would silently supply no permissions and a token that deliberately
  omits `sp` because its policy carries it would read as granting nothing,
  which is a refusal whose reason points nowhere.

  **Proven live** on 2026-12-15 with real az-minted tokens and both SDKs:
  `r` reads queue metadata and peeks while `a` cannot and `r` cannot
  dequeue; `p` dequeues; no combination of letters deletes or clears a
  queue; `r` queries a table and `a` cannot; a ranged token's query returns
  exactly the two in-range rows out of five, with `a/0` below `srk`, `m/6`
  above `erk` and `z/9` outside all refused, and an out-of-range insert
  refused through the SDK; 13/13 assertions through azure-storage-queue
  12.18.1 and azure-data-tables 12.7.0; everything again after a `--persist`
  restart; and the controls unchanged — blob, container and account SAS, the
  `f` letter for Find Blobs by Tags, and `x-ms-if-tags` still needing `t` in
  addition.

  **Leaves out:** `sr=d`, still refused by name and now measured (built
  2026-12-16).
  The FILE service, which had no SAS because it had no operations to
  authorize (both built 2026-12-19). **Update Message was
  classified and not served** (built 2026-12-22): `PUT /{queue}/messages/{id}`
  answered 400, so the letters (`u` with `p` in addition) were asserted
  against the classifier rather than through a request. It was classified
  anyway because the classifier fails closed, so an Update Message added
  later would otherwise be refused to everybody — the shape this project
  has now hit three times. A queue or table token used on the wrong queue or
  table fails the SIGNATURE rather than a scope check, which is correct and
  is the same limit `sr=b` has: the only evidence of the intended scope is
  the signature that just failed.
- **The TagsPredicate parser, and Find Blobs by Tags.** Built 2026-12-15,
  the half that was split out of blob tags the same morning. `x-ms-if-tags`
  and `x-ms-source-if-tags` are PARSED AND EVALUATED now, on every one of
  the twenty operations Microsoft lists them for, and `az storage blob
  filter` and `find_blobs_by_tags` answer.

  *TWO GRAMMARS, and Microsoft says so outright.* On the find-blobs guide,
  verbatim: "There are two additional operators, not equal and logical or,
  that are allowed in the conditional `x-ms-if-tags` header for blob
  operations but do not exist in the `Find Blobs by Tags` operation." So
  the header takes `=`, `<>`, `>`, `>=`, `<`, `<=`, `AND` and `OR` with
  parentheses and "at most 10 logical operations", while the `where`
  parameter takes neither `<>` nor `OR` and adds `@container`. The filter
  dialect **refuses its two missing operators by name** rather than
  accepting them, because accepting one would make an expression that
  works against Nimbus fail against real Azure -- the one direction this
  emulator must not fail in. One parser, two dialects; the previous entry's
  claim that a single grammar covered both is corrected there.

  *A container-level route Microsoft's REST page does not document.* The
  page gives one URI, the account-level `GET /?comp=blobs&where=`.
  Measured with az 2.90.0 and azure-storage-blob 12.31.1: `az storage blob
  filter -c docs` and `ContainerClient.find_blobs_by_tags` both send `GET
  /docs?restype=container&comp=blobs&where=`. Real clients are the spec, so
  both are served. The response SHAPE is pinned by the SDK's own generated
  model rather than by the page -- `FilterBlobSegment` declares
  `ServiceEndpoint` as an attribute, then `Where`, `Blobs` (wrapped, items
  named `Blob`) and `NextMarker`, with the first three required in its
  validation -- because the model is what will refuse a document.

  *Three things Microsoft states nowhere, each Nimbus's and said so.*
  **Precedence**: `AND` binds tighter than `OR`, which is the SQL subset
  the page claims to be; it gives no precedence at all, only that
  parentheses "control canonical order of operation". A flat left-to-right
  fold computes `(A OR B) AND C` where SQL computes `A OR (B AND C)`, and
  this project has already shipped that bug twice, in DynamoDB's condition
  parser and CloudWatch's filter patterns. **An absent tag**: every
  comparison against a tag the blob does not carry is false, `<>` included
  -- SQL's three-valued UNKNOWN collapsed to false, and what "the predicate
  evaluates to true against the blob's tags" reads as; reading `<>` as true
  would make a predicate ABOUT a tag match a blob that has never heard of
  it. **The codes**: 412 `ConditionNotMet` for an unmet predicate, which is
  what every other conditional header here already answers, and 400
  `InvalidHeaderValue` for a header that cannot be parsed against 400
  `InvalidQueryParameterValue` for a `where` that cannot -- the same split
  as `InvalidXmlDocument` against `InvalidInput` on Set Blob Tags, because
  a person sent to look at the wrong thing loses the afternoon.

  *The tags permission is required IN ADDITION, which is the first AND in
  the SAS classifier.* Microsoft: "The caller must have permission to read
  the tags on a blob to use the `x-ms-if-tags` or `x-ms-source-if-tags`
  conditional headers." So a token holding `r` may read a blob and may not
  read it only-if its tags match, and the refusal says "also needs t" apart
  from "needs t" -- the first means the operation is wrong for this token,
  the second that the operation is permitted and the condition on it is
  not. Not a technicality: the condition's OUTCOME discloses the tags, so a
  caller who may not read them could otherwise learn them a comparison at a
  time by watching which predicates answer 412. Find needs `f` on both
  routes ("Find Blobs by Tags | Blob (b) | Service (s) | Filter (f)", and
  "The blob list (`i`) permission isn't enough").

  *A snapshot is judged by its OWN tags* on a `?snapshot=` request, and is
  never a find result -- "those tags aren't passed to the blob index
  engine". The test for that had to be rewritten before it could see the
  fault: a snapshot keeps its base's name, so a walk that included one
  produced a key the base had already consumed and the paging marker
  dropped it. Measured as no teeth, then made discriminating by retagging
  the base after the snapshot was taken.

  **Proven live** on 2026-12-15: az filtering across containers, through
  the undocumented container route, with `@container` and with a range, and
  refusing `OR`, `<>`, a same-sided range pair and an unparseable
  expression, each 400 `InvalidQueryParameterValue`; 11/11 assertions
  through azure-storage-blob 12.31.1, including that only the MATCHED tags
  come back and that a forbidden write leaves the bytes untouched; real
  az-minted SAS tokens showing `sp=r` reading a blob and refused a tag
  condition naming the additional letter, `sp=rt` deciding it 200/412, `t`
  alone still unable to read, and an account SAS with `f` finding where one
  with `l` is refused; a `--persist` restart with both filters answering;
  and `examples/terraform/azure-storage` and `azure-storage-sas` each
  applying, planning clean and destroying.

  **Leaves out:** `NOT`, which neither surface has. The index is
  IMMEDIATE where Microsoft's is "eventually consistent", which is the
  prompter direction and a Known limit. The RBAC data action
  `.../blobs/filter/action` is enforced since 2026-12-19. Microsoft's
  "Same sided range operations on the same key are invalid" is enforced for
  the filter and not the header, because only the find-blobs page states
  it.
- **Blob tags, tiers, and the three condition families that were ignored
  (2026-12-15).** Six blob residuals, measured first with the real Python
  SDK because the `storage-blob-preview` extension alters `az storage blob
  tag` and `set-tier`. They divided cleanly: three were SILENTLY ignored,
  which is the shape where the client asks for one thing and gets another
  with nothing failing, and two were refused with a code that blamed the
  URI.

  *Ignored.* **Snapshot Blob**'s four conditional headers: measured,
  `create_snapshot` with a deliberately wrong ETag and `IfNotModified`
  took a snapshot anyway. **The page sequence-number conditions**:
  `upload_page(if_sequence_number_lt=0)` wrote the page on a blob whose
  number was 0, and `set_sequence_number("update", 5)` answered OK and
  read back `None` -- the counter had existed since page blobs did, was
  reported on exactly one response (Put Page's, which no read ever sees),
  and was consulted by nothing. **Copy Blob**'s four `x-ms-source-if-*`
  headers: a copy asking for the bytes only if the source was unchanged
  took them regardless. All three are honoured now, each with Microsoft's
  own status: 412 `ConditionNotMet` for the first and third (every failure
  on Snapshot Blob is 412, If-None-Match included, because a snapshot is a
  write), and 412 `SequenceNumberConditionNotMet` for the second, which is
  the one error Microsoft's Put Page page gives for all three of `le`,
  `lt` and `eq`. Set Sequence Number rides on Set Blob Properties and
  stores `update`, `increment` and `max`.

  *Refused with the wrong code.* **Set Blob Tier** and **Set Blob Tags**
  both answered 400 `InvalidUri` "Unsupported blob operation", and **Get
  Blob Tags** CRASHED the SDK with a `DeserializationError` -- worse than
  a refusal, because a client cannot catch what it cannot recognise. Both
  work now: `PUT ?comp=tier` answers 200 and stores a tier, with the
  documented set for a general purpose v2 account (Hot, Cool, Cold, Smart,
  Archive) and the premium page tiers refused by name; `PUT ?comp=tags`
  answers 204 and `GET ?comp=tags` 200, with Microsoft's limits enforced
  (10 tags, keys 1-128 and values 0-256 characters, the documented
  character set). Neither touches the ETag or Last-Modified, which
  Microsoft states for both.

  *What the tier DOES is bookkeeping, stated rather than hidden:* it is
  stored and reported, and offline there is no archive, no rehydration,
  no latency and no cost -- so the 202 and the 409s real Azure answers for
  a transition out of Archive never arise and every tier change is 200. A
  SNAPSHOT can be tiered, which is the one place Nimbus's "a snapshot is
  read-only" refusal diverged from Microsoft's own page ("Setting a tier
  on a snapshot is allowed as of REST version 2019-12-12"); it carries its
  own tier, so tiering one does not tier the base. Set Blob Tier is also
  the one blob write EXEMPT from the leased-write check, because
  Microsoft's page lists no `x-ms-lease-id` for it at all where Set Blob
  Tags requires one.

  *Two faults the residuals did not name, found by sweeping the family.*
  **List Blobs reported `AccessTier: "Hot"` and `LeaseStatus: unlocked` /
  `LeaseState: available` as CONSTANTS**, so two reads of one blob
  disagreed: `az storage blob show` said locked and the listing beside it
  said available, and every blob claimed a tier nobody had set. List
  Containers had the same two lease constants. Both listings read the real
  values now, and report `LeaseDuration` as well, which neither sent.
  **`x-ms-blob-content-length` on a block blob was ignored** where
  Microsoft states "Setting this property for a block blob or an append
  blob returns status code 400 (Bad Request)".

  *A copy does not inherit the source's tags or its tier*, which had to be
  undone deliberately because Nimbus copies with `cloneBlob`. Microsoft is
  explicit about both: "Tags are not copied from the copy source", and
  "overwriting the destination blob will inherit the tier from the
  destination if `x-ms-access-tier` is not provided". `x-ms-tags`, a
  query-string-encoded set rather than the XML the body uses, is the only
  way to give a copy any, and it is held to the same limits.

  *`x-ms-if-tags` is REFUSED by name rather than ignored*, on every
  operation Microsoft lists it for, with 400 `UnsupportedHeader`. Measured
  ignored on an upload, a download and a get-properties, each carrying a
  predicate that could not possibly hold. A refusal is something a person
  can read, and an ignored condition is not. **Superseded the same day**:
  the predicate is parsed and evaluated now, so the header DECIDES -- see
  the TagsPredicate entry below, which also corrects this entry's claim
  that one grammar covers both surfaces.

  Tags and tiers persist, each written as the LAST operation before the
  restart as this project's own rule requires, and a blob with neither
  writes no such key, so a manifest from before this change loads
  unchanged. A snapshot carries its own tier across a restart.

  *A new operation no classifier names is refused to everybody*, which is
  this project's own rule and bit immediately: a SAS could not reach Set
  Blob Tier or either tags operation at all until `blobSASOperation` named
  them, because the classifier fails closed. The letters are Microsoft's
  where it states them -- the service-SAS table gives "Tags | t | Blob |
  2019-12-12 and later | Read or write the tags on a blob", so ONE letter
  covers both directions and a token holding `rw` cannot touch tags while
  one holding `t` can do nothing else, the same asymmetry the ADD
  permission has. For **Set Blob Tier** the table states no letter at all
  (`w` is "content, properties, metadata, or block list", and a tier is
  none of those), so `w` is Nimbus's choice and the stricter of the two
  readings: a read-only token must not be able to move a blob to Archive.

  Proven live: 29 assertions through azure-storage-blob 12.31.1 against a
  scratch `--persist` server, all passing; `az storage blob tag set/list`
  and `az storage blob set-tier --tier Cold` reading back correctly; the
  two refusals no client wraps (Set Sequence Number on a block blob,
  `increment` with a value) through curl with an az-generated SAS; the
  tier and the per-snapshot tier read back through az after a restart; and
  `examples/terraform/azure-storage` and `azure-storage-sas` each applying,
  planning clean and destroying.

  **Leaves out:** the TagsPredicate parser and Find Blobs by Tags, both
  built later the same day (see below); soft delete and versioning, cross-account Copy Blob
  and the From-URL operations, each built on 2026-12-19; and an asynchronous
  Copy Blob. `x-ms-rehydrate-priority` is accepted and means nothing, because
  there is no rehydration to prioritise.

- **`nimbus env azure --storage-account` printed a connection string the
  shell took apart (2026-12-15).** An adjacent fix, found while measuring
  the blob residuals. The string contains SEMICOLONS and was printed bare,
  so `eval "$(nimbus env azure --storage-account st)"` left
  `AZURE_STORAGE_CONNECTION_STRING` holding only
  `DefaultEndpointsProtocol=https` and set `AccountName`, **`AccountKey`**
  and the three endpoints as stray shell variables of their own -- every
  `az storage` command afterwards failed to authenticate, with nothing
  naming the quoting, and an account key ended up somewhere nobody expects
  one. The values are single-quoted now (single rather than double,
  because a `$` or a backtick in a key would still be expanded inside
  double quotes). The Windows branch was never affected: PowerShell's
  double quotes already pass a semicolon through. The test drives a real
  `sh` with the output of `envScript`, not of `shellQuote` -- a
  teeth-check showed that calling the quoting function directly proved the
  function and not the WIRING, which is this repo's "unit-tested and
  called by nobody" trap.

### Known limits

- **`x-ms-tags`'s own SIZE limit is not enforced, because Microsoft's
  pages disagree about it by a factor of eight.** Read 2026-12-16, Put
  Blob says the header "may contain up to 2kb of tags", Put Block List
  and Put Blob From URL say "up to 2 KiB", and Copy Blob and Copy Blob
  From URL both say "up to 2 kilobits" -- 256 bytes, which contradicts
  the other three. The per-tag limits ARE enforced (10 tags, keys 1-128
  and values 0-256 characters, as Set Blob Tags documents), and ten tags
  at those maxima come to 3840 bytes, so a set can pass them and exceed
  every reading of the size one. Guessing which number is real risks
  refusing a tag set real Azure accepts, which is the
  works-locally-fails-in-production rule inverted and the one direction
  this emulator must not invent; accepting slightly too much is the
  harmless side. Stated here rather than hidden in the parser.

- **The blob index is IMMEDIATE, where real Azure's is eventually
  consistent.** Microsoft: "The secondary index that `Find Blobs by Tags`
  uses is eventually consistent. Updates to blob tags via `Set Blob Tags`
  might not be immediately visible to `Find Blobs by Tags` operations."
  There is no index in Nimbus -- `where` walks the blobs -- so a tag set a
  moment ago is found at once, and no amount of waiting changes an answer.
  The prompter direction, and the same choice the DynamoDB TTL sweep and
  Key Vault's stored access policies already make: anything correct
  against an eventually consistent index is correct against an immediate
  one, where the reverse is not true. What it costs is that a client
  written to RETRY a find until its tags appear cannot be observed
  retrying here, so a bug in that retry stays hidden -- stated rather than
  discovered. `NOT` is absent from both grammars because it is absent from
  both of Microsoft's, and the RBAC data action
  `Microsoft.Storage/.../blobs/filter/action` decides for a bearer token
  under `--enforce-iam` since 2026-12-19; Shared Key carries no principal
  to judge.
- **`az resource show --ids` cannot read a management group, and the
  fault is the client.** Measured with az 2.90.0 on 2026-12-06: `az
  resource show --ids /providers/Microsoft.Management/managementGroups/mg1`
  fails `argument --ids: invalid ResourceId value` before any request,
  because `azure.mgmt.core.tools` validates ids against a pattern that
  requires `/subscriptions/`. Its version resolver also reads the
  subscription's provider list, so no version Nimbus lists would be read;
  none is. `az account management-group show` works.
- **The `storage-blob-preview` az extension cannot drive Nimbus's blob data
  plane, and the fault is the extension.** Measured with 1.0.0b3 on az
  2.90.0 (2026-12-03): without a key it fails to fetch one ("'method' object
  is not subscriptable") and sends the request with NO credentials, which
  Nimbus correctly refuses (403, anonymous delete); with `--account-key` it
  fails before sending ("Unable to determine account name for shared key
  credential") -- the same `.blob.core.` host parsing that breaks
  `generate-sas --as-user`. `az extension remove -n storage-blob-preview`.

  **Narrowed on 2026-12-15**, with the extension still installed: `az
  storage blob tag set`, `tag list` and `set-tier --tier Cold` all work
  and read back correctly once the server answers those operations, so the
  extension does not break them -- what had made them look broken was
  Nimbus's own 400. `az storage blob filter` (Find Blobs by Tags) works
  through the extension too, measured the same day once the server answered
  it. The measured failures above are
  about `generate-sas` and an unauthenticated request, and they stand.
- **Which roles exist is a curation, and nothing detects a provider changing
  one.** Any role not in a catalogue REFUSES and names itself. Those that are
  match the provider's page, as read on 2026-12-12, for every permission
  Nimbus asks for (Shipped, the permissions audit); a tested table per cloud
  holds what was read. They are transcriptions, so they go stale when a cloud
  revises a role. Deliberate differences and the checks that do not exist
  (`iam:PassRole`, `actAs`, subnet use) are in `docs/IAM.md`.
- **An instance is a container, with everything that implies.** No kernel of
  its own, no block device, no systemd, no cloud-init and no guest agent, so
  anything needing one does not work. Instance types are recorded and nothing
  limits CPU or memory to match: a `t3.micro` has whatever the machine has.
  There are no EBS volumes, managed disks or persistent disks — the root
  filesystem is the container's and it survives a stop/start, which is as far
  as it goes.
- **Cloud Routers and their NAT configuration round-trip as state and
  nothing routes.** The same is true of every other GCP networking object
  that implies traffic handling.
- **EKS node groups are still k3s agent containers, not instances.** They do
  not appear in `DescribeInstances`, so a cluster's nodes and an account's
  instances are two separate worlds. A group's size, labels and taints decide
  since 2026-12-23; a launch template and SSH access are refused. NAT gateways are recorded but nothing
  routes. IAM itself IS enforced now, behind `--enforce-iam`, and so is EKS's
  own in-cluster authorization since access entries (Shipped, 2026-12-03).
- **A presigned URL's signature is not verified, though its expiry and its
  identity now are.** An expired URL is refused with S3's own `AccessDenied`
  / "Request has expired", in both the SigV2 form `aws s3 presign` emits by
  default and the SigV4 form, and the key in the URL names the principal
  whose permissions are checked. The signature itself cannot be recomputed:
  base credentials here have no secret at all. A key minted by
  `sts:AssumeRole` does have a derived one, so those alone could be
  verified, and deliberately are not — verifying one form and not the other
  would make a failure mean two different things.
- **A run from before this was built replays without its baseline.** The
  journal is told what already exists only from the first restart that
  writes a snapshot, so runs recorded before that one still begin from an
  empty world and end with fewer resources than are live. Nothing can
  recover what was never recorded; new runs are complete.
- **The Kubernetes view has been checked against the fixture and a real
  cluster on each of the three clouds**, including a workload in a namespace
  of its own. What it has not been checked against is a big cluster: the
  layout is untested beyond a handful of objects, and nothing paginates.
- **A mid-apply restart fails the apply.** Terraform polls while the port is
  closed and azurerm reports `unimplemented polling status "Unknown"`. Nothing
  Nimbus returns can change that — the request never arrives. Surviving it
  would mean holding the listener open across a restart, which is a much
  bigger change than it is worth today.
- **`examples/multicloud` is not in CI** -- deliberately: it wants Docker
  for three k3s clusters at once, a heavy job of exactly the kind nobody
  then looks at. It is verified on the owner's machine instead -- twelve
  resources across three clouds in one process with `--enforce-iam` ON,
  applying, planning clean, destroying and leaving no containers, which is
  the strongest evidence that turning enforcement on costs nothing. The
  flag-off path for four examples across the same three clouds IS in CI.
  (Moved here from "Left to confirm" in Milestone 28; it was never in
  doubt, only unfiled.)
- **The Docker-stopped path is only unit-tested** -- deliberately:
  stopping Docker Desktop mid-session would disrupt the machine, so the ARM
  error and feed note are covered by a test against the Fake rather than by
  pulling the plug. (Moved here from "Left to confirm" in Milestone 28.)
- **Key Vault refuses the HSM-backed key types, and there is no honest
  alternative.** `RSA-HSM`, `EC-HSM`, `OCT` and `OCT-HSM` are refused by
  name at `keys.go:225-229`, with the reason in the refusal itself: a key
  that claimed to be HSM-backed and was not would misrepresent where its
  private half lives, which is the one thing this service is about.
  Nimbus has no hardware module and emulating one would be emulating the
  claim rather than the thing. Decided on 2026-12-08 rather than left in
  Intake; nothing is waiting to be built.
- **P-256K (secp256k1) is refused because the standard library has no
  such curve.** `keystore.go:293-295` says so. This is the stdlib-only
  ground rule, not effort -- the same blocker that closed `registry:2`'s
  bcrypt htpasswd route in 0.25.0, by deciding. Writing the curve by hand
  is possible and would be this project's first hand-rolled cryptographic
  primitive, for a curve no client here uses, so it is a cost out of all
  proportion to the gap. Decided on 2026-12-08.
- **SAS layouts older than the ones a real client signs are refused, and
  the blocker is an oracle rather than effort.** Service versions before
  2015-04-05 (`sas.go:218-220`) and user-delegation versions before
  2026-04-06 (`delegation.go:282-285`) each sign fewer fields, and every
  layout Nimbus does implement was settled by reproducing a real client's
  token byte for byte. No client here produces an older one, so there is
  nothing to check a guess against -- and a signature layout that is
  nearly right fails as an authentication error explaining nothing, which
  is the worst shape a guess can take here. One entry for both because
  they share one version ladder: evidence for either would likely cover
  the other. Decided on 2026-12-08. If a client that emits one ever turns
  up, its token is the oracle and each layout is about a 0.25 job.
- **AmazonEKSClusterInsightsPolicy is refused when it is associated.** AWS
  names it, gives its ARN and describes it in PROSE -- "Node Access",
  "DaemonSet Access" -- and publishes no permission table for it, where the
  other six have one. Deriving apiGroups, resources and verbs from two
  bullet points would be a guess dressed as a transcription, and an access
  policy that grants the wrong set is worse than one refused by name, which
  is what an unknown ARN already gets. AmazonEKSAdminViewPolicy and
  AmazonEKSHybridPolicy were in this gap until 2026-12-08 and are
  transcribed, because their tables are published. Decided on 2026-12-08.
  Conditional: if AWS publishes the table, it is one entry in
  `eksAccessPolicies` and about a 0.1 job.
- **Access entry types other than STANDARD are refused when they are
  created.** `EC2_LINUX`, `EC2_WINDOWS`, `FARGATE_LINUX` and
  `HYBRID_LINUX` exist so that a node's role gets the bootstrap groups
  (`system:bootstrappers`, `system:nodes`) automatically, and the
  measurement report sized this as a table of type -> implied groups.
  Measured on 2026-12-09, that table could never decide anything: a Nimbus
  EKS cluster's nodes are k3s agents that join with `K3S_TOKEN`
  (`internal/engines/k3s/scale.go`), so no node ever presents an IAM token,
  the token webhook never reviews one, and an implied node group would be
  granted to a principal nothing uses. That is configuration which reads
  as working and decides nothing -- the shape the 2026-12-09 enforcement
  pass existed to remove -- so building it would have been a regression
  dressed as a feature. `FARGATE_LINUX` is the same: Nimbus runs Fargate
  profiles since 2026-12-23, and their node joins the same way.
  `HYBRID_LINUX` names hybrid nodes, which it does not run. The existing refusal already says why.
  Decided on 2026-12-09. Conditional: if Nimbus ever runs nodes that
  authenticate as an IAM principal, the table is about a 0.25 job.
- **A Lambda's execution-role credentials carry no deadline, and a
  container app's `getAuthToken` carries none either.** Both are the
  exception to "an expired credential stops working" (Shipped,
  2026-12-15), and for different reasons. A Lambda's go into the
  container's environment at `docker run`, and Docker cannot change a
  running container's environment -- the fact GCE boot scripts already
  paid for. Real Lambda refreshes them in place; Nimbus cannot, so a
  deadline would stop a function that merely stayed up, with no way at
  all to recover, which is worse than a credential outliving its stated
  life. The container app token's expiry is in the ARM reply rather than
  in the token, which is a bare HMAC, and `az` fetches a fresh one on
  every command, so nothing ever holds a stale one. Both are pinned by
  tests so neither closes by accident.
- **A forged credential is still accepted, and only the deadline is
  checked.** Nimbus signs its Azure tokens with the literal string
  `nimbus-local-unsigned` and derives every AWS access key from a role's
  ARN, so a client can mint itself a fresh `exp` or compute somebody
  else's key. That is the standing bargain -- the credential IS the claim
  of identity -- and it is why expiry is the only half that could be
  enforced: the deadline rides in a token Nimbus issued and MAC'd, so it
  can be verified, while an identity claim cannot. The same asymmetry
  already governs a presigned URL, whose expiry is enforced and whose
  signature is not.

- **Key Vault's vault-managed storage accounts are not served, and
  Microsoft deprecated the feature.** `/storage` answers 501 by name. The az
  command group is GONE in az 2.90.0 (`az keyvault storage` is "misspelled or
  not recognized"), and Microsoft's Key Vault What's New page says so in its
  own words: "Managed storage account keys (deprecated) ... This feature is
  now deprecated; use Microsoft Entra ID authorization for Azure Storage
  instead" -- no retirement date given, read 2026-12-15. One client still
  offers it: `azurerm_key_vault_managed_storage_account` exists, and its
  presence check hits the 501 and FAILS the apply, measured. Building a record
  that never regenerates a key would be the "accepted and inert" state this
  project keeps finding, for a feature Microsoft says not to use.
- **`POST /rng` is not served.** It answers 501 by name. Microsoft's Get
  Random Bytes reference describes it as getting bytes "from a managed HSM"
  and samples a `managedhsm.azure.net` host, and the Microsoft.KeyVault
  permissions table has **no row for it at all** (read 2026-12-15, and again on
  2026-12-24). This entry said that az has no command for it, which is wrong:
  az 2.90.0 has `az keyvault key random --hsm-name`, for a Managed HSM alone.
  Nimbus has none and refuses to make one by name, so there is nothing to ask.
- **Secrets do not rotate, because Key Vault has no endpoint for it.** Keys
  have `/keys/{name}/rotationpolicy`; `azure-keyvault-secrets` in az 2.90.0
  mentions rotation nowhere, and Azure's own secret-rotation tutorial (read
  2026-12-15) implements it with "a function that's triggered by an Azure
  Event Grid notification" -- Key Vault publishes a "near expiry" event and
  somebody else's code writes the new version. There is nothing on the
  service to emulate. Since 2026-12-18 the other half exists: Key Vault's
  `SecretNearExpiry` is delivered through Event Grid to a storage queue, so
  Microsoft's pattern runs with a queue-triggered function in place of the
  Event Grid-triggered one (see Shipped). Read again on 2026-12-24:
  Microsoft's autorotation page still gives keys a policy and secrets a
  function.
- **A certificate policy's `EmailContacts` sends no mail.** It is EMAIL, not
  an Event Grid event: Microsoft's renew-certificate page (read 2026-12-17)
  says certificate contacts "contain contact information to send
  notifications triggered by certificate lifetime events", and
  `CertificateNearExpiry` is raised thirty days out whatever the policy says.
  Nimbus sends no mail and calls no mail server, so the action is stored,
  round-trips and never fires; Key Vault's own Event Grid events, which are
  delivered, are the offline way to be told a certificate is expiring.
- **A certificate cannot be issued through a non-Self issuer.** The issuer
  RECORD is kept (see Shipped), and issuing through it needs a network call
  to a public CA, which Nimbus will not make. Refused by name, naming the
  issuer and pointing at `Self`. Storing a record does not change this, and a
  test pins it: a client that could store an issuer and then have certificates
  silently self-signed under its name would be told its corporate CA had
  signed something it never saw.
- **An Event Grid webhook off this machine is refused.** Event Grid would
  POST to it, and any URL Nimbus does not serve is the network, which
  Nimbus never reaches. A webhook must be `https://` on a
  `*.nimbus.localhost` name at Nimbus's own port -- a web app, a function
  app's HTTP trigger or a container app -- and anything else is refused at
  create by name. Microsoft's own rule already excludes plain HTTP and
  self-signed certificates.
- **Event Grid partner topics are not served.** A partner topic's events
  come from a third-party SaaS provider, through a partner registration
  and channel on the partner's side, which is the network. A subscription
  on a partner topic is refused at create by name.

- **Service control policies, Azure deny assignments, cross-account rules,
  and the organisation and MFA condition keys are not modelled.** Each needs
  something Nimbus does not have. There is no organisation to hold a service
  control policy or to answer `aws:PrincipalOrgID`; one account per cloud, so
  the rule that both sides must allow cannot arise, and an account-level
  `Principal` (`...:root`) is refused rather than half honoured; no MFA to
  answer `aws:MultiFactorAuthAge`; and nothing that can create a deny
  assignment, which only Blueprints and managed applications do. The keys
  refuse by name. Four attributes of an Azure role assignment's condition are
  the same case and also refuse by name: a principal's custom security
  attributes, a subnet, a private endpoint and an encryption scope. Split out of the deferred Policy evaluation item on
  2026-12-19, when the rest of it was built.

- **An Azure blob copy's source must be inside this Nimbus.** A source at any
  other host is 400 `CannotVerifyCopySource`, because reading it is the
  network. Until 2026-12-24 this entry also said that every copy finishes at
  once; a copy from another account is pending now, and can be aborted (see
  Shipped).

- **No Azure file share can be mounted: there is no SMB and no NFS server.**
  Shares are served over REST only. An SMB or NFS server is a protocol stack of
  its own and the standard library has neither. So everything that only a
  mounted share would act on is refused by name unless it says the default:
  file attributes, security descriptors, POSIX modes and owners, hard and
  symbolic links, NFS shares, root squash and provisioned throughput.
  Permissions cannot be created. Nothing holds a file open, so List Handles is
  empty and closing handles closes none. A container that mounts an
  `azureFile` volume is the same limit seen from Kubernetes. Split out of the
  deferred File service item on 2026-12-19, when the REST service was built.

### Intake

Every sub-item here was measured on 2026-12-08; the sizing is outside this
repo, at `~/workspace/nimbus-triage/intake-measurement-report.md`, which
counted **60 sub-items at 21.5 - 34 sessions** if every one were built.
**Seven of the 60 are now closed by DECIDING** rather than coding, on
2026-12-08, and each sits under Known limits above with its reasoning so it
is not re-litigated -- the 0.25.0 precedent: HSM key types, P-256K, V2
signing, which was built after all on 2026-12-24 (each already sized at **0, decide** in the report, so they never
counted towards the total) and the four blocked on evidence rather than
effort -- Azure's numeric rotation minimums (0.25), the premium snapshot
cap (0.25), the pre-2015-04-05 service SAS layouts (0.5 for the set) and
the pre-2026-04-06 user-delegation layouts (0.25). Those four carried
**1.25 sessions** between them. None of the seven was entangled in a
shared-work credit, so the credits are unchanged, and the behaviour did
not change with the decision: every refusal and every unenforced limit is
exactly what it was.

**Seven more were closed on 2026-12-09**, by BUILDING this time -- the
enforcement gaps, every one of them something that was stored or accepted
and then read by no decision, which is the worst state of the three
because the configuration says one thing, the emulator does another and
nothing errors: a role's trust policy on a plain `sts:AssumeRole` (12.1,
0.25), a Lambda's own resource policy (12.2, 0.5), a token's OAuth scope
on GCP (7.1, 0.5), a SAS's `srh`/`srq` (part of 3.5, 0.5 - 0.75),
`x-goog-signedheaders` beyond `host` (6.4, 0.25), a Pub/Sub dead-letter
policy (5.2, 0.5) and two more EKS access policies (part of 11.6, 0.5).
Two of those seven are closed PARTLY by deciding, and both decisions are
Known limits above: 3.5's four identity fields and
AmazonEKSClusterInsightsPolicy, each because the source needed to write a
correct check does not exist offline. Those seven carried **3.0 - 3.25
sessions**, so the buildable total is now about **17.25 - 29.5 sessions
across the 46 sub-items that remain**.

Three more were closed later on 2026-12-09, all EKS authentication:
reading the aws-auth ConfigMap (11.3, 0.5) and `UpdateClusterConfig`
(11.4, 0.5) were BUILT, and access entry types other than STANDARD
(11.5, 0.25) became a Known limit above. Those three carried **1.25
sessions**, so the buildable total is about **16.0 - 28.25 sessions
across the 43 sub-items that remain**. Two measurements from that pass
are worth keeping. 11.5's sizing assumed a table of type -> implied
groups was buildable, and it was not: a Nimbus EKS node joins with
`K3S_TOKEN` and never presents an IAM token, so the groups would be
granted to a principal nothing consults -- the report sized the work
and not whether the work could decide. And `API_AND_CONFIG_MAP` meant
NOTHING before 11.4: the webhook branched on CONFIG_MAP alone, so the
middle mode consulted only access entries, which is the one thing that
mode exists to avoid.

Two more were closed on 2026-12-09, both CloudWatch Logs filter
patterns: JSON (10.1, 0.5) and space-delimited (10.2, 0.25 - 0.5) were
BUILT. They carried **0.75 - 1.0 sessions**, so the buildable total is
about **15.25 - 27.25 sessions across the 41 sub-items that remain**.
The measurement worth keeping is that the report was right about why
they were one job -- the second reuses the first's comparison evaluator,
and `logs_filter_cond.go` was not touched by the second commit -- and
that AWS's page settled the semantics the report did not mention. It
STATES the precedence (`() > && > ||`), and two of its own examples
differing only in parentheses rule out a left-to-right fold. What it
does NOT state is the space-delimited field-count rule, so "a line must
have at least as many fields as the pattern names" is Nimbus's choice:
AWS's own `[w1=ERROR, w2]` names two columns against a seven-field
line, which is the only evidence available and rules out an exact
count.

Three more were closed on 2026-12-09, in one job because each was small
on its own: the DynamoDB index `ExclusiveStartKey` guard (9.1, 0.25),
container leases (13.1, 0.5) and key and secret backup (1.4 / 1.5, 0.5
together) were all BUILT. They carried **1.25 sessions**, so the
buildable total is about **14.0 - 26.0 sessions across the 38 sub-items
that remain**.

Three things from that pass are worth keeping. The report sized 1.4 and
1.5 as one design serving both, and that held -- the blob is the
PERSISTENCE form, so "all versions with their identifiers" came from
reusing what `--persist` already writes rather than being implemented
twice, and the second type was a copy. The report said nothing about
`POST /keys/restore` being classified as `keys/create`, which it was:
there was no restore case in the keys branch of `DataActionFor` at all,
where secrets had one, so a role that could create keys could restore
one -- a latent authorization gap activated by the feature that made the
path reachable, which is a shape this file already records twice. And
the container lease's five actions did NOT need a second copy: the blob
lease's mechanism is type-agnostic, so one `leased` interface carrying
only what differs (where the lease lives, how it is saved, the ETag, and
the per-resource write code) serves both -- which the report predicted
in the words "same shape as the blob lease".

Three measurements from that pass are worth keeping, because each
contradicted the report it came from. 11.6's listing already worked -- the
report had probed a path that does not exist -- so only the transcriptions
were left. 6.4 was a confusing REFUSAL rather than a permissive gap: the
signed-header list was echoed while the canonical block was not built, so
a correctly signed URL could never verify. And 3.5's layout was WRONG for
`srh`/`srq` rather than merely unenforced -- the query parameter carries
the NAMES and the signature covers the VALUES, where Nimbus signed the
comma-joined name list, so a real token would have failed whatever the
request looked like. The Intake wording for 12.1 was wrong too, and is
corrected in place below: it said the trust policy was "stored, never
evaluated", when it was already evaluated on the web-identity and
instance-credential paths and only the plain `AssumeRole` path was
missing.

**Sixteen more arrived on 2026-12-18, from Known limits**, which is not
new work but an honest label on old work. The line is Bryan's: Intake is
what a design might need and could be built offline when chosen; a Known
limit is a decision not to, with a reason that still holds. All 48 limits
were read against it. Six of the sixteen had a recorded reason that was
false or had expired -- two of the numbers "no page states" are on
Microsoft's pages, and two measurements contradicted their own entries --
and nothing had said so, because nothing reads prose. The session counts
above were not redone for them. Three things the paragraphs above call
Known limits are among the sixteen: the rotation minimums, the snapshot
cap, and 3.5's four identity fields.

- **Residual gaps of shipped entries, and unbuilt work that was filed as a
  limit.** The first kind sits inside an entry under Shipped, which says
  what works around it; they are listed here so striking an entry can never
  lose one.
  - **Key Vault**: nothing outstanding. A rotation policy's minimums are
    enforced since 2026-12-19; see Shipped.

    Everything else is closed. A key rotation policy's `Notify`
    fires since 2026-12-18 as `KeyNearExpiry`, delivered through Event Grid
    (see Shipped); a certificate policy's `EmailContacts` turned out to be
    EMAIL rather than an Event Grid event and is a Known limit. Key import, certificate issuer records
    and certificate auto-renewal were built on 2026-12-15 and have an entry
    of their own under Shipped; `storage`, `rng`, secret rotation and issuing
    through a non-Self issuer became Known limits the same day, each with its
    measurement. Key and secret BACKUP were built on 2026-12-09. HSM key
    types and P-256K were decided on 2026-12-08 and are Known limits. Readers of a key, a secret or an issuer get a
    snapshot since 2026-12-17; see Shipped. A certificate DELETE answered
    with the ordinary bundle, so `recoveryId` read null; fixed on
    2026-12-18, see Shipped.
  - **Event Grid**: custom topics (all three input schemas), Key Vault,
    storage blob, resource-group and subscription events are delivered to
    a storage queue, a webhook on a Nimbus hostname or an Azure Function,
    with advanced filters, retries and dead-lettering (2026-12-18,
    Shipped); domains publish, a topic or domain takes a Microsoft Entra
    token, and the partner registration 201 is fixed (2026-12-18, Shipped).
    Nothing outstanding. Namespaces, with pull delivery and the MQTT broker,
    and the Service Bus, Event Hubs, Hybrid Connection and Monitor alert
    destinations were built on 2026-12-23, each with the data plane behind it;
    see Shipped for what each leaves out.
  - **Storage tables**: nothing outstanding. The whole `$filter` grammar was
    built on 2026-12-19; see Shipped. The fault found with it,
    `azurerm_storage_table` could not be created, was fixed on 2026-12-20.

    Everything else is closed. `$batch`, the entity group
    transaction, was built on 2026-12-17 and their persistence gap closed
    on 2026-12-15; both are under Shipped.
  - **Blob storage**: nothing outstanding. The change feed and point-in-time
    restore were built on 2026-12-22; see Shipped.

    Blob, container and share soft delete, versioning and last-access tracking
    were built on 2026-12-19; see Shipped.

    Copies from another account and the From-URL operations were built on
    2026-12-19, and the pending copy on 2026-12-24; see Shipped. That a source
    must be inside this Nimbus is a Known limit.
    Everything else is closed. The TagsPredicate parser and Find Blobs by Tags were
    built on 2026-12-15 and are under Shipped, which closes what this entry
    was opened for. Everything else that used to be here was built on 2026-12-15 and is
    under Shipped: blob tags, blob tiers (on a snapshot too), Snapshot
    Blob's four conditional headers, the page sequence-number conditions
    and Set Sequence Number, and Copy Blob's four source conditions.
  - **SAS**: nothing outstanding. `saoid`, `skdutid` and `sduoid` decide since
    2026-12-19 and `suoid` since 2026-12-24; see Shipped.

    Everything else is closed. The two residuals the account-SAS sweep
    left on 2026-12-16 -- a blob LEASE unclassifiable for a SAS, and a
    blob SERVICE SAS able to create and delete a container and read and
    write its metadata -- were both built on 2026-12-17 and are under
    Shipped, along with two more that sweep turned up: Put Block's
    unsourced `a`, and the over-grant the first job's own flat "wd" on
    Lease Container had introduced. The account SAS on queue and
    table was fixed on 2026-12-16 and is under Shipped. `sr=d` was built
    on 2026-12-16 and is under
    Shipped, which was the last of it. The queue and table service SAS were
    built on 2026-12-15 and are
    under Shipped, and the FILE service SAS on 2026-12-19 with its service. User delegation SAS and stored access policies were built
    on 2026-12-03 and moved to Shipped; `srh` and `srq` were built on
    2026-12-08. The older service and
    user-delegation layouts were decided on 2026-12-08 and are one Known
    limit.

  - **ADLS Gen2**: nothing outstanding. The endpoint was built on 2026-12-19;
    see Shipped, which lists what it refuses by name. ACLs decide since
    2026-12-24.
  - **File service**: nothing outstanding. Shares, directories and files, and
    every kind of SAS for them, were built on 2026-12-19; see Shipped. That no
    share can be mounted is a Known limit.
  - **Container Apps**: nothing outstanding. What scaling and system logs
    left on 2026-12-19 -- TCP ingress and its rule, cpu and memory rules,
    the blob scaler and a revision's restart, activate and deactivate -- was
    built on 2026-12-20; see Shipped. The other KEDA scalers name services
    Nimbus does not have and are said so by name.
  - **Azure web sites**: `az functionapp create` offers ONE runtime,
    python 3.11, because that is the one Functions host image Nimbus has
    -- the listing is derived from `functionImages`, so a runtime it
    cannot host is never advertised and az refuses it by name (A container
    web app runs; A code-runtime web app runs; Stop, start and restart act
    on a function app). The two gaps this bullet used to name were closed
    on 2026-12-15 and 2026-12-24: the lifecycle verbs act, and an explicit
    null clears a field.
  - **Cloud Run**: nothing outstanding. Scaling, limits, jobs, `gcloud run
    deploy` and per-tag hostnames were built on 2026-12-24; see Shipped.
  - **Pub/Sub**: nothing outstanding. Ordering, `seek`, snapshots and the push
    ID token were built on 2026-12-24; see Shipped.
  - **S3**: nothing outstanding. The settings that were accepted and forgotten,
    and the 5 MiB minimum for a part, were built on 2026-12-23; see Shipped,
    which lists what is refused by name.
  - **Cloud Storage**: nothing outstanding. Copies, lifecycle rules,
    customer-managed keys and signed writes were built on 2026-12-24, with a
    small Cloud KMS behind the keys; see Shipped. V2 signatures are
    verified since the same day.
  - **GCP OAuth**: nothing outstanding. Impersonation and workload identity
    federation were built on 2026-12-24; see Shipped.
  - **Lambda**: nothing outstanding. Asynchronous invocation with retries and
    destinations, and the options of an event source mapping, were built on
    2026-12-23; see Shipped. A mapping still reads DynamoDB streams only.
  - **DynamoDB indexes**: nothing outstanding. An index read's
    `ExclusiveStartKey` must carry the index's keys since 2026-12-09 (A
    DynamoDB secondary index answers with what it projects).
  - **CloudWatch Logs**: nothing outstanding. A filter pattern's `%regex%` and
    `$.*` wildcard selector were built on 2026-12-23, behind a checker for the
    dialect AWS documents, so that what CloudWatch refuses is refused here; see
    Shipped. JSON and space-delimited patterns were built on 2026-12-09.
  - **EKS**: nothing outstanding. Fargate profiles and the four add-ons a k3s
    cluster can have were built on 2026-12-23; see Shipped. Access entry types
    other than STANDARD and AmazonEKSClusterInsightsPolicy are Known limits
    above, each because building it would grant something nothing consults.
  - **GKE**: nothing outstanding. Workload identity was built on 2026-12-24; see
    Shipped. Autopilot, private clusters and release channels stay out: a k3s
    container has none of them to act on. A node pool's nodes are agent
    containers, not VM instances, so nothing answers `instances.list`; the
    instance group manager behind a pool is derived on demand, so that the
    provider can compute a node count.
  - **Nimbus itself**: nothing outstanding. Runs are inferred from gaps unless
    `nimbus run` marks them, which was built on 2026-12-23; see Shipped.
  - **Policy evaluation**: nothing outstanding. Conditions on GCP bindings were
    built on 2026-12-24, on Azure role assignments and S3 ACLs on 2026-12-23,
    and storage `dataActions`, boundaries, session policies and tag keys on
    2026-12-19; see Shipped.

    Key Vault access policies and a token's audience on ARM and Key Vault,
    the other two, were built on 2026-12-20; see Shipped.

    Nothing authenticates WHO a caller is: the credential IS the claim of
    identity, so enforcement answers "would these permissions work", never "is
    this caller genuine". What IS authenticated, since 2026-12-15, is WHEN: a
    credential past its own expiry is refused before any policy check, on all
    three clouds.

    **Twenty-three condition keys and twenty-six operators are supported**, and the
    tag keys beside them. The rule is "can the server answer it from the
    request in front of it, or from what it stores". So the caller's ARN, name,
    id, type, account and tags; the region, source address and transport; the
    clock, in two spellings; the request's tags and the resource's; the
    resource an AWS service acts for (`aws:SourceArn`, `aws:SourceAccount`); and
    what an S3 request says about its ACL, its version and its lock. Everything
    else refuses by name. `aws:SecureTransport` is answered truthfully, and because AWS is
    served over plain HTTP the truth is **false**: the standard hardening
    policy, a `Deny` on it, denies everything here, and a test pins that.

## Reading CI

Not part of "Later" and not counted by its head: these are how CI itself
behaves, not limits of Nimbus. Read the run whose `headSha` is the commit
you pushed -- `gh run list` shows several, and the run on the commit
before HEAD says nothing about HEAD. Then `gh api
repos/<owner>/<repo>/actions/runs/<id>/jobs` for each job's conclusion
and STEP COUNT, and check the step count before blaming a change. The
reds below are known and have each been read to the end; anything else red
is a finding until shown otherwise.

- **Lifecycle tests under load are clean as of 2026-12-18.** Eight
  parallel copies of every Stop, Start, Restart, During, Interrupt,
  Deallocat or Power test, five runs each, all three clouds at once: 0 of
  6600, three passes in a row (the five that failed before are a Shipped
  entry of that date). A failure of one of these on CI is a finding, not a
  flake: rerun it under the same sweep before calling it either.

- **Two test faults failed run `50579624877` on 2026-12-19, and both are
  fixed.** `test (windows-latest)` failed three port tests of the `run` engine
  because `127.0.0.1:19300` was taken. Holding that port reproduces the three
  failures exactly; the likely holder is another package's test process, whose
  cluster ports, picked by pid, could start at 19300. They now leave 16800 to
  20000 alone. `terraform azure-containerapp` found no console lines because
  its wait accepted any line in the workspace, and an app's system events are
  there first since the same day. It now waits for the console table.

- **The GKE job asked for a name before the cluster had DNS, on 2026-12-24.** Run
  `51629820472`: a pod answered `bad address 'metadata.google.internal'` within
  about a second of CoreDNS starting. A cluster's nodes are Ready before its
  CoreDNS is, on a real one too. The commit changed no GCP or k3s code, and the
  job had passed on the two runs before it. The check now asks until the name is
  there, for up to 40 tries. If it still fails, that is a finding.

- **A k3s agent sometimes does not join inside the 5-minute deadline, and
  the log that would say why is never captured.** Seen ONCE, on 2026-12-16
  on run `49962252917`, a DOCS-ONLY commit whose diff holds zero files
  that are not markdown or a `_test.go` -- so it provably cannot have
  caused it. `terraform azure-app (ACR + Key Vault + AKS)` failed with
  `ProvisioningFailed: only 0 of 1 nodes joined within 5m0s; check
  "docker logs nimbus-aks-aks-app-dev-d360d50f"`, at **`steps=11`**, so
  the job really ran. **It is not the Docker Hub shape below**: the log
  shows `rancher/k3s:v1.34.12-k3s1` pulling and completing in two seconds,
  and every other k3s job in that same run -- `aws-irsa`, `azure-aks`,
  the GCP ones -- passed. The same job passed on each of the five runs
  before it, and the failed job RERUN on the same commit passed, so it is
  intermittent rather than a regression.

  **Recorded rather than diagnosed, because at the time it could not be
  diagnosed after the fact.** The refusal names `docker logs <container>`
  and the workflow did not run it, so the agent's own output was gone when
  the job ended: the evidence the message asks for was exactly the evidence
  CI did not keep. Nothing here says WHY the agent did not join, and this
  entry is deliberately not a claim that it is a runner-capacity problem.

  **CLOSED as a gap on 2026-12-17: every job that runs Docker now dumps
  `docker ps -a` and each Nimbus container's log when it fails.** So a
  SECOND occurrence is answerable, and it is still a finding to measure
  rather than a flake to rerun past -- the difference is that the first
  thing it needs is now in the run. Read the "Nimbus containers and their
  logs" step at the end of the failing job: it prints the first 120 and
  the last 400 lines of every container carrying `nimbus.role`, which for
  a count-1 pool is the k3s server alone, since the server container is
  itself a node and a cluster of N nodes needs N-1 agents. The failure
  above left exactly one container and its log is the whole of the
  evidence. Nothing is dumped on a green run.

  **SEEN AGAIN on 2026-12-22, and this time the log says why the node did not
  join.** Run `51068020282`, a docs-only commit, the same job, `steps=12`.
  The k3s server had EXITED three seconds after it started. Its first lines
  are `failed to enable controller "cpu"` and the same for every other
  controller, each `write /sys/fs/cgroup/cgroup.subtree_control: device or
  resource busy`; its last is the kubelet's `cgroup ["kubepods"] has some
  missing controllers: cpu, cpuset, hugetlb, memory, pids`. cgroup v2 answers
  that write with "busy" while a process is still in the container's root
  cgroup. **Suspected then**: Nimbus's own `docker exec`, which reads
  the certificates in a loop as soon as the container is up
  (`k3s/cluster.go`) and whose process starts in that cgroup. **A second
  fault, which is certain**: `WaitForNodes` never looks at the container, so
  it waited the whole five minutes for one that was already dead, and named
  the wrong problem.

  **Measured on 2026-12-23, and both are fixed.** Starting k3s v1.34.12 on
  Docker Desktop, the controllers failed with "device or resource busy" in 13
  of 37 starts with `docker exec` running against it, 0 of 11 without, and 0
  of 23 with `docker cp` in its place. The certificates are read with `docker
  cp` now, and a registry that becomes ready leaves a cluster that is starting
  or scaling alone: `azure-app` makes both at once and is the only job that
  ever failed this way. The EXIT itself was not reproduced locally, so if a
  k3s dies here again it is a new finding, and the failure now carries its
  exit code and last lines.

- **A Docker Hub AUTH OUTAGE fails an image pull before Nimbus runs at
  all.** Measured on 2026-12-16 on run `49715811489`, a DOCS-ONLY commit
  that could not have caused it: `terraform azure-aks (k3s)` failed with
  `Error response from daemon: failed to resolve reference
  "docker.io/library/alpine:3.20": failed to authorize: failed to fetch
  oauth token: Post "https://auth.docker.io/token": read tcp ...: read:
  connection reset by peer`. The job reported **`steps=12`**, so it really
  ran -- this is not the no-runner cancellation below. The shape is usually
  quoted as a **504** from that endpoint; this occurrence was a connection
  reset instead, which is the same cause with a different symptom, so match
  on `auth.docker.io/token` rather than on the status. Nothing Nimbus serves
  is involved: the pull happens before the server starts. Rerun the FAILED
  JOBS only (`gh run rerun <id> --failed`), which made that run green. Worth
  checking the step count and the first error line before reading it as a
  regression -- and worth knowing that a docs-only commit can go red this
  way, which is why the rule about reading the run on the commit you pushed
  applies to those too. **A second endpoint, measured 2026-12-17 on run
  `49971930736`** -- also a docs-only commit: `terraform azure-containerapp`
  failed at `steps=12` in the same "Docker and the app images" step with
  `unknown: failed to copy: httpReadSeeker: failed open: unexpected status
  from GET request to
  https://registry-1.docker.io/v2/library/redis/blobs/sha256:...: 502 Bad
  Gateway`. So the outage can hit the LAYER host (`registry-1.docker.io`)
  rather than the token host, after several layers of the same image have
  already downloaded -- which reads nothing like an auth failure. Match on
  `docker.io` and on the step being the image pull, not on the endpoint or
  the status. That one needed no rerun: the next commit's run exercised the
  same job and it passed, which is the cheaper answer whenever a later run
  already covers it.
- **The macOS CI job is intermittently CANCELLED, and it is not a
  failure.** Four runs in one day were marked `failure` overall with
  `test (macos-latest)` cancelled and **zero test failures**, interleaved
  with passes of the same job on neighbouring commits. The job has
  `fail-fast: false` and no `timeout-minutes`, so it is neither a sibling
  failing nor a configured timeout — it is the hosted macOS runner never
  being allocated. `gh run rerun <id> --failed` has cleared it every time.

  **The sharp diagnostic is the STEP COUNT, not the log.** On `8355c50`
  the job reported `steps=0` and a duration of exactly 15m01s
  (00:49:52→01:04:53) while all twenty-eight other jobs passed: not one
  step ever ran, so nothing was checked out, built or tested, and there
  is no log to read. That is a runner that was queued and never handed
  over, and 15 minutes is the queue giving up. `gh api
  repos/<owner>/<repo>/actions/runs/<id>/jobs` answers it in one call;
  the `--log-failed` output is empty, which on its own looks like a
  tooling problem rather than an answer.

  Recorded because a red that means nothing teaches people to ignore
  reds, which is the opposite of this repo's rule that a job nobody looks
  at stays red. The first discriminator is still whether any job's log
  contains a `FAIL:` line: `051a92f` was marked failure with macOS
  PASSING, and that one was a genuine data race on the Linux `-race` leg.
- **`terraform examples (windows)` failed at "Start Nimbus" once, and it
  was the readiness BUDGET (fixed 2026-12-10).** Run 48645228012, on the
  docs-only commit `828937a`: curl exited 7 (connection refused) and the
  banner appeared afterwards. The step waited 30 tries of curl plus a
  one-second sleep -- about 32 seconds -- and startup to banner took
  **32.3 s** on that run, against **4.7 s, 9.4 s and 11.4 s** on three
  passing runs of the same job (48640788265, 48675490435, 48673597608).
  The shell gave up roughly 0.3 s before the server was ready. The probe
  was the right signal and was not early for any other reason: `main.go`
  binds every port before it serves and prints the banner after, the
  visualizer port first, so `/api/info` answering means every port is up;
  and the build runs in the step before. Nothing prints before the banner,
  so the slow start left no evidence of its cause, and 4.7-32.3 s on
  unchanged code points at the runner rather than at Nimbus. The step now
  waits on a 120-second DEADLINE (about 3.7x the slowest measured), uses
  `curl --max-time 2`, fails at once with the server's log if
  `nimbus.exe` exits, and prints `nimbus ready after Ns` so every run
  adds a startup-time sample. Windows only: the flake has never been seen
  on the Linux or macOS legs. Four samples are thin, and one green run
  after the change is evidence rather than proof -- the failure was one
  in the four runs examined.
- **`test (windows-latest)` failed
  `TestAnUntrustedOrMissingRoleGivesTheHandlerAKeyThatIsRefused` once
  (UNMEASURED, 2026-12-11).** Run 48814670898, on commit `2ba5522`
  (a docs commit; the job that preceded it touched nothing under
  `internal/aws`): `lambda_credentials_test.go:142: probe-missing never
  left Pending` after 2.69 s, with every other job green. The Windows test
  job passed in the other 39 of the last 40 runs on main. A plausible
  mechanism exists but has NOT been reproduced or proven. `waitSettled`
  (`internal/aws/lambda_test.go`) polls a fixed 200 times at 10 ms, about
  2-3 s of wall time. A function leaves Pending only once the funcs
  engine's readiness probe (`internal/engines/funcs/funcs.go` `waitReady`)
  has failed against the Docker Fake's closed port, and a connect to a
  closed localhost port on Windows can take about 2 s. The helper is
  deliberately left alone: a wider budget chosen without a Windows
  reproduction would be a guessed number, and one that hid a real Pending
  hang would be worse than the flake. **If it fails again, it is a finding
  to measure, starting with the `waitSettled` budget against the probe's
  wall time on the Windows runner, not a flake to rerun past.** One
  occurrence is a note; two is evidence.
- **`terraform azure-functions` reported "the host did not record the timer
  invocation" with the line in the log, and the cause was SIGPIPE under
  `pipefail`, not the host (fixed 2026-12-10).** Run 47701731141 (commit
  `521cb84`, attempt 1) failed that check at 21:08:44.93, and the last 60
  log lines it printed straight after held `Executed 'Functions.ticker'
  (Succeeded, ... Duration=61ms)` for the firing at 21:08:30 -- the line
  had been there about 14 s, so the earlier reading here, that the grep
  ran before the host wrote it, does not fit. The check was `docker logs
  "$C" 2>&1 | grep -q ...` in a step running `set -euo pipefail`: `grep
  -q` exits on its first match, `docker logs` still writing then dies of
  SIGPIPE, and the pipeline reports failure with the match found. This is
  inferred from that log, not reproduced in CI; the mechanism was
  reproduced locally with a stand-in `docker` that prints the line early
  in a 2 MB log (the pipe form missed 20 of 20, a file 0). In an `if` the
  same SIGPIPE reads as "absent", so the step's "was unable to start"
  check could silently pass. All six such checks in that step now read
  the log into a file and grep it, and the ticker and queue `Executed`
  checks poll for up to 30 s, failing with the last 60 lines as before.
  After this, a red here is a finding, not a rerun-first flake. The
  `gcp-functions` job had four checks of the same shape -- `docker logs`,
  `gcloud functions describe`, a `curl` and `gcloud functions runtimes
  list`, each piped into `grep -q` -- fixed the same way on 2026-12-10:
  the log read is a file polled for up to 30 s, the other three capture
  their answer first. Its `echo "$var" | grep -q` checks were left, since
  echo writes the variable in one small write and leaves no window.
  The last three instances outside the functions jobs were fixed the same
  way the same day: the keyvault job's two PFX checks (`openssl pkcs12 |
  grep -q 'BEGIN …'`, where a cut-off could only give a false red) and the
  aws-serverless wait for "stream saw INSERT", whose miss inside a retry
  loop could only waste a retry, never pass falsely, because the verdict
  after the loop already greps a captured file. Pipes into `head`, and into
  `grep` without `-q`, were audited across the whole workflow on
  2026-12-11: 26 instances, none at risk, so none was changed. A plain
  `grep` (with `-c`, `-v`, `-o` or `-i`) reads all of its input and never
  exits early; each `docker ps | head -1` and `echo "$out" | head -c` is one
  small write that finishes before `head` does; one `head -40` sits on a
  failure branch that already exits 1; and the must-be-empty
  `docker logs | grep -E 'Lease…' | head -5 || true` can only be cut off
  after five matches, when the result is already non-empty and the check
  still fails. The pipe chain is closed: a new red from a pipe is a new
  shape, not one of these. The audit's one side finding -- that `|| true`
  also swallowed a failing `docker logs`, so an unreadable log passed the
  must-be-empty check -- is fixed since 2026-12-11: the log is captured
  into a variable first, so its failure fails the step, and `|| true`
  stays on the grep alone.
