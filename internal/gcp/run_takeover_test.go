package gcp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// takeoverServer runs services to the end against the Fake, whose containers
// answer with their own name.
func takeoverServer(t *testing.T) (*Server, *docker.Fake) {
	t.Helper()
	s, f, _ := serverStartingWithin(t, answersWithin)
	f.Answer = true
	for _, img := range []string{"nginx:1.25", "nginx:1.27", "nginx:1.29", "redis:7"} {
		f.Images[img] = true
	}
	t.Cleanup(f.Shut)
	return s, f
}

// webBody is a service of one container and a sidecar.
func webBody(image, traffic string) string {
	if traffic != "" {
		traffic = `,"traffic":` + traffic
	}
	return `{"template":{"containers":[{"image":"` + image + `","ports":[{"containerPort":8080}]},{"name":"cache","image":"redis:7"}]}` + traffic + `}`
}

// send creates or updates the service `web` and returns its operation.
func send(t *testing.T, s *Server, image, traffic string) string {
	t.Helper()
	method, path := http.MethodPatch, runPath+"/web"
	if !s.store.Exists(regionUC1 + "/services/web") {
		method, path = http.MethodPost, runPath+"?serviceId=web"
	}
	return str(must(t, s, method, path, webBody(image, traffic))["name"])
}

// deploy is send, waited for. It returns the new revision's name.
func deploy(t *testing.T, s *Server, image, traffic string) string {
	t.Helper()
	send(t, s, image, traffic)
	s.waitForStarts()
	return lastSegment(storedField(t, s.store, regionUC1+"/services/web", "latestCreatedRevision"))
}

// running is the revisions that have containers, each with its count.
func running(f *docker.Fake) string {
	count := map[string]int{}
	for _, c := range f.Containers() {
		count[lastSegment(c.Labels[docker.LabelResource])]++
	}
	var out []string
	for rev, n := range count {
		out = append(out, rev+"="+numberOf(n))
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// answers is which container a request reaches, or the status.
func answers(t *testing.T, s *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, RunProxyPrefix+"web/", nil))
	if rec.Code != http.StatusOK {
		return http.StatusText(rec.Code)
	}
	return rec.Body.String()
}

func containerOf(rev string) string {
	return docker.Name("nimbus-run", regionUC1+"/services/web/revisions/"+rev, "web")
}

func TestADeployTakesOverFromTheRevisionBefore(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")
	if got := answers(t, s); got != containerOf(rev1) {
		t.Fatalf("a request reached %q, want %s", got, containerOf(rev1))
	}

	// What the record says as the old one goes.
	var said []string
	f.OnRemove = func(c docker.Container) {
		if c.Name == containerOf(rev1) {
			body := storedBody(t, s.store, regionUC1+"/services/web")
			said = append(said, str(body["latestReadyRevision"]))
			if body["reconciling"] != true {
				t.Error("the service says it is finished with the old container still there")
			}
		}
	}
	f.BlockRun = make(chan struct{})
	op := send(t, s, "nginx:1.27", "")
	body := storedBody(t, s.store, regionUC1+"/services/web")
	rev2 := lastSegment(str(body["latestCreatedRevision"]))

	// Not there yet: the old one serves, and says so.
	if got := answers(t, s); got != containerOf(rev1) {
		t.Errorf("during the deploy a request reached %q, want %s", got, containerOf(rev1))
	}
	if lastSegment(str(body["latestReadyRevision"])) != rev1 || body["observedGeneration"] != "1" ||
		servedTargets(body)[0].Revision != rev1 || body["reconciling"] != true {
		t.Errorf("during the deploy the service says %v", body)
	}
	if s.lros.get(op).Done {
		t.Error("the operation is done before the new revision is up")
	}

	close(f.BlockRun)
	s.waitForStarts()
	if got := answers(t, s); got != containerOf(rev2) {
		t.Errorf("after the deploy a request reached %q, want %s", got, containerOf(rev2))
	}
	if got := running(f); got != rev2+"=2" {
		t.Errorf("containers %s, want %s=2: the old one's and its sidecar's are to go", got, rev2)
	}
	if len(said) != 1 || lastSegment(said[0]) != rev2 {
		t.Errorf("the old container went while the service said %v was ready", said)
	}
	body = storedBody(t, s.store, regionUC1+"/services/web")
	if lastSegment(str(body["latestReadyRevision"])) != rev2 || body["observedGeneration"] != "2" ||
		len(servedTargets(body)) != 1 || servedTargets(body)[0].Revision != rev2 || body["reconciling"] != false {
		t.Errorf("after the deploy the service says %v", body)
	}
	if !s.store.Exists(regionUC1 + "/services/web/revisions/" + rev1) {
		t.Error("the old revision's record went with its container")
	}
}

