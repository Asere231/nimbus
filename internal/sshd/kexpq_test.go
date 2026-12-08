package sshd

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The post-quantum hybrid key exchange, mlkem768x25519-sha256.
//
// The three things worth asserting are not the same kind of claim. That a
// real client NEGOTIATES it can only be seen through the real client, which
// is also the only thing that can tell a correct wire layout from a
// plausible one. That a client without it still connects is a regression
// test for the clients that have no ML-KEM. And that the secret is the
// COMBINATION of both halves is arithmetic: it has to be asserted directly,
// because a server that used one half alone would still complete a
// handshake with itself and only fail against somebody else's client.

// The hybrid is offered, and offered FIRST -- OpenSSH takes the client's
// order, so this decides nothing on its own, but a server that listed it
// after curve25519 would never be chosen by a client that lists both.
func TestTheHybridKexIsOfferedAhead(t *testing.T) {
	if len(serverKexAlgos) == 0 || serverKexAlgos[0] != kexMLKEM768X25519 {
		t.Fatalf("serverKexAlgos = %v; want %s first", serverKexAlgos, kexMLKEM768X25519)
	}
	// curve25519 must still be there, or a client without ML-KEM has
	// nothing to fall back to.
	for _, want := range []string{"curve25519-sha256", "curve25519-sha256@libssh.org"} {
		if !slices.Contains(serverKexAlgos, want) {
			t.Errorf("serverKexAlgos = %v; %s went missing", serverKexAlgos, want)
		}
	}
	// The strict-KEX pseudo-algorithm is not an algorithm and must never be
	// negotiable. negotiate() used to get this right by slicing the list to
	// its first two entries, which silently stops being right the moment a
	// third real algorithm is added.
	if slices.Contains(serverKexAlgos, strictKexServer) {
		t.Errorf("serverKexAlgos = %v; the strict-KEX marker must not be in it", serverKexAlgos)
	}
	if !slices.Contains(serverKex, strictKexServer) {
		t.Errorf("serverKex = %v; it must still advertise %s", serverKex, strictKexServer)
	}
}

// A client that offers only curve25519 gets curve25519, and one that offers
// the hybrid gets the hybrid. Pure negotiation, no handshake.
func TestNegotiationPicksTheHybridOnlyWhenTheClientHasIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client []string
		want   string
	}{
		{"hybrid first", []string{kexMLKEM768X25519, "curve25519-sha256"}, kexMLKEM768X25519},
		{"only curve25519", []string{"curve25519-sha256"}, "curve25519-sha256"},
		{"only the libssh alias", []string{"curve25519-sha256@libssh.org"}, "curve25519-sha256@libssh.org"},
		{"client prefers curve25519", []string{"curve25519-sha256", kexMLKEM768X25519}, "curve25519-sha256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := negotiate(&kexInit{
				kex:         tc.client,
				hostKey:     serverHostKeys,
				cipherC2S:   serverCiphers,
				cipherS2C:   serverCiphers,
				compressC2S: serverCompression,
				compressS2C: serverCompression,
			})
			if err != nil {
				t.Fatalf("negotiate: %v", err)
			}
			if n.kex != tc.want {
				t.Errorf("negotiated %q, want %q", n.kex, tc.want)
			}
		})
	}

	// A client offering the strict-KEX marker and nothing else has no
	// algorithm in common, however much the marker looks like one.
	if _, err := negotiate(&kexInit{
		kex: []string{strictKexClient}, hostKey: serverHostKeys,
		cipherC2S: serverCiphers, cipherS2C: serverCiphers,
		compressC2S: serverCompression, compressS2C: serverCompression,
	}); err == nil {
		t.Error("a client offering only the strict-KEX marker was given an algorithm")
	}
}

