# Handoff: a Lambda handler calls as its execution role; EKS re-measured; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The Intake entry "Lambda and the AKS and GKE clusters authorize the API
call, not what is behind it" was narrowed to Lambda and EKS, as Bryan
approved. A Lambda handler now calls AWS as its execution role. EKS was
measured and needed no change. GKE and AKS stay in Intake.

### Measured before

On a scratch server (`--clouds aws --enforce-iam`) with aws-cli 1.40.33,
kubectl v1.36.1 and k3s v1.34.12.

- **Lambda.** Function `probe` (python3.12, boto3) with role `fnrole`,
  whose policy allows only `s3:ListBucket` on `data` and `s3:GetObject` on
  `data/*`. The handler reported
  `{"key":"nimbus","arn":"arn:aws:iam::000000000000:root","put":"allowed"}`.
  The cause: `lambdaEnv` hard-coded `AWS_ACCESS_KEY_ID=nimbus`, and an
  unmapped key resolves to the account root, which is unrestricted.
- **EKS**, an API-mode cluster with one role per access entry, tokens from
  `aws eks get-token` (run kubectl with `env -u AWS_ENDPOINT_URL`):

  | Caller | read pods in `team-a` | create configmap `team-a` / `team-b` | list secrets | create a Role | exec |
  |---|---|---|---|---|---|
  | ClusterAdmin | yes | yes / yes | yes | yes | yes |
  | Edit (cluster) | yes | yes / yes | yes | Forbidden | yes |
  | View (cluster) | yes | Forbidden / Forbidden | Forbidden | Forbidden | no |
  | Edit, namespaces `team-a` | yes | yes / Forbidden | yes | Forbidden | yes in `team-a`, no in `team-b` |
  | no access entry | Unauthorized for everything |

  Every Forbidden names the deciding policy and scope. Edit reading
  secrets and exec'ing matches AWS: AmazonEKSEditPolicy is Kubernetes'
  `edit` role.

### Built, as Bryan approved

1. **The handler gets its execution role's credentials**
   (`internal/aws/lambda_credentials.go`, `lambda.go`). `lambdaEnv` sets
   `AWS_ACCESS_KEY_ID` = `sessionKeyFor(role)`, `AWS_SECRET_ACCESS_KEY` =
   `stableID(role+"/secret", 40)` and `AWS_SESSION_TOKEN`, the derivation
   `sts:AssumeRole` and EC2 instance metadata use. `callerForKey` maps the
   key back to the role, whose policies are read per call, so a policy
   edit applies without a redeploy. A variable the function's own
   configuration sets still wins, as before.
2. **Trust check**, decided when the container starts.
   `serviceMayAssume` (extracted from `ec2MayAssume` in
   `ec2_imds_creds.go`) evaluates the role's trust policy with
   `lambda.amazonaws.com` as a service principal. A role that does not
   exist or does not trust Lambda gives the handler
   `"ASIA" + stableID("unassumable/"+functionArn, 16)`, which matches no
   role.
3. **A temporary key that matches no role is refused, not root**
   (`principal.go`, `authz_request.go`). `callerForKey` answers an
   `ASIA...` key that matches no role or user as a principal with no
   policies (`unmatchedSessionKind`). `describePrincipal` says "the
   temporary access key ... (it matches no role: ...)". Plain keys such as
   `nimbus` still resolve to root. This also covers a deleted role's
   `AssumeRole` and instance-metadata keys, and EKS token review
   (`principalForKey` goes through `callerForKey`), where an unmatched key
   used to be the account root, a CONFIG_MAP cluster's admitted creator.
4. **No refusal at create.** Real Lambda refuses a create whose role it
   cannot assume; Nimbus accepts it, because many tests name roles they
   never create. Recorded in ROADMAP.

**EKS:** unchanged, kept under the existing access-entry tests.

## Commits

- `abb2c89` Tests: Lambda execution-role credentials and the unmatched
  temporary key
- `9b58afe` AWS fix
- `32d720c` Docs: ROADMAP (a new Shipped entry; the Intake entry narrowed
  to AKS and GKE; head counts 47 Shipped and 9 Intake), CHANGELOG
  Unreleased, CLIENTS.md, the aws-serverless example's role comment
  (which said "recorded, never enforced"), CLAUDE.md (two facts)
- this handoff doc

CI: run 47411738460 on `32d720c` (which includes both code commits), 30 of 30 jobs success, macOS leg all 12 steps.

## Proof

### Tests

In `internal/aws/lambda_credentials_test.go`:

