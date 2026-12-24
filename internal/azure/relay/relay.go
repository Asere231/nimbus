// Package relay is the meeting point of Azure Relay Hybrid Connections: it
// joins a sender, which connects a WebSocket or makes an HTTP request, to one
// of the listeners that wait on a control channel. Which connections there
// are and who may use them is the azure package's business.
//
// From Microsoft's "Azure Relay Hybrid Connections protocol guide" and from
// hyco-https 1.5.0 and hyco-ws (read 2026-12-23).
package relay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/ws"
)

const (
	// MaxListeners is "25 concurrent listeners for one Hybrid Connection".
	MaxListeners = 25
	// onChannel is the most a body on the control channel may have: "at most
	// 64 kB". A larger one goes over a WebSocket of its own.
	onChannel = 64 << 10
	maxBody   = ws.MaxMessage

	goingAway = 1001
	badToken  = 1008

	wasRemoved = "The Hybrid Connection path has been deleted or disabled."
)

// Relay is every hybrid connection with a listener, by resource id.
type Relay struct {
	mu      sync.Mutex
	m       map[string]*hybrid
	waiting map[string]*meeting // by key, those a listener has been told of

	acceptWait, answerWait time.Duration
}

type hybrid struct {
	listeners []*listener
	opening   int // those being upgraded
	turn      int
	joined    map[*ws.Conn]bool // the senders and listeners joined through it
	removed   bool
}

type listener struct {
	c    *ws.Conn
	base string // wss://host:port, as this listener reached Nimbus
	mu   sync.Mutex
	// calls are the requests it has not answered, by id.
	calls map[string]*meeting
	gone  chan struct{}
}

// meeting is one sender waiting for its listener.
type meeting struct {
	id, conn string
	accept   bool
	arrived  chan *arrival // the listener's own connection for it
	answer   chan *Response
	over     chan struct{} // the sender has left
}

type arrival struct {
	c      *ws.Conn
	status int // a refusal
	why    string
}

func New() *Relay {
	return &Relay{m: map[string]*hybrid{}, waiting: map[string]*meeting{}, acceptWait: 30 * time.Second, answerWait: 60 * time.Second}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (r *Relay) hybrid(id string) *hybrid {
	k := strings.ToLower(id)
	h := r.m[k]
	if h == nil {
		h = &hybrid{joined: map[*ws.Conn]bool{}}
		r.m[k] = h
	}
	return h
}

// Listeners is how many a hybrid connection has.
func (r *Relay) Listeners(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h := r.m[strings.ToLower(id)]; h != nil {
		return len(h.listeners)
	}
	return 0
}

// Remove ends every connection of a hybrid connection, or of a namespace.
func (r *Relay) Remove(id string) {
	low := strings.ToLower(id)
	var end []*ws.Conn
	r.mu.Lock()
	for k, h := range r.m {
		if k != low && !strings.HasPrefix(k, low+"/") {
			continue
		}
		for _, l := range h.listeners {
			end = append(end, l.c)
		}
		for c := range h.joined {
			end = append(end, c)
		}
		h.removed = true
		delete(r.m, k)
	}
	r.mu.Unlock()
	for _, c := range end {
		c.CloseWith(goingAway, wasRemoved)
	}
}

func baseOf(r *http.Request) string {
	if r.TLS != nil {
		return "wss://" + r.Host
	}
	return "ws://" + r.Host
}

// ErrTooMany is a listener past the limit.
var ErrTooMany = fmt.Errorf("the hybrid connection has %d listeners, which is the most it may have", MaxListeners)

// Listen is a listener's control channel, until it closes. renew checks a new
// token and says when it ends; zero is never.
func (r *Relay) Listen(w http.ResponseWriter, req *http.Request, id string, until time.Time, renew func(token string) (time.Time, bool)) error {
	r.mu.Lock()
	h := r.hybrid(id)
	full := len(h.listeners)+h.opening >= MaxListeners
	if !full {
		h.opening++
	}
	r.mu.Unlock()
	if full {
		return ErrTooMany
	}
	c, err := ws.Accept(w, req, "")
	r.mu.Lock()
	h.opening--
	r.mu.Unlock()
	if err != nil {
		return err
	}
	l := &listener{c: c, base: baseOf(req), calls: map[string]*meeting{}, gone: make(chan struct{})}
	r.mu.Lock()
	h.listeners = append(h.listeners, l)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		for i, one := range h.listeners {
			if one == l {
				h.listeners = append(h.listeners[:i:i], h.listeners[i+1:]...)
				break
			}
		}
		r.mu.Unlock()
		close(l.gone) // now its senders hear: one that tries again must not find it
		c.CloseWith(1000, "")
	}()
	ends := make(chan time.Time, 1)
	ends <- until
	go func() {
		var timer <-chan time.Time
		ping := time.NewTicker(30 * time.Second)
		defer ping.Stop()
		for {
			select {
			case at := <-ends:
				timer = nil
				if !at.IsZero() {
					timer = time.After(time.Until(at))
				}
			case <-timer:
				c.CloseWith(badToken, "The security token has expired.")
				return
			case <-ping.C:
				_ = c.Ping()
			case <-l.gone:
				return
			}
		}
	}()
	in := &reader{c: c}
	for {
		m, err := in.next()
		if err != nil {
			return nil
		}
		if m.Renew != nil {
			at, ok := renew(m.Renew.Token)
			if !ok {
				c.CloseWith(badToken, "The renewed security token is not valid.")
				return nil
			}
			select {
			case ends <- at:
			case <-l.gone:
			}
		}
		if m.Response != nil {
			l.mu.Lock()
			call := l.calls[m.Response.RequestID]
			delete(l.calls, m.Response.RequestID)
			l.mu.Unlock()
			if call != nil {
				call.answered(m.Response)
			}
		}
	}
}

