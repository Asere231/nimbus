package storage

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// What a SAS DECIDES, once its signature has been verified.
//
// A SAS is the one Azure storage credential that carries its own
// authorization: sp says what may be done, se until when, sr/ss/srt to what.
// Shared Key carries no identity at all and a bearer token here is unsigned,
// so this is the only scheme where "would these permissions work" is a
// question the emulator can answer -- which is the whole reason to have one
// locally, and it is what was being waved through.
//
// Enforcement is unconditional rather than behind --enforce-iam, unlike the
// three identity-policy languages. Three reasons: a SAS needs no principal, so
// there is no "unmapped caller is root" fallback to fall into; real Azure has
// no mode in which a SAS does not decide; and nothing in this repository
// generates a SAS, so the blast radius was measured at zero rather than
// hoped for.

// sasOp is what a request is asking to do, as a SAS sees it.
type sasOp struct {
	name  string // named in a refusal, so the message says what was attempted
	perms string // any ONE of these letters permits it
	// also is a letter required IN ADDITION to one of perms -- an AND
	// rather than an OR, which the rest of this file has no need of and
	// x-ms-if-tags does. Microsoft, on the conditional-headers page (read
	// 2026-12-15): "The caller must have permission to read the tags on a
	// blob to use the `x-ms-if-tags` or `x-ms-source-if-tags` conditional
	// headers." So a token holding `r` may read a blob and may NOT read
	// it conditionally on its tags, which is the same asymmetry that
	// makes `t` a letter of its own in the first place: Microsoft says
	// "The blob read (`r`) and write (`w`) permissions alone aren't
	// enough to allow reading or writing its index tags."
	also  byte
	level byte // 's' service, 'c' container, 'o' object -- the srt required
	// serviceCannot marks an operation only an ACCOUNT SAS may perform.
	// Microsoft's create-service-sas page names the list verbatim: "A
	// service SAS can't grant access to certain operations: - Containers,
	// queues, and tables can't be created, deleted, or listed. -
	// Container metadata and properties can't be read or written. -
	// Queues can't be cleared, and their metadata can't be written. -
	// Containers can't be leased." Every one of them IS available to an
	// account SAS -- create-account-sas tabulates each with a resource
	// type and a letter -- so this is about the token's KIND and not
	// about its letters, which is what the old spelling got wrong: it
	// was a permission set no token could hold, so an account SAS was
	// refused by a message telling it to use an account SAS.
	//
	// A user delegation SAS counts as a service SAS here. Microsoft, on
	// create-account-sas: "All of the operations available via a service
	// or user delegation SAS are also available via an account SAS" --
	// the availability runs one way.
	serviceCannot bool
}

// blobSASOperation classifies a blob data-plane request.
//
// It mirrors serveBlob, containerOp and blobOp, and it lives here BESIDE the
// routing it mirrors for the reason the AWS authorization work wrote down: a
// classifier that disagrees with its router authorizes one thing and serves
// another. When one of those switches gains a case, this one has to gain it
// too, and the test that pins them together is what says so.
//
// An operation it cannot place is REFUSED by the caller, never waved through.
// Treating an unclassified request as permitted turns every gap here into a
// permission nobody granted -- the FilterExpression rule, which this project
// has now paid for in four subsystems.
func blobSASOperation(r *http.Request, container, blob string) (sasOp, bool) {
	op, ok := blobSASOperationBase(r, container, blob)
	if !ok {
		return op, false
	}
	// A TAG CONDITION needs the tags permission ON TOP of the operation's
	// own letter, and it is decided from the REQUEST rather than from the
	// operation: Microsoft lists x-ms-if-tags for twenty operations whose
	// permissions are `r`, `w`, `d`, `a` and `c`, and the rule is about
	// the header, not about any of them. "The caller must have permission
	// to read the tags on a blob to use the `x-ms-if-tags` or
	// `x-ms-source-if-tags` conditional headers."
	//
	// So a token holding `r` may read a blob and may not read it only-if
	// its tags match -- which is not a technicality: the condition's
	// OUTCOME discloses the tags. A client that may not read a blob's
	// tags can otherwise learn them a comparison at a time, by watching
	// which predicates answer 412.
	//
	// SETTING tags on a write is the same rule from the other side, and
	// Microsoft states it in the same place -- Put Blob's Authorization
	// section, read 2026-12-16: "If a request specifies tags with the
	// `x-ms-tags` request header, the caller must meet the authorization
	// requirements of the Set Blob Tags operation." Put Block List, Copy
	// Blob and Copy Blob From URL carry the identical sentence.
	//
	// Without it `t` would be needed to set tags through ?comp=tags and
	// not needed to set the same tags through the upload beside it, which
	// makes the permission decorative.
	if r.Header.Get(ifTagsHeader) != "" || r.Header.Get(srcIfTagsHeader) != "" ||
		r.Header.Get(tagsHeader) != "" {
		op.also = 't'
	}
	return op, true
}

