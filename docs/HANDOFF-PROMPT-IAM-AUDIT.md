# Handoff — every permission checked against its provider's documentation

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, what remains and the
checked tables are all here.

## What the job was

Nimbus emulates Azure, AWS and GCP on one machine. With `--enforce-iam` it
refuses what a caller's roles and policies do not allow. Most of the names it
asks for, and most of what its built-in roles grant, had been written from
memory or derived from URLs and never compared with the providers' pages.

The job compared all of it, and fixed what the comparison proved wrong. Bryan
approved the plan: fix everything but one finding, and record the rest.

| | Commit |
|---|---|
| The fixes, the three checked tables and their tests | `26e9fe1` |
| Docs | `64cc60e` |

## What was compared

| Cloud | Compared | Source, all read 2026-12-12 |
|---|---|---|
| AWS | 292 requests: the action and what it is checked on; 6 managed policies; the 6 EKS access policies | AWS's service reference (JSON, one file per service), the service authorization pages, the managed policy pages |
| Azure | 355 requests: the action; 28 roles | Microsoft's role and permission pages in `MicrosoftDocs/azure-docs`, commit `56b41e87` |
| Google Cloud | 186 requests: the permission and its resource; 24 roles on 483 permissions | the roles-permissions page of each service, each method's REST page, and the Pub/Sub and Cloud Storage access pages |

Four AWS managed policies, the EKS access policies, the mapping of Kubernetes
requests to GKE permissions and two Google roles already matched.

## What was found and what was done

### Nimbus allowed it and the provider does not

| # | Finding | Now |
|---|---|---|
| 1 | An Azure Contributor could deploy a template that made it Owner | Each resource in a template is authorized as the caller before any is created; nested templates too |
| 2 | AWS `iam:AttachRolePolicy` was judged on the policy, so a role could attach to itself | Judged on the role, like every other role call |
| 3 | A grant on a DynamoDB table covered its indexes | An index is its own resource |
| 4 | Google's Storage Object Creator could write over an object | Overwriting needs `storage.objects.delete`, by any upload and by compose |
| 5 | Google's Editor could write a cluster's RBAC, mint its service accounts' tokens and impersonate | Refused |
| 6 | Google's Editor and Viewer could read a topic's IAM policy | Refused |
| 7 | Google's Kubernetes Engine Developer and Viewer each held four permissions too many | Removed |
| 8 | Google's Owner and Editor could create projects, and Editor undelete a service account | Removed |
| 9 | Google's Owner, Editor and Viewer reach buckets and objects | **Recorded, not changed.** See "Where Nimbus differs" |
| 10 | Azure's Contributor lacked eight of its exclusions | All eleven are there |
| 11 | AWS `AttachInternetGateway` did not check the VPC | Both are checked |

Two more of this kind were found while fixing, in AWS S3. A `DELETE` with
`?uploads` added was judged as `s3:PutObject`, so a caller who could only
write could delete. And a request with two sub-resources in its URL was judged
on one picked at random. Both are fixed: the action and the method decide what
is read, never which parameters are present.

### Nimbus refused it and the provider allows it

| # | Finding, all fixed |
|---|---|
| 12 | AWS event source mappings: all five calls, even for `*` on `*` |
| 13 | `eks:UpdateClusterConfig`, the same way |
| 14 | AWS managed policies could not be attached to a role at all. Any can be now; one Nimbus does not bundle refuses by name when it is used |
| 15 | S3's configuration deletes asked for names AWS does not have. AWS uses the Put name |
| 16 | DynamoDB's batch calls asked for `*` and not the table |
| 17 | Lambda's tag calls named a resource that was not an ARN |
| 18 | CloudWatch log streams had the wrong ARN, and tag calls had a `:*` too many |
| 19 | IAM roles with a path, `CreatePolicy` and OIDC providers |
| 20 | Most EC2 creates, `RunInstances` and Lambda's `CreateFunction` asked for `*` |
| 21 | Pub/Sub pull and acknowledge are `subscriptions.consume`; push configuration is `update` |
| 22 | GKE node pools are `container.clusters.get` and `update` |
| 23 | `gcloud run services list` was refused to Cloud Run Admin |
| 24 | Several Google names: compose, upload URLs, runtimes, image families, zones, regions, and a PUT on something that exists |
| 25 | Google's narrower roles lacked permissions, `resourcemanager.projects.get` above all |
| 26 | Azure's Key Vault, Network and Identity roles could not read their resource group |
| 27 | Azure's name checks, provider registration and the list of management groups |
| 28 | Key Vault's names for create, import, purge and contacts |
| 29 | AmazonEC2ReadOnlyAccess lacked one permission |

The live run found one more: a Contributor on one resource group could start a
deployment with az and was then refused following it, because the operation's
address is at the subscription. Following an operation is no longer refused.

## Where Nimbus differs, on purpose

- **Google's Owner, Editor and Viewer reach buckets and objects.** In Google
  Cloud a new bucket carries bindings that give them this, and the bindings
  can be removed. Nimbus has no such bindings, so the roles hold the access and
  it cannot be removed.
- **Azure's Key Vault Crypto User and Key Vault Secrets User can also read the
  vault.** azurerm reads it before it reaches the keys.
- **An EKS node group's ARN has no UUID at its end.**

## Checks the providers make and Nimbus does not

These were out of scope and are written in `docs/IAM.md`:

- `iam:PassRole`;
- `actAs` on a Google service account;
- using a subnet from another resource, on Azure and Google;
- `ec2:CreateTags` on tags sent with a create;
- the second and later permissions of Google's `instances.insert` and of its
  writes to firewalls and subnets.

Also noticed and not changed: a binding on one Google resource is matched by
its bare name, so a bucket and an instance with one name share it. And
`gcloud run services list` without `--region` uses a path Nimbus does not
serve.

## What could not be checked

No page was found for these, so Nimbus's answer is its own: Azure NAT
gateways' read, write and delete; a web app's `deploymentStatus`; a container
app's `eventstream`; reading a vault's certificate contacts; Key Vault's check
of a managed HSM's name; and what AmazonEKSClusterInsightsPolicy grants.

## How it was proven

**Tests.** The three tables are read by tests that ask Nimbus for its answer
to every row. Each fix was then broken on a copy of the tree, the break
confirmed in the file before the run, with `-count=1`: 27 breaks, and each
failed the test that covers it. The existing tests of the GKE container roles
and of the enforcement gaps closed on 2026-12-09 pass unchanged. In the older
list of 27 high-risk Google permissions three expectations were wrong and were
corrected from Google's rows: Compute Instance Admin (v1) sets project
metadata, the Cloud Functions Admin and Developer roles delete Cloud Run
services, and Compute Network Admin sets a subnetwork's IAM policy.

**Live**, on an Apple-silicon Mac, on spare ports and a scratch home, with
aws-cli 1.40.33, az 2.90.0, gcloud and kubectl. In each pair the first caller
lacks the permission and the second has it, unless said otherwise.

| # | What ran | Result |
|---|---|---|
| 1 | `az deployment group create` of a role assignment, plain and nested, and `validate`, as Contributor | refused, naming the resource; no assignment made |
| 1 | the same caller deploying a network | succeeded |
| 2 | `attach-role-policy` with a grant on the policy, then on the role | refused; attached |
| 3 | a scan of an index with a grant on the table, then on both | refused; answered |
| 4 | an upload as Storage Object Creator, new then again | stored; refused, first content kept |
| 4, 24 | `gcloud storage objects compose` as Creator, then Object Admin | refused; composed |
| 5 | `kubectl create clusterrole`, `rolebinding` and `token` as Editor | refused |
| 5 | Editor reads secrets and creates a ConfigMap; Viewer reads ConfigMaps and not secrets; Developer creates a token | as Google lists |
| 6 | `gcloud pubsub topics get-iam-policy` as Editor and Viewer | refused |
| 7, 8 | `testIamPermissions` as Developer, Owner and Editor | as Google lists |
| 11 | `attach-internet-gateway` with the gateway only, then with the VPC | refused; attached |
| 12, 13, 15, 16, 17, 18 | one call each with a narrow policy, and with none | allowed; refused |
| 14 | attaching PowerUserAccess, then using the role | attached; refused by name |
| 19, 20 | a role with a path, `create-policy`, an OIDC provider, `create-vpc`, `create-subnet`, `create-function` | allowed for the named one; refused for another, where tried |
| 21 | `gcloud pubsub subscriptions pull` as Pub/Sub Admin | the message |
| 22 | node pools as Cluster Viewer, and as Pub/Sub Admin | listed; refused |
| 23 | `gcloud run services list --region` as Run Admin and Run Viewer, and as Pub/Sub Admin | listed; refused |
| 25 | Network Admin lists instances, makes a network, makes a firewall rule | yes; yes; refused |
| 26, 27 | Key Vault Reader reads its group; Reader checks a name, and registers a provider | yes; yes; refused |
| 28 | `az keyvault key create` as Crypto User, then Crypto Officer | refused; made |

