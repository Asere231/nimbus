# Handoff — the network delete guard's two holes are closed

Written 2026-12-12, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

The job before this one made Nimbus refuse to delete a GCP subnetwork or
network that something still uses (`docs/HANDOFF-PROMPT-SUBNET-DELETE-GUARD.md`).
It left two holes, and this job closed them:

1. **A stranded cluster.** With `--persist`, a `terraform destroy` of a GKE
   cluster and its network followed at once by stopping Nimbus left two k3s
   containers running that nothing referred to.
2. **Short links.** A network given as `global/networks/n` was stored as a
   link to something that does not exist, so the guard could not see it.

Measuring them turned up two more faults, which Bryan added to the job:

- **Find A.** A cluster still starting when Nimbus stopped, without
  `--persist`, could leave its container behind. It happened on GKE, AKS
  and EKS.
- **Find B.** An instance or a firewall rule that named no network at all
  was invisible to the guard.

## Measurement before any edit

- **Hole 1.** The GKE delete answered at once and stopped the containers in
  the background. Terraform then deleted the network, whose cascade removed
  the `STOPPING` cluster's record. Stopping Nimbus there left both
  containers up, and a restart listed no cluster. An apply straight after a
  destroy also failed once with a 404.
- **What clients do with a slow delete**, seen through a proxy. When the
  delete returns an operation that says `RUNNING`, Terraform polls it every
  10 s and gcloud polls it too. When the answer is held until the containers
  are gone, three destroys took 2.0 to 8.1 s.
- **Hole 2.** `global/networks/np` was stored as
  `.../global/networks/global/networks/np`, and `zones/z/machineTypes/t`
  broke the same way. Deleting the subnetwork and the network answered 200
  with an instance and a cluster on them.
- **What Google says.** Compute's v1 discovery schema (revision 20261204,
  read 2026-12-11) lists the short forms as valid. It says of both an
  instance and a firewall rule that, with no network given,
  `global/networks/default` is used.
- **Find A.** Stopping Nimbus 0.1 s after the create left a container on all
  three clouds.

## Decisions (Bryan, 2026-12-11)

1. A GKE delete holds its answer until the containers are gone. Past 20 s it
   answers a `RUNNING` operation for the client to poll.
2. A cluster being deleted holds its network like any other. The earlier
   exception is gone.
3. A restart that finds a cluster `STOPPING` finishes the delete.
4. Short links are stored in full.
5. No sweep for stray containers at startup, because nothing tells a
   stranded one from another Nimbus's.
6. Containers already stranded still need `docker rm -f`, and links already
   stored wrongly by an older `--persist` Nimbus are not repaired.
7. Both finds are fixed in this job: A in the shared k3s engine, B by
   storing the default network when the resource is written.

## What was built (commits on main)

- **`db6ae3e` GCP, k3s: close the holes the network delete guard left.**
  - `internal/gcp/gke_delete.go` (new): the held delete, the polled
    operation, and the restart that finishes an interrupted one. If Docker
    is down at the restart, the cluster's record stays `STOPPING`.
  - `internal/engines/k3s/shutdown.go` (new): stopping Nimbus refuses new
    starts, waits for those in flight, then removes every cluster. All three
    clouds call it. `Stop` also finds containers by label.
  - `internal/gcp/compute.go`, `instance.go`, `gke.go`: short links and the
    default network.
  - `internal/gcp/compute_inuse.go`: the `STOPPING` exception is removed.
- **`cda82c6` Docs.** The existing Shipped entry in ROADMAP is rewritten,
  with CHANGELOG and `CLAUDE.md`. The counts are unchanged: 105 Shipped, 32
  Known limits, 5 Intake. The Intake entry about `instances stop` now names
  a likely cause, from reading the code.

**Two faults in this job's own first version, both fixed before the
commit:**

- Deleting a cluster that was still starting took 4 minutes with gcloud,
  because the delete waited for a start that could no longer succeed. The
  delete now cancels the start: 1.6 s.
- An injection showed that a restart still adopting a cluster could write
  `RUNNING` over a delete accepted in the meantime. It no longer can.

## How it was proven

- **Tests.** The short-link and default-network tests were run on the old
  code and all three fail there. The GKE delete tests that reproduce the
  fault also fail there. The k3s engine's tests use methods that did not
  exist, so they cannot be compiled against the old code; they rest on the
  injections.