func blobSASOperationBase(r *http.Request, container, blob string) (sasOp, bool) {
	q := r.URL.Query()
	restype, comp := q.Get("restype"), q.Get("comp")
	get := r.Method == http.MethodGet || r.Method == http.MethodHead

	switch {
	// --- account level ---
	case container == "" && restype == "service":
		if get {
			return sasOp{name: "get service properties", perms: "r", level: 's'}, true
		}
		return sasOp{name: "set service properties", perms: "w", level: 's'}, true
	case container == "" && comp == "list":
		return sasOp{name: "list containers", perms: "l", level: 's'}, true
	case container == "" && comp == "blobs":
		// Find Blobs by Tags. Microsoft's REST page gives the account-SAS
		// row verbatim: "Find Blobs by Tags | Blob (b) | Service (s) |
		// Filter (f)", and the find-blobs guide adds "The blob list (`i`)
		// permission isn't enough to allow filtering blobs by their index
		// tags" -- so `f` and nothing else, the same argument as `t`.
		return sasOp{name: "find blobs by tags", perms: "f", level: 's'}, true
	case container == "":
		return sasOp{}, false

	// --- container level ---
	case blob == "" && restype == "container" && comp == "blobs":
		// The container-level Find Blobs by Tags, which Microsoft's REST
		// page does not document and both real clients send. The find
		// guide lists `f` on a SERVICE SAS for a container as well --
		// "Index tags | f | Find blobs with index tags" -- so the letter
		// is the same and only the level differs.
		return sasOp{name: "find blobs by tags", perms: "f", level: 'c'}, true
	case blob == "" && restype == "container":
		switch {
		case r.Method == http.MethodPut && comp == "":
			// "Create Container | Blob (b) | Container (c) | Create(c) or
			// Write (w)". Either letter, which az's own --permissions w
			// relies on.
			return sasOp{name: "create container", perms: "cw", level: 'c'}, true
		case r.Method == http.MethodPut && comp == "lease":
			// "Containers can't be leased" by a service SAS, and
			// "Lease Container | Blob (b) | Container (c) | Write (w) or
			// Delete (d)" for an account one. Unclassifiable until
			// 2026-12-16, so it was refused to BOTH -- the fail-closed
			// direction, and still a refusal of something a token should
			// be able to do.
			return sasOp{name: "lease container", perms: "wd", level: 'c', serviceCannot: true}, true
		case r.Method == http.MethodPut && (comp == "metadata" || comp == "acl"):
			return sasOp{name: "set container " + comp, perms: "w", level: 'c'}, true
		case r.Method == http.MethodDelete:
			return sasOp{name: "delete container", perms: "d", level: 'c'}, true
		case get && comp == "list":
			return sasOp{name: "list blobs", perms: "l", level: 'c'}, true
		case get && (comp == "" || comp == "metadata" || comp == "acl"):
			return sasOp{name: "read container properties", perms: "r", level: 'c'}, true
		}
		return sasOp{}, false
	case blob == "":
		return sasOp{}, false

	// --- blob level ---
	default:
		switch {
		case r.Method == http.MethodPut && (comp == "block" || comp == "blocklist"):
			// Put Block and Put Block List are the multi-part upload path, and
			// real Azure accepts add or create for them as well as write.
			return sasOp{name: "put " + comp, perms: "wac", level: 'o'}, true
		case r.Method == http.MethodPut && comp == "page":
			// A page write needs write. Real Azure does NOT accept add
			// here: `a` exists for appending, and a page write can
			// overwrite bytes that are already there.
			return sasOp{name: "put page", perms: "w", level: 'o'}, true
		case r.Method == http.MethodPut && comp == "appendblock":
			// Append Block is what the ADD permission is for -- the one
			// letter that means "may extend and may not overwrite", and
			// the reason `a` is not simply a weaker `w`.
			return sasOp{name: "append block", perms: "wa", level: 'o'}, true
		case comp == "tags":
			// The TAGS permission is one letter for both directions --
			// Microsoft's service-SAS table (read 2026-12-15): "Tags |
			// t | Blob | 2019-12-12 and later | Read or write the tags
			// on a blob." So a read of the tags needs `t` and not the
			// `r` the generic read case below would ask for, and a token
			// holding only `t` can do both and nothing else. That is the
			// same asymmetry the ADD permission has: a letter that
			// exists because folding it into `r`/`w` would make it
			// meaningless.
			if get {
				return sasOp{name: "get blob tags", perms: "t", level: 'o'}, true
			}
			if r.Method == http.MethodPut {
				return sasOp{name: "set blob tags", perms: "t", level: 'o'}, true
			}
			return sasOp{}, false
		case r.Method == http.MethodPut && comp == "tier":
			// Microsoft's table says NOTHING about which letter Set Blob
			// Tier needs -- `w` is "Create or write content, properties,
			// metadata, or block list. Snapshot or lease the blob. Resize
			// the blob (page blob only)", and a tier is none of those.
			// So `w` is NIMBUS'S CHOICE, and it is the stricter of the
			// two readings: a read-only token must not be able to move a
			// blob to Archive.
			return sasOp{name: "set blob tier", perms: "w", level: 'o'}, true
		case get && comp == "pagelist":
			// Named rather than left to the generic read, so a refusal
			// says which operation was refused.
			return sasOp{name: "get page ranges", perms: "r", level: 'o'}, true
		case r.Method == http.MethodPut && comp == "" && r.Header.Get(copySourceHeader) != "":
			// Copy Blob writes the destination, new or existing. Reading
			// the SOURCE is decided separately, against the source URL
			// (copySourceAuthorized), not by this token.
			return sasOp{name: "copy blob", perms: "wc", level: 'o'}, true
		case r.Method == http.MethodPut && comp == "snapshot":
			// Microsoft's SAS permission table lists "snapshot a blob" under
			// both Create and Write.
			return sasOp{name: "snapshot blob", perms: "wc", level: 'o'}, true
		case r.Method == http.MethodPut && (comp == "metadata" || comp == "properties"):
			return sasOp{name: "set blob " + comp, perms: "w", level: 'o'}, true
		case r.Method == http.MethodPut && comp == "":
			// Put Blob creates or overwrites, so either letter permits it.
			return sasOp{name: "put blob", perms: "wc", level: 'o'}, true
		case r.Method == http.MethodDelete:
			return sasOp{name: "delete blob", perms: "d", level: 'o'}, true
		case get:
			return sasOp{name: "read blob", perms: "r", level: 'o'}, true
		}
		return sasOp{}, false
	}
}

