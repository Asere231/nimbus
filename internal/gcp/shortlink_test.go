package gcp

import (
	"net/http"
	"testing"
)

// The partial URLs Compute accepts. Its v1 schema (revision 20261204, read
// 2026-12-11) lists `global/networks/default` and
// `regions/region/subnetworks/subnetwork` as valid beside the full forms.
// Nimbus took anything without `projects/` for a bare network name, so a
// firewall rule on `global/networks/np` was stored on
// `.../global/networks/global/networks/np`, and the network deleted under it.

const compute = base + computeBase

func TestLinkForResolvesEverySpelling(t *testing.T) {
	s := newTestServer(t)
	for ref, want := range map[string]string{
		"":                                   "",
		"np":                                 compute + "global/networks/np",
		"global/networks/np":                 compute + "global/networks/np",
		"/global/networks/np":                compute + "global/networks/np",
		"regions/us-central1/subnetworks/sp": compute + "regions/us-central1/subnetworks/sp",
		"zones/us-central1-a/machineTypes/e2-micro":                                      compute + "zones/us-central1-a/machineTypes/e2-micro",
		"projects/other/global/networks/np":                                              base + "/compute/v1/projects/other/global/networks/np",
		"https://www.googleapis.com/compute/v1/projects/nimbus-local/global/networks/np": compute + "global/networks/np",
		// Names that only begin like a scope are names.
		"global-net": compute + "global/networks/global-net",
		"regions":    compute + "global/networks/regions",
	} {
		if got := s.linkFor(ref); got != want {
			t.Errorf("linkFor(%q)\n  %s\nwant\n  %s", ref, got, want)
		}
	}
}

