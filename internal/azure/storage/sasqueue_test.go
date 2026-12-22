package storage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The QUEUE and TABLE service SAS.
//
// Both were refused wholesale until 2026-12-15 -- and the refusal was
// MISLEADING rather than wrong, which is why it was worth fixing: a real
// queue or table service SAS carries NO `sr` at all, so Nimbus answered
// "SAS token has neither a signed resource (sr) nor account fields
// (ss/srt)", blaming a field the token is not supposed to have. The gate
// that names the real reason, further down authorizeSAS, was never
// reached. Measured with az 2.90.0 against a live server before the
// change.
//
// The layouts were settled by ORACLE before anything was built,
// reproducing each real signature offline from the account key. Two
// independent clients agree on each:
//
//	QUEUE, 8 fields, no trailing newline:
//	  sp|st|se|/queue/{account}/{queue}|si|sip|spr|sv
//	  az sv=2026-04-06 and azure-storage-queue 12.18.1 sv=2026-10-06
//
//	TABLE, 12 fields, no trailing newline:
//	  sp|st|se|/table/{account}/{table}|si|sip|spr|sv|spk|srk|epk|erk
//	  az sv=2019-02-02 and azure-data-tables 12.7.0
//
// So neither takes the `sr`/`sst`/`ses` or the five response-header
// override fields the BLOB service layout carries, and the table's four
// key-range fields are present even when unset -- Microsoft:
// "String-to-sign for a table must include the additional parameters,
// even if they're empty strings."

