package storage

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Copy Blob from another account: pending until the bytes are there, and
// cancelled with Abort Copy Blob. Until 2026-12-24 every copy read success at
// once and `az storage blob copy cancel` was 400 InvalidUri.

// heldCopy is a copy of stother/docs/src.txt over docs/new, stopped before its
// first bytes until release is called.
type heldCopy struct {
	t       *testing.T
	h       *Handler
	dst     *Account
	src     *Account
	url     string
	id      string
	started *httptest.ResponseRecorder
	release func()
}

func holdCopies(h *Handler) (release func()) {
	gate := make(chan struct{})
	h.copyStep = func() { <-gate }
	done := false
	return func() {
		if !done {
			done = true
			close(gate)
		}
		h.WaitCopies(context.Background())
	}
}

func holdCopy(t *testing.T, hdr map[string]string, before func(h *Handler, dst, src *Account)) *heldCopy {
	t.Helper()
	h, dst, src := twoAccounts(t)
	if before != nil {
		before(h, dst, src)
	}
	c := &heldCopy{t: t, h: h, dst: dst, src: src, url: otherHost + "/docs/src.txt?" + srcSAS(t, src, "r")}
	c.release = holdCopies(h)
	t.Cleanup(c.release)
	c.started = c.copy("/docs/new", hdr)
	c.id = c.started.Header().Get("x-ms-copy-id")
	return c
}

func (c *heldCopy) copy(target string, hdr map[string]string) *httptest.ResponseRecorder {
	all := map[string]string{"x-ms-copy-source": c.url}
	for k, v := range hdr {
		all[k] = v
	}
	return keyed(c.t, c.h, c.dst, target, "", all)
}

func (c *heldCopy) call(method, target, body string, kv ...string) *httptest.ResponseRecorder {
	hdr := map[string]string{"Authorization": "Bearer t"}
	for i := 0; i < len(kv); i += 2 {
		hdr[kv[i]] = kv[i+1]
	}
	return blobCall(c.t, c.h, c.dst, method, target, body, hdr)
}

func (c *heldCopy) abort(id string, kv ...string) *httptest.ResponseRecorder {
	return c.call("PUT", "/docs/new?comp=copy&copyid="+id, "", append(kv, "x-ms-copy-action", "abort")...)
}

func wantCopy(t *testing.T, rec *httptest.ResponseRecorder, status, progress, body string) {
	t.Helper()
	if got := rec.Header(); got.Get("x-ms-copy-status") != status || got.Get("x-ms-copy-progress") != progress || rec.Body.String() != body {
		t.Errorf("copy = %q %q with body %q, want %q %q %q", got.Get("x-ms-copy-status"), got.Get("x-ms-copy-progress"), rec.Body, status, progress, body)
	}
	if done := rec.Header().Get("x-ms-copy-completion-time") != ""; done == (status == "pending") {
		t.Errorf("a %s copy has a completion time: %v", status, done)
	}
}

