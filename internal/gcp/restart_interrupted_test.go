package gcp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Settling, after a --persist restart, what a creation left unfinished.
//
// With --persist the containers outlive the process deliberately, so a
// goroutine that was bringing something up is abandoned where it stands and
// nothing records how far it got. Azure settles this
// (internal/azure/restart_interrupted.go, 2026-12-06) and AWS since
// 2026-12-10 (internal/aws/restart_interrupted.go); GCP's reattach adopted
// every engine's containers and settled no resource, so a transient state
// stayed for ever.
//
// Measured 2026-12-10 against a --persist scratch server with gcloud
// 592.0.0 and Docker Desktop 4.98.0. A GCE instance created with a
// deliberately non-local image (python:3.12) and SIGTERMed during the pull,
// so no container was ever made:
//
//	gcloud compute instances describe vm2 --format="value(status)"
//	  -> PROVISIONING          (immediately after the restart)
//	  -> PROVISIONING          (60 seconds later)
//	  with no container at all
//
// Two controls in the same run: vm1, whose container was adopted, read
// RUNNING; and vm1 stopped by hand read TERMINATED before the restart and
// TERMINATED after it, so a machine somebody switched off is not a failed
// create.
//
// The rule is Azure's, approved for GCP on 2026-12-10: a container that is
// up means the work finished, one that is stopped or restarting means it
// failed, and no container at all means it was interrupted before one was
// made. A restarting container counts as NOT up, because Docker reports one
// as Running with Status "restarting".
//
// GCE has no FAILED status, so a failure settles to TERMINATED -- which is
// also what a machine that is not running reads as, and which keeps it
// startable, the state the 2026-12-10 retry decision needs: starting a
// failed instance boots it again.

func interruptedServer(t *testing.T) (*Server, *docker.Fake, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	f := docker.NewFake()
	s.UseDocker(f)
	return s, f, store
}

func storedField(t *testing.T, store *core.Store, id, field string) string {
	t.Helper()
	res, err := store.Get(id)
	if err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatalf("decoding %s: %v", id, err)
	}
	return str(body[field])
}

func storedBody(t *testing.T, store *core.Store, id string) map[string]any {
	t.Helper()
	res, err := store.Get(id)
	if err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatalf("decoding %s: %v", id, err)
	}
	return body
}

// putInstance stores an instance in the given status, and optionally runs a
// container for it in the given Docker state.
func putInstance(t *testing.T, s *Server, f *docker.Fake, store *core.Store, name, status, container string) string {
	t.Helper()
	id := base + "/compute/v1/projects/nimbus-local/zones/us-central1-a/instances/" + name
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeInstance, Name: name,
		Body: []byte(`{"name":"` + name + `","status":"` + status + `"}`),
	})
	if container != "" {
		cname := "nimbus-gce-" + name + "-deadbeef"
		if _, err := f.Run(context.Background(), docker.RunOptions{
			Name: cname, Image: "debian:12",
			Labels: map[string]string{
				docker.LabelInstance: name, docker.LabelResource: id,
				docker.LabelRole: "instance",
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Running is TRUE for a restarting container -- that is exactly what
		// Docker reports for one in a restart loop, and the whole reason
		// Status has to be consulted.
		f.SetState(cname, container == "running" || container == "restarting", container)
	}
	return id
}

func TestARestartSettlesAProvisioningInstanceFromItsContainer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		container string // "", "running", "exited" or "restarting"
		want      string
	}{
		{"running", "running", "RUNNING"},
		{"exited", "exited", "TERMINATED"},
		{"restarting", "restarting", "TERMINATED"},
		{"none", "", "TERMINATED"},
	} {
		t.Run("with a "+tc.name+" container", func(t *testing.T) {
			s, f, store := interruptedServer(t)
			id := putInstance(t, s, f, store, "vm-"+tc.name, "PROVISIONING", tc.container)

			s.reattach(context.Background())

			if got := storedField(t, store, id, "status"); got != tc.want {
				t.Errorf("status = %q, want %q", got, tc.want)
			}
			// A settled failure says why: a state with no reason sends
			// somebody to Docker for an instance Nimbus knows the fate of.
			if tc.want == "TERMINATED" {
				if reason := storedField(t, store, id, "nimbusStateReason"); reason == "" {
					t.Error("a settled failure records no nimbusStateReason")
				}
			} else if reason := storedField(t, store, id, "nimbusStateReason"); reason != "" {
				t.Errorf("a settled SUCCESS carries a reason: %q", reason)
			}
		})
	}
}

// Only PROVISIONING and STOPPING are settled (STOPPING by finishing the
// stop; see restart_stop_test.go). STAGING is what a start or a reset
// writes, and what a restart should do with one was not measured, so it is
// left exactly as it is.
func TestARestartLeavesANonProvisioningInstanceAlone(t *testing.T) {
	for _, status := range []string{"RUNNING", "TERMINATED", "STAGING"} {
		t.Run(status, func(t *testing.T) {
			s, f, store := interruptedServer(t)
			// No container, which for RUNNING is the case that would be
			// settled if the status were not checked first.
			id := putInstance(t, s, f, store, "vm-"+status, status, "")

			s.reattach(context.Background())

			if got := storedField(t, store, id, "status"); got != status {
				t.Errorf("status = %q, want it left as %q", got, status)
			}
			if reason := storedField(t, store, id, "nimbusStateReason"); reason != "" {
				t.Errorf("an untouched instance gained a reason: %q", reason)
			}
		})
	}
}

// Another cloud's instance is not GCP's to settle. The store and the vm
// engine's role label are shared, so this is the same trap the multi-cloud
// adoption test guards.
func TestARestartDoesNotSettleAnotherCloudsInstance(t *testing.T) {
	s, _, store := interruptedServer(t)
	const id = "i-0aaaaaaaaaaaaaaaa"
	store.Put(&core.Resource{
		ID: id, Cloud: "aws", Type: "AWS::EC2::Instance", Name: "web",
		Body: []byte(`{"status":"PROVISIONING"}`),
	})

	s.reattach(context.Background())

	if got := storedField(t, store, id, "status"); got != "PROVISIONING" {
		t.Errorf("AWS's instance was settled to %q by GCP's restart", got)
	}
}
