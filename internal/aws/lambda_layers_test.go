package aws

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Lambda layers.
//
// The path version is 2018-10-31, where a function is 2015-03-31: Lambda
// versions its paths per operation. Bodies replayed from aws-cli
// 1.40.33 and the aws provider 5.100.0.

const layersPath = "/2018-10-31/layers"

// layerZip builds a layer-shaped archive: files under `python/`, which is
// where the AWS Python base image's runtime looks -- measured, its
// sys.path begins /var/task, /opt/python/lib/pythonX.Y/site-packages,
// /opt/python.
func layerZip(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func publishLayer(t *testing.T, s *Server, name string, files map[string]string) map[string]any {
	t.Helper()
	rec, doc := lambdaCall(t, s, http.MethodPost, layersPath+"/"+name+"/versions",
		`{"Description":"shared code","CompatibleRuntimes":["python3.12"],`+
			`"Content":{"ZipFile":"`+layerZip(t, files)+`"}}`)
	// 201, like a function's create and unlike most of this API.
	if rec.Code != 201 {
		t.Fatalf("publishing %s: %d %s", name, rec.Code, rec.Body)
	}
	return doc
}

func TestPublishingALayerAllocatesTheNextVersion(t *testing.T) {
	s, _ := newLambdaTestServer(t)

	first := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})
	if first["Version"] != 1.0 {
		t.Errorf("the first version is %v, want 1", first["Version"])
	}
	// Two ARNs, and they are different resources in a policy: the LAYER
	// and the VERSION.
	wantLayer := "arn:aws:lambda:us-east-1:000000000000:layer:shared"
	if first["LayerArn"] != wantLayer {
		t.Errorf("LayerArn = %v", first["LayerArn"])
	}
	if first["LayerVersionArn"] != wantLayer+":1" {
		t.Errorf("LayerVersionArn = %v", first["LayerVersionArn"])
	}
	content, _ := first["Content"].(map[string]any)
	if content == nil || content["CodeSha256"] == "" || content["CodeSize"] == nil {
		t.Errorf("Content carries no digest or size: %v", first["Content"])
	}

	second := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 2\n"})
	if second["Version"] != 2.0 {
		t.Fatalf("the second version is %v, want 2", second["Version"])
	}

	// A different NAME starts again at 1: a version number is per layer.
	other := publishLayer(t, s, "other", map[string]string{"python/o.py": ""})
	if other["Version"] != 1.0 {
		t.Errorf("a different layer's first version is %v, want 1", other["Version"])
	}
}

// The archive is Nimbus's own bookkeeping and must never travel. A
// megabyte of base64 in every list response would also be a surprising
// thing to meet in the activity feed.
func TestALayerResponseDoesNotCarryTheArchive(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})

	for _, path := range []string{
		layersPath,
		layersPath + "/shared/versions",
		layersPath + "/shared/versions/1",
		layersPath + "?Arn=arn:aws:lambda:us-east-1:000000000000:layer:shared:1",
	} {
		rec, _ := lambdaCall(t, s, http.MethodGet, path, "")
		if rec.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "nimbusZip") {
			t.Errorf("GET %s leaks the archive:\n%s", path, rec.Body)
		}
	}
}

func TestALayersVersionsAndNamesAreListed(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	publishLayer(t, s, "shared", map[string]string{"python/b.py": ""})

	_, doc := lambdaCall(t, s, http.MethodGet, layersPath+"/shared/versions", "")
	versions, _ := doc["LayerVersions"].([]any)
	if len(versions) != 2 {
		t.Fatalf("LayerVersions = %v", doc)
	}
	// NEWEST first, which is what real Lambda answers and the opposite of
	// how they are stored.
	if versions[0].(map[string]any)["Version"] != 2.0 {
		t.Errorf("the list is not newest-first: %v", versions)
	}

	// A NAME is not stored: the listing is derived from the versions, so
	// it carries one entry per name with its latest version.
	_, doc = lambdaCall(t, s, http.MethodGet, layersPath, "")
	layers, _ := doc["Layers"].([]any)
	if len(layers) != 1 {
		t.Fatalf("Layers = %v", doc)
	}
	entry := layers[0].(map[string]any)
	if entry["LayerName"] != "shared" {
		t.Errorf("LayerName = %v", entry["LayerName"])
	}
	latest, _ := entry["LatestMatchingVersion"].(map[string]any)
	if latest == nil || latest["Version"] != 2.0 {
		t.Errorf("LatestMatchingVersion = %v", entry["LatestMatchingVersion"])
	}
}

