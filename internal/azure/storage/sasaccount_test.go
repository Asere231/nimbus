package storage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Acquiring a container lease needs these two; every other call here
// ignores them.
var leaseHeaders = map[string]string{
	"x-ms-lease-action":   "acquire",
	"x-ms-lease-duration": "60",
}

// The ACCOUNT SAS on the queue and table services.
//
// Refused wholesale until 2026-12-16, and the blob control answered 200 to
// the identical token, which is what made it findable: `az storage account
// generate-sas --services q --resource-types sco` produced a token judged
// against the QUEUE SERVICE layout, so the signature could never match.
// Four defects, each measured live before anything was changed:
//
//  1. parseSAS's layout switch put `case svc == ServiceQueue ||
//     ServiceTable` ABOVE `case hasAcct`, so a queue or table token with
//     ss/srt and no sr never reached the account branch. That case's own
//     comment said the account case was above it; only the both-fields
//     refusal is.
//  2. sasForbidden marked Microsoft's "a service SAS can't grant access to"
//     list with a permission set no token can hold, and checkPermission
//     refused it without regard to KIND -- so an account SAS, which may do
//     every one of them, was refused by a message telling it to use an
//     account SAS.
//  3. Every queue and table operation carried level 'c'. Only an account
//     SAS reads level, so nothing had ever exercised it: List Queues is
//     service-level, a message is object-level, and an entity is
//     object-level.
//  4. Get and Set Service Properties were unclassifiable on both services
//     -- blob has a restype=="service" case and neither of these did -- so
//     the document Nimbus serves was reachable by no SAS at all.
//
// The letters and levels below are Microsoft's own, from the per-operation
// tables on create-account-sas (fetched 2026-12-16), which that page
// introduces as "the various APIs for each service and the signed resource
// types and signed permissions that are supported for each operation".

// accountSASFixture gives each service its own fixture, the same ones the
// service-SAS tests use, so nothing here depends on a new store shape.
func accountSASFixture(t *testing.T, svc Service) (*Handler, *Account) {
	t.Helper()
	switch svc {
	case ServiceQueue:
		return queueFixture(t)
	case ServiceTable:
		return tableFixture(t)
	default:
		return sasFixtureStore(t)
	}
}

// acctCall drives one request against the service's own router.
func acctCall(t *testing.T, h *Handler, svc Service, method, path, query, body, sas string,
	headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	switch svc {
	case ServiceQueue:
		return queueCall(t, h, method, path, query, body, sas)
	case ServiceTable:
		return tableCall(t, h, method, path, query, body, sas)
	default:
		q := sas
		if query != "" {
			q = query + "&" + sas
		}
		if headers == nil {
			headers = map[string]string{}
		}
		return sasDoWithHeaders(h, method, path, q, body, headers)
	}
}

// sasAccountQuery signs an account SAS for one service.
//
// The account string-to-sign carries `ss`, so it does not depend on which
// service the request addresses -- svc is passed through to prove that
// rather than assumed, and TestTheAccountStringToSignDoesNotDependOnTheService
// asserts it directly.
func sasAccountQuery(t *testing.T, a *Account, tok *sasToken, svc Service) string {
	t.Helper()
	if tok.version == "" {
		tok.version = "2026-04-06"
	}
	if tok.expiry == "" {
		tok.expiry = sasFar
	}
	sts, _ := tok.stringToSign(sasAccount, a.Name, svc, "", "")
	sig, err := Sign(a.Keys[0], sts)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{"sv": {tok.version}, "sig": {sig}}
	for k, v := range map[string]string{
		"sp": tok.perms, "se": tok.expiry, "st": tok.start,
		"ss": tok.services, "srt": tok.resTypes,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

// The regression itself: the token az mints, on each of the three services.
func TestAnAccountSASIsAcceptedOnQueueAndTable(t *testing.T) {
	// sp=rl srt=sco ss=<svc> is exactly what `az storage account
	// generate-sas --permissions rl --resource-types sco` produces.
	for _, tc := range []struct {
		name, service, method, path, query string
		svc                                Service
	}{
		{"blob lists containers", "b", "GET", "/", "comp=list", ServiceBlob},
		{"queue lists queues", "q", "GET", "/", "comp=list", ServiceQueue},
		{"queue reads queue metadata", "q", "GET", "/q1", "comp=metadata", ServiceQueue},
		{"queue peeks a message", "q", "GET", "/q1/messages", "peekonly=true", ServiceQueue},
		{"table queries tables", "t", "GET", "/Tables", "", ServiceTable},
		{"table queries entities", "t", "GET", "/t1()", "", ServiceTable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := accountSASFixture(t, tc.svc)
			tok := &sasToken{perms: "rl", services: tc.service, resTypes: "sco"}
			rec := acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, "",
				sasAccountQuery(t, a, tok, tc.svc), nil)
			if rec.Code >= 300 {
				t.Fatalf("%s = %d: %s", tc.name, rec.Code, rec.Body)
			}
		})
	}
}

