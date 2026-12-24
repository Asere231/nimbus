# Structural limitations

What Nimbus **cannot** do, as distinct from what it has not done yet.

A limitation is structural when closing it would mean breaking one of the
project's own rules, or when the host simply will not allow it. Everything
else — however large — is work, and lives in
[ROADMAP.md](ROADMAP.md) under "Later".

Each entry says whether the claim is **measured** (with what, and where)
or **reasoned**, and whether it varies by operating system or CPU
architecture. Where a limitation is platform-specific the comparison is
the point: a server certificate's validity span is rejected by macOS and
nowhere else, and a case-insensitive filesystem changes what an object
key can safely be written as.

The first example this paragraph used to give was Azure Functions, "not
at all on the Mac most people now buy" — which has since stopped being
true, two paragraphs above the line telling you to read a "cannot" here
sceptically. It is left described in place rather than deleted, because
the entry that expires is the genre this file is about.

> **Read a "cannot" here sceptically, including ours.** Five claims in
> `ROADMAP.md` turned out to be false in a single audit, all of the same
> shape: a limitation written in the present tense and then shipped, or
> an absent Go *package* read as an absent *capability*. The last section
> of this file lists them, because the genre of mistake is worth knowing.

---

## Varies by platform or architecture

### Azure Functions run under emulation on Apple Silicon — and once did not

| Host | Works |
|---|---|
| Linux amd64, Windows amd64, Intel Mac | yes |
| Apple Silicon (arm64) | yes, emulated |

Microsoft still publishes the Functions host for **linux/amd64 only**.
It and the App Service images below are the ones Nimbus pulls without an
arm64 build, where `rancher/k3s`,
`public.ecr.aws/lambda/*`, `nginx`, `debian`, `registry` and `python` all
have one. Nimbus falls back to `--platform linux/amd64` so the pull and
the build succeed.

What changed is that the emulated host now *works*. Measured on macOS 27,
Docker Desktop 4.98.0, image digest `sha256:440baf2374e3`: the
`azure-functions` example applies, the HTTP trigger answers, a **timer**
trigger fires on schedule (which additionally exercises the blob lease
its singleton lock needs), `terraform plan` comes back clean and the
destroy leaves no container and no image.

Milestone 21 measured the opposite on this same hardware — the script
host faulted and served 503 indefinitely, under QEMU *and* under Rosetta
— and that was not image drift at the time: CI passed the identical
digest on amd64 two days before. The image has since changed
(`sha256:5ba1aed559fb` then, `sha256:440baf2374e3` now), so the fix is
Microsoft's rather than ours.

Being emulated, it is slower than native and the arm64 story depends on
an image Nimbus does not control, so this stays in the "varies by
platform" list rather than moving out of it. An amd64 host remains the
configuration CI exercises on every push.

### Azure web apps with code run under emulation too

Microsoft publishes the App Service images for **linux/amd64 only** as well.
Measured on 2026-12-12 on an Apple Silicon Mac: Python 3.11, Node 22 and
.NET 8 all run emulated, and an app answers 25 to 40 seconds after each
deploy or setting change.

### Server certificates must be short-lived, because of macOS

macOS rejects a server certificate whose validity **span** is too long,
with `x509: "localhost" certificate is not standards compliant` — a
message that never mentions dates. Measured on macOS 27: a 824-day span
passes, 825 fails. Linux and Windows impose no such limit.

Nimbus issues 397 days everywhere rather than branching, which is under
Apple's documented 398. The consequence is a yearly reissue; `EnsureCerts`
does it automatically within 30 days of expiry and keeps the CA, so no
re-trust is needed.

### A case-insensitive filesystem decides how object keys are stored

| Filesystem | Case-sensitive |
|---|---|
| APFS (macOS), NTFS (Windows) | **no** |
| ext4 / xfs (Linux) | yes |

Measured on this disk: writing `Case.txt` and `case.txt` leaves **one**
file. So two S3 or blob keys differing only in case would collide, and
they failed *differently* in the two stores — S3 listed a key that 404'd
while the key that worked was not listed; the blob store returned the
same content under both names. Loss on one side, silent corruption on the
other, and only the Linux CI leg was ever immune.

`internal/fsname` percent-encodes anything that is not a lowercase
letter, digit, `-`, `_` or `.`, which makes the encoding injective and
case-comparison equivalent to exact comparison. It is load-bearing on two
of the three platforms, not overhead.

### Windows has no executable bit

A file mode on Windows drives only the read-only flag, so an unpacked
Lambda `bootstrap` comes out `-rw-rw-rw-` however it was written.
Measured here on macOS for contrast: `chmod 755` yields `-rwxr-xr-x`.

