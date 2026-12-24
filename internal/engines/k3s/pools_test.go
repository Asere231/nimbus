package k3s_test

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// poolCluster is a running cluster of so many agents, whose pools are read
// back as "pool: nodes" from the Nodes themselves.
func poolCluster(t *testing.T, agents ...int) (e *k3s.Engine, api *k3stest.API, f *docker.Fake, scale func(...k3s.Pool), nodes func() string) {
	t.Helper()
	store, err := core.NewStore(core.NewBus(10), "")
	if err != nil {
		t.Fatal(err)
	}
	f = docker.NewFakeFor(t)
	f.Images[k3s.DefaultImage] = true
	api = k3stest.New(t, f)
	e = k3s.New(k3s.Config{NamePrefix: "t"}, f, store, "aws")
	api.Run("t", "id", "c", agents...)
	if found := e.Reattach(t.Context(), nil); len(found) != 1 || !found[0].Ready {
		t.Fatalf("%+v", found)
	}
	scale = func(pools ...k3s.Pool) {
		t.Helper()
		if err := e.ScalePools(t.Context(), "id", func() []k3s.Pool { return pools }); err != nil {
			t.Fatal(err)
		}
	}
	nodes = func() string {
		var out []string
		for _, c := range f.Containers() {
			labels, taints := api.Node(c.Name)
			out = append(out, fmt.Sprintf("%s:%v%d", strings.TrimPrefix(c.Name, "t-c-"+c.Name[4:12]), labels["in"], len(taints)))
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	return
}

func pool(name string, nodes int, taints ...k3s.Taint) k3s.Pool {
	return k3s.Pool{Name: name, Nodes: nodes, Labels: map[string]string{"in": name}, Taints: taints}
}

func TestNodesAreInPools(t *testing.T) {
	_, api, f, scale, nodes := poolCluster(t)
	no := k3s.Taint{Key: "only", Value: "x", Effect: "NoSchedule"}
	own := pool("own", 1, no)
	own.Own = true
	for _, step := range []struct {
		what  string
		pools []k3s.Pool
		want  string
	}{
		{"none", nil, ":<nil>0"},
		{"one of one is the server", []k3s.Pool{pool("a", 1)}, ":a0"},
		{"another", []k3s.Pool{pool("a", 1), pool("b", 2, no)}, "-agent-1:b1 -agent-2:b1 :a0"},
		{"one with nodes of its own", []k3s.Pool{pool("a", 1), pool("b", 2, no), own}, "-agent-1:b1 -agent-2:b1 -agent-3:own1 :a0"},
		{"a smaller one", []k3s.Pool{pool("a", 1), pool("b", 1, no), own}, "-agent-1:b1 -agent-3:own1 :a0"},
		{"named in another order", []k3s.Pool{own, pool("b", 1, no), pool("a", 1)}, "-agent-1:b1 -agent-3:own1 :a0"},
		{"the server's goes, and it is lent to the next", []k3s.Pool{pool("b", 2, no), own}, "-agent-1:b1 -agent-3:own1 :b1"},
		{"its settings change", []k3s.Pool{pool("b", 2), own}, "-agent-1:b0 -agent-3:own1 :b0"},
		{"one of none", []k3s.Pool{pool("b", 0), own}, "-agent-3:own1 :<nil>0"},
	} {
		scale(step.pools...)
		if got := nodes(); got != step.want {
			t.Errorf("%s: %q, want %q", step.what, got, step.want)
		}
	}
	runs := f.AllRuns()
	if args := strings.Join(runs[1].Args, " "); args != "agent --node-taint only=x:NoSchedule" {
		t.Errorf("an agent registers with %q", args)
	}
	before := len(api.Sent())
	scale(pool("b", 0), own)
	if after := len(api.Sent()); after != before {
		t.Errorf("%d writes for no change", after-before)
	}
}

// Agents from before a cluster had pools are taken into them.
func TestAgentsWithoutAPoolAreTaken(t *testing.T) {
	_, _, _, scale, nodes := poolCluster(t, 1, 2)
	scale(pool("a", 1), pool("b", 1))
	if got := nodes(); got != "-agent-1:b0 :a0" {
		t.Error(got)
	}
}

// What a person put on a node with kubectl stays.
func TestAPoolLeavesWhatItDidNotSet(t *testing.T) {
	e, api, f, scale, _ := poolCluster(t)
	scale(pool("a", 1, k3s.Taint{Key: "mine", Effect: "NoSchedule"}))
	server := f.Containers()[0]
	patch := map[string]any{"metadata": map[string]any{"labels": map[string]any{"hand": "made"}},
		"spec": map[string]any{"taints": []k3s.Taint{{Key: "mine", Effect: "NoSchedule"}, {Key: "hand", Effect: "NoExecute"}}}}
	if err := e.Call(t.Context(), e.Get("id"), "PATCH", "/api/v1/nodes/"+server.Hostname, patch, nil); err != nil {
		t.Fatal(err)
	}
	scale(pool("b", 1))
	labels, taints := api.Node(server.Name)
	if labels["hand"] != "made" || labels["in"] != "b" || !reflect.DeepEqual(taints, []any{map[string]any{"key": "hand", "effect": "NoExecute"}}) {
		t.Errorf("%v %v", labels, taints)
	}
}

// A pool deleted while the API server does not answer leaves no container.
func TestADeletedPoolGoesWithoutTheAPI(t *testing.T) {
	e, api, f, scale, _ := poolCluster(t)
	scale(pool("a", 1), pool("b", 2))
	api.Down.Store(true)
	if err := e.ScalePools(t.Context(), "id", func() []k3s.Pool { return []k3s.Pool{pool("a", 1)} }); err == nil {
		t.Error("no error, though its nodes could not be read")
	}
	if n := len(f.Containers()); n != 1 {
		t.Errorf("%d containers", n)
	}
}

// A refusal of a node's settings is said at once. A conflict, with Kubernetes
// changing the same node, is tried again.
func TestANodesSettingsRefused(t *testing.T) {
	e, api, _, _, nodes := poolCluster(t)
	scale := func(name string) error {
		return e.ScalePools(t.Context(), "id", func() []k3s.Pool { return []k3s.Pool{pool(name, 1)} })
	}
	tries := 0
	refuse := func(status, times int) {
		tries = 0
		api.Refuse = func(k3stest.Sent) int {
			if tries++; tries <= times {
				return status
			}
			return 0
		}
	}
	refuse(422, 100)
	if err := scale("a"); err == nil || !strings.Contains(err.Error(), "no") || tries != 1 {
		t.Errorf("%v after %d tries", err, tries)
	}
	refuse(409, 1)
	if err := scale("a"); err != nil || tries != 2 || nodes() != ":a0" {
		t.Errorf("%v after %d tries: %s", err, tries, nodes())
	}
	for path, kind := range map[string]string{"/x": "application/merge-patch+json", "/x?patch=strategic": "application/strategic-merge-patch+json"} {
		if err := e.Call(t.Context(), e.Get("id"), "PATCH", path, map[string]any{}, nil); err != nil {
			t.Fatal(err)
		}
		if sent := api.Sent(); sent[len(sent)-1].Kind != kind || sent[len(sent)-1].Path != "/x" {
			t.Errorf("%s was sent as %+v", path, sent[len(sent)-1])
		}
	}
}
