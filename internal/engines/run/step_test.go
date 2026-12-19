package run

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func newStepEngine(t *testing.T) (*Engine, *docker.Fake) {
	t.Helper()
	f := docker.NewFakeFor(t)
	e := New(Config{NamePrefix: "n"}, f)
	return e, f
}

var aStep = Step{ResourceID: "/x/sites/a", Name: "a", Image: "img",
	Command: []string{"sh", "-c", "make it"}, Env: map[string]string{"K": "v"},
	Volumes: map[string]string{"vol": "/v"}, VolumesRO: map[string]string{"/host": "/in"}}

func TestAStepRunsOfflineToItsEndAndIsRemoved(t *testing.T) {
	e, f := newStepEngine(t)
	f.ExitOnRun = func(docker.RunOptions) (int, bool) { return 0, true }
	for range 2 { // the second finds nothing of the first
		if err := e.RunStep(context.Background(), aStep); err != nil {
			t.Fatal(err)
		}
	}
	o := f.Runs[0]
	if o.Network != "none" || o.Entrypoint != "sh" || len(o.Args) != 2 || o.Env["K"] != "v" ||
		o.Volumes["vol"] != "/v" || o.VolumesRO["/host"] != "/in" {
		t.Errorf("%+v", o)
	}
	if n := len(f.Containers()); n != 0 {
		t.Errorf("%d containers left", n)
	}
	if !f.Images["img"] {
		t.Error("its image was not pulled")
	}
}

func TestAFailedStepSaysWhatItPrinted(t *testing.T) {
	e, f := newStepEngine(t)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		f.LogOutput[o.Name] = []byte(strings.Repeat("noise\n", 100) + "ERROR: no such package\n")
		return 4, true
	}
	var failed *StepFailed
	err := e.RunStep(context.Background(), aStep)
	if !errors.As(err, &failed) || failed.Code != 4 || !strings.HasSuffix(failed.Output, "ERROR: no such package") ||
		strings.Count(failed.Output, "\n") != failedLines-1 {
		t.Errorf("%v", err)
	}
	if n := len(f.Containers()); n != 0 {
		t.Errorf("%d containers left", n)
	}
}

// A delete, a newer start and a shutdown all end a step that is running, and
// nothing of it is left.
func TestAStepIsCalledOff(t *testing.T) {
	for name, off := range map[string]func(e *Engine, cancel func()){
		"by its caller": func(_ *Engine, cancel func()) { cancel() },
		"by a delete":   func(e *Engine, _ func()) { _ = e.Delete(context.Background(), aStep.ResourceID) },
		"by a shutdown": func(e *Engine, _ func()) { e.Shutdown(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newStepEngine(t)
			ended := make(chan error, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { ended <- e.RunStep(ctx, aStep) }()
			for len(f.Containers()) == 0 {
				time.Sleep(time.Millisecond)
			}
			off(e, cancel)
			select {
			case err := <-ended:
				var failed *StepFailed
				if err == nil || errors.As(err, &failed) {
					t.Errorf("it ended with %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("it went on")
			}
			if n := len(f.Containers()); n != 0 {
				t.Errorf("%d containers left", n)
			}
		})
	}
}

// One a killed Nimbus left is replaced, and a restart does not take it for
// the service.
func TestAStepLeftByAKilledNimbus(t *testing.T) {
	e, f := newStepEngine(t)
	go func() { _ = e.RunStep(context.Background(), aStep) }()
	for len(f.Containers()) == 0 {
		time.Sleep(time.Millisecond)
	}
	next := New(Config{NamePrefix: "n"}, f)
	if found := next.Reattach(context.Background(), nil); len(found) != 0 {
		t.Errorf("adopted %v", found)
	}
	f.ExitOnRun = func(docker.RunOptions) (int, bool) { return 0, true }
	if err := next.RunStep(context.Background(), aStep); err != nil {
		t.Error(err)
	}
}

func TestAServiceHasItsVolumesOnEveryReplica(t *testing.T) {
	e, f := newReplicaEngine(t)
	_ = e.Start(context.Background(), &Service{ResourceID: "/x/y", Name: "y", Image: "nginx:alpine", Replicas: 2,
		Volumes: map[string]string{"vol": "/home"}})
	if len(f.Runs) != 2 || f.Runs[0].Volumes["vol"] != "/home" || f.Runs[1].Volumes["vol"] != "/home" {
		t.Errorf("%+v", f.Runs)
	}
}
