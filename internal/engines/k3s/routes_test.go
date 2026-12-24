package k3s_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// execs is the scripts the nodes ran, "s" for the server and "a" for an agent
// before each.
func execs(f *docker.Fake) (out []string) {
	for _, c := range f.AllCalls() {
		if rest, ok := strings.CutPrefix(c, "exec "); ok {
			name, script, _ := strings.Cut(rest, " ")
			who := "s "
			if strings.Contains(name, "-agent-") {
				who = "a "
			}
			out = append(out, who+script)
		}
	}
	return out
}

func TestMetadataIsRoutedOnEveryNodeOnce(t *testing.T) {
	e, _, f, _, _ := poolCluster(t, 1)
	before := len(execs(f))
	route := func(byPod map[string]int) []string {
		t.Helper()
		if err := e.RouteMetadata(t.Context(), "id", byPod); err != nil {
			t.Fatal(err)
		}
		all := execs(f)[before:]
		before += len(all)
		return all
	}
	got := route(map[string]int{"10.42.0.9": 502, "10.42.0.5": 501})
	if len(got) != 2 || got[0][0] == got[1][0] {
		t.Fatalf("%q", got)
	}
	rules := got[0][strings.Index(got[0], "-F NIMBUS-METADATA"):]
	want := `-F NIMBUS-METADATA
-A NIMBUS-METADATA -s 10.42.0.5/32 -p tcp -j DNAT --to-destination $IP:501
-A NIMBUS-METADATA -s 10.42.0.9/32 -p tcp -j DNAT --to-destination $IP:502
COMMIT
*mangle
-F NIMBUS-METADATA
-A NIMBUS-METADATA -j DROP
COMMIT
END
`
	if rules != want {
		t.Errorf("%s", rules)
	}
	if got := route(map[string]int{"10.42.0.9": 502, "10.42.0.5": 501}); len(got) != 0 {
		t.Errorf("the same routes were written again: %q", got)
	}
	if got := route(nil); len(got) != 2 || strings.Contains(got[0]+got[1], "-A NIMBUS-METADATA") {
		t.Errorf("turning it off: %q", got)
	}
	f.ExecAny = false
	if err := e.RouteMetadata(t.Context(), "id", map[string]int{}); err == nil {
		t.Error("a node that failed was not reported")
	}
	f.ExecAny = true
	if got := route(map[string]int{}); len(got) != 4 || !strings.HasSuffix(got[3], "-j DROP\nCOMMIT\nEND\n") { // the two that failed, and now
		t.Errorf("%d nodes tried", len(got))
	}
}

func TestMetadataHasAName(t *testing.T) {
	e, api, _, _, _ := poolCluster(t)
	if err := e.NameMetadata(t.Context(), "id", "a.b", "c"); err != nil {
		t.Fatal(err)
	}
	sent := api.Sent()
	if len(sent) != 2 || sent[0].Method != "POST" || !strings.Contains(sent[0].Body, `a.b c {\n  hosts {\n    169.254.169.254 a.b\n    169.254.169.254 c\n  }\n}\n`) ||
		sent[1].Method != "DELETE" || sent[1].Path != "/api/v1/namespaces/kube-system/pods" {
		t.Fatalf("%+v", sent)
	}
	api.Refuse = func(k3stest.Sent) int { return 409 }
	if err := e.NameMetadata(t.Context(), "id", "a.b"); err != nil || len(api.Sent()) != 3 {
		t.Errorf("a name that is there: %v, %+v", err, api.Sent()[2:])
	}
	api.Refuse = func(k3stest.Sent) int { return 500 }
	if err := e.NameMetadata(t.Context(), "id", "a.b"); err == nil {
		t.Error("a failure was not reported")
	}
}

func TestNodesAreLabelled(t *testing.T) {
	e, api, f, _, _ := poolCluster(t, 1)
	for range 2 {
		if err := e.LabelNodes(t.Context(), "id", "k", "v"); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range f.Containers() {
		if labels, _ := api.Node(c.Name); labels["k"] != "v" {
			t.Errorf("%s: %v", c.Name, labels)
		}
	}
	if n := len(api.Sent()); n != 2 {
		t.Errorf("%d writes for two nodes", n)
	}
}

func TestWhichPodIsWho(t *testing.T) {
	e, api, _, _, _ := poolCluster(t)
	api.Objects.Store("/api/v1/pods", `{"items":[
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a"},"status":{"phase":"Running","podIP":"1.1.1.1"}},
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a"},"status":{"phase":"Pending","podIP":"1.1.1.2"}},
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a"},"status":{"phase":"Pending"}},
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a"},"status":{"phase":"Succeeded","podIP":"1.1.1.3"}},
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a"},"status":{"phase":"Failed","podIP":"1.1.1.4"}},
		{"metadata":{"namespace":"n"},"spec":{"serviceAccountName":"a","hostNetwork":true},"status":{"phase":"Running","podIP":"1.1.1.5"}}]}`)
	got, err := e.PodIdentities(t.Context(), "id")
	if want := []k3s.PodIdentity{{IP: "1.1.1.1", Namespace: "n", ServiceAccount: "a"}, {IP: "1.1.1.2", Namespace: "n", ServiceAccount: "a"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %+v", err, got)
	}
	if _, err := e.PodIdentities(t.Context(), "other"); err == nil {
		t.Error("a cluster that is not there has pods")
	}
}

// A node made again has its old name and none of the old one's routes.
func TestANodeMadeAgainIsRoutedAgain(t *testing.T) {
	e, api, f, _, _ := poolCluster(t, 1)
	pods := map[string]int{"10.42.0.9": 502}
	route := func() (who string) {
		t.Helper()
		before := len(execs(f))
		if err := e.RouteMetadata(t.Context(), "id", pods); err != nil {
			t.Fatal(err)
		}
		for _, c := range execs(f)[before:] {
			who += c[:1]
		}
		return who
	}
	if got := route(); len(got) != 2 {
		t.Fatalf("at first: %q", got)
	}
	for _, n := range []int{1, 2} {
		if err := e.Scale(t.Context(), "id", func() int { return n }); err != nil {
			t.Fatal(err)
		}
	}
	if got := route(); got != "a" {
		t.Errorf("after the agent was made again: %q", got)
	}
	e.Stop(t.Context(), e.Remove("id"))
	api.Run("t", "id", "c", 1)
	e.Reattach(t.Context(), nil)
	if got := route(); len(got) != 2 {
		t.Errorf("after the cluster was: %q", got)
	}
}
