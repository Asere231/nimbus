package aws

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A write to a cluster made WHILE it provisions must not be lost.
//
// `provisionEKSCluster` and the delete path recorded their outcome by
// loading the cluster, setting two or three fields and handing the whole
// struct back to `saveEKSCluster` -- the get-then-put this project has a
// rule about. It was latent for as long as nothing else wrote a cluster
// body during provisioning, and `UpdateClusterConfig` (2026-12-09) is the
// first thing that does: the mode changed, the call answered Successful,
// and the provisioner's own write restored the old value. Caught by CI's
// -race leg on Linux, whose slowdown widens the window; 4 failures in 12
// locally under -race, and the fix measured 0 in 12.
//
// These tests do NOT rely on winning that race. `docker.Fake.BlockRun`
// parks the provisioning goroutine inside Run, so the write under test
// provably happens BEFORE any outcome write, and `FailRunNext` makes the
// run fail the instant it is released so the outcome is recorded at once
// rather than after a readiness timeout. The Fake's own comment names
// this trap: without it "a create and its completion can land in either
// order and the test passes or fails by timing".

// newBlockedEKSServer is newEKSTestServer with a Fake that is AVAILABLE
// (so provisioning reaches Run) but parked, and whose run then fails.
func newBlockedEKSServer(t *testing.T) (*Server, chan struct{}) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "http://localhost:4702", DataDir: t.TempDir()}, store, bus)
	f := docker.NewFakeFor(t)
	block := make(chan struct{})
	f.BlockRun = block
	f.FailRunNext = []error{errors.New("measure: the run fails at once")}
	s.UseDocker(f)
	return s, block
}

// waitOutOfCreating waits for the provisioning goroutine to record its
// outcome. It polls for a definite state change rather than sleeping a
// guessed interval, and fails rather than returning early.
func waitOutOfCreating(t *testing.T, s *Server, name string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		c, aerr := s.loadEKSCluster(name)
		if aerr == nil && c.Status != "CREATING" {
			return c.Status
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never left CREATING", name)
	return ""
}

func modeOf(t *testing.T, s *Server, name string) string {
	t.Helper()
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		t.Fatalf("loading %s: %v", name, aerr)
	}
	return c.mode()
}

// The provisioner's FAILURE write must not clobber a concurrent change.
// This is the one that was really broken.
func TestAProvisioningFailureDoesNotLoseAConcurrentWrite(t *testing.T) {
	s, block := newBlockedEKSServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)

	// The goroutine is parked inside Run, so this write provably lands
	// before any outcome write -- no race to win.
	if code, got := updateMode(t, s, "nimbus", "c1", authModeBoth); code != 200 {
		t.Fatalf("moving the mode: %d %v", code, got)
	}
	if m := modeOf(t, s, "c1"); m != authModeBoth {
		t.Fatalf("the mode did not take effect at all: %s", m)
	}

	close(block) // the run now fails, and the provisioner records FAILED
	if st := waitOutOfCreating(t, s, "c1"); st != "FAILED" {
		t.Fatalf("status = %s, want FAILED (the run was made to fail)", st)
	}
	if m := modeOf(t, s, "c1"); m != authModeBoth {
		t.Errorf("the provisioner's failure write restored %s, losing the update", m)
	}
}

// The DELETE path writes DELETING the same way, synchronously, so this
// needs no blocking at all -- which also makes it the cheapest guard of
// the three.
func TestTheDeleteWriteDoesNotLoseAConcurrentChange(t *testing.T) {
	s := newEKSTestServer(t)
	makeAccessCluster(t, s, "nimbus", "c1", `{"authenticationMode":"CONFIG_MAP"}`)
	waitOutOfCreating(t, s, "c1") // let provisioning settle first

	if code, _ := updateMode(t, s, "nimbus", "c1", authModeAPI); code != 200 {
		t.Fatal("moving the mode")
	}
	// A sentinel the delete path knows nothing about: it stands for any
	// field a future writer might add, so this guard outlives the one
	// field that exposed the bug.
	if err := s.store.Update(s.eksClusterARN("c1"), func(body map[string]any) error {
		body["nimbusSentinel"] = "survives"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rec, _ := eksAs(t, s, "nimbus", http.MethodDelete, "/clusters/c1", "")
	if rec.Code != 200 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	res, err := s.store.Get(s.eksClusterARN("c1"))
	if err != nil {
		t.Skip("the cluster was removed outright, so there is nothing to clobber")
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body["nimbusSentinel"] != "survives" {
		t.Errorf("the delete write dropped a field it does not own: %v", body["nimbusSentinel"])
	}
	ac, _ := body["accessConfig"].(map[string]any)
	if ac["authenticationMode"] != authModeAPI {
		t.Errorf("the delete write restored the mode to %v", ac["authenticationMode"])
	}
}

// The guard a timing test cannot be, asserted DIRECTLY.
//
// `TestAProvisioningFailureDoesNotLoseAConcurrentWrite` above passes even
// against the bug, and that is worth stating rather than hiding: `fail`
// re-loads the cluster, so its stale window is only the span between its
// own load and its own save -- microseconds, which `BlockRun` cannot park
// inside. The end-to-end symptom was reproducible but not reliable (4
// failures in 12 under -race), and a test that asserts nothing two times
// in three is worse than none.
//
// So the invariant is asserted directly, by reading the source: after an
// outcome is recorded, a cluster's fields are changed through
// `setEKSClusterFields`, and `saveEKSCluster` -- which writes the WHOLE
// struct -- is used only by the create, which legitimately writes the
// whole resource because it is making it. Reading source in a test is
// this package's own precedent (TestEveryModuleImportResolves,
// TestEverySpecTypeHasABadge) and it is what catches the shape rather
// than one instance of it.
//
// Measured, restoring each site in turn: the delete is caught by the
// sentinel test above and by this one; the failure write by the
// end-to-end mode test and by this one; and the ACTIVE write by THIS ONE
// ALONE, because nothing observes a cluster between the moment it is
// ready and the moment that write lands. That third case is why this
// test exists rather than being a tidier way to say what the others
// already say.
func TestOnlyTheCreateWritesAWholeEKSCluster(t *testing.T) {
	src, err := os.ReadFile("eks.go")
	if err != nil {
		t.Fatal(err)
	}
	// The declaration itself, plus the one legitimate caller.
	const want = 2
	if got := strings.Count(string(src), "saveEKSCluster("); got != want {
		t.Errorf("eks.go mentions saveEKSCluster( %d times, want %d "+
			"(its declaration and the create). A new caller writes a whole "+
			"stale struct and loses whatever changed in between; change the "+
			"fields with setEKSClusterFields instead.", got, want)
	}
	for _, forbidden := range []string{
		`c.Status = "FAILED"`,
		`c.Status = "ACTIVE"`,
	} {
		if strings.Contains(string(src), forbidden) {
			t.Errorf("eks.go still sets %s on a loaded struct; record the "+
				"outcome with setEKSClusterFields so a concurrent write is "+
				"not restored", forbidden)
		}
	}
}
