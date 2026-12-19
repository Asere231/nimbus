package azure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// Fake PEM blobs. Only renderKubeconfig's base64 handling cares what is in
// them; the TLS path is covered by the opt-in integration test.
const (
	fakeCA   = "-----BEGIN CERTIFICATE-----\nca\n-----END CERTIFICATE-----\n"
	fakeCert = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
	fakeKey  = "-----BEGIN EC PRIVATE KEY-----\nkey\n-----END EC PRIVATE KEY-----\n"
)

// newAKSTestServer wires a server to a Fake Docker whose canned exec output
// stands in for reading k3s's certificates out of the container.
func newAKSTestServer(t *testing.T) (*httptest.Server, *Server, *docker.Fake) {
	t.Helper()
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	f := docker.NewFakeFor(t)
	f.Images[az.cfg.K3sImage] = true
	f.ExecOutput["cat "+k3s.AdminCertPath] = []byte(fakeCert)
	f.ExecOutput["cat "+k3s.AdminKeyPath] = []byte(fakeKey)
	f.ExecOutput["cat "+k3s.ServerCAPath] = []byte(fakeCA)
	f.ExecOutput["cat /var/lib/rancher/k3s/server/node-token"] = []byte("K10::node-token\n")
	az.useDocker(f)
	// The readiness probe talks to a real port, which the Fake cannot provide,
	// so tests drive the pieces around it rather than Provision end to end.
	return srv, az, f
}

func aksBody(nodeCount int) map[string]any {
	return map[string]any{
		"location": "eastus",
		"properties": map[string]any{
			"dnsPrefix": "demo",
			"agentPoolProfiles": []any{
				map[string]any{"name": "default", "count": float64(nodeCount), "vmSize": "Standard_DS2_v2"},
			},
		},
	}
}

// The fields azurerm reads straight back after a create. Any of these drifting
// between reads shows up as a permanent diff.
func TestClusterServerFieldsAreFilledAndStable(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo"

	_, body := do(t, srv, "PUT", id, aksBody(2))
	props := body["properties"].(map[string]any)

	for _, f := range []string{"fqdn", "kubernetesVersion", "currentKubernetesVersion", "nodeResourceGroup", "agentPoolProfiles"} {
		if props[f] == nil {
			t.Errorf("missing server-generated field %q", f)
		}
	}
	if body["identity"] == nil {
		t.Error("a cluster must report an identity")
	}

	// A second PUT must not change any of them.
	_, again := do(t, srv, "PUT", id, aksBody(2))
	p2 := again["properties"].(map[string]any)
	for _, f := range []string{"fqdn", "nodeResourceGroup", "kubernetesVersion"} {
		if props[f] != p2[f] {
			t.Errorf("%s changed between writes: %v -> %v", f, props[f], p2[f])
		}
	}
	if fmtAny(body["identity"]) != fmtAny(again["identity"]) {
		t.Error("identity changed between writes; azurerm stores it and would see a diff")
	}
}

// Azure creates an MC_* resource group alongside the cluster, and azurerm
// reads its name back.
func TestClusterCreatesItsNodeResourceGroup(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks2"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo2"
	_, body := do(t, srv, "PUT", id, aksBody(1))

	name := body["properties"].(map[string]any)["nodeResourceGroup"].(string)
	if !strings.HasPrefix(name, "MC_") {
		t.Errorf("nodeResourceGroup = %q, want an MC_ name", name)
	}
	if code, _ := do(t, srv, "GET", sub+"/resourceGroups/"+name, nil); code != 200 {
		t.Errorf("the node resource group was not created: GET = %d", code)
	}
}

