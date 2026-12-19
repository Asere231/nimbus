package aws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// A --persist restart finishes what the last process had accepted.
//
// Measured 2026-12-12 with a kill -9 0.05 to 0.6 s after each request, on the
// rule of 2026-12-10 these tests replace: a launch cut short read stopped and
// a function Failed; a change of environment left a function Active with no
// container; a reboot left an instance running with none; and a cluster or a
// node group stayed CREATING.

func interruptedServer(t *testing.T) (*Server, *docker.Fake, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := newPersistingServer(t, store, bus)
	f := docker.NewFakeFor(t)
	f.Images["debian:12"] = true
	for _, image := range runtimeImages {
		f.Images[image] = true
	}
	s.UseDocker(f)
	return s, f, store
}

func describedState(t *testing.T, s *Server, id string) string {
	t.Helper()
	_, state := describeStateReason(t, s, id)
	return state
}

const pendingInstance = "i-0123456789abcdef0"

func putInstance(t *testing.T, s *Server, f *docker.Fake, state, container string) string {
	t.Helper()
	const id = pendingInstance
	s.store.Put(&core.Resource{ID: id, Cloud: "aws", Type: typeInstance, Name: "web", Body: []byte(
		`{"instanceId":"` + id + `","tagSet":[{"key":"nimbus:image","value":"debian:12"},{"key":"Name","value":"web"}],
		"instanceState":{"code":0,"name":"` + state + `"}}`)})
	name := docker.Name("nimbus-ec2", id, "web")
	if container != "" {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "debian:12", Labels: map[string]string{
			docker.LabelInstance: "web", docker.LabelResource: id, docker.LabelRole: "instance"}}); err != nil {
			t.Fatal(err)
		}
		// Docker calls a container in a restart loop running.
		f.SetState(name, container == "running" || container == "restarting", container)
	}
	return name
}

func TestARestartFinishesALaunch(t *testing.T) {
	for _, left := range []string{"", "running", "exited", "created", "restarting"} {
		s, f, _ := interruptedServer(t)
		name := putInstance(t, s, f, statePending, left)
		s.reattach(context.Background())
		s.waitForStarts()
		if reason, state := describeStateReason(t, s, pendingInstance); state != stateRunning || reason != nil {
			t.Errorf("container %q: reads %s %v, want running", left, state, reason)
		}
		c, err := f.Inspect(context.Background(), name)
		if err != nil || c.Status != "running" {
			t.Errorf("container %q: it is %+v %v", left, c, err)
		}
		// One that ran has a filesystem, which a start keeps.
		if runs := len(f.Runs); (left == "running" || left == "exited") && runs != 1 {
			t.Errorf("container %q: it was made again", left)
		}
	}
}

// EC2 says running throughout a reboot, so the state cannot say one was cut
// short.
func TestARestartFinishesAReboot(t *testing.T) {
	s, f, _ := interruptedServer(t)
	name := putInstance(t, s, f, stateRunning, "running")
	s.reattach(context.Background())
	s.waitForStarts()
	d := &killedDocker{Fake: f}
	s.UseDocker(d)
	s.vms.Reattach(context.Background(), s.store.OwnedBy("aws"))
	mustEC2(t, s, "Action=RebootInstances&InstanceId.1="+pendingInstance)
	waitUntil(t, "the reboot", func() bool { return d.stopped(name) })

	s2 := newPersistingServer(t, s.store, s.bus)
	s2.UseDocker(f)
	s2.reattach(context.Background())
	s2.waitForStarts()
	if c, err := f.Inspect(context.Background(), name); err != nil || !c.Running {
		t.Errorf("after the restart the container is %+v %v", c, err)
	}
	r, _ := s.store.Get(pendingInstance)
	if strings.Contains(string(r.Body), rebootingField) {
		t.Errorf("it still reads as rebooting: %s", r.Body)
	}
}

// killedDocker is a process killed partway: nothing after the first stop
// reaches Docker, and nothing it had begun returns.
type killedDocker struct{ *docker.Fake }

func (d *killedDocker) Start(ctx context.Context, name string) error {
	<-ctx.Done()
	return ctx.Err()
}

func (d *killedDocker) stopped(name string) bool {
	c, err := d.Inspect(context.Background(), name)
	return err == nil && !c.Running
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("gave up waiting for %s", what)
}