Nothing is lost, because the bit matters inside the Linux container that
runs the handler — but an assertion about it is skipped on Windows rather
than weakened everywhere.

### `host.docker.internal` is a Docker Desktop convenience

| Runtime | Address |
|---|---|
| Docker Desktop (macOS, Windows) | `192.168.65.254` |
| Docker Engine (Linux) | the bridge gateway, usually `172.17.0.1` |

It does not exist at all on Engine without
`--add-host host.docker.internal:host-gateway`, which Nimbus passes on
**every** container unconditionally — a per-cloud opt-in is exactly what
left the EKS and GKE jobs red for three milestones. Both addresses are
measured, which is why the test compares the alias against whatever
`host.docker.internal` resolves to rather than against a literal.

Needs Docker 20.10+ for `host-gateway`.

### A bind mount's ownership is enforced only on Linux

Docker Desktop presents a bind mount permissively; Linux enforces Unix
ownership. So a Python handler's `__pycache__`, written as root inside the
container, could not be unlinked by the ordinary user Nimbus runs as — and
redeploying the same function failed. Invisible on macOS and Windows, and
invisible to CI because no job had ever deployed the same function twice.
Proven both ways by running the test binary under WSL.

Fixed by mounting `/var/task` read-only, which is what real Lambda does.

### Windows blocks unsigned binaries, unpredictably

Smart App Control is on by default on Windows 11 Home and blocked `go
test` binaries out of the build cache, then one package's tests, then
`nimbus.exe` itself. Rebuilding, renaming, relocating, changing build
flags and `Unblock-File` all failed; there is no exclusion mechanism. The
only remedy is turning it off, which Windows cannot undo without a reset.
Nothing in this repo can fix it.

---

## Universal — the same on every platform

### There is no hypervisor, so an instance is a container

No kernel of its own, no block device, no systemd, no cloud-init, no
guest agent. Instance types are recorded and nothing limits CPU or memory
to match: a `t3.micro` has whatever the machine has. There are no EBS
volumes, managed disks or persistent disks — the root filesystem is the
container's, and it survives a stop/start, which is as far as it goes.

Running real VMs would mean depending on an external hypervisor and a
different project. Reasoned, not measured.

### The metadata service cannot live at `169.254.169.254`

**Two independent blockers, and they are different errors.** Measured on
macOS 27:

```
169.254.169.254:80     bind: can't assign requested address   (EADDRNOTAVAIL)
169.254.169.254:8080   bind: can't assign requested address   (EADDRNOTAVAIL)
127.0.0.1:80           bind: permission denied                (EACCES)
127.0.0.1:8080         bound ok
```

The address is assigned to no interface, so the bind fails whatever the
port; and port 80 is privileged, so it fails even on an address that *is*
local. Assigning the address (`ifconfig lo0 alias` on macOS, `ip addr
add` on Linux, `netsh` on Windows) needs root on all three, and then port
80 needs root again.

From **inside a container** the address is not local either: measured,
it is not in the container's namespace, and a request routes to the
default gateway and comes back `Connection refused` — so the obstacle is
not routing, it is the same bind problem one layer out. On real EC2 and
GCE the address is served by the hypervisor and routed into the instance.
There is no hypervisor here to do it.

Nimbus serves each instance's metadata on its own ordinary port instead
and tells the container where through `AWS_EC2_METADATA_SERVICE_ENDPOINT`
(a full URL) and `GCE_METADATA_HOST` (host:port, no scheme), which the
SDKs read, and on Azure through `AZURE_POD_IDENTITY_AUTHORITY_HOST`,
which msal and azure-identity read in place of the address (only Azure's
identity token path is served there; the rest of a VM's details are
`NIMBUS_VM_*` environment variables). **Code written against the literal
address cannot work.**

### A mid-apply restart fails the apply

Terraform polls while the port is closed; azurerm reports
`unimplemented polling status "Unknown"`. The request never arrives, so
nothing Nimbus returns can change it. Surviving it would mean holding the
listener open across a restart.

Worth knowing: the **aws** provider does not fail fast — it retries, so an
apply interrupted by a restart can complete once Nimbus is back. Measured
by killing the process seven seconds into an apply.

### A remote build is the one thing an offline emulator cannot have

Real Cloud Functions and real Azure Functions install
`requirements.txt` during a build on the provider's infrastructure. Nimbus
has no network, so a source archive must **carry** its dependencies,
installed by one documented `pip install --target` step. Cloud Build is
not emulated at all: images are built with the local Docker daemon, so
there is no build to submit or poll.

