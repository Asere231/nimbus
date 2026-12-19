package docker

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The Fake publishes ports as Docker does. Until 2026-12-18 it bound them only
// when Answer was set, and skipped one it could not bind without a word. With
// fixed port bases, eight test processes then met on the same ports in two
// ways, measured: a container whose port another process held answered
// nothing ("did not answer within 2s"), and a container that held no port had
// its readiness probe answered 200 by ANOTHER process's container -- 0 of 480
// runs alone, 8 of 160 beside tests that answer. Real Docker holds a
// published port for the container's whole life and refuses one that is
// taken, so neither can happen there.

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func TestAFakeContainerHoldsItsPortWhetherOrNotItAnswers(t *testing.T) {
	for _, answer := range []bool{false, true} {
		f := NewFake()
		f.Answer = answer
		addr := freeAddr(t)
		if _, err := f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{addr: "80"}}); err != nil {
			t.Fatal(err)
		}
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			t.Errorf("answer=%v: a running container's port %s was free for anybody", answer, addr)
		}
		c := http.Client{Timeout: time.Second}
		resp, err := c.Get("http://" + addr + "/")
		if answer && (err != nil || resp.StatusCode != 200) {
			t.Errorf("answer=true: %v %v", resp, err)
		}
		if !answer && err == nil {
			t.Errorf("answer=false: a container that does not answer answered %d", resp.StatusCode)
		}
		if resp != nil {
			resp.Body.Close()
		}
		_ = f.Remove(context.Background(), "c")
		if l, err := net.Listen("tcp", addr); err != nil {
			t.Errorf("answer=%v: the port outlived its container: %v", answer, err)
		} else {
			l.Close()
		}
		f.Shut()
	}
}

// A port somebody else holds is refused, as Docker refuses it, and the
// container is left CREATED: the shape runPublished removes before it tries
// another port.
func TestAFakeRunOnATakenPortFailsAsDockerDoes(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f := NewFake()
	defer f.Shut()
	_, err = f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{held.Addr().String(): "80"}})
	if err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Fatalf("run on a taken port: %v", err)
	}
	if c, ok := f.containers["c"]; !ok || c.Running || c.Status != "created" {
		t.Errorf("the container is %+v, want created", c)
	}
}

// A container whose process has ended holds nothing.
func TestAnExitedFakeContainerHoldsNoPort(t *testing.T) {
	f := NewFake()
	defer f.Shut()
	f.Answer = true
	f.ExitOnRun = func(RunOptions) (int, bool) { return 1, true }
	addr := freeAddr(t)
	if _, err := f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{addr: "80"}}); err != nil {
		t.Fatal(err)
	}
	if l, err := net.Listen("tcp", addr); err != nil {
		t.Errorf("an exited container still holds %s: %v", addr, err)
	} else {
		l.Close()
	}
}

// A port an EARLIER Fake in this process still holds is that test's
// leftover, and a later Fake takes it over; within one Fake it is refused,
// as Docker refuses it.
func TestALaterFakeTakesOverAPortAnEarlierOneLeft(t *testing.T) {
	addr := freeAddr(t)
	old := NewFake()
	defer old.Shut()
	if _, err := old.Run(context.Background(), RunOptions{Name: "left", Image: "i", Ports: map[string]string{addr: "80"}}); err != nil {
		t.Fatal(err)
	}
	f := NewFakeFor(t)
	if _, err := f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{addr: "80"}}); err != nil {
		t.Fatalf("a later Fake was refused a port an earlier one left: %v", err)
	}
	if _, err := f.Run(context.Background(), RunOptions{Name: "d", Image: "i", Ports: map[string]string{addr: "80"}}); err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Errorf("one Fake publishing a port twice: %v", err)
	}
}

// An address a test serves itself, as a container, is not bound again.
func TestAFakeLeavesAPortATestServesAlone(t *testing.T) {
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	f := NewFakeFor(t)
	f.Serve(srv.Addr().String())
	if _, err := f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{srv.Addr().String(): "6443"}}); err != nil {
		t.Errorf("a port the test serves itself was refused: %v", err)
	}
}

// A refused publish started nothing, so it is not one of Runs.
func TestARefusedPublishIsNotARun(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f := NewFakeFor(t)
	_, _ = f.Run(context.Background(), RunOptions{Name: "c", Image: "i", Ports: map[string]string{held.Addr().String(): "80"}})
	if len(f.Runs) != 0 {
		t.Errorf("a refused publish was recorded as %d runs", len(f.Runs))
	}
}
