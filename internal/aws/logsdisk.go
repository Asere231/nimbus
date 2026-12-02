package aws

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Asere231/nimbus/internal/datadir"
	"github.com/Asere231/nimbus/internal/fsname"
)

// CloudWatch log events on disk, with --persist.
//
// # Why this changed
//
// `logStore` said events were in memory "deliberately: logs are the one
// thing nobody expects to survive a restart of the service that wrote
// them, and a file per stream would be a lot of small writes". Both halves
// turned out to be answerable:
//
//   - With `--persist` the service DOES survive. Containers outlive the
//     process on purpose, so a Lambda is still running and still the same
//     function after a restart -- it is Nimbus that restarted, not the
//     thing that wrote the lines. Its past output vanishing is a real
//     loss, not a tidy one.
//   - A file per STREAM would be many small writes. A file per GROUP,
//     flushed on a timer, is what Log Analytics already does for a
//     workspace's rows, and that store rewrites every three seconds
//     without trouble.
//
// The deciding argument is the one that made Log Analytics persist in the
// first place: a query that comes back empty is indistinguishable from
// "nothing has been logged yet". `aws logs filter-log-events` on a
// function that really did run should not look the same as one that never
// has, and nothing in the answer says which it was. Two stores of the
// same kind answering differently was an inconsistency rather than a
// decision.
//
// Without `--persist` nothing is written and nothing is read, exactly as
// before.

// logFileSuffix is what a group's events are stored under.
//
// It ends in "%" so it can never collide with an encoded group name:
// fsname escapes a percent sign, so no name it produces ends in a bare
// one. The S3 object store learned this the expensive way, when its
// ".json" sidecar swallowed every object key ending in .json.
//
// The encoding is not decoration here: a log group is named
// `/aws/lambda/<fn>`, so the name is full of slashes and would otherwise
// be a path.
const logFileSuffix = ".logs%"

// logsDir is where a group's events live, beside the rest of the state.
func logsDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "logs")
}

func logFileName(group string) (string, bool) {
	if group == "" {
		return "", false
	}
	return fsname.EncodeFlat(strings.ToLower(group)) + logFileSuffix, true
}

// flush writes every group whose events have changed since the last call.
//
// Dirty-tracked rather than writing everything: a Lambda printing steadily
// touches one group, and rewriting every group on every tick would make
// the cost grow with how much history there is rather than with how much
// changed.
func (l *logStore) flush() {
	// One flush at a time, and never beside a load -- see
	// logStore.writeMu.
	l.writeMu.Lock()
	defer l.writeMu.Unlock()

	l.mu.Lock()
	dir := l.dir
	if dir == "" || len(l.dirty) == 0 {
		l.mu.Unlock()
		return
	}
	// Snapshot what to write while holding the lock, then write OUTSIDE
	// it: a slow disk must not stall a PutLogEvents, which is the same
	// reason Log Analytics writes outside its own lock.
	type pending struct {
		group  string
		events map[string][]logEvent
	}
	var work []pending
	for group := range l.dirty {
		streams, ok := l.streams[group]
		if !ok {
			continue
		}
		copied := make(map[string][]logEvent, len(streams))
		for name, events := range streams {
			copied[name] = append([]logEvent(nil), events...)
		}
		work = append(work, pending{group: group, events: copied})
	}
	l.dirty = map[string]bool{}
	l.mu.Unlock()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("nimbus: could not persist log events: %v", err)
		return
	}
	for _, p := range work {
		writeLogGroup(dir, p.group, p.events)
	}
}

func writeLogGroup(dir, group string, streams map[string][]logEvent) {
	name, ok := logFileName(group)
	if !ok {
		return
	}
	data, err := json.Marshal(streams)
	if err != nil {
		return
	}
	// Temporary file and rename, because this is rewritten repeatedly: a
	// process killed mid-write would otherwise leave a truncated file
	// where a whole one was, and the next start would read nothing.
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("nimbus: could not persist log group %s: %v", group, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("nimbus: could not persist log group %s: %v", group, err)
	}
}

// removeLogGroupFile drops a deleted group's events from disk, so a group
// created again under the same name does not inherit them.
func (l *logStore) removeLogGroupFile(group string) {
	l.mu.Lock()
	dir := l.dir
	delete(l.dirty, group)
	l.mu.Unlock()
	if dir == "" {
		return
	}
	if name, ok := logFileName(group); ok {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// load reads events back for the groups that EXIST.
//
// Called after reattachLogGroups, and only for groups already in the
// index: a file whose group is no longer a resource must not resurrect it,
// because DescribeLogGroups reads this map and would then report a group
// Terraform does not know about. Such a file is counted and reported
// rather than ignored in silence, which is the rule every other store's
// data directory follows.
func (l *logStore) load() {
	// Against flush, because load deletes the stale `.tmp` files a flush
	// in progress legitimately has on disk -- see logStore.writeMu.
	l.writeMu.Lock()
	defer l.writeMu.Unlock()

	l.mu.Lock()
	dir := l.dir
	known := make(map[string]string, len(l.streams))
	for group := range l.streams {
		if name, ok := logFileName(group); ok {
			known[name] = group
		}
	}
	l.mu.Unlock()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	ignored := 0
	for _, e := range entries {
		if e.IsDir() {
			ignored++
			continue
		}
		if !strings.HasSuffix(e.Name(), logFileSuffix) {
			// A .tmp left by a process killed mid-write is expected
			// rather than stray, so it goes quietly instead of being
			// reported as something a person should look at.
			if strings.HasSuffix(e.Name(), ".tmp") {
				_ = os.Remove(filepath.Join(dir, e.Name()))
				continue
			}
			ignored++
			continue
		}
		group, isKnown := known[e.Name()]
		if !isKnown {
			ignored++
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			ignored++
			continue
		}
		var streams map[string][]logEvent
		if json.Unmarshal(data, &streams) != nil {
			ignored++
			continue
		}
		l.mu.Lock()
		if l.streams[group] == nil {
			l.streams[group] = map[string][]logEvent{}
		}
		for name, events := range streams {
			// Bounded on load as well as on append, so a file written by
			// a build with a larger limit cannot exceed this one's.
			if len(events) > defaultLogStore {
				events = events[len(events)-defaultLogStore:]
			}
			l.streams[group][name] = events
		}
		l.mu.Unlock()
	}
	datadir.ReportIgnored("cloudwatch logs", dir, ignored)
}