**Not run live**, only through the tests: `RunInstances` under a narrow policy,
Key Vault's purge, import and contacts, and the EC2 read-only policy's extra
permission, whose call Nimbus does not serve.

`gcloud storage cp` as Storage Object Creator is refused before it uploads,
because gcloud reads the destination first and that role may not. The row above
used the upload request that the client libraries send. What gcloud does
against Google in that case was not measured.

**Checks.** `gofmt`, `go vet ./...`, `go test ./...`, the visualizer's tests,
and the three clouds' packages under `-race`. On Windows and macOS by CI only.

**CI.** Run 49071274683, on `64cc60e` (all the code and the docs): 30 of 30 jobs
passed, Linux, macOS, Windows and the three Terraform examples that run with
enforcement on included. No job was added.

## What remains

**The next job is S3 losing data**, ahead of certificate backup. Found here,
recorded in the Intake section of `docs/ROADMAP.md` and not fixed:

- `aws s3api copy-object` answers OK and writes an object of 0 bytes, because
  the copy source is ignored. When it is built, the copy must also check that
  the caller may read the source.
- `aws s3api put-object-tagging` replaces the object's content with the tag
  XML. An object's own sub-resources (`?tagging`, `?acl`) are not served and
  are taken for a plain upload.

After it: certificate backup, and expired credentials. `docs/ROADMAP.md`
counts 116 Shipped, 32 Known limits and 1 Intake. Build from Intake only when
Bryan asks. `docs/SHORTCOMINGS.md` is Bryan's to ask for.

A new request, role or managed policy needs a row in its cloud's table, read
from the provider's page and not from what Nimbus answers. No test can notice
a provider changing a page.

Do not redo this audit, nor anything in the "Do not redo finished items" list
of [HANDOFF-PROMPT-ARM-IDS.md](HANDOFF-PROMPT-ARM-IDS.md), nor what the later
handoffs finished.

## Disk

| | Free |
|---|---|
| Before | 11 GiB |
| After | 10 GiB |

Docker's images are the same 11.6 GB as before. No container and no volume is
left. Nothing was downloaded but documentation.

## The same instruction, for the next job

Bryan pastes a job prompt. No usage guard: work until the job is done and
push only at the end. Fetch first, pull `--ff-only` only if behind; never
merge, never force, never over a dirty tree. Measure before editing, show
the plan and wait for approval. Ask before any download other than
documentation. Check the disk before starting (`df -h /System/Volumes/Data`,
`docker system df`); if it is short, `docker system prune -f` and
`docker volume prune -f`, both without `-a`, and the Go, uv and npm caches may
go without asking, and nothing else. Test first, and break each fix on a small
copy of the tree (`internal`, `cmd`, `docs`, `go.mod`, `README.md`) with
`-count=1`, confirming the break is in effect. Prove it live with the real
client: the refused call refused and the allowed call allowed. Write only what
was measured. Remove containers with `-v`, and run `docker volume prune -f` at
the end. Run `go test ./internal/core/` before committing docs. After the
push, read CI for the run whose `headSha` is the pushed commit, docs-only
commits included; `test (macos-latest)` cancelled with no steps is a queue
flake and not a failure. Speak to Bryan like a caveman, in as few words as
possible; documents, comments and commits are normal prose. End with a handoff
like this one: full prose, self-contained, no secrets, no progress that was not
verified; commit it, push it, read its CI, and print it in full.

## The checked tables

Condensed from `internal/{aws,azure,gcp}/testdata/iam_checked.json`, which hold
every request on its own row and are what the tests read. Read 2026-12-12.

### AWS: action, and the resource types it is checked on

**ec2**

- *: DescribeAccountAttributes, DescribeAvailabilityZones, DescribeInstanceCreditSpecifications, DescribeInstanceTypes, DescribeInstances, DescribeInternetGateways, DescribeKeyPairs, DescribeNatGateways, DescribeNetworkAcls, DescribeNetworkInterfaces, DescribeRouteTables, DescribeSecurityGroups, DescribeSubnets, DescribeTags, DescribeVpcs
- vpc: CreateVpc, DeleteVpc, DescribeVpcAttribute, ModifyVpcAttribute
- subnet + vpc: CreateSubnet
- subnet: DeleteSubnet, ModifySubnetAttribute
- internet-gateway: CreateInternetGateway, DeleteInternetGateway
- internet-gateway + vpc: AttachInternetGateway, DetachInternetGateway
- route-table + vpc: CreateRouteTable
- route-table: AssociateRouteTable, CreateRoute, DeleteRoute, DeleteRouteTable, DisassociateRouteTable
- security-group + vpc: CreateSecurityGroup
- security-group: AuthorizeSecurityGroupEgress, AuthorizeSecurityGroupIngress, DeleteSecurityGroup, RevokeSecurityGroupEgress, RevokeSecurityGroupIngress
- natgateway + subnet + elastic-ip: CreateNatGateway
- natgateway: DeleteNatGateway
- vpc + instance: CreateTags, DeleteTags
- instance: DescribeInstanceAttribute, RebootInstances, StartInstances, StopInstances, TerminateInstances
- image + instance + network-interface + volume + subnet + security-group: RunInstances
- image + instance + network-interface + volume + subnet + security-group + key-pair: RunInstances
- key-pair: DeleteKeyPair, ImportKeyPair

**iam**

- *: ListInstanceProfiles, ListOpenIDConnectProviders, ListPolicies, ListRoles, ListUsers
- role: AttachRolePolicy, CreateRole, DeleteRole, DeleteRolePolicy, DetachRolePolicy, GetRole, GetRolePolicy, ListAttachedRolePolicies, ListInstanceProfilesForRole, ListRolePolicies, ListRoleTags, PutRolePolicy, TagRole, UntagRole, UpdateAssumeRolePolicy, UpdateRole, UpdateRoleDescription
- user: AttachUserPolicy, CreateUser, DeleteUser, DetachUserPolicy, GetUser, ListAttachedUserPolicies, ListUserTags, TagUser, UntagUser
- instance-profile: AddRoleToInstanceProfile, CreateInstanceProfile, DeleteInstanceProfile, GetInstanceProfile, RemoveRoleFromInstanceProfile
- policy: CreatePolicy, DeletePolicy, GetPolicy, GetPolicyVersion, ListPolicyVersions
- oidc-provider: CreateOpenIDConnectProvider, DeleteOpenIDConnectProvider, GetOpenIDConnectProvider, UpdateOpenIDConnectProviderThumbprint

**sts**

- role: AssumeRole

**dynamodb**

- table: BatchGetItem, BatchWriteItem, CreateTable, DeleteItem, DeleteTable, DescribeContinuousBackups, DescribeTable, DescribeTimeToLive, GetItem, ListTagsOfResource, PutItem, Query, Scan, TagResource, UntagResource, UpdateContinuousBackups, UpdateItem, UpdateTable, UpdateTimeToLive
- index: Query, Scan
- *: ListStreams, ListTables
- stream: DescribeStream, GetRecords, GetShardIterator

**logs**

- log-group: CreateLogGroup, DeleteLogGroup, DeleteRetentionPolicy, DescribeLogStreams, FilterLogEvents, ListTagsForResource, ListTagsLogGroup, PutRetentionPolicy, TagLogGroup, TagResource, UntagLogGroup, UntagResource
- *: DescribeLogGroups
- log-stream: CreateLogStream, GetLogEvents, PutLogEvents

**s3**

- *: ListAllMyBuckets
- bucket: CreateBucket, DeleteBucket, DeleteBucketPolicy, DeleteBucketWebsite, GetAccelerateConfiguration, GetAnalyticsConfiguration, GetBucketAcl, GetBucketCORS, GetBucketLocation, GetBucketLogging, GetBucketNotification, GetBucketObjectLockConfiguration, GetBucketOwnershipControls, GetBucketPolicy, GetBucketPolicyStatus, GetBucketPublicAccessBlock, GetBucketRequestPayment, GetBucketTagging, GetBucketVersioning, GetBucketWebsite, GetEncryptionConfiguration, GetIntelligentTieringConfiguration, GetInventoryConfiguration, GetLifecycleConfiguration, GetMetricsConfiguration, GetReplicationConfiguration, ListBucket, ListBucketMultipartUploads, ListBucketVersions, PutAccelerateConfiguration, PutAnalyticsConfiguration, PutBucketAcl, PutBucketCORS, PutBucketLogging, PutBucketNotification, PutBucketObjectLockConfiguration, PutBucketOwnershipControls, PutBucketPolicy, PutBucketPublicAccessBlock, PutBucketRequestPayment, PutBucketTagging, PutBucketVersioning, PutBucketWebsite, PutEncryptionConfiguration, PutIntelligentTieringConfiguration, PutInventoryConfiguration, PutLifecycleConfiguration, PutMetricsConfiguration, PutReplicationConfiguration
- object: AbortMultipartUpload, DeleteObject, DeleteObjectVersion, GetObject, GetObjectVersion, ListMultipartUploadParts, PutObject

**lambda**

