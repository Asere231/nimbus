package mqtt

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/journal"
)

// Client is who a connection is. Name is the authentication name, which owns
// sessions; Token marks one that proved itself with a token, whose rights are
// roles and not bindings.
type Client struct {
	Name  string    `json:"name"`
	Token bool      `json:"token,omitempty"`
	Until time.Time `json:"until,omitempty"` // when its proof ends, zero for never
}

func (c Client) owns(o Client) bool { return strings.EqualFold(c.Name, o.Name) && c.Token == o.Token }

// Settings are the namespace's.
type Settings struct {
	MaxSessions int           // of one client
	MaxExpiry   time.Duration // how long a session may outlive its connection
}

// Policy decides who may do what, and hears of what happens. It is never
// called with the broker's lock held.
type Policy interface {
	Settings() Settings
	Authenticate(*Login) (Client, *Fault)
	// Valid is asked again of a connected client when the rules change.
	Valid(Client) bool
	MayPublish(c Client, topic string) bool
	MaySubscribe(c Client, filter string) bool
	// Published hears of each message a client sent and the broker took.
	Published(c Client, m *Message)
	// Session hears of a session that connected, or disconnected for a reason.
	Session(c Client, session string, sequence int, connected bool, reason string)
	// Refused hears of what was refused, for the activity feed.
	Refused(who, why string)
}

const (
	// queueMessages and queueBytes are the most a session that is not
	// connected may have waiting: "100 messages or 1 MB".
	queueMessages = 100
	queueBytes    = 1 << 20
	// onlineMessages is the most that waits for a client that is connected
	// and slow. Microsoft gives no number.
	onlineMessages = 10000
	// window is how many messages wait for a client's acknowledgment: the
	// service "will stop sending messages to the client after 16".
	window = 16

	maxRetained      = 64 << 10
	retainedMessages = 10000
)

type item struct {
	N      int64    `json:"n"`
	Msg    *Message `json:"msg"`
	QoS    byte     `json:"qos"`
	Retain bool     `json:"retain,omitempty"`
	SubIDs []int    `json:"subIds,omitempty"`
	id     uint16   // while it is sent and not acknowledged
	sent   bool
	dup    bool
}

type subscription struct {
	Filter    string `json:"filter"` // $share included
	QoS       byte   `json:"qos,omitempty"`
	NoLocal   bool   `json:"noLocal,omitempty"`
	AsWritten bool   `json:"asWritten,omitempty"` // retain as published
	ID        int    `json:"id,omitempty"`
}

type session struct {
	ID       string                   `json:"id"`
	Owner    Client                   `json:"owner"`
	Expiry   time.Duration            `json:"expiry"`
	Sequence int                      `json:"sequence"`
	Subs     map[string]*subscription `json:"subs,omitempty"`

	queue    []*item
	bytes    int
	nextN    int64
	nextID   uint16
	conn     *conn
	ends     *time.Timer
	will     *time.Timer
	sendWill func()
}

func (s *session) kept() bool { return s.Expiry > 0 }

// change is one line of a broker's journal.
type change struct {
	Session  *session `json:"session,omitempty"`
	Of       string   `json:"of,omitempty"` // a session's id, for the ones below
	Gone     bool     `json:"gone,omitempty"`
	Put      *item    `json:"put,omitempty"`
	Done     int64    `json:"done,omitempty"`
	Retain   *Message `json:"retain,omitempty"`
	Unretain string   `json:"unretain,omitempty"`
}

// Broker is one namespace's.
type Broker struct {
	policy   Policy
	mu       sync.Mutex
	sessions map[string]*session
	retained map[string]*Message
	turns    map[string]int // shared subscriptions
	log      *journal.File
	closed   bool
	now      func() time.Time
}

// New reads what a broker kept in path; "" keeps it in memory.
func New(path string, p Policy) *Broker {
	b := &Broker{policy: p, sessions: map[string]*session{}, retained: map[string]*Message{}, turns: map[string]int{}, now: time.Now}
	if path == "" {
		return b
	}
	b.log = journal.Open(filepath.Clean(path), b.load)
	for _, s := range b.sessions { // nobody is connected yet
		b.endLater(s)
	}
	return b
}

