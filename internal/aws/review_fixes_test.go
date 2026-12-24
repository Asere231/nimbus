package aws

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// A website shows the current version to everybody and no other: reading an
// old one is another permission, and S3's website endpoint has no versionId.
func TestAWebsiteServesTheCurrentVersionOnly(t *testing.T) {
	s := newTestServer(t)
	s.cfg.EnforceIAM = true
	versionedBucket(t, s, "site")
	old := s3req(t, s, "PUT", "/site/index.html", "old").Header().Get("x-amz-version-id")
	s3req(t, s, "PUT", "/site/index.html", "new")
	s3req(t, s, "PUT", "/site?website", `<WebsiteConfiguration><IndexDocument><Suffix>index.html</Suffix></IndexDocument></WebsiteConfiguration>`)
	s3req(t, s, "PUT", "/site?policy", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::site/*"}]}`)
	if w := unsigned(s, "GET", "/site/index.html?versionId="+old); old == "" || w.Code != 403 {
		t.Fatalf("the bucket itself, for version %q: %d", old, w.Code)
	}
	r := httptest.NewRequest("GET", "/index.html?versionId="+old, nil)
	r.Host = "site.s3-website.nimbus.localhost"
	w := httptest.NewRecorder()
	if s.ServeHTTP(w, r); w.Code != 200 || w.Body.String() != "new" {
		t.Errorf("the website: %d %q", w.Code, w.Body)
	}
}

// Every document a bucket is configured with may end in a newline, as a file
// that an editor saved does.
func TestAnXMLDocumentMayEndInANewline(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	for _, end := range []string{"\n", "\r\n \t", "<!-- the end -->\n"} {
		if w := s3req(t, s, "PUT", "/demo?cors", corsDoc+end); w.Code != 200 {
			t.Errorf("%q: %d %s", end, w.Code, w.Body)
		}
	}
	for _, end := range []string{"x", "<More/>"} {
		if w := s3req(t, s, "PUT", "/demo?cors", corsDoc+end); w.Code != 400 {
			t.Errorf("%q after the end: %d", end, w.Code)
		}
	}
}

// A listing that starts inside a folder still has the folder, if anything in
// it comes after.
func TestAListingStartsInsideAFolder(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "demo")
	for _, key := range []string{"a/b", "a/c", "d"} {
		s3req(t, s, "PUT", "/demo/"+key, "x")
	}
	for query, want := range map[string]string{
		"list-type=2&delimiter=/&start-after=a/b": "a/ d", "delimiter=/&marker=a/b": "a/ d", "versions&delimiter=/&key-marker=a/b": "a/ d",
		"list-type=2&delimiter=/&start-after=a/c": "d", "delimiter=/&marker=a/": "d", "versions&delimiter=/&key-marker=a/c": "d",
		"versions&delimiter=/&key-marker=a/": "d",
	} {
		got := listed(t, s, query).names()
		for i := range got {
			got[i], _, _ = strings.Cut(got[i], "=")
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
}

// Terraform makes a function's permission, its limit and its asynchronous
// settings at one moment.
func TestAFunctionsPartsDoNotOverwriteEachOther(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	createWriter(t, s)
	s.waitForStarts()
	stop := make(chan struct{})
	var others sync.WaitGroup
	calls := [][3]string{
		{"POST", "/2015-03-31/functions/writer/policy", `{"StatementId":"a","Action":"lambda:InvokeFunction","Principal":"s3.amazonaws.com"}`},
		{"DELETE", "/2015-03-31/functions/writer/policy/a", ""},
		{"PUT", "/2017-10-31/functions/writer/concurrency", `{"ReservedConcurrentExecutions":3}`},
		{"DELETE", "/2017-10-31/functions/writer/concurrency", ""},
	}
	for _, c := range calls {
		others.Add(1)
		go func() {
			defer others.Done()
			for {
				select {
				case <-stop:
					return
				default:
					lambdaCall(t, s, c[0], c[1], c[2])
				}
			}
		}()
	}
	for i := range 300 {
		setInvokeConfig(t, s, fmt.Sprintf(`{"MaximumEventAgeInSeconds":%d}`, 60+i))
		if _, doc := lambdaCall(t, s, http.MethodGet, invokeConfigPath, ""); doc["MaximumEventAgeInSeconds"] != float64(60+i) {
			t.Errorf("round %d: %v", i, doc)
			break
		}
	}
	close(stop)
	others.Wait()
}

// What the last event or batch leaves behind is on disk when Shutdown returns.
func TestShutdownWritesWhatItsWorkLeft(t *testing.T) {
	dir := t.TempDir()
	s, _ := persistentLambda(t, dir)
	s.waitForStarts()
	s.logs.ensureStream("/g", "s")
	s.asyncWork.Add(1)
	go func() {
		defer s.asyncWork.Done()
		<-s.life.Done()
		time.Sleep(100 * time.Millisecond)
		s.queues.send("q", newSQSMessage("last", nil, nil), 0)
		s.logs.append("/g", "s", []logEvent{{Message: "last"}})
	}()
	s.Shutdown(context.Background())
	kept := newMessageStore(dir, "queues")
	kept.load(func(string) bool { return true })
	if got := peek(kept, "q"); len(got) != 1 {
		t.Errorf("the queue has %v", got)
	}
	if files, _ := filepath.Glob(filepath.Join(logsDir(dir), "*")); len(files) == 0 {
		t.Error("no log was written")
	}
}

func TestShutdownWaitsForAMappingsPoller(t *testing.T) {
	s, _ := newLambdaTestServer(t)
	waited := func(d time.Duration) bool {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		s.waitAsync(ctx)
		return ctx.Err() == nil
	}
	m := &eventSourceMapping{UUID: "u", esmSettings: defaultESMSettings()}
	if aerr := s.saveESM(m); aerr != nil {
		t.Fatal(aerr)
	}
	s.startPoller("u")
	if waited(50 * time.Millisecond) {
		t.Error("a poller that runs was not waited for")
	}
	s.stopPollers()
	if !waited(5 * time.Second) {
		t.Error("a poller that was stopped is still waited for")
	}
}

// An add-on is healthy again when it has what was asked for, and not because
// what it had before still runs.
func TestAnAddonWhoseConfigurationWasRefusedStaysDegraded(t *testing.T) {
	s, _, api := runningCluster(t)
	api.Objects.Store(deploymentsPath+"coredns", `{"status":{"availableReplicas":1,"updatedReplicas":1}}`)
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"coredns"}`)
	s.waitForStarts()
	api.Refuse = func(sent k3stest.Sent) int {
		if strings.Contains(sent.Path, "coredns") {
			return 422
		}
		return 0
	}
	eksOK(t, s, "POST", "/clusters/c/addons/coredns/update", `{"configurationValues":"{\"replicaCount\":3}"}`)
	s.waitForStarts()
	for range 2 {
		if got := addonStatus(t, s, "coredns"); got != "DEGRADED" {
			t.Errorf("%v", got)
		}
	}
	api.Refuse = nil
	eksOK(t, s, "POST", "/clusters/c/addons/coredns/update", `{"configurationValues":""}`)
	s.waitForStarts()
	if got := addonStatus(t, s, "coredns"); got != "ACTIVE" {
		t.Errorf("once the configuration is one it has: %v", got)
	}
}
