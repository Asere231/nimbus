package run

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A service that asks to be restarted when it exits gets a restart policy
// on EVERY replica, and one that does not ask gets none.
//
// The Azure Functions host exits 0 after a storage outage because the
// platform is expected to restart it; with no policy the container sits
// Exited while the function app reads back clean. Every replica, because a
// replica is the whole group again -- one that stays down is a silent loss
// of capacity, the halving TestReattachGroupsReplicas guards against.
func TestARestartingServiceRestartsEveryReplica(t *testing.T) {
	e, f := newReplicaEngine(t)
	svc := &Service{
		ResourceID: "/subscriptions/x/sites/fn", Name: "fn",
		Image: "nginx:alpine", Replicas: 2, RestartOnExit: true,
	}
	_ = e.Start(context.Background(), svc)

	got := f.Containers()
	if len(got) != 2 {
		t.Fatalf("expected two containers, got %v", names(got))
	}
	for _, c := range got {
		opts, ok := f.LastRunOptionsFor(c.Name)
		if !ok {
			t.Fatalf("no run options recorded for %s", c.Name)
		}
		if opts.Restart != "unless-stopped" {
			t.Errorf("%s was started with restart policy %q, want unless-stopped", c.Name, opts.Restart)
		}
	}
}

func TestAnOrdinaryServiceHasNoRestartPolicy(t *testing.T) {
	e, f := newReplicaEngine(t)
	svc := &Service{ResourceID: "/subscriptions/x/app/web", Name: "web", Image: "nginx:alpine"}
	_ = e.Start(context.Background(), svc)

	for _, c := range f.Containers() {
		opts, _ := f.LastRunOptionsFor(c.Name)
		if opts.Restart != "" {
			t.Errorf("%s got restart policy %q without asking for one", c.Name, opts.Restart)
		}
	}
}

// A start that only asked whether the port answers waited out its whole
// timeout for a process that had ended.
func TestAProcessThatEndsFailsItsStartAtOnce(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	e := New(Config{StartTimeout: time.Minute}, f)
	svc := &Service{ResourceID: "/x/app", Name: "app", Image: "nginx:alpine", RestartOnExit: true, ExitIsFailure: true}
	name := docker.Name("nimbus-svc", svc.ResourceID, svc.Name)
	f.AppendLog(name, strings.Repeat("noise\n", 50)+"boom\n")
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		if o.Restart != "" {
			t.Error("run with a restart policy, which begins it again before its error is read")
		}
		return 3, true
	}
	began := time.Now()
	err := e.Start(context.Background(), svc)
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "code 3") ||
		strings.Count(err.Error(), "noise") > failedLines {
		t.Errorf("start = %v", err)
	}
	if d := time.Since(began); d > 20*time.Second {
		t.Errorf("it took %s", d)
	}
	if got := f.Containers(); len(got) != 1 {
		t.Errorf("the container should be kept for its logs: %+v", got)
	}
	// One that answers does get the policy.
	f.ExitOnRun, f.Answer = nil, true
	defer f.Shut()
	if err := e.Start(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
	if o, _ := f.LastRunOptionsFor(name); o.Restart != "unless-stopped" {
		t.Errorf("policy once it answers: %q", o.Restart)
	}
}

// An app that never answers is stopped too, not left to run on.
func TestAnAppThatNeverAnswersIsStopped(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	e := New(Config{StartTimeout: 300 * time.Millisecond}, f)
	svc := &Service{ResourceID: "/x/app", Name: "app", Image: "nginx:alpine", ExitIsFailure: true}
	if err := e.Start(context.Background(), svc); err == nil {
		t.Fatal("it started")
	}
	if got := f.Containers(); len(got) != 1 || got[0].Running {
		t.Errorf("%+v, want one, stopped", got)
	}
}
