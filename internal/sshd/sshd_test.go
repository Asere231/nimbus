package sshd

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests drive the REAL OpenSSH client against the server: the client
// is the spec, and a client written here would share every misreading of
// the RFCs the server has. They skip themselves where `ssh` or
// `ssh-keygen` is missing, so CI checks by name that they really ran.

func requireOpenSSH(t *testing.T) {
	t.Helper()
	for _, bin := range []string{"ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not installed: %v", bin, err)
		}
	}
}

// keygen makes a client key pair with ssh-keygen and returns the private
// key's path and the public key's authorized_keys line.
func keygen(t *testing.T, args ...string) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "id")
	cmd := exec.Command("ssh-keygen", append([]string{"-q", "-N", "", "-C", "test", "-f", path}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen %v: %v\n%s", args, err, out)
	}
	pub, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return path, strings.TrimSpace(string(pub))
}

// fakeRun stands in for the container: a command is echoed back with a
// line on stderr and its own exit code, and a shell copies its input.
func fakeRun(ctx context.Context, r Request) int {
	switch {
	case r.Shell:
		data, _ := io.ReadAll(r.Stdin)
		fmt.Fprintf(r.Stdout, "shell %s got: %s", r.User, data)
		return 4
	case r.Command == "big":
		chunk := bytes.Repeat([]byte("x"), 64*1024)
		for i := 0; i < 48; i++ { // 3 MiB, more than one window
			if _, err := r.Stdout.Write(chunk); err != nil {
				return 1
			}
		}
		return 0
	case r.Command == "count":
		n, _ := io.Copy(io.Discard, r.Stdin)
		fmt.Fprintf(r.Stdout, "%d\n", n)
		return 0
	}
	fmt.Fprintf(r.Stdout, "ran %q as %s\n", r.Command, r.User)
	fmt.Fprintln(r.Stderr, "on stderr")
	return 3
}

// startServer serves one "instance" that accepts the given authorized
// keys for the given user, and returns its port.
func startServer(t *testing.T, user string, authorized ...string) int {
	t.Helper()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var keys []PublicKey
	for _, line := range authorized {
		k, err := ParseAuthorizedKey(line)
		if err != nil {
			t.Fatalf("parsing %q: %v", line, err)
		}
		keys = append(keys, k)
	}
	srv := NewServer(Config{
		HostKey: host,
		Authorize: func(u string, k PublicKey) bool {
			if u != user {
				return false
			}
			for _, a := range keys {
				if a.Equal(k) {
					return true
				}
			}
			return false
		},
		Run: fakeRun,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

type result struct {
	stdout, stderr string
	code           int
	// knownHosts is the file the client was told to remember the host key
	// in, so a test can assert the run was really isolated.
	knownHosts string
}

// knownHostsFile gives one run a known_hosts of its own. See
// sshdtest.knownHostsFile for why this is not the null device.
func knownHostsFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "known_hosts")
}

// runSSH runs the real client. extra goes before the destination; command
// after it.
func runSSH(t *testing.T, port int, key, user, stdin string, extra []string, command ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	kh := knownHostsFile(t)
	args := []string{
		"-F", "none",
		"-p", fmt.Sprint(port),
		"-i", key,
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=" + kh,
		"-o", "GlobalKnownHostsFile=" + kh,
		"-o", "ConnectTimeout=10",
	}
	args = append(args, extra...)
	args = append(args, user+"@127.0.0.1")
	args = append(args, command...)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("running ssh: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatalf("ssh did not finish in time; stderr:\n%s", errb.String())
	}
	return result{stdout: out.String(), stderr: errb.String(), code: code, knownHosts: kh}
}

func TestARealClientRunsACommandAndGetsItsOutputAndExitCode(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "ec2-user", pub)

	r := runSSH(t, port, key, "ec2-user", "", nil, "echo", "hi")
	if r.code != 3 {
		t.Errorf("exit code = %d, want the command's own 3; stderr:\n%s", r.code, r.stderr)
	}
	if r.stdout != "ran \"echo hi\" as ec2-user\n" {
		t.Errorf("stdout = %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "on stderr") {
		t.Errorf("stderr = %q, want the command's own stderr", r.stderr)
	}
}

func TestTheWrongKeyIsRefused(t *testing.T) {
	requireOpenSSH(t)
	_, pub := keygen(t, "-t", "ed25519")
	other, _ := keygen(t, "-t", "ed25519")
	port := startServer(t, "ec2-user", pub)

	r := runSSH(t, port, other, "ec2-user", "", nil, "true")
	if r.code != 255 || !strings.Contains(r.stderr, "Permission denied (publickey)") {
		t.Errorf("a key that is not authorized = %d %q, want 255 and Permission denied (publickey)", r.code, r.stderr)
	}
}

func TestTheWrongUserIsRefused(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "azureuser", pub)

	r := runSSH(t, port, key, "someone-else", "", nil, "true")
	if r.code != 255 || !strings.Contains(r.stderr, "Permission denied (publickey)") {
		t.Errorf("the wrong user = %d %q, want 255 and Permission denied (publickey)", r.code, r.stderr)
	}
}

