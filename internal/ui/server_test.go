package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

func newUI(t *testing.T) (*httptest.Server, *core.Store, *core.Bus) {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(store, bus, Info{Version: "test", Clouds: map[string]string{"azure": "https://localhost:4701"}}, nil, nil, nil, nil))
	t.Cleanup(srv.Close)
	return srv, store, bus
}

func seed(store *core.Store) {
	store.Put(&core.Resource{Cloud: "azure", ID: "/subscriptions/s/resourceGroups/rg", Type: "Microsoft.Resources/resourceGroups", Name: "rg", Backing: "state", Body: []byte(`{"name":"rg"}`)})
	store.Put(&core.Resource{Cloud: "azure", ID: "/subscriptions/s/resourceGroups/rg/providers/Microsoft.Network/virtualNetworks/v", Type: "Microsoft.Network/virtualNetworks", Name: "v", ParentID: "/subscriptions/s/resourceGroups/rg", Backing: "state", Body: []byte(`{"name":"v"}`)})
	store.Put(&core.Resource{Cloud: "aws", ID: "arn:aws:s3:::bucket", Type: "AWS::S3::Bucket", Name: "bucket", Backing: "state", Body: []byte(`{"name":"bucket"}`)})
}

func getJSON(t *testing.T, url string, into any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if into != nil && res.StatusCode < 300 {
		if err := json.NewDecoder(res.Body).Decode(into); err != nil {
			t.Fatalf("%s: decoding response: %v", url, err)
		}
	}
	return res.StatusCode
}

func TestInfoReportsEndpoints(t *testing.T) {
	srv, _, _ := newUI(t)
	var info Info
	if code := getJSON(t, srv.URL+"/api/info", &info); code != 200 {
		t.Fatalf("GET /api/info = %d", code)
	}
	if info.Version != "test" || info.Clouds["azure"] == "" {
		t.Errorf("info = %+v", info)
	}
}

func TestResourcesListAndCloudFilter(t *testing.T) {
	srv, store, _ := newUI(t)
	seed(store)

	var all []core.Resource
	if code := getJSON(t, srv.URL+"/api/resources", &all); code != 200 {
		t.Fatalf("GET /api/resources = %d", code)
	}
	if len(all) != 3 {
		t.Errorf("got %d resources, want 3", len(all))
	}

	var az []core.Resource
	getJSON(t, srv.URL+"/api/resources?cloud=azure", &az)
	if len(az) != 2 {
		t.Errorf("cloud=azure returned %d, want 2", len(az))
	}
	for _, r := range az {
		if r.Cloud != "azure" {
			t.Errorf("cloud filter leaked %s", r.Cloud)
		}
	}

	var none []core.Resource
	getJSON(t, srv.URL+"/api/resources?cloud=gcp", &none)
	if len(none) != 0 {
		t.Errorf("cloud=gcp returned %d, want 0", len(none))
	}
}

func TestResourceLookup(t *testing.T) {
	srv, store, _ := newUI(t)
	seed(store)

	var r core.Resource
	if code := getJSON(t, srv.URL+"/api/resource?id=/subscriptions/s/resourceGroups/rg", &r); code != 200 {
		t.Fatalf("GET /api/resource = %d", code)
	}
	if r.Name != "rg" {
		t.Errorf("name = %q", r.Name)
	}

	// IDs are case-insensitive here too: the inspector is reached from links
	// that may carry any casing.
	if code := getJSON(t, srv.URL+"/api/resource?id=/SUBSCRIPTIONS/s/RESOURCEGROUPS/rg", nil); code != 200 {
		t.Errorf("lookup with different casing = %d, want 200", code)
	}
	if code := getJSON(t, srv.URL+"/api/resource?id=/nope", nil); code != 404 {
		t.Errorf("missing resource = %d, want 404", code)
	}
	if code := getJSON(t, srv.URL+"/api/resource", nil); code != 404 {
		t.Errorf("no id parameter = %d, want 404", code)
	}
}

