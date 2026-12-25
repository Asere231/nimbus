package aws

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A temporary credential with a deadline in it.
//
// # What it was
//
// `sts:AssumeRole` answered with an `Expiration`, instance metadata
// answered with one, and neither meant anything: the access key is
// `sessionKeyFor(roleARN)` and the session token was
// `stableID(roleARN+"/"+sessionName, 32)`, both pure functions of the
// role. There was no issuance to age and nothing in the credential that
// said when it stopped being one. Measured on 2026-12-15: a key minted
// with a fifteen-minute Expiration, sent with a WRONG secret and a
// GARBAGE session token, still resolved to its role and still listed S3.
//
// # Why the deadline lives in the session token
//
// The access key is deliberately unchanged, and three things depend on
// that. `callerForKey` maps a key back to its role by deriving each
// role's key and comparing, so nothing is persisted and nothing needs
// invalidating; `--profile rolename` works because a key that is a role's
// NAME resolves to that role; and both survive a restart for the reason
// the AKS kubeconfig does. A deadline in the key would have cost all
// three and needed a registry -- state discovered in one place and needed
// in another, which is the shape that lost CloudWatch log groups across a
// restart.
//
// It is also where real AWS puts it. A session token is an opaque blob
// carrying the session's own facts; an access key id is 20 characters of
// identifier. So the faithful place and the cheap place are the same
// place.
//
// # What is verified, and what that is worth
//
// The deadline is MAC'd with a secret derived from the process's signing
// key, so whoever holds a token cannot move its deadline. This is the one
// half of an AWS credential Nimbus can honestly check: it MINTED the
// token, so it holds the secret -- the same rule that lets an Azure SAS
// and a GCS signed URL be verified while a presigned URL's signature
// cannot be, because for that one Nimbus holds no key at all. The access
// key is still derivable by anybody, and that is unchanged: the credential
// IS the claim of identity here. What this adds is that a credential
// cannot outlive the deadline it was issued with.
//
// # Absent is not expired
//
// A session token with no deadline in it has none, and is accepted. The
// `nimbus/<32 hex>` form is what everything minted before 2026-12-15
// carries and what a Lambda still gets, and every example here sends no
// session token at all (`access_key = "rolename"`). Refusing those would
// break credentials that worked yesterday for no gain. The Azure side
// answers the identical question the identical way.

// sessionTokenPrefix is what every session token Nimbus mints starts with.
// Real AWS's are long opaque base64; this one says where it came from,
// because a person reading a log should be able to tell.
const sessionTokenPrefix = "nimbus/"

