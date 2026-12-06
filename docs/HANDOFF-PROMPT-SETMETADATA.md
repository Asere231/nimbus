# Handoff: GCE setMetadata works; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly:

- the main module is stdlib-only;
- real clients are the spec;
- test first, and teeth-check a test by injecting the bug;
- prove with the real client;
- never claim a step passed that was not run.

Then read `docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake
section).

## What was done (2026-12-05, on `main`)

One measured bug: changing a GCE instance's metadata in place failed.

### Measured before

A scratch server on ports 4870-4875 with `--clouds gcp --persist`, the
google provider 6.50.0, and a `google_compute_instance` named `web` with
`metadata` `ssh-keys` and `nimbus-image = nginx:alpine`.

- Changing `ssh-keys` and running `terraform apply` exited 1 with `Error
  updating metadata: googleapi: Error 404: Nimbus does not implement the
  instance verb "setMetadata" yet, notFound`.
- What the provider sent: `POST
  .../zones/us-central1-a/instances/web/setMetadata?alt=json&prettyPrint=false`
  with `{"fingerprint":"gq3z+Ez1PTU=","items":[...]}`. That is EVERY item,
  the unchanged `nimbus-image` included, plus the fingerprint it had just
  read.

### The rule followed

Google's own description, in gcloud's generated `compute_v1` client:

- The call "Sets metadata for the specified instance to the data included
  in the request", so the items are REPLACED, not merged.
- The fingerprint is "essentially a hash of the metadata's contents ...
  used for optimistic locking". It "changes after every request to modify
  or update metadata", and a stale one fails with "412 conditionNotMet".

### Built (`internal/gcp/instance.go`)

- **`setInstanceMetadata`**, routed before the generic instance-verb case.
  - A missing instance answers 404.
  - A missing or stale fingerprint answers 412 `conditionNotMet`, and the
    metadata is left unchanged.
  - Otherwise the items are replaced, and a new fingerprint is derived from
    the instance link and the new items, so it is stable between reads.
  - The check and the write are one `store.Update`, which saves under
    `--persist`.
  - It answers with a DONE `setMetadata` operation.
- **`sameFingerprint` compares the decoded bytes**, not the strings.
  - gcloud 592.0.0 read `a28+4ER7HE8=` and sent `a28-4ER7HE8=`. Its client
    holds the field as bytes and re-encodes it in the URL-safe alphabet.
  - The first version compared strings, so `gcloud compute instances
    add-metadata` got 412. That was found by the real-client proof, not by
    the first tests.
- **Nothing else needed changing.** The SSH login and the instance's
  metadata server read the store on every request, so new keys apply at
  once with no restart.

## Commits

- `c22ad3d` Tests (`internal/gcp/instance_setmetadata_test.go`).
- `69a24b1` The fix.
- `b04514f` Tests: gcloud's URL-safe fingerprint.
- `3ab99bf` The byte comparison.
- `d845a87` Docs:
  - ROADMAP: a Shipped entry, 59 now.
  - ROADMAP: the setMetadata Intake entry removed, so Intake is 12.
  - CHANGELOG Unreleased.
  - CLAUDE.md: one fact.
- This handoff doc.

CI: run 47590511114, on d845a8742bff59d28b503fad010aa91407e10542.
- The first attempt failed only `test (ubuntu-latest)`, on the known flake
  `TestAnAppsFQDNSurvivesARestart` (`TempDir RemoveAll cleanup: ...
  directory not empty`).
- After `gh run rerun --failed`, attempt 2 passed all 30 jobs, and
  `test (macos-latest)` ran 13 steps.

## Proof

### Tests

- `TestSetMetadataReplacesTheItems`: the items are replaced, the operation
  is DONE, the fingerprint changes and is stable between reads, and the
  metadata server answers the new `ssh-keys`.
- `TestSetMetadataRefusesAStaleOrMissingFingerprint`: 412
  `conditionNotMet`, metadata unchanged.
- `TestSetMetadataOnAMissingInstanceIs404`: this passed before the fix,
  and is kept as a guard.
- `TestSetMetadataSurvivesARestart`: a persistent store, reloaded.
- `TestSetMetadataAcceptsAURLSafeFingerprint`: changes the metadata until
  the fingerprint contains `+` or `/`, so the test cannot pass for the
  wrong reason.

### Teeth-checks

Each was run with `-count=1`, and each was caught:

- the verb answers 404 again;
- the items are never stored;
- no fingerprint check;
- a missing fingerprint is accepted;
- the fingerprint never changes;
- merge instead of replace;
- string comparison only;
- an empty fingerprint is accepted.

The first "no fingerprint check" injection did not compile, and that proves
nothing. It was redone as `if false && ...`.

### Checks

`gofmt -l .` was empty, `go vet ./...` was clean, `go test -count=1 ./...`
exited 0, `go test -race ./internal/...` exited 0, and `node --test
'test/ui/*.test.js'` passed 122 of 122.

### Real clients (fixed binary, `--persist`)

| Command | Result |
|---|---|
| `terraform apply` changing `ssh-keys` | `Modifications complete after 0s`, exit 0 |
| `terraform plan -detailed-exitcode` | exit 0 |
| after a `--persist` restart: `terraform plan -detailed-exitcode` | exit 0 (`No changes`) |
| `gcloud compute instances add-metadata web --metadata owner=team-a` | exit 0; the keys were `nimbus-image;owner;ssh-keys` |
| `gcloud compute instances remove-metadata web --keys owner` | exit 0; the keys were `nimbus-image;ssh-keys` |
| a fresh ed25519 key set with `add-metadata --metadata-from-file ssh-keys=keys.txt`, then `ssh` | logged in straight away, no restart |
| `terraform destroy` | `Resources: 3 destroyed.`; no `nimbus-*` container left |

No real bug outside this item was found.

## Out of scope (not built, not measured)

- Every other instance verb (`setLabels`, `setTags`, `setMachineType`
  and the rest). They still answer the "does not implement" 404.
- A changed `startup-script` is not re-run until the next boot.
- A changed `nimbus-image` does not replace the running container.
- No metadata size limit is checked.

## What remains

Each needs Bryan's approval of a written, measured plan before anything is
built, one per session:

- **The in-flight shutdown gap**: container apps, Cloud Run services and
  Cloud Functions still starting when Nimbus shuts down.
- **`az login` as a limited service principal fails under
  `--enforce-iam`**: `GET /subscriptions` is evaluated at scope `/`.
- **The `.default` audience keeps a trailing slash** (`aud:
  "6dae42f8-.../"`; Entra v2 gives the bare GUID).
- **`TestAnAppsFQDNSurvivesARestart` is flaky** (`TempDir RemoveAll
  cleanup: ... directory not empty`). It failed CI's first attempt on
  `d845a87` too.
- **An AKS cluster seen once still `Creating` after a mid-run restart**
  (seen once, not reproduced).
- **A certificate's secret carries no `managed` field** (measured).
- **Three run engine / container apps findings:**
  - `az containerapp logs show` fails with `KeyError: 'name'`. Nimbus
    returns only `managedEnvironmentId`, while az parses
    `properties.environmentId`, and nothing serves the event stream either.
  - A Lambda whose container failed to start stays `Created` after `aws
    lambda delete-function`.
  - `az resource show` without `--api-version` still fails for types
    outside the spec table.
- **An EC2 instance whose start failed reads `stopped` with no reason.**
- **Post-quantum SSH key exchange**, once the module's Go floor reaches
  1.24 (`crypto/mlkem`). Left for last, as Bryan agreed.

No Postgres engine, no WAF, no Fraud decision.

Do not redo finished items:

- blob snapshots and Copy Blob;
- EKS access entries;
- user-delegation SAS;
- rotation policies;
- the SDK harness;
- the global vault name;
- module-call plan refs;
- deployment waiting;
- the container app FQDN and the container app port clash;
- DynamoDB index projections and DynamoDB select-and-paging;
- the GCP role audit;
- instance credentials;
- Lambda execution roles;
- real sshd;
- the instance shutdown leak and the cross-cloud reattach of instances;
- the Azure function-apps shutdown;
- GKE and AKS in-cluster authorization;
- clusters, functions and services cross-adopting;
- the deployment states;
- the storage/blob conditions;
- the Key Vault managed keys;
- the run engine / container apps fix (ports, event stream, provider
  versions);
- the relative `--home`;
- this item.

## Rules that held

- **Lab credentials only.** Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`. AWS key and
  secret `nimbus`.