- *: CreateEventSourceMapping, ListEventSourceMappings, ListFunctions, ListLayers
- function: AddPermission, CreateAlias, CreateFunction, CreateFunctionUrlConfig, DeleteAlias, DeleteFunction, DeleteFunctionConcurrency, DeleteFunctionUrlConfig, GetAlias, GetFunction, GetFunctionCodeSigningConfig, GetFunctionConcurrency, GetFunctionConfiguration, GetFunctionUrlConfig, GetPolicy, InvokeFunction, ListAliases, ListFunctionUrlConfigs, ListTags, ListVersionsByFunction, PublishVersion, PutFunctionConcurrency, RemovePermission, TagResource, UntagResource, UpdateAlias, UpdateFunctionCode, UpdateFunctionConfiguration, UpdateFunctionUrlConfig
- layer: AddLayerVersionPermission, DeleteLayerVersion, GetLayerVersion, GetLayerVersionPolicy, ListLayerVersions, PublishLayerVersion, RemoveLayerVersionPermission
- event-source-mapping: DeleteEventSourceMapping, GetEventSourceMapping, UpdateEventSourceMapping

**eks**

- *: CreateCluster, ListAccessPolicies, ListClusters
- cluster: CreateAccessEntry, CreateNodegroup, DeleteCluster, DescribeCluster, ListAccessEntries, ListNodegroups, UpdateClusterConfig
- nodegroup: DeleteNodegroup, DescribeNodegroup
- access-entry: AssociateAccessPolicy, DeleteAccessEntry, DescribeAccessEntry, DisassociateAccessPolicy, ListAssociatedAccessPolicies, UpdateAccessEntry

Asks for nothing: Action=GetCallerIdentity, Action=AssumeRoleWithWebIdentity, PUT /b?policyStatus, PUT /b?location, DELETE /b?object-lock, DELETE /b?versioning, DELETE /b?acl, DELETE /b?notification, DELETE /b?requestPayment, DELETE /b?policyStatus, DELETE /b?logging, DELETE /b?location, DELETE /b?accelerate

Managed policies: AdministratorAccess (v1), AmazonS3FullAccess (v2), AmazonS3ReadOnlyAccess (v3), AWSLambdaBasicExecutionRole (v1), AWSLambdaExecute (v1), AmazonEC2ReadOnlyAccess (v5). Their documents are in the file.

### Azure: the 28 roles

Page is the one under `built-in-roles/`. N = notActions, D = dataActions, ND = notDataActions.

