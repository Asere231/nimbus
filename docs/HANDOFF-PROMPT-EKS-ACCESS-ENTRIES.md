# Handoff: EKS access entries, and what comes after

Paste this whole file as the first message of a fresh Claude Code session.
It assumes nothing from any earlier conversation. It contains no secret,
token or password. Every credential below is a lab placeholder that Nimbus
accepts and real AWS or Azure would not.

## What Nimbus is

Nimbus is an offline cloud emulator written in Go; the main module is
stdlib-only. It serves Azure, AWS and GCP from one process, with a live web
visualizer at http://localhost:4700. Real clients drive it unmodified:
Terraform, `az`, `aws`, `gcloud`, `kubectl`, and the vendors' SDKs. The
owner, Bryan, studies enterprise cloud architecture at work with no network,
which is why it exists.

- GitHub is `github.com/Asere231/nimbus`, branch `main`. The version is
  0.29.0, plus an `## Unreleased` section in `docs/CHANGELOG.md`.
- The Mac checkout is `/Users/bryananeyrohernandez/nimbus`. Develop on the Mac.
- Read `CLAUDE.md` first. It holds the ground rules and every protocol fact
  measured so far. Then read `docs/ROADMAP.md`. Its "Later" section is
  sorted into Shipped, Known limits and Intake. **An Intake item is built
  only when a study design needs it, one item per session, and only with
  Bryan's say-so.**
- Build with `go build -o bin/nimbus ./cmd/nimbus`.
- Run these checks before any commit: `gofmt -l .`, `go vet ./...`,
  `go test ./...` and `go test -race ./internal/...`. If the visualizer
  changed, also run `node --test 'test/ui/*.test.js'`.

## What was done (2026-12-03)

Before this work, every request to an EKS cluster authorized as
`system:masters`. Now **EKS access entries decide who reaches a cluster and
what they may do.** The code is in `internal/aws/eks_access.go` (the API),
`eks_access_policies.go` (the policy tables) and `eks_auth.go` (the two
webhooks), with wiring in `eks.go`, `server.go` and `authz_targets.go`.

**The API.** These calls round-trip and persist with `--persist`:

- create, describe, list, update and delete an access entry;
- associate and disassociate an access policy, list associated policies,
  and list access policies.

An entry maps a principal ARN (a role, a user, or the account root) to a
username and Kubernetes groups. Only type `STANDARD` is accepted. Groups
and usernames starting `system:`, `eks:`, `aws:`, `amazon:` or `iam:` are
refused, because `system:masters` in an entry would be a back door around
the policies. A duplicate entry gets 409 `ResourceInUseException`. The
default username is `arn:aws:sts::{acct}:assumed-role/{name}/{{SessionName}}`
for a role. An association is a policy plus a scope: `cluster`, or
`namespace` with names that may use `*` globs. A policy Nimbus cannot
evaluate is refused when you associate it. Every call is classified for
`--enforce-iam`.

**Authentication modes.** These were measured against aws provider 5.100.0
with a recording listener.

- **CONFIG_MAP.** A cluster created with no `accessConfig` is CONFIG_MAP,
  which is the API's documented default. The provider sends no
  `accessConfig` when the `access_config` block is omitted. In this mode
  only the cluster's creator gets in, as `system:masters`, and the
  access-entry API answers `InvalidRequestException`. aws-auth is NOT
  modelled.
- **API and API_AND_CONFIG_MAP.** The creator gets a visible
  `AmazonEKSClusterAdminPolicy` entry when
  `bootstrapClusterCreatorAdminPermissions` is true, which is the API
  default. The provider sends an explicit `false` when the block is
  present without that field.

**How a request is decided.** Each cluster gets its own two webhooks, and
no shared webhook remains:

- `/_nimbus/eks/{cluster}/token-review` (authentication);
- `/_nimbus/eks/{cluster}/authorize` (SubjectAccessReview).

Their kubeconfigs are written per cluster into one directory mounted at
`/etc/rancher/k3s/nimbus-webhooks`, and deleted with the cluster. k3s runs
with `--authorization-mode=Node,RBAC,Webhook` and all three webhook caches
at 1s.

1. The token review decodes the `aws eks get-token` token, a presigned STS
   `GetCallerIdentity` URL, and takes the access key from `X-Amz-Credential`.
2. That key resolves to a principal through the same `callerForKey` every
   AWS call uses. An unmapped key is the account root.
3. The review checks the token's age against a ±15-minute window from
   `X-Amz-Date`, and admits the principal only if it has an entry. In
   CONFIG_MAP mode it admits only the creator.
4. The authorize webhook finds the entry through `extra.canonicalArn` and
   evaluates its policies.

