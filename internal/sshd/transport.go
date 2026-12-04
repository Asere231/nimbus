package sshd

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"sync"
)

// The binary packet protocol (RFC 4253 section 6):
//
//	uint32 packet_length; byte padding_length; payload; padding; mac
//
// in three encryption shapes. Plain CTR with a MAC encrypts the whole
// packet, length included, and MACs the PLAINTEXT (seq || packet). The
// "-etm" MACs send the length in clear and MAC the CIPHERTEXT, so nothing
// is decrypted before it is authenticated. AES-GCM (RFC 5647 as OpenSSH
// implements it) also sends the length in clear, as additional data, and
// its tag replaces the MAC whatever MAC was negotiated.

// maxPacket bounds what a client may send: RFC 4253 requires 35000 bytes
// to be accepted, and OpenSSH sends at most 32 KiB of channel data per
// packet.
const maxPacket = 256 * 1024

// direction is one way's keys and counter.
type direction struct {
	seq uint32

	// stream is AES-CTR; aead is AES-GCM. Both nil before the first
	// NEWKEYS.
	stream cipher.Stream
	aead   cipher.AEAD
	iv     [12]byte // GCM's nonce: a fixed 4 bytes, then a 64-bit counter

	mac    hash.Hash
	macLen int
	etm    bool
}

func (d *direction) blockSize() int {
	if d.stream != nil || d.aead != nil {
		return aes.BlockSize
	}
	return 8
}

// lengthInClear is true when the length field is not encrypted.
func (d *direction) lengthInClear() bool { return d.aead != nil || d.etm }

// nextIV steps GCM's invocation counter, the low 64 bits of the nonce.
func (d *direction) nextIV() {
	c := binary.BigEndian.Uint64(d.iv[4:])
	binary.BigEndian.PutUint64(d.iv[4:], c+1)
}

// keys is what a key exchange derives for one direction.
type keys struct {
	cipher, mac string
	iv, key     []byte
	integrity   []byte
}

func newDirection(k keys) (*direction, error) {
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, err
	}
	d := &direction{}
	switch k.cipher {
	case "aes128-gcm@openssh.com", "aes256-gcm@openssh.com":
		if d.aead, err = cipher.NewGCM(block); err != nil {
			return nil, err
		}
		copy(d.iv[:], k.iv)
		return d, nil
	case "aes128-ctr", "aes256-ctr":
		d.stream = cipher.NewCTR(block, k.iv)
	default:
		return nil, fmt.Errorf("ssh: no cipher %q", k.cipher)
	}
	switch k.mac {
	case "hmac-sha2-256", "hmac-sha2-256-etm@openssh.com":
		d.mac, d.macLen = hmac.New(sha256.New, k.integrity), sha256.Size
	case "hmac-sha2-512", "hmac-sha2-512-etm@openssh.com":
		d.mac, d.macLen = hmac.New(sha512.New, k.integrity), sha512.Size
	default:
		return nil, fmt.Errorf("ssh: no MAC %q", k.mac)
	}
	d.etm = k.mac == "hmac-sha2-256-etm@openssh.com" || k.mac == "hmac-sha2-512-etm@openssh.com"
	return d, nil
}

// transport frames packets on a connection. Reading happens on one
// goroutine; writing may come from many, so it is locked, and a key
// exchange in progress holds back everything that is not part of it.
type transport struct {
	conn net.Conn
	r    *bufio.Reader

	in *direction

	wmu    sync.Mutex
	cond   *sync.Cond
	out    *direction
	kexing bool
	closed bool

	// strict is OpenSSH's strict key exchange (the Terrapin fix): the
	// sequence numbers restart at zero after every NEWKEYS.
	strict bool
	// lastSeq is the sequence number of the packet read last, which an
	// UNIMPLEMENTED reply names.
	lastSeq uint32
}

func newTransport(c net.Conn) *transport {
	t := &transport{conn: c, r: bufio.NewReaderSize(c, 64*1024), in: &direction{}, out: &direction{}}
	t.cond = sync.NewCond(&t.wmu)
	return t
}

var errMAC = errors.New("ssh: message authentication failed")

