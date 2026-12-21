package storage

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// azurerm 4.81.0 creates a table with Prefer: return-no-content and takes only
// 204: measured 2026-12-20, the apply failed "unexpected status 201 (201
// Created) with EOF". Microsoft's Create Table and Insert Entity pages: with
// return-no-content the answer is 204 with Preference-Applied, and without it
// 201 with the body, which az and the Python SDK take.
func TestPreferReturnNoContentIsHonoured(t *testing.T) {
	h, _ := tableFixture(t)
	call := func(path, body, prefer string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer open")
		if prefer != "" {
			req.Header.Set("Prefer", prefer)
		}
		rec := httptest.NewRecorder()
		h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
		return rec
	}
	for _, c := range []struct {
		path, body, prefer string
		code               int
	}{
		{"/Tables", `{"TableName":"pn1"}`, "return-no-content", 204},
		{"/Tables", `{"TableName":"pn2"}`, "", 201},
		{"/Tables", `{"TableName":"pn3"}`, "return-content", 201},
		{"/pn1", `{"PartitionKey":"p","RowKey":"1"}`, "return-no-content", 204},
		{"/pn1", `{"PartitionKey":"p","RowKey":"2"}`, "", 201},
	} {
		rec := call(c.path, c.body, c.prefer)
		if rec.Code != c.code {
			t.Errorf("%s %q: %d %s, want %d", c.path, c.prefer, rec.Code, rec.Body, c.code)
			continue
		}
		applied := rec.Header().Get("Preference-Applied")
		if c.code == 204 && (applied != "return-no-content" || rec.Body.Len() != 0) {
			t.Errorf("%s: Preference-Applied %q, body %q", c.path, applied, rec.Body)
		}
		if c.code == 201 && rec.Body.Len() == 0 {
			t.Errorf("%s: a 201 with no body", c.path)
		}
	}
}
