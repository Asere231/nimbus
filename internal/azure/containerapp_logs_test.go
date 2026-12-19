package azure

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// `az containerapp logs show` reads a running app's console output.
//
// Measured with az 2.90.0 on 2026-12-05, after the environmentId fix: az
// read the app (200) and its environment (200), then
// GET .../revisions/{latestRevisionName}/replicas answered `{"value":[]}`
// and az exited 3, "Could not find a replica for this app". `--type
// system` skips that and POSTs getAuthToken, which answered `{}`, and az
// failed with `KeyError: 'properties'`.
//
// What az then needs, read from containerapp/_validators.py, custom.py and
// _clients.py: replicas[0].name; the revision's
// properties.template.containers[0].name; getAuthToken's
// properties.token; and a GET, with that token as a bearer, of
// {eventStreamEndpoint cut at /subscriptions/}/subscriptions/{sub}/
// resourceGroups/{rg}/containerApps/{app}/revisions/{rev}/replicas/
// {replica}/containers/{container}/logstream, printing every line --
// through json.loads unless --format text.

const logsAppName = "web"

// runningLogsApp creates an app, lets its provisioning settle against the
// Fake, and stands in two running replicas whose containers have output.
func runningLogsApp(t *testing.T) (*httptest.Server, *Server, *docker.Fake, string) {
	t.Helper()
	// A short start timeout: against the Fake the readiness probe can never
	// succeed, so the app's own start fails fast and the test stands in.
	srv, _ := newTestServerWith(t, func(c *Config) { c.ClusterTimeout = 100 * time.Millisecond })
	f := docker.NewFakeFor(t)
	f.Images["nginx:alpine"] = true
	s := serverOf(t, srv)
	s.useDocker(f)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})
	if code, out := do(t, srv, http.MethodPut, appPath(logsAppName), containerAppBody("nginx:alpine")); code >= 300 {
		t.Fatalf("creating the app: %d %v", code, out)
	}
	waitForProvisioning(t, srv, appPath(logsAppName), "Failed") // the Fake never answers readiness
	s.apps.Put(&run.Service{
		ResourceID: appPath(logsAppName), Name: logsAppName,
		Container: "ctr-web-0",
		Sidecars:  []run.Sidecar{{Name: "side", Container: "ctr-side-0"}},
		Extra: []run.Replica{{Container: "ctr-web-1",
			Sidecars: []run.Sidecar{{Name: "side", Container: "ctr-side-1"}}}},
	})
	// The Fake serves logs only for a container it has, as Docker does.
	for _, name := range []string{"ctr-web-0", "ctr-web-1", "ctr-side-0", "ctr-side-1"} {
		if _, err := f.Run(context.Background(), docker.RunOptions{Name: name, Image: "nginx:alpine"}); err != nil {
			t.Fatal(err)
		}
	}
	f.LogOutput = map[string][]byte{
		"ctr-web-0":  []byte("zero one\nzero two\nzero three\n"),
		"ctr-web-1":  []byte("one only\n"),
		"ctr-side-0": []byte("side zero\n"),
		"ctr-side-1": []byte("side one\n"),
	}
	_, app := do(t, srv, http.MethodGet, appPath(logsAppName), nil)
	revision := str(app["properties"].(map[string]any)["latestRevisionName"])
	if revision == "" {
		t.Fatalf("no latestRevisionName in %v", app)
	}
	return srv, s, f, revision
}

func replicaNames(t *testing.T, srv *httptest.Server, revision string) []string {
	t.Helper()
	code, out := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision+"/replicas", nil)
	if code != 200 {
		t.Fatalf("replicas: %d %v", code, out)
	}
	var names []string
	for _, item := range out["value"].([]any) {
		names = append(names, str(item.(map[string]any)["name"]))
	}
	return names
}

// runningReplicas is replicaNames for a test that needs at least two.
func runningReplicas(t *testing.T, srv *httptest.Server, revision string) []string {
	t.Helper()
	names := replicaNames(t, srv, revision)
	if len(names) < 2 {
		t.Fatalf("replicas = %q, want the two running replicas", names)
	}
	return names
}

