package storage

import (
	"encoding/xml"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The queue service. Unlike blob, messages are not addressed by name: a client
// GETs them off the queue, which makes them invisible for a while, and must
// DELETE each one with the pop receipt it was handed. If it does not, the
// message reappears when the visibility timeout lapses. That redelivery is the
// whole point of a queue, so it is emulated properly rather than stubbed.

// QueueMessage is one message and its visibility state.
type QueueMessage struct {
	ID           string
	Text         string // stored exactly as sent, usually base64
	Inserted     time.Time
	Expires      time.Time
	Visible      time.Time // not returned to a GET before this
	PopReceipt   string
	DequeueCount int
}

// Queue is a named message queue.
type Queue struct {
	Name     string
	Metadata map[string]string

	mu       sync.Mutex
	messages []*QueueMessage
	// policies are the queue's stored access policies, which Set Queue ACL
	// writes and a queue SAS names with si.
	policies []AccessPolicy
}

// --- queue operations on an account ----------------------------------------

func (a *Account) queueMap() map[string]*Queue {
	if a.queues == nil {
		a.queues = map[string]*Queue{}
	}
	return a.queues
}

// CreateQueue adds a queue. ok is false if one of that name already exists,
// which is an error only when its metadata differs (see createQueue).
func (a *Account) CreateQueue(name string, meta map[string]string) (*Queue, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if q, exists := a.queueMap()[strings.ToLower(name)]; exists {
		return q, false
	}
	q := &Queue{Name: name, Metadata: meta}
	a.queueMap()[strings.ToLower(name)] = q
	return q, true
}

// Queue returns a queue, or nil.
func (a *Account) Queue(name string) *Queue {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.queues[strings.ToLower(name)]
}

// DeleteQueue removes a queue and its messages.
func (a *Account) DeleteQueue(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := strings.ToLower(name)
	if _, ok := a.queueMap()[k]; !ok {
		return false
	}
	delete(a.queues, k)
	return true
}

// Queues lists queues by name.
func (a *Account) Queues() []*Queue {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]*Queue, 0, len(a.queues))
	for _, q := range a.queues {
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Meta and SetMetadata read and replace a queue's metadata, which ARM and the
// data plane share.
func (q *Queue) Meta() map[string]string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.Metadata
}

func (q *Queue) SetMetadata(m map[string]string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.Metadata = m
}

// Policies is a copy of the stored access policies.
func (q *Queue) Policies() []AccessPolicy {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]AccessPolicy(nil), q.policies...)
}

func (q *Queue) setPolicies(p []AccessPolicy) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.policies = append([]AccessPolicy(nil), p...)
}

func (q *Queue) policy(id string) (AccessPolicy, bool) {
	for _, p := range q.Policies() {
		if p.ID == id {
			return p, true
		}
	}
	return AccessPolicy{}, false
}

// --- message operations ----------------------------------------------------

// Put appends a message, and returns a copy of it: the next reader of the
// queue changes the one it holds.
func (q *Queue) Put(text string, ttl, delay time.Duration) QueueMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now().UTC()
	m := &QueueMessage{
		ID: newRequestID(), Text: text, Inserted: now,
		Expires: now.Add(ttl), Visible: now.Add(delay),
		PopReceipt: newRequestID(),
	}
	if ttl == Forever {
		m.Expires = endOfTime
	}
	q.messages = append(q.messages, m)
	return *m
}

// Get takes up to n visible messages off the queue and hides them for the
// visibility timeout, handing back copies with a fresh pop receipt for each.
func (q *Queue) Get(n int, visibility time.Duration, peek bool) []QueueMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()

	now := time.Now().UTC()
	out := []QueueMessage{}
	for _, m := range q.messages {
		if len(out) >= n {
			break
		}
		if m.Visible.After(now) {
			continue
		}
		if !peek {
			// A peek does not count as a dequeue and does not hide anything.
			m.DequeueCount++
			m.Visible = now.Add(visibility)
			m.PopReceipt = newRequestID()
		}
		out = append(out, *m)
	}
	return out
}

// Delete removes a message, but only if the pop receipt matches the one handed
// out by the last Get -- otherwise a slow consumer could delete a message that
// has already been redelivered to someone else.
func (q *Queue) Delete(id, popReceipt string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, m := range q.messages {
		if m.ID == id {
			if m.PopReceipt != popReceipt {
				return false
			}
			q.messages = append(q.messages[:i], q.messages[i+1:]...)
			return true
		}
	}
	return false
}

// Clear removes every message.
func (q *Queue) Clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.messages = nil
}

// Len reports how many messages are present, expired ones excluded.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()
	return len(q.messages)
}

// Counts are the messages a GET would find now, and those hidden from it: taken
// by somebody who has not deleted them yet, or put with a delay.
func (q *Queue) Counts(now time.Time) (visible, hidden int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()
	for _, m := range q.messages {
		if m.Visible.After(now) {
			hidden++
		} else {
			visible++
		}
	}
	return visible, hidden
}

func (q *Queue) expireLocked() {
	now := time.Now().UTC()
	kept := q.messages[:0]
	for _, m := range q.messages {
		if m.Expires.After(now) {
			kept = append(kept, m)
		}
	}
	q.messages = kept
}

// --- HTTP ------------------------------------------------------------------