func TestACopyFromAnotherAccountIsPendingUntilItsBytesAreThere(t *testing.T) {
	var events []BlobEvent
	c := holdCopy(t, nil, func(h *Handler, dst, _ *Account) {
		dst.Container("docs").PutBlob(&Blob{Name: "new", Content: []byte("old bytes"), BlobType: "BlockBlob"})
		h.OnBlobEvent = func(e BlobEvent) { events = append(events, e) }
	})
	if c.started.Code != 202 || c.started.Header().Get("x-ms-copy-status") != "pending" || c.id == "" {
		t.Fatalf("Copy Blob = %d %v, want 202 pending with an id", c.started.Code, c.started.Header())
	}
	first := c.call("GET", "/docs/new", "")
	wantCopy(t, first, "pending", "0/10", "")
	if first.Header().Get("ETag") != c.started.Header().Get("ETag") {
		t.Error("the answer's ETag is not the empty blob's")
	}
	if first.Header().Get("Content-Type") != "text/plain" || first.Header()["x-ms-meta-owner"][0] != "b" {
		t.Errorf("a pending copy has its properties and metadata: %v", first.Header())
	}
	if len(events) != 0 {
		t.Errorf("events before the copy finished: %v", events)
	}
	list := func() string {
		return c.call("GET", "/docs?restype=container&comp=list&include=copy", "").Body.String()
	}
	if got := list(); !strings.Contains(got, "<CopyStatus>pending<") || strings.Contains(got, "CopyCompletionTime") {
		t.Errorf("the listing of a pending copy: %s", got)
	}
	c.release()
	if got := list(); !strings.Contains(got, "<CopyStatus>success<") || !strings.Contains(got, "<CopyCompletionTime>") {
		t.Errorf("the listing of a finished copy: %s", got)
	}
	after := c.call("GET", "/docs/new", "")
	wantCopy(t, after, "success", "10/10", "0123456789")
	if after.Header().Get("ETag") == first.Header().Get("ETag") {
		t.Error("the ETag did not change when the copy finished")
	}
	if len(events) != 1 || events[0].Type != "BlobCreated" || events[0].ContentLength != 10 {
		t.Errorf("events = %+v, want one BlobCreated of 10 bytes", events)
	}
}

func TestACopyInOneAccountIsFinishedWhenItIsAnswered(t *testing.T) {
	h, dst, _ := twoAccounts(t)
	dst.Container("docs").PutBlob(&Blob{Name: "a", Content: []byte("abc"), BlobType: "BlockBlob"})
	release := holdCopies(h)
	defer release()
	rec := keyed(t, h, dst, "/docs/new", "", map[string]string{
		"x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/a"})
	if rec.Code != 202 || rec.Header().Get("x-ms-copy-status") != "success" {
		t.Fatalf("copy = %d %q, want 202 success", rec.Code, rec.Header().Get("x-ms-copy-status"))
	}
	c := &heldCopy{t: t, h: h, dst: dst}
	wantCopy(t, c.call("GET", "/docs/new", ""), "success", "3/3", "abc")
}

func TestAPendingPageBlobHasItsLengthInZeros(t *testing.T) {
	page := bytes.Repeat([]byte("x"), 1024)
	c := holdCopy(t, nil, func(_ *Handler, _, src *Account) {
		src.Container("docs").PutBlob(&Blob{Name: "src.txt", BlobType: "PageBlob", Content: page, Written: []pageRange{{0, 1023}}, SequenceNumber: 7})
	})
	wantCopy(t, c.call("GET", "/docs/new", ""), "pending", "0/1024", string(make([]byte, 1024)))
	if got := c.call("GET", "/docs/new?comp=pagelist", "").Body.String(); strings.Contains(got, "<PageRange>") {
		t.Errorf("a pending copy has written pages: %s", got)
	}
	c.release()
	rec := c.call("GET", "/docs/new", "")
	wantCopy(t, rec, "success", "1024/1024", string(page))
	if got := c.call("GET", "/docs/new?comp=pagelist", "").Body.String(); !strings.Contains(got, "<End>1023</End>") {
		t.Errorf("the copy lost the written pages: %s", got)
	}
	if rec.Header().Get("x-ms-blob-sequence-number") != "7" {
		t.Errorf("sequence number = %q, want the source's", rec.Header().Get("x-ms-blob-sequence-number"))
	}
}

