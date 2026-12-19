package aws

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// A stream's records survive a restart with --persist, and -- the part
// that actually required thought -- a sequence number is never issued
// twice.

// newStreamServer builds a server whose stream store writes to dir,
// optionally sharing a resource store so a "restart" still has its tables.
func newStreamServer(t *testing.T, dir string, store *core.Store) (*Server, *core.Store) {
	t.Helper()
	bus := core.NewBus(100)
	if store == nil {
		var err error
		store, err = core.NewStore(bus, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	s := New(Config{PublicURL: "http://localhost:4702", DataDir: dir}, store, bus)
	f := docker.NewFakeFor(t)
	f.Unavailable = true
	s.UseDocker(f)
	return s, store
}

func putStreamItem(t *testing.T, s *Server, table, id string) {
	t.Helper()
	if code, doc := dynamoCall(t, s, "PutItem", `{
		"TableName": "`+table+`",
		"Item": {"id": {"S": "`+id+`"}}}`); code != 200 {
		t.Fatalf("PutItem %s: %d %v", id, code, doc)
	}
}

// recordsFrom reads every record a stream will give, from the beginning.
func recordsFrom(t *testing.T, s *Server, arn string) []any {
	t.Helper()
	// The shard id comes off DescribeStream, where a consumer reads it --
	// not composed by the test, so a change to the shape shows up here
	// rather than being hidden by a literal that happens to match.
	code, doc := streamsCall(t, s, "DescribeStream", `{"StreamArn": "`+arn+`"}`)
	if code != 200 {
		t.Fatalf("DescribeStream: %d %v", code, doc)
	}
	desc, _ := doc["StreamDescription"].(map[string]any)
	shards, _ := desc["Shards"].([]any)
	if len(shards) != 1 {
		t.Fatalf("expected one shard, got %d", len(shards))
	}
	shard, _ := shards[0].(map[string]any)
	shardID, _ := shard["ShardId"].(string)

	code, doc = streamsCall(t, s, "GetShardIterator", `{
		"StreamArn": "`+arn+`",
		"ShardId": "`+shardID+`",
		"ShardIteratorType": "TRIM_HORIZON"}`)
	if code != 200 {
		t.Fatalf("GetShardIterator: %d %v", code, doc)
	}
	iter, _ := doc["ShardIterator"].(string)
	code, doc = streamsCall(t, s, "GetRecords", `{"ShardIterator": "`+iter+`"}`)
	if code != 200 {
		t.Fatalf("GetRecords: %d %v", code, doc)
	}
	records, _ := doc["Records"].([]any)
	return records
}

func TestStreamRecordsSurviveARestart(t *testing.T) {
	dir := t.TempDir()

	s, store := newStreamServer(t, dir, nil)
	arn := makeStreamTable(t, s, "orders", "NEW_AND_OLD_IMAGES")
	putStreamItem(t, s, "orders", "a")
	putStreamItem(t, s, "orders", "b")
	s.streams.flush()

	entries, err := os.ReadDir(filepath.Join(dir, "streams"))
	if err != nil {
		t.Fatalf("no streams directory: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), streamFileSuffix) {
		t.Fatalf("expected one %s file, got %v", streamFileSuffix, entries)
	}

	// Through the cloud's own reattach, not by calling `streams.load`
	// directly: a test that calls the function proves the function and not
	// the WIRING, which is this repo's signature trap -- it is how
	// `vm.Engine.Reattach` stayed unit-tested and called by nobody.
	next, _ := newStreamServer(t, dir, store)
	next.reattach(context.Background())

	records := recordsFrom(t, next, arn)
	if len(records) != 2 {
		t.Fatalf("after the restart the stream holds %d records, want 2", len(records))
	}
}

// The invariant that made this more than a copy of the other two stores.
//
// A shard iterator is a POSITION in the sequence, and
// AFTER_SEQUENCE_NUMBER means "everything newer than this". A counter that
// restarted at zero would issue numbers a consumer had already seen, and
// that consumer would skip new records or replay old ones -- silently.
// So the counter is seeded from the highest number on disk, which is the
// same rule a GCS generation number follows.
func TestASequenceNumberIsNeverIssuedTwiceAcrossARestart(t *testing.T) {
	dir := t.TempDir()

	s, store := newStreamServer(t, dir, nil)
	arn := makeStreamTable(t, s, "orders", "NEW_IMAGE")
	putStreamItem(t, s, "orders", "a")
	putStreamItem(t, s, "orders", "b")
	s.streams.flush()

	before := sequenceNumbers(t, recordsFrom(t, s, arn))
	if len(before) != 2 {
		t.Fatalf("expected two records before the restart, got %d", len(before))
	}

	next, _ := newStreamServer(t, dir, store)
	next.reattach(context.Background())
	putStreamItem(t, next, "orders", "c")

	after := sequenceNumbers(t, recordsFrom(t, next, arn))
	if len(after) != 3 {
		t.Fatalf("after the restart the stream holds %d records, want 3", len(after))
	}

	// Every number distinct, and the new one HIGHER than everything that
	// came before -- which is what an AFTER_SEQUENCE_NUMBER consumer
	// depends on.
	seen := map[string]bool{}
	for _, n := range after {
		if seen[n] {
			t.Errorf("sequence number %s was issued twice: %v", n, after)
		}
		seen[n] = true
	}
	newest := after[len(after)-1]
	for _, old := range before {
		if newest <= old {
			t.Errorf("the record written after the restart has sequence %s, "+
				"which is not above the pre-restart %s: a consumer would skip it", newest, old)
		}
	}
}

// A table that is GONE takes its records with it, or a table created again
// under the same name inherits the previous one's change log.
func TestADeletedTablesStreamLeavesNoFile(t *testing.T) {
	dir := t.TempDir()

	s, _ := newStreamServer(t, dir, nil)
	makeStreamTable(t, s, "orders", "KEYS_ONLY")
	putStreamItem(t, s, "orders", "a")
	s.streams.flush()

	if code, doc := dynamoCall(t, s, "DeleteTable", `{"TableName": "orders"}`); code != 200 {
		t.Fatalf("DeleteTable: %d %v", code, doc)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "streams")); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), streamFileSuffix) {
				t.Errorf("deleting the table left %s behind", e.Name())
			}
		}
	}
}

