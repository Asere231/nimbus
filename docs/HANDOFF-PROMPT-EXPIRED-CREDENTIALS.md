# Handoff — expired credentials

Written 2026-12-15 on the Mac, against `main` at `9f13827`. Assumes zero
context: everything needed to pick this up is below.

## What this was

The last item on the decided list: **expired credentials stop working.**
It was kept last because it was the biggest behaviour change left —
Nimbus verified no signature, so an expired credential still worked
everywhere. After this, only the shortcomings page
(`docs/SHORTCOMINGS.md`) remains, and it comes after this job so that it
can describe this as done.

## Done

Two commits, pushed to `main`:

- `3aa09c9` — Refuse a credential that has expired, on Azure and AWS
- `9f13827` — Docs: an expired credential stops working

### What was measured first, before anything was built

The whole credential surface was inventoried across the three clouds, and
the two gaps were confirmed live rather than reasoned about:

- **Azure.** An access token whose `exp` claim read **December 2016**
  (`1481982717`) was accepted. With Owner assigned to its `oid` it
  authorized an ARM read byte for byte as a fresh one did — 403 before
  the grant, 404 after it, where 404 means the resource group is absent
  and authorization *passed*. `objectIDFromToken` read only `oid`.
- **AWS.** `aws sts assume-role` handed back `ASIA7C755B528F26B4B6` with
  a fifteen-minute `Expiration`. That key — sent with a **wrong secret**
  and a **garbage session token** — still reported
  `arn:aws:iam::000000000000:role/reader` from `get-caller-identity` and
  still listed S3. The credential was a pure function of the role's ARN:
  no issuance, no session, no deadline. `Expiration`, `SessionToken` and
  `SecretAccessKey` were all decoration. Nothing read
  `X-Amz-Security-Token` at all.
- **GCP was already correct** and became the template: its token registry
  reports an expired token as absent, and an unknown `ya29.` token
  resolves to `nimbus-unknown-token`, which holds no bindings. Verified
  live: 403 naming it.

Already enforced before this job, and untouched by it: storage SAS
(`se`/`st`), user-delegation SAS (`ske`), presigned URLs, the EKS
`get-token` 15-minute window, the web-identity token on the way *in*, the
GCP JWT-bearer assertion, GCP signed URLs, and the ACR registry token
(which the `registry:2` container verifies itself).

### The design decision that mattered, and why it was safe

**Do the clients refresh?** If not, enforcement would break long applies.
This was settled by measurement, not reasoning: the token lifetime was
temporarily cut to **60 seconds** with the check on, and

- an **82-second** `terraform apply` of `examples/terraform/azure-storage`
  presented **zero** expired tokens;
- `az group list` at **t+80** presented a fresh one (it was then refused
  on permissions, which proves the `oid` had been read and the request
  reached authorization).

So MSAL and go-azure-sdk both re-request before expiry. On the AWS side,
botocore's defaults are a **15-minute advisory** and **10-minute
mandatory** refresh window (`credentials.py`,
`_DEFAULT_ADVISORY_REFRESH_TIMEOUT`), and it refuses `DurationSeconds`
below **900** client-side — so a minimum-length credential is *born*
inside the refresh window and botocore can never present an expired one
from a refreshable source. The case enforcement actually bites is a
credential **pasted into a shell's environment**, which botocore treats
as static and never checks: exactly what a learner does with the output
of `aws sts assume-role`.

### What was built

**Azure** (`internal/azure/tokenexpiry.go`, new). `checkBearerWindow`
reads `exp` and `nbf` from the bearer JWT and refuses:

- **401 `ExpiredAuthenticationToken`**, naming the instant it expired;
- **401 `InvalidAuthenticationToken`** for a window that has not opened,
  naming the instant it opens.

Wired in `route()` **before** the `--enforce-iam` block, with
`isIdentityPath` exempting the token endpoint, the OpenID document,
instance discovery and the metadata document. `objectIDFromToken` now
shares one decoder (`bearerClaims`) with the window check, so the two
cannot disagree about what a token says.

