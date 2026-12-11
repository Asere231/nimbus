# Handoff — GCP getLogs under-grant

Written 2026-12-11, at the end of the job that fixed it. This document
assumes no context at all: everything needed to understand what was done,
what it proves, and what is still open is here.

## What the job was

The last item in the "do next" tier. The GCP roles job (2026-12-10,
`docs/HANDOFF-PROMPT-GCP-ROLES.md`) built a checked table in
`internal/gcp/authz_container_test.go` that records, per row, a basic role,
a `container.*` permission, Google's verdict, Nimbus's verdict, and the
source with its read date. Three guards hold it: the catalogue in
`internal/gcp/authz.go` must match the Nimbus column in both directions;
every row where the two columns differ must carry a reason, and a row with
a reason must actually differ; and the set of divergences must be exactly
the declared one. That job declared one divergence and did not fix it:
Google lists Viewer (Legacy) for `container.pods.getLogs`, while basic
`roles/viewer` in Nimbus is `{*.get, *.list, *.getIamPolicy,
*.testIamPermissions}` excluding `container.secrets.*`, and none of those
patterns matches `.getLogs`. So a basic viewer could not read pod logs
where Google says it can — the catalogue's first under-grant. This job
resolved it.

## Why it matters in this code path

GKE's in-cluster authorization webhook (`internal/gcp/gke_access.go`,
`gke_access_map.go`) turns a Kubernetes request into one or more
`container.<resource>.<action>` permissions and asks IAM. `kubectl logs`
is `get pods/log`, which maps to `container.pods.getLogs` alone. A status
or scale read maps to two permissions, either of which is enough:
`getStatus` or `get`, `getScale` or `get`.

## The measurement (before any edit)

- **Live reproduction**, 2026-12-11: a two-node k3s cluster from the
  `gcp-gke` example, applied in a scratch copy, with the server started
  `--clouds gcp --enforce-iam`. A busybox pod printed `NIMBUS-POD-LOG`.
  The project policy bound `roles/viewer` to
  `serviceAccount:basicviewer@nimbus-local.iam.gserviceaccount.com`
  (`POST /v1/projects/nimbus-local:setIamPolicy` with the unrestricted
  token `nimbus`). For GCP the access token is the member string, so that
  exact string was passed to `kubectl --token`. Result: `kubectl logs
  logger` → `Error from server (Forbidden): … serviceAccount:basicviewer@…
  holds no IAM permission container.pods.getLogs for get pods/log in
  default`; `kubectl get pods` worked; `kubectl get secrets` was refused
  naming `container.secrets.list`.
- **Editor and owner** are `*` minus `basicRoleExclusions` (service-account
  token minting, `storage.objects.delete`), plus for editor
  `*.setIamPolicy`, `resourcemanager.projects.delete`, `iam.roles.create`
  and `iam.roles.update`. None touches getLogs, so both already granted it.
  Only viewer was under-granted.
- **Google's rows, read in full.** The previous job read about 315k of the
  page's 1,521,684 characters through a fetch tool, which returns roughly
  40k verbatim characters per call and summarises the rest; a fetch
  attempt here hit the same wall. Instead the page was downloaded with
  `curl -sL -H 'Accept: text/markdown'
  https://docs.cloud.google.com/iam/docs/roles-permissions/container`
  (HTTP 200, `text/markdown`, 1,521,684 bytes) on 2026-12-11. The
  per-permission section, `## Google Kubernetes Engine permissions`,
  begins at offset 139,929; it is a markdown table with one line per
  permission, `| #### \`container.<resource>.<verb>\` | <roles> |`, and the
  basic roles appear in it as `(\`roles/owner\`)`, `(\`roles/editor\`)`,
  `(\`roles/viewer\`)` — the two-sections trap does not arise when only
  this section is read. A short script read every
  `container.<resource>.get<X>` row whose verb is not plain `get`: 31 rows.
  Viewer (Legacy) is listed on 29 of them — `container.pods.getLogs`
  (offset 991,130), all 25 `getStatus` rows, and `getScale` on
  replicaSets, replicationControllers and statefulSets — and NOT on
  `container.deployments.getScale` (offset 501,344) or
  `container.clusters.getCredentials` (offset 301,637). Editor (Legacy)
  and Owner (Legacy) are listed on all 31.
- **What each candidate fix grants.** `container.pods.getLogs` grants
  exactly pod logs. `*.getLogs` grants getLogs in every service, which no
  row read supports. `*.get*` or `container.*.get*` also grant
  `deployments.getScale` and `clusters.getCredentials`, which Google
  denies viewer — an over-grant against the rows just read.

## The decisions (approved by Bryan before any edit)

1. **Enumerate, do not widen**: add `container.pods.getLogs` to viewer's
   Permissions.
