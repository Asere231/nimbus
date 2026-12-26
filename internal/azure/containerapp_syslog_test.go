package azure

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

type sysLine struct {
	TimeStamp, Type, ContainerAppName, RevisionName, ReplicaName, Msg, Reason, EventSource string
	Count                                                                                  *int
}

// stream reads a system log as az does: the endpoint from the resource, the
// token from getAuthToken, one JSON object a line.
func (a *scaledApp) stream(id, query string) []sysLine {
	a.t.Helper()
	res := a.openStream(id, query)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		a.t.Fatalf("the system log answered %d", res.StatusCode)
	}
	var out []sysLine
	for sc := bufio.NewScanner(res.Body); sc.Scan(); {
		var l sysLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			a.t.Fatalf("%q: %v", sc.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

func (a *scaledApp) openStream(id, query string) *http.Response {
	a.t.Helper()
	_, body := do(a.t, a.srv, http.MethodGet, id, nil)
	props, _ := body["properties"].(map[string]any)
	endpoint := str(props["eventStreamEndpoint"])
	_, tok := do(a.t, a.srv, http.MethodPost, id+"/getAuthToken", nil)
	tprops, _ := tok["properties"].(map[string]any)
	req, err := http.NewRequest(http.MethodGet, endpoint+"?"+query, nil)
	if err != nil || endpoint == "" {
		a.t.Fatalf("endpoint %q: %v", endpoint, err)
	}
	req.Header.Set("Authorization", "Bearer "+str(tprops["token"]))
	res, err := a.srv.Client().Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	return res
}

func msgs(lines []sysLine) string {
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintln(&b, l.Msg)
	}
	return b.String()
}

// wantInOrder fails unless each text is in s, after the one before it.
func wantInOrder(t *testing.T, s string, texts ...string) {
	t.Helper()
	rest := s
	for _, text := range texts {
		i := strings.Index(rest, text)
		if i < 0 {
			t.Errorf("%q is missing, or not in its place, in:\n%s", text, s)
			return
		}
		rest = rest[i+len(text):]
	}
}

func TestTheSystemLogTellsARevisionsStory(t *testing.T) {
	a := newScaledApp(t, scaleOf(2, 3, httpRule("1")), nil)
	rev := str(a.props()["latestRevisionName"])
	lines := a.stream(appPath("web"), "output=json")
	wantInOrder(t, msgs(lines), "Creating a new revision: "+rev, "Setting a traffic weight of 100% for revision "+rev,
		"has been scheduled to run on a node.", "has been scheduled to run on a node.", "Successfully provisioned revision "+rev)
	for _, l := range lines {
		if _, err := time.Parse("2006-01-02 15:04:05 -0700 MST", l.TimeStamp); err != nil || l.Type != "Normal" ||
			l.ContainerAppName != "web" || l.RevisionName != rev || l.EventSource != sourceController || l.Reason == "" || l.Count == nil {
			t.Errorf("%+v %v", l, err)
		}
		if l.Reason == "AssigningReplica" && !strings.Contains(l.Msg, "'"+l.ReplicaName+"'") {
			t.Errorf("%+v does not name its replica", l)
		}
	}
	a.after(14 * time.Second)
	a.served(45)
	a.after(time.Second)
	got := a.stream(appPath("web"), "")
	wantInOrder(t, msgs(got), "Scaled from 2 to 3 replicas: scale rule 'h' asks for 3.", "has been scheduled")
	if n := strings.Count(msgs(got), "has been scheduled"); n != 3 {
		t.Errorf("%d replicas scheduled, want 3", n)
	}
}

// The environment's log has every app of it, and an app's only its own.
func TestAnEnvironmentsSystemLog(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	mustPut(t, a.srv, appPath("other"), containerAppBody("nginx:alpine"))
	a.s.waitForProvisions()
	env := a.stream(envPath, "tailLines=300")
	apps := map[string]int{}
	for _, l := range env {
		apps[l.ContainerAppName]++
	}
	if apps["web"] == 0 || apps["other"] == 0 {
		t.Errorf("the environment's log has %v", apps)
	}
	for _, l := range a.stream(appPath("web"), "tailLines=300") {
		if l.ContainerAppName != "web" {
			t.Errorf("web's log has a line of %s", l.ContainerAppName)
		}
	}
	if got := a.stream(envPath, "tailLines=2"); len(got) != 2 || got[1].Msg != env[len(env)-1].Msg {
		t.Errorf("the last two: %+v", got)
	}
	// Deleted and made again, an app does not begin with the old one's past.
	before := len(a.stream(appPath("web"), "tailLines=300"))
	do(t, a.srv, http.MethodDelete, appPath("web"), nil)
	a.s.deletes.Wait(context.Background())
	a.put(nil, nil)
	a.s.waitForProvisions()
	if got := len(a.stream(appPath("web"), "tailLines=300")); got != before {
		t.Errorf("the new app's log has %d lines, want %d", got, before)
	}
}

// Starting a stopped app makes no new revision, and the log does not say so.
func TestAStartIsNotANewRevision(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	do(t, a.srv, http.MethodPost, appPath("web")+"/stop", nil)
	do(t, a.srv, http.MethodPost, appPath("web")+"/start", nil)
	a.s.waitForProvisions()
	got := msgs(a.stream(appPath("web"), "tailLines=300"))
	if strings.Count(got, "Creating a new") != 1 || strings.Count(got, "Successfully") != 2 {
		t.Errorf("after a start:\n%s", got)
	}
}

func TestTheSystemLogNeedsItsOwnToken(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	_, body := do(t, a.srv, http.MethodGet, envPath, nil)
	endpoint := str(body["properties"].(map[string]any)["eventStreamEndpoint"])
	_, tok := do(t, a.srv, http.MethodPost, appPath("web")+"/getAuthToken", nil)
	req, _ := http.NewRequest(http.MethodGet, endpoint, nil)
	req.Header.Set("Authorization", "Bearer "+str(tok["properties"].(map[string]any)["token"]))
	res, err := a.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("an app's token read its environment's log: %d", res.StatusCode)
	}
}

