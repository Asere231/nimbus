package gcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

const webID = regionUC1 + "/services/web"

// runServer is a server whose containers answer with their own name, or hold a
// request to /hold until release is called.
func runServer(t *testing.T) (s *Server, f *docker.Fake, release func()) {
	t.Helper()
	s, f, _ = serverStartingWithin(t, 5*time.Second)
	f.Answer = true
	for _, img := range []string{"nginx:1", "nginx:2", "redis:7"} {
		f.Images[img] = true
	}
	hold := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(hold) }) }
	f.Handler = func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/hold" {
				select {
				case <-hold:
				case <-r.Context().Done():
				}
			}
			fmt.Fprint(w, name)
		})
	}
	t.Cleanup(func() { release(); s.waitForStarts() })
	return s, f, release
}

// makeRun creates or replaces the service web, and waits for its deploy. extra
// goes into the template, and top into the service.
func makeRun(t *testing.T, s *Server, image, extra, top string) string {
	t.Helper()
	method, path := http.MethodPatch, runPath+"/web"
	if !s.store.Exists(webID) {
		method, path = http.MethodPost, runPath+"?serviceId=web"
	}
	if extra != "" {
		extra = "," + extra
	}
	if top != "" {
		top = "," + top
	}
	op := str(must(t, s, method, path, `{"template":{"containers":[{"image":"`+image+`","ports":[{"containerPort":8080}]}]`+extra+`}`+top+`}`)["name"])
	s.waitForStarts()
	if done := s.lros.get(op); done == nil || done.Error != nil {
		t.Fatalf("the deploy failed: %+v", done)
	}
	return lastSegment(storedField(t, s.store, webID, "latestCreatedRevision"))
}

func visit(s *Server, url string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, url, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

func instancesOf(s *Server, rev string) int {
	all, _ := s.services.Replicas(webID + "/revisions/" + rev)
	return len(all)
}

const webURL = base + RunProxyPrefix + "web"

func TestAnIdleServiceGoesToZeroAndComesBackForARequest(t *testing.T) {
	s, f, _ := runServer(t)
	rev := makeRun(t, s, "nginx:1", "", "")
	now := time.Now()
	s.tendInstances(now.Add(idleInstance - time.Minute))
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 1 {
		t.Fatalf("%d instances after four minutes", n)
	}
	s.tendInstances(now.Add(idleInstance + time.Minute))
	s.waitForStarts()
	if n := len(f.Containers()); n != 0 {
		t.Fatalf("%d containers after six idle minutes", n)
	}
	if rec := visit(s, webURL+"/"); rec.Code != 200 || rec.Body.String() != containerOf(rev) {
		t.Errorf("a request to a service at zero: %d %s", rec.Code, rec.Body)
	}
	if doc := must(t, s, http.MethodGet, runPath+"/web", ""); mapOf(doc["terminalCondition"])["state"] != "CONDITION_SUCCEEDED" {
		t.Errorf("being at zero is not a failure: %v", doc["terminalCondition"])
	}
}

func TestTheMinimumStaysAndABusyInstanceIsNotIdle(t *testing.T) {
	s, _, release := runServer(t)
	rev := makeRun(t, s, "nginx:1", `"scaling":{"minInstanceCount":2,"maxInstanceCount":3}`, "")
	if n := instancesOf(s, rev); n != 2 {
		t.Errorf("a deploy with a minimum of 2 left %d", n)
	}
	s.tendInstances(time.Now().Add(time.Hour))
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 2 {
		t.Errorf("%d instances, and the minimum is 2", n)
	}
	// One that is lost is replaced.
	s.services.Discard(context.Background(), webID+"/revisions/"+rev, containerOf(rev))
	s.tendInstances(time.Now().Add(time.Hour))
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 2 {
		t.Errorf("%d instances after one was lost, and the minimum is 2", n)
	}

	rev = makeRun(t, s, "nginx:2", "", "")
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- visit(s, webURL+"/hold") }()
	until(t, "the request to arrive", func() bool { _, open := s.services.Replicas(webID + "/revisions/" + rev); return open == 1 })
	s.tendInstances(time.Now().Add(time.Hour))
	release()
	if rec := <-done; rec.Code != 200 {
		t.Errorf("a request longer than the idle time: %d", rec.Code)
	}
	if n := instancesOf(s, rev); n != 1 {
		t.Errorf("%d instances while one answers", n)
	}
}

