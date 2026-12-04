package sshd

import (
	"context"
	"io"
	"sync"
)

// The connection protocol (RFC 4254): "session" channels, each running one
// command or shell, with flow control in both directions.

const (
	// windowSize is how much the client may send before this server says
	// it has consumed it; maxData bounds one data packet each way.
	windowSize  = 2 * 1024 * 1024
	maxData     = 32 * 1024
	maxChannels = 16
)

// connectionMessage handles one message after authentication.
func (c *conn) connectionMessage(p []byte) error {
	r := &reader{b: p[1:]}
	switch p[0] {
	case msgGlobalRequest:
		// tcpip-forward, keepalive@openssh.com and the rest: none is
		// granted. OpenSSH reads a keepalive's failure as "alive".
		r.str()
		if r.bool() && r.ok() {
			return c.t.writePacket([]byte{msgRequestFailure})
		}
		return nil

	case msgChannelOpen:
		typ, sender, window, maxPacket := r.str(), r.uint32(), r.uint32(), r.uint32()
		if !r.ok() {
			return errShort
		}
		if typ != "session" {
			// direct-tcpip, x11, auth-agent@openssh.com: forwarding of
			// every kind is refused, by name.
			return c.t.writePacket(msg(msgChannelOpenFail).uint32(sender).uint32(openProhibited).
				str("Nimbus does not open " + typ + " channels").str("").b)
		}
		c.mu.Lock()
		if len(c.channels) >= maxChannels {
			c.mu.Unlock()
			return c.t.writePacket(msg(msgChannelOpenFail).uint32(sender).uint32(openProhibited).
				str("too many sessions on one connection").str("").b)
		}
		ch := c.newChannel(sender, window, maxPacket)
		c.mu.Unlock()
		go ch.feed()
		return c.t.writePacket(msg(msgChannelOpenOK).uint32(sender).uint32(ch.id).
			uint32(windowSize).uint32(maxData).b)

	case msgRequestFailure, 81, msgChannelOpenOK, msgChannelOpenFail, msgChannelSuccess, msgChannelFailure:
		// Answers to requests this server never makes with want_reply.
		return nil
	}

	id := r.uint32()
	if !r.ok() {
		return errShort
	}
	c.mu.Lock()
	ch := c.channels[id]
	c.mu.Unlock()
	if ch == nil {
		return nil // a channel already closed; late messages are harmless
	}
	switch p[0] {
	case msgChannelWindow:
		n := r.uint32()
		ch.mu.Lock()
		if uint64(ch.peerWindow)+uint64(n) > 1<<32-1 {
			ch.peerWindow = 1<<32 - 1
		} else {
			ch.peerWindow += n
		}
		ch.cond.Broadcast()
		ch.mu.Unlock()
	case msgChannelData:
		data := r.bytes()
		if !r.ok() {
			return errShort
		}
		ch.mu.Lock()
		ch.inbuf = append(ch.inbuf, data...)
		ch.cond.Broadcast()
		ch.mu.Unlock()
	case msgChannelExtData:
		// Nothing a client sends on stderr means anything to a session.
	case msgChannelEOF:
		ch.mu.Lock()
		ch.inEOF = true
		ch.cond.Broadcast()
		ch.mu.Unlock()
	case msgChannelClose:
		return ch.peerClose()
	case msgChannelRequest:
		return ch.request(r)
	}
	return nil
}

// channel is one session.
type channel struct {
	c       *conn
	id      uint32
	peer    uint32
	peerMax uint32

	ctx    context.Context
	cancel context.CancelFunc
	stdinR *io.PipeReader
	stdinW *io.PipeWriter

	mu         sync.Mutex
	cond       *sync.Cond
	peerWindow uint32
	inbuf      []byte
	inEOF      bool
	started    bool
	sentClose  bool
	gotClose   bool
	aborted    bool
}

func (c *conn) newChannel(peer, window, maxPacket uint32) *channel {
	ctx, cancel := context.WithCancel(c.srv.ctx)
	ch := &channel{c: c, id: c.nextID, peer: peer, peerMax: maxPacket, peerWindow: window,
		ctx: ctx, cancel: cancel}
	ch.cond = sync.NewCond(&ch.mu)
	ch.stdinR, ch.stdinW = io.Pipe()
	c.nextID++
	c.channels[ch.id] = ch
	return ch
}

func (ch *channel) gone() bool { return ch.gotClose || ch.sentClose || ch.aborted }

