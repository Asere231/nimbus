# Handoff — GCP roles: the viewer in-cluster over-grant, and the re-audit

Written 2026-12-10 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

Two halves of one GCP role job, the second group of the "reported and
not fixed" findings: fix the remaining in-cluster over-grants in the
basic roles, and re-audit what the Dec 5 `.*` audit left unchecked.

| Half | Commit |
|---|---|
| The basic `roles/viewer` must not read a cluster's secrets | `ada11c2` |
| The audit becomes a checked table, with its gaps named | `d5fb340` |
| Docs | `dd3401d` |

Both are **done, committed, pushed, and proven on a real k3s cluster**.
Nothing from this job remains.

## State at the end

- Head `dd3401d` on `main`, pushed to `origin`. Tree clean.
- `gofmt -l .` clean, `go vet ./...` clean, `go test ./...` passes,
  `node --test 'test/ui/*.test.js'` 122 pass / 0 fail, `go test -race`
  clean on the touched packages.
- CI read on the pushed SHA — see **CI** below.

## The headline: the brief named two over-grants and only one was real

`docs/ROADMAP.md` said the GKE in-cluster work left out *"the basic
`roles/viewer`/`roles/editor`, which are approximations and grant far
more in-cluster than Google's (viewer reads secrets)"*. Half of that
sentence was true.

**The mechanism is real.** In-cluster, GKE's webhook turns a Kubernetes
request into `container.<resource>.<action>` and asks IAM
(`gke_access_map.go`). So `roles/viewer`'s unexcluded `*.get`/`*.list`
was not a spare `get` — it was read access to every Secret in every
cluster in the project. `roles/container.viewer` has carried
`Excluded: ["container.secrets.*"]` since 2026-12-05 for exactly this
reason; the **basic** viewer did not.

**The measurement split the two roles apart.** From the per-permission
section of `docs.cloud.google.com/iam/docs/roles-permissions/container`:

| Permission | Basic roles Google lists |
|---|---|
| `container.secrets.get`/`.list`/`.create`/`.update`/`.delete` | Owner (Legacy), Editor (Legacy) — **no Viewer** |
| `container.pods.get`/`.list`/`.getLogs` | Owner, Editor, **Viewer** |
| `container.pods.exec`/`.create`/`.delete`/`.portForward`/`.proxy`/`.update` | Owner, Editor — no Viewer |
| `container.clusters.list`, `container.configMaps.get`, `container.serviceAccounts.get`/`.list`, `container.limitRanges.get`/`.list`, `container.componentStatuses.get`, `container.managedCertificates.get`/`.list` | Viewer present |

So **viewer was narrowed and editor was left alone.** Editor (Legacy)
genuinely holds all five secrets permissions, so excluding them there
would have been an under-grant invented to fix a claim the measurement
contradicts — which is the brief's own rule: *"If the measurement shows
an over-grant is NOT as described … report that instead of changing
permissions."*

## The trap that made this easy to get wrong

Google's permissions pages have **two different sections**, and only one
of them is about the basic roles.

- The **per-ROLE blocks**, earlier on the page, list roles by display
  name: a bare "Editor" there is the *predefined* **Kubernetes Engine
  Editor** (`roles/container.editor`) and a bare "Viewer" is
  `roles/container.viewer`.
- The **per-permission section**, much further down, lists each
  permission with the roles that include it, and the basic roles appear
  there and **only** there, as `Owner (Legacy)`, `Editor (Legacy)` and
  `Viewer (Legacy)` with `roles/owner`, `roles/editor`, `roles/viewer`.

A first pass read "Editor" beside `container.pods.exec` in a per-role
block. That said nothing whatever about the basic role, and acting on it
would have produced a confident wrong answer. The first pass also
reported that the Legacy strings "do not appear on this page" — true of
the 5% it had read, and false of the page.

## What was built

**Half 1.** `Excluded: ["container.secrets.*"]` on `roles/viewer` in
`internal/gcp/authz.go`, mirroring `roles/container.viewer`, with the
measurement and URL in the comment and an explicit note that only viewer
is narrowed and why.

**Half 2.** The audit's record is now a **checked table**
(`internal/gcp/authz_container_test.go`): each row carries the role, the
permission, **Google's** verdict, **Nimbus's**, and the source with its
read date. Three guards hold it together:

1. the catalogue must match the Nimbus column, two-sided — a role
   granting what Google does not list fails, and a role failing to grant
   what Google does list fails too;
2. every divergence between the two columns must carry its reason, and a
   row with a reason must actually diverge;
3. the set of divergences must be exactly the declared one.

So a new divergence cannot appear quietly and an old one cannot be
resolved without a deliberate edit.

## Proven with the real client