// reader reads JSON messages, each with the body that may follow it.
type reader struct{ c *ws.Conn }

type message struct {
	Renew *struct {
		Token string `json:"token"`
	} `json:"renewToken"`
	Response *Response `json:"response"`
}

// Response is a listener's answer to an HTTP request.
type Response struct {
	RequestID   string         `json:"requestId"`
	StatusCode  any            `json:"statusCode"` // a number, or one in a string
	Description string         `json:"statusDescription"`
	Headers     map[string]any `json:"responseHeaders"`
	HasBody     bool           `json:"body"`
	Body        []byte         `json:"-"`
}

// Status is the answer's code. One that is not an HTTP status, or one of the
// two only the relay gives, is a 500.
func (p *Response) Status() int {
	n, _ := strconv.Atoi(fmt.Sprint(p.StatusCode))
	if n < 200 || n > 999 || n == 502 || n == 504 {
		return 500
	}
	return n
}

func (r *reader) next() (message, error) {
	for {
		kind, data, err := r.c.Read()
		if err != nil {
			return message{}, err
		}
		var m message
		if kind != ws.Text || json.Unmarshal(data, &m) != nil {
			continue // nothing the protocol knows
		}
		if m.Response != nil && m.Response.HasBody {
			if _, m.Response.Body, err = r.c.Read(); err != nil {
				return message{}, err
			}
		}
		return m, nil
	}
}

// ErrNoListener is what a sender finds when nobody listens.
var ErrNoListener = errors.New("there are no listeners connected for the endpoint")

// ErrTimeout is a listener that did not answer in time.
var ErrTimeout = errors.New("the request was routed to a listener, which did not answer in time")

// choose picks the next listener and opens a meeting with it.
func (r *Relay) choose(id string, accept bool, traceID string) (*listener, *meeting, string) {
	if traceID == "" {
		traceID = newID()
	}
	key := newID()
	m := &meeting{id: traceID, conn: strings.ToLower(id), accept: accept, arrived: make(chan *arrival), answer: make(chan *Response, 1), over: make(chan struct{})}
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.m[m.conn]
	if h == nil || len(h.listeners) == 0 {
		return nil, nil, ""
	}
	l := h.listeners[h.turn%len(h.listeners)]
	h.turn++
	r.waiting[key] = m
	return l, m, key
}

// leave ends a meeting from the sender's side.
func (r *Relay) leave(m *meeting, key string) {
	r.mu.Lock()
	delete(r.waiting, key)
	r.mu.Unlock()
	close(m.over)
}

// reach gives a sender what its listener brought, or says that it has left.
func (m *meeting) reach(a *arrival) bool {
	select {
	case m.arrived <- a:
		return true
	case <-m.over:
		return false
	}
}

// answered keeps the first answer to a request.
func (m *meeting) answered(p *Response) {
	select {
	case m.answer <- p:
	default:
	}
}