func TestAFailedDeployLeavesTheOldRevisionServing(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")

	// What is serving is the server's to say, whatever a client sends.
	f.FailRun = errors.New("injected")
	op := send(t, s, "nginx:1.27", allLatest+`,"latestReadyRevision":"theirs","observedGeneration":"9","trafficStatuses":[]`)
	s.waitForStarts()
	f.FailRun = nil
	check := func(what, want string) {
		t.Helper()
		if got := answers(t, s); got != containerOf(rev1) {
			t.Errorf("%s: a request reached %q, want %s", what, got, containerOf(rev1))
		}
		if got := running(f); got != rev1+"=2" {
			t.Errorf("%s: containers %s, want %s=2", what, got, rev1)
		}
		body := storedBody(t, s.store, regionUC1+"/services/web")
		cond := mapOf(body["terminalCondition"])
		if cond["state"] != "CONDITION_FAILED" || !strings.Contains(str(cond["message"]), want) || body["reconciling"] != false ||
			lastSegment(str(body["latestReadyRevision"])) != rev1 || body["observedGeneration"] != "1" {
			t.Errorf("%s: the service says %v", what, body)
		}
		if got := s.lros.get(op); got.Error == nil || !strings.Contains(got.Error.Message, want) {
			t.Errorf("%s: the operation says %+v", what, got)
		}
	}
	check("a container that cannot run", "injected")

	// Started, and never answered: removed, so its words go in the error.
	f.Answer = false
	f.BlockRun = make(chan struct{})
	op = send(t, s, "nginx:1.27", "")
	rev := lastSegment(storedField(t, s.store, regionUC1+"/services/web", "latestCreatedRevision"))
	f.AppendLog(containerOf(rev), "could not open the database\n")
	close(f.BlockRun)
	s.waitForStarts()
	f.Answer = true
	check("a container that never answers", "could not open the database")
	if e := s.lros.get(op).Error; e != nil && strings.Contains(e.Message, "docker logs") {
		t.Errorf("the error points at a container that is gone: %s", e.Message)
	}

	rev4 := deploy(t, s, "nginx:1.29", "")
	if got := running(f); got != rev4+"=2" || answers(t, s) != containerOf(rev4) {
		t.Errorf("the deploy after a failure runs %s, want %s=2", got, rev4)
	}
}

// With nothing serving there is nothing to protect, and `docker logs` is what
// the error names.
func TestAFailedCreateKeepsItsContainerForItsLogs(t *testing.T) {
	s, f := takeoverServer(t)
	f.Answer = false
	rev1 := deploy(t, s, "nginx:1.25", allLatest+`,"latestReadyRevision":"theirs","trafficStatuses":[{"revision":"theirs","percent":100}]`)
	if got := running(f); got != rev1+"=2" {
		t.Errorf("containers %s, want %s=2", got, rev1)
	}
	body := storedBody(t, s.store, regionUC1+"/services/web")
	if !strings.Contains(str(mapOf(body["terminalCondition"])["message"]), "docker logs "+containerOf(rev1)) ||
		body["latestReadyRevision"] != nil || body["trafficStatuses"] != nil {
		t.Errorf("the service says %v", body)
	}
	f.Answer = true
	rev2 := deploy(t, s, "nginx:1.27", "")
	if got := running(f); got != rev2+"=2" {
		t.Errorf("containers %s after the next deploy, want %s=2", got, rev2)
	}
}

