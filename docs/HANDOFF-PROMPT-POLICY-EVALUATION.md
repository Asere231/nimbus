# Handoff — policy evaluation over-grants

Written 2026-12-19 on the Mac. It assumes you have no context from earlier sessions.

- **Repository:** `/Users/bryananeyrohernandez/nimbus`, branch `main`. Nimbus is an offline cloud emulator in Go that covers Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the repository root first.
- **At the start:** HEAD was `cc88ee8`, level with `origin/main`.
- **Commits:**
  - `373bf77`: A, bearer tokens on Azure storage
  - `6beb878`: B, the two storage account switches
  - `6122419`: C, conditional grants on Azure and GCP
  - `418989c`: D, AWS permissions boundaries
  - `46f7c33`: E, AWS session policies
  - `c41e186`: F, AWS policy variables
  - `38b300a`: G, tag keys, set operators and session tags
  - `320964b`: H, S3 ACLs
  - `aad74c0`: the docs and counts
  - `7370783`: the test for transitive session tags
  - This handoff's own commit. Its hash is in the final report, not guessed here.

## What the job was

With `--enforce-iam` on, several policies and settings were accepted, read back correctly, and did not decide anything, so a request was allowed that the real cloud refuses. Tag keys (G) were the opposite: refused by name. Bryan approved building A to G and refusing S3 ACLs by name. Each was measured before any edit.

| | What it did before | What it does now |
| --- | --- | --- |
| A | Any bearer token was accepted on blobs, queues and tables; the word `junk` read a blob | The token must be current, from this tenant and for Storage, always (401). Under `--enforce-iam` a role must allow the operation (403). Shared Key and SAS are unchanged |
| B | `allowSharedKeyAccess: false` and `allowBlobPublicAccess: false` changed nothing | Both are enforced, with or without the flag |
| C | An Azure role assignment or GCP binding with a condition granted as if it had none | The condition is stored and read back. A request that needs that grant is refused, naming the condition; another grant still works |
| D | `--permissions-boundary` was dropped | It limits roles and users |
| E | `AssumeRole --policy` and `--policy-arns` were dropped | They limit the session, for web identity too. They travel in the signed session token |
| F | `${aws:username}` was plain text, so a Deny using it matched nothing | Filled in, with defaults and the `${*}`, `${?}`, `${$}` literals. One Nimbus cannot answer is refused by name |
| G | Tag condition keys were refused by name; session tags were dropped | `aws:RequestTag`, `aws:ResourceTag`, `ec2:ResourceTag`, `aws:PrincipalTag` and `aws:TagKeys` decide, with `ForAllValues:` and `ForAnyValue:`. Session tags need `sts:TagSession`; transitive ones are inherited |
| H | An ACL was stored and never evaluated | `private` and `bucket-owner-full-control` pass. Everything else is 400 `AccessControlListNotSupported` |

Every layer must allow, and any Deny wins. As AWS documents, a bucket policy that names a user steps over a boundary that says nothing; one that names the role does not.

Fixed along with G: the tags a launch gives its volumes were also put on the EC2 instance.

## Choices no page settles

These are Nimbus's own, and are stated in the code:

- The error codes for the two storage switches, for a session policy ARN that names nothing, and for session tags that break a rule.
- Set Queue Service Properties asks for `queueServices/write`, where Microsoft's table says read.
- `PackedPolicySize` is a percentage of the plain text, because AWS does not describe its format.
- `private` passes as an S3 ACL. A bucket whose ownership controls allow ACLs is refused too.
- When two tags differ only in the case of their key, the first one counts.

## How it was proven

- **Tests first**, then injected faults on a small copy of the tree with `-count=1`, each confirmed to be in the file before its run. One injection broke no test and was left: it is in D and changes only the wording of a refusal. One in G, which handed on every tag of a session instead of the transitive ones, was missed until a test with two tags was added after the docs commit; it is caught now.
- **Checks:** `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race` on the authz, aws, azure, storage and gcp packages, and 123 UI tests all pass.
- **One test failed on the way:** the docs edit dropped the sentence that counts condition keys, and `TestTheDocumentedConditionCountsAreRight` caught it before the commit. The sentence is back.
- **Live, az 2.90.0:** with `--auth-mode login`, a principal with no role was refused a blob; with Storage Blob Data Reader on the container it read and could not write or delete. Account-key auth failed on an account with shared keys off, and login worked.
- **Live, aws-cli 1.40.33 and boto3 1.45.5:** boundaries, session policies, policy variables, tags, chained sessions and ACL refusals, each in both directions.
- **Live, Terraform:** azurerm 4.81.0 with `storage_use_azuread` on an account with no shared key; aws 5.100.0 through a tagged, narrowed session of a role with a boundary, and the same configuration refused another team's bucket. The four enforced examples, `aws-basic` and `azure-storage` apply and then plan with no changes.
- **Controls unchanged:** against an enforcing server, with Shared Key, the Python SDK put, read and deleted a blob, read a snapshot after an overwrite, and was refused a write without the lease id. `test/storage-sdk` (blob, queue and table) passes.