// The secrets saved beside a resource are for the cloud that has it.
func TestAResourcesSecretsAreNotShown(t *testing.T) {
	srv, store, _ := newUI(t)
	store.Put(&core.Resource{Cloud: "azure", ID: "/s/app", Name: "app", Secrets: map[string]string{"pw": "hunter2"}})
	for _, path := range []string{"/api/resources", "/api/resource?id=/s/app"} {
		var got any
		getJSON(t, srv.URL+path, &got)
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), "hunter2") || !strings.Contains(string(raw), "app") {
			t.Errorf("%s answers %s", path, raw)
		}
	}
}

func TestResetIsPostOnly(t *testing.T) {
	srv, store, _ := newUI(t)
	seed(store)

	if code := getJSON(t, srv.URL+"/api/reset", nil); code != 405 {
		t.Errorf("GET /api/reset = %d, want 405", code)
	}
	if len(store.List(nil)) != 3 {
		t.Error("a GET must not have reset anything")
	}

	res, err := http.Post(srv.URL+"/api/reset", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Errorf("POST /api/reset = %d", res.StatusCode)
	}
	if n := len(store.List(nil)); n != 0 {
		t.Errorf("%d resources survived the reset", n)
	}
}

// A browser that connects mid-apply must still see what already happened, so
// the stream replays history before it starts pushing live events.
func TestEventStreamReplaysHistoryThenStreamsLive(t *testing.T) {
	srv, store, bus := newUI(t)
	seed(store) // three create events are now in history

	req, _ := http.NewRequest("GET", srv.URL+"/api/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	type sseEvent struct {
		Kind       string `json:"kind"`
		Action     string `json:"action"`
		ResourceID string `json:"resourceId"`
	}
	events := make(chan sseEvent, 16)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var e sseEvent
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e) == nil {
				events <- e
			}
		}
	}()

	// The first message must be the first historical event, not a live one.
	select {
	case e := <-events:
		if e.Action != "create" || e.ResourceID != "/subscriptions/s/resourceGroups/rg" {
			t.Errorf("first streamed event = %+v, want the first create from history", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no history replayed on connect")
	}

	// Drain the rest of the history, then prove live events arrive.
	for i := 0; i < 2; i++ {
		select {
		case <-events:
		case <-time.After(3 * time.Second):
			t.Fatal("history was truncated")
		}
	}

	bus.Publish(core.Event{Kind: "resource", Action: "delete", ResourceID: "/live"})
	select {
	case e := <-events:
		if e.ResourceID != "/live" || e.Action != "delete" {
			t.Errorf("live event = %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("live event never arrived")
	}
}

// The web app is embedded, so it must be served without a build step or a CDN.
func TestStaticAppIsEmbedded(t *testing.T) {
	srv, _, _ := newUI(t)
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 512)
		n, _ := res.Body.Read(body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("GET %s = %d", path, res.StatusCode)
		}
		if n == 0 {
			t.Errorf("GET %s served an empty file", path)
		}
	}
}

// The visualizer is ES modules with no build step, so nothing resolves
// imports before a browser does. A typo in a module path is a blank page at
// runtime and nothing at all at compile time -- so the import graph is walked
// here, from index.html's entry point outwards, and every file it reaches must
// really be served.
func TestEveryModuleImportResolves(t *testing.T) {
	srv, _, _ := newUI(t)

	get := func(path string) string {
		t.Helper()
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("GET %s = %d", path, res.StatusCode)
		}
		return string(body)
	}

	index := get("/")
	entry := regexp.MustCompile(`<script type="module" src="([^"]+)"`).FindStringSubmatch(index)
	if entry == nil {
		t.Fatal("index.html does not load a module entry point")
	}

	// Relative specifiers only: the visualizer has no CDN and no bare
	// package names, which is the rule this also enforces.
	// Both the import statement and import() for what is loaded only when it
	// is needed.
	imports := regexp.MustCompile(`(?m)(?:^\s*(?:import|export)[^"']*from\s*|\bimport\(\s*|\bnew Worker\(new URL\(\s*)["']([^"']+)["']`)
	seen := map[string]bool{}
	var walk func(file string)
	walk = func(file string) {
		if seen[file] {
			return
		}
		seen[file] = true
		src := get("/" + file)
		for _, m := range imports.FindAllStringSubmatch(src, -1) {
			spec := m[1]
			if !strings.HasPrefix(spec, "./") {
				t.Errorf("%s imports %q: only relative paths are allowed, no CDN and no bare specifiers", file, spec)
				continue
			}
			walk(strings.TrimPrefix(spec, "./"))
		}
	}
	walk(entry[1])

	// Every module that is there is used by one that is. A view that is taken
	// out (docs/VIEWS.md) takes its files and its library with it.
	for _, pattern := range []string{"static/*.js", "static/vendor/*.js"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if name := strings.TrimPrefix(filepath.ToSlash(f), "static/"); !seen[name] {
				t.Errorf("the walk never reached %s: nothing imports it", name)
			}
		}
	}
	if len(seen) < 5 {
		t.Errorf("walked only %d modules (%v); the app should be split into more than that", len(seen), seen)
	}
	// fixture.json is fetched by api.js rather than imported, so the walk
	// never reaches it, but ?fixture is broken without it.
	if get("/fixture.json") == "" {
		t.Error("fixture.json is not served")
	}
}