- **No network at runtime.** No image was pulled. The instance ran
  `nginx:alpine` through the `nimbus-image` metadata key, because the image
  is local.
- **Scratch servers.**
  - Use a scratch `--home` (relative or absolute), after copying
    `nimbus-ca.pem` and `nimbus-ca-key.pem` from `~/.nimbus/certs` into
    `<home>/certs`.
  - Use non-default ports, start from an absolute binary path, stop by PID,
    and pass `--clouds` explicitly.
  - Start with `cd <dir>` on its own line, then `nohup <binary> start ...
    &` and `echo $! > pid`.
  - Check that the stop worked (`kill -0`) before restarting.
- **gcloud against a scratch server.**
  - Use its own `CLOUDSDK_CONFIG` directory.
  - Set `auth/disable_credentials true` and `core/project nimbus-local`.
  - Set `api_endpoint_overrides/compute
    http://localhost:<gcp-port>/compute/v1/`.
  - `--log-http` shows exactly what gcloud sends, and that is how the
    URL-safe fingerprint was found.
- **az against a scratch server.**
  - `export AZURE_CONFIG_DIR=<scratch>/azcfg` and
    `REQUESTS_CA_BUNDLE=<home>/certs/nimbus-ca.pem`.
  - Run `nimbus az register --home <home> --azure-port <port> --run`.
  - Then `az login --service-principal -u
    00000000-0000-0000-0000-000000000002 -p nimbus --tenant
    00000000-0000-0000-0000-000000000001 --allow-no-subscriptions`.
- **Shell.** The tool shell is zsh, which does not word-split variables, so
  put multi-argument commands in a file and run them under `bash`. Python
  with nested quotes is safer as a file. macOS `sed` has no `\b`; use
  `perl -pi -e` or Python.
- **Teeth-checks.**
  - Copy the file aside and restore it. Never use `git checkout`, which
    would discard uncommitted work.
  - Run with `-count=1`: a cached `ok` proves nothing.
  - An injection that does not compile proves nothing either.
- **Docs.**
  - Run `go test ./internal/core/`, which holds
    `TestTheRoadmapHeadCountsWhatLaterHolds`, before committing docs.
  - Do not end a check with `| tail` before `&& git commit`, because the
    pipe hides the failure.
  - Write only what was measured. A number from documentation you did not
    check stays out.
- **CI.**
  - Wait with an until-loop under the 10-minute tool timeout, or with
    `run_in_background`.
  - `gh run list --commit` needs the FULL sha.
  - A bare `sleep N` followed by more commands is refused by the tool.
  - `terraform azure-functions` has a known timer race, and
    `TestAnAppsFQDNSurvivesARestart` is a known flake. Rerun both
    (`gh run rerun <id> --failed`) before changing code.
- **Git.** Never stash, reset or switch branches. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
