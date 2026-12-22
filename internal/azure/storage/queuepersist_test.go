package storage

import (
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Every change to a queue is on disk once it has been answered, with no blob
// written after it to save it by the way. Measured 2026-12-12 with az 2.90.0:
// a queue made with `az storage queue create`, and its messages, were gone
// after a --persist restart.
func TestEveryQueueChangeIsSaved(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	a := h.store.CreateAccount("st")
	c, _ := a.CreateContainer("c", nil, "")
	c.PutBlob(&Blob{Name: "b", Content: []byte("bytes")})
	h.persist(a)
	blob := filepath.Join(dir, "st", "blobs", "c", "b")
	if err := os.WriteFile(blob, []byte("as it is on disk"), 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(method, target, body string, want int) queueMessagesList {
		t.Helper()
		rec := httptest.NewRecorder()
		h.serveQueue(rec, httptest.NewRequest(method, target, strings.NewReader(body)), a)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body)
		}
		var out queueMessagesList
		_ = xml.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	restarted := func() *Queue {
		t.Helper()
		s := NewStore()
		if err := s.Persist(dir); err != nil {
			t.Fatal(err)
		}
		return s.Account("st").Queue("que")
	}
	put := func(text string) {
		call("POST", "/que/messages", "<QueueMessage><MessageText>"+text+"</MessageText></QueueMessage>", 201)
	}

	call(http.MethodPut, "/que", "", 201)
	if restarted() == nil {
		t.Fatal("the queue was not saved")
	}
	put("one")
	if q := restarted(); q.Len() != 1 || q.messages[0].Text != "one" {
		t.Error("a message was not saved")
	}
	m := call("GET", "/que/messages?visibilitytimeout=300", "", 200).Messages[0]
	if q := restarted(); len(q.Get(1, 0, true)) != 0 || q.messages[0].DequeueCount != 1 || q.messages[0].PopReceipt != m.PopReceipt {
		t.Error("a message taken before a restart is there for the next reader after it")
	}
	call("PUT", "/que/messages/"+m.MessageID+"?visibilitytimeout=600&popreceipt="+url.QueryEscape(m.PopReceipt),
		"<QueueMessage><MessageText>uno</MessageText></QueueMessage>", 204)
	if q := restarted(); q.messages[0].Text != "uno" || q.messages[0].PopReceipt == m.PopReceipt {
		t.Error("an updated message was not saved")
	}
	m.PopReceipt = a.Queue("que").messages[0].PopReceipt
	call("DELETE", "/que/messages/"+m.MessageID+"?popreceipt="+url.QueryEscape(m.PopReceipt), "", 204)
	if restarted().Len() != 0 {
		t.Error("a deleted message came back")
	}
	put("two")
	call("DELETE", "/que/messages", "", 204)
	if restarted().Len() != 0 {
		t.Error("a cleared message came back")
	}
	call("PUT", "/que?comp=acl", readersACL, 204)
	if p := restarted().Policies(); len(p) != 1 || p[0].ID != "readers" {
		t.Error("a queue's ACL was not saved")
	}
	meta := httptest.NewRequest("PUT", "/que?comp=metadata", nil)
	meta.Header.Set("x-ms-meta-k", "v")
	h.serveQueue(httptest.NewRecorder(), meta, a)
	if restarted().Meta()["k"] != "v" {
		t.Error("a queue's metadata was not saved")
	}
	call("DELETE", "/que", "", 204)
	if restarted() != nil {
		t.Error("a deleted queue came back")
	}
	if raw, _ := os.ReadFile(blob); string(raw) != "as it is on disk" {
		t.Error("a queue's change wrote the account's blobs again")
	}
}

// One reader's GET changes a message while another's change is being saved.
func TestSavingAQueueWhileItIsRead(t *testing.T) {
	h := persistedHandler(t, t.TempDir())
	a := h.store.CreateAccount("st")
	q, _ := a.CreateQueue("q", nil)
	q.Put("m", 1<<40, 0)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() { defer wg.Done(); q.Get(1, 0, false) }()
		go func() { defer wg.Done(); h.store.SaveQueues(a) }()
	}
	wg.Wait()
}