func TestNothingChangesABlobWhileACopyIsPending(t *testing.T) {
	c := holdCopy(t, nil, nil)
	for _, q := range []struct {
		method, target, body string
		hdr                  []string
	}{
		{"PUT", "/docs/new", "x", []string{"x-ms-blob-type", "BlockBlob"}},
		{"PUT", "/docs/new", "", []string{"x-ms-copy-source", c.url}},
		{"PUT", "/docs/new?comp=metadata", "", []string{"x-ms-meta-a", "b"}},
		{"PUT", "/docs/new?comp=properties", "", nil},
		{"PUT", "/docs/new?comp=tags", "<Tags><TagSet/></Tags>", nil},
		{"PUT", "/docs/new?comp=tier", "", []string{"x-ms-access-tier", "Cool"}},
		{"PUT", "/docs/new?comp=snapshot", "", nil},
		{"PUT", "/docs/new?comp=undelete", "", nil},
		{"PUT", "/docs/new?comp=block&blockid=YQ==", "x", nil},
		{"PUT", "/docs/new?comp=lease", "", []string{"x-ms-lease-action", "acquire", "x-ms-lease-duration", "-1"}},
		{"DELETE", "/docs/new", "", nil},
	} {
		if rec := c.call(q.method, q.target, q.body, q.hdr...); rec.Code != 409 || rec.Header().Get("x-ms-error-code") != "PendingCopyOperation" {
			t.Errorf("%s %s = %d %s, want 409 PendingCopyOperation", q.method, q.target, rec.Code, rec.Header().Get("x-ms-error-code"))
		}
	}
	c.release()
	wantCopy(t, c.call("GET", "/docs/new", ""), "success", "10/10", "0123456789")
	if rec := c.call("PUT", "/docs/new?comp=metadata", ""); rec.Code != 200 {
		t.Errorf("a write after the copy = %d", rec.Code)
	}
}

func TestAbortCopyBlobLeavesAnEmptyBlobWithTheNewMetadata(t *testing.T) {
	c := holdCopy(t, map[string]string{"x-ms-meta-new": "yes"}, func(_ *Handler, dst, _ *Account) {
		dst.Container("docs").PutBlob(&Blob{Name: "new", Content: []byte("old bytes"), BlobType: "BlockBlob", Metadata: map[string]string{"old": "1"}})
	})
	no := func(what string, rec *httptest.ResponseRecorder, code int, want string) {
		t.Helper()
		if rec.Code != code || rec.Header().Get("x-ms-error-code") != want {
			t.Errorf("%s = %d %s, want %d %s", what, rec.Code, rec.Header().Get("x-ms-error-code"), code, want)
		}
	}
	no("no action", c.call("PUT", "/docs/new?comp=copy&copyid="+c.id, ""), 400, "MissingRequiredHeader")
	no("another action", c.call("PUT", "/docs/new?comp=copy&copyid="+c.id, "", "x-ms-copy-action", "stop"), 400, "InvalidHeaderValue")
	no("another id", c.abort("0"), 409, "CopyIdMismatch")
	no("no blob", c.call("PUT", "/docs/none?comp=copy&copyid="+c.id, "", "x-ms-copy-action", "abort"), 404, "BlobNotFound")
	if rec := c.abort(c.id); rec.Code != 204 {
		t.Fatalf("Abort Copy Blob = %d %s, want 204", rec.Code, rec.Body)
	}
	check := func() {
		t.Helper()
		rec := c.call("GET", "/docs/new", "")
		wantCopy(t, rec, "aborted", "0/10", "")
		if rec.Header()["x-ms-meta-new"] == nil || rec.Header()["x-ms-meta-old"] != nil {
			t.Errorf("metadata = %v, want the copy's own", rec.Header())
		}
	}
	check()
	c.release() // the copy that was under way finds it is not wanted
	check()
	no("again", c.abort(c.id), 409, "NoPendingCopyOperation")
	if rec := c.copy("/docs/new", nil); rec.Code != 202 {
		t.Errorf("copying again = %d", rec.Code)
	}
}

