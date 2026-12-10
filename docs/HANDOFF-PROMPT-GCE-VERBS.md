# Handoff — GCE instance verbs and lifecycle

Written 2026-12-10 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

The third group of the "reported and not fixed" findings — the four
items the GCE `setMetadata` work (2026-12-05) listed as what it left
out:

1. every other instance verb (`setLabels`, `setTags`, `setMachineType`)
2. a changed `startup-script` not re-run until the next boot
3. a changed `nimbus-image` not replacing the running container
4. no metadata size limit checked

All four are **done, committed, pushed, and proven with gcloud 592.0.0**.

| Commit | What |
|---|---|
| `8f7467b` | setLabels, setTags, setMachineType; an instance always has `tags` |
| `063fa07` | A boot after the first reads current metadata; the size limits |
| `e0d4241` | Docs |

## Two of the four items were recorded WRONGLY, not just incompletely

This is the part worth reading. Each item was re-measured from scratch
rather than taken from the roadmap, and two of the roadmap's own
descriptions were milder than the truth — which is the direction that
stops anyone looking.

**`setTags` was not a 404.** `gcloud compute instances add-tags` crashed
**client-side** with `AttributeError: 'NoneType' object has no attribute
'items'` and no request ever reached the server, so nothing in Nimbus's
own log showed a call at all. gcloud reads `instance.tags.items` off its
GET, and Nimbus's instance body carried **no `tags` object whatsoever**:
`fillInstance` set a tags fingerprint only `if tags, ok :=
body["tags"]`, so an instance created without tags could never be given
any. Google's Instance resource declares `tags` with `items` and a
`fingerprint`, so in practice the field is not optional — a client reads
it before it writes.

**A changed `startup-script` never ran, and the OLD one re-ran in its
place.** The roadmap said "not re-run until the next boot". In fact the
script is baked into container env at `docker run`, a container's
environment cannot be changed, and `Resume` is `docker start` of the
*same* container — so a stop/start re-executed the original bootstrap
with the original script, while the metadata **server**, which reads the
store on every request, answered the new one. Two sources of truth
disagreeing with nothing failing.

**A changed `nimbus-image` took effect at no boot at all**, not merely
"did not replace the running container": `Resume` does not look at the
image.

## What Google actually says (fetched, with read dates)

All read 2026-12-10, on `docs.cloud.google.com` (the `cloud.google.com`
URLs 301-redirect there).

| Call | Body | Fingerprint | Precondition |
|---|---|---|---|
| `setLabels` | `labels`, `labelFingerprint` | "used to prevent conflicts"; "Provide the latest fingerprint value when making a request to add or change labels." | none stated |
| `setTags` | `items[]`, `fingerprint` | "used for optimistic locking"; "You must always provide an up-to-date fingerprint hash in order to update or change tags." | none stated |
| `setMachineType` | `machineType` only | **none** | "Changes the machine type for a **stopped** instance" |

Metadata limits, verbatim from
`/compute/docs/metadata/setting-custom-metadata`: "a combined total limit
of **512 KB** for all metadata entries"; "Each metadata `key` has a
maximum limit of **128 bytes**"; "Each metadata `value` has a maximum
limit of **256 KB**." A startup script counts towards the total — script
contents provided directly "might also be stored as custom metadata and
count toward these size limitations".

Startup scripts, from `/compute/docs/instances/startup-scripts/linux`:
the order-of-execution table gives `startup-script` as running "**First
during each boot after the initial boot**", and the guest agent "reads
the script content or URL from the instance's metadata and initiates
execution". So the current script at each boot is GCE's behaviour, not a
convenience.

