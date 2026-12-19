package gcp

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Deleting a subnetwork or a network that something still uses.
//
// Measured with gcloud 592.0.0 on 2026-12-11, before: `networks subnets
// delete` and `networks delete` answered 200 whatever was on them, took the
// instances, the clusters and everything else beneath out of the store, and
// left their containers running with nothing that referred to them.

const (
	inUseRegion = computeBase + "regions/us-central1/"
	inUseZone   = computeBase + "zones/us-central1-a/"
)

func makeNetwork(t *testing.T, s *Server, name string) {
	t.Helper()
	must(t, s, http.MethodPost, computeBase+"global/networks",
		fmt.Sprintf(`{"name":%q,"autoCreateSubnetworks":false}`, name))
}

func makeSubnet(t *testing.T, s *Server, name, network string) {
	t.Helper()
	must(t, s, http.MethodPost, inUseRegion+"subnetworks", fmt.Sprintf(
		`{"name":%q,"ipCidrRange":"10.1.0.0/24","network":"projects/nimbus-local/global/networks/%s"}`, name, network))
}

// makeVM creates an instance with the given network interfaces.
func makeVM(t *testing.T, s *Server, name string, nics ...string) {
	t.Helper()
	must(t, s, http.MethodPost, inUseZone+"instances", fmt.Sprintf(
		`{"name":%q,"machineType":"zones/us-central1-a/machineTypes/e2-micro","networkInterfaces":[%s]}`,
		name, strings.Join(nics, ",")))
}

func onSubnet(name string) string {
	return `{"subnetwork":"projects/nimbus-local/regions/us-central1/subnetworks/` + name + `"}`
}

func onNetwork(name string) string {
	return `{"network":"projects/nimbus-local/global/networks/` + name + `"}`
}

func makeCluster(t *testing.T, s *Server, name, network, subnetwork string) {
	t.Helper()
	must(t, s, http.MethodPost, clusterPath, fmt.Sprintf(
		`{"cluster":{"name":%q,"initialNodeCount":1,"network":%q,"subnetwork":%q}}`, name, network, subnetwork))
}

// wantInUse deletes path and requires the refusal real Compute gives, word
// for word, and that the resource is still there afterwards.
func wantInUse(t *testing.T, s *Server, path, message string) {
	t.Helper()
	rec, doc := call(t, s, http.MethodDelete, path, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE %s: status %d, want 400: %s", path, rec.Code, rec.Body)
	}
	e, _ := doc["error"].(map[string]any)
	if e["message"] != message {
		t.Errorf("message\n  %v\nwant\n  %s", e["message"], message)
	}
	first, _ := e["errors"].([]any)[0].(map[string]any)
	if first["reason"] != "resourceInUseByAnotherResource" {
		t.Errorf("reason = %v, want resourceInUseByAnotherResource", first["reason"])
	}
	must(t, s, http.MethodGet, path, "")
}

func inUseMessage(kind, resource, user string) string {
	return fmt.Sprintf("The %s resource 'projects/nimbus-local/%s' is already being used by 'projects/nimbus-local/%s'",
		kind, resource, user)
}

func TestASubnetworkWithAnInstanceIsNotDeleted(t *testing.T) {
	s := newTestServer(t)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	makeVM(t, s, "vm", onSubnet("a"))

	wantInUse(t, s, inUseRegion+"subnetworks/a",
		inUseMessage("subnetwork", "regions/us-central1/subnetworks/a", "zones/us-central1-a/instances/vm"))
	must(t, s, http.MethodGet, inUseZone+"instances/vm", "")

	// A refusal changes nothing, the network's own list included.
	net := must(t, s, http.MethodGet, computeBase+"global/networks/n", "")
	if subs, _ := net["subnetworks"].([]any); len(subs) != 1 {
		t.Errorf("the network lists %v after a refused delete, want the subnetwork still", subs)
	}

	// The instance first, then the subnetwork, then the network: the order
	// Google's page gives.
	for _, path := range []string{inUseZone + "instances/vm", inUseRegion + "subnetworks/a"} {
		must(t, s, http.MethodDelete, path, "")
		if rec, _ := call(t, s, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s after its delete: %d, want 404", path, rec.Code)
		}
	}
	net = must(t, s, http.MethodGet, computeBase+"global/networks/n", "")
	if subs, _ := net["subnetworks"].([]any); len(subs) != 0 {
		t.Errorf("the network still lists %v", subs)
	}
	must(t, s, http.MethodDelete, computeBase+"global/networks/n", "")
}