// authorizeSAS decides a request that arrived with a SAS.
//
// The order is deliberate. The token's SHAPE is settled first, so an
// unimplemented kind is named as such rather than reported as a bad signature.
// Scope comes before the signature because sr decides what the signature is
// computed over: a sr=b token used on a container would otherwise fail with a
// mismatch whose string-to-sign looks right. Then the signature, then the
// window, then the request-bound conditions, then the permission itself --
// which is last because it is the only one whose message is about what the
// caller asked for rather than about the token.
//
// authorize is the Azure server's RBAC evaluator, consulted only for a user
// delegation SAS, whose authority is its principal's as well as its sp. Nil
// means nothing is refused on that axis.
// authorizeSAS also returns the token it accepted, so the caller can carry
// a table key range to the handler -- an insert names its entity in the
// body and a query names none at all, so neither can be decided here.
func authorizeSAS(r *http.Request, a *Account, svc Service, authorize func(RBACRequest) (bool, string)) (*sasToken, *accessRefusal) {
	tok, kind, ref := parseSAS(r.URL.Query(), svc)
	if ref != nil {
		return nil, ref
	}

	// The FILE service has no SAS, because it has no operations to
	// authorize: Nimbus serves its service-properties document and
	// nothing else (other.go answers 501 for the rest), so a classifier
	// here would be deciding about operations that do not exist.
	// Measured on 2026-12-15 and recorded rather than guessed at.
	if !sasServiceSupported(svc) {
		return nil, authFailed("Nimbus enforces a SAS for the blob, queue and table services; this " +
			"request is for " + serviceLabel(svc) + ", whose operations Nimbus does not serve at " +
			"all. Use Shared Key, or an account key, for that service.")
	}

	// The resource the token is scoped to, and the operation, both come
	// from the service's own router -- see sasops.go for why nothing is
	// shared between them.
	container, blob := splitBlobPath(r.URL.Path)
	var op sasOp
	var known bool
	switch svc {
	case ServiceQueue:
		op, known = queueSASOperation(r, container, blob)
	case ServiceTable:
		op, known = tableSASOperation(r)
		// A table's signed resource is the table the PATH addresses,
		// which is not the first path segment: an entity is addressed as
		// `t1(PartitionKey='a',RowKey='1')`.
		container, blob = tableOfPath(r.URL.Path), ""
	default:
		op, known = blobSASOperation(r, container, blob)
	}
	if !known {
		// A gap in the classifier, stated as one. It names the request so the
		// missing case can be added, rather than granting it by silence.
		return nil, authFailed("Nimbus cannot classify this operation for a SAS, so it is refused: " +
			r.Method + " " + strconv.Quote(r.URL.Path) + " " + strconv.Quote(r.URL.RawQuery) +
			". A request a SAS cannot be reasoned about must not be permitted by default.")
	}

	if ref := tok.checkScope(kind, svc, op); ref != nil {
		return nil, ref
	}
	// A directory SAS signs the DIRECTORY, which the request does not
	// state: it is the first sdd segments of the blob's name, or of the
	// listing's prefix. Derived here, before the signature, because the
	// signature is computed over it -- which is also what makes an
	// unsigned sdd safe, since any other depth builds another resource
	// and fails. A path too shallow to hold a directory that deep is
	// refused BY NAME, because a signature mismatch would blame the key.
	if tok.resource == "d" {
		dir, ok, why := directoryOf(r, tok, blob, op.level)
		if !ok {
			return nil, refuse("AuthorizationResourceTypeMismatch", why)
		}
		blob = dir
	}
	now := time.Now().UTC()
	if kind == sasUserDelegation {
		// The signed extras are resolved BEFORE the signature, because
		// they are part of what it covers: srh and srq carry only the
		// NAMES, and the values come off the request in front of us.
		if ref := tok.resolveSignedExtras(r); ref != nil {
			return nil, ref
		}
		if ref := tok.verifyDelegated(a, container, blob, now); ref != nil {
			return nil, ref
		}
	} else if ref := tok.verifySignature(a, kind, svc, container, blob); ref != nil {
		return nil, ref
	}
	// A stored policy is resolved AFTER the signature, which covers the
	// token's own fields including si, and BEFORE the window and the
	// permission, which may come from the policy instead.
	if tok.identifier != "" {
		var ref *accessRefusal
		if tok, ref = tok.withStoredPolicy(a, container); ref != nil {
			return nil, ref
		}
	}
	if ref := tok.checkWindow(now); ref != nil {
		return nil, ref
	}
	if ref := tok.checkRequestBound(r); ref != nil {
		return nil, ref
	}
	if ref := tok.checkPermission(kind, op); ref != nil {
		return nil, ref
	}
	// The table key range, which bounds WHICH ENTITIES the token reaches
	// rather than what it may do to them. A write outside it fails here;
	// a QUERY is filtered as it is served, because a query names no
	// entity to refuse -- see rangeFilter.
	if svc == ServiceTable {
		if ref := tok.checkTableRange(r); ref != nil {
			return nil, ref
		}
	}
	// Last, because it is about the principal rather than the token: a user
	// delegation SAS may do only what BOTH its sp and its principal's role
	// assignments allow.
	if kind == sasUserDelegation && authorize != nil {
		action, data := delegatedAction(op)
		if ok, why := authorize(RBACRequest{
			ObjectID: tok.keyObjectID, Account: a.Name, Container: container, Action: action, Data: data,
		}); !ok {
			return nil, refuse("AuthorizationPermissionMismatch",
				"This user delegation SAS was issued to principal "+tok.keyObjectID+
					", whose role assignments do not grant "+action+" on container "+
					strconv.Quote(container)+": "+why+
					". A user delegation SAS can do only what both its sp and its principal may.")
		}
	}
	return tok, nil
}