// fakeSecrets stands in for the Key Vault data plane.
type fakeSecrets struct{ reads int }

func (f *fakeSecrets) ListVaultObjects(vault string) []SecretInfo {
	if vault != "kv1" {
		return nil
	}
	// A vault holds three kinds of thing, and only a secret has a value the
	// reveal endpoint could ever return.
	return []SecretInfo{
		{Kind: "secret", Name: "db-password", Version: "abc", Versions: 2, Enabled: true, Updated: time.Now()},
		{Kind: "key", Name: "signing-key", Version: "def", Versions: 1, ContentType: "RSA", Enabled: true, Updated: time.Now()},
		{Kind: "certificate", Name: "web", Version: "ghi", Versions: 1, Enabled: true, Updated: time.Now()},
	}
}

func (f *fakeSecrets) ReadSecret(vault, name string) (string, bool) {
	f.reads++
	if vault != "kv1" || name != "db-password" {
		return "", false
	}
	return "s3cret", true
}

// The secret list must carry no values: it is fetched whenever a vault is
// selected, so anything in it is on screen without being asked for. The value
// has its own endpoint, which is what the reveal button calls.
func TestSecretRoutesListNamesAndRevealOnDemand(t *testing.T) {
	bus := core.NewBus(10)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	secrets := &fakeSecrets{}
	srv := httptest.NewServer(Handler(store, bus, Info{Version: "test"}, nil, secrets, nil, nil))
	t.Cleanup(srv.Close)

	res, err := http.Get(srv.URL + "/api/keyvault/secrets?vault=kv1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw := make([]byte, 4096)
	n, _ := res.Body.Read(raw)
	listed := string(raw[:n])
	if !strings.Contains(listed, "db-password") {
		t.Fatalf("secret list = %s", listed)
	}
	if strings.Contains(listed, "s3cret") {
		t.Error("the secret list leaked a value")
	}
	if secrets.reads != 0 {
		t.Errorf("listing read %d values; it must read none", secrets.reads)
	}

	res2, err := http.Get(srv.URL + "/api/keyvault/secret?vault=kv1&name=db-password")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	var got map[string]string
	if err := json.NewDecoder(res2.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got["value"] != "s3cret" {
		t.Errorf("reveal returned %v", got)
	}
	if res2.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("a revealed secret must not be cacheable: %q", res2.Header.Get("Cache-Control"))
	}

	res3, _ := http.Get(srv.URL + "/api/keyvault/secret?vault=kv1&name=nope")
	if res3 != nil {
		res3.Body.Close()
		if res3.StatusCode != 404 {
			t.Errorf("unknown secret = %d", res3.StatusCode)
		}
	}
}

// Without a secret browser the endpoints simply are not there, rather than
// answering with an empty list that looks like an empty vault.
func TestSecretRoutesAbsentWithoutABrowser(t *testing.T) {
	srv, _, _ := newUI(t)
	res, err := http.Get(srv.URL + "/api/keyvault/secrets?vault=kv1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 404 {
		t.Errorf("secrets endpoint = %d with no browser, want 404", res.StatusCode)
	}
}

// The timeline fetches runs as summaries first, then one run with its events
// -- so the picker does not pull every event the journal holds.
func TestRunsAreListedAsSummariesAndFetchedWithEvents(t *testing.T) {
	srv, _, bus := newUI(t)
	now := time.Now().UTC()
	for i, e := range []core.Event{
		{Kind: "request", Action: "call", Method: "GET", Path: "/x", Status: 200},
		{Kind: "resource", Action: "create", Cloud: "azure", ResourceID: "/id/rg", ResourceType: "Microsoft.Resources/resourceGroups", Name: "rg"},
		{Kind: "resource", Action: "create", Cloud: "azure", ResourceID: "/id/v", ResourceType: "Microsoft.Network/virtualNetworks", Name: "v", ParentID: "/id/rg"},
	} {
		e.Time = now.Add(time.Duration(i) * time.Second)
		bus.Publish(e)
	}

	var runs []core.Run
	if code := getJSON(t, srv.URL+"/api/runs", &runs); code != 200 {
		t.Fatalf("GET /api/runs = %d", code)
	}
	if len(runs) != 1 {
		t.Fatalf("listed %d runs, want 1", len(runs))
	}
	if runs[0].Steps != 2 || runs[0].Created != 2 || runs[0].Requests != 1 {
		t.Errorf("summary = %+v", runs[0])
	}
	if runs[0].Events != nil {
		t.Error("the list must not carry every run's events")
	}

	var run core.Run
	if code := getJSON(t, srv.URL+"/api/run?id="+url.QueryEscape(runs[0].ID), &run); code != 200 {
		t.Fatalf("GET /api/run = %d", code)
	}
	if len(run.Events) != 3 {
		t.Fatalf("the run carries %d events, want 3", len(run.Events))
	}
	// Replay rebuilds the graph from these alone, so each one has to name a
	// resource fully: no second lookup is possible for something since
	// deleted.
	last := run.Events[2]
	if last.ResourceID == "" || last.ResourceType == "" || last.Name == "" || last.ParentID == "" {
		t.Errorf("a resource event is missing what a card needs to be drawn: %+v", last)
	}

	if code := getJSON(t, srv.URL+"/api/run?id=nope", nil); code != 404 {
		t.Errorf("GET /api/run for an unknown id = %d, want 404", code)
	}
}

// The activity feed after a restart.
//
// A browser connecting to /api/events was seeded from the bus's in-memory
// ring, which a new process starts empty -- so the feed said nothing had
// ever happened, while the timeline beside it replayed the whole history
// from the journal. This is the same restart the timeline already survived:
// a fresh bus and store, reading the journal the previous process wrote.
func TestTheFeedIsPopulatedAfterARestart(t *testing.T) {
	dir := t.TempDir()

	// First process: three resources created, then a snapshot of what
	// survived -- which is what startup writes and which must NOT reach
	// the feed.
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	j, err := core.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	bus.SetJournal(j)
	seed(store)
	j.AppendSnapshot(store.List(func(*core.Resource) bool { return true }))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	// Second process: a new bus with an empty ring, the same journal.
	fresh := core.NewBus(100)
	freshStore, err := core.NewStore(fresh, "")
	if err != nil {
		t.Fatal(err)
	}
	j2, err := core.OpenJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j2.Close()
	fresh.SetJournal(j2)

	srv := httptest.NewServer(Handler(freshStore, fresh,
		Info{Version: "test", Clouds: map[string]string{}}, nil, nil, nil, nil))
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/api/events", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	type sseEvent struct {
		Kind       string `json:"kind"`
		ResourceID string `json:"resourceId"`
	}
	var seen []sseEvent
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() && len(seen) < 3 {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e sseEvent
		if json.Unmarshal([]byte(line), &e) == nil {
			seen = append(seen, e)
		}
	}

	if len(seen) != 3 {
		t.Fatalf("the feed replayed %d events after a restart, want the 3 creates", len(seen))
	}
	for _, e := range seen {
		if e.Kind == "snapshot" {
			t.Errorf("a snapshot reached the feed: %+v", e)
		}
	}
}

