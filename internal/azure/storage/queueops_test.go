package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// What the queue service does beyond put, get and delete. Every rule here is
// from Microsoft's queue pages, read 2026-12-22, and every one was measured
// wrong or missing that day with azure-storage-queue 12.16.0b1 and az 2.90.0.

func ownerQueue(t *testing.T, h *Handler, method, target, body string, meta ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer open")
	for i := 0; i+1 < len(meta); i += 2 {
		req.Header.Set("x-ms-meta-"+meta[i], meta[i+1])
	}
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceQueue})
	return rec
}

func messagesIn(t *testing.T, rec *httptest.ResponseRecorder) []queueMessageItem {
	t.Helper()
	var out queueMessagesList
	if err := xml.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	return out.Messages
}

const msgBody = "<QueueMessage><MessageText>one</MessageText></QueueMessage>"

func wantRefusal(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status || rec.Header().Get("x-ms-error-code") != code {
		t.Errorf("%s = %d %s, want %d %s: %s", what, rec.Code, rec.Header().Get("x-ms-error-code"), status, code, rec.Body)
	}
}

func TestUpdateMessageExtendsAndRewrites(t *testing.T) {
	h, a := queueFixture(t)
	ownerQueue(t, h, "POST", "/q1/messages", msgBody)
	m := messagesIn(t, ownerQueue(t, h, "GET", "/q1/messages?visibilitytimeout=1", ""))[0]

	target := "/q1/messages/" + m.MessageID + "?visibilitytimeout=600&popreceipt="
	rec := ownerQueue(t, h, "PUT", target+url.QueryEscape(m.PopReceipt),
		"<QueueMessage><MessageText>two</MessageText></QueueMessage>")
	if rec.Code != 204 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	receipt := rec.Header().Get("x-ms-popreceipt")
	if receipt == "" || receipt == m.PopReceipt {
		t.Errorf("the update answered receipt %q, want a new one", receipt)
	}
	next, err := http.ParseTime(rec.Header().Get("x-ms-time-next-visible"))
	if err != nil || time.Until(next) < 9*time.Minute || time.Until(next) > 11*time.Minute {
		t.Errorf("x-ms-time-next-visible = %q, want about ten minutes from now", rec.Header().Get("x-ms-time-next-visible"))
	}
	got := a.Queue("q1").messages[0]
	if got.Text != "two" || got.DequeueCount != 1 || !got.Visible.After(time.Now().Add(9*time.Minute)) {
		t.Errorf("stored %+v, want the new text, one dequeue, hidden for ten minutes", got)
	}

	// The old receipt is spent, for an update and for a delete alike; the
	// new one works for both.
	wantRefusal(t, "an update with the spent receipt",
		ownerQueue(t, h, "PUT", target+url.QueryEscape(m.PopReceipt), msgBody), 404, "MessageNotFound")
	wantRefusal(t, "a delete with the spent receipt",
		ownerQueue(t, h, "DELETE", "/q1/messages/"+m.MessageID+"?popreceipt="+url.QueryEscape(m.PopReceipt), ""), 404, "MessageNotFound")

	// No body changes the visibility and leaves the text.
	rec = ownerQueue(t, h, "PUT", "/q1/messages/"+m.MessageID+"?visibilitytimeout=0&popreceipt="+url.QueryEscape(receipt), "")
	if rec.Code != 204 {
		t.Fatalf("update without a body: %d %s", rec.Code, rec.Body)
	}
	again := messagesIn(t, ownerQueue(t, h, "GET", "/q1/messages", ""))
	if len(again) != 1 || again[0].MessageText != "two" || again[0].DequeueCount != 2 {
		t.Errorf("after visibility 0 a reader got %+v, want the message with its text", again)
	}
}