// Nothing is written without --persist.
func TestWithoutPersistNoStreamFilesAreWritten(t *testing.T) {
	s, _ := newStreamServer(t, "", nil)
	arn := makeStreamTable(t, s, "orders", "NEW_IMAGE")
	putStreamItem(t, s, "orders", "a")
	s.streams.flush() // a no-op, and must not panic

	if s.streams.dir != "" {
		t.Errorf("the stream store has a directory without --persist: %q", s.streams.dir)
	}
	if got := recordsFrom(t, s, arn); len(got) != 1 {
		t.Errorf("in-memory streams stopped working: %d records", len(got))
	}
}

// sequenceNumbers pulls the wire field out of each record, in order.
func sequenceNumbers(t *testing.T, records []any) []string {
	t.Helper()
	var out []string
	for _, r := range records {
		rec, _ := r.(map[string]any)
		ddb, _ := rec["dynamodb"].(map[string]any)
		n, _ := ddb["SequenceNumber"].(string)
		if n == "" {
			t.Fatalf("a record carries no SequenceNumber: %v", rec)
		}
		out = append(out, n)
	}
	return out
}

// A consumer RESUMES across a restart, which is what the sequence numbers
// are for and what the other tests here do not exercise.
//
// AFTER_SEQUENCE_NUMBER means "everything newer than this". A consumer
// that read up to record 2, saw Nimbus restart, and came back with that
// number must get record 3 and nothing else -- not a replay, and not
// silence. This is the test that catches a loaded record losing its
// internal sequence: the wire field survives in the record's own body, so
// nothing above notices, while the iterator has nothing to compare.
func TestAConsumerResumesFromItsSequenceNumberAcrossARestart(t *testing.T) {
	dir := t.TempDir()

	s, store := newStreamServer(t, dir, nil)
	arn := makeStreamTable(t, s, "orders", "NEW_IMAGE")
	putStreamItem(t, s, "orders", "a")
	putStreamItem(t, s, "orders", "b")
	s.streams.flush()

	read := sequenceNumbers(t, recordsFrom(t, s, arn))
	if len(read) != 2 {
		t.Fatalf("expected two records before the restart, got %d", len(read))
	}
	// After the FIRST record, not the last. Resuming from the tail passes
	// either way: a loaded record that lost its sequence reads as 0,
	// which is still BEFORE the tail, so it is excluded for the wrong
	// reason and nothing notices. Resuming mid-stream is what makes the
	// difference visible -- the record that should come next is skipped.
	resumeAfter := read[0]

	next, _ := newStreamServer(t, dir, store)
	next.reattach(context.Background())
	putStreamItem(t, next, "orders", "c")

	// Resume exactly where the consumer left off.
	code, doc := streamsCall(t, next, "DescribeStream", `{"StreamArn": "`+arn+`"}`)
	if code != 200 {
		t.Fatalf("DescribeStream: %d %v", code, doc)
	}
	desc, _ := doc["StreamDescription"].(map[string]any)
	shards, _ := desc["Shards"].([]any)
	shard, _ := shards[0].(map[string]any)
	shardID, _ := shard["ShardId"].(string)

	code, doc = streamsCall(t, next, "GetShardIterator", `{
		"StreamArn": "`+arn+`",
		"ShardId": "`+shardID+`",
		"ShardIteratorType": "AFTER_SEQUENCE_NUMBER",
		"SequenceNumber": "`+resumeAfter+`"}`)
	if code != 200 {
		t.Fatalf("GetShardIterator AFTER_SEQUENCE_NUMBER: %d %v", code, doc)
	}
	iter, _ := doc["ShardIterator"].(string)
	code, doc = streamsCall(t, next, "GetRecords", `{"ShardIterator": "`+iter+`"}`)
	if code != 200 {
		t.Fatalf("GetRecords: %d %v", code, doc)
	}
	records, _ := doc["Records"].([]any)
	got := sequenceNumbers(t, records)
	// The second pre-restart record AND the one written after it: two,
	// in order, with nothing replayed and nothing skipped.
	if len(got) != 2 {
		t.Fatalf("resuming after %s returned %d records, want 2 (the one after it "+
			"and the one written since): %v", resumeAfter, len(got), got)
	}
	if got[0] != read[1] {
		t.Errorf("resuming after %s gave %s first, want the record that followed it (%s) -- "+
			"a skipped record is the silent failure this guards", resumeAfter, got[0], read[1])
	}
	for _, n := range got {
		if n == resumeAfter {
			t.Errorf("resuming after %s replayed it", resumeAfter)
		}
	}
}