// ...and it must DIE with the cluster.
//
// Real Azure deletes the MC_ group when the cluster goes. Nimbus did not,
// and the reason is structural rather than an oversight in one hook: the
// group is stored with its ParentID set to the SUBSCRIPTION, because that
// is where a resource group really lives. Store.Delete cascades by ID
// prefix or by ParentID descent, and the group is neither a prefix of the
// cluster's id nor a descendant of it -- so nothing could ever reach it.
//
// Measured before fixing: `terraform destroy` on examples/terraform/azure-aks
// left MC_rg-aks-dev_aks-nimbus-dev_eastus behind, with the rest of the
// stack gone.
func TestTheNodeResourceGroupDiesWithTheCluster(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks-del"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo-del"
	_, body := do(t, srv, "PUT", id, aksBody(1))
	name := body["properties"].(map[string]any)["nodeResourceGroup"].(string)
	mc := sub + "/resourceGroups/" + name

	// The identity AKS puts inside that group goes with it, by the cascade
	// the store already does for children.
	identity := mc + "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/demo-del-agentpool"
	do(t, srv, "PUT", identity, map[string]any{"location": "eastus"})

	if code, _ := do(t, srv, "DELETE", id, nil); code != 200 && code != 202 && code != 204 {
		t.Fatalf("DELETE cluster = %d", code)
	}
	if code, _ := do(t, srv, "GET", mc, nil); code != 404 {
		t.Errorf("the node resource group survived the cluster: GET = %d", code)
	}
	if code, _ := do(t, srv, "GET", identity, nil); code != 404 {
		t.Errorf("the identity inside it survived: GET = %d", code)
	}
	// The cluster's OWN resource group is the user's and must not be touched.
	if code, _ := do(t, srv, "GET", rg, nil); code != 200 {
		t.Errorf("the user's resource group was deleted too: GET = %d", code)
	}
}