func TestConcurrencyStartsInstancesUpToTheMaximum(t *testing.T) {
	s, _, release := runServer(t)
	rev := makeRun(t, s, "nginx:1", `"maxInstanceRequestConcurrency":2,"scaling":{"maxInstanceCount":2}`, "")
	id := webID + "/revisions/" + rev
	s.instances.Lock()
	s.instances.of(id).startup = time.Millisecond
	s.instances.Unlock()
	results := make(chan *httptest.ResponseRecorder, 5)
	for i := 0; i < 4; i++ {
		go func() { results <- visit(s, webURL+"/hold") }()
	}
	until(t, "four requests on two instances", func() bool {
		all, open := s.services.Replicas(id)
		return len(all) == 2 && open == 4
	})
	// The fifth has nowhere to go, and its caller leaves.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	g := &instances{engine: s.services, id: id, instanceSettings: instanceSettings{concurrency: 2, max: 2}, spec: func() *run.Service { t.Error("a third was started"); return nil }}
	if slot, aerr := s.instanceFor(ctx, g, ""); slot != nil || aerr == nil {
		t.Errorf("a fifth request: %+v %v", slot, aerr)
	}
	release()
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		rec := <-results
		seen[rec.Body.String()]++
		if rec.Code != 200 {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	}
	if len(seen) != 2 {
		t.Errorf("answered by %v", seen)
	}
	// Two instances for next to nothing, for a minute: one is enough.
	now := time.Now()
	for i := 0; i < 2*openSeconds; i++ {
		s.tendInstances(now)
	}
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 1 {
		t.Errorf("%d instances after a quiet minute", n)
	}
}

func TestARequestWithoutAnInstanceIs429(t *testing.T) {
	if testing.Short() {
		t.Skip("waits ten seconds")
	}
	s, _, _ := runServer(t)
	makeRun(t, s, "nginx:1", `"maxInstanceRequestConcurrency":1,"scaling":{"maxInstanceCount":1}`, "")
	go visit(s, webURL+"/hold")
	until(t, "the first request", func() bool { return strings.Contains(fmt.Sprint(openAll(s)), "1") })
	began := time.Now()
	rec := visit(s, webURL+"/")
	if rec.Code != 429 || !strings.Contains(rec.Body.String(), "no available instance") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if took := time.Since(began); took < 10*time.Second || took > 15*time.Second {
		t.Errorf("after %s, and it is 10 seconds", took)
	}
}

func openAll(s *Server) (out []int) {
	for _, svc := range s.services.All() {
		_, open := s.services.Replicas(svc.ResourceID)
		out = append(out, open)
	}
	return out
}

// Busy for a minute, an instance more is there before it is needed.
func TestSteadyLoadScalesAheadOfTheLimit(t *testing.T) {
	s, _, _ := runServer(t)
	rev := makeRun(t, s, "nginx:1", `"maxInstanceRequestConcurrency":4`, "")
	for i := 0; i < 3; i++ {
		go visit(s, webURL+"/hold")
	}
	id := webID + "/revisions/" + rev
	until(t, "three requests", func() bool { _, open := s.services.Replicas(id); return open == 3 })
	s.tendInstances(time.Now()) // 3 of 4 is over 60%
	until(t, "a second instance", func() bool { return instancesOf(s, rev) == 2 })
}

