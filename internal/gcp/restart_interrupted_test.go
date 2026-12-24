package gcp

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A --persist restart finishes what the last process had accepted.
//
// Measured 2026-12-12 with a kill -9 0.05 to 0.6 s after each request, on the
// rule of 2026-12-10 these tests replace: a create cut short read TERMINATED,
// CONDITION_FAILED or FAILED; an update of a function cut short read ACTIVE
// with the old container, or with none; and a cluster stayed PROVISIONING.

func interruptedServer(t *testing.T) (*Server, *docker.Fake, *core.Store) {
	t.Helper()
	return serverStartingWithin(t, 50*time.Millisecond)
}

// answersWithin is long enough for a container that answers. The readiness
// probe waits 250 ms between tries, so with 50 ms a first try that came too
// early was the only one: measured 2026-12-12, a service that answers read
// CONDITION_FAILED once in three runs under -race.
const answersWithin = 2 * time.Second

func serverStartingWithin(t *testing.T, timeout time.Duration) (*Server, *docker.Fake, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, ClusterTimeout: timeout, KeepClusters: true, ServicePortBase: servicePorts()}, store, bus)
	f := docker.NewFakeFor(t)
	s.UseDocker(f)
	return s, f, store
}

// servicePorts is a range of this run's own. The Fake's containers answer on
// real ports, and another test binary's, on the port this one thinks is its
// own, answers the readiness probe of a container that should not.
func servicePorts() int { return 20000 + os.Getpid()%600*40 }

func storedField(t *testing.T, store *core.Store, id, field string) string {
	t.Helper()
	res, err := store.Get(id)
	if err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatalf("decoding %s: %v", id, err)
	}
	return str(body[field])
}

func storedBody(t *testing.T, store *core.Store, id string) map[string]any {
	t.Helper()
	res, err := store.Get(id)
	if err != nil {
		t.Fatalf("reading %s: %v", id, err)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		t.Fatalf("decoding %s: %v", id, err)
	}
	return body
}

// putInstance stores an instance in the given status, and optionally runs a
// container for it in the given Docker state.
func putInstance(t *testing.T, s *Server, f *docker.Fake, store *core.Store, name, status, container string) string {
	t.Helper()
	id := base + "/compute/v1/projects/nimbus-local/zones/us-central1-a/instances/" + name
	store.Put(&core.Resource{
		ID: id, Cloud: "gcp", Type: TypeInstance, Name: name,
		Body: []byte(`{"name":"` + name + `","status":"` + status + `"}`),
	})
	if container != "" {
		cname := "nimbus-gce-" + name + "-deadbeef"
		if _, err := f.Run(context.Background(), docker.RunOptions{
			Name: cname, Image: "debian:12",
			Labels: map[string]string{
				docker.LabelInstance: name, docker.LabelResource: id,
				docker.LabelRole: "instance",
			},
		}); err != nil {
			t.Fatal(err)
		}
		// Running is TRUE for a restarting container -- that is exactly what
		// Docker reports for one in a restart loop, and the whole reason
		// Status has to be consulted.
		f.SetState(cname, container == "running" || container == "restarting", container)
	}
	return id
}

const regionUC1 = "projects/nimbus-local/locations/us-central1"

type unfinished struct {
	typ, id, name, location, role, container, body string
	image                                          string // what the saved body runs
	field, done                                    string // how a finished one reads
}

func unfinishedKinds() []unfinished {
	svc, fn := regionUC1+"/services/svc", base+"/v2/"+regionUC1+"/functions/fn"
	vm := base + "/compute/v1/projects/nimbus-local/zones/us-central1-a/instances/vm"
	rev := svc + "/revisions/svc-00002-abc"
	return []unfinished{
		{TypeInstance, vm, "vm", "us-central1-a", "instance", docker.Name("nimbus-gce", vm, "vm"),
			`{"name":"vm","status":"PROVISIONING","metadata":{"items":[{"key":"nimbus-image","value":"new:2"}]}}`,
			"new:2", "status", "RUNNING"},
		{TypeRunService, svc, "svc", "us-central1", "service", docker.Name("nimbus-run", rev, "svc"),
			`{"name":"` + svc + `","reconciling":true,"generation":"2","latestCreatedRevision":"` + rev + `",
			"terminalCondition":{"state":"CONDITION_RECONCILING"},"template":{"containers":[{"image":"new:2"}]}}`,
			"new:2", "state", "CONDITION_SUCCEEDED"},
		{TypeFunction, fn, "fn", "us-central1", "function", docker.Name("nimbus-gcf", fn, "fn"),
			`{"name":"` + fn + `","state":"ACTIVE","stateMessages":[{"message":"of the one before"}],
			"buildConfig":{"runtime":"python311","entryPoint":"hello",
			"source":{"storageSource":{"bucket":"code","object":"src.zip"}}}}`,
			functionImageTag("fn", fn), "state", "ACTIVE"},
	}
}

