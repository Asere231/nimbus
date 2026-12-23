package mqtt

import (
	"bufio"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// Login is what a client proves itself with.
type Login struct {
	Version      int
	Username     string
	HasUsername  bool
	Password     []byte
	Method       string // MQTT 5's authentication method
	Data         []byte
	Certificates []*x509.Certificate
	Remote       string
	Again        bool // a connected client renewing its proof
}

type conn struct {
	b       *Broker
	nc      net.Conn
	version byte
	login   Login
	client  Client
	session *session // set by begin

	wmu     sync.Mutex
	once    sync.Once
	wake    chan struct{}
	done    chan struct{}
	why     *Fault // set once, before done is closed
	most    int    // the client's maximum packet size, 0 for none
	window  int
	aliases map[uint16]string
	expiry  *time.Timer // of its token
}

const (
	helloWait = 20 * time.Second
	writeWait = 30 * time.Second
)

// Serve is one client's connection, until it ends. certs are those it showed
// in its TLS handshake.
func (b *Broker) Serve(ctx context.Context, nc net.Conn, certs []*x509.Certificate) {
	c := &conn{b: b, nc: nc, wake: make(chan struct{}, 1), done: make(chan struct{}), window: window, aliases: map[uint16]string{}}
	defer nc.Close()
	stop := context.AfterFunc(ctx, func() {
		c.end(&Fault{Code: ShuttingDown, Text: "the broker is closing", Kind: "ServerInitiatedDisconnect"})
	})
	defer stop()
	_ = nc.SetReadDeadline(time.Now().Add(helloWait))
	r := bufio.NewReader(nc)
	first, body, err := readPacket(r)
	if err != nil || first != tConnect<<4 {
		return // it is not a client of this protocol
	}
	p, f := readConnect(body, b.now())
	c.version = p.version
	if f == nil {
		f = c.hello(p, certs)
	}
	if f != nil {
		b.policy.Refused(p.clientID, f.Text)
		c.refuse(f)
		return
	}
	s := c.session
	b.policy.Session(c.client, s.ID, s.Sequence, true, "")
	go c.send()
	c.read(r, p.keepAlive)
	<-c.done
	if c.expiry != nil {
		c.expiry.Stop()
	}
	var will func()
	if p.will != nil && c.why.Code != Success {
		will = func() { c.sendWill(p) }
	}
	b.left(c, will, p.willDelay)
	kind := c.why.Kind
	if kind == "" {
		kind = "ClientError"
	}
	if kind != "ClientInitiatedDisconnect" && kind != "ConnectionLost" {
		b.policy.Refused(s.ID, c.why.Text)
	}
	b.policy.Session(c.client, s.ID, s.Sequence, false, kind)
}

func (c *conn) sendWill(p *connect) {
	m := *p.will
	m.At = c.b.now()
	if p.willExpiry > 0 {
		m.Expires = m.At.Add(p.willExpiry)
	}
	if !c.b.policy.MayPublish(c.client, m.Topic) {
		c.b.policy.Refused(c.client.Name, "its will was not sent: it may not publish to "+m.Topic)
		return
	}
	if c.b.Publish(&m, "") == nil {
		c.b.policy.Published(c.client, &m)
	}
}

// refuse answers a CONNECT with why it is not accepted.
func (c *conn) refuse(f *Fault) {
	w := (&writer{}).u8(0)
	if c.version == proto5 {
		w.u8(byte(f.Code)).properties(properties{why: f.Text})
	} else {
		code := byte(5) // not authorized
		switch f.Code {
		case BadVersion:
			code = 1
		case BadClientID:
			code = 2
		case ShuttingDown, QuotaExceeded:
			code = 3
		case BadCredentials:
			code = 4
		}
		w.u8(code)
	}
	_ = c.write(packet(tConnack<<4, w.b))
}

func (c *conn) hello(p *connect, certs []*x509.Certificate) *Fault {
	b := c.b
	if len(p.props.user) > 0 {
		return fault(NotSupported, "user properties on a CONNECT are not supported")
	}
	if p.will != nil && !Publishable(p.will.Topic) {
		return fault(BadTopic, "the will's topic %q is not one to publish to", p.will.Topic)
	}
	c.login = Login{Version: int(p.version), Username: p.username, HasUsername: p.hasUser, Password: p.password, Method: p.props.authMethod, Data: p.props.authData,
		Certificates: certs, Remote: c.nc.RemoteAddr().String()}
	var f *Fault
	if c.client, f = b.policy.Authenticate(&c.login); f != nil {
		return f
	}
	out := properties{oneQoS: true}
	if p.clientID == "" {
		if p.version != proto5 {
			return fault(BadClientID, "a client of MQTT 3.1.1 must give a client id: it is the name of its session")
		}
		p.clientID = newClientID()
		out.assignedID = p.clientID
	}
	set := b.policy.Settings()
	expiry := time.Duration(0)
	switch {
	case p.version != proto5 && !p.clean:
		expiry = set.MaxExpiry
	case p.props.sessionExpiry != nil:
		expiry = min(time.Duration(*p.props.sessionExpiry)*time.Second, set.MaxExpiry)
		if n := uint32(expiry / time.Second); n != *p.props.sessionExpiry {
			out.sessionExpiry = &n
		}
	}
	if p.keepAlive == 0 || p.keepAlive > maxKeepAlive {
		p.keepAlive = maxKeepAlive
		n := uint16(maxKeepAlive)
		out.keepAlive = &n
	}
	if p.props.receiveMax != nil {
		c.window = min(c.window, int(*p.props.receiveMax))
	}
	if p.props.maxSize != nil {
		c.most = int(*p.props.maxSize)
	}
	size, aliases := uint32(maxPacket), uint16(maxAliases)
	out.maxSize, out.aliasMax, out.authMethod = &size, &aliases, c.login.Method
	resumed, f := b.begin(c, p, set, expiry)
	if f != nil {
		return f
	}
	w := &writer{}
	if resumed {
		w.u8(1)
	} else {
		w.u8(0)
	}
	w.u8(0)
	if p.version == proto5 {
		w.properties(out)
	}
	_ = c.write(packet(tConnack<<4, w.b))
	c.expireWith(c.client.Until)
	return nil
}

func (c *conn) expireWith(until time.Time) {
	if c.expiry != nil {
		c.expiry.Stop()
	}
	if !until.IsZero() {
		c.expiry = time.AfterFunc(time.Until(until), func() {
			c.end(&Fault{Code: NotAuthorized, Text: "the client's token has expired", Kind: "ClientAuthenticationError"})
		})
	}
}

func (c *conn) write(p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.nc.SetWriteDeadline(time.Now().Add(writeWait))
	_, err := c.nc.Write(p)
	return err
}

func (c *conn) kick() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// end ends a connection, telling a client of MQTT 5 why. The first reason is
// the one that counts.
func (c *conn) end(f *Fault) {
	c.once.Do(func() {
		c.why = f
		if c.version == proto5 && f.Kind != "ClientInitiatedDisconnect" && !(f.Kind == "ConnectionLost" && f.Code == withWill) {
			_ = c.nc.SetWriteDeadline(time.Now().Add(time.Second)) // also for a write that is stuck
			_ = c.write(packet(tDisconnect<<4, (&writer{}).u8(byte(f.Code)).properties(properties{why: f.Text}).b))
		}
		close(c.done)
		_ = c.nc.Close()
	})
}

// send writes what waits for the client, as fast as it acknowledges.
func (c *conn) send() {
	for {
		p := c.next()
		if p == nil {
			select {
			case <-c.wake:
				continue
			case <-c.done:
				return
			}
		}
		if c.write(p) != nil {
			c.end(&Fault{Text: "the connection was lost", Code: withWill, Kind: "ConnectionLost"})
			return
		}
	}
}

func (c *conn) next() []byte {
	b, s := c.b, c.session
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.conn != c {
		return nil
	}
	waiting := 0
	for i := 0; i < len(s.queue); i++ {
		one := s.queue[i]
		if one.sent {
			waiting++
			continue
		}
		if one.QoS > 0 && waiting >= c.window {
			continue // flow control is for quality of service 1 only
		}
		drop := func() {
			s.drop(func(x *item) bool { return x == one })
			if one.QoS > 0 && s.kept() {
				b.save(change{Of: s.ID, Done: one.N})
			}
			i--
		}
		if one.Msg.gone(now) {
			drop()
			continue
		}
		if one.QoS > 0 && one.id == 0 {
			one.id = s.freeID()
		}
		p := publishPacket(c.version, one.Msg, one.QoS, one.Retain, one.dup, one.id, one.SubIDs, now)
		if c.most > 0 && len(p) > c.most {
			drop() // "act as if it had completed sending that message"
			continue
		}
		if one.QoS == 0 {
			drop()
		} else {
			one.sent = true
		}
		return p
	}
	return nil
}

func (s *session) freeID() uint16 {
	for {
		s.nextID++
		used := s.nextID == 0
		for _, i := range s.queue {
			used = used || i.id == s.nextID
		}
		if !used {
			return s.nextID
		}
	}
}

func (c *conn) read(r *bufio.Reader, keepAlive int) {
	for {
		_ = c.nc.SetReadDeadline(time.Now().Add(time.Duration(keepAlive) * 1500 * time.Millisecond))
		first, body, err := readPacket(r)
		var f *Fault
		switch {
		case errors.As(err, &f):
		case errors.Is(err, os.ErrDeadlineExceeded):
			f = &Fault{Code: KeepAliveTimeout, Text: "nothing came from the client in one and a half times its keep alive", Kind: "ConnectionLost"}
		case errors.Is(err, io.EOF), err != nil:
			f = &Fault{Code: withWill, Text: "the connection was lost", Kind: "ConnectionLost"}
		default:
			f = c.handle(first, body)
		}
		if f != nil {
			c.end(f)
			return
		}
	}
}
