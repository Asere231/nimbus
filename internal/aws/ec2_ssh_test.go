package aws

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/vm/vmtest"
	"github.com/Asere231/nimbus/internal/sshd/sshdtest"
)

// sshServer is an AWS server that serves SSH for its instances, over the
// Docker Fake, whose containers echo what a session ran in them.
func sshServer(t *testing.T, store *core.Store, bus *core.Bus, keep bool) (*Server, *docker.Fake) {
	t.Helper()
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "http://localhost:4702", SSHHostKey: host, KeepClusters: keep}, store, bus)
	f := docker.NewFakeFor(t)
	f.Images[DefaultInstanceImage] = true
	f.Images["debian:12"] = true
	f.ExecStreamFunc = func(name string, cmd []string, stdin io.Reader, stdout, stderr io.Writer) int {
		fmt.Fprintf(stdout, "%s: %s", name, strings.Join(cmd, " "))
		return 7
	}
	s.UseDocker(f)
	t.Cleanup(func() { s.vms.Shutdown(context.Background()) })
	return s, f
}

func newSSHServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	return sshServer(t, store, bus, true)
}

// sshFields is what an instance's stored body says about SSH.
type sshFields struct {
	Port int      `json:"nimbusSSHPort"`
	User string   `json:"nimbusSSHUser"`
	Keys []string `json:"nimbusPublicKeys"`
}

func instanceSSH(t *testing.T, s *Server, id string) sshFields {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, err := s.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		var f sshFields
		_ = json.Unmarshal(r.Body, &f)
		if f.Port != 0 || time.Now().After(deadline) {
			return f
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func runWithKey(t *testing.T, s *Server, keyName, pub string) string {
	t.Helper()
	vpc := makeVPC(t, s, "10.0.0.0/16", "main")
	subnet := makeSubnet(t, s, vpc, "10.0.1.0/24")
	sg := makeSG(t, s, vpc, "ssh")
	// Escaped: base64 carries '+', which a form body reads as a space.
	mustEC2(t, s, "Action=ImportKeyPair&KeyName="+keyName+
		"&PublicKeyMaterial="+url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(pub))))
	body := mustEC2(t, s, runInstancesBody(subnet, sg, keyName))
	var got struct {
		Instances []xmlInstance `xml:"instancesSet>item"`
	}
	if err := xml.Unmarshal(body, &got); err != nil || len(got.Instances) != 1 {
		t.Fatalf("%v\n%s", err, body)
	}
	id := got.Instances[0].InstanceID
	waitForState(t, s, id, stateRunning)
	return id
}

// `ssh -i key.pem ec2-user@127.0.0.1 -p PORT` reaches the instance launched
// with that key pair. The users are the ones AWS's own images use, since an
// AMI here is opaque and cannot say which one it is; the port and the
// usual user are recorded on the instance, where `nimbus ssh --print`
// finds them.
func TestAnEC2InstanceAnswersSSHWithItsKeyPair(t *testing.T) {
	s, _ := newSSHServer(t)
	key, pub := sshdtest.Keygen(t, "-t", "rsa", "-b", "3072")
	id := runWithKey(t, s, "laptop", pub)

	got := instanceSSH(t, s, id)
	if got.Port == 0 || got.User != "ec2-user" {
		t.Fatalf("recorded SSH = %+v, want a port and ec2-user", got)
	}
	m := s.vms.Get(id)
	for _, user := range []string{"ec2-user", "root", "ubuntu", "admin"} {
		r := sshdtest.Run(t, got.Port, key, user, "", "id")
		if r.Code != 7 || r.Stdout != m.Container+": sh -c id" {
			t.Errorf("as %s: %d %q %q", user, r.Code, r.Stdout, r.Stderr)
		}
	}
	if r := sshdtest.Run(t, got.Port, key, "bob", "", "id"); !r.Denied() {
		t.Errorf("an unknown user got in: %d %q", r.Code, r.Stderr)
	}
	other, _ := sshdtest.Keygen(t)
	if r := sshdtest.Run(t, got.Port, other, "ec2-user", "", "id"); !r.Denied() {
		t.Errorf("a key the instance was not launched with got in: %d %q", r.Code, r.Stderr)
	}
}