func (u unfinished) put(t *testing.T, s *Server, body string) {
	t.Helper()
	s.store.Put(&core.Resource{ID: u.id, Cloud: "gcp", Type: u.typ, Name: u.name, Location: u.location, Body: []byte(body)})
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, _ := zw.Create("main.py")
	_, _ = w.Write([]byte("def hello(r): return 'hi'"))
	_ = zw.Close()
	if _, aerr := s.objects.put(s.plainRules("code"), "src.zip", archive.Bytes(), nil, nil); aerr != nil {
		t.Fatal(aerr.Message)
	}
}

// reads is the state a client reads, and whether the record calls it finished.
func (u unfinished) reads(t *testing.T, s *Server) (string, bool) {
	t.Helper()
	body := storedBody(t, s.store, u.id)
	done := !strings.Contains("PROVISIONING STAGING STOPPING", str(body["status"])) || u.typ != TypeInstance
	if u.typ == TypeRunService {
		recon, _ := body["reconciling"].(bool)
		return str(mapOf(body["terminalCondition"])["state"]), !recon
	}
	if u.typ == TypeFunction {
		done, _ = body[functionDeployedField].(bool)
	}
	return str(body[u.field]), done
}

func (u unfinished) run(t *testing.T, f *docker.Fake, image, status string) {
	t.Helper()
	id := u.id
	if u.typ == TypeRunService {
		id += "/revisions/svc-00002-abc"
	}
	if _, err := f.Run(context.Background(), docker.RunOptions{Name: u.container, Image: image, Labels: map[string]string{
		docker.LabelRole: u.role, docker.LabelResource: id, docker.LabelInstance: u.name,
		docker.LabelService: u.name, docker.LabelFunction: u.name}}); err != nil {
		t.Fatal(err)
	}
	// Docker calls a container in a restart loop running.
	f.SetState(u.container, status == "running" || status == "restarting", status)
}

func localImages(f *docker.Fake) {
	for _, img := range []string{"new:2", "old:1", "debian:12", "python:3.11-slim"} {
		f.Images[img] = true
	}
}

func TestARestartFinishesWhatWasAccepted(t *testing.T) {
	for _, u := range unfinishedKinds() {
		for _, left := range []string{"", "running", "exited", "created", "restarting"} {
			s, f, _ := serverStartingWithin(t, answersWithin)
			f.Answer = true
			localImages(f)
			u.put(t, s, u.body)
			if left != "" {
				image := "old:1"
				if u.typ == TypeInstance {
					image = u.image // an insert has no version before it
				}
				u.run(t, f, image, left)
			}
			s.reattach(context.Background())
			s.waitForStarts()
			state, done := u.reads(t, s)
			if state != u.done || !done {
				t.Errorf("%s, container %q: reads %s, finished %v", u.name, left, state, done)
			}
			cs := f.Containers()
			if len(cs) != 1 || cs[0].Image != u.image || !cs[0].Running || cs[0].Status != "running" {
				t.Errorf("%s, container %q: runs %+v, want one of %s", u.name, left, cs, u.image)
			}
			if u.typ == TypeFunction && storedBody(t, s.store, u.id)["stateMessages"] != nil {
				t.Errorf("a deployed function still carries a failure")
			}
			if u.typ == TypeRunService && !s.store.Exists(u.id+"/revisions/svc-00002-abc") {
				t.Errorf("the service names a revision that is not there")
			}
			f.Shut()
		}
	}
}

// Nothing answers: each says so, rather than staying on its way.
func TestARestartReportsADeployThatNeverAnswers(t *testing.T) {
	for _, u := range unfinishedKinds()[1:] {
		s, f, _ := interruptedServer(t)
		localImages(f)
		u.put(t, s, u.body)
		u.run(t, f, u.image, "running") // up, and it never answered
		s.reattach(context.Background())
		s.waitForStarts()
		if state, _ := u.reads(t, s); !strings.Contains(state, "FAILED") {
			t.Errorf("%s reads %s, want it FAILED", u.name, state)
		}
	}
}

// What was finished stays as it was, whatever its container does now, and so
// does another cloud's.
func TestARestartStartsNothingThatWasFinished(t *testing.T) {
	for _, u := range unfinishedKinds() {
		bodies := map[string]string{
			TypeInstance:   `{"name":"vm","status":"TERMINATED"}`,
			TypeRunService: strings.Replace(u.body, `"reconciling":true`, `"reconciling":false`, 1),
			TypeFunction:   strings.Replace(u.body, `"state":`, `"nimbusDeployed":true,"state":`, 1),
		}
		for _, body := range []string{bodies[u.typ], strings.Replace(bodies[u.typ], `"nimbusDeployed":true,"state":"ACTIVE"`, `"state":"FAILED"`, 1)} {
			s, f, _ := interruptedServer(t)
			localImages(f)
			u.put(t, s, body)
			u.run(t, f, u.image, "exited")
			s.store.Put(&core.Resource{ID: "theirs", Cloud: "aws", Type: u.typ, Name: "theirs", Body: []byte(u.body)})
			s.reattach(context.Background())
			s.waitForStarts()
			r, _ := s.store.Get(u.id)
			if string(r.Body) != body || len(f.Runs) != 1 {
				t.Errorf("%s was touched: %d runs, reads %s", u.name, len(f.Runs), r.Body)
			}
			if r, _ := s.store.Get("theirs"); string(r.Body) != u.body {
				t.Errorf("another cloud's was touched: %s", r.Body)
			}
		}
	}
}

