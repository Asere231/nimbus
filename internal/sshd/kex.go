package sshd

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
)

// Key exchange: mlkem768x25519-sha256 and curve25519-sha256 (RFC 8731),
// with an ed25519 host key (RFC 8709), and the two OpenSSH extensions a
// current client depends on.
//
// Measured against OpenSSH 10.3: the client's KEXINIT offers, in order,
// mlkem768x25519-sha256, sntrup761x25519-sha512, curve25519-sha256 and
// more, then the pseudo-algorithms ext-info-c and
// kex-strict-c-v00@openssh.com. The client's order decides, so offering the
// hybrid is enough for a current client to use it; sntrup761x25519-sha512
// is deliberately not offered, because NTRU Prime is not in the standard
// library and the module takes no cryptographic dependencies. See kexpq.go
// for the hybrid itself.

var (
	// serverKexAlgos is the key exchange algorithms, in preference order.
	// It is what negotiate() chooses from, which is why the strict-KEX
	// marker below is NOT in it: that is a signal, not an algorithm, and a
	// client must never be able to settle on it. negotiate() used to keep
	// them apart by slicing this list to its first two entries, which was
	// correct only for as long as there were exactly two.
	serverKexAlgos = []string{
		kexMLKEM768X25519,
		"curve25519-sha256", "curve25519-sha256@libssh.org",
	}
	// serverKex is what goes on the wire: the algorithms, plus the
	// pseudo-algorithm whose presence is how a server agrees to strict key
	// exchange.
	serverKex      = append(append([]string{}, serverKexAlgos...), strictKexServer)
	serverHostKeys = []string{"ssh-ed25519"}
	serverCiphers  = []string{
		"aes128-gcm@openssh.com", "aes256-gcm@openssh.com", "aes128-ctr", "aes256-ctr",
	}
	serverMACs = []string{
		"hmac-sha2-256-etm@openssh.com", "hmac-sha2-512-etm@openssh.com",
		"hmac-sha2-256", "hmac-sha2-512",
	}
	serverCompression = []string{"none"}

	// serverSigAlgs is what EXT_INFO tells the client this server
	// verifies (RFC 8308). Without it OpenSSH signs an RSA key with SHA-1
	// ("ssh-rsa"), which it has disabled itself, so every RSA key -- the
	// usual AWS key pair -- would fail.
	serverSigAlgs = []string{
		"ssh-ed25519", "rsa-sha2-512", "rsa-sha2-256",
		"ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521",
	}
)

const (
	extInfoClient    = "ext-info-c"
	strictKexClient  = "kex-strict-c-v00@openssh.com"
	strictKexServer  = "kex-strict-s-v00@openssh.com"
	maxKexPacketWait = 16
)

// kexInit is a parsed KEXINIT.
type kexInit struct {
	raw                      []byte // the whole payload, for the exchange hash
	kex, hostKey             []string
	cipherC2S, cipherS2C     []string
	macC2S, macS2C           []string
	compressC2S, compressS2C []string
	firstKexPacketFollows    bool
}

func parseKexInit(p []byte) (*kexInit, error) {
	r := &reader{b: p[1:]}
	if len(r.b) < 16 {
		return nil, errShort
	}
	r.b = r.b[16:] // cookie
	k := &kexInit{raw: p}
	k.kex, k.hostKey = r.names(), r.names()
	k.cipherC2S, k.cipherS2C = r.names(), r.names()
	k.macC2S, k.macS2C = r.names(), r.names()
	k.compressC2S, k.compressS2C = r.names(), r.names()
	r.names()
	r.names() // languages
	k.firstKexPacketFollows = r.bool()
	r.uint32()
	if !r.ok() {
		return nil, errShort
	}
	return k, nil
}

