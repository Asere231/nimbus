package batch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

const execID = "/subscriptions/0/resourceGroups/rg/providers/Microsoft.App/jobs/j/executions/j-1"

func newEngine(f *docker.Fake) *Engine {
	f.Images["img"], f.Images["side"], f.Images["init"] = true, true, true
	return New(Config{NamePrefix: "t", Poll: time.Millisecond}, f)
}

func execution(replicas int) Execution {
	return Execution{
		ID: execID, Job: "j", Containers: []Container{{Name: "main", Image: "img"}},
		Completions: replicas, Timeout: time.Minute, Replicas: make([]Replica, replicas),
	}
}

// exits makes the Fake end each container at once with the next code listed
// for its image, and then 0.
func exits(f *docker.Fake, codes map[string][]int) {
	var mu sync.Mutex
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		left := codes[o.Image]
		if len(left) == 0 {
			return 0, true
		}
		codes[o.Image] = left[1:]
		return left[0], true
	}
}

func run(t *testing.T, e *Engine, x Execution) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := e.Run(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

func TestAnExecutionSucceeds(t *testing.T) {
	f := docker.NewFakeFor(t)
	exits(f, nil)
	x := execution(1)
	x.Containers[0].Command, x.Containers[0].Args = []string{"sh", "-c"}, []string{"echo hi"}
	x.Containers[0].Env = map[string]string{"A": "1"}
	if res := run(t, newEngine(f), x); !res.OK {
		t.Fatalf("got %+v", res)
	}
	if len(f.Runs) != 1 {
		t.Fatalf("ran %d containers", len(f.Runs))
	}
	o := f.Runs[0]
	if o.Entrypoint != "sh" || strings.Join(o.Args, "|") != "-c|echo hi" || o.Env["A"] != "1" {
		t.Errorf("ran entrypoint %q args %q env %v", o.Entrypoint, o.Args, o.Env)
	}
	if o.Labels[docker.LabelRole] != Role || o.Labels[docker.LabelResource] != execID || o.Labels[LabelContainer] != "main" {
		t.Errorf("labels %v", o.Labels)
	}
}

func TestAReplicaIsRetriedToItsLimit(t *testing.T) {
	for _, c := range []struct {
		codes []int
		ok    bool
		runs  int
	}{
		{[]int{3, 0}, true, 2},
		{[]int{3, 3, 0}, true, 3},
		{[]int{3, 3, 4, 0}, false, 3},
	} {
		f := docker.NewFakeFor(t)
		exits(f, map[string][]int{"img": c.codes})
		x := execution(1)
		x.Retries = 2
		res := run(t, newEngine(f), x)
		if res.OK != c.ok || len(f.Runs) != c.runs {
			t.Errorf("%v: got %+v after %d runs", c.codes, res, len(f.Runs))
		}
		if !c.ok && res.Reason != "container main exited with code 4" {
			t.Errorf("the reason is %q", res.Reason)
		}
	}
}

func TestEveryReplicaRunsAndEnoughMustSucceed(t *testing.T) {
	for _, c := range []struct {
		completions int
		ok          bool
	}{{2, true}, {3, false}} {
		f := docker.NewFakeFor(t)
		exits(f, map[string][]int{"img": {9}})
		x := execution(3)
		x.Completions = c.completions
		res := run(t, newEngine(f), x)
		if res.OK != c.ok || len(f.Runs) != 3 {
			t.Errorf("%d of 3 wanted, one failed: got %+v after %d runs", c.completions, res, len(f.Runs))
		}
		if !c.ok && !strings.Contains(res.Reason, "replica ") {
			t.Errorf("the reason does not say which replica: %q", res.Reason)
		}
	}
}

func TestTheTimeoutCoversTheRetries(t *testing.T) {
	f := docker.NewFakeFor(t) // containers never end
	e := newEngine(f)
	x := execution(1)
	x.Retries, x.Timeout = 5, 50*time.Millisecond
	if res := run(t, e, x); res.OK || res.Reason != errTimeout.Error() || len(f.Runs) != 1 {
		t.Errorf("got %+v after %d runs", res, len(f.Runs))
	}
	if c := f.Containers()[0]; c.Running {
		t.Error("the container was left running")
	}

	// The clock is the replica's, not the attempt's.
	f = docker.NewFakeFor(t)
	exits(f, map[string][]int{"img": {1, 1, 1}})
	x = execution(1)
	x.Retries, x.Replicas[0].Started = 5, time.Now().Add(-2*time.Minute)
	if res := run(t, newEngine(f), x); res.OK || len(f.Runs) != 1 {
		t.Errorf("past its time: got %+v after %d runs", res, len(f.Runs))
	}
}

func TestInitContainersRunFirstAndOneAfterAnother(t *testing.T) {
	f := docker.NewFakeFor(t)
	e := newEngine(f)
	x := execution(1)
	x.Init = []Container{{Name: "i0", Image: "init"}, {Name: "i1", Image: "init"}}
	done := make(chan Result, 1)
	go func() { res, _ := e.Run(context.Background(), x); done <- res }()
	for _, want := range []string{"i0", "i1", "main"} {
		var name string
		eventually(t, want+" running alone", func() bool {
			running := 0
			for _, c := range f.Containers() {
				if c.Running {
					running++
					name = c.Name
					if c.Labels[LabelContainer] != want {
						return false
					}
				}
			}
			return running == 1
		})
		f.Exit(name, 0)
	}
	if res := <-done; !res.OK {
		t.Errorf("got %+v", res)
	}

	f = docker.NewFakeFor(t)
	exits(f, map[string][]int{"init": {7}})
	x = execution(1)
	x.Init = []Container{{Name: "i0", Image: "init"}}
	if res := run(t, newEngine(f), x); res.OK || len(f.Runs) != 1 {
		t.Errorf("after a failed init container: %+v, %d runs", res, len(f.Runs))
	}
}

func TestContainersShareANamespace(t *testing.T) {
	f := docker.NewFakeFor(t)
	e := newEngine(f)
	x := execution(1)
	x.Containers = append(x.Containers, Container{Name: "side", Image: "side"})
	done := make(chan Result, 1)
	go func() { res, _ := e.Run(context.Background(), x); done <- res }()
	eventually(t, "two containers", func() bool { return len(f.Containers()) == 2 })
	byName := map[string]string{}
	for _, c := range f.Containers() {
		byName[c.Labels[LabelContainer]] = c.Name
	}
	main, _ := f.RunOptionsFor(byName["main"])
	if main.Network != docker.NamespaceOf(byName["side"]) {
		t.Errorf("main runs on network %q", main.Network)
	}
	f.Exit(byName["main"], 0)
	select {
	case <-done:
		t.Error("the replica ended with a container still running")
	case <-time.After(30 * time.Millisecond):
	}
	f.Exit(byName["side"], 0)
	if res := <-done; !res.OK {
		t.Errorf("got %+v", res)
	}

	// One that has ended is nothing to join.
	f = docker.NewFakeFor(t)
	exits(f, nil)
	run(t, newEngine(f), x)
	if o := f.Runs[1]; o.Network != "" {
		t.Errorf("main was to join an ended container: %q", o.Network)
	}

	// A failure ends the group.
	f = docker.NewFakeFor(t)
	f.ExitOnRun = func(o docker.RunOptions) (int, bool) { return 1, o.Image == "img" }
	if res := run(t, newEngine(f), x); res.OK {
		t.Errorf("got %+v", res)
	}
	for _, c := range f.Containers() {
		if c.Running {
			t.Errorf("%s was left running", c.Name)
		}
	}
}

func TestAContainerThatCannotStartIsAFailedAttempt(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.FailRunCreated = errors.New("exec: \"nope\": executable file not found")
	res := run(t, newEngine(f), execution(1))
	if res.OK || !strings.Contains(res.Reason, "nope") {
		t.Errorf("got %+v", res)
	}
	if n := len(f.Containers()); n != 0 {
		t.Errorf("%d containers were left", n)
	}
}

func TestProgressIsSavedBeforeItIsActedOn(t *testing.T) {
	f := docker.NewFakeFor(t)
	exits(f, map[string][]int{"img": {1, 0}})
	x := execution(1)
	x.Retries = 1
	var saved []Replica
	x.Save = func(r []Replica) {
		if runs := len(f.Containers()); runs != len(saved) && !r[0].Done {
			t.Errorf("%+v saved with %d containers made", r[0], runs)
		}
		saved = append(saved, r[0])
	}
	run(t, newEngine(f), x)
	if len(saved) != 3 || saved[0].Started.IsZero() || saved[1].Attempt != 1 || !saved[2].OK || !saved[2].Done {
		t.Errorf("saved %+v", saved)
	}
}

// interrupted leaves an execution as a killed Nimbus does: the progress it
// saved, and whatever containers there are.
func interrupted(t *testing.T, f *docker.Fake, x Execution) []Replica {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var saved []Replica
	x.Save = func(r []Replica) { mu.Lock(); saved = r; mu.Unlock() }
	done := make(chan struct{})
	go func() { defer close(done); _, _ = newEngine(f).Run(ctx, x) }()
	eventually(t, "a container", func() bool { return len(f.Containers()) == len(x.Replicas) })
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	return saved
}

func TestARestartPicksUpWhatItFinds(t *testing.T) {
	t.Run("still running", func(t *testing.T) {
		f := docker.NewFakeFor(t)
		x := execution(1)
		x.Replicas = interrupted(t, f, x)
		started := x.Replicas[0].Started
		x.Save = func(r []Replica) {
			if !r[0].Started.Equal(started) {
				t.Error("the clock started again")
			}
		}
		time.AfterFunc(20*time.Millisecond, func() { f.Exit(f.Containers()[0].Name, 0) })
		if res := run(t, newEngine(f), x); !res.OK || len(f.Runs) != 1 {
			t.Errorf("got %+v after %d runs", res, len(f.Runs))
		}
	})
	t.Run("ended meanwhile, and past its time", func(t *testing.T) {
		for _, code := range []int{0, 5} {
			f := docker.NewFakeFor(t)
			x := execution(1)
			x.Replicas = interrupted(t, f, x)
			f.Exit(f.Containers()[0].Name, code)
			x.Replicas[0].Started = time.Now().Add(-time.Hour)
			if res := run(t, newEngine(f), x); res.OK != (code == 0) || len(f.Runs) != 1 {
				t.Errorf("exit %d: got %+v after %d runs", code, res, len(f.Runs))
			}
		}
	})
	t.Run("not there", func(t *testing.T) {
		f := docker.NewFakeFor(t)
		exits(f, nil)
		x := execution(1)
		x.Replicas[0] = Replica{Attempt: 1, Started: time.Now()}
		if res := run(t, newEngine(f), x); !res.OK || len(f.Runs) != 1 || f.Runs[0].Labels[LabelAttempt] != "1" {
			t.Errorf("got %+v, %+v", res, f.Runs)
		}
	})
	t.Run("a replica that is done", func(t *testing.T) {
		f := docker.NewFakeFor(t)
		exits(f, nil)
		x := execution(2)
		x.Replicas[0] = Replica{Done: true, OK: true, Started: time.Now()}
		if res := run(t, newEngine(f), x); !res.OK || len(f.Runs) != 1 {
			t.Errorf("got %+v after %d runs", res, len(f.Runs))
		}
	})
	t.Run("made and never started", func(t *testing.T) {
		f := docker.NewFakeFor(t)
		x := execution(1)
		x.Replicas = interrupted(t, f, x)
		f.SetState(f.Containers()[0].Name, false, "created")
		exits(f, nil)
		if res := run(t, newEngine(f), x); !res.OK || len(f.Runs) != 2 {
			t.Errorf("got %+v after %d runs", res, len(f.Runs))
		}
	})
}

func TestStopAndDelete(t *testing.T) {
	f := docker.NewFakeFor(t)
	e := newEngine(f)
	wanted := true
	e.cfg.Wanted = func(string) bool { return wanted }
	start := func() chan error {
		done := make(chan error, 1)
		go func() { _, err := e.Run(context.Background(), execution(1)); done <- err }()
		return done
	}
	done := start()
	eventually(t, "a container", func() bool { return len(f.Containers()) == 1 })
	if err := e.Stop(context.Background(), execID); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrStopped) {
		t.Errorf("Run said %v", err)
	}
	if cs := f.Containers(); len(cs) != 1 || cs[0].Running {
		t.Errorf("after a stop: %+v", cs)
	}

	wanted = false
	if err := <-start(); !errors.Is(err, ErrStopped) || len(f.Runs) != 1 {
		t.Errorf("one that is not wanted: %v, %d runs", err, len(f.Runs))
	}

	_, _ = f.Run(context.Background(), docker.RunOptions{Name: "other", Labels: map[string]string{
		docker.LabelRole: Role, docker.LabelResource: strings.Replace(execID, "/jobs/j/", "/jobs/jj/", 1)}})
	prefix, _, _ := strings.Cut(execID, "executions/")
	if err := e.DeleteUnder(context.Background(), strings.ToUpper(prefix), nil); err != nil {
		t.Fatal(err)
	}
	if cs := f.Containers(); len(cs) != 1 || cs[0].Name != "other" {
		t.Errorf("after a delete: %+v", cs)
	}
}