A deploy with no vendored dependencies is **refused**, rather than
accepted so that every invocation fails on an import.

An Azure **web app** can be built, offline. App Service does not build a zip
unless it is told to, so a zip without its packages is deployed, and the
app's own import error is the deploy's result. Asked to build
(`SCM_DO_BUILD_DURING_DEPLOYMENT=true`, which `az webapp up` also sets),
Nimbus runs pip, npm or dotnet in a container with no network, against the
packages in `~/.nimbus/packages`. One that is not there fails the deploy.

### Only a storage queue starts an event-driven job

A Container Apps job with an `azure-queue` scale rule is started by the
messages in a Nimbus queue. A job with any other KEDA scaler is stored, plans
clean and is never started by its events, and the activity feed says so once.
Most of them read a service that is not here. Service Bus and Event Hubs are
here since 2026-12-23, and their scalers are not built.

A container app scales by HTTP, `azure-queue` and `cron` rules. One with any
other rule keeps at least one replica and says so, in the feed and in its
system log.

### An EKS Fargate profile is one node, and an add-on is one version

In EKS each Fargate pod gets a node made for it. Here a profile has one node,
tainted as Fargate's are, and all its pods share it. CoreDNS, metrics-server,
kube-proxy and the VPC CNI are the add-ons, because a k3s cluster really has
what they do; each has the one version k3s carries. Any other needs an image
and an AWS service that are not here, and is refused by name.

### One Lambda function is one container

AWS starts another copy of a function for a second call at the same moment.
Here the second call waits for the first, because AWS's runtime emulator takes
one at a time and exits when it is given two. A slow function is slower under
concurrent calls than it would be in AWS.

### Nothing is ever sent to a person

An Azure Monitor action group's email, text message, voice call and push
notification are **never sent**, and neither is a webhook on a host that is not
Nimbus's: each would leave this machine. The alert fires, is listed and has a
history, webhooks and functions on a `*.nimbus.localhost` name are called, and
the activity feed names each receiver that was not. A Key Vault certificate
policy's `EmailContacts` is the same.

### A messaging namespace is one process on two ports

Service Bus and Event Hubs clients connect to port **5671** whatever a
connection string says, and MQTT clients to **8883**, so those are the ports
Nimbus takes, and only while a namespace needs them. A create that cannot have
its port fails and names it. `--azure-amqp-port` and `--azure-mqtt-port` change
them, for clients that can be told another one; AMQP and MQTT are also served
inside a WebSocket on Nimbus's own Azure port. What needs a second region, a
network or Microsoft's hardware is refused by name: geo-recovery, private
endpoints, dedicated clusters, custom domains, customer-managed keys.

### `gcloud auth login` needs a browser and real Google

It is an interactive OAuth flow against Google's own authorization server.
`gcloud auth activate-service-account --key-file` is the offline path, and
it works against Nimbus because a service-account key file names its own
`token_uri` — see `examples/terraform/gcp-oauth`. Worse on a headless
Linux host, where there is no browser to open at all.

### Three cryptographic primitives are genuinely absent

All platform-independent, since this is pure Go. Verified with
`go list std` on Go 1.27:

| Needed for | Primitive | In stdlib |
|---|---|---|
| `registry:2` htpasswd auth | bcrypt (and Blowfish beneath it) | no |
| Key Vault's P-256K curve | secp256k1 | no |
| Reading an arbitrary PKCS#12 | the legacy PKCS#12 KDF, RC2-40 | no |

Each is implementable from scratch in principle — they are algorithms,
not syscalls — but each means hand-writing cryptography, which is a
different kind of risk from hand-writing a protocol. Note the first does
not block the *feature*: `REGISTRY_AUTH=token` verifies RS256 JWTs, which
`crypto/rsa` and `crypto/x509` cover entirely.

And note what is NOT on this list. **Writing** a modern PKCS#12 is
stdlib-only — `crypto/pbkdf2` (Go 1.24), `crypto/aes`, `crypto/des`,
`encoding/asn1`, `crypto/x509` — so encoding and decoding are not
symmetric. An **SSH server** is stdlib-only too, and it exists:
`internal/sshd` (2026-12-04) uses `crypto/ecdh` for X25519,
`crypto/ed25519` for the host key, `crypto/aes` with `crypto/cipher` for
AES-CTR and AES-GCM, and `crypto/hmac` with `crypto/sha256` for the MAC,
and OpenSSH 10.3 connects to it with its defaults, the post-quantum key
exchange included (`crypto/mlkem`).