2. **Viewer only**: editor and owner already grant it.
3. **Empty the declared divergence set**: the row's Nimbus verdict flips
   to true, its reason comes out, and `wantDiverging` becomes empty.
4. **Two negative rows** — `roles/viewer container.deployments.getScale`
   and `roles/viewer container.clusters.getCredentials`, both
   Google false / Nimbus false — so a later widening fails the table
   before it ships.
5. **getStatus and getScale recorded as a note only.** Google grants
   viewer those 28 permissions, but in-cluster a status or scale read
   accepts plain `get`, which viewer's `*.get` already holds, so naming
   them changes nothing a viewer can do. The basic roles are
   approximations, not transcriptions. If some path ever presents those
   permissions directly, that is a measured follow-up.

## What was built

- **`authz_container_test.go`, first**: the getLogs row flipped to
  `true, true, ""` with a comment recording its history; the two negative
  rows added with the offsets and the reasoning; `wantDiverging` emptied;
  `containerRowsRead` extended with "every get<X> row 2026-12-11"; and the
  coverage comment extended with the full-page read and the
  getStatus/getScale note. Run before the catalogue change, the guard
  failed: `roles/viewer does NOT grant container.pods.getLogs, which Google
  lists for it`.
- **`authz.go`**: viewer's Permissions gain `"container.pods.getLogs"`,
  with a comment giving the measurement and why it is enumerated. The
  package then passed.
- **Teeth-checks**, `-count=1`, with each injection confirmed in the file
  by a fixed-string `grep -c` before running:
  - the permission removed → the guard fails naming
    `container.pods.getLogs`;
  - replaced by `container.*.get*` → the guard fails on both negative rows
    (`roles/viewer grants container.deployments.getScale and Google does
    not list it`, and the same for `container.clusters.getCredentials`).
  The file was restored after each and the package passed again.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passed.
- **Live proof**, a rebuilt binary on a fresh cluster with the same
  binding, 2026-12-11:
  - `kubectl --token "$M" logs logger` → `NIMBUS-POD-LOG`;
  - control: `kubectl --token "$M" get secrets` → Forbidden, `holds no IAM
    permission container.secrets.list`;
  - control: `kubectl --token "$M" exec logger -- true` → Forbidden, `holds
    no IAM permission container.pods.exec`.
  The cluster was destroyed and the scratch server stopped afterwards.

## Commits (all on `main`, pushed)

- `97b601a` GCP: basic roles/viewer reads pod logs, as Google lists
  (catalogue and table).
- `70f7bc4` Docs: the GCP getLogs under-grant is fixed.
  `go test ./internal/core/` passed before it. The ROADMAP change rewrites
  sentences inside the existing GCP roles Shipped bullet, so the head
  counts (87 Shipped / 33 Known limits / 1 Intake) are unchanged.
- This handoff.

## Docs changed

- `docs/ROADMAP.md`, the GCP roles entry: the "One divergence is declared
  and NOT fixed" sentence now records the fix on 2026-12-11, the full-page
  read, the enumeration, the negative rows, the live proof, and the
  getStatus/getScale note.
- `docs/CHANGELOG.md`, Unreleased: "A basic GCP viewer can read pod logs".
- `CLAUDE.md`: the "A wildcard role can UNDER-grant too" fact now records
  the fix, why it enumerates, and that Google's permissions pages should be
  fetched with curl (`Accept: text/markdown`), which returns the whole page,
  rather than with a fetch tool, which does not.

## CI

Run 48798426532 on `70f7bc4`, the pushed head of the fix and docs:
**success, 30 of 30 jobs green.** One green run is evidence, not proof.

## What is NOT done, and must not be started from this handoff

The rest of the container page beyond the `get<X>` rows and the rows the
earlier job read (for example `container.pods.attach`, `.evict`,
`.initialize`) stays unaudited, as does every other service's page; a
re-audit is a separate job. The other "reported and not fixed" groups (AKS
node pools, expired credentials, the small measurements and docs group);
every Intake item; `docs/SHORTCOMINGS.md`; anything in the "do not redo"
list of `docs/HANDOFF-PROMPT-ARM-IDS.md`; no Postgres engine, WAF, or Fraud
decision. If a later job finds a real Nimbus bug outside its scope, it
stops and reports it with the exact client call and response, and fixes
nothing without its own plan and Bryan's approval.

Reading CI means reading the run whose `headSha` is the pushed commit, then
`gh api repos/Asere231/nimbus/actions/runs/<id>/jobs` for what failed. The
known non-failures are in ROADMAP's `## Reading CI`: `test (macos-latest)`
cancelled with `steps=0` (no runner allocated), and the closed pipe chain,
after which a new red from a pipe is a new shape to measure.
`TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are fixed; a new failure in
either is a finding.
