# Handoff — GCE instance verbs derive permissions no role grants

Written 2026-12-10 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

A finding from the GCE verbs job (2026-12-10,
`docs/HANDOFF-PROMPT-GCE-VERBS.md`), reported there and not fixed
because it needed its own plan and approval. This is that job: the
malformed permission derivation, and the bundling decision it exposed.

| Commit | What |
|---|---|
| `87381d2` | A trailing instance verb is a verb, not a collection |
| `a8ccd0e` | Bundle Compute Instance Admin (v1); reads no longer count as reach |
| `98fd7a9` | Docs |

Both phases are **done, committed, pushed, and proven live under
`--enforce-iam`**.

## The bug, and the one wildcard that hid it

`shapeOf` in `internal/gcp/authz_perm.go` walks a Google path as scope
segments followed by **strictly alternating collection/name pairs**. That
is right for everything else and wrong for `instances/{name}/{verb}`: the
verb became a collection with no name, and the verb-for-method rule then
made it `create`.

```
POST .../instances/web/stop        -> compute.stop.create
POST .../instances/web/start       -> compute.start.create
POST .../instances/web/reset       -> compute.reset.create
POST .../instances/web/setMetadata -> compute.setMetadata.create
  (and setLabels, setTags, setMachineType the same way)
```

Measured live with `--enforce-iam`, a caller holding
`roles/compute.viewer`:

```
403 Permission 'compute.start.create' denied on resource (or it may not exist).
nothing grants compute.start.create on the project to serviceAccount ...
```

**Masked by exactly one wildcard.** `roles/compute.admin` is `compute.*`,
which matches the malformed name too, so the only bundled role anybody
would use for this passed and nothing ever failed. Any narrower role
could not stop, start, reset or change the metadata of an instance it
should control.

**The resource was wrong in the same breath**, and that half matters as
much: a verb reported `the project` rather than the instance, because the
verb was consuming the alternation slot the *name* belongs in. So a
binding scoped to one instance could never match one, and every refusal
named the wrong thing.

## Why it is a table and not a rule

`/instances/{i}/disks` has **exactly** the same shape as
`/instances/{i}/stop`, and `disks` genuinely is a collection. Nothing in
the path distinguishes them. Guessing which segments are plural is the
mistake `authz_perm.go` already records in its own header — a Cloud Run
service *named* `s` came out as `run.s.list`.

So `resourceVerbs` joins `compositeCollections` as a table, for that
file's own stated reason: there is no rule. A test (`TestANestedCollection
IsStillACollection`) pins the `disks` case, and an injection that made
the strip shape-based rather than table-based fails it by name.

## The names are sourced, not derived

Deliberately, because the malformed names are exactly what guessing
produces. Two independent sources, both read 2026-12-10:

- each verb's own REST reference page carries an **"IAM Permissions"**
  section naming what it requires — `compute.instances.stop` quoted from
  `/compute/docs/reference/rest/v1/instances/stop`, and
  `compute.instances.setLabels` from the setLabels page;
- all seven appear individually in the **Compute Admin** role block at
  `docs.cloud.google.com/iam/docs/roles-permissions/compute`.

The three table entries written during the job that *found* this were
recovered from `git stash` rather than retyped, verified against those
sources, and extended from three verbs to all seven.

## How far the bug reached, and what was left

Probed across GCP paths rather than assumed. **Fixed**: the seven
instance verbs. **Unaffected**: colon verbs (Pub/Sub `:publish`, GKE
`:setSize`, `:signJwt`), plain gets/lists/creates/deletes, aggregated
listings, and `serviceAccounts/{e}/keys`.

**Found and deliberately NOT fixed**, now a Known limit:

```
POST .../zones/{z}/operations/{op}/wait   -> compute.wait.create
GET  .../b/{bucket}/iam                   -> storage.iam.list
PUT  .../b/{bucket}/iam                   -> storage.iam.create
GET  .../b/{bucket}/iam/testPermissions   -> storage.iam.get  (resource "testPermissions")
```

Their correct names were not fetched, and widening the table without them
would be the guess that produced `compute.stop.create` in the first
place. Cloud Storage's are *presumably* the
`storage.buckets.getIamPolicy` / `setIamPolicy` / `testIamPermissions`
family — and that is a guess, which is the point. `resourceVerbs` is
general, so the follow-up is to fetch the names and add the entries, not
to rework anything.

## The bundling decision

`roles/compute.instanceAdmin.v1` was not bundled, so under
`--enforce-iam` it was refused with "Nimbus does not bundle the role" — a
second and separate problem found in the same measurement.

**Bundling it was not optional.** Of the compute roles already bundled,
only `compute.admin` could work an instance, because it is `compute.*`.
So there was no narrower role to demonstrate a corrected instance
permission with: the fix was **unprovable by construction** until the
role existed.

It is bundled as an **approximation derived from Google's verbatim
description**, which is the catalogue's established style (the basic roles
are recorded as approximations for the same reason). From
`docs.cloud.google.com/compute/docs/access/iam`, read 2026-12-10:

> "Full control of Compute Engine instances, instance groups, disks,
> snapshots, and images. Read access to all Compute Engine networking
> resources. If you grant a user this role only at an instance level,
> then that user cannot create new instances."

So the five families in full, and networking **read-only**. A write
pattern on networking would be an over-grant the description does not
support, and the guard pins it from both sides. Its real permission list
was still read, to confirm the seven verbs are each named individually
rather than covered by a wildcard.

**Finding that list took three fetches**, which is worth knowing before
giving up on one: the 4.7 MB roles-permissions page did not yield the
role's block in the ranges read, a second URL 404'd, and only the third
page held it. "The definition could not be fetched" is a claim worth
retrying.

**Considered and left out:** `roles/compute.instanceAdmin` (beta) is a
different role on the same page. How it differs from v1 could not be
verified, and a role the catalogue does not hold refuses and names
itself, which is the honest answer rather than a guess.

**Not modelled, and the comment says so:** the description's last
sentence. Nimbus evaluates a binding's scope but has no notion of
"granted at an instance level means no create", so a caller holding this
role on one instance may still create instances here.

## Two guard changes, one of them a real defect

**`roleReaches` no longer counts a READ as reach.** It asked whether a
role granted any of get/list/create/update/delete on a collection and
expected `setIamPolicy` there if it did. Instance Admin (v1) has read
access to networking and does not hand out access there — so the guard
**demanded `compute.subnetworks.setIamPolicy` from a role Google does not
give it to**. The test written to prevent over-grants was requiring one.
Reading a resource is not administering it; only a write verb is reach
now. No existing role's expectation changed, because every role that
previously reached a collection reached it with writes.

**`rolesThatGrantIAM` declares v1 as `true`, sourced.** Google's
permission list for it names `compute.instances.setIamPolicy`. That map
is usually read as a list of roles to keep *away* from `setIamPolicy`,
and it is equally the place to declare a role that legitimately hands out
access — a declared yes is what separates a sourced grant from a wildcard
being loose about the one permission that hands out every other one.

## Proven with the real client

`--enforce-iam`, two principals bound at the project. For GCP the access
token **is** the member string, so no gcloud auth plumbing is needed —
and note gcloud itself cannot demonstrate this, because under
`auth/disable_credentials` it sends no credential and resolves to the
unrestricted default caller.

```
# roles/compute.instanceAdmin.v1
stop        -> 200
start       -> 200
reset       -> 200
setLabels with a correct labelFingerprint -> 200, labels now {'env': 'dev'}
  (setMetadata/setLabels/setTags answer 412 without a fingerprint, which is
   the fingerprint check running — authorization had already passed)

