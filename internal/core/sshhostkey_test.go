package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The host key is what known_hosts remembers, so it must survive a restart:
// a new one every start would make every `ssh` after a restart print the
// man-in-the-middle warning, which teaches people to ignore it.
func TestTheSSHHostKeyIsStableAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	first, err := EnsureSSHHostKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureSSHHostKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Equal(second) {
		t.Error("a second start made a different host key")
	}
	path := filepath.Join(dir, SSHHostKeyFile)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("host key mode = %v, want 0600", fi.Mode().Perm())
	}
}

// Two homes are two machines.
func TestEachHomeHasItsOwnSSHHostKey(t *testing.T) {
	a, err := EnsureSSHHostKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := EnsureSSHHostKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if a.Equal(b) {
		t.Error("two homes share a host key")
	}
}
