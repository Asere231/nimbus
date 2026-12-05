// Package vmtest stands in for ANOTHER cloud's instance in a cloud's own
// tests, so a restart can be checked against a store and a Docker daemon
// shared by all three clouds -- which is how Nimbus runs.
//
// It writes exactly what a reattach reads: the stored resource, carrying
// the other cloud's name and the SSH port and user it recorded, and a
// running container labelled as an instance of that resource.
package vmtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Foreign is an instance belonging to a cloud other than the one under test.
type Foreign struct {
	Cloud string
	ID    string
	Port  int    // the SSH port it recorded
	User  string // the SSH user it recorded
}

// AddForeign stores an instance of cloud with id and starts its container
// in f, recording a free port and user as that cloud would have.
func AddForeign(t *testing.T, store *core.Store, f *docker.Fake, cloud, id, user string) Foreign {
	t.Helper()
	port := freePort(t)
	body, _ := json.Marshal(map[string]any{"nimbusSSHPort": port, "nimbusSSHUser": user})
	store.Put(&core.Resource{Cloud: cloud, ID: id, Type: "Foreign/instance", Name: "foreign", Backing: "real", Body: body})
	name := fmt.Sprintf("nimbus-%s-foreign-%d", cloud, port)
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: name, Image: "alpine:3.20",
		Labels: map[string]string{
			docker.LabelRole:     "instance",
			docker.LabelResource: id,
			docker.LabelInstance: "foreign",
		},
	}); err != nil {
		t.Fatal(err)
	}
	return Foreign{Cloud: cloud, ID: id, Port: port, User: user}
}

// CheckUntouched fails t if the cloud under test adopted x: held it in its
// engine (adopted reports whether get(x.ID) is non-nil), served SSH on the
// port x recorded, or rewrote what x recorded about SSH.
func CheckUntouched(t *testing.T, store *core.Store, x Foreign, adopted bool) {
	t.Helper()
	if adopted {
		t.Errorf("the %s instance %s was adopted by another cloud's engine", x.Cloud, x.ID)
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", x.Port), time.Second); err == nil {
		c.Close()
		t.Errorf("something serves SSH on %d, the port the %s instance recorded", x.Port, x.Cloud)
	}
	r, err := store.Get(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Port int    `json:"nimbusSSHPort"`
		User string `json:"nimbusSSHUser"`
	}
	_ = json.Unmarshal(r.Body, &got)
	if got.Port != x.Port || got.User != x.User {
		t.Errorf("the %s instance's recorded SSH became %d %q, was %d %q", x.Cloud, got.Port, got.User, x.Port, x.User)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}
