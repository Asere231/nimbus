package gcp

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Deleting an instance, a Cloud Run service and a Cloud Function: the mark,
// then the containers, then the record.
//
// Measured 2026-12-12 with --persist, before: killed while the delete was
// unanswered, each came back reading RUNNING, SUCCEEDED or ACTIVE with no
// container.

type gcpDeletable struct{ typ, id, path, role string }

func gcpDeletables(s *Server) []gcpDeletable {
	return []gcpDeletable{
		{TypeInstance, s.instanceLink("zones/us-central1-a", "gone"), "/compute/v1/projects/nimbus-local/zones/us-central1-a/instances/gone", "instance"},
		{TypeRunService, s.serviceName("us-central1", "gone"), runPath + "/gone", "service"},
		{TypeFunction, s.functionName("us-central1", "gone"), "/v2/projects/nimbus-local/locations/us-central1/functions/gone", "function"},
	}
}

// seed stores the resource and runs what it would have: two revisions for a
// service, which is what a traffic split does, and a built image for a
// function.
func (d gcpDeletable) seed(t *testing.T, s *Server, f *docker.Fake) {
	t.Helper()
	s.store.Put(&core.Resource{Cloud: "gcp", ID: d.id, Type: d.typ, Name: "gone", Body: []byte(`{"name":"gone"}`)})
	ids := []string{d.id}
	if d.typ == TypeRunService {
		ids = []string{d.id + "/revisions/r1", d.id + "/revisions/r2"}
		for _, id := range ids {
			s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeRunRevision, ParentID: d.id, Body: []byte(`{}`)})
		}
	}
	if d.typ == TypeFunction {
		f.Images[functionImageTag("gone", d.id)] = true
	}
	for _, id := range ids {
		prefix := map[string]string{TypeInstance: "nimbus-gce", TypeRunService: "nimbus-run", TypeFunction: "nimbus-gcf"}[d.typ]
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: docker.Name(prefix, id, "gone"), Image: "x",
			Labels: map[string]string{docker.LabelResource: id, docker.LabelRole: d.role}}); err != nil {
			t.Fatal(err)
		}
	}
}

func (d gcpDeletable) gone(t *testing.T, s *Server, f *docker.Fake) {
	t.Helper()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("%s: containers left: %v", d.typ, left)
	}
	if left := s.store.List(func(r *core.Resource) bool { return strings.HasPrefix(r.ID, d.id) }); len(left) != 0 {
		t.Errorf("%s: records left: %v", d.typ, left[0].ID)
	}
	if f.Images[functionImageTag("gone", d.id)] {
		t.Errorf("%s: the built image is left", d.typ)
	}
}

func TestAGCPDeleteRemovesWhatRunsBeforeTheRecord(t *testing.T) {
	for i := range 3 {
		f := docker.NewFakeFor(t)
		s := shutdownServer(t, true, f)
		d := gcpDeletables(s)[i]
		d.seed(t, s, f)
		f.OnRemove = func(c docker.Container) {
			if id := c.Labels[docker.LabelResource]; !s.store.Exists(id) || s.store.Wanted(id) {
				t.Errorf("%s: %s went with the record not saying so", d.typ, c.Name)
			}
		}
		must(t, s, http.MethodDelete, d.path, "")
		d.gone(t, s, f)
	}
}

func TestARestartFinishesAGCPDelete(t *testing.T) {
	for i := range 3 {
		f := docker.NewFakeFor(t)
		s := shutdownServer(t, true, f)
		d := gcpDeletables(s)[i]
		d.seed(t, s, f)
		s.store.MarkDeleting(d.id)
		f.Unavailable = true
		s.reattach(context.Background())
		if !s.store.Exists(d.id) {
			t.Errorf("%s: with Docker down the record did not wait", d.typ)
		}
		f.Unavailable = false
		s.reattach(context.Background())
		d.gone(t, s, f)
	}
}

func TestAServiceDeletedWhileStartingLeavesNothing(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	f.BlockRun = make(chan struct{})
	ef := enteredFake{f, make(chan string, 1)}
	s := shutdownServer(t, true, ef)
	must(t, s, http.MethodPost, runPath+"?serviceId=gone", runBody)
	<-ef.entered
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	must(t, s, http.MethodDelete, runPath+"/gone", "")
	gcpDeletables(s)[1].gone(t, s, f)
}
