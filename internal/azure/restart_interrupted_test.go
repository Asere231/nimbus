package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// A --persist restart finishes what the last process had accepted.
//
// Measured 2026-12-12 with a kill -9 0.05 to 0.6 s after each request, on the
// rule of 2026-12-06 these tests replace: a create cut short read Failed on
// every type, and an update cut short read Succeeded with the OLD container
// still serving, or Failed with none.

type unfinished struct {
	name, typ, role, prefix, body string
	image                         string // what the saved body runs
}

func unfinishedKinds() []unfinished {
	app := `"properties":{"provisioningState":"Creating",`
	return []unfinished{
		{"regxyz", typeRegistry, "registry", "", `{` + app + `"loginServer":"localhost:%d"}}`, "registry:2"},
		{"capp", typeContainerApp, "service", "nimbus-aca", `{` + app + `"configuration":{"ingress":{"targetPort":80}},"template":{"containers":[
			{"name":"main","image":"new:2"},{"name":"side","image":"side:2"}]}}}`, "new:2"},
		{"wapp", typeFunctionApp, roleFunctionApp, "nimbus-fnapp", `{"kind":"app,linux,container",` + app +
			`"siteConfig":{"linuxFxVersion":"DOCKER|new:2"}}}`, "new:2"},
		{"fapp", typeFunctionApp, roleFunctionApp, "nimbus-fnapp", `{"kind":"functionapp,linux",` + app + `"siteConfig":{}}}`,
			docker.ImageTag("nimbus-fnapp", delRG+"/providers/"+typeFunctionApp+"/fapp", "fapp")},
		{"vm", typeVirtualMachine, "instance", "nimbus-vm", `{` + app + `"storageProfile":{"imageReference":{
			"publisher":"Debian","offer":"debian-12","sku":"12"}}}}`, "debian:12"},
	}
}

func (u unfinished) id() string { return delRG + "/providers/" + u.typ + "/" + u.name }

func (u unfinished) container() string {
	if u.typ == typeRegistry {
		return registryContainerName(u.id(), u.name)
	}
	return docker.Name(u.prefix, u.id(), u.name)
}

func unfinishedServer(t *testing.T, u unfinished) (*Server, *docker.Fake) {
	t.Helper()
	_, s, f := newAKSTestServer(t)
	s.cfg.ClusterTimeout = 400 * time.Millisecond
	for _, img := range []string{"new:2", "side:2", "debian:12", s.cfg.RegistryImage, pythonFunctionImage} {
		f.Images[img] = true
	}
	body := u.body
	if u.typ == typeRegistry {
		body = fmt.Sprintf(body, freeTestPort(t))
	}
	s.store.Put(&core.Resource{Cloud: "azure", ID: delRG, Type: "Microsoft.Resources/resourceGroups", Name: "rg", ParentID: sub, Body: []byte(`{}`)})
	s.store.Put(&core.Resource{Cloud: "azure", ID: u.id(), Type: u.typ, Name: u.name, ParentID: delRG, Body: []byte(body)})
	return s, f
}

var testPort atomic.Int64

// freeTestPort is a port nothing holds, and no other call in this process is
// given. It is not asked of the system: what that gives out, from 32768 on
// Linux, it also gives to any connection made before the port is opened. That
// made a namespace's create fail in CI on 2026-12-23. 2000 to 4599 is used by
// nothing else here: clusters and the engines' tests are above it.
func freeTestPort(t *testing.T) int {
	t.Helper()
	for range 1000 {
		n := testPort.Add(1)
		port := 2000 + int(int64(os.Getpid())*97+n)%2600
		if l, err := net.Listen("tcp", fmt.Sprintf(":%d", port)); err == nil {
			_ = l.Close()
			return port
		}
	}
	t.Fatal("no port is free")
	return 0
}

func TestARestartFinishesWhatWasAccepted(t *testing.T) {
	for _, u := range unfinishedKinds() {
		// What the last process left: nothing; the version before, up; a
		// container that never ran; one in a restart loop.
		for _, left := range []string{"nothing", "old", "created", "restarting"} {
			s, f := unfinishedServer(t, u)
			f.Answer = true
			if left != "nothing" {
				opts := docker.RunOptions{Name: u.container(), Image: "old:1", Labels: map[string]string{
					docker.LabelResource: u.id(), docker.LabelRole: u.role, docker.LabelRegistry: u.name}}
				if u.typ == typeRegistry {
					opts.Image = u.image
					opts.Ports = map[string]string{fmt.Sprintf("127.0.0.1:%d", s.storedRegistryPort(u.id())): "5000"}
				}
				if _, err := f.Run(context.Background(), opts); err != nil {
					t.Fatal(err)
				}
				if left != "old" {
					f.SetState(opts.Name, left == "restarting", left)
				}
			}
			s.reattach(context.Background())
			s.waitForProvisions()
			state, props := stateOf(t, s, u.id())
			if state != "Succeeded" {
				t.Errorf("%s, %s left: reads %s %v", u.name, left, state, props["error"])
			}
			want := []string{u.image}
			if u.typ == typeContainerApp {
				want = append(want, "side:2")
			}
			var got []string
			for _, c := range f.Containers() {
				if !c.Running {
					t.Errorf("%s, %s left: %s is %s", u.name, left, c.Name, c.Status)
				}
				got = append(got, c.Image)
			}
			if len(got) != len(want) || !strings.Contains(strings.Join(got, " "), want[0]) {
				t.Errorf("%s, %s left: runs %v, want %v", u.name, left, got, want)
			}
			f.Shut()
		}
	}
}

