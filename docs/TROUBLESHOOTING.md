# Troubleshooting

Symptoms, in the words the tool actually prints. Most entries here are cases
where the error names the wrong cause, which is why they are worth writing
down.

The first thing to try in any case: open <http://localhost:4700>, turn on
**"show all API calls"**, and watch the activity feed while you reproduce
it. Nimbus flags 4xx and 5xx responses and calls it does not implement, so
the feed usually names the problem directly.

- [Certificates and TLS](#certificates-and-tls)
- [Windows](#windows)
- [Docker](#docker)
- [Terraform](#terraform)
- [CLIs](#clis)
- [Persistence](#persistence)

---

## Certificates and TLS

### `x509: certificate signed by unknown authority`

The CA is not trusted by whatever is making the request. Run `nimbus cert`
and follow what it prints.

On **Windows** this is the likely cause even if you set `SSL_CERT_FILE`: Go's
own HTTP client honours that variable, but the **Terraform azurerm provider
does not**, so the certificate must be in the Windows store.

On **macOS** the keychain is the mechanism, and `SSL_CERT_FILE` does not
rescue an untrusted CA either: Go there verifies through the system
keychain. Measured in Milestone 28 with a fresh CA in a scratch `--home`
and `SSL_CERT_FILE` pointing at it -- azurerm still failed `x509:
certificate signed by unknown authority` reading the metadata document, and
applied the moment the keychain-trusted CA was used instead. So trust it
with `nimbus cert`, and reuse that CA rather than generating new ones.

On **Linux**, `SSL_CERT_FILE=~/.nimbus/certs/nimbus-ca.pem` works
per-command -- it is what CI's jobs use. Note it *replaces* the system roots
rather than adding to them, so keep it to the one shell.

### `curl: (60) schannel: the revocation status is unknown`

Windows' bundled `curl` uses schannel, which refuses any certificate whose
revocation it cannot check — and a local CA has no CRL or OCSP to check,
ever. `--cacert` does not help.

```bash
curl --ssl-no-revoke https://localhost:4701/...
```

### `x509: "localhost" certificate is not standards compliant` (macOS)

A server certificate whose validity *span* is too long. Apple caps it; Nimbus
issues for 397 days, under the documented 398. If you see this, delete
`~/.nimbus/certs` and run `nimbus cert` again.

### `az` fails with an SSL error immediately

`az cloud register` fetches the metadata document over TLS as its very first
act, so the CA has to be trusted *before* that command. Use
`nimbus az register --run`, which sets `REQUESTS_CA_BUNDLE` on each child
process.

### `az` complains about being behind a proxy

MSAL validates an unknown authority against the real
`login.microsoftonline.com`. `nimbus az register` sets
`az config set core.instance_discovery=false`, which turns that off — the
switch Azure Stack uses. If you registered the cloud by hand, set it
yourself.

## Windows

### `An Application Control policy has blocked this file`

**Smart App Control.** It blocks unsigned binaries by reputation, which
includes freshly built Go binaries — `go run`, `go test` and eventually
`nimbus.exe` itself. There is no exclusion mechanism, and renaming,
relocating, changing build flags and `Unblock-File` all fail.

The only remedy is turning it off: **Settings → Privacy & security → Windows
Security → App & browser control → Smart App Control → Off**. This is
permanent — Windows cannot re-enable it without a full reset.

### "The specified log group does not exist" (but it does)

**Git Bash path conversion.** MSYS rewrites any argument shaped like a Unix
path, so `--log-group-name /aws/lambda/x` arrives as
`C:/Program Files/Git/aws/lambda/x`. The same hits `docker exec … /var/task`.

```bash
MSYS_NO_PATHCONV=1 aws logs describe-log-streams --log-group-name /aws/lambda/x
```

PowerShell never has this problem, and is the better shell for Nimbus on
Windows generally.

### `Python was not found; run without arguments to install from the Microsoft Store`

Running `gcloud` from Git Bash. The SDK's bash wrapper looks for `python` on
PATH and finds Windows' Store stub, which is a redirector rather than an
interpreter. Use **`gcloud.cmd`**, or set `CLOUDSDK_PYTHON` to the SDK's
bundled interpreter. PowerShell and cmd are unaffected.

### `kubectl` says `exec: executable aws failed with exit code 253`

The kubeconfig shells out to `aws eks get-token` on every call, so the AWS
credentials and region must be set in the shell running **`kubectl`**, not
just the one that ran `update-kubeconfig`.

### A `terraform init` modifies four lock files

Expected once: the lock files gain a `windows_amd64` hash. Commit it or
discard it; it recurs only if the hashes are removed.

## Azure Functions

### `MissingDependencies: this function app has no vendored dependencies`

Exactly what it says, and deliberate. The Functions host image ships the
host and the Python worker but not `azure-functions`, so an app whose
dependencies are not in the zip fails on `import azure.functions` at every
single invocation. Real Azure installs your `requirements.txt` at deploy
time with a remote build; that needs the network, which Nimbus will not
use.

```bash
pip install --target handler/.python_packages/lib/site-packages \
  -r handler/requirements.txt
terraform apply
```

Refusing at the apply is the point: failing where you are looking beats
failing at the first call, in a message that mentions neither the
deployment nor the fix.

### `UnsupportedRuntime: Nimbus has no Functions host image for …`

Python 3.11 only, so far. Each runtime and version is its own host image
of about 1.5 GB, so they are added one at a time, and an unknown stack is
refused rather than run on the nearest one — a function app silently
running on a different Python minor would fail at import time for reasons
nothing in the apply mentions.

### A function app's logs are not in Log Analytics

They are in the container's console, which is where a function app's
output lives here:

```bash
docker logs "$(docker ps -qf label=nimbus.role=functionapp)"
```

Real Azure routes function logs through **Application Insights**, which
Nimbus does not model, so there is no workspace for them to reach. The
console carries both your own `print` and the host's
`Executed 'Functions.hello' (Succeeded, …)` record of each call. A
Container App's console *does* reach a workspace — that is a different
mechanism (`appLogsConfiguration` on its environment), not an
inconsistency.

### A web app answers 503 `SiteNotServing`

Its code is deployed and did not start. The message carries the reason and
the last lines the app printed; the rest is in the container, which is kept:

```bash
docker logs "$(docker ps -aqf label=nimbus.service=YOUR-APP)"
```

`No module named …` means the package is not in the zip. App Service does not
install packages for a zip deploy, so they go beside the code:

```bash
pip install --target . -r requirements.txt
```

A package with compiled parts must be the build for Linux on amd64 and for
the site's Python version, whatever machine pip runs on.

### A web app's build cannot find a package

With `SCM_DO_BUILD_DURING_DEPLOYMENT=true`, or `az webapp up`, the app is
built with no network, from the packages in `~/.nimbus/packages` (under
`--home`, if you use it). The deploy's message names the one that is
missing. Put it there once, while online, from the app's directory:

```bash
pip download -d ~/.nimbus/packages/pip --platform manylinux2014_x86_64 --python-version 3.11 --only-binary=:all: -r requirements.txt
```

```bash
npm install --cache ~/.nimbus/packages/npm --os=linux --cpu=x64 --libc=glibc
```

```bash
docker run --rm -v "$PWD":/src:ro -v ~/.nimbus/packages/nuget:/packages mcr.microsoft.com/dotnet/sdk:8.0 sh -c 'cp -R /src /b && cd /b && dotnet restore --packages /packages'
```

Use the site's own Python version. The platform matters: the build runs on
Linux, whatever your machine is.

### An event-driven job does not start

Look at the activity feed, with "show all API calls" on. It says once why a
job cannot be started by its events: the queue is not there, the key in the
secret is wrong, the job does not hold the identity, or the scale rule is not
`azure-queue`. With nothing said, wait for one polling interval; it is 30
seconds unless the job sets `pollingInterval`.

### `Deployment status endpoint https://localhost:4701subscriptions/…`

`az webapp deploy` printed this and gave up following the deployment, which
itself worked. az was registered with a Resource Manager endpoint that does
not end in a slash. `nimbus az register` adds it now; for a cloud registered
before that:

```bash
az cloud update -n nimbus --endpoint-resource-manager https://localhost:4701/
```

### The first apply takes minutes

The host image is about 1.5 GB and Nimbus builds an image per deployment
on top of it. Pull it once while online and the apply is seconds:

```bash
docker pull mcr.microsoft.com/azure-functions/python:4-python3.11
```

The build itself needs no network — a local base image plus a `COPY` —
which is why Nimbus pulls the base through its ordinary path first rather
than letting `docker build` reach a registry.

### Azure Functions on an Apple Silicon Mac

**It works, emulated.** Microsoft publishes the Functions host image for
`linux/amd64` only, as it does App Service's, so Nimbus falls back to `--platform linux/amd64` and the pull, the build
and the run all succeed under emulation.

Measured on macOS 27, Docker Desktop 4.98.0, image digest
`sha256:440baf2374e3`: the `azure-functions` example applies, the HTTP
trigger answers, the timer trigger fires on schedule, the plan afterwards
is clean and the destroy leaves no container and no image. Expect it to
be slower than native.

**If you are on this page because it is serving 503 for ever**, that was
the behaviour until recently and the cause was the image. Milestone 21
measured the script host faulting on this same hardware under QEMU
(`1 functions loaded` → `Did not find functions with language [python]`)
and under Rosetta (`0 functions loaded` → `WorkerConfig for runtime:
python not found`), both fatal and both stuck at 503 — and it was not
image drift at the time, since CI passed the identical digest on amd64
two days before. The image has changed since
(`sha256:5ba1aed559fb` → `sha256:440baf2374e3`). So:

```bash
docker pull mcr.microsoft.com/azure-functions/python:4-python3.11
```

and try again. If it still sits at 503 on a current image, the fallback
is an amd64 machine; CI runs this example on `ubuntu-latest` every push.
Do not spend time on Rosetta — it was tried properly (installed, Docker
restarted, `UseVirtualizationFrameworkRosetta: true` confirmed) and it
only changed the failure rather than removing it.

### A `*.localhost` address fails from inside a container, but only with curl

`curl` implements RFC 6761 itself: it resolves **any** `*.localhost` name
straight to loopback without asking the resolver, so it ignores the
`/etc/hosts` entries Nimbus adds for Azure data-plane hostnames. Inside a
container that looks like the alias is broken:

```
* connect to ::1 port 4701 failed: Connection refused
```

while `getent ahosts acct.blob.storage.nimbus.localhost` plainly returns
the gateway address. It is curl, not the alias, and not libc — measured
the same on glibc and musl. Python, Node and Go use `getaddrinfo` and
reach it normally. **Probe with a real client rather than curl**, or ask
curl for the address explicitly with `--resolve`.

## The page

### The 3D view is slow on a Windows laptop with two graphics cards

Chrome on Windows draws every page with the power-saving card, whatever the page asks for.
Nimbus does ask for the strong one, in 3D and in 2D, and on Windows Chrome ignores it.
Windows has the setting:

1. Open **Settings > System > Display > Graphics**.
2. Find **Google Chrome** in the list, or add `C:\Program Files\Google\Chrome\Application\chrome.exe`.
3. Open its **Options**, choose **High performance**, and save.
4. Close every Chrome window and open Chrome again.

`chrome://gpu` then names the strong card at `GL_RENDERER`. It uses more battery, and it is for
all of Chrome. Measured on a Radeon and RTX 3060 laptop with 1,033 resources, 1920 by 950 at
100% scaling: 45 to 75 frames a second on the Radeon and 122 to 145 on the RTX. The Radeon is
enough for a map that moves smoothly, so this is a choice and not a repair.

## Docker

### `docker is not available`

Nimbus needs a running daemon for anything container-backed. Everything else
keeps working — control planes, storage data planes, IAM, the visualizer.

### A cluster you just created answers 401

`kubectl` saying *"You must be logged in to the server"* rather than a
connection error means the API server is up and could not reach the token
webhook. On Docker Engine (Linux), `host.docker.internal` does not exist;
Nimbus passes `--add-host host.docker.internal:host-gateway` on every
container, which needs **Docker 20.10+**.

### Code in a container cannot reach Azure: `Connection refused`

Azure's data plane is addressed by hostname, and nested `*.localhost`
resolves to `127.0.0.1` — which inside a container is the container:

```
stxcloudnimbus.blob.storage.nimbus.localhost -> 127.0.0.1
URLError [Errno 111] Connection refused
```

Nimbus aliases every addressable data-plane name into the containers it
starts, so this means one of two things.

**The resource was created after the container started.** `--add-host` is
a start-time flag, so a container only resolves what existed when it ran.
Usually this fixes itself, because a workload that uses a storage account
references it and Terraform therefore creates it first; if your config does
not reference it, add a `depends_on` or replace the container
(`terraform apply -replace=…`).

**Or it is a Kubernetes pod**, which gets none of it: kubelet generates
each pod's `/etc/hosts`, so the node's aliases never reach it. Use
`hostAliases` and mount the CA — [CROSS-CLOUD.md](CROSS-CLOUD.md#from-a-kubernetes-pod)
has the manifest.

### A container is still running after `terraform destroy`

Should not happen any more; every engine is adopted on startup, so a delete
can always find its container. If you hit it, clean up with:

```bash
docker rm -f $(docker ps -aq --filter "name=nimbus-")
```

### An apply sits in `CREATING` for minutes and then fails

Usually an image pull on a slow connection. Pre-pull while online:

```bash
docker pull public.ecr.aws/lambda/python:3.12
docker pull rancher/k3s:v1.34.12-k3s1
```

## Terraform

### A plan is never clean — the same change every time

Nimbus is echoing a field differently from the way it was sent. This is a
bug; please report it with the resource type and the diff. A clean
`terraform plan -detailed-exitcode` returning 0 is the project's own bar for
every example.

### `Planning failed` after revoking a permission

Expected, and real clouds behave identically. The apply that would restore
the permission refreshes first, and the refresh is what fails. Use
`terraform plan -refresh=false`.

### An apply fails naming the provider block, not a resource

With `--enforce-iam`, azurerm populates a resource-provider cache when the
provider *configures*, before any resource exists — and
`resource_provider_registrations = "none"` does not skip it. A principal
with no roles fails there. Grant it a role in a separate root module applied
first.

### Resource-group creates take ~20 seconds, deletes 10

Client-side waits inside the azurerm provider, not Nimbus. Nothing Nimbus
returns changes them.

## CLIs

### Python's `BlobClient.from_blob_url` answers 403, or writes to the wrong blob

`SAS signature did not match`, and the string-to-sign in the message holds the
container twice: `/blob/{account}/docs/docs/a.txt`. The SDK sent that path.
`from_blob_url` (azure-storage-blob 12.31.1, `_from_blob_url` in
`_blob_client_helpers.py`) takes any hostname containing `localhost` for the
Azurite emulator, whose URLs begin with an account name, and Nimbus's hostnames
end in `nimbus.localhost`. Against real Azure the same call is right.

Only a blob directly in its container is affected. `docs/d1/b.txt` goes out
correctly.

**With a SAS for the whole container nothing fails.** The token covers the
wrong path too, so an upload succeeds and makes a blob called `docs/a.txt`
inside `docs`, while `a.txt` keeps its old bytes. A read answers `BlobNotFound`.

Nimbus cannot correct it: `/docs/docs/a.txt` is also the address of a real blob
of that name. Build the client from its parts instead:

```python
BlobClient("https://acct.blob.storage.nimbus.localhost:4701", "docs", "a.txt", credential=sas)
```

The JavaScript SDK, and the Python SDK's `from_container_url`, `from_queue_url`,
`from_share_url`, `from_file_url`, `from_directory_url` and `from_table_url`
all build the right URL (measured 2026-12-23).

### `An error occurred (Unknown) when calling the … operation`

The AWS CLI could not parse the error document. That is a Nimbus bug — the
three AWS error envelopes are genuinely different documents. Please report
it with the command.

### `Invalid base64: "{"id":"1"}"` from `aws lambda invoke`

aws-cli v2 reads an inline `--payload` as base64. Use a file, which both
versions read verbatim:

```bash
printf '{"id":"1"}' > payload.json
aws lambda invoke --function-name f --payload fileb://payload.json out.json
```

### `gcloud` warns about "universe domain" on every command

Expected noise from endpoint overrides. Everything works through it.

### A `gcloud` command says Nimbus does not implement a collection

A genuine gap — that is the error Nimbus gives for an API it has not
modelled. Please report the exact command; the activity feed will show the
path it asked for.

## Persistence

### State vanished after a restart

Without `--persist` everything is in memory by design. With it, state is
under `~/.nimbus/data`.

### `nimbus: s3: ignoring 2 files under … that Nimbus did not write`

Exactly what it says, and not an error. A store reads its state off disk at
startup and skips anything it cannot account for, rather than refusing to
start over a file nobody asked about. The line is there so that a file which
is genuinely not being served does not look like one that was never uploaded
— which is how it read before, because the skip was silent.

It is one line per store, counted rather than listed, and nothing is printed
when everything is accounted for. If you did not put the files there
yourself, they are most likely leftovers from before v0.18.1 (below), and
deleting them is safe.

### A store written before v0.18.1 has odd leftovers

Object names are now encoded before becoming filenames. Ordinary lowercase
keys are unaffected and still load, but a key that previously collided or
failed to write may leave one orphan file from before. Clearing
`~/.nimbus/data` is the simple answer.

A file written before the encoding existed loads normally, and since 0.29.0 it
is renamed to its encoded name at start, or removed if a newer copy already has
that name. Before that release a stale copy could win over what you had just
written.

### GCP resource ids changed after a port change

A GCP resource's id is its self link, which embeds the port. Ids in a
persisted state file are only valid for the port that wrote them — the same
price Azure's storage suffix and ACR's login server pay for being
addressable. Keep the port stable, or start fresh.
