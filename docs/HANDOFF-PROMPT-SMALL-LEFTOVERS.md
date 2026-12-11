# Handoff — small leftovers

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

Seven items had been recorded as still open by the grouped-bugs, AKS
node-pools and Microsoft.App locations jobs, all on 2026-12-11:

1. Listing Compute operations derived `compute.operations.list`.
2. A Lambda's `ImageConfig` was ignored.
3. A GCE start or reset across a restart (`STAGING`) had never been
   measured.
4. A stopped AKS agent container counted as a node across a restart.
5. Ghost nodes left by scale-downs before the AKS fix were never cleaned
   up.
6. Null-dropping was container-app only, and whether that was enough had
   never been measured.
7. An AKS scale-in did not cordon or drain the node.

The job measured all seven, presented one plan, and built items 1–5 after
Bryan approved it. Item 6 closed by measurement, and item 7 was split out.
The live proofs turned up three more findings. One was fixed in the job
with Bryan's approval (an Image function's `Code`), and two were recorded
as their own jobs.

## Measurements before any edit

- **Item 1.**
  - From `permissionFor`, the zone, region, global and aggregated
    operation lists all derived `compute.operations.list` on "the
    project".
  - Google's names come from each method's reference page, fetched with
    curl on 2026-12-11: `compute.{zone,region,global}Operations.list`. The
    aggregated list requires `compute.globalOperations.list`.
  - Google's role block for `roles/compute.instanceAdmin.v1` (the
    roles-permissions/compute page, curl'd the same day) lists get and
    list on all three scopes and nothing else.
  - The catalogue had `compute.zoneOperations.*` and
    `compute.globalOperations.*` and no regionOperations at all. A v1
    caller was therefore refused regional wait, get and list, and was
    granted delete.
  - `roles/compute.viewer` already matched.

- **Item 2.** aws-cli 1.40.33, `--image-config
  Command=app.other,WorkingDirectory=/tmp`:
  - `ImageConfigResponse` came back null.
  - The container ran the image's `app.handler` in `/var/task`.
  - botocore 1.38.34's model says the fields "override the container image
    Dockerfile settings", and returns them in
    `ImageConfigResponse.ImageConfig`.

- **Item 3.** Against a `--persist` server:
  - A SIGTERM 0.2 s after `POST .../instances/gs1/reset` left `STAGING` at
    +5 s and +10 s, with the container exited.
  - A start was already `RUNNING` 0.2 s after its call, so its window was
    not hit.

- **Item 4.** A 2-node AKS cluster had one agent stopped with `docker
  stop`, then Nimbus restarted.
  - The cluster read `Succeeded` with count 2, while `kubectl` showed that
    node `NotReady`.
  - k3s `Reattach` lists agents with `docker ps -a`.
  - No Nimbus path stops an agent on purpose; the only stop is the cluster
    delete.

- **Item 5.** Removing an agent container behind Nimbus left its node
  `NotReady` for good. A ghost can be told apart exactly: its name matches
  no container hostname of the cluster.

- **Item 6.** Eleven `az ... create` commands ran with `--debug`: storage
  account, key vault, vnet, nsg, identity, acr, eventgrid topic, app
  service plan, webapp, Log Analytics workspace and container app
  environment.
  - Only the environment sent explicit nulls, six of them.
  - Its echo crashes nothing: `env create`, `show -o json` and `-o table`
    all exit 0.

- **Item 7.** Six nginx pods, with the pool scaled from 3 to 2.
  - The node went at +2 s.
  - The two pods bound to it read `Running`, and `readyReplicas` stayed 6,
    for about 40 s.
  - Pod garbage collection then removed them and replacements started.

## What was built (commits on main)

- **`6b5995d`** GCP authz: listing operations, and Instance Admin's
  operation permissions.
  - `namedPermission` answers the four list paths.
  - The v1 role enumerates get and list on all three scopes.
  - Tests: `TestPathsGoogleNamesAPermissionFor` gained list rows, and
    `TestTheOperationPermissionsMatchGooglesRoleBlocks` was added.
  - Both injections caught.

