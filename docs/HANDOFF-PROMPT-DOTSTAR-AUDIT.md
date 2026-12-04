# Handoff: the GCP role catalogue is held to Google's lists; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The GCP role catalogue (`gcpRoles`, `internal/gcp/authz.go`, 21 roles)
writes each role as the wildcard patterns it amounts to, and a wildcard
grants more than the role. Only `setIamPolicy` was audited
(`TestNoBundledRoleGrantsIAMByAccident`). This item extended the audit to
the permissions where an over-broad wildcard does real harm.

**Source.** Google's role pages, read verbatim on 2026-12-04 at
`https://docs.cloud.google.com/iam/docs/roles-permissions/{iam, compute,
container, storage, pubsub, run, cloudfunctions, resourcemanager}`
(cloud.google.com 301-redirects there). Predefined roles were read from
their full permission lists. The basic roles were read from each
permission's "included in roles" entry, where they appear as Owner (Legacy),
Editor (Legacy) and Viewer (Legacy). Only verbatim page text was used, never
the fetch tool's model-written summary. Read at development time and
committed as test data; Nimbus fetches nothing at runtime.

**The audit.** `TestEveryBundledRoleMatchesGooglesListOnTheAuditedPermissions`
(`internal/gcp/authz_roles_test.go`) holds every bundled role to Google's
list on 27 probes:

- `iam.serviceAccounts.{actAs, getAccessToken, getOpenIdToken, signJwt,
  signBlob, implicitDelegation, delete}`, `iam.serviceAccountKeys.create`
- `iam.roles.{create, update}`, `resourcemanager.projects.delete`
- `compute.{instances, networks, subnetworks, firewalls, routes,
  routers}.delete`, `compute.instances.setMetadata`,
  `compute.projects.setCommonInstanceMetadata`
- `container.clusters.{delete, getCredentials}`
- `storage.{buckets, objects}.delete`, `pubsub.{topics,
  subscriptions}.delete`, `run.services.delete`,
  `cloudfunctions.functions.delete`

`googleGrants` declares, per role, which probes Google's role holds; every
other probe must be refused, so the test is two-sided. A role with no
declaration fails, and so does a declaration for a role not in the
catalogue. Questions go through `roleGrants` (`compileBinding` then
`Applies`), the path a request takes. Full per-probe declarations replace
the `roleReaches` scoping the setIamPolicy audit uses: a probe outside a
role's service is simply one Google's list does not have.

**Six over-grants found, each approved by Bryan and fixed** (one exclusion
per role, source URL and date beside it, a test, a teeth-check):

1. `roles/iam.serviceAccountAdmin` held `actAs`, `getAccessToken`,
   `getOpenIdToken`, `signJwt`, `signBlob`, `implicitDelegation`.
2. `roles/compute.networkAdmin` could create, update and delete firewalls;
   Google's firewall permissions for it are read-only.
3. `roles/owner` and `roles/editor` could mint tokens for and sign as any
   service account (the five above, not `actAs`, which both hold). Shared
   as `basicRoleExclusions`.
4. `roles/editor` could delete the project (Owner only).
5. `roles/owner` and `roles/editor` could delete objects;
   `storage.objects.delete` lists no basic role.
6. `roles/editor` could create and update custom roles. Google lists them
   for Admin, Owner (Legacy), IAM Admin, Role Administrator and
   Organization Role Administrator; Editor is not listed (iam page, at
   offset 319416).

Two of these were live through ordinary requests (firewall writes, object
deletes). The other four were latent: Nimbus serves none of the
impersonation verbs, derives no `actAs`, and has no custom-role or
project-delete endpoint. But `nimbus can` and `/api/authz` said yes to all
of them.

With the six fixed, the audit passed on the first run: no further mismatch
on any of the 27 probes across all 21 roles.

## Commits

- `47d2a1d` Tests: serviceAccountAdmin must not act as an account
- `269a0db` fix 1
- `afd2488` Tests: four bundled roles grant more than Google's lists
- `d289764` fixes 2 to 5
- `5660726` Tests: Editor must not create or update custom roles
- `17a5f3c` fix 6
- `4fd7fff` Tests: the 27-permission audit
- `cc8d656` Docs: ROADMAP (the Intake entry is now a Shipped entry; head
  counts 45 Shipped and 10 Intake; the Known-limits line on curations
  says what is now checked), CHANGELOG Unreleased, CLAUDE.md (the measured
  basic-role facts)
- this handoff doc

