package azure

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// Shutting down without --persist removes every function app's container,
// its built image and this run's temporary deploy root -- and still stops
// the container apps, registries and instances it always stopped. With
// --persist all of it stays, for the next start to adopt.
//
// Measured before: a SIGTERM on a server without --persist left the
// function app's container Up and its 3.19 GB image behind. Azure's
// Shutdown stopped s.apps and never s.funcapps.
func TestShutdownRemovesFunctionAppsUnlessPersisting(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("persist=%v", keep), func(t *testing.T) {
			ctx := context.Background()
			bus := core.NewBus(100)
			store, _ := core.NewStore(bus, "")
			// No DataDir: the deploy root is a per-process temporary
			// directory, as it is for any server without --persist.
			s := New(Config{PublicURL: "https://localhost:4701", KeepClusters: keep}, store, bus)
			f := docker.NewFakeFor(t)
			s.useDocker(f)

			root := s.functionRoot()
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			fnDir := s.functionAppDir("/subscriptions/0/resourceGroups/rg/providers/Microsoft.Web/sites/fn1")
			mustWrite(t, filepath.Join(fnDir, "host.json"), "{}")

			// What each engine holds while the server runs.
			const fnImage = "nimbus-fnapp-fn1-aaaa:latest"
			run1 := func(name, image, role string) {
				t.Helper()
				if _, err := f.Run(ctx, docker.RunOptions{Name: name, Image: image,
					Labels: map[string]string{docker.LabelRole: role}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Build(ctx, fnDir, fnImage); err != nil {
				t.Fatal(err)
			}
			run1("nimbus-fnapp-fn1-aaaa", fnImage, roleFunctionApp)
			s.funcapps.Put(&run.Service{ResourceID: "/subscriptions/0/resourceGroups/rg/providers/Microsoft.Web/sites/fn1",
				Name: "fn1", Image: fnImage, BuildDir: fnDir, Container: "nimbus-fnapp-fn1-aaaa"})
			run1("nimbus-aca-web1-bbbb", "nginx:alpine", "service")
			s.apps.Put(&run.Service{ResourceID: "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/containerApps/web1",
				Name: "web1", Image: "nginx:alpine", Container: "nimbus-aca-web1-bbbb"})
			run1("nimbus-acr-reg1-cccc", "registry:2", "registry")
			s.registries.put(&registry{ResourceID: "/subscriptions/0/resourceGroups/rg/providers/Microsoft.ContainerRegistry/registries/reg1",
				Name: "reg1", Container: "nimbus-acr-reg1-cccc"})
			run1("nimbus-vm-vm1-dddd", "ubuntu:24.04", "instance")
			s.vms.Put(&vm.Instance{ResourceID: "/subscriptions/0/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm1",
				Name: "vm1", Container: "nimbus-vm-vm1-dddd"})

			s.Shutdown(ctx)

			var left []string
			for _, c := range f.Containers() {
				left = append(left, c.Name)
			}
			sort.Strings(left)
			image, _ := f.ImagePresent(ctx, fnImage)
			_, rootErr := os.Stat(root)
			if !keep {
				if len(left) != 0 {
					t.Errorf("containers left after shutdown: %v", left)
				}
				if image {
					t.Errorf("the function app's built image %s was left after shutdown", fnImage)
				}
				if rootErr == nil {
					t.Errorf("this run's deploy root %s was left after shutdown", root)
				}
			} else {
				if len(left) != 4 {
					t.Errorf("with --persist every container must stay; left = %v", left)
				}
				if !image {
					t.Error("with --persist the function app's image must stay")
				}
				if rootErr != nil {
					t.Errorf("with --persist the deploy root must stay: %v", rootErr)
				}
			}
		})
	}
}
