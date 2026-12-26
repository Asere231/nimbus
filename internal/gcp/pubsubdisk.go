package gcp

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// A subscription's backlog on disk, with --persist.
//
// # Why this changed
//
// `messageStore` said its messages were memory-only and that losing them
// was "the harmless direction to diverge in -- a queue that lost its
// backlog, rather than a resource that forgot it existed". That is a
// hedge rather than a measurement, and the symptom is the one this
// project is careful about everywhere else: publish in one terminal,
// restart Nimbus, pull, and the subscription is empty -- which is
// indistinguishable from nothing ever having been published. Real
// Pub/Sub retains an unacknowledged message for seven days by default,
// so an empty pull after a restart is a divergence, not a tidy-up.
//
// CloudWatch log events went the same way for the same reason, and Log
// Analytics rows had already.
//
// # Leases are NOT persisted, deliberately
//
// A lease says "somebody is holding this delivery, do not hand it out
// again until the deadline". After a restart nobody is holding anything:
// the puller's connection died with the process. So every message loads
// AVAILABLE, with its lease cleared -- which is exactly what real
// Pub/Sub does when a subscriber disappears and the deadline lapses.
// Persisting a lease would hide a message for a client that no longer
// exists.
//
// The DELIVERY COUNT does survive, because it is a property of the
// message rather than of whoever held it, and a client reading
// `deliveryAttempt` is entitled to the true number.

// subFileSuffix is what a subscription's backlog is stored under.
//
// It ends in "%" so it can never collide with an encoded subscription
// name: fsname escapes a percent sign, so no name it produces ends in a
// bare one. The encoding is load-bearing rather than
// decorative -- a subscription is named `projects/{p}/subscriptions/{s}`,
// so the name is full of slashes and would otherwise be a path.
const subFileSuffix = ".queue%"

// pubsubDir is where backlogs live, beside the rest of the state.
func pubsubDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "pubsub")
}

func subFileName(sub string) (string, bool) {
	if sub == "" {
		return "", false
	}
	return fsname.EncodeFlat(strings.ToLower(sub)) + subFileSuffix, true
}

// storedMessage is one queued message as it is written. A separate shape
// from `queued`, because `queued` holds a lease that must not be kept and
// unexported fields JSON cannot see.
type storedMessage struct {
	Msg        message `json:"message"`
	AckID      string  `json:"ackId"`
	Deliveries int     `json:"deliveries"`
	Acked      bool    `json:"acked,omitempty"`
}

// flush writes every subscription whose backlog has changed.
//
// Dirty-tracked, like CloudWatch's groups: a busy publisher touches one
// subscription, and rewriting every one on every tick would make the cost
// grow with how much history there is rather than with how much changed.
func (m *messageStore) flush() {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	dir := m.dir
	if dir == "" || len(m.dirty) == 0 {
		m.mu.Unlock()
		return
	}
	work := map[string][]storedMessage{}
	for sub := range m.dirty {
		q, ok := m.bySub[sub]
		if !ok {
			continue
		}
		out := make([]storedMessage, 0, len(q))
		for _, item := range q {
			out = append(out, storedMessage{
				Msg: item.msg, AckID: item.ackID, Deliveries: item.deliveries, Acked: item.acked,
			})
		}
		work[sub] = out
	}
	m.dirty = map[string]bool{}
	m.mu.Unlock()

	// Written OUTSIDE the lock: a slow disk must not stall a publish.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("nimbus: could not persist Pub/Sub backlogs: %v", err)
		return
	}
	for sub, msgs := range work {
		writeSubscriptionQueue(dir, sub, msgs)
	}
}

func writeSubscriptionQueue(dir, sub string, msgs []storedMessage) {
	name, ok := subFileName(sub)
	if !ok {
		return
	}
	data, err := json.Marshal(msgs)
	if err != nil {
		return
	}
	// Temporary file and rename, because this is rewritten repeatedly: a
	// process killed mid-write would otherwise leave a truncated file
	// where a whole one was, and the next start would read nothing.
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("nimbus: could not persist subscription %s: %v", sub, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("nimbus: could not persist subscription %s: %v", sub, err)
	}
}

// load reads backlogs back for the subscriptions that EXIST.
//
// Only those: a file whose subscription is no longer a resource must not
// resurrect a queue nothing can pull from, and `subscriptions.list` reads
// the store rather than this map. Anything else is counted and reported,
// which is the rule every store's data directory follows -- ignoring a
// file is right, ignoring it in silence is what left an orphan
// unmentioned.
func (m *messageStore) load(store *core.Store) {
	m.mu.Lock()
	dir := m.dir
	m.mu.Unlock()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	known := map[string]string{}
	for _, res := range store.List(func(r *core.Resource) bool {
		return r.Type == TypeSubscription || r.Type == TypeTopic || r.Type == TypeSnapshot
	}) {
		if name, ok := subFileName(res.ID); ok {
			known[name] = res.ID
		}
	}

	ignored := 0
	for _, e := range entries {
		if e.IsDir() {
			ignored++
			continue
		}
		if !strings.HasSuffix(e.Name(), subFileSuffix) {
			// A .tmp left by a process killed mid-write is expected
			// rather than stray, so it goes quietly.
			if strings.HasSuffix(e.Name(), ".tmp") {
				_ = os.Remove(filepath.Join(dir, e.Name()))
				continue
			}
			ignored++
			continue
		}
		sub, isKnown := known[e.Name()]
		if !isKnown {
			ignored++
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			ignored++
			continue
		}
		var msgs []storedMessage
		if json.Unmarshal(data, &msgs) != nil {
			ignored++
			continue
		}
		if len(msgs) > maxQueued {
			msgs = msgs[len(msgs)-maxQueued:]
		}

		q := make([]*queued, 0, len(msgs))
		for _, sm := range msgs {
			q = append(q, &queued{
				msg: sm.Msg, ackID: sm.AckID, deliveries: sm.Deliveries, acked: sm.Acked,
				// leaseUntil deliberately left ZERO: see the note at the
				// top of this file. Nobody is holding a delivery after a
				// restart, so every message loads available.
				leaseUntil: time.Time{},
			})
		}
		m.mu.Lock()
		m.bySub[sub] = q
		m.mu.Unlock()
	}
	datadir.ReportIgnored("pub/sub", dir, ignored)
}
