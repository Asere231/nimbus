package gcp

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GOOG4 signed URLs, verified for real.
//
// # Why this one CAN be verified, where S3's cannot
//
// The three clouds' pre-authorised URLs are not alike, and the difference
// is which secret the emulator holds:
//
//   - An **S3 presigned URL** is HMAC'd with a secret access key. Nimbus
//     holds no secret for a base credential -- "the signature is the
//     routing table" -- so only the EXPIRY is enforceable there.
//   - An **Azure SAS** is HMAC'd with an account key Nimbus itself
//     issued, so it is verified in full (Milestone 22).
//   - A **GCS signed URL** is RSA-signed with a SERVICE ACCOUNT's private
//     key -- and since Milestone 26 Nimbus issues those keys and keeps
//     the public half. So this one is verifiable too, and for the same
//     reason: an emulator can honestly check what it issued.
//
// # The string to sign was measured, not read
//
// Reproduced byte for byte against a URL `gcloud storage sign-url`
// produced with a Nimbus-issued key, before any of this was written --
// the same oracle method the SAS work used, because the documentation
// runs out before the clients do. Four things it settled:
//
//   - gcloud LOWER-CASES the query parameter names (`x-goog-signature`,
//     not `X-Goog-Signature`), where the documentation capitalises them.
//     So names are matched case-insensitively and canonicalised in the
//     spelling that was SENT.
//   - The signature is HEX, where a SAS's is base64.
//   - The canonical request ends in the literal `UNSIGNED-PAYLOAD`.
//   - The signed host is the VIRTUAL-HOSTED Google name,
//     `{bucket}.storage.googleapis.com`, and the signed path is
//     `/{object}` -- not the path-style URL Nimbus serves. See
//     canonicalFor.

const (
	goog4Algorithm = "GOOG4-RSA-SHA256"
	// goog4MaxExpiry is Google's own ceiling: seven days.
	goog4MaxExpiry = 7 * 24 * time.Hour
)

// signedURLParams is the V4 query, read case-insensitively.
type signedURLParams struct {
	algorithm     string
	credential    string
	date          string
	expires       string
	signedHeaders string
	signature     string
	// raw is every parameter EXCEPT the signature, in the spelling it
	// arrived in, which is what the canonical query string is built from.
	raw url.Values
}

// readSignedURL pulls the V4 parameters out of a query.
//
// Reports whether the request is signed at all. Keyed on the SIGNATURE
// being present, as the S3 side is: a client may legitimately put a
// credential in the query of a header-signed request, and judging that as
// a signed URL would apply a deadline nobody set.
func readSignedURL(q url.Values) (*signedURLParams, bool) {
	p := &signedURLParams{raw: url.Values{}}
	for name, values := range q {
		if len(values) == 0 {
			continue
		}
		switch strings.ToLower(name) {
		case "x-goog-signature":
			p.signature = values[0]
			// Deliberately NOT copied into raw: the canonical query
			// string is everything but the signature.
			continue
		case "x-goog-algorithm":
			p.algorithm = values[0]
		case "x-goog-credential":
			p.credential = values[0]
		case "x-goog-date":
			p.date = values[0]
		case "x-goog-expires":
			p.expires = values[0]
		case "x-goog-signedheaders":
			p.signedHeaders = values[0]
		}
		p.raw[name] = values
	}
	return p, p.signature != ""
}

