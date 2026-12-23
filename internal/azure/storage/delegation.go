package storage

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/azure/abac"
)

// User delegation keys, and the SAS signed with one.
//
// A service SAS is signed with the ACCOUNT key, so anybody holding a token
// has, in effect, been handed a piece of the account owner's authority. A
// user delegation SAS is signed with a key the service gives to an
// AUTHENTICATED PRINCIPAL instead:
//
//	POST /?restype=service&comp=userdelegationkey   (OAuth bearer token only)
//	<KeyInfo><Start/><Expiry/></KeyInfo>
//	-> <UserDelegationKey><SignedOid/><SignedTid/>...<Value/></UserDelegationKey>
//
// The key names the principal (SignedOid, SignedTid) and its own window, and
// the client copies those into the token as skoid, sktid, skt, ske, sks and
// skv. The service then checks the signature by recomputing the key -- which
// is why the key is DERIVED here rather than generated and stored: from the
// fields the token carries plus a secret only this account has. A token that
// claims somebody else's skoid, or a key window that was never issued,
// derives a different key and fails its signature. The tie between the SAS
// and the principal is the cryptography, not a field nobody checks.
//
// What the SAS may then do is the INTERSECTION of its sp and the principal's
// own RBAC (Microsoft: "the permissions granted to the client ... are the
// intersection of the permissions granted to the security principal ... and
// the permissions granted on the SAS token"). Nimbus asks the Azure server's
// RBAC evaluator through Handler.Authorize, which decides only under
// --enforce-iam, as every other identity check here does.
//
// Microsoft's documented key limits are enforced: the start and the expiry
// must both be within seven days of now. Where an error CODE is not
// documented, the message says what is wrong and the code is Nimbus's
// choice; those places say so.

// ActionGenerateUserDelegationKey is the RBAC action minting a key needs, at
// the storage account. It is a control-plane action (in a role's Actions,
// not its DataActions), which is why Storage Blob Delegator can mint a key
// and read nothing.
const ActionGenerateUserDelegationKey = "Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action"

// The File service's own. A key is for the service it was asked of.
const actionGenerateFileDelegationKey = "Microsoft.Storage/storageAccounts/fileServices/generateUserDelegationKey/action"

// The oldest x-ms-version a key may be requested with, documented.
const delegationKeyOldestVersion = "2018-11-09"

// The longest a key may run, documented: "within seven days of the current
// date".
const delegationKeyMaxAhead = 7 * 24 * time.Hour

// RBACRequest is one question for the Azure server's role evaluator.
type RBACRequest struct {
	ObjectID  string // the principal: the bearer token's oid, or a key's skoid
	Account   string
	Container string // empty for an account-level action
	Action    string
	Data      bool // a DataAction rather than an Action
	// Facts is what the request looks like to a role assignment's condition.
	Facts abac.Facts
}

func newDelegationSecret() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

// secret returns the account's delegation secret, making one for an account
// that was built by hand without one.
func (a *Account) secret() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.delegationSecret) == 0 {
		a.delegationSecret = newDelegationSecret()
	}
	return a.delegationSecret
}

// delegationKeyValue derives the key a client signs with.
//
// The times are reduced to unix seconds rather than hashed as the text the
// client sent: the SDK parses SignedStart and SignedExpiry into datetimes
// and writes them back out in its own format, so the token's skt is not
// necessarily the string the service returned -- only the same instant.
//
// userTenant is the DelegatedUserTid a key was asked for with, and it counts:
// a SAS can then neither drop the tenant of a key that has one nor claim one
// the key was not issued for. A key without one derives as it always has, so
// keys issued before it was kept still work.
func (a *Account) delegationKeyValue(oid, tid string, start, expiry time.Time, service, version, userTenant string) string {
	m := hmac.New(sha256.New, a.secret())
	fields := []string{
		"nimbus-user-delegation-key-v1",
		strings.ToLower(oid), strings.ToLower(tid),
		strconv.FormatInt(start.Unix(), 10), strconv.FormatInt(expiry.Unix(), 10),
		service, version,
	}
	if userTenant != "" {
		fields = append(fields, strings.ToLower(userTenant))
	}
	m.Write([]byte(strings.Join(fields, "\n")))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// bearerClaims reads oid and tid from an unsigned bearer JWT, which is what
// Nimbus's token endpoint issues. Nothing is verified: Nimbus signs its
// tokens with a literal string, and checking it would prove only that
// Nimbus issued it. ok is false when the header is not a bearer token.
func bearerClaims(header string) (oid, tid string, ok bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", "", false
	}
	parts := strings.Split(strings.TrimSpace(header[len(prefix):]), ".")
	if len(parts) < 2 {
		return "", "", true
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", true
	}
	var claims struct {
		OID string `json:"oid"`
		TID string `json:"tid"`
	}
	_ = json.Unmarshal(payload, &claims)
	return claims.OID, claims.TID, true
}

