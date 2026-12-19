package aws

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Deleting a function whose container failed to start removes that
// container too.
//
// Measured 2026-12-05 with aws-cli 1.40.33 against a scratch server: a
// function whose image (python:3.11-slim) exits at once read `Failed`,
// "the function container did not answer within 2m0s", and after `aws
// lambda delete-function` its container was still in `docker ps -a` as
// `exited`. The delete stopped only what the engine had REGISTERED, and a
// start registers a function only once it answers.
//
// The failed container is deliberately kept until the delete, because the
// failure message tells you to read `docker logs` on it. Against the Fake
// every start fails the same way -- the readiness probe wants a real port
// -- which is exactly the state these tests need.

func failedStartServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{
		PublicURL: "http://localhost:4702", DataDir: t.TempDir(),
		ClusterTimeout: 50 * time.Millisecond,
	}, store, bus)
	f := docker.NewFakeFor(t)
	for _, image := range runtimeImages {
		f.Images[image] = true
	}
	s.UseDocker(f)
	return s, f
}

// containersOf lists the Fake's containers labelled with resource ids that
// start with prefix (a function's ARN covers its versions' too).
func containersOf(f *docker.Fake, prefix string) []string {
	var out []string
	for _, c := range f.Containers() {
		if strings.HasPrefix(c.Labels[docker.LabelResource], prefix) {
			out = append(out, c.Name)
		}
	}
	return out
}

func createFunctionNamed(t *testing.T, s *Server, name, extra string) {
	t.Helper()
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions", `{
		"FunctionName": "`+name+`", "Runtime": "python3.12",
		"Role": "arn:aws:iam::000000000000:role/lambda", "Handler": "app.handler",
		`+extra+`"Code": {"ZipFile": "`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create %s: status %d: %s", name, rec.Code, rec.Body)
	}
	waitSettled(t, s, name)
}

func TestDeletingAFunctionWhoseStartFailedRemovesItsContainer(t *testing.T) {
	s, f := failedStartServer(t)
	createFunctionNamed(t, s, "writer", "")
	createFunctionNamed(t, s, "other", "")

	fn, aerr := s.loadFunction("writer")
	if aerr != nil {
		t.Fatal(aerr.Message)
	}
	if fn.State != "Failed" {
		t.Fatalf("state = %q, want Failed: the test needs a start that failed", fn.State)
	}
	if s.lambda.Get(fn.FunctionArn) != nil {
		t.Fatal("a failed start registered the function; the test needs it unregistered")
	}
	// Kept until the delete, for `docker logs`.
	if got := containersOf(f, fn.FunctionArn); len(got) != 1 {
		t.Fatalf("before the delete: %v, want the failed start's container", got)
	}

	rec, _ := lambdaCall(t, s, http.MethodDelete, "/2015-03-31/functions/writer", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: status %d: %s", rec.Code, rec.Body)
	}
	if got := containersOf(f, fn.FunctionArn); len(got) != 0 {
		t.Errorf("the failed start's container survived the delete: %v", got)
	}
	// Only its own: another function's container is not touched.
	if got := containersOf(f, s.lambdaARN("other")); len(got) != 1 {
		t.Errorf("deleting writer touched other's container: %v", got)
	}
}

// A published version starts on its first invoke, and that start can fail
// the same way. Deleting the version, or the whole function, removes it.
func TestDeletingAVersionWhoseStartFailedRemovesItsContainer(t *testing.T) {
	for _, whole := range []bool{false, true} {
		name := map[bool]string{false: "the version", true: "the function"}[whole]
		t.Run(name, func(t *testing.T) {
			s, f := failedStartServer(t)
			createFunctionNamed(t, s, "writer", `"Publish": true, `)
			versionARN := s.lambdaARN("writer") + ":1"

			rec, _ := lambdaCall(t, s, http.MethodPost,
				"/2015-03-31/functions/writer/invocations?Qualifier=1", `{}`)
			if rec.Code < 400 {
				t.Fatalf("invoking version 1 answered %d; the test needs its start to fail", rec.Code)
			}
			if got := containersOf(f, versionARN); len(got) != 1 {
				t.Fatalf("before the delete: %v, want the version's failed container", got)
			}

			path := "/2015-03-31/functions/writer?Qualifier=1"
			if whole {
				path = "/2015-03-31/functions/writer"
			}
			if rec, _ := lambdaCall(t, s, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
				t.Fatalf("delete: status %d: %s", rec.Code, rec.Body)
			}
			if got := containersOf(f, versionARN); len(got) != 0 {
				t.Errorf("the version's failed container survived the delete: %v", got)
			}
		})
	}
}
