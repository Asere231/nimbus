package gcp

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

const up = "/upload/storage/v1/b/b/o?uploadType=media&name="

// bucket makes b with settings, and put uploads an object whole.
func bucket(t *testing.T, s *Server, settings string) {
	t.Helper()
	if settings != "" {
		settings = "," + settings
	}
	if code, body := gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"b"`+settings+`}`); code != 200 {
		t.Fatalf("creating the bucket: %d %s", code, body)
	}
}

func put(t *testing.T, s *Server, name, body string) map[string]any {
	t.Helper()
	return must(t, s, "POST", up+name, body)
}

func content(t *testing.T, s *Server, name string) string {
	t.Helper()
	code, body := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o/"+name+"?alt=media", "")
	if code != 200 {
		return fmt.Sprint(code)
	}
	return body
}

// Every precondition, on every request that takes one. They were ignored, so
// an upload that must only create overwrote what was there.
func TestPreconditionsDecide(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	const obj = "/storage/v1/b/b/o/a"
	gen := str(put(t, s, "a", "first")["generation"])
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", up + "a&ifGenerationMatch=0", "x", 412},
		{"POST", up + "a&ifGenerationMatch=999", "x", 412},
		{"POST", up + "new&ifGenerationMatch=5", "x", 412},
		{"POST", up + "new&ifGenerationNotMatch=0", "x", 412},
		{"POST", up + "a&ifMetagenerationMatch=7", "x", 412},
		{"POST", up + "a&ifGenerationMatch=banana", "x", 400},
		{"DELETE", obj + "?ifGenerationMatch=999", "", 412},
		{"DELETE", obj + "?ifMetagenerationMatch=9", "", 412},
		{"PATCH", obj + "?ifMetagenerationMatch=9", `{"metadata":{"k":"v"}}`, 412},
		{"GET", obj + "?ifGenerationMatch=999", "", 412},
		{"GET", obj + "?alt=media&ifGenerationNotMatch=" + gen, "", 304},
		{"GET", obj + "?ifMetagenerationNotMatch=1", "", 304},
		{"GET", obj + "?ifMetagenerationNotMatch=2", "", 200},
		{"POST", "/storage/v1/b/b/o/a/compose?ifGenerationMatch=0", `{"sourceObjects":[{"name":"a"}]}`, 412},
		{"POST", "/upload/storage/v1/b/b/o?uploadType=resumable&name=a&ifGenerationMatch=0", "{}", 412},
		{"PATCH", "/storage/v1/b/b?ifMetagenerationMatch=9", `{"labels":{"a":"b"}}`, 412},
		{"GET", "/storage/v1/b/b?ifMetagenerationNotMatch=1", "", 304},
		{"DELETE", "/storage/v1/b/b?ifMetagenerationMatch=9", "", 412},
	} {
		if code, body := gcpAs(t, s, "", c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, code, body, c.want)
		}
	}
	if got := content(t, s, "a"); got != "first" {
		t.Errorf("a refused write wrote: %q", got)
	}
	if code, _ := gcpAs(t, s, "", "POST", up+"a&ifGenerationMatch="+gen, "second"); code != 200 {
		t.Errorf("the generation that is there: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "POST", up+"c&ifGenerationMatch=0", "x"); code != 200 {
		t.Errorf("0 with nothing there: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/none", ""); code != 404 {
		t.Errorf("deleting what is not there: %d", code)
	}
}

// Two uploads that may only create: one of them does.
func TestOneCreatorWins(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	for round := 0; round < 20; round++ {
		var wg sync.WaitGroup
		var mu sync.Mutex
		won := 0
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if code, _ := gcpAs(t, s, "", "POST", up+fmt.Sprint("r", round)+"&ifGenerationMatch=0", "x"); code == 200 {
					mu.Lock()
					won++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if won != 1 {
			t.Fatalf("round %d: %d uploads created the object", round, won)
		}
	}
}

func TestHeldObjectsStay(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, `"softDeletePolicy":{"retentionDurationSeconds":"0"}`)
	for _, hold := range []string{"temporaryHold", "eventBasedHold"} {
		put(t, s, hold, "kept")
		must(t, s, "PATCH", "/storage/v1/b/b/o/"+hold, `{"`+hold+`":true}`)
		if code, body := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/"+hold, ""); code != 403 || !strings.Contains(body, "objectUnderActiveHold") {
			t.Errorf("deleting under %s: %d %s", hold, code, body)
		}
		if code, _ := gcpAs(t, s, "", "POST", up+hold, "new"); code != 403 {
			t.Errorf("overwriting under %s: %d", hold, code)
		}
		must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":true}}`)
		if code, _ := gcpAs(t, s, "", "POST", up+hold, "new"); code != 403 {
			t.Errorf("archiving under %s: %d", hold, code)
		}
		must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":false}}`)
		if got := content(t, s, hold); got != "kept" {
			t.Errorf("%s: the object now holds %q", hold, got)
		}
		must(t, s, "PATCH", "/storage/v1/b/b/o/"+hold, `{"`+hold+`":false}`)
		if code, body := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/"+hold, ""); code != 204 {
			t.Errorf("deleting after %s: %d %s", hold, code, body)
		}
	}
	must(t, s, "PATCH", "/storage/v1/b/b", `{"defaultEventBasedHold":true}`)
	if put(t, s, "d", "x")["eventBasedHold"] != true {
		t.Error("the bucket's default hold was not placed")
	}
}