// A node resource group whose cluster never recorded it -- one from an
// earlier run, or a body that lost the field -- is still collected, because
// ensureNodeResourceGroup tags it with the cluster that owns it.
func TestANodeResourceGroupIsFoundByItsTagWhenTheBodyIsSilent(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks-tag"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo-tag"
	_, body := do(t, srv, "PUT", id, aksBody(1))
	name := body["properties"].(map[string]any)["nodeResourceGroup"].(string)
	mc := sub + "/resourceGroups/" + name

	// Forget the name on the cluster, leaving only the tag to go on.
	az := serverOf(t, srv)
	if err := az.store.Update(id, func(stored map[string]any) error {
		delete(stored["properties"].(map[string]any), "nodeResourceGroup")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	do(t, srv, "DELETE", id, nil)
	if code, _ := do(t, srv, "GET", mc, nil); code != 404 {
		t.Errorf("the node resource group was not found by its tag: GET = %d", code)
	}
}

// The kubeconfig must be byte-identical every time it is asked for. azurerm
// calls the credential actions on EVERY refresh and stores the result, so one
// that differed between reads would make the plan never settle -- the same
// shape of bug as M2's Content-MD5.
func TestKubeconfigIsStableAcrossCalls(t *testing.T) {
	srv, az, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks3"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.Container" + "Service/managedClusters/demo3"

	// The ARM resource is written straight to the store rather than PUT
	// through the hook: a PUT would start background provisioning, which
	// registers its own cluster entry and would race with the stand-in below.
	// This test is about the credential action, not about provisioning.
	body, _ := json.Marshal(map[string]any{
		"id": id, "name": "demo3", "type": typeManagedCluster,
		"properties": map[string]any{"provisioningState": "Succeeded"},
	})
	az.store.Put(&core.Resource{
		Cloud: "azure", ID: id, Type: typeManagedCluster, Name: "demo3",
		ParentID: rg, Backing: "real", Body: body,
	})

	az.k3s.Put(&k3s.Cluster{
		ResourceID: id, Name: "demo3", Container: "c", Port: 6443,
		Kubeconfig: k3s.RenderKubeconfig("demo3", 6443, []byte(fakeCA), []byte(fakeCert), []byte(fakeKey)),
	})

	var first string
	for i := 0; i < 5; i++ {
		code, body := do(t, srv, "POST", id+"/listClusterUserCredential", nil)
		if code != 200 {
			t.Fatalf("listClusterUserCredential = %d", code)
		}
		list, _ := body["kubeconfigs"].([]any)
		if len(list) != 1 {
			t.Fatalf("kubeconfigs = %v", body)
		}
		value, _ := list[0].(map[string]any)["value"].(string)
		if i == 0 {
			first = value
			continue
		}
		if value != first {
			t.Fatalf("the kubeconfig changed between calls %d and 0; the plan would never settle", i)
		}
	}

	// And it must decode to something kubectl would accept.
	raw, err := base64.StdEncoding.DecodeString(first)
	if err != nil {
		t.Fatalf("the kubeconfig is not valid base64: %v", err)
	}
	for _, want := range []string{"apiVersion: v1", "kind: Config", "server: https://127.0.0.1:6443", "current-context: demo3"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("kubeconfig is missing %q:\n%s", want, raw)
		}
	}
}

// Asking for credentials before the cluster is ready must say so, not hand
// back an empty kubeconfig that fails confusingly in kubectl later.
//
// The cluster is held un-ready by making the container fail to start, NOT by
// asking immediately after the PUT and hoping to beat the provisioning
// goroutine. That race passes 200 times in a row on an idle machine and
// loses on a loaded CI runner -- measured: eight concurrent copies of this
// test, seven failures -- which is how it reached macOS as a red build
// having never failed locally. The same lesson as the AKS node pool's lost
// update: if a test's subject is a state, put it in that state rather than
// arriving before something else changes it.
func TestCredentialsBeforeReadyReportNotReady(t *testing.T) {
	srv, _, f := newAKSTestServer(t)
	f.FailRun = errors.New("no container for you")

	rg := sub + "/resourceGroups/rg-aks4"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo4"
	do(t, srv, "PUT", id, aksBody(1))

	_, body := do(t, srv, "POST", id+"/listClusterUserCredential", nil)
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "ClusterNotReady" {
		t.Errorf("credentials before readiness = %v, want a ClusterNotReady error", body)
	}
}

// node_count is real: N nodes means the k3s server plus N-1 agent containers.
func TestScalingAgentsAddsAndRemovesContainers(t *testing.T) {
	_, az, f := newAKSTestServer(t)
	cl := &k3s.Cluster{ResourceID: "/c", Name: "demo", Container: "nimbus-aks-demo", Network: "net"}
	az.k3s.Put(cl) // only a registered cluster is scaled
	// A scale-down deletes each removed agent's Node with kubectl in the
	// server container, which answers nothing this test reads.
	f.ExecAny = true
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: cl.Container, Image: az.cfg.K3sImage}); err != nil {
		t.Fatal(err)
	}

	if err := az.k3s.ScaleAgents(context.Background(), cl, 3); err != nil {
		t.Fatal(err)
	}
	if len(cl.Agents) != 2 {
		t.Errorf("3 nodes should mean 2 agents (the server is a node too), got %d", len(cl.Agents))
	}

	// Scale up.
	if err := az.k3s.ScaleAgents(context.Background(), cl, 4); err != nil {
		t.Fatal(err)
	}
	if len(cl.Agents) != 3 {
		t.Errorf("after scaling to 4 nodes, agents = %d, want 3", len(cl.Agents))
	}

	// Scale down: the extra containers must actually be removed.
	if err := az.k3s.ScaleAgents(context.Background(), cl, 2); err != nil {
		t.Fatal(err)
	}
	if len(cl.Agents) != 1 {
		t.Errorf("after scaling to 2 nodes, agents = %d, want 1", len(cl.Agents))
	}
	running := 0
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] == "agent" {
			running++
		}
	}
	if running != 1 {
		t.Errorf("%d agent containers still exist, want 1", running)
	}

	// A single-node cluster needs no agents at all.
	if err := az.k3s.ScaleAgents(context.Background(), cl, 1); err != nil {
		t.Fatal(err)
	}
	if len(cl.Agents) != 0 {
		t.Errorf("a 1-node cluster should have no agents, got %d", len(cl.Agents))
	}
}

