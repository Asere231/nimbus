# Handoff — a subnetwork or network in use is not deleted

Written 2026-12-11, at the end of the job that did the work. This document
assumes no context: what was done, how it was proven, and what remains are
all here.

## What the job was

On Nimbus's GCP side, deleting a subnetwork that still had an instance
answered 200, removed the instance, and left its container running. The job
was to refuse that delete. Measuring showed that deleting a network did the
same thing more widely, and Bryan approved guarding both.

## Measurement before any edit (gcloud 592.0.0)

| Delete | Answer | What happened |
|---|---|---|
| subnetwork with a running, stopped or just-created instance | 200 | instance gone, container left running (or stopped) |
| network with a subnetwork, instance, firewall rule, route and router | 200 | all of them gone, container left running |
| network with an instance on it and no subnetwork | 200 | instance gone, container left running |
| network with a GKE cluster on it | 200 | cluster gone, two k3s containers left running |
| subnetwork of a GKE cluster, or of an instance's second interface | 200 | the user stays, naming a subnetwork that is gone |
| empty subnetwork or network; instance first, then subnetwork | 200 | correct |

With `--persist`, a stranded container outlived a stop, a restart and a
later run without `--persist`.

**The cause.** `core.Store.Delete` removes everything beneath the resource
it deletes, and Nimbus nests an instance under its subnetwork and a cluster
under its network so the graph draws them there.

**What Google says.** "Create and manage VPC networks"
(`docs.cloud.google.com/vpc/docs/create-modify-vpc-networks`, read
2026-12-11) says all resources that use a subnet must be deleted first, and
for a network everything in its subnets plus the firewall rules, routes and
routers that reference it. It says to delete instances, not to stop them.

No Google page was found with the error itself. It comes from field
reports: HTTP 400, reason `resourceInUseByAnotherResource`, "The subnetwork
resource 'projects/...' is already being used by 'projects/...'", always
naming one user.

**The trap.** On `examples/terraform/gcp-gke`, Terraform deletes the
subnetwork 7 ms after the cluster's delete is answered, while the container
is still stopping. A guard that counted that cluster as a user would break
the destroy.

## Decisions (Bryan, 2026-12-11)

1. Guard both subnetworks and networks.
2. A subnetwork is held by any instance on any interface, and by any GKE
   cluster. A network is held by those and by its subnetworks, firewall
   rules, routes and routers.
3. Refuse as the field reports show. One user is named, instances and
   clusters first. Nothing changes on a refusal.
4. An instance holds its subnetwork in every state. Only deleting it frees
   the subnetwork.
5. A cluster already `STOPPING` holds nothing. This is a divergence.
6. The check and the delete happen under one lock.
7. Record the two other findings in ROADMAP's Intake.

## What was built (commits on main)

- **`a55a615` GCP: refuse to delete a subnetwork or network in use.**
  - `internal/core/store.go`: `DeleteIf` runs a check and the removal under
    the store's lock. `Delete` is now `DeleteIf` with no check.
  - `internal/gcp/compute_inuse.go` (new): `deleteUnused`, `userOf`,
    `networkRefs` and `clusterSubnetwork`.
  - `internal/gcp/compute.go`: `deleteCompute` uses it, and updates the
    network's `subnetworks` list only after the delete succeeds.
  - `internal/gcp/gke.go`: `settleCluster`. A cluster start that ends while
    the cluster is being deleted no longer writes its status over
    `STOPPING`. This was not in the plan. Without it the cluster would hold
    its network again until the delete finished.
  - Tests: `internal/gcp/compute_inuse_test.go` (new) and two tests in
    `internal/core/store_test.go`. The guard tests failed against the old
    code. The tests for what must NOT be refused already passed there, as
    they should.
  - Teeth-checks: 47 injected faults, each confirmed to match exactly once
    and run with `-count=1 -vet=off`. 46 are caught. The one that is not
    releases the store's lock for an instant between the check and the
    removal; no test was found that catches it reliably, so that line
    rests on being read. A lock released during the check is caught.