// checkScope is what the token is scoped TO, against what the request touches.
func (t *sasToken) checkScope(kind sasKind, svc Service, op sasOp) *accessRefusal {
	if kind == sasAccount {
		// ss is the services the token covers; the letter is the service's own.
		letter := serviceLabel(svc)[:1]
		if !strings.Contains(t.services, letter) {
			return refuse("AuthorizationServiceMismatch",
				"This account SAS covers services "+strconv.Quote(t.services)+
					", which does not include "+serviceLabel(svc)+" ("+letter+").")
		}
		if !strings.ContainsRune(t.resTypes, rune(op.level)) {
			return refuse("AuthorizationResourceTypeMismatch",
				"This account SAS covers resource types "+strconv.Quote(t.resTypes)+
					", and "+op.name+" is a "+sasLevelName(op.level)+
					"-level operation (srt="+string(op.level)+").")
		}
		return nil
	}

	// A service SAS's scope is its signed resource. sr=b is one blob, so it
	// cannot reach a container-level operation; sr=c is a container, so it
	// reaches the container and the blobs inside it. Checked here rather than
	// left to the signature, which would also refuse it but would blame the
	// signature for what is really a scope error.
	switch t.resource {
	case "b":
		if op.level != 'o' {
			return refuse("AuthorizationResourceTypeMismatch",
				"This SAS is scoped to a single blob (sr=b) and "+op.name+
					" is a "+sasLevelName(op.level)+"-level operation.")
		}
	case "c":
		if op.level == 's' {
			return refuse("AuthorizationResourceTypeMismatch",
				"This SAS is scoped to one container (sr=c) and "+op.name+
					" is an account-level operation.")
		}
	case "d":
		// A directory sits inside a container, so it reaches no further
		// up than one does.
		if op.level == 's' {
			return refuse("AuthorizationResourceTypeMismatch",
				"This SAS is scoped to one directory (sr=d) and "+op.name+
					" is an account-level operation.")
		}
		// And some operations are not available at directory scope at
		// all, whatever letters the token carries -- see
		// directoryCanReach for Microsoft's Resource column.
		if ok, letter := directoryCanReach(op); !ok {
			return refuse("AuthorizationResourceTypeMismatch",
				"This SAS is scoped to one directory (sr=d), and "+op.name+" needs "+letter+
					", which Microsoft's permission table does not make available at directory "+
					"scope. A directory SAS may carry r a c w d l m e o p and not x y t f i.")
		}
	}
	return nil
}