type keyInfoXML struct {
	XMLName xml.Name `xml:"KeyInfo"`
	Start   string   `xml:"Start"`
	Expiry  string   `xml:"Expiry"`
	// The tenant of the user a SAS signed with this key will be bound to,
	// when that is not the key owner's own.
	DelegatedUserTid string `xml:"DelegatedUserTid"`
}

type userDelegationKeyXML struct {
	XMLName       xml.Name `xml:"UserDelegationKey"`
	SignedOid     string   `xml:"SignedOid"`
	SignedTid     string   `xml:"SignedTid"`
	SignedStart   string   `xml:"SignedStart"`
	SignedExpiry  string   `xml:"SignedExpiry"`
	SignedService string   `xml:"SignedService"`
	SignedVersion string   `xml:"SignedVersion"`
	// Microsoft: returned "if DelegatedUserTid is specified".
	SignedDelegatedUserTid string `xml:"SignedDelegatedUserTid,omitempty"`
	Value                  string `xml:"Value"`
}

// userDelegationKey is Get User Delegation Key.
func (h *Handler) userDelegationKey(w http.ResponseWriter, r *http.Request, a *Account, svc Service) string {
	service, action := "b", ActionGenerateUserDelegationKey
	if svc == ServiceFile {
		service, action = "f", actionGenerateFileDelegationKey
	}
	if r.Method != http.MethodPost {
		WriteError(w, http.StatusMethodNotAllowed, "UnsupportedHttpVerb",
			"Get User Delegation Key is a POST.")
		return "blob: user delegation key: " + r.Method
	}

	// Only a principal can be given a key, so only an OAuth caller may ask.
	// Shared Key and SAS carry no principal at all. Microsoft documents the
	// operation as Microsoft Entra ID only and not the refusal's code;
	// AuthenticationFailed is Nimbus's choice.
	oid, tid, isBearer := bearerClaims(r.Header.Get("Authorization"))
	if !isBearer {
		WriteError(w, http.StatusForbidden, "AuthenticationFailed",
			"Get User Delegation Key needs an OAuth bearer token (Microsoft Entra ID). "+
				"Shared Key and SAS carry no principal for the key to belong to.")
		return "blob: user delegation key refused: not a bearer token"
	}
	if oid == "" || tid == "" {
		WriteError(w, http.StatusForbidden, "AuthenticationFailed",
			"The bearer token carries no oid or tid claim, so there is no principal to issue a key to.")
		return "blob: user delegation key refused: no oid/tid in the token"
	}
	if h.Authorize != nil {
		if ok, why := h.Authorize(RBACRequest{
			ObjectID: oid, Account: a.Name, Action: action,
			Facts: h.facts(r, a, ServiceBlob, "get user delegation key"),
		}); !ok {
			WriteError(w, http.StatusForbidden, "AuthorizationPermissionMismatch",
				"Principal "+oid+" may not perform "+action+
					" on storage account "+a.Name+": "+why)
			return "blob: user delegation key denied for " + oid
		}
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	var info keyInfoXML
	if err == nil {
		err = xml.Unmarshal(raw, &info)
	}
	if err != nil {
		WriteError(w, 400, "InvalidXmlDocument", "The KeyInfo body is not valid XML: "+err.Error())
		return "blob: user delegation key: bad KeyInfo"
	}

	now := time.Now().UTC()
	start, expiry, msg := delegationWindow(info, now)
	if msg != "" {
		// Not documented as a code; InvalidXmlNodeValue is Nimbus's choice
		// and the message names the node and the rule.
		WriteError(w, 400, "InvalidXmlNodeValue", msg)
		return "blob: user delegation key refused: " + msg
	}

	version := r.Header.Get("x-ms-version")
	if version == "" {
		version = APIVersion
	}
	if version < delegationKeyOldestVersion {
		WriteError(w, 400, "InvalidHeaderValue", "Get User Delegation Key needs x-ms-version "+
			delegationKeyOldestVersion+" or later; got "+strconv.Quote(version)+".")
		return "blob: user delegation key: old version"
	}

	userTenant := strings.TrimSpace(info.DelegatedUserTid)
	writeXML(w, 200, userDelegationKeyXML{
		SignedOid: oid, SignedTid: tid,
		SignedStart: start.Format(time.RFC3339), SignedExpiry: expiry.Format(time.RFC3339),
		SignedService: service, SignedVersion: version,
		SignedDelegatedUserTid: userTenant,
		Value:                  a.delegationKeyValue(oid, tid, start, expiry, service, version, userTenant),
	})
	return ""
}

// delegationWindow validates a key's requested window, to the second. The
// message is empty when the window is acceptable.
func delegationWindow(info keyInfoXML, now time.Time) (start, expiry time.Time, msg string) {
	if strings.TrimSpace(info.Expiry) == "" {
		return start, expiry, "KeyInfo has no Expiry, which is required."
	}
	expiry, err := parseSASTime(strings.TrimSpace(info.Expiry))
	if err != nil {
		return start, expiry, "KeyInfo Expiry " + strconv.Quote(info.Expiry) + " is not a time."
	}
	start = now
	if s := strings.TrimSpace(info.Start); s != "" {
		if start, err = parseSASTime(s); err != nil {
			return start, expiry, "KeyInfo Start " + strconv.Quote(info.Start) + " is not a time."
		}
	}
	start, expiry = start.Truncate(time.Second), expiry.Truncate(time.Second)
	limit := now.Add(delegationKeyMaxAhead)
	switch {
	case !expiry.After(start):
		return start, expiry, "KeyInfo Expiry " + expiry.Format(time.RFC3339) +
			" is not after Start " + start.Format(time.RFC3339) + ": a key cannot end before it starts."
	case !expiry.After(now):
		return start, expiry, "KeyInfo Expiry " + expiry.Format(time.RFC3339) + " is in the past."
	case start.After(limit) || expiry.After(limit):
		return start, expiry, "A user delegation key's Start and Expiry must both be within seven days of now (" +
			limit.Format(time.RFC3339) + " at the latest)."
	}
	return start, expiry, ""
}

// checkUserDelegationShape refuses, by name, every user delegation form
// Nimbus does not implement, before anything is attempted.
func (t *sasToken) checkUserDelegationShape(svc Service) *accessRefusal {
	oldest, service := sasVerUserDelegation, "b"
	if svc == ServiceFile {
		oldest, service = sasVerFileDelegation, "f"
	}
	if t.version < oldest {
		return authFailed("User delegation SAS service version " + strconv.Quote(t.version) +
			" is older than " + oldest + ", whose layout is the oldest Nimbus implements.")
	}
	// Microsoft: stored access policies are not supported for a user
	// delegation SAS. The key, not a container, holds the authority.
	if t.identifier != "" {
		return authFailed("A user delegation SAS cannot name a stored access policy (si=" +
			strconv.Quote(t.identifier) + "); Azure does not support one there.")
	}
	if t.services != "" || t.resTypes != "" {
		return authFailed("A user delegation SAS carries account fields (ss/srt); it is a service-scoped token.")
	}
	switch {
	case svc == ServiceFile && t.resource != "f" && t.resource != "s":
		return authFailed("User delegation SAS signed resource sr=" + strconv.Quote(t.resource) +
			" is not one of Azure Files: it is sr=f (one file) or sr=s (one share).")
	case svc == ServiceFile && (t.authorizedOID != "" || t.unauthorizedOID != "" || t.correlationID != "" ||
		t.requestHeaders != "" || t.requestQuery != ""):
		// The File layout has no place for these, so nothing would have signed
		// them and anybody could have added them.
		return authFailed("A user delegation SAS for Azure Files does not sign saoid, suoid, scid, srh or srq, " +
			"and this one carries one of them.")
	case svc == ServiceFile, t.resource == "b", t.resource == "bv", t.resource == "c":
	default:
		return authFailed("User delegation SAS signed resource sr=" + strconv.Quote(t.resource) +
			" is not implemented; Nimbus supports sr=b (one blob), sr=bv (one version of a blob) and sr=c (one container).")
	}
	for name, v := range map[string]string{
		"skoid": t.keyObjectID, "sktid": t.keyTenantID, "skt": t.keyStart,
		"ske": t.keyExpiry, "sks": t.keyService, "skv": t.keyVersion,
	} {
		if v == "" {
			return authFailed("User delegation SAS is missing " + name + ", one of the key fields it must carry.")
		}
	}
	if t.keyService != service {
		return authFailed("User delegation SAS has sks=" + strconv.Quote(t.keyService) +
			", and a key for the " + serviceLabel(svc) + " service is sks=" + service +
			". Nimbus issues delegation keys for the blob and file services, each for itself.")
	}
	// Signed and honoured by Azure, not by Nimbus. Each would change who may
	// use the token or what the request must look like, so ignoring one
	// would grant more than the token says. Refused instead.
	//
	// Only suoid is left: the service checks its POSIX access control list
	// before allowing the operation, and Nimbus has no such lists. The other
	// three identity fields are decided in delegateduser.go.
	if t.unauthorizedOID != "" {
		return authFailed("This user delegation SAS carries an unauthorized object id (suoid), whose POSIX " +
			"access control list would have to be checked. Nimbus has none, so it is refused rather than ignored.")
	}
	if t.delegatedTenant != "" && t.delegatedOID == "" {
		return authFailed("This user delegation SAS names a delegated user's tenant (skdutid) and no user (sduoid).")
	}
	return nil
}

// userDelegationStringToSign is the 28-field layout of service versions
// 2026-04-06 and later, with no trailing newline. Measured against tokens
// from az 2.90.0 and azure-storage-blob 12.31.1 (TestARealClientsUser...),
// and it matches Microsoft's "Version 2026-04-06 and later" listing.
func (t *sasToken) userDelegationStringToSign(account, container, blob string) string {
	if t.keyService == "f" {
		return t.fileStringToSign(account, container, blob)
	}
	res := "/blob/" + account + "/" + container
	// As in the service layout: sr=d signs the directory, already derived
	// from the request by the caller.
	if (t.resource == "b" || t.resource == "bv" || t.resource == "d") && blob != "" {
		res += "/" + blob
	}
	fields := []string{
		t.perms, t.start, t.expiry, res,
		t.keyObjectID, t.keyTenantID, t.keyStart, t.keyExpiry, t.keyService, t.keyVersion,
		t.authorizedOID, t.unauthorizedOID, t.correlationID, t.delegatedTenant, t.delegatedOID,
		t.ip, t.protocol, t.version, t.resource, t.snapshot, t.encScope,
	}
	// srh and srq are SLOTS rather than fields, and the two are not
	// symmetrical -- measured against the SDK, which writes
	//
	//	string_to_sign += (self._sts_srh + "\n") if self._sts_srh else "\n"
	//	string_to_sign += (self._sts_srq + "\n") if self._sts_srq else "\n"
	//
	// where _sts_srh is "k:v\n..." (its own trailing newline) and
	// _sts_srq is "\nk:v..." (a LEADING one). So the header slot is its
	// lines then a blank line, and the query slot is a blank line then
	// its lines: a token carrying one of each has 30 fields where an
	// empty one has 28. With both empty this is the two empty fields the
	// 28-field layout has always had, which is why every token measured
	// before srh existed still verifies.
	fields = append(fields, t.headerLines...)
	fields = append(fields, "") // the header slot's terminating blank line
	fields = append(fields, "") // the query slot's LEADING blank line
	fields = append(fields, t.queryLines...)
	fields = append(fields, t.rscc, t.rscd, t.rsce, t.rscl, t.rsct)
	return strings.Join(fields, "\n")
}

// verifyWithKey checks the signature against one delegation key value.
func (t *sasToken) verifyWithKey(value, account, container, blob string) *accessRefusal {
	sts := t.userDelegationStringToSign(account, container, blob)
	if want, err := Sign(value, sts); err == nil && hmac.Equal([]byte(want), []byte(t.sig)) {
		return nil
	}
	layout := "user-delegation/" + sasVerUserDelegation
	if t.keyService == "f" {
		layout = "file user-delegation/" + sasVerFileDelegation
	}
	return authFailed("User delegation SAS signature did not match. Layout " + layout + ", string-to-sign used was: " + strconv.Quote(sts) +
		". The key is derived from skoid, sktid, skt, ske, sks and skv, so a token carrying any key " +
		"field that was not issued together with the others cannot verify.")
}

// verifyDelegated derives the key the token claims and checks the
// signature, then the key's own window.
func (t *sasToken) verifyDelegated(a *Account, container, blob string, now time.Time) *accessRefusal {
	skt, err1 := parseSASTime(t.keyStart)
	ske, err2 := parseSASTime(t.keyExpiry)
	if err1 != nil || err2 != nil {
		return authFailed("User delegation SAS key window skt=" + strconv.Quote(t.keyStart) +
			", ske=" + strconv.Quote(t.keyExpiry) + " is not readable as two times.")
	}
	value := a.delegationKeyValue(t.keyObjectID, t.keyTenantID, skt, ske, t.keyService, t.keyVersion, t.delegatedTenant)
	if ref := t.verifyWithKey(value, a.Name, container, blob); ref != nil {
		return ref
	}
	if now.After(ske) {
		return authFailed("The user delegation key this SAS was signed with expired at " +
			ske.Format(time.RFC3339) + " and it is now " + now.Format(time.RFC3339) + ".")
	}
	if now.Before(skt) {
		return authFailed("The user delegation key this SAS was signed with is not valid until " +
			skt.Format(time.RFC3339) + " and it is now " + now.Format(time.RFC3339) + ".")
	}
	return nil
}
