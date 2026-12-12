package azure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Every Azure type that runs a container, deleted: directly, with its
// resource group, while it is starting, across a restart, and with Docker
// down. Clusters have tests of their own in aks_delete_test.go.

type deletable struct {
	name, typ, role, extra string
	status                 int
}

var deletables = []deletable{
	{"regxyz", typeRegistry, "registry", "", 202},
	{"capp", typeContainerApp, "service", "", 202},
	{"fapp", typeFunctionApp, roleFunctionApp, `"kind":"functionapp,linux",`, 200},
	{"wapp", typeFunctionApp, roleFunctionApp, `"kind":"app,linux,container",`, 200},
	{"vm", typeVirtualMachine, "instance", "", 202},
}

func (d deletable) id() string { return delRG + "/providers/" + d.typ + "/" + d.name }

// seed stores the resource with what it runs: the container its engine would
// have named, and a sidecar where its type can have one.
func (d deletable) seed(t *testing.T, s *Server, f *docker.Fake) {
	t.Helper()
	s.store.Put(&core.Resource{Cloud: "azure", ID: delRG, Type: "Microsoft.Resources/resourceGroups", Name: "rg",
		ParentID: sub, Body: []byte(`{"id":"` + delRG + `","name":"rg","location":"eastus"}`)})
	s.store.Put(&core.Resource{Cloud: "azure", ID: d.id(), Type: d.typ, Name: d.name, ParentID: delRG,
		Body: []byte(`{` + d.extra + `"id":"` + d.id() + `","name":"` + d.name + `","properties":{"provisioningState":"Succeeded"}}`)})
	prefix := map[string]string{"regxyz": "nimbus-acr", "capp": "nimbus-aca", "vm": "nimbus-vm"}[d.name]
	if prefix == "" {
		prefix = "nimbus-fnapp"
	}
	name := docker.Name(prefix, d.id(), d.name)
	if d.name == "regxyz" {
		name = registryContainerName(d.id(), d.name)
	}
	run := func(name, role string) {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "x",
			Labels: map[string]string{docker.LabelResource: d.id(), docker.LabelRole: role}}); err != nil {
			t.Fatal(err)
		}
	}
	run(name, d.role)
	if d.name == "capp" {
		run(name+"-side", "sidecar")
	}
	if d.name == "fapp" {
		f.Images[docker.ImageTag("nimbus-fnapp", d.id(), d.name)] = true
	}
}

func nothingLeft(t *testing.T, what string, s *Server, f *docker.Fake, d deletable) {
	t.Helper()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("%s: containers left: %v", what, left)
	}
	if s.store.Exists(d.id()) {
		t.Errorf("%s: the record is left", what)
	}
	if d.name == "fapp" && f.Images[docker.ImageTag("nimbus-fnapp", d.id(), d.name)] {
		t.Errorf("%s: the built image is left", what)
	}
}

func TestADeleteRemovesWhatRunsBeforeTheRecord(t *testing.T) {
	for _, d := range deletables {
		for _, path := range []string{d.id(), strings.ToUpper(d.id()[:60]) + d.id()[60:], delRG} {
			srv, s, f := newAKSTestServer(t)
			d.seed(t, s, f)
			f.OnRemove = func(c docker.Container) {
				if id := c.Labels[docker.LabelResource]; !s.store.Exists(id) || s.store.Wanted(id) {
					t.Errorf("%s: %s went with the record not saying so", d.name, c.Name)
				}
			}
			want := d.status
			if path == delRG {
				want = 202
			}
			if res := del(t, srv, path); res.StatusCode != want {
				t.Errorf("DELETE %s = %d, want %d", path, res.StatusCode, want)
			}
			nothingLeft(t, d.name+" "+path, s, f, d)
			if got := s.store.Exists(delRG); got == (path == delRG) {
				t.Errorf("%s: resource group exists = %v", path, got)
			}
		}
	}
}

func TestARestartFinishesADelete(t *testing.T) {
	for _, d := range deletables {
		for _, root := range []string{d.id(), delRG} {
			_, s, f := newAKSTestServer(t)
			d.seed(t, s, f)
			s.store.MarkDeleting(root)
			f.Unavailable = true
			s.reattach(context.Background())
			if !s.isDeleting(d.id()) || !s.store.Exists(delRG) {
				t.Errorf("%s: with Docker down the record did not wait", d.name)
			}
			f.Unavailable = false
			s.reattach(context.Background())
			nothingLeft(t, d.name+" "+root, s, f, d)
			if got := s.store.Exists(delRG); got == (root == delRG) {
				t.Errorf("%s: resource group exists = %v", root, got)
			}
		}
	}
}