The authorize webhook answers `allowed: false` and never `denied: true`,
so it is a union with in-cluster RBAC, which is how AWS documents it. Its
`reason` names the policy and scope that decided, and kubectl shows that
reason in its Forbidden message.

A cluster created before this change uses the old shared path. That path
now refuses every token with a reason that says to recreate the cluster.

**The policy mapping.** The four policies are transcribed row for row from
AWS's "Review access policy permissions" page (read 2026-12-03). They are
evaluated in the webhook and never written into the cluster as RBAC
objects.

- `AmazonEKSClusterAdminPolicy`: everything, including non-resource URLs.
- `AmazonEKSAdminPolicy`: the apps, batch, autoscaling, networking, policy
  and core workloads read and write; secrets and `pods/exec`; and
  `roles`/`rolebindings`. It does not cover ClusterRoles.
- `AmazonEKSEditPolicy`: what Admin has, except roles and rolebindings.
- `AmazonEKSViewPolicy`: read-only, with no secrets and no `pods/exec`.

A subresource is matched as `resource/subresource`, so `pods` does not
cover `pods/exec`. A namespace scope never covers a cluster-wide request
(`-A`) or a non-resource URL. Associations are a union. Any other policy
ARN is refused when associated.

**Tests.** There are 24 new tests in `internal/aws/eks_access_test.go`.
`TestTokenReviewAuthenticatesAsClusterAdmin` was removed from
`eks_test.go`, because it asserted the old system:masters behaviour. For
the teeth-check, 13 bugs were injected one at a time, and each made a named
test fail:

- everyone back to system:masters;
- View may delete;
- a deleted entry still works;
- the namespace scope ignored;
- the legacy path says yes;
- a subresource ignored;
- CONFIG_MAP accepting entries;
- reserved names allowed;
- stale tokens accepted;
- the webhook args not wired;
- create unclassified;
- an association moving `modifiedAt`;
- webhook files not removed.

Two tests had no teeth at first and were fixed. The commit message of
`4cddd68` says "fifteen" injected bugs; the real count is **thirteen**.

The final local runs all passed: `gofmt -l .` listed 0 files, `go vet
./...` was clean, `go test ./...` and `go test -race ./internal/...` both
exited 0, and `node --test 'test/ui/*.test.js'` passed 121 tests.

**Real-client proof.** This was all done on the Mac, against a `--persist`
scratch server, with aws-cli 1.40.33, kubectl, and Terraform 1.16.4 with
aws provider 5.100.0.

- `aws eks` calls, all exit 0:
  - create a cluster with `--access-config authenticationMode=API`;
  - create-access-entry;
  - associate-access-policy (View, cluster scope);
  - list-access-entries, which showed the viewer plus the root creator;
  - describe-access-entry;
  - list-associated-access-policies;
  - list-access-policies, which returned 4.
- kubectl, with tokens from `aws eks get-token`:
  - the creator could `get nodes`;
  - the viewer could `get pods -A` and `get deployments`;
  - the viewer was Forbidden for create, delete and `get secrets`, and the
    reason named `AmazonEKSViewPolicy`;
  - a role with no entry got `Unauthorized`;
  - `auth whoami` showed the entry's username and group.
- Revocation: after delete-access-entry, the viewer got `Unauthorized`
  two seconds later. Recreated with View scoped to `default`, the viewer
  could read `default` and was Forbidden in `kube-system`.
- Terraform: an `aws_eks_cluster` in API mode, two `aws_eks_access_entry`
  resources, and two `aws_eks_access_policy_association` resources (View
  on the cluster, and Edit on `team-*`).
  - The apply added 10 resources and exited 0. `plan -detailed-exitcode`
    exited 0.
  - The View role could read and was Forbidden to create.
  - The Edit role could create in `team-a`, and was Forbidden in `default`
    and for `-A`.
- After a `--persist` restart, every decision held again and the plan was
  still clean.
- A CONFIG_MAP cluster: create-access-entry returned
  `InvalidRequestException`; the creator was `system:masters`; any other
  role got a 401.
- `terraform destroy` exited 0. The clusters were deleted, no containers
  were left, and `state.json` held no EKS resources.

**Commits:**

- `4cddd68`: access entries, with tests.
- `6622b59`: a visualizer badge and the `docs/RESOURCES.md` rows.
- `613c880`: ROADMAP (Intake to Shipped), CHANGELOG and CLAUDE.md facts.
- `4bd69b8`: the webhook files are written by the create handler rather
  than by the background start (a CI race; see below).
- `b72d890`: the restart test waits for the background start to settle.
- The commit carrying this file.

## CI