func TestRetentionPolicy(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, `"retentionPolicy":{"retentionPeriod":3600}`)
	doc := put(t, s, "a", "x")
	created, _ := time.Parse(time.RFC3339, str(doc["timeCreated"]))
	if until, _ := time.Parse(time.RFC3339, str(doc["retentionExpirationTime"])); !until.Equal(created.Add(time.Hour)) {
		t.Errorf("retained until %v, created %v", until, created)
	}
	if code, body := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/a", ""); code != 403 || !strings.Contains(body, "retentionPolicyNotMet") {
		t.Errorf("deleting too early: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, "", "POST", up+"a", "y"); code != 403 {
		t.Errorf("overwriting too early: %d", code)
	}
	b, _, _ := s.rulesOf("b")
	_, meta, _ := s.objects.get("b", "a")
	if aerr := b.mayRemove(meta, created.Add(time.Hour+time.Second)); aerr != nil {
		t.Errorf("once it has been met: %v", aerr.Message)
	}
	// An event-based hold starts the period again when it is let go.
	must(t, s, "PATCH", "/storage/v1/b/b/o/a", `{"eventBasedHold":true}`)
	if held := must(t, s, "GET", "/storage/v1/b/b/o/a", ""); held["retentionExpirationTime"] != nil {
		t.Errorf("a held object has no date yet: %v", held["retentionExpirationTime"])
	}
	time.Sleep(5 * time.Millisecond)
	after := must(t, s, "PATCH", "/storage/v1/b/b/o/a", `{"eventBasedHold":false}`)
	if until, _ := time.Parse(time.RFC3339, str(after["retentionExpirationTime"])); !until.After(created.Add(time.Hour)) {
		t.Errorf("released, it is retained until %v", until)
	}
	for k := range after {
		if strings.HasPrefix(k, "nimbus") {
			t.Errorf("the object shows %s", k)
		}
	}

	// Versions: the live one may be archived, and neither may be deleted.
	must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":true}}`)
	old := str(must(t, s, "GET", "/storage/v1/b/b/o/a", "")["generation"])
	if code, body := gcpAs(t, s, "", "POST", up+"a", "y"); code != 200 {
		t.Errorf("a new version over a retained one: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/a?generation="+old, ""); code != 403 {
		t.Errorf("deleting the retained version: %d", code)
	}
}

func TestALockedRetentionPolicyOnlyGrows(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	lock := func(meta string) (int, string) {
		return gcpAs(t, s, "", "POST", "/storage/v1/b/b/lockRetentionPolicy"+meta, "")
	}
	if code, _ := lock(""); code != 400 {
		t.Errorf("locking without saying what was read: %d", code)
	}
	if code, _ := lock("?ifMetagenerationMatch=1"); code != 400 {
		t.Errorf("locking no policy: %d", code)
	}
	must(t, s, "PATCH", "/storage/v1/b/b", `{"retentionPolicy":{"retentionPeriod":"100"}}`)
	if code, _ := lock(""); code != 400 {
		t.Errorf("locking a policy without saying what was read: %d", code)
	}
	if code, _ := lock("?ifMetagenerationMatch=1"); code != 412 {
		t.Errorf("locking what has changed since: %d", code)
	}
	if code, body := lock("?ifMetagenerationMatch=2"); code != 200 || !strings.Contains(body, `"isLocked":true`) {
		t.Fatalf("locking: %d %s", code, body)
	}
	for _, c := range []struct {
		body string
		want int
	}{{`{"retentionPolicy":null}`, 403}, {`{"retentionPolicy":{"retentionPeriod":"99"}}`, 403}, {`{"retentionPolicy":{"retentionPeriod":"200"}}`, 200}, {`{"labels":{"a":"b"}}`, 200}} {
		if code, body := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", c.body); code != c.want {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	if doc := must(t, s, "GET", "/storage/v1/b/b", ""); mapOf(doc["retentionPolicy"])["retentionPeriod"] != "200" || mapOf(doc["retentionPolicy"])["isLocked"] != true {
		t.Errorf("the policy is now %v", doc["retentionPolicy"])
	}
}

func TestObjectRetention(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	put(t, s, "a", "x")
	later := func(h int) string {
		return time.Now().Add(time.Duration(h) * time.Hour).UTC().Format(time.RFC3339)
	}
	ret := func(mode string, hours int) string {
		return `{"retention":{"mode":"` + mode + `","retainUntilTime":"` + later(hours) + `"}}`
	}
	if code, _ := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b/o/a", ret("Unlocked", 2)); code != 400 {
		t.Errorf("in a bucket without object retention: %d", code)
	}
	must(t, s, "POST", "/storage/v1/b?enableObjectRetention=true", `{"name":"lock"}`)
	must(t, s, "POST", "/upload/storage/v1/b/lock/o?uploadType=media&name=a", "x")
	const obj = "/storage/v1/b/lock/o/a"
	for i, c := range []struct {
		query, body string
		want        int
	}{
		{"", `{"retention":{"mode":"Unlocked"}}`, 400},
		{"", ret("Forever", 2), 400},
		{"", ret("Unlocked", -2), 400},
		{"", ret("Unlocked", 5), 200},
		{"", `{"eventBasedHold":true}`, 400},
		{"", ret("Unlocked", 2), 403},
		{"", `{"retention":null}`, 403},
		{"", ret("Unlocked", 6), 200},
		{"?overrideUnlockedRetention=true", ret("Unlocked", 2), 200},
		{"", ret("Locked", 6), 403},
		{"?overrideUnlockedRetention=true", ret("Locked", 6), 200},
		{"?overrideUnlockedRetention=true", ret("Locked", 5), 403},
		{"?overrideUnlockedRetention=true", `{"retention":null}`, 403},
		{"", ret("Locked", 9), 200},
	} {
		if code, body := gcpAs(t, s, "", "PATCH", obj+c.query, c.body); code != c.want {
			t.Errorf("step %d, %s: %d %s, want %d", i, c.body, code, body, c.want)
		}
	}
	if code, _ := gcpAs(t, s, "", "DELETE", obj, ""); code != 403 {
		t.Errorf("deleting it: %d", code)
	}
}