// Each instance's port knows only that instance's keys.
func TestAKeyForAnotherInstanceIsRefused(t *testing.T) {
	requireOpenSSH(t)
	keyA, pubA := keygen(t, "-t", "ed25519")
	_, pubB := keygen(t, "-t", "ed25519")
	portA := startServer(t, "root", pubA)
	portB := startServer(t, "root", pubB)

	if r := runSSH(t, portA, keyA, "root", "", nil, "x"); r.code != 3 {
		t.Fatalf("instance A with its own key = %d %q", r.code, r.stderr)
	}
	r := runSSH(t, portB, keyA, "root", "", nil, "x")
	if r.code != 255 || !strings.Contains(r.stderr, "Permission denied (publickey)") {
		t.Errorf("instance B with A's key = %d %q, want refused", r.code, r.stderr)
	}
}

func TestPasswordLoginIsRefused(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "", []string{
		"-o", "PreferredAuthentications=password,keyboard-interactive",
		"-o", "NumberOfPasswordPrompts=0",
	}, "true")
	if r.code != 255 || !strings.Contains(r.stderr, "Permission denied (publickey)") {
		t.Errorf("password login = %d %q, want refused, offering publickey only", r.code, r.stderr)
	}
}

func TestALineModeShellWorks(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "echo a\n", []string{"-T"})
	if r.code != 4 || r.stdout != "shell root got: echo a\n" {
		t.Errorf("a shell = %d %q %q, want exit 4 and its input echoed", r.code, r.stdout, r.stderr)
	}

	// An EXPLICIT -t or -tt is refused and OpenSSH stops there: a TTY the
	// user insisted on is fatal when refused (clientloop.c turns the
	// confirmation into a close for REQUEST_TTY_FORCE and _YES). The case
	// that carries on, a plain `ssh host` at a terminal, is the next test.
	r = runSSH(t, port, key, "root", "echo b\n", []string{"-tt"})
	if r.code != 255 || !strings.Contains(r.stderr, "PTY allocation request failed") {
		t.Errorf("-tt = %d %q, want the PTY refused and the client to stop", r.code, r.stderr)
	}
}

// At a real terminal OpenSSH asks for a PTY on its own (RequestTTY=auto),
// is refused, says so, and carries on with a line-mode shell. `script`
// gives the client that terminal; measured by hand first on macOS, where
// the shell's own exit code 4 came back.
func TestAShellAtATerminalCarriesOnWithoutAPTY(t *testing.T) {
	requireOpenSSH(t)
	if _, err := exec.LookPath("script"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no script(1) to give the client a terminal")
	}
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	sshArgs := []string{"ssh", "-F", "none", "-p", fmt.Sprint(port), "-i", key,
		"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR", "root@127.0.0.1"}
	var cmd *exec.Cmd
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, "script", append([]string{"-q", "/dev/null"}, sshArgs...)...)
	} else {
		cmd = exec.CommandContext(ctx, "script", "-q", "-e", "-c", strings.Join(sshArgs, " "), "/dev/null")
	}
	// The input arrives after the session is up, then end-of-file as a
	// terminal sends it.
	pr, pw := io.Pipe()
	go func() {
		time.Sleep(2 * time.Second)
		_, _ = io.WriteString(pw, "echo b\n")
		time.Sleep(time.Second)
		_, _ = io.WriteString(pw, "\x04")
		time.Sleep(2 * time.Second)
		_ = pw.Close()
	}()
	cmd.Stdin = pr
	out, err := cmd.CombinedOutput()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("script: %v", err)
	}
	if !strings.Contains(string(out), "PTY allocation request failed") ||
		!strings.Contains(string(out), "shell root got: echo b") || code != 4 {
		t.Errorf("at a terminal = %d %q, want the PTY refused and the shell to run, exiting 4", code, out)
	}
}

