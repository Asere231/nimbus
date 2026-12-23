// Package eventhubs keeps the events of Azure Event Hubs: for each hub a log
// per partition, read from any position as often as anybody likes, until an
// event is older than the hub's retention. What a hub is and who may use it is
// the azure package's business.
//
// From Microsoft's "Features and terminology in Azure Event Hubs", "Event
// Hubs quotas and limits" and "AMQP 1.0 protocol guide", and from
// azure-eventhub 5.15.1 (read 2026-12-23).
package eventhubs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
	"github.com/Asere231/nimbus/internal/journal"
)

// Settings are a hub's, read at each operation.
type Settings struct {
	Partitions int
	Retention  time.Duration
	// NoReceive says why the hub gives nothing now, "" when it does.
	NoReceive string
}

// maxReaders is how many receivers without an owner level one partition has in
// one consumer group: "5 concurrent readers on a partition per consumer group".
const maxReaders = 5

type event struct {
	Seq int64     `json:"seq"`
	At  time.Time `json:"at"`
	Raw []byte    `json:"raw"`
}

type partition struct {
	next    int64
	last    time.Time // of the newest event, kept when it has gone
	events  []event
	readers map[string]map[*Reader]bool // by consumer group
}

type hub struct {
	id     string
	parts  []*partition
	turn   int
	wake   chan struct{}
	log    *journal.File
	events int
}

// change is one line of a hub's journal.
type change struct {
	Hub  string    `json:"hub,omitempty"`
	Part int       `json:"part,omitempty"`
	Put  *event    `json:"put,omitempty"`
	Next int64     `json:"next,omitempty"` // with Last: where an emptied partition had got to
	Last time.Time `json:"last,omitempty"`
}

// Hubs is every hub there is.
type Hubs struct {
	mu       sync.Mutex
	m        map[string]*hub
	dir      string
	settings func(id string) (Settings, bool)
	now      func() time.Time
}

// New reads the hubs kept under dir; "" keeps them in memory only.
func New(dir string, settings func(id string) (Settings, bool)) *Hubs {
	h := &Hubs{m: map[string]*hub{}, dir: dir, settings: settings, now: time.Now}
	if dir == "" {
		return h
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	for _, f := range files {
		one := &hub{wake: make(chan struct{})}
		one.log = journal.Open(f, one.load)
		if one.id != "" {
			h.m[strings.ToLower(one.id)] = one
		}
	}
	return h
}

// Close lets go of the files. What is in them stays.
func (hs *Hubs) Close() {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	for _, h := range hs.m {
		h.log.Close()
	}
}

func (h *hub) part(i int) *partition {
	for len(h.parts) <= i {
		h.parts = append(h.parts, &partition{readers: map[string]map[*Reader]bool{}})
	}
	return h.parts[i]
}

func (h *hub) load(line []byte) {
	var c change
	if json.Unmarshal(line, &c) != nil || c.Part < 0 || c.Part > 2000 {
		return
	}
	switch p := h.part(c.Part); {
	case c.Hub != "":
		h.id = c.Hub
	case c.Put != nil:
		p.events = append(p.events, *c.Put)
		p.next, p.last = c.Put.Seq+1, c.Put.At
		h.events++
	default:
		p.next, p.last = c.Next, c.Last
	}
}

func (hs *Hubs) hubLocked(id string, n int) *hub {
	k := strings.ToLower(id)
	h := hs.m[k]
	if h == nil {
		h = &hub{id: id, wake: make(chan struct{})}
		if hs.dir != "" {
			sum := sha256.Sum256([]byte(k))
			h.log = journal.Open(filepath.Join(hs.dir, hex.EncodeToString(sum[:16])+".log"), func([]byte) {})
			h.log.Rewrite(change{Hub: id})
		}
		hs.m[k] = h
	}
	if n > 0 {
		h.part(n - 1)
	}
	return h
}

// trim drops what is older than the retention.
func (h *hub) trim(keep time.Duration, now time.Time) {
	gone := false
	for _, p := range h.parts {
		n := 0
		for n < len(p.events) && !p.events[n].At.Add(keep).After(now) {
			n++
		}
		if n > 0 {
			p.events = append([]event(nil), p.events[n:]...)
			h.events -= n
			gone = true
		}
	}
	if gone && h.log.Stale(h.events) {
		lines := []any{change{Hub: h.id}}
		for i, p := range h.parts {
			lines = append(lines, change{Part: i, Next: p.next, Last: p.last})
			for j := range p.events {
				lines = append(lines, change{Part: i, Put: &p.events[j]})
			}
		}
		h.log.Rewrite(lines...)
	}
}

func fault(condition, format string, args ...any) *amqp.Error {
	return &amqp.Error{Condition: condition, Description: fmt.Sprintf(format, args...)}
}

func (hs *Hubs) get(id string) (Settings, *amqp.Error) {
	set, ok := hs.settings(id)
	if !ok {
		return set, fault("amqp:not-found", "The messaging entity %s could not be found.", id)
	}
	return set, nil
}

const partitionKey = "x-opt-partition-key"

// Send adds events to one partition: the one named, or with -1 the one their
// partition key falls in, or without a key the next in turn. key is the
// batch's own, "" for the first event's.
func (hs *Hubs) Send(id string, part int, key string, list []*amqp.Message) *amqp.Error {
	set, aerr := hs.get(id)
	if aerr != nil {
		return aerr
	}
	now := hs.now().UTC().Truncate(time.Millisecond)
	hs.mu.Lock()
	defer hs.mu.Unlock()
	h := hs.hubLocked(id, set.Partitions)
	h.trim(set.Retention, now)
	if key == "" && len(list) > 0 {
		key = amqp.Text(list[0].MessageAnn.Get(partitionKey))
	}
	if part < 0 {
		if key != "" {
			f := fnv.New32a()
			_, _ = f.Write([]byte(key))
			part = int(f.Sum32() % uint32(set.Partitions))
		} else {
			part = h.turn % set.Partitions
			h.turn++
		}
	}
	p := h.part(part)
	var lines []any
	for _, m := range list {
		if key != "" && m.MessageAnn.Get(partitionKey) == nil {
			m.MessageAnn = m.MessageAnn.Set(amqp.Symbol(partitionKey), key)
		}
		e := event{Seq: p.next, At: now, Raw: m.Bytes()}
		p.next++
		p.last = now
		p.events = append(p.events, e)
		h.events++
		lines = append(lines, change{Part: part, Put: &e})
	}
	h.log.Add(lines...)
	close(h.wake)
	h.wake = make(chan struct{})
	return nil
}

// Info is what a client is told about a partition.
type Info struct {
	Begin, Last int64
	LastAt      time.Time
	Empty       bool
}

func (p *partition) info() Info {
	i := Info{Begin: p.next, Last: p.next - 1, LastAt: p.last, Empty: len(p.events) == 0}
	if !i.Empty {
		i.Begin = p.events[0].Seq
	}
	return i
}

func (hs *Hubs) Partition(id string, part int) (Info, *amqp.Error) {
	set, aerr := hs.get(id)
	if aerr != nil {
		return Info{}, aerr
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	h := hs.hubLocked(id, set.Partitions)
	h.trim(set.Retention, hs.now())
	return h.part(part).info(), nil
}

// Changed has whoever reads a hub look at its settings again.
func (hs *Hubs) Changed(id string) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if h := hs.m[strings.ToLower(id)]; h != nil {
		close(h.wake)
		h.wake = make(chan struct{})
	}
}

// RemoveUnder forgets a hub, or every hub of a namespace.
func (hs *Hubs) RemoveUnder(id string) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	low := strings.ToLower(id)
	for k, h := range hs.m {
		if k == low || strings.HasPrefix(k, low+"/") {
			close(h.wake)
			h.wake = make(chan struct{})
			h.log.Remove()
			delete(hs.m, k)
		}
	}
}

