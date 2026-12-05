# Handoff: AKS in-cluster access follows Azure RBAC; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-05, on `main`)

The Intake item "AKS in-cluster authorization", as Bryan approved it with
the six recommended decisions: no kubelogin install (proof with az +
kubectl), the exec user credential gated on `enableAzureRBAC` AND
`--enforce-iam`, ARM-audience tokens refused, the five AKS role entries
fixed, `allowed: false` never `denied`, `disableLocalAccounts` left out.

### Measured before

Binary at `d5085af`, scratch server `--clouds azure --enforce-iam` on port
4801, one AKS cluster made by ARM PUT, four principals with tokens from
Nimbus's token endpoint (client_id = the principal's GUID).

- `listClusterUserCredential` and `listClusterAdminCredential` returned
  the SAME k3s admin certificate (`cmp` said identical). A principal with
  only the Cluster User Role was `system:admin` in `system:masters`: it
  read secrets, created configmaps, and `auth can-i '*' '*'` said yes.
- A Nimbus Entra token sent straight to the API server: `Unauthorized`.
- A role assignment at `{cluster}/namespaces/team-a` answered
  `404 ParentResourceNotFound`.
- The catalogue had no RBAC Reader, Writer or Admin (an assignment of
  Reader refused every other action of that principal: "Nimbus does not
  know the role definition 7f6c6a51-..."), and RBAC Cluster Admin had one
  ARM action and NO data actions.

Sources read: Microsoft's built-in roles JSON (MicrosoftDocs azure-docs,
`articles/role-based-access-control/built-in-roles/containers.md`, commit
`56b41e87`, 2026-11-26), the permissions reference (`permissions/
containers.md`), Azure's webhook source (`kubeguard/guard`,
`authz/providers/azure/rbac/checkaccessreqhelper.go`, commit `5de7e31`),
and learn.microsoft.com's Entra ID authorization, concepts-identity,
kubelogin and local-accounts pages.

### Built, as Bryan approved

1. **Catalogue** (`authorization.go`): RBAC Reader, Writer, Admin added;
   RBAC Cluster Admin, Cluster User Role and Cluster Admin Role corrected,
   all transcribed verbatim (descriptions too). `notDataActions` are now
   compiled (`authz.go`) and served; RBAC Admin is the first role with any.
2. **Namespace scope** (`arm.go` + `isClusterNamespaceScope`): a role
   assignment at `{cluster}/namespaces/{ns}` is accepted when the cluster
   exists; a missing cluster still 404s; the cluster's delete takes it.
3. **Per-cluster webhooks** (`aks_access.go`, wired in `aks.go`,
   `server.go`, `cmd/nimbus/main.go`), only with `--enforce-iam`, only for
   clusters created after this: `/_nimbus/aks/{stem}/token-review` and
   `/authorize`, `{stem}` = cluster name + a hash of the lower-cased id.
   The kubeconfigs go in `<data dir or $TMPDIR/nimbus-azure>/aks-webhooks`,
   mounted at `/etc/rancher/k3s/nimbus-aks-webhooks`, written synchronously
   in the create (BeforePut) and removed synchronously in AfterDelete. They
   reach `https://host.docker.internal:<azure-port>` with the Nimbus CA
   embedded (`Config.CAFile`, read lazily because certificates are issued
   after `azure.New`). k3s runs `Node,RBAC,Webhook` with 1 s caches.
4. **Token review**: a Nimbus Entra token whose `aud` is
   `6dae42f8-4368-4678-94ff-3960e28e3630` (with or without the trailing
   `/`) and whose `tid` is this tenant is its `oid` (username and uid),
   `system:authenticated`. ARM audience, other tenant, non-JWT, no oid:
   401. The default identity: `system:masters`. Not signature-verified,
   exactly as ARM enforcement is not.
5. **Authorize**: guard's mapping, `aksDataAction` /
   `aksNonResourceAction`, evaluated through `rulesFor(oid)` on the DATA
   plane at the cluster or `{cluster}/namespaces/{ns}`. `allowed: false`,
   never `denied` (Nimbus's choice; guard sends denied and Microsoft
   documents no order). `system:` users: no opinion, not published.
6. **Credentials**: with `aadProfile.enableAzureRBAC` and `--enforce-iam`,
   `listClusterUserCredential` is a kubelogin exec config with no
   certificate. **One deviation from the approved text**: it says
   `--login azurecli`, not `--login devicecode`. Device code would send
   whoever runs it to login.microsoftonline.com, which CLAUDE.md's "never
   call real cloud endpoints" forbids; azurecli is what Microsoft's
   documented `kubelogin convert-kubeconfig -l azurecli` produces. The
   admin credential keeps the certificate.

## Commits

- `6691b8d` Tests: AKS in-cluster access follows Azure RBAC (with stubs so
  they compile and fail for the right reason; `server.go` in this commit
  was not gofmt-clean, fixed in the next)
- `5eebc56` AKS in-cluster access follows each principal's Azure RBAC data
  actions
