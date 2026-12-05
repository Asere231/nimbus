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
- [Azure Storage: a SAS that decides](#azure-storage-a-sas-that-decides)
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
| GCP | the bearer token, which *is* the member string (`serviceAccount:...`) |

`--principal ID` on `nimbus start` overrides all of it, which is the quickest
way to see a denial.

Nimbus verifies no signature. The question it answers is "would these
permissions work", not "is this caller genuine".

## What each cloud evaluates

**AWS.** Identity policies and resource policies, concatenated — which *is*
AWS's same-account combination rule, so an explicit `Deny` anywhere beats an
`Allow` anywhere. A resource policy's `Principal` is honoured and required;
an identity policy carrying one is refused, as AWS refuses it. Six managed
policies are bundled, transcribed exactly; an unknown managed ARN refuses and
names itself rather than silently granting nothing.

**Azure.** Role assignments and the real built-in role definitions, with
their real GUIDs. `notActions` are *subtracted*, not denied — an action one
assignment excludes is still allowed if another grants it. Scope inheritance
is segment-aligned, so an assignment at `.../rg` does not govern
`.../rg-two`. `dataActions` are enforced on Key Vault's data plane, which is
why **a Contributor can delete a vault and not read a secret out of it** —
the most surprising true thing about Azure RBAC. Keys and certificates are
covered too: **Key Vault Crypto User may use a key and not manage one**,
because its published dataActions are an explicit list with no `create` and
no `delete` in it.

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
plus about a dozen predefined ones, expressed as the wildcard patterns they
amount to. `testIamPermissions` tells the truth and itself needs no
permission.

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
| `sp` | the permission letters (`r w a c d l`); a refusal names the letter it lacked and the operation that needed it |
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
takes the newest layout. Anything older is refused by name, as is a user
delegation SAS (`skoid`/`sktid`, signed with an OAuth-issued key), a stored
access policy (`si`), `sr=d`, and a service SAS for queue, table or file —
whose layouts are documented and which no client here has been measured
against.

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

## Asking why

```bash
nimbus can s3:GetObject arn:aws:s3:::nimbus-data/readme.txt
nimbus can Microsoft.KeyVault/vaults/secrets/getSecret /subscriptions/.../vaults/kv
```

The visualizer's inspector shows the same thing for a selected resource.
Both are backed by the **same evaluator that enforces**, through
`/api/authz`, so the explanation cannot drift from the behaviour.

Every denial is also published to the activity feed with its reason, which
matters more than it sounds: an HTTP **HEAD** reply carries no body, so a
denied `HeadObject` reaches the client as `403 Forbidden` naming no
permission. Real S3 is no better. The feed is where the reason lives.

## Deliberate limits

- **Cross-account anything.** Nimbus has one account per cloud.
  `arn:aws:iam::123:root` in a `Principal` is refused rather than
  approximated, because honouring half of it would be silently too
  generous.
- **Azure Storage's `dataActions`, under Shared Key.** A data action is
  evaluated against a principal and Shared Key carries none, so enforcing
  RBAC data actions on the storage data plane would mean requiring OAuth
  there and breaking every storage example. That remains true — but it is
  narrower than it used to read here. A **SAS** carries its own
  authorization and needs no principal, and it is enforced in full; see
  above. What is unevaluated is RBAC data actions for storage, not storage's
  data plane as such.
- **ACLs.** Stored, never evaluated.
- **The role catalogues are curations.** Azure's built-ins and GCP's
  predefined roles are hand-transcribed, and GCP's basic roles are
  approximations of enormous real ones. An unknown role refuses by name.
- **Conditions.** A key is supported when Nimbus can answer it from the
  request: the caller's ARN, name, id, type and account, the requested
  region, the source address, whether the transport is encrypted, and the
  clock. Anything it would have to invent — resource tags, an organisation
  id, an MFA age — refuses by name instead, and a condition that cannot be
  evaluated refuses the requests it is about and only those, never
  unrelated ones.

  The operators are the String, Arn, Numeric and Date families,
  `IpAddress`/`NotIpAddress`, `Bool` and `Null`, plus the `IfExists` suffix
  on all but `Null`. `ForAllValues:` and `ForAnyValue:` are not supported.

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
