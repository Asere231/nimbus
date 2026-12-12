# Handoff — interrupted AKS and EKS deletes are finished by the next start

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

With `--persist`, Nimbus's clusters outlive it. Stopping Nimbus just after a
cluster's delete was answered left an AKS cluster's containers running with
nothing referring to them, and brought an EKS cluster back. GCP's version
was fixed the job before (`docs/HANDOFF-PROMPT-DELETE-GUARD-HOLES.md`). This
job fixed AKS and EKS the same way. Measuring turned up three more faults:
Bryan added two to the job and asked for the third to be recorded only.

## Measurement before any edit

Nimbus ran with `--persist`, the cluster was up, and Nimbus was stopped
after the delete.

| Delete | Stopped | After the restart |
|---|---|---|
| AKS cluster (202 in 4 ms) | `kill -9` at 0.1 / 0.2 s | 404; 2 / 1 containers and the network left |
| AKS cluster | normal stop at 0.1 s | 404; 1 container and the network left |
| AKS resource group | `kill -9` at 0.1 / 0.2 s | the same strand |
| EKS cluster (200, saved as DELETING) | `kill -9` at 0.1 s | FAILED, network left (ACTIVE in the job before) |
| EKS cluster | `kill -9` at 0.2 s | DELETING for ever, network left |
| EKS cluster | normal stop at 0.1 s | FAILED, network left |
| either cluster | `kill -9` at 0.6 / 1.5 s | clean |

Without `--persist`, a normal stop was already clean on both, and `kill -9`
left containers on both.

**What the clients do.** azurerm 4.x ignores an AKS delete's operation and
reads the cluster every 10 s until a 404. `az` polls the operation. Three
shapes of answer were built on a scratch copy and measured:

| AKS answer | Terraform, the cluster's step | `az aks delete` |
|---|---|---|
| at once (the old way) | 10 s | 0.5 s, containers still up |
| held until the containers are gone | 11 s | 1.2 s, containers gone |
| a running operation, with a 4 s delete | 10 s | 31 s |

With a 15 s delete, Terraform waited 20 s, correctly. The aws provider
already reads an EKS cluster or node group until a 404.

**The other three faults:**

- **A. An EKS node group's delete, cut short,** read DELETING for ever, and
  `terraform destroy` was still waiting at 30 minutes, when it was stopped.
- **B. Deleting an AKS or EKS cluster 0.05 s after its create** left one
  `Created` container that a normal stop did not remove.
- **C. A container registry's delete, cut short,** leaves its container.

## Decisions (Bryan, 2026-12-12)

1. AKS marks the cluster `Deleting`, removes the containers, then the
   record. The answer is held, and past 20 s is a 202 with a running
   operation.
2. A restart finishes a `Deleting` AKS cluster and never adopts it.
3. Deleting a resource group takes the same path for the clusters in it. If
   it is cut short, the restart finishes the clusters; the group stays and
   must be deleted again.
4. The EKS answer is unchanged. A restart finishes a `DELETING` cluster, and
   an adoption never writes over it.
5. With Docker down at the restart, the record stays and a line is logged.
   A live delete still goes ahead.
6. Containers already stranded need `docker rm -f`. Without `--persist`,
   nothing can be done about `kill -9`, because nothing is saved.
7. A and B are fixed in this job. C is recorded only.

## What was built (commits on main)

- **`ad4bb32` AKS, EKS: finish a cluster delete a restart finds under way.**
  - `internal/azure/aks_delete.go` (new): the held delete, the resource
    group path and the restart. AKS no longer has a `Deprovision` hook.
  - `internal/aws/eks_delete.go` (new): the cluster and node group deletes,
    moved here from `eks.go`, and the restart that finishes them. A node
    group is finished in the background, because a drain can take a minute.
  - `internal/engines/k3s/shutdown.go` and `engine.go`: deleting a cluster
    unregisters it, cancels its starts and scales, waits for them, and then
    looks for containers. All three clouds use it.
  - **Not in the plan:** a write to an AKS cluster or its node pools while it
    is being deleted is refused with 409 `OperationNotAllowed`. Keeping the
    record made such a write possible, and it would have brought the cluster
    back. The code and the status are Nimbus's choice, unmeasured against
    Azure.
  - **Also not in the plan:** a node group's create that ends late no longer
    puts back a node group deleted in the meantime.
- **`5dcfbf4` Docs.** The still-open note is out of ROADMAP's Shipped entry,
  which now describes this work. **The counts moved: 105 Shipped, 32 Known
  limits, 6 Intake** (it was 5), because C is now an Intake entry. CHANGELOG
  and two facts in `CLAUDE.md`.