func (b *Broker) load(line []byte) {
	var c change
	if json.Unmarshal(line, &c) != nil {
		return
	}
	s := b.sessions[c.Of]
	switch {
	case c.Session != nil:
		if old := b.sessions[c.Session.ID]; old != nil {
			c.Session.queue, c.Session.bytes, c.Session.nextN = old.queue, old.bytes, old.nextN
		}
		if c.Session.Subs == nil {
			c.Session.Subs = map[string]*subscription{}
		}
		b.sessions[c.Session.ID] = c.Session
	case c.Retain != nil:
		b.retained[c.Retain.Topic] = c.Retain
	case c.Unretain != "":
		delete(b.retained, c.Unretain)
	case s == nil:
	case c.Gone:
		delete(b.sessions, c.Of)
	case c.Put != nil && c.Put.Msg != nil:
		c.Put.dup = true // it may have been sent before
		s.queue = append(s.queue, c.Put)
		s.bytes += c.Put.Msg.Size()
		s.nextN = c.Put.N
	case c.Done != 0:
		s.drop(func(i *item) bool { return i.N == c.Done })
	}
}

func (s *session) drop(is func(*item) bool) *item {
	for i, one := range s.queue {
		if is(one) {
			s.queue = append(s.queue[:i:i], s.queue[i+1:]...)
			s.bytes -= one.Msg.Size()
			return one
		}
	}
	return nil
}

func (b *Broker) save(c ...any) {
	if b.closed {
		return // or a file that was removed would be made again
	}
	b.log.Add(c...)
	live := len(b.retained) + len(b.sessions)
	for _, s := range b.sessions {
		live += len(s.queue)
	}
	if !b.log.Stale(live) {
		return
	}
	var all []any
	for _, m := range b.retained {
		all = append(all, change{Retain: m})
	}
	for id, s := range b.sessions {
		if !s.kept() {
			continue
		}
		all = append(all, change{Session: s})
		for _, i := range s.queue {
			if i.QoS > 0 {
				all = append(all, change{Of: id, Put: i})
			}
		}
	}
	b.log.Rewrite(all...)
}

// end forgets a session. Its will, when one waits, is sent now.
func (b *Broker) end(s *session) {
	if b.sessions[s.ID] != s {
		return
	}
	delete(b.sessions, s.ID)
	if s.ends != nil {
		s.ends.Stop()
	}
	if s.will != nil && s.will.Stop() {
		go s.sendWill()
	}
	if s.kept() {
		b.save(change{Of: s.ID, Gone: true})
	}
}

func (b *Broker) endLater(s *session) {
	s.ends = time.AfterFunc(s.Expiry, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if s.conn == nil && !b.closed {
			b.end(s)
		}
	})
}

// Close ends every connection. What is kept stays kept.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	var conns []*conn
	for _, s := range b.sessions {
		if s.conn != nil {
			conns = append(conns, s.conn)
		}
		if s.ends != nil {
			s.ends.Stop()
		}
		if s.will != nil {
			s.will.Stop()
		}
	}
	b.mu.Unlock()
	for _, c := range conns {
		c.end(&Fault{Code: ShuttingDown, Text: "the broker is closing", Kind: "ServerInitiatedDisconnect"})
	}
	b.mu.Lock()
	b.log.Close()
	b.mu.Unlock()
}

// Remove forgets everything, with its file.
func (b *Broker) Remove() {
	b.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.log.Remove()
}