# roles/compute.viewer, same instance, same instant
GET instance -> 200
stop         -> 403 Permission 'compute.instances.stop' denied ...
                nothing grants compute.instances.stop on web to serviceAccount ...
setLabels    -> 403 Permission 'compute.instances.setLabels' denied ...
```

Two things to read in that last line: the permission is the **corrected**
name, where before the fix it was `compute.start.create`; and it says
**`on web`**, where before it said `on the project`.

## Teeth-checks

Eight injections, each grep-verified in effect before the test ran.

Phase 1 — the strip never firing (the original bug, both the name and the
resource); an empty verb table; stripping the name along with the verb;
and making the strip shape-based, which breaks `/instances/web/disks` and
is the case that rules a shape fix out. A ninth attempt **did not
compile** — removing the condition also removed the `n` its body used —
and proved nothing until redone.

Phase 2 — networking given a write pattern; the instance family dropped;
the IAM declaration flipped to `false`; and `get`/`list` put back into
`roleReaches`, which reproduces the demand-for-an-over-grant exactly.

## Notes for whoever is next

- **`sed -n "$((L-60)),$((L+95))p"` fails on macOS** when the arithmetic
  yields a leading `-`: it reports `illegal option -- 6`, which reads as a
  sed bug and is a negative line number.
- The GCP role guards live in `internal/gcp/authz_roles_test.go` and are
  **two-sided** — a role granting what Google does not list fails, and a
  role failing to grant what Google does list fails too. Any new bundled
  role needs an entry in `rolesThatGrantIAM` *and* in `googleGrants`, or
  two separate guards fail by name telling you which.
- `docs/ROADMAP.md` head counts are checked by
  `TestTheRoadmapHeadCountsWhatLaterHolds` in `internal/core`. Adding an
  entry to a Later subsection without bumping its count fails there —
  which is how the Known limits count got from 33 to 34 in this job.
- For GCP a live authorization test needs no gcloud: bind
  `serviceAccount:x@nimbus-local.iam.gserviceaccount.com` and send that
  exact string as the bearer token.

## What remains

Nothing from this job. The two paths named under "How far the bug reached"
are recorded as a Known limit with the derivation observed, so the next
session fetches two sets of names and adds table entries.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list` shows
several and the `headSha` is what identifies the right one.

> **Run `48566637816` on `98fd7a9`: completed / success, 30 of 30
> jobs, no non-success job at all** — not even the two documented
> flakes below.

Two known non-failures to recognise before blaming a change:
`test (macos-latest)` is sometimes `cancelled` with **`steps=0`**, meaning
the hosted runner was never allocated and no step ran (check the step
count first); and `terraform azure-functions` has a timer race where the
step's grep can run before the host flushes its log — a rerun is the first
fix, not a code change. `TestAnAppsFQDNSurvivesARestart` and
`TestARelativeHomeIsAbsoluteInTheRunningServer` are **fixed**, so a new
failure in either is a finding, not a flake.

## This same instruction, for the next handoff

Write a handoff to `docs/HANDOFF-PROMPT-<TOPIC>.md`, commit and push it,
and print it in full. Self-contained, assuming zero context: what was
done, what remains, and this same instruction. No secrets. Do not invent
progress you did not verify.
