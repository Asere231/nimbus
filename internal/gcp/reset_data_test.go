package gcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/datadir/datadirtest"
)

const left = "left-from-before"

func makeResetNames(t *testing.T, s *Server) {
	t.Helper()
	makeVersionedBucket(t, s, "kept", true)
	must(t, s, http.MethodPut, topicPath, `{"messageRetentionDuration":"3600s"}`)
	must(t, s, http.MethodPut, subPath, `{"topic":"projects/nimbus-local/topics/nimbus-events"}`)
}

// fillGCP puts the mark into everything GCP keeps beside its resources.
func fillGCP(t *testing.T, s *Server) {
	t.Helper()
	makeResetNames(t, s)
	putObjectBytes(t, s, "kept", "a/file.txt", left)
	putObjectBytes(t, s, "kept", "a/file.txt", left+" again")
	s.objects.newUpload(&uploadSession{bucket: "kept", name: "big"})
	must(t, s, http.MethodPost, topicPath+":publish", `{"messages":[{"data":"aGk=","attributes":{"k":"`+left+`"}}]}`)
	must(t, s, http.MethodPut, "/v1/projects/nimbus-local/snapshots/snap", `{"subscription":"projects/nimbus-local/subscriptions/nimbus-sub"}`)
	s.messages.flush()
}

// A bucket made again after a Reset still held its old files (measured
// 2026-12-24 for S3), and so did every other store: only the records went.
func TestAResetEmptiesWhatGCPKeeps(t *testing.T) {
	dir := t.TempDir()
	s, _ := newPubsubServer(t, dir, nil)
	fillGCP(t, s)
	before := strings.Join(datadirtest.Holding(t, dir, left), "\n")
	if !strings.Contains(before, "gcs") || strings.Count(before, "pubsub") != 3 {
		t.Fatalf("the test left too little: %v", before)
	}
	s.store.Reset()
	s.messages.flush()
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}
	if len(s.objects.uploads) != 0 {
		t.Error("an upload is left")
	}

	makeResetNames(t, s)
	if doc := must(t, s, http.MethodGet, "/storage/v1/b/kept/o?versions=true", ""); doc["items"] != nil && len(doc["items"].([]any)) != 0 {
		t.Errorf("the new bucket has old objects: %v", doc)
	}
	if got := pullMessages(t, s); len(got) != 0 {
		t.Errorf("the new subscription has old messages: %v", got)
	}
	if n := len(s.messages.unacked("projects/nimbus-local/snapshots/snap", leasePolicy{})); n != 0 {
		t.Errorf("a snapshot made again would hold %d old messages", n)
	}
}

// Files whose owner went with an earlier Reset, before a Reset emptied
// anything.
func TestAResetTakesFilesNobodyOwns(t *testing.T) {
	dir := t.TempDir()
	first, _ := newPubsubServer(t, dir, nil)
	fillGCP(t, first)
	s, _ := newPubsubServer(t, dir, nil) // the records are gone, the files are not
	s.store.Reset()
	if after := datadirtest.Holding(t, dir, left); len(after) != 0 {
		t.Errorf("still on disk: %v", after)
	}
}

// What is made while a Reset stops containers is kept, with what is in it.
func TestAResetKeepsTheDataOfWhatWasMadeWhileItRan(t *testing.T) {
	dir := t.TempDir()
	s, _ := newPubsubServer(t, dir, nil)
	s.store.BeforeReset(func() { fillGCP(t, s) })
	s.store.Reset()
	if data, _, ok := s.objects.get("kept", "a/file.txt"); !ok || string(data) != left+" again" {
		t.Errorf("the file of a new bucket reads %q", data)
	}
	if got := pullMessages(t, s); len(got) != 1 {
		t.Errorf("a new subscription has %d messages, and one was published", len(got))
	}
	s.messages.flush()
	if n := len(datadirtest.Holding(t, dir, left)); n < 5 {
		t.Errorf("only %d of the new files are left", n)
	}
}
