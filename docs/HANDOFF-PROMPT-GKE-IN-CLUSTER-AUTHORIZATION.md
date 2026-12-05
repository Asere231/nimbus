# Handoff: GKE in-cluster access follows Google IAM; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The Intake item "GKE in-cluster authorization", as Bryan approved it
(option A: no new client code).

### Measured before

Binary at `788c90c`, a scratch server with `--clouds gcp --enforce-iam` on
port 5703, the `examples/terraform/gcp-gke` example (google provider
6.50.0) pointed at it. Service accounts `kadmin`, `kviewer`, `kns` and
`knone`, keys issued through Nimbus's IAM API, tokens from
`gcloud auth activate-service-account` + `gcloud auth print-access-token`.

- Every token -- the four gcloud-minted ones, member strings,
  `nimbus-gke-token`, a made-up string -- reviewed as
  `nimbus ["system:masters","system:authenticated"]`.
- The `container.viewer` token and a made-up token could exec, read
  secrets and create configmaps.
- Cause: one shared token webhook (`/_nimbus/gke/token-review`) that said
  yes to everything, and no authorization webhook at all.

### Built, as Bryan approved

1. **Per-cluster webhooks**, the EKS shape:
   `/_nimbus/gke/{location}/{cluster}/token-review` and `/authorize`. The
   two kubeconfigs go in one directory (`<data dir or $TMPDIR/nimbus-gcp>/
   gke-webhooks`), mounted at `/etc/rancher/k3s/nimbus-gke-webhooks`,
   written synchronously by the create handler and removed synchronously
   by the delete handler. Each cluster's k3s runs with its own
   `--authentication-token-webhook-config-file`,
   `--authorization-mode=Node,RBAC,Webhook`, its own authorize config and
   one-second caches (`gke_access.go`, wired in `gke.go` and `server.go`).
2. **Token review** (only with `--enforce-iam`): a `ya29.` token Nimbus
   minted is its service account; a member string is that member; the
   username is the member's email, the uid the full member, the group
   `system:authenticated`. No `container.clusters.get` means not
   authenticated (401); a `ya29.` token Nimbus did not issue is refused.
   Any other token (`nimbus-gke-token`) stays `system:masters`.
   `principalForToken` in `principal.go` is shared with every GCP API call.