// sasQueryFor signs a token for a service other than blob.
func sasQueryFor(t *testing.T, a *Account, tok *sasToken, svc Service, resource string) string {
	t.Helper()
	if tok.version == "" {
		tok.version = "2026-04-06"
	}
	sts, _ := tok.stringToSign(sasService, a.Name, svc, resource, "")
	sig, err := Sign(a.Keys[0], sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sv": {tok.version}, "sig": {sig}}
	for k, v := range map[string]string{
		"sp": tok.perms, "se": tok.expiry, "st": tok.start, "sip": tok.ip,
		"spr": tok.protocol, "si": tok.identifier,
		"spk": tok.startPK, "srk": tok.startRK, "epk": tok.endPK, "erk": tok.endRK,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

func queueFixture(t *testing.T) (*Handler, *Account) {
	t.Helper()
	store := NewStore()
	a := store.CreateAccount("stnimbus")
	if _, ok := a.CreateQueue("q1", nil); !ok {
		t.Fatal("could not create the queue")
	}
	if _, ok := a.CreateQueue("q2", nil); !ok {
		t.Fatal("could not create the second queue")
	}
	return NewHandler(store), a
}

func queueCall(t *testing.T, h *Handler, method, path, query, body, sas string) *httptest.ResponseRecorder {
	t.Helper()
	target := path + "?" + sas
	if query != "" {
		target = path + "?" + query + "&" + sas
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceQueue})
	return rec
}

// Microsoft's "Permissions for a queue" table, verbatim (read 2026-12-15):
//
//	Read    r  Read metadata and properties, including message count.
//	           Peek at messages.
//	Add     a  Add messages to the queue.
//	Update  u  Update messages in the queue.
//	Process p  Get and delete messages from the queue.
//
// Note `p` is PROCESS here and PERMISSIONS on a blob -- the same letter
// with two meanings, which is why the letter tables are per service and
// nothing is shared between them.
func TestTheQueuePermissionLetters(t *testing.T) {
	for _, tc := range []struct {
		name, perms, method, path, query string
		body                             string
		want                             int
	}{
		// Read: metadata and properties, and a PEEK.
		{"r reads queue metadata", "r", "GET", "/q1", "comp=metadata", "", 200},
		{"r peeks", "r", "GET", "/q1/messages", "peekonly=true", "", 200},
		{"a cannot read metadata", "a", "GET", "/q1", "comp=metadata", "", 403},
		{"p cannot peek", "p", "GET", "/q1/messages", "peekonly=true", "", 403},

		// Add: put a message.
		{"a adds a message", "a", "POST", "/q1/messages", "",
			`<QueueMessage><MessageText>hi</MessageText></QueueMessage>`, 201},
		{"r cannot add", "r", "POST", "/q1/messages", "",
			`<QueueMessage><MessageText>hi</MessageText></QueueMessage>`, 403},

		// Process: GET (which dequeues) and DELETE.
		{"p gets messages", "p", "GET", "/q1/messages", "", "", 200},
		{"r cannot get messages", "r", "GET", "/q1/messages", "", "", 403},
		{"u cannot get messages", "u", "GET", "/q1/messages", "", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := queueFixture(t)
			tok := &sasToken{perms: tc.perms, expiry: sasFar}
			sas := sasQueryFor(t, a, tok, ServiceQueue, "q1")
			rec := queueCall(t, h, tc.method, tc.path, tc.query, tc.body, sas)
			if rec.Code != tc.want {
				t.Fatalf("sp=%q %s %s%s = %d, want %d: %s",
					tc.perms, tc.method, tc.path, tc.query, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
				t.Errorf("the refusal is not a permission mismatch: %s", rec.Body)
			}
		})
	}
}

// What a service SAS CANNOT do, from Microsoft's own list: "A service SAS
// can't grant access to certain operations: Containers, queues, and
// tables can't be created, deleted, or listed. ... Queues can't be
// cleared, and their metadata can't be written."
//
// Refused whatever the letters say, because no letter grants them --
// which is the fail-closed direction and is what the page describes.
func TestWhatAQueueServiceSASCannotDo(t *testing.T) {
	// Each token is signed for the resource its own request addresses --
	// the signature covers the canonical resource, so a token signed for
	// q1 and used on q3 fails the SIGNATURE first and would never reach
	// the check this test is about. Found by the test failing that way.
	for _, tc := range []struct{ name, method, path, query, resource string }{
		{"create a queue", "PUT", "/q3", "", "q3"},
		{"delete a queue", "DELETE", "/q1", "", "q1"},
		{"list queues", "GET", "/", "comp=list", ""},
		{"clear a queue", "DELETE", "/q1/messages", "", "q1"},
		{"write queue metadata", "PUT", "/q1", "comp=metadata", "q1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := queueFixture(t)
			// Every letter there is, so the refusal cannot be about a
			// missing permission.
			tok := &sasToken{perms: "raup", expiry: sasFar}
			sas := sasQueryFor(t, a, tok, ServiceQueue, tc.resource)
			rec := queueCall(t, h, tc.method, tc.path, tc.query, "", sas)
			if rec.Code != 403 {
				t.Fatalf("%s = %d, want 403: %s", tc.name, rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), "service SAS") {
				t.Errorf("the refusal does not say a service SAS cannot do it: %s", rec.Body)
			}
		})
	}
}

// A queue SAS is scoped to ONE queue, which the signature covers: the
// canonical resource names the queue, so a token for q1 used on q2
// produces a mismatch. It is a real refusal, and the message is about the
// signature rather than the scope -- the same limit sr=b has, for the
// same reason: the only evidence of the intended scope IS the signature
// that just failed.
func TestAQueueSASDoesNotReachAnotherQueue(t *testing.T) {
	h, a := queueFixture(t)
	sas := sasQueryFor(t, a, &sasToken{perms: "r", expiry: sasFar}, ServiceQueue, "q1")
	if rec := queueCall(t, h, http.MethodGet, "/q1", "comp=metadata", "", sas); rec.Code != 200 {
		t.Fatalf("the token does not work on its own queue: %d %s", rec.Code, rec.Body)
	}
	rec := queueCall(t, h, http.MethodGet, "/q2", "comp=metadata", "", sas)
	if rec.Code != 403 {
		t.Fatalf("a q1 token read q2: %d %s", rec.Code, rec.Body)
	}
}

// The window, the IP and the protocol are decided for a queue exactly as
// they are for a blob -- they live in checkWindow and checkRequestBound,
// which are reached only once the shape and the signature are settled, so
// a service whose shape was refused never reached them at all.
func TestAQueueSASHonoursTheWindowAndTheRequestBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  sasToken
		want int
	}{
		{"expired", sasToken{perms: "r", expiry: "2020-01-01T00:00:00Z"}, 403},
		{"not yet started", sasToken{perms: "r", start: "2099-01-01T00:00:00Z", expiry: sasFar}, 403},
		{"a different IP", sasToken{perms: "r", expiry: sasFar, ip: "203.0.113.5"}, 403},
		{"http where https is required", sasToken{perms: "r", expiry: sasFar, protocol: "https"}, 403},
		{"in the window", sasToken{perms: "r", expiry: sasFar}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := queueFixture(t)
			tok := tc.tok
			sas := sasQueryFor(t, a, &tok, ServiceQueue, "q1")
			rec := queueCall(t, h, http.MethodGet, "/q1", "comp=metadata", "", sas)
			if rec.Code != tc.want {
				t.Fatalf("= %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}