// A terminated instance stays describable for two minutes, counted from the
// restart when there was one. It stayed for good until 2026-12-12.
func TestATerminatedInstanceStillGoesAfterARestart(t *testing.T) {
	old := terminatedRetention
	terminatedRetention = 20 * time.Millisecond
	defer func() { terminatedRetention = old }()
	s, f, store := interruptedServer(t)
	putInstance(t, s, f, stateTerminated, "")
	s.reattach(context.Background())
	waitUntil(t, "the record to go", func() bool { return !store.Exists(pendingInstance) })
}

// --- Lambda ---------------------------------------------------------------

func lambdaFake(t *testing.T) (*Server, *docker.Fake, string) {
	s, f, _ := interruptedServer(t)
	f.Answer = true
	t.Cleanup(f.Shut)
	return s, f, s.lambdaARN("writer")
}

// cutShort is the server as a restart finds it after running do with every
// container start hanging: the same store and data directory, a new process.
func cutShort(t *testing.T, s *Server, f *docker.Fake, do func()) *Server {
	t.Helper()
	block := make(chan struct{})
	f.BlockRun = block
	ef := enteredFake{f, make(chan string, 1)}
	s.UseDocker(ef)
	do()
	<-ef.entered
	next := New(s.cfg, s.store, s.bus)
	f2 := docker.NewFakeFor(t)
	f2.Answer = true
	t.Cleanup(f2.Shut)
	for image := range f.Images {
		f2.Images[image] = true
	}
	for _, c := range f.Containers() {
		f.Shut() // its ports go with the old process's containers
		if _, err := f2.Run(context.Background(), docker.RunOptions{Name: c.Name, Image: c.Image, Labels: c.Labels}); err != nil {
			t.Fatal(err)
		}
	}
	next.UseDocker(f2)
	next.reattach(context.Background())
	next.waitForStarts()
	t.Cleanup(func() { close(block); s.waitForStarts() })
	return next
}

func lambdaCode(t *testing.T, s *Server, arn string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.lambda.CodeDir(arn), "app.py"))
	if err != nil {
		t.Errorf("the code is not there: %v", err)
	}
	return string(b)
}

func finishedFunction(t *testing.T, s *Server) (*lambdaFunction, *docker.Fake) {
	t.Helper()
	fn, aerr := s.loadFunction("writer")
	if aerr != nil {
		t.Fatal(aerr.Message)
	}
	if fn.State != "Active" || fn.LastUpdateStatus != "Successful" {
		t.Errorf("reads %s/%s %s", fn.State, fn.LastUpdateStatus, fn.StateReason)
	}
	f := s.lambda.Docker().(*docker.Fake)
	if cs := f.Containers(); len(cs) != 1 || !cs[0].Running {
		t.Errorf("runs %+v, want one container", cs)
	}
	if _, err := os.Stat(s.lambda.CodeDir(fn.FunctionArn) + ".staged.zip"); err == nil {
		t.Error("the staged package was left behind")
	}
	return fn, f
}

func createBody(t *testing.T) string {
	return `{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/l",
	"Handler":"app.handler","Code":{"ZipFile":"` + pyZip(t) + `"}}`
}

func TestARestartFinishesACreateOfAFunction(t *testing.T) {
	s, f, arn := lambdaFake(t)
	next := cutShort(t, s, f, func() { lambdaCall(t, s, "POST", "/2015-03-31/functions", createBody(t)) })
	finishedFunction(t, next)
	lambdaCode(t, next, arn)
}

func TestARestartFinishesAChangeOfEnvironment(t *testing.T) {
	s, f, _ := lambdaFake(t)
	createWriter(t, s)
	next := cutShort(t, s, f, func() {
		rec, doc := lambdaCall(t, s, "PUT", "/2015-03-31/functions/writer/configuration", `{"Environment":{"Variables":{"A":"2"}}}`)
		if rec.Code != 200 || doc["LastUpdateStatus"] != updateInProgress {
			t.Errorf("the update answered %d %v", rec.Code, doc["LastUpdateStatus"])
		}
	})
	_, f2 := finishedFunction(t, next)
	if got := f2.Runs[len(f2.Runs)-1].Env["A"]; got != "2" {
		t.Errorf("the container has A=%q", got)
	}
}

