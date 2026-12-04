# Handoff: instances answer real SSH on all three clouds; what comes next

You are picking up Nimbus with no prior context. Nimbus is an offline Go
cloud emulator (Azure, AWS and GCP in one process, driven unmodified by
Terraform, az, aws, gcloud and kubectl) with a live web visualizer. Read
`CLAUDE.md` first and follow it exactly: stdlib-only main module, real
clients are the spec, test first, teeth-check by injecting the bug, prove
with the real client, never claim a step passed that was not run. Then read
`docs/ROADMAP.md` (the Enterprise Offline Contract and the Intake section).

## What was done (2026-12-04, on `main`)

The Intake entry "There is no `sshd` in an instance, on any cloud" was
built as Bryan approved, and moved to Shipped. Every EC2 instance, Azure VM
and GCE instance now answers `ssh -i key.pem user@127.0.0.1 -p PORT` with
the unmodified OpenSSH client. `nimbus ssh NAME --print` prints that line.
`nimbus ssh NAME` (docker exec) is unchanged.

### Measured before

With OpenSSH_10.3p1 on macOS and aws-cli 1.40.33, against an alpine
instance that had `/root/.ssh/authorized_keys` and no sshd:

- `ssh -i k root@10.0.0.118` (the EC2 `PrivateIpAddress`): timed out on
  port 22, exit 255. `PublicIpAddress` is empty.
- `ssh -i k root@localhost`: connection refused on port 22, exit 255.
- The client's offer, in order: kex mlkem768x25519-sha256,
  sntrup761x25519-sha512, curve25519-sha256 and more, plus `ext-info-c`
  and `kex-strict-c-v00@openssh.com`; ciphers chacha20, aes128/256-gcm,
  aes128/192/256-ctr; MACs umac and hmac-sha2 (etm and plain).
- `docker exec -i -t` with piped stdin is refused ("cannot attach stdin to
  a TTY-enabled container because stdin is not a terminal"), so no PTY is
  possible through docker exec. `docker exec -i` passes the exit status
  through.

### Built, with the three decisions Bryan approved

1. **`internal/sshd`**, an SSH server on the standard library alone:
   curve25519-sha256 (and the @libssh.org alias) with strict key exchange
   and EXT_INFO `server-sig-algs`; host key ssh-ed25519; aes128/256-gcm and
   aes128/256-ctr with hmac-sha2-256/512 (plain and -etm); client keys
   ed25519, RSA with rsa-sha2-256/512, ECDSA P-256/384/521; publickey only;
   "session" channels with exec or shell, several per connection, with
   flow control and rekeying. A PTY, env, subsystems (so sftp and scp),
   X11, agent and every TCP forward are refused by name (decision 1: refuse
   the PTY). `sshdtest` is the shared helper that drives the real client.
2. **The vm engine serves it** (`internal/engines/vm/ssh.go`): one listener
   per instance on 127.0.0.1, each session `docker exec -i <container> sh
   -c CMD` (or `sh` for a shell) through the new
   `docker.Client.ExecStream`. Served on Start, Resume and Reattach;
   closed on Stop, Delete and Shutdown. The port is recorded and kept
   across stop/start, a re-boot and a `--persist` restart.
3. **Each cloud's rule** for who may log in, read from the store at each
   login:
   - AWS (`ec2_ssh.go`): the key pair as it was at RunInstances (stored as
     `nimbusPublicKeys`, so deleting the key pair does not lock the
     instance out), as `ec2-user`, `root`, `ubuntu` or `admin` (decision 2:
     an AMI is opaque here).
   - Azure (`vm_ssh.go`): `osProfile.adminUsername` with
     `linuxConfiguration.ssh.publicKeys`.
   - GCP (`instance_ssh.go`): each `ssh-keys` line's key, as that line's
     user only.
4. **One ed25519 host key per Nimbus home**
   (`core.EnsureSSHHostKey`, `certs/ssh-host-ed25519-key.pem`), passed to
   each cloud's `Config.SSHHostKey` by `main.go`.
5. **`nimbus ssh NAME --print`** (decision 3): reads `nimbusSSHPort` and
   `nimbusSSHUser` off the instance and prints `ssh -i KEY -p PORT
   USER@127.0.0.1`. It runs nothing.
6. **Examples**: `aws-instance` and `gcp-instance` take `ssh_public_key`
   (the placeholder default logs nobody in), `azure-vm` already took
   `admin_public_key`, and all three output `ssh = "nimbus ssh ... --print"`.

Two races found and fixed while building, both inside this item:
`sshd.Server.Close` before its `Serve` goroutine had registered the
listener left a stopped instance answering SSH; and a re-boot asking for
the same port found the old listener still bound. The engine now closes its
own listener synchronously, and `Serve` after `Close` closes its listener.

## Commits

- `5df1c0f` Tests: an SSH server answered by the real OpenSSH client
- `cfe5e96` sshd: an SSH server written against the standard library
- `dd41d9b` Tests: an instance answers SSH from the host, on a port it keeps
- `6f638dc` vm: serve SSH per instance through docker exec -i
- `2c2543b` Tests: each cloud's rule for who may SSH into an instance
- `fe80f67` SSH into instances on all three clouds, and nimbus ssh --print
- `a2892e7` CI: SSH tests against the real client, checked by name
- `820e2e1` Tests: strict KEX's sequence reset is checked under a MAC cipher
- `e13b6f5` Examples: the instance examples say how to ssh -i into them
- `821f6a2` Docs: ROADMAP (Shipped entry; head counts 48 Shipped, 21
  Known limits, 8 Intake), CHANGELOG Unreleased, README, LIMITATIONS,
  ARCHITECTURE, CLI.md, CLAUDE.md (a new "SSH into an instance" section)
- this handoff doc

CI: run 47443623642 on `821f6a2` (which includes every code commit), 30 of
30 jobs success, the macOS leg all 13 steps. The new "SSH tests ran
against the real client" step echoed all 28 PASS lines on Linux
(OpenSSH_10.2p1) and macOS (OpenSSH_10.5p1), and the real-daemon step in
the `terraform azure-aks (k3s)` job echoed `TestARealInstanceAnswersSSH`
(0.62s) on Docker Engine. The Windows leg's `go test ./...` passed;
whether its ssh.exe ran the SSH tests or they skipped was not checked.

## Proof

### Tests

- `internal/sshd/sshd_test.go`, the real client against the server: a
  command's output and exit code 3, wrong key, wrong user, another
  instance's key, password login, a line-mode shell (`-T` exit 4; `-tt`
  255 with "PTY allocation request failed"), a shell at a terminal via
  `script` carrying on without a PTY, every key type, strict KEX (also
  under CTR+HMAC), every cipher with a 3 MiB transfer each way that
  rekeys, sftp and `-R` refused, ControlMaster sessions, Close before
  Serve.