// One layout, whatever the request addresses. The account token carries ss,
// so the service is IN the signed string rather than selecting a different
// one -- which is the whole reason the blob control passed while the same
// token failed on queue and table.
func TestTheAccountStringToSignDoesNotDependOnTheService(t *testing.T) {
	tok := &sasToken{perms: "rl", expiry: sasFar, services: "bqt", resTypes: "sco"}
	want, wantLayout := tok.stringToSign(sasAccount, "stnimbus", ServiceBlob, "", "")
	for _, svc := range []Service{ServiceQueue, ServiceTable, ServiceFile} {
		got, layout := tok.stringToSign(sasAccount, "stnimbus", svc, "c1", "b1")
		if got != want || layout != wantLayout {
			t.Errorf("%s: layout %q %q, want %q %q",
				serviceLabel(svc), layout, got, wantLayout, want)
		}
	}
}

// srt is honoured per service, which nothing had exercised: every queue and
// table operation was level 'c', so srt=s could not list queues and srt=o
// could reach a queue's own metadata.
//
// Microsoft, verbatim: "Service (`s`): Access to service-level APIs (for
// example, Get/Set Service Properties, Get Service Stats, List
// Containers/Queues/Tables/Shares). Container (`c`): Access to
// container-level APIs (for example, Create/Delete Container, Create/Delete
// Queue, Create/Delete Table ...). Object (`o`): Access to object-level APIs
// for blobs, queue messages, table entities, and files (for example, Put
// Blob, Query Entity, Get Messages ...)."
func TestEachQueueAndTableOperationHasItsSourcedResourceType(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, query, body string
		svc                             Service
		level                           byte
		perms                           string
	}{
		// Queue. "List Queues | Queue (q) | Service (s) | List (l)"
		{name: "list queues", svc: ServiceQueue, method: "GET", path: "/",
			query: "comp=list", level: 's', perms: "l"},
		// "Get Queue Service Properties | Queue (q) | Service (s) | Read (r)"
		{name: "get queue service properties", svc: ServiceQueue, method: "GET", path: "/",
			query: "restype=service&comp=properties", level: 's', perms: "r"},
		// "Get Queue Metadata | Queue (q) | Container (c) | Read (r)"
		{name: "get queue metadata", svc: ServiceQueue, method: "GET", path: "/q1",
			query: "comp=metadata", level: 'c', perms: "r"},
		// "Peek Messages | Queue (q) | Object (o) | Read (r)"
		{name: "peek messages", svc: ServiceQueue, method: "GET", path: "/q1/messages",
			query: "peekonly=true", level: 'o', perms: "r"},
		// "Get Messages | Queue (q) | Object (o) | Process (p)"
		{name: "get messages", svc: ServiceQueue, method: "GET", path: "/q1/messages",
			level: 'o', perms: "p"},
		// "Put Message | Queue (q) | Object (o) | Add (a)"
		{name: "put message", svc: ServiceQueue, method: "POST", path: "/q1/messages",
			body:  `<QueueMessage><MessageText>hi</MessageText></QueueMessage>`,
			level: 'o', perms: "a"},

		// Table. "Query Tables | Table (t) | Container (c) | List (l)" --
		// CONTAINER, where List Queues and List Containers are Service.
		// The one row on the page that a guess gets wrong.
		{name: "query tables", svc: ServiceTable, method: "GET", path: "/Tables",
			level: 'c', perms: "l"},
		// "Get Table Service Properties | Table (t) | Service (s) | Read (r)"
		{name: "get table service properties", svc: ServiceTable, method: "GET", path: "/",
			query: "restype=service&comp=properties", level: 's', perms: "r"},
		// "Query Entities | Table (t) | Object (o) | Read (r)"
		{name: "query entities", svc: ServiceTable, method: "GET", path: "/t1()",
			level: 'o', perms: "r"},
		// "Insert Entity | Table (t) | Object (o) | Add (a)"
		{name: "insert entity", svc: ServiceTable, method: "POST", path: "/t1",
			body: `{"PartitionKey":"a","RowKey":"7"}`, level: 'o', perms: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			letter := serviceLabel(tc.svc)[:1]
			// The sourced resource type, with every permission letter, so
			// a success cannot be about the letters.
			h, a := accountSASFixture(t, tc.svc)
			tok := &sasToken{perms: "racwdlup", services: letter, resTypes: string(tc.level)}
			rec := acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, tc.body,
				sasAccountQuery(t, a, tok, tc.svc), nil)
			if rec.Code >= 300 {
				t.Fatalf("srt=%s could not %s: %d %s", string(tc.level), tc.name, rec.Code, rec.Body)
			}

			// Each of the other two resource types is out of scope, which
			// is what says the level DECIDES rather than being carried.
			for _, other := range []byte{'s', 'c', 'o'} {
				if other == tc.level {
					continue
				}
				h, a := accountSASFixture(t, tc.svc)
				tok := &sasToken{perms: "racwdlup", services: letter, resTypes: string(other)}
				rec := acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, tc.body,
					sasAccountQuery(t, a, tok, tc.svc), nil)
				if rec.Code != 403 || !strings.Contains(rec.Body.String(), "AuthorizationResourceTypeMismatch") {
					t.Errorf("srt=%s reached %s: %d %s", string(other), tc.name, rec.Code, rec.Body)
				}
			}

			// And the sourced letter is the one it needs: the right level
			// with every OTHER letter is a permission mismatch.
			without := strings.Map(func(r rune) rune {
				if strings.ContainsRune(tc.perms, r) {
					return -1
				}
				return r
			}, "racwdlup")
			h, a = accountSASFixture(t, tc.svc)
			tok = &sasToken{perms: without, services: letter, resTypes: string(tc.level)}
			rec = acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, tc.body,
				sasAccountQuery(t, a, tok, tc.svc), nil)
			if rec.Code != 403 || !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
				t.Errorf("sp=%q reached %s, which needs %q: %d %s",
					without, tc.name, tc.perms, rec.Code, rec.Body)
			}
		})
	}
}