func TestAnInstanceThatCannotStartIsSaid(t *testing.T) {
	s, f, _ := runServer(t)
	makeRun(t, s, "nginx:1", "", "")
	s.tendInstances(time.Now().Add(time.Hour))
	s.waitForStarts()
	f.FailRunNext = []error{fmt.Errorf("no space left on device")}
	if rec := visit(s, webURL+"/"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "no space left") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
	if rec := visit(s, webURL+"/"); rec.Code != 200 { // and the next one tries again
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestARequestHasItsTimeout(t *testing.T) {
	s, _, _ := runServer(t)
	makeRun(t, s, "nginx:1", `"timeout":"1s"`, "")
	began := time.Now()
	if rec := visit(s, webURL+"/hold"); rec.Code != 504 || time.Since(began) > 5*time.Second {
		t.Errorf("%d %s after %s", rec.Code, rec.Body, time.Since(began))
	}
	if rec := visit(s, webURL+"/"); rec.Code != 200 {
		t.Errorf("the next: %d", rec.Code)
	}
}

func TestAnInstanceThatDiesIsReplaced(t *testing.T) {
	s, f, _ := runServer(t)
	rev := makeRun(t, s, "nginx:1", "", "")
	f.Handler = nil
	for code, want := range map[int]int{137: 500, 1: 503} {
		name := containerOf(rev)
		f.Exit(name, code)
		if rec := visit(s, webURL+"/"); rec.Code != want {
			t.Errorf("ended with %d: %d %s, want %d", code, rec.Code, rec.Body, want)
		}
		if rec := visit(s, webURL+"/"); rec.Code != 200 {
			t.Errorf("the request after it: %d %s", rec.Code, rec.Body)
		}
	}
	// And without anybody asking.
	f.Exit(containerOf(rev), 1)
	s.tendInstances(time.Now().Add(time.Minute))
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 0 {
		t.Errorf("a dead instance is still counted: %d", n)
	}
}

func TestATaggedRevisionHasItsOwnAddress(t *testing.T) {
	s, _, _ := runServer(t)
	rev1 := makeRun(t, s, "nginx:1", "", "")
	rev2 := makeRun(t, s, "nginx:2", "", `"traffic":[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION","revision":"`+rev1+`","percent":100},{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","tag":"next"}]`)
	doc := must(t, s, http.MethodGet, runPath+"/web", "")
	statuses, _ := doc["trafficStatuses"].([]any)
	uri := str(mapOf(statuses[1])["uri"])
	if uri != "http://next---web.run.nimbus.localhost:4703" {
		t.Errorf("the tag's uri is %q", uri)
	}
	for url, want := range map[string]string{uri + "/": containerOf(rev2), webURL + "/": containerOf(rev1), "http://web.run.nimbus.localhost:4703/x": containerOf(rev1)} {
		if rec := visit(s, url); rec.Code != 200 || rec.Body.String() != want {
			t.Errorf("%s: %d %s, want %s", url, rec.Code, rec.Body, want)
		}
	}
	for _, url := range []string{"http://old---web.run.nimbus.localhost:4703/", "http://next---other.run.nimbus.localhost:4703/"} {
		if rec := visit(s, url); rec.Code != 404 {
			t.Errorf("%s: %d", url, rec.Code)
		}
	}
	// Its traffic changes without a new revision.
	must(t, s, http.MethodPatch, runPath+"/web?updateMask=traffic", `{"traffic":[{"type":"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST","percent":100}]}`)
	s.waitForStarts()
	if got := lastSegment(storedField(t, s.store, webID, "latestCreatedRevision")); got != rev2 {
		t.Errorf("moving traffic made the revision %s", got)
	}
	if rec := visit(s, webURL+"/"); rec.Body.String() != containerOf(rev2) {
		t.Errorf("after the move: %s", rec.Body)
	}
	if rec := visit(s, uri+"/"); rec.Code != 404 {
		t.Errorf("the tag has gone: %d", rec.Code)
	}
	for what, traffic := range map[string]string{
		"twice":   `[{"percent":100,"tag":"a"},{"percent":0,"tag":"a"}]`,
		"capital": `[{"percent":100,"tag":"A"}]`, "ambiguous": `[{"percent":100,"tag":"a---b"}]`,
	} {
		if rec, _ := call(t, s, http.MethodPatch, runPath+"/web?updateMask=traffic", `{"traffic":`+traffic+`}`); rec.Code != 400 {
			t.Errorf("a tag given %s: %d", what, rec.Code)
		}
	}
}

func TestIngressDecidesWhoComesIn(t *testing.T) {
	s, _, _ := runServer(t)
	makeRun(t, s, "nginx:1", "", `"ingress":"INGRESS_TRAFFIC_INTERNAL_ONLY"`)
	inside := "http://host.docker.internal:4703" + RunProxyPrefix + "web/"
	want := func(what, url string, code int, headers ...string) {
		t.Helper()
		if rec := visit(s, url, headers...); rec.Code != code {
			t.Errorf("%s: %d %s, want %d", what, rec.Code, rec.Body, code)
		}
	}
	want("from outside", webURL+"/", 404)
	want("with a guess", webURL+"/", 404, internalCallerHeader, "yes")
	want("with nothing", webURL+"/", 404, internalCallerHeader, "")
	want("Pub/Sub", webURL+"/", 200, internalCallerHeader, s.internalCaller)
	want("a container", inside, 200)
	must(t, s, http.MethodPatch, runPath+"/web?updateMask=ingress", `{"ingress":"INGRESS_TRAFFIC_NONE"}`)
	s.waitForStarts()
	want("nobody", inside, 404)
	must(t, s, http.MethodPatch, runPath+"/web?updateMask=ingress,defaultUriDisabled", `{"ingress":"INGRESS_TRAFFIC_ALL","defaultUriDisabled":true}`)
	s.waitForStarts()
	want("the URL switched off", webURL+"/", 404)
	if doc := must(t, s, http.MethodGet, runPath+"/web", ""); doc["uri"] != "" {
		t.Errorf("a URL that is off is reported: %v", doc["uri"])
	}
	for url, ours := range map[string]bool{
		webURL + "/x": true, base + FunctionProxyPrefix + "f": true, "http://a---web.run.nimbus.localhost:4703/": true,
		base + "/v1/projects": false, "http://localhost:9000" + RunProxyPrefix + "web": false, "http://evil.example:4703" + RunProxyPrefix: false,
	} {
		if s.isRunURL(url) != ours {
			t.Errorf("isRunURL(%s) = %v", url, !ours)
		}
	}
}

// A push to a service that lets only the inside in arrives, and the service
// does not see how.
func TestAPushIsFromInside(t *testing.T) {
	s, f, _ := runServer(t)
	var header atomic.Value
	f.Handler = func(string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { header.Store(r.Header.Clone()) })
	}
	makeRun(t, s, "nginx:1", "", `"ingress":"INGRESS_TRAFFIC_INTERNAL_ONLY"`)
	srv := httptest.NewServer(s)
	defer srv.Close()
	s.cfg.PublicURL = srv.URL
	r, err := s.push("projects/p/subscriptions/x", map[string]any{"pushConfig": map[string]any{"pushEndpoint": srv.URL + RunProxyPrefix + "web/"}}, queued{}, 5*time.Second)
	if err != nil || r != 200 {
		t.Fatalf("%d %v", r, err)
	}
	if h, _ := header.Load().(http.Header); h == nil || h.Get(internalCallerHeader) != "" {
		t.Errorf("the service was sent %v", h)
	}
}

func TestSessionAffinityKeepsACallerOnItsInstance(t *testing.T) {
	s, _, _ := runServer(t)
	makeRun(t, s, "nginx:1", `"sessionAffinity":true,"scaling":{"minInstanceCount":3}`, "")
	first := visit(s, webURL+"/")
	cookies := first.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "GAESA" || cookies[0].MaxAge != 30*24*3600 {
		t.Fatalf("cookies: %v", cookies)
	}
	for i := 0; i < 5; i++ {
		rec := visit(s, webURL+"/", "Cookie", "GAESA="+cookies[0].Value)
		if rec.Body.String() != first.Body.String() || len(rec.Result().Cookies()) != 0 {
			t.Errorf("went to %s, not %s, with new cookies %v", rec.Body, first.Body, rec.Result().Cookies())
		}
	}
}

func TestProbesReplaceAndRestInstances(t *testing.T) {
	s, f, _ := runServer(t)
	var alive, ready atomic.Bool
	alive.Store(true)
	ready.Store(true)
	f.Handler = func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/alive" && !alive.Load() || r.URL.Path == "/ready" && !ready.Load() {
				w.WriteHeader(500)
			}
			fmt.Fprint(w, name)
		})
	}
	op := str(must(t, s, http.MethodPost, runPath+"?serviceId=web", `{"template":{"containers":[{"image":"nginx:1",
		"livenessProbe":{"httpGet":{"path":"alive"},"periodSeconds":10,"failureThreshold":2,"initialDelaySeconds":30},
		"readinessProbe":{"httpGet":{"path":"/ready"},"periodSeconds":5,"failureThreshold":1,"successThreshold":2}}]}}`)["name"])
	s.waitForStarts()
	if done := s.lros.get(op); done.Error != nil {
		t.Fatal(done.Error)
	}
	rev := lastSegment(storedField(t, s.store, webID, "latestCreatedRevision"))
	id := webID + "/revisions/" + rev
	at := time.Now()
	tick := func(seconds int) {
		at = at.Add(time.Duration(seconds) * time.Second)
		s.tendInstances(at)
		s.waitForStarts()
	}
	usable := func() bool {
		slot, _ := s.services.Acquire(id, 100, "")
		if slot != nil {
			slot.Done()
		}
		return slot != nil
	}
	tick(0)
	ready.Store(false)
	tick(4)
	if !usable() {
		t.Error("asked before its period was over")
	}
	tick(1)
	if usable() {
		t.Error("an instance that is not ready gets requests")
	}
	ready.Store(true)
	tick(5)
	if usable() {
		t.Error("ready after one success, and it takes two")
	}
	tick(5)
	if !usable() {
		t.Error("ready again, and gets no requests")
	}
	alive.Store(false)
	tick(5) // 20 s in: the delay is 30
	made := runsOf(f, containerOf(rev))
	tick(10)
	if n := instancesOf(s, rev); n != 1 {
		t.Error("one failure was enough, and it takes two")
	}
	tick(10)
	if n := instancesOf(s, rev); n != 0 {
		t.Error("an instance that fails its liveness probe is still there")
	}
	alive.Store(true)
	if rec := visit(s, webURL+"/"); rec.Code != 200 || runsOf(f, containerOf(rev)) != made+1 {
		t.Errorf("the next request: %d, started %d times", rec.Code, runsOf(f, containerOf(rev)))
	}
}

