package relay

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/ws/wstest"
)

const id = "/ns/a/hybridConnections/h"

// serve is a relay with no proof asked of anybody.
func serve(t *testing.T) (*Relay, string) {
	r := New()
	r.acceptWait, r.answerWait = 300*time.Millisecond, 300*time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		var err error
		switch a := q.URL.Query().Get("sb-hc-action"); a {
		case "listen":
			err = r.Listen(w, q, id, time.Time{}, nil)
		case "connect":
			err = r.Connect(w, q, id, "h")
		case "":
			var p *Response
			if p, err = r.Do(id, Request{Method: q.Method, Target: q.URL.RequestURI(), Path: "h", Headers: q.Header, Body: q.Body, Host: "x"}, q.Context().Done()); err == nil {
				p.Write(w, "x")
			}
		default:
			err = r.Meet(w, q)
		}
		status := map[error]int{ErrNoListener: 502, ErrTimeout: 504, ErrTooMany: 403, ErrUnknownMeeting: 410}[err]
		if err != nil {
			if status == 0 {
				status = 400
			}
			http.Error(w, err.Error(), status)
		}
	}))
	t.Cleanup(srv.Close)
	return r, srv.Listener.Addr().String()
}

func listen(t *testing.T, r *Relay, addr string) *wstest.Conn {
	t.Helper()
	n := r.Listeners(id)
	c := wstest.Dial(t, addr, "ws://"+addr+"/?sb-hc-action=listen", nil)
	if !c.Open() {
		t.Fatalf("a listener: %d", c.Response.StatusCode)
	}
	for i := 0; r.Listeners(id) == n; i++ {
		if i > 500 {
			t.Fatal("the listener never counted")
		}
		time.Sleep(time.Millisecond)
	}
	return c
}

func get(t *testing.T, addr, path, body string) (int, string) {
	t.Helper()
	res, err := http.Post("http://"+addr+path, "text/plain", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b strings.Builder
	buf := make([]byte, 1<<16)
	for {
		n, err := res.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return res.StatusCode, b.String()
		}
	}
}

func TestAListenerThatDoesNotAnswer(t *testing.T) {
	r, addr := serve(t)
	if code, _ := get(t, addr, "/h", ""); code != 502 {
		t.Errorf("nobody listens: %d", code)
	}
	if c := wstest.Dial(t, addr, "ws://"+addr+"/?sb-hc-action=connect", nil); c.Response.StatusCode != 502 {
		t.Errorf("nobody listens, a WebSocket: %d", c.Response.StatusCode)
	}
	l := listen(t, r, addr)
	if code, _ := get(t, addr, "/h", ""); code != 504 {
		t.Errorf("no answer: %d", code)
	}
	first := l.JSON()["request"].(map[string]any)
	sender := make(chan int)
	go func() {
		sender <- wstest.Dial(t, addr, "ws://"+addr+"/?sb-hc-action=connect", nil).Response.StatusCode
	}()
	offered := l.JSON()["accept"].(map[string]any)
	if code := <-sender; code != 504 {
		t.Errorf("a sender nobody accepts: %d", code)
	}
	// Both addresses have ended with their senders, and a late answer is no
	// one's.
	for _, a := range []map[string]any{first, offered} {
		if c := wstest.Dial(t, addr, a["address"].(string), nil); c.Response.StatusCode != 410 {
			t.Errorf("a late rendezvous: %d", c.Response.StatusCode)
		}
	}
	l.Text(map[string]any{"response": map[string]any{"requestId": first["id"], "statusCode": 200}})
	done := make(chan int)
	go func() { code, _ := get(t, addr, "/h", ""); done <- code }()
	q := l.JSON()["request"].(map[string]any)
	l.Text("not json")
	l.Text(map[string]any{"response": map[string]any{"requestId": "somebody else's", "statusCode": 200}})
	l.Text(map[string]any{"response": map[string]any{"requestId": q["id"], "statusCode": "204"}})
	if code := <-done; code != 204 {
		t.Errorf("the next request: %d", code)
	}
	// A listener that goes takes its requests with it.
	go func() { code, _ := get(t, addr, "/h", ""); done <- code }()
	l.JSON()
	l.Close(1000)
	if code := <-done; code != 502 {
		t.Errorf("a listener that left: %d", code)
	}
	if n := r.Listeners(id); n != 0 {
		t.Errorf("%d listeners after it left", n)
	}
}

