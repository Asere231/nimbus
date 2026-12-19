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

// Log events survive a restart with --persist.
//
// Before this they did not, and the failure was the quiet kind: `aws logs
// filter-log-events` on a function that really had run came back empty,
// which is indistinguishable from one that never has. Log Analytics rows
// already persisted for exactly that reason, so two stores of the same
// kind were answering differently.

// newLogServer builds a server whose log store writes to dir.
func newLogServer(t *testing.T, dir string) *Server {
	t.Helper()
	bus := core.NewBus(100)
	store, err := core.NewStore(bus, "")
	if err != nil {
		t.Fatal(err)
	}
	s := New(Config{PublicURL: "http://localhost:4702", DataDir: dir}, store, bus)
	f := docker.NewFakeFor(t)
	f.Unavailable = true
	s.UseDocker(f)
	return s
}

const logGroupName = "/aws/lambda/persisted"

// putEvents writes a line through the real API, so the test exercises the
// path a client takes rather than the store directly.
func putOneEvent(t *testing.T, s *Server, message string) {
	t.Helper()
	code, body := logsCall(t, s, "PutLogEvents", `{
		"logGroupName": "`+logGroupName+`",
		"logStreamName": "s1",
		"logEvents": [{"timestamp": 1700000000000, "message": "`+message+`"}]
	}`)
	if code != 200 {
		t.Fatalf("PutLogEvents: %d %s", code, body)
	}
}

// logsCall reuses the package's existing CloudWatch helper rather than
// writing a second one, and returns the body as a string because these
// assertions are about whether a line is there at all.
func logsCall(t *testing.T, s *Server, action, body string) (int, string) {
	t.Helper()
	rec, _ := logs(t, s, action, body)
	return rec.Code, rec.Body.String()
}

func TestLogEventsSurviveARestart(t *testing.T) {
	dir := t.TempDir()

	s := newLogServer(t, dir)
	if code, body := logsCall(t, s, "CreateLogGroup",
		`{"logGroupName": "`+logGroupName+`"}`); code != 200 {
		t.Fatalf("CreateLogGroup: %d %s", code, body)
	}
	putOneEvent(t, s, "before the restart")

	// The flush is on a timer in production; here it is driven directly,
	// because a test that waited three seconds for a ticker would be slow
	// and would still be a timing guess.
	s.logs.flush()

	// A file per GROUP, named through fsname -- a group name is full of
	// slashes and would otherwise be a path.
	entries, err := os.ReadDir(filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatalf("no logs directory: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), logFileSuffix) {
		t.Fatalf("expected one %s file, got %v", logFileSuffix, names(entries))
	}
	if strings.Contains(entries[0].Name(), "/") {
		t.Errorf("the file name is a path: %q", entries[0].Name())
	}

	// The restart. A SECOND server over the same directory, which is what
	// a restart is -- and the group has to be in the store for the events
	// to be restored, so the resource is recreated the way a reloaded
	// state file would provide it.
	next := newLogServer(t, dir)
	if code, body := logsCall(t, next, "CreateLogGroup",
		`{"logGroupName": "`+logGroupName+`"}`); code != 200 && code != 400 {
		t.Fatalf("recreating the group: %d %s", code, body)
	}
	// Through the cloud's own reattach rather than by calling
	// `reattachLogGroups` and `logs.load` directly. Calling them proves
	// the functions and not the WIRING -- the trap that left
	// `vm.Engine.Reattach` unit-tested and called by nobody. This test
	// did exactly that until the stream store's version of it was
	// written and the difference became obvious.
	next.reattach(context.Background())

	code, body := logsCall(t, next, "GetLogEvents",
		`{"logGroupName": "`+logGroupName+`", "logStreamName": "s1"}`)
	if code != 200 {
		t.Fatalf("GetLogEvents after the restart: %d %s", code, body)
	}
	if !strings.Contains(body, "before the restart") {
		t.Errorf("the events did not survive the restart:\n%s", body)
	}
}

// A log group name need not begin with a slash, and may contain one:
// `my/group` is legal in CloudWatch. Handed to fsname.Encode that becomes
// a nested PATH and the write fails with "no such file or directory" --
// which is how this was found, in the Pub/Sub store that followed. Every
// group an example creates starts with "/aws/", whose empty leading
// segment sends Encode down its flat path anyway, so nothing here caught
// it.
func TestALogGroupNameContainingASlashIsStillOneFile(t *testing.T) {
	dir := t.TempDir()
	s := newLogServer(t, dir)

	const slashed = "my/group"
	if code, body := logsCall(t, s, "CreateLogGroup",
		`{"logGroupName": "`+slashed+`"}`); code != 200 {
		t.Fatalf("CreateLogGroup: %d %s", code, body)
	}
	if code, body := logsCall(t, s, "PutLogEvents", `{
		"logGroupName": "`+slashed+`",
		"logStreamName": "s1",
		"logEvents": [{"timestamp": 1700000000000, "message": "nested name"}]
	}`); code != 200 {
		t.Fatalf("PutLogEvents: %d %s", code, body)
	}
	s.logs.flush()

	entries, err := os.ReadDir(filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatalf("no logs directory: %v", err)
	}
	found := false
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("the group was written as a directory: %q", e.Name())
		}
		if strings.HasSuffix(e.Name(), logFileSuffix) {
			found = true
		}
	}
	if !found {
		t.Errorf("no %s file was written for %q: %v", logFileSuffix, slashed, names(entries))
	}
}