// storedRegistryPort is the port in a registry's saved login server.
func (s *Server) storedRegistryPort(id string) int {
	var body struct{ Properties struct{ LoginServer string } }
	if r, err := s.store.Get(id); err == nil {
		_ = json.Unmarshal(r.Body, &body)
	}
	return portOfLoginServer(body.Properties.LoginServer)
}

// A registry's pushed images are in its container, so it is started again and
// not replaced.
func TestAStoppedRegistryIsStartedAgainNotReplaced(t *testing.T) {
	u := unfinishedKinds()[0]
	s, f := unfinishedServer(t, u)
	f.Answer = true
	defer f.Shut()
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: u.container(), Image: "registry:2",
		Ports:  map[string]string{fmt.Sprintf("127.0.0.1:%d", s.storedRegistryPort(u.id())): "5000"},
		Labels: map[string]string{docker.LabelResource: u.id(), docker.LabelRole: "registry", docker.LabelRegistry: u.name}}); err != nil {
		t.Fatal(err)
	}
	_ = f.Stop(context.Background(), u.container())
	s.reattach(context.Background())
	s.waitForProvisions()
	if state, _ := stateOf(t, s, u.id()); state != "Succeeded" || len(f.Runs) != 1 {
		t.Errorf("reads %s after %d runs, want Succeeded and the one container", state, len(f.Runs))
	}
}

// An app that never answered is not finished because its container is up. It
// read Succeeded after a restart until 2026-12-12.
func TestARestartDoesNotCallAnAppThatNeverAnsweredSucceeded(t *testing.T) {
	for _, u := range unfinishedKinds() {
		if u.typ == typeRegistry || u.typ == typeVirtualMachine {
			continue // one waits 90 s for an answer, the other for none
		}
		s, f := unfinishedServer(t, u)
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: u.container(), Image: u.image,
			Labels: map[string]string{docker.LabelResource: u.id(), docker.LabelRole: u.role}}); err != nil {
			t.Fatal(err)
		}
		s.reattach(context.Background())
		s.waitForProvisions()
		if state, props := stateOf(t, s, u.id()); state != "Failed" || props["error"] == nil {
			t.Errorf("%s reads %s %v, want Failed with a reason", u.name, state, props["error"])
		}
	}
}

// With Docker down a container that is up cannot be told from one that is
// not there, so nothing is settled, and the work is done once it answers.
func TestARestartWithDockerDownWaitsForIt(t *testing.T) {
	old := dockerPoll
	dockerPoll = 5 * time.Millisecond
	defer func() { dockerPoll = old }()
	u := unfinishedKinds()[2]
	s, f := unfinishedServer(t, u)
	f.Answer = true
	defer f.Shut()
	d := &lateDocker{Fake: f, up: make(chan struct{})}
	s.useDocker(d)
	s.reattach(context.Background())
	if state, _ := stateOf(t, s, u.id()); state != stateCreating {
		t.Errorf("with Docker down it reads %s, want it left Creating", state)
	}
	done := make(chan struct{})
	go func() { s.adoptWhenDockerAnswers(context.Background(), s.savedWork()); close(done) }()
	time.Sleep(30 * time.Millisecond)
	close(d.up)
	<-done
	s.waitForProvisions()
	if state, _ := stateOf(t, s, u.id()); state != "Succeeded" {
		t.Errorf("once Docker answered it reads %s", state)
	}
}

// lateDocker is a Docker that is not running until up is closed.
type lateDocker struct {
	*docker.Fake
	up chan struct{}
}

func (d *lateDocker) Available(ctx context.Context) error {
	select {
	case <-d.up:
		return d.Fake.Available(ctx)
	default:
		return docker.ErrUnavailable
	}
}

