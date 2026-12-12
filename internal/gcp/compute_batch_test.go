package gcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// POST /batch/compute/v1.
//
// Measured with gcloud 592.0.0 on 2026-12-11, before: gcloud batches
// whenever one command makes two or more calls -- `instances list` over two
// zones, `firewall-rules delete fa fb`, `instances stop a b`, `instances
// create a b` -- and every one failed at once on "Nimbus does not emulate
// POST /batch/compute/v1 yet", having done nothing.

const batchPath = "/batch/compute/v1"

// gcloudPart is one part exactly as gcloud writes it: bare newlines, its
// own headers, and the caller's token nowhere in it.
func gcloudPart(n int, method, path, body string) string {
	return fmt.Sprintf(`Content-Type: application/http
MIME-Version: 1.0
Content-Transfer-Encoding: binary
Content-ID: <0b2a3f8a-d899-4830-b4a6-2a13fe1e66e9+%d>

%s %s HTTP/1.1
Content-Type: application/json
MIME-Version: 1.0
content-length: %d
user-agent: google-cloud-sdk
accept: application/json
X-Goog-Api-Version: 2026-09-01
Host: localhost:4703

%s`, n, method, path, len(body), body)
}

const gcloudBoundary = "===============6630976340692866502=="

func gcloudBatch(parts ...string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("--" + gcloudBoundary + "\n" + p)
	}
	b.WriteString("\n--" + gcloudBoundary + "--\n")
	return b.String()
}

func postBatch(s *Server, member, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, batchPath, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+member)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

type batchAnswer struct {
	id     string
	status int
	header http.Header
	body   string
}

// readBatch reads a batch response strictly: every part application/http
// holding a whole HTTP response whose Content-Length is its body's.
func readBatch(t *testing.T, rec *httptest.ResponseRecorder) []batchAnswer {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("batch answered %d: %s", rec.Code, rec.Body)
	}
	kind, params, err := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	if err != nil || kind != "multipart/mixed" {
		t.Fatalf("Content-Type %q, want multipart/mixed", rec.Header().Get("Content-Type"))
	}
	var out []batchAnswer
	mr := multipart.NewReader(rec.Body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Header.Get("Content-Type"); got != "application/http" {
			t.Errorf("part Content-Type %q, want application/http", got)
		}
		res, err := http.ReadResponse(bufio.NewReader(p), nil)
		if err != nil {
			t.Fatalf("a part is not an HTTP response: %v", err)
		}
		body, err := io.ReadAll(res.Body)
		if err != nil || res.ContentLength != int64(len(body)) {
			t.Errorf("a part says Content-Length %d and holds %d (%v)", res.ContentLength, len(body), err)
		}
		out = append(out, batchAnswer{p.Header.Get("Content-ID"), res.StatusCode, res.Header, string(body)})
	}
}

func gcloudType() string { return `multipart/mixed; boundary="` + gcloudBoundary + `"` }

// The command the bug was found with, and a filtered one: a list per
// scope, each part byte for byte what the same GET answers alone, in
// request order, under "response-" and the part's own Content-ID --
// Google's documented echo (the Cloud Storage and Gmail batch pages, read
// 2026-12-11), not the id exactly as sent.
func TestABatchAnswersEachPartAsItsOwnRequest(t *testing.T) {
	s := aFilteredProject(t)
	paths := []string{
		computeBase + "regions/us-east1/subnetworks?alt=json&maxResults=500",
		computeBase + "regions/us-central1/subnetworks?alt=json&filter=name+eq+%22.%2A%5Cbsub%5C-a%5Cb.%2A%22&maxResults=500",
		computeBase + "global/networks/net1?alt=json",
	}
	var parts []string
	for i, p := range paths {
		parts = append(parts, gcloudPart(i, "GET", p, ""))
	}
	got := readBatch(t, postBatch(s, "nimbus", gcloudType(), gcloudBatch(parts...)))
	if len(got) != len(paths) {
		t.Fatalf("%d parts answered, want %d", len(got), len(paths))
	}
	for i, p := range paths {
		single, _ := call(t, s, http.MethodGet, p, "")
		if got[i].status != single.Code || got[i].body != single.Body.String() {
			t.Errorf("part %d differs from GET %s:\n part %d %s\n get  %d %s", i, p, got[i].status, got[i].body, single.Code, single.Body)
		}
		if ct := got[i].header.Get("Content-Type"); ct != single.Header().Get("Content-Type") {
			t.Errorf("part %d Content-Type %q, want %q", i, ct, single.Header().Get("Content-Type"))
		}
		if want := fmt.Sprintf("<response-0b2a3f8a-d899-4830-b4a6-2a13fe1e66e9+%d>", i); got[i].id != want {
			t.Errorf("part %d Content-ID %q, want %q", i, got[i].id, want)
		}
	}
	if strings.Contains(got[1].body, "sub-b") {
		t.Errorf("a batched filter was ignored: %s", got[1].body)
	}
}