The first run, **47229437135** on `613c880`, was red on two legs: `oldest
supported Go` and `test (windows-latest)`. Both failed with `t.TempDir`'s
cleanup reporting `directory not empty`. The EKS provisioning goroutine was
writing the per-cluster webhook files into the data directory after the
test had returned. That was a race my change introduced. Every Terraform
job, including `aws-eks` and `aws-irsa`, passed on that run.

- `4bd69b8` moved the write into the create handler.
  `TestDeletingAClusterRemovesItsWebhookFiles` now asserts the files exist
  the instant CreateCluster answers. With the write moved back into the
  goroutine, it failed 20 times out of 20. Its run, **47230474268**, was
  then red on `test (ubuntu-latest)` with the same symptom from a second
  writer: the goroutine saving FAILED into `state.json`, which my
  restart test did not wait for.
- `b72d890` made that test wait for FAILED. Its run, **47232288509**, is
  **success on all 30 jobs**, including `test` on macOS, Ubuntu and
  Windows (12 steps each), `oldest supported Go`, `terraform aws-eks`,
  `terraform aws-irsa` and `terraform *-enforced`.

The commit carrying this file runs separately, so read that run too. The
`test (macos-latest)` leg is sometimes `cancelled` with `steps=0`, which
means the runner queue gave up and nothing ran. Check a job's step count
before blaming a change, and rerun with `gh run rerun <id> --failed`. The
terraform azure-functions job has flaked once before.

## Out of scope for this work (none of it built)

- aws-auth ConfigMap mapping.
- Changing a cluster's authentication mode (`UpdateClusterConfig`).
- Access entry types other than `STANDARD`: EC2, FARGATE_LINUX, and so on.
- Access policies other than the four above.
- Fargate and add-ons.
- OIDC and IRSA, and Lambda execution roles (both untouched).
- GKE's own `system:masters` gap, and AKS.

These are recorded in ROADMAP's EKS residual gaps.

## Found, not fixed (report-only)

No new Nimbus bug was found outside access entries. These are still open
from earlier sessions:

- Set Container Metadata is not persisted.
- An ARM container update does not reach the data plane's public access
  level.
- `az ... --as-user` fails client-side.
- Every Key Vault key bundle says `"managed": false`.
- The Key Vault SDK harness's CHALLENGE check fails after a `--persist`
  restart.
- The `storage-blob-preview` az extension cannot drive the blob data plane.

## What remains (none of it is started)

Each is its own session and needs Bryan's go-ahead first. Do ONE.

1. **A Key Vault name that is not global** (Intake). Nimbus accepted a
   second vault of the same name in another resource group, and the data
   plane keys vaults by name. Real Azure vault names are globally unique.
2. **Module-call plan refs** (Intake). The plan overlay reads
   `configuration.root_module` references only, so it cannot relate pending
   resources declared inside a `module` call.

Do NOT build a Postgres engine, a WAF, or the Fraud fail-open/closed
decision. Those are Bryan's standing exclusions.

## Rules

- Follow `CLAUDE.md` exactly:
  - keep the main module stdlib-only;
  - real clients are the spec;
  - test first;
  - check a test's teeth by injecting the bug;
  - prove it with the real client;
  - never claim a step passed that was not run.
- If a test finds a real Nimbus bug outside your item, STOP. Report the
  exact client call and response. A runtime fix needs its own plan and
  Bryan's approval.
- No network at runtime. A one-time download needs Bryan's explicit yes.
- Use lab credentials only:
  - Azure: tenant `00000000-0000-0000-0000-000000000001`, client
    `00000000-0000-0000-0000-000000000002`, secret `nimbus`;
  - AWS: access key `nimbus`, secret `nimbus`;
  - an IAM role or user NAME also works as an access key.
- To run Terraform offline, point `TF_CLI_CONFIG_FILE` at an empty file,
  then run `terraform init -plugin-dir=$HOME/.terraform.d/plugin-cache`.
- To run a server without touching `~/.nimbus`, use `--home <scratch>`.
  First copy `nimbus-ca.pem` and `nimbus-ca-key.pem` into
  `<scratch>/certs`, so the CA stays the trusted one.
- Shell traps on the Mac:
  - macOS has no `timeout` command.
  - `/api/events` streams and never ends.
  - zsh does not word-split `$var`; use a function or an array.
- Commit test-first, one commit per piece. End each message with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Commit only
  files you changed. Never stash, reset or switch branches.
- Push `main`. Read CI with `gh run list` and `gh run view --log-failed`,
  and fix what is red before calling the work done.
- **When you finish, write your own handoff the same way:** a
  self-contained `docs/HANDOFF-PROMPT-<ITEM>.md` that covers what was done
  (commits, CI run id), the proof, what is out of scope, what remains, and
  these rules. It must contain no secrets. Commit it, push it, and print it
  in full.