func TestAnInfiniteLeaseHoldsThroughACopyAndAFiniteOneRefusesIt(t *testing.T) {
	lease := func(d int) func(h *Handler, dst, _ *Account) {
		return func(_ *Handler, dst, _ *Account) {
			b := &Blob{Name: "new", Content: []byte("old"), BlobType: "BlockBlob"}
			dst.Container("docs").PutBlob(b)
			dst.Container("docs").SetLease("new", &Lease{ID: "L", Duration: d, Acquired: time.Now().UTC()})
		}
	}
	id := map[string]string{"x-ms-lease-id": "L"}
	if c := holdCopy(t, id, lease(60)); c.started.Code != 412 || c.started.Header().Get("x-ms-error-code") != "InfiniteLeaseDurationRequired" {
		t.Errorf("a finite lease = %d %s, want 412 InfiniteLeaseDurationRequired", c.started.Code, c.started.Header().Get("x-ms-error-code"))
	}
	c := holdCopy(t, id, lease(-1))
	if c.started.Code != 202 {
		t.Fatalf("an infinite lease = %d %s", c.started.Code, c.started.Body)
	}
	if rec := c.abort(c.id); rec.Code != 412 {
		t.Errorf("abort without the lease = %d, want 412", rec.Code)
	}
	c.release()
	rec := c.call("GET", "/docs/new", "")
	wantCopy(t, rec, "success", "10/10", "0123456789")
	if rec.Header().Get("x-ms-lease-state") != "leased" {
		t.Errorf("lease state = %q, want leased", rec.Header().Get("x-ms-lease-state"))
	}
}

func TestACopyFailsWhenItsSourceChanges(t *testing.T) {
	for name, change := range map[string]func(src *Account){
		"written": func(a *Account) {
			a.Container("docs").PutBlob(&Blob{Name: "src.txt", Content: []byte("other"), BlobType: "BlockBlob"})
		},
		"deleted": func(a *Account) { a.Container("docs").DeleteBlob("src.txt") },
	} {
		c := holdCopy(t, nil, nil)
		change(c.src)
		c.release()
		rec := c.call("GET", "/docs/new", "")
		wantCopy(t, rec, "failed", "0/10", "")
		if got := rec.Header().Get("x-ms-copy-status-description"); got != `404 ResourceNotFound "Copy failed when reading the source."` {
			t.Errorf("%s: description = %q", name, got)
		}
		if list := c.call("GET", "/docs?restype=container&comp=list&include=copy", "").Body.String(); !strings.Contains(list, "<CopyStatusDescription>404 ") {
			t.Errorf("%s: the listing does not say why: %s", name, list)
		}
	}
}

// A copy that a stop cut short is carried out again from what was saved.
func TestARestartFinishesAPendingCopy(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(src *Account)
		status string
		body   string
	}{
		"same source":  {func(*Account) {}, "success", "0123456789"},
		"new source":   {func(a *Account) { a.Container("docs").PutBlob(&Blob{Name: "src.txt", Content: []byte("other")}) }, "failed", ""},
		"source gone":  {func(a *Account) { a.Container("docs").DeleteBlob("src.txt") }, "failed", ""},
		"account gone": {nil, "failed", ""},
	} {
		dir := t.TempDir()
		c := holdCopy(t, nil, func(h *Handler, _, _ *Account) {
			if err := h.store.Persist(dir); err != nil {
				t.Fatal(err)
			}
		})
		if c.started.Code != 202 {
			t.Fatal(c.started.Body)
		}
		if tc.change != nil {
			tc.change(c.src)
			c.h.store.Save(c.src)
		} else {
			c.h.store.DeleteAccount("stother")
		}

		next := NewHandler(NewStore())
		next.Suffix = c.h.Suffix
		if err := next.store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		d := &heldCopy{t: t, h: next, dst: next.store.Account("stnimbus")}
		wantCopy(t, d.call("GET", "/docs/new", ""), "pending", "0/10", "")
		next.ResumeCopies()
		next.WaitCopies(context.Background())
		progress := "0/10"
		if tc.status == "success" {
			progress = "10/10"
		}
		wantCopy(t, d.call("GET", "/docs/new", ""), tc.status, progress, tc.body)

		// And that outcome is on disk too.
		last := NewHandler(NewStore())
		if err := last.store.Persist(dir); err != nil {
			t.Fatal(err)
		}
		e := &heldCopy{t: t, h: last, dst: last.store.Account("stnimbus")}
		rec := e.call("GET", "/docs/new", "")
		wantCopy(t, rec, tc.status, progress, tc.body)
		if (rec.Header().Get("x-ms-copy-status-description") != "") != (tc.status == "failed") {
			t.Errorf("%s: description = %q", name, rec.Header().Get("x-ms-copy-status-description"))
		}
		c.release()
	}
}

