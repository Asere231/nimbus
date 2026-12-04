# Handoff: instance credentials on AWS and Azure; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

Code running inside an instance can now authenticate as the instance, with
no key on disk, on all three clouds. GCP already did this (Milestone 26);
this item added AWS and Azure.

### Measured before

Measured on a scratch server with aws-cli 1.40.33 and Terraform 1.16.4 /
aws provider 5.x.

- **AWS.**
  - `run-instances --iam-instance-profile Name=app-profile` returned
    `IamInstanceProfile: None`, because RunInstances dropped it.
  - Inside the instance, `meta-data/iam/`, `iam/info` and
    `iam/security-credentials/` all answered 404.
  - With Terraform, an `aws_instance` with `iam_instance_profile` applied,
    and every later plan wanted `+ iam_instance_profile = "tfapp"`.
- **Azure.** A VM with a SystemAssigned identity got a `principalId`, but
  its container had no metadata listener. It had only `NIMBUS_VM_*`
  variables and the CA.
- **A stale claim.** The ROADMAP, README, LIMITATIONS and `vm.go` said Azure
  has no IMDS override. That was false. msal (1.39.0, and 1.36.0 inside
  az 2.90.0) and azure-identity (1.27.1) read
  `AZURE_POD_IDENTITY_AUTHORITY_HOST` in place of `http://169.254.169.254`.

### Shapes read verbatim on 2026-12-04

- **AWS**, from
  docs.aws.amazon.com/AWSEC2/latest/UserGuide/instance-metadata-security-credentials.html:
  - The credential document has `Code`, `LastUpdated`, `Type`,
    `AccessKeyId`, `SecretAccessKey`, `Token` and `Expiration`.
  - New credentials appear "at least five minutes before the expiration of
    the old".
  - The categories page did not load, so `iam/info` and the no-role answer
    are not from the documentation.
- **Azure**, from
  learn.microsoft.com/en-us/entra/identity/managed-identities-azure-resources/how-to-use-vm-token:
  - The request is `GET /metadata/identity/oauth2/token?api-version=2018-02-01&resource=...`
    with `Metadata: true`.
  - The response has `access_token`, `refresh_token`, `expires_in`,
    `expires_on`, `not_before`, `resource` and `token_type`. The numbers
    are strings.
  - A missing header gets 400 `bad_request_102`. A VM with no identity gets
    401 `unauthorized_client`.
- **botocore** `InstanceMetadataFetcher` (1.38.34):
  - It makes two GETs: the role listing, then the role's document.
  - It requires the four credential fields, and `Expiration` must be
    `%Y-%m-%dT%H:%M:%SZ`.
  - It treats a 200 carrying `Code` and `Message` as "no credentials".

### Built, as Bryan approved

**AWS** (`internal/aws/ec2_imds_creds.go`, `ec2_instance.go`,
`ec2_imds.go`, `authz_iam.go`):

1. RunInstances records `IamInstanceProfile.Name` or `.Arn`. An unknown
   profile is refused with `InvalidParameterValue`, in Nimbus's wording.
2. DescribeInstances echoes `iamInstanceProfile {arn, id}`.
3. IMDS answers three paths:
   - `meta-data/iam/info`: `{Code, LastUpdated, InstanceProfileArn,
     InstanceProfileId}`.
   - `meta-data/iam/security-credentials/`: the role name.
   - `meta-data/iam/security-credentials/{role}`: the full document.
4. The role is read through the profile on every request, so a role added
   or removed later is seen at the next read.
5. `AccessKeyId` is `sessionKeyFor(roleARN)`, the key `sts:AssumeRole`
   already derives. `callerForKey` maps it back to the role, so
   `--enforce-iam` evaluates the role's own policies, in full.
6. Credentials are minted fresh on each read, with an `Expiration` one hour
   out. Nothing new is persisted beyond the profile on the instance.
7. **Trust check.** If the role's trust policy does not let
   `ec2.amazonaws.com` perform `sts:AssumeRole`, the credentials path
   answers 200 `{Code: "AssumeRoleUnauthorizedAccess", Message,
   LastUpdated}`. The Code string is Nimbus's wording. This needed a
   `services` list on `rawPrincipal` and a `serviceKind` principal, the
   way `Federated` already had one. `"Principal": "*"` also admits EC2.
8. An instance with no profile, or a profile with no role, gets 404 on
   these paths. That is Nimbus's choice.

**Azure** (`internal/azure/vm_identity.go`, `vm.go`, `identity.go`):