func TestUpdateMessageRefusals(t *testing.T) {
	h, _ := queueFixture(t)
	ownerQueue(t, h, "POST", "/q1/messages?messagettl=100", msgBody)
	m := messagesIn(t, ownerQueue(t, h, "GET", "/q1/messages", ""))[0]
	base, pr := "/q1/messages/"+m.MessageID+"?", "popreceipt="+url.QueryEscape(m.PopReceipt)
	for _, c := range []struct {
		what, target, body string
		status             int
		code               string
	}{
		{"no receipt", base + "visibilitytimeout=1", msgBody, 400, "MissingRequiredQueryParameter"},
		{"no visibility", base + pr, msgBody, 400, "MissingRequiredQueryParameter"},
		{"negative visibility", base + pr + "&visibilitytimeout=-1", msgBody, 400, "OutOfRangeQueryParameterValue"},
		{"over seven days", base + pr + "&visibilitytimeout=604801", msgBody, 400, "OutOfRangeQueryParameterValue"},
		{"not a number", base + pr + "&visibilitytimeout=soon", msgBody, 400, "InvalidQueryParameterValue"},
		{"past the expiry", base + pr + "&visibilitytimeout=200", msgBody, 400, "OutOfRangeQueryParameterValue"},
		{"bad XML", base + pr + "&visibilitytimeout=1", "<nope", 400, "InvalidXmlDocument"},
		{"too large", base + pr + "&visibilitytimeout=1", bigMessage(65537), 400, "MessageTooLarge"},
		{"another message", "/q1/messages/nobody?" + pr + "&visibilitytimeout=1", msgBody, 404, "MessageNotFound"},
		{"no such queue", "/ghost/messages/x?" + pr + "&visibilitytimeout=1", msgBody, 404, "QueueNotFound"},
		{"no message named", "/q1/messages?" + pr + "&visibilitytimeout=1", msgBody, 400, "InvalidUri"},
	} {
		wantRefusal(t, c.what, ownerQueue(t, h, "PUT", c.target, c.body), c.status, c.code)
	}
	// Seven days is the limit also for a message with no expiry to run into.
	never := messagesIn(t, ownerQueue(t, h, "POST", "/q2/messages?messagettl=-1", msgBody))[0]
	for i, secs := range []string{"604801", "604800"} {
		want := []int{400, 204}[i]
		rec := ownerQueue(t, h, "PUT", "/q2/messages/"+never.MessageID+"?visibilitytimeout="+secs+"&popreceipt="+url.QueryEscape(never.PopReceipt), "")
		if rec.Code != want {
			t.Errorf("hiding for %s seconds: %d, want %d", secs, rec.Code, want)
		}
	}
	// None of them spent the receipt.
	if rec := ownerQueue(t, h, "PUT", base+pr+"&visibilitytimeout=1", msgBody); rec.Code != 204 {
		t.Errorf("a refused update changed the message: %d %s", rec.Code, rec.Body)
	}
}

func bigMessage(n int) string {
	return "<QueueMessage><MessageText>" + strings.Repeat("x", n) + "</MessageText></QueueMessage>"
}

// messagettl=-1 means "never expires". It was read as one second ago: the
// put answered 201 and the message was gone.
func TestAMessageCanNeverExpire(t *testing.T) {
	h, a := queueFixture(t)
	rec := ownerQueue(t, h, "POST", "/q1/messages?messagettl=-1", msgBody)
	if rec.Code != 201 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if exp := messagesIn(t, rec)[0].ExpirationTime; !strings.Contains(exp, "9999") {
		t.Errorf("ExpirationTime = %q, want the year 9999", exp)
	}
	if n := a.Queue("q1").Len(); n != 1 {
		t.Errorf("%d messages, want the one that never expires", n)
	}
}

