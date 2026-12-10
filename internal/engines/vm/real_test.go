package vm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/sshd"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

// The bootstrap against a REAL stock image.
//
// Everything in vm_test.go asserts what Nimbus sends; this asserts that
// what it sends works. The script relies on `base64 -d`, `tee` and a
// `while true` loop being present and behaving the same in busybox as in
// coreutils, which is not something a Fake can tell you -- and if the boot
// script is wrong then every cloud plugin built on it is wrong too.
func TestARealInstanceBootsRunsUserDataAndStaysUp(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") != "1" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run tests that need a real Docker daemon")
	}
	ctx := context.Background()
	d := docker.NewCLI()
	if err := d.Available(ctx); err != nil {
		t.Skipf("docker not available: %v", err)
	}

	const image = "alpine:3.20"
	if present, err := d.ImagePresent(ctx, image); err != nil {
		t.Fatal(err)
	} else if !present {
		if err := d.Pull(ctx, image); err != nil {
			t.Skipf("cannot pull %s (offline?): %v", image, err)
		}
	}

	e := New(Config{NamePrefix: "nimbus-vmtest"}, d)
	i := &Instance{
		ResourceID: "i-real-boot-test",
		Name:       "boot",
		Image:      image,
		// Quotes, a backtick, a dollar sign and a newline: an ordinary
		// script that would wreck an interpolated `sh -c` command.
		UserData: "#!/bin/sh\necho \"hello from `id -un`, HOME=$HOME\"\n" +
			"echo second-line\n",
		PublicKeys: []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAtest nimbus@test"},
	}
	t.Cleanup(func() { _ = e.Delete(context.Background(), i) })

	if err := e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}

	// The console log is the proof the script ran. Give the boot a moment:
	// this is a real container starting, not a Fake.
	var console string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		out, err := e.Logs(ctx, i, time.Time{})
		if err == nil {
			console = string(out)
			if strings.Contains(console, "nimbus: instance ready") {
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(console, "nimbus: instance ready") {
		t.Fatalf("the instance never finished booting. console:\n%s", console)
	}
	if !strings.Contains(console, "hello from root") {
		t.Errorf("user data did not run, or its output is not on the console:\n%s", console)
	}
	if !strings.Contains(console, "second-line") {
		t.Errorf("only part of the user data ran:\n%s", console)
	}

	// It must still be up after its script finished -- the whole point of
	// the blocking tail. A container that exited here would read as an
	// instance that crashed.
	if !e.Running(ctx, i) {
		t.Fatal("the instance is not running after its boot script finished")
	}

	// The keys landed where a machine's keys go, and user data was written
	// where the console says it was.
	if out, err := e.Exec(ctx, i, "cat", "/root/.ssh/authorized_keys"); err != nil {
		t.Errorf("reading authorized_keys: %v", err)
	} else if !strings.Contains(string(out), "nimbus@test") {
		t.Errorf("authorized_keys = %q", out)
	}
	if out, err := e.Exec(ctx, i, "cat", "/var/log/nimbus-boot.log"); err != nil {
		t.Errorf("reading the user-data log: %v", err)
	} else if !strings.Contains(string(out), "second-line") {
		t.Errorf("the user-data log = %q", out)
	}

	// And a stop/start keeps the filesystem, which is what makes this an
	// instance rather than a fresh container each time.
	if _, err := e.Exec(ctx, i, "sh", "-c", "echo kept > /root-disk"); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(ctx, i); err != nil {
		t.Fatal(err)
	}
	if e.Running(ctx, i) {
		t.Fatal("the instance is still running after Stop")
	}
	if err := e.Resume(ctx, i); err != nil {
		t.Fatal(err)
	}
	if out, err := e.Exec(ctx, i, "cat", "/root-disk"); err != nil {
		t.Errorf("after a stop and start: %v", err)
	} else if strings.TrimSpace(string(out)) != "kept" {
		t.Errorf("the root disk did not survive a stop/start: %q", out)
	}
}

// SSH into a REAL container with the REAL client: a command's output, stdin
// and exit status go through `docker exec -i`, and a shell is a real sh
// reading the session's input. The Fake cannot say that docker passes the
// exit status through, or that a shell with no TTY reads commands from
// stdin -- this can.
func TestARealInstanceAnswersSSH(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") != "1" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run tests that need a real Docker daemon")
	}
	sshdtest.Require(t)
	ctx := context.Background()
	d := docker.NewCLI()
	if err := d.Available(ctx); err != nil {
		t.Skipf("docker not available: %v", err)
	}
	const image = "alpine:3.20"
	if present, err := d.ImagePresent(ctx, image); err != nil {
		t.Fatal(err)
	} else if !present {
		if err := d.Pull(ctx, image); err != nil {
			t.Skipf("cannot pull %s (offline?): %v", image, err)
		}
	}

	key, line := sshdtest.Keygen(t)
	pub, err := sshd.ParseAuthorizedKey(line)
	if err != nil {
		t.Fatal(err)
	}
	_, host, _ := ed25519.GenerateKey(rand.Reader)
	e := New(Config{NamePrefix: "nimbus-vmtest", SSH: &SSHConfig{
		HostKey: host,
		Authorize: func(_, user string, k sshd.PublicKey) bool {
			return user == "root" && k.Equal(pub)
		},
	}}, d)
	i := &Instance{ResourceID: "i-real-ssh-test", Name: "ssh", Image: image}
	t.Cleanup(func() { _ = e.Delete(context.Background(), i) })
	if err := e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}

	r := sshdtest.Run(t, i.SSHPort, key, "root", "piped in\n", "cat; echo out-$(id -un); echo err >&2; exit 3")
	if r.Code != 3 {
		t.Errorf("exit = %d, want 3; stderr %q", r.Code, r.Stderr)
	}
	if r.Stdout != "piped in\nout-root\n" {
		t.Errorf("stdout = %q", r.Stdout)
	}
	if !strings.Contains(r.Stderr, "err") {
		t.Errorf("stderr = %q", r.Stderr)
	}

	r = sshdtest.Run(t, i.SSHPort, key, "root", "cd /etc\npwd\nexit 5\n")
	if r.Code != 5 || r.Stdout != "/etc\n" {
		t.Errorf("a line-mode shell = %d %q %q", r.Code, r.Stdout, r.Stderr)
	}
}