// Microsoft's "a service SAS can't grant access to" list is about a SERVICE
// SAS. An account SAS may do every one of them -- the account-SAS page
// tabulates each with a resource type and a letter -- and Nimbus refused
// them to an account SAS with a message that said "Use an account SAS".
func TestWhatOnlyAnAccountSASMayDo(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, query, body, resource string
		svc                                       Service
		perms, resTypes                           string
	}{
		{name: "create a queue", svc: ServiceQueue, method: "PUT", path: "/que3",
			resource: "que3", perms: "c", resTypes: "c"},
		{name: "create a queue with write alone", svc: ServiceQueue, method: "PUT", path: "/que4",
			resource: "que4", perms: "w", resTypes: "c"},
		{name: "delete a queue", svc: ServiceQueue, method: "DELETE", path: "/q1",
			resource: "q1", perms: "d", resTypes: "c"},
		{name: "set queue metadata", svc: ServiceQueue, method: "PUT", path: "/q1",
			query: "comp=metadata", resource: "q1", perms: "w", resTypes: "c"},
		{name: "list queues", svc: ServiceQueue, method: "GET", path: "/",
			query: "comp=list", perms: "l", resTypes: "s"},
		{name: "clear a queue", svc: ServiceQueue, method: "DELETE", path: "/q1/messages",
			resource: "q1", perms: "d", resTypes: "o"},
		{name: "set queue service properties", svc: ServiceQueue, method: "PUT", path: "/",
			query: "restype=service&comp=properties",
			body:  `<StorageServiceProperties></StorageServiceProperties>`, perms: "w", resTypes: "s"},

		{name: "create a table", svc: ServiceTable, method: "POST", path: "/Tables",
			body: `{"TableName":"t3"}`, perms: "c", resTypes: "c"},
		{name: "create a table with write alone", svc: ServiceTable, method: "POST", path: "/Tables",
			body: `{"TableName":"t4"}`, perms: "w", resTypes: "c"},
		{name: "delete a table", svc: ServiceTable, method: "DELETE", path: "/Tables('t1')",
			resource: "t1", perms: "d", resTypes: "c"},
		{name: "query tables", svc: ServiceTable, method: "GET", path: "/Tables",
			perms: "l", resTypes: "c"},
		{name: "set table service properties", svc: ServiceTable, method: "PUT", path: "/",
			query: "restype=service&comp=properties",
			body:  `<StorageServiceProperties></StorageServiceProperties>`, perms: "w", resTypes: "s"},

		// The blob service's own member of the list: "Containers can't be
		// leased." The account-SAS page: "Lease Container | Blob (b) |
		// Container (c) | Write (w) or Delete (d)*", and the asterisk on
		// lease-container reads "Note that the `Delete` permission allows
		// breaking a lease on a blob or container" -- so `d` covers BREAK
		// and nothing else. This file asserted on 2026-12-16 that `d`
		// alone could lease a container, which was the over-grant a flat
		// "wd" produced; the per-action letters are in
		// TestAContainerLeaseTakesTheSamePerActionLetters.
		{name: "lease a container", svc: ServiceBlob, method: "PUT", path: "/docs",
			query: "restype=container&comp=lease", resource: "docs", perms: "w", resTypes: "c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An account SAS may.
			h, a := accountSASFixture(t, tc.svc)
			tok := &sasToken{perms: tc.perms, services: serviceLabel(tc.svc)[:1], resTypes: tc.resTypes}
			rec := acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, tc.body,
				sasAccountQuery(t, a, tok, tc.svc), leaseHeaders)
			if rec.Code >= 300 {
				t.Fatalf("an account SAS could not %s: %d %s", tc.name, rec.Code, rec.Body)
			}

			// A service SAS may not, whatever letters it carries.
			h, a = accountSASFixture(t, tc.svc)
			stok := &sasToken{perms: "racwdlup", expiry: sasFar}
			var sas string
			if tc.svc == ServiceBlob {
				stok.resource = "c"
				sas = sasQuery(t, a, stok, sasService, tc.resource, "")
			} else {
				sas = sasQueryFor(t, a, stok, tc.svc, tc.resource)
			}
			rec = acctCall(t, h, tc.svc, tc.method, tc.path, tc.query, tc.body, sas, leaseHeaders)
			if rec.Code != 403 {
				t.Fatalf("a service SAS could %s: %d %s", tc.name, rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), "service SAS") {
				t.Errorf("the refusal does not say a service SAS cannot: %s", rec.Body)
			}
		})
	}
}