- **Teeth-checks.** 60 injected faults, each confirmed to match exactly once
  and run with `-count=1 -vet=off`. The first pass missed four. Three needed
  a better test or a better injection, and the fourth was the adoption fault
  above. All 60 are caught now.
- **Kill mid-destroy, `--persist`, `kill -9`.** Cluster deletes killed at
  0.1, 0.3 and 0.6 s: at 0.1 s two containers were left, and the restart
  alone removed them. `terraform destroy` killed at 0.4, 0.8, 1.2 and 2 s:
  the first two were killed before the cluster's delete, so the restart
  rightly brought it back as RUNNING, and a second destroy removed it. The
  last two had nothing left after the restart.
- **Kill mid-start, no `--persist`.** Stopped 0.05, 0.1, 0.2 and 4.5 s after
  the create on GKE, AKS and EKS: no container and no docker network left
  in any of the 12.
- **Timing.** Three apply-and-destroy rounds back to back all worked, with
  destroys of 1.9 s. Across the runs a destroy took 1.5 to 7 s.
- **Short links.** Every form was stored in full, and the guard refused both
  deletes. Once the users were gone both deletes answered 200. Terraform
  with bare network names on a GKE cluster applied, planned clean and
  destroyed.
- **Stranded containers.** With the record thrown away by hand, creating the
  cluster again under the same name and deleting it removed the old agent
  container too.
- **The guard rows from the last job** were run again and give the same
  answers, the batch delete included. `gcp-basic` and `gcp-instance`
  applied, re-planned clean and destroyed. `gcp-gke` did too, and came back
  RUNNING with a clean plan after a normal `--persist` restart.
- **Full checks.** `gofmt` clean, `go vet ./...` ok, `go test ./...` all ok,
  the `gcp` package and the engines ok under `-race`, and `node --test
  'test/ui/*.test.js'` 122 pass and 0 fail.
- No container, network or server from this job is left running.

## Found outside this job: reported, not fixed

**AKS and EKS have their own version of hole 1.** Nimbus ran with
`--persist`, the cluster was up, and Nimbus was killed with `kill -9` 0.1 s
or 0.2 s after the delete was answered. Each gave the same result 2 times
out of 2.

| Cloud | Call | Answer | After the restart |
|---|---|---|---|
| AKS | `DELETE .../Microsoft.ContainerService/managedClusters/cs?api-version=2024-09-01` | 202 | the cluster is a 404 `ResourceNotFound`, and both containers and their network are still up with nothing referring to them |
| EKS | `DELETE /clusters/cs` | 200 | the cluster was saved as `DELETING`, and comes back as `ACTIVE` with its container running |

AKS drops the cluster's record before its containers are gone, in
`Deprovision` (`internal/azure/aks.go`). EKS keeps the record, but its
restart adopts the cluster without looking at its status. GCP's
`finishInterruptedClusterDeletes` is the pattern for both. Until it is
fixed, the AKS containers need `docker rm -f`, and the EKS cluster needs
deleting again. This is recorded in the Shipped entry as still open. It has
no Intake entry, because Bryan asked for no new ones in this job.

## What it leaves out

- The AKS and EKS case above.
- Cloud NAT, which Google says holds a subnetwork and Nimbus only records.
- Containers already stranded, and links already stored wrongly, by an older
  Nimbus (decision 6).
- Real Compute refuses an instance when the `default` network does not
  exist. Nimbus stores the link and accepts the instance.

## What remains

Nothing in this job. Do not start the following without Bryan:

- the AKS and EKS case above;
- the Intake items, including `instances stop` and the Pub/Sub topic delete;
- expired credentials, certificate backup, the unaudited IAM pages and
  `docs/SHORTCOMINGS.md`, which are separate jobs.

## Instruction for the next session

1. Read `CLAUDE.md` first.
2. Fetch `origin`. Pull with `--ff-only` only when local `main` is behind;
   stop if local has commits `origin` lacks.
3. Measure before editing, present one plan, and wait for Bryan's
   approval.
4. Test first and teeth-check with `-count=1`, confirming each injection
   is in effect. Run injections on a copy of the tree: one interrupted here
   left its fault in the working files, and it was caught by looking.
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

CI run 48939359216, `headSha` `cda82c6` (the docs commit, on top of the fix
`db6ae3e`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