- `TestAHandlerIsGivenItsExecutionRolesCredentials`: reads the env the
  container was really started with off the Docker fake, and the key
  resolves to the role through `GetCallerIdentity`.
- `TestAHandlersCallsAreDecidedByItsRole`: with that key a list and a read
  are allowed, a put is 403 naming `s3:PutObject` and the role.
- `TestAnUntrustedOrMissingRoleGivesTheHandlerAKeyThatIsRefused`
- `TestATemporaryKeyThatMatchesNoRoleIsRefusedNotRoot`: an unissued key,
  a deleted role's key, `nimbus` still root, and EKS `principalForKey`.

All four failed before the fix. The EKS tests in
`internal/aws/eks_access_test.go` pass unchanged.

### Teeth-checks

Each injection failed named tests (whole `internal/aws` package run):

- EKS authorizer answers `allowed: true` always: 7 tests, including
  `TestAViewerMayReadButNotWrite`, `TestEditMayNotTouchRolesAndAdminMay`,
  `TestANamespaceScopeGrantsOnlyItsNamespaces`,
  `TestAnEntryWithoutPoliciesAuthenticatesAndIsGrantedNothing`.
- A namespace scope covering every namespace:
  `TestANamespaceScopeGrantsOnlyItsNamespaces`, `TestAssociationsAreAUnion`.
- The handler's key put back to `nimbus`: the three Lambda tests.
- The trust check removed:
  `TestAnUntrustedOrMissingRoleGivesTheHandlerAKeyThatIsRefused`.
- The unmatched-key rule reverted: that test and
  `TestATemporaryKeyThatMatchesNoRoleIsRefusedNotRoot`.

### Checks

After the last code change: `gofmt -l .` empty, `go vet ./...` 0,
`go test ./...` no failures, `go test -race ./internal/...` no failures,
`node --test 'test/ui/*.test.js'` 122/122.

### Real clients

Rebuilt binary, scratch server (`--clouds aws --enforce-iam`, aws 4922),
aws-cli 1.40.33:

- `probe` with `fnrole` (trusts Lambda; List/Get on `data`):
  `{"key": "ASIA59833847B299BEAA", "token": true, "arn":
  "arn:aws:iam::000000000000:role/fnrole", "list": ["o.txt"], "put":
  "refused: ... role arn:aws:iam::000000000000:role/fnrole is not
  authorized to perform s3:PutObject ..."}`.
- After `put-role-policy` added `s3:PutObject`, the same container's put
  was `allowed`.
- After the role was deleted, `GetCallerIdentity` reported the bare key
  and list and put were refused, naming "the temporary access key ...
  (it matches no role ...".
- `probe2` with a role trusting only `ec2.amazonaws.com`: refused the same
  way.
- The kubectl matrix above, re-run on the new binary: identical.

Cleaned up: cluster and functions deleted, server stopped, no containers
left.

## Stated divergences (also in ROADMAP)

- No refusal at `CreateFunction` for a role Lambda cannot assume.
- A trust-policy change is seen only when the container restarts.
- `GetCallerIdentity` reports the role's ARN, not an
  `assumed-role/...` session ARN, as for any `AssumeRole` key.
- Credential expiry is not enforced.

No Nimbus bug was found outside this item, beyond the unmatched-key rule
it approved fixing.

## Out of scope (not built)

- GKE and AKS in-cluster authorization (still in Intake; each needs its own
  design: Google IAM onto Kubernetes, Entra ID with Azure RBAC).
- EKS Fargate, add-ons, changing authentication mode, non-STANDARD entry
  types, any change to how access entries are created.
- sshd.
- Every earlier report-only finding (listed in
  `docs/HANDOFF-PROMPT-INSTANCE-CREDENTIAL-MINTING.md`).

## What remains

The next Intake item named by Bryan: **real sshd in an instance**. Build
one per session, only after Bryan approves a written, measured plan.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers use `--home <scratch>` after copying `nimbus-ca.pem` and
  `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`, use
  non-default ports, are started from an absolute binary path and stopped
  by PID, and pass `--clouds` explicitly.
- For kubectl against EKS, unset `AWS_ENDPOINT_URL` (`env -u
  AWS_ENDPOINT_URL kubectl ...`) and pick the caller with
  `AWS_ACCESS_KEY_ID=<role name>`.
- A whole-package teeth-check run takes about 30 s per injection; five in
  one command exceed the 2-minute foreground limit, so run them in the
  background.
- Never stash, reset or switch branches. Quote zsh arguments containing
  `[`, `?` or `*`. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