**AWS** (`internal/aws/sessiontoken.go`, new). The deadline rides in the
**session token**, `nimbus/<session id>.<deadline base36>.<mac>`, and
`checkSessionToken` refuses an expired one with **403
`ExpiredTokenException`** and AWS's own sentence plus the instant. Wired
in `route()` beside `checkPresign`. Minted with a deadline by
`assumeRole`, `assumeRoleWithWebIdentity` and the EC2 IMDS credential
path; `Expiration` and the token's deadline are now one instant.

**Key Vault's data plane** gets a `Handler.Expired` predicate
(injected — the package has no business knowing what an Entra JWT looks
like) and **challenges** an expired token with its usual 401 rather than
refusing it, so an SDK fetches a token and retries.

### Decisions, and whose they are

- **Authentication, not authorization.** Both are refused before any
  policy check and whether or not `--enforce-iam` is on — the placement a
  SAS's `se` and a presigned URL's deadline already had, because real ARM
  and real AWS have no mode in which an expired credential is honoured.
- **The AWS deadline is in the session token, not the access key.** Three
  things depend on the key staying a pure function of the role's ARN:
  `callerForKey` maps a key back by *derivation* rather than lookup,
  `--profile rolename` resolves because a key that is a role's name names
  it, and both survive a restart because neither is stored. A deadline in
  the key would have cost all three and needed a registry to reattach —
  the shape that lost CloudWatch log groups across a restart. Real AWS
  puts the expiry in the session token too, so the faithful place and the
  cheap place are the same place.