// `networks delete` of two names and `instances create` of two: writes run
// in the order sent, with their bodies, and one that fails answers its own
// error while the rest are served.
func TestABatchWritesAndAFailingPartFailsAlone(t *testing.T) {
	s := newTestServer(t)
	got := readBatch(t, postBatch(s, "nimbus", gcloudType(), gcloudBatch(
		gcloudPart(0, "POST", computeBase+"global/networks?alt=json", `{"name":"bn1","description":"a\n--b"}`),
		gcloudPart(1, "DELETE", computeBase+"global/networks/bn9?alt=json", ""),
		gcloudPart(2, "GET", computeBase+"global/networks/bn1?alt=json", ""),
		gcloudPart(3, "DELETE", computeBase+"global/networks/bn1?alt=json", ""),
		gcloudPart(4, "GET", computeBase+"global/networks/bn1?alt=json", ""),
	)))
	var codes []int
	for _, a := range got {
		codes = append(codes, a.status)
	}
	if fmt.Sprint(codes) != "[200 404 200 200 404]" {
		t.Errorf("parts answered %v, want create, missing, read, delete, gone", codes)
	}
	if !strings.Contains(got[1].body, "bn9") || !strings.Contains(got[2].body, `a\n--b`) {
		t.Errorf("the missing part answered %s\nand the read %s", got[1].body, got[2].body)
	}
}

// The parts are judged one by one as the batch's caller, whose token is on
// the OUTER request; a part naming its own overrides it, as documented.
// The batch itself needs no permission: until it was routed, --enforce-iam
// refused the whole of it as an unknown one.
func TestABatchIsAuthorizedPartByPart(t *testing.T) {
	s := newEnforcingServer(t, "")
	setBinding(t, s, "roles/compute.viewer", appMember)
	if rec := asMember(t, s, "nimbus", http.MethodPost, computeBase+"global/networks", `{"name":"n1"}`); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	own := strings.Replace(gcloudPart(2, "DELETE", computeBase+"global/networks/n1", ""),
		"accept:", "Authorization: Bearer nimbus\naccept:", 1)
	body := gcloudBatch(
		gcloudPart(0, "DELETE", computeBase+"global/networks/n1", ""),
		gcloudPart(1, "GET", computeBase+"global/networks", ""),
		own,
	)
	got := readBatch(t, postBatch(s, appMember, gcloudType(), body))
	if got[0].status != 403 || !strings.Contains(got[0].body, "compute.networks.delete") || !strings.Contains(got[0].body, appMember) {
		t.Errorf("a viewer's delete answered %d %s, want 403 naming both", got[0].status, got[0].body)
	}
	if got[1].status != 200 || !strings.Contains(got[1].body, `"n1"`) {
		t.Errorf("a viewer's list beside it answered %d %s", got[1].status, got[1].body)
	}
	if got[2].status != 200 {
		t.Errorf("a part with its own Authorization answered %d %s, want its caller's 200", got[2].status, got[2].body)
	}

	none := "serviceAccount:none@nimbus-local.iam.gserviceaccount.com"
	for _, a := range readBatch(t, postBatch(s, none, gcloudType(), gcloudBatch(
		gcloudPart(0, "GET", computeBase+"global/networks", ""), gcloudPart(1, "GET", computeBase+"zones", "")))) {
		if a.status != 403 {
			t.Errorf("a member with no role was answered %d %s", a.status, a.body)
		}
	}
}

