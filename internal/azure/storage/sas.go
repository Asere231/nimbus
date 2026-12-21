package storage

import (
	"crypto/hmac"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// A Shared Access Signature is how Azure delegates storage access without
// handing over the account key. The client builds a string from the
// permissions, the validity window and the scope, signs it with the account
// key and sends the whole lot as query parameters:
//
//	?se=2030-01-01T00:00:00Z&sp=r&sv=2026-04-06&sr=b&sig={base64 signature}
//
// Nimbus verifies it for real, which it can because Nimbus ISSUED the account
// key. That is the half that makes a local SAS worth anything: it needs no
// principal and no OAuth, unlike Shared Key, which carries no identity at all.
//
// # Where the layouts came from
//
// The string-to-sign is unforgiving and NOT guessable, and the documentation
// runs out before the clients do: `az` 2.90.0 sends sv=2026-04-06, and
// Microsoft's create-service-sas page documents no layout newer than
// 2020-12-06. So the docs are not the spec here.
//
// What settled it is that a token from a real client, signed with a key we
// chose, is an ORACLE: the signature is a checkable answer, so a candidate
// layout can be confirmed offline by reproducing it byte for byte. All three
// layouts below were measured that way rather than read, and the tokens are
// kept as fixtures in TestSASStringToSign so the measurement is pinned instead
// of remembered. Two findings that only an oracle could give:
//
//   - sv=2026-04-06 adds NO fields over 2020-12-06. Candidates with 17 to 22
//     fields were all tried and all failed.
//   - the ACCOUNT layout ends in a trailing newline and the service layout
//     does not. The same account string without it signs differently, which is
//     a 403 explaining nothing.
//
// The version ladder below compares sv lexicographically, which is correct
// because a service version IS an ISO date -- and it means a version newer
// than anything known today takes the newest layout rather than being refused,
// which is what 2026-04-06 proved is the right guess.

// The service versions whose layouts are implemented. Older than the last is
// refused BY NAME rather than attempted: a wrong field count is a signature
// mismatch that names nothing, and guessing is how you get one.
const (
	sasVerEncryptionScope = "2020-12-06" // adds ses
	sasVerDirectory       = "2020-02-10" // adds sr=d and sdd
	sasVerSignedResource  = "2018-11-09" // adds sr, sst
	sasVerOldest          = "2015-04-05" // adds sip, spr
)

// sasToken is the parsed query-string credentials of a SAS.
//
// Every field is signed, including the ones Nimbus does not act on -- a
// response-header override that is dropped from the string-to-sign is a
// mismatch, so they are parsed whether or not they are honoured.
type sasToken struct {
	sig        string // sig: the signature itself, not part of what is signed
	version    string // sv
	perms      string // sp
	start      string // st
	expiry     string // se
	ip         string // sip
	protocol   string // spr
	identifier string // si: a stored access policy on the container

	// permsFrom says where perms came from when it was not the token, so a
	// refusal names the stored policy rather than an sp the caller never
	// wrote. Not a query parameter.
	permsFrom string

	// Service SAS only.
	resource string // sr: "b" one blob, "bv" one version of one, "c" one container, "d" one directory, "f" one file, "s" one share
	snapshot string // sst
	encScope string // ses

	// dirDepth is sdd, the number of path segments the signed directory
	// has. It is NOT signed -- measured 2026-12-16 against a real token
	// from `az storage fs directory generate-sas`, reproduced offline
	// from the account key -- and it does not need to be, because it is
	// an INPUT to the signed string: the directory is reconstructed as
	// the first sdd segments of the path the request addresses, so a
	// token presented with any other depth builds a different canonical
	// resource and fails the signature. Held as the raw string so a
	// malformed one can be named in the refusal.
	dirDepth string // sdd
	// tableName is `tn`, which a table SAS carries and the string-to-sign does
	// NOT. Like `sdd` it is an INPUT to the signed string rather than something
	// to be trusted: the canonical resource is built from it, so a token
	// presented with any other table name computes a different string and fails
	// the signature. Only the $batch envelope needs it -- every other table
	// request names its table in the path.
	tableName string

	// Table service SAS only: the key range the token reaches.
	//
	// Microsoft: "The `startPk`, `startRk`, `endPk`, and `endRk` fields
	// define a range of table entities that are associated with a shared
	// access signature. Table queries return only results that are within
	// the range, and attempts to use the shared access signature to add,
	// update, or delete entities outside this range will fail." They are
	// SIGNED -- they sit at the end of the table layout, and the page is
	// explicit that they take their newlines even when empty.
	startPK, startRK, endPK, endRK string // spk, srk, epk, erk

	// Account SAS only.
	services string // ss: which services, e.g. "bqtf"
	resTypes string // srt: service / container / object, e.g. "sco"

	// Response-header overrides: signed, not acted on.
	rscc, rscd, rsce, rscl, rsct string

	// User delegation SAS only: the key's own fields, copied into the token
	// by the client, and the fields Nimbus signs but refuses by name.
	keyObjectID, keyTenantID string // skoid, sktid
	keyStart, keyExpiry      string // skt, ske
	keyService, keyVersion   string // sks, skv
	authorizedOID            string // saoid
	unauthorizedOID          string // suoid
	correlationID            string // scid: signed, carries no authority
	delegatedTenant          string // skdutid
	delegatedOID             string // sduoid
	requestHeaders           string // srh: the signed header NAMES, comma-separated
	requestQuery             string // srq: the signed query-parameter NAMES

	// The "name:value" lines srh and srq really sign, resolved from the
	// request by resolveSignedExtras. The query parameter carries only the
	// NAMES -- the values travel inside the signature, read off the
	// request, which is what makes the signature cover them. The same
	// shape as a GOOG4 signed-header list, and the reason these cannot be
	// signed from the token alone.
	headerLines []string
	queryLines  []string
}

// resolveSignedExtras fills the "name:value" lines srh and srq sign, from
// the request in front of us.
//
// Both fields were parsed, carried into the string to sign as their
// comma-joined NAME list and refused by name -- and the refusal was
// hiding a layout that could never have verified, because the values are
// what is signed. Measured against azure-storage-blob 12.31.1, which
// builds the query parameter as the encoded names and the signed block as
// `k1:v1\nk2:v2` (_shared/shared_access_signature.py, add_request_headers
// and add_request_query_params).
//
// The name's own spelling from srh is used, not Go's canonical form: the
// signer hashed the name as it wrote it, and r.Header.Values canonicalises
// the LOOKUP, so the map is still read correctly.
//
// A value is taken VERBATIM -- no trimming, no whitespace collapsing. That
// is the opposite of GOOG4, where a signer canonicalises before hashing,
// so copying the Cloud Storage rule here would quietly change the string
// and fail every real token.
func (t *sasToken) resolveSignedExtras(r *http.Request) *accessRefusal {
	lines := func(list, what string, lookup func(string) (string, bool)) ([]string, *accessRefusal) {
		if list == "" {
			return nil, nil
		}
		out := make([]string, 0, 4)
		for _, name := range strings.Split(list, ",") {
			if name == "" {
				continue
			}
			v, ok := lookup(name)
			if !ok {
				// The signature would fail anyway -- an absent value
				// contributes an empty one -- but "the request does not
				// carry x" is the diagnosis, where a signature mismatch
				// sends somebody to check their key.
				return nil, authFailed("This SAS signs the " + what + " " + strconv.Quote(name) +
					", which this request does not carry.")
			}
			out = append(out, name+":"+v)
		}
		return out, nil
	}

	hdrs, refusal := lines(t.requestHeaders, "request header", func(name string) (string, bool) {
		vs := r.Header.Values(name)
		if len(vs) == 0 {
			return "", false
		}
		return strings.Join(vs, ","), true
	})
	if refusal != nil {
		return refusal
	}
	q := r.URL.Query()
	params, refusal := lines(t.requestQuery, "request query parameter", func(name string) (string, bool) {
		if !q.Has(name) {
			return "", false
		}
		return q.Get(name), true
	})
	if refusal != nil {
		return refusal
	}
	t.headerLines, t.queryLines = hdrs, params
	return nil
}

// sasKind says which of the two schemes a token is. They sign different
// strings of different lengths, so a single implementation that assumes one
// silently fails the other.
type sasKind int

const (
	sasService sasKind = iota
	sasAccount
	sasUserDelegation
)

// sasVerUserDelegation is the oldest service version whose user delegation
// layout is implemented. It is the one az 2.90.0 sends, and 2026-10-06 (the
// Python SDK's) signs the identical 28 fields -- both measured against real
// tokens. Older versions sign fewer fields; no client here produces one, so
// there is nothing to check a guess against, and they are refused by name.
const sasVerUserDelegation = "2026-04-06"

// sasVerFileDelegation is the same for Azure Files, whose only documented
// layout begins here.
const sasVerFileDelegation = "2025-07-05"

// accessRefusal is a refusal carrying the Azure error code for it.
//
// There is more than one way for a credential to be wrong and clients match on
// the code, not the status: a bad signature is AuthenticationFailed, a
// signature that verifies over permissions not covering the request is
// AuthorizationPermissionMismatch, and an anonymous request to a private
// container is a 404 ResourceNotFound -- because Azure will not tell an
// unauthenticated caller that a container it cannot reach exists.
//
// Status is the HTTP status, and zero means 403, which is what nearly all of
// these are.
type accessRefusal struct {
	Code   string
	Msg    string
	Status int
}

func (e *accessRefusal) Error() string { return e.Code + ": " + e.Msg }

// status is the HTTP status to answer with, defaulting to 403.
func (e *accessRefusal) status() int {
	if e.Status == 0 {
		return http.StatusForbidden
	}
	return e.Status
}

func authFailed(msg string) *accessRefusal {
	return refuse("AuthenticationFailed", msg)
}

// refuse is a 403 with an Azure error code. Named fields and a constructor
// rather than positional literals, because adding Status to this struct broke
// every one of the seven positional literals that existed -- and the next
// field would do it again.
func refuse(code, msg string) *accessRefusal {
	return &accessRefusal{Code: code, Msg: msg}
}

// hasSAS reports whether a request carries SAS credentials at all.
//
// It reads the RAW query rather than the parsed values, which matters more than
// it looks. url.Values comes from URL.Query(), which DISCARDS its parse error
// and returns only the pairs it could decode -- so a signature containing a
// malformed percent-escape disappears entirely, the request presents as having
// no credentials, and it is judged as ANONYMOUS. Measured against a real
// token: corrupting the last character of "...sig=abc%3D" gives "%3X", and the
// read of a private blob came back 404 "the specified resource does not
// exist", which is true of nothing and says nothing about the real problem.
//
// Demoting a broken credential to no credential is the quiet kind of wrong
// this project keeps writing rules about. A request that MEANT to present a
// SAS is judged as one, and a signature that cannot be read is refused saying
// so.
func hasSAS(r *http.Request) bool {
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if name, _, _ := strings.Cut(pair, "="); name == "sig" {
			return true
		}
	}
	return false
}

