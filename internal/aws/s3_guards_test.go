package aws

import (
	"encoding/xml"
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// What each of a bucket's configurations refuses. Found by switching every
// guard off in turn and seeing which no test missed (2026-12-23).

var requestIDs = regexp.MustCompile(`<(RequestId|HostId)>[^<]*<`)

const emptyXML = `<?xml version="1.0"?>`

func TestJunkConfigurationsAreRefused(t *testing.T) {
	s := newTestServer(t)
	versionedBucket(t, s, "src", "dst", "dst2")
	makeBucket(t, s, "a.b")
	s.createTestQueue("jobs")
	queue := `<QueueConfiguration>%s<Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue><Event>s3:ObjectCreated:Put</Event></QueueConfiguration>`
	notify := func(inner string) string {
		return "<NotificationConfiguration>" + inner + "</NotificationConfiguration>"
	}
	logging := func(inner string) string {
		return "<BucketLoggingStatus><LoggingEnabled><TargetBucket>dst</TargetBucket><TargetPrefix>x</TargetPrefix>" + inner + "</LoggingEnabled></BucketLoggingStatus>"
	}
	rule := func(priority, more string) string {
		return `<Rule><Status>Enabled</Status>` + priority + `<Filter><Prefix></Prefix></Filter><DeleteMarkerReplication><Status>Disabled</Status></DeleteMarkerReplication>` + more + `</Rule>`
	}
	to := func(more string) string {
		return `<Destination><Bucket>arn:aws:s3:::dst</Bucket>` + more + `</Destination>`
	}
	site := func(inner string) string { return "<WebsiteConfiguration>" + inner + "</WebsiteConfiguration>" }
	index := `<IndexDocument><Suffix>i.html</Suffix></IndexDocument>`
	routing := func(rule string) string {
		return site(index + "<RoutingRules><RoutingRule>" + rule + "</RoutingRule></RoutingRules>")
	}
	redirect := `<Redirect><HostName>x</HostName></Redirect>`
	cors := func(rule string) string {
		return "<CORSConfiguration><CORSRule>" + rule + "</CORSRule></CORSConfiguration>"
	}
	tier := func(inner string) string {
		return "<IntelligentTieringConfiguration><Id>a</Id>" + inner + "</IntelligentTieringConfiguration>"
	}
	for _, c := range []struct{ path, doc, says string }{
		{"src?notification", notify(fmt.Sprintf(queue, "<Id>a</Id>") + strings.Replace(fmt.Sprintf(queue, "<Id>a</Id>"), "Created:Put", "Created:Post", 1)), "Id"},
		{"src?notification", notify(`<QueueConfiguration><Event>s3:ObjectCreated:Put</Event></QueueConfiguration>`), "MalformedXML"},
		{"src?notification", notify(`<QueueConfiguration><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue></QueueConfiguration>`), "MalformedXML"},
		{"src?notification", "<Other/>", "MalformedXML"},
		{"src?notification", notify("") + "<More/>", "MalformedXML"},

		{"src?logging", logging(`<TargetObjectKeyFormat><PartitionedPrefix><PartitionDateSource>Noon</PartitionDateSource></PartitionedPrefix></TargetObjectKeyFormat>`), "MalformedXML"},
		{"src?logging", logging(`<TargetGrants><Grant><Grantee><ID>me</ID></Grantee><Permission>READ</Permission></Grant></TargetGrants>`), "InvalidArgument"},

		{"src?replication", replicateTo(), "MalformedXML"},
		{"src?replication", replicateTo("<Rule><Status>On</Status><Prefix></Prefix>" + to("") + "</Rule>"), "MalformedXML"},
		{"src?replication", replicateTo(`<Rule><Status>Enabled</Status><Filter><Prefix></Prefix></Filter>` + to("") + `</Rule>`), "DeleteMarkerReplication"},
		{"src?replication", replicateTo(rule("", to("")), rule("", to(""))), "Priority"},
		{"src?replication", replicateTo(rule("<Priority>1</Priority>", to("")), rule("<Priority>1</Priority>", to(""))), "duplicated priorities"},
		{"src?replication", replicateTo("<Rule><ID>a</ID><Status>Enabled</Status><Prefix>a</Prefix>"+to("")+"</Rule>", "<Rule><ID>a</ID><Status>Enabled</Status><Prefix>b</Prefix>"+to("")+"</Rule>"), "Rule Id must be unique"},
		{"src?replication", replicateTo(rule("", to("<Account>123456789012</Account>"))), "ccount"},
		{"src?replication", replicateTo(rule("", to("<AccessControlTranslation><Owner>Destination</Owner></AccessControlTranslation>"))), "ccount"},
		{"src?replication", replicateTo(rule("", `<SourceSelectionCriteria><SseKmsEncryptedObjects><Status>Enabled</Status></SseKmsEncryptedObjects></SourceSelectionCriteria>`+to(""))), "KmsKeyID"},

		{"src?website", site(`<RedirectAllRequestsTo><HostName>x</HostName></RedirectAllRequestsTo>` + index), "RedirectAllRequestsTo"},
		{"src?website", site(`<RedirectAllRequestsTo><Protocol>http</Protocol></RedirectAllRequestsTo>`), "needs a HostName"},
		{"src?website", site(`<RedirectAllRequestsTo><HostName>x</HostName><Protocol>ftp</Protocol></RedirectAllRequestsTo>`), "http or https"},
		{"src?website", site(index + "<RoutingRules>" + strings.Repeat("<RoutingRule>"+redirect+"</RoutingRule>", 51) + "</RoutingRules>"), "50"},
		{"src?website", routing("<Condition></Condition>" + redirect), "Condition cannot be empty"},
		{"src?website", routing("<Condition><HttpErrorCodeReturnedEquals>200</HttpErrorCodeReturnedEquals></Condition>" + redirect), "HTTP error code (200)"},
		{"src?website", routing("<Redirect></Redirect>"), "at least one child"},
		{"src?website", routing("<Redirect><ReplaceKeyWith>a</ReplaceKeyWith><ReplaceKeyPrefixWith>b</ReplaceKeyPrefixWith></Redirect>"), "ReplaceKey"},
		{"src?website", routing("<Redirect><HostName>x</HostName><Protocol>ftp</Protocol></Redirect>"), "Invalid protocol"},
		{"src?website", routing("<Redirect><HostName>x</HostName><HttpRedirectCode>200</HttpRedirectCode></Redirect>"), "HTTP redirect code"},

		{"src?cors", cors("<AllowedMethod>GET</AllowedMethod>"), "MalformedXML"},
		{"src?cors", cors("<AllowedOrigin>*</AllowedOrigin>"), "MalformedXML"},
		{"src?cors", cors("<AllowedOrigin>*.*</AllowedOrigin><AllowedMethod>GET</AllowedMethod>"), "wildcard"},
		{"src?cors", cors("<AllowedOrigin>*</AllowedOrigin><AllowedMethod>GET</AllowedMethod><ExposeHeader>x-*</ExposeHeader>"), "wildcard"},

		{"a.b?accelerate", "<AccelerateConfiguration><Status>Enabled</Status></AccelerateConfiguration>", "InvalidRequest"},
		{"src?analytics&id=a", "<AnalyticsConfiguration><Id>a</Id></AnalyticsConfiguration>", "StorageClassAnalysis"},
		{"src?intelligent-tiering&id=a", tier("<Status>On</Status><Tiering><AccessTier>ARCHIVE_ACCESS</AccessTier><Days>90</Days></Tiering>"), "Status"},
		{"src?intelligent-tiering&id=a", tier("<Status>Enabled</Status>"), "Tiering"},
		{"src?intelligent-tiering&id=a", tier("<Status>Enabled</Status><Tiering><AccessTier>COLD</AccessTier><Days>90</Days></Tiering>"), "AccessTier"},
		{"src?intelligent-tiering&id=a", tier("<Status>Enabled</Status><Tiering><AccessTier>DEEP_ARCHIVE_ACCESS</AccessTier><Days>90</Days></Tiering>"), "180"},
	} {
		before := s3req(t, s, "GET", "/"+c.path, "").Body.String()
		if w := s3req(t, s, "PUT", "/"+c.path, c.doc); w.Code < 400 || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s %s\n%d %s, want %q", c.path, c.doc, w.Code, w.Body, c.says)
		}
		if after := s3req(t, s, "GET", "/"+c.path, "").Body.String(); requestIDs.ReplaceAllString(after, "") != requestIDs.ReplaceAllString(before, "") {
			t.Errorf("%s was refused and changed it: %s", c.path, after)
		}
	}
	if w := s3req(t, s, "DELETE", "/src?metrics&id=none", ""); w.Code != 404 {
		t.Errorf("deleting a configuration there is not: %d", w.Code)
	}
	if w := s3req(t, s, "PUT", "/src?metrics&id=m", emptyXML+"\n<MetricsConfiguration><Id>m</Id></MetricsConfiguration>"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := s3req(t, s, "GET", "/src?metrics", "").Body.String(); strings.Count(got, "<?xml") != 1 || xml.Unmarshal([]byte(got), new(struct{})) != nil {
		t.Errorf("a list of documents: %s", got)
	}
}

func TestLockRefusals(t *testing.T) {
	s := newTestServer(t)
	lockBucket(t, s, "demo")
	config := func(enabled, rule string) string {
		return "<ObjectLockConfiguration><ObjectLockEnabled>" + enabled + "</ObjectLockEnabled>" + rule + "</ObjectLockConfiguration>"
	}
	days := func(d string) string {
		return "<Rule><DefaultRetention><Mode>GOVERNANCE</Mode>" + d + "</DefaultRetention></Rule>"
	}
	for doc, says := range map[string]string{
		config("Disabled", ""):                        "MalformedXML",
		config("Enabled", days("<Days>36501</Days>")): "InvalidArgument",
		config("Enabled", days("<Years>101</Years>")): "InvalidArgument",
		config("Enabled", "<Rule><DefaultRetention><DefaultEventHold><Days>1</Days></DefaultEventHold></DefaultRetention></Rule>"): "NotImplemented",
	} {
		if w := s3req(t, s, "PUT", "/demo?object-lock", doc); w.Code < 400 || !strings.Contains(w.Body.String(), says) {
			t.Errorf("%s: %d %s", doc, w.Code, w.Body)
		}
	}
	if w := s3req(t, s, "PUT", "/demo?object-lock", config("Enabled", days("<Years>2</Years>"))); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s3req(t, s, "PUT", "/demo/k", "x", "Content-MD5", md5OfX, "x-amz-object-lock-legal-hold", "ON")
	_, info, _ := s.objects.get("demo", "k")
	if d := time.Until(info.Lock.Until).Hours() / 24; d < 729 || d > 732 || info.Lock.Hold != "ON" {
		t.Errorf("two years, and the hold asked for: %+v", info.Lock)
	}
	for _, h := range [][]string{
		{"x-amz-object-lock-legal-hold", "MAYBE"},
		{"x-amz-object-lock-mode", "GOVERNANCE"},
		{"x-amz-object-lock-mode", "FOREVER", "x-amz-object-lock-retain-until-date", inDays(3)},
		{"x-amz-object-lock-event-hold-days", "3"},
	} {
		if w := s3req(t, s, "PUT", "/demo/k", "x", append(h, "Content-MD5", md5OfX)...); w.Code < 400 {
			t.Errorf("%v: %d", h, w.Code)
		}
	}
	if w := s3req(t, s, "PUT", "/demo/k?retention", "<Retention><EventHold><Days>1</Days></EventHold></Retention>"); w.Code != 501 {
		t.Errorf("an event hold: %d", w.Code)
	}
}

func TestAccessLogLinesSayWhatWasAsked(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeBucket(t, s, "demo")
	makeBucket(t, s, "src")
	makeBucket(t, s, "logs")
	makeRole(t, s, "reader", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`)
	s3req(t, s, "PUT", "/logs?ownershipControls", ownership("ObjectWriter"))
	s3req(t, s, "PUT", "/logs?acl", "", "x-amz-acl", "log-delivery-write")
	granted := `<BucketLoggingStatus><LoggingEnabled><TargetBucket>logs</TargetBucket><TargetPrefix></TargetPrefix><TargetGrants><Grant><Grantee><URI>` + groupSigned + `</URI></Grantee><Permission>READ</Permission></Grant></TargetGrants></LoggingEnabled></BucketLoggingStatus>`
	for _, b := range []string{"demo", "src"} {
		if w := s3req(t, s, "PUT", "/"+b+"?logging", granted); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	line := func() string {
		s.access.mu.Lock()
		defer s.access.mu.Unlock()
		if len(s.access.lines["demo"]) == 0 {
			return ""
		}
		return s.access.lines["demo"][len(s.access.lines["demo"])-1]
	}
	s3req(t, s, "PUT", "/src/from", "12345")
	s3req(t, s, "PUT", "/demo/k", "12345")
	id := initiateUpload(t, s, "demo", "big")
	for _, c := range []struct {
		method, path, want string
		headers            []string
	}{
		{"PUT", "/demo/k?tagging", "REST.PUT.OBJECT_TAGGING", nil}, {"GET", "/demo/k?acl", "REST.GET.ACL", nil},
		{"GET", "/demo/k?retention", "REST.GET.OBJECT_LOCK_RETENTION", nil}, {"GET", "/demo/k?legal-hold", "REST.GET.OBJECT_LOCK_LEGALHOLD", nil},
		{"GET", "/demo/k?attributes", "REST.GET.OBJECT_ATTRIBUTES", nil}, {"PUT", "/demo/big?partNumber=1&uploadId=" + id, "REST.PUT.PART", nil},
		{"PUT", "/demo/big?partNumber=1&uploadId=" + id, "REST.COPY.PART", []string{"x-amz-copy-source", "src/from"}},
		{"GET", "/demo/big?uploadId=" + id, "REST.GET.UPLOAD", nil}, {"POST", "/demo/other?uploads", "REST.POST.UPLOADS", nil},
	} {
		s3req(t, s, c.method, c.path, "", c.headers...)
		if got := line(); !strings.Contains(got, " "+c.want+" ") {
			t.Errorf("%s %s: no %s in %s", c.method, c.path, c.want, got)
		}
	}
	s.access.mu.Lock()
	src := s.access.lines["src"]
	s.access.mu.Unlock()
	if got := src[len(src)-1]; !strings.Contains(got, " REST.COPY.PART_GET from ") || !strings.Contains(got, " 200 - ") || !strings.Contains(got, " 5 ") {
		t.Errorf("the read half of a part's copy: %s", got)
	}
	s3req(t, s, "HEAD", "/demo/none", "")
	if got := line(); !strings.Contains(got, " 404 NoSuchKey - - ") {
		t.Errorf("a HEAD of nothing: %s", got)
	}
	asKey(t, s, "reader", "s3", "GET", "/demo/k", "")
	if got := line(); !strings.Contains(got, " arn:aws:iam::000000000000:role/reader ") || !strings.Contains(got, " SigV4 - AuthHeader ") {
		t.Errorf("a role's: %s", got)
	}
	later := fmt.Sprint(time.Now().Add(time.Hour).Unix())
	for query, want := range map[string]string{
		"AWSAccessKeyId=reader&Signature=x&Expires=" + later: " SigV2 - QueryString ",
		"X-Amz-Signature=x&X-Amz-Credential=reader%2F20261110%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Expires=600&X-Amz-Date=" + time.Now().UTC().Format("20060102T150405Z"): " SigV4 - QueryString ",
	} {
		if w := unsigned(s, "GET", "/demo/k?"+query); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if got := line(); !strings.Contains(got, want) {
			t.Errorf("presigned: %s", got)
		}
	}
	// What is delivered carries the grants asked for.
	s.deliverAccessLogs(time.Now())
	objects := s.objects.list("logs", "")
	if len(objects) != 2 || asKey(t, s, "reader", "s3", "GET", "/logs/"+objects[0].Key, "").Code != 200 || len(objects[0].ACL) != 2 {
		t.Errorf("%+v", objects)
	}
	s3req(t, s, "PUT", "/logs?acl", "", "x-amz-acl", "private")
	s3req(t, s, "PUT", "/logs?ownershipControls", ownership("BucketOwnerEnforced"))
	if w := s3req(t, s, "PUT", "/demo?logging", granted); w.Code != 400 {
		t.Errorf("grants in a bucket without ACLs: %d", w.Code)
	}
	// One that stops logging with lines waiting loses them.
	s3req(t, s, "PUT", "/demo?logging", "<BucketLoggingStatus/>")
	s.deliverAccessLogs(time.Now())
}

func TestEventsSayWhoAndWhat(t *testing.T) {
	s := newTestServer(t)
	lockBucket(t, s, "demo")
	s.createTestQueue("jobs")
	all := `<NotificationConfiguration><QueueConfiguration><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue><Event>s3:ObjectCreated:*</Event><Event>s3:ObjectRemoved:*</Event><Event>s3:ObjectRetention:*</Event><Event>s3:MultipartUpload:*</Event></QueueConfiguration></NotificationConfiguration>`
	if w := s3req(t, s, "PUT", "/demo?notification", all); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := s3req(t, s, "GET", "/demo?notification", "").Body.String(); !strings.Contains(got, "<Id>") {
		t.Errorf("a configuration without an id has none given: %s", got)
	}
	drain(s, "jobs")
	id := initiateUpload(t, s, "demo", "k")
	uploadPart(t, s, "demo", "k", id, 1, "part")
	if got := drain(s, "jobs")[0]; !strings.Contains(got, `"multipartUploadEventData":{`) || !strings.Contains(got, `"partNumber":1`) {
		t.Errorf("a part: %s", got)
	}
	r := httptest.NewRequest("PUT", "/demo/anon", strings.NewReader("x"))
	s.ServeHTTP(httptest.NewRecorder(), r)
	if got := drain(s, "jobs"); len(got) != 1 || !strings.Contains(got[0], `"principalId":"Anonymous"`) {
		t.Errorf("an anonymous upload: %v", got)
	}
	s3req(t, s, "PUT", "/demo/anon?retention", "<Retention><Mode>GOVERNANCE</Mode><RetainUntilDate>"+inDays(2)+"</RetainUntilDate></Retention>")
	if got := drain(s, "jobs"); len(got) != 1 || !strings.Contains(got[0], `"objectRetentionEventData":{"mode":"GOVERNANCE"`) {
		t.Errorf("a retention: %v", got)
	}
	// A queue that is gone, and a message larger than one takes, lose the event
	// and not the request.
	q, _ := s.createTestQueue("jobs")
	q.Attributes["MaximumMessageSize"] = "1024"
	s.saveTestQueue(q)
	if w := s3req(t, s, "PUT", "/demo/"+strings.Repeat("a", 900), "x"); w.Code != 200 || len(drain(s, "jobs")) != 0 {
		t.Errorf("a message too large: %d", w.Code)
	}
	s.store.Delete(q.QueueArn)
	if w := s3req(t, s, "PUT", "/demo/b", "x"); w.Code != 200 {
		t.Errorf("without the queue: %d", w.Code)
	}
}

func TestReplicationCopiesWhatARuleSays(t *testing.T) {
	s := newTestServer(t)
	for _, name := range []string{"src", "dst"} {
		if w := s3req(t, s, "PUT", "/"+name, "", "x-amz-object-ownership", "ObjectWriter"); w.Code != 200 {
			t.Fatal(w.Body)
		}
		s3req(t, s, "PUT", "/"+name+"?versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	}
	config := func(source, dest string) {
		t.Helper()
		doc := replicateTo(`<Rule><Status>Enabled</Status>` + everything + source + `<Destination><Bucket>arn:aws:s3:::dst</Bucket>` + dest + `</Destination></Rule>`)
		if w := s3req(t, s, "PUT", "/src?replication", doc); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	there := func(key string) *objectInfo {
		_, info, ok := s.objects.get("dst", key)
		if !ok {
			return nil
		}
		return &info
	}
	kms := []string{"x-amz-server-side-encryption", "aws:kms"}
	config("", `<StorageClass>GLACIER</StorageClass>`)
	if got := s3req(t, s, "GET", "/src?replication", "").Body.String(); !strings.Contains(got, "<ID>") {
		t.Errorf("a rule without an id has none given: %s", got)
	}
	s3req(t, s, "PUT", "/src/a", "x", "x-amz-acl", "public-read")
	if got := there("a"); got == nil || got.Headers["x-amz-storage-class"] != "GLACIER" || len(got.ACL) != 2 {
		t.Errorf("a storage class, and the ACL: %+v", got)
	}
	s3req(t, s, "PUT", "/src/b", "x", kms...)
	if there("b") != nil {
		t.Error("an object under a KMS key was copied without being asked for")
	}
	config(`<SourceSelectionCriteria><SseKmsEncryptedObjects><Status>Enabled</Status></SseKmsEncryptedObjects></SourceSelectionCriteria>`,
		`<Account>000000000000</Account><AccessControlTranslation><Owner>Destination</Owner></AccessControlTranslation><EncryptionConfiguration><ReplicaKmsKeyID>arn:aws:kms:us-east-1:000000000000:key/d</ReplicaKmsKeyID></EncryptionConfiguration>`)
	s3req(t, s, "PUT", "/src/c", "x", append(kms, "x-amz-acl", "public-read")...)
	if got := there("c"); got == nil || !strings.HasSuffix(got.Headers["x-amz-server-side-encryption-aws-kms-key-id"], "key/d") || got.ACL != nil {
		t.Errorf("another key, and another owner: %+v", got)
	}
	s3req(t, s, "PUT", "/src/c?acl", "", "x-amz-acl", "public-read")
	if got := there("c"); got.ACL != nil {
		t.Errorf("an ACL set later went to the other owner's copy: %+v", got.ACL)
	}
	// A change on the copy stays there, unless the rule at that end says.
	s3req(t, s, "PUT", "/dst/c?tagging", `<Tagging><TagSet><Tag><Key>there</Key><Value>1</Value></Tag></TagSet></Tagging>`)
	if got := s3req(t, s, "GET", "/src/c?tagging", "").Body.String(); strings.Contains(got, "there") {
		t.Errorf("%s", got)
	}
	back := func(status string) {
		doc := replicateTo(`<Rule><Status>Enabled</Status>` + everything + `<SourceSelectionCriteria><ReplicaModifications><Status>` + status + `</Status></ReplicaModifications></SourceSelectionCriteria><Destination><Bucket>arn:aws:s3:::src</Bucket></Destination></Rule>`)
		if w := s3req(t, s, "PUT", "/dst?replication", doc); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		s3req(t, s, "PUT", "/dst/c?tagging", `<Tagging><TagSet><Tag><Key>`+status+`</Key><Value>1</Value></Tag></TagSet></Tagging>`)
	}
	back("Disabled")
	if got := s3req(t, s, "GET", "/src/c?tagging", "").Body.String(); strings.Contains(got, "Disabled") {
		t.Errorf("%s", got)
	}
	back("Enabled")
	if got := s3req(t, s, "GET", "/src/c?tagging", "").Body.String(); !strings.Contains(got, "Enabled") {
		t.Errorf("%s", got)
	}
}

func TestAReplicationThatFailsSaysSo(t *testing.T) {
	s := newEnforcingServer(t, "")
	versionedBucket(t, s, "src", "dst")
	s.createTestQueue("jobs")
	q, _ := s.createTestQueue("jobs")
	q.Attributes["Policy"] = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"*"}]}`
	s.saveTestQueue(q)
	doc := replicateTo(`<Rule><Status>Enabled</Status><Filter><Prefix></Prefix></Filter><DeleteMarkerReplication><Status>Enabled</Status></DeleteMarkerReplication><Destination><Bucket>arn:aws:s3:::dst</Bucket><Metrics><Status>Enabled</Status></Metrics></Destination></Rule>`)
	if w := s3req(t, s, "PUT", "/src?replication", doc); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := s3req(t, s, "PUT", "/src?notification", `<NotificationConfiguration><QueueConfiguration><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue><Event>s3:Replication:*</Event></QueueConfiguration></NotificationConfiguration>`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	drain(s, "jobs")
	role := func(trusts, allows string) {
		query(t, s, "iam", "Action=DeleteRolePolicy&Version="+iamVersion+"&RoleName=copier&PolicyName=p")
		query(t, s, "iam", "Action=DeleteRole&Version="+iamVersion+"&RoleName=copier")
		query(t, s, "iam", "Action=CreateRole&Version="+iamVersion+"&RoleName=copier&AssumeRolePolicyDocument="+
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"`+trusts+`"},"Action":"sts:AssumeRole"}]}`)
		query(t, s, "iam", "Action=PutRolePolicy&Version="+iamVersion+"&RoleName=copier&PolicyName=p&PolicyDocument="+
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[`+allows+`],"Resource":["arn:aws:s3:::src/*","arn:aws:s3:::dst/*"]}]}`)
	}
	copyIt := `"s3:GetObjectVersionForReplication","s3:ReplicateObject"`
	tag := []string{"x-amz-tagging", "a=b"}
	for i, c := range []struct {
		what, trusts, allows string
		headers              []string
		want                 string
	}{
		{"another service's role", "ec2.amazonaws.com", copyIt, nil, "FAILED"},
		{"one that may not read", "s3.amazonaws.com", `"s3:ReplicateObject"`, nil, "FAILED"},
		{"tags without permission for them", "s3.amazonaws.com", copyIt, tag, "FAILED"},
		{"tags with it", "s3.amazonaws.com", copyIt + `,"s3:GetObjectVersionTagging","s3:ReplicateTags"`, tag, "COMPLETED"},
		{"no tags", "s3.amazonaws.com", copyIt, nil, "COMPLETED"},
	} {
		role(c.trusts, c.allows)
		key := fmt.Sprint("/src/", i)
		s3req(t, s, "PUT", key, "x", c.headers...)
		if got := s3req(t, s, "HEAD", key, "").Header().Get("x-amz-replication-status"); got != c.want {
			t.Errorf("%s: %q, want %s", c.what, got, c.want)
		}
		if events := drain(s, "jobs"); (len(events) == 1) != (c.want == "FAILED") {
			t.Errorf("%s: %d events", c.what, len(events))
		}
	}
	// A delete marker needs a permission of its own.
	s3req(t, s, "DELETE", "/src/4", "")
	if w := s3req(t, s, "GET", "/dst/4", ""); w.Code != 200 {
		t.Errorf("a marker the role may not copy: %d", w.Code)
	}
	s3req(t, s, "PUT", "/dst?versioning", `<VersioningConfiguration><Status>Suspended</Status></VersioningConfiguration>`)
	s3req(t, s, "PUT", "/src/last", "x")
	if got := s3req(t, s, "HEAD", "/src/last", "").Header().Get("x-amz-replication-status"); got != "FAILED" {
		t.Errorf("to a bucket that stopped versioning: %q", got)
	}
}

func TestReplicationTagFilters(t *testing.T) {
	tag := func(k string) string { return "<Tag><Key>" + k + "</Key><Value>1</Value></Tag>" }
	s := newTestServer(t)
	versionedBucket(t, s, "src", "dst")
	for filter, want := range map[string]string{
		"<Not>" + tag("a") + "</Not>":                                             "none b",
		"<Not><Or>" + tag("a") + tag("b") + "</Or></Not>":                         "none",
		"<And>" + tag("a") + tag("b") + "</And>":                                  "ab",
		"<And><Prefix></Prefix><Not>" + tag("b") + "</Not>" + tag("a") + "</And>": "a",
	} {
		doc := replicateTo(`<Rule><Status>Enabled</Status><Filter>` + filter + `</Filter><DeleteMarkerReplication><Status>Disabled</Status></DeleteMarkerReplication><Destination><Bucket>arn:aws:s3:::dst</Bucket></Destination></Rule>`)
		if w := s3req(t, s, "PUT", "/src?replication", doc); w.Code != 200 {
			t.Fatalf("%s: %d %s", filter, w.Code, w.Body)
		}
		var got []string
		for _, key := range []string{"none", "a", "b", "ab"} {
			var h []string
			if tags := map[string]string{"a": "a=1", "b": "b=1", "ab": "a=1&b=1"}[key]; tags != "" {
				h = []string{"x-amz-tagging", tags}
			}
			id := s3req(t, s, "PUT", "/src/"+key, "x", h...).Header().Get("x-amz-version-id")
			if _, _, ok := s.objects.getVersion("dst", key, id); ok {
				got = append(got, key)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", filter, got, want)
		}
	}
}

func TestACLRefusals(t *testing.T) {
	s := aclBucket(t)
	s3req(t, s, "PUT", "/demo/k", "x")
	doc := func(owner, grants string) string {
		return "<AccessControlPolicy><Owner><ID>" + owner + "</ID></Owner><AccessControlList>" + grants + "</AccessControlList></AccessControlPolicy>"
	}
	grant := func(who, permission string) string {
		return "<Grant><Grantee>" + who + "</Grantee><Permission>" + permission + "</Permission></Grant>"
	}
	me := "<ID>" + s.s3OwnerID() + "</ID>"
	for name, d := range map[string]string{
		"another owner":     doc("abc", grant(me, "READ")),
		"no such right":     doc("", grant(me, "FLY")),
		"another account's": doc("", grant("<ID>abc</ID>", "READ")),
		"too many":          doc("", strings.Repeat(grant(me, "READ"), 101)),
	} {
		if w := s3req(t, s, "PUT", "/demo/k?acl", d); w.Code < 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := unsigned(s, "PUT", "/demo/k?acl"); w.Code != 403 {
		t.Errorf("anonymous: %d", w.Code)
	}
	// Full control is every right there is.
	if w := s3req(t, s, "PUT", "/demo/k?acl", doc("", grant("<URI>"+groupEverybody+"</URI>", "FULL_CONTROL"))); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, q := range []string{"", "?acl"} {
		if w := unsigned(s, "GET", "/demo/k"+q); w.Code != 200 {
			t.Errorf("anonymous with full control, %q: %d", q, w.Code)
		}
	}
	// The log group is S3's log delivery and nobody else.
	s3req(t, s, "PUT", "/demo?acl", "", "x-amz-acl", "log-delivery-write")
	if w := unsigned(s, "PUT", "/demo/new"); w.Code != 403 {
		t.Errorf("anonymous, as the log group: %d", w.Code)
	}
	if d := s.serviceMay("events.amazonaws.com", "s3:PutObject", "arn:aws:s3:::demo/x", ""); d.Allowed {
		t.Error("another service, as the log group")
	}
}

func TestListingRefusalsAndOwners(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	s3req(t, s, "PUT", "/demo/k", "x")
	for _, q := range []string{"max-keys=many", "max-keys=-1", "encoding-type=utf", "versions&version-id-marker=x"} {
		if w := s3req(t, s, "GET", "/demo?"+q, ""); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
	for q, owned := range map[string]bool{"": true, "?list-type=2": false, "?list-type=2&fetch-owner=true": true} {
		if got := s3req(t, s, "GET", "/demo"+q, "").Body.String(); strings.Contains(got, "<Owner>") != owned {
			t.Errorf("%q: %s", q, got)
		}
	}
}

func TestDeliveriesThatAreNoLongerAllowed(t *testing.T) {
	s := newEnforcingServer(t, "")
	versionedBucket(t, s, "src", "dst")
	makeBucket(t, s, "logs")
	q, _ := s.createTestQueue("jobs")
	allow := func(service, action string) string {
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"` + service + `"},"Action":"` + action + `","Resource":"*"}]}`
	}
	q.Attributes["Policy"] = allow("s3.amazonaws.com", "sqs:SendMessage")
	s.saveTestQueue(q)
	s3req(t, s, "PUT", "/logs?policy", strings.Replace(allow("logging.s3.amazonaws.com", "s3:PutObject"), `"*"`, `"arn:aws:s3:::logs/*"`, 1))
	if w := s3req(t, s, "PUT", "/src?notification", `<NotificationConfiguration><QueueConfiguration><Queue>arn:aws:sqs:us-east-1:000000000000:jobs</Queue><Event>s3:ObjectCreated:*</Event></QueueConfiguration></NotificationConfiguration>`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if got := s3req(t, s, "GET", "/src?notification", "").Body.String(); strings.Contains(got, "<Id></Id>") {
		t.Errorf("an empty id: %s", got)
	}
	if w := s3req(t, s, "PUT", "/src?logging", `<BucketLoggingStatus><LoggingEnabled><TargetBucket>logs</TargetBucket><TargetPrefix></TargetPrefix></LoggingEnabled></BucketLoggingStatus>`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	drain(s, "jobs")
	s3req(t, s, "PUT", "/src/a", "x")
	s.deliverAccessLogs(time.Now())
	if m, l := len(drain(s, "jobs")), len(s.objects.list("logs", "")); m != 1 || l != 1 {
		t.Fatalf("while allowed: %d messages, %d logs", m, l)
	}
	q.Attributes["Policy"] = ""
	s.saveTestQueue(q)
	s3req(t, s, "DELETE", "/logs?policy", "")
	s3req(t, s, "PUT", "/src/b", "x")
	s.deliverAccessLogs(time.Now())
	if m, l := len(drain(s, "jobs")), len(s.objects.list("logs", "")); m != 0 || l != 1 {
		t.Errorf("once the policies are gone: %d messages, %d logs", m, l)
	}
}

func TestReplicationNeedsEachPermission(t *testing.T) {
	s := newEnforcingServer(t, "")
	for _, name := range []string{"src", "dst"} {
		w := s3req(t, s, "PUT", "/"+name, "", "x-amz-object-ownership", "ObjectWriter", "x-amz-bucket-object-lock-enabled", "true")
		if w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	doc := replicateTo(`<Rule><Status>Enabled</Status>` + everything + `<Destination><Bucket>arn:aws:s3:::dst</Bucket></Destination></Rule>`)
	if w := s3req(t, s, "PUT", "/src?replication", doc); w.Code != 200 {
		t.Fatal(w.Body)
	}
	query(t, s, "iam", "Action=CreateRole&Version="+iamVersion+"&RoleName=copier&AssumeRolePolicyDocument="+
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`)
	may := func(read, write string) {
		query(t, s, "iam", "Action=PutRolePolicy&Version="+iamVersion+"&RoleName=copier&PolicyName=p&PolicyDocument="+
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[`+read+`],"Resource":"arn:aws:s3:::src/*"},{"Effect":"Allow","Action":[`+write+`],"Resource":"arn:aws:s3:::dst/*"}]}`)
	}
	read, write := `"s3:GetObjectVersionForReplication"`, `"s3:ReplicateObject"`
	status := func(key string) string {
		return s3req(t, s, "HEAD", "/src/"+key, "").Header().Get("x-amz-replication-status")
	}
	public, held := []string{"x-amz-acl", "public-read"}, []string{"x-amz-object-lock-legal-hold", "ON", "Content-MD5", md5OfX}
	for i, c := range []struct {
		read, write string
		headers     []string
		want        string
	}{
		{read, write, nil, "COMPLETED"},
		{read, write, public, "FAILED"}, {read + `,"s3:GetObjectVersionAcl"`, write, public, "COMPLETED"},
		{read, write, held, "FAILED"}, {read + `,"s3:GetObjectRetention","s3:GetObjectLegalHold"`, write, held, "COMPLETED"},
	} {
		may(c.read, c.write)
		key := fmt.Sprint(i)
		s3req(t, s, "PUT", "/src/"+key, "x", c.headers...)
		if got := status(key); got != c.want {
			t.Errorf("%v with %s: %q, want %s", c.headers, c.read, got, c.want)
		}
	}
	// A change afterwards goes to the copy, while the role may still write it.
	acl := func() int {
		_, info, _ := s.objects.get("dst", "0")
		return len(info.ACL)
	}
	s3req(t, s, "PUT", "/src/0?acl", "", "x-amz-acl", "public-read")
	if acl() != 0 {
		t.Error("a change was copied by a role that may not")
	}
	may(read, write+`,"s3:ReplicateTags"`)
	s3req(t, s, "PUT", "/src/0?acl", "", "x-amz-acl", "public-read")
	if acl() != 2 {
		t.Errorf("a change of ACL: %d grants on the copy", acl())
	}
}

func TestSmallS3Answers(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "plain")
	versionedBucket(t, s, "dst")
	rule := replicateTo(`<Rule><Status>Enabled</Status><Prefix></Prefix><Destination><Bucket>arn:aws:s3:::dst</Bucket></Destination></Rule>`)
	if w := s3req(t, s, "PUT", "/plain?replication", rule); w.Code != 400 || !strings.Contains(w.Body.String(), "ersioning") {
		t.Errorf("replication without versioning: %d %s", w.Code, w.Body)
	}
	if w := s3req(t, s, "PUT", "/far", `<CreateBucketConfiguration><LocationConstraint>eu-west-1</LocationConstraint></CreateBucketConfiguration>`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	s3req(t, s, "PUT", "/far?policy", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"logging.s3.amazonaws.com"},"Action":"s3:PutObject","Resource":"arn:aws:s3:::far/*"}]}`)
	if w := s3req(t, s, "PUT", "/plain?logging", `<BucketLoggingStatus><LoggingEnabled><TargetBucket>far</TargetBucket><TargetPrefix></TargetPrefix></LoggingEnabled></BucketLoggingStatus>`); w.Code != 403 || !strings.Contains(w.Body.String(), "CrossLocation") {
		t.Errorf("logs to another region: %d", w.Code)
	}
	lockBucket(t, s, "locked")
	if w := s3req(t, s, "PUT", "/locked/k", "x", "x-amz-object-lock-retain-until-date", inDays(3), "Content-MD5", md5OfX); w.Code != 400 {
		t.Errorf("a date without a mode: %d", w.Code)
	}
	for _, h := range [][]string{{"Origin", "http://x"}, {"Access-Control-Request-Method", "GET"}} {
		r := httptest.NewRequest("OPTIONS", "/plain/k", nil)
		r.Header.Set(h[0], h[1])
		w := httptest.NewRecorder()
		if s.ServeHTTP(w, r); w.Code != 400 {
			t.Errorf("a preflight with only %v: %d", h, w.Code)
		}
	}
	// A routing rule with no condition is every request's, and a precondition
	// is the website's as it is the bucket's.
	s3req(t, s, "PUT", "/plain/i.html", "x")
	site := func(more string) {
		if w := s3req(t, s, "PUT", "/plain?website", `<WebsiteConfiguration><IndexDocument><Suffix>i.html</Suffix></IndexDocument>`+more+`</WebsiteConfiguration>`); w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	get := func(path string, h ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "plain.s3-website-us-east-1.localhost:4702"
		for i := 0; i < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	site("")
	if w := get("/", "If-Match", `"other"`); w.Code != 412 {
		t.Errorf("a precondition: %d %s", w.Code, w.Body)
	}
	if w := get("/none"); w.Code != 404 || !strings.Contains(w.Body.String(), "<li>Key: none</li>") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	site(`<RoutingRules><RoutingRule><Redirect><HostName>else.where</HostName></Redirect></RoutingRule></RoutingRules>`)
	if w := get("/i.html"); w.Code != 301 || w.Header().Get("Location") != "http://else.where/i.html" {
		t.Errorf("%d %s", w.Code, w.Header())
	}
}

// If-Match, If-None-Match and the two dates on a read. Nimbus ignored all four
// until 2026-12-23, so a client that asked "only if it changed" was sent the
// whole object every time.
func TestAReadHonoursItsConditions(t *testing.T) {
	s := newTestServer(t)
	makeBucket(t, s, "demo")
	etag := s3req(t, s, "PUT", "/demo/k", "x").Header().Get("ETag")
	when := s3req(t, s, "HEAD", "/demo/k", "").Header().Get("Last-Modified")
	at, _ := time.Parse(time.RFC1123, when)
	before, after := at.Add(-time.Hour).Format(time.RFC1123), at.Add(time.Hour).Format(time.RFC1123)
	for _, c := range []struct {
		headers []string
		want    int
	}{
		{[]string{"If-Match", etag}, 200}, {[]string{"If-Match", "*"}, 200}, {[]string{"If-Match", `"other"`}, 412}, {[]string{"If-Match", `"other", ` + etag}, 200},
		{[]string{"If-None-Match", etag}, 304}, {[]string{"If-None-Match", strings.Trim(etag, `"`)}, 304}, {[]string{"If-None-Match", "*"}, 304}, {[]string{"If-None-Match", `"other"`}, 200},
		{[]string{"If-Modified-Since", when}, 304}, {[]string{"If-Modified-Since", before}, 200}, {[]string{"If-Modified-Since", "soon"}, 200},
		{[]string{"If-Unmodified-Since", when}, 200}, {[]string{"If-Unmodified-Since", before}, 412}, {[]string{"If-Unmodified-Since", after}, 200},
		// An ETag decides alone when a date is beside it.
		{[]string{"If-Match", etag, "If-Unmodified-Since", before}, 200}, {[]string{"If-None-Match", `"other"`, "If-Modified-Since", after}, 200},
		{[]string{"If-None-Match", etag, "Range", "bytes=0-0"}, 304},
	} {
		for _, method := range []string{"GET", "HEAD"} {
			w := s3req(t, s, method, "/demo/k", "", c.headers...)
			if w.Code != c.want {
				t.Errorf("%s %v: %d, want %d", method, c.headers, w.Code, c.want)
			}
			if w.Code == 304 && (w.Body.Len() != 0 || w.Header().Get("ETag") != etag || w.Header().Get("Content-Length") != "") {
				t.Errorf("%s %v: %q %v", method, c.headers, w.Body, w.Header())
			}
			if w.Code == 412 && w.Header().Get("Content-Length") == "1" {
				t.Errorf("%s %v: the refusal has the object's length", method, c.headers)
			}
		}
	}
}
