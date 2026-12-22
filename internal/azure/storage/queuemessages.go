package storage

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The messages of a queue: Put, Get, Peek, Update, Delete and Clear. The
// limits are from Microsoft's page for each operation, read 2026-12-22. Until
// that day none was checked and Update Message was not served.

const (
	maxMessageText = 64 << 10 // "A message ... can be up to 64 KiB in size"
	maxMessageBody = 1 << 20  // XML can escape each character of the text
	maxVisibility  = 7 * 24 * 60 * 60
	maxMessages    = 32
	noExpiry       = -1 // messagettl=-1: "the message doesn't expire"

	// Forever is Put's ttl for a message that never expires.
	Forever = time.Duration(math.MaxInt64)
)

// endOfTime is the expiry Azure reports for such a message.
var endOfTime = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

// QueueMessagesList is the wire shape for both put and get responses.
type queueMessagesList struct {
	XMLName  xml.Name           `xml:"QueueMessagesList"`
	Messages []queueMessageItem `xml:"QueueMessage"`
}

type queueMessageItem struct {
	MessageID       string `xml:"MessageId"`
	InsertionTime   string `xml:"InsertionTime"`
	ExpirationTime  string `xml:"ExpirationTime"`
	PopReceipt      string `xml:"PopReceipt,omitempty"`
	TimeNextVisible string `xml:"TimeNextVisible,omitempty"`
	DequeueCount    int    `xml:"DequeueCount,omitempty"`
	MessageText     string `xml:"MessageText,omitempty"`
}

type putMessageRequest struct {
	XMLName     xml.Name `xml:"QueueMessage"`
	MessageText string   `xml:"MessageText"`
}

func (h *Handler) messageOp(w http.ResponseWriter, r *http.Request, a *Account, queueName, rest string) string {
	q := a.Queue(queueName)
	if q == nil {
		queueNotFound(w)
		return ""
	}
	// rest is "messages" or "messages/{messageid}".
	head, messageID := splitBlobPath(rest)
	if !strings.EqualFold(head, "messages") {
		WriteError(w, 400, "InvalidUri", "The request URI is not valid.")
		return "queue: unexpected path segment " + head
	}
	query := r.URL.Query()

	switch {
	case r.Method == http.MethodPost:
		return h.putMessage(w, r, a, q)
	case r.Method == http.MethodGet:
		return h.getMessages(w, a, q, query)
	case r.Method == http.MethodPut && messageID != "":
		return h.updateMessage(w, r, a, q, messageID)
	case r.Method == http.MethodDelete:
		if messageID == "" {
			q.Clear()
		} else if !q.Delete(messageID, query.Get("popreceipt")) {
			messageNotFound(w)
			return ""
		}
		h.store.SaveQueues(a)
		setCommonHeaders(w)
		w.WriteHeader(204)
		return ""
	}
	WriteError(w, 400, "InvalidUri", "Unsupported message operation.")
	return "queue: unsupported message op " + r.Method
}

func (h *Handler) putMessage(w http.ResponseWriter, r *http.Request, a *Account, q *Queue) string {
	query := r.URL.Query()
	ttl, ok := secondsParam(w, query, "messagettl", maxVisibility, noExpiry, math.MaxInt32)
	if !ok {
		return ""
	}
	delay, ok := secondsParam(w, query, "visibilitytimeout", 0, 0, maxVisibility)
	if !ok {
		return ""
	}
	// "The visibility timeout of a message can't be set to a value later than
	// the expiry time", and it "should be ... less than the time-to-live".
	if ttl == 0 || ttl != noExpiry && delay >= ttl {
		outOfRange(w)
		return ""
	}
	text, ok := readMessage(w, r)
	if !ok {
		return ""
	}
	life := time.Duration(ttl) * time.Second
	if ttl == noExpiry {
		life = Forever
	}
	m := q.Put(text, life, time.Duration(delay)*time.Second)
	h.store.SaveQueues(a)
	writeXML(w, 201, queueMessagesList{Messages: []queueMessageItem{{
		MessageID:       m.ID,
		InsertionTime:   httpTime(m.Inserted),
		ExpirationTime:  httpTime(m.Expires),
		PopReceipt:      m.PopReceipt,
		TimeNextVisible: httpTime(m.Visible),
	}}})
	return ""
}