- **AcrPull** `7f951dda-4ed3-4680-a7ca-43fe172d538d` (containers.md): `Microsoft.ContainerRegistry/registries/pull/read`
- **AcrPush** `8311e382-0749-4cb8-b61a-304f252e45ec` (containers.md): `Microsoft.ContainerRegistry/registries/pull/read`, `Microsoft.ContainerRegistry/registries/push/write`
- **Azure Kubernetes Service Cluster Admin Role** `0ab0b1a8-8aac-4efd-b8c2-3ee1fb270be8` (containers.md): `Microsoft.ContainerService/managedClusters/listClusterAdminCredential/action`, `Microsoft.ContainerService/managedClusters/accessProfiles/listCredential/action`, `Microsoft.ContainerService/managedClusters/read`, `Microsoft.ContainerService/managedClusters/runcommand/action`
- **Azure Kubernetes Service Cluster User Role** `4abbcc35-e782-43d8-92c5-2d3f1bd2253f` (containers.md): `Microsoft.ContainerService/managedClusters/listClusterUserCredential/action`, `Microsoft.ContainerService/managedClusters/read`
- **Azure Kubernetes Service RBAC Admin** `3498e952-d568-435e-9b2c-8d77e338d7f7` (containers.md): `Microsoft.Authorization/*/read`, `Microsoft.Resources/subscriptions/operationresults/read`, `Microsoft.Resources/subscriptions/read`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.ContainerService/managedClusters/listClusterUserCredential/action`; D: `Microsoft.ContainerService/managedClusters/*`; ND: `Microsoft.ContainerService/managedClusters/resourcequotas/write`, `Microsoft.ContainerService/managedClusters/resourcequotas/delete`, `Microsoft.ContainerService/managedClusters/namespaces/write`, `Microsoft.ContainerService/managedClusters/namespaces/delete`
- **Azure Kubernetes Service RBAC Cluster Admin** `b1ff04bb-8a4e-4dc4-8eb5-8693973ce19b` (containers.md): `Microsoft.Authorization/*/read`, `Microsoft.Resources/subscriptions/operationresults/read`, `Microsoft.Resources/subscriptions/read`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.ContainerService/managedClusters/listClusterUserCredential/action`; D: `Microsoft.ContainerService/managedClusters/*`
- **Azure Kubernetes Service RBAC Reader** `7f6c6a51-bcf8-42ba-9220-52d62157d7db` (containers.md): `Microsoft.Authorization/*/read`, `Microsoft.Resources/subscriptions/operationresults/read`, `Microsoft.Resources/subscriptions/read`, `Microsoft.Resources/subscriptions/resourceGroups/read`; D: `Microsoft.ContainerService/managedClusters/apps/controllerrevisions/read`, `Microsoft.ContainerService/managedClusters/apps/daemonsets/read`, `Microsoft.ContainerService/managedClusters/apps/deployments/read`, `Microsoft.ContainerService/managedClusters/apps/replicasets/read`, `Microsoft.ContainerService/managedClusters/apps/statefulsets/read`, `Microsoft.ContainerService/managedClusters/autoscaling/horizontalpodautoscalers/read`, `Microsoft.ContainerService/managedClusters/batch/cronjobs/read`, `Microsoft.ContainerService/managedClusters/batch/jobs/read`, `Microsoft.ContainerService/managedClusters/configmaps/read`, `Microsoft.ContainerService/managedClusters/discovery.k8s.io/endpointslices/read`, `Microsoft.ContainerService/managedClusters/endpoints/read`, `Microsoft.ContainerService/managedClusters/events.k8s.io/events/read`, `Microsoft.ContainerService/managedClusters/events/read`, `Microsoft.ContainerService/managedClusters/extensions/daemonsets/read`, `Microsoft.ContainerService/managedClusters/extensions/deployments/read`, `Microsoft.ContainerService/managedClusters/extensions/ingresses/read`, `Microsoft.ContainerService/managedClusters/extensions/networkpolicies/read`, `Microsoft.ContainerService/managedClusters/extensions/replicasets/read`, `Microsoft.ContainerService/managedClusters/limitranges/read`, `Microsoft.ContainerService/managedClusters/metrics.k8s.io/pods/read`, `Microsoft.ContainerService/managedClusters/metrics.k8s.io/nodes/read`, `Microsoft.ContainerService/managedClusters/namespaces/read`, `Microsoft.ContainerService/managedClusters/networking.k8s.io/ingresses/read`, `Microsoft.ContainerService/managedClusters/networking.k8s.io/networkpolicies/read`, `Microsoft.ContainerService/managedClusters/persistentvolumeclaims/read`, `Microsoft.ContainerService/managedClusters/pods/read`, `Microsoft.ContainerService/managedClusters/policy/poddisruptionbudgets/read`, `Microsoft.ContainerService/managedClusters/replicationcontrollers/read`, `Microsoft.ContainerService/managedClusters/resourcequotas/read`, `Microsoft.ContainerService/managedClusters/serviceaccounts/read`, `Microsoft.ContainerService/managedClusters/services/read`
- **Azure Kubernetes Service RBAC Writer** `a7ffa36f-339b-4b5c-8bdf-e2c188b2c0eb` (containers.md): `Microsoft.Authorization/*/read`, `Microsoft.Resources/subscriptions/operationresults/read`, `Microsoft.Resources/subscriptions/read`, `Microsoft.Resources/subscriptions/resourceGroups/read`; D: `Microsoft.ContainerService/managedClusters/apps/controllerrevisions/read`, `Microsoft.ContainerService/managedClusters/apps/daemonsets/*`, `Microsoft.ContainerService/managedClusters/apps/deployments/*`, `Microsoft.ContainerService/managedClusters/apps/replicasets/*`, `Microsoft.ContainerService/managedClusters/apps/statefulsets/*`, `Microsoft.ContainerService/managedClusters/autoscaling/horizontalpodautoscalers/*`, `Microsoft.ContainerService/managedClusters/batch/cronjobs/*`, `Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/read`, `Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/write`, `Microsoft.ContainerService/managedClusters/coordination.k8s.io/leases/delete`, `Microsoft.ContainerService/managedClusters/discovery.k8s.io/endpointslices/read`, `Microsoft.ContainerService/managedClusters/batch/jobs/*`, `Microsoft.ContainerService/managedClusters/configmaps/*`, `Microsoft.ContainerService/managedClusters/endpoints/*`, `Microsoft.ContainerService/managedClusters/events.k8s.io/events/read`, `Microsoft.ContainerService/managedClusters/events/*`, `Microsoft.ContainerService/managedClusters/extensions/daemonsets/*`, `Microsoft.ContainerService/managedClusters/extensions/deployments/*`, `Microsoft.ContainerService/managedClusters/extensions/ingresses/*`, `Microsoft.ContainerService/managedClusters/extensions/networkpolicies/*`, `Microsoft.ContainerService/managedClusters/extensions/replicasets/*`, `Microsoft.ContainerService/managedClusters/limitranges/read`, `Microsoft.ContainerService/managedClusters/metrics.k8s.io/pods/read`, `Microsoft.ContainerService/managedClusters/metrics.k8s.io/nodes/read`, `Microsoft.ContainerService/managedClusters/namespaces/read`, `Microsoft.ContainerService/managedClusters/networking.k8s.io/ingresses/*`, `Microsoft.ContainerService/managedClusters/networking.k8s.io/networkpolicies/*`, `Microsoft.ContainerService/managedClusters/persistentvolumeclaims/*`, `Microsoft.ContainerService/managedClusters/pods/*`, `Microsoft.ContainerService/managedClusters/policy/poddisruptionbudgets/*`, `Microsoft.ContainerService/managedClusters/replicationcontrollers/*`, `Microsoft.ContainerService/managedClusters/resourcequotas/read`, `Microsoft.ContainerService/managedClusters/secrets/*`, `Microsoft.ContainerService/managedClusters/serviceaccounts/*`, `Microsoft.ContainerService/managedClusters/services/*`
- **Contributor** `b24988ac-6180-42a0-ab88-20f7382dd24c` (privileged.md): `*`; N: `Microsoft.Authorization/*/Delete`, `Microsoft.Authorization/*/Write`, `Microsoft.Authorization/elevateAccess/Action`, `Microsoft.Blueprint/blueprintAssignments/write`, `Microsoft.Blueprint/blueprintAssignments/delete`, `Microsoft.Compute/galleries/share/action`, `Microsoft.Purview/consents/write`, `Microsoft.Purview/consents/delete`, `Microsoft.Resources/deploymentStacks/manageDenySetting/action`, `Microsoft.Subscription/cancel/action`, `Microsoft.Subscription/enable/action`
- **Key Vault Administrator** `00482a5a-887f-4fb3-b363-3b7fe8e74483` (security.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/deployments/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`, `Microsoft.KeyVault/checkNameAvailability/read`, `Microsoft.KeyVault/deletedVaults/read`, `Microsoft.KeyVault/locations/*/read`, `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/operations/read`; D: `Microsoft.KeyVault/vaults/*`
- **Key Vault Certificates Officer** `a4417e6f-fecd-4de8-b567-7b0420556985` (security.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/deployments/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`, `Microsoft.KeyVault/checkNameAvailability/read`, `Microsoft.KeyVault/deletedVaults/read`, `Microsoft.KeyVault/locations/*/read`, `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/operations/read`; D: `Microsoft.KeyVault/vaults/certificatecas/*`, `Microsoft.KeyVault/vaults/certificates/*`, `Microsoft.KeyVault/vaults/certificatecontacts/write`
- **Key Vault Crypto Officer** `14b46e9e-c2b7-41b4-b07b-48a6ebf60603` (security.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/deployments/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`, `Microsoft.KeyVault/checkNameAvailability/read`, `Microsoft.KeyVault/deletedVaults/read`, `Microsoft.KeyVault/locations/*/read`, `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/operations/read`; D: `Microsoft.KeyVault/vaults/keys/*`, `Microsoft.KeyVault/vaults/keyrotationpolicies/*`
- **Key Vault Crypto User** `12338af0-0e69-4776-bea7-57ae8d297424` (security.md): no actions; D: `Microsoft.KeyVault/vaults/keys/read`, `Microsoft.KeyVault/vaults/keys/update/action`, `Microsoft.KeyVault/vaults/keys/backup/action`, `Microsoft.KeyVault/vaults/keys/encrypt/action`, `Microsoft.KeyVault/vaults/keys/decrypt/action`, `Microsoft.KeyVault/vaults/keys/wrap/action`, `Microsoft.KeyVault/vaults/keys/unwrap/action`, `Microsoft.KeyVault/vaults/keys/sign/action`, `Microsoft.KeyVault/vaults/keys/verify/action`; **nimbusAlsoGrants**: ['Microsoft.KeyVault/*/read']; **why**: Microsoft gives this role no actions at all. azurerm reads the vault before it reaches the data plane, so Nimbus lets the role read it.
- **Key Vault Reader** `21090545-7ca7-4776-b22c-e363652d74d2` (security.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`, `Microsoft.KeyVault/checkNameAvailability/read`, `Microsoft.KeyVault/deletedVaults/read`, `Microsoft.KeyVault/locations/*/read`, `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/operations/read`; D: `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/vaults/secrets/readMetadata/action`
- **Key Vault Secrets Officer** `b86a8fe4-44ce-4948-aee5-eccb2c155cd7` (security.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/deployments/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`, `Microsoft.KeyVault/checkNameAvailability/read`, `Microsoft.KeyVault/deletedVaults/read`, `Microsoft.KeyVault/locations/*/read`, `Microsoft.KeyVault/vaults/*/read`, `Microsoft.KeyVault/operations/read`; D: `Microsoft.KeyVault/vaults/secrets/*`
- **Key Vault Secrets User** `4633458b-17de-408a-b874-0445c86b69e6` (security.md): no actions; D: `Microsoft.KeyVault/vaults/secrets/getSecret/action`, `Microsoft.KeyVault/vaults/secrets/readMetadata/action`; **nimbusAlsoGrants**: ['Microsoft.KeyVault/*/read']; **why**: Microsoft gives this role no actions at all. azurerm reads the vault before it reaches the data plane, so Nimbus lets the role read it.
- **Managed Identity Contributor** `e40ec5ca-96e0-45a2-b4ff-59039f2c2b59` (identity.md): `Microsoft.ManagedIdentity/userAssignedIdentities/read`, `Microsoft.ManagedIdentity/userAssignedIdentities/write`, `Microsoft.ManagedIdentity/userAssignedIdentities/delete`, `Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/read`, `Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/write`, `Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials/delete`, `Microsoft.ManagedIdentity/userAssignedIdentities/revokeTokens/action`, `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Resources/deployments/*`, `Microsoft.Support/*`
- **Managed Identity Operator** `f1a07417-d97a-45cb-824c-7a7467783830` (identity.md): `Microsoft.ManagedIdentity/userAssignedIdentities/*/read`, `Microsoft.ManagedIdentity/userAssignedIdentities/*/assign/action`, `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Resources/deployments/*`, `Microsoft.Support/*`
- **Network Contributor** `4d97b98b-1d4f-4787-a291-c67834d212e7` (networking.md): `Microsoft.Authorization/*/read`, `Microsoft.Insights/alertRules/*`, `Microsoft.Network/*`, `Microsoft.ResourceHealth/availabilityStatuses/read`, `Microsoft.Resources/deployments/*`, `Microsoft.Resources/subscriptions/resourceGroups/read`, `Microsoft.Support/*`
- **Owner** `8e3af657-a8ff-443c-a75c-2fe8c4bcb635` (privileged.md): `*`
- **Reader** `acdd72a7-3385-48ef-bd42-f606fba81ae7` (general.md): `*/read`
- **Storage Blob Data Contributor** `ba92f5b4-2d11-453d-a403-e96b0029c9fe` (storage.md): `Microsoft.Storage/storageAccounts/blobServices/containers/delete`, `Microsoft.Storage/storageAccounts/blobServices/containers/read`, `Microsoft.Storage/storageAccounts/blobServices/containers/write`, `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`; D: `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/delete`, `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read`, `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/write`, `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/move/action`, `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/add/action`
- **Storage Blob Data Owner** `b7e6dc6d-f1e8-4753-8033-0f276bb0955b` (storage.md): `Microsoft.Storage/storageAccounts/blobServices/containers/*`, `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`; D: `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/*`
- **Storage Blob Data Reader** `2a2b9908-6ea1-4ae2-8e65-a410df84e7d1` (storage.md): `Microsoft.Storage/storageAccounts/blobServices/containers/read`, `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`; D: `Microsoft.Storage/storageAccounts/blobServices/containers/blobs/read`
- **Storage Blob Delegator** `db58b8e5-c6ad-4a2a-8342-4190687cbf4a` (storage.md): `Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action`
- **Storage Queue Data Contributor** `974c5e8b-45b9-4653-ba55-5f855dd0fb88` (storage.md): `Microsoft.Storage/storageAccounts/queueServices/queues/delete`, `Microsoft.Storage/storageAccounts/queueServices/queues/read`, `Microsoft.Storage/storageAccounts/queueServices/queues/write`; D: `Microsoft.Storage/storageAccounts/queueServices/queues/messages/delete`, `Microsoft.Storage/storageAccounts/queueServices/queues/messages/read`, `Microsoft.Storage/storageAccounts/queueServices/queues/messages/write`, `Microsoft.Storage/storageAccounts/queueServices/queues/messages/process/action`
- **Storage Table Data Contributor** `0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3` (storage.md): `Microsoft.Storage/storageAccounts/tableServices/tables/read`, `Microsoft.Storage/storageAccounts/tableServices/tables/write`, `Microsoft.Storage/storageAccounts/tableServices/tables/delete`; D: `Microsoft.Storage/storageAccounts/tableServices/tables/entities/read`, `Microsoft.Storage/storageAccounts/tableServices/tables/entities/write`, `Microsoft.Storage/storageAccounts/tableServices/tables/entities/delete`, `Microsoft.Storage/storageAccounts/tableServices/tables/entities/add/action`, `Microsoft.Storage/storageAccounts/tableServices/tables/entities/update/action`
- **User Access Administrator** `18d7d88d-d35e-4fb5-a5c3-7773c20a72d9` (privileged.md): `*/read`, `Microsoft.Authorization/*`, `Microsoft.Support/*`

### Azure: the actions asked for, by type

- `Microsoft.ApiManagement/locations/deletedservices`: delete, read
- `Microsoft.ApiManagement/service`: delete, read, write
- `Microsoft.ApiManagement/service/apis`: delete, read, write
- `Microsoft.ApiManagement/service/portalSettings`: listSecrets/action, read, write
- `Microsoft.ApiManagement/service/tenant`: delete, listSecrets/action, read, write
- `microsoft.app`: register/action
- `microsoft.app/containerapps`: delete, getauthtoken/action, listsecrets/action, read, start/action, stop/action, write
- `Microsoft.App/containerApps/eventstream`: read
- `microsoft.app/containerapps/revisions`: read, restart/action
- `microsoft.app/containerapps/revisions/replicas`: read
- `microsoft.app/jobs`: delete, listsecrets/action, read, start/action, stop/action, write
- `microsoft.app/jobs/execution`: read
- `microsoft.app/jobs/executions`: read
- `microsoft.app/jobs/stop`: execution/action
- `microsoft.app/managedenvironments`: delete, read, write
- `Microsoft.Authorization/roleAssignments`: delete, read, write
- `Microsoft.Authorization/roleDefinitions`: read
- `Microsoft.Cache/redis`: delete, listKeys/action, read, write
- `Microsoft.Compute/disks`: delete, read, write
- `Microsoft.Compute/skus`: read
- `Microsoft.Compute/virtualMachines`: deallocate/action, delete, powerOff/action, read, restart/action, start/action, write
- `Microsoft.Compute/virtualMachines/instanceView`: read
- `Microsoft.ContainerRegistry/checkNameAvailability`: read
- `Microsoft.ContainerRegistry/registries`: delete, listCredentials/action, read, write
- `Microsoft.ContainerService/managedClusters`: delete, listClusterAdminCredential/action, listClusterUserCredential/action, read, write
- `Microsoft.ContainerService/managedClusters/agentPools`: delete, read, write
- `Microsoft.DBforPostgreSQL`: checkNameAvailability/action
- `Microsoft.DBforPostgreSQL/flexibleServers`: delete, read, write
- `Microsoft.DBforPostgreSQL/flexibleServers/databases`: delete, read, write
- `Microsoft.DBforPostgreSQL/flexibleServers/firewallRules`: delete, read, write
- `Microsoft.EventGrid/eventSubscriptions`: delete, read, write
- `Microsoft.EventGrid/topics`: delete, listKeys/action, read, write
- `Microsoft.Insights/DiagnosticSettings`: Delete, Read, Write
- `Microsoft.KeyVault/checkNameAvailability`: read
- `Microsoft.KeyVault/deletedVaults`: read
- `Microsoft.KeyVault/locations/deletedVaults`: purge/action, read
- `Microsoft.KeyVault/vaults`: delete, read, write
- `Microsoft.KeyVault/vaults/accessPolicies`: write
- `Microsoft.KeyVault/vaults/certificatecontacts`: read, write
- `Microsoft.KeyVault/vaults/certificates`: backup/action, create/action, delete, import/action, purge/action, read, recover/action, restore/action, update/action
- `Microsoft.KeyVault/vaults/keyrotationpolicies`: read, write
- `Microsoft.KeyVault/vaults/keys`: backup/action, create/action, decrypt/action, delete, encrypt/action, import/action, purge/action, read, recover/action, restore/action, rotate/action, sign/action, unwrap/action, update/action, verify/action, wrap/action
- `Microsoft.KeyVault/vaults/secrets`: backup/action, delete, getSecret/action, purge/action, readMetadata/action, recover/action, restore/action, setSecret/action, update/action
- `Microsoft.ManagedIdentity/userAssignedIdentities`: delete, read, write
- `Microsoft.ManagedIdentity/userAssignedIdentities/federatedIdentityCredentials`: delete, read, write
- `Microsoft.Management/managementGroups`: delete, read, write
- `Microsoft.Management/managementGroups/subscriptions`: write
- `Microsoft.Network/loadBalancers`: delete, read, write
- `Microsoft.Network/natGateways`: delete, read, write
- `Microsoft.Network/networkInterfaces`: delete, read, write
- `Microsoft.Network/networkSecurityGroups`: delete, read, write
- `Microsoft.Network/networkSecurityGroups/securityRules`: delete, read, write
- `Microsoft.Network/privateDnsZones`: delete, read, write
- `Microsoft.Network/publicIPAddresses`: delete, read, write
- `Microsoft.Network/routeTables`: delete, read, write
- `Microsoft.Network/routeTables/routes`: delete, read, write
- `Microsoft.Network/trafficManagerProfiles`: delete, read, write
- `Microsoft.Network/trafficManagerProfiles/azureEndpoints`: delete, read, write
- `Microsoft.Network/virtualNetworks`: delete, read, write
- `Microsoft.Network/virtualNetworks/subnets`: delete, read, write
- `Microsoft.OperationalInsights/workspaces`: delete, read, sharedkeys/action, write
- `Microsoft.Resources/deployments`: delete, read, validate/action, whatIf/action, write
- `Microsoft.Resources/deployments/operations`: read
- `Microsoft.Resources/providers`: read
- `Microsoft.Resources/subscriptions`: read
- `Microsoft.Resources/subscriptions/locations`: read
- `Microsoft.Resources/subscriptions/resourceGroups`: delete, read, write
- `Microsoft.Resources/subscriptions/resourcegroups/resources`: read
- `Microsoft.Resources/subscriptions/resources`: read
- `Microsoft.Storage/checknameavailability`: read
- `Microsoft.Storage/storageAccounts`: delete, listkeys/action, read, regeneratekey/action, write
- `Microsoft.Storage/storageAccounts/blobServices`: read, write
- `Microsoft.Storage/storageAccounts/blobServices/containers`: delete, read, write
- `Microsoft.Storage/storageAccounts/fileServices`: read, write
- `Microsoft.Storage/storageAccounts/queueServices`: read, write
- `Microsoft.Storage/storageAccounts/queueServices/queues`: delete, read, write
- `microsoft.web/checknameavailability`: read
- `Microsoft.Web/serverfarms`: Delete, Read, Write
- `Microsoft.Web/sites`: Delete, publishxml/action, Read, restart/action, start/action, stop/action, Write
- `Microsoft.Web/sites/basicPublishingCredentialsPolicies`: Read, Write
- `Microsoft.Web/sites/config`: list/action, Read, Write
- `microsoft.web/sites/config`: delete
- `Microsoft.Web/sites/deploymentStatus`: read
- `microsoft.web/sites/publishxml`: read
- `Microsoft.Web/sites/slots`: Read
- `Microsoft.Web/sites/sourcecontrols`: Delete, Read, Write
- `microsoft.web/webappstacks`: read

Rows marked undocumented: `Microsoft.App/containerApps/eventstream/read`, `Microsoft.KeyVault/vaults/certificatecontacts/read`, `Microsoft.Network/natGateways/delete`, `Microsoft.Network/natGateways/read`, `Microsoft.Network/natGateways/write`, `Microsoft.Web/sites/deploymentStatus/read`

### Google Cloud: permission for each request

- `compute.networks.list`: GET /global/networks
- `compute.networks.create`: POST /global/networks
- `compute.networks.get`: GET /global/networks/n
- `compute.networks.update`: PATCH /global/networks/n
- `compute.networks.delete`: DELETE /global/networks/n
- `compute.subnetworks.list`: GET /regions/r/subnetworks; GET /aggregated/subnetworks
- `compute.subnetworks.create`: POST /regions/r/subnetworks
- `compute.subnetworks.get`: GET /regions/r/subnetworks/n
- `compute.subnetworks.update`: PATCH /regions/r/subnetworks/n
- `compute.subnetworks.delete`: DELETE /regions/r/subnetworks/n
- `compute.firewalls.list`: GET /global/firewalls
- `compute.firewalls.create`: POST /global/firewalls
- `compute.firewalls.get`: GET /global/firewalls/n
- `compute.firewalls.update`: PATCH /global/firewalls/n; PUT /global/firewalls/n
- `compute.firewalls.delete`: DELETE /global/firewalls/n
- `compute.instances.list`: GET /zones/z/instances; GET /aggregated/instances
- `compute.instances.create`: POST /zones/z/instances
- `compute.instances.get`: GET /zones/z/instances/n
- `compute.instances.update`: PATCH /zones/z/instances/n
- `compute.instances.delete`: DELETE /zones/z/instances/n
- `compute.addresses.list`: GET /regions/r/addresses
- `compute.addresses.create`: POST /regions/r/addresses
- `compute.addresses.get`: GET /regions/r/addresses/n
- `compute.addresses.delete`: DELETE /regions/r/addresses/n
- `compute.routes.list`: GET /global/routes
- `compute.routes.create`: POST /global/routes
- `compute.routes.get`: GET /global/routes/n
- `compute.routes.delete`: DELETE /global/routes/n
- `compute.routers.list`: GET /regions/r/routers; GET /aggregated/routers
- `compute.routers.create`: POST /regions/r/routers
- `compute.routers.get`: GET /regions/r/routers/n
- `compute.routers.update`: PATCH /regions/r/routers/n
- `compute.routers.delete`: DELETE /regions/r/routers/n
- `compute.globalOperations.list`: GET /aggregated/operations; GET /global/operations
- `compute.instances.stop`: POST /zones/z/instances/i/stop
- `compute.instances.start`: POST /zones/z/instances/i/start
- `compute.instances.reset`: POST /zones/z/instances/i/reset
- `compute.instances.setMetadata`: POST /zones/z/instances/i/setMetadata
- `compute.instances.setLabels`: POST /zones/z/instances/i/setLabels
- `compute.instances.setTags`: POST /zones/z/instances/i/setTags
- `compute.instances.setMachineType`: POST /zones/z/instances/i/setMachineType
- `compute.zones.list`: GET /zones
- `compute.zones.get`: GET /zones/z
- `compute.regions.list`: GET /regions
- `compute.regions.get`: GET /regions/r
- `compute.projects.get`: GET 
- `compute.instanceGroupManagers.get`: GET /zones/z/instanceGroupManagers/g
- `compute.instanceGroupManagers.list`: GET /zones/z/instanceGroupManagers
- `compute.images.get`: GET /compute/v1/projects/debian-cloud/global/images/debian-12
- `compute.images.getFromFamily`: GET /compute/v1/projects/debian-cloud/global/images/family/debian-12
- `compute.machineTypes.get`: GET /zones/z/machineTypes/e2
- `compute.machineTypes.list`: GET /zones/z/machineTypes
- `compute.disks.get`: GET /zones/z/disks/d
- `compute.zoneOperations.list`: GET /zones/z/operations
- `compute.regionOperations.list`: GET /regions/r/operations
- `compute.zoneOperations.get`: GET /zones/z/operations/o; POST /zones/z/operations/o/wait
- `storage.buckets.list`: GET /storage/v1/b
- `storage.buckets.create`: POST /storage/v1/b
- `storage.buckets.get`: GET /storage/v1/b/n
- `storage.buckets.update`: PATCH /storage/v1/b/n; PUT /storage/v1/b/n
- `storage.buckets.delete`: DELETE /storage/v1/b/n
- `storage.objects.list`: GET /storage/v1/b/b1/o; GET /storage/v1/b/b1/storageLayout
- `storage.objects.create`: POST /storage/v1/b/b1/o; POST /upload/storage/v1/b/b1/o?uploadType=media&name=x; PUT /upload/storage/v1/b/b1/o?uploadType=resumable&upload_id=1; PUT /upload/storage/v1/b/b1/o?upload_id=1&name=x
- `storage.objects.get`: GET /storage/v1/b/b1/o/n; GET /storage/v1/b/b1/o/a?alt=media; GET /storage/v1/b/b1/o/d/x.txt
- `storage.objects.update`: PATCH /storage/v1/b/b1/o/n
- `storage.objects.delete`: DELETE /storage/v1/b/b1/o/n
- `storage.anywhereCaches.list`: GET /storage/v1/b/b1/anywhereCaches
- `storage.buckets.getIamPolicy`: GET /storage/v1/b/b1/iam
- `storage.buckets.setIamPolicy`: PUT /storage/v1/b/b1/iam
- `none`: GET /v1/projects; POST :testIamPermissions; POST /serviceAccounts/e:testIamPermissions; POST /topics/n:testIamPermissions; POST /subscriptions/n:testIamPermissions; POST /locations/l/services/s:testIamPermissions; GET /locations/l/runtimes
- `resourcemanager.projects.create`: POST /v1/projects
- `resourcemanager.projects.get`: GET 
- `resourcemanager.projects.delete`: DELETE 
- `resourcemanager.projects.getIamPolicy`: POST :getIamPolicy
- `resourcemanager.projects.setIamPolicy`: POST :setIamPolicy
- `resourcemanager.projects.list`: GET /v3/projects
- `iam.serviceAccounts.list`: GET /serviceAccounts
- `iam.serviceAccounts.create`: POST /serviceAccounts
- `iam.serviceAccounts.get`: GET /serviceAccounts/n
- `iam.serviceAccounts.update`: PATCH /serviceAccounts/n
- `iam.serviceAccounts.delete`: DELETE /serviceAccounts/n
- `iam.serviceAccountKeys.list`: GET /serviceAccounts/e/keys
- `iam.serviceAccountKeys.create`: POST /serviceAccounts/e/keys
- `iam.serviceAccountKeys.get`: GET /serviceAccounts/e/keys/n
- `iam.serviceAccountKeys.delete`: DELETE /serviceAccounts/e/keys/n
- `iam.serviceAccounts.getIamPolicy`: POST /serviceAccounts/e:getIamPolicy
- `iam.serviceAccounts.setIamPolicy`: POST /serviceAccounts/e:setIamPolicy
- `iam.serviceAccounts.enable`: POST /serviceAccounts/e:enable
- `iam.serviceAccounts.disable`: POST /serviceAccounts/e:disable
- `iam.serviceAccounts.signJwt`: POST /serviceAccounts/e:signJwt
- `iam.serviceAccounts.signBlob`: POST /serviceAccounts/e:signBlob
- `pubsub.topics.list`: GET /topics
- `pubsub.topics.get`: GET /topics/n
- `pubsub.topics.update`: PATCH /topics/n
- `pubsub.topics.create`: PUT /topics/n
- `pubsub.topics.delete`: DELETE /topics/n
- `pubsub.topics.publish`: POST /topics/n:publish
- `pubsub.topics.getIamPolicy`: POST /topics/n:getIamPolicy; GET /topics/n:getIamPolicy
- `pubsub.topics.setIamPolicy`: POST /topics/n:setIamPolicy
- `pubsub.subscriptions.list`: GET /subscriptions
- `pubsub.subscriptions.get`: GET /subscriptions/n
- `pubsub.subscriptions.update`: PATCH /subscriptions/n; POST /subscriptions/n:modifyPushConfig
- `pubsub.subscriptions.create` and `pubsub.topics.attachSubscription`: PUT /subscriptions/n
- `pubsub.subscriptions.delete`: DELETE /subscriptions/n
- `pubsub.subscriptions.consume`: POST /subscriptions/n:pull; POST /subscriptions/n:acknowledge; POST /subscriptions/n:modifyAckDeadline
- `pubsub.subscriptions.getIamPolicy`: POST /subscriptions/n:getIamPolicy; GET /subscriptions/n:getIamPolicy
- `pubsub.subscriptions.setIamPolicy`: POST /subscriptions/n:setIamPolicy
- `container.clusters.list`: GET /locations/l/clusters; GET /zones/z/clusters
- `container.clusters.create`: POST /locations/l/clusters
- `container.clusters.get`: GET /locations/l/clusters/n; GET /locations/l/clusters/c/nodePools; GET /locations/l/clusters/c/nodePools/n
- `container.clusters.update`: PATCH /locations/l/clusters/n; POST /locations/l/clusters/c/nodePools; PATCH /locations/l/clusters/c/nodePools/n; DELETE /locations/l/clusters/c/nodePools/n; POST /locations/l/clusters/c/nodePools/n:setSize; PUT /locations/l/clusters/c/nodePools/n:setSize; POST /locations/l/clusters/c/nodePools/n:setManagement; POST /locations/l/clusters/c/nodePools/n:setAutoscaling; POST /locations/l/clusters/c/nodePools/n:update
- `container.clusters.delete`: DELETE /locations/l/clusters/n
- `container.operations.get`: GET /locations/l/operations/o
- `container.operations.list`: GET /locations/l/operations
- `run.services.list`: GET /locations/l/services; GET /apis/serving.knative.dev/v1/namespaces/p/services
- `run.services.create`: POST /locations/l/services
- `run.services.get`: GET /locations/l/services/n; GET /apis/serving.knative.dev/v1/namespaces/p/services/n
- `run.services.update`: PATCH /locations/l/services/n
- `run.services.delete`: DELETE /locations/l/services/n
- `run.revisions.list`: GET /locations/l/services/s/revisions; GET /apis/serving.knative.dev/v1/namespaces/p/revisions
- `run.revisions.get`: GET /locations/l/services/s/revisions/r; GET /apis/serving.knative.dev/v1/namespaces/p/revisions/n
- `run.revisions.delete`: DELETE /locations/l/services/s/revisions/r
- `run.operations.get`: GET /locations/l/operations/o
- `run.services.getIamPolicy`: GET /locations/l/services/s:getIamPolicy; POST /locations/l/services/s:getIamPolicy
- `run.services.setIamPolicy`: POST /locations/l/services/s:setIamPolicy
- `cloudfunctions.functions.list`: GET /locations/l/functions; GET /locations/-/functions
- `cloudfunctions.functions.create`: POST /locations/l/functions
- `cloudfunctions.functions.get`: GET /locations/l/functions/n
- `cloudfunctions.functions.update`: PATCH /locations/l/functions/n
- `cloudfunctions.functions.delete`: DELETE /locations/l/functions/n
- `cloudfunctions.functions.sourceCodeSet`: POST /locations/l/functions:generateUploadUrl
- `cloudfunctions.functions.getIamPolicy`: GET /locations/l/functions/f:getIamPolicy
- `cloudfunctions.functions.setIamPolicy`: POST /locations/l/functions/f:setIamPolicy
- `cloudfunctions.locations.list`: GET /locations
- `run.locations.list`: GET /locations
- `run.configurations.list`: GET /apis/serving.knative.dev/v1/namespaces/p/configurations
- `run.configurations.get`: GET /apis/serving.knative.dev/v1/namespaces/p/configurations/n
- `run.routes.list`: GET /apis/serving.knative.dev/v1/namespaces/p/routes
- `run.routes.get`: GET /apis/serving.knative.dev/v1/namespaces/p/routes/n
- `serviceusage.services.get`: GET /services/run.googleapis.com
- `serviceusage.services.list`: GET /services
- `cloudbuild.builds.get`: GET /locations/l/defaultServiceAccount
- `storage.objects.create` and `storage.objects.get`, `storage.objects.get`: POST /storage/v1/b/b1/o/a/compose

### Google Cloud: what each role holds, of the 483 permissions

- `roles/cloudfunctions.admin` (31): `cloudbuild.builds.get` `cloudfunctions.functions.{create,delete,get,getIamPolicy,list,setIamPolicy,sourceCodeSet,update}` `cloudfunctions.locations.list` `resourcemanager.projects.{get,getIamPolicy,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{delete,get,list}` `run.routes.{get,list}` `run.services.{create,delete,get,getIamPolicy,list,setIamPolicy,update}` `serviceusage.services.{get,list}`
- `roles/cloudfunctions.developer` (27): `cloudbuild.builds.get` `cloudfunctions.functions.{create,delete,get,list,sourceCodeSet,update}` `cloudfunctions.locations.list` `resourcemanager.projects.{get,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{delete,get,list}` `run.routes.{get,list}` `run.services.{create,delete,get,getIamPolicy,list,update}` `serviceusage.services.{get,list}`
- `roles/cloudfunctions.viewer` (20): `cloudbuild.builds.get` `cloudfunctions.functions.{get,getIamPolicy,list}` `cloudfunctions.locations.list` `resourcemanager.projects.{get,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{get,list}` `run.routes.{get,list}` `run.services.{get,getIamPolicy,list}` `serviceusage.services.{get,list}`
- `roles/compute.admin` (60): `compute.addresses.{create,delete,get,list}` `compute.disks.get` `compute.firewalls.{create,delete,get,list,update}` `compute.globalOperations.list` `compute.images.{get,getFromFamily}` `compute.instanceGroupManagers.{get,list}` `compute.instances.{create,delete,get,list,reset,setLabels,setMachineType,setMetadata,setTags,start,stop,update}` `compute.machineTypes.{get,list}` `compute.networks.{create,delete,get,list,update}` `compute.projects.get` `compute.regionOperations.list` `compute.regions.{get,list}` `compute.routers.{create,delete,get,list,update}` `compute.routes.{create,delete,get,list}` `compute.subnetworks.{create,delete,get,list,update}` `compute.zoneOperations.{get,list}` `compute.zones.{get,list}` `resourcemanager.projects.{get,list}` `serviceusage.services.{get,list}`
- `roles/compute.instanceAdmin.v1` (44): `compute.addresses.{get,list}` `compute.disks.get` `compute.firewalls.{get,list}` `compute.globalOperations.list` `compute.images.{get,getFromFamily}` `compute.instanceGroupManagers.{get,list}` `compute.instances.{create,delete,get,list,reset,setLabels,setMachineType,setMetadata,setTags,start,stop,update}` `compute.machineTypes.{get,list}` `compute.networks.{get,list}` `compute.projects.get` `compute.regionOperations.list` `compute.regions.{get,list}` `compute.routers.{get,list}` `compute.routes.{get,list}` `compute.subnetworks.{get,list}` `compute.zoneOperations.{get,list}` `compute.zones.{get,list}` `resourcemanager.projects.{get,list}` `serviceusage.services.{get,list}`
- `roles/compute.networkAdmin` (44): `compute.addresses.{create,delete,get,list}` `compute.firewalls.{get,list}` `compute.globalOperations.list` `compute.instanceGroupManagers.{get,list}` `compute.instances.{get,list}` `compute.machineTypes.{get,list}` `compute.networks.{create,delete,get,list,update}` `compute.projects.get` `compute.regionOperations.list` `compute.regions.{get,list}` `compute.routers.{create,delete,get,list,update}` `compute.routes.{create,delete,get,list}` `compute.subnetworks.{create,delete,get,list,update}` `compute.zoneOperations.{get,list}` `compute.zones.{get,list}` `resourcemanager.projects.{get,list}` `serviceusage.services.{get,list}`
- `roles/compute.viewer` (34): `compute.addresses.{get,list}` `compute.disks.get` `compute.firewalls.{get,list}` `compute.globalOperations.list` `compute.images.{get,getFromFamily}` `compute.instanceGroupManagers.{get,list}` `compute.instances.{get,list}` `compute.machineTypes.{get,list}` `compute.networks.{get,list}` `compute.projects.get` `compute.regionOperations.list` `compute.regions.{get,list}` `compute.routers.{get,list}` `compute.routes.{get,list}` `compute.subnetworks.{get,list}` `compute.zoneOperations.{get,list}` `compute.zones.{get,list}` `resourcemanager.projects.{get,list}` `serviceusage.services.{get,list}`
- `roles/container.admin` (349): all but  and everything outside `container.*` except `resourcemanager.projects.{get,list}`
- `roles/container.clusterViewer` (4): `container.clusters.{get,list}` `resourcemanager.projects.{get,list}`
- `roles/container.developer` (313): all but `container.certificateSigningRequests.{approve,getStatus}` `container.clusterRoleBindings.{create,delete,update}` `container.clusterRoles.{bind,create,delete,escalate,update}` `container.clusters.{create,delete,impersonate,update}` `container.controllerRevisions.{create,delete,update}` `container.mutatingWebhookConfigurations.{create,delete,update}` `container.operations.{get,list}` `container.podSecurityPolicies.{create,delete,update}` `container.roleBindings.{create,delete,update}` `container.roles.{bind,create,delete,escalate,update}` `container.validatingWebhookConfigurations.{create,delete,update}` and everything outside `container.*` except `resourcemanager.projects.{get,list}`
- `roles/container.viewer` (137): `container.apiServices.{get,getStatus,list}` `container.backendConfigs.{get,list}` `container.bindings.{get,list}` `container.certificateSigningRequests.{get,getStatus,list}` `container.clusterRoleBindings.{get,list}` `container.clusterRoles.{get,list}` `container.clusters.{get,list}` `container.componentStatuses.{get,list}` `container.configMaps.{get,list}` `container.controllerRevisions.{get,list}` `container.cronJobs.{get,getStatus,list}` `container.csiDrivers.{get,list}` `container.csiNodes.{get,list}` `container.customResourceDefinitions.{get,getStatus,list}` `container.daemonSets.{get,getStatus,list}` `container.deployments.{get,getScale,getStatus,list}` `container.endpointSlices.{get,list}` `container.endpoints.{get,list}` `container.events.{get,list}` `container.frontendConfigs.{get,list}` `container.horizontalPodAutoscalers.{get,getStatus,list}` `container.ingresses.{get,getStatus,list}` `container.jobs.{get,getStatus,list}` `container.leases.{get,list}` `container.limitRanges.{get,list}` `container.managedCertificates.{get,list}` `container.mutatingWebhookConfigurations.{get,list}` `container.namespaces.{get,getStatus,list}` `container.networkPolicies.{get,list}` `container.nodes.{get,getStatus,list}` `container.operations.{get,list}` `container.persistentVolumeClaims.{get,getStatus,list}` `container.persistentVolumes.{get,getStatus,list}` `container.podDisruptionBudgets.{get,getStatus,list}` `container.podSecurityPolicies.{get,list}` `container.podTemplates.{get,list}` `container.pods.{get,getStatus,list}` `container.priorityClasses.{get,list}` `container.replicaSets.{get,getScale,getStatus,list}` `container.replicationControllers.{get,getScale,getStatus,list}` `container.resourceQuotas.{get,getStatus,list}` `container.roleBindings.{get,list}` `container.roles.{get,list}` `container.runtimeClasses.{get,list}` `container.serviceAccounts.{get,list}` `container.services.{get,getStatus,list}` `container.statefulSets.{get,getScale,getStatus,list}` `container.storageClasses.{get,list}` `container.thirdPartyObjects.{get,list}` `container.tokenReviews.create` `container.validatingWebhookConfigurations.{get,list}` `container.volumeAttachments.{get,getStatus,list}` `container.volumeSnapshotClasses.{get,list}` `container.volumeSnapshotContents.{get,getStatus,list}` `container.volumeSnapshots.{get,list}` `resourcemanager.projects.{get,list}`
- `roles/editor` (439): all but `cloudfunctions.functions.setIamPolicy` `container.certificateSigningRequests.approve` `container.clusterRoleBindings.{create,delete,update}` `container.clusterRoles.{bind,create,delete,escalate,update}` `container.clusters.impersonate` `container.localSubjectAccessReviews.create` `container.roleBindings.{create,delete,update}` `container.roles.{bind,create,delete,escalate,update}` `container.serviceAccounts.createToken` `container.subjectAccessReviews.create` `iam.serviceAccounts.{setIamPolicy,signBlob,signJwt,undelete}` `pubsub.subscriptions.{getIamPolicy,setIamPolicy}` `pubsub.topics.{getIamPolicy,setIamPolicy}` `resourcemanager.projects.{create,delete,setIamPolicy}` `run.services.setIamPolicy` `storage.anywhereCaches.list` `storage.buckets.{get,getIamPolicy,setIamPolicy,update}` `storage.objects.{create,delete,get,list,update}`
- `roles/iam.serviceAccountAdmin` (12): `iam.serviceAccounts.{create,delete,disable,enable,get,getIamPolicy,list,setIamPolicy,undelete,update}` `resourcemanager.projects.{get,list}`
- `roles/iam.serviceAccountKeyAdmin` (8): `iam.serviceAccountKeys.{create,delete,get,list}` `iam.serviceAccounts.{get,list}` `resourcemanager.projects.{get,list}`
- `roles/owner` (470): all but `iam.serviceAccounts.{signBlob,signJwt}` `resourcemanager.projects.create` `storage.anywhereCaches.list` `storage.buckets.{get,getIamPolicy,setIamPolicy,update}` `storage.objects.{create,delete,get,list,update}`
- `roles/pubsub.admin` (20): `pubsub.subscriptions.{consume,create,delete,get,getIamPolicy,list,setIamPolicy,update}` `pubsub.topics.{attachSubscription,create,delete,get,getIamPolicy,list,publish,setIamPolicy,update}` `resourcemanager.projects.get` `serviceusage.services.{get,list}`
- `roles/pubsub.publisher` (1): `pubsub.topics.publish`
- `roles/run.admin` (18): `resourcemanager.projects.{get,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{delete,get,list}` `run.routes.{get,list}` `run.services.{create,delete,get,getIamPolicy,list,setIamPolicy,update}`
- `roles/run.viewer` (13): `resourcemanager.projects.{get,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{get,list}` `run.routes.{get,list}` `run.services.{get,getIamPolicy,list}`
- `roles/storage.admin` (15): `resourcemanager.projects.{get,list}` `storage.anywhereCaches.list` `storage.buckets.{create,delete,get,getIamPolicy,list,setIamPolicy,update}` `storage.objects.{create,delete,get,list,update}`
- `roles/storage.objectAdmin` (7): `resourcemanager.projects.{get,list}` `storage.objects.{create,delete,get,list,update}`
- `roles/storage.objectCreator` (3): `resourcemanager.projects.{get,list}` `storage.objects.create`
- `roles/storage.objectViewer` (4): `resourcemanager.projects.{get,list}` `storage.objects.{get,list}`
- `roles/viewer` (202): `cloudbuild.builds.get` `cloudfunctions.functions.{get,getIamPolicy,list}` `cloudfunctions.locations.list` `compute.addresses.{get,list}` `compute.disks.get` `compute.firewalls.{get,list}` `compute.globalOperations.list` `compute.images.{get,getFromFamily}` `compute.instanceGroupManagers.{get,list}` `compute.instances.{get,list}` `compute.machineTypes.{get,list}` `compute.networks.{get,list}` `compute.projects.get` `compute.regionOperations.list` `compute.regions.{get,list}` `compute.routers.{get,list}` `compute.routes.{get,list}` `compute.subnetworks.{get,list}` `compute.zoneOperations.{get,list}` `compute.zones.{get,list}` `container.apiServices.{get,getStatus,list}` `container.backendConfigs.{get,list}` `container.bindings.{get,list}` `container.certificateSigningRequests.{get,getStatus,list}` `container.clusterRoleBindings.{get,list}` `container.clusterRoles.{get,list}` `container.clusters.{get,list}` `container.componentStatuses.{get,list}` `container.configMaps.{get,list}` `container.controllerRevisions.{get,list}` `container.cronJobs.{get,getStatus,list}` `container.csiDrivers.{get,list}` `container.csiNodes.{get,list}` `container.customResourceDefinitions.{get,getStatus,list}` `container.daemonSets.{get,getStatus,list}` `container.deployments.{get,getStatus,list}` `container.endpointSlices.{get,list}` `container.endpoints.{get,list}` `container.events.{get,list}` `container.frontendConfigs.{get,list}` `container.horizontalPodAutoscalers.{get,getStatus,list}` `container.ingresses.{get,getStatus,list}` `container.jobs.{get,getStatus,list}` `container.leases.{get,list}` `container.limitRanges.{get,list}` `container.localSubjectAccessReviews.list` `container.managedCertificates.{get,list}` `container.mutatingWebhookConfigurations.{get,list}` `container.namespaces.{get,getStatus,list}` `container.networkPolicies.{get,list}` `container.nodes.{get,getStatus,list}` `container.operations.{get,list}` `container.persistentVolumeClaims.{get,getStatus,list}` `container.persistentVolumes.{get,getStatus,list}` `container.podDisruptionBudgets.{get,getStatus,list}` `container.podSecurityPolicies.{get,list}` `container.podTemplates.{get,list}` `container.pods.{get,getLogs,getStatus,list}` `container.priorityClasses.{get,list}` `container.replicaSets.{get,getScale,getStatus,list}` `container.replicationControllers.{get,getScale,getStatus,list}` `container.resourceQuotas.{get,getStatus,list}` `container.roleBindings.{get,list}` `container.roles.{get,list}` `container.runtimeClasses.{get,list}` `container.selfSubjectAccessReviews.{create,list}` `container.selfSubjectRulesReviews.create` `container.serviceAccounts.{get,list}` `container.services.{get,getStatus,list}` `container.statefulSets.{get,getScale,getStatus,list}` `container.storageClasses.{get,list}` `container.subjectAccessReviews.list` `container.thirdPartyObjects.{get,list}` `container.tokenReviews.create` `container.validatingWebhookConfigurations.{get,list}` `container.volumeAttachments.{get,getStatus,list}` `container.volumeSnapshotClasses.{get,list}` `container.volumeSnapshotContents.{get,getStatus,list}` `container.volumeSnapshots.{get,getStatus,list}` `iam.serviceAccountKeys.{get,list}` `iam.serviceAccounts.{get,getIamPolicy,list}` `pubsub.subscriptions.{get,list}` `pubsub.topics.{get,list}` `resourcemanager.projects.{get,getIamPolicy,list}` `run.configurations.{get,list}` `run.locations.list` `run.operations.get` `run.revisions.{get,list}` `run.routes.{get,list}` `run.services.{get,getIamPolicy,list}` `serviceusage.services.{get,list}` `storage.buckets.list`

Declared divergence (In Google Cloud a new bucket carries bindings for projectOwner, projectEditor and projectViewer, and these come from there, not from the basic roles. Nimbus has no such bindings, so its basic roles hold them.)

- `storage.anywhereCaches.list`: Nimbus also gives it to roles/editor, roles/owner, roles/viewer
- `storage.buckets.get`: Nimbus also gives it to roles/editor, roles/owner, roles/viewer
- `storage.buckets.getIamPolicy`: Nimbus also gives it to roles/editor, roles/owner, roles/viewer
- `storage.buckets.setIamPolicy`: Nimbus also gives it to roles/owner
- `storage.buckets.update`: Nimbus also gives it to roles/editor, roles/owner
- `storage.objects.create`: Nimbus also gives it to roles/editor, roles/owner
- `storage.objects.get`: Nimbus also gives it to roles/editor, roles/owner, roles/viewer
- `storage.objects.list`: Nimbus also gives it to roles/editor, roles/owner, roles/viewer
- `storage.objects.update`: Nimbus also gives it to roles/editor, roles/owner