// What this process creates while the adoption runs is its own business.
func TestAnAdoptionLeavesANewResourceAlone(t *testing.T) {
	for _, u := range unfinishedKinds() {
		s, f, _ := interruptedServer(t)
		w := s.savedWork()
		u.put(t, s, u.body)
		u.run(t, f, u.image, "running")
		before, _ := s.store.Get(u.id)
		s.adopt(context.Background(), w)
		s.waitForStarts()
		if r, _ := s.store.Get(u.id); string(r.Body) != string(before.Body) || len(f.Runs) != 1 {
			t.Errorf("%s was touched: %s", u.name, r.Body)
		}
		if s.vms.Get(u.id) != nil || s.functions.Get(u.id) != nil || s.services.Get(u.id+"/revisions/svc-00002-abc") != nil {
			t.Errorf("%s was adopted", u.name)
		}
	}
}

// With Docker down a container that is up cannot be told from one that is not
// there. Until 2026-12-12 an instance that was up read TERMINATED.
func TestARestartWithDockerDownWaitsForIt(t *testing.T) {
	old := dockerPoll
	dockerPoll = 5 * time.Millisecond
	defer func() { dockerPoll = old }()
	u := unfinishedKinds()[0]
	s, f, _ := interruptedServer(t)
	localImages(f)
	u.put(t, s, u.body)
	u.run(t, f, u.image, "running")
	d := &lateDocker{Fake: f, up: make(chan struct{})}
	s.UseDocker(d)
	s.reattach(context.Background())
	if state, _ := u.reads(t, s); state != "PROVISIONING" {
		t.Errorf("with Docker down it reads %s", state)
	}
	done := make(chan struct{})
	go func() { s.adoptWhenDockerAnswers(context.Background(), s.savedWork()); close(done) }()
	time.Sleep(30 * time.Millisecond)
	close(d.up)
	<-done
	s.waitForStarts()
	if state, _ := u.reads(t, s); state != "RUNNING" {
		t.Errorf("once Docker answered it reads %s", state)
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

// A cluster cut short is started again. Until 2026-12-12 it read PROVISIONING
// for good. Nothing answers here, so it settles on ERROR.
func TestARestartStartsAnUnfinishedClusterAgain(t *testing.T) {
	s, f, store := interruptedServer(t)
	id := s.clusterLink("us-central1-a", "c")
	store.Put(&core.Resource{ID: id, Cloud: "gcp", Type: TypeGKECluster, Name: "c", Location: "us-central1-a",
		Body: []byte(`{"name":"c","status":"PROVISIONING"}`)})
	s.reattach(context.Background())
	s.waitForStarts()
	if len(f.Runs) == 0 || f.Runs[0].Labels[docker.LabelResource] != id {
		t.Errorf("no server was started for it: %+v", f.Runs)
	}
	if got := storedField(t, store, id, "status"); got == "PROVISIONING" {
		t.Errorf("it still reads %s", got)
	}
}

// An update is recorded as unfinished until it is done, or a restart cannot
// know of it: the state reads ACTIVE throughout.
func TestAnUpdateOfAFunctionIsRecordedUnfinished(t *testing.T) {
	u := unfinishedKinds()[2]
	s, f, _ := interruptedServer(t)
	u.put(t, s, strings.Replace(u.body, `"state":`, `"nimbusDeployed":true,"state":`, 1))
	localImages(f)
	u.run(t, f, "old:1", "running")
	block := make(chan struct{})
	f.BlockRun = block
	rec, _ := call(t, s, "PATCH", gcfPath(s, "/fn?updateMask=serviceConfig"), `{"serviceConfig":{"environmentVariables":{"A":"2"}}}`)
	if rec.Code != 200 {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	if _, done := u.reads(t, s); done {
		t.Error("an update under way reads as deployed")
	}
	close(block)
	s.waitForStarts()
}

// With no container to act on, the status the call moved still moves on. It
// stayed STAGING or STOPPING for good until 2026-12-12.
func TestAnInstanceWithNoContainerCanBeStartedAndStopped(t *testing.T) {
	for verb, want := range map[string]string{"start": "RUNNING", "stop": "TERMINATED"} {
		u := unfinishedKinds()[0]
		s, f, _ := interruptedServer(t)
		localImages(f)
		u.put(t, s, strings.Replace(u.body, "PROVISIONING", "TERMINATED", 1))
		call(t, s, "POST", strings.TrimPrefix(u.id, base)+"/"+verb, "")
		s.waitForStarts()
		if state, _ := u.reads(t, s); state != want {
			t.Errorf("%s reads %s, want %s", verb, state, want)
		}
	}
}