func TestADeletedContainerEndsItsCopies(t *testing.T) {
	c := holdCopy(t, nil, nil)
	c.call("DELETE", "/docs?restype=container", "")
	c.release()
	if c.dst.Container("docs") != nil {
		t.Error("a copy brought its container back")
	}
}

func TestTheDFSEndpointLeavesAPendingCopyAlone(t *testing.T) {
	c := holdCopy(t, nil, func(_ *Handler, dst, _ *Account) { dst.Container("docs").enableHNS() })
	rec := c.copy("/docs/d/f", nil)
	if rec.Code != 202 {
		t.Fatal(rec.Body)
	}
	dfs := func(method, target string, kv ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Authorization", "Bearer t")
		for i := 0; i < len(kv); i += 2 {
			req.Header.Set(kv[i], kv[i+1])
		}
		w := httptest.NewRecorder()
		c.h.serveDFS(w, req, c.dst, true)
		return w
	}
	for _, q := range [][]string{
		{"DELETE", "/docs/new"},
		{"DELETE", "/docs/d?recursive=true"},
		{"PUT", "/docs/new?resource=file"},
		{"PATCH", "/docs/new?action=append&position=0"},
		{"PUT", "/docs/e", renameSourceHeader, "/docs/d"},
		{"PUT", "/docs/e", renameSourceHeader, "/docs/new"},
	} {
		if rec := dfs(q[0], q[1], q[2:]...); rec.Code != 409 || rec.Header().Get("x-ms-error-code") != "PendingCopyOperation" {
			t.Errorf("%v = %d %s, want 409 PendingCopyOperation", q, rec.Code, rec.Header().Get("x-ms-error-code"))
		}
	}
	c.release()
	if rec := dfs("DELETE", "/docs/d?recursive=true"); rec.Code != 200 {
		t.Errorf("delete after the copy = %d %s", rec.Code, rec.Body)
	}
}

// A large copy is really in pieces, and each one is seen.
func TestACopyReportsItsProgress(t *testing.T) {
	h, dst, src := twoAccounts(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), copyPiece/16*2+1)
	src.Container("docs").PutBlob(&Blob{Name: "src.txt", Content: big, BlobType: "BlockBlob"})
	c := &heldCopy{t: t, h: h, dst: dst, src: src, url: otherHost + "/docs/src.txt?" + srcSAS(t, src, "r")}
	step, at := make(chan struct{}), make(chan struct{})
	h.copyStep = func() { at <- struct{}{}; <-step }
	c.copy("/docs/new", nil)
	var seen []string
	for i := 0; i < 3; i++ {
		<-at
		seen = append(seen, c.call("HEAD", "/docs/new", "").Header().Get("x-ms-copy-progress"))
		step <- struct{}{}
	}
	h.WaitCopies(context.Background())
	if got := strings.Join(seen, " "); got != "0/8388624 4194304/8388624 8388608/8388624" {
		t.Errorf("progress = %s", got)
	}
	if got := c.call("GET", "/docs/new", "").Body.Bytes(); !bytes.Equal(got, big) {
		t.Errorf("%d bytes arrived, want %d", len(got), len(big))
	}
}

func TestAbortCopyBlobNeedsWriteOfASAS(t *testing.T) {
	for perms, code := range map[string]int{"w": 409, "r": 403, "c": 403, "d": 403} {
		h, dst, _ := twoAccounts(t)
		dst.Container("docs").PutBlob(&Blob{Name: "new", BlobType: "BlockBlob"})
		req := httptest.NewRequest("PUT", "/docs/new?comp=copy&copyid=1&"+srcSAS(t, dst, perms), nil)
		req.Header.Set("x-ms-copy-action", "abort")
		rec := httptest.NewRecorder()
		h.Serve(rec, req, Target{Account: dst.Name, Service: ServiceBlob})
		if rec.Code != code {
			t.Errorf("sp=%s: %d %s, want %d", perms, rec.Code, rec.Body, code)
		}
	}
}