func TestARunningContainerAppListsItsReplicas(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	names := replicaNames(t, srv, revision)
	if len(names) != 2 || names[0] == "" || names[1] == "" || names[0] == names[1] {
		t.Fatalf("replicas = %q, want two distinct names, one per running replica", names)
	}
	// The same names on a second read: az lists, then names one in a URL.
	if again := replicaNames(t, srv, revision); strings.Join(again, ",") != strings.Join(names, ",") {
		t.Errorf("replica names changed between reads: %q then %q", names, again)
	}
	_, out := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision+"/replicas", nil)
	first := out["value"].([]any)[0].(map[string]any)
	containers, _ := first["properties"].(map[string]any)["containers"].([]any)
	if len(containers) == 0 || str(containers[0].(map[string]any)["name"]) != "main" {
		t.Errorf("replica properties = %v, want the template's container named", first["properties"])
	}
}

// az then reads the replica it picked, by name and WITH a trailing slash
// (`.../replicas/{name}/`, _clients.py get_replica), twice: once to check
// it exists and once to match the container name against
// properties.containers (_validators.py _validate_replica_exists and
// _validate_container_exists). Found by the az run after the list was
// served: the read answered 404 and az failed with a ResourceNotFound.
func TestAContainerAppsReplicaCanBeReadByName(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	names := runningReplicas(t, srv, revision)
	for _, suffix := range []string{"/", ""} {
		code, rep := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision+"/replicas/"+names[1]+suffix, nil)
		if code != 200 || str(rep["name"]) != names[1] {
			t.Fatalf("replica read%q: %d %v", suffix, code, rep)
		}
		containers, _ := rep["properties"].(map[string]any)["containers"].([]any)
		if len(containers) == 0 || str(containers[0].(map[string]any)["name"]) != "main" {
			t.Errorf("replica properties = %v, want containers[0].name main", rep["properties"])
		}
	}
	if code, _ := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision+"/replicas/"+revision+"-nope/", nil); code != 404 {
		t.Errorf("an unknown replica answered %d, want 404", code)
	}
}

// An app with nothing running has no replica -- az's own "Could not find a
// replica" is then the truth -- and an unknown revision is not found.
func TestAContainerAppWithNothingRunningListsNoReplica(t *testing.T) {
	srv, s, _, revision := runningLogsApp(t)
	s.apps.Stop(context.Background(), s.apps.Get(appPath(logsAppName)))
	if names := replicaNames(t, srv, revision); len(names) != 0 {
		t.Errorf("replicas = %q for an app with nothing running", names)
	}
	if code, _ := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+logsAppName+"--nope/replicas", nil); code != 404 {
		t.Errorf("replicas of an unknown revision answered %d, want 404", code)
	}
}

func TestAContainerAppsRevisionCanBeRead(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	code, rev := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision, nil)
	if code != 200 {
		t.Fatalf("revision read: %d %v", code, rev)
	}
	if str(rev["name"]) != revision {
		t.Errorf("revision name = %q, want %q", str(rev["name"]), revision)
	}
	props, _ := rev["properties"].(map[string]any)
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 || str(containers[0].(map[string]any)["name"]) != "main" {
		t.Errorf("revision template = %v, want containers[0].name main", props["template"])
	}
	if code, _ := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+logsAppName+"--nope", nil); code != 404 {
		t.Errorf("an unknown revision answered %d, want 404", code)
	}
}

func authToken(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	code, out := do(t, srv, http.MethodPost, appPath(logsAppName)+"/getAuthToken", nil)
	if code != 200 {
		t.Fatalf("getAuthToken: %d %v", code, out)
	}
	props, _ := out["properties"].(map[string]any)
	token := str(props["token"])
	if token == "" {
		t.Fatalf("getAuthToken carries no properties.token: %v", out)
	}
	return token
}

func TestGetAuthTokenAnswersAToken(t *testing.T) {
	srv, _, _, _ := runningLogsApp(t)
	if a, b := authToken(t, srv), authToken(t, srv); a != b {
		t.Errorf("getAuthToken answered %q then %q; a derived token is stable", a, b)
	}
}