## Found and not built

None of these is in the count of 74. All but the last are in ROADMAP's Shipped entry for this job:

- **Two Cloud Storage settings are accepted and do nothing.** With `publicAccessPrevention: enforced`, an `allUsers` binding still makes the bucket public. `predefinedAcl` on an upload answers 200 and grants nothing. The first is an over-grant in silence and looks like a small job.
- **A create that carries tags does not also ask for the tagging permission** AWS wants, such as `ec2:CreateTags`. `docs/IAM.md` lists it beside `iam:PassRole`.
- **A queue or table created on the data plane is not an ARM resource**, so a role cannot be assigned at its scope. Containers are mirrored.
- **`iam:PermissionsBoundary`, `sts:ExternalId` and similar condition keys** are refused by name.
- **A policy that names a role session's ARN matches nobody**, which refuses rather than grants.
- **`PutUserPolicy`, IAM groups, `GetSessionToken` and `GetFederationToken`** are refused by name, as before.

## Counts after

| | Before | After |
| --- | --- | --- |
| Total | 72 | 74 |
| Deferred work | 35, in 16 areas | 36, in 16 areas |
| Policy evaluation items | 3 | 4 |
| Known limits | 33 | 34 |
| Findings | 4 | 4 |
| Shipped | 140 | 141 |

The total went up because the one large item was split into what it left.

## What remains

Nothing in this job is half done. The four Policy evaluation items, which wait until Bryan picks one:

1. Evaluating the conditions on Azure role assignments and GCP bindings. The grant is refused today, so the direction is safe.
2. Key Vault access policies. They are stored and not read; roles decide on every vault. A principal allowed only by an access policy is refused.
3. A token's audience on ARM and Key Vault. ARM takes a token issued for Storage, and a vault takes one issued for ARM. Roles still decide.
4. Evaluating S3 ACLs instead of refusing them.

Service control policies, deny assignments, cross-account rules, and the organisation and MFA keys are Known limit 34.

## Disk

**12 Gi** free at the start and **14 Gi** at the end. `go clean -cache` freed about 5 Gi. `docker volume prune -f` reclaimed 0 B. No container is left, and every server this job started was stopped. Trash was not emptied; that is Bryan's.

## CI

The run was read on the pushed `headSha`, with each job's conclusion and step count.

- **`aad74c0`**, run `50519419127`: success, 30 of 30 jobs. None was cancelled or ran zero steps.
- **The test commit and this handoff** are pushed together. Their run is read after the push and reported in the final message.

## Instruction for the next session

Paste the next job's prompt. Follow it and `CLAUDE.md` exactly:

- Pull with `--ff-only` only, never over a dirty tree. If local `main` has commits `origin` lacks, stop and tell Bryan.
- Check disk space first, and report it before and after in the handoff.
- Measure first, edit nothing, present a plan, and wait for Bryan's approval.
- Keep messages to Bryan as short as possible. The handoff, ROADMAP and CHANGELOG entries and commit messages stay in full prose.
- Work test-first, with teeth-checks using `-count=1` on a small copy of the tree (`internal`, `cmd`, `go.mod`, `docs`, `README.md`), each injection confirmed in effect.
- Prove it live with the real clients, with the controls (blob put, get and delete, snapshots, leases) unchanged. Remove containers with `-v`, and run `docker volume prune -f` afterwards.
- Make one commit per change, and push only at the end. Before committing docs run `go test ./internal/core/`, and `go test ./internal/aws/` too: one test there reads ROADMAP.
- A new AWS, Azure or GCP request needs a row in that cloud's `iam_checked.json`, read from the provider's page.
- When an Intake item is built, change its items number in SHORTCOMINGS, the totals, and its Intake sub-bullet together; the guards fail otherwise.
- Read CI on the pushed `headSha`, including a docs-only commit. Known non-failures are in ROADMAP's "Reading CI" section.
- Write a self-contained handoff, commit and push it, and print it in full.

Write only what was measured, and never claim a step that was not run.