func TestARestartFinishesAChangeOfCode(t *testing.T) {
	s, f, arn := lambdaFake(t)
	createWriter(t, s)
	next := cutShort(t, s, f, func() {
		lambdaCall(t, s, "PUT", "/2015-03-31/functions/writer/code", `{"ZipFile":"`+pyZipSaying(t, "two")+`"}`)
	})
	finishedFunction(t, next)
	if got := lambdaCode(t, next, arn); !strings.Contains(got, "two") {
		t.Errorf("runs the old code: %s", got)
	}
}

// A kill as early as it can be: the new package is recorded and nothing of it
// is unpacked.
func TestARestartUnpacksAPackageThatWasOnlyRecorded(t *testing.T) {
	s, _, arn := lambdaFake(t)
	createWriter(t, s)
	zip, _ := base64.StdEncoding.DecodeString(pyZipSaying(t, "two"))
	if err := s.lambda.Stage(arn, zip); err != nil {
		t.Fatal(err)
	}
	_ = s.store.Update(arn, func(body map[string]any) error {
		body["State"], body["LastUpdateStatus"] = statePendingLambda, updateInProgress
		return nil
	})
	s.reattach(context.Background())
	s.waitForStarts()
	finishedFunction(t, s)
	if got := lambdaCode(t, s, arn); !strings.Contains(got, "two") {
		t.Errorf("runs the old code: %s", got)
	}
}

// The package is on disk before the record says it is coming: one that cannot
// be kept is a create that did not happen.
func TestAPackageIsKeptBeforeItIsRecorded(t *testing.T) {
	s, _, arn := lambdaFake(t)
	if err := os.WriteFile(filepath.Dir(s.lambda.CodeDir(arn)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, _ := lambdaCall(t, s, "POST", "/2015-03-31/functions", createBody(t))
	if rec.Code != 500 || s.store.Exists(arn) {
		t.Errorf("answered %d, recorded %v", rec.Code, s.store.Exists(arn))
	}
}

// A function that never answered is not Active because its container is up.
func TestARestartDoesNotCallAFunctionThatNeverAnsweredActive(t *testing.T) {
	s, f, _ := lambdaFake(t)
	f.Answer = false
	arn := s.lambdaARN("slow")
	s.store.Put(&core.Resource{ID: arn, Cloud: "aws", Type: typeLambdaFunction, Name: "slow", Body: []byte(
		`{"FunctionName":"slow","FunctionArn":"` + arn + `","State":"Pending","PackageType":"Image","nimbusImage":"nginx:alpine"}`)})
	f.Images["nginx:alpine"] = true
	port9191 := docker.FreeLoopbackPort()
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: docker.Name("nimbus-lambda", arn, "slow"), Image: "nginx:alpine",
		Ports:  map[string]string{fmt.Sprintf("127.0.0.1:%d", port9191): "8080"},
		Labels: map[string]string{docker.LabelFunction: "slow", docker.LabelResource: arn, docker.LabelRole: "function"}}); err != nil {
		t.Fatal(err)
	}
	s.reattach(context.Background())
	s.waitForStarts()
	if fn, _ := s.loadFunction("slow"); fn.State != "Failed" || fn.StateReason == "" {
		t.Errorf("reads %s %q, want Failed with a reason", fn.State, fn.StateReason)
	}
}

// --- EKS ------------------------------------------------------------------

// A cluster, its node group or both cut short, with the server up.
func TestARestartFinishesAClusterAndItsNodeGroup(t *testing.T) {
	for _, c := range []struct{ cluster, group string }{{"CREATING", "CREATING"}, {"ACTIVE", "CREATING"}, {"CREATING", "ACTIVE"}} {
		s, f, _ := interruptedServer(t)
		arn, ng := s.eksClusterARN("c"), s.eksNodegroupARN("c", "n")
		s.store.Put(&core.Resource{ID: arn, Cloud: "aws", Type: typeEKSCluster, Name: "c",
			Body: []byte(`{"name":"c","arn":"` + arn + `","status":"` + c.cluster + `"}`)})
		s.store.Put(&core.Resource{ID: ng, Cloud: "aws", Type: typeEKSNodegroup, Name: "n", ParentID: arn, Body: []byte(
			`{"nodegroupName":"n","clusterName":"c","nodegroupArn":"` + ng + `","status":"` + c.group + `","scalingConfig":{"desiredSize":2}}`)})
		agents := []int{}
		if c.group == "ACTIVE" {
			agents = []int{1}
		}
		k3stest.New(t, f).Run("nimbus-eks", arn, "c", agents...)
		s.reattach(context.Background())
		s.waitForStarts()
		for _, id := range []string{arn, ng} {
			var body struct{ Status string }
			r, _ := s.store.Get(id)
			_ = json.Unmarshal(r.Body, &body)
			if body.Status != "ACTIVE" {
				t.Errorf("%+v: %s reads %s", c, r.Name, body.Status)
			}
		}
		if got := len(f.Containers()); got != 2 {
			t.Errorf("%+v: %d nodes, want 2", c, got)
		}
	}
}