// A name whose every version is gone simply stops existing, as it does in
// AWS -- and deleting a version that is not there SUCCEEDS, which is what
// makes a destroy idempotent.
func TestDeletingEveryVersionRemovesTheLayer(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})

	rec, _ := lambdaCall(t, s, http.MethodDelete, layersPath+"/shared/versions/1", "")
	if rec.Code != 204 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	rec, _ = lambdaCall(t, s, http.MethodDelete, layersPath+"/shared/versions/1", "")
	if rec.Code != 204 {
		t.Errorf("deleting an absent version gave %d, want 204", rec.Code)
	}
	rec, _ = lambdaCall(t, s, http.MethodGet, layersPath+"/shared/versions/1", "")
	if rec.Code != 404 {
		t.Errorf("a deleted version reads %d, want 404", rec.Code)
	}
	_, doc := lambdaCall(t, s, http.MethodGet, layersPath, "")
	if layers, _ := doc["Layers"].([]any); len(layers) != 0 {
		t.Errorf("the layer is still listed: %v", doc)
	}
}

// A missing layer must say ResourceNotFoundException: that is the one the
// provider is written to tolerate, and the exception type has to be named
// in the HEADER as well as the body or different SDK versions find
// neither.
func TestAMissingLayerVersionIsResourceNotFound(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	rec, doc := lambdaCall(t, s, http.MethodGet, layersPath+"/absent/versions/7", "")
	if rec.Code != 404 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if doc["__type"] != "ResourceNotFoundException" {
		t.Errorf("__type = %v", doc["__type"])
	}
	if got := rec.Header().Get("x-amzn-ErrorType"); !strings.Contains(got, "ResourceNotFoundException") {
		t.Errorf("x-amzn-ErrorType = %q", got)
	}
}

// --- what a FUNCTION does with them -------------------------------------

// The create takes bare ARNs and the read answers OBJECTS. Two shapes for
// one field, which the provider depends on: it flattens the objects back
// to ARNs and compares them against its configuration, so echoing the
// input shape would make every plan after a clean apply want to change
// `layers`.
func TestAFunctionReportsItsLayersAsObjects(t *testing.T) {
	s, f := newLambdaTestServer(t)
	lv := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})
	arn := lv["LayerVersionArn"].(string)

	rec, doc := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+arn+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	layers, _ := doc["Layers"].([]any)
	if len(layers) != 1 {
		t.Fatalf("Layers = %v", doc["Layers"])
	}
	entry := layers[0].(map[string]any)
	if entry["Arn"] != arn {
		t.Errorf("Arn = %v, want %s", entry["Arn"], arn)
	}
	if entry["CodeSize"] == nil {
		t.Errorf("the entry carries no CodeSize: %v", entry)
	}

	waitForRun(t, f, "writer")

	// And on the read the provider actually refreshes from.
	_, cfg := lambdaCall(t, s, http.MethodGet,
		"/2015-03-31/functions/writer/configuration", "")
	if list, _ := cfg["Layers"].([]any); len(list) != 1 {
		t.Errorf("the configuration read reports %v", cfg["Layers"])
	}
}

// A function with no layers must omit the field. An empty array echoed
// back is not the same as absent -- the azurerm additionalCapabilities
// lesson, one cloud over: the provider would flatten it into a `layers`
// block its configuration does not have.
func TestAFunctionWithNoLayersOmitsTheField(t *testing.T) {
	s, f := newLambdaTestServer(t)
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"plain","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), `"Layers"`) {
		t.Errorf("a function with no layers reports the field:\n%s", rec.Body)
	}
	// The create unpacks in a BACKGROUND goroutine, so a test that
	// returns now races t.TempDir's cleanup -- which fails the test with
	// "directory not empty" and names neither the goroutine nor the
	// reason.
	waitForRun(t, f, "plain")
}