// A user delegation SAS is a service SAS in every respect but its signing
// key, so Microsoft's list binds it too: "All of the operations available
// via a service or user delegation SAS are also available via an account
// SAS" -- the availability runs one way.
func TestAUserDelegationSASCannotDoWhatOnlyAnAccountSASMay(t *testing.T) {
	h, _ := sasFixtureStore(t)
	k := mintKey(t, h, udOID, time.Time{}, time.Now().Add(2*time.Hour))
	sas := udSAS(t, k, func(tok *sasToken) { tok.perms = "racwdl" }, "docs", "")
	rec := sasDoWithHeaders(h, http.MethodPut, "/docs",
		"restype=container&comp=lease&"+sas, "", leaseHeaders)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "service SAS") {
		t.Fatalf("a delegation SAS leased a container: %d %s", rec.Code, rec.Body)
	}
}

// ss names the services the token covers, and it is checked against the
// endpoint the request arrived on. Never reached on queue or table before
// the switch was reordered: the signature failed first.
func TestAnAccountSASServiceLetterIsCheckedOnEveryService(t *testing.T) {
	for _, tc := range []struct {
		name, services string
		svc            Service
		want           int
	}{
		{"ss=q on the queue endpoint", "q", ServiceQueue, 200},
		{"ss=b on the queue endpoint", "b", ServiceQueue, 403},
		{"ss=t on the queue endpoint", "t", ServiceQueue, 403},
		{"ss=t on the table endpoint", "t", ServiceTable, 200},
		{"ss=q on the table endpoint", "q", ServiceTable, 403},
		{"ss=bqt covers both", "bqt", ServiceQueue, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := accountSASFixture(t, tc.svc)
			tok := &sasToken{perms: "rl", services: tc.services, resTypes: "sco"}
			path, query := "/q1", "comp=metadata"
			if tc.svc == ServiceTable {
				path, query = "/t1()", ""
			}
			rec := acctCall(t, h, tc.svc, http.MethodGet, path, query, "",
				sasAccountQuery(t, a, tok, tc.svc), nil)
			if rec.Code != tc.want {
				t.Fatalf("%s = %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body)
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), "AuthorizationServiceMismatch") {
				t.Errorf("the refusal is not a service mismatch: %s", rec.Body)
			}
		})
	}
}

