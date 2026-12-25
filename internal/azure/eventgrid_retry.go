package azure

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
	"github.com/Asere231/nimbus/internal/core"
)

// EVENT GRID RETRIES AND DEAD-LETTERING, for every destination.
//
// From delivery-and-retry.md (read 2026-12-18):
//
//   - The schedule is "10 seconds, 30 seconds, 1 minute, 5 minutes,
//     10 minutes, 30 minutes, 1 hour, 3 hours, 6 hours, Every 12 hours up to
//     24 hours". Nimbus keeps it at its real times: a test that wants a
//     dead-letter soon sets maxDeliveryAttempts low rather than having the
//     clock pretend.
//   - The retry policy is maxDeliveryAttempts (1 to 30, default 30) and
//     eventTimeToLiveInMinutes (1 to 1440, default 1440), "the first to
//     expire" deciding, and the TTL "checked only at the next scheduled
//     delivery attempt".
//   - No retry on 400 or 413, nor on 401 or 403 for a webhook; for an Azure
//     resource 403 is not retried either. Such a failure is dead-lettered
//     at once.
//   - A dead-letter is a blob in the subscription's container, named
//     `{SUBSCRIPTION NAME UPPER-CASED}/{yyyy}/{M}/{d}/{H}/{guid}.json`
//     (manage-event-delivery.md), holding a JSON ARRAY of events, each with
//     deadLetterReason, deliveryAttempts, lastDeliveryOutcome, publishTime
//     and lastDeliveryAttemptTime added -- in lower case for CloudEvents,
//     as Microsoft's example has them.
//
// Divergences, stated: Microsoft waits five minutes between the last attempt
// and the dead-letter write, to batch blob operations; Nimbus writes at
// once, since there is nothing to save. The only deadLetterReason Microsoft
// names is MaxDeliveryAttemptsExceeded; `TimeToLiveExceeded` and
// `NonRetriableError` are Nimbus's wording. A dead-letter blob raises no
// blob event here. Events are delivered one per request, whatever
// maxEventsPerBatch says. The retry queue lives in memory and, with
// --persist, in `eventgrid-retries.json` in the data directory.

// retrySchedule is the wait after each failed attempt; the last entry
// repeats.
var retrySchedule = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute,
	10 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// retryDelay is the wait after the n-th failed attempt, counting from 1.
func (sub egSubscription) retryDelay(n int) time.Duration {
	if sub.namespaced {
		return delayOf(namespaceRetrySchedule, n)
	}
	return delayOf(retrySchedule, n)
}

func delayOf(retrySchedule []time.Duration, n int) time.Duration {
	if n < 1 {
		n = 1
	}
	if n > len(retrySchedule) {
		n = len(retrySchedule)
	}
	return retrySchedule[n-1]
}

// egPending is one event waiting for an attempt.
type egPending struct {
	Sub         string          `json:"subscription"`
	Event       json.RawMessage `json:"event"`
	EventType   string          `json:"eventType"`
	Attempts    int             `json:"attempts"`
	Published   time.Time       `json:"published"`
	Next        time.Time       `json:"next"`
	LastOutcome string          `json:"lastOutcome,omitempty"`
	LastAttempt time.Time       `json:"lastAttempt,omitempty"`
	// inFlight marks an attempt being made. The event stays in the queue,
	// and on disk, until the attempt has an outcome, so a Nimbus killed
	// mid-attempt makes it again on restart rather than losing it.
	inFlight bool
}

type egRetryQueue struct {
	mu    sync.Mutex
	items []*egPending
	path  string
	kick  chan struct{}
}

// newEgRetryQueue reads back what a previous run left, when it has a path.
func newEgRetryQueue(path string) *egRetryQueue {
	q := &egRetryQueue{path: path, kick: make(chan struct{}, 1)}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &q.items)
		}
	}
	return q
}

func (q *egRetryQueue) len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// add keeps an event for a later attempt: queued if it is new, saved as it
// now stands if it is already there.
func (q *egRetryQueue) add(p *egPending) {
	q.mu.Lock()
	p.inFlight = false
	if q.indexLocked(p) < 0 {
		q.items = append(q.items, p)
	}
	q.saveLocked()
	q.mu.Unlock()
	select {
	case q.kick <- struct{}{}:
	default:
	}
}

// drop removes an event that is delivered, dead-lettered or dropped.
func (q *egRetryQueue) drop(p *egPending) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if i := q.indexLocked(p); i >= 0 {
		q.items = append(q.items[:i], q.items[i+1:]...)
		q.saveLocked()
	}
}

