# Handoff — restart and lifecycle gaps

Written 2026-12-10 on a Mac, against `github.com/Asere231/nimbus`
branch `main`. Self-contained: it assumes no knowledge of the session
that produced it.

## What this job was

Four restart and lifecycle gaps. Three were recorded as "Leaves out"
lines on work already shipped — none of them in the 2026-12-08 Intake
report, so each had to be measured from scratch — and the fourth was
found while measuring them.

| Commit | What |
|---|---|
| `ce7f3d9` | An instance with no container settles, rather than staying pending |
| `7c6299e` | A restart keeps a metadata listener, settles what it interrupted, and waits |
| `c88642c` | Docs |

All four items are closed: three built and proven live, one closed by
measurement.

## Item 1 — starting a failed instance again

**The report understated it.** It said a start "finds no registered
container and does nothing", read from `applyInstanceChange` and not
measured. Doing nothing is not what it costs.

The engine registers an instance only once its container is really
running, so a stored instance can legitimately have nothing registered:
its `docker run` failed, or a restart found no container to adopt.
`applyInstanceChange` returned early in that case and only Terminate had
a branch there — and **the handler has already written the transient
state the action moves to**, so the early return left that state behind
for good.

Measured with aws-cli 1.40.33 against a scratch server, an instance
tagged `nimbus:image=hello-world` so `docker run` fails for want of
`/bin/sh`:

```
boot fails              -> stopped + Server.InternalError   (correct)
aws ec2 start-instances -> 200 "pending"  ... still pending 110 MINUTES later
aws ec2 stop-instances  -> 200 "stopping" ... still stopping, for ever
aws ec2 terminate-instances -> terminated                   (the one case handled)
```

`pending` says a machine is coming up and nothing was coming. **The stop
branch had the identical bug**, which the report did not mention.