func sasLevelName(level byte) string {
	switch level {
	case 's':
		return "service"
	case 'c':
		return "container"
	default:
		return "object"
	}
}

// checkWindow enforces se, and st when present.
//
// The expiry is QUOTED in the refusal. "403" on its own sends people to look
// at their permissions, which is the one thing that is not wrong -- and a
// clock that is a few minutes out is otherwise invisible.
func (t *sasToken) checkWindow(now time.Time) *accessRefusal {
	if t.expiry == "" {
		return authFailed("SAS token has no expiry (se), which is required.")
	}
	exp, err := parseSASTime(t.expiry)
	if err != nil {
		return authFailed("SAS expiry (se) " + strconv.Quote(t.expiry) + " is not a time Nimbus can read.")
	}
	if now.After(exp) {
		return authFailed("This SAS expired at " + exp.Format(time.RFC3339) +
			" and it is now " + now.Format(time.RFC3339) + ".")
	}
	if t.start != "" {
		st, err := parseSASTime(t.start)
		if err != nil {
			return authFailed("SAS start (st) " + strconv.Quote(t.start) + " is not a time Nimbus can read.")
		}
		if now.Before(st) {
			return authFailed("This SAS is not valid until " + st.Format(time.RFC3339) +
				" and it is now " + now.Format(time.RFC3339) + ".")
		}
	}
	return nil
}

