package azure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/foreigntest"
)

// A VM, container app or function app whose creation a --persist restart
// interrupted stayed Creating for ever, with or WITHOUT its container:
// their engines adopted the containers and reattach discarded what they
// found, so nothing ever set a state. Measured 2026-12-06 with az 2.90.0
// (`az rest --method put`, SIGTERM, restart, then `az vm show`, `az
// containerapp show`, a GET of the site): all three read Creating for over
// two minutes after a SIGTERM the instant the PUT answered -- the VM's
// container Up throughout, the other two with none -- and the same after a
// SIGTERM 0.1-1.5 s in, with the container app's container Up and the
// function app's restarting.
//
// Bryan's rule (option A): settle from what the restart finds. No
// container is Failed with ProvisioningInterrupted; a running container is
// Succeeded; a stopped OR RESTARTING one is Failed. Docker reports a
// restarting container as Running=true (measured: `restarting
// running=true restarting=true`), so Running alone would call it
// Succeeded. Only resources still Creating are touched: a Succeeded VM
// somebody stopped has a stopped container and is not Failed by it.
func TestInterruptedComputeIsSettledFromWhatTheRestartFinds(t *testing.T) {
	type kind struct {
		name, typ, role, noun, extra string
	}
	kinds := []kind{
		{"vm", typeVirtualMachine, "instance", "virtual machine", ""},
		{"app", typeContainerApp, "service", "container app", ""},
		{"fn", typeFunctionApp, roleFunctionApp, "function app", `"kind":"functionapp,linux",`},
	}
	for _, k := range kinds {
		t.Run(k.name, func(t *testing.T) {
			bus := core.NewBus(100)
			store, err := core.NewStore(bus, "")
			if err != nil {
				t.Fatal(err)
			}
			f := docker.NewFake()
			idOf := func(n string) string {
				return "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-ri/providers/" + k.typ + "/" + k.name + n
			}
			put := func(n, state string, container string) string {
				id := idOf(n)
				body := `{` + k.extra + `"properties":{"provisioningState":"` + state + `"}}`
				if container != "" {
					foreigntest.Add(t, store, f, "azure", id, k.role, body)
					name := ""
					for _, c := range f.Containers() {
						if c.Labels[docker.LabelResource] == id {
							name = c.Name
						}
					}
					switch container {
					case "stopped":
						f.SetState(name, false, "exited")
					case "restarting":
						f.SetState(name, true, "restarting")
					}
				}
				store.Put(&core.Resource{Cloud: "azure", ID: id, Type: k.typ, Name: k.name + n,
					Backing: "real", Body: []byte(body)})
				return id
			}
			none := put("none", "Creating", "")
			running := put("running", "Creating", "running")
			stopped := put("stopped", "Creating", "stopped")
			restarting := put("restarting", "Creating", "restarting")
			settled := []string{
				put("done", "Succeeded", ""),
				put("donestopped", "Succeeded", "stopped"),
				put("failed", "Failed", ""),
			}
			before := map[string][]byte{}
			for _, id := range settled {
				r, _ := store.Get(id)
				before[id] = r.Body
			}

			s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
			s.useDocker(f)
			s.reattach(context.Background())

			state, props := stateOf(t, s, none)
			if state != "Failed" {
				t.Fatalf("a %s interrupted before its container existed reads %q, want Failed", k.noun, state)
			}
			e, _ := props["error"].(map[string]any)
			if code := toStr(e["code"]); code != "ProvisioningInterrupted" {
				t.Errorf("its error code is %q, want ProvisioningInterrupted (%v)", code, e)
			}
			msg := toStr(e["message"])
			for _, want := range []string{"restart", k.noun, "container", "again"} {
				if !strings.Contains(msg, want) {
					t.Errorf("its error does not say %q: %q", want, msg)
				}
			}

			if state, props := stateOf(t, s, running); state != "Succeeded" || props["error"] != nil {
				t.Errorf("a %s whose container is running reads %q with error %v, want Succeeded", k.noun, state, props["error"])
			}
			for what, id := range map[string]string{"stopped": stopped, "restarting": restarting} {
				state, props := stateOf(t, s, id)
				if state != "Failed" {
					t.Errorf("a %s whose container is %s reads %q, want Failed", k.noun, what, state)
				}
				if e, _ := props["error"].(map[string]any); toStr(e["code"]) == "ProvisioningInterrupted" {
					t.Errorf("a %s whose container is %s got the no-container reason: %v", k.noun, what, e)
				}
			}
			for id, was := range before {
				r, _ := store.Get(id)
				if string(r.Body) != string(was) {
					t.Errorf("%s was changed by the restart:\n was %s\n now %s", id, was, r.Body)
				}
			}
		})
	}
}

// A plain web app shares the function app's ARM type and has no container
// at all -- its Provision returns at once -- so a restart must not fail one
// for lacking a container it never needed.
func TestARestartLeavesACreatingWebAppAlone(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	id := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-ri/providers/Microsoft.Web/sites/web1"
	body := `{"kind":"app,linux","properties":{"provisioningState":"Creating"}}`
	store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeFunctionApp, Name: "web1", Body: []byte(body)})

	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	s.useDocker(docker.NewFake())
	s.reattach(context.Background())

	if r, _ := store.Get(id); string(r.Body) != body {
		t.Errorf("a web app was changed by the restart:\n was %s\n now %s", body, r.Body)
	}
}

// A CONTAINER web app does have a container (since 2026-12-11), so one
// whose create a restart cut off before that container existed reads
// Failed, exactly as a function app does -- while the code-runtime site
// above is still left alone.
func TestARestartFailsAContainerWebAppCutOffBeforeItsContainer(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	id := "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg-ri/providers/Microsoft.Web/sites/webc"
	store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeFunctionApp, Name: "webc", Body: []byte(
		`{"kind":"app,linux,container","properties":{"provisioningState":"Creating",
		"siteConfig":{"linuxFxVersion":"DOCKER|nginx:alpine"}}}`)})

	s := New(Config{PublicURL: "https://localhost:4701", ClusterTimeout: 50 * time.Millisecond, KeepClusters: true}, store, bus)
	s.useDocker(docker.NewFake())
	s.reattach(context.Background())

	if state, _ := stateOf(t, s, id); state != "Failed" {
		t.Errorf("a container web app cut off before its container reads %q after a restart, want Failed", state)
	}
}