func share(rev, percent string) string {
	return `{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION","revision":"` + rev + `","percent":` + percent + `}`
}

const allLatest = `[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":100}]`

const latestShare = `{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":10}`

func TestARevisionWithAShareKeepsItsContainer(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")
	before, _ := f.Inspect(context.Background(), containerOf(rev1))
	rev2 := deploy(t, s, "nginx:1.27", "["+share(rev1, "90")+","+latestShare+"]")
	if got := running(f); got != rev1+"=2 "+rev2+"=2" {
		t.Errorf("containers %s, want both revisions'", got)
	}
	if n := runsOf(f, containerOf(rev1)); n != 1 {
		t.Errorf("the revision already serving was started %d times (%+v)", n, before)
	}

	// All of it back to the first, which needs nothing started.
	rev3 := deploy(t, s, "nginx:1.29", "["+share(rev1, "100")+"]")
	if got := running(f); got != rev1+"=2" || answers(t, s) != containerOf(rev1) {
		t.Errorf("containers %s, want %s alone", got, rev1)
	}
	// And to one whose container has gone: started from its own record.
	deploy(t, s, "nginx:1.29", "["+share(rev2, "100")+"]")
	if got := running(f); got != rev2+"=2" {
		t.Errorf("containers %s, want %s alone", got, rev2)
	}
	if c, _ := f.Inspect(context.Background(), containerOf(rev2)); c.Image != "nginx:1.27" {
		t.Errorf("%s runs %s", rev2, c.Image)
	}
	// A new revision with no share is started once, to see that it can be.
	if n := runsOf(f, containerOf(rev3)); n != 1 {
		t.Errorf("a new revision with no share was started %d times", n)
	}

	// One that crashed is not serving, whatever the record says.
	f.SetState(containerOf(rev2), false, "exited")
	deploy(t, s, "nginx:1.29", "["+share(rev2, "100")+"]")
	if n := runsOf(f, containerOf(rev2)); n != 3 {
		t.Errorf("a crashed revision was started %d times, want a third", n)
	}
}

func runsOf(f *docker.Fake, name string) int {
	n := 0
	for _, r := range f.Runs {
		if r.Name == name {
			n++
		}
	}
	return n
}

// Two writes close together. Each deploy takes over from the one before; the
// second's is the last word, and neither operation is left waiting.
func TestTwoDeploysAtOnceEndWithTheSecond(t *testing.T) {
	s, f := takeoverServer(t)
	deploy(t, s, "nginx:1.25", "")
	ef := enteredFake{f, make(chan string, 1)}
	s.UseDocker(ef)
	f.BlockRun = make(chan struct{})
	op2 := send(t, s, "nginx:1.27", "")
	<-ef.entered // so this one is first
	op3 := send(t, s, "nginx:1.29", "")
	rev3 := lastSegment(storedField(t, s.store, regionUC1+"/services/web", "latestCreatedRevision"))
	close(f.BlockRun)
	s.waitForStarts()
	body := storedBody(t, s.store, regionUC1+"/services/web")
	if got := running(f); got != rev3+"=2" || answers(t, s) != containerOf(rev3) ||
		body["observedGeneration"] != "3" || body["reconciling"] != false {
		t.Errorf("ended with %s and %v, want %s", got, body, rev3)
	}
	for _, op := range []string{op2, op3} {
		if got := s.lros.get(op); !got.Done || got.Error != nil {
			t.Errorf("operation %+v", got)
		}
	}
}