func TestSoftDelete(t *testing.T) {
	dir := t.TempDir()
	s := persistentGCP(t, dir)
	bucket(t, s, "")
	gen := str(put(t, s, "a", "first")["generation"])
	put(t, s, "a", "second") // the first is soft-deleted
	must(t, s, "DELETE", "/storage/v1/b/b/o/a", "")
	if got := content(t, s, "a"); got != "404" {
		t.Errorf("a deleted object reads %q", got)
	}
	if code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o/a?generation="+gen, ""); code != 404 {
		t.Errorf("by its generation: %d", code)
	}
	if list := must(t, s, "GET", "/storage/v1/b/b/o?versions=true", ""); list["items"] != nil {
		t.Errorf("listed among the versions: %v", list["items"])
	}
	s = persistentGCP(t, dir) // and a restart keeps them
	list := must(t, s, "GET", "/storage/v1/b/b/o?softDeleted=true", "")
	if items, _ := list["items"].([]any); len(items) != 2 || mapOf(items[0])["hardDeleteTime"] == nil {
		t.Fatalf("the soft-deleted are %v", list["items"])
	}
	if doc := must(t, s, "GET", "/storage/v1/b/b/o/a?softDeleted=true&generation="+gen, ""); doc["softDeleteTime"] == nil {
		t.Errorf("one of them reads %v", doc)
	}
	if code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b/b/o/a/restore", ""); code != 400 {
		t.Errorf("restoring no generation: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b/b/o/a/restore?generation=77", ""); code != 404 {
		t.Errorf("restoring one that never was: %d", code)
	}
	back := must(t, s, "POST", "/storage/v1/b/b/o/a/restore?generation="+gen, "")
	if back["generation"] == gen || back["softDeleteTime"] != nil || back["hardDeleteTime"] != nil || content(t, s, "a") != "first" {
		t.Errorf("restored: %v, %q", back, content(t, s, "a"))
	}
	s.objects.purge(time.Now().Add(6 * day))
	if n := len(s.objects.generations("b", true)); n != 2 {
		t.Errorf("after six days %d are left", n)
	}
	s.objects.purge(time.Now().Add(8 * day))
	if n := len(s.objects.generations("b", true)); n != 0 || content(t, s, "a") != "first" {
		t.Errorf("after eight days %d are left, and the live one reads %q", n, content(t, s, "a"))
	}
	must(t, s, "PATCH", "/storage/v1/b/b", `{"softDeletePolicy":{"retentionDurationSeconds":"0"}}`)
	must(t, s, "DELETE", "/storage/v1/b/b/o/a", "")
	if n := len(s.objects.generations("b", true)); n != 0 {
		t.Errorf("with the policy off, %d kept", n)
	}
	if code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o?softDeleted=true", ""); code != 400 {
		t.Errorf("listing them with no policy: %d", code)
	}
	// A bucket that holds only soft-deleted objects is empty, and takes them
	// with it.
	must(t, s, "PATCH", "/storage/v1/b/b", `{"softDeletePolicy":null}`)
	put(t, s, "z", "x")
	must(t, s, "DELETE", "/storage/v1/b/b/o/z", "")
	if code, body := gcpAs(t, s, "", "DELETE", "/storage/v1/b/b", ""); code != 204 {
		t.Errorf("deleting the bucket: %d %s", code, body)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "gcs", "b", "*")); len(files) != 0 {
		t.Errorf("left on disk: %v", files)
	}
}

func persistentGCP(t *testing.T, dir string) *Server {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: base, DataDir: dir}, store, bus)
	f := docker.NewFakeFor(t)
	f.Unavailable = true
	s.UseDocker(f)
	return s
}

func TestASettingThatMeansNothingIsRefused(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	for _, bad := range []string{
		`{"storageClass":"FAST"}`, `{"retentionPolicy":{"retentionPeriod":"0"}}`, `{"retentionPolicy":{"retentionPeriod":"3155760000"}}`,
		`{"softDeletePolicy":{"retentionDurationSeconds":"60"}}`, `{"softDeletePolicy":{"retentionDurationSeconds":"7776000"}}`,
		`{"iamConfiguration":{"publicAccessPrevention":"maybe"}}`,
	} {
		if code, body := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
		if code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b", `{"name":"c",`+bad[1:]); code != 400 {
			t.Errorf("creating with %s: %d", bad, code)
		}
	}
	doc := must(t, s, "GET", "/storage/v1/b/b", "")
	if mapOf(doc["softDeletePolicy"])["retentionDurationSeconds"] != "604800" || mapOf(doc["iamConfiguration"])["publicAccessPrevention"] != "inherited" {
		t.Errorf("a new bucket reads %v", doc)
	}
	// An object takes its bucket's class.
	must(t, s, "PATCH", "/storage/v1/b/b", `{"storageClass":"NEARLINE"}`)
	if c := put(t, s, "a", "x")["storageClass"]; c != "NEARLINE" {
		t.Errorf("the object's class is %v", c)
	}
}

