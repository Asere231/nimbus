package storage

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Service is one of the storage services a data-plane host can address.
type Service string

const (
	ServiceBlob  Service = "blob"
	ServiceQueue Service = "queue"
	ServiceTable Service = "table"
	ServiceFile  Service = "file"
	// ServiceDFS is Data Lake Storage's endpoint onto the blob service's
	// containers. See dfs.go.
	ServiceDFS Service = "dfs"
)

// Target is what a data-plane Host header points at.
type Target struct {
	Account string
	Service Service
}

// ParseHost splits a data-plane host into account and service.
//
// Clients address storage as {account}.{service}.{suffix}, e.g.
// "stnimbus.blob.storage.nimbus.localhost:4701". ok is false for anything that
// is not such a name -- those are ARM requests and must be left alone.
//
// suffix may carry a port (ours does; see the metadata comment), and the Host
// header may carry one whether or not the suffix does, so both are compared
// without it.
func ParseHost(host, suffix string) (Target, bool) {
	h := strings.ToLower(stripPort(host))
	sfx := strings.ToLower(stripPort(suffix))
	if !strings.HasSuffix(h, "."+sfx) {
		return Target{}, false
	}
	// What is left is "{account}.{service}".
	head := strings.TrimSuffix(h, "."+sfx)
	dot := strings.LastIndex(head, ".")
	if dot <= 0 || dot == len(head)-1 {
		return Target{}, false
	}
	account, svc := head[:dot], Service(head[dot+1:])
	switch svc {
	case ServiceBlob, ServiceQueue, ServiceTable, ServiceFile, ServiceDFS:
	default:
		return Target{}, false
	}
	if strings.Contains(account, ".") { // only one label of account name
		return Target{}, false
	}
	return Target{Account: account, Service: svc}, true
}

func stripPort(h string) string {
	if i := strings.LastIndex(h, ":"); i != -1 && !strings.Contains(h[i:], "]") {
		return h[:i]
	}
	return h
}

// Handler serves the storage data plane.
type Handler struct {
	store *Store
	// OnChange, if set, is called when a container is created, deleted or has
	// its contents change, so the visualizer can mirror containers as
	// resources without this package knowing anything about core.Store.
	OnChange func(account, container, action string)
	// OnShareChange is the same for a file share: create, update or delete.
	OnShareChange func(account, share, action string)
	// OnNameChange is the same for a "queue" or a "table": create or delete, or
	// metadata for a queue whose metadata was replaced.
	OnNameChange func(account, kind, name, action string)
	// OnBlobEvent, if set, hears each blob created, deleted or re-tiered,
	// for Event Grid. See blobevents.go.
	OnBlobEvent func(BlobEvent)
	// ChangeFeedTopic and ChangeFeedURL, if set, answer the two fields of a
	// change feed record that only the server knows: the account's ARM id,
	// and a blob's own URL. See changefeed.go.
	ChangeFeedTopic func(account string) string
	ChangeFeedURL   func(account, container, blob string) string
	// feedMu makes an append to a change feed one step: two at once would
	// read the same chunk and the second would drop the first one's record.
	feedMu sync.Mutex
	// restoreMu lets one point-in-time restore run at a time (restore.go).
	restoreMu sync.Mutex
	// Authorize, if set, is the Azure server's RBAC evaluator: it decides
	// who may mint a user delegation key and what a user delegation SAS's
	// principal may do. The server sets it to allow everything unless
	// --enforce-iam is on. Nil allows everything.
	Authorize func(RBACRequest) (bool, string)
	// AccountSettings, if set, answers what ARM knows about an account. Asked
	// on every request that needs it, so a change in ARM counts at once.
	AccountSettings func(account string) AccountSettings
	// SetBlobRetention, if set, changes the account's blob soft delete, which
	// ARM holds. days is 0 to turn it off. It returns why it did not.
	SetBlobRetention func(account string, days int, permanent bool) string
	// Expired, if set, reports whether a request's bearer token is past its
	// time. Asked only of the token a user-bound SAS needs.
	Expired func(*http.Request) bool
	// Bearer, if set, says why a request's bearer token does not
	// authenticate it on this service, or "" when it does.
	Bearer func(r *http.Request, account, service string) string
	// Challenge is the WWW-Authenticate a token that does not authenticate is
	// answered with.
	Challenge string
	// Suffix is what every account's hostname ends with, port and all. A copy
	// source anywhere else is outside this Nimbus.
	Suffix string
	now    func() time.Time // a test's clock; nil is the real one
	// copies counts the copies under way, and copyStep, which only a test
	// sets, runs before each piece of one. See copypending.go.
	copies   sync.WaitGroup
	copyStep func()
}