// verifySigned decides whether a signed URL is what it says it is, and is nil
// for one that is. Whether its signer may do what it asks is another question.
func (s *Server) verifySigned(r *http.Request, bucket string) *apiError {
	if r.URL.Query().Get("GoogleAccessId") != "" {
		return s.verifySignedV2(r)
	}
	p, signed := readSignedURL(r.URL.Query())
	if !signed {
		return nil
	}

	if !strings.EqualFold(p.algorithm, goog4Algorithm) {
		return forbidden("the signed URL uses algorithm %q; Nimbus implements %s",
			p.algorithm, goog4Algorithm)
	}

	// The EXPIRY first, because an expired URL is not a question about
	// permissions and saying so saves somebody reading a policy. The pair
	// is a start time and a DURATION, where an S3 SigV2 URL carries one
	// absolute unix time -- two clouds, two shapes.
	issued, err := time.Parse("20060102T150405Z", p.date)
	if err != nil {
		return forbidden("the signed URL's x-goog-date %q is not a timestamp", p.date)
	}
	seconds, err := strconv.Atoi(p.expires)
	if err != nil || seconds <= 0 {
		// An unreadable expiry is REFUSED rather than treated as absent:
		// treating it as "no expiry" turns a typo into a URL that never
		// dies, which is the FilterExpression trap with a clock on it.
		return forbidden("the signed URL's x-goog-expires %q is not a number of seconds", p.expires)
	}
	if d := time.Duration(seconds) * time.Second; d > goog4MaxExpiry {
		return forbidden("the signed URL asks for %s; Google's ceiling is 7 days", d)
	}
	if deadline := issued.Add(time.Duration(seconds) * time.Second); time.Now().After(deadline) {
		return forbidden("the signed URL expired at %s", deadline.UTC().Format(time.RFC3339))
	}

	// The signer, and its public half. The credential is
	// `{email}/{date}/{region}/storage/goog4_request`.
	email, scope, found := strings.Cut(p.credential, "/")
	if !found || email == "" {
		return forbidden("the signed URL's credential %q names no service account", p.credential)
	}
	pubs, aerr := s.signingKeysFor(email)
	if aerr != nil {
		return aerr
	}

	sig, err := hex.DecodeString(p.signature)
	if err != nil {
		return forbidden("the signed URL's signature is not hex")
	}
	// The URL was signed for one of Google's two addresses of an object, or
	// for this server's own by a client library pointed at it, and nothing in
	// it says which.
	path := r.URL.EscapedPath()
	_, inBucket, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	sts := ""
	for _, at := range [][2]string{
		{r.Host, path}, {"storage.googleapis.com", path}, {bucket + ".storage.googleapis.com", "/" + inBucket},
	} {
		canonical, aerr := canonicalFor(r, at[0], at[1], p)
		if aerr != nil {
			return aerr
		}
		sts = strings.Join([]string{
			goog4Algorithm,
			p.date,
			scope,
			fmt.Sprintf("%x", sha256.Sum256([]byte(canonical))),
		}, "\n")
		if signedByOne(pubs, sts, sig) {
			return nil
		}
	}
	// The string-to-sign goes in the message, as a Shared Key failure
	// already does on the Azure side: it holds the method, the resource
	// and the expiry, and never the key.
	return forbidden("the signed URL's signature does not verify for %s. String to sign:\n%s",
		email, sts)
}

// signedByOne tries EVERY key the account holds, not the first one that
// parses. A signer names the key it used only INSIDE the signature -- there is
// no `kid` in a signed URL, unlike the JWT-bearer assertion -- so the only way
// to tell which one signed is to try them. Stopping at the first refuses a URL
// signed with an account's second key, which is the ordinary state of an
// account whose key has been rotated.
func signedByOne(pubs []*rsa.PublicKey, sts string, sig []byte) bool {
	sum := sha256.Sum256([]byte(sts))
	for _, pub := range pubs {
		if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil {
			return true
		}
	}
	return false
}

// verifySignedV2 is the older signature, which client libraries still make
// unless they are told otherwise
// (docs.cloud.google.com/storage/docs/access-control/signed-urls-v2, read
// 2026-12-24). Its deadline is a time and not a duration.
func (s *Server) verifySignedV2(r *http.Request) *apiError {
	q := r.URL.Query()
	email := q.Get("GoogleAccessId")
	seconds, err := strconv.ParseInt(q.Get("Expires"), 10, 64)
	if err != nil {
		return forbidden("the signed URL's Expires %q is not a time", q.Get("Expires"))
	}
	if deadline := time.Unix(seconds, 0); time.Now().After(deadline) {
		return forbidden("the signed URL expired at %s", deadline.UTC().Format(time.RFC3339))
	}
	pubs, aerr := s.signingKeysFor(email)
	if aerr != nil {
		return aerr
	}
	sig, err := base64.StdEncoding.DecodeString(q.Get("Signature"))
	if err != nil {
		return forbidden("the signed URL's signature is not base64")
	}
	var extension []string
	for name, values := range r.Header {
		if name = strings.ToLower(name); strings.HasPrefix(name, "x-goog-") && !strings.HasPrefix(name, "x-goog-encryption-key") {
			extension = append(extension, name+":"+canonicalHeaderValue(values)+"\n")
		}
	}
	sort.Strings(extension)
	sts := strings.Join([]string{r.Method, r.Header.Get("Content-Md5"), r.Header.Get("Content-Type"), q.Get("Expires"),
		strings.Join(extension, "") + r.URL.EscapedPath()}, "\n")
	if signedByOne(pubs, sts, sig) {
		return nil
	}
	return forbidden("the signed URL's signature does not verify for %s. String to sign:\n%s", email, sts)
}