// parseSAS reads a SAS out of the query string.
//
// It refuses, by name, every token whose shape Nimbus does not implement
// rather than attempting one and reporting a signature mismatch. The
// FilterExpression rule: a refusal that names the construct is debuggable and
// a wrong answer is not.
// parseSAS reads a token out of a query string. The SERVICE is needed
// because the token's SHAPE differs by it: a blob service SAS always
// carries `sr`, and a queue or table service SAS carries NONE -- the page
// has no `q` or `t` value for sr, and measurement confirms it (az and both
// SDKs send se, sp, sv, sig, plus `tn` for a table, and nothing else).
// Without the service, "neither sr nor ss/srt" could only be read as
// malformed, which is what made a real queue token answer a refusal
// blaming a field it is not supposed to have.
func parseSAS(q url.Values, svc Service) (*sasToken, sasKind, *accessRefusal) {
	t := &sasToken{
		sig: q.Get("sig"), version: q.Get("sv"), perms: q.Get("sp"),
		start: q.Get("st"), expiry: q.Get("se"),
		ip: q.Get("sip"), protocol: q.Get("spr"), identifier: q.Get("si"),
		resource: q.Get("sr"), snapshot: q.Get("sst"), encScope: q.Get("ses"),
		dirDepth: q.Get("sdd"), tableName: q.Get("tn"),
		services: q.Get("ss"), resTypes: q.Get("srt"),
		startPK: q.Get("spk"), startRK: q.Get("srk"),
		endPK: q.Get("epk"), endRK: q.Get("erk"),
		rscc: q.Get("rscc"), rscd: q.Get("rscd"), rsce: q.Get("rsce"),
		rscl: q.Get("rscl"), rsct: q.Get("rsct"),
		keyObjectID: q.Get("skoid"), keyTenantID: q.Get("sktid"),
		keyStart: q.Get("skt"), keyExpiry: q.Get("ske"),
		keyService: q.Get("sks"), keyVersion: q.Get("skv"),
		authorizedOID: q.Get("saoid"), unauthorizedOID: q.Get("suoid"), correlationID: q.Get("scid"),
		delegatedTenant: q.Get("skdutid"), delegatedOID: q.Get("sduoid"),
		requestHeaders: q.Get("srh"), requestQuery: q.Get("srq"),
	}
	// An empty sig here means the parameter was PRESENT -- hasSAS said so from
	// the raw query -- and could not be decoded. Almost always a mangled
	// percent-escape from a token that was edited or re-quoted somewhere.
	if t.sig == "" {
		return nil, 0, authFailed("The SAS signature (sig) could not be read. " +
			"It is present but did not decode, which usually means a malformed percent-escape " +
			"-- check that the token was not truncated or re-quoted.")
	}
	if t.version == "" {
		return nil, 0, authFailed("SAS token is missing the service version (sv).")
	}
	if t.version < sasVerOldest {
		return nil, 0, authFailed("SAS service version " + strconv.Quote(t.version) +
			" is older than " + sasVerOldest + ", which Nimbus does not implement.")
	}

	if t.resource == "bv" {
		t.snapshot = q.Get("versionid")
		if ref := t.checkVersionShape(); ref != nil {
			return nil, 0, ref
		}
	}

	// skoid/sktid mark a user delegation SAS, signed with a key rather than
	// the account key. See delegation.go.
	if t.keyObjectID != "" || t.keyTenantID != "" {
		if ref := t.checkUserDelegationShape(svc); ref != nil {
			return nil, 0, ref
		}
		return t, sasUserDelegation, nil
	}

	// sr marks a service SAS, ss/srt an account SAS. Neither or both is not a
	// token any client produces.
	hasAcct := t.services != "" || t.resTypes != ""
	switch {
	case t.resource != "" && hasAcct:
		return nil, 0, authFailed("SAS token carries both a signed resource (sr) and account fields (ss/srt).")
	case hasAcct:
		if t.services == "" || t.resTypes == "" {
			return nil, 0, authFailed("An account SAS needs both signed services (ss) and resource types (srt).")
		}
		// A stored policy lives on a container, and an account SAS is not
		// scoped to one. Azure does not support si here either.
		if t.identifier != "" {
			return nil, 0, authFailed("An account SAS cannot name a stored access policy (si=" +
				strconv.Quote(t.identifier) + "); a stored policy belongs to a container or a share, so only a " +
				"service SAS (sr=c or sr=b, sr=s or sr=f) may use one.")
		}
		return t, sasAccount, nil
	case t.resource != "" && svc == ServiceFile:
		if t.resource != "f" && t.resource != "s" {
			return nil, 0, authFailed("SAS signed resource sr=" + strconv.Quote(t.resource) +
				" is not one of Azure Files: it is sr=f (one file) or sr=s (one share).")
		}
		return t, sasService, nil
	case t.resource != "":
		switch t.resource {
		case "b", "bv", "c":
		case "d":
			if ref := t.checkDirectoryShape(); ref != nil {
				return nil, 0, ref
			}
		default:
			return nil, 0, authFailed("SAS signed resource sr=" + strconv.Quote(t.resource) +
				" is not implemented; Nimbus supports sr=b (one blob), sr=bv (one version of a blob), sr=c (one container) " +
				"and sr=d (one directory).")
		}
		return t, sasService, nil
	case svc == ServiceQueue || svc == ServiceTable:
		// A service SAS for these two, which carry no signed resource.
		// An account SAS really is caught by the hasAcct case above now:
		// until 2026-12-16 this case sat ABOVE it, so every queue and
		// table account SAS was judged against the service layout and
		// could never match its signature, while the blob control -- the
		// identical token with ss=b -- answered 200. The comment here
		// claimed the account case was above and only the both-fields
		// refusal was, which is the evidence the order was never
		// intended, and it is why the bug survived: anyone reading the
		// branch was told the case could not arise.
		if t.identifier != "" && svc == ServiceQueue {
			// `si` names a stored access policy, and Nimbus serves no
			// queue ACL -- there is no Set Queue ACL operation here (a
			// table's has been served since 2026-12-20, and a table's si is
			// resolved as a container's is), so a policy could never have
			// been created for a token to name. Refused BY NAME rather
			// than resolved to nothing: a policy that resolved to
			// nothing would silently supply no permissions, and a token
			// that deliberately omits sp because its policy carries it
			// would then be read as granting nothing at all, which is a
			// refusal whose reason points nowhere.
			return nil, 0, authFailed("This SAS names a stored access policy (si=" +
				strconv.Quote(t.identifier) + "), and Nimbus serves no stored access policy for " +
				"the " + serviceLabel(svc) + " service -- there is no " +
				aclOperationName(svc) + " operation here for one to have been " +
				"created by. Put the permissions, start and expiry in the token itself.")
		}
		return t, sasService, nil
	}
	return nil, 0, authFailed("SAS token has neither a signed resource (sr) nor account fields (ss/srt).")
}