// --- what a restart leaves alone ------------------------------------------

func TestARestartStartsNothingThatWasFinished(t *testing.T) {
	s, f, store := interruptedServer(t)
	bodies := map[string]string{}
	put := func(cloud, typ, id, body string) {
		store.Put(&core.Resource{Cloud: cloud, ID: id, Type: typ, Name: id, Body: []byte(body)})
		bodies[id] = body
	}
	put("aws", typeInstance, "i-stopped", `{"instanceId":"i-stopped","instanceState":{"code":80,"name":"stopped"}}`)
	put("aws", typeInstance, "i-gone", `{"instanceId":"i-gone","instanceState":{"code":16,"name":"running"}}`)
	put("aws", typeLambdaFunction, "live", `{"FunctionName":"live","LastUpdateStatus":"Successful","State":"Active"}`)
	put("aws", typeLambdaFunction, "bad", `{"FunctionName":"bad","LastUpdateStatus":"Failed","State":"Failed"}`)
	put("aws", typeEKSCluster, "dead", `{"name":"dead","status":"FAILED"}`)
	put("gcp", typeInstance, "i-theirs", `{"instanceId":"i-theirs","instanceState":{"code":0,"name":"pending"}}`)
	s.reattach(context.Background())
	s.waitForStarts()
	for id, was := range bodies {
		if r, _ := store.Get(id); string(r.Body) != was {
			t.Errorf("%s was changed:\n was %s\n now %s", id, was, r.Body)
		}
	}
	if len(f.Runs) != 0 {
		t.Errorf("%d containers were started", len(f.Runs))
	}
}

// What this process creates while the adoption runs is its own business.
func TestAnAdoptionLeavesANewResourceAlone(t *testing.T) {
	s, f, _ := interruptedServer(t)
	w := s.savedWork()
	putInstance(t, s, f, statePending, "running")
	s.adopt(context.Background(), w)
	s.waitForStarts()
	if got := describedState(t, s, pendingInstance); got != statePending || s.vms.Get(pendingInstance) != nil {
		t.Errorf("it was adopted, and reads %s", got)
	}
}

// With Docker down a container that is up cannot be told from one that is not
// there. Until 2026-12-12 an instance that was up read stopped.
func TestARestartWithDockerDownWaitsForIt(t *testing.T) {
	old := dockerPoll
	dockerPoll = 5 * time.Millisecond
	defer func() { dockerPoll = old }()
	s, f, _ := interruptedServer(t)
	putInstance(t, s, f, statePending, "running")
	d := &lateDocker{Fake: f, up: make(chan struct{})}
	s.UseDocker(d)
	s.reattach(context.Background())
	if got := describedState(t, s, pendingInstance); got != statePending {
		t.Errorf("with Docker down it reads %s", got)
	}
	done := make(chan struct{})
	go func() { s.adoptWhenDockerAnswers(context.Background(), s.savedWork()); close(done) }()
	time.Sleep(30 * time.Millisecond)
	close(d.up)
	<-done
	s.waitForStarts()
	if got := describedState(t, s, pendingInstance); got != stateRunning {
		t.Errorf("once Docker answered it reads %s", got)
	}
}

type lateDocker struct {
	*docker.Fake
	up chan struct{}
}

func (d *lateDocker) Available(ctx context.Context) error {
	select {
	case <-d.up:
		return d.Fake.Available(ctx)
	default:
		return docker.ErrUnavailable
	}
}