// What this process creates while the adoption runs is its own business.
// Measured 2026-12-12 on nine types: a create sent as soon as Nimbus answered
// read Failed, and Succeeded later.
func TestAnAdoptionLeavesANewResourceAlone(t *testing.T) {
	for _, u := range unfinishedKinds() {
		s, f := unfinishedServer(t, u)
		r, _ := s.store.Get(u.id())
		_, _ = s.store.Delete(u.id())
		w := s.savedWork()
		s.store.Put(r)
		port45999 := docker.FreeLoopbackPort()
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: u.container(), Image: u.image,
			Ports:  map[string]string{fmt.Sprintf("127.0.0.1:%d", port45999): "5000"},
			Labels: map[string]string{docker.LabelResource: u.id(), docker.LabelRole: u.role}}); err != nil {
			t.Fatal(err)
		}
		s.adopt(context.Background(), w)
		s.waitForProvisions()
		if state, _ := stateOf(t, s, u.id()); state != stateCreating || len(f.Runs) != 1 {
			t.Errorf("%s reads %s after %d runs, want it left Creating", u.name, state, len(f.Runs))
		}
		if s.registries.get(u.id()) != nil || s.vms.Get(u.id()) != nil || s.apps.Get(u.id()) != nil || s.funcapps.Get(u.id()) != nil {
			t.Errorf("%s was adopted", u.name)
		}
	}
}

// A resource with a Provision is unfinished from the first time it is saved.
func TestAProvisionedTypeIsSavedUnfinished(t *testing.T) {
	srv, s, _ := newAKSTestServer(t)
	var first string
	s.registerHook("Microsoft.Test/things", Hook{
		AfterPut: func(s *Server, t target, body map[string]any) {
			r, _ := s.store.Get(t.ID)
			first = provisioningStateOf(r)
		},
		Provision: func(*Server, target, map[string]any) error { return nil },
	})
	do(t, srv, "PUT", delRG, map[string]any{"location": "eastus"})
	do(t, srv, "PUT", delRG+"/providers/Microsoft.Test/things/a", map[string]any{"location": "eastus"})
	if first != stateCreating {
		t.Errorf("the resource was saved as %q before it was marked", first)
	}
}

// Settled resources, a deployment and another cloud's are not started again.
func TestARestartStartsNothingThatWasFinished(t *testing.T) {
	_, s, f := newAKSTestServer(t)
	bodies := map[string]string{}
	put := func(cloud, typ, name, body string) {
		id := delRG + "/providers/" + typ + "/" + name
		s.store.Put(&core.Resource{Cloud: cloud, ID: id, Type: typ, Name: name, Body: []byte(body)})
		bodies[id] = body
	}
	for _, typ := range []string{typeRegistry, typeVirtualMachine, typeContainerApp, typeFunctionApp, typeManagedCluster} {
		put("azure", typ, "done", `{"properties":{"provisioningState":"Succeeded"}}`)
		put("azure", typ, "failed", `{"properties":{"error":{"code":"ProvisioningFailed"},"provisioningState":"Failed"}}`)
		put("aws", typ, "other", `{"properties":{"provisioningState":"Creating"}}`)
	}
	s.reattach(context.Background())
	s.waitForProvisions()
	for id, was := range bodies {
		if r, _ := s.store.Get(id); string(r.Body) != was {
			t.Errorf("%s was changed:\n was %s\n now %s", id, was, r.Body)
		}
	}
	if len(f.Runs) != 0 {
		t.Errorf("%d containers were started", len(f.Runs))
	}
}

// A cluster and its pool, cut short with the server up and one agent of the
// two it needs stopped: the server is kept, the agents are brought to three
// nodes in all, and both read Succeeded.
func TestARestartFinishesAClusterAndItsPool(t *testing.T) {
	for _, c := range []struct{ cluster, pool string }{{"Creating", "Creating"}, {"Succeeded", "Creating"}, {"Creating", "Succeeded"}} {
		_, s, f := newAKSTestServer(t)
		s.store.Put(&core.Resource{Cloud: "azure", ID: delCluster, Type: typeManagedCluster, Name: "c", Body: []byte(
			`{"properties":{"provisioningState":"` + c.cluster + `","agentPoolProfiles":[{"name":"np","count":3}]}}`)})
		pool := delCluster + "/agentPools/np"
		s.store.Put(&core.Resource{Cloud: "azure", ID: pool, Type: typeAgentPool, Name: "np", ParentID: delCluster, Body: []byte(
			`{"properties":{"provisioningState":"` + c.pool + `","count":3}}`)})
		k3stest.New(t, f).Run("nimbus-aks", delCluster, "c", 1)
		s.reattach(context.Background())
		s.waitForProvisions()
		for _, id := range []string{delCluster, pool} {
			if state, props := stateOf(t, s, id); state != "Succeeded" {
				t.Errorf("%+v: %s reads %s %v", c, id[len(delCluster)-1:], state, props["error"])
			}
		}
		if got := len(f.Containers()); got != 3 {
			t.Errorf("%+v: %d containers, want 3", c, got)
		}
	}
}