// Naming a layer that does not exist must fail the CREATE, not leave a
// function in Failed with the reason only in its StateReason -- which the
// client would have to poll for and which no provider reports well.
func TestCreatingAFunctionWithAnUnknownLayerFails(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	rec, doc := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["arn:aws:lambda:us-east-1:000000000000:layer:absent:1"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 404 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if doc["__type"] != "ResourceNotFoundException" {
		t.Errorf("__type = %v", doc["__type"])
	}
	// And nothing was created.
	if rec2, _ := lambdaCall(t, s, http.MethodGet, "/2015-03-31/functions/writer", ""); rec2.Code != 404 {
		t.Errorf("a function was left behind: %d", rec2.Code)
	}
}

// A short `name:version` reference is what the API documents and what a
// hand-written call sends, beside the full ARN the provider sends.
func TestALayerIsReferencedByARNOrByNameAndVersion(t *testing.T) {
	s, f := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"shorthand","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["shared:1"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("a name:version reference was refused: %d %s", rec.Code, rec.Body)
	}

	// A reference naming no version at all is refused saying so, rather
	// than being read as "the latest" -- there is no such form in the
	// API, and guessing would silently pin a function to whichever
	// version happened to exist.
	rec, _ = lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"vague","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["shared"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 400 {
		t.Errorf("a reference with no version gave %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "names no version") {
		t.Errorf("the refusal does not say what is wrong:\n%s", rec.Body)
	}
	waitForRun(t, f, "shorthand")
}

// --- what the CONTAINER gets --------------------------------------------

// The merged tree is mounted at /opt, read-only, and that is the whole of
// the feature: the AWS base image already has /opt/python on sys.path, so
// nothing else has to be arranged.
func TestALayeredFunctionMountsOptReadOnly(t *testing.T) {
	s, f := newLambdaTestServer(t)
	lv := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+lv["LayerVersionArn"].(string)+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	opts := waitForRun(t, f, "writer")
	if opts.VolumesRO["/opt"] != "" {
		t.Fatal("the destination is the key, not the value")
	}
	var mountedAt string
	for host, dest := range opts.VolumesRO {
		if dest == "/opt" {
			mountedAt = host
		}
	}
	if mountedAt == "" {
		t.Fatalf("nothing is mounted at /opt: %v", opts.VolumesRO)
	}
	if len(opts.Volumes) != 0 {
		t.Errorf("something is mounted WRITABLE: %v", opts.Volumes)
	}
	// And the bytes are really there, merged under python/ where the
	// runtime looks.
	body, err := os.ReadFile(filepath.Join(mountedAt, "python", "greeting.py"))
	if err != nil {
		t.Fatalf("the layer's file is not in the tree: %v", err)
	}
	if string(body) != "x = 1\n" {
		t.Errorf("the layer's file holds %q", body)
	}
}

// A function with no layers mounts NOTHING at /opt. The base image has
// its own /opt, and shadowing it with an empty directory would be a
// change nobody asked for.
func TestAFunctionWithNoLayersMountsNothingAtOpt(t *testing.T) {
	s, f := newLambdaTestServer(t)
	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"plain","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	opts := waitForRun(t, f, "plain")
	for host, dest := range opts.VolumesRO {
		if dest == "/opt" {
			t.Errorf("%s is mounted at /opt for a function with no layers", host)
		}
	}
}

