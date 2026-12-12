package batch

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// The Fake ends a container with the code it is told. This asks Docker: that
// an exit code is read for what it is, that a replica's containers reach each
// other on localhost, and that one out of time is stopped.
func TestARealExecution(t *testing.T) {
	if os.Getenv("NIMBUS_DOCKER_TESTS") != "1" {
		t.Skip("set NIMBUS_DOCKER_TESTS=1 to run tests that need a real Docker daemon")
	}
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("the Docker daemon is not answering")
	}
	e := New(Config{NamePrefix: "nimbus-batchtest"}, docker.NewCLI())
	t.Cleanup(func() { e.Shutdown(context.Background()) })
	sh := func(name, script string) Container {
		return Container{Name: name, Image: "alpine:3", Command: []string{"sh", "-c"}, Args: []string{script}}
	}
	run := func(id string, timeout time.Duration, retries int, cs ...Container) (Result, []docker.Container) {
		t.Helper()
		res, err := e.Run(context.Background(), Execution{ID: id, Job: "real", Containers: cs,
			Completions: 1, Retries: retries, Timeout: timeout, Replicas: make([]Replica, 1)})
		if err != nil {
			t.Fatal(err)
		}
		left, _ := e.Containers(context.Background(), id)
		return res, left
	}

	if res, left := run("/batchtest/fails", time.Minute, 1, sh("main", "exit 3")); res.OK ||
		res.Reason != "container main exited with code 3" || len(left) != 2 {
		t.Errorf("exit 3, one retry: %+v, %d containers", res, len(left))
	}
	if res, _ := run("/batchtest/pair", time.Minute, 0,
		sh("main", "for i in 1 2 3 4 5 6 7 8 9 10; do nc -z 127.0.0.1 7000 && exit 0; sleep 1; done; exit 1"),
		sh("side", "nc -l -p 7000")); !res.OK {
		t.Errorf("main and a sidecar on localhost: %+v", res)
	}
	res, left := run("/batchtest/slow", 2*time.Second, 5, sh("main", "trap 'exit 0' TERM; sleep 60 & wait"))
	if res.OK || res.Reason != errTimeout.Error() || len(left) != 1 || left[0].Running {
		t.Errorf("out of time: %+v, %+v", res, left)
	}
}
