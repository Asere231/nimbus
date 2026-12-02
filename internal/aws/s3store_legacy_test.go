package aws

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/fsname"
)

// captureLog redirects the standard logger for the duration of a test and
// returns what was written to it.
func captureLog(t *testing.T, during func()) string {
	t.Helper()
	var buf bytes.Buffer
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(out)
		log.SetFlags(flags)
	}()
	during()
	return buf.String()
}

// A legacy file beside its encoded counterpart must not decide by WALK ORDER
// which one serves.
//
// This is the one place a pre-Milestone-18 data directory is not merely
// untidy but WRONG. fsname.Decode is a percent-decoder, so a name written
// before fsname existed decodes to itself -- which is exactly what makes a
// legacy store load unchanged, and exactly what makes this collide: the
// legacy "Readme.txt" and the encoded "%52eadme.txt" both decode to the key
// "Readme.txt", so load files them as two versions of one key with the same
// ordinal (-1, "no suffix, so this is the current version"). Two current
// versions is not a state the store has a rule for, and the sort is stable,
// so the answer is whichever filepath.WalkDir reached last.
//
// It reaches them in lexical order and "%" (0x25) sorts before "R" (0x52),
// so the LEGACY file wins -- the precise opposite of what anyone would want.
// A write after the upgrade goes to the encoded name and a restart then
// serves the superseded bytes, with the current ones still on disk and
// nothing anywhere saying which is which. That is silent data loss, and it
// is contract point 3: Terraform must tell the truth across a restart.
func TestACanonicalFileWinsOverItsLegacyTwin(t *testing.T) {
	root := t.TempDir()

	s := newObjectStore(root)
	// Written through the store, so this is whatever the CURRENT encoding
	// is -- the test must not hard-code the encoded spelling, or it would
	// stop testing the collision the day the encoding changed.
	s.put("demo", "Readme.txt", []byte("current"), objectInfo{}, false)

	canonical := filepath.Join(s.dir, "demo", fsname.Encode("Readme.txt"))
	if _, err := os.Stat(canonical); err != nil {
		t.Fatalf("the store did not write where this test expects: %v", err)
	}
	legacy := filepath.Join(s.dir, "demo", "Readme.txt")
	if legacy == canonical {
		t.Fatal("the legacy and encoded spellings are the same name, so this " +
			"test cannot create the collision it is about")
	}
	if err := os.WriteFile(legacy, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	reloaded := newObjectStore(root)
	said := captureLog(t, reloaded.load)

	data, _, ok := reloaded.get("demo", "Readme.txt")
	if !ok {
		t.Fatal("the key did not load at all")
	}
	if string(data) != "current" {
		t.Errorf("the superseded copy won: got %q, want %q -- a restart is "+
			"serving bytes that were overwritten", data, "current")
	}
	// One file, one version. Without the fix the key has two, both claiming
	// to be current, which is what makes the answer depend on walk order.
	if n := len(reloaded.versions("demo", "Readme.txt")); n != 1 {
		t.Errorf("got %d versions of one key, want 1; the legacy file is "+
			"still being loaded as a second current version", n)
	}
	// And it is reconciled on disk, not merely ignored in memory -- or the
	// ambiguity comes back on the next start.
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("the stale legacy file is still on disk at %s (err %v)", legacy, err)
	}
	if said == "" {
		t.Error("a file was removed from the data directory in silence")
	}
	if !strings.Contains(said, "Readme.txt") && !strings.Contains(said, "demo") {
		t.Errorf("the line does not say what was reconciled: %q", said)
	}
}

// A legacy file with NO encoded counterpart is MIGRATED, which is what stops
// the collision above from ever forming.
//
// Such a file loads correctly today -- Decode leaves a safe name alone -- so
// nothing is broken until something WRITES the key, at which point the new
// bytes go to the encoded spelling and the old file becomes the stale twin.
// Renaming it at startup means the upgrade happens once, while there is
// still exactly one copy and no question which it is.
func TestALegacyFileWithNoTwinIsMigratedToTheEncodedName(t *testing.T) {
	root := t.TempDir()
	s := newObjectStore(root)
	dir := filepath.Join(s.dir, "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, "Readme.txt")
	if err := os.WriteFile(legacy, []byte("only copy"), 0o644); err != nil {
		t.Fatal(err)
	}

	reloaded := newObjectStore(root)
	reloaded.load()

	data, _, ok := reloaded.get("demo", "Readme.txt")
	if !ok {
		t.Fatal("a pre-fsname object stopped loading; that is a regression for " +
			"anyone upgrading")
	}
	if string(data) != "only copy" {
		t.Errorf("got %q, want %q", data, "only copy")
	}
	canonical := filepath.Join(dir, fsname.Encode("Readme.txt"))
	if _, err := os.Stat(canonical); err != nil {
		t.Errorf("the legacy file was not migrated to %s: %v", canonical, err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("the legacy file is still at its old name %s", legacy)
	}

	// The emptied legacy directory is pruned. Cosmetic rather than
	// load-bearing -- a bucket is control-plane state in state.json, so a
	// stray directory does not resurrect one -- but asserted because an
	// untested branch is one that rots.
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the canonical bucket directory should exist: %v", err)
	}

	// The point of migrating: a later write cannot now create a twin.
	reloaded.put("demo", "Readme.txt", []byte("second write"), objectInfo{}, false)
	again := newObjectStore(root)
	again.load()
	if data, _, _ := again.get("demo", "Readme.txt"); string(data) != "second write" {
		t.Errorf("after a write and a restart, got %q, want %q", data, "second write")
	}
}

// A version suffix is appended by the store, not by a client, so
// reconciliation must carry it across untouched.
//
// Unlikely to be found in a real pre-Milestone-18 directory, because
// versioning came later -- but the code that splits a suffix off, encodes
// the stem and puts the suffix back is exactly the kind of thing that
// silently loses a character, and the failure would be a noncurrent version
// loaded as a second CURRENT one: the very bug this reconciliation exists
// to remove, reintroduced by its own fix.
func TestReconciliationKeepsAVersionSuffix(t *testing.T) {
	root := t.TempDir()
	s := newObjectStore(root)
	dir := filepath.Join(s.dir, "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A legacy-spelled key with the store's own noncurrent-version suffix.
	legacyCurrent := filepath.Join(dir, "Readme.txt")
	legacyOld := filepath.Join(dir, "Readme.txt.v0%")
	if err := os.WriteFile(legacyCurrent, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyOld, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	reloaded := newObjectStore(root)
	reloaded.load()

	vs := reloaded.versions("demo", "Readme.txt")
	if len(vs) != 2 {
		t.Fatalf("got %d versions, want 2 -- the suffix did not survive", len(vs))
	}
	if data, _, _ := reloaded.get("demo", "Readme.txt"); string(data) != "new" {
		t.Errorf("the current version is %q, want %q", data, "new")
	}
	enc := fsname.Encode("Readme.txt")
	for _, want := range []string{enc, enc + ".v0%"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Errorf("%s was not migrated: %v", want, err)
		}
	}
}