// Later layers OVERWRITE earlier ones, because /opt is one path and there
// is one tree. The order is the order the function listed them in.
func TestLayersMergeInOrderWithLaterWinning(t *testing.T) {
	s, f := newLambdaTestServer(t)
	first := publishLayer(t, s, "base", map[string]string{
		"python/shared.py": "WHICH = 'base'\n",
		"python/only.py":   "ONLY = 1\n",
	})
	second := publishLayer(t, s, "over", map[string]string{
		"python/shared.py": "WHICH = 'over'\n",
	})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+first["LayerVersionArn"].(string)+
			`","`+second["LayerVersionArn"].(string)+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	opts := waitForRun(t, f, "writer")
	var dir string
	for host, dest := range opts.VolumesRO {
		if dest == "/opt" {
			dir = host
		}
	}
	if dir == "" {
		t.Fatal("nothing is mounted at /opt")
	}
	shared, err := os.ReadFile(filepath.Join(dir, "python", "shared.py"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shared), "'over'") {
		t.Errorf("the later layer did not win: %q", shared)
	}
	// And the first layer's own file SURVIVES: the tree is a merge, not a
	// replacement, which is what makes several layers mean anything.
	if _, err := os.Stat(filepath.Join(dir, "python", "only.py")); err != nil {
		t.Errorf("the earlier layer's own file is gone: %v", err)
	}
}

// A restart has to rebuild the tree, because the mount is a START-TIME
// flag. Without it a function whose configuration still named its layers
// would run without them, with nothing erroring -- the quietest kind of
// failure this project keeps meeting.
func TestUpdatingAFunctionKeepsItsLayersMounted(t *testing.T) {
	s, f := newLambdaTestServer(t)
	lv := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+lv["LayerVersionArn"].(string)+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	waitForRun(t, f, "writer")

	// A handler change is what forces the restart.
	rec, _ = lambdaCall(t, s, http.MethodPut,
		"/2015-03-31/functions/writer/configuration", `{"Handler":"app.other"}`)
	if rec.Code != 200 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	opts := waitForArgs(t, f, "writer", "app.other")
	var found bool
	for _, dest := range opts.VolumesRO {
		if dest == "/opt" {
			found = true
		}
	}
	if !found {
		t.Errorf("the restarted container lost /opt: %v", opts.VolumesRO)
	}
}

// Narrowing the layer set must REMOVE what the dropped layer put there.
//
// The merged tree is emptied once before the first archive, and that
// "once" is load-bearing in both directions: emptying per archive would
// leave only the last layer, and never emptying would leave a file from
// a layer the configuration no longer names -- a handler importing a
// module nobody deployed any more, which is the kind of thing that works
// locally for weeks.
func TestDroppingALayerRemovesItsFilesFromTheTree(t *testing.T) {
	s, f := newLambdaTestServer(t)
	first := publishLayer(t, s, "base", map[string]string{"python/gone.py": "GONE = 1\n"})
	second := publishLayer(t, s, "keep", map[string]string{"python/kept.py": "KEPT = 1\n"})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+first["LayerVersionArn"].(string)+
			`","`+second["LayerVersionArn"].(string)+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	dir := optDirOf(t, waitForRun(t, f, "writer"))
	if _, err := os.Stat(filepath.Join(dir, "python", "gone.py")); err != nil {
		t.Fatalf("the first layer was never unpacked: %v", err)
	}

	// Now only the second layer.
	rec, _ = lambdaCall(t, s, http.MethodPut,
		"/2015-03-31/functions/writer/configuration",
		`{"Handler":"app.narrowed","Layers":["`+second["LayerVersionArn"].(string)+`"]}`)
	if rec.Code != 200 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	dir = optDirOf(t, waitForArgs(t, f, "writer", "app.narrowed"))
	if _, err := os.Stat(filepath.Join(dir, "python", "gone.py")); err == nil {
		t.Error("the dropped layer's file is still in the tree")
	}
	if _, err := os.Stat(filepath.Join(dir, "python", "kept.py")); err != nil {
		t.Errorf("the kept layer's file went with it: %v", err)
	}
}