// sessionSecret is the key the deadline is MAC'd with.
//
// Derived from the process's signing key, which lives in --home, so a
// token keeps verifying across a restart even without --persist -- which
// matters because a credential pasted into a shell's environment is
// exactly the case this feature exists for, and it would otherwise die
// whenever Nimbus was restarted. With no signing key at all (a real
// configuration) it is per-process random, the same fallback and the same
// reasoning as a Key Vault backup's seal secret.
func (s *Server) sessionSecret() []byte {
	s.sessionSecretOnce.Do(func() {
		if s.signing != nil {
			if derived, err := s.signing.Derive("aws/session-token"); err == nil {
				s.sessionSecretValue = derived
				return
			}
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err == nil {
			s.sessionSecretValue = b
		}
	})
	return s.sessionSecretValue
}

// sessionTokenFor mints the session token for a temporary credential.
//
//	nimbus/<session id>.<deadline>.<mac>
//
// The session id is what the token used to be in its entirety, so a token
// still names its session; the deadline is in the clear, because a client
// legitimately reads nothing from it and a person debugging reads
// everything; and the mac covers both, so neither can be changed without
// the other being noticed.
func (s *Server) sessionTokenFor(roleARN, sessionName string, deadline time.Time) string {
	return s.sessionTokenWith(sessionFacts{Role: roleARN}, sessionName, deadline)
}

// sessionTokenWith is the same for a session that is more than its role,
// with one more part holding what is different about it. See session.go.
func (s *Server) sessionTokenWith(f sessionFacts, sessionName string, deadline time.Time) string {
	parts := []string{stableID(f.Role+"/"+sessionName, 32), encodeDeadline(deadline)}
	if !f.plain() {
		parts = append(parts, f.encode())
	}
	return sessionTokenPrefix + strings.Join(append(parts, s.sessionMAC(parts[0], strings.Join(parts[1:], "."))), ".")
}

// sessionMACMatches checks the last part of a token against the rest.
func (s *Server) sessionMACMatches(parts []string) bool {
	last := len(parts) - 1
	return subtle.ConstantTimeCompare(
		[]byte(s.sessionMAC(parts[0], strings.Join(parts[1:last], "."))), []byte(parts[last])) == 1
}

// lambdaSessionToken is the form with no deadline, for the one credential that
// has none: a Lambda's, whose container environment can never be rewritten.
func (s *Server) lambdaSessionToken(roleARN, functionARN string) string {
	return sessionTokenPrefix + s.callerMAC("lambda", roleARN, functionARN)
}

// callerMAC is the part of a credential that says which resource it was given
// to. The record names a caller because of it, so nobody who knows a role and a
// name may be able to make one. It has a domain of its own beside sessionMAC,
// and its parts are encoded as a list, so that no two sets of them are one text:
// a role has a path, and a "/" between the parts would not say where it ends.
func (s *Server) callerMAC(parts ...string) string {
	text, _ := json.Marshal(parts)
	mac := hmac.New(sha256.New, s.sessionSecret())
	mac.Write(append([]byte("nimbus/aws/caller\n"), text...))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

func (s *Server) sessionMAC(id, deadline string) string {
	mac := hmac.New(sha256.New, s.sessionSecret())
	mac.Write([]byte("nimbus/aws/session/" + id + "/" + deadline))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// encodeDeadline writes a deadline as unix seconds in base 36 -- shorter
// than decimal and still something a person can decode by hand, which a
// base64 blob is not.
func encodeDeadline(t time.Time) string {
	return strconv.FormatInt(t.Unix(), 36)
}

// deadlineOf reads the deadline out of a session token, and reports
// whether it carries one at all.
//
// Shape only: this does NOT check the mac, because two callers want two
// different things from it -- `checkSessionToken` wants to know whether a
// token is good, and a test wants to know whether a deadline is present.
// Keeping them apart is what lets the Lambda divergence be pinned by a
// test without that test holding a server's secret.
func deadlineOf(token string) (time.Time, bool) {
	if !strings.HasPrefix(token, sessionTokenPrefix) {
		return time.Time{}, false
	}
	parts := strings.Split(strings.TrimPrefix(token, sessionTokenPrefix), ".")
	if len(parts) != 3 && len(parts) != 4 {
		return time.Time{}, false
	}
	secs, err := strconv.ParseInt(parts[1], 36, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(secs, 0), true
}

// checkSessionToken reports why a request's temporary credential cannot
// authenticate, or nil if it can.
//
// Called from `route` beside `checkPresign`, before authorization and
// whatever --enforce-iam says, because an expired credential is not a
// caller whose permissions are in question -- it is a credential that has
// stopped being one. Real AWS has no mode in which an expired token is
// honoured.
func (s *Server) checkSessionToken(r *http.Request, now time.Time) *apiError {
	token := sessionTokenOf(r)
	if token == "" || !strings.HasPrefix(token, sessionTokenPrefix) {
		// Not one of ours. A client's own opaque token means nothing here
		// and must not be refused for being unreadable -- the rule the
		// unreadable-bearer case follows on the Azure side.
		return nil
	}
	rest := strings.TrimPrefix(token, sessionTokenPrefix)
	parts := strings.Split(rest, ".")
	if len(parts) == 1 {
		return nil // the deadline-less form: nothing to be past.
	}
	if len(parts) != 3 && len(parts) != 4 {
		return expiredTokenError("the session token is malformed")
	}

	// The mac BEFORE the clock, because a token whose deadline has been
	// moved is not a question about time at all.
	if !s.sessionMACMatches(parts) {
		return expiredTokenError("the session token's deadline does not match its signature")
	}
	deadline, ok := deadlineOf(token)
	if !ok {
		return expiredTokenError("the session token's deadline cannot be read")
	}
	if now.After(deadline) {
		return expiredTokenError("it expired at " + deadline.UTC().Format(time.RFC3339))
	}
	return nil
}

// expiredTokenError is AWS's own refusal.
//
// `ExpiredTokenException` with HTTP 403 and that exact sentence are
// sourced: the STS CommonErrors page gives all three, and botocore's sts
// model on this machine declares `ExpiredTokenException` and no other
// spelling. The bare `ExpiredToken` that S3 is widely reported to send
// could NOT be sourced -- it appears in exactly one unrelated service
// model in botocore's whole data directory -- so the sourced code is used
// on every service here and the divergence is stated rather than guessed
// at. The reason is appended because AWS's sentence does not say when,
// and a deadline nobody can see is a deadline nobody can debug.
func expiredTokenError(why string) *apiError {
	return errorf(http.StatusForbidden, "ExpiredTokenException",
		"The security token included in the request has expired. "+
			"Request a new security token and try again (%s).", why)
}

// sessionTokenOf is the temporary credential's token, from the header a
// signed request carries or the query parameter a presigned one does.
func sessionTokenOf(r *http.Request) string {
	if t := r.Header.Get("X-Amz-Security-Token"); t != "" {
		return t
	}
	return r.URL.Query().Get("X-Amz-Security-Token")
}