// A sequence number has to be wide enough for a real client to send back.
//
// botocore validates it CLIENT-SIDE: `--sequence-number 1` is refused
// with "Invalid length for parameter SequenceNumber, value: 1, valid min
// length: 21" before a request is made. So a consumer could not resume
// from a Nimbus sequence number at all, however correct the server was --
// found with aws-cli against a live Nimbus, and invisible to every test
// in this package, because they call the API directly and skip the
// client-side model.
func TestASequenceNumberIsWideEnoughForARealClient(t *testing.T) {
	s, _ := newStreamServer(t, "", nil)
	arn := makeStreamTable(t, s, "orders", "NEW_IMAGE")
	putStreamItem(t, s, "orders", "a")

	for _, n := range sequenceNumbers(t, recordsFrom(t, s, arn)) {
		if len(n) < sequenceNumberWidth {
			t.Errorf("sequence number %q is %d characters; botocore refuses anything "+
				"under %d, so a consumer cannot resume from it", n, len(n), sequenceNumberWidth)
		}
	}

	// And the number a shard advertises as its start, which a consumer
	// reads from DescribeStream and may send straight back.
	code, doc := streamsCall(t, s, "DescribeStream", `{"StreamArn": "`+arn+`"}`)
	if code != 200 {
		t.Fatalf("DescribeStream: %d %v", code, doc)
	}
	desc, _ := doc["StreamDescription"].(map[string]any)
	shards, _ := desc["Shards"].([]any)
	shard, _ := shards[0].(map[string]any)
	rng, _ := shard["SequenceNumberRange"].(map[string]any)
	start, _ := rng["StartingSequenceNumber"].(string)
	if len(start) < sequenceNumberWidth {
		t.Errorf("StartingSequenceNumber %q is %d characters, want at least %d",
			start, len(start), sequenceNumberWidth)
	}

	// A padded number still resolves as an iterator position: leading
	// zeros must parse back to the same value, or resuming would break in
	// the other direction.
	code, doc = streamsCall(t, s, "GetShardIterator", `{
		"StreamArn": "`+arn+`",
		"ShardId": "`+str(shard["ShardId"])+`",
		"ShardIteratorType": "AFTER_SEQUENCE_NUMBER",
		"SequenceNumber": "`+start+`"}`)
	if code != 200 {
		t.Errorf("a padded sequence number was not accepted as a position: %d %v", code, doc)
	}
}

// A shutdown BEFORE the first tick must still write.
//
// This is the case that failed in practice: killing Nimbus within three
// seconds of a write left no file at all, while waiting four seconds for
// a tick wrote one. The flusher goroutine was woken by the cancel, took
// the dirty set under the lock and then wrote outside it -- so
// `Shutdown`'s own flush found nothing to do, and nobody waits for that
// goroutine. The final flush belongs to `Shutdown`, which is synchronous
// and ordered; the goroutine now only ticks.
//
// **This test pins the behaviour, not the cause.** In-process the racing
// goroutine usually completes its write before the assertion, so putting
// the race back does NOT fail here -- verified by doing it. What fails is
// the real binary: killing it within a tick of a write left no file, and
// does not now. The test is still worth having, because a shutdown that
// wrote nothing at all would fail it.
func TestAShutdownBeforeTheFirstTickStillWrites(t *testing.T) {
	dir := t.TempDir()
	s, _ := newStreamServer(t, dir, nil)
	stop := s.Start()
	makeStreamTable(t, s, "orders", "NEW_IMAGE")
	putStreamItem(t, s, "orders", "a")

	// Exactly main's order: cancel the background workers, then Shutdown.
	stop()
	s.Shutdown(context.Background())

	entries, err := os.ReadDir(filepath.Join(dir, "streams"))
	if err != nil {
		t.Fatalf("nothing was written at all: %v", err)
	}
	found := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), streamFileSuffix) {
			found = true
		}
	}
	if !found {
		t.Errorf("a shutdown within a tick of a write left no %s file: %v",
			streamFileSuffix, entries)
	}
}