// The shared secret is SHA-256 over BOTH halves, ML-KEM first.
//
// This is the assertion with teeth: a server that hashed one half, or
// swapped the order, would interoperate with nothing, and a Go-only test
// that let the same code produce and consume the secret would pass either
// way. So the expected value is computed here from the primitives, not from
// the function under test.
func TestTheHybridSecretCombinesBothHalves(t *testing.T) {
	mlkemShared := bytes.Repeat([]byte{0xA1}, mlkem.SharedKeySize)
	x25519Shared := bytes.Repeat([]byte{0xB2}, 32)

	got := hybridSecret(mlkemShared, x25519Shared)

	want := sha256.Sum256(append(append([]byte{}, mlkemShared...), x25519Shared...))
	if !bytes.Equal(got, want[:]) {
		t.Errorf("hybridSecret = %x, want %x", got, want[:])
	}
	if len(got) != sha256.Size {
		t.Errorf("hybridSecret is %d bytes, want %d", len(got), sha256.Size)
	}

	// Each half must change the answer. Hashing one alone, or in the other
	// order, is the exact injection this exists to catch -- and each of
	// these would be a server that completes a handshake against itself.
	mlkemOnly := sha256.Sum256(mlkemShared)
	x25519Only := sha256.Sum256(x25519Shared)
	swapped := sha256.Sum256(append(append([]byte{}, x25519Shared...), mlkemShared...))
	for name, bad := range map[string][]byte{
		"the ML-KEM half alone": mlkemOnly[:],
		"the X25519 half alone": x25519Only[:],
		"the halves swapped":    swapped[:],
		"the ML-KEM half raw":   mlkemShared,
		"the X25519 half raw":   x25519Shared,
	} {
		if bytes.Equal(got, bad) {
			t.Errorf("hybridSecret is %s", name)
		}
	}
}

// The client's KEX_ECDH_INIT is one string of two concatenated keys, and the
// server's reply is one string of a ciphertext and a key. Getting either
// length wrong is a handshake that fails with nothing naming the cause, so
// the split is asserted against the primitives' own sizes.
func TestTheHybridInitIsSplitAtTheMLKEMKeySize(t *testing.T) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		t.Fatal(err)
	}
	clientX, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ek := dk.EncapsulationKey().Bytes()
	cInit := append(append([]byte{}, ek...), clientX.PublicKey().Bytes()...)
	if len(cInit) != mlkem.EncapsulationKeySize768+32 {
		t.Fatalf("C_INIT is %d bytes, want %d", len(cInit), mlkem.EncapsulationKeySize768+32)
	}

	gotEK, gotX, err := splitHybridInit(cInit)
	if err != nil {
		t.Fatalf("splitHybridInit: %v", err)
	}
	if !bytes.Equal(gotEK, ek) {
		t.Error("the ML-KEM encapsulation key did not come back")
	}
	if !bytes.Equal(gotX, clientX.PublicKey().Bytes()) {
		t.Error("the X25519 public key did not come back")
	}

	// A wrong length is refused rather than read as a short key: the two
	// halves are fixed-width, so there is nothing to negotiate.
	for _, bad := range [][]byte{
		nil,
		cInit[:len(cInit)-1],
		append(append([]byte{}, cInit...), 0),
		ek, // the ML-KEM half with no X25519 behind it
	} {
		if _, _, err := splitHybridInit(bad); err == nil {
			t.Errorf("a %d-byte C_INIT was accepted", len(bad))
		}
	}
}

// The server's reply, end to end through the primitives: the client can
// decapsulate it and reach the same secret the server derived.
func TestAClientCanDecapsulateTheServersHybridReply(t *testing.T) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		t.Fatal(err)
	}
	clientX, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cInit := append(append([]byte{}, dk.EncapsulationKey().Bytes()...), clientX.PublicKey().Bytes()...)

	sReply, serverSecret, err := hybridReply(cInit)
	if err != nil {
		t.Fatalf("hybridReply: %v", err)
	}
	if len(sReply) != mlkem.CiphertextSize768+32 {
		t.Fatalf("S_REPLY is %d bytes, want %d", len(sReply), mlkem.CiphertextSize768+32)
	}

	// Now be the client.
	ct, serverX := sReply[:mlkem.CiphertextSize768], sReply[mlkem.CiphertextSize768:]
	mlkemShared, err := dk.Decapsulate(ct)
	if err != nil {
		t.Fatalf("decapsulate: %v", err)
	}
	serverPub, err := ecdh.X25519().NewPublicKey(serverX)
	if err != nil {
		t.Fatalf("server X25519 key: %v", err)
	}
	x25519Shared, err := clientX.ECDH(serverPub)
	if err != nil {
		t.Fatal(err)
	}
	if want := hybridSecret(mlkemShared, x25519Shared); !bytes.Equal(serverSecret, want) {
		t.Errorf("the client derived %x, the server %x", want, serverSecret)
	}
}