// A patch merges and a put replaces; what is the service's to say stays.
func TestPatchMergesAndPutReplaces(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, `"labels":{"a":"1","b":"2"},"website":{"mainPageSuffix":"i.html"}`)
	doc := must(t, s, "PATCH", "/storage/v1/b/b", `{"labels":{"a":null,"c":"3"},"location":"EU","generation":"9"}`)
	if l := mapOf(doc["labels"]); l["a"] != nil || l["b"] != "2" || l["c"] != "3" || doc["location"] != "US" || doc["website"] == nil {
		t.Errorf("patched: %v", doc)
	}
	doc = must(t, s, "PUT", "/storage/v1/b/b", `{"labels":{"d":"4"}}`)
	if l := mapOf(doc["labels"]); len(l) != 1 || doc["website"] != nil || doc["name"] != "b" || doc["storageClass"] != "STANDARD" {
		t.Errorf("replaced: %v", doc)
	}
	put(t, s, "o", "x")
	must(t, s, "PATCH", "/storage/v1/b/b/o/o", `{"metadata":{"a":"1","b":"2"},"cacheControl":"no-store"}`)
	obj := must(t, s, "PATCH", "/storage/v1/b/b/o/o", `{"metadata":{"a":null,"c":"3"},"size":"999","timeDeleted":"2020-01-01T00:00:00Z","storageClass":"ARCHIVE"}`)
	if m := mapOf(obj["metadata"]); m["a"] != nil || m["b"] != "2" || m["c"] != "3" || obj["size"] != "1" || obj["cacheControl"] != "no-store" || obj["storageClass"] != "STANDARD" || obj["metageneration"] != "3" {
		t.Errorf("patched: %v", obj)
	}
	if got := content(t, s, "o"); got != "x" {
		t.Errorf("a client archived it by writing timeDeleted: %s", got)
	}
	obj = must(t, s, "PUT", "/storage/v1/b/b/o/o", `{"contentType":"text/plain"}`)
	if obj["metadata"] != nil || obj["cacheControl"] != nil || obj["contentType"] != "text/plain" || obj["storageClass"] != "STANDARD" {
		t.Errorf("replaced: %v", obj)
	}
}

// --- downloads --------------------------------------------------------------

func fetch(t *testing.T, s *Server, name string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "/storage/v1/b/b/o/"+name+"?alt=media", nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

func TestARangeIsThatRange(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	put(t, s, "r", "0123456789")
	put(t, s, "empty", "")
	for _, c := range []struct {
		name, ask string
		status    int
		body, at  string
	}{
		{"r", "bytes=2-4", 206, "234", "bytes 2-4/10"},
		{"r", "bytes=7-", 206, "789", "bytes 7-9/10"},
		{"r", "bytes=-3", 206, "789", "bytes 7-9/10"},
		{"r", "bytes=-30", 206, "0123456789", "bytes 0-9/10"},
		{"r", "bytes=8-99", 206, "89", "bytes 8-9/10"},
		{"r", "bytes=0-0", 206, "0", "bytes 0-0/10"},
		{"r", "bytes=10-", 416, "", "bytes */10"},
		{"r", "bytes=-0", 416, "", "bytes */10"},
		{"empty", "bytes=0-", 416, "", "bytes */0"},
		{"r", "bytes=5-2", 200, "0123456789", ""},
		{"r", "bytes=a-b", 200, "0123456789", ""},
		{"r", "bytes=1-x", 200, "0123456789", ""},
		{"r", "bytes=-x", 200, "0123456789", ""},
		{"r", "lines=1-2", 200, "0123456789", ""},
		{"r", "bytes=0-1,3-4", 200, "0123456789", ""},
		{"r", "", 200, "0123456789", ""},
	} {
		rec := fetch(t, s, c.name, "Range", c.ask)
		if rec.Code != c.status || rec.Header().Get("Content-Range") != c.at || rec.Code < 400 && rec.Body.String() != c.body {
			t.Errorf("%s %q: %d %q %q", c.name, c.ask, rec.Code, rec.Header().Get("Content-Range"), rec.Body)
		}
		if rec.Code < 400 && rec.Header().Get("Content-Length") != fmt.Sprint(len(c.body)) {
			t.Errorf("%s %q: Content-Length %s", c.name, c.ask, rec.Header().Get("Content-Length"))
		}
	}
}

func TestADownloadCarriesWhatWasSaidOfTheObject(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	var z bytes.Buffer
	zw := gzip.NewWriter(&z)
	_, _ = zw.Write([]byte("plain text"))
	zw.Close()
	put(t, s, "a", z.String())
	must(t, s, "PATCH", "/storage/v1/b/b/o/a", `{"contentEncoding":"gzip","contentDisposition":"attachment","contentLanguage":"en","metadata":{"owner":"me"}}`)
	rec := fetch(t, s, "a", "Accept-Encoding", "gzip")
	if rec.Body.String() != z.String() || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("Content-Disposition") != "attachment" ||
		rec.Header().Get("Content-Language") != "en" || rec.Header().Get("X-Goog-Meta-Owner") != "me" || rec.Header().Get("Last-Modified") == "" {
		t.Errorf("as stored: %v", rec.Header())
	}
	if rec := fetch(t, s, "a", "Range", "bytes=0-1"); rec.Code != 200 || rec.Body.String() != "plain text" || rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("to a client that takes no gzip: %d %q %v", rec.Code, rec.Body, rec.Header())
	}
	must(t, s, "PATCH", "/storage/v1/b/b/o/a", `{"cacheControl":"no-transform"}`)
	if rec := fetch(t, s, "a"); rec.Body.String() != z.String() {
		t.Error("no-transform was transformed")
	}
	put(t, s, "p", "xy")
	must(t, s, "POST", "/storage/v1/b/b/o/c/compose", `{"sourceObjects":[{"name":"p"}]}`)
	if h := fetch(t, s, "c").Header().Get("X-Goog-Hash"); strings.Contains(h, "md5") || !strings.HasPrefix(h, "crc32c=") {
		t.Errorf("a composed object's hashes: %q", h)
	}
	if h := fetch(t, s, "p").Header().Get("X-Goog-Hash"); !strings.Contains(h, "md5=") {
		t.Errorf("an uploaded object's hashes: %q", h)
	}
	etag := fetch(t, s, "p").Header().Get("ETag")
	for _, c := range []struct {
		header, value string
		want          int
	}{{"If-None-Match", etag, 304}, {"If-None-Match", `"` + etag + `"`, 304}, {"If-None-Match", "other", 200}, {"If-Match", etag, 200}, {"If-Match", "other", 412}, {"If-Match", "*", 200}} {
		if rec := fetch(t, s, "p", c.header, c.value); rec.Code != c.want {
			t.Errorf("%s: %s: %d", c.header, c.value, rec.Code)
		}
	}
}

