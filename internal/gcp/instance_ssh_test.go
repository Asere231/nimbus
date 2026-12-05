package gcp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/vm/vmtest"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

func sshGCPServer(t *testing.T, store *core.Store, bus *core.Bus, f *docker.Fake, keep bool) *Server {
	t.Helper()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, SSHHostKey: host, KeepClusters: keep}, store, bus)
	s.UseDocker(f)
	t.Cleanup(func() { s.vms.Shutdown(context.Background()) })
	return s
}

func sshGCPFake() *docker.Fake {
	f := docker.NewFake()
	f.Images["debian:12"] = true
	f.Images[DefaultInstanceImage] = true
	f.ExecAny = true
	f.ExecStreamFunc = func(name string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) int {
		fmt.Fprintf(stdout, "%s: %s", name, strings.Join(cmd, " "))
		return 7
	}
	return f
}

// runInstanceWithKeys inserts the provider's body with this ssh-keys
// value, and returns the stored instance.
func runInstanceWithKeys(t *testing.T, s *Server, sshKeys string) map[string]any {
	t.Helper()
	makeInstanceNetwork(t, s)
	value, _ := json.Marshal(sshKeys)
	body := strings.Replace(insertInstanceBody,
		`"nimbus:ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAImeasure nimbus"`, string(value), 1)
	must(t, s, "POST", zonePath+"/instances", body)
	waitForInstanceStatus(t, s, "web", "RUNNING")
	return must(t, s, "GET", zonePath+"/instances/web", "")
}

func sshPortOf(got map[string]any) int {
	p, _ := got["nimbusSSHPort"].(float64)
	return int(p)
}

// GCE's ssh-keys metadata names a user on every line, so a key logs in as
// ITS OWN user and no other -- that is the difference from EC2, where an
// AMI's user is a guess.
func TestAGCEKeyLogsInAsItsOwnUserOnly(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	s := sshGCPServer(t, store, bus, sshGCPFake(), true)
	aliceKey, alicePub := sshdtest.Keygen(t)
	bobKey, bobPub := sshdtest.Keygen(t, "-t", "rsa", "-b", "3072")
	got := runInstanceWithKeys(t, s, "alice:"+alicePub+"\nbob:"+bobPub+"\n")

	port := sshPortOf(got)
	if port == 0 || got["nimbusSSHUser"] != "alice" {
		t.Fatalf("recorded SSH = %v %v, want a port and the first key's user", got["nimbusSSHPort"], got["nimbusSSHUser"])
	}
	container := str(got["nimbusContainer"])
	for _, c := range []struct{ key, user string }{{aliceKey, "alice"}, {bobKey, "bob"}} {
		r := sshdtest.Run(t, port, c.key, c.user, "", "whoami")
		if r.Code != 7 || r.Stdout != container+": sh -c whoami" {
			t.Errorf("%s with their own key: %d %q %q", c.user, r.Code, r.Stdout, r.Stderr)
		}
	}
	for _, c := range []struct{ key, user string }{{aliceKey, "bob"}, {bobKey, "alice"}, {aliceKey, "root"}} {
		if r := sshdtest.Run(t, port, c.key, c.user, "", "true"); !r.Denied() {
			t.Errorf("a key logged in as %s, whose key it is not: %d %q", c.user, r.Code, r.Stderr)
		}
	}
}

// Through the cloud's own reattach, the recorded port answers again.
func TestARestartedGCPServesInstanceSSHOnTheRecordedPort(t *testing.T) {
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	f := sshGCPFake()
	s := sshGCPServer(t, store, bus, f, true)
	key, pub := sshdtest.Keygen(t)
	port := sshPortOf(runInstanceWithKeys(t, s, "alice:"+pub))
	s.vms.Shutdown(context.Background())

	fresh := sshGCPServer(t, store, bus, f, true)
	fresh.reattach(context.Background())
	if r := sshdtest.Run(t, port, key, "alice", "", "true"); r.Code != 7 {
		t.Errorf("after a restart, on %d: %d %q", port, r.Code, r.Stderr)
	}
}

// One store and one Docker daemon serve all three clouds, so a restart
// must adopt only GCP's own instances -- not serve SSH for an EC2 instance
// or an Azure VM as well, nor move the port they recorded.
func TestAMultiCloudRestartAdoptsOnlyGCEInstances(t *testing.T) {
	ctx := context.Background()
	bus := core.NewBus(100)
	store, _ := core.NewStore(bus, "")
	f := sshGCPFake()
	s := sshGCPServer(t, store, bus, f, true)
	key, pub := sshdtest.Keygen(t)
	got := runInstanceWithKeys(t, s, "alice:"+pub)
	port, user := sshPortOf(got), str(got["nimbusSSHUser"])
	others := []vmtest.Foreign{
		vmtest.AddForeign(t, store, f, "aws", "i-0123456789abcdef0", "ec2-user"),
		vmtest.AddForeign(t, store, f, "azure", "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/other", "nimbus"),
	}
	s.vms.Shutdown(ctx)

	fresh := sshGCPServer(t, store, bus, f, true)
	fresh.reattach(ctx)

	after := must(t, fresh, "GET", zonePath+"/instances/web", "")
	if sshPortOf(after) != port || str(after["nimbusSSHUser"]) != user {
		t.Errorf("the instance's SSH moved from %d %q to %v %v", port, user, after["nimbusSSHPort"], after["nimbusSSHUser"])
	}
	if r := sshdtest.Run(t, port, key, "alice", "", "true"); r.Code != 7 {
		t.Errorf("SSH on the recorded port %d: %d %q", port, r.Code, r.Stderr)
	}
	for _, x := range others {
		vmtest.CheckUntouched(t, store, x, fresh.vms.Get(x.ID) != nil)
	}
}