// Nothing may be added to a resource, or a resource group, on its way out.
func TestAWriteIsRefusedWhileItsTargetIsBeingDeleted(t *testing.T) {
	srv, s, f := newAKSTestServer(t)
	d := deletables[4]
	d.seed(t, s, f)
	_, release, _ := s.deletes.Begin(context.Background(), d.id())
	old := deleteWait
	deleteWait = 20 * time.Millisecond
	defer func() { deleteWait = old }()
	res := del(t, srv, delRG)
	for _, p := range []string{d.id(), delRG, delRG + "/providers/Microsoft.Network/virtualNetworks/new"} {
		if code, body := do(t, srv, "PUT", p, map[string]any{"location": "eastus"}); code != 409 {
			t.Errorf("PUT %s = %d %v, want 409", p, code, body)
		}
	}
	if code, body := do(t, srv, "GET", delRG, nil); code != 200 || body["properties"].(map[string]any)["provisioningState"] != stateDeleting {
		t.Errorf("the resource group reads %d %v", code, body)
	}
	release()
	for i := 0; pollDelete(t, srv, res) != "Succeeded"; i++ {
		if i > 200 {
			t.Fatal("the operation never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	nothingLeft(t, "after", s, f, d)
}

// Each type's create, held in `docker run`, with a delete arriving then.
func TestAResourceDeletedWhileStartingLeavesNothing(t *testing.T) {
	image := func(img string) map[string]any {
		return map[string]any{"location": "eastus", "properties": map[string]any{
			"template": map[string]any{"containers": []any{map[string]any{"name": "a", "image": img}}}}}
	}
	for name, c := range map[string]struct {
		id   string
		body map[string]any
	}{
		"registry": {delRG + "/providers/" + typeRegistry + "/regxyz", map[string]any{"location": "eastus", "sku": map[string]any{"name": "Basic"}}},
		"capp":     {delRG + "/providers/" + typeContainerApp + "/capp", image("nginx:alpine")},
		"wapp": {delRG + "/providers/" + typeFunctionApp + "/wapp", map[string]any{"location": "eastus", "kind": "app,linux,container",
			"properties": map[string]any{"siteConfig": map[string]any{"linuxFxVersion": "DOCKER|nginx:alpine"}}}},
		"fapp": {delRG + "/providers/" + typeFunctionApp + "/fapp", map[string]any{"location": "eastus", "kind": "functionapp,linux"}},
	} {
		srv, s, f := newAKSTestServer(t)
		for _, img := range []string{"nginx:alpine", s.cfg.RegistryImage, pythonFunctionImage} {
			f.Images[img] = true
		}
		f.BlockRun = make(chan struct{})
		ef := enteredFake{f, make(chan string, 1)}
		s.useDocker(ef)
		do(t, srv, "PUT", delRG, map[string]any{"location": "eastus"})
		if code, body := do(t, srv, "PUT", c.id, c.body); code >= 300 {
			t.Fatalf("%s: create = %d %v", name, code, body)
		}
		select {
		case <-ef.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the start never reached docker run", name)
		}
		time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
		del(t, srv, c.id)
		s.waitForProvisions()
		if left := f.Containers(); len(left) != 0 {
			t.Errorf("%s: containers left: %v", name, left)
		}
		if s.store.Exists(c.id) {
			t.Errorf("%s: the record is left", name)
		}
	}
}

// A normal stop waits for what is under way. Measured 2026-12-12: a SIGTERM
// 0.1 s after a registry's create or delete left its container.
func TestShutdownWaitsForRegistriesAndDeletes(t *testing.T) {
	srv, s, f := newAKSTestServer(t)
	f.Images[s.cfg.RegistryImage] = true
	f.BlockRun = make(chan struct{})
	ef := enteredFake{f, make(chan string, 1)}
	s.useDocker(ef)
	do(t, srv, "PUT", delRG, map[string]any{"location": "eastus"})
	do(t, srv, "PUT", delRG+"/providers/"+typeRegistry+"/regxyz", map[string]any{"location": "eastus"})
	<-ef.entered
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	s.Shutdown(context.Background())
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("a create under way left %v", left)
	}

	srv, s, f = newAKSTestServer(t)
	d := deletables[1]
	d.seed(t, s, f)
	_, release, _ := s.deletes.Begin(context.Background(), d.id())
	answered := make(chan struct{})
	go func() { del(t, srv, d.id()); close(answered) }()
	for !s.isDeleting(d.id()) {
		time.Sleep(time.Millisecond)
	}
	time.AfterFunc(50*time.Millisecond, release)
	s.Shutdown(context.Background())
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("a delete under way left %v", left)
	}
	<-answered
}