// address is where a listener meets a sender. path is the hybrid connection's
// with the sender's suffix, query the sender's own.
func (l *listener) address(action, path, query, traceID, key string) string {
	q := url.Values{"sb-hc-action": {action}, "sb-hc-id": {traceID}, "sb-hc-rendezvous": {key}}.Encode()
	if query != "" {
		q = query + "&" + q
	}
	return l.base + "/$hc/" + path + "?" + q
}

func (l *listener) tell(v any, body []byte) error {
	raw, _ := json.Marshal(v)
	l.mu.Lock() // a body is the message after its request
	defer l.mu.Unlock()
	return writeWithBody(l.c, raw, body)
}

func writeWithBody(c *ws.Conn, raw, body []byte) error {
	if err := c.Write(ws.Text, raw); err != nil || len(body) == 0 {
		return err
	}
	return c.Write(ws.Binary, body)
}

// OwnQuery is a query without the relay's parameters, as it was written.
func OwnQuery(raw string) string {
	var keep []string
	for _, kv := range strings.Split(raw, "&") {
		if kv != "" && !strings.HasPrefix(strings.ToLower(kv), "sb-hc-") {
			keep = append(keep, kv)
		}
	}
	return strings.Join(keep, "&")
}

// headersOf are the sender's, but for those in drop (lower case).
func headersOf(h http.Header, drop ...string) map[string]string {
	out := map[string]string{}
next:
	for k, v := range h {
		for _, d := range drop {
			if strings.EqualFold(k, d) {
				continue next
			}
		}
		out[k] = strings.Join(v, ", ")
	}
	return out
}

// ofTheConnection are the headers of RFC 7230, which belong to one hop.
var ofTheConnection = []string{"Connection", "Content-Length", "Host", "TE", "Trailer", "Transfer-Encoding", "Upgrade", "Close", "Keep-Alive"}

// Connect joins a sender's WebSocket to a listener. An error means nothing has
// been answered.
func (r *Relay) Connect(w http.ResponseWriter, req *http.Request, id, path string) error {
	l, m, key := r.choose(id, true, req.URL.Query().Get("sb-hc-id"))
	if l == nil {
		return ErrNoListener
	}
	defer r.leave(m, key)
	// No extension is passed on, since Nimbus would have to undo it.
	heads := headersOf(req.Header, "Sec-WebSocket-Extensions", "ServiceBusAuthorization")
	heads["Host"] = req.Host
	if err := l.tell(map[string]any{"accept": map[string]any{
		"address": l.address("accept", path, OwnQuery(req.URL.RawQuery), m.id, key), "id": m.id, "connectHeaders": heads}}, nil); err != nil {
		return ErrNoListener
	}
	var a *arrival
	select {
	case a = <-m.arrived:
	case <-time.After(r.acceptWait):
		return ErrTimeout
	case <-l.gone:
		return ErrNoListener
	case <-req.Context().Done():
		return req.Context().Err()
	}
	if a.c == nil {
		http.Error(w, a.why, a.status)
		return nil
	}
	c, err := ws.Accept(w, req, a.c.Request.Header.Get("Sec-WebSocket-Protocol"))
	if err != nil {
		a.c.CloseWith(goingAway, "The sender client shut down the connection.")
		return err
	}
	r.mu.Lock()
	h := r.hybrid(id)
	h.joined[c], h.joined[a.c] = true, true
	r.mu.Unlock()
	done := make(chan struct{})
	// A connection that was cut says nothing, so the other is told why: closing
	// one end of a removed hybrid connection cuts it for the copying as well.
	cut := func(code int) func() (int, string) {
		return func() (int, string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if h.removed {
				return goingAway, wasRemoved
			}
			return code, ""
		}
	}
	go func() { pass(c, a.c, cut(goingAway)); close(done) }()
	pass(a.c, c, cut(1000))
	<-done
	r.mu.Lock()
	delete(h.joined, c)
	delete(h.joined, a.c)
	r.mu.Unlock()
	return nil
}

// pass carries messages from one connection to another until the first ends,
// and ends the other with the code it ended with, or what cut says when it was
// cut.
func pass(from, to *ws.Conn, cut func() (int, string)) {
	var c *ws.Closed
	for {
		kind, data, err := from.Read()
		if err != nil {
			errors.As(err, &c)
			break
		}
		if to.Write(kind, data) != nil {
			break
		}
	}
	if c != nil {
		to.CloseWith(c.Code, c.Reason)
		return
	}
	to.CloseWith(cut())
}
