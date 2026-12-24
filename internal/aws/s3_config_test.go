package aws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	corsDoc = `<CORSConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><CORSRule><AllowedOrigin>https://*.example.com</AllowedOrigin>` +
		`<AllowedMethod>PUT</AllowedMethod><AllowedMethod>GET</AllowedMethod><AllowedHeader>x-amz-*</AllowedHeader><ExposeHeader>ETag</ExposeHeader>` +
		`<MaxAgeSeconds>300</MaxAgeSeconds></CORSRule><CORSRule><AllowedOrigin>*</AllowedOrigin><AllowedMethod>GET</AllowedMethod></CORSRule></CORSConfiguration>`
	siteDoc = `<WebsiteConfiguration><IndexDocument><Suffix>index.html</Suffix></IndexDocument><ErrorDocument><Key>oops.html</Key></ErrorDocument></WebsiteConfiguration>`
)

// A setting that is stored must come back as it was sent, or Terraform waits
// for it and then fails.
func TestBucketDocumentsRoundTrip(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	for path, doc := range map[string]string{
		"cors":           corsDoc,
		"website":        siteDoc,
		"accelerate":     `<AccelerateConfiguration><Status>Enabled</Status></AccelerateConfiguration>`,
		"requestPayment": `<RequestPaymentConfiguration><Payer>Requester</Payer></RequestPaymentConfiguration>`,
		"metrics&id=all": `<MetricsConfiguration><Id>all</Id></MetricsConfiguration>`,
		"analytics&id=a": `<AnalyticsConfiguration><Id>a</Id><StorageClassAnalysis></StorageClassAnalysis></AnalyticsConfiguration>`,
		"intelligent-tiering&id=t": `<IntelligentTieringConfiguration><Id>t</Id><Status>Enabled</Status><Tiering><Days>90</Days>` +
			`<AccessTier>ARCHIVE_ACCESS</AccessTier></Tiering></IntelligentTieringConfiguration>`,
	} {
		if w := s3req(t, s, "PUT", "/demo?"+path, doc); w.Code != 200 {
			t.Errorf("PUT ?%s: %d %s", path, w.Code, w.Body)
		}
		if w := s3req(t, s, "GET", "/demo?"+path, ""); w.Code != 200 || w.Body.String() != doc {
			t.Errorf("GET ?%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := s3req(t, s, "GET", "/demo?metrics", ""); !strings.Contains(w.Body.String(), "<Id>all</Id>") || !strings.Contains(w.Body.String(), "<ListMetricsConfigurationsResult") {
		t.Errorf("the list of metrics: %s", w.Body)
	}
	for _, path := range []string{"cors", "website", "metrics&id=all"} {
		if w := s3req(t, s, "DELETE", "/demo?"+path, ""); w.Code != 204 {
			t.Errorf("DELETE ?%s: %d", path, w.Code)
		}
		if w := s3req(t, s, "GET", "/demo?"+path, ""); w.Code != 404 {
			t.Errorf("GET ?%s after a delete: %d", path, w.Code)
		}
	}
}

// Until 2026-12-23 every one of these answered 200.
func TestJunkBucketSettingsAreRefusedAndKeptOut(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	for _, c := range []struct{ path, doc, code string }{
		{"versioning", `<VersioningConfiguration><Status>Bogus</Status></VersioningConfiguration>`, "MalformedXML"},
		{"versioning", `<VersioningConfiguration></VersioningConfiguration>`, "IllegalVersioningConfigurationException"},
		{"versioning", `<VersioningConfiguration><Status>Enabled</Status><MfaDelete>Enabled</MfaDelete></VersioningConfiguration>`, "NotImplemented"},
		{"ownershipControls", `<OwnershipControls><Rule><ObjectOwnership>Bogus</ObjectOwnership></Rule></OwnershipControls>`, "MalformedXML"},
		{"policy", `not json`, "MalformedPolicy"},
		{"policy", `{"Version":"2012-10-17"}`, "MalformedPolicy"},
		{"encryption", `<ServerSideEncryptionConfiguration><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>rot13</SSEAlgorithm></ApplyServerSideEncryptionByDefault></Rule></ServerSideEncryptionConfiguration>`, "MalformedXML"},
		{"tagging", `<Tagging><TagSet><Tag><Key>a</Key></Tag><Tag><Key>a</Key></Tag></TagSet></Tagging>`, "InvalidTag"},
		{"publicAccessBlock", `nonsense`, "MalformedXML"},
		{"cors", `<CORSConfiguration><CORSRule><AllowedOrigin>*</AllowedOrigin><AllowedMethod>PATCH</AllowedMethod></CORSRule></CORSConfiguration>`, "InvalidRequest"},
		{"cors", `<CORSConfiguration></CORSConfiguration>`, "MalformedXML"},
		{"website", `<WebsiteConfiguration></WebsiteConfiguration>`, "InvalidArgument"},
		{"accelerate", `<AccelerateConfiguration><Status>On</Status></AccelerateConfiguration>`, "MalformedXML"},
		{"requestPayment", `<RequestPaymentConfiguration><Payer>Me</Payer></RequestPaymentConfiguration>`, "MalformedXML"},
		{"inventory&id=i", `<InventoryConfiguration><Id>i</Id></InventoryConfiguration>`, "NotImplemented"},
		{"analytics&id=other", `<AnalyticsConfiguration><Id>a</Id><StorageClassAnalysis></StorageClassAnalysis></AnalyticsConfiguration>`, "InvalidArgument"},
		{"location", `<x/>`, "MethodNotAllowed"},
	} {
		before, _ := s.loadBucket("demo")
		w := s3req(t, s, "PUT", "/demo?"+c.path, c.doc)
		if w.Code < 400 || !strings.Contains(w.Body.String(), "<Code>"+c.code+"</Code>") {
			t.Errorf("PUT ?%s %s: %d %s", c.path, c.doc, w.Code, w.Body)
		}
		after, _ := s.loadBucket("demo")
		if before.Versioning != after.Versioning || before.Policy != after.Policy || before.Ownership != after.Ownership || len(after.Documents) != 0 || after.Encryption != nil {
			t.Errorf("a refused ?%s changed the bucket: %+v", c.path, after)
		}
	}
}

func TestBucketSettingsGivenAtCreate(t *testing.T) {
	s := newTestServer(t)
	if w := s3req(t, s, "PUT", "/demo", `<CreateBucketConfiguration><LocationConstraint>eu-west-1</LocationConstraint></CreateBucketConfiguration>`,
		"x-amz-object-ownership", "BucketOwnerEnforced"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "GET", "/demo?ownershipControls", ""); !strings.Contains(w.Body.String(), "BucketOwnerEnforced") {
		t.Errorf("ownership: %s", w.Body)
	}
	if w := s3req(t, s, "GET", "/demo?location", ""); !strings.Contains(w.Body.String(), "eu-west-1") {
		t.Errorf("location: %s", w.Body)
	}
	if w := s3req(t, s, "PUT", "/other", "", "x-amz-object-ownership", "Bogus"); w.Code != 400 {
		t.Errorf("a bad ownership: %d", w.Code)
	}
}

func TestEncryptionKeepsTheBucketKey(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo?encryption", `<ServerSideEncryptionConfiguration><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>aws:kms</SSEAlgorithm></ApplyServerSideEncryptionByDefault><BucketKeyEnabled>true</BucketKeyEnabled></Rule></ServerSideEncryptionConfiguration>`)
	if w := s3req(t, s, "GET", "/demo?encryption", ""); !strings.Contains(w.Body.String(), "<BucketKeyEnabled>true</BucketKeyEnabled>") {
		t.Errorf("%s", w.Body)
	}
	if w := s3req(t, s, "PUT", "/demo/k", "x", "x-amz-server-side-encryption-customer-algorithm", "AES256"); w.Code != 501 {
		t.Errorf("a customer's key: %d", w.Code)
	}
}

func TestBlockPublicPolicyRefusesAPublicPolicy(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	public := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::demo/*"}]}`
	private := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::000000000000:role/r"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::demo/*"}]}`
	s3req(t, s, "PUT", "/demo?publicAccessBlock", `<PublicAccessBlockConfiguration><BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets></PublicAccessBlockConfiguration>`)
	if w := s3req(t, s, "PUT", "/demo?policy", public); w.Code != 403 {
		t.Errorf("a public policy: %d", w.Code)
	}
	if w := s3req(t, s, "PUT", "/demo?policy", private); w.Code != 200 {
		t.Errorf("one that is not: %d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "GET", "/demo?policyStatus", ""); !strings.Contains(w.Body.String(), "<IsPublic>false") {
		t.Errorf("status: %s", w.Body)
	}
	s3req(t, s, "DELETE", "/demo?publicAccessBlock", "")
	s3req(t, s, "PUT", "/demo?policy", public)
	if w := s3req(t, s, "GET", "/demo?policyStatus", ""); !strings.Contains(w.Body.String(), "<IsPublic>true") {
		t.Errorf("status: %s", w.Body)
	}
}

func TestRequesterPaysTakesNoAnonymousRequest(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo/k", "x")
	if w := unsigned(s, "GET", "/demo/k"); w.Code != 200 {
		t.Fatalf("before: %d", w.Code)
	}
	s3req(t, s, "PUT", "/demo?requestPayment", `<RequestPaymentConfiguration><Payer>Requester</Payer></RequestPaymentConfiguration>`)
	if w := unsigned(s, "GET", "/demo/k"); w.Code != 403 {
		t.Errorf("anonymous: %d", w.Code)
	}
	if w := s3req(t, s, "GET", "/demo/k", ""); w.Code != 200 {
		t.Errorf("signed: %d", w.Code)
	}
}

func unsigned(s *Server, method, path string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestCORSDecidesWhatABrowserMayDo(t *testing.T) {
	s := newTestServer(t)
	s.cfg.EnforceIAM = true // a preflight asks for no permission
	makeBucket(t, s, "demo")

	preflight := func(origin, method, headers string) *httptest.ResponseRecorder {
		return unsigned(s, "OPTIONS", "/demo/k", "Origin", origin, "Access-Control-Request-Method", method, "Access-Control-Request-Headers", headers)
	}
	if w := preflight("https://a.example.com", "PUT", ""); w.Code != 403 || !strings.Contains(w.Body.String(), "CORS is not enabled") {
		t.Fatalf("no rules: %d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/demo?cors", corsDoc)
	w := preflight("https://a.example.com", "PUT", "x-amz-date, X-Amz-Acl")
	h := w.Header()
	if w.Code != 200 || h.Get("Access-Control-Allow-Origin") != "https://a.example.com" || h.Get("Access-Control-Allow-Credentials") != "true" ||
		h.Get("Access-Control-Allow-Headers") != "x-amz-date, x-amz-acl" || h.Get("Access-Control-Max-Age") != "300" || h.Get("Access-Control-Expose-Headers") != "ETag" {
		t.Errorf("%d %v", w.Code, h)
	}
	for name, c := range map[string][3]string{
		"another origin":   {"https://evil.test", "PUT", ""},
		"another method":   {"https://a.example.com", "DELETE", ""},
		"another header":   {"https://a.example.com", "PUT", "x-secret"},
		"the bare domain":  {"https://example.com", "PUT", ""},
		"no such wildcard": {"http://a.example.com", "PUT", ""},
	} {
		if w := preflight(c[0], c[1], c[2]); w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	// The second rule takes any origin, and then without credentials.
	if w := preflight("https://evil.test", "GET", ""); w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("any origin: %v", w.Header())
	}
	// The browser asks about a presigned URL too, with the URL's whole query,
	// and has signed nothing itself.
	for _, query := range []string{"X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=nimbus%2F20261223%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20261223T000000Z&X-Amz-Expires=60&X-Amz-Signature=0",
		"AWSAccessKeyId=nimbus&Signature=x&Expires=1"} {
		if w := unsigned(s, "OPTIONS", "/demo/k?"+query, "Origin", "https://a.example.com", "Access-Control-Request-Method", "PUT"); w.Code != 200 ||
			w.Header().Get("Access-Control-Allow-Origin") != "https://a.example.com" {
			t.Errorf("a presigned URL: %d %s", w.Code, w.Body)
		}
	}
	// An ordinary response carries them too, a refusal included.
	if w := s3req(t, s, "GET", "/demo/none", "", "Origin", "https://a.example.com"); w.Code != 404 || w.Header().Get("Access-Control-Allow-Origin") != "https://a.example.com" {
		t.Errorf("a response: %d %v", w.Code, w.Header())
	}
	if w := unsigned(s, "GET", "/demo/none", "Origin", "https://a.example.com"); w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") == "" {
		t.Errorf("a refusal: %d %v", w.Code, w.Header())
	}
}

func TestOnlyTheLastPartMayBeSmall(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	id := initiateUpload(t, s, "demo", "big")
	s.uploads.least = leastPart
	first := uploadPart(t, s, "demo", "big", id, 1, "small")
	last := uploadPart(t, s, "demo", "big", id, 2, "last")
	w := s3req(t, s, "POST", "/demo/big?uploadId="+id, "<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>"+first+
		"</ETag></Part><Part><PartNumber>2</PartNumber><ETag>"+last+"</ETag></Part></CompleteMultipartUpload>")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "EntityTooSmall") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	first = uploadPart(t, s, "demo", "big", id, 1, strings.Repeat("x", leastPart))
	completeUpload(t, s, "demo", "big", id, []string{first, last})
}

func TestAFunctionURLsCORS(t *testing.T) {
	rule, aerr := urlCORS([]byte(`{"AllowOrigins":["*"],"AllowMethods":["*"],"AllowCredentials":true,"MaxAge":60}`))
	if aerr != nil || corsMatch([]corsRule{*rule}, "https://a.test", "PATCH", "") == nil {
		t.Fatalf("%v %+v", aerr, rule)
	}
	w := httptest.NewRecorder()
	out := http.Header{}
	rule.allow(out, "https://a.test", "")
	writeURLResponse(w, []byte(`{"statusCode":200,"headers":{"Access-Control-Allow-Origin":"https://handler.test","x-a":"b"}}`), out)
	if h := w.Header(); h.Get("Access-Control-Allow-Origin") != "https://a.test" || h.Get("Access-Control-Allow-Credentials") != "true" || h.Get("x-a") != "b" {
		t.Errorf("%v", h)
	}
	if _, aerr := urlCORS([]byte(`{"MaxAge":86401}`)); aerr == nil {
		t.Error("MaxAge past a day was taken")
	}
}