- `internal/engines/vm/ssh_test.go`: the right container, a shell is `sh`,
  per-instance authorization, stop refuses / resume answers on the same
  port, delete closes, reattach answers on the recorded port, a re-boot
  keeps its port, no SSH config serves nothing.
- `internal/aws/ec2_ssh_test.go`, `internal/azure/vm_ssh_test.go`,
  `internal/gcp/instance_ssh_test.go`: each cloud's users and keys, and a
  restart through the cloud's own `reattach` answering on the recorded
  port.
- `internal/core/sshhostkey_test.go`, `cmd/nimbus/ssh_test.go` (`--print`).
- `internal/engines/vm/real_test.go` `TestARealInstanceAnswersSSH`: real
  Docker, real alpine, real client: stdin, stdout, stderr, exit 3, and a
  line-mode shell exiting 5.
- CI asks for all 28 client-driven tests by name on the Linux and macOS
  legs (they skip without OpenSSH, and a skip passes), and for the real
  container test in the engines job.

### Teeth-checks

Each injection failed a named test:

- accept any key: `TestTheWrongKeyIsRefused`
- accept any user: `TestAnEC2InstanceAnswersSSHWithItsKeyPair`,
  `TestAGCEKeyLogsInAsItsOwnUserOnly`, `TestAnAzureVMAnswersSSHAsItsAdminUser`
- exit status always 0, and an unsigned host key:
  `TestARealClientRunsACommandAndGetsItsOutputAndExitCode`
- no sequence reset under strict KEX, write side and read side:
  `TestStrictKeyExchangeIsNegotiated`. **It survived at first**, because
  the default cipher is GCM, whose nonce is its own counter; the test now
  also runs under aes128-ctr with hmac-sha2-256.
- reattach not serving SSH: `TestARestartServesSSHAgainOnTheRecordedPort`
- Close before Serve: `TestCloseBeforeServeStillClosesTheListener`
- the listener not closed synchronously:
  `TestRebootingTheSameResourceKeepsItsSSHPort`

### Checks

After the last code change: `gofmt -l .` empty, `go vet ./...` 0,
`go test ./...` no failures, `go test -race ./internal/...` no failures,
`node --test 'test/ui/*.test.js'` 122/122.

### Real clients

Rebuilt binary, scratch servers with a copied CA, OpenSSH_10.3p1:

- **AWS**, aws-cli 1.40.33 (import-key-pair with a 3072-bit RSA key,
  run-instances on `alpine:3.20`): the `--print` line connected; a command
  printed `3.20.10` / `root` and exited 3; stdin came through (`wc -l` 2);
  `bob` was refused; a paced line-mode shell at a terminal ran `cd /etc`,
  `pwd`, arithmetic, and exited 4; stop refused the port, start answered
  on the same one; terminate refused it and left no container. With
  `--persist`: shut down, restarted, and the same port answered under
  `StrictHostKeyChecking=yes` against the host key recorded before both
  restarts.
