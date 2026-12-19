package storage

import (
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// $batch, the entity group transaction.
//
// Measured 2026-12-17 before any of this existed: azure-data-tables 12.7.0's
// submit_transaction got 404 `TableNotFound`, "The table specified does not
// exist" -- because `$batch` fell through to the entity path and was read as
// a TABLE NAME. The same fall-through shape as Key Vault's
// /certificates/issuers/... answering `CertificateNotFound ... named issuers`.
//
// What the wire looks like, from azure-data-tables' own _base_client.py
// (read 2026-12-17): POST to `{scheme}://{host}/$batch` with NO table in the
// URL, `set_multipart_mixed` wrapping ONE changeset in a batch boundary, each
// part `application/http` carrying a full request line.
//
// What it expects back, from the same file: 413 is its own
// RequestTooLargeError; ANY status that is not 202 raises; then it walks
// response.parts() and raises TableTransactionError from the FIRST part
// outside 200-299. Only `Etag` is read from a successful part
// (extract_batch_part_metadata).

// batchBody builds what the SDK builds: a batch boundary wrapping one
// changeset, each part an application/http request.
func batchBody(ops ...string) (body, contentType string) {
	const batch, changeset = "batch_test", "changeset_test"
	var cs strings.Builder
	for _, op := range ops {
		cs.WriteString("--" + changeset + "\r\n")
		cs.WriteString("Content-Type: application/http\r\n")
		cs.WriteString("Content-Transfer-Encoding: binary\r\n\r\n")
		cs.WriteString(op)
		cs.WriteString("\r\n")
	}
	cs.WriteString("--" + changeset + "--\r\n")

	var b strings.Builder
	b.WriteString("--" + batch + "\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=" + changeset + "\r\n\r\n")
	b.WriteString(cs.String())
	b.WriteString("--" + batch + "--\r\n")
	return b.String(), "multipart/mixed; boundary=" + batch
}

// insertOp is one part: a POST of an entity into the named table.
func insertOp(table, pk, rk string, extra string) string {
	body := fmt.Sprintf(`{"PartitionKey":%q,"RowKey":%q%s}`, pk, rk, extra)
	return "POST https://stnimbus.table.core.windows.net/" + table + " HTTP/1.1\r\n" +
		"Content-Type: application/json\r\n" +
		"Accept: application/json;odata=minimalmetadata\r\n\r\n" +
		body
}

func deleteOp(table, pk, rk string) string {
	return fmt.Sprintf("DELETE https://stnimbus.table.core.windows.net/%s(PartitionKey='%s',RowKey='%s') HTTP/1.1\r\n", table, pk, rk) +
		"If-Match: *\r\n" +
		"Accept: application/json;odata=minimalmetadata\r\n\r\n"
}

func batchCall(t *testing.T, h *Handler, body, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/$batch", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	// Shared Key, which is what azure-data-tables uses. The TABLE service
	// signs differently from blob and queue -- a shorter header list,
	// x-ms-date rather than Date, and a canonicalised resource carrying only
	// the comp parameter -- so the signature is built for ServiceTable.
	a := h.store.Account("stnimbus")
	if a == nil {
		t.Fatal("no account stnimbus")
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", APIVersion)
	sig, err := Sign(a.Keys[0], StringToSign(req, "stnimbus", ServiceTable, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey stnimbus:"+sig)
	rec := httptest.NewRecorder()
	h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
	return rec
}

// batchParts splits a batch response into its inner parts' status lines and
// bodies, the way the SDK's response.parts() does.
func batchParts(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	ct := rec.Header().Get("Content-Type")
	_, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatalf("the batch response's Content-Type %q does not parse: %v", ct, err)
	}
	outer := multipart.NewReader(rec.Body, params["boundary"])
	var out []string
	for {
		p, err := outer.NextPart()
		if err != nil {
			break
		}
		_, inner, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if err != nil {
			continue
		}
		cs := multipart.NewReader(p, inner["boundary"])
		for {
			q, err := cs.NextPart()
			if err != nil {
				break
			}
			raw, _ := io.ReadAll(q)
			out = append(out, string(raw))
		}
	}
	return out
}

func TestABatchInsertsEveryEntityAtomically(t *testing.T) {
	h, a := tableFixture(t)
	body, ct := batchBody(
		insertOp("t1", "p", "b1", `,"v":1`),
		insertOp("t1", "p", "b2", `,"v":2`),
	)
	rec := batchCall(t, h, body, ct)
	if rec.Code != 202 {
		t.Fatalf("a batch answered %d, want 202 -- the SDK raises on anything else: %s", rec.Code, rec.Body)
	}
	parts := batchParts(t, rec)
	if len(parts) != 2 {
		t.Fatalf("got %d parts, want one per operation: %q", len(parts), parts)
	}
	for i, p := range parts {
		if !strings.HasPrefix(p, "HTTP/1.1 2") {
			t.Errorf("part %d is not a 2xx: %q", i, p)
		}
		if !strings.Contains(p, "ETag:") {
			t.Errorf("part %d carries no ETag, which is the one header the SDK reads: %q", i, p)
		}
	}
	for _, rk := range []string{"b1", "b2"} {
		if a.Table("t1").Entity("p", rk) == nil {
			t.Errorf("p/%s was not inserted", rk)
		}
	}
}

// Atomicity, verbatim from Microsoft: "either all operations in the batch
// succeed, or the entire batch fails. The Table service continues processing
// operations in the change set until one fails. If an operation fails, all
// preceding operations in the batch are rolled back."
//
// And the error shape, which is what a guess gets wrong: "the batch response
// returns status code 202 (Accepted), but the individual operation that
// failed returns status code 400 (Bad Request) ... the `message` element
// begins with the index of the failed operation ... Operations are indexed
// beginning at zero."
func TestAFailedBatchRollsBackAndNamesTheIndex(t *testing.T) {
	h, a := tableFixture(t)
	// a/0 exists in the fixture, so the second insert collides. Microsoft's
	// own sample shows ONE part in a failed response -- the failing one --
	// rather than the successes before it.
	body, ct := batchBody(
		insertOp("t1", "a", "new1", ""),
		insertOp("t1", "a", "0", ""),
		insertOp("t1", "a", "new2", ""),
	)
	rec := batchCall(t, h, body, ct)
	if rec.Code != 202 {
		t.Fatalf("a FAILED batch answered %d; Microsoft gives 202 at the envelope: %s", rec.Code, rec.Body)
	}
	parts := batchParts(t, rec)
	if len(parts) != 1 {
		t.Fatalf("a failed batch returned %d parts, want only the failing one: %q", len(parts), parts)
	}
	if !strings.HasPrefix(parts[0], "HTTP/1.1 409") && !strings.HasPrefix(parts[0], "HTTP/1.1 4") {
		t.Errorf("the failing part is not a 4xx: %q", parts[0])
	}
	// The index is ONE, zero-based, and it prefixes the message value.
	if !strings.Contains(parts[0], `"1:`) {
		t.Errorf("the message does not begin with the failed operation's index: %q", parts[0])
	}

	// Rolled back: the first insert must be gone, and the third never ran.
	if a.Table("t1").Entity("a", "new1") != nil {
		t.Error("the operation before the failure was not rolled back")
	}
	if a.Table("t1").Entity("a", "new2") != nil {
		t.Error("an operation after the failure was applied")
	}
	// And the entity that caused it is untouched.
	if a.Table("t1").Entity("a", "0") == nil {
		t.Error("the colliding entity was removed by the rollback")
	}
}

// A rollback has to restore a REPLACED entity, not merely delete an inserted
// one -- the case a delete-only undo passes and an update breaks.
func TestARollbackRestoresWhatAnUpsertReplaced(t *testing.T) {
	h, a := tableFixture(t)
	a.Table("t1").Put(&Entity{PartitionKey: "a", RowKey: "keep",
		Properties: map[string]any{"v": "original"}})

	upsert := "PUT https://stnimbus.table.core.windows.net/t1(PartitionKey='a',RowKey='keep') HTTP/1.1\r\n" +
		"Content-Type: application/json\r\n\r\n" +
		`{"PartitionKey":"a","RowKey":"keep","v":"replaced"}`
	body, ct := batchBody(upsert, insertOp("t1", "a", "0", ""))
	if rec := batchCall(t, h, body, ct); rec.Code != 202 {
		t.Fatalf("batch = %d: %s", rec.Code, rec.Body)
	}
	got := a.Table("t1").Entity("a", "keep")
	if got == nil {
		t.Fatal("the replaced entity is gone, so the rollback deleted rather than restored")
	}
	if got.Properties["v"] != "original" {
		t.Errorf("the rollback left %q, want the original value", got.Properties["v"])
	}
}

// A rollback must restore a DELETED entity too.
func TestARollbackRestoresWhatWasDeleted(t *testing.T) {
	h, a := tableFixture(t)
	body, ct := batchBody(deleteOp("t1", "a", "1"), insertOp("t1", "a", "0", ""))
	if rec := batchCall(t, h, body, ct); rec.Code != 202 {
		t.Fatalf("batch = %d: %s", rec.Code, rec.Body)
	}
	if a.Table("t1").Entity("a", "1") == nil {
		t.Error("the deleted entity was not restored by the rollback")
	}
}

// Microsoft's requirements, verbatim: "All entities subject to operations as
// part of the transaction must have the same `PartitionKey` value"; "An
// entity can appear only once in the transaction, and only one operation may
// be performed against it"; "The transaction can include at most 100
// entities, and its total payload may be no more than 4 MiB in size."
//
// Note the page's own JSON sample CONTRADICTS the first of those -- it mixes
// Channel_19 and Channel_17 in one change set -- so the stated requirement is
// what is implemented, and the conflict is recorded rather than smoothed
// over. azure-data-tables enforces the partition key client-side
// (_verify_partition_key raises ValueError), so this guard is for every other
// client.
func TestABatchsRequirementsAreEnforced(t *testing.T) {
	t.Run("one partition key", func(t *testing.T) {
		h, _ := tableFixture(t)
		body, ct := batchBody(insertOp("t1", "p", "1", ""), insertOp("t1", "q", "2", ""))
		rec := batchCall(t, h, body, ct)
		if rec.Code != 400 {
			t.Fatalf("a cross-partition batch = %d, want 400: %s", rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "PartitionKey") {
			t.Errorf("the refusal does not name the partition key: %s", rec.Body)
		}
	})

	t.Run("an entity only once", func(t *testing.T) {
		h, _ := tableFixture(t)
		body, ct := batchBody(insertOp("t1", "p", "1", ""), insertOp("t1", "p", "1", ""))
		rec := batchCall(t, h, body, ct)
		if rec.Code != 400 {
			t.Fatalf("a repeated entity = %d, want 400: %s", rec.Code, rec.Body)
		}
	})

	t.Run("at most 100 entities", func(t *testing.T) {
		h, _ := tableFixture(t)
		ops := make([]string, 0, 101)
		for i := 0; i < 101; i++ {
			ops = append(ops, insertOp("t1", "p", fmt.Sprint(i), ""))
		}
		body, ct := batchBody(ops...)
		rec := batchCall(t, h, body, ct)
		if rec.Code != 400 {
			t.Fatalf("101 entities = %d, want 400: %s", rec.Code, rec.Body)
		}
		if !strings.Contains(rec.Body.String(), "100") {
			t.Errorf("the refusal does not name the limit: %s", rec.Body)
		}
	})

	t.Run("exactly 100 is allowed", func(t *testing.T) {
		h, _ := tableFixture(t)
		ops := make([]string, 0, 100)
		for i := 0; i < 100; i++ {
			ops = append(ops, insertOp("t1", "p", fmt.Sprint(i), ""))
		}
		body, ct := batchBody(ops...)
		if rec := batchCall(t, h, body, ct); rec.Code != 202 {
			t.Fatalf("100 entities = %d, want 202: %s", rec.Code, rec.Body)
		}
	})

	t.Run("4 MiB is 413, its own error", func(t *testing.T) {
		h, _ := tableFixture(t)
		// One operation whose body is over the limit on its own, so the
		// count is not what refuses it.
		big := strings.Repeat("x", 4<<20)
		body, ct := batchBody(insertOp("t1", "p", "1", `,"blob":"`+big+`"`))
		rec := batchCall(t, h, body, ct)
		if rec.Code != 413 {
			t.Fatalf("an over-large batch = %d, want 413 -- the SDK maps it to RequestTooLargeError: %d bytes", rec.Code, len(body))
		}
	})
}

// A batch against a table that does not exist is a 404 about THAT table, not
// about "$batch" -- which is what the fall-through used to report.
func TestABatchNamesTheRealTable(t *testing.T) {
	h, _ := tableFixture(t)
	body, ct := batchBody(insertOp("nosuch", "p", "1", ""))
	rec := batchCall(t, h, body, ct)
	if rec.Code != 202 {
		t.Fatalf("batch = %d, want 202 with the failure inside: %s", rec.Code, rec.Body)
	}
	parts := batchParts(t, rec)
	if len(parts) != 1 || !strings.Contains(parts[0], "TableNotFound") {
		t.Fatalf("want one part reporting TableNotFound, got %q", parts)
	}
	if strings.Contains(rec.Body.String(), "$batch") {
		t.Error("the refusal names $batch as though it were a table")
	}
}

// A body that is not a multipart batch at all is refused by name rather than
// being read as an entity.
func TestAMalformedBatchIsRefusedByName(t *testing.T) {
	for _, tc := range []struct{ name, body, ct string }{
		{"not multipart", `{"PartitionKey":"p"}`, "application/json"},
		{"no boundary", "--x\r\n", "multipart/mixed"},
		{"no changeset", "--batch_test\r\nContent-Type: application/http\r\n\r\nPOST / HTTP/1.1\r\n\r\n--batch_test--\r\n",
			"multipart/mixed; boundary=batch_test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := batchCall(t, h0(t), tc.body, tc.ct)
			if rec.Code != 400 {
				t.Fatalf("%s = %d, want 400: %s", tc.name, rec.Code, rec.Body)
			}
		})
	}
}

func h0(t *testing.T) *Handler {
	t.Helper()
	h, _ := tableFixture(t)
	return h
}

// A SAS is judged PER PART, because Microsoft says a part "is identical to a
// request made when that operation is being called by itself" and `$batch`
// appears in neither SAS table. The envelope grants nothing.
func TestABatchIsAuthorizedPerOperation(t *testing.T) {
	batchWithSAS := func(t *testing.T, perms string, ops ...string) *httptest.ResponseRecorder {
		t.Helper()
		h, a := tableFixture(t)
		// A table service SAS carries NO sr at all -- the field has no table
		// values on create-service-sas, and neither real client sends one.
		tok := &sasToken{perms: perms, expiry: sasFar}
		body, ct := batchBody(ops...)
		req := httptest.NewRequest(http.MethodPost,
			"/$batch?tn=t1&"+sasQueryFor(t, a, tok, ServiceTable, "t1"), strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		req.Header.Set("x-ms-version", APIVersion)
		rec := httptest.NewRecorder()
		h.Serve(rec, req, Target{Account: "stnimbus", Service: ServiceTable})
		return rec
	}

	t.Run("add alone cannot delete", func(t *testing.T) {
		rec := batchWithSAS(t, "a", deleteOp("t1", "a", "1"))
		if rec.Code != 202 {
			t.Fatalf("envelope = %d, want 202 with the refusal inside: %s", rec.Code, rec.Body)
		}
		parts := batchParts(t, rec)
		if len(parts) != 1 || !strings.Contains(parts[0], "403") {
			t.Fatalf("want one 403 part, got %q", parts)
		}
	})

	t.Run("add alone can insert", func(t *testing.T) {
		rec := batchWithSAS(t, "a", insertOp("t1", "a", "fresh", ""))
		if rec.Code != 202 {
			t.Fatalf("envelope = %d: %s", rec.Code, rec.Body)
		}
		parts := batchParts(t, rec)
		if len(parts) != 1 || !strings.HasPrefix(parts[0], "HTTP/1.1 2") {
			t.Fatalf("an insert under sp=a was not allowed: %q", parts)
		}
	})

	// The case that proves the envelope needs its OWN classification.
	// Without one, a POST to /$batch falls through to "insert entity",
	// which needs `a` -- so a token carrying only `d`, every one of whose
	// operations is a permitted delete, is refused at the ENVELOPE. The
	// three cases above pass either way, because they all use `a`.
	t.Run("delete alone can run a batch of deletes", func(t *testing.T) {
		rec := batchWithSAS(t, "d", deleteOp("t1", "a", "1"))
		if rec.Code != 202 {
			t.Fatalf("envelope = %d, want 202: a batch of deletes under sp=d is refused only if the envelope is read as an insert: %s", rec.Code, rec.Body)
		}
		parts := batchParts(t, rec)
		if len(parts) != 1 || !strings.HasPrefix(parts[0], "HTTP/1.1 2") {
			t.Fatalf("the delete was not allowed: %q", parts)
		}
	})

	t.Run("a token that can do nothing is refused at the envelope", func(t *testing.T) {
		rec := batchWithSAS(t, "p", insertOp("t1", "a", "fresh", ""))
		if rec.Code != 403 {
			t.Fatalf("a token with no table letter = %d, want 403 at the envelope: %s", rec.Code, rec.Body)
		}
	})
}

// A rollback has to restore a MERGED entity, and that is the case the undo
// record's deep copy exists for.
//
// Table.Put REPLACES the map slot with a new pointer, so a rollback record
// holding the stored pointer survives an upsert untouched -- which is why
// TestARollbackRestoresWhatAnUpsertReplaced passes whether the record is a
// copy or not. Table.Merge mutates the stored entity's Properties IN PLACE,
// so only a merge can show it. Found by injecting the shared pointer and
// watching every rollback test still pass.
func TestARollbackRestoresWhatAMergeChangedInPlace(t *testing.T) {
	h, a := tableFixture(t)
	a.Table("t1").Put(&Entity{PartitionKey: "a", RowKey: "merged",
		Properties: map[string]any{"keep": "original", "other": "untouched"}})

	merge := "MERGE https://stnimbus.table.core.windows.net/t1(PartitionKey='a',RowKey='merged') HTTP/1.1\r\n" +
		"Content-Type: application/json\r\n\r\n" +
		`{"PartitionKey":"a","RowKey":"merged","keep":"changed"}`
	body, ct := batchBody(merge, insertOp("t1", "a", "0", ""))
	if rec := batchCall(t, h, body, ct); rec.Code != 202 {
		t.Fatalf("batch = %d: %s", rec.Code, rec.Body)
	}
	got := a.Table("t1").Entity("a", "merged")
	if got == nil {
		t.Fatal("the merged entity is gone")
	}
	if got.Properties["keep"] != "original" {
		t.Errorf("the rollback left keep=%v, want the original -- the undo record was mutated by the merge it was meant to undo", got.Properties["keep"])
	}
	if got.Properties["other"] != "untouched" {
		t.Errorf("the rollback lost an untouched property: %v", got.Properties)
	}
}

// A rollback restores the entity VERBATIM, ETag and Timestamp included.
//
// Table.Put stamps fresh ones, which is right for a write and wrong for an
// undo: a transaction that failed must leave the entity as though nothing had
// touched it, or a client's later If-Match compares against an ETag the
// service never issued. Nothing asserted this until an injection replacing
// Restore with Put broke no test.
func TestARollbackKeepsTheOriginalETag(t *testing.T) {
	h, a := tableFixture(t)
	a.Table("t1").Put(&Entity{PartitionKey: "a", RowKey: "etag",
		Properties: map[string]any{"v": "original"}})
	before := a.Table("t1").Entity("a", "etag")
	wantETag, wantStamp := before.ETag, before.Timestamp
	if wantETag == "" {
		t.Fatal("the fixture entity has no ETag, so its survival below proves nothing")
	}

	upsert := "PUT https://stnimbus.table.core.windows.net/t1(PartitionKey='a',RowKey='etag') HTTP/1.1\r\n" +
		"Content-Type: application/json\r\n\r\n" +
		`{"PartitionKey":"a","RowKey":"etag","v":"replaced"}`
	body, ct := batchBody(upsert, insertOp("t1", "a", "0", ""))
	if rec := batchCall(t, h, body, ct); rec.Code != 202 {
		t.Fatalf("batch = %d: %s", rec.Code, rec.Body)
	}
	got := a.Table("t1").Entity("a", "etag")
	if got.ETag != wantETag {
		t.Errorf("the rollback issued a new ETag %q, where the client still holds %q", got.ETag, wantETag)
	}
	if !got.Timestamp.Equal(wantStamp) {
		t.Errorf("the rollback moved the Timestamp from %v to %v", wantStamp, got.Timestamp)
	}
}

// The rollback record holds its own types: a merge rewrites the stored map in
// place, so a shared one would put the new type back with the old value.
func TestARollbackRestoresTypes(t *testing.T) {
	h, a := tableFixture(t)
	a.Table("t1").Put(&Entity{PartitionKey: "p", RowKey: "r", Properties: map[string]any{"v": "1"}, Types: map[string]string{"v": edmInt64}})
	merge := "MERGE https://stnimbus.table.core.windows.net/t1(PartitionKey='p',RowKey='r') HTTP/1.1\r\n" +
		"Content-Type: application/json\r\n\r\n" + `{"PartitionKey":"p","RowKey":"r","v":"x"}`
	body, ct := batchBody(merge, deleteOp("t1", "p", "absent"))
	batchCall(t, h, body, ct)
	if e := a.Table("t1").Entity("p", "r"); e.Properties["v"] != "1" || e.Types["v"] != edmInt64 {
		t.Errorf("after a rollback: %v %v", e.Properties, e.Types)
	}
}