// Reader is one client's link on a partition. It is an amqp.Source.
type Reader struct {
	hs     *Hubs
	id     string
	group  string
	part   int
	at     int64 // the next sequence number
	level  int64
	owned  bool // it has an owner level
	stolen *amqp.Error
	lost   chan struct{}
	onLost func(*amqp.Error)
	Metric bool // say with each event where the partition has got to
	Settle bool // the client settles what it is sent
}

var selector = regexp.MustCompile(`^\s*amqp\.annotation\.(x-opt-offset|x-opt-sequence-number|x-opt-enqueued-time(?:-utc)?)\s*(>=?)\s*'([^']*)'\s*$`)

// start is the first event a selector lets through.
func (p *partition) start(filter string) (int64, *amqp.Error) {
	first := p.info().Begin
	if filter == "" {
		return first, nil
	}
	m := selector.FindStringSubmatch(filter)
	if m == nil {
		return 0, fault("amqp:invalid-field", "The receiver's filter %q is not one Event Hubs has: a comparison of x-opt-offset, x-opt-sequence-number or x-opt-enqueued-time with > or >=.", filter)
	}
	if m[3] == "@latest" {
		return p.next, nil
	}
	n, err := strconv.ParseInt(m[3], 10, 64)
	if err != nil {
		return 0, fault("amqp:invalid-field", "%q in the receiver's filter is not a number.", m[3])
	}
	if strings.HasPrefix(m[1], "x-opt-enqueued") {
		for _, e := range p.events {
			if ms := e.At.UnixMilli(); ms > n || m[2] == ">=" && ms == n {
				return e.Seq, nil
			}
		}
		return p.next, nil
	}
	if m[2] == ">" {
		n++
	}
	if n > p.next {
		return 0, fault("com.microsoft:argument-out-of-range", "The supplied position '%s' is past the end of the partition, whose last sequence number is %d.", m[3], p.next-1)
	}
	if n < first { // gone, or -1: the oldest there is
		n = first
	}
	return n, nil
}

