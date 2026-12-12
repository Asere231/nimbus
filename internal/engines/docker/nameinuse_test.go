package docker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A container that takes the name between the look and the run is replaced.
// The message is Docker Engine 29.9.2's.
func TestARunReplacesALeftoverOfItsOwnName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in docker is a shell script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
echo "$1" >> "` + dir + `/calls"
if [ "$1" = run ] && [ ! -e "` + dir + `/removed" ]; then
  echo 'docker: Error response from daemon: Conflict. The container name "/x" is already in use by container "abc". You have to remove (or rename) that container to be able to reuse that name.' >&2
  exit 125
fi
[ "$1" = rm ] && touch "` + dir + `/removed"
echo id1
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &CLI{Binary: bin, Timeout: 5 * time.Second}
	id, err := c.Run(context.Background(), RunOptions{Name: "x", Image: "i"})
	if err != nil || id != "id1" {
		t.Fatalf("Run = %q, %v", id, err)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if got := strings.Fields(string(calls)); strings.Join(got, " ") != "run rm run" {
		t.Errorf("docker was asked to %v", got)
	}
}

// Docker holds the name from the moment a `docker run` asks for it, and has no
// container to remove until that run has made one. Measured 2026-12-12 on a
// busy machine: three tries in a row were over before it had, and a GCE
// instance cut short at its create came back TERMINATED.
func TestARunWaitsForANameStillBeingTaken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in docker is a shell script")
	}
	was, pause := nameWait, namePause
	defer func() { nameWait, namePause = was, pause }()
	namePause = 10 * time.Millisecond
	for _, tc := range []struct {
		busy string // how many runs find the name taken
		wait time.Duration
		ok   bool
	}{{"8", 30 * time.Second, true}, {"100000", 300 * time.Millisecond, false}} {
		nameWait = tc.wait
		dir := t.TempDir()
		bin := filepath.Join(dir, "docker")
		script := `#!/bin/sh
[ "$1" = run ] || exit 0
echo run >> "` + dir + `/runs"
if [ $(wc -l < "` + dir + `/runs") -le ` + tc.busy + ` ]; then
  echo 'docker: Error response from daemon: Conflict. The container name "/x" is already in use by container "abc".' >&2
  exit 125
fi
echo id1
`
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		c := &CLI{Binary: bin, Timeout: 5 * time.Second}
		id, err := c.Run(context.Background(), RunOptions{Name: "x", Image: "i"})
		if tc.ok != (err == nil && id == "id1") {
			t.Errorf("taken for %s runs: Run = %q, %v", tc.busy, id, err)
		}
	}
}
