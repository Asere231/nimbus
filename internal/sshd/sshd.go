// Package sshd is an SSH server, written against the standard library.
//
// It exists so `ssh -i key.pem user@host` reaches an instance. An instance
// is a container with no sshd in it, so the server runs on the HOST and
// hands each session to a Run function -- `docker exec` in practice -- which
// needs nothing in the image. The package knows nothing of containers or
// clouds: a caller supplies the host key, who may log in with which key,
// and what a session runs.
//
// What it speaks, and why that is enough: measured against OpenSSH 10.3,
// whose defaults all fall within it.
//
//   - key exchange mlkem768x25519-sha256 (post-quantum hybrid, see
//     kexpq.go) and curve25519-sha256 (and the @libssh.org alias), with
//     strict key exchange (kex-strict-s-v00@openssh.com, the Terrapin fix)
//     and EXT_INFO's server-sig-algs; rekeying when the client asks;
//   - host key ssh-ed25519;
//   - aes128-gcm@openssh.com, aes256-gcm@openssh.com, aes128-ctr and
//     aes256-ctr, with hmac-sha2-256/512 and their -etm forms;
//   - client keys ssh-ed25519, rsa-sha2-256/512 and ecdsa-sha2-nistp256,
//     -nistp384 and -nistp521;
//   - publickey authentication only;
//   - "session" channels running a command or a shell, several at once,
//     with stdout, stderr and the exit status.
//
// Refused by name, because a server that pretended would be worse: a PTY
// (there is no pseudo-terminal in the standard library, and `docker exec -t`
// refuses piped input), environment requests, subsystems (so sftp, and the
// scp that uses it), X11 and agent forwarding, and every TCP forward.
package sshd

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// serverVersion is this server's identification string (RFC 4253 4.2).
const serverVersion = "SSH-2.0-Nimbus"

// Request is what a session asks to run.
type Request struct {
	// User is the name the client authenticated as.
	User string
	// Command is the exec request's command line; empty for a shell.
	Command string
	// Shell is true for a shell request.
	Shell  bool
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Config is what a caller supplies.
type Config struct {
	// HostKey identifies the server to clients.
	HostKey ed25519.PrivateKey
	// Authorize decides whether a user may log in with a key. It is asked
	// at every attempt, so a key removed from the configuration stops
	// working at once.
	Authorize func(user string, key PublicKey) bool
	// Run runs a session and returns its exit status. It must return once
	// the command has finished and its output has been written, and should
	// stop when ctx is cancelled.
	Run func(ctx context.Context, r Request) int
}

// Server serves SSH on listeners handed to Serve.
type Server struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	listeners []net.Listener
	conns     map[*conn]bool
}

func NewServer(cfg Config) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{cfg: cfg, ctx: ctx, cancel: cancel, conns: map[*conn]bool{}}
}

// Serve accepts connections until the listener is closed.
//
// A caller usually runs Serve on a goroutine of its own, so Close can come
// first; the listener is then closed here rather than served for ever.
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return ln.Close()
	}
	s.listeners = append(s.listeners, ln)
	s.mu.Unlock()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		c := &conn{srv: s, t: newTransport(nc), channels: map[uint32]*channel{}}
		s.mu.Lock()
		s.conns[c] = true
		s.mu.Unlock()
		go func() {
			c.serve()
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

// Close stops listening and ends every connection and session.
func (s *Server) Close() error {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ln := range s.listeners {
		_ = ln.Close()
	}
	for c := range s.conns {
		c.t.close()
	}
	return nil
}

// conn is one client connection.
type conn struct {
	srv           *Server
	t             *transport
	clientVersion string
	sessionID     []byte
	kexDone       bool
	authFailures  int
	user          string

	mu       sync.Mutex
	channels map[uint32]*channel
	nextID   uint32
}

func (c *conn) serve() {
	defer c.t.close()
	err := c.run()
	c.mu.Lock()
	chans := make([]*channel, 0, len(c.channels))
	for _, ch := range c.channels {
		chans = append(chans, ch)
	}
	c.mu.Unlock()
	for _, ch := range chans {
		ch.abort()
	}
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, errClientDisconnected) &&
		!errors.Is(err, net.ErrClosed) {
		c.disconnect(err)
	}
}