// Docker being stopped must produce a clear, actionable error -- not a hang,
// and not a cluster stuck on Creating.
func TestDockerStoppedFailsTheClusterWithAdvice(t *testing.T) {
	srv, az, f := newAKSTestServer(t)
	f.Unavailable = true

	rg := sub + "/resourceGroups/rg-aks5"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo5"
	res := raw(t, srv, "PUT", id, `{"location":"eastus","properties":{"agentPoolProfiles":[{"name":"d","count":1}]}}`)
	op := res.Header.Get("Azure-AsyncOperation")
	if op == "" {
		t.Fatal("a cluster create must advertise an operation")
	}
	u := op[strings.Index(op, "/subscriptions"):]
	if i := strings.Index(u, "?"); i >= 0 {
		u = u[:i]
	}

	body := waitForOperation(t, srv, u, "Failed")
	errObj, _ := body["error"].(map[string]any)
	msg, _ := errObj["message"].(string)
	if !strings.Contains(msg, "Docker") {
		t.Errorf("the failure should name Docker: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "start docker") {
		t.Errorf("the failure should say what to do about it: %q", msg)
	}

	// And the resource must not be left on Creating.
	_, got := do(t, srv, "GET", id, nil)
	if ps := got["properties"].(map[string]any)["provisioningState"]; ps != "Failed" {
		t.Errorf("provisioningState = %v, want Failed", ps)
	}
	_ = az
}

// Container names must be unique per resource ID but stable across restarts,
// or a restart would start a second cluster beside the first.
func TestContainerNamesAreStableAndUnique(t *testing.T) {
	a := "/subscriptions/s/resourceGroups/rg1/providers/Microsoft.ContainerService/managedClusters/demo"
	b := "/subscriptions/s/resourceGroups/rg2/providers/Microsoft.ContainerService/managedClusters/demo"

	if docker.Name("nimbus-aks", a, "demo") != docker.Name("nimbus-aks", a, "demo") {
		t.Error("container names must be stable for the same resource")
	}
	if docker.Name("nimbus-aks", a, "demo") == docker.Name("nimbus-aks", b, "demo") {
		t.Error("same cluster name in different resource groups must not collide")
	}
	// Casing of the ID must not matter: ARM resolves IDs case-insensitively.
	if docker.Name("nimbus-aks", a, "demo") != docker.Name("nimbus-aks", strings.ToUpper(a), "demo") {
		t.Error("container name changed with the casing of the resource ID")
	}
	for _, n := range []string{"My_Cluster!", "", "a-very-long-cluster-name-that-keeps-going-and-going"} {
		got := docker.Name("nimbus-aks", "/id", n)
		if strings.ContainsAny(got, "_! ") || len(got) > 63 {
			t.Errorf("docker.Name(%q) = %q is not a legal docker name", n, got)
		}
	}
}

// fmtAny renders a value for comparison, so a nested map can be checked for
// having stayed the same without depending on map iteration order.
func fmtAny(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// azurerm parses identityProfile.kubeletidentity.resourceId as a full
// UserAssignedIdentity ARM ID, not as a name. Putting the node resource
// group's name there fails the apply outright with
//
//	Error: parsing "MC_rg-aks-dev_aks-nimbus-dev_eastus":
//	parsing the UserAssignedIdentity ID: the number of segments didn't match
//
// which says nothing about which field was wrong.
func TestKubeletIdentityResourceIDIsAFullARMID(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks6"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo6"
	_, body := do(t, srv, "PUT", id, aksBody(1))

	props := body["properties"].(map[string]any)
	kubelet := props["identityProfile"].(map[string]any)["kubeletidentity"].(map[string]any)
	resID, _ := kubelet["resourceId"].(string)

	seg := strings.Split(strings.Trim(resID, "/"), "/")
	if len(seg) != 8 {
		t.Fatalf("kubeletidentity resourceId = %q has %d segments; a UserAssignedIdentity ID has 8", resID, len(seg))
	}
	if !strings.Contains(resID, "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/") {
		t.Errorf("kubeletidentity resourceId is not a UserAssignedIdentity ID: %q", resID)
	}
	if !strings.HasPrefix(resID, sub+"/resourceGroups/MC_") {
		t.Errorf("kubelet identity should live in the node resource group: %q", resID)
	}
	for _, f := range []string{"clientId", "objectId"} {
		if v, _ := kubelet[f].(string); len(v) != 36 {
			t.Errorf("kubeletidentity %s = %q, want a GUID", f, v)
		}
	}
}

// azurerm scales the default node pool by PUTting the agentPools CHILD
// resource, not by updating the cluster. The cluster's embedded
// agentPoolProfiles must mirror that, or the next refresh reads the old count
// back and the plan never settles -- the same parent/child sync the VNet and
// its subnets needed in M1.
func TestScalingAnAgentPoolUpdatesTheClusterProfile(t *testing.T) {
	srv, _, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-aks7"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo7"
	do(t, srv, "PUT", id, aksBody(2))

	// Scale the pool the way azurerm does.
	pool := id + "/agentPools/default"
	if code, _ := do(t, srv, "PUT", pool, map[string]any{
		"properties": map[string]any{"count": float64(3), "vmSize": "Standard_DS2_v2"},
	}); code != 200 && code != 201 {
		t.Fatalf("PUT agent pool = %d", code)
	}

	_, body := do(t, srv, "GET", id, nil)
	pools := body["properties"].(map[string]any)["agentPoolProfiles"].([]any)
	if len(pools) != 1 {
		t.Fatalf("cluster has %d pools, want 1", len(pools))
	}
	if got := pools[0].(map[string]any)["count"]; got != float64(3) {
		t.Errorf("cluster still reports count=%v after the pool was scaled to 3", got)
	}

	// A pool that does not exist on the cluster yet is appended, not dropped.
	do(t, srv, "PUT", id+"/agentPools/extra", map[string]any{
		"properties": map[string]any{"count": float64(1), "vmSize": "Standard_DS2_v2"},
	})
	_, body = do(t, srv, "GET", id, nil)
	if n := len(body["properties"].(map[string]any)["agentPoolProfiles"].([]any)); n != 2 {
		t.Errorf("cluster has %d pools after adding one, want 2", n)
	}
}

// The regression behind the intermittently red CI job.
//
// Scaling a pool writes the new count into the cluster (AfterPut ->
// updateClusterPools) while the cluster's own background Provision writes
// its endpoint into the same body (recordClusterEndpoint). Both used to
// Get, change and Put, which re-reads and so looks safe; overlap them and
// the second write restores the first one's stale copy. The count went back
// to what it had been, and a real apply could lose a scale.
func TestPoolCountAndClusterEndpointDoNotClobberEachOther(t *testing.T) {
	srv, az, _ := newAKSTestServer(t)
	rg := sub + "/resourceGroups/rg-race"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.ContainerService/managedClusters/demo-race"
	do(t, srv, "PUT", id, aksBody(2))

	// The two writers, at the same time, as they happen during an apply.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		az.updateClusterPools(id, "default", map[string]any{
			"properties": map[string]any{"count": float64(3), "vmSize": "Standard_DS2_v2"},
		})
	}()
	go func() {
		defer wg.Done()
		az.recordClusterEndpoint(target{ID: id}, &k3s.Cluster{Port: 6550, Container: "nimbus-test"})
	}()
	wg.Wait()

	_, body := do(t, srv, "GET", id, nil)
	props := body["properties"].(map[string]any)
	if props["nimbusEndpoint"] != "https://127.0.0.1:6550" {
		t.Errorf("the endpoint was lost: %v", props["nimbusEndpoint"])
	}
	pools := asList(props["agentPoolProfiles"])
	if len(pools) != 1 {
		t.Fatalf("cluster has %d pools, want 1", len(pools))
	}
	if got := pools[0].(map[string]any)["count"]; got != float64(3) {
		t.Errorf("the scale was lost: count=%v, want 3", got)
	}
}
