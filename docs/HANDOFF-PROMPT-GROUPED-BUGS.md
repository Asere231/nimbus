# Handoff — grouped recorded-findings bugs

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Six findings had been recorded in earlier jobs and left unbuilt. This job
measured each one, presented one plan, and built five of them after Bryan
approved it. The sixth was split out as its own job.

1. **GCP permission names.** Two paths derived a permission that no role
   grants: an operation wait, and a bucket's IAM policy.
2. **Image Lambdas.** `PackageType: Image` functions could not be created,
   because a zip was always required.
3. **Interrupted stop or terminate.** A `--persist` restart left `stopping`,
   `shutting-down` and `STOPPING` for good.
4. **CI.** A failing `docker logs` passed the timer-lease check.
5. **Container command.** The run engine kept the image's ENTRYPOINT, where
   both Cloud Run and Container Apps replace it with `command`.
6. **Container Apps jobs.** Measured, then split out. See "Item 6" below.

## Measurements before any edit

- **Item 1.** Read directly from `permissionFor`:
  - `POST .../zones/z/operations/op/wait` derived `compute.wait.create` on
    "the project".
  - A plain operation GET derived `compute.operations.get`.
  - `GET`/`PUT .../b/bk/iam` derived `storage.iam.list` and
    `storage.iam.create`.
  - `.../iam/testPermissions` derived `storage.iam.get` on a resource named
    `testPermissions`.

  Google's names were fetched with curl on 2026-12-11 from each method's
  reference page:
  - the zone, region and global operations pages require
    `compute.{zone,region,global}Operations.get` for both `wait` and `get`;
  - buckets `getIamPolicy` and `setIamPolicy` require
    `storage.buckets.getIamPolicy` and `storage.buckets.setIamPolicy`;
  - buckets `testIamPermissions` says "Permissions are not required".

- **Item 2.** aws-cli 1.40.33, `aws lambda create-function --package-type
  Image --code ImageUri=...`, was refused with `InvalidParameterValueException:
  Code must contain either ZipFile or S3Bucket and S3Key`.

- **Item 3.** Against a `--persist` scratch server, with Nimbus SIGTERMed
  and then restarted:
  - EC2 stop, killed 0.3 s after the call: `stopping` at +3 s and +20 s,
    with the container exited.
  - EC2 terminate, killed as soon as the call answered: `shutting-down` for
    good, with the container gone.
  - GCE stop, killed 0.3 s after the call: `STOPPING` for good, with the
    container exited.
  - Control: an Azure VM delete interrupted the same way is sound. The
    container was already gone and the GET answers 404. Azure VMs have no
    stop action.

- **Item 4.** Read from `.github/workflows/ci.yml`: `docker logs ... | grep
  ... | head -5 || true`. A failing `docker logs` gave an empty result, and
  the must-be-empty check passed.

- **Item 5.** No example and no CI step uses `command` together with an
  image whose ENTRYPOINT ignores its arguments, so nothing caught this.
  Both clouds' definitions were sourced:
  - Cloud Run's v2 Container reference: `command` is the "Entrypoint array",
    and `args` replace the image's CMD.
  - Container Apps: `command` is "Equivalent to Docker's entrypoint field".

## What was built (commits on main)

- **`7703ed4`** GCP authz: operations and bucket IAM use the permissions
  Google names.
  - `namedPermission` in `internal/gcp/authz_perm.go` answers these paths
    before the path walk. It covers an operation wait or GET at zone,
    region or global scope, and a bucket's `iam` GET, PUT and
    `testPermissions`.
  - Test: `TestPathsGoogleNamesAPermissionFor`.
  - Teeth-checks: disabling the call gave 9 failures; returning the old
    `compute.operations.get` gave 6.

- **`5ade8cb`** Lambda: a PackageType Image function needs no zip.
  - The create needs only `Code.ImageUri`.
  - Nothing is unpacked, and `funcs.volumesFor` mounts `/var/task` only
    when `Dir` is set.
  - No handler argument is passed, so the image's own CMD runs.
  - The live function records `nimbusImage`, so restart, update and
    versions can start it again.
  - `CodeSha256` is derived from the image reference.
  - Tests are in `internal/aws/lambda_image_test.go`. Both injections were
    caught: putting the zip demand back, and mounting `/var/task` again.

- **`c82defe`** Restart: finish a stop or terminate the restart interrupted.
  - AWS `settleInstances` sends `stopping` and `shutting-down` to
    `applyInstanceChange` after its loop. That stops or removes a container
    still running and records `stopped` or `terminated`.
  - GCP `settleInstances` does the same for `STOPPING` through
    `applyInstanceVerb`. When no container is registered, it writes
    `TERMINATED` directly, because `applyInstanceVerb` records nothing in
    that case.
  - An existing GCP test asserted that `STOPPING` is left alone. That case
    was moved into the new `restart_stop_test.go` in both packages.
  - Both injections were caught (7 and 4 failing lines).

- **`bda544b`** CI: a failing `docker logs` fails the timer-lease check.
  - The log is captured into `post=` first. Its failure fails the step
    under `bash -e`, and `|| true` stays only on the grep.
  - Proven with a stand-in `docker` function. Before the change, a failing
    `docker logs` reached the check with an empty result. After it, the
    step exits 1.

