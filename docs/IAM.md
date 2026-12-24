# Permissions that are actually checked

Most emulators record IAM and enforce nothing, so a policy that would fail in
production passes locally. Nimbus can actually refuse.

```bash
nimbus start --clouds azure,aws,gcp --enforce-iam
```

All three clouds enforce, in one process, with one decision engine that
knows none of their policy languages.

- [How to try it](#how-to-try-it)
- [Who you are](#who-you-are)
- [What each cloud evaluates](#what-each-cloud-evaluates)
- [An expired credential stops working](#an-expired-credential-stops-working)
- [Azure Storage: a SAS that decides](#azure-storage-a-sas-that-decides)
- [A condition on an Azure role assignment](#a-condition-on-an-azure-role-assignment)
- [Anonymous blob access](#anonymous-blob-access)
- [Asking why](#asking-why)
- [Deliberate limits](#deliberate-limits)

---

## How to try it

Six examples exist for exactly this:

| Example | Shows |
|---|---|
| `examples/terraform/aws-iam-enforced` | a role refused, then granted |
| `examples/terraform/aws-bucket-policy-enforced` | a bucket policy granting access the caller's own policy does not |
| `examples/terraform/azure-rbac-enforced` | a secret readable only with "Key Vault Secrets User" |
| `examples/terraform/gcp-iam-enforced` | a binding on a bucket reaching its objects |
| `examples/terraform/azure-storage-sas` | a SAS granting exactly what it says, and four ways of being refused |
| `examples/terraform/azure-keyvault` | keys and certificates, and a vault that signs without exporting |

Each applies against an enforcing server and is written to be read. The last
one needs **no flag**, for the reason the SAS section below gives.

## Who you are

**Enforcement is opt-in, and an unmapped caller is the account root.** With
`--enforce-iam` off nothing is ever refused. With it on, a caller Nimbus
cannot place is root — which in real AWS carries no policies and can do
anything. That is both the faithful answer and the cheap one: examples that
know nothing about IAM keep working unchanged, and **a denial is something
you opt into by claiming a limited identity**.

Identity costs no extra state anywhere, because the credential *is* the
claim:

| Cloud | Identity comes from |
|---|---|
| AWS | the access key id — a role's derived key maps back to the role, and a key that is literally a role or user name maps to that entity |
| Azure | `client_id` in the token request, echoed into the JWT as `oid` |
| GCP | the bearer token: one Nimbus issued is looked up, and otherwise it *is* the member string (`serviceAccount:...`) |

`--principal ID` on `nimbus start` overrides all of it, which is the quickest
way to see a denial.

Nimbus verifies no signature. The question it answers is "would these
permissions work", not "is this caller genuine" — but a credential still
has to be *current*: see [An expired credential stops
working](#an-expired-credential-stops-working).

## What each cloud evaluates

**AWS.** Identity policies and resource policies, concatenated — which *is*
AWS's same-account combination rule, so an explicit `Deny` anywhere beats an
`Allow` anywhere. A resource policy's `Principal` is honoured and required;
an identity policy carrying one is refused, as AWS refuses it. 41 managed
policies are bundled, as AWS publishes them; an unknown managed ARN refuses and
names itself rather than silently granting nothing. Any AWS managed policy
can be attached to a role; one that is not bundled refuses when it is used.

Two things can only take away. A **permissions boundary** on a role or user
and a **session policy** passed to `AssumeRole` must each allow the request
as well. One exception is AWS's own: a bucket policy that names a *user*
directly steps over a boundary that merely says nothing, and one that names
the *role* does not. An explicit `Deny` is never stepped over. A refusal
names the layer that decided. The session's policies and tags are inside its
session token, so a request that leaves the token out has no permissions.

**Policy variables** are filled in: `arn:aws:s3:::home/${aws:username}/*`,
with a default (`${aws:PrincipalTag/team, 'shared'}`) and the literals `${*}`,
`${?}` and `${$}`. As on AWS they need `"Version": "2012-10-17"`, and a
variable with no value matches nothing.

**Tags decide** through `aws:PrincipalTag/`, `aws:ResourceTag/`,
`ec2:ResourceTag/`, `aws:RequestTag/` and `aws:TagKeys`. The last has several
values, so it needs `ForAllValues:` or `ForAnyValue:` in front of the
operator. `aws sts assume-role --tags` tags a session, which needs
`sts:TagSession` from the caller and from the role's trust policy; transitive
tags are handed down a chain of roles. An S3 bucket's own tags are never
`aws:ResourceTag`: AWS uses them only after a bucket setting Nimbus does not
have is switched on.

**Azure.** Role assignments and the real built-in role definitions, with
their real GUIDs. `notActions` are *subtracted*, not denied — an action one
assignment excludes is still allowed if another grants it. Scope inheritance
is segment-aligned, so an assignment at `.../rg` does not govern
`.../rg-two`. `dataActions` are enforced on the data planes of Key Vault and
Storage, which is why **a Contributor can delete a vault and not read a secret out of it** —
the most surprising true thing about Azure RBAC. Keys and certificates are
covered too: **Key Vault Crypto User may use a key and not manage one**,
because its published dataActions are an explicit list with no `create` and
no `delete` in it. On Storage they judge an Entra bearer token on blobs,
queues, tables and files, so even an Owner needs a role such as Storage Blob Data
Reader to read one with `--auth-mode login`; Shared Key and a SAS are judged
as they always were. With the flag off the token must still be current, from
this tenant and for `https://storage.azure.com`. The Data Lake Storage
endpoint (`{account}.dfs...`) asks for the same actions, plus `move` for a
rename's source, `modifyPermissions` to change an ACL and `manageOwnership` to
change an owner. Storage Blob Data Contributor has neither of the last two and
may still change the ACL of what it owns.

**On an account with a hierarchical namespace an ACL can grant** what no role
does, and never takes away what a role gives. Nimbus follows Microsoft's order:
the owner's entry, else the principal's own under the mask, else everybody
else's. Every directory above needs execute, so a file open to somebody in a
closed directory stays closed. Reading needs `r--`, appending `rw-`, listing
`r-x` on the directory, and creating or deleting `-wx` on the parent. Nimbus has
no Microsoft Entra groups, so an entry for a group matches nobody. An account key
and a SAS made with one never meet an ACL. `nimbus can` answers for roles alone.

**A file share over REST needs more than the SMB roles give.** Microsoft asks
for `readFileBackupSemantics` or `writeFileBackupSemantics` beside the file
action, and only the Storage File Data Privileged and Admin roles hold them, so
an SMB Share Reader is refused here as in Azure. The request says it means it
with `x-ms-file-request-intent: backup`. A scope may be written
`fileshares/{share}`, as Microsoft's page does, or `shares/{share}`.

**Messaging is judged on its own data plane.** A client of Service Bus, Event
Hubs, Relay, an Event Grid topic or an MQTT broker brings a shared access
signature, which is verified and grants what its rule grants, or an Entra
token, whose audience, tenant and expiry are always checked and whose roles
decide under the flag. An open link is not trusted for longer than its token:
it ends with the token unless a newer one was given. Owner and Contributor
carry no data actions here either, so sending needs a role such as Azure
Service Bus Data Sender. An MQTT client with a certificate is judged by the
namespace's own clients, topic spaces and permission bindings, flag or no flag.

**Management locks are not IAM and are always on.** A `CanNotDelete` or
`ReadOnly` lock refuses with 409 `ScopeLocked` on the resource it names and
everything below it, the account owner included, with or without the flag.

A template is checked one resource at a time, as whoever sent it, nested
templates too. So **a Contributor cannot deploy a template that makes it
Owner**, though it can deploy one.

**Inside an AKS cluster** the same data-action axis decides, for a
cluster created with Azure RBAC. Each cluster's own webhooks map a
Kubernetes request the way Azure's own webhook (guard) does --
`list secrets` in `team-a` needs
`Microsoft.ContainerService/managedClusters/secrets/read` at
`{cluster}/namespaces/team-a` -- so **Azure Kubernetes Service RBAC
Reader** reads pods and their logs and cannot read a secret, and the
**Cluster User Role** fetches a kubeconfig and grants nothing inside.
Kubernetes RBAC is checked first and either is enough; that ordering is
Nimbus's choice, because Microsoft does not document one. See
`internal/azure/aks_access.go`.

A key and a secret need different permissions, and the asymmetry is the
model rather than an oversight. A secret has `getSecret` **and**
`readMetadata`, because its metadata and its value are separately grantable
— that is how Key Vault Reader sees that `db-password` exists without
seeing what it is. A key has only `keys/read`, because there is no value to
withhold: the private half is never returned to anybody. So Key Vault
Reader lists keys with no entry of its own, which a test asserts, because
the obvious move when adding keys was to invent a `keys/readMetadata` by
analogy with secrets.

**GCP.** Project and resource bindings, concatenated. The three basic roles
and the predefined ones the examples and common configurations use, with
the permissions Google lists for them on the services Nimbus has. Writing
over an object needs `storage.objects.delete` as well as `create`, so
**Storage Object Creator adds objects and never replaces one**. `testIamPermissions` tells the truth and itself needs no
permission.

- **Conditions** on a binding are evaluated: the resource's name, type and
  service, the time, a request's path and host, and which roles a caller may
  hand out. Tags, access levels, destinations and forwarding rules are refused
  when the policy is set. A policy with a condition must say version 3.
- **A Cloud Run or function URL** needs `run.routes.invoke`, from an ID token
  whose audience is that URL. A request with no token is anonymous, so a service
  that is not public answers 403. The API itself, called with no token, stays
  unrestricted.
- **An object's own URL**, `/{bucket}/{object}`, with no credential is anonymous
  too. Access control lists decide there, and in the API, until the bucket turns
  uniform access on.
- **Impersonation** needs `iam.serviceAccounts.getAccessToken` on the account,
  as `roles/iam.serviceAccountTokenCreator` gives. **A federated identity** and a
  **GKE pod** are named by `principal://` and `principalSet://` members.

## An expired credential stops working

Enforcement is about permissions, and a credential has a second half: how
long it is good for. Until 2026-12-15 Nimbus issued deadlines and read
none of them.

What that cost, measured on the live server before the fix:

```
$ # an Azure token whose exp claim reads December 2016
$ curl -H "Authorization: Bearer $OLD" .../resourcegroups/rg-x
404          # 404 = the group is absent; authorization PASSED
```

```
$ # an AWS session key, with a WRONG secret and a GARBAGE session token
$ aws sts get-caller-identity
arn:aws:iam::000000000000:role/reader
```

Both are refused now, **before any policy check and whether or not
`--enforce-iam` is on**. That placement is the same one a storage SAS's
`se` and a presigned URL's deadline already have, and the reason is that
an expired credential is not a caller whose permissions are in question —
it is a credential that has stopped being one. Real ARM and real AWS have
no mode in which an expired one is honoured.

| Cloud | Where the deadline lives | Refusal |
|---|---|---|
| Azure | the token's own `exp` / `nbf` claims | **401** `ExpiredAuthenticationToken`, naming the instant (`InvalidAuthenticationToken` for a window that has not opened) |
| AWS | the **session token**, `nimbus/<session>.<deadline>.<mac>` | **403** `ExpiredTokenException` with AWS's own sentence, plus the instant |
| GCP | the token registry, since Milestone 26 | an expired token resolves to `nimbus-unknown-token`, which holds nothing |

### Why AWS's deadline is in the session token

The access key is untouched, and three things depend on that: a key maps
back to its role by derivation rather than by lookup, `--profile
rolename` resolves because a key that is a role's *name* names it, and
both survive a restart because neither is stored. A deadline in the key
would have cost all three and needed a registry to reattach. Real AWS
puts the expiry in the session token too — it is an opaque blob carrying
the session's own facts — so the faithful place and the cheap place are
the same place.

The deadline is HMAC'd with a secret derived from the process's signing
key, so whoever holds a token cannot move it. That is the one half of an
AWS credential Nimbus can honestly check: it *minted* the token, so it
holds the secret. The access key is still derivable by anybody, and a
presigned URL's signature still is not verified, for the same reason —
there is no key to check it against.

### Absent is not expired

A credential carrying no deadline has none, and is accepted. That is what
keeps every example here working (`access_key = "rolename"` sends no
session token at all), and both clouds answer the question the same way.

Two credentials carry no deadline **on purpose**, and each has an entry
under Known limits in `docs/ROADMAP.md`:

- **a Lambda's execution-role credentials**, because they are written
  into the container's environment at `docker run` and Docker cannot
  change a running container's environment. Real Lambda refreshes them in
  place; Nimbus cannot, so a deadline would stop a function that merely
  stayed up, with no way to recover.
- **a container app's `getAuthToken`**, whose expiry is in the ARM reply
  rather than in the token, and which `az` fetches afresh on every
  command.

### Your clients already refresh, which is why this is safe

Measured before it was built, with the token lifetime cut to 60 seconds
and the check on: an 82-second `terraform apply` presented **zero**
expired tokens, and `az` at t+80 presented a fresh one. botocore
refreshes a refreshable credential 15 minutes before its expiry and
refuses `DurationSeconds` below 900, so it cannot present an expired one
from an assume-role profile, instance metadata or a projected token.

Where this bites is a credential **pasted into a shell's environment** —
the output of `aws sts assume-role` copied into `AWS_SESSION_TOKEN`,
which goes on working for ever in an emulator that ignores the deadline
and stops working in an hour in the real thing. That is the case worth
seeing.

### No clock skew allowance

None, matching the SAS path, the presigned-URL path and GCP's registry.
Client and server are the same machine here, so there is no skew to allow
for — and an emulator refusing a credential over a clock difference could
only ever be reporting its own clock.

### The Azure shape is Nimbus's choice

Checked on 2026-12-15. Microsoft's Entra error-code reference gives the
codes for a token outside its window — AADSTS500133 "Assertion isn't
within its valid time range", AADSTS50013, AADSTS50173 — and **no HTTP
status for any of them**, and never mentions Azure Resource Manager,
`management.azure.com`, `ExpiredAuthenticationToken` or
`InvalidAuthenticationToken`. The REST API overview describes no error
body and lists no codes. So the 401 and both code spellings are Nimbus's,
stated rather than presented as Azure's.

AWS's are **sourced**: `ExpiredTokenException`, HTTP 403 and "The
security token included in the request has expired. Request a new
security token and try again." are all on the STS CommonErrors page, and
botocore's own `sts` model on this machine declares that spelling and no
other. The bare `ExpiredToken` that S3 is widely reported to send could
not be sourced — it appears in exactly one unrelated service model in
botocore's whole data directory — so the sourced spelling is used on
every service here, and that is a stated divergence.

### On Key Vault's data plane an expired token is *challenged*

Not handed ARM's error document. Every Key Vault SDK reads a 401
challenge, fetches a token for the resource it names and retries, so a
stale token **self-heals** there, where `ExpiredAuthenticationToken`
would stop a client that was one fetch away from working. Real Key Vault
answers 401 for both, so an expired token and a missing one being
indistinguishable on that plane is faithful as well as useful.

## Azure Storage: a SAS that decides

A Shared Access Signature delegates storage access without handing over the
account key, and it is the one storage credential that carries its own
authorization. So it is also the one place Nimbus enforces **without
`--enforce-iam`**:

- a SAS needs no principal, so there is no "unmapped caller is unrestricted"
  fallback for it to land in;
- real Azure has no mode in which a SAS does not decide;
- and nothing else in Nimbus generates one, so turning it on could not break
  an existing example.

What is checked, in this order, each refusal naming what was wrong:

| Field | Enforced as |
|---|---|
| `sig` | verified against both account keys. A mismatch quotes the string-to-sign it used, and names which layout — that one line is what makes it debuggable |
| `se`, `st` | the validity window, and an expired token's refusal says **when** it expired |
| `sp` | the permission letters (`r w a c d l`, `t` and `f` for tags, and `m e o p` on the Data Lake endpoint); a refusal names the letter it lacked and the operation that needed it |
| `sr` | a service SAS's scope: `sr=b` one blob, `sr=c` one container — and the container is part of what was signed, so no permission juggling widens it |
| `ss`, `srt` | an account SAS's services and resource levels |
| `sip`, `spr` | the caller's address and whether the transport is TLS |

### The string-to-sign, and why three layouts

The signed string's field order and exact field **count** are the contract: an
unset optional field is an empty string that still takes its newline. The
layout grows with the service version in `sv`, and **three clients here emit
three different versions**:

| Client | `sv` | Fields |
|---|---|---|
| `az` 2.90.0 | `2026-04-06` | 16 |
| azurerm, account SAS | `2022-11-02` | 10 (+ a trailing newline) |
| azurerm, **container** SAS | `2018-11-09` | **15** |

So Nimbus implements the ladder from `2015-04-05` and compares `sv`
lexicographically — a service version is an ISO date, so an unknown newer one
takes the newest layout. Anything older is refused by name.

The table is of the blob layouts. Queue, table and file service SAS, a
directory SAS (`sr=d`), a user delegation SAS and a stored access policy (`si`)
all decide too, each with a layout of its own checked against a real client's
token. A user delegation SAS may name its end user: `saoid` is taken at its
word, and `suoid` has that user's ACLs checked before every operation.

## Anonymous blob access

A container's public access level decides, and the two levels differ:

| `container_access_type` | Anonymous may |
|---|---|
| `private` | nothing — and the refusal is **404**, not 403 |
| `blob` | read a blob whose name it already knows; **not** list |
| `container` | read and list |

Anonymous is read-only whatever the level says, and account-level operations
are never anonymous. The 404 is deliberate: a private container and an absent
one answer identically, because a distinguishable refusal is enough to
enumerate container names.

**An action nobody has mapped is refused, naming itself.** Uncomfortable and
correct: the alternative turns every gap into a permission nobody granted.
A gap fails loudly, where you can see it.

## A condition on an Azure role assignment

A condition narrows what a role grants: this role, but only in container
`docs`.

```hcl
resource "azurerm_role_assignment" "reader" {
  scope                = azurerm_storage_account.s.id
  role_definition_name = "Storage Blob Data Reader"
  principal_id         = var.app
  condition_version    = "2.0"
  condition            = <<-EOT
    (!(ActionMatches{'Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read'}))
    OR
    (@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:name] StringEquals 'docs')
  EOT
}
```

The language is Microsoft's, from "Azure role assignment condition format and
syntax". It decides on:

- **Blobs**, on both endpoints: the account, the container and its metadata,
  the path, the tags on the blob and the ones being set, a listing's prefix and
  what it includes, the version and the snapshot.
- **Queues**: the account and the queue.
- **Role assignments**: which roles may be assigned, to whom, and to what kind
  of principal. With the role **Role Based Access Control Administrator** this
  is how somebody is given the right to assign two roles and no others. A
  template is held to it too.

Things that surprise:

- A new blob takes `blobs/write` **or** `blobs/add/action`. A condition on
  `write` alone leaves the other way in, which is why Microsoft's examples name
  both.
- **A comparison with something that is not there is neither true nor false.**
  A blob with no `Project` tag does not meet `StringNotEquals 'x'` either. Use
  `Exists` to allow for it. This is Nimbus's choice; Microsoft states no rule.
- `AND` and `OR` together need parentheses.
- Deleting a role assignment that is already gone is 403 under a condition on
  deleting, as Microsoft documents: there is nothing to ask about.
- An assignment cannot be given another role or principal by writing over it
  (400 `RoleAssignmentUpdateNotPermitted`). Delete it and make a new one.
- In `bash`, `$key_case_sensitive$` inside double quotes loses its dollar signs.
  Azure then says the attribute "is not valid", and so does Nimbus.

A condition that cannot be read is refused when it is written: 400
`InvalidRoleAssignmentCondition`. Four attributes are refused by name when they
are what decides, because Nimbus holds nothing to answer them with: a
principal's custom security attributes, the subnet and the private endpoint a
request came through, and encryption scopes.

## Asking why

```bash
nimbus can s3:GetObject arn:aws:s3:::nimbus-data/readme.txt
nimbus can Microsoft.KeyVault/vaults/secrets/getSecret /subscriptions/.../vaults/kv
```

The answer is ALLOWED, DENIED or UNKNOWN (exit status 0, 1 or 2). UNKNOWN is
what a condition comes to when only a request could tell, such as a blob's tag,
and the reason names it. Ask about a container, or `.../containers/docs/blobs/a.txt`,
rather than the account, and more of it can be answered.

The visualizer's inspector shows the same thing for a selected resource.
Both are backed by the **same evaluator that enforces**, through
`/api/authz`, so the explanation cannot drift from the behaviour.

Every denial is also published to the activity feed with its reason, which
matters more than it sounds: an HTTP **HEAD** reply carries no body, so a
denied `HeadObject` reaches the client as `403 Forbidden` naming no
permission. Real S3 is no better. The feed is where the reason lives.

## Checked against the providers' own pages

On 2026-12-12 every permission Nimbus asks for, and every role and managed
policy it ships, was compared with the provider's documentation. What was
read is kept as test data, with its source and the date, and a test fails
when Nimbus moves away from it:

| | Table | What is in it |
|---|---|---|
| AWS | `internal/aws/testdata/iam_checked.json` | 321 requests with their action, its resources and any second permission; the 41 managed policies |
| Azure | `internal/azure/testdata/iam_checked.json` | 478 requests with their action; the 54 roles |
| GCP | `internal/gcp/testdata/iam_checked.json` | 292 requests with their permission and resource; which bundled role Google gives each of 545 permissions |

No test can notice a provider changing a page. Read the page again and change
the table.

**Where Nimbus differs, on purpose:**

- **Azure's Key Vault Crypto User and Key Vault Secrets User can also read the
  vault itself.** Microsoft's roles cannot.
- **An EKS node group's ARN has no UUID at its end**, so a policy naming one
  exactly, copied from AWS, does not match.

**Checks the providers make and Nimbus does not:** `iam:PassRole`; `actAs` on
a service account, except for a push token and a Cloud Run service's identity,
where Nimbus does ask; using a subnet from another resource (Azure's join actions
and Google's `compute.subnetworks.use`); the tagging permission for tags sent with a create
(`ec2:CreateTags`, `iam:TagRole`, `dynamodb:TagResource` and the like). Google's `instances.insert` and its writes to firewalls and subnets
need more than one permission, and Nimbus asks for the first. So an apply that
works here can be refused there.

**No page to check against was found** for Azure NAT gateways' read, write and
delete, a web app's `deploymentStatus`, a container app's `eventstream`,
reading a vault's certificate contacts, and what AmazonEKSClusterInsightsPolicy
grants. Those answers are Nimbus's own.

## Deliberate limits

- **Cross-account anything.** Nimbus has one account per cloud.
  `arn:aws:iam::123:root` in a `Principal` is refused rather than
  approximated, because honouring half of it would be silently too
  generous.
- **S3 ACLs** decide where Object Ownership switches them on
  (`BucketOwnerPreferred` or `ObjectWriter`), beside the policies: an explicit
  Deny still wins, and a public access block still blocks. With the default
  ownership one that grants anything is 400 `AccessControlListNotSupported`, as
  in AWS. A grant to another account or an email address is refused, since
  there is one account.
- **A vault uses ONE of two models, as in Azure.** With
  `enableRbacAuthorization` false, its access policies alone decide the data
  plane and a role grants nothing there; with it true, roles alone do.
- **Not every role is here.** The ones that are match their provider's page
  on everything Nimbus serves (above); their permissions on other services are
  left out. An unknown role refuses by name.
- **Conditions.** A key is supported when Nimbus can answer it from the
  request: the caller's ARN, name, id, type and account, the requested
  region, the source address, whether the transport is encrypted, the
  clock, and the tag keys above; the bucket or queue an AWS service acts for
  (`aws:SourceArn`, `aws:SourceAccount`); and for S3 the ACL and grants a
  request sends, its version id and its Object Lock settings. Anything else —
  an organisation id and an MFA age, which it would have to invent, or another
  of a service's own keys — refuses by name instead, and a condition that cannot be
  evaluated refuses the requests it is about and only those, never
  unrelated ones.

  The operators are the String, Arn, Numeric and Date families,
  `IpAddress`/`NotIpAddress`, `Bool` and `Null`, plus the `IfExists` suffix
  on all but `Null`, and `ForAllValues:` or `ForAnyValue:` in front of any but
  `Null`.

### `aws:SecureTransport` is false here

Nimbus serves AWS over plain HTTP, so the connection genuinely is not
encrypted and that key is answered `false`. The usual hardening statement

```json
{"Effect": "Deny", "Action": "s3:*", "Resource": "*",
 "Condition": {"Bool": {"aws:SecureTransport": "false"}}}
```

therefore denies **everything**, which is exactly what it says to do. It is
not a bug and it is not smoothed over: drop that statement while working
against Nimbus, or keep it and watch it bite.

### `sip` sees loopback, and often the IPv6 one

A SAS can be bound to a source IP, and Nimbus enforces it because it can
answer it. Two things make that surprising in practice.

`sip` is **IPv4-only at the client** — `az --ip ::1` is refused by `az` itself
— so there is no IPv6 form to write. And Nimbus's data plane is addressed by
nested `*.localhost` names, which commonly resolve to `::1` first. So the
obviously-correct thing to write when testing locally is refused:

```
$ az storage blob generate-sas --ip 127.0.0.1 ...
$ curl --cacert $CA "https://acct.blob.storage.nimbus.localhost:4701/c/x.txt?$SAS"
403  This SAS allows source IP "127.0.0.1" and the request came from ::1.
```

The refusal names the caller, which is the whole of the diagnosis. Force IPv4
and the same token works:

```bash
curl --ipv4 --cacert $CA "https://acct.blob.storage.nimbus.localhost:4701/c/x.txt?$SAS"
```

From inside a container the caller is the Docker bridge gateway instead
(`172.17.0.1` on Docker Engine, `192.168.65.254` on Desktop), so a `sip` has
to name that.

**`::1` deliberately does not match an IPv4 `sip`**, and a test pins it.
Treating any loopback as equivalent would let a token pass under a rule real
Azure cannot express, since it has no IPv6 `sip` at all — the same reasoning
that keeps `aws:SecureTransport` answered `false`.

Note also that the two azurerm data sources spell the argument differently:
`ip_address` on `azurerm_storage_account_blob_container_sas`, `ip_addresses`
on `azurerm_storage_account_sas`.

### A trap worth knowing

Revoking a permission Terraform needs in order to **read** its own resources
leaves a state no plan can escape: the apply that would restore it refreshes
first, and the refresh fails. `-refresh=false` is the way out. Real AWS
behaves identically, so this is kept rather than designed away — it is in
`examples/terraform/aws-iam-enforced` as a documented trap.