// --- uploads ----------------------------------------------------------------

func TestAResumableUploadSurvivesALostAnswer(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	start := func(query string) string {
		r := httptest.NewRequest("POST", "/upload/storage/v1/b/b/o?uploadType=resumable&name=big"+query, strings.NewReader("{}"))
		r.Host = "host.docker.internal:4703"
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		loc := rec.Header().Get("Location")
		if rec.Code != 200 || !strings.HasPrefix(loc, "http://host.docker.internal:4703/") {
			t.Fatalf("starting: %d %q", rec.Code, loc)
		}
		return strings.TrimPrefix(loc, "http://host.docker.internal:4703")
	}
	chunk := func(at, method, span, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, at, strings.NewReader(body))
		if span != "" {
			r.Header.Set("Content-Range", span)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec
	}
	at := start("")
	for i, c := range []struct {
		span, body string
		status     int
		held       string
	}{
		{"bytes */10", "", 308, ""},
		{"bytes 0-4/10", "01234", 308, "bytes=0-4"},
		{"bytes 0-4/10", "01234", 308, "bytes=0-4"},
		{"bytes 3-6/*", "3456", 308, "bytes=0-6"},
		{"bytes */10", "", 308, "bytes=0-6"},
		{"bytes 8-9/10", "89", 400, ""},
		{"bytes 7-9/10", "7", 400, ""},
		{"bytes 7-9/8", "789", 400, ""},
		{"bytes 9-7/10", "789", 400, ""},
		{"bites", "789", 400, ""},
		{"bytes 7-9/x", "789", 400, ""},
		{"bytes */-1", "", 400, ""},
		{"bytes x-9/10", "789", 400, ""},
		{"bytes 7-9/1000000000", "789", 413, ""},
		{"bytes */10", "", 308, "bytes=0-6"},
		{"bytes 7-9/10", "789", 200, ""},
		{"bytes */10", "", 200, ""},
	} {
		if rec := chunk(at, "PUT", c.span, c.body); rec.Code != c.status || rec.Header().Get("Range") != c.held {
			t.Errorf("step %d %s: %d %q %s", i, c.span, rec.Code, rec.Header().Get("Range"), rec.Body)
		}
	}
	if got := content(t, s, "big"); got != "0123456789" {
		t.Errorf("the object is %q", got)
	}
	if items, _ := must(t, s, "GET", "/storage/v1/b/b/o?softDeleted=true", "")["items"].([]any); len(items) != 0 {
		t.Error("asking again stored it again")
	}
	if rec := chunk(start(""), "PUT", "", "whole"); rec.Code != 200 || content(t, s, "big") != "whole" {
		t.Errorf("in one go: %d", rec.Code)
	}
	at = start("")
	if rec := chunk(at, "PUT", "bytes */0", ""); rec.Code != 200 || content(t, s, "big") != "" {
		t.Errorf("an empty object: %d", rec.Code)
	}
	at = start("")
	if rec := chunk(at, "DELETE", "", ""); rec.Code != 499 {
		t.Errorf("cancelling: %d", rec.Code)
	}
	if rec := chunk(at, "PUT", "", "x"); rec.Code != 404 {
		t.Errorf("after cancelling: %d", rec.Code)
	}
	// What was asked at the start is still asked at the end.
	gen := str(must(t, s, "GET", "/storage/v1/b/b/o/big", "")["generation"])
	at = start("&ifGenerationMatch=" + gen)
	put(t, s, "big", "somebody else's")
	if rec := chunk(at, "PUT", "", "mine"); rec.Code != 412 || content(t, s, "big") != "somebody else's" {
		t.Errorf("after somebody else wrote: %d", rec.Code)
	}
	if rec := chunk(strings.Replace(start(""), "/b/b/", "/b/other/", 1), "PUT", "", "x"); rec.Code != 404 {
		t.Errorf("another bucket's session: %d", rec.Code)
	}
}