// keepOnly drops the events of subscriptions live does not know.
func (q *egRetryQueue) keepOnly(live func(sub string) bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = slices.DeleteFunc(q.items, func(p *egPending) bool { return !live(p.Sub) })
	q.saveLocked()
}

func (q *egRetryQueue) indexLocked(p *egPending) int {
	for i, x := range q.items {
		if x == p {
			return i
		}
	}
	return -1
}

// due marks every item whose attempt is due as in flight and returns it.
// It stays in the queue until add or drop says what became of it.
func (q *egRetryQueue) due(now time.Time) []*egPending {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []*egPending
	for _, p := range q.items {
		if !p.inFlight && !p.Next.After(now) {
			p.inFlight = true
			out = append(out, p)
		}
	}
	return out
}

// saveLocked writes the queue through a temporary file, so a kill mid-write
// leaves the previous version.
func (q *egRetryQueue) saveLocked() {
	if q.path == "" {
		return
	}
	raw, _ := json.Marshal(q.items)
	tmp := q.path + ".tmp"
	if os.MkdirAll(filepath.Dir(q.path), 0o755) == nil && os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, q.path)
	}
}

// runEventGridRetries attempts what is due, every second and whenever an
// event is queued.
func (s *Server) runEventGridRetries(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for n := 0; ; {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if n++; n%10 == 0 {
				s.recheckAllMQTT()
			}
		case <-s.egRetry.kick:
		}
		s.sweepEventGrid(time.Now())
		s.sweepNamespaceQueues(time.Now())
	}
}

// sweepEventGrid makes every attempt that is due at now.
func (s *Server) sweepEventGrid(now time.Time) {
	s.egSweepMu.Lock()
	defer s.egSweepMu.Unlock()
	for _, p := range s.egRetry.due(now) {
		res, err := s.store.Get(p.Sub)
		if err != nil {
			s.egRetry.drop(p) // the subscription is gone, and its events with it
			continue
		}
		sub, ok := s.parseSubscription(res)
		if !ok {
			s.egRetry.drop(p)
			continue
		}
		if p.Attempts > 0 && !now.Before(p.Published.Add(sub.eventTTL)) {
			s.deadLetter(sub, p, "TimeToLiveExceeded", now)
			continue
		}
		s.attemptAndFollowUp(sub, p, now)
	}
}

// attemptAndFollowUp tries once and then delivers, queues the next attempt
// or dead-letters.
func (s *Server) attemptAndFollowUp(sub egSubscription, p *egPending, now time.Time) {
	o := s.attempt(sub, p)
	p.Attempts++
	p.LastAttempt = now
	if o.ok {
		s.egRetry.drop(p)
		return
	}
	p.LastOutcome = o.name
	switch {
	case !o.retry, sub.namespaced && namespaceNoRetry(o):
		s.deadLetter(sub, p, "NonRetriableError", now)
	case p.Attempts >= sub.maxAttempts:
		s.deadLetter(sub, p, "MaxDeliveryAttemptsExceeded", now)
	default:
		p.Next = now.Add(sub.retryDelay(p.Attempts))
		s.egRetry.add(p)
	}
}

type egOutcome struct {
	ok, retry bool
	status    int    // an HTTP destination's answer
	name      string // lastDeliveryOutcome
}

// attempt delivers one event once.
func (s *Server) attempt(sub egSubscription, p *egPending) egOutcome {
	if sub.withIdentity {
		to := sub.resource
		if sub.kind == "queue" {
			to += "/queueServices/default/queues/" + sub.queue
		}
		if why := s.identityMay(sub.principal, identityActions[sub.kind], to); why != "" {
			s.egNote(sub, 403, p.EventType+" not delivered: "+why)
			return egOutcome{name: "Forbidden"}
		}
	}
	switch sub.kind {
	case "webhook":
		return s.toWebhook(sub, p)
	case "function":
		return s.toFunction(sub, p)
	case "servicebusqueue", "servicebustopic":
		return s.toServiceBus(sub, p)
	case "eventhub":
		return s.toEventHub(sub, p)
	case "hybridconnection":
		return s.toHybridConnection(sub, p)
	case "monitoralert":
		return s.toMonitorAlert(sub, p)
	case "namespacetopic":
		return s.toNamespaceTopic(sub, p)
	}
	return s.toQueue(sub, p)
}

