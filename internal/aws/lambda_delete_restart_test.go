package aws

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A function's delete: the mark, then the containers, then the record.
//
// Measured 2026-12-12 with --persist, before: a kill -9 0.05 to 0.2 s after
// the request left the function Active with no container, and at some moments
// a published version's container still up.

const delFn = "arn:aws:lambda:us-east-1:000000000000:function:gone"

// seedLambda stores a function with one published version, each with its
// container and its code.
func seedLambda(t *testing.T, s *Server, f *docker.Fake) {
	t.Helper()
	s.store.Put(&core.Resource{Cloud: "aws", ID: delFn, Type: typeLambdaFunction, Name: "gone",
		Body: []byte(`{"FunctionName":"gone","FunctionArn":"` + delFn + `","Version":"$LATEST","State":"Active"}`)})
	s.store.Put(&core.Resource{Cloud: "aws", ID: delFn + ":1", Type: typeLambdaVersion, Name: "1", ParentID: delFn,
		Body: []byte(`{"FunctionName":"gone","FunctionArn":"` + delFn + `:1","Version":"1","State":"Active"}`)})
	for _, id := range []string{delFn, delFn + ":1"} {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: docker.Name("nimbus-lambda", id, "gone"), Image: "x",
			Labels: map[string]string{docker.LabelResource: id, docker.LabelRole: "function"}}); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(s.lambda.CodeDir(id), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func lambdaGone(t *testing.T, what string, s *Server, f *docker.Fake, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if s.store.Exists(id) {
			t.Errorf("%s: the record of %s is left", what, id)
		}
		if _, err := os.Stat(s.lambda.CodeDir(id)); err == nil {
			t.Errorf("%s: the code of %s is left", what, id)
		}
		for _, c := range f.Containers() {
			if c.Labels[docker.LabelResource] == id {
				t.Errorf("%s: container %s is left", what, c.Name)
			}
		}
	}
}

func TestAFunctionDeleteRemovesWhatRunsBeforeTheRecord(t *testing.T) {
	for path, gone := range map[string][]string{
		"/2015-03-31/functions/gone":             {delFn, delFn + ":1"},
		"/2015-03-31/functions/gone?Qualifier=1": {delFn + ":1"},
	} {
		s, f := newLambdaTestServer(t)
		seedLambda(t, s, f)
		f.OnRemove = func(c docker.Container) {
			if id := c.Labels[docker.LabelResource]; !s.store.Exists(id) || s.store.Wanted(id) {
				t.Errorf("%s: %s went with the record not saying so", path, c.Name)
			}
		}
		if rec, _ := lambdaCall(t, s, "DELETE", path, ""); rec.Code != 204 {
			t.Errorf("DELETE %s = %d", path, rec.Code)
		}
		lambdaGone(t, path, s, f, gone...)
		if len(gone) == 1 && (!s.store.Wanted(delFn) || len(f.Containers()) != 1) {
			t.Errorf("deleting a version touched the function: wanted %v, %v", s.store.Wanted(delFn), f.Containers())
		}
	}
}

func TestARestartFinishesAFunctionDelete(t *testing.T) {
	s, f := newLambdaTestServer(t)
	seedLambda(t, s, f)
	s.store.MarkDeleting(delFn)
	f.Unavailable = true
	s.reattach(context.Background())
	if !s.store.Exists(delFn) {
		t.Error("with Docker down the record did not wait")
	}
	f.Unavailable = false
	s.reattach(context.Background())
	lambdaGone(t, "restart", s, f, delFn, delFn+":1")
}

func TestAFunctionDeletedWhileStartingLeavesNothing(t *testing.T) {
	s, f := newLambdaTestServer(t)
	f.BlockRun = make(chan struct{})
	ef := enteredFake{f, make(chan string, 1)}
	s.UseDocker(ef)
	rec, _ := lambdaCall(t, s, "POST", "/2015-03-31/functions", `{"FunctionName":"gone","Runtime":"python3.12",
		"Handler":"app.handler","Role":"arn:aws:iam::000000000000:role/r","Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	<-ef.entered
	time.AfterFunc(50*time.Millisecond, func() { close(f.BlockRun) })
	lambdaCall(t, s, "DELETE", "/2015-03-31/functions/gone", "")
	lambdaGone(t, "deleted while starting", s, f, delFn)
}
