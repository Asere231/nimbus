package storage

import (
	"strings"
	"testing"
	"time"
)

const accessHeader = "x-ms-last-access-time"

func (k *keeper) seen(path string, at time.Time) {
	k.t.Helper()
	want := ""
	if !at.IsZero() {
		want = httpTime(at)
	}
	if got := k.want(200, "HEAD", path, nil).Header().Get(accessHeader); got != want {
		k.t.Errorf("%s was last accessed %q, want %q", path, got, want)
	}
}

func TestLastAccessTime(t *testing.T) {
	k := newKeeper(t, 0)
	start := k.now
	k.put("old", "x")
	k.want(200, "GET", "/disks/old", nil)
	k.set.LastAccess = true
	k.seen("/disks/old", time.Time{}) // not read since it was turned on
	k.want(200, "GET", "/disks/old?comp=metadata", nil)
	k.want(200, "GET", "/disks/old?comp=tags", nil)
	k.want(416, "GET", "/disks/old", map[string]string{"Range": "bytes=50-60"})
	k.seen("/disks/old", time.Time{})
	if h := k.want(200, "GET", "/disks/old", nil).Header(); h.Get(accessHeader) != httpTime(start) {
		t.Errorf("the read answers %q", h.Get(accessHeader))
	}
	// One read a day counts.
	k.now = start.Add(23 * time.Hour)
	k.want(200, "GET", "/disks/old", nil)
	k.seen("/disks/old", start)
	k.now = start.Add(24 * time.Hour)
	k.want(200, "GET", "/disks/old", nil)
	k.seen("/disks/old", k.now)
	// Every write does.
	k.now = k.now.Add(time.Hour)
	k.put("old", "y")
	k.seen("/disks/old", k.now)
	k.now = k.now.Add(time.Hour)
	k.want(200, "PUT", "/disks/old?comp=metadata", map[string]string{"x-ms-meta-k": "v"})
	k.seen("/disks/old", k.now)
	k.now = k.now.Add(time.Hour)
	blobCall(t, k.h, k.a, "PUT", "/disks/old?comp=block&blockid=MDE=", "z", nil)
	blobCall(t, k.h, k.a, "PUT", "/disks/old?comp=blocklist", `<BlockList><Latest>MDE=</Latest></BlockList>`, nil)
	k.seen("/disks/old", k.now)

	list := func() string { return k.do("GET", "/disks?restype=container&comp=list", nil).Body.String() }
	if body := list(); !strings.Contains(body, "<LastAccessTime>"+httpTime(k.now)+"</LastAccessTime>") {
		t.Errorf("the listing: %s", body)
	}
	k.set.LastAccess = false
	k.seen("/disks/old", time.Time{})
	if strings.Contains(list(), "LastAccessTime") {
		t.Error("listed with tracking off")
	}
}

func TestOnlyACurrentBlockBlobHasALastAccessTime(t *testing.T) {
	k := newVersioned(t)
	k.set.LastAccess = true
	k.want(201, "PUT", "/disks/log", map[string]string{"x-ms-blob-type": "AppendBlob"})
	k.want(200, "GET", "/disks/log", nil)
	k.seen("/disks/log", time.Time{})
	v := k.write("a", "one")
	k.write("a", "two")
	snap := k.want(201, "PUT", "/disks/a?comp=snapshot", nil).Header().Get("x-ms-snapshot")
	k.now = k.now.Add(time.Minute)
	k.want(200, "PUT", "/disks/a?comp=metadata", map[string]string{"x-ms-meta-k": "v"})
	k.seen("/disks/a", k.now)
	for _, path := range []string{at("a", v), "/disks/a?snapshot=" + snap} {
		k.want(200, "GET", path, nil)
		k.seen(path, time.Time{})
	}
}

func TestLastAccessTimeSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	k := newKeeper(t, 0)
	if err := k.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.put("a", "x")
	k.set.LastAccess = true
	read := k.now
	k.want(200, "GET", "/disks/a", nil) // the last thing that happens
	again := NewStore()
	if err := again.Persist(dir); err != nil {
		t.Fatal(err)
	}
	k.h.store, k.a = again, again.Account("stnimbus")
	k.now = read.Add(time.Hour)
	k.want(200, "GET", "/disks/a", nil)
	k.seen("/disks/a", read)
}
