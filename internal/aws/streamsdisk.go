package aws

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// A table's stream records on disk, with --persist.
//
// # Why this changed
//
// `docs/ROADMAP.md` said records "do not survive a restart, which is what
// a real stream's 24-hour expiry produces anyway". A 24-hour expiry and
// losing everything to a five-second process restart are not the same
// thing: a consumer that was mid-stream comes back to an empty one, which
// is indistinguishable from a table nothing has written to. The same
// argument that moved Log Analytics' rows, CloudWatch's events and
// Pub/Sub's backlogs.
//
// # The SEQUENCE NUMBER is the whole difficulty
//
// A shard iterator is a position in the sequence, and
// `AFTER_SEQUENCE_NUMBER` means "everything newer than this". So a
// counter that restarted at zero would issue numbers a consumer has
// already seen, and that consumer would either skip new records or replay
// old ones -- silently, which is the worst kind.
//
// This is the GCS generation-number lesson exactly: **never reuse a
// number, and seed the counter from the highest one found on disk at
// load** rather than from what the store happens to hold. That also means
// no separate counter file to keep in step: the records carry their own
// numbers, and the counter is derived from them.
//
// `trimmed` is persisted for the same reason -- it is what keeps a
// sequence number meaningful after the buffer has wrapped.

// streamFileSuffix is what a table's records are stored under. It ends in
// "%" so it can never collide with an encoded table name.
const streamFileSuffix = ".stream%"

// streamsDir is where records live, beside the rest of the state.
func streamsDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "streams")
}

func streamFileName(table string) (string, bool) {
	if table == "" {
		return "", false
	}
	// Flat: a table name cannot contain a slash in real DynamoDB, but
	// EncodeFlat says so rather than relying on it -- the other two
	// stores of this kind learned that the hard way.
	return fsname.EncodeFlat(strings.ToLower(table)) + streamFileSuffix, true
}

// storedStream is a table's records as they are written.
//
// `streamRecord.sequence` is unexported, so it cannot be marshalled with
// the rest of the struct -- and it is the one field a restart cannot do
// without. Hence a shape of its own rather than a tag.
type storedStream struct {
	Trimmed int64                `json:"trimmed"`
	Records []storedStreamRecord `json:"records"`
}

type storedStreamRecord struct {
	Record   streamRecord `json:"record"`
	Sequence int64        `json:"sequence"`
}

// flush writes every table whose records have changed.
func (s *streamStore) flush() {
	// One flush at a time, start to finish -- see streamStore.writeMu. A
	// Shutdown that arrives while a tick is writing waits here, so by the
	// time it looks at the dirty set the tick's rename has happened.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	dir := s.dir
	if dir == "" || len(s.dirty) == 0 {
		s.mu.Unlock()
		return
	}
	work := map[string]storedStream{}
	for table := range s.dirty {
		records, ok := s.records[table]
		if !ok {
			continue
		}
		out := storedStream{Trimmed: s.trimmed[table]}
		for _, r := range records {
			out.Records = append(out.Records, storedStreamRecord{Record: r, Sequence: r.sequence})
		}
		work[table] = out
	}
	s.dirty = map[string]bool{}
	s.mu.Unlock()

	// Written OUTSIDE the lock: a slow disk must not stall a PutItem.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("nimbus: could not persist stream records: %v", err)
		return
	}
	for table, stored := range work {
		writeStreamRecords(dir, table, stored)
	}
}

func writeStreamRecords(dir, table string, stored storedStream) {
	name, ok := streamFileName(table)
	if !ok {
		return
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return
	}
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("nimbus: could not persist stream for %s: %v", table, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("nimbus: could not persist stream for %s: %v", table, err)
	}
}

// load reads records back for the tables that EXIST, and seeds the
// sequence counter from the highest number it finds.
//
// It takes writeMu for its whole run, because load and flush CANNOT
// overlap: load removes stale `.tmp` files -- the right cleanup for a
// temporary left by a killed process -- and a flush in progress has one
// of those on disk between its WriteFile and its Rename. Server.Start
// calls reattach, and so load, in a GOROUTINE, so on a loaded machine it
// really does land in that window: the rename then fails with ENOENT on a
// file load had just deleted, and the records are lost with nothing but a
// log line about a name that no longer exists. Measured with eight
// concurrent copies of the package's own shutdown test, where six failed.
func (s *streamStore) load(store *core.Store) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	dir := s.dir
	s.mu.Unlock()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	known := map[string]string{}
	for _, res := range store.List(func(r *core.Resource) bool {
		return r.Cloud == "aws" && r.Type == typeDynamoTable && r.Name != ""
	}) {
		if name, ok := streamFileName(res.Name); ok {
			known[name] = res.Name
		}
	}

	ignored := 0
	highest := int64(0)
	for _, e := range entries {
		if e.IsDir() {
			ignored++
			continue
		}
		if !strings.HasSuffix(e.Name(), streamFileSuffix) {
			if strings.HasSuffix(e.Name(), ".tmp") {
				_ = os.Remove(filepath.Join(dir, e.Name()))
				continue
			}
			ignored++
			continue
		}
		table, isKnown := known[e.Name()]
		if !isKnown {
			ignored++
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			ignored++
			continue
		}
		var stored storedStream
		if json.Unmarshal(data, &stored) != nil {
			ignored++
			continue
		}

		records := make([]streamRecord, 0, len(stored.Records))
		for _, sr := range stored.Records {
			r := sr.Record
			r.sequence = sr.Sequence
			if sr.Sequence > highest {
				highest = sr.Sequence
			}
			records = append(records, r)
		}
		if over := len(records) - streamRecordLimit; over > 0 {
			records = records[over:]
			stored.Trimmed += int64(over)
		}
		s.mu.Lock()
		s.records[table] = records
		s.trimmed[table] = stored.Trimmed
		s.mu.Unlock()
	}

	s.mu.Lock()
	// Seeded from the highest number on disk, never from zero, so no
	// sequence number is ever issued twice -- which is what a consumer's
	// AFTER_SEQUENCE_NUMBER iterator depends on.
	if highest > s.seq {
		s.seq = highest
	}
	s.mu.Unlock()
	datadir.ReportIgnored("dynamodb streams", dir, ignored)
}