- **`1b288ad`** Run engine: a container's `command` replaces the image's
  ENTRYPOINT.
  - `docker.RunOptions.Entrypoint` becomes `--entrypoint`, placed before
    the image.
  - The engine passes `command[0]` there, then the rest of the command and
    then `args` after the image. This applies to main containers, replicas
    and sidecars.
  - `args` alone keeps the image's entrypoint.
  - Tests: `TestCommandReplacesTheEntrypointAndArgsTheCmd` and
    `TestAnEntrypointGoesBeforeTheImage`. The Azure container-app command
    tests were updated to the new shape.
  - All injections were caught.

- **`4f19bf5`** Docs.
  - Four Shipped entries.
  - The permission Known limit removed.
  - Container Apps jobs recorded under Intake.
  - Every passage that described the old behaviour corrected.
  - Counts: Shipped 89 → 93, Known limits 33 → 32, Intake 1 → 2.
  - Also updated: `docs/CLIENTS.md`, `docs/CHANGELOG.md` and two CLAUDE.md
    facts.

Checks before pushing all passed: `gofmt -l .`, `go vet ./...`,
`go test ./...`, and `node --test test/ui/*.test.js` (122 tests).

## Live proofs (with the real clients)

- **Item 1.** Server running with `--enforce-iam`.
  - With the fix, a `roles/compute.viewer` member got 200 on the operation
    wait and on the GET. A `roles/storage.objectViewer` member got 403 on
    `GET b/bk-iam/iam`, naming `storage.buckets.getIamPolicy` on `bk-iam`.
  - Control: the pre-fix commit (`7703ed4^`), built into the scratchpad,
    returned 403 on the same wait and named `storage.iam.list` on "the
    project".

- **Item 2.** An image built FROM `public.ecr.aws/lambda/python:3.12`, with
  `COPY app.py` and `CMD ["app.handler"]`.
  - `aws lambda create-function --package-type Image` succeeded, and the
    function went Active.
  - The invoke answered 200 with `{"from": "image", "got": {"n": 1}}`.
  - `docker inspect` showed no `/var/task` mount and `cmd=[app.handler]`.

- **Item 3.**
  - The leftover `stopping` and `STOPPING` instances from the measurement
    settled to `stopped` and `TERMINATED` on the first restart with the new
    binary.
  - A fresh interrupted EC2 stop and GCE stop were also tested. The old
    process's docker child had usually finished the stop already, so the
    container was started by hand before the restart to exercise the
    still-running path. In both cases it was Up before and Exited after,
    reading `stopped` and `TERMINATED`.
  - An interrupted terminate settled to `terminated`, with no container
    left.

- **Item 5.** An image whose own ENTRYPOINT is `sh -c "echo
  ENTRYPOINT-NOT-REPLACED; exit 3"`, given `command ["nginx"]` and `args
  ["-g","daemon off;"]`.
  - It ran as a Cloud Run v2 service and as a container app (PUT through
    `az rest`).
  - Both reached Succeeded. `docker inspect` showed `entrypoint=[nginx]`
    and `cmd=[-g daemon off;]`, and both served nginx's page.
  - `az containerapp create --args "-g" ...` cannot express this, because
    az parses `-g` as its resource-group flag. This is a client quirk,
    recorded in CLAUDE.md.

All scratch servers, containers, images and homes were removed afterwards.

## CI

The pushed head was `4f19bf5`, run 48844511447: **30/30 jobs succeeded**,
including the Linux `-race` leg, Windows, macOS, and every Docker-backed
Terraform job (azure-containerapp, azure-functions with the changed
timer-lease check, aws-serverless, gcp-gke + run). The result for this
handoff's own commit is in the job's final report.

## Item 6 — Container Apps jobs, its own job

- **Measured 2026-12-11:**
  - `az containerapp env create` works.
  - `az containerapp job create -g rgj -n j --environment envj
    --trigger-type Manual --image busybox` fails before any request, with
    `Location 'eastus' is not currently supported`. The reason is that
    `jobs` is not in the Microsoft.App provider listing.
- **Why listing it is not enough.** Listing `jobs` would only move the
  failure. A job needs:
  - Manual, Schedule (cron) and Event triggers;
  - executions and a start action;
  - run-to-completion containers with retries, parallelism and a replica
    timeout;
  - an execution history.

  The run engine is built around an HTTP readiness probe, which a job never
  answers.
- **Status.** Sized at 1–2 sessions. It is recorded under Intake in
  `docs/ROADMAP.md` and is built only when a study design needs it. A
  session that takes it on should start by measuring the az calls
  (`--debug`) for each trigger type and the execution reads.

## Still open (recorded, not built)

- Listing Compute operations still derives `compute.operations.list`;
  Google names `compute.zoneOperations.list`.
- A Lambda's `ImageConfig` (`Command`, `EntryPoint`, `WorkingDirectory`) is
  not read. `CodeSha256` for an image function is derived from the
  reference, not the digest.
- GCE `STAGING` (a start or a reset) across a restart is still unmeasured.

## Do not redo

- Fetching the permission names: they are sourced above and in the code
  comments.
- Treating a still-running container as "running" after an interrupted
  stop. Bryan chose to finish the stop.
- Re-measuring the Azure VM delete: it is sound.

## The instruction for the next session

Measure before editing. Present one plan and wait for Bryan's approval
before building. Build test-first and teeth-check with `-count=1`,
confirming each injection is in effect with `grep -cF`. Prove with the real
client. Run `go test ./internal/core/` before committing docs. Commit per
change, push `main` only at the end, and read CI on the run whose headSha
is the pushed commit. Write a handoff, commit and push it, and print it in
full.
