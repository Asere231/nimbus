package sshd

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// User authentication: publickey only (RFC 4252 section 7). Each key type
// is parsed and checked with the standard library -- ed25519 (RFC 8709),
// RSA with SHA-2 (RFC 8332; SHA-1 "ssh-rsa" signatures are refused, as
// OpenSSH itself refuses them) and ECDSA on the three NIST curves
// (RFC 5656).

// PublicKey is a client key: its type and its wire blob, which is what an
// authorized_keys line carries base64-encoded.
type PublicKey struct {
	Type string
	Blob []byte
}

// Equal compares two keys by their wire encoding.
func (k PublicKey) Equal(o PublicKey) bool { return bytes.Equal(k.Blob, o.Blob) }

var keyTypes = map[string]bool{
	"ssh-ed25519": true, "ssh-rsa": true,
	"ecdsa-sha2-nistp256": true, "ecdsa-sha2-nistp384": true, "ecdsa-sha2-nistp521": true,
}

// ParseAuthorizedKey reads one authorized_keys line: an optional options
// field, the key type, the base64 blob and an optional comment. The type
// named on the line must agree with the one inside the blob.
func ParseAuthorizedKey(line string) (PublicKey, error) {
	fields := strings.Fields(line)
	for i, f := range fields {
		if !keyTypes[f] || i+1 >= len(fields) {
			continue
		}
		blob, err := base64.StdEncoding.DecodeString(fields[i+1])
		if err != nil {
			return PublicKey{}, fmt.Errorf("ssh: key is not base64: %w", err)
		}
		if inner := (&reader{b: blob}).str(); inner != f {
			return PublicKey{}, fmt.Errorf("ssh: the line says %s and the key inside is %q", f, inner)
		}
		if _, err := parseKey(blob); err != nil {
			return PublicKey{}, err
		}
		return PublicKey{Type: f, Blob: blob}, nil
	}
	return PublicKey{}, errors.New("ssh: no supported public key on the line")
}

// verifier checks a signature over data with a key.
type verifier func(algo string, sig, data []byte) bool

// parseKey turns a wire blob into a verifier.
func parseKey(blob []byte) (verifier, error) {
	r := &reader{b: blob}
	typ := r.str()
	switch typ {
	case "ssh-ed25519":
		pub := r.bytes()
		if !r.ok() || len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("ssh: bad ed25519 key")
		}
		return func(algo string, sig, data []byte) bool {
			return algo == typ && len(sig) == ed25519.SignatureSize &&
				ed25519.Verify(ed25519.PublicKey(pub), data, sig)
		}, nil

	case "ssh-rsa":
		e, n := r.mpint(), r.mpint()
		if !r.ok() || !e.IsInt64() || e.Int64() < 3 || n.BitLen() < 1024 {
			return nil, errors.New("ssh: bad RSA key")
		}
		pub := &rsa.PublicKey{N: n, E: int(e.Int64())}
		return func(algo string, sig, data []byte) bool {
			var h crypto.Hash
			switch algo {
			case "rsa-sha2-256":
				h = crypto.SHA256
			case "rsa-sha2-512":
				h = crypto.SHA512
			default:
				return false // ssh-rsa is SHA-1
			}
			// A signature may arrive shorter than the modulus with its
			// leading zeros dropped; Go wants it exactly as long.
			k := pub.Size()
			if len(sig) > k {
				return false
			}
			sig = append(make([]byte, k-len(sig)), sig...)
			d := h.New()
			d.Write(data)
			return rsa.VerifyPKCS1v15(pub, h, d.Sum(nil), sig) == nil
		}, nil

	case "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521":
		name, point := r.str(), r.bytes()
		curve, hash := curveFor(typ)
		if !r.ok() || name != strings.TrimPrefix(typ, "ecdsa-sha2-") {
			return nil, errors.New("ssh: bad ECDSA key")
		}
		x, y := elliptic.Unmarshal(curve, point) //nolint:staticcheck // the only stdlib route to an ecdsa.PublicKey from a point
		if x == nil {
			return nil, errors.New("ssh: bad ECDSA point")
		}
		pub := &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		return func(algo string, sig, data []byte) bool {
			if algo != typ {
				return false
			}
			sr := &reader{b: sig}
			rr, ss := sr.mpint(), sr.mpint()
			if !sr.ok() {
				return false
			}
			d := hash()
			d.Write(data)
			return ecdsa.Verify(pub, d.Sum(nil), rr, ss)
		}, nil
	}
	return nil, fmt.Errorf("ssh: unsupported key type %q", typ)
}

