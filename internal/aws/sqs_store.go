package aws

import (
	"encoding/base64"
	"encoding/json"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// messageStore holds the messages of every queue: SQS's own, and the one
// Lambda keeps its asynchronous events in (lambda_async.go).
//
// The queue is a resource in core.Store and its messages are data beside it,
// the split S3 and DynamoDB already have.
type messageStore struct {
	mu     sync.Mutex
	queues map[string][]*sqsMessage
	dirty  map[string]bool
	// writeMu is held over a whole flush: see streamStore.writeMu.
	writeMu sync.Mutex
	dir     string // empty without --persist
	now     func() time.Time
	// arrived is closed and replaced at every send, which is what a long
	// poll waits on.
	arrived chan struct{}
}

type sqsMessage struct {
	ID         string         `json:"id"`
	Body       string         `json:"body"`
	Attributes map[string]any `json:"attributes,omitempty"`
	// System is MessageSystemAttributes, whose one name is AWSTraceHeader.
	System   map[string]any `json:"system,omitempty"`
	Sent     time.Time      `json:"sent"`
	Visible  time.Time      `json:"visible"`
	Receives int            `json:"receives"`
	First    time.Time      `json:"first"`
	// Failures and Refusals are Lambda's counts for an event: how often its
	// handler failed, and how often it could not be run.
	Failures int `json:"failures,omitempty"`
	Refusals int `json:"refusals,omitempty"`
	// Receipt is the newest one given out. Only it deletes.
	Receipt string `json:"receipt,omitempty"`
}

func newMessageStore(dataDir, kind string) *messageStore {
	m := &messageStore{queues: map[string][]*sqsMessage{}, dirty: map[string]bool{},
		now: time.Now, arrived: make(chan struct{})}
	if dataDir != "" {
		m.dir = filepath.Join(dataDir, kind)
	}
	return m
}

func newSQSMessage(body string, attributes, system map[string]any) *sqsMessage {
	return &sqsMessage{ID: uuidLike(), Body: body, Attributes: attributes, System: system}
}

func (m *messageStore) send(queue string, msg *sqsMessage, delay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg.Sent = m.now()
	msg.Visible = msg.Sent.Add(delay)
	m.put(queue, msg)
}

// put appends a message and wakes whoever is waiting. The lock is held.
func (m *messageStore) put(queue string, msg *sqsMessage) {
	m.queues[queue] = append(m.queues[queue], msg)
	m.dirty[queue] = true
	close(m.arrived)
	m.arrived = make(chan struct{})
}

// taking is how a receive is to be carried out.
type taking struct {
	max        int
	visibility time.Duration
	retention  time.Duration
	// deadQueue gets a message already received maxReceives times.
	deadQueue   string
	maxReceives int
}

// receive hands out up to max messages, hiding each for the visibility
// timeout. The messages are copies: the store's own change under its lock.
func (m *messageStore) receive(queue string, how taking) []sqsMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.expire(queue, how.retention, now)
	var out []sqsMessage
	var dead []*sqsMessage
	kept := make([]*sqsMessage, 0, len(m.queues[queue]))
	for _, msg := range m.queues[queue] {
		if len(out) == how.max || now.Before(msg.Visible) {
			kept = append(kept, msg)
			continue
		}
		if how.deadQueue != "" && msg.Receives >= how.maxReceives {
			// It keeps its id and the time it was first sent, which is also
			// what the other queue's retention counts from.
			msg.Receipt, msg.Receives, msg.First = "", 0, time.Time{}
			dead = append(dead, msg)
			m.dirty[queue] = true
			continue
		}
		msg.Receives++
		if msg.Receives == 1 {
			msg.First = now
		}
		msg.Visible = now.Add(how.visibility)
		msg.Receipt = receiptFor(queue, msg.ID)
		m.dirty[queue] = true
		out = append(out, *msg)
		kept = append(kept, msg)
	}
	m.queues[queue] = kept
	for _, msg := range dead {
		m.put(how.deadQueue, msg)
	}
	return out
}

// expire drops what is older than the queue keeps. The lock is held.
func (m *messageStore) expire(queue string, retention time.Duration, now time.Time) {
	if retention <= 0 {
		return
	}
	kept := m.queues[queue][:0:0]
	for _, msg := range m.queues[queue] {
		if now.Sub(msg.Sent) < retention {
			kept = append(kept, msg)
		}
	}
	if len(kept) != len(m.queues[queue]) {
		m.queues[queue] = kept
		m.dirty[queue] = true
	}
}

