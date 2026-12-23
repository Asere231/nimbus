package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Request is one HTTP request to a listener.
type Request struct {
	Method, Target string // the target is the path and the sender's own query
	Path           string // of the hybrid connection, for the address
	Headers        http.Header
	Body           io.Reader
	Host           string
}

// Do gives a request to a listener and waits for the answer.
func (r *Relay) Do(id string, q Request, gone <-chan struct{}) (*Response, error) {
	body := []byte(nil)
	if q.Body != nil {
		var err error
		if body, err = io.ReadAll(io.LimitReader(q.Body, maxBody+1)); err != nil {
			return nil, err
		}
		if len(body) > maxBody {
			return nil, fmt.Errorf("the request's body is larger than %d bytes, the most Nimbus relays", maxBody)
		}
	}
	l, m, key := r.choose(id, false, "")
	if l == nil {
		return nil, ErrNoListener
	}
	defer r.leave(m, key)
	_, query, _ := strings.Cut(q.Target, "?")
	address := l.address("request", q.Path, query, m.id, key)
	heads := headersOf(q.Headers, ofTheConnection...)
	via := "1.1 " + q.Host
	if v := heads["Via"]; v != "" {
		via = v + ", " + via
	}
	heads["Via"] = via
	full := map[string]any{"address": address, "id": m.id, "requestTarget": q.Target, "method": q.Method, "requestHeaders": heads, "body": len(body) > 0}
	raw, _ := json.Marshal(map[string]any{"request": full})
	large := len(raw)+len(body) > onChannel
	l.mu.Lock()
	l.calls[m.id] = m
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.calls, m.id)
		l.mu.Unlock()
	}()
	var err error
	if large {
		err = l.tell(map[string]any{"request": map[string]any{"address": address, "id": m.id}}, nil)
	} else {
		err = l.tell(json.RawMessage(raw), body)
	}
	if err != nil {
		return nil, ErrNoListener
	}
	timeout := time.After(r.answerWait)
	for {
		select {
		case p := <-m.answer:
			return p, nil
		case a := <-m.arrived:
			if a.c == nil {
				return nil, ErrNoListener
			}
			defer a.c.CloseWith(1000, "")
			if large && writeWithBody(a.c, raw, body) != nil {
				return nil, ErrNoListener
			}
			go func() {
				in := &reader{c: a.c}
				for {
					got, err := in.next()
					if err != nil {
						return
					}
					if got.Response != nil {
						m.answered(got.Response)
						return
					}
				}
			}()
		case <-timeout:
			return nil, ErrTimeout
		case <-gone:
			return nil, ErrTimeout
		case <-l.gone:
			return nil, ErrNoListener
		}
	}
}

// Write answers a sender with a listener's response.
func (p *Response) Write(w http.ResponseWriter, host string) {
	for k, v := range p.Headers {
		if skip(k) {
			continue
		}
		list, many := v.([]any)
		if !many {
			list = []any{v}
		}
		for _, one := range list {
			w.Header().Add(k, fmt.Sprint(one))
		}
	}
	w.Header().Add("Via", "1.1 "+host)
	w.WriteHeader(p.Status())
	_, _ = io.Copy(w, bytes.NewReader(p.Body))
}

func skip(header string) bool {
	for _, h := range ofTheConnection {
		if strings.EqualFold(h, header) {
			return true
		}
	}
	return false
}