// What a service sends in pieces arrives in pieces.
func TestAnAnswerIsStreamed(t *testing.T) {
	s, f, _ := runServer(t)
	next := make(chan struct{})
	f.Handler = func(string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "one\n")
			w.(http.Flusher).Flush()
			<-next
			_, _ = io.WriteString(w, r.URL.EscapedPath()+"\n")
		})
	}
	makeRun(t, s, "nginx:1", "", "")
	srv := httptest.NewServer(s)
	defer srv.Close()
	resp, err := http.Get(srv.URL + RunProxyPrefix + "web/a%2Fb")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewReader(resp.Body)
	line, _ := lines.ReadString('\n')
	close(next)
	rest, _ := lines.ReadString('\n')
	if line != "one\n" || rest != "/a%2Fb\n" {
		t.Errorf("%q then %q", line, rest)
	}
}

func TestAServicesOwnScaling(t *testing.T) {
	s, f, _ := runServer(t)
	rev1 := makeRun(t, s, "nginx:1", "", "")
	rev2 := makeRun(t, s, "nginx:2", "", `"scaling":{"minInstanceCount":4},"traffic":[{"revision":"`+rev1+`","percent":75},{"percent":25,"tag":"t"}]`)
	if a, b := instancesOf(s, rev1), instancesOf(s, rev2); a != 3 || b != 1 {
		// rev1 was running already, and is brought up to its share after.
		s.tendInstances(time.Now())
		s.waitForStarts()
		if a, b = instancesOf(s, rev1), instancesOf(s, rev2); a != 3 || b != 1 {
			t.Errorf("a minimum of 4 at 75/25: %d and %d", a, b)
		}
	}
	runs := len(f.AllRuns())
	must(t, s, http.MethodPatch, runPath+"/web?updateMask=scaling", `{"scaling":{"scalingMode":"MANUAL","manualInstanceCount":0}}`)
	s.waitForStarts()
	s.tendInstances(time.Now().Add(time.Hour))
	s.waitForStarts()
	if rec := visit(s, webURL+"/"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "Service disabled") {
		t.Errorf("disabled: %d %s", rec.Code, rec.Body)
	}
	if n := instancesOf(s, rev1); n != 0 || len(f.AllRuns()) != runs {
		t.Errorf("disabled, with %d instances, %d started", n, len(f.AllRuns())-runs)
	}
	for _, c := range []struct {
		service, own string
		percent      int
		min, max     int
	}{
		{`{}`, `{}`, 100, 0, 8},
		{`{}`, `{"minInstanceCount":1,"maxInstanceCount":5}`, 0, 1, 5},
		{`{"minInstanceCount":4}`, `{}`, 0, 0, 8}, // a tag alone
		{`{"minInstanceCount":4,"maxInstanceCount":6}`, `{}`, 50, 2, 3},
		{`{"maxInstanceCount":2}`, `{"minInstanceCount":3}`, 100, 2, 2},
		{`{"maxInstanceCount":6}`, `{"maxInstanceCount":2}`, 100, 0, 2},
		{`{"scalingMode":"MANUAL","manualInstanceCount":3}`, `{"maxInstanceCount":2}`, 100, 3, 3},
		{`{"scalingMode":"MANUAL","manualInstanceCount":3}`, `{}`, 0, 0, 8},
	} {
		var service, own map[string]any
		_ = json.Unmarshal([]byte(c.service), &service)
		_ = json.Unmarshal([]byte(c.own), &own)
		got := revisionSettings(map[string]any{"scaling": service}, map[string]any{"scaling": own}, c.percent)
		if got.min != c.min || got.max != c.max {
			t.Errorf("%s with %s at %d%%: %d to %d, want %d to %d", c.service, c.own, c.percent, got.min, got.max, c.min, c.max)
		}
	}
}

