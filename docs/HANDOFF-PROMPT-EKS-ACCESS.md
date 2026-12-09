# Handoff — EKS access: the aws-auth ConfigMap, mode changes, and entry types

Written 2026-12-09, on `main` at `2c9cc67`, pushed. Self-contained: it
assumes you know nothing about the session that produced it.

Nimbus is an offline, stdlib-only cloud emulator in Go (Azure, AWS and GCP
on one core, with a live visualizer). `CLAUDE.md` at the repo root is the
ground truth for how to work on it; `docs/ROADMAP.md` carries Shipped,
Known limits and Intake.

## What the job was

Three Intake sub-items, one story: how a caller gets INTO an EKS cluster.
An earlier pass the same day (`docs/HANDOFF-PROMPT-ENFORCEMENT-GAPS.md`)
did the policy side — which access policies grant what. This did the
authentication side. The measurement report sized the three at 1.25
sessions together.

## What was built

| Item | What it was | What it is now |
|---|---|---|
| 11.3 | The aws-auth ConfigMap, never read | Read on every token review; `mapRoles`, `mapUsers` and `mapAccounts` all decide |
| 11.4 | `UpdateClusterConfig`, a 404 | The endpoint, one-way validation, and the webhook following the new mode |
| 11.5 | Entry types other than STANDARD, refused | Still refused — a Known limit, because the sizing was wrong |

Commits `89e0618`, `22dc8a5`, `2c9cc67`. Each commit message carries its
own measurements; read those rather than re-deriving them.

## The findings worth carrying

**The report's sizing for 11.5 measured the wrong thing, and that is the
most transferable lesson here.** It called the work "a table of type →
implied `kubernetesGroups`", which is true and irrelevant: a Nimbus EKS
cluster's nodes are k3s agents that join with `K3S_TOKEN`
(`internal/engines/k3s/scale.go`), so no node ever presents an IAM token,
the token webhook never reviews one, and `system:nodes` would be granted
to a principal nothing consults. The report sized how big the work was
and not whether the work could DECIDE anything. Ask the second question
first; a feature that cannot decide is the accepted-and-inert shape, which
is worse than a refusal.

**`API_AND_CONFIG_MAP` meant nothing, and no test or document said so.**
The webhook branched on `authModeConfigMap` alone, so the middle mode
consulted only access entries — which is precisely the thing that mode
exists to avoid, since it is how a cluster migrates without an outage.
Found by writing the test for 11.4's "the webhook follows the new mode"
and watching it fail for a reason that had nothing to do with 11.4.

**Exactly one AWS page states the precedence.** "Access entries take
precedence over `ConfigMap` entries for the same IAM principal" is on
`migrating-access-entries.html` (read 2026-12-09). `grant-k8s-access.html`
and `access-entries.html` both describe the mode and neither states it. The
migration page also spells the mode `API_AND_CONFIGMAP` where the other
spells it `API_AND_CONFIG_MAP`; botocore's model has the underscored form,
and the API is what counts. Pinned by a test with the URL and the read
date, because a claim with no test behind it drifts.

**The one-way ordering is derived, not invented.** AWS states two
prohibitions verbatim (`grant-k8s-access.html`, read 2026-12-09): "Once
the access entry method is enabled, it cannot be disabled", so nothing may
return to CONFIG_MAP; and "If the `ConfigMap` method is not enabled during
cluster creation, it cannot be enabled later", so API may not become
API_AND_CONFIG_MAP. AWS does **not** state that API_AND_CONFIG_MAP may
move to API. That is Nimbus's reading, it is the end state of the
migration AWS documents, and the comment says so rather than implying the
docs settled it.

**The test seam was the real finding of 11.3.** Nothing in this repo
tested the cluster-API path at all — no `httptest.NewTLSServer` anywhere in
`internal/aws` or the k3s engine, and no test references
`serviceAccountAnnotations`, so that function is production code covered
only by the live CI jobs. Following it as-is would have put an
AUTHENTICATION decision in the same place: the `vm.Engine.Reattach` trap,
a function that works and a wiring nothing exercises.
`Server.awsAuthReader` is an unexported func field, nil in production and
set only by tests, the shape the signing-key setter already uses.

**A bare access key is the account ROOT until the role exists.** The first
draft of every webhook test here admitted everything and proved nothing,
because `principalForKey("viewer")` resolves to
`arn:aws:iam::000000000000:root` — which is unrestricted — until an IAM
role named `viewer` is created. The creator's role must exist BEFORE the
cluster, too, since `CreatorArn` is recorded at create from whoever the key
resolved to then. `makeMappedRoles` in `eks_awsauth_test.go` exists for
this and says why.

**A read FAILURE and "not named" must be different answers.** A 404 on the
ConfigMap means "no mappings"; anything else is refused saying why. A
cluster that cannot be read must not read as a cluster that mapped nobody
— the empty-result ambiguity, on the authentication path, where the
mistake cannot be walked back.