// streamBase is the eventStreamEndpoint cut at /subscriptions/, exactly as
// az cuts it.
func streamBase(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, app := do(t, srv, http.MethodGet, appPath(logsAppName), nil)
	ep := str(app["properties"].(map[string]any)["eventStreamEndpoint"])
	i := strings.Index(ep, "/subscriptions/")
	if i < 0 {
		t.Fatalf("eventStreamEndpoint %q has no /subscriptions/", ep)
	}
	return ep[:i]
}

func getStream(t *testing.T, srv *httptest.Server, url, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func logstreamURL(t *testing.T, srv *httptest.Server, revision, replica, container, query string) string {
	return streamBase(t, srv) + "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg/containerApps/" +
		logsAppName + "/revisions/" + revision + "/replicas/" + replica + "/containers/" + container + "/logstream?" + query
}

func TestTheLogstreamAnswersTheReplicasOwnOutput(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	token := authToken(t, srv)
	names := runningReplicas(t, srv, revision)

	// az's own request: follow=false&output=json&tailLines=N.
	code, body := getStream(t, srv, logstreamURL(t, srv, revision, names[0], "main", "follow=false&output=json&tailLines=2"), token)
	if code != 200 {
		t.Fatalf("logstream: %d %s", code, body)
	}
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 2 {
		t.Fatalf("tailLines=2 gave %d lines: %q", len(lines), body)
	}
	for i, want := range []string{"zero two", "zero three"} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &doc); err != nil {
			t.Fatalf("line %d %q is not JSON, and az json.loads every line: %v", i, lines[i], err)
		}
		if str(doc["Log"]) != want {
			t.Errorf("line %d Log = %q, want %q", i, str(doc["Log"]), want)
		}
	}

	// --format text: the lines as written.
	if _, text := getStream(t, srv, logstreamURL(t, srv, revision, names[0], "main", "output=text&tailLines=5"), token); text != "zero one\nzero two\nzero three\n" {
		t.Errorf("output=text = %q", text)
	}
	// The other replica is its own container.
	if _, other := getStream(t, srv, logstreamURL(t, srv, revision, names[1], "main", "output=text"), token); other != "one only\n" {
		t.Errorf("replica %s = %q, want the second container's output", names[1], other)
	}
}

func TestTheLogstreamRefusesWithoutTheToken(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	names := runningReplicas(t, srv, revision)
	url := logstreamURL(t, srv, revision, names[0], "main", "output=text")
	if code, _ := getStream(t, srv, url, ""); code != 401 {
		t.Errorf("no token answered %d, want 401", code)
	}
	if code, _ := getStream(t, srv, url, "not-the-token"); code != 401 {
		t.Errorf("a wrong token answered %d, want 401", code)
	}
}

func TestTheLogstreamRefusesWhatItCannotServe(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	token := authToken(t, srv)
	names := runningReplicas(t, srv, revision)
	for name, url := range map[string]string{
		"an unknown container": logstreamURL(t, srv, revision, names[0], "nope", "output=text"),
		"an unknown replica":   logstreamURL(t, srv, revision, revision+"-9", "main", "output=text"),
		"an unknown revision":  logstreamURL(t, srv, logsAppName+"--nope", names[0], "main", "output=text"),
	} {
		if code, body := getStream(t, srv, url, token); code != 404 {
			t.Errorf("%s answered %d %s, want 404", name, code, body)
		}
	}
}

// --type system reads platform events, and Nimbus records none: it refuses
// by name rather than answering an empty stream that reads as "nothing
// happened".
func TestTheSystemEventStreamRefuses(t *testing.T) {
	srv, _, _, _ := runningLogsApp(t)
	token := authToken(t, srv)
	url := streamBase(t, srv) + "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg/containerApps/" + logsAppName + "/eventstream?output=json"
	code, body := getStream(t, srv, url, token)
	if code != 501 || !strings.Contains(body, "system") {
		t.Errorf("eventstream answered %d %q, want 501 naming system logs", code, body)
	}
}

