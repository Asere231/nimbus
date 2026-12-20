package run

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Changing how many replicas a running service has (2026-12-19).

const scaleID = "/subscriptions/x/app/web"

func newScaleEngine(t *testing.T) (*Engine, *docker.Fake) {
	t.Helper()
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	f.Images["redis:alpine"] = true
	f.Answer = true
	return New(Config{NamePrefix: "nimbus-app", StartTimeout: 5 * time.Second,
		PortBase: docker.FreeLoopbackPort()}, f), f
}

func webSpec() *Service {
	return &Service{ResourceID: scaleID, Name: "web", Image: "nginx:alpine",
		Env: map[string]string{"A": "1"}, Sidecars: []Sidecar{{Name: "cache", Image: "redis:alpine"}}}
}

// to asks for n replicas, whatever is running.
func to(n int) func(*Service) (*Service, int) {
	return func(*Service) (*Service, int) { return webSpec(), n }
}

func mustScale(t *testing.T, e *Engine, n int) {
	t.Helper()
	if err := e.Scale(context.Background(), scaleID, to(n)); err != nil {
		t.Fatalf("scaling to %d: %v", n, err)
	}
	if got := e.Get(scaleID).Count(); got != n {
		t.Fatalf("%d replicas registered, want %d", got, n)
	}
}

func TestScaleAddsAndRemovesWholeReplicas(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 1) // from nothing
	first := e.Get(scaleID).Container
	mustScale(t, e, 3)
	if got := len(f.Containers()); got != 6 {
		t.Fatalf("%d containers for three replicas with a sidecar each, want 6: %v", got, names(f.Containers()))
	}
	svc := e.Get(scaleID)
	if svc.Container != first {
		t.Errorf("scaling out replaced the first replica: %s, was %s", svc.Container, first)
	}
	for _, rep := range svc.Extra {
		o, _ := f.RunOptionsFor(rep.Container)
		if o.Env["A"] != "1" || len(rep.Sidecars) != 1 {
			t.Errorf("replica %s: env %v, sidecars %v", rep.Container, o.Env, rep.Sidecars)
		}
	}
	mustScale(t, e, 1)
	if got := names(f.Containers()); len(got) != 2 {
		t.Errorf("left after scaling in to one: %v, want it and its sidecar", got)
	}
	mustScale(t, e, 0)
	if got := names(f.Containers()); len(got) != 0 {
		t.Errorf("left after scaling to zero: %v", got)
	}
	mustScale(t, e, 2) // and back
}

// A replica is added under the lowest free number, so one that was lost in
// the middle does not make the next collide.
func TestScaleUsesTheLowestFreeNumber(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 3)
	svc := e.Get(scaleID)
	gone := *svc
	gone.Extra = svc.Extra[1:] // number 1 is not registered any more
	for _, c := range []string{svc.Extra[0].Container, svc.Extra[0].Sidecars[0].Container} {
		_ = f.Remove(context.Background(), c)
	}
	e.Put(&gone)
	mustScale(t, e, 3)
	if got := len(f.Containers()); got != 6 {
		t.Errorf("%d containers, want 6: %v", got, names(f.Containers()))
	}
}

// After a restart the registry knows no sidecars. Scaling in still removes
// the replica's own.
func TestScalingInAfterARestartTakesTheSidecarsToo(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 3)
	again := New(Config{NamePrefix: "nimbus-app", StartTimeout: 5 * time.Second}, f)
	again.Reattach(context.Background(), nil)
	if got := again.Get(scaleID).Count(); got != 3 {
		t.Fatalf("adopted %d replicas, want 3", got)
	}
	mustScale(t, again, 1)
	if got := names(f.Containers()); len(got) != 2 {
		t.Errorf("left: %v, want one replica and its sidecar", got)
	}
}

// A request the service is answering is finished before its replica goes.
func TestScalingInWaitsForOpenRequests(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 1)
	in, out := make(chan struct{}), make(chan struct{})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(in)
		<-out
		_, _ = w.Write([]byte("whole"))
	})}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	slow := *e.Get(scaleID)
	slow.Port = l.Addr().(*net.TCPAddr).Port
	e.Put(&slow)

	rec := httptest.NewRecorder()
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		e.ProxyRunning(rec, httptest.NewRequest(http.MethodGet, "/", nil), scaleID)
	}()
	<-in
	scaled := make(chan error, 1)
	go func() { scaled <- e.Scale(context.Background(), scaleID, to(0)) }()
	for e.Get(scaleID) != nil { // nothing new is sent to it
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if len(f.Containers()) == 0 {
		t.Fatal("the replica was removed while it was answering a request")
	}
	close(out)
	<-answered
	if rec.Body.String() != "whole" {
		t.Errorf("the request got %q", rec.Body.String())
	}
	if err := <-scaled; err != nil {
		t.Fatal(err)
	}
	if got := names(f.Containers()); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
}