- **The deadline is MAC'd**, with `SigningKey.Derive("aws/session-token")`
  — stable across a restart because the key lives in `--home`, with a
  per-process random fallback where there is no signing key (the same
  fallback and reasoning as a Key Vault backup's seal secret). The mac is
  checked **before** the clock, because a token whose deadline has been
  moved is not a question about time.
- **Absent is not expired.** A token with no `exp`, and a session token
  with no deadline in it (`nimbus/<32 hex>`), are accepted. Every
  authorization test in `internal/azure` issues a token with no `exp`
  (`asPrincipal` does), `aks_access.go` reads one, and every example here
  sends no session token at all (`access_key = "rolename"` carries none).
- **No clock-skew allowance**, matching the SAS path, the presigned-URL
  path and GCP's registry: client and server are the same machine, and an
  emulator refusing a credential over a clock difference could only be
  reporting its own clock. The window is inclusive at both ends
  (`now.After(exp)`, `now.Before(nbf)`), the comparison the SAS path
  already uses.
- **AWS's error shape is sourced; Azure's is not.**
  `ExpiredTokenException`, **403** and "The security token included in
  the request has expired. Request a new security token and try again."
  are on AWS's STS CommonErrors page, and botocore's own `sts` model on
  this machine declares that spelling. The bare **`ExpiredToken`** that S3
  is widely reported to send could **not** be sourced — it appears in
  exactly one unrelated service model (`taxsettings`) in botocore's whole
  data directory — so the sourced spelling is used on every service and
  the divergence is stated. For Azure, checked 2026-12-15: Microsoft's
  Entra error-code reference gives the codes for a token outside its
  window (**AADSTS500133** "Assertion isn't within its valid time range",
  AADSTS50013 whose reasons include "-expired", AADSTS50173) and **no HTTP
  status for any of them**, and never mentions ARM,
  `management.azure.com`, `ExpiredAuthenticationToken` or
  `InvalidAuthenticationToken`; the REST API overview describes no error
  body. So the 401 and both spellings are Nimbus's choices, stated as
  such. Real Entra folds both halves into one code; Nimbus names them
  apart because the message is the whole of the diagnosis.

### Skipped, deliberately, each recorded under Known limits

- **A Lambda's execution-role credentials carry no deadline.** They go
  into the container's environment at `docker run`, and Docker cannot
  change a running container's environment. Real Lambda refreshes them in
  place; Nimbus cannot, so a deadline would stop a function that merely
  *stayed up*, with no way at all to recover. Pinned by
  `TestALambdasCredentialsCarryNoDeadline`, and visible in a running
  container: its `AWS_SESSION_TOKEN` is the dot-less form.
- **A container app's `getAuthToken` carries none either.** Its expiry is
  in the ARM reply rather than in the token, which is a bare HMAC, and
  `az` fetches a fresh one on every command.
- **A forged credential is still accepted.** Only the deadline is checked.
  That is the standing bargain — the credential IS the claim of identity —
  and it is why expiry is the only half that could be enforced: the
  deadline rides in a token Nimbus issued and MAC'd, so it can be
  verified, while an identity claim cannot.

### Teeth-checks

Eleven injections, each **verified in effect** before the run (grepped for
the injected text and the count printed) and each confirmed to bite,
naming the right thing. Run with `-count=1` on a small copy of the tree
(`internal`, `cmd`, `go.mod`, `docs`, `README.md` — copying `examples/`
fills the disk).

Azure: `exp` never refuses; the check gated on `--enforce-iam` instead of
unconditional; `nbf` never refuses; the identity-path exemption removed.
AWS: the deadline never checked; gated on the flag; the mac not verified;
`Expiration` disagreeing with the token's deadline; a Lambda given a
deadline; the access-key derivation moved; a deadline-less legacy token
refused.

**Two of the eleven first reported nothing and were redone.** One did not
compile (`lambda_credentials.go` has no `time` import), which reports as
`[build failed]` and proves nothing; one printed no detail because the
grep pattern missed. Both bit once redone properly. This is the fourth
and fifth time an injection has silently failed to apply in this
repository — **grep for the injected text and print the count before
running the test.**

**One of my own tests was wrong, not the code.**
`TestATokenExpiringThisInstantIsStillValid` used `now.Truncate(time.Second)`
as `exp`, which puts it in the *past*, so the test failed against correct
code. `exp` is a unix second and the handler reads `time.Now()` with a
sub-second remainder, so a request-level test of "expires this instant"
measures rounding rather than the comparison. It was replaced by
`TestTheValidityWindowIsInclusiveAtBothEnds`, which calls
`checkBearerWindow` directly with `now` chosen — the "assert the
invariant directly" rule.

### Live proof

Against a real server with `--clouds azure,aws,gcp --enforce-iam`:

- **Azure.** The exact token that returned 404 (authorized) that morning
  now returns
  `401 {"error":{"code":"ExpiredAuthenticationToken","message":"The access token expired at 2016-12-17T14:25:53Z. Request a new token and try again."}}`.
  The fresh control still returns 404.
- **AWS, with the real CLI.** A live credential: `aws s3 ls` worked. An
  expired one (minted via curl with `DurationSeconds=1`, which botocore
  refuses client-side) on the **same access key**:
  `An error occurred (ExpiredTokenException) when calling the ListBuckets operation: The security token included in the request has expired. Request a new security token and try again (it expired at 2026-12-15T13:26:12Z).`
  Same on `get-caller-identity`, so both error envelopes carry it.
- **Tampering.** Moving the deadline 100 hours out while keeping the mac,
  and flipping one mac character on a live token, are both refused:
  `(the session token's deadline does not match its signature)`.
- **Controls.** A request with no session token at all (which is every
  example here) still works.
- **Key Vault's data plane**, end to end with `az`: `az keyvault key list`
  returns both kids through the challenge with a live token. Before the
  role was granted it was refused on *permissions*
  (`Microsoft.KeyVault/vaults/keys/read`), which is itself the proof that
  the challenge completed and a token was fetched.
- **Lambda**, end to end: the handler ran, wrote to DynamoDB with its
  execution-role credential, and `docker inspect` shows
  `AWS_SESSION_TOKEN=nimbus/9acee73c224b713dca34c1b11b29f04f` — the
  dot-less, deadline-less form.
- **IRSA**, both paths of `examples/terraform/aws-irsa/verify.sh`: a pod
  calls `AssumeRoleWithWebIdentity` itself, gets a session credential that
  now carries a deadline, reads the bucket it is granted and is refused
  the one it is not.

### Terraform

| Example | Result |
|---|---|
| `azure-keyvault` | applied, plan clean (exit 0), destroyed (5) |
| `azure-storage` | applied during the 60-second-token probe |
| `aws-iam-enforced` | refused at step 3 as documented, granted at step 4, plan clean, destroyed (4) |
| `aws-serverless` | applied, plan clean, handler invoked and wrote, destroyed (6) |
| `aws-irsa` | applied, `verify.sh` passed both paths, destroyed (12) |
| **NovaBank IaC** (`~/workspace/novabank-iac`, `us-a`) | applied in **3m25s**, **42** resources in state, plan clean (exit 0), destroyed (**40**) |

No containers and no volumes left afterwards (`docker ps -a` 0,
`docker volume ls` 0).

### Checks

`gofmt -l .` clean, `go vet ./...` clean, `go test ./...` all packages ok,
`go test -race ./internal/aws/ ./internal/azure/...` ok,
`node --test 'test/ui/*.test.js'` 123 pass / 0 fail,
`go test ./internal/core/` ok (the head counts).

Roadmap head counts updated and guarded: **119 Shipped**, **34 Known
limits**, **1 Intake**.

### Disk

Free space on `/System/Volumes/Data`: **12Gi before**, **10Gi after**
(228Gi total, 95% used throughout). `docker system prune -f` and
`docker volume prune -f` both reclaimed 0B at the start — nothing was
stale. `docker volume prune -f` run again at the end, also 0B. No cache
clearing was needed. Emptying Trash is Bryan's.

## What remains

**One item: the shortcomings page**, `docs/SHORTCOMINGS.md`. It was
deliberately left until after this job so that it can describe expiry
enforcement as done. It is the last item on the decided list.

Nothing from this job is unfinished. The two skipped credentials are
decisions with reasons, recorded under Known limits and pinned by tests,
not loose ends.

## CI

**Run 49554246197 on `9f13827` is GREEN: all 30 jobs success**, read on
the pushed commit. Notably `test (macos-latest)` with `steps=13`, so it
really ran rather than being the `steps=0` no-runner cancel; and the jobs
that exercise exactly what changed all passed — `terraform *-enforced
(--enforce-iam, all three clouds)`, `terraform aws-irsa (k3s, a pod
assumes a role)`, `terraform aws-serverless (Lambda + DynamoDB)`,
`terraform azure-keyvault (keys, certs, az crypto)`, both `restart with
--persist` jobs, the three SDK harnesses and `terraform examples
(windows)`.

Read the run on the commit you pushed — `gh run list` shows several;
check the `headSha`. Known
non-failures are in `docs/ROADMAP.md` § `Reading CI`: `test
(macos-latest)` sometimes `cancelled` with **`steps=0`** (no runner
allocated); the closed-pipe chain, after which a new red from a pipe is a
new shape to measure; the Windows `waitSettled` failure seen once on
2026-12-11, recorded unmeasured — a recurrence is a finding to measure,
not a flake to rerun past; and Docker Hub auth outages (`failed to fetch
oauth token ... 504`), which fail image pulls before Nimbus runs — rerun
only the failed jobs. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed** — a new
failure in either is a finding to investigate, not a flake to rerun.

## For whoever picks this up

Read `CLAUDE.md` first — the ground rules and every protocol fact so far,
including the nine this job added. Follow it exactly, especially: write
only what was measured, and never claim a step passed that was not run.
Then `docs/IAM.md` (which now has a section of its own on expiry) and
`docs/ROADMAP.md`.

Work on the **Mac**, not on Windows: the Mac is where Nimbus is
developed, where this work was done and where CI runs from. Windows is
for verifying a finished change afterwards.

Measure before designing. Present the plan and wait for approval before
editing. Test-first, teeth-check every test with `-count=1` on a small
copy of the tree, and **grep for the injected text before running** —
an injection that did not apply reports a clean pass indistinguishable
from a toothless test. Prove each finding live with the real client.
Remove containers with `-v` and run `docker volume prune -f` after.
Check disk before starting (`df -h /System/Volumes/Data`,
`docker system df`) and report free space before and after. Push only at
the very end, then read CI **on the commit you pushed**, including a
docs-only one. Write a handoff, commit and push it, and print it in full.
No secrets. Do not invent progress you did not verify.