A real two-node k3s cluster (`gcp-gke` example, kubectl 1.34), server
started `--clouds gcp --enforce-iam`. For GCP the access token **is** the
member string, so no gcloud was needed.

```
# a caller holding ONLY the basic roles/viewer
kubectl get configmaps -n default   → NAME kube-root-ca.crt   (allowed)
kubectl get secrets -n default      → Error from server (Forbidden): secrets is
  forbidden: User "basicviewer@..." cannot list resource "secrets" ...:
  serviceAccount:basicviewer@... holds no IAM permission
  container.secrets.list for list secrets in default

# CONTROL, same cluster, same instant: the basic roles/editor
kubectl get secrets -n default      → No resources found in default namespace.
                                      (allowed — not Forbidden)
```

The control is what makes it a role-specific exclusion rather than the
webhook refusing secrets to everyone, and it is the live half of the
decision to leave editor alone.

## The drift gap CANNOT be closed in this repo

Stated plainly because it is the audit's oldest open item and it is not
a matter of effort. The catalogues are transcriptions, and **a test may
not reach the network**, so nothing here can notice Google revising a
role. There is no in-repo drift check to build.

What replaces it is a human one with teeth: the table is the single
source of truth, a future reader re-reads the URL and updates the rows,
and the guards say whether the catalogue still agrees. "The date beside
each declaration" is the whole of the drift story, and now it is data
rather than prose.

## Coverage, as bytes and offsets rather than a claim

That one page is **1,521,684 characters**. About **315k** was read
verbatim, at offsets `0-120k`, `300k-340k`, `700k-740k`, `900k-1,040k`,
`1,100k-1,140k` and `1,185k-1,240k`.

Unaudited and recorded as such: `container.pods.attach`, `.evict`,
`.getStatus` and `.initialize`; the rest of that page; and **every other
service's permissions page**, which was deliberately not re-read —
sampling six pages and calling it an audit would be the wide-but-fake
audit the first pass was careful not to claim.

## One divergence declared and NOT fixed — a finding for a future job

**Google lists Viewer (Legacy) for `container.pods.getLogs`, and Nimbus
does not grant it.** Viewer's patterns are `*.get` and `*.list`, which
match neither `.getLogs`. So a basic viewer cannot read pod logs where
Google says it can.

This is an **under-grant** — the opposite of everything else in this
catalogue, where every previous finding was an over-grant. It is outside
this job's two halves, so the standing rule applied: report, do not fix.
It is the one row in the table with a `diverges` reason, so it is visible
in test output and cannot be resolved by accident.

Whoever takes it should note that the fix is not simply adding
`*.getLogs`: viewer's pattern set is a deliberate approximation of an
enormous explicit list, and `getLogs` is one of several verbs
(`getStatus`, `getScale`) that `*.get` does not match. The question is
whether to enumerate them or to widen the pattern, and the second risks
matching verbs Google does not grant.

## Notes for whoever is next

- **`terraform destroy` is blocked by this session's permission rules.**
  Tearing a cluster down by stopping Nimbus works instead and is the
  normal lifecycle: without `--persist`, `Shutdown` removes the
  containers it started. Verified — no `nimbus-gke` container survived.
- **`timeout` does not exist on macOS.** It is coreutils' `gtimeout`,
  often not installed. A `timeout 560 terraform apply` fails with
  `command not found` and the apply never runs.
- **Quote globs in zsh.** `rm -f terraform.tfstate*` with no match fails
  the whole command with `no matches found` rather than doing nothing.
- A **fixed-string** grep (`grep -qF`) is the right tool for verifying an
  injection is in effect. A pattern containing `[` makes grep *error*,
  and an `if grep -q …` reads that non-zero exit as "absent" — a false
  confirmation that an injection landed when it did not.
- For GCP the **access token is the member string**, so a live
  authorization test needs no gcloud: bind
  `serviceAccount:x@nimbus-local.iam.gserviceaccount.com` and pass that
  exact string to `kubectl --token`.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list` shows
several and the `headSha` is what identifies the right one.

> **Run `48550143514` on `dd3401d`: completed / success, 30 of 30 jobs,
> no non-success job at all** — not even the two documented flakes
> below.

Two known non-failures to recognise before blaming a change:
`test (macos-latest)` is sometimes `cancelled` with **`steps=0`**,
meaning the hosted runner was never allocated and no step ran (check the
step count first); and `terraform azure-functions` has a timer race where
the step's grep can run before the host flushes its log — a rerun is the
first fix, not a code change. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed**, so a new
failure in either is a finding, not a flake.

## This same instruction, for the next handoff

Write a handoff to `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push it,
and print it in full. Self-contained, assuming zero context: what was
done, what remains, and this same instruction. No secrets. Do not invent
progress you did not verify.