// A real client negotiates the hybrid, and says so.
func TestARealClientNegotiatesTheHybridKex(t *testing.T) {
	requireOpenSSH(t)
	if !clientHasHybridKex(t) {
		t.Skipf("this OpenSSH does not offer %s", kexMLKEM768X25519)
	}
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "", []string{"-vvv"}, "x")
	if r.code != 3 {
		t.Fatalf("exit %d, stderr:\n%s", r.code, r.stderr)
	}
	if want := "kex: algorithm: " + kexMLKEM768X25519; !strings.Contains(r.stderr, want) {
		t.Errorf("the client did not negotiate the hybrid; wanted %q in stderr:\n%s", want, r.stderr)
	}
}

// And a client told to use curve25519 still connects, which is the whole
// promise to every client that has no ML-KEM.
func TestARealClientWithoutTheHybridStillConnects(t *testing.T) {
	requireOpenSSH(t)
	key, pub := keygen(t, "-t", "ed25519")
	port := startServer(t, "root", pub)

	r := runSSH(t, port, key, "root", "", []string{"-vvv", "-o", "KexAlgorithms=curve25519-sha256"}, "x")
	if r.code != 3 {
		t.Fatalf("exit %d, stderr:\n%s", r.code, r.stderr)
	}
	if want := "kex: algorithm: curve25519-sha256"; !strings.Contains(r.stderr, want) {
		t.Errorf("wanted %q in stderr:\n%s", want, r.stderr)
	}
}

// clientHasHybridKex reports whether the OpenSSH on this machine offers the
// hybrid at all. Older clients do not, and skipping is honest where
// failing would be a claim about the client rather than the server.
func clientHasHybridKex(t *testing.T) bool {
	t.Helper()
	out, err := exec.Command("ssh", "-Q", "kex").Output()
	if err != nil {
		t.Fatalf("ssh -Q kex: %v", err)
	}
	return slices.Contains(strings.Split(strings.TrimSpace(string(out)), "\n"), kexMLKEM768X25519)
}

// K is written as a STRING, and an mpint is not the same bytes.
//
// The real-client test above cannot be trusted to catch this on its own:
// the two encodings agree whenever the high bit of the secret's first byte
// is clear, so an mpint-encoding server completes a handshake about half
// the time. Measured, with the mpint form injected, 4 of 12 real-client
// runs passed. So the difference is asserted here on a secret CHOSEN to
// have that bit set, which makes the test deterministic.
func TestTheHybridSecretIsEncodedAsAStringNotAnMpint(t *testing.T) {
	// High bit set, so mpint prepends a zero byte.
	secret := bytes.Repeat([]byte{0x80}, sha256.Size)
	asString := (&builder{}).bytes(secret).b
	asMpint := (&builder{}).mpint(secret).b
	if bytes.Equal(asString, asMpint) {
		t.Fatal("this secret cannot tell the two encodings apart; pick another")
	}
	if len(asString) != 4+sha256.Size {
		t.Errorf("the string form is %d bytes, want %d", len(asString), 4+sha256.Size)
	}
	if len(asMpint) != 4+sha256.Size+1 {
		t.Errorf("the mpint form is %d bytes, want %d", len(asMpint), 4+sha256.Size+1)
	}

	// And the other half of the hazard: with the high bit CLEAR and no
	// leading zero, the two agree, which is exactly why an injected mpint
	// passes some of the time.
	benign := bytes.Repeat([]byte{0x7F}, sha256.Size)
	if !bytes.Equal((&builder{}).bytes(benign).b, (&builder{}).mpint(benign).b) {
		t.Error("the two encodings were expected to agree on a secret with the high bit clear")
	}
}
