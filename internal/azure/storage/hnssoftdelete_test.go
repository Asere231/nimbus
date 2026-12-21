package storage

import (
	"strings"
	"testing"
	"time"
)

// Blob soft delete on an account with a hierarchical namespace. Microsoft's
// "Soft delete for blobs" overview, read 2026-12-20: "If you delete a
// directory ... the directory and all its contents are marked as
// soft-deleted. You can only access the soft-deleted directory"; Undelete Blob
// restores "a soft-deleted directory and all its contents"; Path - Create that
// renames over a path soft-deletes what it replaces; and "On accounts with a
// hierarchical namespace, soft delete protects against deletes only.
// Overwrites aren't captured". Until 2026-12-20 Nimbus refused the setting.

func softLake(t *testing.T) (lakeT, *time.Time) {
	t.Helper()
	l := newLake(t, true)
	now := time.Now().UTC()
	l.h.now = func() time.Time { return now }
	l.h.AccountSettings = func(string) AccountSettings { return AccountSettings{HNS: true, BlobRetention: 7} }
	return l, &now
}

// deleted is the deleted paths' names and deletion ids, as the datalake SDK
// asks for them: the blob endpoint's listing with showonly=deleted.
func (l lakeT) deleted() map[string]string {
	l.t.Helper()
	rec := l.blob("GET", "?restype=container&comp=list&showonly=deleted", "")
	if rec.Code != 200 {
		l.t.Fatalf("list deleted = %d %s", rec.Code, rec.Body)
	}
	out := map[string]string{}
	for _, e := range strings.Split(rec.Body.String(), "<Blob>")[1:] {
		name := between(e, "<Name>", "</Name>")
		if !strings.Contains(e, "<Deleted>true</Deleted>") {
			l.t.Errorf("showonly=deleted listed %s, which is not deleted", name)
		}
		out[name] = between(e, "<DeletionId>", "</DeletionId>")
	}
	return out
}

func between(s, a, b string) string {
	_, rest, _ := strings.Cut(s, a)
	v, _, _ := strings.Cut(rest, b)
	return v
}

func TestADeletedFileOnAHierarchicalNamespaceComesBack(t *testing.T) {
	l, _ := softLake(t)
	l.put("f.txt", "hello")
	wantStatus(t, "delete", l.dfs("DELETE", "f.txt", ""), 200, "")
	wantStatus(t, "read after delete", l.dfs("GET", "f.txt", ""), 404, "PathNotFound")
	gone := l.deleted()
	id, ok := gone["f.txt"]
	if !ok || id == "" {
		t.Fatalf("deleted paths: %v", gone)
	}
	wantStatus(t, "wrong id", l.blob("PUT", "f.txt?comp=undelete", "", "x-ms-undelete-source", "f.txt?deletionid=1"), 404, "BlobNotFound")
	rec := l.blob("PUT", "f.txt?comp=undelete", "", "x-ms-undelete-source", "f.txt?deletionid="+id)
	if rec.Code != 200 || rec.Header().Get("x-ms-resource-type") != "file" {
		t.Fatalf("undelete = %d %q %s", rec.Code, rec.Header().Get("x-ms-resource-type"), rec.Body)
	}
	if got := l.dfs("GET", "f.txt", "").Body.String(); got != "hello" {
		t.Errorf("came back as %q", got)
	}
}

func TestADeletedDirectoryHidesAndRestoresItsContents(t *testing.T) {
	l, _ := softLake(t)
	wantStatus(t, "mkdir", l.dfs("PUT", "d?resource=directory", ""), 201, "")
	l.put("d/a.txt", "a")
	l.put("d/sub/b.txt", "b")
	wantStatus(t, "delete d", l.dfs("DELETE", "d?recursive=true", ""), 200, "")
	gone := l.deleted()
	if len(gone) != 1 || gone["d"] == "" {
		t.Fatalf("only the directory is listed as deleted, got %v", gone)
	}
	// "You can only access the soft-deleted directory."
	wantStatus(t, "undelete a file inside", l.blob("PUT", "d/a.txt?comp=undelete", ""), 404, "BlobNotFound")
	rec := l.blob("PUT", "d?comp=undelete", "", "x-ms-undelete-source", "d?deletionid="+gone["d"])
	if rec.Code != 200 || rec.Header().Get("x-ms-resource-type") != "directory" {
		t.Fatalf("undelete d = %d %q %s", rec.Code, rec.Header().Get("x-ms-resource-type"), rec.Body)
	}
	if got := l.dfs("GET", "d/sub/b.txt", "").Body.String(); got != "b" {
		t.Errorf("d/sub/b.txt came back as %q", got)
	}
	if len(l.deleted()) != 0 {
		t.Errorf("something is still deleted: %v", l.deleted())
	}
}