// parseSASTime reads the ISO 8601 forms Azure accepts in st and se.
//
// Clients differ in how much precision they write -- az sends seconds, the
// SDKs sometimes send only a date -- and all of them are legal, so the layouts
// are tried in order rather than one being assumed.
func parseSASTime(s string) (time.Time, error) {
	layouts := []string{
		time.RFC3339Nano, time.RFC3339,
		"2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02",
	}
	var err error
	for _, l := range layouts {
		var ts time.Time
		if ts, err = time.Parse(l, s); err == nil {
			return ts.UTC(), nil
		}
	}
	return time.Time{}, err
}

// checkRequestBound enforces sip and spr.
//
// Both are honoured because both are answerable from the request in hand --
// the same test that took AWS's condition keys from four to ten. A field
// Nimbus could not answer would have to be refused instead, not ignored.
func (t *sasToken) checkRequestBound(r *http.Request) *accessRefusal {
	if t.protocol != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		// spr is one protocol or the pair, in either order.
		allowed := false
		for _, p := range strings.Split(t.protocol, ",") {
			if strings.EqualFold(strings.TrimSpace(p), scheme) {
				allowed = true
			}
		}
		if !allowed {
			return refuse("AuthorizationProtocolMismatch",
				"This SAS allows protocol "+strconv.Quote(t.protocol)+
					" and the request arrived over "+scheme+".")
		}
	}
	if t.ip != "" {
		caller := net.ParseIP(clientIP(r))
		if caller == nil || !sasIPAllowed(t.ip, caller) {
			return refuse("AuthorizationSourceIPMismatch",
				"This SAS allows source IP "+strconv.Quote(t.ip)+
					" and the request came from "+clientIP(r)+".")
		}
	}
	return nil
}

// sasIPAllowed matches sip, which is a single address or an inclusive range
// written as "first-last".
func sasIPAllowed(sip string, caller net.IP) bool {
	first, last, isRange := strings.Cut(sip, "-")
	lo := net.ParseIP(strings.TrimSpace(first))
	if lo == nil {
		return false
	}
	if !isRange {
		return lo.Equal(caller)
	}
	hi := net.ParseIP(strings.TrimSpace(last))
	if hi == nil {
		return false
	}
	// Compare as 16-byte forms so a v4 address written either way still
	// orders correctly against the bounds.
	c, l, h := caller.To16(), lo.To16(), hi.To16()
	if c == nil || l == nil || h == nil {
		return false
	}
	return string(c) >= string(l) && string(c) <= string(h)
}

