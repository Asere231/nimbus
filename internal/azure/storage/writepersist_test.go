package storage

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Four writes changed only memory, so a --persist restart brought back what
// the previous SAVED write had left. Measured with az 2.90.0 against a
// scratch server:
//
//   - Set Container Metadata: owner=second before the restart, owner=bryan
//     (an older value a later blob upload had happened to save) after it.
//   - Set Blob Metadata (tier=gold) and Set Blob Properties (content type
//     text/x-nimbus) both came back as they were before the call.
//   - Put Block List: PUT ?comp=block and ?comp=blocklist both answered 201
//     and a GET returned the bytes; after the restart the blob was 404
//     BlobNotFound. That is every blob an SDK uploads in blocks.
//
// Each case below makes its write the LAST one before the restart, because
// any later write that does save hides the gap.

func persistedHandler(t *testing.T, dir string) *Handler {
	t.Helper()
	store := NewStore()
	if err := store.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := store.CreateAccount("stnimbus")
	c, _ := a.CreateContainer("docs", map[string]string{"owner": "first"}, "")
	c.PutBlob(&Blob{Name: "b1", Content: []byte("original"), ContentType: "text/plain",
		Metadata: map[string]string{"tier": "bronze"}})
	store.Save(a)
	return NewHandler(store)
}

func reloadDocs(t *testing.T, dir string) *Container {
	t.Helper()
	s := NewStore()
	if err := s.Persist(dir); err != nil {
		t.Fatal(err)
	}
	a := s.Account("stnimbus")
	if a == nil {
		t.Fatal("the account did not survive the restart")
	}
	c := a.Container("docs")
	if c == nil {
		t.Fatal("the container did not survive the restart")
	}
	return c
}

func persistCall(t *testing.T, h *Handler, method, target, body string, headers map[string]string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	signSharedKey(t, h, req, "stnimbus")
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceBlob})
	if rec.Code >= 300 {
		t.Fatalf("%s %s: %d %s", method, target, rec.Code, rec.Body)
	}
}

func TestSetContainerMetadataSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	persistCall(t, h, "PUT", "/docs?restype=container&comp=metadata", "", map[string]string{"x-ms-meta-owner": "second"})
	if got := reloadDocs(t, dir).Metadata["owner"]; got != "second" {
		t.Errorf("container metadata after a restart: owner=%q, want second", got)
	}
}

func TestSetBlobMetadataSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	persistCall(t, h, "PUT", "/docs/b1?comp=metadata", "", map[string]string{"x-ms-meta-tier": "gold"})
	b := reloadDocs(t, dir).Blob("b1")
	if b == nil || b.Metadata["tier"] != "gold" {
		t.Errorf("blob metadata after a restart: %+v, want tier=gold", b)
	}
}

func TestSetBlobPropertiesSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	persistCall(t, h, "PUT", "/docs/b1?comp=properties", "", map[string]string{"x-ms-blob-content-type": "text/x-nimbus"})
	b := reloadDocs(t, dir).Blob("b1")
	if b == nil || b.ContentType != "text/x-nimbus" {
		t.Errorf("blob content type after a restart: %+v, want text/x-nimbus", b)
	}
}

func TestABlobCommittedFromBlocksSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	h := persistedHandler(t, dir)
	persistCall(t, h, "PUT", "/docs/blk?comp=block&blockid=QUFB", "abc", nil)
	persistCall(t, h, "PUT", "/docs/blk?comp=blocklist",
		`<?xml version="1.0"?><BlockList><Latest>QUFB</Latest></BlockList>`, nil)
	b := reloadDocs(t, dir).Blob("blk")
	if b == nil {
		t.Fatal("a blob committed with Put Block List did not survive the restart")
	}
	if string(b.Content) != "abc" {
		t.Errorf("the committed blob came back as %q, want abc", b.Content)
	}
}