func TestProxyRunningSaysWhenNothingRuns(t *testing.T) {
	e, _ := newScaleEngine(t)
	rec := httptest.NewRecorder()
	if e.ProxyRunning(rec, httptest.NewRequest(http.MethodGet, "/", nil), scaleID) || rec.Body.Len() > 0 {
		t.Errorf("nothing runs, and the request was answered: %s", rec.Body)
	}
	mustScale(t, e, 3)
	seen := map[string]int{}
	for range 6 {
		rec := httptest.NewRecorder()
		if !e.ProxyRunning(rec, httptest.NewRequest(http.MethodGet, "/", nil), scaleID) {
			t.Fatal("not running")
		}
		seen[rec.Body.String()]++
	}
	if len(seen) != 3 {
		t.Errorf("six requests over three replicas went to %v", seen)
	}
}

// A new replica gets no requests before it answers, and one that never does
// is taken away again, leaving the others.
func TestAReplicaThatNeverAnswersIsNotAdded(t *testing.T) {
	e, f := newScaleEngine(t)
	e.cfg.StartTimeout = 300 * time.Millisecond
	mustScale(t, e, 1)
	f.Answer = false
	err := e.Scale(context.Background(), scaleID, to(2))
	if err == nil {
		t.Fatal("a replica that never answered was added")
	}
	if got := e.Get(scaleID).Count(); got != 1 {
		t.Errorf("%d replicas registered, want 1", got)
	}
	if got := names(f.Containers()); len(got) != 2 {
		t.Errorf("containers: %v, want the first replica and its sidecar", got)
	}
}

// A delete calls off a scale in flight and nothing is left.
func TestADeleteDuringAScale(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 1)
	hold := make(chan struct{})
	f.BlockRun = hold
	scaled := make(chan error, 1)
	go func() { scaled <- e.Scale(context.Background(), scaleID, to(3)) }()
	waitStarting(t, e, 1)
	deleted := make(chan error, 1)
	go func() { deleted <- e.Delete(context.Background(), scaleID) }()
	time.Sleep(50 * time.Millisecond)
	close(hold)
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	<-scaled
	if got := names(f.Containers()); len(got) != 0 || e.Get(scaleID) != nil {
		t.Errorf("left after the delete: %v, registered %v", got, e.Get(scaleID))
	}
}

func TestScaleAfterShutdownIsRefused(t *testing.T) {
	e, f := newScaleEngine(t)
	e.Shutdown(context.Background())
	if err := e.Scale(context.Background(), scaleID, to(1)); err == nil || len(f.AllRuns()) != 0 {
		t.Errorf("err %v, containers %v", err, names(f.Containers()))
	}
}

// --- a service that serves no port -------------------------------------------

func TestAServiceWithNoPortIsReadyWhenItRuns(t *testing.T) {
	e, f := newScaleEngine(t)
	f.Answer = false
	svc := &Service{ResourceID: scaleID, Name: "worker", Image: "nginx:alpine", NoPort: true}
	if err := e.Start(context.Background(), svc); err != nil {
		t.Fatalf("a worker that runs did not become ready: %v", err)
	}
	o, _ := f.RunOptionsFor(svc.Container)
	if len(o.Ports) != 0 || e.Get(scaleID).Port != 0 {
		t.Errorf("published %v for a service with no port", o.Ports)
	}
	if e.ProxyRunning(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), scaleID) {
		t.Error("a request was sent to a service with no port")
	}
}

func TestAServiceWithNoPortThatEndsDoesNotStart(t *testing.T) {
	e, f := newScaleEngine(t)
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 3, true })
	err := e.Start(context.Background(), &Service{ResourceID: scaleID, Name: "worker", Image: "nginx:alpine", NoPort: true})
	var ended *EndedError
	if !errors.As(err, &ended) || ended.Code != 3 || !strings.Contains(err.Error(), "exit code 3") {
		t.Errorf("err = %v, want that the process ended with code 3", err)
	}
}

// Leftovers takes the sidecars of what it finds, which carry another role.
func TestLeftoversTakesSidecarsToo(t *testing.T) {
	e, f := newScaleEngine(t)
	e.cfg.StartTimeout = 100 * time.Millisecond
	f.Answer = false
	if err := e.Start(context.Background(), webSpec()); err == nil {
		t.Fatal("started")
	}
	if len(f.Containers()) != 2 {
		t.Fatalf("want the failed app kept for its logs: %v", names(f.Containers()))
	}
	e.Leftovers(context.Background(), func(id string) bool { return id == scaleID })
	if got := names(f.Containers()); len(got) != 0 {
		t.Errorf("left: %v", got)
	}
}