func TestADeployOverADeletedService(t *testing.T) {
	s, f, _ := runServer(t)
	rev := makeRun(t, s, "nginx:1", "", "")
	g := s.allInstances()[0]
	must(t, s, http.MethodDelete, runPath+"/web", "")
	s.scaleTo(g, 1)
	s.waitForStarts()
	if n := len(f.Containers()); n != 0 {
		t.Errorf("%d containers of a deleted service (%s)", n, rev)
	}
	if rec := visit(s, webURL+"/"); rec.Code != 404 {
		t.Errorf("%d", rec.Code)
	}
}

func TestAFunctionsSettingsDecide(t *testing.T) {
	cfg := func(doc string) map[string]any {
		var m map[string]any
		_ = json.Unmarshal([]byte(doc), &m)
		return m
	}
	got := functionSettings(map[string]any{"serviceConfig": cfg(`{"timeoutSeconds":7,"minInstanceCount":2,"maxInstanceCount":4,"maxInstanceRequestConcurrency":10}`)})
	if got.timeout != 7*time.Second || got.min != 2 || got.max != 4 || got.concurrency != 10 {
		t.Errorf("%+v", got)
	}
	if got := functionSettings(nil); got.concurrency != 1 || got.timeout != time.Minute || got.max != 8 {
		t.Errorf("the defaults: %+v", got)
	}
	s := newTestServer(t)
	spec := s.functionSpec("id", "fn", map[string]any{"serviceConfig": cfg(`{"availableMemory":"512Mi","availableCpu":"0.5"}`)})
	if spec.Memory != 512<<20 || spec.CPUs != 0.5 {
		t.Errorf("%+v", spec)
	}
	for _, bad := range []string{`{"timeoutSeconds":3601}`, `{"minInstanceCount":3,"maxInstanceCount":2}`, `{"minInstanceCount":9}`, `{"availableMemory":"lots"}`,
		`{"availableCpu":"0"}`, `{"availableCpu":"0.5","maxInstanceRequestConcurrency":2}`, `{"ingressSettings":"SOME"}`, `{"timeoutSeconds":1.5}`,
		`{"secretEnvironmentVariables":[{"key":"A"}]}`, `{"secretVolumes":[{}]}`, `{"binaryAuthorizationPolicy":"p"}`} {
		if checkServiceConfig(cfg(bad)) == nil {
			t.Errorf("%s is accepted", bad)
		}
	}
	if aerr := checkServiceConfig(cfg(`{"timeoutSeconds":3600,"availableMemory":"32Gi","availableCpu":"8","secretVolumes":[]}`)); aerr != nil {
		t.Error(aerr.Message)
	}
}