- **GCP**, Terraform with the google 6.x provider (`gcp-instance`, with
  `-var ssh_public_key=...`): `nimbus` got in on debian 12.15, `root` was
  refused, the plan after apply was clean, destroy left no container.
- **Azure**, Terraform with azurerm 4.81.0 (`azure-vm`, with
  `-var admin_public_key=...`): `nimbus` got in on Ubuntu 24.04.5,
  `azureuser` was refused, the plan was clean, destroy left no container.

## Stated divergences (also in ROADMAP)

- No PTY: a plain `ssh` at a terminal is a line-mode shell (no prompt, no
  line editing); `ssh -t` fails.
- No SFTP or `scp`; no port, agent or X11 forwarding; no password or
  certificate login; no env requests.
- No chacha20-poly1305 and no post-quantum key exchange, so OpenSSH 10
  warns on every connection (`crypto/mlkem` is Go 1.24, above this
  module's floor of 1.22). **Follow-up to report, not built.**
- Loopback port per instance, not port 22; EC2's `PublicIpAddress` stays
  empty.
- Sessions run as the image's own user whichever name logged in.
- GCE project-wide `ssh-keys` (`commonInstanceMetadata`) are not read.

## A Nimbus bug found outside this item: reported, NOT fixed

Bryan said not to fix it in this session.

**No cloud's `Server.Shutdown` calls `vms.Shutdown`**, so instance
containers outlive a NON-persist Nimbus. Measured: an EC2 instance on a
server started without `--persist`, then SIGTERM. The log ended "stopping
clusters (use --persist to leave them running)...", and `docker ps` still
showed `nimbus-ec2-i-02f5baec436fff18f-1f1e8e2b`, which was then removed by
hand. It also means the SSH listeners are not closed at shutdown by that
path (the process exits anyway). The fix is one call per cloud plus a test
that a non-persist shutdown leaves no instance container.

## Out of scope (not built)

- Everything listed under divergences.
- Any change to what `nimbus ssh INSTANCE` does.
- The shutdown leak above.
- Every earlier report-only finding (listed in
  `docs/HANDOFF-PROMPT-INSTANCE-CREDENTIAL-MINTING.md`).

## What remains

This was the last Intake item Bryan named. Still in Intake, each needing
its own design and Bryan's approval of a written, measured plan before
anything is built:

- **GKE in-cluster authorization.** GKE's token webhook answers
  `system:masters` for everyone. The design is Google IAM mapped onto
  Kubernetes (the `container.*` permissions and RBAC).
- **AKS in-cluster authorization.** AKS hands out k3s's own admin
  kubeconfig. The design is Entra ID with Azure RBAC for Kubernetes.

Also open, for Bryan to schedule: the instance-container shutdown leak, and
post-quantum key exchange for SSH once the Go floor reaches 1.24.

Do not redo finished items: blob snapshots / Copy Blob, EKS access
entries, user-delegation SAS, rotation policies, the SDK harness, the
global vault name, module-call plan refs, deployment waiting, the
container app FQDN, the container app port clash, DynamoDB index
projections, the GCP role audit, instance credentials, Lambda execution
roles, and this item.

## Rules that held

- Lab credentials only: Azure tenant
  `00000000-0000-0000-0000-000000000001`, client
  `00000000-0000-0000-0000-000000000002`, secret `nimbus`; AWS key and
  secret `nimbus`.
- No network at runtime.
- Scratch servers use `--home <scratch>` after copying `nimbus-ca.pem` and
  `nimbus-ca-key.pem` from `~/.nimbus/certs` into `<scratch>/certs`, use
  non-default ports, are started from an absolute binary path and stopped
  by PID, and pass `--clouds` explicitly. An example with a hard-coded
  port (`azure-vm`'s `metadata_host`) is copied to scratch and edited
  there.
- Drive SSH with `-F none -o IdentitiesOnly=yes -o IdentityAgent=none` so
  your own config and agent cannot change the answer; `sshdtest.Run` does.
- To give the client a terminal, `script -q /dev/null ssh ...` on macOS
  (`script -q -e -c "..." /dev/null` on Linux), and PACE piped input, or
  it arrives before the terminal is set up and reads as a server bug.
- Never stash, reset or switch branches. Quote zsh arguments containing
  `[`, `?` or `*`; zsh does not word-split `$var`. macOS has no `timeout`.

When you finish, write your own handoff the same way:
`docs/HANDOFF-PROMPT-<ITEM>.md`, self-contained for a zero-context session,
with what was done, commits, the CI run id, proof, what is out of scope and
what remains, and the instruction to do the same. No secrets, nothing
unverified.
