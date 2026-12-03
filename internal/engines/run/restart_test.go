package run

import (
	"context"
	"testing"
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
