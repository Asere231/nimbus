package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// A relative --home must reach Docker as an ABSOLUTE path.
//
// Measured 2026-12-05 with `nimbus start --home home3 --clouds
// azure,aws,gcp` from a scratch directory: the server started, and every
// container Nimbus then asked for was refused, because the CA is
// bind-mounted from the home and Docker reads a relative `-v` source as a
// NAMED VOLUME --
//
//	docker run ... -v home3/certs/nimbus-ca.pem:/etc/nimbus/nimbus-ca.pem:ro ...
//	create home3/certs/nimbus-ca.pem: "home3/certs/nimbus-ca.pem" includes
//	invalid characters for a local volume name ... If you intended to pass
//	a host directory, use absolute path
//
// An EC2 instance (`aws ec2 run-instances`, aws-cli 1.40.33) read
// `stopped` and a Lambda `Failed`. Without Azure the CA is not mounted, and
// with `--persist` a Lambda still failed on `-v
// home3/data/lambda/...:/var/task:ro`: every path derived from the home
// had the flaw, not only the CA. So the home is resolved ONCE, right after
// the flags are parsed, and every later use inherits the absolute path.

func TestResolveHomeMakesARelativePathAbsolute(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveHome("home3")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("resolveHome(%q) = %q, not absolute", "home3", got)
	}
	if want := filepath.Join(wd, "home3"); got != want {
		t.Errorf("resolveHome(%q) = %q, want %q", "home3", got, want)
	}
}

// An absolute home is left exactly as it was, so a server started the way
// every handoff so far has started one sees no change at all.
func TestResolveHomeLeavesAnAbsolutePathAlone(t *testing.T) {
	abs := t.TempDir()
	got, err := resolveHome(abs)
	if err != nil {
		t.Fatal(err)
	}
	if got != abs {
		t.Errorf("resolveHome(%q) = %q, want it unchanged", abs, got)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// The WIRING, not just the function: the real binary, started from a
// directory with a relative --home, must report an absolute data
// directory -- the same value every bind mount of its files is built
// from. A test of resolveHome alone would pass with start never calling
// it, which is the trap that left vm.Engine.Reattach tested and unused.
func TestARelativeHomeIsAbsoluteInTheRunningServer(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the nimbus binary")
	}
	bin, work := buildNimbus(t), workDir(t)
	// freePort closes its probe before the binary binds the port, and in
	// that gap something else can take it: CI's macOS leg, running other
	// packages' tests at the same time, failed once (run 47606371480) with
	// the server's own "port :49181 is busy: ... address already in use"
	// in its log, after polling a process that had exited at startup for
	// the whole minute. The binary keeps every listener it binds (main.go),
	// so the gap is the test's. A start that exits saying a port is busy is
	// tried again on fresh ports; any other exit fails at once.
	var info struct {
		DataDir string `json:"dataDir"`
	}
	for attempt := 1; ; attempt++ {
		_, busy, err := startServer(t, bin, work, "aws", &info)
		if err == nil {
			break
		}
		if busy && attempt < 5 {
			t.Logf("attempt %d: %v -- trying again on fresh ports", attempt, err)
			continue
		}
		t.Fatal(err)
	}
	// The working directory as the OS reports it: on macOS t.TempDir is
	// under /var, which is a symlink to /private/var, and Abs does not
	// resolve symlinks -- so compare against what the process saw.
	want := filepath.Join(work, "home3", "data")
	if !filepath.IsAbs(info.DataDir) {
		t.Fatalf("a relative --home reached the server as data directory %q", info.DataDir)
	}
	if real, err := filepath.EvalSymlinks(info.DataDir); err == nil {
		if w, err := filepath.EvalSymlinks(want); err == nil && real != w {
			t.Errorf("data directory %q is not %q", info.DataDir, want)
		}
	}
}

// lockedLog is the server's output, written by exec's copying goroutines
// while the test may read it.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startServer starts the binary in work with --home home3 on fresh ports and
// waits for /api/info to answer into info. The process is left running for the
// test and stopped at cleanup. ports is by flag name. busy reports that it
// exited because one of its ports was taken.
func startServer(t *testing.T, bin, work, clouds string, info any, more ...string) (ports map[string]int, busy bool, err error) {
	t.Helper()
	ports = map[string]int{}
	args := []string{"start", "--home", "home3", "--persist", "--clouds", clouds}
	for _, name := range []string{"ui-port", "aws-port", "aws-tls-port", "azure-port", "azure-http-port", "gcp-port"} {
		ports[name] = freePort(t)
		args = append(args, "--"+name, fmt.Sprint(ports[name]))
	}
	args = append(args, more...)
	ui := ports["ui-port"]
	cmd := exec.Command(bin, args...)
	cmd.Dir = work
	log := &lockedLog{}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return ports, false, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	deadline := time.Now().Add(60 * time.Second)
	for {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/info", ui))
		if err == nil {
			err = json.NewDecoder(resp.Body).Decode(info)
			resp.Body.Close()
			if err == nil {
				return ports, false, nil
			}
		}
		select {
		case <-exited:
			out := log.String()
			return ports, strings.Contains(out, "is busy"), fmt.Errorf("the server exited before answering /api/info:\n%s", out)
		default:
		}
		if time.Now().After(deadline) {
			return ports, false, fmt.Errorf("the server never answered /api/info: %v\n%s", err, log.String())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func buildNimbus(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "nimbus")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func workDir(t *testing.T) string {
	t.Helper()
	// Not t.TempDir: on Windows a directory that is some process's working
	// directory cannot be deleted, and a killed server -- or a docker CLI
	// child it started there -- can still hold it when cleanup runs. CI's
	// Windows leg failed exactly that way ("The process cannot access the
	// file because it is being used by another process"), so removal is
	// retried for a while and then only logged: the directory is under the
	// OS temp directory either way.
	work, err := os.MkdirTemp("", "nimbus-relhome-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for i := 0; i < 50; i++ {
			if err = os.RemoveAll(work); err == nil {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Logf("could not remove %s: %v", work, err)
	})
	return work
}