func curveFor(typ string) (elliptic.Curve, func() hashWriter) {
	switch typ {
	case "ecdsa-sha2-nistp384":
		return elliptic.P384(), func() hashWriter { return sha512.New384() }
	case "ecdsa-sha2-nistp521":
		return elliptic.P521(), func() hashWriter { return sha512.New() }
	}
	return elliptic.P256(), func() hashWriter { return sha256.New() }
}

type hashWriter interface {
	Write([]byte) (int, error)
	Sum([]byte) []byte
}

// algoMatchesKey says whether a signature algorithm can be used with a key
// type: RSA keys sign with rsa-sha2-*, every other type with its own name.
func algoMatchesKey(algo, keyType string) bool {
	if keyType == "ssh-rsa" {
		return algo == "rsa-sha2-256" || algo == "rsa-sha2-512"
	}
	return algo == keyType
}

// maxAuthAttempts bounds failed requests on one connection. OpenSSH's own
// server allows six; a client offering every key in an agent can try more
// than that, so this is generous rather than tight.
const maxAuthAttempts = 20

// userAuth handles one USERAUTH_REQUEST. It reports the user once
// authentication succeeds.
func (c *conn) userAuth(p []byte) (string, error) {
	r := &reader{b: p[1:]}
	user, service, method := r.str(), r.str(), r.str()
	if !r.ok() {
		return "", errShort
	}
	fail := func() (string, error) {
		c.authFailures++
		if c.authFailures > maxAuthAttempts {
			return "", errTooManyAuth
		}
		return "", c.t.writePacket(msg(msgUserAuthFailure).names([]string{"publickey"}).bool(false).b)
	}
	if service != "ssh-connection" || method != "publickey" {
		// "none", "password", "keyboard-interactive" and anything else:
		// the answer names the one method there is.
		return fail()
	}
	signed := r.bool()
	algo, blob := r.str(), r.bytes()
	if !r.ok() {
		return "", errShort
	}
	keyType := (&reader{b: blob}).str()
	verify, err := parseKey(blob)
	if err != nil || !algoMatchesKey(algo, keyType) {
		return fail()
	}
	key := PublicKey{Type: keyType, Blob: blob}
	if !c.srv.cfg.Authorize(user, key) {
		return fail()
	}
	if !signed {
		// The client asking whether this key would do, before it signs.
		return "", c.t.writePacket(msg(msgUserAuthPKOK).str(algo).bytes(blob).b)
	}
	sigBlob := r.bytes()
	if !r.ok() {
		return "", errShort
	}
	sr := &reader{b: sigBlob}
	sigAlgo, sig := sr.str(), sr.bytes()
	if !sr.ok() || sigAlgo != algo {
		return fail()
	}
	data := (&builder{}).bytes(c.sessionID).b
	data = append(data, msgUserAuthRequest)
	data = (&builder{b: data}).str(user).str(service).str("publickey").bool(true).str(algo).bytes(blob).b
	if !verify(sigAlgo, sig, data) {
		return fail()
	}
	return user, c.t.writePacket([]byte{msgUserAuthSuccess})
}

var errTooManyAuth = errors.New("ssh: too many authentication failures")

// AuthorizedBy reports whether key is one of the authorized_keys lines.
// A line that does not parse authorizes nothing, rather than failing the
// others: one malformed key in a configuration must not lock out the rest.
func AuthorizedBy(lines []string, key PublicKey) bool {
	for _, line := range lines {
		if k, err := ParseAuthorizedKey(line); err == nil && k.Equal(key) {
			return true
		}
	}
	return false
}