**A start boots it again** (Bryan's call, 2026-12-10). Real EC2 reports a
failed launch as `terminated` and refuses to start a terminated instance;
Nimbus keeps it `stopped` as a stated divergence, so a stopped instance
that refused to start would be a third state matching neither cloud. The
cause here is usually transient — Docker not running, the image absent —
the stored instance is intact, and a retry that fails again lands in
exactly the state the first failure left. A stop lands on `stopped`.

Two details worth keeping:

- the keys for the retry come off the stored instance
  (`nimbusPublicKeys`, the keys as they were at launch) rather than from
  the key pair again, so a key pair deleted since does not silently
  change who may log in to a machine that is only being switched on;
- a boot that succeeds now **clears** the `stateReason` a previous
  failure left, in the same `store.Update` as the state and the
  container. A running instance still reporting why it once did not start
  is a stale field a client re-reads on every refresh.

Proven live: the retry of a still-broken instance reaches `stopped` with
`Server.InternalError`; a stop reaches `stopped`; and with the cause
removed (the image tag changed to one that works) `start-instances`
brought it to `running` with `stateReason` null and the container's
console reading `nimbus: instance ready`. An ordinary stop/start of a
healthy instance is unchanged.

## Item 2 — starting a failed function again: closed by measurement

Already correct, and that is a result rather than a skipped item.

```
State = Failed, StateReasonCode = InternalError,
StateReason = the docker error verbatim
invoke #1 -> ResourceConflictException "could not be started: ..."
invoke #2 -> the same. No retry. State stays Failed.
             Container kept as `created`, for `docker logs`.
```

Real Lambda does not retry a `Failed` function on invoke either — an
update is what fixes one. Nothing to build.

The asymmetry with item 1 is worth stating: an instance's resting state
in Nimbus is `stopped`, which is startable by definition, whereas a
`Failed` function has no "switch it on" call at all.

## Item 3 — a metadata listener after a `--persist` restart

Dead, and silently.

The address an instance looks for its metadata at is baked into its
container's environment when the container starts
(`AWS_EC2_METADATA_SERVICE_ENDPOINT`, `GCE_METADATA_HOST`,
`AZURE_POD_IDENTITY_AUTHORITY_HOST`), so **the only listener that is any
use to a container that already exists is one on the port it was already
told about**. `vm/reattach.go` said that port "would be a different one"
— true only because nothing recorded it, where SSH has recorded
`nimbusSSHPort` since Milestone 11.

Measured on a debian:12 EC2 instance with an instance profile:

```
before: host listens on *:51551
        container env AWS_EC2_METADATA_SERVICE_ENDPOINT=http://host.docker.internal:51551
        from inside: GET .../iam/security-credentials/ -> "mdrole"
after:  nothing on 51551. SSH re-served on a NEW port (51552).
        from inside: "Network is unreachable".
        The instance reads `running`. Nothing says the credential path is dead.
store:  nimbusSSHPort recorded. No metadata port anywhere.
```

SSH coming back on a *new* port is the giveaway: one mechanism had the
port and the other did not.

`vm.MetadataConfig` is the fix — the shape `SSHConfig` already had, since
the handler and the recorded port both belong to the cloud and reattach
builds its own `Instance`. **All three clouds are wired**, because the
bug is in the shared engine and none should be left worse.

Two things this turned up:

- **A stop/start had the same fault by a third route.** `closeMetadata`
  zeroes the port and `Resume` opened a fresh one the container was never
  told about, so a resumed instance's metadata was dead too. There was no
  moment at which it came back, which is what the old "Leaves out" line
  ("not restored until it next starts") got wrong.
- **A fresh start may still land anywhere**, because its container is
  told where to look afterwards and from whatever port opens; a container
  that already exists may not. That asymmetry is one boolean
  (`allowAnotherPort`), and an injection that always fell back passed
  every other case — so it is the test with teeth.

If the recorded port has been taken in the meantime there is **no**
listener, which is the honest state the old comment described: an
instance cannot be told to look somewhere else.

Proven live: after a `--persist` restart the host listens on the recorded
port again and a request from inside the container returns both the role
name and a real `AccessKeyId`.

## Item 4 — a start in flight when Nimbus stops

Two halves, and the container half was already fine.

```
no --persist: SIGTERM -> process gone in 1s, container REMOVED. No leak.
--persist:    container kept (correct, by design)
              -> after the restart State = Pending, FOR EVER
              -> aws lambda invoke: ServiceException ... EOF, 4 retries
```

**The container is swept by LABEL**, not from the registry
(`funcs.Engine.RemoveOwned` from `aws.Server.shutdownLambdas`), so a
start already past `docker run` is removed whether or not it is
registered. What was left was the resource itself.

And it was worse than merely stuck: **reattach ADOPTS the container**, so
`lambda.Get` is not nil, the Pending gate in `lambda_invoke.go` is never
reached, and the invoke goes to a container that never finished starting.
Settling the state is where that is fixed; a guard around the invoke
would have left the state lying.

### The settle

`internal/aws/restart_interrupted.go` applies Azure's rule
(`internal/azure/restart_interrupted.go`, 2026-12-06) to AWS instances
and functions:

- a container that is up → the work finished (`running` / `Active`);
- one that is stopped or **restarting** → it failed;
- no container at all → it was interrupted before one was made.

Only a transient state is touched (`pending` / `Pending`). A stopped
instance somebody switched off is not a failed create.

A restarting container counts as **not** up: Docker reports one in a
restart loop as `Running` true with `Status` `"restarting"`. `funcs.Found`
gained a `Status` field for that, which `vm.Found` already had.

### The wait

The funcs engine joins run and vm in closing the door and waiting for
starts in flight (`CloseForShutdown`). The window it closes is `docker
run` itself: the sweep finds nothing and the `docker` CLI child outlives
the parent and goes on to create the container — the same thing that
makes an AKS cluster's container appear after its Nimbus has gone. That
window is too narrow to hit on purpose, so it is pinned by a test rather
than claimed as a live measurement. The readiness probe also gives up
once the door is closed, or a container still short of ready would hold
the shutdown for the whole start timeout.

Proven live: a function whose container survives settles to `Active`; one
interrupted before its container existed settles to `Failed` with the
reason, which the invoke then names
(`ResourceConflictException: ... Nimbus restarted while this function was
starting ...`) instead of EOF-retrying; an instance interrupted during its
image pull settles to `stopped` with the reason and — chaining onto item
1 — starts again and reaches `running`.

## Teeth-checks

Twelve injections in all, each grep-verified in effect before the test
ran.

Phase 1 (four): the original early return verbatim; a start that does not
retry; a stop that does not settle; a boot that keeps the stale reason.

Phase 2 (eight): no metadata on adopt; the recorded port ignored; an
adopted instance falling back to another port; reattach adopting without
settling; a container's `Status` ignored; a settle that touches a
non-transient state; a shutdown that does not wait; an ungated `Start`.

**Three injections proved nothing on the first attempt, and the reasons
differ:**

1. One **did not compile** — `if false {` left an unbalanced brace. A
   build failure is indistinguishable from a clean pass if you only read
   the exit status.
2. One **did not introduce the bug**: it inserted the Terminate branch
   *before* the switch, so Start and Stop still fell through to the new
   code. When an injection reports no teeth, ask whether it introduced
   the bug at all before touching the test.
3. Two found **weak assertions of mine** rather than weak code, and these
   are the useful ones:
   - the `Status`-ignored injection passed because my restarting-container
     case set `Running` **false**. The case existed and was toothless; the
     trap is `Running` true with `Status` `"restarting"`, which is exactly
     what Docker reports.
   - the ungated-`Start` injection passed because the start ran on, met
     the closed door in its readiness probe, and discarded what it made —
     the end state was identical. The assertion with teeth is that
     `docker run` was never reached at all (`len(f.Runs) == 0`).

## Found and not fixed

- **GCP settles nothing a restart interrupted.** The same shape, read
  from `internal/gcp/server.go` while measuring the AWS half and *not*
  measured against gcloud — an instance, a Cloud Run service or a Cloud
  Function whose creation a `--persist` restart interrupted keeps its
  transient state for ever. Recorded as a Known limit. With Azure and AWS
  both done, this is a third application of a settled rule rather than a
  decision.
- **`stopping` and `shutting-down` across a restart.** Only `pending` is
  settled, which is the state a create or a start leaves and the one that
  was measured. A stop or terminate interrupted by a restart is a
  different, unmeasured case.
- **A `PackageType: Image` create still demands a zip.** `curl` with
  `Code.ImageUri` alone answers `InvalidParameterValueException: Code must
  contain either ZipFile or S3Bucket and S3Key`; real Lambda would not.
  Noted while building a measurement, not built.

## Notes for whoever is next

- **To make a Lambda whose start fails or hangs**, send `Code.ZipFile`
  *and* `Code.ImageUri` over the wire with `curl`. aws-cli refuses both in
  one `--code` argument, so the API call has to be made directly — and it
  needs an `Authorization: AWS4-HMAC-SHA256 Credential=.../lambda/...`
  header, because `serviceOf` routes on the credential scope. `hello-world`
  exits at once (readiness timeout → `Failed`); `nginx:alpine` listens on
  80 and is probed on 8080, so the start hangs for the whole
  `StartTimeout` — which is `ClusterTimeout`, five minutes, with no flag
  to shorten it.
- **To interrupt a create with no container**, pin an image that is not
  local (`docker image rm` it first) and SIGTERM during the pull.
- **Probing metadata from inside a container**: `debian:12` has neither
  `curl` nor `wget`, so use bash's own `/dev/tcp`. `curl` would be the
  wrong tool anyway — it resolves `*.localhost` itself and bypasses
  `/etc/hosts`.
- A `rm -rf` with a shell variable in the path, in the same command as a
  `docker exec ... -c` script, trips the harness's safety check. Split
  them and use a literal path.
- The ROADMAP's head counts are checked by
  `TestTheRoadmapHeadCountsWhatLaterHolds` in `internal/core`: adding an
  entry without bumping its subsection's count fails there.
- `go test -race` on Windows needs a C toolchain and will not run; CI's
  Linux leg is what covers it.

## What remains

Nothing from this job. The three items above under "Found and not fixed"
are recorded with what was observed, so the next session measures and
builds rather than guessing.

## CI

Read on the SHA that was pushed, which is the rule — `gh run list` shows
several and the `headSha` is what identifies the right one.

> **Run `48615849403` on `c88642c`: completed / success, 30 of 30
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
