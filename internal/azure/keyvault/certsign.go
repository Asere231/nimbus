package keyvault

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/pkcs12"
)

// Issuing a certificate: the crypto/x509 half, kept apart from the HTTP half
// so neither file runs past this project's 500-line limit.
//
// Everything here is the standard library. There is no vendor image to lean
// on and none is needed, which makes certificates the opposite problem from
// Azure Functions -- all the difficulty is protocol fidelity rather than
// getting somebody else's runtime to start.

// selfSign issues the certificate, signed with its own key.
// selfSign signs a certificate as of `now`.
//
// The instant is a PARAMETER rather than time.Now() because a RENEWAL is
// dated from the moment the sweep decided to make it. A renewal that read the
// clock itself while the sweep reasoned about a different instant would issue
// a certificate expiring when the old one did -- so the trigger would still
// be met, and the sweep would renew again on every pass, for ever. Found by a
// test that renewed at a chosen instant and asserted the new expiry had
// moved; in production the two instants agree, which is why nothing had shown
// it.
func selfSign(ver *KeyVersion, pol certPolicy, now time.Time) ([]byte, error) {
	subject := pol.X509Props.Subject
	if subject == "" {
		subject = "CN=nimbus"
	}
	months := pol.X509Props.ValidityMonths
	if months == 0 {
		months = 12
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now = now.UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      parseDN(subject),
		NotBefore:    now.Add(-5 * time.Minute),
		// Computed as a plain duration in UTC rather than with AddDate,
		// which works in the local zone and shifts by an hour across a
		// daylight-saving boundary -- the trap the server certificates
		// already record.
		NotAfter:              now.Add(time.Duration(months) * 30 * 24 * time.Hour),
		KeyUsage:              keyUsageFrom(pol.X509Props.KeyUsage),
		BasicConstraintsValid: true,
		DNSNames:              pol.X509Props.Sans.DNSNames,
		EmailAddresses:        pol.X509Props.Sans.Emails,
	}
	for _, e := range pol.X509Props.Ekus {
		switch e {
		case "1.3.6.1.5.5.7.3.1":
			tmpl.ExtKeyUsage = append(tmpl.ExtKeyUsage, x509.ExtKeyUsageServerAuth)
		case "1.3.6.1.5.5.7.3.2":
			tmpl.ExtKeyUsage = append(tmpl.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
		}
	}
	pub := ver.Public()
	priv := any(ver.RSA)
	if ver.EC != nil {
		priv = ver.EC
	}
	return x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
}

// parseDN reads the handful of RDN types a certificate policy realistically
// carries. A full RFC 4514 parser is not warranted: azurerm sends a subject
// its own schema validated, and anything unrecognised lands in the CN so the
// certificate still has a usable name rather than being rejected.
func parseDN(dn string) pkix.Name {
	var out pkix.Name
	for _, part := range strings.Split(dn, ",") {
		k, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "CN":
			out.CommonName = val
		case "O":
			out.Organization = append(out.Organization, val)
		case "OU":
			out.OrganizationalUnit = append(out.OrganizationalUnit, val)
		case "C":
			out.Country = append(out.Country, val)
		case "L":
			out.Locality = append(out.Locality, val)
		case "ST":
			out.Province = append(out.Province, val)
		default:
			if out.CommonName == "" {
				out.CommonName = val
			}
		}
	}
	if out.CommonName == "" {
		out.CommonName = dn
	}
	return out
}

func keyUsageFrom(names []string) x509.KeyUsage {
	var ku x509.KeyUsage
	for _, n := range names {
		switch n {
		case "digitalSignature":
			ku |= x509.KeyUsageDigitalSignature
		case "keyEncipherment":
			ku |= x509.KeyUsageKeyEncipherment
		case "dataEncipherment":
			ku |= x509.KeyUsageDataEncipherment
		case "keyAgreement":
			ku |= x509.KeyUsageKeyAgreement
		case "keyCertSign":
			ku |= x509.KeyUsageCertSign
		case "cRLSign":
			ku |= x509.KeyUsageCRLSign
		case "nonRepudiation", "contentCommitment":
			ku |= x509.KeyUsageContentCommitment
		}
	}
	if ku == 0 {
		ku = x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
	}
	return ku
}

// certSecret is the value the SECRET under a certificate carries, and the
// content type that describes it.
//
// Real Key Vault returns a PKCS#12 (PFX) with an EMPTY password,
// base64-encoded, which is what `application/x-pkcs12` means -- and what
// azurerm asks for in its policy's secret_props. Nimbus answered a PEM
// bundle for four milestones under a comment saying the standard library
// had no PKCS#12 encoder; it has no encoder PACKAGE, which is not the same
// claim, and `internal/pkcs12` is the encoder written from the primitives
// that are there.
//
// The POLICY decides, because the policy is the client's own document: a
// client that asked for PEM gets PEM. Anything else is PKCS#12, which is
// Key Vault's default and what every real client sends.
func certSecret(ver *KeyVersion, der []byte, contentType string) (value, ct string, err error) {
	if contentType == pemContentType {
		s, err := pemBundle(ver, der)
		return s, pemContentType, err
	}
	pfx, err := pkcs12.Encode(der, certPrivateKey(ver), "")
	if err != nil {
		return "", "", err
	}
	// Base64, because a secret's value is a STRING and a PFX is binary.
	// Real Key Vault does the same, which is why every documented way of
	// loading one of these begins by base64-decoding it.
	return base64.StdEncoding.EncodeToString(pfx), pkcs12ContentType, nil
}

const (
	pkcs12ContentType = "application/x-pkcs12"
	pemContentType    = "application/x-pem-file"
)

// certPrivateKey is the private half, whichever kind it is.
func certPrivateKey(ver *KeyVersion) any {
	switch {
	case ver.RSA != nil:
		return ver.RSA
	case ver.EC != nil:
		return ver.EC
	}
	return nil
}

// pemBundle is the certificate and its private key as PEM, which is what a
// policy explicitly asking for application/x-pem-file gets.
func pemBundle(ver *KeyVersion, der []byte) (string, error) {
	keyDER, err := x509.MarshalPKCS8PrivateKey(certPrivateKey(ver))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := pem.Encode(&b, &pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}); err != nil {
		return "", err
	}
	if err := pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		return "", err
	}
	return b.String(), nil
}
