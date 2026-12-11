package azure

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// A cluster adopted after a restart must not read Succeeded with fewer
// nodes than it asked for.
//
// Measured on 2026-12-11 with a --persist scratch server: a managed cluster
// asking for 3 nodes, PUT through ARM, and a SIGTERM half a second after its
// server container appeared -- before any agent started. After the restart
// it read Succeeded with ONE node of 3, at +3 s and still at +30 s, with no
// agent container. reattach set Succeeded as soon as the server's API
// answered and never compared the nodes present with the nodes asked.
// Failed with ProvisioningInterrupted is Bryan's choice, as it was for a
// cluster interrupted before its container existed.
func TestARestartDoesNotCallAClusterWithMissingAgentsSucceeded(t *testing.T) {
	for _, c := range []struct {
		name    string
		agents  int
		stopped int // of those agents, how many are stopped
		want    string
		found   string // the "found N of 3" a Failed one reports
	}{
		{"short", 0, 0, "Failed", "1 of 3"},
		{"whole", 2, 0, "Succeeded", ""}, // the control: every node asked for is there
		// Measured 2026-12-11: a 2-node cluster whose agent was stopped with
		// `docker stop`, then a restart, read Succeeded with count 2 while
		// kubectl showed that node NotReady. `docker ps -a` lists stopped
		// containers, so it was counted. No Nimbus path stops an agent on
		// purpose (k3s.Stop is the delete), so a stopped one is never a
		// node to count -- Bryan's choice, 2026-12-11.
		{"stopped", 2, 1, "Failed", "2 of 3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			api := newFakeNodesAPI(t)
			bus := core.NewBus(100)
			store, err := core.NewStore(bus, "")
			if err != nil {
				t.Fatal(err)
			}
			id := aksRestartID("aks-" + c.name)
			store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeManagedCluster, Name: "aks-" + c.name,
				Backing: "real", Body: []byte(`{"properties":{"provisioningState":"Creating",` +
					`"agentPoolProfiles":[{"name":"np","count":3}]}}`)})

			f := docker.NewFake()
			f.ExecOutput["cat "+k3s.AdminCertPath] = api.ca
			f.ExecOutput["cat "+k3s.AdminKeyPath] = api.key
			f.ExecOutput["cat "+k3s.ServerCAPath] = api.ca
			server := "nimbus-aks-aks-" + c.name
			if _, err := f.Run(context.Background(), docker.RunOptions{
				Name: server, Image: "rancher/k3s:test",
				Ports: map[string]string{fmt.Sprintf("127.0.0.1:%d", api.port): "6443"},
				Labels: map[string]string{docker.LabelRole: "server", docker.LabelResource: id,
					docker.LabelCluster: "aks-" + c.name},
			}); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= c.agents; i++ {
				if _, err := f.Run(context.Background(), docker.RunOptions{
					Name: fmt.Sprintf("%s-agent-%d", server, i), Image: "rancher/k3s:test",
					Labels: map[string]string{docker.LabelRole: "agent", docker.LabelResource: id,
						docker.LabelCluster: "aks-" + c.name},
				}); err != nil {
					t.Fatal(err)
				}
				if i <= c.stopped {
					f.SetState(fmt.Sprintf("%s-agent-%d", server, i), false, "exited")
				}
			}

			// A pre-2026-12-11 ghost: a node no container stands behind. The
			// restart is where a cluster from before the fix comes back, so
			// reattach is where it is removed.
			f.ExecOutput["kubectl get nodes -o name"] = []byte("node/ghost0001\n")
			f.ExecAny = true

			s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 2 * time.Second, KeepClusters: true}, store, bus)
			s.useDocker(f)
			s.reattach(context.Background())

			ghostGone := false
			for _, call := range f.Calls {
				if strings.Contains(call, "kubectl delete node ghost0001") {
					ghostGone = true
				}
			}
			if !ghostGone {
				t.Errorf("reattach left the ghost node ghost0001; calls:\n  %s", strings.Join(f.Calls, "\n  "))
			}

			state, props := stateOf(t, s, id)
			if state != c.want {
				t.Fatalf("a cluster asking for 3 nodes with %d agent(s) adopted reads %q after the restart, want %q",
					c.agents, state, c.want)
			}
			if c.want != "Failed" {
				return
			}
			e, _ := props["error"].(map[string]any)
			if code := toStr(e["code"]); code != "ProvisioningInterrupted" {
				t.Errorf("its error code is %q, want ProvisioningInterrupted (%v)", code, e)
			}
			msg := toStr(e["message"])
			for _, want := range []string{c.found, "restart", "again"} {
				if !strings.Contains(msg, want) {
					t.Errorf("its error does not say %q: %q", want, msg)
				}
			}
		})
	}
}