// begin gives a connection its session: the one it had, when it is still there
// and not refused, or a new one.
func (b *Broker) begin(c *conn, p *connect, set Settings, expiry time.Duration) (resumed bool, f *Fault) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		old := b.sessions[p.clientID]
		if b.closed {
			return false, fault(ShuttingDown, "the broker is closing")
		}
		if old == nil {
			n := 0
			for _, s := range b.sessions {
				if s.Owner.owns(c.client) {
					n++
				}
			}
			if n >= set.MaxSessions {
				return false, &Fault{Code: QuotaExceeded, Text: fmt.Sprintf("%s has %d session(s), the most a client of this namespace may have (maximumClientSessionsPerAuthenticationName)", c.client.Name, n), Kind: "QuotaExceeded"}
			}
			break
		}
		if !old.Owner.owns(c.client) {
			return false, fault(NotAuthorized, "the session %s belongs to another client until it expires", p.clientID)
		}
		before := old.conn
		if before == nil {
			break
		}
		old.conn = nil
		b.mu.Unlock() // since ending it writes to it
		before.end(&Fault{Code: TakenOver, Text: "the session was taken over by a new connection", Kind: "SessionTakenOver"})
		b.mu.Lock() // and look again: a third may have come
	}
	s := b.sessions[p.clientID]
	if s != nil && p.clean {
		b.end(s)
		s = nil
	}
	if resumed = s != nil; !resumed {
		s = &session{ID: p.clientID, Subs: map[string]*subscription{}}
		b.sessions[s.ID] = s
	}
	if s.ends != nil {
		s.ends.Stop()
	}
	if s.will != nil { // it came back in time
		s.will.Stop()
		s.will = nil
	}
	for _, i := range s.queue { // what the connection before was sent and did not acknowledge
		i.dup, i.sent = i.dup || i.sent, false
	}
	had := s.kept()
	s.Owner, s.Expiry, s.conn = c.client, expiry, c
	s.Sequence++
	c.session = s
	switch {
	case s.kept():
		b.save(change{Session: s})
		if !had {
			for _, i := range s.queue {
				b.save(change{Of: s.ID, Put: i})
			}
		}
	case had:
		b.save(change{Of: s.ID, Gone: true})
	}
	return resumed, nil
}

// left is a connection that has ended. Its session waits, or ends with it.
func (b *Broker) left(c *conn, will func(), delay time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := c.session
	if s == nil || b.closed {
		return
	}
	mine := s.conn == c
	if will != nil && (mine || s.conn == nil || delay == 0) { // or the client is back in time
		// "The effective will delay interval is the lesser of the provided
		// Will Delay Interval and the session expiry interval": the end of a
		// session sends a will that still waits.
		if delay > 0 && b.sessions[s.ID] == s {
			s.sendWill, s.will = will, time.AfterFunc(delay, will)
		} else {
			go will()
		}
	}
	if !mine {
		return // the session has another connection, or is about to
	}
	s.conn = nil
	if !s.kept() {
		b.end(s)
		return
	}
	for i := 0; i < len(s.queue); {
		one := s.queue[i]
		if one.QoS == 0 {
			s.drop(func(x *item) bool { return x == one })
			continue
		}
		one.dup, one.sent = one.dup || one.sent, false
		i++
	}
	b.save(change{Session: s}) // whose expiry its DISCONNECT may have changed
	if s.over() {
		b.end(s)
		go b.policy.Refused(s.ID, "the session ended: more than 100 messages or 1 MB waited for it when its client left")
		return
	}
	b.endLater(s)
}

func (s *session) over() bool { return len(s.queue) > queueMessages || s.bytes > queueBytes }

// put queues a message for a session. It answers what ends when the queue is
// full.
func (b *Broker) put(s *session, m *Message, qos byte, retain bool, ids []int) (full *conn) {
	if qos == 0 && s.conn == nil {
		return nil
	}
	if s.conn != nil && len(s.queue) >= onlineMessages {
		if qos == 0 {
			return nil
		}
		c := s.conn
		s.conn = nil
		b.end(s)
		return c
	}
	s.nextN++
	i := &item{N: s.nextN, Msg: m, QoS: qos, Retain: retain, SubIDs: ids}
	s.queue = append(s.queue, i)
	s.bytes += m.Size()
	if s.conn == nil {
		if s.over() { // "After the queue reaches its limit … the session is terminated"
			b.end(s)
			go b.policy.Refused(s.ID, "the session ended: more than 100 messages or 1 MB waited for it")
			return nil
		}
	} else {
		s.conn.kick()
	}
	if qos > 0 && s.kept() {
		b.save(change{Of: s.ID, Put: i})
	}
	return nil
}