3. **Authorize**: each SubjectAccessReview maps to `container.*`
   permissions by Google's table (`gke_access_map.go`) and is evaluated by
   the same `rulesFor` + `authz.Evaluate` every GCP call uses. Where the
   table is silent Nimbus decides, documented in the file: `watch` is
   `list`, `impersonate` is `container.clusters.impersonate`, `escalate` is
   `container.{roles,clusterRoles}.escalate`, an unlisted subresource is
   refused, and IAM never grants a non-resource URL. Status and scale
   reads accept `getStatus`/`getScale` OR `get`. Unknown resources are
   `container.thirdPartyObjects.*`. It answers "not allowed", never
   "denied". A refusal of a non-IAM caller (the cluster's own components)
   is answered but not published to the activity feed.
4. **Catalogue**: `container.viewer` no longer reads secrets;
   `container.developer` and `container.clusterViewer` transcribed from
   Google's `how-to/iam` lists (read 2026-12-04, verbatim rows);
   `container.admin` stays `container.*`.
5. **Without `--enforce-iam` nothing changes.** Clusters created before
   this keep the shared webhook (still written and mounted for adopted
   containers) until recreated.

## Commits

- `060c17e` Tests: GKE in-cluster access follows each member's IAM role
  (with stubs so they compile and fail for the right reason)
- `965ba2f` GKE in-cluster access follows each member's IAM role
- `943c782` Docs: ROADMAP (a Shipped entry; Known limits and the Intake
  entry now AKS only; head counts 52 Shipped, 21 Known limits, 12
  Intake), CHANGELOG Unreleased, CLAUDE.md (four facts), docs/GCLOUD.md
  (signing in as a service account)
- this handoff doc

CI: run 47484363561 on `943c782` (which includes both code commits). The
first attempt had 29 of 30 jobs green; `terraform azure-functions` failed
at "the host did not record the timer invocation" while the log it printed
contained `Executed 'Functions.ticker' (Succeeded`. That is a race in the
CI step (it checks for the Executed line the instant it sees the handler's
own line), in a job this change does not touch. The rerun of that job
(attempt 2) passed, so the run is 30 of 30 success. `test (macos-latest)`
ran all 13 steps; `terraform gcp-gke + run/pubsub` passed.

## Proof

### Tests (`internal/gcp/gke_access_test.go`)

`TestAGKEClusterHasItsOwnWebhookFilesTheMomentItIsCreated`,
`TestAGKEClusterIsStartedWithItsOwnWebhooks` (reads what Docker was asked
to run), `TestDeletingAGKEClusterRemovesItsWebhookFiles`,
`TestWithoutEnforcementEveryGKETokenIsStillClusterAdmin`,
`TestAMintedTokenIsItsServiceAccountInTheCluster`,
`TestAMemberStringTokenIsThatMemberInTheCluster`,
`TestAMemberWithoutClustersGetIsNotAuthenticated`,
`TestAnUnknownMintedTokenIsNotAuthenticatedInTheCluster`,
`TestTheNimbusKubeconfigTokenIsStillClusterAdmin`,
`TestInClusterAccessFollowsTheMembersIAMRole` (admin / viewer / developer /
clusterViewer matrix), `TestTheWebhookAnswersAlikeInEveryNamespace`,
`TestIAMNeverGrantsANonResourceURL`,
`TestACallerThatIsNotAMemberIsGrantedNothing`,
`TestWithoutEnforcementTheAuthorizeWebhookGrantsNothingItself`,
`TestAKubernetesRequestMapsToGooglesPermission`,
`TestTheContainerRolesMatchGooglesInClusterLists`,
`TestOnlyAMembersRefusalReachesTheActivityFeed`. The role audit tables in
`authz_roles_test.go` declare the two new roles. EKS untouched; its tests
pass unchanged.

### Teeth-checks

Each injection failed a named test:

- authorize allows everything: `TestInClusterAccessFollowsTheMembersIAMRole`,
  `TestIAMNeverGrantsANonResourceURL`, `TestACallerThatIsNotAMemberIsGrantedNothing`
- the namespace let into the decision (allow in `team-a`):
  `TestTheWebhookAnswersAlikeInEveryNamespace`,
  `TestInClusterAccessFollowsTheMembersIAMRole`
- a caller with no container role let through (clusters.get check
  skipped): `TestAMemberWithoutClustersGetIsNotAuthenticated`
- an unknown `ya29.` treated as masters: `TestAnUnknownMintedTokenIsNotAuthenticatedInTheCluster`
- viewer's secrets exclusion removed: `TestInClusterAccessFollowsTheMembersIAMRole`,
  `TestTheContainerRolesMatchGooglesInClusterLists`
- token review ignoring the flag: `TestWithoutEnforcementEveryGKETokenIsStillClusterAdmin`
- per-cluster args not set: `TestAGKEClusterIsStartedWithItsOwnWebhooks`
- files written in the background instead of at create:
  `TestAGKEClusterHasItsOwnWebhookFilesTheMomentItIsCreated`
- files not removed at delete: `TestDeletingAGKEClusterRemovesItsWebhookFiles`
- non-member refusals published: `TestOnlyAMembersRefusalReachesTheActivityFeed`

On "ignore the namespace": the webhook is namespace-blind by design (IAM
cannot be namespace-scoped), so the injection that can exist in Nimbus's
code is the opposite one, a namespace getting INTO the decision; it is
pinned. Namespace scoping is RBAC's, in k3s, and was proven live below.

### Checks

`gofmt -l .` empty, `go vet ./...` 0, `go test ./...` no failures,
`go test -race ./internal/...` no failures, `node --test
'test/ui/*.test.js'` 122/122.

### Real clients

Binary with the change, a fresh scratch home, `--clouds gcp --enforce-iam`,
the `gcp-gke` example (two nodes, k3s v1.34.12), gcloud-minted tokens,
kubectl. Bindings: admin, viewer, developer, clusterViewer (plus an `edit`
RoleBinding in `team-a` for its email), and `knone` holding only
`storage.objectViewer`.

- kadmin: `whoami` = its email, `[system:authenticated]`; read pods and
  secrets, created configmaps, read logs, `exec` printed `CoreDNS-1.14.7`,
  created a role.
- kviewer: read pods; refused secrets, configmap create, logs, exec and
  role create, e.g. `... cannot list resource "secrets" ...:
  serviceAccount:kviewer@... holds no IAM permission container.secrets.list
  for list secrets in default`.
- kdev: read secrets, created configmaps, logs, exec; refused role create.
- kns: refused pods in `kube-system` and configmaps in `default`; listed
  pods and created a configmap in `team-a` (RBAC).
- knone and `ya29.made-up-token`: `You must be logged in to the server
  (Unauthorized)` for everything.
- `nimbus-gke-token`: `nimbus [system:masters, system:authenticated]`.
- Revocation: with kviewer's binding removed, a request two seconds later
  was Forbidden and one about five seconds later `Unauthorized`.
- Control without `--enforce-iam`: a member-string token, a made-up
  `ya29.` and `nimbus-gke-token` all reviewed as `system:masters`.
- Both destroys left no `nimbus-gke` container.

## Real bugs found outside this item

None in Nimbus. One CI flake, recorded and not fixed: the azure-functions
job's timer step can see `NIMBUS-TIMER-FIRED` before the host writes
`Executed 'Functions.ticker' (Succeeded` and then fail (run 47484363561,
attempt 1). Waiting for the Executed line rather than the handler's line
would close it. One measurement note: a copy of the example's `.terraform`
directory into a new scratch directory made the google provider fail with
`net/http: invalid header field value for "Authorization"` before any
request reached Nimbus; applying from the example's own directory with
`-state=` worked. Not investigated.

## Out of scope (not built)

- AKS in-cluster authorization.
- The basic roles in-cluster: `roles/viewer` (`*.get`/`*.list`) also reads
  secrets inside a cluster, and `roles/editor` grants far more than
  Google's; recorded in ROADMAP, unchanged.
- Google Groups as RBAC subjects, IAM deny policies, Autopilot, workload
  identity, private clusters, autoscaling, the real
  `gke-gcloud-auth-plugin`.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **AKS in-cluster authorization.** AKS hands out k3s's own admin
  kubeconfig; the design is Entra ID with Azure RBAC for Kubernetes.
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
the Azure function-apps shutdown, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`. GCP service-account keys were issued by the scratch
  Nimbus and died with it.
- No network at runtime. The k3s image was already local.
- Scratch servers use an ABSOLUTE `--home <scratch>` after copying
  `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
  `<scratch>/certs`, use non-default ports, are started from an absolute
  binary path and stopped by PID, and pass `--clouds` explicitly. Give
  each Terraform run its own `-state=` file.
- For a gcloud token offline: create the service account and a key
  through Nimbus's IAM REST API as the default identity (`Bearer nimbus`),
  then, with a scratch `CLOUDSDK_CONFIG`, `gcloud auth
  activate-service-account --key-file` and `gcloud auth
  print-access-token`. The key's `token_uri` points at Nimbus.
- The tool shell is zsh: `K="kubectl --kubeconfig x"; $K ...` does not
  word-split. Run such scripts under `bash`.
- Wait on a background command with `run_in_background`, not a sleep
  loop; `gh run list --commit` needs the FULL sha.
- Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