// signerOf is the service account a signed URL names.
func signerOf(r *http.Request) string {
	if email := r.URL.Query().Get("GoogleAccessId"); email != "" {
		return email
	}
	p, _ := readSignedURL(r.URL.Query())
	email, _, _ := strings.Cut(p.credential, "/")
	return email
}

// signingParam reports a query parameter that belongs to a signature.
func signingParam(name string) bool {
	switch name {
	case "GoogleAccessId", "Expires", "Signature":
		return true
	}
	return strings.HasPrefix(strings.ToLower(name), "x-goog-")
}

// looksSigned reports whether a request carries a signature, which is what
// makes a bare `/{bucket}/{object}` path one for the XML API. Using a real
// signed URL takes replacing the HOST and nothing else, but that Google's
// virtual-hosted form names the bucket there, and here it is in the path.
func looksSigned(r *http.Request) bool {
	if r.URL.Path == "/" || !strings.Contains(strings.TrimPrefix(r.URL.Path, "/"), "/") {
		return false
	}
	q := r.URL.Query()
	_, signed := readSignedURL(q)
	return signed || q.Get("GoogleAccessId") != "" && q.Get("Signature") != ""
}

// canonicalFor rebuilds the canonical request the signer signed.
//
// The host and path are its caller's choice rather than the request's,
// and that is the one assumption in this file worth stating. A signer
// signs for Google's own virtual-hosted address --
// `https://{bucket}.storage.googleapis.com/{object}` -- which is what
// `gcloud storage sign-url` emits even with a storage endpoint override
// pointing at Nimbus. Nimbus serves Cloud Storage PATH-STYLE, so a caller
// has to replace the host to use the URL at all, and the `Host` header
// Nimbus then sees is its own.
//
// So verifying against the arriving host alone could never work for a URL
// signed for Google. Reconstructing Google's canonical name for the
// bucket is what makes the signature checkable, and it costs nothing in
// strictness: the bucket and object still come from the path the request
// addresses, so a URL signed for one object cannot be used on another.
func canonicalFor(r *http.Request, host, path string, p *signedURLParams) (string, *apiError) {
	names := make([]string, 0, len(p.raw))
	for name := range p.raw {
		names = append(names, name)
	}
	sort.Strings(names)
	pairs := make([]string, 0, len(names))
	for _, name := range names {
		for _, v := range p.raw[name] {
			pairs = append(pairs, goog4Escape(name)+"="+goog4Escape(v))
		}
	}

	headers := p.signedHeaders
	if headers == "" {
		headers = "host"
	}
	block, aerr := canonicalHeaderBlock(r, host, headers)
	if aerr != nil {
		return "", aerr
	}
	// Every x-goog- header a request uses has to be signed, or whoever holds
	// the URL could add one: an ACL, or a retention.
	signed := strings.Split(strings.ToLower(headers), ";")
	for name := range r.Header {
		if name = strings.ToLower(name); strings.HasPrefix(name, "x-goog-") && name != "x-goog-content-sha256" && !contains(signed, name) {
			return "", forbidden("the request carries the header %q, which the signed URL does not cover", name)
		}
	}
	payload := "UNSIGNED-PAYLOAD"
	if sum := r.Header.Get("X-Goog-Content-Sha256"); sum != "" {
		payload = sum
	}
	return strings.Join([]string{
		r.Method,
		path,
		strings.Join(pairs, "&"),
		block,
		"",
		headers,
		payload,
	}, "\n"), nil
}

