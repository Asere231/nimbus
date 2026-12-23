package run

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Any service: Cloud Run, a container app, a Cloud Function. Until
// 2026-12-23 only a web app's dead container was noticed.
func TestADeadContainerIsNotWaitedFor(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["i"] = true
	f.LogOnRun = func(string) string { return "cannot find module app\n" }
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 9, true })
	e := New(Config{StartTimeout: time.Minute, PortBase: docker.FreeLoopbackPort()}, f)
	began := time.Now()
	err := e.Start(context.Background(), &Service{ResourceID: "/x/s", Name: "s", Image: "i", ContainerPort: 8080})
	var ended *EndedError
	if !errors.As(err, &ended) || ended.Code != 9 || !strings.Contains(err.Error(), "cannot find module app") {
		t.Errorf("start = %v", err)
	}
	if d := time.Since(began); d > 20*time.Second {
		t.Errorf("it took %s", d)
	}
}

// One docker starts again by itself is still coming up.
func TestAContainerWithARestartPolicyIsWaitedFor(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["i"] = true
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 0, true })
	e := New(Config{StartTimeout: 1500 * time.Millisecond, PortBase: docker.FreeLoopbackPort()}, f)
	err := e.Start(context.Background(), &Service{ResourceID: "/x/f", Name: "f", Image: "i", ContainerPort: 80, RestartOnExit: true})
	var ended *EndedError
	if err == nil || errors.As(err, &ended) {
		t.Errorf("start = %v", err)
	}
}

// No answer from Docker must not read as a container that stayed up.
func TestAServiceWithNoPortNeedsDockerToAnswer(t *testing.T) {
	f := docker.NewFakeFor(t)
	e := New(Config{StartTimeout: time.Minute}, f)
	_, _ = f.Run(context.Background(), docker.RunOptions{Name: "w", Image: "i"})
	f.Unavailable = true
	if err := e.waitUp(context.Background(), &Service{}, "w"); err == nil {
		t.Error("a container nobody could look at was reported up")
	}
}