func TestAnUploadIsWhatTheClientSent(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	multi := func(query, meta, body string) (int, string) {
		raw := "--x\r\nContent-Type: application/json\r\n\r\n" + meta + "\r\n--x\r\nContent-Type: text/plain\r\n\r\n" + body + "\r\n--x--\r\n"
		r := httptest.NewRequest("POST", "/upload/storage/v1/b/b/o?uploadType=multipart"+query, strings.NewReader(raw))
		r.Header.Set("Content-Type", "multipart/related; boundary=x")
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec.Code, rec.Body.String()
	}
	if code, body := multi("&name=q", `{"name":"m","md5Hash":"XUFAKrxLKna5cZ2REBfFkg==","crc32c":"mnG7TA=="}`, "hello"); code != 200 || !strings.Contains(body, `"name":"q"`) {
		t.Errorf("with the right digests: %d %s", code, body)
	}
	for _, bad := range []string{`{"name":"z","md5Hash":"AAAA"}`, `{"name":"z","crc32c":"AAAA"}`, `not json`, `{"name":"z","storageClass":"FAST"}`} {
		if code, body := multi("", bad, "hello"); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	if code, _ := multi("", `{}`, "hello"); code != 400 {
		t.Errorf("no name anywhere: %d", code)
	}
	r := httptest.NewRequest("POST", up+"h", strings.NewReader("hello"))
	r.Header.Set("X-Goog-Hash", "crc32c=AAAA==,md5=XUFAKrxLKna5cZ2REBfFkg==")
	rec := httptest.NewRecorder()
	if s.ServeHTTP(rec, r); rec.Code != 400 {
		t.Errorf("a wrong digest in the header: %d", rec.Code)
	}
	if content(t, s, "z") != "404" || content(t, s, "h") != "404" {
		t.Error("a refused upload was stored")
	}
	if _, aerr := readUpload(&endless{n: maxObject + 1}); aerr == nil || aerr.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("one byte too many: %v", aerr)
	}
	if code, _ := gcpAs(t, s, "", "GET", up+"a", ""); code != 405 {
		t.Errorf("GET on the upload address: %d", code)
	}
	if doc := must(t, s, "POST", up+"e&contentEncoding=gzip", "x"); doc["contentEncoding"] != "gzip" {
		t.Errorf("contentEncoding from the query: %v", doc)
	}
}

type endless struct{ n int }

func (e *endless) Read(p []byte) (int, error) {
	n := min(len(p), e.n)
	e.n -= n
	if n == 0 {
		return 0, fmt.Errorf("read past what is needed")
	}
	return n, nil
}

// --- listing ----------------------------------------------------------------