func TestQueueParametersOutOfRange(t *testing.T) {
	h, a := queueFixture(t)
	const code = "OutOfRangeQueryParameterValue"
	for _, q := range []string{"messagettl=0", "messagettl=-2", "visibilitytimeout=-1", "visibilitytimeout=604801&messagettl=-1",
		"visibilitytimeout=20&messagettl=10", "visibilitytimeout=10&messagettl=10"} {
		wantRefusal(t, "put "+q, ownerQueue(t, h, "POST", "/q1/messages?"+q, msgBody), 400, code)
	}
	wantRefusal(t, "put messagettl=soon", ownerQueue(t, h, "POST", "/q1/messages?messagettl=soon", msgBody), 400, "InvalidQueryParameterValue")
	wantRefusal(t, "a message over 64 KiB", ownerQueue(t, h, "POST", "/q1/messages", bigMessage(65537)), 400, "MessageTooLarge")
	wantRefusal(t, "a message over the read limit", ownerQueue(t, h, "POST", "/q1/messages", bigMessage(2<<20)), 400, "MessageTooLarge")
	if n := a.Queue("q1").Len(); n != 0 {
		t.Fatalf("%d refused messages were stored", n)
	}
	if rec := ownerQueue(t, h, "POST", "/q1/messages?visibilitytimeout=0&messagettl=1", bigMessage(65536)); rec.Code != 201 {
		t.Errorf("exactly 64 KiB: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []string{"visibilitytimeout=0", "visibilitytimeout=604801", "numofmessages=0", "numofmessages=33", "peekonly=true&numofmessages=33"} {
		wantRefusal(t, "get "+q, ownerQueue(t, h, "GET", "/q1/messages?"+q, ""), 400, code)
	}
	if rec := ownerQueue(t, h, "GET", "/q1/messages?numofmessages=32&visibilitytimeout=604800", ""); rec.Code != 200 {
		t.Errorf("the largest allowed get: %d %s", rec.Code, rec.Body)
	}
}

func TestSetQueueMetadataReplacesIt(t *testing.T) {
	h, a := queueFixture(t)
	var told []string
	h.OnNameChange = func(_, kind, name, action string) { told = append(told, kind+" "+name+" "+action) }
	ownerQueue(t, h, "PUT", "/orders", "", "a", "1")
	if rec := ownerQueue(t, h, "PUT", "/orders?comp=metadata", "", "b", "2"); rec.Code != 204 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	got := ownerQueue(t, h, "GET", "/orders?comp=metadata", "")
	if got.Header()["x-ms-meta-b"] == nil || got.Header()["x-ms-meta-a"] != nil {
		t.Errorf("metadata reads %v, want b alone", got.Header())
	}
	if strings.Join(told, ",") != "queue orders create,queue orders metadata" {
		t.Errorf("ARM was told %v", told)
	}
	wantRefusal(t, "metadata on a missing queue", ownerQueue(t, h, "PUT", "/ghost?comp=metadata", "", "b", "2"), 404, "QueueNotFound")
	wantRefusal(t, "an unknown comp", ownerQueue(t, h, "PUT", "/ghost?comp=nonsense", ""), 400, "InvalidUri")
	if a.Queue("ghost") != nil {
		t.Error("a request that is not Create Queue made a queue")
	}
}

func TestCreateQueueAgainComparesTheMetadata(t *testing.T) {
	h, a := queueFixture(t)
	for _, c := range []struct {
		value string
		want  int
	}{{"1", 201}, {"1", 204}, {"2", 409}} {
		rec := ownerQueue(t, h, "PUT", "/orders", "", "a", c.value)
		if rec.Code != c.want {
			t.Errorf("a=%s: %d, want %d", c.value, rec.Code, c.want)
		}
	}
	wantRefusal(t, "no metadata over some", ownerQueue(t, h, "PUT", "/orders", ""), 409, "QueueAlreadyExists")
	if m := a.Queue("orders").Meta(); m["a"] != "1" {
		t.Errorf("a refused create left %v", m)
	}
	// ARM keeps the case a name was given in; the data plane lower-cases it.
	a.Queue("orders").SetMetadata(map[string]string{"Owner": "x"})
	if rec := ownerQueue(t, h, "PUT", "/orders", "", "owner", "x"); rec.Code != 204 {
		t.Errorf("the same name in another case: %d", rec.Code)
	}
}

func TestAQueueNameIsChecked(t *testing.T) {
	h, a := queueFixture(t)
	n := len(a.Queues())
	for _, name := range []string{"ab", "Bad", "bad_name", "-bad", "bad-", "bad--name", strings.Repeat("a", 64)} {
		wantRefusal(t, name, ownerQueue(t, h, "PUT", "/"+name, ""), 400, "OutOfRangeInput")
	}
	if len(a.Queues()) != n {
		t.Error("a refused name was created")
	}
	for _, name := range []string{"abc", "0-a-1", strings.Repeat("a", 63)} {
		if rec := ownerQueue(t, h, "PUT", "/"+name, ""); rec.Code != 201 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestListQueuesInPages(t *testing.T) {
	h, _ := queueFixture(t) // q1 and q2
	ownerQueue(t, h, "PUT", "/qaa", "", "k", "v")
	type page struct {
		Prefix, Marker, NextMarker string
		MaxResults                 int
		Queues                     []struct {
			Name     string
			Metadata struct {
				K string `xml:"k"`
			}
		} `xml:"Queues>Queue"`
	}
	read := func(query string) (p page, raw string) {
		rec := ownerQueue(t, h, "GET", "/?comp=list"+query, "")
		if rec.Code != 200 || xml.Unmarshal(rec.Body.Bytes(), &p) != nil {
			t.Fatalf("list%s: %d %s", query, rec.Code, rec.Body)
		}
		return p, rec.Body.String()
	}
	one, _ := read("&maxresults=2&prefix=q")
	if len(one.Queues) != 2 || one.NextMarker == "" || one.MaxResults != 2 || one.Prefix != "q" {
		t.Fatalf("first page %+v", one)
	}
	two, _ := read("&maxresults=2&prefix=q&marker=" + url.QueryEscape(one.NextMarker))
	if len(two.Queues) != 1 || two.Queues[0].Name != "qaa" || two.NextMarker != "" || two.Marker != one.NextMarker {
		t.Errorf("second page %+v", two)
	}
	exact, _ := read("&maxresults=3")
	if len(exact.Queues) != 3 || exact.NextMarker != "" {
		t.Errorf("a page that holds the last queue has a next one: %+v", exact)
	}
	if _, raw := read(""); strings.Contains(raw, "<Metadata>") {
		t.Errorf("metadata nobody asked for: %s", raw)
	}
	if all, _ := read("&include=metadata"); all.Queues[2].Metadata.K != "v" {
		t.Errorf("include=metadata gave %+v", all.Queues)
	}
	wantRefusal(t, "maxresults=0", ownerQueue(t, h, "GET", "/?comp=list&maxresults=0", ""), 400, "OutOfRangeQueryParameterValue")
}

const readersACL = `<SignedIdentifiers><SignedIdentifier><Id>readers</Id>` +
	`<AccessPolicy><Expiry>2099-01-01T00:00:00Z</Expiry><Permission>r</Permission></AccessPolicy>` +
	`</SignedIdentifier></SignedIdentifiers>`

func TestAQueuesACLIsStoredAndRead(t *testing.T) {
	h, a := queueFixture(t)
	if rec := ownerQueue(t, h, "PUT", "/q1?comp=acl", readersACL); rec.Code != 204 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	got := ownerQueue(t, h, "GET", "/q1?comp=acl", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), "<Id>readers</Id>") || !strings.Contains(got.Body.String(), "<Permission>r</Permission>") {
		t.Fatalf("get: %d %s", got.Code, got.Body)
	}
	six := strings.Repeat("<SignedIdentifier><Id>p</Id></SignedIdentifier>", 6)
	if rec := ownerQueue(t, h, "PUT", "/q1?comp=acl", "<SignedIdentifiers>"+six+"</SignedIdentifiers>"); rec.Code != 400 {
		t.Errorf("six policies: %d", rec.Code)
	}
	if len(a.Queue("q1").Policies()) != 1 {
		t.Error("a refused ACL replaced the one there was")
	}
	ownerQueue(t, h, "PUT", "/q1?comp=acl", "")
	if len(a.Queue("q1").Policies()) != 0 {
		t.Error("an empty ACL did not clear it")
	}
	wantRefusal(t, "set on a missing queue", ownerQueue(t, h, "PUT", "/ghost?comp=acl", ""), 404, "QueueNotFound")
	wantRefusal(t, "get on a missing queue", ownerQueue(t, h, "GET", "/ghost?comp=acl", ""), 404, "QueueNotFound")
	if a.Queue("ghost") != nil {
		t.Error("Set Queue ACL made a queue")
	}
}

// A queue SAS that names a stored policy takes its letters and expiry from
// it, and a policy the queue does not hold revokes the token. A CONTAINER of
// the queue's name holding such a policy says nothing about the queue.
func TestAQueueSASCanNameAStoredPolicy(t *testing.T) {
	h, a := queueFixture(t)
	ownerQueue(t, h, "PUT", "/q1?comp=acl", readersACL)
	sas := sasQueryFor(t, a, &sasToken{identifier: "readers"}, ServiceQueue, "q1")
	if rec := queueCall(t, h, "GET", "/q1/messages", "peekonly=true", "", sas); rec.Code != 200 {
		t.Fatalf("a peek under the policy: %d %s", rec.Code, rec.Body)
	}
	wantRefusal(t, "a put the policy does not grant", queueCall(t, h, "POST", "/q1/messages", "", msgBody, sas), 403, "AuthorizationPermissionMismatch")
	c, _ := a.CreateContainer("q1", nil, "")
	c.SetAccess("", []AccessPolicy{{ID: "other", Expiry: "2099-01-01T00:00:00Z", Permission: "r"}})
	gone := queueCall(t, h, "GET", "/q1/messages", "peekonly=true", "",
		sasQueryFor(t, a, &sasToken{identifier: "other"}, ServiceQueue, "q1"))
	if gone.Code != 403 || !strings.Contains(gone.Body.String(), "queue") || !strings.Contains(gone.Body.String(), "holds no policy") {
		t.Errorf("a policy the queue does not hold: %d %s", gone.Code, gone.Body)
	}
	ownerQueue(t, h, "PUT", "/q1?comp=acl", "")
	if rec := queueCall(t, h, "GET", "/q1/messages", "peekonly=true", "", sas); rec.Code != 403 {
		t.Errorf("the token outlived its policy: %d", rec.Code)
	}
	// No SAS reaches the ACL itself: neither page lists it, as for a table.
	full := sasQueryFor(t, a, &sasToken{perms: "raup", expiry: sasFar}, ServiceQueue, "q1")
	for _, method := range []string{"GET", "PUT"} {
		if rec := queueCall(t, h, method, "/q1", "comp=acl", "", full); rec.Code != 403 {
			t.Errorf("%s ACL with a SAS: %d", method, rec.Code)
		}
	}
}

// Update needs `u` and `p` together: "Use the Process permission with Update
// so that you can first get the message that you want to update."
func TestUpdateMessageNeedsBothLetters(t *testing.T) {
	for perms, want := range map[string]int{"u": 403, "p": 403, "ra": 403, "up": 204} {
		h, a := queueFixture(t)
		m := a.Queue("q1").Put("x", time.Hour, 0)
		sas := sasQueryFor(t, a, &sasToken{perms: perms, expiry: sasFar}, ServiceQueue, "q1")
		rec := queueCall(t, h, "PUT", "/q1/messages/"+m.ID, "visibilitytimeout=1&popreceipt="+m.PopReceipt, msgBody, sas)
		if rec.Code != want {
			t.Errorf("sp=%s: %d, want %d: %s", perms, rec.Code, want, rec.Body)
		}
	}
}

// What a caller is handed must not change under it: the next reader of the
// queue changes the message itself.
func TestAMessageHandedOutIsACopy(t *testing.T) {
	a := NewStore().CreateAccount("st")
	q, _ := a.CreateQueue("q", nil)
	put := q.Put("x", time.Hour, 0)
	got := q.Get(1, 0, false)[0]
	q.Get(1, 0, false)
	if put.DequeueCount != 0 || got.DequeueCount != 1 {
		t.Errorf("handed out: %d and %d dequeues, want 0 and 1", put.DequeueCount, got.DequeueCount)
	}
}