// stringToSign builds the exact string the client signed.
//
// The field ORDER and the exact field COUNT are the whole contract: an unset
// optional field is an empty string that still takes its newline, so a dropped
// field shifts everything after it and produces a mismatch that names nothing.
// Each layout's count is asserted by a test for that reason.
//
// It returns the layout's name alongside the string so a refusal can say which
// one it chose -- with three layouts in play, "the signature did not match" is
// only half an answer.
func (t *sasToken) stringToSign(kind sasKind, account string, svc Service, container, blob string) (sts, layout string) {
	if kind == sasUserDelegation {
		if svc == ServiceFile {
			return t.fileStringToSign(account, container, blob), "file user-delegation/" + sasVerFileDelegation
		}
		return t.userDelegationStringToSign(account, container, blob), "user-delegation/" + sasVerUserDelegation
	}
	if kind == sasAccount {
		// account, sp, ss, srt, st, se, sip, spr, sv [, ses] and then a
		// TRAILING newline -- measured, and load-bearing.
		fields := []string{
			strings.ToLower(account),
			t.perms, t.services, t.resTypes,
			t.start, t.expiry, t.ip, t.protocol, t.version,
		}
		layout = "account/" + sasVerOldest
		if t.version >= sasVerEncryptionScope {
			fields = append(fields, t.encScope)
			layout = "account/" + sasVerEncryptionScope
		}
		return strings.Join(fields, "\n") + "\n", layout
	}

	if svc == ServiceFile {
		return t.fileStringToSign(account, container, blob), "file/" + sasVerOldest
	}

	// A service SAS's resource is the path the SIGNATURE is scoped to, which
	// is not the same thing as the path the request addresses. sr says which:
	// sr=c signs the CONTAINER and is then used on the blobs inside it, so a
	// container SAS reading a blob still signs the container. Appending the
	// addressed blob regardless would make every such request fail with a
	// signature mismatch -- and the mismatch would name the right string for
	// the wrong scope, which is the least debuggable combination there is.
	//
	// The service name goes in front and there is no trailing slash. It is the
	// URL-DECODED path, which is what r.URL.Path already holds.
	name := container
	if svc == ServiceTable {
		// Microsoft: "If the signed resource is a table, ensure that the
		// table name is lowercase in the canonicalized format." So a
		// token signed over "T1" and one signed over "t1" are the same
		// token, which is consistent with Nimbus matching table names
		// without regard to case everywhere else.
		name = strings.ToLower(name)
	}
	res := "/" + serviceLabel(svc) + "/" + account + "/" + name
	// sr=d signs the DIRECTORY, which the caller has already derived from
	// the request -- see directoryOf. A depth of 0 is the container root,
	// which Microsoft's own example gives, so the directory is empty and
	// the resource is the container itself with NO trailing slash.
	if (t.resource == "b" || t.resource == "bv" || t.resource == "d") && blob != "" {
		res += "/" + blob
	}

	// The first eight fields are the same on every service, and what
	// follows them is NOT. Settled by oracle on 2026-12-15, reproducing
	// each real signature offline from the account key, with two
	// independent clients agreeing on each:
	//
	//	QUEUE  8 fields and nothing more.
	//	       az 2.90.0 sv=2026-04-06, azure-storage-queue 12.18.1
	//	       sv=2026-10-06. Two different versions, same layout, so no
	//	       newer version adds a field.
	//	TABLE  the eight plus spk, srk, epk, erk -- twelve. Microsoft:
	//	       "String-to-sign for a table must include the additional
	//	       parameters, even if they're empty strings." az 2.90.0 and
	//	       azure-data-tables 12.7.0, both sv=2019-02-02.
	//	BLOB   the eight plus sr, sst [, ses] and the five response-header
	//	       overrides, as measured in Milestone 22.
	//
	// Neither queue nor table carries `sr` AT ALL, which is why a real
	// token for either arrives with no signed resource -- see parseSAS.
	fields := []string{t.perms, t.start, t.expiry, res, t.identifier, t.ip, t.protocol, t.version}
	switch svc {
	case ServiceQueue:
		return strings.Join(fields, "\n"), "queue/" + sasVerOldest
	case ServiceTable:
		fields = append(fields, t.startPK, t.startRK, t.endPK, t.endRK)
		return strings.Join(fields, "\n"), "table/" + sasVerOldest
	}
	layout = "service/" + sasVerOldest
	if t.version >= sasVerSignedResource {
		fields = append(fields, t.resource, t.snapshot)
		layout = "service/" + sasVerSignedResource
	}
	if t.version >= sasVerEncryptionScope {
		fields = append(fields, t.encScope)
		layout = "service/" + sasVerEncryptionScope
	}
	fields = append(fields, t.rscc, t.rscd, t.rsce, t.rscl, t.rsct)
	return strings.Join(fields, "\n"), layout
}