func (h *Handler) serveQueue(w http.ResponseWriter, r *http.Request, a *Account) string {
	q := r.URL.Query()
	comp := q.Get("comp")
	name, rest := splitBlobPath(r.URL.Path) // same shape: /{queue}/messages/{id}

	switch {
	case name == "" && comp == "list":
		return h.listQueues(w, a, q)
	case name == "":
		WriteError(w, 400, "InvalidUri", "The request URI is not valid.")
		return "queue: unrecognised account-level request"
	case rest == "":
		return h.queueOp(w, r, a, name, comp)
	default:
		return h.messageOp(w, r, a, name, rest)
	}
}

type queueList struct {
	XMLName  xml.Name    `xml:"EnumerationResults"`
	Endpoint string      `xml:"ServiceEndpoint,attr"`
	Prefix   string      `xml:"Prefix,omitempty"`
	Marker   string      `xml:"Marker,omitempty"`
	Max      int         `xml:"MaxResults,omitempty"`
	Queues   []queueItem `xml:"Queues>Queue"`
	Next     string      `xml:"NextMarker"`
}

type queueItem struct {
	Name     string       `xml:"Name"`
	Metadata *metadataXML `xml:"Metadata,omitempty"`
}

// listQueues answers one page. The marker is the name of the queue the next
// page starts with, as Microsoft's own sample response shows it.
func (h *Handler) listQueues(w http.ResponseWriter, a *Account, q url.Values) string {
	size, ok := listMax(w, q.Get("maxresults"))
	if !ok {
		return ""
	}
	out := queueList{Endpoint: "https://" + a.Name + ".queue/", Prefix: q.Get("prefix"), Marker: q.Get("marker")}
	if q.Get("maxresults") != "" {
		out.Max = size
	}
	withMeta := includes(q["include"], "metadata")
	for _, queue := range a.Queues() {
		if !strings.HasPrefix(queue.Name, out.Prefix) || queue.Name < out.Marker {
			continue
		}
		if len(out.Queues) == size {
			out.Next = queue.Name
			break
		}
		item := queueItem{Name: queue.Name}
		if meta := queue.Meta(); withMeta && len(meta) > 0 {
			item.Metadata = &metadataXML{meta}
		}
		out.Queues = append(out.Queues, item)
	}
	writeXML(w, 200, out)
	return ""
}

func (h *Handler) queueOp(w http.ResponseWriter, r *http.Request, a *Account, name, comp string) string {
	if r.Method == http.MethodPut && comp == "" {
		return h.createQueue(w, r, a, name)
	}
	if r.Method == http.MethodDelete {
		if !a.DeleteQueue(name) {
			queueNotFound(w)
			return ""
		}
		h.store.SaveQueues(a)
		h.named(a, "queue", name, "delete")
		setCommonHeaders(w)
		w.WriteHeader(204)
		return ""
	}

	// Everything else is about a queue that is there. Until 2026-12-22 every
	// PUT was read as Create Queue, so Set Queue Metadata and Set Queue ACL
	// answered 204, changed nothing, and made the queue if it was missing.
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	put := r.Method == http.MethodPut
	if !read && !(put && (comp == "metadata" || comp == "acl")) {
		WriteError(w, 400, "InvalidUri", "Unsupported queue operation.")
		return "queue: unsupported op " + r.Method + " comp=" + comp
	}
	q := a.Queue(name)
	if q == nil {
		queueNotFound(w)
		return ""
	}
	switch {
	case comp == "acl" && read:
		writeXML(w, 200, policiesXML(q.Policies()))
		return ""
	case comp == "acl":
		pols, why := readPolicies(w, r, "queue")
		if why != "" {
			return "queue: set queue acl refused: " + why
		}
		q.setPolicies(pols)
		h.store.SaveQueues(a)
	case put:
		q.SetMetadata(metadataFrom(r.Header))
		h.store.SaveQueues(a)
		h.named(a, "queue", name, "metadata")
	default:
		setMetadata(w, q.Meta())
		w.Header().Set("x-ms-approximate-messages-count", strconv.Itoa(q.Len()))
		setCommonHeaders(w)
		w.WriteHeader(200)
		return ""
	}
	setCommonHeaders(w)
	w.WriteHeader(204)
	return ""
}

// queueName is Microsoft's rule: lower-case letters, digits and single
// dashes, with a letter or a digit at each end. The length, 3 to 63, is
// checked beside it.
var queueName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func (h *Handler) createQueue(w http.ResponseWriter, r *http.Request, a *Account, name string) string {
	if len(name) < 3 || len(name) > 63 || !queueName.MatchString(name) {
		WriteError(w, 400, "OutOfRangeInput", "One of the request inputs is out of range.")
		return "queue: bad name " + strconv.Quote(name)
	}
	meta := metadataFrom(r.Header)
	q, created := a.CreateQueue(name, meta)
	status := http.StatusNoContent
	switch {
	case created:
		h.store.SaveQueues(a)
		h.named(a, "queue", name, "create")
		status = http.StatusCreated
	case !sameMetadata(q.Meta(), meta):
		// "If the existing metadata doesn't match the metadata provided with
		// the Create Queue request, the operation fails."
		WriteError(w, 409, "QueueAlreadyExists", "The specified queue already exists.")
		return ""
	}
	setCommonHeaders(w)
	w.WriteHeader(status)
	return ""
}

// sameMetadata ignores the case of the names, which a header does not carry
// and ARM keeps.
func sameMetadata(a, b map[string]string) bool {
	lower := func(m map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			out[strings.ToLower(k)] = v
		}
		return out
	}
	return maps.Equal(lower(a), lower(b))
}

func queueNotFound(w http.ResponseWriter) {
	WriteError(w, 404, "QueueNotFound", "The specified queue does not exist.")
}