// Removing every layer is sent as an EMPTY array, which is not the same
// as the field being absent: present-and-empty means "no layers any
// more" and must unmount /opt.
func TestClearingTheLayersUnmountsOpt(t *testing.T) {
	s, f := newLambdaTestServer(t)
	lv := publishLayer(t, s, "shared", map[string]string{"python/greeting.py": "x = 1\n"})

	rec, _ := lambdaCall(t, s, http.MethodPost, "/2015-03-31/functions",
		`{"FunctionName":"writer","Runtime":"python3.12","Role":"arn:aws:iam::000000000000:role/r",`+
			`"Handler":"app.handler","Layers":["`+lv["LayerVersionArn"].(string)+`"],`+
			`"Code":{"ZipFile":"`+pyZip(t)+`"}}`)
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	waitForRun(t, f, "writer")

	rec, doc := lambdaCall(t, s, http.MethodPut,
		"/2015-03-31/functions/writer/configuration",
		`{"Handler":"app.cleared","Layers":[]}`)
	if rec.Code != 200 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if _, present := doc["Layers"]; present {
		t.Errorf("Layers is still reported after being cleared: %v", doc["Layers"])
	}
	opts := waitForArgs(t, f, "writer", "app.cleared")
	for host, dest := range opts.VolumesRO {
		if dest == "/opt" {
			t.Errorf("%s is still mounted at /opt after the layers were cleared", host)
		}
	}
}

// --- helpers ------------------------------------------------------------

// optDirOf is the host directory mounted at /opt, or a failure naming
// what was mounted instead.
func optDirOf(t *testing.T, opts docker.RunOptions) string {
	t.Helper()
	for host, dest := range opts.VolumesRO {
		if dest == "/opt" {
			return host
		}
	}
	t.Fatalf("nothing is mounted at /opt: %v", opts.VolumesRO)
	return ""
}

// waitForRun returns the RunOptions the fake was given for a function's
// container. The create starts it in a background goroutine, so this
// waits for the state rather than arriving before it.
func waitForRun(t *testing.T, f *docker.Fake, fn string) docker.RunOptions {
	t.Helper()
	return waitForArgs(t, f, fn, "")
}

