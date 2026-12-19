package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// A server with no data directory still needs a few files on disk: a Cloud
// Function's unpacked code, and the webhook kubeconfigs a cluster's API server
// reads. They used to go under a fixed name in the system temp directory --
// $TMPDIR/nimbus-gcf, nimbus-gcp, nimbus-aws, nimbus-azure -- which every
// Nimbus on the machine shared. Measured 2026-12-18 with eight test
// processes: one deploying a function rewrote or removed the main.py and
// Dockerfile another was building from, and one deleting a cluster removed
// the kubeconfigs another's same-named cluster had mounted. So each process
// gets a root of its own, and each server in it a directory of its own.

var scratch struct {
	once sync.Once
	root string
	err  error
	n    atomic.Int64
}

// ScratchDir creates and returns a directory for one server that has no data
// directory, named for its cloud. Absolute, always: a relative one would
// resolve against the working directory, the mistake that once committed a
// function app's vendored packages to git.
func ScratchDir(cloud string) (string, error) {
	scratch.once.Do(func() {
		scratch.root, scratch.err = os.MkdirTemp("", fmt.Sprintf("nimbus-%d-", os.Getpid()))
		if scratch.err == nil {
			scratch.root, scratch.err = filepath.Abs(scratch.root)
		}
	})
	if scratch.err != nil {
		return "", scratch.err
	}
	dir := filepath.Join(scratch.root, fmt.Sprintf("%s-%d", cloud, scratch.n.Add(1)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// RemoveScratch removes one server's directory, and the process's root with it
// once nothing else is in it. Only ever a directory ScratchDir made: anything
// else is left alone, so a server given a data directory cannot have it
// removed by mistake.
func RemoveScratch(dir string) {
	if dir == "" || scratch.root == "" || filepath.Dir(dir) != scratch.root || !strings.HasPrefix(dir, scratch.root+string(filepath.Separator)) {
		return
	}
	_ = os.RemoveAll(dir)
	_ = os.Remove(scratch.root) // fails while another server's is there, which is right
}