// The key is the instance's from launch on, as in real AWS, where deleting
// a key pair does not touch the instances launched with it.
func TestDeletingTheKeyPairDoesNotLockTheInstanceOut(t *testing.T) {
	s, _ := newSSHServer(t)
	key, pub := sshdtest.Keygen(t)
	id := runWithKey(t, s, "laptop", pub)
	port := instanceSSH(t, s, id).Port

	mustEC2(t, s, "Action=DeleteKeyPair&Version=2016-11-15&KeyName=laptop")
	if r := sshdtest.Run(t, port, key, "ec2-user", "", "true"); r.Code != 7 {
		t.Errorf("after deleting the key pair: %d %q", r.Code, r.Stderr)
	}
}

// An instance launched with no key pair has nothing to log in with.
func TestAnInstanceWithoutAKeyPairRefusesEveryKey(t *testing.T) {
	s, _ := newSSHServer(t)
	key, _ := sshdtest.Keygen(t)
	vpc := makeVPC(t, s, "10.0.0.0/16", "main")
	subnet := makeSubnet(t, s, vpc, "10.0.1.0/24")
	sg := makeSG(t, s, vpc, "ssh")
	body := mustEC2(t, s, runInstancesBody(subnet, sg, ""))
	var got struct {
		Instances []xmlInstance `xml:"instancesSet>item"`
	}
	if err := xml.Unmarshal(body, &got); err != nil || len(got.Instances) != 1 {
		t.Fatalf("%v\n%s", err, body)
	}
	id := got.Instances[0].InstanceID
	waitForState(t, s, id, stateRunning)
	if r := sshdtest.Run(t, instanceSSH(t, s, id).Port, key, "ec2-user", "", "true"); !r.Denied() {
		t.Errorf("got in with no key pair: %d %q", r.Code, r.Stderr)
	}
}

// The wiring, not the engine: a restarted Nimbus adopts the container and
// serves SSH again on the port the instance recorded -- through the
// cloud's own reattach, which is the call a unit test of the engine alone
// cannot prove is made.
func TestARestartServesSSHAgainOnTheRecordedPort(t *testing.T) {
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s, f := sshServer(t, store, bus, true)
	key, pub := sshdtest.Keygen(t)
	id := runWithKey(t, s, "laptop", pub)
	port := instanceSSH(t, s, id).Port
	// The process goes away; --persist leaves the container running.
	s.vms.Shutdown(context.Background())
	if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		c.Close()
		t.Fatal("the old process is still listening")
	}

	fresh, _ := sshServer(t, store, bus, true)
	fresh.UseDocker(f)
	fresh.reattach(context.Background())
	if r := sshdtest.Run(t, port, key, "ec2-user", "", "true"); r.Code != 7 {
		t.Errorf("after a restart, on the recorded port %d: %d %q", port, r.Code, r.Stderr)
	}
}

// One store and one Docker daemon serve all three clouds, so every cloud's
// instance containers carry the same role label. A restart must adopt only
// AWS's own: before this, each cloud adopted all of them, served SSH for
// each a second and third time, and rewrote the recorded port and user --
// so an EC2 instance refused its own key on every port.
func TestAMultiCloudRestartAdoptsOnlyEC2Instances(t *testing.T) {
	ctx := context.Background()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s, f := sshServer(t, store, bus, true)
	key, pub := sshdtest.Keygen(t)
	id := runWithKey(t, s, "laptop", pub)
	before := instanceSSH(t, s, id)
	others := []vmtest.Foreign{
		vmtest.AddForeign(t, store, f, "azure", "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/other", "nimbus"),
		vmtest.AddForeign(t, store, f, "gcp", "http://localhost:4703/compute/v1/projects/p/zones/us-central1-a/instances/other", "alice"),
	}
	s.vms.Shutdown(ctx)

	fresh, _ := sshServer(t, store, bus, true)
	fresh.UseDocker(f)
	fresh.reattach(ctx)

	after := instanceSSH(t, fresh, id)
	if after.Port != before.Port || after.User != before.User {
		t.Errorf("the EC2 instance's SSH moved from %d %q to %d %q", before.Port, before.User, after.Port, after.User)
	}
	if r := sshdtest.Run(t, before.Port, key, "ec2-user", "", "true"); r.Code != 7 {
		t.Errorf("SSH on the recorded port %d: %d %q", before.Port, r.Code, r.Stderr)
	}
	for _, x := range others {
		vmtest.CheckUntouched(t, store, x, fresh.vms.Get(x.ID) != nil)
	}
}