// readPacket returns the next payload.
func (t *transport) readPacket() ([]byte, error) {
	d := t.in
	bs := d.blockSize()
	var length uint32
	var body []byte // padding_length || payload || padding, decrypted

	switch {
	case d.aead != nil:
		var hdr [4]byte
		if _, err := io.ReadFull(t.r, hdr[:]); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint32(hdr[:])
		if length > maxPacket || length%uint32(bs) != 0 {
			return nil, fmt.Errorf("ssh: bad packet length %d", length)
		}
		ct := make([]byte, int(length)+d.aead.Overhead())
		if _, err := io.ReadFull(t.r, ct); err != nil {
			return nil, err
		}
		plain, err := d.aead.Open(ct[:0], d.iv[:], ct, hdr[:])
		if err != nil {
			return nil, errMAC
		}
		d.nextIV()
		body = plain
	case d.etm:
		var hdr [4]byte
		if _, err := io.ReadFull(t.r, hdr[:]); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint32(hdr[:])
		if length > maxPacket || length%uint32(bs) != 0 {
			return nil, fmt.Errorf("ssh: bad packet length %d", length)
		}
		buf := make([]byte, int(length)+d.macLen)
		if _, err := io.ReadFull(t.r, buf); err != nil {
			return nil, err
		}
		ct, tag := buf[:length], buf[length:]
		if !d.verify(tag, hdr[:], ct) {
			return nil, errMAC
		}
		d.stream.XORKeyStream(ct, ct)
		body = ct
	default:
		first := make([]byte, bs)
		if _, err := io.ReadFull(t.r, first); err != nil {
			return nil, err
		}
		if d.stream != nil {
			d.stream.XORKeyStream(first, first)
		}
		length = binary.BigEndian.Uint32(first)
		if length > maxPacket || (length+4)%uint32(bs) != 0 || length+4 < uint32(bs) {
			return nil, fmt.Errorf("ssh: bad packet length %d", length)
		}
		packet := make([]byte, int(length)+4)
		copy(packet, first)
		if _, err := io.ReadFull(t.r, packet[bs:]); err != nil {
			return nil, err
		}
		if d.stream != nil {
			d.stream.XORKeyStream(packet[bs:], packet[bs:])
			tag := make([]byte, d.macLen)
			if _, err := io.ReadFull(t.r, tag); err != nil {
				return nil, err
			}
			if !d.verify(tag, packet) {
				return nil, errMAC
			}
		}
		body = packet[4:]
	}

	t.lastSeq = d.seq
	d.seq++
	if len(body) < 1 {
		return nil, errShort
	}
	pad := int(body[0])
	if pad < 4 || pad+1 > len(body) {
		return nil, fmt.Errorf("ssh: bad padding %d", pad)
	}
	payload := body[1 : len(body)-pad]
	if len(payload) == 0 {
		return nil, errShort
	}
	return payload, nil
}

// verify checks a MAC over seq || parts, in constant time.
func (d *direction) verify(tag []byte, parts ...[]byte) bool {
	return subtle.ConstantTimeCompare(tag, d.sum(parts...)) == 1
}

func (d *direction) sum(parts ...[]byte) []byte {
	d.mac.Reset()
	var seq [4]byte
	binary.BigEndian.PutUint32(seq[:], d.seq)
	d.mac.Write(seq[:])
	for _, p := range parts {
		d.mac.Write(p)
	}
	return d.mac.Sum(nil)
}

// kexMessage reports whether a message may be sent while a key exchange is
// in progress (RFC 4253 section 7.1).
func kexMessage(t byte) bool {
	return t == msgKexInit || t == msgNewKeys || t == msgKexECDHReply || t == msgDisconnect
}

// writePacket sends one payload, waiting out a key exchange in progress
// unless the payload is part of it.
func (t *transport) writePacket(p []byte) error {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	for t.kexing && !kexMessage(p[0]) && !t.closed {
		t.cond.Wait()
	}
	if t.closed {
		return net.ErrClosed
	}
	return t.writeLocked(p)
}

func (t *transport) writeLocked(payload []byte) error {
	d := t.out
	bs := d.blockSize()
	// Padding brings what is encrypted to a multiple of the block size: the
	// whole packet when the length is encrypted, everything after it
	// otherwise. At least 4 bytes, by the RFC.
	aligned := 1 + len(payload)
	if !d.lengthInClear() {
		aligned += 4
	}
	pad := bs - aligned%bs
	if pad < 4 {
		pad += bs
	}
	length := 1 + len(payload) + pad
	packet := make([]byte, 4+length)
	binary.BigEndian.PutUint32(packet, uint32(length))
	packet[4] = byte(pad)
	copy(packet[5:], payload)
	if _, err := rand.Read(packet[5+len(payload):]); err != nil {
		return err
	}

	var out []byte
	switch {
	case d.aead != nil:
		out = d.aead.Seal(packet[:4], d.iv[:], packet[4:], packet[:4])
		d.nextIV()
	case d.etm:
		d.stream.XORKeyStream(packet[4:], packet[4:])
		out = append(packet, d.sum(packet)...)
	case d.stream != nil:
		tag := d.sum(packet)
		d.stream.XORKeyStream(packet, packet)
		out = append(packet, tag...)
	default:
		out = packet
	}
	d.seq++
	_, err := t.conn.Write(out)
	return err
}

// beginKex holds back ordinary messages until the exchange finishes.
func (t *transport) beginKex() {
	t.wmu.Lock()
	t.kexing = true
	t.wmu.Unlock()
}

// sendNewKeys sends NEWKEYS under the old keys and switches to the new
// ones in the same critical section, so nothing can slip between them;
// then any messages that must follow at once (EXT_INFO), and only then
// lets ordinary traffic through again.
func (t *transport) sendNewKeys(next *direction, then ...[]byte) error {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if err := t.writeLocked([]byte{msgNewKeys}); err != nil {
		return err
	}
	if t.strict {
		next.seq = 0
	} else {
		next.seq = t.out.seq
	}
	t.out = next
	for _, p := range then {
		if err := t.writeLocked(p); err != nil {
			return err
		}
	}
	t.kexing = false
	t.cond.Broadcast()
	return nil
}

// useInKeys switches reading to the new keys after the client's NEWKEYS.
func (t *transport) useInKeys(next *direction) {
	if t.strict {
		next.seq = 0
	} else {
		next.seq = t.in.seq
	}
	t.in = next
}

func (t *transport) close() {
	t.wmu.Lock()
	t.closed = true
	t.cond.Broadcast()
	t.wmu.Unlock()
	_ = t.conn.Close()
}
