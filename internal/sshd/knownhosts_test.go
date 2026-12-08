package sshd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

// These tests are about the two test helpers rather than the server, and
// they exist because `UserKnownHostsFile=NUL` is not the Unix idiom it
// looks like: OpenSSH on Windows writes a REAL FILE called NUL in its
// working directory, which under `go test` is the package directory. So
// the suite littered the repository, and -- worse -- it REMEMBERED every
// host key it was told to discard, which is the opposite of the
// isolation the option was set for. A test server mints a fresh host key
// and takes an ephemeral port, so a reused port with a changed key is the
// one case StrictHostKeyChecking=no does not wave through.
//
// A device is not a regular file on either platform, so these assertions
// catch "NUL" and "/dev/null" alike and run on all three CI legs. That
// matters: the bug survived because the Windows spelling was a fork only
// one leg ever exercised.

// knownHostsOfARun asserts that one run really was given a private,
// writable known_hosts file of its own, and returns its single entry.
func knownHostsOfARun(t *testing.T, path string) string {
	t.Helper()
	if path == "" {
		t.Fatal("the helper did not report the known_hosts file it used")
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("known_hosts %q is not an absolute path, so where the client wrote depends on its working directory", path)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("known_hosts %q: %v -- the client was told to remember the host key somewhere it did not write", path, err)
	}
	// NUL and /dev/null both Stat successfully, as devices. Only a
	// regular file means the run had somewhere of its own.
	if !st.Mode().IsRegular() {
		t.Fatalf("known_hosts %q is not a regular file (mode %v): a device discards the host key for this run and, on Windows, is written as an ordinary file in the package directory", path, st.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("known_hosts %q holds %d entries, want exactly 1 (this run's server):\n%s", path, len(lines), data)
	}
	return lines[0]
}

func TestEachRunOfTheSharedHelperGetsItsOwnKnownHostsFile(t *testing.T) {
	sshdtest.Require(t)
	key, pub := sshdtest.Keygen(t)

	first := sshdtest.Run(t, startServer(t, "root", pub), key, "root", "", "echo one")
	second := sshdtest.Run(t, startServer(t, "root", pub), key, "root", "", "echo two")

	a := knownHostsOfARun(t, first.KnownHosts)
	b := knownHostsOfARun(t, second.KnownHosts)
	if first.KnownHosts == second.KnownHosts {
		t.Fatalf("both runs used %q, so the second inherited the first run's host key", first.KnownHosts)
	}
	if a == b {
		t.Fatalf("two servers reported the same host entry %q; each test server mints its own key", a)
	}
}

func TestEachRunOfTheLocalHelperGetsItsOwnKnownHostsFile(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")

	first := runSSH(t, startServer(t, "root", pub), key, "root", "", nil, "echo one")
	second := runSSH(t, startServer(t, "root", pub), key, "root", "", nil, "echo two")

	knownHostsOfARun(t, first.knownHosts)
	knownHostsOfARun(t, second.knownHosts)
	if first.knownHosts == second.knownHosts {
		t.Fatalf("both runs used %q, so the second inherited the first run's host key", first.knownHosts)
	}
}

func TestDrivingTheClientLeavesNoDeviceNamedFileInThePackageDirectory(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)
	runSSH(t, port, key, "root", "", nil, "echo one")
	sshdtest.Run(t, port, key, "root", "", "echo two")

	// Asserted absolutely rather than as a before/after diff: the first
	// version of this test diffed, and PASSED against the bug, because
	// the two tests above it in this file had already made the file by
	// the time the "before" snapshot was taken.
	//
	// Listed by NAME rather than with os.Stat: on Windows os.Stat("NUL")
	// succeeds whether or not a file of that name exists, because the
	// name resolves to the device.
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if reservedDeviceNames[strings.ToUpper(e.Name())] {
			t.Errorf("the suite left %q in the package directory: a Windows reserved device name passed to a client as a file path is written as an ordinary file. Delete it with Git Bash `rm` -- PowerShell and .NET cannot, because the name resolves to the device.", e.Name())
		}
	}
}

// reservedDeviceNames are the names Windows resolves to a device rather
// than to a file. Passing one to a program as "throw this away" is the
// Unix idiom and does the opposite here, so none of them may appear as a
// file in the tree.
var reservedDeviceNames = func() map[string]bool {
	m := map[string]bool{"NUL": true, "CON": true, "PRN": true, "AUX": true}
	for i := '1'; i <= '9'; i++ {
		m["COM"+string(i)] = true
		m["LPT"+string(i)] = true
	}
	return m
}()