// waitForArgs waits for a container whose first argument is `handler`, so
// a test can tell a RESTART from the original start -- otherwise it reads
// the configuration of the container that is about to be replaced.
func waitForArgs(t *testing.T, f *docker.Fake, fn, handler string) docker.RunOptions {
	t.Helper()
	for i := 0; i < 400; i++ {
		for _, c := range f.Containers() {
			if !strings.Contains(c.Name, fn) {
				continue
			}
			// The LAST run, not the first: a restart reuses the name, so
			// the first-match answer describes the container that was
			// replaced and an assertion about the new one would read the
			// old one's mounts and pass.
			opts, ok := f.LastRunOptionsFor(c.Name)
			if !ok {
				continue
			}
			if handler == "" || (len(opts.Args) > 0 && opts.Args[0] == handler) {
				return opts
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no container for %s with handler %q was started", fn, handler)
	return docker.RunOptions{}
}

// --- a layer version's resource policy ----------------------------------

// The policy exists because a client READS IT BACK: an
// `aws_lambda_layer_version_permission` stores the statement and
// compares it on every refresh, so a 404 where one was just written is a
// permanent diff. What it cannot do here is let a second account in,
// because there is only one -- recorded and not enforced, and said so
// where somebody will read it.
func TestALayerVersionsPolicyRoundTrips(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	policyPath := layersPath + "/shared/versions/1/policy"

	// Nothing set is ResourceNotFoundException, the one the provider is
	// written to tolerate.
	rec, doc := lambdaCall(t, s, http.MethodGet, policyPath, "")
	if rec.Code != 404 || doc["__type"] != "ResourceNotFoundException" {
		t.Fatalf("no policy gave %d %v", rec.Code, doc)
	}

	rec, doc = lambdaCall(t, s, http.MethodPost, policyPath,
		`{"StatementId":"share","Action":"lambda:GetLayerVersion","Principal":"111122223333"}`)
	if rec.Code != 201 {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	// The statement comes back as a JSON STRING, not a nested object --
	// the same shape a function's policy has, and what clients parse.
	stmt, _ := doc["Statement"].(string)
	if !strings.Contains(stmt, `"Sid":"share"`) {
		t.Errorf("Statement = %v", doc["Statement"])
	}
	if doc["RevisionId"] == nil {
		t.Error("no RevisionId on the add")
	}

	rec, doc = lambdaCall(t, s, http.MethodGet, policyPath, "")
	if rec.Code != 200 {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	policy, _ := doc["Policy"].(string)
	if !strings.Contains(policy, "111122223333") || !strings.Contains(policy, "2012-10-17") {
		t.Errorf("Policy = %v", doc["Policy"])
	}

	// Removing the last statement removes the whole policy, so a later
	// read is the exception a client tolerates rather than an empty
	// statement list it has to interpret.
	rec, _ = lambdaCall(t, s, http.MethodDelete, policyPath+"/share", "")
	if rec.Code != 204 {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	rec, _ = lambdaCall(t, s, http.MethodGet, policyPath, "")
	if rec.Code != 404 {
		t.Errorf("the policy survived its last statement: %d", rec.Code)
	}
	// Idempotent.
	rec, _ = lambdaCall(t, s, http.MethodDelete, policyPath+"/share", "")
	if rec.Code != 204 {
		t.Errorf("a second remove gave %d, want 204", rec.Code)
	}
}

// `*` means "any account", which real Lambda allows only with an
// OrganizationId. Refused by name rather than quietly accepted, because
// a layer shared with the world by accident is the one mistake this API
// can make.
func TestSharingALayerWithEveryoneNeedsAnOrganization(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	policyPath := layersPath + "/shared/versions/1/policy"

	rec, _ := lambdaCall(t, s, http.MethodPost, policyPath,
		`{"StatementId":"all","Action":"lambda:GetLayerVersion","Principal":"*"}`)
	if rec.Code != 400 {
		t.Fatalf("a bare `*` principal gave %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "OrganizationId") {
		t.Errorf("the refusal does not say what is missing:\n%s", rec.Body)
	}
	// With one, it is allowed, and the condition is recorded.
	rec, doc := lambdaCall(t, s, http.MethodPost, policyPath,
		`{"StatementId":"org","Action":"lambda:GetLayerVersion","Principal":"*",`+
			`"OrganizationId":"o-abc123"}`)
	if rec.Code != 201 {
		t.Fatalf("with an organization: %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(str(doc["Statement"]), "o-abc123") {
		t.Errorf("the organization is not in the statement: %v", doc["Statement"])
	}
}

// Two statements with one name cannot both be removed by name, so a
// duplicate Sid is refused as real Lambda refuses it.
func TestADuplicateStatementIdIsRefused(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	policyPath := layersPath + "/shared/versions/1/policy"
	body := `{"StatementId":"share","Action":"lambda:GetLayerVersion","Principal":"111122223333"}`

	if rec, _ := lambdaCall(t, s, http.MethodPost, policyPath, body); rec.Code != 201 {
		t.Fatalf("first add: %d", rec.Code)
	}
	rec, _ := lambdaCall(t, s, http.MethodPost, policyPath, body)
	if rec.Code != 409 {
		t.Errorf("a duplicate Sid gave %d, want 409: %s", rec.Code, rec.Body)
	}
}

// A policy goes with its version. A name reused later must not inherit
// the previous version's sharing -- the same rule a DynamoDB stream's
// records follow when its table goes.
func TestAPolicyDiesWithItsLayerVersion(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	policyPath := layersPath + "/shared/versions/1/policy"
	lambdaCall(t, s, http.MethodPost, policyPath,
		`{"StatementId":"share","Action":"lambda:GetLayerVersion","Principal":"111122223333"}`)

	if rec, _ := lambdaCall(t, s, http.MethodDelete, layersPath+"/shared/versions/1", ""); rec.Code != 204 {
		t.Fatal("delete failed")
	}
	// A new version 1 under the same name, published fresh.
	publishLayer(t, s, "shared", map[string]string{"python/a.py": ""})
	rec, _ := lambdaCall(t, s, http.MethodGet, policyPath, "")
	if rec.Code != 404 {
		t.Errorf("a reused version inherited the old policy: %d %s", rec.Code, rec.Body)
	}
}
