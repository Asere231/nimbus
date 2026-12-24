package aws

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// The poller: one goroutine per mapping, reading a stream and invoking a
// function with what it finds.
//
// This is the piece people get wrong about Lambda. A function does not
// subscribe to anything -- a poller owned by the Lambda service reads the
// stream and calls the function, which is why batch size and starting
// position are configuration of the MAPPING and not of the function, and
// why a function with no mapping is simply never called however much is
// written to the table.

// pollers tracks the running goroutines so a delete can stop one.
type pollers struct {
	mu   sync.Mutex
	stop map[string]context.CancelFunc
	// first is when a lane that is waiting for its batching window first had a
	// record to send. In memory: a restart begins the wait again.
	first map[string]time.Time
	now   func() time.Time
}

func newPollers() *pollers {
	return &pollers{stop: map[string]context.CancelFunc{}, first: map[string]time.Time{}, now: time.Now}
}

func (p *pollers) clock() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now()
}

func laneKey(uuid string, i int) string { return uuid + "/" + strconv.Itoa(i) }

// waiting is how long a lane has been holding a batch open.
func (p *pollers) waiting(uuid string, i int, now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := laneKey(uuid, i)
	if _, ok := p.first[key]; !ok {
		p.first[key] = now
	}
	return now.Sub(p.first[key])
}

func (p *pollers) sent(uuid string, i int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.first, laneKey(uuid, i))
}

// startPoller runs a mapping. Starting one that is already running is a
// no-op rather than a second goroutine: reattach and create both call it,
// and two pollers on one mapping would each deliver every record.
func (s *Server) startPoller(uuid string) {
	s.esm.mu.Lock()
	defer s.esm.mu.Unlock()
	if _, running := s.esm.stop[uuid]; running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.esm.stop[uuid] = cancel
	s.asyncWork.Add(1)
	go func() {
		defer s.asyncWork.Done()
		s.poll(ctx, uuid)
	}()
}

func (s *Server) stopPoller(uuid string) {
	s.esm.mu.Lock()
	defer s.esm.mu.Unlock()
	if cancel, running := s.esm.stop[uuid]; running {
		cancel()
		delete(s.esm.stop, uuid)
	}
}

// stopPollers stops every one, for shutdown.
func (s *Server) stopPollers() {
	s.esm.mu.Lock()
	defer s.esm.mu.Unlock()
	for uuid, cancel := range s.esm.stop {
		cancel()
		delete(s.esm.stop, uuid)
	}
}

// reattachPollers restarts a poller for every mapping in the store.
//
// Needed for the reason every engine needs reattaching: the MAPPING
// survives a restart because it is in the store, and the goroutine does
// not. Without this a mapping would read Enabled for ever and deliver
// nothing -- the log-group index's bug in another costume.
func (s *Server) reattachPollers() {
	for _, m := range s.allESMs() {
		s.startPoller(m.UUID)
	}
}