func TestARestartFinishesACopyOfAFile(t *testing.T) {
	f := newFiles(t)
	dir := t.TempDir()
	f.put("/data/f", "file")
	f.a.CreateContainer("c", nil, "")
	if err := f.h.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	f.h.store.SaveShares(f.a)
	release := holdCopies(f.h)
	defer release()
	rec := ask(t, f.h, f.a, ServiceBlob, "PUT", "/c/b", "", "x-ms-copy-source", "https://stfiles.file.storage.nimbus.localhost:4701/data/f")
	if rec.Code != 202 || rec.Header().Get("x-ms-copy-status") != "pending" {
		t.Fatalf("copy = %d %s", rec.Code, rec.Body)
	}
	next := NewHandler(NewStore())
	next.Suffix = f.h.Suffix
	if err := next.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	next.ResumeCopies()
	next.WaitCopies(context.Background())
	b := next.store.Account(f.a.Name).Container("c").Blob("b")
	if string(b.Content) != "file" || b.CopyStatus != "success" {
		t.Errorf("after the restart: %q %s %s", b.Content, b.CopyStatus, b.CopyWhy)
	}
}

// A copy that ends after its account is gone must not write the account back.
func TestACopyDoesNotBringItsAccountBack(t *testing.T) {
	dir := t.TempDir()
	c := holdCopy(t, nil, func(h *Handler, _, _ *Account) {
		if err := h.store.Persist(dir); err != nil {
			t.Fatal(err)
		}
	})
	c.h.store.DeleteAccount("stnimbus")
	c.release()
	next := NewStore()
	if err := next.Persist(dir); err != nil {
		t.Fatal(err)
	}
	if next.Account("stnimbus") != nil {
		t.Error("the deleted account is there again after a restart")
	}
}

// A soft-deleted container's copy goes on, so that a restore finds it done.
func TestARestartFinishesACopyInADeletedContainer(t *testing.T) {
	dir := t.TempDir()
	keep := func(string) AccountSettings { return AccountSettings{ContainerRetention: 7} }
	c := holdCopy(t, nil, func(h *Handler, _, _ *Account) {
		h.AccountSettings = keep
		if err := h.store.Persist(dir); err != nil {
			t.Fatal(err)
		}
	})
	if rec := c.call("DELETE", "/docs?restype=container", ""); rec.Code != 202 {
		t.Fatal(rec.Code, rec.Body)
	}
	c.h.store.Save(c.src)
	next := NewHandler(NewStore())
	next.Suffix, next.AccountSettings = c.h.Suffix, keep
	if err := next.store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	next.ResumeCopies()
	next.WaitCopies(context.Background())
	found := false
	for _, l := range next.store.Account("stnimbus").containersToList(true) {
		if l.removed == nil {
			continue
		}
		found = true
		if b := l.Blob("new"); b.CopyStatus != "success" {
			t.Errorf("the copy is %s", b.CopyStatus)
		}
	}
	if !found {
		t.Error("the deleted container is not kept")
	}
}

// What a pending copy is writing is not a source yet: copied, it was an empty
// blob and a success.
func TestAPendingCopyIsNotASource(t *testing.T) {
	c := holdCopy(t, nil, nil)
	from := map[string]string{"x-ms-copy-source": "https://stnimbus.blob.storage.nimbus.localhost:4701/docs/new"}
	if rec := keyed(t, c.h, c.dst, "/docs/second", "", from); rec.Code != 409 || rec.Header().Get("x-ms-error-code") != "PendingCopyOperation" {
		t.Errorf("copying it = %d %s, want 409 PendingCopyOperation", rec.Code, rec.Body)
	}
	c.release()
	if rec := keyed(t, c.h, c.dst, "/docs/second", "", from); rec.Code != 202 {
		t.Errorf("after it = %d", rec.Code)
	}
}