// --follow: the tail, then every line the container writes afterwards,
// until the client goes. Measured with az 2.90.0 before: the stream
// answered the tail and closed, so az printed one line and exited while
// requests sent at +3, +5 and +7 seconds never appeared.
func TestTheLogstreamFollowSendsLinesWrittenAfterTheTail(t *testing.T) {
	srv, _, f, revision := runningLogsApp(t)
	token := authToken(t, srv)
	names := runningReplicas(t, srv, revision)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, done := followStream(t, ctx, srv,
		logstreamURL(t, srv, revision, names[0], "main", "follow=true&output=text&tailLines=1"), token)

	expectLine(t, lines, "zero three")
	f.AppendLog("ctr-web-0", "zero four\nzero five\n")
	expectLine(t, lines, "zero four")
	expectLine(t, lines, "zero five")
	// The same line again is new output, not a duplicate of the last.
	f.AppendLog("ctr-web-0", "zero five\n")
	expectLine(t, lines, "zero five")

	cancel()
	waitDone(t, done, "the stream did not end when the client went")
}

// A followed stream ends when the container goes, and when Nimbus begins
// to stop -- otherwise it would hold the HTTP server's shutdown.
func TestAFollowedLogstreamEndsWhenTheContainerOrNimbusStops(t *testing.T) {
	t.Run("container removed", func(t *testing.T) {
		srv, _, f, revision := runningLogsApp(t)
		token := authToken(t, srv)
		names := runningReplicas(t, srv, revision)
		lines, done := followStream(t, context.Background(), srv,
			logstreamURL(t, srv, revision, names[0], "main", "follow=true&output=text&tailLines=1"), token)
		expectLine(t, lines, "zero three")
		_ = f.Remove(context.Background(), "ctr-web-0")
		waitDone(t, done, "the stream outlived its container")
	})
	t.Run("nimbus stopping", func(t *testing.T) {
		srv, s, _, revision := runningLogsApp(t)
		token := authToken(t, srv)
		names := runningReplicas(t, srv, revision)
		lines, done := followStream(t, context.Background(), srv,
			logstreamURL(t, srv, revision, names[0], "main", "follow=true&output=text&tailLines=1"), token)
		expectLine(t, lines, "zero three")
		s.stopStreams()
		waitDone(t, done, "the stream outlived the start of Nimbus's shutdown")
	})
}

// A sidecar is listed in each replica's containers -- az matches --container
// against that list before it asks for the stream ("Could not find
// container", measured) -- and its stream is that replica's sidecar output.
func TestASidecarsLogsAreServed(t *testing.T) {
	srv, _, _, revision := runningLogsApp(t)
	token := authToken(t, srv)
	names := runningReplicas(t, srv, revision)
	_, out := do(t, srv, http.MethodGet, appPath(logsAppName)+"/revisions/"+revision+"/replicas/"+names[0]+"/", nil)
	var listed []string
	for _, c := range out["properties"].(map[string]any)["containers"].([]any) {
		listed = append(listed, str(c.(map[string]any)["name"]))
	}
	if strings.Join(listed, ",") != "main,side" {
		t.Errorf("replica containers = %q, want main,side", listed)
	}
	for i, want := range []string{"side zero\n", "side one\n"} {
		if code, body := getStream(t, srv, logstreamURL(t, srv, revision, names[i], "side", "output=text"), token); code != 200 || body != want {
			t.Errorf("replica %d sidecar stream = %d %q, want %q", i, code, body, want)
		}
	}
}

// followStream GETs a followed stream and hands each line to a channel;
// done closes when the response ends.
//
// A stream that never ends would hang the test until the binary's own
// timeout, because httptest.Server.Close waits for the handler. So the
// connections are dropped at cleanup -- registered after the server's
// Close, so it runs first -- and the headers have five seconds to arrive.
func followStream(t *testing.T, ctx context.Context, srv *httptest.Server, url, token string) (<-chan string, <-chan struct{}) {
	t.Helper()
	t.Cleanup(srv.CloseClientConnections)
	ctx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	headers := time.AfterFunc(5*time.Second, cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := srv.Client().Do(req)
	headers.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		t.Fatalf("follow: %d %s", res.StatusCode, b)
	}
	lines, done := make(chan string, 64), make(chan struct{})
	go func() {
		defer close(done)
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return lines, done
}

func expectLine(t *testing.T, lines <-chan string, want string) {
	t.Helper()
	select {
	case got := <-lines:
		if got != want {
			t.Fatalf("stream line = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no line %q within 5s", want)
	}
}

func waitDone(t *testing.T, done <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal(msg)
	}
}