1. Every VM gets a metadata listener and
   `AZURE_POD_IDENTITY_AUTHORITY_HOST=http://host.docker.internal:{port}`.
   This includes VMs without an identity, so the 401 is observable instead
   of a closed port. The approved plan said "a VM with an identity"; this
   one deviation was made so its own 401 case could be reached.
2. `GET /metadata/identity/oauth2/token` refuses as follows:
   - no `Metadata: true` header: 400 `bad_request_102`;
   - no `resource`: 400 `invalid_request` (Nimbus's wording);
   - no identity, or a selector that matches nothing: 401
     `unauthorized_client`.
3. The token comes from `accessTokenClaims`, extracted from `handleToken`
   so both mint the same claims:
   - `oid` is the identity's `principalId`;
   - `appid` is its `clientId`; a system identity's clientId is derived
     with `identityGUID(id, "system-client")`;
   - `aud` is the requested resource.
4. A selector (`client_id`, `object_id` or `msi_res_id`) picks among
   identities. Without one, the system identity is used, or a single
   user-assigned one.
5. With `--enforce-iam`, ARM RBAC decides by the identity's own
   assignments.

**GCP:** unchanged. `TestTheMetadataServerMintsATokenForTheInstancesServiceAccount`
pins it and still passes.

## Commits

- `2609759` Tests: EC2 instance credentials
- `a56c7a0` AWS fix
- `df6e40c` Tests: Azure VM IMDS token (with a 404 stub so the package
  compiles)
- `2909af1` Azure fix
- `662b848` Docs: ROADMAP (the metadata/credential Intake entry is now a
  Shipped entry; head counts 46 Shipped and 9 Intake), README, LIMITATIONS,
  CLI, the azure-vm example, CHANGELOG Unreleased, CLAUDE.md (four measured
  facts)
- this handoff doc

CI: run 47405318702 on `662b848` (which includes all four code commits), 30 of 30 jobs success, macOS leg all 12 steps.

## Proof

### Tests

AWS tests are in `internal/aws/ec2_imds_creds_test.go`:

- `TestAnInstanceWithAProfileGetsItsRolesCredentials`
- `TestAProfileNamedByArnWorksToo`
- `TestTheMintedCredentialsAreTheRoles`
- `TestAnInstanceWithNoProfileHasNoCredentials`
- `TestAProfileWithNoRoleHasNoCredentialsAndARoleAddedLaterDoes`
- `TestARoleThatDoesNotTrustEC2IsNotMinted`
- `TestAnUnknownProfileIsRefused`
- `TestDescribeInstancesEchoesTheProfile`

Azure tests are in `internal/azure/vm_identity_test.go`:

- `TestASystemAssignedIdentityGetsATokenForItsPrincipal`
- `TestAUserAssignedIdentityIsChosenByItsClientID`
- `TestAVMWithNoIdentityIsRefused`
- `TestATokenRequestNeedsTheMetadataHeaderAndAResource`
- `TestAVMIsToldWhereItsIMDSIs`
- `TestAnIMDSTokenIsGovernedByTheIdentitysAssignments`

Each new test failed before its fix. `TestAnInstanceWithNoProfileHasNoCredentials`
is the exception: it passes before and after, because it pins today's
correct answer.

### Teeth-checks

Each injection failed named tests.

- **AWS:**
  - minting with no profile fails 2 tests;
  - the wrong key fails 3;
  - no `Expiration` fails 1;
  - a skipped trust check fails 1.
- **Azure:**
  - minting with no identity fails 1;
  - `oid` set to the clientId fails 3;
  - no `expires_on` fails 1;
  - an unchecked header fails 1.

### Checks

These were run after the last code change:

- `gofmt -l .` is empty.
- `go vet ./...` is 0.
- `go test ./...` has no failures.
- `go test -race ./internal/...` has no failures or races.
- `node --test 'test/ui/*.test.js'` is 122/122.

### Real clients

All of these ran inside the instances, against a scratch server
(`--clouds aws,azure --enforce-iam`, aws 4912, azure 4911).

**EC2, image `python:3.12-slim`** (tag `nimbus:image`), with aws-cli 1.46.3
and boto3 pip-installed:

- `aws configure list` shows the source as `iam-role`.
- `aws sts get-caller-identity` returns `arn:aws:iam::000000000000:role/app`
  (exit 0).
- `aws s3 ls s3://data` is allowed (exit 0).
- `aws s3 cp` exits 1 with AccessDenied: "role ... is not authorized to
  perform s3:PutObject".
- boto3 reports credential method `iam-role`, the same role, and the same
  refusal.
- An instance whose role trusts only `lambda.amazonaws.com` gets the
  `AssumeRoleUnauthorizedAccess` document, and the CLI says "Unable to
  locate credentials".
- `run-instances` with an unknown profile prints the `InvalidParameterValue`
  refusal.
- The Terraform `aws_instance` with `iam_instance_profile` applies (7
  resources), then `plan -detailed-exitcode` is 0 ("No changes"). The
  instance reads its `tfapp` credentials.

**Azure VM** (ubuntu:24.04):

- `ca-certificates` and a venv with azure-identity 1.27.1 / msal 1.39.0 were
  installed, with the CA variables unset for pip only.
- `ManagedIdentityCredential().get_token(...)` returns a token whose `oid`
  is the VM's principalId.
- With a Reader assignment on the group, `GET rg` is 200.
- `PUT` of a VNet is 403 `AuthorizationFailed`, naming that object id.

Everything was cleaned up afterwards, with no leftover containers.

## Stated divergences (also in ROADMAP)

- Expiry is not enforced. Nimbus verifies no signature, so an expired
  credential still works, as `AssumeRole`'s do.
- An Azure principal with NO role assignments is unrestricted, an existing
  Nimbus rule.
- The 404 for no profile and the `AssumeRoleUnauthorizedAccess` string are
  Nimbus's choices.

No Nimbus bug was found outside instance-credential minting.

## Out of scope (not built)

- `AssociateIamInstanceProfile`, and replacing a profile on a running
  instance.
- The metadata listener after a `--persist` restart. `reattach.go` does not
  restore it until the instance next starts, so the credential path is
  missing until then.
- The literal 169.254.169.254 address.
- IMDSv2 token enforcement.
- Expiry enforcement.
- Azure IMDS's non-identity paths.
- App Service or Functions identity endpoints.
- Lambda credentials. A handler's own calls still arrive as root.
- EKS / Lambda in-cluster authorization.
- sshd.
- Every earlier report-only finding:
  - container metadata not saved to disk;
  - ARM public access not reaching the data plane;
  - the az `--as-user` crash;
  - Key Vault keys saying `"managed": false`;
  - the SDK harness CHALLENGE check after a restart;
  - a running deployment reporting `Creating`, and one stuck after a mid-run
    restart;
  - container apps' name-keyed `eventStreamEndpoint`;
  - `az resource show` without `--api-version`;
  - the bare `FreePort` in functions, k3s and ACR;
  - DynamoDB `Select=ALL_PROJECTED_ATTRIBUTES` with no index, and an index
    query's `LastEvaluatedKey` shape.

## What remains

The next Intake items named by Bryan:

- **EKS / Lambda in-cluster authorization**
- **real sshd in an instance**

Build one per session, only after Bryan approves a written, measured plan.

Do not redo finished items:

- blob snapshots / Copy Blob
- EKS access entries
- user-delegation SAS
- rotation policies
- the SDK harness
- the global vault name
- module-call plan refs
- deployment waiting
- the container app FQDN
- the container app port clash
- DynamoDB index projections
- the GCP role audit
- this item

## Rules that held

- Lab credentials only:
  - Azure: tenant `00000000-0000-0000-0000-000000000001`, client
    `00000000-0000-0000-0000-000000000002`, secret `nimbus`.
  - AWS: key and secret `nimbus`.
- No network at runtime. The network was used only to install client
  libraries inside proof containers.
- Scratch servers:
  - use `--home <scratch>` after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`;
  - use non-default ports (for example `--aws-port 4912 --azure-port 4911
    --azure-http-port 4915 --aws-tls-port 4914 --ui-port 4910`);
  - start them from an absolute binary path and stop them by PID;
  - pass `--clouds` explicitly, because the default is `azure` only.
- Inside an instance:
  - The AWS endpoint is `http://host.docker.internal:<aws-port>`.
  - ARM is `https://host.docker.internal:<azure-port>`, verified with the
    mounted CA.
  - To pip-install in a proof container:
    1. `apt-get install ca-certificates`;
    2. `env -u REQUESTS_CA_BUNDLE -u SSL_CERT_FILE -u CURL_CA_BUNDLE pip install ...`.
- Never stash, reset or switch branches.
- Quote zsh arguments containing `[`, `?` or `*`.
- macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