func TestEveryClientKeyTypeIsAccepted(t *testing.T) {
	requireOpenSSH(t)
	for _, args := range [][]string{
		{"-t", "ed25519"},
		{"-t", "rsa", "-b", "3072"},
		{"-t", "ecdsa", "-b", "256"},
		{"-t", "ecdsa", "-b", "384"},
		{"-t", "ecdsa", "-b", "521"},
	} {
		name := strings.Join(args, " ")
		key, pub := keygen(t, args...)
		port := startServer(t, "root", pub)
		r := runSSH(t, port, key, "root", "", nil, "x")
		if r.code != 3 {
			t.Errorf("%s: exit %d, stderr:\n%s", name, r.code, r.stderr)
		}
	}
}

// Strict key exchange (the Terrapin fix) is offered and used: OpenSSH logs
// it at debug3 when both sides agree.
func TestStrictKeyExchangeIsNegotiated(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "", []string{"-vvv"}, "x")
	if r.code != 3 {
		t.Fatalf("exit %d, stderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "will use strict KEX ordering") {
		t.Errorf("the client did not use strict KEX; stderr:\n%s", r.stderr)
	}
	// And it negotiated what was planned. Which KEX a current client picks
	// is its own choice -- since the hybrid was added it picks that, and
	// TestARealClientNegotiatesTheHybridKex is what asserts it -- so this
	// test, whose subject is strict ordering, requires only that the
	// algorithm be one this server really offers.
	if !strings.Contains(r.stderr, "kex: host key algorithm: ssh-ed25519") {
		t.Errorf("stderr has no %q", "kex: host key algorithm: ssh-ed25519")
	}
	negotiated := false
	for _, algo := range serverKexAlgos {
		if strings.Contains(r.stderr, "kex: algorithm: "+algo) {
			negotiated = true
		}
	}
	if !negotiated {
		t.Errorf("the client negotiated no algorithm from %v; stderr:\n%s", serverKexAlgos, r.stderr)
	}

	// Strict mode restarts the sequence numbers at NEWKEYS. Under GCM --
	// the default -- nothing on the wire carries them, so a server that
	// forgot the reset passes the run above. A MAC covers seq || packet,
	// so under CTR+HMAC a wrong number is a MAC failure at once: only this
	// half can tell.
	r = runSSH(t, port, key, "root", "", []string{"-c", "aes128-ctr", "-m", "hmac-sha2-256"}, "x")
	if r.code != 3 {
		t.Errorf("strict KEX under CTR+HMAC: exit %d, stderr:\n%s", r.code, r.stderr)
	}
}

// Every cipher and MAC the server offers works, including rekeying in the
// middle of a transfer larger than a window, in both directions.
func TestEveryCipherWorksAndALongTransferRekeys(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	for _, c := range []struct{ cipher, mac string }{
		{"aes128-gcm@openssh.com", "hmac-sha2-256"},
		{"aes256-gcm@openssh.com", "hmac-sha2-256"},
		{"aes128-ctr", "hmac-sha2-256"},
		{"aes256-ctr", "hmac-sha2-512"},
		{"aes128-ctr", "hmac-sha2-256-etm@openssh.com"},
		{"aes256-ctr", "hmac-sha2-512-etm@openssh.com"},
	} {
		opts := []string{"-o", "Ciphers=" + c.cipher, "-o", "MACs=" + c.mac, "-o", "RekeyLimit=256K"}
		r := runSSH(t, port, key, "root", "", append(opts, "-v"), "big")
		if r.code != 0 || len(r.stdout) != 3<<20 {
			t.Errorf("%s/%s out: exit %d, %d bytes, stderr:\n%s", c.cipher, c.mac, r.code, len(r.stdout), r.stderr)
		}
		// The client logs each key exchange it starts; more than one means
		// the RekeyLimit really did make it rekey mid-transfer.
		if n := strings.Count(r.stderr, "SSH2_MSG_KEXINIT sent"); n < 2 {
			t.Errorf("%s/%s: %d key exchanges, want a rekey during the transfer", c.cipher, c.mac, n)
		}
		in := strings.Repeat("y", 3<<20)
		r = runSSH(t, port, key, "root", in, opts, "count")
		if r.code != 0 || strings.TrimSpace(r.stdout) != fmt.Sprint(3<<20) {
			t.Errorf("%s/%s in: exit %d, %q, stderr:\n%s", c.cipher, c.mac, r.code, r.stdout, r.stderr)
		}
	}
}