func serverKexInit() ([]byte, error) {
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return nil, err
	}
	m := msg(msgKexInit)
	m.b = append(m.b, cookie...)
	m.names(serverKex).names(serverHostKeys).
		names(serverCiphers).names(serverCiphers).
		names(serverMACs).names(serverMACs).
		names(serverCompression).names(serverCompression).
		names(nil).names(nil).bool(false).uint32(0)
	return m.b, nil
}

// choose is RFC 4253's rule: the first of the client's that the server has.
func choose(client, server []string) (string, error) {
	for _, c := range client {
		if slices.Contains(server, c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("ssh: no common algorithm in %v", client)
}

// negotiated is what a KEXINIT pair settles on.
type negotiated struct {
	kex                 string
	cipherIn, cipherOut string
	macIn, macOut       string
}

func negotiate(c *kexInit) (*negotiated, error) {
	n := &negotiated{}
	var err error
	pick := func(dst *string, client, server []string) {
		if err == nil {
			*dst, err = choose(client, server)
		}
	}
	pick(&n.kex, c.kex, serverKexAlgos)
	var hk, cin, cout string
	pick(&hk, c.hostKey, serverHostKeys)
	pick(&n.cipherIn, c.cipherC2S, serverCiphers)
	pick(&n.cipherOut, c.cipherS2C, serverCiphers)
	pick(&cin, c.compressC2S, serverCompression)
	pick(&cout, c.compressS2C, serverCompression)
	// GCM authenticates itself; its MAC negotiation is ignored, as OpenSSH
	// ignores it.
	if !isGCM(n.cipherIn) {
		pick(&n.macIn, c.macC2S, serverMACs)
	}
	if !isGCM(n.cipherOut) {
		pick(&n.macOut, c.macS2C, serverMACs)
	}
	return n, err
}

func isGCM(c string) bool { return c == "aes128-gcm@openssh.com" || c == "aes256-gcm@openssh.com" }

func keyLen(cipher string) int {
	if cipher == "aes256-gcm@openssh.com" || cipher == "aes256-ctr" {
		return 32
	}
	return 16
}

func ivLen(cipher string) int {
	if isGCM(cipher) {
		return 12
	}
	return 16
}

func macKeyLen(mac string) int {
	switch mac {
	case "hmac-sha2-512", "hmac-sha2-512-etm@openssh.com":
		return 64
	case "":
		return 0
	}
	return 32
}

// keyExchange runs one exchange after both KEXINITs have been sent.
func (c *conn) keyExchange(client *kexInit, serverInit []byte) error {
	n, err := negotiate(client)
	if err != nil {
		return err
	}
	if client.firstKexPacketFollows {
		// The client guessed; it guessed right only if its first kex and
		// host key algorithms are ours. Ours is the only shape, so a wrong
		// guess's packet is simply skipped.
		if len(client.kex) == 0 || client.kex[0] != n.kex {
			if _, err := c.readKexPacket(); err != nil {
				return err
			}
		}
	}

	p, err := c.readKexPacket()
	if err != nil {
		return err
	}
	if p[0] != msgKexECDHInit {
		return fmt.Errorf("ssh: expected KEX_ECDH_INIT, got message %d", p[0])
	}
	r := &reader{b: p[1:]}
	qc := r.bytes()
	if !r.ok() {
		return errors.New("ssh: truncated KEX_ECDH_INIT")
	}

	// qc and qs are hashed as they travelled, whichever algorithm this is,
	// and k is the secret ALREADY WIRE-ENCODED -- an mpint for the classic
	// exchange and a string for the hybrid, which is the one difference
	// between them that no amount of care elsewhere would survive. See
	// kexpq.go.
	var qs, k []byte
	if n.kex == kexMLKEM768X25519 {
		sReply, secret, err := hybridReply(qc)
		if err != nil {
			return err
		}
		qs, k = sReply, (&builder{}).bytes(secret).b
	} else {
		if len(qc) != x25519KeySize {
			return errors.New("ssh: bad curve25519 public key")
		}
		clientPub, err := ecdh.X25519().NewPublicKey(qc)
		if err != nil {
			return err
		}
		priv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		// ECDH rejects the all-zero shared secret RFC 8731 forbids.
		secret, err := priv.ECDH(clientPub)
		if err != nil {
			return err
		}
		qs, k = priv.PublicKey().Bytes(), (&builder{}).mpint(secret).b
	}

	hostPub := c.srv.cfg.HostKey.Public().(ed25519.PublicKey)
	hostBlob := (&builder{}).str("ssh-ed25519").bytes(hostPub).b

	h := sha256.New()
	hashBytes := func(b []byte) { h.Write((&builder{}).bytes(b).b) }
	hashBytes([]byte(c.clientVersion))
	hashBytes([]byte(serverVersion))
	hashBytes(client.raw)
	hashBytes(serverInit)
	hashBytes(hostBlob)
	hashBytes(qc)
	hashBytes(qs)
	h.Write(k)
	exchangeHash := h.Sum(nil)

	first := c.sessionID == nil
	if first {
		c.sessionID = exchangeHash
	}

	sig := (&builder{}).str("ssh-ed25519").bytes(ed25519.Sign(c.srv.cfg.HostKey, exchangeHash)).b
	reply := msg(msgKexECDHReply).bytes(hostBlob).bytes(qs).bytes(sig).b
	if err := c.t.writePacket(reply); err != nil {
		return err
	}

	derive := func(letter byte, n int) []byte {
		out := sha256.New()
		out.Write(k)
		out.Write(exchangeHash)
		out.Write([]byte{letter})
		out.Write(c.sessionID)
		key := out.Sum(nil)
		for len(key) < n {
			more := sha256.New()
			more.Write(k)
			more.Write(exchangeHash)
			more.Write(key)
			key = more.Sum(key)
		}
		return key[:n]
	}
	in, err := newDirection(keys{
		cipher: n.cipherIn, mac: n.macIn,
		iv: derive('A', ivLen(n.cipherIn)), key: derive('C', keyLen(n.cipherIn)),
		integrity: derive('E', macKeyLen(n.macIn)),
	})
	if err != nil {
		return err
	}
	out, err := newDirection(keys{
		cipher: n.cipherOut, mac: n.macOut,
		iv: derive('B', ivLen(n.cipherOut)), key: derive('D', keyLen(n.cipherOut)),
		integrity: derive('F', macKeyLen(n.macOut)),
	})
	if err != nil {
		return err
	}

	var then [][]byte
	if first && slices.Contains(client.kex, extInfoClient) {
		then = append(then, msg(msgExtInfo).uint32(1).
			str("server-sig-algs").names(serverSigAlgs).b)
	}
	if err := c.t.sendNewKeys(out, then...); err != nil {
		return err
	}

	p, err = c.readKexPacket()
	if err != nil {
		return err
	}
	if p[0] != msgNewKeys {
		return fmt.Errorf("ssh: expected NEWKEYS, got message %d", p[0])
	}
	c.t.useInKeys(in)
	return nil
}

// readKexPacket reads the next packet of a key exchange. Outside strict
// mode an IGNORE or DEBUG may be interleaved and is skipped; in strict
// mode, during the first exchange, anything else is a protocol error --
// which is the whole of the Terrapin fix on the reading side.
func (c *conn) readKexPacket() ([]byte, error) {
	for i := 0; i < maxKexPacketWait; i++ {
		p, err := c.t.readPacket()
		if err != nil {
			return nil, err
		}
		switch p[0] {
		case msgIgnore, msgDebug, msgUnimplemented:
			if c.t.strict && !c.kexDone {
				return nil, fmt.Errorf("ssh: message %d during strict key exchange", p[0])
			}
			continue
		case msgDisconnect:
			return nil, errClientDisconnected
		}
		return p, nil
	}
	return nil, errors.New("ssh: key exchange never finished")
}

var errClientDisconnected = errors.New("ssh: client disconnected")