// NewHandler creates the data-plane handler over the given store.
func NewHandler(store *Store) *Handler { return &Handler{store: store} }

func (h *Handler) changed(account, container, action string) {
	if h.OnChange != nil {
		h.OnChange(account, container, action)
	}
}

func (h *Handler) named(a *Account, kind, name, action string) {
	if h.OnNameChange != nil {
		h.OnNameChange(a.Name, kind, name, action)
	}
}

// persist writes the account to disk if persistence is on. Called after any
// mutation, so a restart with --persist finds exactly what was there.
func (h *Handler) persist(a *Account) { h.store.Save(a) }

// Store exposes the underlying data store, so the ARM hook can create and
// delete accounts alongside the control-plane resource.
func (h *Handler) Store() *Store { return h.store }

// Serve handles one data-plane request. It returns a short note for the
// activity feed, so unimplemented operations are visible in the visualizer
// while the service is being built out.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, t Target) string {
	// A HEAD cannot carry a body, so it must not claim one. See
	// headlessWriter: this wrapper is here rather than in each of the
	// seventy-odd WriteError callers because this is the one place every
	// service passes through -- the same argument that put the credential
	// check here.
	if r.Method == http.MethodHead {
		w = &headlessWriter{ResponseWriter: w}
	}

	if t.Service == ServiceDFS {
		w = &dfsWriter{ResponseWriter: w}
	}
	if a := h.store.Account(t.Account); a != nil && t.Service == ServiceDFS {
		// "Blob soft delete ... blocks the DFS endpoint" on an account with a
		// flat namespace. The code is Microsoft's; the page gives no status.
		if set := h.settings(a); !set.HNS && set.BlobRetention > 0 {
			WriteError(w, http.StatusConflict, "EndpointUnsupportedAccountFeatures",
				"This endpoint does not support BlobStorageEvents or SoftDelete. Please disable these account features if you would like to use this endpoint.")
			return "dfs: blob soft delete is on"
		}
	}

	a := h.store.Account(t.Account)
	if a == nil {
		// What Azure returns for a host whose account does not exist.
		WriteError(w, http.StatusNotFound, "AccountNotFound",
			"The specified account does not exist.")
		return "unknown storage account: " + t.Account
	}

	// A hierarchical namespace is the account's, so whichever endpoint is
	// addressed finds the container in it.
	hns := (t.Service == ServiceBlob || t.Service == ServiceDFS) && h.settings(a).HNS
	fs, path := splitBlobPath(r.URL.Path)
	if c := a.Container(fs); hns && c != nil {
		c.enableHNS()
	}

	// Shared Key is verified for real: a wrong key must fail here exactly as
	// it would against Azure. This is the one place every service passes
	// through, which is what makes it the place to decide -- a check inside
	// each handler is a silent grant the moment one forgets to ask.
	res, msg := Authenticate(r, a, t.Service)
	switch res {
	case AuthFailed:
		WriteError(w, http.StatusForbidden, "AuthenticationFailed",
			"Server failed to authenticate the request. "+msg)
		return "storage auth failed: " + t.Account

	case AuthSharedKey:
		if ref := h.keyRefused(a, "this request is signed with an account key"); ref != nil {
			WriteError(w, ref.status(), ref.Code, ref.Msg)
			return "storage key refused (" + ref.Code + "): " + t.Account
		}

	case AuthSAS:
		// A SAS is the one storage credential that carries its own
		// authorization, so it decides here -- unconditionally, not behind
		// --enforce-iam, because it needs no principal and real Azure has no
		// mode in which it does not decide.
		tok, ref := h.authorizeSAS(r, a, t.Service)
		if ref != nil {
			WriteError(w, ref.status(), ref.Code, ref.Msg)
			return "storage SAS refused (" + ref.Code + "): " + t.Account
		}
		// A table SAS may carry a key range, which bounds which entities
		// the request may touch. It travels on the context because the two
		// halves it decides are in the handler: an insert names its
		// entity in the body, and a query names none at all and must
		// answer 200 with fewer rows. Nothing is put there for a token
		// with no range, so every other path is unchanged.
		r = withTableRange(r, tok)
		if hns && tok.keyObjectID != "" {
			oid := tok.signedUser()
			if oid == "" {
				oid = tok.keyObjectID
			}
			defer h.ownWhatItMade(r, a, fs, path, oid)()
		}
		w = withHeaderOverrides(w, r, t.Service, tok)

	case AuthBearer:
		if ref := h.authorizeBearer(r, a, t.Service); ref != nil {
			if ref.status() == http.StatusUnauthorized && h.Challenge != "" {
				w.Header().Set("WWW-Authenticate", h.Challenge)
			}
			WriteError(w, ref.status(), ref.Code, ref.Msg)
			return "storage bearer token refused (" + ref.Code + "): " + t.Account
		}
		if hns {
			oid, _, _ := bearerClaims(r.Header.Get("Authorization"))
			defer h.ownWhatItMade(r, a, fs, path, oid)()
		}

	case AuthAnonymous:
		// Whether an unauthenticated request is allowed depends on the
		// container's public access level -- which was stored, persisted and
		// echoed back for eleven milestones without ever being READ.
		if ref := h.authorizeAnonymous(r, a, t.Service); ref != nil {
			WriteError(w, ref.status(), ref.Code, ref.Msg)
			return "storage anonymous refused (" + ref.Code + "): " + t.Account
		}
	}

	switch t.Service {
	case ServiceBlob:
		return h.serveBlob(w, r, a)
	case ServiceDFS:
		return h.serveDFS(w, r, a, hns)
	case ServiceQueue:
		q := r.URL.Query()
		if q.Get("restype") == "service" {
			return h.serviceProperties(w, r, a, t.Service, q.Get("comp"))
		}
		return h.serveQueue(w, r, a)
	case ServiceTable:
		q := r.URL.Query()
		if q.Get("restype") == "service" {
			return h.serviceProperties(w, r, a, t.Service, q.Get("comp"))
		}
		return h.serveTable(w, r, a)
	case ServiceFile:
		return h.serveFile(w, r, a)
	}

	WriteError(w, http.StatusNotImplemented, "FeatureNotYetImplemented",
		fmt.Sprintf("Nimbus does not implement the %s service yet.", t.Service))
	return fmt.Sprintf("unimplemented storage service: %s %s %s%s", t.Service, r.Method, r.URL.Path, queryNote(r))
}