// The first of two fails. That is not the second's result.
func TestAFailureDoesNotSettleTheDeployAfterIt(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")
	id := regionUC1 + "/services/web"
	first := storedBody(t, s.store, id)
	_ = s.store.Update(id, func(b map[string]any) error {
		b["generation"], b["reconciling"] = "2", true
		return nil
	})
	s.failRollout(context.Background(), id, s.newLRO("us-central1", metadataTypeURL, false).Name, first["generation"], "injected")
	body := storedBody(t, s.store, id)
	if body["reconciling"] != true || mapOf(body["terminalCondition"])["state"] == "CONDITION_FAILED" {
		t.Errorf("the next deploy reads %v", body)
	}
	if got := running(f); got != rev1+"=2" {
		t.Errorf("containers %s", got)
	}
}

// Killed anywhere in a takeover, the next Nimbus finishes it. The record says
// reconciling until the old containers are gone.
func TestARestartFinishesATakeover(t *testing.T) {
	for _, moved := range []bool{false, true} {
		s, f := takeoverServer(t)
		rev1 := deploy(t, s, "nginx:1.25", "")
		old := storedBody(t, s.store, regionUC1+"/services/web")
		rev2 := deploy(t, s, "nginx:1.27", "")
		id := regionUC1 + "/services/web"
		before := runsOf(f, containerOf(rev2))

		// Put back what the kill left: the old container and sidecar, and
		// the record before or after the traffic moved.
		for _, role := range []string{"service", "sidecar"} {
			name := containerOf(rev1)
			if role == "sidecar" {
				name += "-cache"
			}
			_, _ = f.Run(context.Background(), docker.RunOptions{Name: name, Image: "nginx:1.25", Labels: map[string]string{
				docker.LabelRole: role, docker.LabelService: "web", docker.LabelResource: id + "/revisions/" + rev1}})
		}
		_ = s.store.Update(id, func(b map[string]any) error {
			b["reconciling"] = true
			if !moved {
				for _, k := range servingFields {
					b[k] = old[k]
				}
			}
			return nil
		})

		next := New(Config{PublicURL: base, ClusterTimeout: answersWithin, KeepClusters: true, ServicePortBase: servicePorts()}, s.store, core.NewBus(10))
		next.UseDocker(f)
		next.reattach(context.Background())
		next.waitForStarts()
		if got := running(f); got != rev2+"=2" || answers(t, next) != containerOf(rev2) {
			t.Errorf("traffic moved %v: ended with %s, want %s=2", moved, got, rev2)
		}
		body := storedBody(t, s.store, id)
		if body["reconciling"] != false || servedTargets(body)[0].Revision != rev2 {
			t.Errorf("traffic moved %v: the service says %v", moved, body)
		}
		// One already serving has proven itself; one that was not has not.
		if again := runsOf(f, containerOf(rev2)) - before; (again == 0) != moved {
			t.Errorf("traffic moved %v: the new revision was started %d more times", moved, again)
		}
	}
}