- `a88a390` Docs: ROADMAP (a Shipped entry; Intake loses AKS and gains
  three findings; heads 53 Shipped, 21 Known limits, 14 Intake),
  CHANGELOG Unreleased, docs/IAM.md, docs/CLIENTS.md, CLAUDE.md (three
  facts)
- this handoff doc

CI: run 47533814333 on 5eebc56f79754c882ba4127c9e8971d9b1d53ef7, attempt 1, all 30 jobs success (test (macos-latest) ran 13 steps; terraform *-enforced and terraform azure-aks both green). The docs commit a88a390 runs as 47534033092.

## Proof

### Tests (`internal/azure/aks_access_test.go`)

`TestTheAKSRolesMatchMicrosoftsDefinitions`,
`TestARoleAssignmentAtAClusterNamespaceIsAccepted`,
`TestAnAKSClusterHasItsOwnWebhookFilesTheMomentItIsCreated`,
`TestWithoutEnforcementAnAKSClusterGetsNoWebhooks`,
`TestAnAKSClusterIsStartedWithItsOwnWebhooks` (reads what Docker was asked
to run), `TestDeletingAnAKSClusterRemovesItsWebhookFiles`,
`TestAnAKSAudienceTokenIsItsPrincipalInTheCluster`,
`TestATokenThatIsNotForAKSIsNotAuthenticated`,
`TestTheDefaultIdentityIsClusterAdminInAKS`,
`TestInClusterAccessFollowsTheAzureRole` (RBAC Cluster Admin / Reader /
Writer at a namespace / Admin / Cluster Admin Role / nobody matrix),
`TestAnAKSRefusalNamesTheDataActionAndScope`,
`TestAKubernetesRequestMapsToGuardsDataAction`,
`TestOnlyAnAzurePrincipalsRefusalReachesTheActivityFeed`,
`TestAnAzureRBACClustersUserCredentialIsAKubeloginExecConfig`,
`TestWithoutBothConditionsTheUserCredentialIsUnchanged`. GKE and EKS
tests pass unchanged.

### Teeth-checks

Each injection failed a named test (the package was run whole):

- authorize allows everything: `TestInClusterAccessFollowsTheAzureRole`,
  `TestOnlyAnAzurePrincipalsRefusalReachesTheActivityFeed`
- the namespace ignored (scope always the cluster):
  `TestInClusterAccessFollowsTheAzureRole`,
  `TestAnAKSRefusalNamesTheDataActionAndScope`
- a caller with no role let through, two ways (token review answers
  masters for everyone; authorize treats every oid as the default
  identity): `TestInClusterAccessFollowsTheAzureRole` and others
- exec mapped to `pods/write`: `TestAKubernetesRequestMapsToGuardsDataAction`
- audience check skipped, tenant check skipped:
  `TestATokenThatIsNotForAKSIsNotAuthenticated`
- system users published: `TestOnlyAnAzurePrincipalsRefusalReachesTheActivityFeed`
- evaluated on the control-plane axis: `TestInClusterAccessFollowsTheAzureRole`
- exec kubeconfig without enforcement:
  `TestWithoutBothConditionsTheUserCredentialIsUnchanged`
- namespace scope accepted under any parent:
  `TestARoleAssignmentAtAClusterNamespaceIsAccepted` (the first form of
  this injection did not compile and was redone)
- files not removed on delete: `TestDeletingAnAKSClusterRemovesItsWebhookFiles`
- args not passed: `TestAnAKSClusterIsStartedWithItsOwnWebhooks`

### Checks

`gofmt -l .` empty, `go vet ./...` clean, `node --test 'test/ui/*.test.js'`
122/122, `go test -race ./internal/azure/ ./internal/gcp/ ./internal/aws/`
ok. `go test ./...` and `go test -race ./internal/...` each hit the
pre-existing `TestAnAppsFQDNSurvivesARestart` flake once (see below); the
reruns passed.

### Real clients

Binary with the change, scratch home (CA copied), `--clouds azure
--enforce-iam` on 4801/4805/4800, az 2.90.0 with its own
`AZURE_CONFIG_DIR` registered by `nimbus az register --home <scratch>
--azure-port 4801 --run`, kubectl 1.34, no kubelogin.

- `az aks create -g rg-aks -n aks1 --node-count 1 --enable-aad
  --enable-azure-rbac --no-ssh-key` succeeded (stored
  `aadProfile.enableAzureRBAC: true`); its webhook files appeared.
- Role assignments by `--assignee-object-id ... --assignee-principal-type
  ServicePrincipal`, including RBAC Writer at `$CID/namespaces/team-a`.
- Each principal: `az login --service-principal`, `az aks get-credentials`
  (a kubelogin exec config, no certificate), a token from `az account
  get-access-token --resource 6dae42f8-...`, `kubectl --kubeconfig ...
  --token ...`:
  - RBAC Cluster Admin: whoami = its oid; pods in both namespaces,
    secrets, configmaps, exec, logs, `create clusterrole` all exit 0.
  - RBAC Reader: pods and logs exit 0; secrets, configmaps, exec and
    clusterrole refused, e.g. `secrets is forbidden: ... aaaa...0002 holds
    no role assignment granting Microsoft.ContainerService/managedClusters/
    secrets/read at .../managedClusters/aks1/namespaces/team-a`.
  - RBAC Writer at team-a: team-a pods, secrets, configmap create and exec
    exit 0; `default` refused.
  - Cluster User Role only: everything refused.
  - An ARM-audience token and `nimbus-made-up`: `You must be logged in to
    the server (Unauthorized)`.
