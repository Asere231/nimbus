package pkcs12

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"unicode/utf16"
)

// The TWO key derivations a PFX needs, which is the thing about this
// format most likely to be got wrong.
//
// Both take a password, a salt and an iteration count and produce bytes
// that look alike, and they are not interchangeable:
//
//   - **PBKDF2** (RFC 8018) derives the AES key that encrypts the
//     private key bag. HMAC-SHA256 here, matching openssl 4's default.
//   - **The PKCS#12 KDF** (RFC 7292 Appendix B.2) derives the HMAC key
//     for the PFX's own MAC. It is a different construction entirely,
//     and it reads the password as **UTF-16 big-endian with a trailing
//     NUL** -- so an ASCII password is twice as long as it looks, and an
//     empty password is two NUL bytes rather than nothing.
//
// Using PBKDF2 for the MAC produces a file openssl refuses with "mac
// verify failure", which names the MAC and not the derivation, so the
// mistake reads as a corrupt file.
//
// # Why these are written here
//
// `crypto/pbkdf2` arrived in Go 1.24 and this project's go.mod floor is
// 1.22, with a CI job pinned to it -- so importing it would have broken
// the oldest-Go leg. PBKDF2 is a short loop over `crypto/hmac`, which
// removes the constraint rather than raising the floor for one function.
// There has never been a PKCS#12 KDF in the standard library.

// pbkdf2SHA256 is PBKDF2 with HMAC-SHA256 (RFC 8018 section 5.2).
func pbkdf2SHA256(password, salt []byte, iter, length int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	blocks := (length + hashLen - 1) / hashLen

	out := make([]byte, 0, blocks*hashLen)
	buf := make([]byte, 4)
	for block := 1; block <= blocks; block++ {
		prf.Reset()
		prf.Write(salt)
		// The block index is appended BIG-ENDIAN, which is the one part
		// of PBKDF2 an implementation can get silently wrong: every
		// block after the first would differ, and only a key longer than
		// one hash would show it. AES-256 needs exactly one SHA-256
		// block, so this file would work either way -- which is why it
		// is worth a comment rather than a shrug.
		binary.BigEndian.PutUint32(buf, uint32(block))
		prf.Write(buf)
		u := prf.Sum(nil)

		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:length]
}

// pkcs12KDF is the derivation of RFC 7292 Appendix B.2.
//
// `id` selects what is being derived: 1 for an encryption key, 2 for an
// IV, 3 for a MAC key. Only 3 is used here, because the key bag is
// encrypted with PBES2 rather than with one of the legacy
// pbeWithSHAAnd... schemes that need the other two.
func pkcs12KDF(password string, salt []byte, iter, length, id int) []byte {
	const (
		// v is the hash's block size in bytes, which for SHA-256 is 64.
		// It is NOT the digest size, and using 32 here produces a key
		// that is wrong in a way nothing reports: openssl answers "mac
		// verify failure", which blames the MAC.
		v = sha256.BlockSize
		u = sha256.Size
	)

	pass := bmpString(password)

	// D: v bytes of the id, repeated.
	d := make([]byte, v)
	for i := range d {
		d[i] = byte(id)
	}
	// S and P: the salt and the password each repeated to a whole
	// multiple of v, then concatenated as I.
	s := fill(salt, v)
	p := fill(pass, v)
	iBuf := append(append([]byte{}, s...), p...)

	var out []byte
	for len(out) < length {
		// A_i = H^iter(D || I)
		a := sha256.Sum256(append(append([]byte{}, d...), iBuf...))
		for j := 1; j < iter; j++ {
			a = sha256.Sum256(a[:])
		}
		out = append(out, a[:]...)
		if len(out) >= length {
			break
		}

		// B = A_i repeated to v bytes, and then every v-byte block of I
		// is replaced by (block + B + 1) as a big-endian integer. This
		// is what makes the derivation produce different bytes for a
		// longer key, and it is the part most easily left out: with one
		// SHA-256 block of output it never runs, so a key of 32 bytes
		// or fewer is correct without it. SHA-256's 32-byte MAC key is
		// exactly that case -- so this loop is here for correctness
		// rather than because this caller reaches it, and it is stated
		// rather than quietly dead.
		b := fill(a[:], v)
		for k := 0; k+v <= len(iBuf); k += v {
			addInPlace(iBuf[k:k+v], b)
		}
	}
	_ = u
	return out[:length]
}

// bmpString is the password as the PKCS#12 KDF reads it: UTF-16
// big-endian with a trailing NUL code unit.
//
// So an ASCII password is twice as long as it looks, and an EMPTY
// password is two NUL bytes rather than no bytes at all -- which is the
// case Nimbus actually uses, since Key Vault hands out a PFX with no
// password. Treating an empty password as zero bytes produces a MAC that
// fails to verify, with openssl blaming the MAC.
func bmpString(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2+2)
	for _, u := range units {
		out = append(out, byte(u>>8), byte(u))
	}
	return append(out, 0, 0)
}

// fill repeats src to a whole multiple of size, which is what the KDF
// means by "concatenate copies of". An empty src yields nothing rather
// than a block of zeros: RFC 7292 says the salt and password strings are
// each repeated to fill, and there is nothing to repeat.
func fill(src []byte, size int) []byte {
	if len(src) == 0 {
		return nil
	}
	n := ((len(src) + size - 1) / size) * size
	out := make([]byte, n)
	for i := range out {
		out[i] = src[i%len(src)]
	}
	return out
}

// addInPlace sets dst = dst + add + 1, as big-endian integers of the
// same width, discarding any carry out of the top -- which is what
// B.2 specifies.
func addInPlace(dst, add []byte) {
	carry := 1
	for i := len(dst) - 1; i >= 0; i-- {
		sum := int(dst[i]) + int(add[i]) + carry
		dst[i] = byte(sum)
		carry = sum >> 8
	}
}

// MACKey is the key a reader derives to verify a PFX's MAC: the PKCS#12 KDF
// over the password, with id 3. Exported so a test elsewhere can check a
// real PFX the way a reader does, rather than trusting this package's own
// encoder to agree with itself.
func MACKey(password string, salt []byte, iterations int) []byte {
	return pkcs12KDF(password, salt, iterations, sha256.Size, macKeyID)
}

// The KDF's id says what the derived bytes are FOR -- 1 a key, 2 an IV,
// 3 a MAC key -- and the same password and salt give different bytes for
// each, which is the point of it.
const macKeyID = 3
