// Package sshdtest drives the real OpenSSH client from tests, for the
// packages that serve SSH through internal/sshd: the vm engine and the
// three clouds. Like net/http/httptest it is test support that lives in an
// ordinary package so more than one package's tests can share it.
//
// Every helper skips the test where `ssh` or `ssh-keygen` is missing, so a
// CI job checks by NAME that the tests using it really ran.
package sshdtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Require skips the test unless the OpenSSH client tools are installed.
func Require(t testing.TB) {
	t.Helper()
	for _, bin := range []string{"ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not installed: %v", bin, err)
		}
	}
}

// Keygen makes a client key pair with ssh-keygen and returns the private
// key's path and the public key's authorized_keys line.
func Keygen(t testing.TB, args ...string) (string, string) {
	t.Helper()
	Require(t)
	if len(args) == 0 {
		args = []string{"-t", "ed25519"}
	}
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

// Result is what one run of the client produced.
type Result struct {
	Stdout, Stderr string
	Code           int
}

func devNull() string {
	if runtime.GOOS == "windows" {
		return "NUL"
	}
	return "/dev/null"
}

// Run runs `ssh -i key -p port user@127.0.0.1 command...` with stdin, as a
// person would, and with nothing from the user's own configuration, agent
// or known_hosts able to change the answer.
func Run(t testing.TB, port int, key, user, stdin string, command ...string) Result {
	t.Helper()
	Require(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := []string{
		"-F", "none",
		"-p", fmt.Sprint(port),
		"-i", key,
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityAgent=none",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=" + devNull(),
		"-o", "GlobalKnownHostsFile=" + devNull(),
		"-o", "ConnectTimeout=10",
		user + "@127.0.0.1",
	}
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
	return Result{out.String(), errb.String(), code}
}

// Denied reports whether a run was refused at authentication.
func (r Result) Denied() bool {
	return r.Code == 255 && strings.Contains(r.Stderr, "Permission denied (publickey)")
}

// Refused reports whether nothing was listening.
func (r Result) Refused() bool {
	return r.Code == 255 && strings.Contains(r.Stderr, "Connection refused")
}