func queryNote(r *http.Request) string {
	if q := r.URL.RawQuery; q != "" {
		return "?" + q
	}
	return ""
}

// storageError is the XML body Azure returns for a failed data-plane call.
// Storage speaks XML, not the JSON that ARM uses.
type storageError struct {
	XMLName xml.Name `xml:"Error"`
	Code    string   `xml:"Code"`
	Message string   `xml:"Message"`
}

// WriteError writes an Azure-shaped storage error.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	if d, ok := w.(*dfsWriter); ok {
		d.writeError(status, code, message)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("x-ms-error-code", code)
	setCommonHeaders(w)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(storageError{Code: code, Message: message})
}

// headlessWriter stops a HEAD response advertising a body length it cannot
// send.
//
// net/http suppresses the body of a HEAD response, correctly, and still
// computes the Content-Length the handler's write WOULD have produced. RFC
// 9110 even says a HEAD response SHOULD carry the length a GET would, so
// Nimbus was arguably the more correct of the two -- and this project's rule
// is that real clients are the spec.
//
// The client that found it is the Azure Functions host. Its timer-trigger
// listener HEADs a status blob that does not exist yet; the .NET storage SDK
// reads the error DETAILS out of the body, found 142 bytes promised and none
// delivered, and threw:
//
//	The listener for function 'Functions.ticker' was unable to start.
//	 ---> System.Xml.XmlException: Root element is missing.
//	     at Azure.Core.Pipeline.StorageRequestFailedDetailsParser.TryParse
//
// which names neither HEAD, nor storage, nor the blob -- so a timer trigger
// simply never started, and the reason pointed at XML.
//
// Setting Content-Length to "0" explicitly is what stops net/http computing
// one, and the WRITES are swallowed so the encoder's output cannot change
// that back. The error code stays in `x-ms-error-code`, which is why a
// client can still tell what happened: with no body, the header is the only
// place the reason can be.
//
// # Only a length the handler did NOT set
//
// The zero is written only when the handler set no Content-Length of its
// own, and that condition is load-bearing rather than defensive. A
// SUCCESSFUL blob HEAD is Get Blob Properties, which goes through the same
// getBlob as a GET and sets Content-Length to the BLOB's size -- that is
// where the SDK reads the size from, so zeroing it would report every blob
// as empty. RFC 9110's "the length a GET would carry" is exactly right for
// that case; what it is wrong about is a length net/http inferred from an
// error body nobody will receive. So the rule is not "a HEAD has no length"
// but "a HEAD must not advertise a length that came from a discarded body".
type headlessWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (h *headlessWriter) WriteHeader(status int) {
	if !h.wroteHeader {
		h.wroteHeader = true
		// A handler that set its own length is describing the RESOURCE, as
		// Get Blob Properties does; only an unset one would be computed
		// from the body that is about to be thrown away.
		if h.Header().Get("Content-Length") == "" {
			h.Header().Set("Content-Length", "0")
			// And no Content-Type either, for the same reason and because
			// zeroing the length alone was NOT enough: measured against the
			// Functions host, the .NET parser branches on the content type
			// rather than the length, so `application/xml` with nothing
			// behind it still sent it to XDocument.Load and still threw
			// "Root element is missing". A response with no body has no
			// media type to describe.
			h.Header().Del("Content-Type")
		}
	}
	h.ResponseWriter.WriteHeader(status)
}

