package azure

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// clusterWith builds a managedClusters resource body with the given addon
// profile, so a test can state exactly the configuration it is about.
func clusterWith(t *testing.T, store *core.Store, id string, addons map[string]any) *core.Resource {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"id": id, "name": "aks1", "type": typeManagedCluster,
		"properties": map[string]any{"addonProfiles": addons},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &core.Resource{Cloud: "azure", ID: id, Type: typeManagedCluster, Name: "aks1", Body: body}
	store.Put(r)
	got, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The monitoring add-on's workspace is resolved to the customerId the log
// store is keyed by, which is the whole join this source rests on.
func TestTheMonitoringAddOnResolvesItsWorkspace(t *testing.T) {
	srv, _ := newAppServer(t)
	store := serverOf(t, srv).store
	customerID, _ := newWorkspace(t, srv, "law-aks")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-aks"
	s := serverOf(t, srv)

	cluster := clusterWith(t, store, sub+"/resourceGroups/rg-law/providers/Microsoft.ContainerService/managedClusters/aks1",
		map[string]any{"omsagent": map[string]any{
			"enabled": true,
			"config":  map[string]any{"logAnalyticsWorkspaceResourceID": ws},
		}})
	if got := s.aksWorkspace(cluster); got != strings.ToLower(customerID) {
		t.Errorf("aksWorkspace = %q, want the workspace's customerId %q", got, customerID)
	}
}

// The add-on's `enabled` flag DECIDES.
//
// This is the reason to read the flag rather than the profile's mere
// existence: azurerm writes `enabled = false` to turn Container Insights
// off, and a cluster whose configuration says logs are not being gathered
// must not have them gathered. Collecting anyway would be the accepted-and-
// inert bug inverted -- configuration saying no and the emulator saying yes.
func TestAMonitoringAddOnThatIsOffCollectsNothing(t *testing.T) {
	srv, _ := newAppServer(t)
	store := serverOf(t, srv).store
	newWorkspace(t, srv, "law-off")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-off"
	s := serverOf(t, srv)

	cluster := clusterWith(t, store, sub+"/resourceGroups/rg-law/providers/Microsoft.ContainerService/managedClusters/aksoff",
		map[string]any{"omsagent": map[string]any{
			"enabled": false,
			"config":  map[string]any{"logAnalyticsWorkspaceResourceID": ws},
		}})
	if got := s.aksWorkspace(cluster); got != "" {
		t.Errorf("a disabled add-on resolved to %q; it must collect nothing", got)
	}
}

// A cluster with no add-on, with the add-on but no workspace, or naming a
// workspace that does not exist, all collect nothing -- and none of them is
// an error, because each is an ordinary configuration.
func TestAClusterWithNothingToCollectIntoIsQuiet(t *testing.T) {
	srv, _ := newAppServer(t)
	store := serverOf(t, srv).store
	s := serverOf(t, srv)
	base := sub + "/resourceGroups/rg-law/providers/Microsoft.ContainerService/managedClusters/"

	for name, addons := range map[string]map[string]any{
		"no addons at all":        nil,
		"a different addon":       {"httpApplicationRouting": map[string]any{"enabled": true}},
		"omsagent with no config": {"omsagent": map[string]any{"enabled": true}},
		"omsagent naming a workspace that does not exist": {"omsagent": map[string]any{
			"enabled": true,
			"config": map[string]any{"logAnalyticsWorkspaceResourceID": sub +
				"/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/ghost"},
		}},
	} {
		cluster := clusterWith(t, store, base+strings.ReplaceAll(name, " ", "-"), addons)
		if got := s.aksWorkspace(cluster); got != "" {
			t.Errorf("%s: resolved to %q, want nothing", name, got)
		}
	}
}

// The key's casing does not decide. Clients spell it `omsagent` and
// `omsAgent`, and the config key `logAnalyticsWorkspaceResourceID` has its
// own capitalisation that is easy to get wrong -- ARM resolves everything
// else here without regard to case, so this does too.
func TestTheAddOnKeyIsMatchedWithoutRegardToCase(t *testing.T) {
	srv, _ := newAppServer(t)
	store := serverOf(t, srv).store
	customerID, _ := newWorkspace(t, srv, "law-case")
	ws := sub + "/resourceGroups/rg-law/providers/Microsoft.OperationalInsights/workspaces/law-case"
	s := serverOf(t, srv)

	cluster := clusterWith(t, store, sub+"/resourceGroups/rg-law/providers/Microsoft.ContainerService/managedClusters/akscase",
		map[string]any{"omsAgent": map[string]any{
			"enabled": true,
			"config":  map[string]any{"logAnalyticsWorkspaceResourceId": ws},
		}})
	if got := s.aksWorkspace(cluster); got != strings.ToLower(customerID) {
		t.Errorf("a differently-cased add-on key resolved to %q, want %q", got, customerID)
	}
}

// A poll with no cursor must not repeat what it already ingested.
//
// The API has no cursor, so each read returns the tail and this is the
// de-duplication. Comparing on the last LINE rather than on a timestamp is
// the rule the container-app tailer arrived at the hard way: `sinceTime` is
// second-granular and a busy container writes several lines in one second.
func TestPodLogDeduplicationKeepsOnlyWhatIsNew(t *testing.T) {
	seen := map[string]string{}
	const pod = "pod-1"

	first := newLogLines("one\ntwo\nthree\n", seen, pod)
	if len(first) != 3 {
		t.Fatalf("first read = %v, want three lines", first)
	}
	// The same bytes again, plus one new line.
	second := newLogLines("one\ntwo\nthree\nfour\n", seen, pod)
	if len(second) != 1 || second[0] != "four" {
		t.Errorf("second read = %v, want only [four]", second)
	}
	// Nothing new at all.
	if third := newLogLines("one\ntwo\nthree\nfour\n", seen, pod); len(third) != 0 {
		t.Errorf("third read = %v, want nothing", third)
	}
	// A different pod has its own cursor, or one chatty pod would silence
	// another that happened to write the same line.
	if other := newLogLines("one\ntwo\n", seen, "pod-2"); len(other) != 2 {
		t.Errorf("a second pod's first read = %v, want both lines", other)
	}
}

// An empty ContainerLogV2 is queryable, which is the state of every cluster
// that has not logged yet -- so it must be answered rather than refused for
// an unknown column.
func TestAnEmptyContainerLogTableIsQueryable(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, _ := newWorkspace(t, srv, "law-empty")
	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"ContainerLogV2 | where PodNamespace == \"demo\" | project PodName, LogMessage"}`)
	if q.Code != 200 {
		t.Fatalf("a query against an empty ContainerLogV2 = %d %s, want 200", q.Code, q.Body)
	}
}

// A cluster's own pods are in the store, and neither the workspace nor a list
// of the subscription's resources has them.
func TestSystemPodsAreNotCollectedAndNotListed(t *testing.T) {
	srv, _ := newAppServer(t)
	s := serverOf(t, srv)
	newWorkspace(t, srv, "law-system")
	cluster := sub + "/resourceGroups/rg-law/providers/Microsoft.ContainerService/managedClusters/aks"
	clusterWith(t, s.store, cluster, map[string]any{})
	for name, system := range map[string]bool{"mine": false, "coredns": true} {
		s.store.Put(&core.Resource{Cloud: "azure", ID: cluster + "/kubernetes/pods/ns/" + name, Type: typeK8sPod, Name: name,
			ParentID: cluster, Body: []byte(`{"name":"` + name + `"}`), System: system})
	}
	if pods := s.monitoredPods(cluster); len(pods) != 1 || pods[0].Name != "mine" {
		t.Errorf("collected from %d pods, want only mine", len(pods))
	}
	body := doReq(t, s, "GET", sub+"/resources", "").Body.String()
	if got := body; strings.Contains(got, "coredns") || !strings.Contains(got, "aks") {
		t.Errorf("the subscription's resources should have the cluster and not coredns: %s", got)
	}
}