func TestAListIsPagedAndFiltered(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	for _, name := range []string{"a", "b%2F1", "b%2F2", "b%2F", "c.txt", "d%2Fe%2Ff.txt", "g"} {
		put(t, s, name, "x")
	}
	list := func(query string) (names []string, next string) {
		doc := must(t, s, "GET", "/storage/v1/b/b/o?"+query, "")
		items, _ := doc["items"].([]any)
		for _, i := range items {
			names = append(names, str(mapOf(i)["name"]))
		}
		for _, p := range stringList(doc["prefixes"]) {
			names = append(names, p+"*")
		}
		return names, str(doc["nextPageToken"])
	}
	for query, want := range map[string]string{
		"":                          "a b/ b/1 b/2 c.txt d/e/f.txt g",
		"startOffset=c&endOffset=g": "c.txt d/e/f.txt",
		"prefix=b/":                 "b/ b/1 b/2",
		"delimiter=/":               "a c.txt g b/* d/*",
		"prefix=b/&delimiter=/":     "b/ b/1 b/2",
		"delimiter=/&includeTrailingDelimiter=true": "a b/ c.txt g b/* d/*",
		"matchGlob=*":                "a c.txt g",
		"matchGlob=**.txt":           "c.txt d/e/f.txt",
		"matchGlob=**/f.txt":         "d/e/f.txt",
		"matchGlob=b/?":              "b/1 b/2",
		"matchGlob=[a-c]*":           "a c.txt",
		"matchGlob=[!a-c]":           "g",
		"matchGlob=[!0-9a-c]":        "g",
		"matchGlob={a,g}":            "a g",
		"matchGlob=b/**&delimiter=/": "b/*",
	} {
		if got, _ := list(query); strings.Join(got, " ") != want {
			t.Errorf("%s: %v, want %s", query, got, want)
		}
	}
	for _, query := range []string{"", "delimiter=/"} {
		all, _ := list(query)
		var got []string
		token := ""
		for i := 0; i < 20; i++ {
			page, next := list(query + "&maxResults=2&pageToken=" + token)
			if len(page) > 2 {
				t.Fatalf("a page of %d", len(page))
			}
			got = append(got, page...)
			if token = next; token == "" {
				break
			}
		}
		if len(got) != len(all) {
			t.Errorf("%q in pages: %v, whole: %v", query, got, all)
		}
	}
	for _, bad := range []string{"maxResults=x", "maxResults=-1", "pageToken=!!", "matchGlob=[", "matchGlob={a", "matchGlob=a&delimiter=-", "softDeleted=true&versions=true"} {
		if code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o?"+bad, ""); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	must(t, s, "POST", "/storage/v1/b", `{"name":"other"}`)
	if doc := must(t, s, "GET", "/storage/v1/b?maxResults=1", ""); len(doc["items"].([]any)) != 1 || doc["nextPageToken"] == nil {
		t.Errorf("buckets, one at a time: %v", doc)
	}
	if doc := must(t, s, "GET", "/storage/v1/b?prefix=ot", ""); len(doc["items"].([]any)) != 1 {
		t.Errorf("buckets by prefix: %v", doc)
	}
}

// --- names ------------------------------------------------------------------

// A name's own slashes are escaped; what is not escaped is the path.
func TestANameIsReadAsItWasEscaped(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	for _, name := range []string{"a%2Frestore", "a%2F%2Fb", "x%2Facl", "r%2FrewriteTo%2Fb%2Fc%2Fo%2Fd", "with%20space%3F", "%C3%A9"} {
		put(t, s, name, "body of "+name)
		if got := content(t, s, name); got != "body of "+name {
			t.Errorf("%s reads %q", name, got)
		}
	}
	doc := must(t, s, "GET", "/storage/v1/b/b/o/a%2F%2Fb", "")
	link := strings.TrimPrefix(str(doc["mediaLink"]), base)
	if code, body := gcpAs(t, s, "", "GET", link, ""); code != 200 || body != "body of a%2F%2Fb" {
		t.Errorf("its mediaLink %s: %d %s", link, code, body)
	}
}

// "my.bucket" and "mybucket" had one directory between them.
func TestBucketsKeepTheirFilesApart(t *testing.T) {
	dir := t.TempDir()
	s := persistentGCP(t, dir)
	for _, b := range []string{"my.bucket", "mybucket"} {
		must(t, s, "POST", "/storage/v1/b", `{"name":"`+b+`"}`)
		must(t, s, "POST", "/upload/storage/v1/b/"+b+"/o?uploadType=media&name=same", "in "+b)
	}
	// As an older Nimbus left it.
	oldDir := filepath.Join(dir, "gcs", "olddots")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	must(t, s, "POST", "/storage/v1/b", `{"name":"old.dots"}`)
	_ = os.WriteFile(filepath.Join(oldDir, "1.obj"), []byte("from before"), 0o644)
	_ = os.WriteFile(filepath.Join(oldDir, "1.obj.json"), []byte(`{"bucket":"old.dots","name":"o","generation":"9"}`), 0o644)

	for round := 0; round < 2; round++ {
		s = persistentGCP(t, dir)
		for path, want := range map[string]string{"my.bucket/o/same": "in my.bucket", "mybucket/o/same": "in mybucket", "old.dots/o/o": "from before"} {
			if _, body := gcpAs(t, s, "", "GET", "/storage/v1/b/"+path+"?alt=media", ""); body != want {
				t.Errorf("after %d restarts %s reads %q", round+1, path, body)
			}
		}
		if n := len(s.objects.generations("old.dots", false)); n != 1 {
			t.Errorf("the moved object is there %d times", n)
		}
	}
	if left, _ := os.ReadDir(oldDir); len(left) != 0 {
		t.Errorf("left where it was: %v", left)
	}
}

// A request that cannot be read changes nothing, and what is not there is
// not there for any of them.
func TestObjectRequestsThatCannotBeServed(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	put(t, s, "a", "x")
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PATCH", "/storage/v1/b/b", `{`, 400}, {"PATCH", "/storage/v1/b/none", `{}`, 404}, {"GET", "/storage/v1/b/none", ``, 404}, {"DELETE", "/storage/v1/b/none", ``, 404},
		{"GET", "/storage/v1/b/b?ifMetagenerationMatch=x", ``, 400}, {"PATCH", "/storage/v1/b/b?ifMetagenerationMatch=x", `{}`, 400}, {"DELETE", "/storage/v1/b/b?ifMetagenerationMatch=x", ``, 400},
		{"POST", "/storage/v1/b/b/lockRetentionPolicy?ifMetagenerationMatch=x", ``, 400}, {"POST", "/storage/v1/b/none/lockRetentionPolicy?ifMetagenerationMatch=1", ``, 404},
		{"GET", "/storage/v1/b?maxResults=x", ``, 400}, {"DELETE", "/storage/v1/b/b", ``, 409},
		{"PATCH", "/storage/v1/b/b/o/a", `{`, 400}, {"PATCH", "/storage/v1/b/b/o/none", `{}`, 404}, {"GET", "/storage/v1/b/none/o/a", ``, 404},
		{"POST", "/storage/v1/b/b/o/a/compose?ifGenerationMatch=x", `{"sourceObjects":[{"name":"a"}]}`, 400}, {"POST", "/storage/v1/b/none/o/a/compose", `{"sourceObjects":[{"name":"a"}]}`, 404},
		{"POST", "/storage/v1/b/b/o", `{}`, 400}, {"POST", "/storage/v1/b/b/o/a/restore?generation=x", ``, 404},
		{"GET", "/storage/v1/b/b/o/a?softDeleted=true&generation=1", ``, 404},
		{"POST", "/upload/storage/v1/b/b/o?uploadType=resumable&name=z", `{`, 400}, {"POST", "/upload/storage/v1/b/b/o?uploadType=resumable", `null`, 400},
		{"POST", "/upload/storage/v1/b/b/o?uploadType=resumable&name=z", `null`, 200}, {"POST", "/upload/storage/v1/b/b/o?uploadType=multipart&name=z", `x`, 400},
	} {
		if code, body := gcpAs(t, s, "", c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s: %d %s, want %d", c.method, c.path, c.body, code, body, c.want)
		}
	}
	if doc := must(t, s, "GET", "/storage/v1/b/b", ""); doc["metageneration"] != "1" {
		t.Errorf("a refused change changed the bucket: %v", doc)
	}
	for name, raw := range map[string]string{
		"one part": "--x\r\nContent-Type: application/json\r\n\r\n{}\r\n--x--\r\n",
		"cut off":  "--x\r\nContent-Type: application/json\r\n\r\n{}\r\n--x\r\n\r\nhel",
	} {
		r := httptest.NewRequest("POST", "/upload/storage/v1/b/b/o?uploadType=multipart&name=z", strings.NewReader(raw))
		r.Header.Set("Content-Type", "multipart/related; boundary=x")
		rec := httptest.NewRecorder()
		if s.ServeHTTP(rec, r); rec.Code != 400 {
			t.Errorf("a multipart upload with %s: %d", name, rec.Code)
		}
	}
	if content(t, s, "z") != "404" {
		t.Error("something of it was stored")
	}
}