// feed hands what the client sends to the session's stdin, and only then
// tells the client it may send more -- so what is buffered here never
// exceeds the window the client was given.
func (ch *channel) feed() {
	for {
		ch.mu.Lock()
		for len(ch.inbuf) == 0 && !ch.inEOF && !ch.gone() {
			ch.cond.Wait()
		}
		data, eof, gone := ch.inbuf, ch.inEOF, ch.gone()
		ch.inbuf = nil
		ch.mu.Unlock()
		if gone && len(data) == 0 {
			_ = ch.stdinW.Close()
			return
		}
		if len(data) > 0 {
			if _, err := ch.stdinW.Write(data); err != nil {
				return // the session stopped reading; it is finishing
			}
			_ = ch.c.t.writePacket(msg(msgChannelWindow).uint32(ch.peer).uint32(uint32(len(data))).b)
			continue
		}
		if eof {
			_ = ch.stdinW.Close()
			return
		}
	}
}

// request answers a channel request.
func (ch *channel) request(r *reader) error {
	typ, wantReply := r.str(), r.bool()
	if !r.ok() {
		return errShort
	}
	reply := func(ok bool) error {
		if !wantReply {
			return nil
		}
		t := byte(msgChannelFailure)
		if ok {
			t = msgChannelSuccess
		}
		return ch.c.t.writePacket(msg(t).uint32(ch.peer).b)
	}
	var req Request
	switch typ {
	case "exec":
		cmd := r.str()
		if !r.ok() {
			return errShort
		}
		req.Command = cmd
	case "shell":
		req.Shell = true
	default:
		// pty-req, env, subsystem, x11-req, auth-agent-req@openssh.com,
		// window-change, signal, break: refused. OpenSSH carries on
		// without a PTY, says so, and stops for a refused subsystem.
		return reply(false)
	}

	ch.mu.Lock()
	if ch.started || ch.gone() {
		ch.mu.Unlock()
		return reply(false)
	}
	ch.started = true
	ch.mu.Unlock()
	if err := reply(true); err != nil {
		return err
	}
	req.User = ch.c.user
	req.Stdin = ch.stdinR
	req.Stdout = chanWriter{ch: ch}
	req.Stderr = chanWriter{ch: ch, stderr: true}
	go func() {
		code := ch.c.srv.cfg.Run(ch.ctx, req)
		ch.finish(code)
	}()
	return nil
}

// finish reports the exit status and closes the channel from this side.
func (ch *channel) finish(code int) {
	_ = ch.stdinR.Close()
	ch.mu.Lock()
	if ch.gone() {
		ch.mu.Unlock()
		return
	}
	ch.mu.Unlock()
	t := ch.c.t
	_ = t.writePacket(msg(msgChannelRequest).uint32(ch.peer).str("exit-status").bool(false).
		uint32(uint32(code)).b)
	_ = t.writePacket(msg(msgChannelEOF).uint32(ch.peer).b)
	ch.mu.Lock()
	if ch.gone() {
		ch.mu.Unlock()
		return
	}
	ch.sentClose = true
	ch.cond.Broadcast()
	ch.mu.Unlock()
	_ = t.writePacket(msg(msgChannelClose).uint32(ch.peer).b)
}

// peerClose handles the client's CLOSE: answer it if this side has not
// closed yet, stop the session, and forget the channel.
func (ch *channel) peerClose() error {
	ch.mu.Lock()
	ch.gotClose = true
	answer := !ch.sentClose
	ch.sentClose = true
	ch.cond.Broadcast()
	ch.mu.Unlock()
	ch.cancel()
	_ = ch.stdinR.Close()
	ch.c.mu.Lock()
	delete(ch.c.channels, ch.id)
	ch.c.mu.Unlock()
	if answer {
		return ch.c.t.writePacket(msg(msgChannelClose).uint32(ch.peer).b)
	}
	return nil
}

// abort ends a session because its connection has gone.
func (ch *channel) abort() {
	ch.mu.Lock()
	ch.aborted = true
	ch.cond.Broadcast()
	ch.mu.Unlock()
	ch.cancel()
	_ = ch.stdinR.Close()
}

// chanWriter sends a session's output as channel data, within the
// client's window.
type chanWriter struct {
	ch     *channel
	stderr bool
}

func (w chanWriter) Write(p []byte) (int, error) {
	ch := w.ch
	n := 0
	for len(p) > 0 {
		ch.mu.Lock()
		for ch.peerWindow == 0 && !ch.gone() {
			ch.cond.Wait()
		}
		if ch.gone() {
			ch.mu.Unlock()
			return n, io.ErrClosedPipe
		}
		k := min(len(p), maxData, int(ch.peerWindow))
		if ch.peerMax > 0 && k > int(ch.peerMax) {
			k = int(ch.peerMax)
		}
		ch.peerWindow -= uint32(k)
		ch.mu.Unlock()

		var m *builder
		if w.stderr {
			m = msg(msgChannelExtData).uint32(ch.peer).uint32(1).bytes(p[:k])
		} else {
			m = msg(msgChannelData).uint32(ch.peer).bytes(p[:k])
		}
		if err := ch.c.t.writePacket(m.b); err != nil {
			return n, err
		}
		p, n = p[k:], n+k
	}
	return n, nil
}
