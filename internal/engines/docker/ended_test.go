package docker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestEndedNamesTheExitCodeAndTheLastLogLines(t *testing.T) {
	ctx := context.Background()
	f := NewFakeFor(t)
	if _, err := f.Run(ctx, RunOptions{Name: "c", Image: "i"}); err != nil {
		t.Fatal(err)
	}
	if err := Ended(ctx, f, "c"); err != nil {
		t.Fatalf("a running container was called ended: %v", err)
	}
	f.LogOutput["c"] = []byte("one\n" + strings.Repeat("filler\n", 40) + "fatal: no cgroups\n")
	f.Exit("c", 3)
	err := Ended(ctx, f, "c")
	var e *EndedError
	if !errors.As(err, &e) || e.Code != 3 || e.Container != "c" {
		t.Fatalf("an exited container: %v", err)
	}
	for _, want := range []string{"exit code 3", "fatal: no cgroups", "docker logs c"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "one\n") {
		t.Errorf("the error carries the whole log: %v", err)
	}
}

func TestEndedIsNotSaidOfAContainerThatNeverStartedOrIsRestarting(t *testing.T) {
	ctx := context.Background()
	f := NewFakeFor(t)
	_, _ = f.Run(ctx, RunOptions{Name: "c", Image: "i"})
	for _, st := range []struct {
		running bool
		status  string
	}{{false, "created"}, {true, "restarting"}, {true, "paused"}} {
		f.SetState("c", st.running, st.status)
		if err := Ended(ctx, f, "c"); err != nil {
			t.Errorf("status %s was called ended: %v", st.status, err)
		}
	}
	_ = f.Remove(ctx, "c")
	if err := Ended(ctx, f, "c"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("a container that was removed: %v", err)
	}
	// Docker not answering says nothing about the container.
	f.Unavailable = true
	if err := Ended(ctx, f, "c"); err != nil {
		t.Errorf("a daemon that did not answer was read as an ended container: %v", err)
	}
}

// ReadFile must copy, not exec: a `docker exec` while k3s starts is what
// leaves it with no cgroup controllers (see k3s/cluster.go).
func TestARealReadFileCopiesWithoutRunningAnything(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") == "" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run against a real daemon")
	}
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("no docker daemon")
	}
	ctx := context.Background()
	c := NewCLI()
	const name = "nimbus-test-readfile"
	_ = c.Remove(ctx, name)
	if _, err := c.Run(ctx, RunOptions{Name: name, Image: "alpine:3.20",
		Entrypoint: "sh", Args: []string{"-c", "echo hello > /etc/greeting; exit 7"}}); err != nil {
		t.Fatal(err)
	}
	defer c.Remove(ctx, name)
	// Its process has ended, so an exec could not have read this.
	var out []byte
	var err error
	for i := 0; i < 50; i++ {
		if out, err = c.ReadFile(ctx, name, "/etc/greeting"); err == nil && Ended(ctx, c, name) != nil {
			break
		}
	}
	if string(out) != "hello\n" {
		t.Fatalf("ReadFile gave %q, %v", out, err)
	}
	if err := Ended(ctx, c, name); err == nil || !strings.Contains(err.Error(), "exit code 7") {
		t.Errorf("the ended container: %v", err)
	}
	if _, err := c.ReadFile(ctx, name, "/etc/nope"); err == nil {
		t.Error("a file that is not there was read")
	}
	var nf *NotFoundError
	if _, err := c.ReadFile(ctx, "nimbus-test-nosuch", "/x"); !errors.As(err, &nf) {
		t.Errorf("a container that is not there: %v", err)
	}
}