- **`3ae62e8` Docs.** ROADMAP (one Shipped entry and two Intake entries;
  counts are 105 Shipped, 32 Known limits, 5 Intake), CHANGELOG, and one
  fact in `CLAUDE.md`.

## How it was proven (live)

- Every case in the table was run again with the new binary. Each delete of
  something in use was a 400 naming the user, and each instance or cluster
  was still there with its container. The one difference in method is the
  network holding everything at once: it was checked with a subnetwork and
  an instance together, and with a firewall rule, a route and a router each
  alone on a network.
- `networks subnets delete sa sb`, which gcloud sends as one batch, deleted
  the empty one and reported the one in use.
- Instance, then subnetwork, then network: all deleted, no container left.
- Terraform: `gcp-basic` and `gcp-instance` applied, re-planned clean and
  destroyed. `gcp-gke` applied and destroyed. No container was left.
- `--persist`: after a restart the instance was still there and both
  deletes were still refused. Deleting in order then left nothing.
- Full checks: `gofmt -l .` clean, `go vet ./...` ok, `go test ./...` all
  ok, the `gcp` and `core` packages ok under `-race`, and `node --test
  'test/ui/*.test.js'` 122 pass and 0 fail.
- Scratch servers were stopped by pid. Containers stranded by the
  measurements were removed by name, and none is left.

## Still open: one way to strand a container

The plan said no container could be stranded through these deletes any
more. That was wrong, and measuring found the case:

1. Run Nimbus with `--persist`.
2. `terraform destroy` on `gcp-gke`. It reports success while the k3s
   containers are still stopping.
3. Stop Nimbus at once.

Both k3s containers stay up, and a restart does not adopt them: the cluster
list is empty. The network's delete had already removed the `STOPPING`
cluster's record, so nothing refers to them.

Two controls give the cause. With only the cluster deleted and Nimbus
stopped at once, a restart adopts the cluster again as RUNNING, and a
second delete removes it. Without `--persist`, the same destroy and stop
leaves no container.

It is recorded in ROADMAP's Shipped entry and is not fixed. It needs its
own plan. Until then the containers can be removed with `docker rm -f`.

## Found outside this job: reported, not fixed

**A network or subnetwork spelled as a partial URL is resolved wrongly at
create.** `POST .../global/firewalls` with `"network":
"global/networks/np"` answers 200 and stores
`.../global/networks/global/networks/np`, which does not exist. `linkFor`
(`internal/gcp/compute.go`) treats anything that does not contain
`projects/` as a bare name. The guard therefore cannot see such a user:
deleting `np` answered 200 with an instance on it. The instance and its
container survived. gcloud and Terraform send the full form, so neither
meets this. It is named in the Shipped entry as left out.

**`instances stop` is DONE while the instance still reads STOPPING**, and
**deleting a Pub/Sub topic deletes its subscriptions** (topic `DELETE` 200,
then the subscription is a 404). Both are in Intake. What real Pub/Sub
answers was not checked.

## What it leaves out

- Cloud NAT, which Google's page says holds a subnetwork. Nimbus only
  records one.
- Containers already stranded by an older Nimbus. They need `docker rm`.

## What remains

Nothing in this job. Do not start the following without Bryan:

- the `--persist` case above and the partial-URL finding;
- the Intake items (the two new ones, code-runtime web apps, Container Apps
  jobs and the residual gaps);
- expired credentials, certificate backup, the unaudited IAM pages and
  `docs/SHORTCOMINGS.md`, which are separate jobs.

## Instruction for the next session

1. Read `CLAUDE.md` first.
2. Fetch `origin`. Pull with `--ff-only` only when local `main` is behind;
   stop if local has commits `origin` lacks.
3. Measure before editing, present one plan, and wait for Bryan's
   approval.
4. Test first and teeth-check with `-count=1`, confirming each injection
   is in effect.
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

CI run 48929190143, `headSha` `3ae62e8` (the docs commit, on top of the fix
`a55a615`), completed `success`: all 30 jobs passed, none cancelled or
rerun. CI for this handoff commit is read after it is pushed.
