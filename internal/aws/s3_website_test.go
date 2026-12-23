package aws

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func visit(s *Server, method, host, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestABucketServesAWebsite(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "site")
	for key, body := range map[string]string{"index.html": "home", "docs/index.html": "docs", "a.txt": "a", "oops.html": "lost"} {
		s3req(t, s, "PUT", "/site/"+key, body, "Content-Type", "text/x-"+strings.ReplaceAll(body, " ", ""))
	}
	s3req(t, s, "PUT", "/site/old", "x", "x-amz-website-redirect-location", "/a.txt")
	const host = "site.s3-website.nimbus.localhost:4702"
	if w := visit(s, "GET", host, "/"); w.Code != 404 || !strings.Contains(w.Body.String(), "NoSuchWebsiteConfiguration") {
		t.Fatalf("before it is a website: %d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/site?website", siteDoc)
	for _, c := range []struct {
		method, host, path string
		code               int
		body, location     string
	}{
		{"GET", host, "/", 200, "home", ""},
		{"GET", "site.s3-website-us-east-1.amazonaws.com", "/", 200, "home", ""},
		{"GET", host, "/a.txt", 200, "a", ""},
		{"GET", host, "/docs/", 200, "docs", ""},
		{"GET", host, "/docs", 302, "", "/docs/"},
		{"GET", host, "/old", 301, "", "/a.txt"},
		{"GET", host, "/none", 404, "lost", ""},
		{"GET", host, "/none/", 404, "lost", ""},
		{"HEAD", host, "/none", 404, "", ""},
		{"POST", host, "/a.txt", 405, "MethodNotAllowed", ""},
		{"GET", "other.s3-website.nimbus.localhost", "/", 404, "NoSuchBucket", ""},
	} {
		w := visit(s, c.method, c.host, c.path)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.body) || w.Header().Get("Location") != c.location {
			t.Errorf("%s %s%s: %d %q %q", c.method, c.host, c.path, w.Code, w.Body, w.Header().Get("Location"))
		}
	}
	if w := visit(s, "GET", host, "/none"); w.Header().Get("Content-Type") != "text/x-lost" || w.Header().Get("x-amz-error-code") != "NoSuchKey" {
		t.Errorf("the error page's headers: %v", w.Header())
	}
}

func TestAWebsitesPagesMustBePublic(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "site")
	s3req(t, s, "PUT", "/site/index.html", "home")
	s3req(t, s, "PUT", "/site?website", siteDoc)
	const host = "site.s3-website.nimbus.localhost"
	if w := visit(s, "GET", host, "/"); w.Code != 403 || strings.Contains(w.Body.String(), "home") {
		t.Fatalf("a private page: %d %s", w.Code, w.Body)
	}
	putBucketPolicy(t, s, "site", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::site/*"}]}`)
	if w := visit(s, "GET", host, "/"); w.Code != 200 {
		t.Errorf("a public one: %d %s", w.Code, w.Body)
	}
}

func TestWebsiteRedirects(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "site")
	const host = "site.s3-website.nimbus.localhost:4702"
	s3req(t, s, "PUT", "/site?website", `<WebsiteConfiguration><IndexDocument><Suffix>i.html</Suffix></IndexDocument><RoutingRules>
		<RoutingRule><Condition><KeyPrefixEquals>docs/</KeyPrefixEquals></Condition><Redirect><ReplaceKeyPrefixWith>documents/</ReplaceKeyPrefixWith></Redirect></RoutingRule>
		<RoutingRule><Condition><KeyPrefixEquals>img/</KeyPrefixEquals></Condition><Redirect><ReplaceKeyWith>gone.html</ReplaceKeyWith><HttpRedirectCode>307</HttpRedirectCode></Redirect></RoutingRule>
		<RoutingRule><Condition><HttpErrorCodeReturnedEquals>404</HttpErrorCodeReturnedEquals></Condition><Redirect><HostName>other.test</HostName><Protocol>https</Protocol><ReplaceKeyPrefixWith>r/</ReplaceKeyPrefixWith></Redirect></RoutingRule>
		</RoutingRules></WebsiteConfiguration>`)
	for path, want := range map[string]string{
		"/docs/a": "301 http://" + host + "/documents/a",
		"/img/b":  "307 http://" + host + "/gone.html",
		"/none":   "301 https://other.test/r/none",
	} {
		w := visit(s, "GET", host, path)
		if got := strconv.Itoa(w.Code) + " " + w.Header().Get("Location"); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	if w := s3req(t, s, "PUT", "/site?website", `<WebsiteConfiguration><RedirectAllRequestsTo><HostName>www.test</HostName><Protocol>https</Protocol></RedirectAllRequestsTo></WebsiteConfiguration>`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := visit(s, "GET", host, "/x/y"); w.Code != 301 || w.Header().Get("Location") != "https://www.test/x/y" {
		t.Errorf("redirect all: %d %v", w.Code, w.Header())
	}
}