// A restart runs the CURRENT boot script, exactly once, and not the old one.
//
// This is the one guard in the change that NO Fake can give. The marker
// that stops the baked script re-running lives in the bootstrap's own
// shell, and the Fake never executes a shell -- measured, removing the
// marker guard left every unit test in this package and in internal/gcp
// green. So the behaviour is asserted against a real container, where the
// script really runs and the console really records it.
//
// Three things are checked, and the third is the one the whole change
// exists for: the new script runs, it runs ONCE, and the old script does
// not run a second time.
func TestARealInstanceRestartRunsTheCurrentBootScriptOnlyOnce(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") != "1" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run tests that need a real Docker daemon")
	}
	ctx := context.Background()
	d := docker.NewCLI()
	if err := d.Available(ctx); err != nil {
		t.Skipf("docker not available: %v", err)
	}

	const image = "alpine:3.20"
	if present, err := d.ImagePresent(ctx, image); err != nil {
		t.Fatal(err)
	} else if !present {
		if err := d.Pull(ctx, image); err != nil {
			t.Skipf("cannot pull %s (offline?): %v", image, err)
		}
	}

	e := New(Config{NamePrefix: "nimbus-vmtest"}, d)
	i := &Instance{
		ResourceID: "i-real-reboot-test",
		Name:       "reboot",
		Image:      image,
		UserData:   "echo SCRIPT-ONE\n",
	}
	t.Cleanup(func() { _ = e.Delete(context.Background(), i) })

	waitFor := func(what string) string {
		t.Helper()
		for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); {
			out, err := e.Logs(ctx, i, time.Time{})
			if err == nil && strings.Contains(string(out), what) {
				return string(out)
			}
			time.Sleep(300 * time.Millisecond)
		}
		out, _ := e.Logs(ctx, i, time.Time{})
		t.Fatalf("never saw %q on the console:\n%s", what, out)
		return ""
	}

	if err := e.Start(ctx, i); err != nil {
		t.Fatal(err)
	}
	waitFor("SCRIPT-ONE")

	// The instance is stopped, its script changed, and it is started
	// again -- which is what `gcloud compute instances add-metadata` plus
	// a stop/start does.
	if err := e.Stop(ctx, i); err != nil {
		t.Fatal(err)
	}
	i.UserData = "echo SCRIPT-TWO\n"
	if err := e.Resume(ctx, i); err != nil {
		t.Fatal(err)
	}
	console := waitFor("SCRIPT-TWO")

	// The OLD script must not have run again. It ran once on the first
	// boot, so the count is what distinguishes "it is still in the log"
	// from "it ran twice".
	if n := strings.Count(console, "SCRIPT-ONE"); n != 1 {
		t.Errorf("the old boot script appears %d times, want 1 (the first boot only):\n%s", n, console)
	}
	if n := strings.Count(console, "SCRIPT-TWO"); n != 1 {
		t.Errorf("the new boot script ran %d times, want exactly 1:\n%s", n, console)
	}

	// And it landed in the log file as well as on the console, because
	// that file is what `nimbus ssh NAME -- cat` reads.
	out, err := e.Exec(ctx, i, "cat", BootLogPath)
	if err != nil {
		t.Fatalf("reading %s: %v", BootLogPath, err)
	}
	if !strings.Contains(string(out), "SCRIPT-TWO") {
		t.Errorf("%s does not hold the new script's output:\n%s", BootLogPath, out)
	}
}