// The period of a policy counts from when it was set or made longer.
func TestWhenAPolicyTookEffect(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	doc := map[string]any{"retentionPolicy": map[string]any{"retentionPeriod": "100"}, "softDeletePolicy": map[string]any{"retentionDurationSeconds": 604800.0}}
	if aerr := settleBucket(map[string]any{}, doc, at); aerr != nil {
		t.Fatal(aerr.Message)
	}
	effective := func(d map[string]any, policy string) string { return str(mapOf(d[policy])["effectiveTime"]) }
	first := effective(doc, "retentionPolicy")
	for _, c := range []struct {
		field, key, value string
		moves             bool
	}{
		{"retentionPolicy", "retentionPeriod", "100", false}, {"retentionPolicy", "retentionPeriod", "50", true},
		{"softDeletePolicy", "retentionDurationSeconds", "604800", false}, {"softDeletePolicy", "retentionDurationSeconds", "300000", false}, {"softDeletePolicy", "retentionDurationSeconds", "700000", true},
	} {
		next := with(doc, c.field, map[string]any{c.key: c.value})
		if aerr := settleBucket(doc, next, at.Add(time.Hour)); aerr != nil {
			t.Fatal(aerr.Message)
		}
		if first == "" || (effective(next, c.field) != first) != c.moves {
			t.Errorf("%s=%s: effective %s, was %s", c.key, c.value, effective(next, c.field), first)
		}
	}
}

func TestAnObjectsOwnRetentionIsAPermissionOfItsOwn(t *testing.T) {
	s := newEnforcingServer(t, "")
	must(t, s, "POST", "/storage/v1/b?enableObjectRetention=true", `{"name":"b"}`)
	setBinding(t, s, "roles/storage.objectUser", appMember)
	if code, body := gcpAs(t, s, appMember, "POST", up+"a", "x"); code != 200 {
		t.Fatalf("an object user uploads: %d %s", code, body)
	}
	retention := `{"retention":{"mode":"Unlocked","retainUntilTime":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}}`
	for _, c := range []struct{ method, path, body, needs string }{
		{"PATCH", "/storage/v1/b/b/o/a", retention, "storage.objects.setRetention"},
		{"PATCH", "/storage/v1/b/b/o/a?overrideUnlockedRetention=true", `{}`, "storage.objects.overrideUnlockedRetention"},
		{"POST", "/upload/storage/v1/b/b/o?uploadType=resumable&name=n", retention, "storage.objects.setRetention"},
		{"POST", "/storage/v1/b/b/lockRetentionPolicy?ifMetagenerationMatch=1", "", "storage.buckets.update"},
	} {
		if code, body := gcpAs(t, s, appMember, c.method, c.path, c.body); code != 403 || !strings.Contains(body, c.needs) {
			t.Errorf("%s %s: %d %s, want %s", c.method, c.path, code, body, c.needs)
		}
	}
	gen := str(must(t, s, "GET", "/storage/v1/b/b/o/a", "")["generation"])
	must(t, s, "DELETE", "/storage/v1/b/b/o/a", "")
	if code, body := gcpAs(t, s, appMember, "POST", "/storage/v1/b/b/o/a/restore?generation="+gen, ""); code != 200 {
		t.Errorf("an object user restores: %d %s", code, body)
	}
	setBinding(t, s, "roles/storage.admin", appMember)
	if code, body := gcpAs(t, s, appMember, "PATCH", "/storage/v1/b/b/o/a", retention); code != 200 {
		t.Errorf("an admin: %d %s", code, body)
	}
}