// Google's managing-revisions page: not one that can receive traffic, nor the
// latest, which the only one always is.
func TestARevisionInUseIsNotDeleted(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")
	refused := func(rev, why string) {
		t.Helper()
		rec, _ := call(t, s, http.MethodDelete, runPath+"/web/revisions/"+rev, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), why) ||
			!s.store.Exists(regionUC1+"/services/web/revisions/"+rev) {
			t.Errorf("deleting %s: %d %s", rev, rec.Code, rec.Body)
		}
	}
	refused(rev1, "latest")
	rev2 := deploy(t, s, "nginx:1.27", "["+share(rev1, "100")+"]")
	refused(rev2, "latest")
	refused(rev1, "traffic")

	// Asked to give up its traffic, and serving still.
	f.FailRun = errors.New("injected")
	rev3 := deploy(t, s, "nginx:1.29", allLatest)
	f.FailRun = nil
	refused(rev1, "traffic")
	refused(rev3, "latest")

	must(t, s, http.MethodDelete, runPath+"/web/revisions/"+rev2, "")
	if s.store.Exists(regionUC1 + "/services/web/revisions/" + rev2) {
		t.Error("the deleted revision is still there")
	}
	if got := running(f); got != rev1+"=2" {
		t.Errorf("containers %s", got)
	}

	// Asked to serve, and it could not.
	f.FailRun = errors.New("injected")
	deploy(t, s, "nginx:1.25", "["+share(rev3, "100")+"]")
	f.FailRun = nil
	refused(rev3, "traffic")

	// A tag is an address of its own, and "you can delete a revision that is not
	// serving traffic (0% allocation), even if it has an assigned tag".
	tagged := strings.Replace(share(rev1, "0"), `"percent"`, `"tag":"old","percent"`, 1)
	rev4 := deploy(t, s, "nginx:1.27", "["+tagged+","+strings.Replace(latestShare, "10", "100", 1)+"]")
	if got := running(f); got != rev1+"=2 "+rev4+"=2" {
		t.Errorf("containers %s, want %s and the tagged %s", got, rev4, rev1)
	}
	must(t, s, http.MethodDelete, runPath+"/web/revisions/"+rev1, "")
	if got := running(f); got != rev4+"=2" {
		t.Errorf("containers %s, want %s alone", got, rev4)
	}
	if doc := must(t, s, http.MethodGet, runPath+"/web", ""); strings.Contains(sprintf("%v", doc), rev1) {
		t.Errorf("the service still names the deleted revision: %v", doc)
	}
}

// An older Nimbus let a revision that was serving be deleted, and its
// container then outlived the service too.
func TestAContainerWhoseRevisionIsGoneGoesWithTheService(t *testing.T) {
	s, f := takeoverServer(t)
	rev1 := deploy(t, s, "nginx:1.25", "")
	_, _ = s.store.Delete(regionUC1 + "/services/web/revisions/" + rev1)
	must(t, s, http.MethodDelete, runPath+"/web", "")
	if got := running(f); got != "" {
		t.Errorf("left %s", got)
	}

	// And nothing of a service whose name this one begins with.
	s, f = takeoverServer(t)
	deploy(t, s, "nginx:1.25", "")
	must(t, s, http.MethodPost, runPath+"?serviceId=we", webBody("nginx:1.27", ""))
	s.waitForStarts()
	must(t, s, http.MethodDelete, runPath+"/we", "")
	if n := len(f.Containers()); n != 2 {
		t.Errorf("%d containers left, want web's two", n)
	}
}

// Both writes land before either deploy begins: the first carries out the
// second's, and the second has nothing left to do but say how it went.
func TestADeployAlreadyCarriedOutIsNotRepeated(t *testing.T) {
	for _, fails := range []bool{false, true} {
		s, f := takeoverServer(t)
		deploy(t, s, "nginx:1.25", "")
		if fails {
			f.FailRun = errors.New("injected")
		}
		runs, started := calledRuns(f), len(f.AllRuns())
		lock := s.rolloutLock(regionUC1 + "/services/web")
		lock.Lock()
		ops := []string{send(t, s, "nginx:1.27", ""), send(t, s, "nginx:1.29", "")}
		lock.Unlock()
		s.waitForStarts()
		n, want := calledRuns(f)-runs, 1
		if !fails {
			// One refused for a port another process took is asked for again.
			n, want = len(f.AllRuns())-started, 2
		}
		if n != want {
			t.Errorf("fails %v: %d containers asked for, want one deploy's", fails, n)
		}
		for _, op := range ops {
			if got := s.lros.get(op); !got.Done || (got.Error != nil) != fails {
				t.Errorf("fails %v: operation %+v", fails, got)
			}
		}
	}
}

func calledRuns(f *docker.Fake) int {
	n := 0
	for _, c := range f.Calls {
		if strings.HasPrefix(c, "run ") {
			n++
		}
	}
	return n
}
