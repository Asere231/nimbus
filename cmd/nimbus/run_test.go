package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/ui"
)

// TestChildProcess is not a test: it is the command the tests below wrap.
func TestChildProcess(t *testing.T) {
	mode := os.Getenv("NIMBUS_TEST_CHILD")
	if mode == "" {
		t.Skip("only as a child of the run tests")
	}
	switch mode {
	case "echo":
		in, _ := io.ReadAll(os.Stdin)
		fmt.Printf("out:%s", in)
		fmt.Fprint(os.Stderr, "err")
		os.Exit(7)
	case "wait":
		fmt.Println("ready")
		time.Sleep(time.Minute)
	}
}

func runUI(t *testing.T) (string, *core.Bus) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ui.Handler(store, bus, ui.Info{}, nil, nil, nil, nil))
	t.Cleanup(srv.Close)
	return srv.URL, bus
}

func child(t *testing.T, bin, mode string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"run"}, args...)...)
	cmd.Env = append(os.Environ(), "NIMBUS_TEST_CHILD="+mode)
	return cmd
}

// The command keeps its input, its output, its errors and its exit status, and
// what it did is one run with its name.
func TestRunWrapsACommand(t *testing.T) {
	bin := buildNimbus(t)
	url, bus := runUI(t)
	cmd := child(t, bin, "echo", "--ui", url, "--name", "my apply", "--", os.Args[0], "-test.run=TestChildProcess")
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("hello"), &out, &errs
	_ = cmd.Run()
	if code := cmd.ProcessState.ExitCode(); code != 7 {
		t.Errorf("exit %d, want the command's 7", code)
	}
	if out.String() != "out:hello" || errs.String() != "err" {
		t.Errorf("stdout %q, stderr %q", out.String(), errs.String())
	}
	runs := core.Runs(bus.AllEvents())
	if len(runs) != 1 || len(runs[0].Marks) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if m := runs[0].Marks[0]; m.Name != "my apply" || m.Exit == nil || *m.Exit != 7 {
		t.Errorf("mark %+v", m)
	}
}

// With no Nimbus to mark the run, or with an older one, the command is not
// run: it would be an apply nobody can replay, or one against something else.
func TestRunRefusesWithoutNimbus(t *testing.T) {
	bin := buildNimbus(t)
	old := httptest.NewServer(nil) // answers 404
	defer old.Close()
	gone := httptest.NewServer(nil)
	gone.Close()
	for name, url := range map[string]string{"down": gone.URL, "older": old.URL} {
		cmd := child(t, bin, "echo", "--ui", url, "--", os.Args[0], "-test.run=TestChildProcess")
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != 1 {
			t.Errorf("%s: exit %d, want 1", name, code)
		}
		if strings.Contains(string(out), "out:") || !strings.Contains(string(out), "was not run") {
			t.Errorf("%s: %s", name, out)
		}
	}
	// Nor does a run that never began leave a mark.
	url, bus := runUI(t)
	cmd := child(t, bin, "echo", "--ui", url, "--", "no-such-command-here")
	if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 127 {
		t.Errorf("a missing command: exit %d %s", cmd.ProcessState.ExitCode(), out)
	}
	if n := len(bus.AllEvents()); n != 0 {
		t.Errorf("%d events, want none", n)
	}
	cmd = child(t, bin, "echo", "--ui", url)
	if _ = cmd.Run(); cmd.ProcessState.ExitCode() != 2 {
		t.Errorf("no command: exit %d, want 2", cmd.ProcessState.ExitCode())
	}
}

// Stopping the wrapper stops the command, and the run ends rather than being
// left open.
func TestStoppingTheWrapperStopsTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGTERM to pass on")
	}
	bin := buildNimbus(t)
	url, bus := runUI(t)
	cmd := child(t, bin, "wait", "--ui", url, "--", os.Args[0], "-test.run=TestChildProcess")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stdout, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_ = cmd.Process.Signal(syscall.SIGTERM)
	_ = cmd.Wait()
	if time.Since(began) > 30*time.Second {
		t.Error("the command was not stopped")
	}
	if code := cmd.ProcessState.ExitCode(); code != 128+15 {
		t.Errorf("exit %d, want 143, what a shell gives for a command SIGTERM ended", code)
	}
	runs := core.Runs(bus.AllEvents())
	if len(runs) != 1 || runs[0].Marks[0].Exit == nil || *runs[0].Marks[0].Exit != 143 {
		t.Errorf("runs %+v", runs)
	}
}

// A command under nohup outlives its terminal, wrapped or not: a signal the
// wrapper was told to ignore stays ignored, by it and by the command.
func TestAnIgnoredSignalStaysIgnored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGHUP to ignore")
	}
	bin := buildNimbus(t)
	url, _ := runUI(t)
	cmd := exec.Command("sh", "-c", `trap "" HUP; exec "$@"`, "sh", bin, "run", "--ui", url, "--", os.Args[0], "-test.run=TestChildProcess")
	cmd.Env = append(os.Environ(), "NIMBUS_TEST_CHILD=wait")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stdout, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Process.Signal(syscall.SIGHUP)
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	select {
	case <-ended:
		t.Fatalf("SIGHUP ended it: %v", cmd.ProcessState)
	case <-time.After(time.Second):
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	<-ended
	if code := cmd.ProcessState.ExitCode(); code != 128+15 {
		t.Errorf("exit %d, want 143", code)
	}
}

// The name is shown and journalled, and a command line may hold a password.
func TestTheNameStopsBeforeAnythingSecret(t *testing.T) {
	for _, c := range []struct {
		want string
		args []string
	}{
		{"terraform apply", []string{"/opt/bin/terraform", "apply", "-var", "password=x"}},
		{"terraform", []string{"terraform", "-chdir=infra", "apply"}},
		{"env", []string{"env", "TOKEN=x", "terraform", "apply"}},
		{"az deployment", []string{"az", "deployment", "group", "create"}},
		{"vault login", []string{"vault", "login", "hunter2"}},
		{"sh deploy.sh", []string{"sh", "deploy.sh"}},
		{"curl", []string{"curl", "https://u:p@host/"}},
	} {
		if got := runName(c.args); got != c.want {
			t.Errorf("runName(%q) = %q, want %q", c.args, got, c.want)
		}
	}
	if got := runName([]string{strings.Repeat("é", 400)}); len(got) > 200 || got == "" {
		t.Errorf("a long name came out %d bytes", len(got))
	}
}