func TestFollowingTheSystemLog(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	res := a.openStream(appPath("web"), "follow=true&tailLines=1")
	defer res.Body.Close()
	lines := make(chan string, 16)
	go func() {
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func() string {
		select {
		case l := <-lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("nothing came")
			return ""
		}
	}
	if l := next(); !strings.Contains(l, "Successfully provisioned") {
		t.Errorf("the tail: %s", l)
	}
	do(t, a.srv, http.MethodPost, appPath("web")+"/stop", nil)
	if l := next(); !strings.Contains(l, "was stopped") {
		t.Errorf("what followed: %s", l)
	}
	time.Sleep(logStreamPoll * 3 / 2) // time to say it again
	a.s.stopStreams()
	select {
	case _, open := <-lines:
		if open {
			t.Error("a line nobody wrote, or the same one twice")
		}
	case <-time.After(5 * time.Second):
		t.Error("the stream outlived Nimbus")
	}
}

func TestTheSystemLogIsATable(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	cust, _ := putLaw(t, a.s, map[string]any{"location": "eastus"})
	_ = a.s.store.Update(envPath, func(body map[string]any) error {
		body["properties"].(map[string]any)["appLogsConfiguration"] = map[string]any{
			"logAnalyticsConfiguration": map[string]any{"customerId": cust}}
		return nil
	})
	do(t, a.srv, http.MethodPost, appPath("web")+"/stop", nil)
	res, err := runKQL("ContainerAppSystemLogs_CL | where Log_s contains 'stopped' | project ContainerAppName_s, EnvironmentName_s, RevisionName_s, Type_s, Reason_s", a.s.logs.all(cust))
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("[[web env %s Normal Stopped]]", a.props()["latestRevisionName"]); fmt.Sprint(res.Rows) != want {
		t.Errorf("%v, want %s", res.Rows, want)
	}
}

// --- failures -------------------------------------------------------------------

func TestAFailedRevisionNamesMicrosoftsCode(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(f *docker.Fake, props map[string]any)
		says string
	}{
		"image": {func(f *docker.Fake, props map[string]any) {
			delete(f.Images, "nginx:alpine")
			f.Unavailable = false
			props["x"] = 1
		}, "[ErrImagePull]"},
		"ended": {func(f *docker.Fake, props map[string]any) {
			delete(props["configuration"].(map[string]any), "ingress")
			f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 1, true })
		}, "[ContainerCrashing]"},
		"no reply": {func(f *docker.Fake, props map[string]any) { f.Answer = false }, "[Timeout]"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newScaledApp(t, nil, nil)
			a.s.cfg.ClusterTimeout = 400 * time.Millisecond
			var d docker.Client = a.f
			if name == "image" {
				d = noPull{a.f}
			}
			a.s.useDocker(d)
			a.put(nil, func(props map[string]any) { c.set(a.f, props) })
			a.s.waitForProvisions()
			wantInOrder(t, msgs(a.stream(appPath("web"), "")), "Error provisioning revision "+
				str(a.props()["latestRevisionName"])+". ErrorCode: "+c.says)
		})
	}
}