// canonicalHeaderBlock is the canonical header lines for the signed-header
// LIST, one "name:value" per line in the list's own order.
//
// `x-goog-signedheaders` was parsed and echoed into the list while this
// block was always the single `host:` line, so a URL signed over anything
// more had a list of several names above a block of one and could never
// verify -- a confusing REFUSAL rather than a permissive hole, which is
// why it is worth fixing with the same care: the caller is told the
// signature did not match, which points at their key or their bytes
// rather than at the header Nimbus left out of the string it hashed.
//
// `host` is RECONSTRUCTED as Google's virtual-hosted name, for the reason
// canonicalFor gives above; every other header is read off the request,
// which is what makes the signature actually cover it.
func canonicalHeaderBlock(r *http.Request, host, signedHeaders string) (string, *apiError) {
	lines := make([]string, 0, 4)
	for _, name := range strings.Split(signedHeaders, ";") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if name == "host" {
			lines = append(lines, "host:"+host)
			continue
		}
		// Content-Length never reaches r.Header: net/http moves it to
		// r.ContentLength. Reading the map would report it absent for a
		// request that plainly carries one.
		if name == "content-length" {
			if r.ContentLength < 0 {
				return "", forbidden("the signed URL covers content-length, " +
					"which this request does not carry")
			}
			lines = append(lines, "content-length:"+strconv.FormatInt(r.ContentLength, 10))
			continue
		}
		values := r.Header.Values(name)
		if len(values) == 0 {
			// The signature would fail anyway -- an absent header
			// contributes an empty value -- but "the request does not
			// carry x" is the diagnosis, where a signature mismatch
			// sends somebody to check their key.
			return "", forbidden("the signed URL covers the header %q, "+
				"which this request does not carry", name)
		}
		lines = append(lines, name+":"+canonicalHeaderValue(values))
	}
	return strings.Join(lines, "\n"), nil
}

// canonicalHeaderValue is GOOG4's rule for a header's value: each value
// trimmed and its internal whitespace collapsed to single spaces, several
// values for one name joined with a comma.
//
// The collapsing is not cosmetic. A signer canonicalises before it hashes,
// so a request whose header is padded or doubly-spaced must be reduced the
// same way or the two strings differ by whitespace nobody can see in a
// signature mismatch.
func canonicalHeaderValue(values []string) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, strings.Join(strings.Fields(v), " "))
	}
	return strings.Join(out, ",")
}

// goog4Escape percent-encodes the way the signer does: everything but the
// unreserved set, which means a slash in an object name IS encoded.
func goog4Escape(s string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(unreserved, s[i]) >= 0 {
			b.WriteByte(s[i])
			continue
		}
		fmt.Fprintf(&b, "%%%02X", s[i])
	}
	return b.String()
}

// signingKeysFor returns every public key a service account holds.
//
// All of them, because a signed URL carries no `kid`: the key that signed
// it is named only inside the signature. A service account with no key
// cannot have signed anything, and says so rather than reporting a
// signature mismatch -- which would send somebody to check the wrong
// thing entirely.
func (s *Server) signingKeysFor(email string) ([]*rsa.PublicKey, *apiError) {
	keys, aerr := s.serviceAccountKeys(email)
	if aerr != nil {
		return nil, forbidden("the signed URL names %s, which is not a service account here", email)
	}
	if s.accountDisabled("serviceAccount:" + email) {
		return nil, forbidden("the signed URL names %s, which is disabled", email)
	}
	if len(keys) == 0 {
		return nil, forbidden("%s has no key, so it cannot have signed a URL. "+
			"Create one with serviceAccounts.keys.create", email)
	}
	var pubs []*rsa.PublicKey
	for _, k := range keys {
		if pub, err := rsaPublicFromPEM(k.PublicKey); err == nil {
			pubs = append(pubs, pub)
		}
	}
	if len(pubs) == 0 {
		return nil, forbidden("none of %s's keys could be read", email)
	}
	return pubs, nil
}