func TestDeletedPathsExpireTogether(t *testing.T) {
	l, now := softLake(t)
	wantStatus(t, "mkdir", l.dfs("PUT", "d?resource=directory", ""), 201, "")
	l.put("d/a.txt", "a")
	wantStatus(t, "delete d", l.dfs("DELETE", "d?recursive=true", ""), 200, "")
	*now = now.Add(8 * 24 * time.Hour)
	if len(l.deleted()) != 0 {
		t.Errorf("past the retention: %v", l.deleted())
	}
	wantStatus(t, "undelete", l.blob("PUT", "d?comp=undelete", ""), 404, "BlobNotFound")
}

func TestAnOverwriteOnAHierarchicalNamespaceIsNotKept(t *testing.T) {
	l, _ := softLake(t)
	l.put("f.txt", "one")
	wantStatus(t, "put blob over it", l.blob("PUT", "f.txt", "two", "x-ms-blob-type", "BlockBlob"), 201, "")
	if gone := l.deleted(); len(gone) != 0 {
		t.Errorf("an overwrite was kept: %v", gone)
	}
	if body := l.blob("GET", "?restype=container&comp=list&include=deleted,snapshots", "").Body.String(); strings.Contains(body, "<Snapshot>") {
		t.Errorf("an overwrite was kept as a snapshot: %s", body)
	}
}

func TestARenameOverAPathSoftDeletesIt(t *testing.T) {
	l, _ := softLake(t)
	l.put("old.txt", "old")
	l.put("new.txt", "new")
	wantStatus(t, "rename", l.dfs("PUT", "old.txt", "", "x-ms-rename-source", "/fs/new.txt"), 201, "")
	if _, ok := l.deleted()["old.txt"]; !ok {
		t.Fatalf("the replaced path is not soft-deleted: %v", l.deleted())
	}
	if got := l.dfs("GET", "old.txt", "").Body.String(); got != "new" {
		t.Errorf("old.txt reads %q", got)
	}
}

func TestWithoutSoftDeleteAHierarchicalDeleteIsForGood(t *testing.T) {
	l := newLake(t, true)
	l.put("f.txt", "x")
	wantStatus(t, "delete", l.dfs("DELETE", "f.txt", ""), 200, "")
	if rec := l.blob("GET", "?restype=container&comp=list&showonly=deleted", ""); strings.Contains(rec.Body.String(), "<Blob>") {
		t.Errorf("listed: %s", rec.Body)
	}
}

// A deleted directory and what it took survive a restart as they were. The
// first live run lost them: the contents were never written, as the listing
// that persistence walks hid them.
func TestADeletedDirectorySurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() lakeT {
		store := NewStore()
		if err := store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		a := store.CreateAccount("stlake")
		h := NewHandler(store)
		h.Suffix = "storage.nimbus.localhost:4701"
		h.AccountSettings = func(string) AccountSettings { return AccountSettings{HNS: true, BlobRetention: 7} }
		return lakeT{t, h, a}
	}
	l := open()
	wantStatus(t, "filesystem", ask(t, l.h, l.a, ServiceDFS, "PUT", "/fs?resource=filesystem", ""), 201, "")
	wantStatus(t, "mkdir", l.dfs("PUT", "d?resource=directory", ""), 201, "")
	l.put("d/a.txt", "a")
	wantStatus(t, "delete d", l.dfs("DELETE", "d?recursive=true", ""), 200, "")
	id := l.deleted()["d"]

	l = open()
	if got := l.deleted(); len(got) != 1 || got["d"] != id {
		t.Fatalf("after a restart the deleted paths are %v, want d with id %s", got, id)
	}
	wantStatus(t, "d is not live", l.dfs("GET", "d", ""), 404, "PathNotFound")
	wantStatus(t, "undelete", l.blob("PUT", "d?comp=undelete", "", "x-ms-undelete-source", "d?deletionid="+id), 200, "")
	if got := l.dfs("GET", "d/a.txt", "").Body.String(); got != "a" {
		t.Errorf("d/a.txt after a restart and an undelete: %q", got)
	}
}