// withReceipt runs change on the message a receipt names, if it is the newest
// receipt for it, and removes the message when change says so.
func (m *messageStore) withReceipt(queue, receipt string, change func(msg *sqsMessage, now time.Time) (remove bool)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, msg := range m.queues[queue] {
		if msg.Receipt != receipt || receipt == "" {
			continue
		}
		if change(msg, m.now()) {
			m.queues[queue] = append(m.queues[queue][:i:i], m.queues[queue][i+1:]...)
		}
		m.dirty[queue] = true
		return true
	}
	return false
}

func (m *messageStore) remove(queue, receipt string) bool {
	return m.withReceipt(queue, receipt, func(*sqsMessage, time.Time) bool { return true })
}

// counts are the three approximate numbers a queue reports, which are exact
// here.
func (m *messageStore) counts(queue string, retention time.Duration) (visible, inFlight, delayed int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.expire(queue, retention, now)
	for _, msg := range m.queues[queue] {
		switch {
		case !now.Before(msg.Visible):
			visible++
		case msg.Receives == 0:
			delayed++
		default:
			inFlight++
		}
	}
	return visible, inFlight, delayed
}

func (m *messageStore) count(queue string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queues[queue])
}

func (m *messageStore) purge(queue string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queues[queue] = nil
	m.dirty[queue] = true
}

// drop forgets a queue and its file, so a queue made again under the name
// starts empty. It waits for a flush under way, which could otherwise write
// the file back.
func (m *messageStore) drop(queue string) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	delete(m.queues, queue)
	delete(m.dirty, queue)
	m.mu.Unlock()
	if m.dir != "" {
		_ = os.Remove(m.file(queue))
	}
}

// keepOnly forgets every queue that live does not know, and its file.
func (m *messageStore) keepOnly(live func(queue string) bool) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	files := map[string]bool{}
	maps.DeleteFunc(m.dirty, func(name string, _ bool) bool { return !live(name) })
	maps.DeleteFunc(m.queues, func(name string, _ []*sqsMessage) bool {
		files[filepath.Base(m.file(name))] = live(name)
		return !live(name)
	})
	m.mu.Unlock()
	datadir.KeepOnly(m.dir, files)
}

// waitFor is closed at the next send to any queue.
func (m *messageStore) waitFor() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.arrived
}

// --- receipts ---------------------------------------------------------------

// receiptFor is a new receipt handle. It names its queue, so one from
// another queue is an invalid handle rather than a message already gone.
func receiptFor(queue, id string) string {
	return base64.StdEncoding.EncodeToString([]byte(queue + "\n" + id + "\n" + uuidLike()))
}

func receiptIsFor(queue, receipt string) bool {
	raw, err := base64.StdEncoding.DecodeString(receipt)
	return err == nil && strings.HasPrefix(string(raw), queue+"\n") && strings.Count(string(raw), "\n") == 2
}

// --- on disk ----------------------------------------------------------------

const queueFileSuffix = ".queue%" // no encoded name ends in a bare %

func (m *messageStore) file(queue string) string {
	return filepath.Join(m.dir, fsname.EncodeFlat(queue)+queueFileSuffix)
}

func (m *messageStore) flush() {
	if m.dir == "" {
		return
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	work := map[string][]byte{}
	for queue := range m.dirty {
		if data, err := json.Marshal(m.queues[queue]); err == nil {
			work[queue] = data
		}
	}
	m.dirty = map[string]bool{}
	m.mu.Unlock()
	if len(work) == 0 {
		return
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		log.Printf("nimbus: could not save queue messages: %v", err)
		return
	}
	for queue, data := range work {
		path := m.file(queue)
		err := os.WriteFile(path+".tmp", data, 0o600)
		if err == nil {
			err = os.Rename(path+".tmp", path)
		}
		if err != nil {
			log.Printf("nimbus: could not save the messages of %s: %v", queue, err)
		}
	}
}

// load reads the queues that still exist. Called from New, before anything
// is served or flushed.
func (m *messageStore) load(exists func(queue string) bool) {
	if m.dir == "" {
		return
	}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	ignored := 0
	for _, e := range entries {
		path := filepath.Join(m.dir, e.Name())
		if strings.HasSuffix(e.Name(), ".tmp") {
			_ = os.Remove(path) // left by a process killed in the middle of a write
			continue
		}
		queue, ok := fsname.Decode(strings.TrimSuffix(e.Name(), queueFileSuffix))
		var messages []*sqsMessage
		data, err := os.ReadFile(path)
		if !ok || !strings.HasSuffix(e.Name(), queueFileSuffix) || !exists(queue) ||
			err != nil || json.Unmarshal(data, &messages) != nil {
			ignored++
			continue
		}
		m.queues[queue] = messages
	}
	datadir.ReportIgnored("queue messages", m.dir, ignored)
}