func TestShutdownLeavesNothing(t *testing.T) {
	f := docker.NewFakeFor(t)
	e := newEngine(f)
	done := make(chan error, 1)
	go func() { _, err := e.Run(context.Background(), execution(2)); done <- err }()
	eventually(t, "two containers", func() bool { return len(f.Containers()) == 2 })
	e.Shutdown(context.Background())
	if err := <-done; !errors.Is(err, ErrStopped) {
		t.Errorf("Run said %v", err)
	}
	if cs := f.Containers(); len(cs) != 0 {
		t.Errorf("left %+v", cs)
	}
	if _, err := e.Run(context.Background(), execution(1)); !errors.Is(err, ErrStopped) || len(f.Containers()) != 0 {
		t.Errorf("a run after a shutdown: %v", err)
	}
}

func TestEndedIsGivenTheContainersOfEachAttempt(t *testing.T) {
	f := docker.NewFakeFor(t)
	exits(f, map[string][]int{"img": {1, 0}})
	x := execution(1)
	x.Retries = 1
	var got []string
	x.Ended = func(cs []docker.Container) {
		for _, c := range cs {
			got = append(got, c.Labels[LabelAttempt])
		}
	}
	run(t, newEngine(f), x)
	if strings.Join(got, ",") != "0,1" {
		t.Errorf("ended: %v", got)
	}
}