// Every state an instance can be in holds its subnetwork. Google's page says
// to delete the instances, not to stop them.
func TestAnInstanceInAnyStateHoldsItsSubnetwork(t *testing.T) {
	for _, status := range []string{"PROVISIONING", "STAGING", "RUNNING", "STOPPING", "TERMINATED"} {
		s := newTestServer(t)
		makeNetwork(t, s, "n")
		makeSubnet(t, s, "a", "n")
		makeVM(t, s, "vm", onSubnet("a"))
		if err := s.store.Update(s.instanceLink("zones/us-central1-a", "vm"), func(b map[string]any) error {
			b["status"] = status
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if rec, _ := call(t, s, http.MethodDelete, inUseRegion+"subnetworks/a", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", status, rec.Code)
		}
	}
}

// Only the first interface decides where an instance is drawn, so a
// subnetwork used by a second one was never its parent.
func TestASecondInterfaceHoldsItsSubnetworkAndNetwork(t *testing.T) {
	s := newTestServer(t)
	for _, n := range []string{"1", "2"} {
		makeNetwork(t, s, "n"+n)
		makeSubnet(t, s, "s"+n, "n"+n)
	}
	makeVM(t, s, "vm", onSubnet("s1"), onSubnet("s2"))
	wantInUse(t, s, inUseRegion+"subnetworks/s2",
		inUseMessage("subnetwork", "regions/us-central1/subnetworks/s2", "zones/us-central1-a/instances/vm"))
	wantInUse(t, s, computeBase+"global/networks/n2",
		inUseMessage("network", "global/networks/n2", "zones/us-central1-a/instances/vm"))
}

// A neighbour whose name only begins the same, or sits in another region,
// is not a user.
func TestOnlyItsOwnUsersHoldASubnetwork(t *testing.T) {
	s := newGKETestServer(t)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	makeSubnet(t, s, "a-two", "n")
	must(t, s, http.MethodPost, computeBase+"regions/us-east1/subnetworks",
		`{"name":"a","ipCidrRange":"10.2.0.0/24","network":"projects/nimbus-local/global/networks/n"}`)
	makeVM(t, s, "vm", onSubnet("a-two"))
	makeCluster(t, s, "c", "n", "a-two")
	makeCluster(t, s, "bare", "n", "")
	makeVM(t, s, "east", `{"subnetwork":"projects/nimbus-local/regions/us-east1/subnetworks/a"}`)
	must(t, s, http.MethodDelete, inUseRegion+"subnetworks/a", "")
}

func TestANetworkIsHeldByEverythingThatNamesIt(t *testing.T) {
	const net = `"network":"projects/nimbus-local/global/networks/n"`
	for _, c := range []struct {
		name, collection, body, user string
	}{
		{"subnetwork", inUseRegion + "subnetworks", `{"name":"x","ipCidrRange":"10.1.0.0/24",` + net + `}`, "regions/us-central1/subnetworks/x"},
		{"firewall", computeBase + "global/firewalls", `{"name":"x",` + net + `}`, "global/firewalls/x"},
		{"route", computeBase + "global/routes", `{"name":"x","destRange":"10.9.0.0/16",` + net + `}`, "global/routes/x"},
		{"router", inUseRegion + "routers", `{"name":"x",` + net + `}`, "regions/us-central1/routers/x"},
		{"instance", inUseZone + "instances", `{"name":"x","networkInterfaces":[{` + net + `}]}`, "zones/us-central1-a/instances/x"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			makeNetwork(t, s, "n")
			makeNetwork(t, s, "other")
			must(t, s, http.MethodPost, c.collection, c.body)
			wantInUse(t, s, computeBase+"global/networks/n", inUseMessage("network", "global/networks/n", c.user))
			// The user is untouched, the unused network goes, and once the
			// user has gone so does this one.
			must(t, s, http.MethodGet, c.collection+"/x", "")
			must(t, s, http.MethodDelete, computeBase+"global/networks/other", "")
			must(t, s, http.MethodDelete, c.collection+"/x", "")
			must(t, s, http.MethodDelete, computeBase+"global/networks/n", "")
		})
	}
}

// One user is named, as every real report of this error names one, and it
// is the one holding a container when there is one.
func TestTheRefusalNamesWhatIsRunningFirst(t *testing.T) {
	s := newGKETestServer(t)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	must(t, s, http.MethodPost, computeBase+"global/firewalls", `{"name":"fw","network":"projects/nimbus-local/global/networks/n"}`)
	wantInUse(t, s, computeBase+"global/networks/n",
		inUseMessage("network", "global/networks/n", "regions/us-central1/subnetworks/a"))
	makeCluster(t, s, "c", "n", "a")
	wantInUse(t, s, computeBase+"global/networks/n",
		inUseMessage("network", "global/networks/n", "locations/us-central1-a/clusters/c"))
	makeVM(t, s, "vm2", onSubnet("a"))
	makeVM(t, s, "vm1", onSubnet("a"))
	wantInUse(t, s, computeBase+"global/networks/n",
		inUseMessage("network", "global/networks/n", "zones/us-central1-a/instances/vm1"))
}

// A cluster names its network and subnetwork in whichever spelling it was
// sent: the provider's relative names, a full URL, or a bare name, which is
// a subnetwork of the cluster's own region.
func TestAClusterHoldsItsSubnetworkAndNetwork(t *testing.T) {
	const rel = "projects/nimbus-local/"
	for _, c := range []struct{ network, subnetwork string }{
		{rel + "global/networks/n", rel + "regions/us-central1/subnetworks/a"},
		{"https://www.googleapis.com/compute/v1/" + rel + "global/networks/n",
			"https://www.googleapis.com/compute/v1/" + rel + "regions/us-central1/subnetworks/a"},
		{"n", "a"},
	} {
		t.Run(c.subnetwork, func(t *testing.T) {
			s := newGKETestServer(t)
			makeNetwork(t, s, "n")
			makeSubnet(t, s, "a", "n")
			makeCluster(t, s, "c", c.network, c.subnetwork)
			wantInUse(t, s, inUseRegion+"subnetworks/a",
				inUseMessage("subnetwork", "regions/us-central1/subnetworks/a", "locations/us-central1-a/clusters/c"))
			wantInUse(t, s, computeBase+"global/networks/n",
				inUseMessage("network", "global/networks/n", "locations/us-central1-a/clusters/c"))
			must(t, s, http.MethodGet, clusterPath+"/c", "")
		})
	}
}

// A regional cluster's location IS its region.
func TestARegionalClusterHoldsABareSubnetwork(t *testing.T) {
	s := newGKETestServer(t)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	must(t, s, http.MethodPost, "/v1/projects/nimbus-local/locations/us-central1/clusters",
		`{"cluster":{"name":"c","network":"n","subnetwork":"a"}}`)
	wantInUse(t, s, inUseRegion+"subnetworks/a",
		inUseMessage("subnetwork", "regions/us-central1/subnetworks/a", "locations/us-central1/clusters/c"))
}

// heldClusterServer holds every cluster's background work -- its start and
// its stop alike -- until the test ends, so a delete stays in flight for as
// long as the test looks at it.
func heldClusterServer(t *testing.T) *Server {
	t.Helper()
	s := newGKETestServer(t)
	s.gkeMu.Lock()
	t.Cleanup(s.gkeMu.Unlock)
	return s
}

// A cluster's delete answers once its containers are gone (gke_delete_test.go),
// so Terraform no longer asks for the network before then, and a cluster
// still stopping holds its network like any other user. Letting it go was
// how a --persist stop could strand the containers: the network's delete
// took the only record of them.
func TestAClusterBeingDeletedStillHoldsItsNetwork(t *testing.T) {
	s := heldClusterServer(t)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	makeCluster(t, s, "c", "n", "a")
	deleteClusterPending(t, s, "c")
	wantInUse(t, s, inUseRegion+"subnetworks/a",
		inUseMessage("subnetwork", "regions/us-central1/subnetworks/a", "locations/us-central1-a/clusters/c"))
	wantInUse(t, s, computeBase+"global/networks/n",
		inUseMessage("network", "global/networks/n", "locations/us-central1-a/clusters/c"))
	must(t, s, http.MethodGet, clusterPath+"/c", "")
}

// A cluster deleted while it is starting must stay STOPPING when the start
// finishes or fails, or a restart would bring it back instead of finishing
// the delete.
func TestAStartThatEndsDoesNotUndoADelete(t *testing.T) {
	s := heldClusterServer(t)
	makeNetwork(t, s, "n")
	makeCluster(t, s, "c", "n", "")
	deleteClusterPending(t, s, "c")
	id := s.clusterLink("us-central1-a", "c")
	settle := func(status string) {
		_ = s.store.Update(id, settleCluster(status, func(b map[string]any) { b["statusMessage"] = "from " + status }))
	}
	for _, status := range []string{"RUNNING", "ERROR"} {
		settle(status)
		if c := must(t, s, http.MethodGet, clusterPath+"/c", ""); c["status"] != "STOPPING" {
			t.Errorf("a start ending in %s left the cluster %v, want STOPPING", status, c["status"])
		}
	}

	// One nobody has deleted takes what the start says.
	makeCluster(t, s, "live", "n", "")
	id = s.clusterLink("us-central1-a", "live")
	settle("ERROR")
	if c := must(t, s, http.MethodGet, clusterPath+"/live", ""); c["status"] != "ERROR" || c["statusMessage"] != "from ERROR" {
		t.Errorf("a failed start left %v, %v", c["status"], c["statusMessage"])
	}
}

// The same, through the start itself. With no Docker it fails, and the
// failure must not be written over a delete.
func TestAFailedStartLeavesADeletedClusterStopping(t *testing.T) {
	s := newGKETestServer(t)
	makeCluster(t, s, "c", "default", "")
	if err := s.store.Update(s.clusterLink("us-central1-a", "c"), func(b map[string]any) error {
		b["status"] = clusterStopping
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.provisionCluster("us-central1-a", "c")
	if c := must(t, s, http.MethodGet, clusterPath+"/c", ""); c["status"] != clusterStopping {
		t.Errorf("status %v, want STOPPING", c["status"])
	}
}

// Two deletes at once: the second finds it gone, and must not report that it
// deleted something.
func TestDeletingWhatHasJustGoneIsANotFound(t *testing.T) {
	s := newTestServer(t)
	for _, kind := range []string{"networks", "firewalls"} {
		link := base + computeBase + "global/" + kind + "/gone"
		if aerr := s.deleteUnused(kindFor(kind), link); aerr == nil || aerr.Status != http.StatusNotFound {
			t.Errorf("%s: %+v, want a 404", kind, aerr)
		}
	}
}

// The point of the guard: the container outlives a refused delete together
// with the instance that owns it, and goes when the instance does.
func TestARefusedDeleteLeavesTheContainerOwned(t *testing.T) {
	s := newTestServer(t)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	makeVM(t, s, "vm", onSubnet("a"))
	if !waitFor(func() bool { return len(f.Containers()) == 1 }) {
		t.Fatal("the instance's container never started")
	}
	for _, path := range []string{inUseRegion + "subnetworks/a", computeBase + "global/networks/n"} {
		if rec, _ := call(t, s, http.MethodDelete, path, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE %s: %d, want 400", path, rec.Code)
		}
	}
	must(t, s, http.MethodDelete, inUseZone+"instances/vm", "")
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
}

// Another cloud's resource, or a body nothing can read, is not a user and
// must not stop a delete.
func TestResourcesThatAreNotUsersAreIgnored(t *testing.T) {
	s := newTestServer(t)
	makeNetwork(t, s, "n")
	link := base + computeBase + "global/networks/n"
	s.store.Put(&core.Resource{Cloud: "aws", ID: "i-1", Type: TypeInstance, Body: []byte(`{"networkInterfaces":[{"network":"` + link + `"}]}`)})
	s.store.Put(&core.Resource{Cloud: "gcp", ID: "broken", Type: TypeInstance, Body: []byte(`{`)})
	must(t, s, http.MethodDelete, computeBase+"global/networks/n", "")
}