// A batch that cannot be read is refused whole, and NOTHING in it runs: a
// half-run batch of deletes leaves a caller not knowing which happened. So
// each case puts a good delete first and checks its target survived.
func TestAMalformedBatchIsRefusedBeforeAnythingRuns(t *testing.T) {
	good := gcloudPart(0, "DELETE", computeBase+"global/networks/keep", "")
	get := gcloudPart(1, "GET", computeBase+"global/networks", "")
	for name, c := range map[string]struct{ contentType, body, says string }{
		"not multipart":         {"application/json", gcloudBatch(good), "multipart/mixed"},
		"another multipart":     {`multipart/form-data; boundary="` + gcloudBoundary + `"`, gcloudBatch(good), "multipart/mixed"},
		"no boundary":           {"multipart/mixed", gcloudBatch(good), "boundary"},
		"no parts":              {gcloudType(), "--" + gcloudBoundary + "--\n", "no parts"},
		"cut short":             {gcloudType(), strings.TrimSuffix(gcloudBatch(good, get), "--"+gcloudBoundary+"--\n"), "part 2"},
		"cut at the last line":  {gcloudType(), strings.TrimSuffix(gcloudBatch(good, get), "--\n"), "part 3"},
		"a part of JSON":        {gcloudType(), gcloudBatch(good, "Content-Type: application/json\n\n{}"), "application/http"},
		"no request line":       {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\n"), "part 2"},
		"one word":              {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\nGET\n\n"), "part 2"},
		"not HTTP":              {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\nGET /compute/v1 FTP/1.1\n\n"), "part 2"},
		"a bad header":          {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\nGET /compute/v1/projects/p HTTP/1.1\nnonsense\n\n"), "part 2"},
		"a short body":          {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\nPOST /compute/v1/projects/p/global/networks HTTP/1.1\nContent-Length: 99\n\n{}"), "Content-Length"},
		"a length of nonsense":  {gcloudType(), gcloudBatch(good, "Content-Type: application/http\n\nPOST /compute/v1/projects/p/global/networks HTTP/1.1\nContent-Length: -1\n\n{}"), "Content-Length"},
		"a full URL":            {gcloudType(), gcloudBatch(good, gcloudPart(1, "GET", "https://compute.googleapis.com/compute/v1/projects/p/zones", "")), "path"},
		"a host in the path":    {gcloudType(), gcloudBatch(good, gcloudPart(1, "GET", "//compute/v1/projects/p/zones", "")), "path"},
		"another API":           {gcloudType(), gcloudBatch(good, gcloudPart(1, "GET", "/storage/v1/b", "")), "/storage/v1/b"},
		"a batch in a batch":    {gcloudType(), gcloudBatch(good, gcloudPart(1, "POST", batchPath, "")), batchPath},
		"one part over the cap": {gcloudType(), gcloudBatch(append([]string{good}, strings.Split(strings.Repeat("\x00"+get, maxBatchParts), "\x00")[1:]...)...), "1000"},
		"one byte over 10 MB":   {gcloudType(), gcloudBatch(good) + strings.Repeat(" ", maxBatchBytes+1-len(gcloudBatch(good))), "10 MB"},
	} {
		s := newTestServer(t)
		must(t, s, http.MethodPost, computeBase+"global/networks", `{"name":"keep"}`)
		rec := postBatch(s, "nimbus", c.contentType, c.body)
		var doc struct{ Error struct{ Message string } }
		_ = json.Unmarshal(rec.Body.Bytes(), &doc)
		if rec.Code != http.StatusBadRequest || !strings.Contains(doc.Error.Message, c.says) {
			t.Errorf("%s: answered %d %.300s, want 400 saying %q", name, rec.Code, rec.Body, c.says)
		}
		if r, _ := call(t, s, http.MethodGet, computeBase+"global/networks/keep", ""); r.Code != 200 {
			t.Errorf("%s: the batch was refused and its first delete ran anyway", name)
		}
	}
}

// The largest batch gcloud sends is 1000 parts, and 10 MB is taken whole.
func TestABatchAtItsLimitsIsServed(t *testing.T) {
	s := newTestServer(t)
	parts := make([]string, maxBatchParts)
	for i := range parts {
		parts[i] = gcloudPart(i, "GET", computeBase+"global/networks", "")
	}
	if got := readBatch(t, postBatch(s, "nimbus", gcloudType(), gcloudBatch(parts...))); len(got) != maxBatchParts {
		t.Errorf("%d parts answered, want %d", len(got), maxBatchParts)
	}
	body := gcloudBatch(parts[0])
	if got := readBatch(t, postBatch(s, "nimbus", gcloudType(), body+strings.Repeat(" ", maxBatchBytes-len(body)))); len(got) != 1 {
		t.Errorf("a batch of exactly 10 MB answered %d parts", len(got))
	}
}

// What else the documented format allows: CRLF line ends, no Content-ID
// (then none comes back), one not in angle brackets, and a request line
// with no HTTP version, as Google's own example writes it.
func TestABatchTakesTheDocumentedVariations(t *testing.T) {
	s := newTestServer(t)
	body := strings.ReplaceAll("--b\nContent-Type: application/http\n\nGET "+computeBase+"global/networks\n\n"+
		"--b\nContent-Type: application/http; msgtype=request\nContent-ID: plain\n\nGET "+computeBase+"zones HTTP/1.1\n\n--b--\n", "\n", "\r\n")
	got := readBatch(t, postBatch(s, "nimbus", "multipart/mixed; boundary=b", body))
	if len(got) != 2 || got[0].status != 200 || got[1].status != 200 {
		t.Fatalf("answered %+v", got)
	}
	if got[0].id != "" || got[1].id != "response-plain" {
		t.Errorf("Content-IDs %q and %q, want none and response-plain", got[0].id, got[1].id)
	}
}

// The feed shows each part as the call it is, and the batch after them.
func TestABatchsPartsAreOnTheBus(t *testing.T) {
	s, bus := newEnforcingServerWithBus(t, "")
	readBatch(t, postBatch(s, "nimbus", gcloudType(), gcloudBatch(
		gcloudPart(0, "GET", computeBase+"zones", ""),
		gcloudPart(1, "DELETE", computeBase+"global/networks/gone", ""))))
	var lines []string
	for _, e := range bus.RecentEvents(10) {
		if e.Kind == "request" {
			lines = append(lines, fmt.Sprintf("%s %s %d", e.Method, e.Path, e.Status))
		}
	}
	want := []string{"GET " + computeBase + "zones 200", "DELETE " + computeBase + "global/networks/gone 404", "POST " + batchPath + " 200"}
	if strings.Join(lines, "; ") != strings.Join(want, "; ") {
		t.Errorf("the feed holds %v, want %v", lines, want)
	}
}

// `instances create a b` waits for both operations in one batch. Each wait
// is bounded, and the bound is the batch's rather than each part's, or a
// batch of N slow ones would hold the client N times as long.
func TestABatchOfWaitsIsBoundedOnce(t *testing.T) {
	old := waitOperationTimeout
	waitOperationTimeout = 300 * time.Millisecond
	defer func() { waitOperationTimeout = old }()
	s := newTestServer(t)
	var parts []string
	for i := 0; i < 5; i++ {
		op := s.newOperation("global", "insert", s.globalLink("networks", "n"))
		s.operations.mu.Lock()
		s.operations.byURL[op.SelfLink].Status = "RUNNING"
		s.operations.mu.Unlock()
		parts = append(parts, gcloudPart(i, "POST", computeBase+"global/operations/"+op.Name+"/wait", ""))
	}
	start := time.Now()
	got := readBatch(t, postBatch(s, "nimbus", gcloudType(), gcloudBatch(parts...)))
	if took := time.Since(start); took < waitOperationTimeout || took > 3*waitOperationTimeout {
		t.Errorf("five waits took %v, want about one timeout (%v)", took, waitOperationTimeout)
	}
	for _, a := range got {
		if a.status != 200 || !strings.Contains(a.body, "RUNNING") {
			t.Errorf("an unfinished wait answered %d %s", a.status, a.body)
		}
	}
}

// Only POST is a batch.
func TestOnlyAPostIsABatch(t *testing.T) {
	s := newTestServer(t)
	if rec, _ := call(t, s, http.MethodGet, batchPath, ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET %s answered %d, want 404", batchPath, rec.Code)
	}
}