// A sender that is told its listener left may try again at once, and must not
// be given to that listener.
func TestAListenerIsOffTheListBeforeItsSendersHear(t *testing.T) {
	r, addr := serve(t)
	done := make(chan int)
	for i := range 300 {
		l := listen(t, r, addr)
		go func() { code, _ := get(t, addr, "/h", ""); done <- code }()
		l.JSON()
		l.Close(1000)
		if code := <-done; code != 502 {
			t.Fatalf("round %d: %d", i, code)
		}
		if n := r.Listeners(id); n != 0 {
			t.Fatalf("round %d: %d listeners after it left", i, n)
		}
	}
}

func TestListenersTakeTurns(t *testing.T) {
	r, addr := serve(t)
	seen := make(chan int, 10)
	for i := 0; i < 2; i++ {
		l := listen(t, r, addr)
		go func() {
			for {
				p, closed := l.Read()
				if closed != 0 {
					return
				}
				seen <- i
				id := strings.SplitN(strings.SplitN(string(p), `"id":"`, 2)[1], `"`, 2)[0]
				l.Text(`{"response":{"requestId":"` + id + `","statusCode":200}}`)
			}
		}()
	}
	n := [2]int{}
	for i := 0; i < 6; i++ {
		if code, _ := get(t, addr, "/h", ""); code != 200 {
			t.Fatal(code)
		}
		n[<-seen]++
	}
	if n != [2]int{3, 3} {
		t.Errorf("%v", n)
	}
	for r.Listeners(id) < MaxListeners {
		listen(t, r, addr)
	}
	if c := wstest.Dial(t, addr, "ws://"+addr+"/?sb-hc-action=listen", nil); c.Response.StatusCode != 403 {
		t.Errorf("one too many: %d", c.Response.StatusCode)
	}
}

func TestTheStatusOfAnAnswer(t *testing.T) {
	for in, want := range map[any]int{200.0: 200, "201": 201, 418.0: 418, nil: 500, 99.0: 500, 101.0: 500, 502.0: 500, 504.0: 500, "x": 500} {
		if got := (&Response{StatusCode: in}).Status(); got != want {
			t.Errorf("%v is %d, want %d", in, got, want)
		}
	}
	if q := OwnQuery("a=1&sb-hc-token=x&b=%20&SB-hc-id=3"); q != "a=1&b=%20" {
		t.Errorf("the sender's own query: %q", q)
	}
	if errors.Is(ErrNoListener, ErrTimeout) {
		t.Error("two faults are one")
	}
}

// Both ends learn that the hybrid connection was deleted, whichever of the two
// connections is closed first: closing one also ends the copying to the other,
// which used to tell that one of an ordinary close.
func TestADeleteIsToldToBothEnds(t *testing.T) {
	r, addr := serve(t)
	for i := 0; i < 40; i++ {
		l := listen(t, r, addr)
		open := make(chan *wstest.Conn, 1)
		go func() { open <- wstest.Dial(t, addr, "ws://"+addr+"/?sb-hc-action=connect", nil) }()
		mine := wstest.Dial(t, addr, l.JSON()["accept"].(map[string]any)["address"].(string), nil)
		c := <-open
		c.Text("x")
		mine.Read()
		r.Remove(id)
		for name, one := range map[string]*wstest.Conn{"sender": c, "accepted": mine} {
			if _, code := one.Read(); code != 1001 {
				t.Fatalf("round %d: the %s was told %d", i, name, code)
			}
		}
	}
}