func (s *Server) allESMs() []eventSourceMapping {
	var out []eventSourceMapping
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == typeEventSourceMapping
	}) {
		var m eventSourceMapping
		if json.Unmarshal(res.Body, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// poll is the loop. Every step re-reads the mapping rather than holding it,
// so an update takes effect without restarting the goroutine -- and so a
// delete is noticed.
func (s *Server) poll(ctx context.Context, uuid string) {
	ticker := time.NewTicker(esmPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m, aerr := s.loadESM(uuid)
		if aerr != nil {
			return // deleted
		}
		if !m.NimbusEnabled {
			continue
		}
		s.arrangeLanes(m)
		var lanes sync.WaitGroup
		for i := range m.ParallelizationFactor {
			lanes.Add(1)
			go func() {
				defer lanes.Done()
				for range esmBatchesPerPoll {
					if ctx.Err() != nil || !s.laneStep(ctx, uuid, i) {
						return
					}
				}
			}()
		}
		lanes.Wait()
	}
}

const (
	esmBatchesPerPoll = 20
	esmMaxPayload     = 6 << 20
	streamRetention   = 24 * time.Hour
)

// esmLane is one of a mapping's concurrent batches: the records whose item key
// falls to it, in order.
type esmLane struct {
	Cursor int64 `json:"cursor"`
	// Ends are the last records of the batches in hand, the current one last.
	// There is one while a batch is being retried, and more while a bisected
	// one is being worked through half by half.
	Ends     []int64 `json:"ends,omitempty"`
	Attempts int     `json:"attempts,omitempty"` // times this batch's handler failed
	Invoked  int     `json:"invoked,omitempty"`  // times it was run at all
	Refused  int     `json:"refused,omitempty"`  // times the service could not run it
	// Next is when to try again.
	Next time.Time `json:"next"`
	// Window and WindowState belong to a tumbling window: when it began, and
	// what the handler returned last.
	Window      int64           `json:"window,omitempty"`
	WindowState json.RawMessage `json:"windowState,omitempty"`
}

// batchDone forgets the current batch and moves past it.
func (l *esmLane) batchDone(end int64) {
	l.Cursor = end
	if n := len(l.Ends); n > 0 {
		l.Ends = l.Ends[:n-1]
	}
	l.Attempts, l.Invoked, l.Refused, l.Next = 0, 0, 0, time.Time{}
}

// arrangeLanes gives the mapping as many lanes as its factor asks for. After a
// change every new lane begins where the slowest old one was, so a record may
// be delivered twice and none is lost.
func (s *Server) arrangeLanes(m *eventSourceMapping) {
	if len(m.NimbusLanes) == m.ParallelizationFactor {
		return
	}
	_ = updateTyped(s, s.esmARN(m.UUID), func(stored *eventSourceMapping) {
		from := stored.NimbusCursor
		for i, lane := range stored.NimbusLanes {
			if i == 0 || lane.Cursor < from {
				from = lane.Cursor
			}
		}
		stored.NimbusLanes = make([]esmLane, stored.ParallelizationFactor)
		for i := range stored.NimbusLanes {
			stored.NimbusLanes[i].Cursor = from
		}
	})
}

// laneOf is the lane an item's changes go to, always the same one, so changes
// to one item stay in order.
func laneOf(rec streamRecord, lanes int) int {
	if lanes < 2 {
		return 0
	}
	key, _ := json.Marshal(rec.Dynamodb["Keys"])
	sum := sha256.Sum256(key)
	return int(binary.BigEndian.Uint32(sum[:4]) % uint32(lanes))
}

func (rec streamRecord) at() time.Time {
	seconds, _ := rec.Dynamodb["ApproximateCreationDateTime"].(float64)
	return time.Unix(int64(seconds), 0)
}

// esmWait is how long a failed batch waits, doubling up to a minute. AWS says
// only that it backs off exponentially.
func esmWait(times int) time.Duration {
	return min(esmPollInterval<<min(times-1, 10), time.Minute)
}

// laneStep does one thing for a lane -- skips records, or runs one batch --
// and reports whether there may be more to do now.
func (s *Server) laneStep(ctx context.Context, uuid string, i int) bool {
	m, aerr := s.loadESM(uuid)
	if aerr != nil || !m.NimbusEnabled || i >= len(m.NimbusLanes) {
		return false
	}
	now := s.esm.clock()
	lane := m.NimbusLanes[i]
	if now.Before(lane.Next) {
		return false
	}
	table, aerr := s.streamTableFor(m.EventSourceArn)
	if aerr != nil {
		return false
	}
	patterns, err := m.FilterCriteria.compile()
	if err != nil {
		return false // refused when it was set, so this cannot be
	}

	batch, passed, full := s.gather(m, lane, i, table, patterns, now)
	start := lane.Window
	if width := int64(m.TumblingWindowInSeconds); width > 0 {
		next := int64(0)
		if len(batch) > 0 {
			next = batch[0].at().Unix() / width * width
		}
		switch {
		case start != 0 && ((next != 0 && next != start) || (len(batch) == 0 && now.Unix() >= start+width)):
			batch = nil // this window is over: tell the handler, then go on
			return s.runBatch(ctx, m, i, lane, nil, start, true)
		case next != 0:
			start = next
			for j, rec := range batch {
				if rec.at().Unix()/width*width != start {
					batch, full = batch[:j], true
					break
				}
			}
		}
	} else {
		start = 0
	}

	if len(batch) == 0 {
		if n := len(lane.Ends); n > 0 {
			// What was being retried has expired, or the filter changed.
			lane.batchDone(max(passed, lane.Ends[n-1]))
			s.saveLane(m, i, lane, "")
			return true
		}
		if passed > lane.Cursor {
			lane.batchDone(passed) // nothing in between was for this function
			s.saveLane(m, i, lane, "")
		}
		return false
	}
	if age := m.MaximumRecordAgeInSeconds; age > 0 {
		old := 0
		for old < len(batch) && now.Sub(batch[old].at()) > time.Duration(age)*time.Second {
			old++
		}
		if old > 0 {
			s.discard(m, batch[:old], "RecordAgeExceeded", lane, nil)
			end := batch[old-1].sequence
			if n := len(lane.Ends); n > 0 && end < lane.Ends[n-1] {
				lane.Cursor = end // the rest of the batch goes on as it was
			} else {
				lane.batchDone(end)
			}
			s.saveLane(m, i, lane, "PROBLEM: records were older than MaximumRecordAgeInSeconds")
			return true
		}
	}
	if window := time.Duration(m.MaximumBatchingWindowInSeconds) * time.Second; window > 0 && !full && len(lane.Ends) == 0 {
		if s.esm.waiting(uuid, i, now) < window {
			return false
		}
	}
	s.esm.sent(uuid, i)
	return s.runBatch(ctx, m, i, lane, batch, start, false)
}

// gather is the lane's next batch. passed is the last record looked at, and
// full says there is no point waiting for more.
func (s *Server) gather(m *eventSourceMapping, lane esmLane, i int, table string,
	patterns []map[string]any, now time.Time) (batch []streamRecord, passed int64, full bool) {
	size := 0
	for _, rec := range s.streams.since(table, lane.Cursor) {
		if n := len(lane.Ends); n > 0 && rec.sequence > lane.Ends[n-1] {
			return batch, passed, true
		}
		wanted := laneOf(rec, m.ParallelizationFactor) == i && now.Sub(rec.at()) < streamRetention
		if wanted {
			doc, _ := json.Marshal(streamEventRecords([]streamRecord{rec}, m.EventSourceArn)[0])
			if matchesFilters(patterns, exactJSON(doc)) {
				if size += len(doc); size > esmMaxPayload && len(batch) > 0 {
					return batch, passed, true
				}
				batch = append(batch, rec)
			}
		}
		passed = rec.sequence
		if len(batch) >= m.BatchSize {
			return batch, passed, true
		}
	}
	return batch, passed, false
}

// runBatch calls the function with a batch and records what became of it. A
// final call ends a tumbling window and carries no records.
func (s *Server) runBatch(ctx context.Context, m *eventSourceMapping, i int, lane esmLane,
	batch []streamRecord, window int64, final bool) bool {
	event := map[string]any{"Records": streamEventRecords(batch, m.EventSourceArn)}
	if window != 0 {
		width := int64(m.TumblingWindowInSeconds)
		state := lane.WindowState
		if len(state) == 0 {
			state = json.RawMessage("{}")
		}
		event["window"] = map[string]any{"start": rfc3339(window), "end": rfc3339(window + width)}
		event["state"] = state
		event["shardId"] = streamShardID
		event["eventSourceARN"] = m.EventSourceArn
		event["isFinalInvokeForWindow"] = final
		event["isWindowTerminatedEarly"] = false
	}
	body, err := json.Marshal(event)
	if err != nil {
		return false
	}
	fn, result, aerr := s.runLambda(ctx, m.FunctionArn, uuidLike(), body)
	if ctx.Err() != nil {
		return false // Nimbus is stopping: the batch is tried again by the next one
	}
	now := s.esm.clock()
	end := lane.Cursor
	if len(batch) > 0 {
		end = batch[len(batch)-1].sequence
	}
	if len(batch) > 0 && len(lane.Ends) == 0 {
		lane.Ends = []int64{end}
	}

	if aerr != nil {
		// The function never ran: that uses up no retry, only time.
		lane.Refused++
		lane.Next = now.Add(esmWait(lane.Refused))
		s.saveLane(m, i, lane, "PROBLEM: "+aerr.Message)
		return false
	}
	lane.Invoked++
	failed, why := 0, ""
	switch {
	case result.FunctionError != "":
		why = "the handler returned " + result.FunctionError
	case m.reportsItems() && len(batch) > 0:
		if failed = firstFailure(result.Payload, batch); failed >= 0 {
			why = "the handler reported a failed item"
		}
	}
	if why == "" && window != 0 && !final {
		var reply struct {
			State json.RawMessage `json:"state"`
		}
		if json.Unmarshal(result.Payload, &reply) != nil || len(reply.State) == 0 || string(reply.State) == "null" {
			why = "the handler returned no state for its tumbling window"
		}
		lane.WindowState = reply.State
	}
	if why == "" {
		if final {
			lane.Window, lane.WindowState = 0, nil
			lane.Attempts, lane.Invoked, lane.Refused, lane.Next = 0, 0, 0, time.Time{}
		} else {
			lane.Window = window
			lane.batchDone(end)
		}
		s.saveLane(m, i, lane, "OK")
		return true
	}

	// A checkpoint past the first record means the ones before it are done.
	if failed > 0 {
		lane.Cursor = batch[failed-1].sequence
		batch = batch[failed:]
		lane.Attempts = 0
	}
	if m.BisectBatchOnFunctionError && failed <= 0 && len(batch) > 1 {
		// Splitting uses up no retry.
		lane.Ends = append(lane.Ends, batch[len(batch)/2-1].sequence)
		s.saveLane(m, i, lane, "PROBLEM: "+why)
		return true
	}
	lane.Attempts++
	if limit := m.MaximumRetryAttempts; limit >= 0 && lane.Attempts > limit {
		if final {
			lane.Window, lane.WindowState, lane.Attempts, lane.Invoked = 0, nil, 0, 0
		} else {
			s.discard(m, batch, "RetryAttemptsExhausted", lane, map[string]any{
				"statusCode": 200, "executedVersion": fn.Version, "functionError": orDefault(result.FunctionError, "Unhandled")})
			lane.batchDone(end)
		}
		s.saveLane(m, i, lane, "PROBLEM: "+why)
		return true
	}
	lane.Next = now.Add(esmWait(lane.Attempts))
	s.saveLane(m, i, lane, "PROBLEM: "+why)
	return false
}

func rfc3339(seconds int64) string { return time.Unix(seconds, 0).UTC().Format(time.RFC3339) }

// firstFailure reads a handler's batchItemFailures: the index of the lowest
// record it names, which is where a stream is tried again from, or -1 for
// success. A reply that names nothing usable is a failure of the whole batch,
// as AWS documents.
func firstFailure(payload []byte, batch []streamRecord) int {
	var reply map[string]any
	if json.Unmarshal(payload, &reply) != nil {
		return -1 // null, or not an object: an empty response
	}
	list, _ := reply["batchItemFailures"].([]any)
	lowest := -1
	for _, one := range list {
		id := str(objMap(one)["itemIdentifier"])
		at := -1
		for j, rec := range batch {
			if id != "" && str(rec.Dynamodb["SequenceNumber"]) == id {
				at = j
			}
		}
		if at < 0 {
			return 0
		}
		if lowest < 0 || at < lowest {
			lowest = at
		}
	}
	return lowest
}

// discard gives up on records and tells the on-failure destination which.
func (s *Server) discard(m *eventSourceMapping, batch []streamRecord, condition string, lane esmLane, response map[string]any) {
	target := m.DestinationConfig.failure()
	fn, aerr := s.loadFunction(lambdaName(m.FunctionArn))
	if target == "" || aerr != nil {
		return
	}
	now := s.esm.clock().UTC()
	first, last := batch[0], batch[len(batch)-1]
	record := map[string]any{
		"requestContext": map[string]any{
			"requestId": uuidLike(), "functionArn": m.FunctionArn,
			"condition": condition, "approximateInvokeCount": lane.Invoked,
		},
		"version":   "1.0",
		"timestamp": lambdaRecordTime(now),
		"DDBStreamBatchInfo": map[string]any{
			"shardId":                         streamShardID,
			"startSequenceNumber":             first.Dynamodb["SequenceNumber"],
			"endSequenceNumber":               last.Dynamodb["SequenceNumber"],
			"approximateArrivalOfFirstRecord": rfc3339(first.at().Unix()),
			"approximateArrivalOfLastRecord":  rfc3339(last.at().Unix()),
			"batchSize":                       len(batch),
			"streamArn":                       m.EventSourceArn,
		},
	}
	if response != nil {
		record["responseContext"] = response
	}
	if strings.HasPrefix(target, "arn:aws:s3:") {
		// Only a bucket has room for the records themselves.
		event, _ := json.Marshal(map[string]any{"Records": streamEventRecords(batch, m.EventSourceArn)})
		record["payload"] = string(event)
	}
	doc, _ := json.Marshal(record)
	s.deliver(fn, target, "aws/lambda/"+m.UUID+"/"+streamShardID+"/"+recordName(now), doc, nil)
}

// saveLane records a lane's place, and the result when there is one to tell.
func (s *Server) saveLane(m *eventSourceMapping, i int, lane esmLane, result string) {
	_ = updateTyped(s, s.esmARN(m.UUID), func(stored *eventSourceMapping) {
		if i < len(stored.NimbusLanes) && len(stored.NimbusLanes) == len(m.NimbusLanes) {
			stored.NimbusLanes[i] = lane
		}
		if result != "" {
			stored.LastProcessingResult = result
			stored.LastModified = esmNow()
		}
	})
}

// streamEventRecords is the Records array a handler receives.
func streamEventRecords(records []streamRecord, eventSourceARN string) []any {
	out := make([]any, 0, len(records))
	for _, rec := range records {
		entry := map[string]any{
			"eventID":        rec.EventID,
			"eventName":      rec.EventName,
			"eventVersion":   rec.EventVersion,
			"eventSource":    rec.EventSource,
			"awsRegion":      rec.AWSRegion,
			"dynamodb":       rec.Dynamodb,
			"eventSourceARN": eventSourceARN,
		}
		// Only a TTL expiry has one, and a consumer archiving expired
		// items reads exactly this to tell an expiry from a delete.
		if rec.UserIdentity != nil {
			entry["userIdentity"] = lambdaUserIdentity(rec.UserIdentity)
		}
		out = append(out, entry)
	}
	return out
}

// stableUUID is a mapping's id: derived from what it connects, so creating
// the same mapping twice is a conflict rather than two pollers on one
// stream. Shaped like a UUID because the provider stores it as one.
func stableUUID(seed string) string {
	sum := sha256.Sum256([]byte("nimbus/aws/esm/" + strings.ToLower(seed)))
	h := hex.EncodeToString(sum[:16])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