// checkPermission is the check the whole milestone exists for.
//
// The refusal names the letter it wanted and the operation it was for,
// because "403" tells you nothing about which of sp's letters was missing.
func (t *sasToken) checkPermission(kind sasKind, op sasOp) *accessRefusal {
	held := false
	for _, want := range op.perms {
		if strings.ContainsRune(t.perms, want) {
			held = true
			break
		}
	}
	// An operation only an account SAS may perform. Decided by the token's
	// KIND, because the letters are not the question: the account-SAS
	// page gives each of these a resource type and a letter, so an
	// account SAS carrying them goes on to the ordinary check below.
	if op.serviceCannot && kind != sasAccount {
		return refuse("AuthorizationPermissionMismatch",
			"A service SAS cannot grant "+op.name+". Microsoft's own list: containers, queues "+
				"and tables cannot be created, deleted or listed, container metadata and "+
				"properties cannot be read or written, a queue cannot be cleared and its "+
				"metadata cannot be written, and containers cannot be leased. Use an account "+
				"SAS, or the account key.")
	}
	if !held {
		return refuse("AuthorizationPermissionMismatch",
			"This SAS grants sp="+strconv.Quote(t.perms)+t.permsFrom+" and "+op.name+
				" needs "+sasPermsPhrase(op.perms)+".")
	}
	// A letter required IN ADDITION, which only a tag condition asks for.
	// The refusal names it apart from the first, because "needs t" and
	// "ALSO needs t" send a person to two different places: the first says
	// the operation is the wrong one for this token, the second that the
	// operation is permitted and the CONDITION on it is not.
	if op.also != 0 && !strings.ContainsRune(t.perms, rune(op.also)) {
		return refuse("AuthorizationPermissionMismatch",
			"This SAS grants sp="+strconv.Quote(t.perms)+t.permsFrom+" and "+op.name+
				" also needs "+sasPermsPhrase(string(op.also))+".")
	}
	return nil
}

// withStoredPolicy returns a copy of the token with sp, st and se taken
// from the stored access policy it names.
//
// Each field comes from the token OR the policy and never both: Microsoft
// documents a field in both as 400 Bad Request, which is what stops a token
// widening a policy that was narrowed to revoke it. The error CODE for that
// is not documented and could not be measured offline, so
// InvalidQueryParameterValue is Nimbus's choice, said here rather than
// passed off as Azure's. The same is true of a policy that does not exist
// (AuthenticationFailed here) -- Microsoft documents that deleting or
// renaming the Id revokes every token naming it, not what the refusal says.
//
// The policy is read on EVERY request, so a change takes effect at once.
// Azure documents that a change "might take up to 30 seconds"; being
// prompt is the direction a client cannot be hurt by, and nothing correct
// against a 30-second window is wrong against an immediate one.
func (t *sasToken) withStoredPolicy(a *Account, container string) (*sasToken, *accessRefusal) {
	missing := authFailed("This SAS names stored access policy si=" + strconv.Quote(t.identifier) +
		", and container " + strconv.Quote(container) + " holds no policy with that Id. " +
		"A deleted or renamed policy revokes every token that names it.")
	c := a.Container(container)
	if c == nil {
		return nil, missing
	}
	p, ok := c.AccessPolicy(t.identifier)
	if !ok {
		return nil, missing
	}

	out := *t
	from := " (from stored access policy " + strconv.Quote(p.ID) + ")"
	for _, f := range []struct {
		name, label   string
		token, policy string
		dst           *string
	}{
		{"sp", "permission", t.perms, p.Permission, &out.perms},
		{"st", "start", t.start, p.Start, &out.start},
		{"se", "expiry", t.expiry, p.Expiry, &out.expiry},
	} {
		if f.token != "" && f.policy != "" {
			return nil, &accessRefusal{
				Code: "InvalidQueryParameterValue", Status: http.StatusBadRequest,
				Msg: "The " + f.label + " (" + f.name + ") is set both in this SAS and in stored access policy " +
					strconv.Quote(p.ID) + ". It may come from one or the other, never both.",
			}
		}
		if f.policy != "" {
			*f.dst = f.policy
		}
	}
	if p.Permission != "" {
		out.permsFrom = from
	}
	if out.expiry == "" {
		return nil, authFailed("Neither this SAS nor stored access policy " + strconv.Quote(p.ID) +
			" sets an expiry (se), and one of them must.")
	}
	if out.perms == "" {
		return nil, authFailed("Neither this SAS nor stored access policy " + strconv.Quote(p.ID) +
			" sets a permission (sp), and one of them must.")
	}
	return &out, nil
}

func sasPermsPhrase(perms string) string {
	names := map[rune]string{
		'r': "r (read)", 'w': "w (write)", 'a': "a (add)",
		'c': "c (create)", 'd': "d (delete)", 'l': "l (list)",
	}
	var out []string
	for _, p := range perms {
		if n, ok := names[p]; ok {
			out = append(out, n)
		} else {
			out = append(out, string(p))
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return "one of " + strings.Join(out, ", ")
}