// serviceLabel is the service's name as it appears in a signed resource.
func serviceLabel(svc Service) string {
	switch svc {
	case ServiceQueue:
		return "queue"
	case ServiceTable:
		return "table"
	case ServiceFile:
		return "file"
	default:
		return "blob"
	}
}

// verifySignature checks the token's sig against both account keys.
//
// Both, because an account has two and either may be the one that signed --
// the same reason the Shared Key path tries both. hmac.Equal rather than ==
// for the usual reason, even though nothing here is a secret worth timing.
func (t *sasToken) verifySignature(a *Account, kind sasKind, svc Service, container, blob string) *accessRefusal {
	sts, layout := t.stringToSign(kind, a.Name, svc, container, blob)
	for _, k := range a.Keys {
		if want, err := Sign(k, sts); err == nil && hmac.Equal([]byte(want), []byte(t.sig)) {
			return nil
		}
	}
	// The string-to-sign is quoted because it is the single most useful thing
	// in this error, exactly as it is for Shared Key. There is no secret in
	// it: it carries the permissions, the window and the scope, never the key.
	return authFailed("SAS signature did not match. Layout " + layout +
		", string-to-sign used was: " + strconv.Quote(sts))
}

// clientIP is the caller's address without its port, for sip.
func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.Contains(host[i+1:], "]") {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}

// aclOperationName is the Set ACL operation a service would have, named in
// the refusal so somebody can search for it rather than guess.
func aclOperationName(svc Service) string {
	switch svc {
	case ServiceQueue:
		return "Set Queue ACL"
	case ServiceTable:
		return "Set Table ACL"
	default:
		return "Set Container ACL"
	}
}
