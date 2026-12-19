package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Two servers in one process, and two processes, must never be handed one
// directory. Until 2026-12-18 a memory-only Cloud Function's code lived at
// $TMPDIR/nimbus-gcf/functions/fn-..., the same path for every Nimbus on the
// machine: eight test processes deploying the same function name clobbered
// each other's main.py and Dockerfile, 59 of 64 failure messages.
func TestEachScratchDirectoryIsItsOwn(t *testing.T) {
	a, err := ScratchDir("gcp")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ScratchDir("gcp")
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("two servers were both handed %s", a)
	}
	for _, d := range []string{a, b} {
		if !filepath.IsAbs(d) {
			t.Errorf("%s is not absolute", d)
		}
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s was not created: %v", d, err)
		}
	}
	// Not one of the shared names every process used to agree on.
	for _, shared := range []string{"nimbus-gcf", "nimbus-gcp", "nimbus-aws", "nimbus-azure"} {
		if filepath.Dir(a) == filepath.Join(os.TempDir(), shared) || filepath.Base(filepath.Dir(a)) == shared {
			t.Errorf("%s is under the shared %s", a, shared)
		}
	}
	// The root is this process's: another process's root is a different
	// directory, which is what scratchRoot's pid and random suffix give.
	if filepath.Dir(a) != filepath.Dir(b) {
		t.Errorf("one process has two roots: %s and %s", filepath.Dir(a), filepath.Dir(b))
	}
}

func TestRemovingScratchLeavesNothing(t *testing.T) {
	d, err := ScratchDir("aws")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	RemoveScratch(d)
	if _, err := os.Stat(d); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", d, err)
	}
	// One server's removal is its own: another's survives it.
	other, _ := ScratchDir("aws")
	again, _ := ScratchDir("aws")
	RemoveScratch(again)
	if _, err := os.Stat(other); err != nil {
		t.Errorf("removing one server's scratch took another's: %v", err)
	}
	RemoveScratch("") // a server that never had one
}