// toQueue writes one event to a subscription's queue and says so in the
// activity feed.
func (s *Server) toQueue(sub egSubscription, p *egPending) egOutcome {
	acct := s.storage.Store().Account(sub.account)
	if acct == nil || acct.Queue(sub.queue) == nil {
		s.egNote(sub, 404, p.EventType+" not delivered: queue "+sub.account+"/"+sub.queue+" does not exist")
		return egOutcome{retry: true, name: "NotFound"}
	}
	acct.Queue(sub.queue).Put(base64.StdEncoding.EncodeToString(p.Event), sub.ttl, 0)
	s.storage.Store().SaveQueues(acct)
	s.egNote(sub, 201, "delivered "+p.EventType+" to queue "+sub.account+"/"+sub.queue)
	return egOutcome{ok: true}
}

func (s *Server) egNote(sub egSubscription, status int, note string) {
	s.bus.Publish(core.Event{
		Kind: "request", Action: "push", Cloud: "azure", Method: "POST",
		Path: sub.id, Status: status, Note: note,
	})
}

// outcomeOf turns an HTTP answer into Event Grid's lastDeliveryOutcome and
// whether it is retried. The names are Microsoft's; `Busy` is from its
// probation table, for an answer the outcome list has no name for.
func outcomeOf(status int, timedOut, webhook bool) egOutcome {
	switch {
	case timedOut:
		return egOutcome{retry: true, name: "TimedOut"}
	case status >= 200 && status < 300:
		return egOutcome{ok: true}
	case status == 400, status == 413:
		return egOutcome{name: "BadRequest"}
	case status == 403:
		return egOutcome{name: "Forbidden"}
	case status == 401:
		return egOutcome{retry: !webhook, name: "Unauthorized"}
	case status == 404:
		return egOutcome{retry: true, name: "NotFound"}
	}
	return egOutcome{retry: true, name: "Busy"}
}

// deadLetter writes a failed event to the subscription's dead-letter
// container, or drops it, saying which in the activity feed.
func (s *Server) deadLetter(sub egSubscription, p *egPending, reason string, now time.Time) {
	s.egRetry.drop(p)
	if sub.dlAccount == "" {
		s.egNote(sub, 410, fmt.Sprintf("%s dropped after %d attempt(s): %s (last outcome %s); the subscription has no dead-letter destination",
			p.EventType, p.Attempts, reason, p.LastOutcome))
		return
	}
	var ev map[string]any
	_ = decodeExact(p.Event, &ev)
	fields := map[string]any{
		"deadLetterReason": reason, "deliveryAttempts": p.Attempts, "lastDeliveryOutcome": p.LastOutcome,
		"publishTime": p.Published.UTC().Format(time.RFC3339Nano), "lastDeliveryAttemptTime": p.LastAttempt.UTC().Format(time.RFC3339Nano),
	}
	_, cloud := ev["specversion"]
	if sub.namespaced {
		s.writeNamespaceDeadLetter(sub, p.Event, namespaceDeadLetter{
			Reason: namespaceReasons[reason], Attempts: p.Attempts, Result: p.LastOutcome, Published: p.Published, LastAttempt: p.LastAttempt,
		}, now)
		return
	}
	for k, v := range fields {
		if cloud {
			k = strings.ToLower(k)
		}
		ev[k] = v
	}
	raw, _ := json.Marshal([]any{ev})
	s.writeDeadLetter(sub, p.EventType, reason, raw, now)
}

// writeDeadLetter puts one blob in a subscription's dead-letter container.
func (s *Server) writeDeadLetter(sub egSubscription, eventType, reason string, raw []byte, now time.Time) {
	acct := s.storage.Store().Account(sub.dlAccount)
	var c *storage.Container
	if acct != nil {
		c = acct.Container(sub.dlContainer)
	}
	if c == nil {
		s.egNote(sub, 404, fmt.Sprintf("%s dropped: dead-letter container %s/%s does not exist (%s)",
			eventType, sub.dlAccount, sub.dlContainer, reason))
		return
	}
	if sub.dlIdentity {
		if why := s.identityMay(sub.dlPrincipal, blobWriteActions, sub.dlResource+"/blobServices/default/containers/"+sub.dlContainer); why != "" {
			s.egNote(sub, 403, fmt.Sprintf("%s dropped (%s): %s", eventType, reason, why))
			return
		}
	}
	at := now.UTC()
	name := fmt.Sprintf("%s/%d/%d/%d/%d/%s.json", strings.ToUpper(sub.name), at.Year(), int(at.Month()), at.Day(), at.Hour(), newUUID())
	c.PutBlob(&storage.Blob{Name: name, Content: raw, ContentType: "application/json", BlobType: "BlockBlob"})
	s.storage.Store().Save(acct)
	s.egNote(sub, 201, fmt.Sprintf("%s dead-lettered to %s/%s/%s: %s", eventType, sub.dlAccount, sub.dlContainer, name, reason))
}