### Nothing authenticates a caller's genuineness, by design

The credential IS the claim of identity on the control plane. So
`--enforce-iam` answers "would these permissions work", never "is this
caller genuine", and a SigV4 signature is never verified — a local
emulator rejecting one could only ever be reporting a clock skew.

The deliberate exceptions, where a signature really decides, are the ones
where Nimbus itself issued the key. Among them: Azure storage's **Shared
Key** and **SAS**, a Log Analytics **Data Collector** upload, the deadline in
an AWS **session token**, an AWS **projected service-account token** (IRSA),
a **GCP service-account assertion**, and a **GCS signed URL**. A workload
identity provider's token is checked too, against the keys the provider was given. The asymmetry is the rule: an emulator can honestly
check what it issued and nothing else — which is why an **S3 presigned
URL**'s signature is NOT checked, only its expiry. It is HMAC'd with a
secret access key Nimbus holds no copy of, so there is nothing to
recompute against; its GCS counterpart is RSA-signed with a key Nimbus
minted, so it is verified in full. One feature, two answers, decided
entirely by which half of the key the emulator has.

### Certificate rotation has never been observed

`EnsureCerts` reissues the leaf within 30 days of expiry and keeps the
trusted CA. Tested by deleting the leaf; never by waiting a year. There is
no clock seam to fake it through, which is why this is recorded rather
than asserted to work.

---

## Claims that were wrong

Kept because the genre matters more than the individual errors. Every one
survived because nothing failed when it was false.

| Claim | Reality |
|---|---|
| "EKS has no OIDC provider" | Milestone 25 built one. The entry was that milestone's own planning note, left in the present tense |
| "No cloud mints instance credentials" | Milestone 26 made GCP's metadata server mint both an access token and an ID token |
| "A CloudWatch `%regex%` cannot be served honestly, because Go accepts more than CloudWatch does" | True of handing the expression to Go unread. AWS's page lists everything its dialect has, so it is read against that list first and refused where CloudWatch refuses. Built 2026-12-23 |
| "Azure storage's data plane cannot be enforced" | A SAS is verified in full. The narrower claim that replaced it was wrong too; next row |
| "Azure storage's RBAC `dataActions` cannot be enforced" | Shared Key carries no principal, and the blob data plane also takes an Entra bearer token, which does. Measured 2026-12-18 under `--enforce-iam`: a token with no role read, wrote and deleted a blob. Enforced since 2026-12-19, with Shared Key untouched |
| "No page states the rotation minimums or the premium snapshot cap" | Microsoft's pages state both (read 2026-12-18): seven days, and 100 snapshots per page blob. They were Known limits for want of a number, and both are enforced since 2026-12-19 |
| "`az` has no command for Key Vault's random bytes" | It has one, `az keyvault key random --hsm-name`, for a Managed HSM alone. The search had been for another name. Nimbus has no Managed HSM, so the limit stands and its reason was wrong |
| "No client here emits a V2 signed URL, so Cloud Storage signs GOOG4 only" | Google's own `google-cloud-storage` library signs version 2 unless told otherwise; only gcloud had been asked. Both are verified since 2026-12-24 |
| "The stdlib has no PKCS#12 encoder" | True of the package, wrong about the consequence: every primitive is present |
| "A Cloud Run tag cannot have a hostname, because the GCP port has no DNS" | Nested `*.localhost` names resolve to this machine with nothing installed, which this project had measured long before. Built 2026-12-24 |
| "Nimbus cannot implement an SSH server" | Every primitive is present; `internal/sshd` was built on them (2026-12-04) |
| "Still unfixed: `operations/{op}/wait` gives `compute.wait.create`, and a bucket's `/iam` gives `storage.iam.list`" | Both were fixed on 2026-12-11, a day after the note was written, and CLAUDE.md said otherwise for five days |
| "The stdlib lacks post-quantum key exchange at this module's Go floor, so OpenSSH warns" | True at Go 1.22. The floor moved to 1.24 on 2026-12-08 for exactly this, `mlkem768x25519-sha256` was built, and the warning is gone. This file went on saying otherwise for two weeks |

Three shapes, all avoidable:

- **A limitation written in the present tense and then shipped.** The fix
  is to keep measurements as dated records — in `CLAUDE.md` and the
  milestone prompts — and to let a test carry anything a test can carry.
- **An absent *package* read as an absent *capability*.** `go list std`
  answers the first question. Only reading the algorithm answers the
  second.
- **A reason true of one mechanism read as true of the whole surface.**
  Shared Key has no principal; storage's data plane has other ways in.