// Read opens a reader. level is the owner level, nil for a reader without one:
// a higher level takes the partition from every reader of the group, and while
// one has it a lower level, or none, is refused. onLost is told when that
// happens to this one.
func (hs *Hubs) Read(id, group string, part int, filter string, level *int64, onLost func(*amqp.Error)) (*Reader, *amqp.Error) {
	set, aerr := hs.get(id)
	if aerr != nil {
		return nil, aerr
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	h := hs.hubLocked(id, set.Partitions)
	h.trim(set.Retention, hs.now())
	p := h.part(part)
	at, aerr := p.start(filter)
	if aerr != nil {
		return nil, aerr
	}
	r := &Reader{hs: hs, id: id, group: strings.ToLower(group), part: part, at: at, lost: make(chan struct{}), onLost: onLost}
	if level != nil {
		r.level, r.owned = *level, true
	}
	now := p.readers[r.group]
	for other := range now {
		if other.owned && (!r.owned || other.level > r.level) {
			return nil, fault("amqp:link:stolen", "The partition %d has a receiver with the higher owner level %d in the consumer group %s, so this one is refused.", part, other.level, group)
		}
	}
	if r.owned {
		for other := range now {
			other.stolen = fault("amqp:link:stolen", "New receiver with the owner level %d was created, so this receiver of partition %d is disconnected.", r.level, part)
			close(other.lost)
			if other.onLost != nil {
				go other.onLost(other.stolen) // a reader out of credit hears of it too
			}
		}
		now = nil
	}
	if len(now) >= maxReaders {
		return nil, fault("amqp:resource-limit-exceeded", "Exceeded the maximum number of %d receivers without an owner level on partition %d in the consumer group %s.", maxReaders, part, group)
	}
	if now == nil {
		now = map[*Reader]bool{}
		p.readers[r.group] = now
	}
	now[r] = true
	return r, nil
}

func (r *Reader) Close() {
	r.hs.mu.Lock()
	defer r.hs.mu.Unlock()
	if h := r.hs.m[strings.ToLower(r.id)]; h != nil {
		delete(h.part(r.part).readers[r.group], r)
	}
}

func (r *Reader) Next(ctx context.Context, wait bool) (*amqp.Delivery, *amqp.Error) {
	for {
		set, aerr := r.hs.get(r.id)
		if aerr != nil {
			return nil, aerr
		}
		r.hs.mu.Lock()
		if r.stolen != nil {
			defer r.hs.mu.Unlock()
			return nil, r.stolen
		}
		if set.NoReceive != "" {
			r.hs.mu.Unlock()
			return nil, fault("com.microsoft:entity-disabled", "%s", set.NoReceive)
		}
		h := r.hs.hubLocked(r.id, set.Partitions)
		h.trim(set.Retention, r.hs.now())
		p := h.part(r.part)
		info := p.info()
		if r.at < info.Begin {
			r.at = info.Begin
		}
		if i := r.at - info.Begin; i < int64(len(p.events)) {
			e := p.events[i]
			r.at++
			r.hs.mu.Unlock()
			return r.deliver(e, info), nil
		}
		wake := h.wake
		r.hs.mu.Unlock()
		if !wait {
			return nil, nil
		}
		select {
		case <-wake:
		case <-r.lost:
		case <-ctx.Done():
			return nil, nil
		}
	}
}

// Offset is an event's position as clients keep it: Nimbus counts events where
// Azure counts bytes, and either is only ever compared.
func Offset(seq int64) string { return strconv.FormatInt(seq, 10) }

func (r *Reader) deliver(e event, info Info) *amqp.Delivery {
	payload := e.Raw
	if m, err := amqp.ParseMessage(e.Raw); err == nil {
		set := func(k string, v any) { m.MessageAnn = m.MessageAnn.Set(amqp.Symbol(k), v) }
		set("x-opt-sequence-number", e.Seq)
		set("x-opt-offset", Offset(e.Seq))
		set("x-opt-enqueued-time", e.At)
		if r.Metric {
			for _, p := range []amqp.Pair{{Key: "last_enqueued_sequence_number", Value: info.Last}, {Key: "last_enqueued_offset", Value: Offset(info.Last)},
				{Key: "last_enqueued_time_utc", Value: info.LastAt}, {Key: "runtime_info_retrieval_time_utc", Value: r.hs.now()}} {
				m.DeliveryAnn = append(m.DeliveryAnn, amqp.Pair{Key: amqp.Symbol(p.Key.(string)), Value: p.Value})
			}
		}
		payload = m.Bytes()
	}
	d := &amqp.Delivery{Tag: []byte(Offset(e.Seq)), Payload: payload, Release: func() {
		r.hs.mu.Lock()
		if r.at == e.Seq+1 {
			r.at = e.Seq
		}
		r.hs.mu.Unlock()
	}}
	if r.Settle { // which changes nothing: a hub does not know what was read
		d.Settle = func(amqp.Outcome) *amqp.Error { return nil }
	}
	return d
}