// kube-system's pods are in the store and in nobody's way: not listed, not in
// the feed, not a run, unless the page asks for them.
func TestSystemObjectsAreLeftOutUnlessAskedFor(t *testing.T) {
	srv, store, _ := newUI(t)
	seed(store)
	time.Sleep(30 * time.Millisecond)
	store.Put(&core.Resource{Cloud: "azure", ID: "/c/kubernetes/pods/kube-system/coredns", Type: "Nimbus.Kubernetes/pods", Name: "coredns", Body: []byte(`{}`), System: true})
	// The run goes on after the pod came, and by enough that every clock says so.
	time.Sleep(30 * time.Millisecond)
	store.Put(&core.Resource{Cloud: "aws", ID: "arn:aws:s3:::bucket", Type: "AWS::S3::Bucket", Name: "bucket", Backing: "state", Body: []byte(`{"name":"bucket","v":2}`)})

	names := func(query string) (out []string) {
		var list []core.Resource
		getJSON(t, srv.URL+"/api/resources"+query, &list)
		for _, r := range list {
			out = append(out, r.Name)
		}
		return out
	}
	if got := names(""); len(got) != 3 {
		t.Errorf("resources = %v, want the three that somebody made", got)
	}
	if got := names("?system=1"); len(got) != 4 {
		t.Errorf("with system=1, resources = %v, want coredns too", got)
	}
	if got := names("?cloud=azure"); len(got) != 2 {
		t.Errorf("azure resources = %v, want two", got)
	}

	feed := func(query string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events"+query, nil)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		go func() {
			time.Sleep(100 * time.Millisecond)
			store.Put(&core.Resource{ID: "/c/kubernetes/pods/kube-system/live" + query, Type: "Nimbus.Kubernetes/pods", Name: "live-pod", Body: []byte(`{}`), System: true})
		}()
		body, _ := io.ReadAll(res.Body)
		return string(body)
	}
	if got := feed(""); strings.Contains(got, "coredns") || strings.Contains(got, "live-pod") || !strings.Contains(got, "bucket") {
		t.Errorf("the feed should hold the bucket and no system pod: %s", got)
	}
	if got := feed("?system=1"); !strings.Contains(got, "coredns") || !strings.Contains(got, "live-pod") {
		t.Errorf("with system=1 the feed should hold both system pods: %s", got)
	}

	var runs []core.Run
	getJSON(t, srv.URL+"/api/runs", &runs)
	if len(runs) != 1 || runs[0].Created != 3 {
		t.Fatalf("runs = %+v, want one that created three", runs)
	}
	var plain, full core.Run
	getJSON(t, srv.URL+"/api/run?id="+runs[0].ID, &plain)
	getJSON(t, srv.URL+"/api/run?system=1&id="+runs[0].ID, &full)
	if len(plain.Events) != 4 || len(full.Events) != 5 {
		t.Errorf("replayed %d events and %d with the system ones, want 4 and 5", len(plain.Events), len(full.Events))
	}
}
