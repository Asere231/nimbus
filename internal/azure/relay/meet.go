package relay

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/ws"
)

// ErrUnknownMeeting is a rendezvous address that is not, or no longer, one.
var ErrUnknownMeeting = errors.New("the rendezvous address has expired or was used already")

// Meet is a listener coming to the address it was given.
func (r *Relay) Meet(w http.ResponseWriter, req *http.Request) error {
	q := req.URL.Query()
	key := q.Get("sb-hc-rendezvous")
	r.mu.Lock()
	m := r.waiting[key]
	if m != nil && m.accept != (q.Get("sb-hc-action") == "accept") {
		m = nil
	}
	if m != nil {
		delete(r.waiting, key) // one connection each
	}
	r.mu.Unlock()
	if m == nil {
		return ErrUnknownMeeting
	}
	if code := q.Get("sb-hc-statusCode"); code != "" && m.accept {
		n, _ := strconv.Atoi(code)
		if n < 300 || n > 999 {
			n = 502
		}
		m.reach(&arrival{status: n, why: q.Get("sb-hc-statusDescription")})
		http.Error(w, "The sender has been refused, as asked.", http.StatusGone)
		return nil
	}
	proto := "" // the listener chose it, from what the sender offered
	if p := req.Header.Get("Sec-WebSocket-Protocol"); p != "" {
		proto = strings.TrimSpace(strings.Split(p, ",")[0])
		req.Header.Set("Sec-WebSocket-Protocol", proto)
	}
	c, err := ws.Accept(w, req, proto)
	if err != nil {
		m.reach(&arrival{status: 502, why: "The listener's connection failed."})
		return err
	}
	if !m.reach(&arrival{c: c}) {
		c.CloseWith(goingAway, "The sender client shut down the connection.")
	}
	return nil
}