func (c *conn) disconnect(err error) {
	reason := uint32(disconnectProtocol)
	if errors.Is(err, errTooManyAuth) {
		reason = disconnectNoAuth
	}
	_ = c.t.writePacket(msg(msgDisconnect).uint32(reason).str(err.Error()).str("").b)
}

// handshake exchanges identification strings and runs the first key
// exchange.
func (c *conn) handshake() error {
	_ = c.t.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(c.t.conn, serverVersion+"\r\n"); err != nil {
		return err
	}
	v, err := readVersion(c.t.r)
	if err != nil {
		return err
	}
	c.clientVersion = v

	serverInit, err := serverKexInit()
	if err != nil {
		return err
	}
	c.t.beginKex()
	if err := c.t.writePacket(serverInit); err != nil {
		return err
	}
	// Strict mode requires KEXINIT to be the very first packet; so does
	// this server, strict or not.
	p, err := c.t.readPacket()
	if err != nil {
		return err
	}
	if p[0] != msgKexInit {
		return fmt.Errorf("ssh: expected KEXINIT, got message %d", p[0])
	}
	ki, err := parseKexInit(p)
	if err != nil {
		return err
	}
	for _, k := range ki.kex {
		if k == strictKexClient {
			c.t.strict = true
		}
	}
	if err := c.keyExchange(ki, serverInit); err != nil {
		return err
	}
	c.kexDone = true
	_ = c.t.conn.SetDeadline(time.Time{})
	return nil
}

// readVersion reads the client's identification line, skipping any lines
// before it as RFC 4253 allows, and returns it without the CR LF.
func readVersion(r *bufio.Reader) (string, error) {
	for i := 0; i < 16; i++ {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "SSH-2.0-") || strings.HasPrefix(line, "SSH-1.99-") {
			if len(line) > 253 {
				return "", errors.New("ssh: identification string too long")
			}
			return line, nil
		}
	}
	return "", errors.New("ssh: no identification string")
}

// run is the connection's single reader: it dispatches every packet.
func (c *conn) run() error {
	if err := c.handshake(); err != nil {
		return err
	}
	serviceAccepted := false
	for {
		p, err := c.t.readPacket()
		if err != nil {
			return err
		}
		switch t := p[0]; {
		case t == msgDisconnect:
			return errClientDisconnected
		case t == msgIgnore || t == msgDebug || t == msgUnimplemented:
		case t == msgKexInit:
			if err := c.rekey(p); err != nil {
				return err
			}
		case t == msgServiceRequest && !serviceAccepted:
			r := &reader{b: p[1:]}
			if name := r.str(); name != "ssh-userauth" {
				return fmt.Errorf("ssh: service %q not available", name)
			}
			serviceAccepted = true
			if err := c.t.writePacket(msg(msgServiceAccept).str("ssh-userauth").b); err != nil {
				return err
			}
		case t == msgUserAuthRequest && serviceAccepted && c.user == "":
			user, err := c.userAuth(p)
			if err != nil {
				return err
			}
			c.user = user
		case t >= msgUserAuthRequest && t < msgGlobalRequest && c.user != "":
			// A further authentication message after success is ignored,
			// as RFC 4252 section 5.1 says.
		case t >= msgGlobalRequest && t <= msgChannelFailure && c.user != "":
			if err := c.connectionMessage(p); err != nil {
				return err
			}
		default:
			if err := c.t.writePacket(msg(msgUnimplemented).uint32(c.t.lastSeq).b); err != nil {
				return err
			}
		}
	}
}

// rekey answers a client-initiated key exchange. Ordinary messages queued
// meanwhile wait in writePacket until the new keys are in use.
func (c *conn) rekey(p []byte) error {
	ki, err := parseKexInit(p)
	if err != nil {
		return err
	}
	serverInit, err := serverKexInit()
	if err != nil {
		return err
	}
	c.t.beginKex()
	if err := c.t.writePacket(serverInit); err != nil {
		return err
	}
	return c.keyExchange(ki, serverInit)
}
