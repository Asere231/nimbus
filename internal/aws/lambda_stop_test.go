package aws

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/foreigntest"
	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// A Lambda whose start failed keeps its container until the function is
// deleted, on purpose: the failure message says to read `docker logs` on
// it. These tests are about what a STOP of Nimbus does with that container
// when nobody deleted the function.
//
// A plain stop is the end of the session, and nothing will ever adopt the
// container again, so it goes, as a clean function's already does. A
// --persist stop keeps every container on purpose so the next start adopts
// it, and a failed one is no exception: the restart adopts it, and a delete
// afterwards removes it. Against the Fake every start fails the same way --
// the readiness probe wants a real port -- which is exactly the state these
// tests need.

func stopTestServer(t *testing.T, store *core.Store, persist bool) *Server {
	t.Helper()
	return New(Config{
		PublicURL: "http://localhost:4702", DataDir: t.TempDir(),
		ClusterTimeout: 50 * time.Millisecond,
		KeepClusters:   persist, // what --persist sets
	}, store, core.NewBus(100))
}

func newStopFake() *docker.Fake {
	f := docker.NewFake()
	for _, image := range runtimeImages {
		f.Images[image] = true
	}
	return f
}

// A clean function stands in as registered: the Fake cannot answer the
// readiness probe, so a create can never register one.
func standInCleanFunction(t *testing.T, s *Server, f *docker.Fake, name string) string {
	t.Helper()
	arn := s.lambdaARN(name)
	container := "nimbus-lambda-" + name + "-clean"
	if _, err := f.Run(context.Background(), docker.RunOptions{
		Name: container, Image: "public.ecr.aws/lambda/python:3.12",
		Labels: map[string]string{
			docker.LabelFunction: name, docker.LabelResource: arn, docker.LabelRole: "function",
		},
	}); err != nil {
		t.Fatal(err)
	}
	s.store.Put(&core.Resource{ID: arn, Cloud: "aws", Type: "AWS::Lambda::Function", Name: name})
	s.lambda.Put(&funcs.Function{ResourceID: arn, Name: name, Container: container, Port: 9123})
	return arn
}

func TestAPlainStopRemovesAFailedFunctionsContainer(t *testing.T) {
	store, _ := core.NewStore(core.NewBus(100), "")
	s := stopTestServer(t, store, false)
	f := newStopFake()
	s.UseDocker(f)

	createFunctionNamed(t, s, "writer", "")
	createFunctionNamed(t, s, "versioned", `"Publish": true, `)
	if rec, _ := lambdaCall(t, s, http.MethodPost,
		"/2015-03-31/functions/versioned/invocations?Qualifier=1", `{}`); rec.Code < 400 {
		t.Fatalf("invoking version 1 answered %d; the test needs its start to fail", rec.Code)
	}
	clean := standInCleanFunction(t, s, f, "clean")
	// Another cloud's function, in the same store and the same daemon:
	// a Cloud Function's container carries the same `function` role.
	gcp := foreigntest.Add(t, store, f, "gcp",
		"http://localhost:4703/v2/projects/p/locations/us-central1/functions/hello", "function", `{}`)

	writer, versionARN := s.lambdaARN("writer"), s.lambdaARN("versioned")+":1"
	for _, id := range []string{writer, versionARN} {
		if got := containersOf(f, id); len(got) != 1 {
			t.Fatalf("before the stop %s has %v; the test needs its failed start's container", id, got)
		}
	}

	s.Shutdown(context.Background())

	for _, id := range []string{writer, versionARN, clean} {
		if got := containersOf(f, id); len(got) != 0 {
			t.Errorf("after a plain stop %s still has %v", id, got)
		}
	}
	if got := containersOf(f, gcp.ID); len(got) != 1 {
		t.Errorf("a plain stop of AWS touched a Cloud Function's container: %v", got)
	}
}

func TestAPersistStopKeepsAFailedFunctionsContainerAndTheRestartAdoptsIt(t *testing.T) {
	store, _ := core.NewStore(core.NewBus(100), "")
	s := stopTestServer(t, store, true)
	f := newStopFake()
	s.UseDocker(f)

	createFunctionNamed(t, s, "writer", "")
	clean := standInCleanFunction(t, s, f, "clean")
	writer := s.lambdaARN("writer")

	s.Shutdown(context.Background())
	for _, id := range []string{writer, clean} {
		if got := containersOf(f, id); len(got) != 1 {
			t.Fatalf("after a --persist stop %s has %v, want its container kept", id, got)
		}
	}

	// The next Nimbus, same store, same daemon.
	s2 := stopTestServer(t, store, true)
	s2.UseDocker(f)
	s2.reattach(context.Background())
	if s2.lambda.Get(writer) == nil {
		t.Fatal("the restart did not adopt the failed function's container")
	}
	if rec, _ := lambdaCall(t, s2, http.MethodDelete, "/2015-03-31/functions/writer", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete after the restart: %d %s", rec.Code, rec.Body)
	}
	if got := containersOf(f, writer); len(got) != 0 {
		t.Errorf("the adopted failed container survived its delete: %v", got)
	}
}