- A `view` RoleBinding for the no-role principal in `default` let it list
  pods there (exit 0) and not in `team-a`.
- Removing the Reader assignment: refused at t+1s.
- `az aks delete`: no container, no webhook files left.
- Control without `--enforce-iam`: the same `--enable-azure-rbac` cluster
  handed out the certificate (no kubelogin), `system:masters`, and no
  `authorization-webhook` argument; the delete left nothing.

## Real bugs found outside this item (recorded in ROADMAP Intake, not fixed)

- **`az login` as a limited service principal fails under
  `--enforce-iam`.** `GET /subscriptions` is evaluated at scope `/`:
  `az login --service-principal -u aaaaaaaa-...-0001 -p nimbus --tenant
  ... --allow-no-subscriptions` answered `(AuthorizationFailed) ... does
  not have authorization to perform action
  'Microsoft.Resources/subscriptions/read' over scope '/'`, even with
  Reader at the subscription. Real ARM lists the subscriptions a caller can
  see. The live proof granted Reader at `/` (no data actions) to get past
  it.
- **The `.default` audience keeps a trailing slash**: scope
  `6dae42f8-.../.default` gives `aud: "6dae42f8-.../"`; Entra v2 gives the
  bare GUID. The token review accepts both.
- **`TestAnAppsFQDNSurvivesARestart` is flaky**: `TempDir RemoveAll
  cleanup: ... directory not empty`, 12/30 with `-race` and 1/30 without,
  measured on `d5085af` (before this change) in a detached worktree.

## Out of scope (not built)

Entra groups; ABAC conditions and subresource attributes; guard's
custom-resource bucket; deny assignments; `disableLocalAccounts`; managed
namespaces and Fleet; the 5-minute propagation; token signature checks;
any change to how clusters are created. A cluster created before this
keeps the certificate until recreated.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`).
- **Clusters, functions and container apps cross-adopting after a
  `--persist` restart** (found by reading): each cloud still passes the
  shared store's `Exists` to its k3s, functions and `run` engines, whose
  role labels are shared across clouds. `core.Store.OwnedBy` is the shape.
- **A relative `--home` makes every instance fail to start** (measured):
  Docker refuses the CA bind mount.
- **The google provider's `setMetadata` 404** (measured): changing GCE
  `ssh-keys` in place fails.
- **The in-flight shutdown gap** for container apps, Cloud Run and Cloud
  Functions still starting at shutdown.
- **The three findings above** (`az login` under enforcement, the
  audience slash, the flaky FQDN test).
- **The grouped report-only bugs**, each its own item if Bryan schedules
  it:
  - DynamoDB: `Select=ALL_PROJECTED_ATTRIBUTES` with no index; an index
    query's `LastEvaluatedKey` shape.
  - Deployments: a running deployment reporting Creating; a deployment
    stuck after a mid-run restart.
  - Storage/blob: no blob operation honours conditional headers; ARM
    public access not reaching the data plane; container metadata not
    saved to disk.
  - Key Vault: keys saying `"managed": false`.
  - Run engine / container apps: the name-keyed `eventStreamEndpoint`; the
    bare `FreePort` in functions, k3s and ACR; `az resource show` without
    `--api-version`.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, real sshd, the instance shutdown leak, the cross-cloud reattach,
the Azure function-apps shutdown, GKE in-cluster authorization, and this
item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`. The test principals `aaaaaaaa-0000-0000-0000-00000000000N`
  exist only as role assignments in a scratch server that is gone.
- No network at runtime. The k3s and nginx images were already local.
  Microsoft's docs and guard's source were read from GitHub and
  learn.microsoft.com while planning, which is research, not runtime.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly.
- For az against a scratch server without touching the registered
  `nimbus` cloud: `export AZURE_CONFIG_DIR=<scratch>/azcfg`, `nimbus az
  register --home <scratch> --azure-port <port> --run`, and
  `REQUESTS_CA_BUNDLE=<scratch>/certs/nimbus-ca-bundle.pem`. Assign roles
  with `--assignee-object-id` and `--assignee-principal-type
  ServicePrincipal` so az does not ask Microsoft Graph.
- The tool shell is zsh: `K="kubectl --kubeconfig x"; $K ...` does not
  word-split. Run such scripts under `bash`. macOS `sed` has no `\b`; use
  `perl -pi -e`.
- Wait on a background command with `run_in_background`, not a sleep
  loop; `gh run list --commit` needs the FULL sha.
- Never stash, reset or switch branches (a detached `git worktree add` in
  the scratchpad, removed afterwards, is how the flake was measured on the
  previous commit). macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