// Every arm of parseSAS's layout switch, and nothing unreachable. The bug
// was an arm that shadowed the one below it, so the sweep is the test.
func TestEveryArmOfTheSASLayoutSwitchIsReachable(t *testing.T) {
	for _, tc := range []struct {
		name, resource, services, resTypes, want string
		svc                                      Service
		kind                                     sasKind
	}{
		{name: "sr and ss together are refused as both", resource: "c", services: "b",
			resTypes: "sco", svc: ServiceBlob, want: "both a signed resource"},
		{name: "ss alone is an account SAS on blob", services: "b", resTypes: "sco",
			svc: ServiceBlob, kind: sasAccount},
		{name: "ss alone is an account SAS on queue", services: "q", resTypes: "sco",
			svc: ServiceQueue, kind: sasAccount},
		{name: "ss alone is an account SAS on table", services: "t", resTypes: "sco",
			svc: ServiceTable, kind: sasAccount},
		{name: "ss without srt is refused by name", services: "q",
			svc: ServiceQueue, want: "both signed services (ss) and resource types (srt)"},
		{name: "srt without ss is refused by name", resTypes: "sco",
			svc: ServiceQueue, want: "both signed services (ss) and resource types (srt)"},
		{name: "sr alone is a service SAS", resource: "c", svc: ServiceBlob, kind: sasService},
		{name: "neither, on queue, is a service SAS", svc: ServiceQueue, kind: sasService},
		{name: "neither, on table, is a service SAS", svc: ServiceTable, kind: sasService},
		{name: "neither, on blob, is refused by name", svc: ServiceBlob,
			want: "neither a signed resource (sr) nor account fields (ss/srt)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := url.Values{"sig": {"x"}, "sv": {"2026-04-06"}}
			for k, v := range map[string]string{
				"sr": tc.resource, "ss": tc.services, "srt": tc.resTypes,
			} {
				if v != "" {
					q.Set(k, v)
				}
			}
			_, kind, ref := parseSAS(q, tc.svc)
			if tc.want != "" {
				if ref == nil {
					t.Fatalf("accepted as kind %v, want a refusal naming %q", kind, tc.want)
				}
				if !strings.Contains(ref.Msg, tc.want) {
					t.Fatalf("refused with %q, want %q", ref.Msg, tc.want)
				}
				return
			}
			if ref != nil {
				t.Fatalf("refused: %s", ref.Msg)
			}
			if kind != tc.kind {
				t.Fatalf("kind %v, want %v", kind, tc.kind)
			}
		})
	}
}

// An account SAS carries no stored policy, and the refusal has to say so
// rather than blaming the service's missing ACL operation -- which is what
// a queue or table account SAS used to get, because it was judged as a
// service SAS.
func TestAnAccountSASNamingAStoredPolicyIsRefusedAsAnAccountSAS(t *testing.T) {
	q := url.Values{
		"sig": {"x"}, "sv": {"2026-04-06"},
		"ss": {"q"}, "srt": {"sco"}, "si": {"policy1"},
	}
	_, _, ref := parseSAS(q, ServiceQueue)
	if ref == nil {
		t.Fatal("an account SAS naming a stored policy was accepted")
	}
	if !strings.Contains(ref.Msg, "An account SAS cannot name a stored access policy") {
		t.Fatalf("refused for the wrong reason: %s", ref.Msg)
	}
}

// "Create Container | Blob (b) | Container (c) | Create(c) or Write (w)".
// Either letter, at request level -- `az storage account generate-sas
// --permissions w` was refused with "create container needs c (create)"
// against a live server on 2026-12-16, which is how this was found.
func TestCreatingAContainerTakesEitherCreateOrWrite(t *testing.T) {
	for _, perms := range []string{"c", "w", "cw"} {
		t.Run("sp="+perms, func(t *testing.T) {
			h, a := sasFixtureStore(t)
			tok := &sasToken{perms: perms, services: "b", resTypes: "c"}
			rec := sasDoWithHeaders(h, http.MethodPut, "/fresh",
				"restype=container&"+sasAccountQuery(t, a, tok, ServiceBlob), "", nil)
			if rec.Code >= 300 {
				t.Fatalf("sp=%q could not create a container: %d %s", perms, rec.Code, rec.Body)
			}
		})
	}
	// And a letter the row does not name cannot.
	h, a := sasFixtureStore(t)
	tok := &sasToken{perms: "rdl", services: "b", resTypes: "c"}
	rec := sasDoWithHeaders(h, http.MethodPut, "/fresh",
		"restype=container&"+sasAccountQuery(t, a, tok, ServiceBlob), "", nil)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "AuthorizationPermissionMismatch") {
		t.Fatalf("sp=rdl created a container: %d %s", rec.Code, rec.Body)
	}
}