// Every resource that names a network or subnetwork by a partial URL is
// stored with the full one and holds what it names.
func TestAPartialURLIsStoredInFullAndSeenByTheGuard(t *testing.T) {
	const net = `"network":"global/networks/np"`
	const sub = `"subnetwork":"regions/us-central1/subnetworks/sp"`
	full := compute + "global/networks/np"
	for _, c := range []struct{ name, collection, body string }{
		{"subnetwork", inUseRegion + "subnetworks", `{"name":"x","ipCidrRange":"10.1.0.0/24",` + net + `}`},
		{"firewall", computeBase + "global/firewalls", `{"name":"x",` + net + `}`},
		{"route", computeBase + "global/routes", `{"name":"x","destRange":"10.9.0.0/16",` + net + `}`},
		{"router", inUseRegion + "routers", `{"name":"x",` + net + `}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newTestServer(t)
			makeNetwork(t, s, "np")
			must(t, s, http.MethodPost, c.collection, c.body)
			if got := must(t, s, http.MethodGet, c.collection+"/x", "")["network"]; got != full {
				t.Errorf("network = %v, want %s", got, full)
			}
			if rec, _ := call(t, s, http.MethodDelete, computeBase+"global/networks/np", ""); rec.Code != http.StatusBadRequest {
				t.Errorf("the network deleted under it: %d", rec.Code)
			}
		})
	}
	t.Run("instance", func(t *testing.T) {
		s := newTestServer(t)
		makeNetwork(t, s, "np")
		makeSubnet(t, s, "sp", "np")
		makeVM(t, s, "on-net", `{`+net+`}`)
		makeVM(t, s, "on-sub", `{`+sub+`}`)
		if got := nic0(t, s, "on-net")["network"]; got != full {
			t.Errorf("network = %v", got)
		}
		nic := nic0(t, s, "on-sub")
		if nic["subnetwork"] != compute+"regions/us-central1/subnetworks/sp" || nic["network"] != full {
			t.Errorf("interface = %v", nic)
		}
		vm := must(t, s, http.MethodGet, inUseZone+"instances/on-sub", "")
		if want := compute + "zones/us-central1-a/machineTypes/e2-micro"; vm["machineType"] != want {
			t.Errorf("machineType = %v, want %s", vm["machineType"], want)
		}
		for _, p := range []string{inUseRegion + "subnetworks/sp", computeBase + "global/networks/np"} {
			if rec, _ := call(t, s, http.MethodDelete, p, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("DELETE %s: %d", p, rec.Code)
			}
		}
	})
	t.Run("cluster", func(t *testing.T) {
		s := newGKETestServer(t)
		makeNetwork(t, s, "np")
		makeSubnet(t, s, "sp", "np")
		makeCluster(t, s, "c", "global/networks/np", "regions/us-central1/subnetworks/sp")
		cfg := must(t, s, http.MethodGet, clusterPath+"/c", "")["networkConfig"].(map[string]any)
		// "The relative name of the ... network", in the container API's words.
		if cfg["network"] != "projects/nimbus-local/global/networks/np" ||
			cfg["subnetwork"] != "projects/nimbus-local/regions/us-central1/subnetworks/sp" {
			t.Errorf("networkConfig = %v", cfg)
		}
		for _, p := range []string{inUseRegion + "subnetworks/sp", computeBase + "global/networks/np"} {
			if rec, _ := call(t, s, http.MethodDelete, p, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("DELETE %s: %d", p, rec.Code)
			}
		}
	})
}

func nic0(t *testing.T, s *Server, vm string) map[string]any {
	t.Helper()
	nics := must(t, s, http.MethodGet, inUseZone+"instances/"+vm, "")["networkInterfaces"].([]any)
	return nics[0].(map[string]any)
}

// "If neither the network nor the subnetwork is specified, the default
// network global/networks/default is used", for an instance; the schema says
// the same of a firewall rule.
func TestNoNetworkMeansTheDefaultOne(t *testing.T) {
	const want = compute + "global/networks/default"
	s := newTestServer(t)
	must(t, s, http.MethodPost, computeBase+"global/firewalls", `{"name":"fw"}`)
	makeVM(t, s, "vm", `{}`)
	if got := must(t, s, http.MethodGet, computeBase+"global/firewalls/fw", "")["network"]; got != want {
		t.Errorf("firewall network = %v, want %s", got, want)
	}
	if got := nic0(t, s, "vm")["network"]; got != want {
		t.Errorf("instance network = %v, want %s", got, want)
	}
	// Nimbus starts without a default network, where a new project has one.
	// Nothing may hang off a parent that is not there.
	for _, id := range []string{compute + "global/firewalls/fw", compute + "zones/us-central1-a/instances/vm"} {
		res, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if res.ParentID != s.projectSelfLink() {
			t.Errorf("%s has parent %s, want the project", id, res.ParentID)
		}
	}

	// With one, both are users of it.
	s = newTestServer(t)
	makeNetwork(t, s, "default")
	makeVM(t, s, "vm", `{}`)
	wantInUse(t, s, computeBase+"global/networks/default",
		inUseMessage("network", "global/networks/default", "zones/us-central1-a/instances/vm"))
	must(t, s, http.MethodDelete, inUseZone+"instances/vm", "")
	must(t, s, http.MethodPost, computeBase+"global/firewalls", `{"name":"fw"}`)
	wantInUse(t, s, computeBase+"global/networks/default",
		inUseMessage("network", "global/networks/default", "global/firewalls/fw"))

	// An interface that names only a subnetwork is on that one's network,
	// and the schema gives the other kinds no default.
	makeNetwork(t, s, "n")
	makeSubnet(t, s, "a", "n")
	makeVM(t, s, "onsub", onSubnet("a"))
	if got := nic0(t, s, "onsub")["network"]; got != compute+"global/networks/n" {
		t.Errorf("an instance on a subnetwork is on %v", got)
	}
	must(t, s, http.MethodPost, inUseRegion+"routers", `{"name":"r"}`)
	if got, ok := must(t, s, http.MethodGet, inUseRegion+"routers/r", "")["network"]; ok {
		t.Errorf("a router was given network %v", got)
	}
}