func (h *Handler) getMessages(w http.ResponseWriter, a *Account, q *Queue, query url.Values) string {
	n, ok := secondsParam(w, query, "numofmessages", 1, 1, maxMessages)
	if !ok {
		return ""
	}
	// A get hides for at least a second; only an update may ask for zero.
	vis, ok := secondsParam(w, query, "visibilitytimeout", 30, 1, maxVisibility)
	if !ok {
		return ""
	}
	peek := strings.EqualFold(query.Get("peekonly"), "true")
	out := queueMessagesList{}
	got := q.Get(n, time.Duration(vis)*time.Second, peek)
	if len(got) > 0 && !peek { // hidden now, and dequeued once more
		h.store.SaveQueues(a)
	}
	for _, m := range got {
		item := queueMessageItem{
			MessageID:      m.ID,
			InsertionTime:  httpTime(m.Inserted),
			ExpirationTime: httpTime(m.Expires),
			DequeueCount:   m.DequeueCount,
			MessageText:    m.Text,
		}
		if !peek {
			item.PopReceipt = m.PopReceipt
			item.TimeNextVisible = httpTime(m.Visible)
		}
		out.Messages = append(out.Messages, item)
	}
	writeXML(w, 200, out)
	return ""
}

// updateMessage gives a message a new visibility timeout and, when the
// request has a body, a new text. It is how a slow consumer keeps a message
// hidden and how one leaves a note of its progress in it. The receipt in the
// request is spent and the answer carries the next one.
func (h *Handler) updateMessage(w http.ResponseWriter, r *http.Request, a *Account, q *Queue, id string) string {
	query := r.URL.Query()
	for _, name := range []string{"popreceipt", "visibilitytimeout"} {
		if query.Get(name) == "" {
			WriteError(w, 400, "MissingRequiredQueryParameter", "Update Message needs "+name+".")
			return ""
		}
	}
	vis, ok := secondsParam(w, query, "visibilitytimeout", 0, 0, maxVisibility)
	if !ok {
		return ""
	}
	var text *string
	if r.ContentLength != 0 {
		t, ok := readMessage(w, r)
		if !ok {
			return ""
		}
		text = &t
	}
	m, found, inTime := q.Update(id, query.Get("popreceipt"), text, time.Duration(vis)*time.Second)
	switch {
	case !found:
		messageNotFound(w)
		return ""
	case !inTime:
		outOfRange(w)
		return ""
	}
	h.store.SaveQueues(a)
	w.Header().Set("x-ms-popreceipt", m.PopReceipt)
	w.Header().Set("x-ms-time-next-visible", httpTime(m.Visible))
	setCommonHeaders(w)
	w.WriteHeader(204)
	return ""
}

// Update changes a message whose pop receipt is the one last handed out. A
// nil text leaves the text alone. inTime is false, and nothing is changed,
// when the message would stay hidden past its own expiry.
func (q *Queue) Update(id, popReceipt string, text *string, visibility time.Duration) (m QueueMessage, found, inTime bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()
	for _, m := range q.messages {
		if m.ID != id || m.PopReceipt != popReceipt {
			continue
		}
		next := time.Now().UTC().Add(visibility)
		if next.After(m.Expires) {
			return QueueMessage{}, true, false
		}
		if text != nil {
			m.Text = *text
		}
		m.Visible, m.PopReceipt = next, newRequestID()
		return *m, true, true
	}
	return QueueMessage{}, false, false
}

// readMessage reads the text of a Put or an Update. When ok is false the
// refusal has been answered.
func readMessage(w http.ResponseWriter, r *http.Request) (text string, ok bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxMessageBody+1))
	var req putMessageRequest
	if err == nil && len(raw) <= maxMessageBody {
		err = xml.NewDecoder(bytes.NewReader(raw)).Decode(&req)
	}
	if len(raw) > maxMessageBody || len(req.MessageText) > maxMessageText {
		WriteError(w, 400, "MessageTooLarge", "The message exceeds the maximum allowed size.")
		return "", false
	}
	if err != nil {
		WriteError(w, 400, "InvalidXmlDocument", "The message could not be parsed.")
		return "", false
	}
	return req.MessageText, true
}

// secondsParam reads a whole-number query parameter between low and high.
// When ok is false the refusal has been answered.
func secondsParam(w http.ResponseWriter, q url.Values, name string, def, low, high int) (n int, ok bool) {
	raw := q.Get(name)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		WriteError(w, 400, "InvalidQueryParameterValue", name+" must be a whole number; got "+strconv.Quote(raw)+".")
		return 0, false
	}
	if n < low || n > high {
		outOfRange(w)
		return 0, false
	}
	return n, true
}

func outOfRange(w http.ResponseWriter) {
	WriteError(w, 400, "OutOfRangeQueryParameterValue",
		"One of the query parameters specified in the request URI is outside the permissible range.")
}

func messageNotFound(w http.ResponseWriter) {
	WriteError(w, 404, "MessageNotFound",
		"The specified message does not exist, or the pop receipt is from an earlier dequeue.")
}