**What no page states**, so these are Nimbus's choices and say so in the
code: the error for a stale or missing label/tag fingerprint (412
`conditionNotMet`, matching what `setMetadata` already answers); the
status and wording refusing `setMachineType` on a running instance (400);
the status and wording for a size-limit breach (400 — the *limits* are
Google's, the refusal is not); and `nimbus-image` taking effect at the
next boot, since that key is Nimbus's own and no Google page describes it.

## The design decision worth knowing

The approved plan said to rebuild the container from current metadata on
start/reset. **A plain rebuild would discard the container filesystem**,
which `vm.Engine.Resume` exists to preserve — its comment says it "is
deliberately not Start: the container, and therefore the root
filesystem, is the same one" — and the job's own condition was that a
rebuild keep the instance's persisted state. So:

- **A changed script is applied by `exec`**, not by replacement. The
  bootstrap leaves a marker file after its first run and skips the baked
  script on any later boot; `Resume` execs the current script after
  starting the container.
- **Only a changed image replaces the container**, where a fresh
  filesystem is inherent in it being a different image.

The route a real guest agent takes — fetching the script over HTTP from
the instance's own metadata service — **is not available here**:
`debian:12` ships neither curl nor wget, and busybox's `sh` has no
`/dev/tcp`, so there is no portable fetch inside the images these
instances actually run. That is why a marker plus an exec is what is
left.

One sharp edge found by a failing test: **an exec's stdout does not reach
`docker logs`**, because only the container's PID 1 writes the console.
A first version teed the restart's output to the log file only, and a
real container's console never mentioned the new script — the test
looking for it timed out after 45 seconds. The output is now captured,
appended to the boot log, and copied to `/proc/1/fd/1` **best-effort**:
a redirect the shell cannot open would make it abandon the whole
pipeline, so the script would fail to run because its output had nowhere
to go.

## Proven with the real client

gcloud 592.0.0 against a scratch server, `CLOUDSDK_CONFIG` of its own,
`auth/disable_credentials true`,
`api_endpoint_overrides/compute http://localhost:4703/compute/v1/`.

```
add-labels env=dev,team=a      -> done
add-tags webserver,ssh         -> Updated          (the command that used to CRASH)
describe                       -> env=dev;team=a | ssh;webserver | e2-micro
remove-labels team             -> env=dev          (replace semantics, gcloud's own pair)
set-machine-type while RUNNING -> ERROR: Instance web must be stopped before its
                                  machine type can be changed; it is RUNNING.
set-machine-type once TERMINATED -> TERMINATED | e2-small
stale fingerprint, by hand     -> 412 conditionNotMet, tags untouched

first boot                              -> SCRIPT-ONE x1
add-metadata startup-script=SCRIPT-TWO,
  then stop + start                     -> SCRIPT-ONE x1, SCRIPT-TWO x1, same container
a file written into the instance,
  then reset with a third script        -> file survived; SCRIPT-THREE x1
add-metadata nimbus-image=nginx:alpine  -> running container still debian:12
  then stop + start                     -> nginx:alpine
```

The `SCRIPT-ONE x1` after the restart is the load-bearing number: it says
the old script did **not** run again, which is the half that makes this a
fix rather than an addition.

## FOUND AND NOT FIXED — read this before touching GCE authorization

**Every GCE instance verb derives a permission no role grants.**
`permissionFor` reads a trailing instance verb as a *collection*:

```
POST .../instances/web/stop        -> compute.stop.create
POST .../instances/web/start       -> compute.start.create
POST .../instances/web/reset       -> compute.reset.create
POST .../instances/web/setMetadata -> compute.setMetadata.create
```

Measured live with `--enforce-iam`, a caller holding
`roles/compute.viewer`:

```
403 Permission 'compute.start.create' denied on resource (or it may not exist).
nothing grants compute.start.create on the project to serviceAccount ...
```

**It is masked by exactly one wildcard.** `roles/compute.admin` is
`compute.*`, which matches the malformed name, so the only bundled role
anyone would use for this passes — which is why it has never been
noticed. Any narrower role cannot stop, start, reset or change the
metadata of an instance it should control.

A **second, separate** problem surfaced in the same measurement:
`roles/compute.instanceAdmin.v1` — the role real configurations use for
exactly this — **is not bundled**, so it is refused with "Nimbus does not
bundle the role roles/compute.instanceAdmin.v1".

The three verbs added by this job inherit the same derivation. The
correct `authz_test.go` table entries were written and **deliberately not
committed**, because a test asserting the right names has to wait for the
runtime fix; they are in a `git stash` entry on this machine (`stash@{0}`
at the time of writing) and are two minutes' work to retype in any case.
Fixing it means a change to `permissionFor` plus a decision about
bundling that role — its own plan and its own approval.

## Notes for whoever is next

- **In zsh, `Z="--zone us-central1-a"; gcloud ... $Z` does NOT word-split.**
  It arrives as one argument and gcloud answers `unrecognized arguments`
  or `Invalid choice`, naming neither the shell nor the quoting. This cost
  three separate measurement rounds in one session, in a repo whose
  CLAUDE.md already records the same trap for `kubectl`. Write the flags
  literally, or use a function.
- **Bound every wait loop.** An `until` loop polling a JSON field spun for
  500 seconds against a server whose create had failed, because the field
  was simply absent. `for i in $(seq 1 90)` costs nothing and fails fast.
- `sed -n "${L},$((L+20))p"` fails on macOS when `L` is empty — it reports
  `invalid command code`, which reads as a sed syntax error and means the
  grep that produced `L` found nothing.
- The real-daemon tests are gated on `NIMBUS_DOCKER_TESTS=1` and skip
  themselves silently otherwise, so CI greps for `--- PASS: <name>` by
  name. A new one must be added to that list in `.github/workflows/ci.yml`
  or it will never run in CI and nothing will say so.
- `terraform destroy` is blocked by this session's permission rules.
  Stopping Nimbus tears its containers down instead, which is the normal
  lifecycle without `--persist`.

## What remains of the original four items

Nothing. All four are closed. The machine type is **cosmetic** — Nimbus
models no CPU or memory limits, so `setMachineType` changes what the API
reports and nothing about the container — and that is stated in the code,
the roadmap and the changelog rather than implied.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list` shows
several and the `headSha` is what identifies the right one.

> **Run `48559648755` on `e0d4241`: completed / success, 30 of 30 jobs,
> no non-success job at all** — not even the two documented flakes
> below. The new real-daemon test is in the evidence by name:
> `--- PASS: TestARealInstanceRestartRunsTheCurrentBootScriptOnlyOnce
> (10.78s)`, against Docker Engine on Linux, where it takes 3.79s on
> Docker Desktop locally.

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