// noPull is a Docker whose registry does not answer.
type noPull struct{ *docker.Fake }

func (noPull) Pull(context.Context, string) error { return fmt.Errorf("no route to host") }

// --- kept over a restart ------------------------------------------------------------

func TestTheSystemLogIsKeptOverARestart(t *testing.T) {
	dir := t.TempDir()
	// As long as a resource group's name may be, and more than a file's.
	env := strings.Replace(envPath, "/rg/", "/"+strings.Repeat("r", 90)+"/", 1) + strings.Repeat("e", 60)
	app := &core.Resource{ID: appPath("web"), Name: "web", Type: typeContainerApp,
		Body: []byte(`{"properties":{"managedEnvironmentId":"` + env + `"}}`)}
	key := systemLogKey(app)
	var first systemLog
	if err := first.Persist(dir); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		first.add(key, systemEvent{AppID: app.ID, App: "web", Msg: fmt.Sprint("event ", i)})
	}
	if err := os.WriteFile(filepath.Join(dir, "x.json.tmp"), []byte("cut sho"), 0o600); err != nil {
		t.Fatal(err)
	}
	var again systemLog
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	again.add(key, systemEvent{AppID: app.ID, App: "web", Msg: "event 3"})
	got := again.after(strings.ToUpper(key), "", 0)
	if len(got) != 4 || got[0].Msg != "event 0" || got[3].Msg != "event 3" || got[3].Seq <= got[2].Seq {
		t.Errorf("after a restart: %+v", got)
	}
	again.drop(key, func(systemEvent) bool { return false })
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("files left for an environment that was deleted: %v", left)
	}
}

func TestTheSystemLogIsBounded(t *testing.T) {
	var l systemLog
	for i := range maxSystemEvents + 5 {
		l.add("k", systemEvent{Msg: fmt.Sprint(i)})
	}
	if got := l.after("k", "", 0); len(got) != maxSystemEvents || got[0].Msg != "5" {
		t.Errorf("%d kept, the first %q", len(got), got[0].Msg)
	}
}

// An environment an older Nimbus stored has no endpoint, and az then makes up
// one at a real address.
func TestAnOldEnvironmentGetsItsEndpoint(t *testing.T) {
	a := newScaledApp(t, nil, nil)
	_ = a.s.store.Update(envPath, func(body map[string]any) error {
		delete(body["properties"].(map[string]any), "eventStreamEndpoint")
		return nil
	})
	a.s.adoptEnvironments()
	if got := a.stream(envPath, ""); len(got) == 0 {
		t.Error("nothing")
	}
}

// --- revisions -------------------------------------------------------------------------

func TestTheRevisionListHasTheRevision(t *testing.T) {
	a := newScaledApp(t, scaleOf(2, 3), nil)
	code, out := do(t, a.srv, http.MethodGet, appPath("web")+"/revisions", nil)
	list := toList(out["value"])
	if code != 200 || len(list) != 1 {
		t.Fatalf("%d %v", code, out)
	}
	rev := list[0].(map[string]any)
	props := rev["properties"].(map[string]any)
	if rev["name"] != a.props()["latestRevisionName"] || props["active"] != true || fmt.Sprint(props["replicas"]) != "2" {
		t.Errorf("%v", rev)
	}
	if code, _ := do(t, a.srv, http.MethodGet, appPath("nosuch")+"/revisions", nil); code != 404 {
		t.Errorf("the revisions of an app that is not there: %d", code)
	}
}
