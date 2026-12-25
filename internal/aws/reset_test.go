package aws

import (
	"context"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Reset emptied the store and stopped nothing: measured 2026-12-24 with a
// Cloud Run container, which stayed up with no resource behind it until Nimbus
// stopped.
func TestAResetStopsWhatAWSRuns(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.ExecAny = true
	seedLambda(t, s, f)
	// Protected from a delete, which a reset is not one of.
	if aerr := s.saveEKSCluster(&eksCluster{Name: "c", Arn: s.eksClusterARN("c"), Status: "ACTIVE", DeletionProtection: true}); aerr != nil {
		t.Fatal(aerr.Message)
	}
	seedNodegroup(t, s, "ng", "ACTIVE")
	run := func(id, name, role string) {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "x", Labels: map[string]string{
			docker.LabelResource: id, docker.LabelCluster: "c", docker.LabelInstance: "web", docker.LabelRole: role}}); err != nil {
			t.Fatal(err)
		}
	}
	run(s.eksClusterARN("c"), "x-server", "server")
	run(s.eksClusterARN("c"), "x-agent-1", "agent")
	putInstance(t, s, f, "stopped", "exited")
	s.store.Reset()
	lambdaGone(t, "reset", s, f, delFn, delFn+":1")
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
	left := s.store.List(func(r *core.Resource) bool { return r.Type != "AWS::Account" })
	if len(left) != 0 {
		t.Errorf("records left: %s", left[0].ID)
	}
}

// lateRemove is a Docker that, like the real one, does nothing for a caller
// whose time is up.
type lateRemove struct{ *docker.Fake }

func (d lateRemove) Remove(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.Fake.Remove(ctx, name)
}

// A launch holds the lock while it pulls its image, for longer than a removal
// may take. The time for the removal starts when it is its turn.
func TestAResetOutwaitsASlowLaunch(t *testing.T) {
	old := instanceStopTimeout
	instanceStopTimeout = 30 * time.Millisecond
	defer func() { instanceStopTimeout = old }()
	s, f := newLambdaTestServer(t)
	s.UseDocker(lateRemove{f})
	putInstance(t, s, f, "pending", "running")
	s.vmMu.Lock()
	time.AfterFunc(120*time.Millisecond, s.vmMu.Unlock)
	s.store.Reset()
	if left := f.Containers(); len(left) != 0 {
		t.Errorf("containers left: %v", left)
	}
}