## How it was proven

- **Tests.** The new restart, held-delete and start-race tests were run
  against the old code and failed there for the right reasons. The engine's
  tests use functions that did not exist, so they rest on the injections.
- **Teeth-checks.** 61 injected faults on copies of the tree, each matching
  exactly once, run with `-count=1 -vet=off`. The first pass caught 55. Five
  needed a better or a new test, and one injection did not compile and was
  corrected. All 61 are caught now.
- **Live kills.** Every row of the first table again, plus 0.05 s: no
  container, no network and a 404 after the restart, every time. The
  interrupted node group was gone after the restart with the cluster ACTIVE
  and only its server left.
- **Docker down at the restart**, by pointing Nimbus at a socket that does
  not exist: both clouds kept the record and logged it, and the next restart
  finished the delete.
- **Delete while starting**, at 0.02 to 4 s on both clouds: nothing left in
  any of the 12, and the same name could be created again each time.
- **Controls.** AKS under Terraform: apply, clean plan, scale to 3 and to 1,
  `--persist` restart, clean plan, and two destroys (11 and 10 s for the
  cluster). EKS under Terraform: apply, clean plan, restart, clean plan,
  destroy. An EKS destroy whose Nimbus was killed and restarted part way
  finished in the same Terraform run. `az aks delete` took 1.4 s and `az
  group delete` 1.0 s, with no containers left. GKE's kill, gcloud delete
  and restart checks gave the same results as before.
- **Full checks.** `gofmt` clean, `go vet ./...` ok, `go test ./...` all ok,
  the three clouds and the k3s engine ok under `-race`, and `node --test
  'test/ui/*.test.js'` 122 pass and 0 fail.
- No container, network or server from this job is left.

**One thing seen once and not explained.** The first AKS create of the live
run read `Failed` with one container of two, before anything was deleted. Its
error was not captured. It did not happen again in 6 more creates, 8 under
CPU load, or the 12 in the delete-while-starting runs. This machine's disk
had filled up shortly before, which may or may not be related.

**The disk filled up, and this job caused it.** The injection copies
included `examples/`, which holds several gigabytes of Terraform providers.
The copies were removed and the repository was not affected. Copy only
`internal`, `cmd`, `go.mod`, `docs` and `README.md`. Some Azure tests read
`examples/` and fail without it, so judge an injection by the name of the
test that caught it.

## Found, not fixed

- **C, in Intake.** `DELETE
  .../Microsoft.ContainerRegistry/registries/regintr` answers 202. With a
  `kill -9` 0.1 s later, the restart answers 404 and the container is left,
  exited. Every Azure type with a `Deprovision` hook goes through that path,
  Container Apps included, and none of the others was measured. A job for
  this measures them first.
- **A node group whose create is cut short reads CREATING for ever.** `POST
  /clusters/cs/node-groups` and a `kill -9` 0.2 s later: 30 s after the
  restart it still read CREATING, with both containers up.
- **Deleting one of two node groups removes the nodes of both.** With `n1`
  and `n2` on a cluster of 3 nodes, `DELETE /clusters/cs/node-groups/n1`
  answered 200 and the cluster went down to 1 node, with `n2` still there.

The last two are named in the Shipped entry as left out. They have no Intake
entry, because the approval only covered C.

## What remains

Nothing in this job. Do not start the following without Bryan:

- C and the two node group faults above;
- the other Intake items, including `instances stop` and the Pub/Sub topic
  delete;
- expired credentials, certificate backup, the unaudited IAM pages and
  `docs/SHORTCOMINGS.md`, which are separate jobs.

## Instruction for the next session

1. Read `CLAUDE.md` first.
2. Fetch `origin`. Pull with `--ff-only` only when local `main` is behind;
   stop if local has commits `origin` lacks.
3. Measure before editing, present one plan, and wait for Bryan's
   approval.
4. Test first and teeth-check with `-count=1` on a small copy of the tree,
   confirming each injection is in effect.
5. Prove with the real client and a control.
6. If the work finds a real bug outside its scope, report it with the
   exact call and response, and do not fix it.
7. Run `go test ./internal/core/` before committing docs.
8. Push `main` only at the end, then read CI on the run whose `headSha` is
   the commit you pushed (`gh api
   repos/Asere231/nimbus/actions/runs/<id>/jobs`). Known non-failures are
   in ROADMAP's `## Reading CI`.

Write only what was measured.

## CI

CI run 48982633851, `headSha` `5dcfbf4` (the docs commit, on top of the fix
`ad4bb32`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