func TestSubsystemsAndForwardingAreRefused(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "", []string{"-s"}, "sftp")
	if r.code == 0 || !strings.Contains(r.stderr, "subsystem request failed") {
		t.Errorf("sftp = %d %q, want the subsystem refused", r.code, r.stderr)
	}
	// A remote forward is a global request, refused; with
	// ExitOnForwardFailure the client stops there.
	r = runSSH(t, port, key, "root", "", []string{"-o", "ExitOnForwardFailure=yes", "-R", "0:127.0.0.1:9"}, "x")
	if r.code != 255 || !strings.Contains(r.stderr, "remote port forwarding failed") {
		t.Errorf("-R = %d %q, want the forward refused", r.code, r.stderr)
	}
}

// Several sessions on one connection: OpenSSH's connection sharing. Unix
// sockets only, so not on Windows.
func TestSeveralSessionsShareOneConnection(t *testing.T) {
	requireOpenSSH(t)
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH for Windows has no ControlMaster")
	}
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)
	dir, err := os.MkdirTemp("", "cm")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	opts := []string{"-o", "ControlMaster=auto", "-o", "ControlPath=" + filepath.Join(dir, "s"), "-o", "ControlPersist=20"}

	var wg sync.WaitGroup
	results := make([]result, 4)
	// The first one opens the master; the rest share it, concurrently.
	results[0] = runSSH(t, port, key, "root", "", opts, "first")
	for i := 1; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = runSSH(t, port, key, "root", "", opts, fmt.Sprintf("n%d", i))
		}(i)
	}
	wg.Wait()
	for i, r := range results {
		if r.code != 3 || !strings.Contains(r.stdout, "ran") {
			t.Errorf("session %d = %d %q %q", i, r.code, r.stdout, r.stderr)
		}
	}
	check := runSSH(t, port, key, "root", "", append(opts, "-O", "check"))
	if !strings.Contains(check.stderr, "Master running") {
		t.Errorf("no shared master: %q", check.stderr)
	}
	_ = runSSH(t, port, key, "root", "", append(opts, "-O", "exit"))
}

func TestParseAuthorizedKeyReadsALineWithACommentAndRefusesJunk(t *testing.T) {
	if _, err := ParseAuthorizedKey("not a key"); err == nil {
		t.Error("junk was accepted")
	}
	line := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl some comment"
	k, err := ParseAuthorizedKey(line)
	if err != nil || k.Type != "ssh-ed25519" {
		t.Errorf("ParseAuthorizedKey = %+v, %v", k, err)
	}
	// A type that disagrees with the blob inside it is refused.
	if _, err := ParseAuthorizedKey("ssh-rsa AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"); err == nil {
		t.Error("a mislabelled key was accepted")
	}
}

// Serve usually runs on its own goroutine, so Close can come before it has
// registered the listener. Closing must still stop it: measured, a stopped
// instance otherwise went on answering SSH.
func TestCloseBeforeServeStillClosesTheListener(t *testing.T) {
	_, host, _ := ed25519.GenerateKey(rand.Reader)
	srv := NewServer(Config{HostKey: host, Authorize: func(string, PublicKey) bool { return false }, Run: fakeRun})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = srv.Close()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve after Close is still serving")
	}
	if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		c.Close()
		t.Error("the listener still accepts after Close")
	}
}