CI: run 47365996151 on `269a0db`, 30 of 30 jobs success. Run 47367208834 on `d289764` and run 47394090983 on `cc8d656` (which includes `5660726`, `17a5f3c` and `4fd7fff`), each 30 of 30 jobs success, macOS leg all 12 steps.

## Proof

- Teeth-checks, each failing the named test:
  - `TestServiceAccountAdminDoesNotActAsAnAccount`: the exclusion inert.
  - `TestBundledRolesDoNotExceedGooglesLists`: each of the firewall, token,
    project-delete, object-delete and custom-role exclusions made inert
    (renamed to a `zz.inert.` prefix), and `actAs` wrongly excluded.
  - `TestEveryBundledRoleMatchesGooglesListOnTheAuditedPermissions`: a role
    removed from `googleGrants` (fails as undeclared); the networkAdmin
    firewall exclusion inert; `compute.admin` given `actAs`; `storage.admin`
    losing `buckets.delete` (the under-grant side).
- Checks after the last code change: `gofmt -l .` empty, `go vet ./...` 0,
  `go test ./...` no failures, `go test -race ./internal/...` no failures or
  races, `node --test 'test/ui/*.test.js'` 122/122.
- Real client: `nimbus can --quiet` and `/api/authz` against a scratch
  server (`--clouds gcp --enforce-iam`, gcp port 4913, ui 4900, scratch
  `--home`), bindings set on the project with `:setIamPolicy`. Resource is
  the project self link `http://localhost:4913/v1/projects/nimbus-local`.
  - Compute Admin `compute.instances.setMetadata`: exit 0. Network Admin:
    exit 1.
  - Owner `iam.roles.create`: exit 0, `/api/authz` names
    `project IAM binding #4 (roles/owner)`. Editor: exit 1, "nothing grants
    iam.roles.create".
  - Editor `iam.serviceAccounts.actAs`: exit 0. Compute Admin: exit 1.
  - Earlier, for fix 1: Service Account Admin `signJwt` exit 1 after the
    fix and exit 0 with the pre-fix binary; `delete` exit 0.

## What stays unchecked (also in ROADMAP)

- Every permission outside the 27. A role granting one `get` or `list` too
  many is still possible and not detected.
- The basic roles stay approximations; Google's are enormous explicit
  lists.
- Google revises roles. Nothing detects drift; the date beside each
  declaration is the only record of when it was true.

No Nimbus bug was found outside the role catalogue.

## Out of scope (not built)

- Azure built-in roles and AWS managed policies (exact transcriptions, not
  wildcards).
- Adding roles, or changing what `nimbus can` answers beyond the fixes.
- Every earlier report-only finding:
  - container metadata not saved to disk;
  - ARM public access not reaching the data plane;
  - the az `--as-user` crash;
  - Key Vault keys saying `"managed": false`;
  - the SDK harness CHALLENGE check after a restart;
  - a running deployment reporting `Creating`, and one stuck after a
    mid-run restart;
  - container apps' name-keyed `eventStreamEndpoint`;
  - `az resource show` without `--api-version`;
  - the bare `FreePort` in functions, k3s and ACR;
  - DynamoDB `Select=ALL_PROJECTED_ATTRIBUTES` with no index, and an index
    query's `LastEvaluatedKey` shape.

## What remains

The next Intake items named by Bryan:

- **instance-credential minting**
- **EKS / Lambda in-cluster authorization**
- **real sshd in an instance**

Build one per session, only after Bryan approves a written, measured plan.

Do not redo finished items: blob snapshots/Copy Blob, EKS access entries,
user-delegation SAS, rotation policies, the SDK harness, the global vault
name, module-call plan refs, deployment waiting, the container app FQDN,
the container app port clash, DynamoDB index projections, and this audit.

Rules that held:

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime. Reading vendor documentation at development time
  is allowed when Bryan approves it; use only verbatim text and record the
  URL and date.
- Scratch servers:
  - use `--home <scratch>` after copying `nimbus-ca.pem` and
    `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`;
  - use non-default ports;
  - start them from an absolute binary path and stop them by PID;
  - pass `--clouds aws` (or `gcp`) explicitly: the default is `azure` only.
- `nimbus can` takes `--ui http://localhost:<ui-port>` and a resource the
  store holds (for GCP, a self link); `--quiet` gives the real exit code.
- Never stash, reset or switch branches.
- Quote zsh arguments containing `[`, `?` or `*`.
- macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
