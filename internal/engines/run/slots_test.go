package run

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func TestARequestGoesWhereThereIsRoom(t *testing.T) {
	e, _ := newScaleEngine(t)
	if slot, n := e.Acquire(scaleID, 1, ""); slot != nil || n != 0 {
		t.Fatalf("nothing runs: %v of %d", slot, n)
	}
	mustScale(t, e, 2)
	a, n := e.Acquire(scaleID, 1, "")
	b, _ := e.Acquire(scaleID, 1, "")
	if n != 2 || a == nil || b == nil || a.Container == b.Container || a.Port == b.Port {
		t.Fatalf("two requests at one each: %+v and %+v of %d", a, b, n)
	}
	if c, n := e.Acquire(scaleID, 1, ""); c != nil || n != 2 {
		t.Errorf("a third has %+v of %d", c, n)
	}
	if _, open := e.Replicas(scaleID); open != 2 {
		t.Errorf("open: %d", open)
	}
	b.Done()
	for i := 0; i < 3; i++ {
		c, _ := e.Acquire(scaleID, 2, a.Container)
		if c == nil || c.Container != a.Container {
			t.Errorf("the one it asked for has room, and it got %+v", c)
		}
		c.Done()
	}
	if c, _ := e.Acquire(scaleID, 1, a.Container); c == nil || c.Container != b.Container {
		t.Errorf("the one it asked for is full, and it got %+v", c)
	} else {
		c.Done()
	}
	a.Done()
	e.SetReady(a.Container, false)
	for i := 0; i < 3; i++ {
		c, _ := e.Acquire(scaleID, 5, a.Container)
		if c == nil || c.Container != b.Container {
			t.Errorf("one that is not ready was used: %+v", c)
		}
	}
	e.SetReady(a.Container, true)
	if c, _ := e.Acquire(scaleID, 5, a.Container); c == nil || c.Container != a.Container {
		t.Errorf("ready again, and not used: %+v", c)
	}
}

func TestAReplicaIsDiscardedWithItsSidecars(t *testing.T) {
	e, f := newScaleEngine(t)
	ctx := context.Background()
	mustScale(t, e, 3)
	svc := e.Get(scaleID)
	first, second, third := svc.Container, svc.Extra[0].Container, svc.Extra[1].Container
	e.Discard(ctx, "no such service", first)
	e.Discard(ctx, scaleID, "somebody else's")
	e.Discard(ctx, scaleID, first)
	now := e.Get(scaleID)
	if now.Count() != 2 || now.Container != second || now.Port != svc.Extra[0].Port || now.Extra[0].Container != third {
		t.Fatalf("left %+v", now)
	}
	if got := f.Containers(); len(got) != 4 || strings.Contains(strings.Join(names(got), " "), first+" ") {
		t.Errorf("containers: %v", names(got))
	}
	f.SetState(third, false, "exited")
	if dead := e.DiscardDead(ctx, scaleID); dead != 1 || e.Get(scaleID).Count() != 1 {
		t.Errorf("%d dead, %d left", dead, e.Get(scaleID).Count())
	}
	_ = f.Remove(ctx, second)
	if dead := e.DiscardDead(ctx, scaleID); dead != 1 || e.Get(scaleID) != nil {
		t.Errorf("%d gone, left %+v", dead, e.Get(scaleID))
	}
	if got := names(f.Containers()); len(got) != 0 {
		t.Errorf("containers left: %v", got)
	}
	mustScale(t, e, 1)
}

// One discarded while another is being started stays discarded.
func TestScalingOutDoesNotBringBackWhatWasDiscarded(t *testing.T) {
	e, f := newScaleEngine(t)
	mustScale(t, e, 1)
	first := e.Get(scaleID).Container
	f.BlockRun = make(chan struct{})
	done := make(chan error)
	asked := make(chan bool)
	go func() {
		done <- e.Scale(context.Background(), scaleID, func(running *Service) (*Service, int) {
			close(asked)
			return to(2)(running)
		})
	}()
	<-asked
	e.Discard(context.Background(), scaleID, first)
	close(f.BlockRun)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, rep := range e.Get(scaleID).all() {
		if rep.Container == first {
			t.Error("the discarded replica is registered again")
		}
	}
}

func TestLimitsAndVolumesReachDocker(t *testing.T) {
	e, f := newScaleEngine(t)
	f.Images["nginx"], f.Images["redis"] = true, true
	if err := e.Start(context.Background(), &Service{ResourceID: "a", Name: "a", Image: "nginx", WorkDir: "/w", CPUs: 0.5, Memory: 1 << 29,
		EmptyDirs: []string{"/tmp/x"}, Sidecars: []Sidecar{{Name: "s", Image: "redis", WorkDir: "/v", CPUs: 2, Memory: 1 << 30, EmptyDirs: []string{"/own"}, SharesVolumes: true}, {Name: "t", Image: "redis"}}}); err != nil {
		t.Fatal(err)
	}
	got := map[string]docker.RunOptions{}
	for _, o := range f.AllRuns() {
		got[o.Image+o.WorkDir] = o
	}
	main, side := got["nginx/w"], got["redis/v"]
	if main.CPUs != 0.5 || main.Memory != 1<<29 || !reflect.DeepEqual(main.Anonymous, []string{"/tmp/x"}) || main.VolumesFrom != nil {
		t.Errorf("the main container: %+v", main)
	}
	if side.CPUs != 2 || side.Memory != 1<<30 || !reflect.DeepEqual(side.Anonymous, []string{"/own"}) || !reflect.DeepEqual(side.VolumesFrom, []string{main.Name}) {
		t.Errorf("the sidecar: %+v", side)
	}
	if other := got["redis"]; other.VolumesFrom != nil {
		t.Errorf("a sidecar that shares nothing: %+v", other)
	}
}