- **`cb173e5`** Lambda: an Image function honours its `ImageConfig`.
  - Stored and returned.
  - EntryPoint's first element goes to `--entrypoint`, and the rest lead
    the arguments, then Command.
  - WorkingDirectory becomes docker `-w` (new `RunOptions.WorkDir`).
  - An update restarts the container.
  - One `containerShape` serves the create, a restart and a version.
  - Four injections caught.

- **`926b347`** and **`f114ef5`** Restart: finish a GCE start or reset the
  restart interrupted.
  - The first commit boots it again.
  - The live proof caught the first version lying. The settle's `docker
    start` was a no-op on a container still running, and the OLD
    process's orphaned `docker stop` (from the reset it had begun)
    finished about 10 s later. That left the container Exited while the
    instance read `RUNNING`.
  - The second commit resets (stop, then start) when the container is up,
    which waits the orphan out.
  - With no container, or a boot that fails, the instance reads
    `TERMINATED` with a `nimbusStateReason`.
  - The unit test's stand-in image now matches the one the instance
    implies. Before that, the boot replaced the container, so the test
    never reached the start path.

- **`e8f115d`** AKS: a restart does not count a stopped agent as a node.
  - k3s `Found.RunningAgents` counts only agents that are really up.
  - The stopped agent stays in `Cluster.Agents`, so delete and scale still
    remove it.

- **`2cd563d`** k3s: remove ghost nodes at reattach and after a scale.
  - `RemoveGhostNodes` (`internal/engines/k3s/ghosts.go`) keeps every node
    whose name matches a container hostname, running or stopped.
  - A container that is gone makes its node a ghost. Any other failure to
    read a hostname abandons the cleanup.
  - Best-effort and logged.
  - Three injections caught.

- **`036e48a`** Lambda: GetFunction reports an Image function's image.
  - `Code` is now `RepositoryType` ECR with `ImageUri` and
    `ResolvedImageUri` (the reference as given).
  - Found by the item 2 Terraform proof, and fixed here with Bryan's
    approval.

- **`f9c1500`** Docs.
  - Five Shipped entries.
  - The passages that recorded these as open were corrected.
  - Item 6 closed inside the container-app entry.
  - Three Intake jobs added.
  - Counts: 93 → 98 Shipped, 32 Known limits unchanged, 2 → 5 Intake.
  - CHANGELOG and three CLAUDE.md facts.

- **`62e59a6`** Test fix. `TestAnImageFunctionHonoursItsImageConfig` looked
  the container up among the live ones during the update's restart, which
  removes it first. CI's `-race` leg and macOS failed it on `f9c1500`, and
  it failed 20 of 20 locally under `-race`. It now polls the run history
  by name: 20 of 20 pass.

Checks before pushing all passed: `gofmt -l .`, `go vet ./...`,
`go test ./...`, and `node --test test/ui/*.test.js` (122 tests).

## Live proofs (with the real clients)

- **Item 1.** `--enforce-iam`, with a regional operation from a
  subnetwork create.
  - On the new binary, the v1 and viewer members passed authorization on
    all four lists and the regional wait. objectViewer was refused (403)
    naming `compute.regionOperations.list`.
  - The pre-fix binary was the control: the v1 member got 403 on the
    regional wait and on every list, and viewer was unchanged.
  - The allowed lists then answer 404, because the collection is not
    served. That is recorded below.

- **Item 2.**
  - The function ran `app.other` in `/tmp`.
  - The control with no `ImageConfig` ran the image's CMD in `/var/task`.
  - An update back to `app.handler` applied.
  - Terraform: an `aws_lambda_function` with `package_type = "Image"` and
    an `image_config` block applied. Before `036e48a`, `plan` exited 2
    wanting `image_uri`. After it, `plan -detailed-exitcode` exited 0.

- **Item 3.** After both commits, the interrupted reset read `RUNNING`,
  with its container Up from +5 s through +20 s.

- **Item 4.** A 3-node cluster with one agent stopped read `Failed`,
  "found 2 of 3 nodes", after the restart.

- **Item 5.**
  - The ghost from the measurement was gone from `kubectl get nodes` after
    the restart.
  - A second ghost, made by removing an agent container, was gone after a
    pool scale.

All scratch servers, containers, networks, images and homes were removed
afterwards.

## CI

- **`f9c1500`, run 48864985834:** 23 succeeded, 7 failed.
  - Two were the test race above (macOS and the Linux `-race` leg).
  - Five were Terraform jobs whose image-pull step got `failed to fetch
    oauth token ... auth.docker.io ... 504 Gateway Timeout` (and one 500)
    from Docker Hub, before Nimbus ran.
- **`62e59a6`, run 48866783897:** 27 succeeded. Three Terraform jobs
  (azure-aks, aws-irsa, azure-containerapp) failed in the same Docker Hub
  auth step. Both `go test` legs and every job that exercised this change
  passed.
- Only the three failed jobs were rerun (`gh run rerun --failed`), and
  all three passed. Run 48866783897 on `62e59a6` is now **30/30**. The
  result for this handoff's own commit is in the job's final report.

## Split out, each its own job (recorded under Intake in docs/ROADMAP.md)

- **Drain on AKS scale-in**, 0.5–0.75 sessions.
  - Needs a cordon (PATCH `spec.unschedulable`), the node's pods listed,
    the Eviction API, PodDisruptionBudget handling and a timeout.
  - Measurement as above.
  - The shared k3s engine means GKE and EKS get it too.
- **`az webapp create`.** Both of its paths fail, with az 2.90.0:
  - With `--runtime PYTHON:3.11`, Nimbus answers `GET
    /providers/Microsoft.Web/webAppStacks` with `{"value":[]}`. az refuses
    with "Linux Runtime 'PYTHON|3.11' is not supported".
  - With `--container-image-name nginx:alpine`, the site is created, but
    `POST .../sites/{name}/publishxml` answers JSON `{}`. az crashes with
    `ExpatError: not well-formed (invalid token): line 1, column 0`.
  - Terraform's apps are unaffected.
- **Listing Compute operations.**
  - The four list paths answer 404, "Nimbus does not implement the Compute
    collection "operations" yet".
  - Authorization is ready for them.
  - What is left is the collection: its shape, `filter`,
    `maxResults`/`pageToken` paging, and the aggregated form keyed by
    scope.

## Still open (recorded, not built)

- An Image Lambda's `CodeSha256` is derived from the reference, and
  `ResolvedImageUri` is the reference as given. Real Lambda ties both to a
  digest, which is not sourced offline, and a locally built image has
  none.
- An `ImageConfig.EntryPoint` with no Command runs no CMD. That is
  Docker's rule; Lambda's behaviour there is not sourced.
- An interrupted GCE start whose container is already up is rebooted. That
  costs a boot and tells no lie.
- Ghost cleanup would delete a node an agent joined by hand with the
  cluster's token.
- Three choices stay as recorded, stated divergences, and were not
  revisited:
  - AKS waits for nodes to register rather than for Ready;
  - the provider listing uses short location names;
  - spec-only types keep lower-case names.

## Do not redo

- Re-measuring null echoes across the az creates. Eleven were measured,
  and only the container app environment sends nulls.
- Settling an interrupted reset with a plain start: the orphaned `docker
  stop` undoes it.
- Counting stopped agents as nodes, or starting them on reattach. No
  Nimbus path stops one on purpose.

## The instruction for the next session

Measure before editing. Present one plan and wait for Bryan's approval
before building. Build test-first and teeth-check with `-count=1`,
confirming each injection is in effect with `grep -cF`. Prove with the real
client. Run `go test ./internal/core/` before committing docs. Commit per
change, push `main` only at the end, and read CI on the run whose headSha
is the pushed commit. Write a handoff, commit and push it, and print it in
full.
