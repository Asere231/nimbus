package azure

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/vm/vmtest"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

// sshVMServer is an Azure server serving SSH for its VMs over a Fake whose
// containers echo what a session ran in them.
func sshVMServer(t *testing.T, store *core.Store, bus *core.Bus, f *docker.Fake, keep bool) (*httptest.Server, *Server) {
	t.Helper()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var az *Server
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { az.ServeHTTP(w, r) }))
	az = New(Config{PublicURL: srv.URL, SSHHostKey: host, KeepClusters: keep}, store, bus)
	az.useDocker(f)
	testServers[srv] = az
	t.Cleanup(func() {
		az.vms.Shutdown(context.Background())
		delete(testServers, srv)
		srv.Close()
	})
	return srv, az
}

func sshFake() *docker.Fake {
	f := docker.NewFake()
	f.Images["ubuntu:24.04"] = true
	f.Images[DefaultVMImage] = true
	f.ExecAny = true
	f.ExecStreamFunc = func(name string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) int {
		fmt.Fprintf(stdout, "%s: %s", name, strings.Join(cmd, " "))
		return 7
	}
	return f
}

// putVMWithKey PUTs the azurerm body with the given authorized key, and
// returns the id and what the VM records about SSH.
func putVMWithKey(t *testing.T, srv *httptest.Server, pub string) (string, int, string) {
	t.Helper()
	rg := sub + "/resourceGroups/rg-vm"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.Compute/virtualMachines/vm-nimbus"
	var body map[string]any
	if err := json.Unmarshal([]byte(strings.Replace(vmBody("#!/bin/sh\n"), testVMKey, pub, 1)), &body); err != nil {
		t.Fatal(err)
	}
	if code, got := do(t, srv, "PUT", id, body); code != 200 && code != 201 {
		t.Fatalf("PUT vm = %d: %v", code, got)
	}
	waitForProvisioning(t, srv, id, "Succeeded")
	_, read := do(t, srv, "GET", id, nil)
	port, _ := read["nimbusSSHPort"].(float64)
	user, _ := read["nimbusSSHUser"].(string)
	return id, int(port), user
}

// `ssh -i key adminuser@127.0.0.1 -p PORT`: the user is the VM's own
// adminUsername and the keys its linuxConfiguration's, as on real Azure.
func TestAnAzureVMAnswersSSHAsItsAdminUser(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	srv, az := sshVMServer(t, store, bus, sshFake(), true)
	key, pub := sshdtest.Keygen(t, "-t", "ecdsa", "-b", "256")
	id, port, user := putVMWithKey(t, srv, pub)
	if port == 0 || user != "nimbus" {
		t.Fatalf("recorded SSH = %d %q, want a port and the adminUsername", port, user)
	}

	r := sshdtest.Run(t, port, key, "nimbus", "", "hostname")
	if want := az.vms.Get(id).Container + ": sh -c hostname"; r.Code != 7 || r.Stdout != want {
		t.Errorf("as the admin user: %d %q %q", r.Code, r.Stdout, r.Stderr)
	}
	for _, other := range []string{"root", "azureuser", "ec2-user"} {
		if r := sshdtest.Run(t, port, key, other, "", "true"); !r.Denied() {
			t.Errorf("%s is not the adminUsername and got in: %d %q", other, r.Code, r.Stderr)
		}
	}
	stranger, _ := sshdtest.Keygen(t)
	if r := sshdtest.Run(t, port, stranger, "nimbus", "", "true"); !r.Denied() {
		t.Errorf("a key the VM does not carry got in: %d %q", r.Code, r.Stderr)
	}
}

// The keys are read from the VM as it is configured NOW, so replacing one
// takes effect at the next login rather than at the next boot.
func TestReplacingAVMsKeyTakesEffectAtTheNextLogin(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	srv, _ := sshVMServer(t, store, bus, sshFake(), true)
	oldKey, oldPub := sshdtest.Keygen(t)
	newKey, newPub := sshdtest.Keygen(t)
	_, port, _ := putVMWithKey(t, srv, oldPub)

	_, port2, _ := putVMWithKey(t, srv, newPub)
	if port2 != port {
		t.Errorf("the update moved SSH from %d to %d", port, port2)
	}
	if r := sshdtest.Run(t, port, oldKey, "nimbus", "", "true"); !r.Denied() {
		t.Errorf("the replaced key still works: %d %q", r.Code, r.Stderr)
	}
	if r := sshdtest.Run(t, port, newKey, "nimbus", "", "true"); r.Code != 7 {
		t.Errorf("the new key does not: %d %q", r.Code, r.Stderr)
	}
}

// Through the cloud's own reattach: a restarted Nimbus answers on the port
// the VM recorded.
func TestARestartedAzureServesVMSSHOnTheRecordedPort(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	f := sshFake()
	srv, az := sshVMServer(t, store, bus, f, true)
	key, pub := sshdtest.Keygen(t)
	_, port, _ := putVMWithKey(t, srv, pub)
	az.vms.Shutdown(context.Background())

	_, fresh := sshVMServer(t, store, bus, f, true)
	fresh.reattach(context.Background())
	if r := sshdtest.Run(t, port, key, "nimbus", "", "true"); r.Code != 7 {
		t.Errorf("after a restart, on %d: %d %q", port, r.Code, r.Stderr)
	}
}

// One store and one Docker daemon serve all three clouds, so a restart
// must adopt only Azure's own VMs -- not serve SSH for an EC2 or GCE
// instance as well, nor write a blank adminUsername into theirs.
func TestAMultiCloudRestartAdoptsOnlyAzureVMs(t *testing.T) {
	ctx := context.Background()
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	f := sshFake()
	srv, az := sshVMServer(t, store, bus, f, true)
	key, pub := sshdtest.Keygen(t)
	id, port, user := putVMWithKey(t, srv, pub)
	others := []vmtest.Foreign{
		vmtest.AddForeign(t, store, f, "aws", "i-0123456789abcdef0", "ec2-user"),
		vmtest.AddForeign(t, store, f, "gcp", "http://localhost:4703/compute/v1/projects/p/zones/us-central1-a/instances/other", "alice"),
	}
	az.vms.Shutdown(ctx)

	_, fresh := sshVMServer(t, store, bus, f, true)
	fresh.reattach(ctx)

	r, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	var after struct {
		Port int    `json:"nimbusSSHPort"`
		User string `json:"nimbusSSHUser"`
	}
	_ = json.Unmarshal(r.Body, &after)
	if after.Port != port || after.User != user {
		t.Errorf("the VM's SSH moved from %d %q to %d %q", port, user, after.Port, after.User)
	}
	if r := sshdtest.Run(t, port, key, "nimbus", "", "true"); r.Code != 7 {
		t.Errorf("SSH on the recorded port %d: %d %q", port, r.Code, r.Stderr)
	}
	for _, x := range others {
		vmtest.CheckUntouched(t, store, x, fresh.vms.Get(x.ID) != nil)
	}
}
