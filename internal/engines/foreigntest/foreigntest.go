// Package foreigntest stands in for ANOTHER cloud's cluster, function or
// service in a cloud's own restart tests, so a reattach can be checked
// against a store and a Docker daemon shared by all three clouds -- which
// is how Nimbus runs.
//
// It is vmtest's sibling. The vm engine was the first to be caught
// adopting another cloud's containers; the k3s, functions and run engines
// had the same shape, because their role labels are shared too: every
// cluster is `server`, a Lambda and a Cloud Function are both `function`,
// and a container app and a Cloud Run service are both `service`.
package foreigntest

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Foreign is a resource belonging to a cloud other than the one under test.
type Foreign struct {
	Cloud string
	ID    string
	Role  string
	Body  []byte // what was stored, which must come back byte for byte
}

// Add stores a resource of cloud with id, carrying body, and starts a
// running container in f labelled with role, published on a port as the
// engine that started it would have done.
func Add(t *testing.T, store *core.Store, f *docker.Fake, cloud, id, role, body string) Foreign {
	t.Helper()
	// A port nothing holds, not a counter from 9900: the Fake publishes as
	// Docker does, and a fixed number another test process holds is a
	// refused run.
	port := docker.FreeLoopbackPort()
	store.Put(&core.Resource{Cloud: cloud, ID: id, Type: "Foreign/" + role, Name: "foreign", Backing: "real", Body: []byte(body)})
	ports := map[string]string{}
	switch role {
	case "server":
		ports[fmt.Sprintf("127.0.0.1:%d", port)] = "6443"
	case "function":
		ports[fmt.Sprintf("127.0.0.1:%d", port)] = "8080"
	default:
		ports[fmt.Sprintf("127.0.0.1:%d", port)] = "80"
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: fmt.Sprintf("nimbus-%s-foreign-%s-%d", cloud, role, port), Image: "alpine:3.20",
		Ports: ports,
		Labels: map[string]string{
			docker.LabelRole:     role,
			docker.LabelResource: id,
			docker.LabelCluster:  "foreign",
			docker.LabelFunction: "foreign",
			docker.LabelService:  "foreign",
		},
	}); err != nil {
		t.Fatal(err)
	}
	r, err := store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return Foreign{Cloud: cloud, ID: id, Role: role, Body: r.Body}
}

// CheckUntouched fails t if the cloud under test adopted x into one of its
// engines (adopted reports whether that engine's Get(x.ID) is non-nil) or
// wrote anything into x's stored body -- which is what an adopted cluster
// suffers: the adopting cloud records ITS status and endpoint on it.
func CheckUntouched(t *testing.T, store *core.Store, x Foreign, engine string, adopted bool) {
	t.Helper()
	if adopted {
		t.Errorf("the %s %s %s was adopted by this cloud's %s engine", x.Cloud, x.Role, x.ID, engine)
	}
	r, err := store.Get(x.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Cloud != x.Cloud {
		t.Errorf("the %s %s now says it belongs to %s", x.Cloud, x.ID, r.Cloud)
	}
	if !bytes.Equal(r.Body, x.Body) {
		t.Errorf("the %s %s %s was rewritten by another cloud's reattach:\n was %s\n now %s", x.Cloud, x.Role, x.ID, x.Body, r.Body)
	}
}