**Narrowness is the parser's design, not its limitation.** The ConfigMap is
YAML inside a string field and the main module is stdlib-only, so it is a
hand parser over the subset the three fields use (the `hosts.toml`
precedent). Everything it cannot read with certainty is refused and named:
a tab in indentation, flow style, a key with no `- ` item, an unknown key,
a bare scalar, and a mapping where a bare account id belongs. Treating an
unreadable document as empty is the worse failure, because it admits
nobody and reads exactly like a ConfigMap nobody applied.

**One of my own test cases asserted the opposite of what it meant.** The
"principal not found" case named an account that `sampleMapAccounts`
maps, so `mapAccounts` legitimately admitted it — the code was right and
the test was wrong. `mapAccounts` widens, so a not-found case has to name
an account nobody mapped.

## What is still open on these three

Nothing on 11.3 and 11.4 beyond what the Shipped entry lists as left out:
writing the ConfigMap through Nimbus (deliberately not built — real EKS
has you `kubectl apply` it, which works here because the cluster is a real
k3s), `DescribeUpdate` and `ListUpdates`, and every other
`UpdateClusterConfig` field (logging, VPC config, upgrade policy), each
refused by name rather than accepted and ignored.

11.5 is a Known limit in `docs/ROADMAP.md` with its reasoning, conditional:
if Nimbus ever runs nodes that authenticate as an IAM principal, the table
is about a 0.25 job.

## Where Intake stands

Known limits 31 → 32, Shipped 76 → 77. The buildable total goes from about
17.25 – 29.5 sessions across 46 sub-items to about **16.0 – 28.25 across
43**. The arithmetic was reconciled against the three sizes (0.5 + 0.5 +
0.25 = 1.25) rather than carried over.

EKS Intake still holds Fargate profiles (11.1) and add-ons (11.2). Both are
design questions rather than gaps, and neither was in this job.

## Do not redo

- Any of the three above. They are Shipped or a Known limit.
- The seven enforcement gaps closed by BUILDING on 2026-12-09
  (`docs/HANDOFF-PROMPT-ENFORCEMENT-GAPS.md`).
- The seven items closed by DECIDING on 2026-12-08 (HSM key types,
  P-256K, V2 signing, Azure's rotation minimums, the premium snapshot cap,
  the old service-SAS and user-delegation layouts).
- The post-quantum SSH key exchange (2026-12-08), the stray `NUL`-files fix
  (2026-12-08), and the IaC validation on Mac and Windows, which passed on
  both legs on 2026-12-08.
- Anything in the "do not redo" list of `docs/HANDOFF-PROMPT-ARM-IDS.md`.

## Method, for whoever picks this up

- **Reading CI means reading the run on the commit you pushed.** A green
  run on an earlier commit says nothing about yours; check the `headSha`.
  Two jobs are known non-failures and are not regressions: `test
  (macos-latest)` sometimes reports `failure`/`cancelled` with
  **`steps=0`**, which means the hosted runner was never allocated and
  nothing ran (check the step count with `gh api
  repos/Asere231/nimbus/actions/runs/<id>/jobs` before blaming a change),
  and the `terraform azure-functions` job has a timer race where the step's
  grep can run before the host flushes its log — a rerun is the first fix,
  not a code change. `TestAnAppsFQDNSurvivesARestart` and
  `TestARelativeHomeIsAbsoluteInTheRunningServer` are FIXED; a new failure
  in either is a finding, not a flake.
- Test first, then implement, then **inject the bug and watch the right
  test fail**. Ten injections were run for this job, five per built item,
  and all ten bit. An injection that does not compile, or that a `-run`
  pattern does not select, proves nothing — `go test` runs vet, so a build
  failure can look like a pass if you read only the exit line.
- Prove it with the real client. Both built items were proved against a
  real k3s cluster with aws-cli 1.40.33 and kubectl: a role named only in
  `mapRoles` authenticated as `viewer-from-configmap` in group
  `view-only`, an unmapped role was refused with a reason naming the
  ConfigMap, both forward mode moves answered `Successful`, both backward
  moves were refused by the CLI, and the ConfigMap stopped deciding once
  the cluster reached API.
- **`AWS_ENDPOINT_URL` must be unset for kubectl**, which CLAUDE.md records
  and which bites immediately here: `aws eks get-token` presigns offline,
  so with the variable set the token names `localhost` and the webhook
  refuses it, with kubectl printing only `Unauthorized`. Use `env -u
  AWS_ENDPOINT_URL kubectl ...` and keep the variable for `aws eks` itself.
- The visualizer's `/api/events` is a STREAM, so `curl` on it hangs rather
  than returning JSON. To read a token-review refusal, POST the
  TokenReview document to `/_nimbus/eks/{cluster}/token-review` directly —
  the same document the API server sends.
- `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test
  ./internal/core/` (the documentation guards) and `node --test
  'test/ui/*.test.js'` before finishing. `TestTheRoadmapHeadCountsWhatLaterHolds`
  will catch a head count you bump without adding the entry — it caught
  exactly that in this job.