// Write reports the length it was given rather than zero, because a handler
// that checks the count would otherwise see a short write and could retry or
// error. Nothing is sent: net/http would drop it anyway, and swallowing it
// here keeps the promised Content-Length of 0 honest.
func (h *headlessWriter) Write(p []byte) (int, error) {
	if !h.wroteHeader {
		h.WriteHeader(http.StatusOK)
	}
	return len(p), nil
}

// APIVersion is the x-ms-version Nimbus reports. Clients send their own and
// expect it echoed; this is a recent one that the SDKs accept.
const APIVersion = "2025-05-05"

func setCommonHeaders(w http.ResponseWriter) {
	w.Header().Set("x-ms-version", APIVersion)
	w.Header().Set("x-ms-request-id", newRequestID())
	w.Header().Set("Server", "Nimbus")
}

// --- visualizer support ----------------------------------------------------

// BlobSummary is one blob as the visualizer sees it.
type BlobSummary struct {
	Name        string
	Size        int64
	ContentType string
	Modified    time.Time
}

// ListBlobs returns the blobs in a container, for the inspector.
func (h *Handler) ListBlobs(account, container string) []BlobSummary {
	a := h.store.Account(account)
	if a == nil {
		return nil
	}
	c := a.Container(container)
	if c == nil {
		return nil
	}
	out := []BlobSummary{}
	for _, b := range c.Blobs("") {
		out = append(out, BlobSummary{
			Name: b.Name, Size: int64(len(b.Content)),
			ContentType: contentTypeOf(b), Modified: b.Modified,
		})
	}
	return out
}

// ReadBlob returns a blob's bytes, for the inspector's download link.
func (h *Handler) ReadBlob(account, container, name string) ([]byte, string, bool) {
	a := h.store.Account(account)
	if a == nil {
		return nil, "", false
	}
	c := a.Container(container)
	if c == nil {
		return nil, "", false
	}
	b := c.Blob(name)
	if b == nil {
		return nil, "", false
	}
	return b.Content, contentTypeOf(b), true
}