// A service that failed to start keeps its container for its logs, and not
// after Nimbus.
func TestAStopRemovesWhatFailedToStart(t *testing.T) {
	s, f, _ := runServer(t)
	s.cfg.KeepClusters = false
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 1, true })
	must(t, s, http.MethodPost, runPath+"?serviceId=web", `{"template":{"containers":[{"image":"nginx:1"}]}}`)
	s.waitForStarts()
	if n := len(f.Containers()); n != 1 {
		t.Fatalf("%d containers after a failed start, and one is kept", n)
	}
	s.Shutdown(context.Background())
	if n := len(f.Containers()); n != 0 {
		t.Errorf("%d containers left behind", n)
	}
}

// A port called h2c is spoken to in HTTP/2, which gRPC needs.
func TestAnH2CPortIsSpokenToInHTTP2(t *testing.T) {
	s, f, _ := runServer(t)
	f.Handler = func(string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Proto) })
	}
	for name, want := range map[string]string{"h2c": "HTTP/2.0", "http1": "HTTP/1.1"} {
		must(t, s, http.MethodPost, runPath+"?serviceId=a"+name, `{"template":{"containers":[{"image":"nginx:1","ports":[{"name":"`+name+`","containerPort":80}]}]}}`)
		s.waitForStarts()
		if rec := visit(s, base+RunProxyPrefix+"a"+name+"/"); rec.Body.String() != want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// What is waited for, or not deployed, is left as it is.
func TestIdleInstancesThatAreNotRemoved(t *testing.T) {
	s, _, _ := runServer(t)
	rev := makeRun(t, s, "nginx:1", "", "")
	id := webID + "/revisions/" + rev
	late := time.Now().Add(time.Hour)
	waiting := func(n int) {
		s.instances.Lock()
		defer s.instances.Unlock()
		s.instances.of(id).waiting = n
	}
	waiting(1)
	s.tendInstances(late)
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 1 {
		t.Errorf("%d instances with a request waiting for one", n)
	}
	waiting(0)
	reconciling := func(v bool) {
		_ = s.store.Update(webID, func(body map[string]any) error { body["reconciling"] = v; return nil })
	}
	reconciling(true)
	s.tendInstances(late)
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 1 {
		t.Errorf("%d instances in the middle of a deploy", n)
	}
	reconciling(false)
	s.tendInstances(late)
	s.waitForStarts()
	if n := instancesOf(s, rev); n != 0 {
		t.Errorf("%d instances, idle for an hour", n)
	}
}

func TestAFunctionsURLBeforeAndAfterItsDeploy(t *testing.T) {
	s, _, _ := runServer(t)
	id := s.functionName("us-central1", "fn")
	put := func(doc string) {
		s.store.Put(&core.Resource{Cloud: "gcp", ID: id, Type: TypeFunction, Name: "fn", Location: "us-central1", Body: json.RawMessage(doc)})
	}
	for _, doc := range []string{`{"state":"ACTIVE"}`, `{"state":"FAILED","nimbusDeployed":true}`} {
		put(doc)
		if rec := visit(s, base+FunctionProxyPrefix+"fn"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "is not running") {
			t.Errorf("%s: %d %s", doc, rec.Code, rec.Body)
		}
	}
	put(`{"state":"ACTIVE"}`)
	if n := len(s.allInstances()); n != 0 {
		t.Errorf("a function that is not deployed has %d", n)
	}
	put(`{"state":"ACTIVE","nimbusDeployed":true}`)
	if n := len(s.allInstances()); n != 1 {
		t.Errorf("a deployed function has %d", n)
	}
	if rec := visit(s, base+FunctionProxyPrefix); rec.Code != 404 || !strings.Contains(rec.Body.String(), "must name a function") {
		t.Errorf("no name: %d %s", rec.Code, rec.Body)
	}
}