// A group that is GONE must not come back, because DescribeLogGroups reads
// the in-memory index: a stray file would report a group Terraform does
// not know about. The file is reported as ignored rather than dropped in
// silence, which is every other store's rule for its data directory.
func TestADeletedGroupsEventsDoNotResurrectIt(t *testing.T) {
	dir := t.TempDir()

	s := newLogServer(t, dir)
	logsCall(t, s, "CreateLogGroup", `{"logGroupName": "`+logGroupName+`"}`)
	putOneEvent(t, s, "doomed")
	s.logs.flush()

	// Deleting the group takes its file with it, or a group created again
	// under the same name would inherit these lines.
	if code, body := logsCall(t, s, "DeleteLogGroup",
		`{"logGroupName": "`+logGroupName+`"}`); code != 200 {
		t.Fatalf("DeleteLogGroup: %d %s", code, body)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "logs")); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), logFileSuffix) {
				t.Errorf("deleting the group left %s behind", e.Name())
			}
		}
	}

	// And a file for a group nothing knows about does not invent one.
	writeLogGroup(filepath.Join(dir, "logs"), "/aws/lambda/ghost",
		map[string][]logEvent{"s1": {{Timestamp: 1, Message: "orphan"}}})
	next := newLogServer(t, dir)
	next.reattach(context.Background())
	if code, body := logsCall(t, next, "DescribeLogGroups", `{}`); code == 200 &&
		strings.Contains(body, "ghost") {
		t.Errorf("an orphaned file resurrected a group:\n%s", body)
	}
}

// Nothing is written without --persist, which is what the old behaviour
// was for every mode.
func TestWithoutPersistNoLogFilesAreWritten(t *testing.T) {
	s := newLogServer(t, "")
	logsCall(t, s, "CreateLogGroup", `{"logGroupName": "`+logGroupName+`"}`)
	putOneEvent(t, s, "memory only")
	s.logs.flush() // a no-op, and must not panic

	if s.logs.dir != "" {
		t.Errorf("the log store has a directory without --persist: %q", s.logs.dir)
	}
	code, body := logsCall(t, s, "GetLogEvents",
		`{"logGroupName": "`+logGroupName+`", "logStreamName": "s1"}`)
	if code != 200 || !strings.Contains(body, "memory only") {
		t.Errorf("in-memory logs stopped working: %d %s", code, body)
	}
}

func names(entries []os.DirEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}
