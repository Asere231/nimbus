package gcp

import (
	"context"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Reset emptied the store and stopped nothing: measured 2026-12-24, a Cloud
// Run container stayed up with no resource behind it until Nimbus stopped.
func TestAResetStopsWhatGCPRuns(t *testing.T) {
	f := docker.NewFakeFor(t)
	s := shutdownServer(t, true, f)
	for _, d := range gcpDeletables(s) {
		d.seed(t, s, f)
	}
	job := s.serviceName("us-central1", "x")
	job = job[:len(job)-len("services/x")] + "jobs/j"
	run := job + "/executions/j-1"
	s.store.Put(&core.Resource{Cloud: "gcp", ID: job, Type: TypeRunJob, Name: "j", Body: []byte(`{}`)})
	s.store.Put(&core.Resource{Cloud: "gcp", ID: run, Type: TypeRunExecution, Name: "j-1", ParentID: job, Body: []byte(`{}`)})
	cluster := s.clusterLink("us-central1-a", "c")
	s.store.Put(&core.Resource{Cloud: "gcp", ID: cluster, Type: TypeGKECluster, Name: "c", Location: "us-central1-a", Body: []byte(`{"name":"c","location":"us-central1-a","status":"RUNNING"}`)})
	for name, role := range map[string]string{"x-server": "server", "x-agent-1": "agent"} {
		if _, err := f.Run(context.Background(), clusterContainer(cluster, name, role)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: "j-1", Image: "x",
		Labels: map[string]string{docker.LabelResource: run, docker.LabelRole: "job"}}); err != nil {
		t.Fatal(err)
	}
	s.store.Reset()
	for _, d := range gcpDeletables(s) {
		d.gone(t, s, f)
	}
	if s.store.Exists(cluster) || s.store.Exists(job) {
		t.Error("the cluster's or the job's record is left")
	}
}
