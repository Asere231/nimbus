package storage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
)

// The entity group transaction: POST /$batch.
//
// Measured 2026-12-17 before this existed: azure-data-tables 12.7.0's
// submit_transaction got 404 `TableNotFound`, "The table specified does not
// exist" -- because `$batch` fell through to the entity path and was read as
// a TABLE NAME, so the client was told a table it never asked about was
// missing. The same fall-through shape as Key Vault's
// /certificates/issuers/... reporting `CertificateNotFound ... named
// issuers`.
//
// Microsoft's requirements, verbatim from performing-entity-group-transactions
// (read 2026-12-17):
//
//	"All entities subject to operations as part of the transaction must have
//	the same `PartitionKey` value."
//	"An entity can appear only once in the transaction, and only one
//	operation may be performed against it."
//	"The transaction can include at most 100 entities, and its total payload
//	may be no more than 4 MiB in size."
//
// NOTE that the same page's own JSON sample CONTRADICTS the first of those:
// it puts Channel_19 and Channel_17 in one change set. The stated requirement
// is what is implemented and the conflict is recorded rather than smoothed
// over -- and azure-data-tables enforces the partition key client-side
// (_verify_partition_key raises ValueError before anything is sent), so this
// guard exists for every other client.
//
// And atomicity, verbatim: "either all operations in the batch succeed, or
// the entire batch fails. The Table service continues processing operations
// in the change set until one fails. If an operation fails, all preceding
// operations in the batch are rolled back. Additionally, entity group
// transactions execute with snapshot isolation."
const (
	// batchMaxEntities and batchMaxBytes are Microsoft's two limits. The
	// byte limit answers 413, which azure-data-tables maps to its own
	// RequestTooLargeError before it looks at anything else.
	batchMaxEntities = 100
	batchMaxBytes    = 4 << 20
)

// batchOp answers POST /$batch.
func (h *Handler) batchOp(w http.ResponseWriter, r *http.Request, a *Account) string {
	if r.Method != http.MethodPost {
		WriteError(w, 405, "MethodNotAllowed", "The resource doesn't support the specified HTTP verb.")
		return "table: " + r.Method + " on $batch"
	}

	// One byte past the limit is enough to know it is over, and reading only
	// that much means a client cannot make the server hold an unbounded body.
	body, err := io.ReadAll(io.LimitReader(r.Body, batchMaxBytes+1))
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The batch request could not be read.")
		return "table: unreadable batch body"
	}
	if len(body) > batchMaxBytes {
		WriteError(w, 413, "RequestBodyTooLarge",
			fmt.Sprintf("The request body is too large. A transaction's payload may be no more than %d bytes.", batchMaxBytes))
		return "table: batch over 4 MiB"
	}

	parts, err := batchRequests(r.Header.Get("Content-Type"), body)
	if err != nil {
		WriteError(w, 400, "InvalidInput", "The batch request is not a valid change set: "+err.Error())
		return "table: malformed batch"
	}
	if len(parts) > batchMaxEntities {
		WriteError(w, 400, "InvalidInput",
			fmt.Sprintf("A transaction can include at most %d entities; this one has %d.", batchMaxEntities, len(parts)))
		return "table: batch over 100 entities"
	}
	if len(parts) == 0 {
		WriteError(w, 400, "InvalidInput", "The change set holds no operations.")
		return "table: empty batch"
	}
	if msg := batchShapeRefusal(parts); msg != "" {
		WriteError(w, 400, "InvalidInput", msg)
		return "table: " + msg
	}

	return h.runBatch(w, r, a, parts)
}

// batchPart is one operation, already parsed, with the entity it addresses.
type batchPart struct {
	req   *http.Request
	table string
	pk    string
	rk    string
}

// batchRequests pulls the change set's operations out of the batch body.
//
// The shape comes from azure-data-tables' own _base_client.py: a batch
// boundary wrapping exactly ONE changeset, each part `application/http` with
// a full request line. Anything else is refused by name rather than read as
// an entity.
func batchRequests(contentType string, body []byte) ([]batchPart, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("the Content-Type is not multipart: %w", err)
	}
	boundary := params["boundary"]
	if boundary == "" {
		return nil, fmt.Errorf("the Content-Type names no boundary")
	}

	var out []batchPart
	outer := multipart.NewReader(bytes.NewReader(body), boundary)
	sawChangeset := false
	for {
		p, err := outer.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading the batch: %w", err)
		}
		_, inner, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if err != nil || inner["boundary"] == "" {
			return nil, fmt.Errorf("the batch holds something that is not a change set")
		}
		sawChangeset = true
		cs := multipart.NewReader(p, inner["boundary"])
		for {
			q, err := cs.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("reading the change set: %w", err)
			}
			raw, err := io.ReadAll(q)
			if err != nil {
				return nil, fmt.Errorf("reading an operation: %w", err)
			}
			one, err := parseBatchOperation(raw)
			if err != nil {
				return nil, err
			}
			out = append(out, one)
		}
	}
	if !sawChangeset {
		return nil, fmt.Errorf("the batch holds no change set")
	}
	return out, nil
}

// parseBatchOperation reads one `application/http` part into a request plus
// the entity it names.
//
// The entity's keys come from the PATH for an update, a merge or a delete and
// from the BODY for an insert, which is the same split the single-entity path
// already has: an insert names its entity in the body, so nothing before the
// decode can know which entity it is.
func parseBatchOperation(raw []byte) (batchPart, error) {
	req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return batchPart{}, fmt.Errorf("an operation is not a request: %w", err)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return batchPart{}, fmt.Errorf("reading an operation's body: %w", err)
	}
	// A part with no Content-Length reads as having NO body, because that is
	// what http.ReadRequest does with a request that declares no length and
	// no transfer encoding. azure-core sets one per part (it assigns
	// Content-Length wherever it sets a body), and Microsoft's own sample on
	// the entity-group-transactions page shows parts WITHOUT one -- so a
	// correct server has to take both, and the bytes after the header block
	// are the body when the parse found none.
	if len(body) == 0 {
		if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
			body = bytes.TrimRight(raw[i+4:], "\r\n")
		} else if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
			body = bytes.TrimRight(raw[i+2:], "\r\n")
		}
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.RequestURI = ""

	table, pk, rk := parseEntityPath(strings.TrimPrefix(req.URL.Path, "/"))
	if table == "" {
		return batchPart{}, fmt.Errorf("an operation addresses no table")
	}
	if pk == "" && len(body) > 0 {
		var e struct {
			PartitionKey string
			RowKey       string
		}
		if err := json.Unmarshal(body, &e); err == nil {
			pk, rk = e.PartitionKey, e.RowKey
		}
	}
	return batchPart{req: req, table: table, pk: pk, rk: rk}, nil
}

// batchShapeRefusal checks the two requirements that are about the SET of
// operations rather than any one of them.
func batchShapeRefusal(parts []batchPart) string {
	seen := map[string]bool{}
	for i, p := range parts {
		if i > 0 && p.pk != parts[0].pk {
			return fmt.Sprintf("All entities in a transaction must have the same PartitionKey; operation %d has %q where the first has %q.",
				i, p.pk, parts[0].pk)
		}
		k := p.table + "\x00" + p.pk + "\x00" + p.rk
		if seen[k] {
			return fmt.Sprintf("An entity can appear only once in a transaction; %s(PartitionKey='%s',RowKey='%s') appears twice.",
				p.table, p.pk, p.rk)
		}
		seen[k] = true
	}
	return ""
}

// undo is what one operation changed, so a later failure can put it back.
type undo struct {
	table  *Table
	pk, rk string
	before *Entity // nil when the entity did not exist
}

// runBatch applies the change set in order and answers.
//
// Atomic: the first operation that fails rolls back every one before it and
// nothing after it runs. The rollback restores the entity VERBATIM, with its
// original ETag and Timestamp -- Table.Put stamps fresh ones, so putting the
// old value back through it would leave a client's If-Match comparing against
// an ETag that was never issued.
func (h *Handler) runBatch(w http.ResponseWriter, r *http.Request, a *Account, parts []batchPart) string {
	var (
		undos []undo
		done  []*httptest.ResponseRecorder
	)
	for i, p := range parts {
		var u undo
		if t := a.Table(p.table); t != nil {
			// Copied, not referenced: Table.Merge mutates a stored
			// entity's Properties IN PLACE, so holding the stored pointer
			// would "restore" the merged value.
			u = undo{table: t, pk: p.pk, rk: p.rk, before: t.Entity(p.pk, p.rk).copy()}
		}

		rec := httptest.NewRecorder()
		if ref := h.authorizeBatchPart(r, p, a); ref != nil {
			WriteError(rec, ref.status(), ref.Code, ref.Msg)
		} else {
			pk, rk := pathKeys(p)
			h.entityOp(rec, p.req, a, p.table, pk, rk)
		}
		if rec.Code < 200 || rec.Code >= 300 {
			for j := len(undos) - 1; j >= 0; j-- {
				undos[j].apply()
			}
			h.store.SaveTables(a)
			writeBatchResponse(w, []*httptest.ResponseRecorder{rec}, i)
			return fmt.Sprintf("table: batch rolled back at operation %d", i)
		}
		undos = append(undos, u)
		done = append(done, rec)
	}
	h.store.SaveTables(a)
	writeBatchResponse(w, done, -1)
	return fmt.Sprintf("table: batch of %d applied", len(parts))
}

// pathKeys gives entityOp the keys it would have taken from the path, which
// for an insert are empty -- the handler reads those from the body itself.
func pathKeys(p batchPart) (pk, rk string) {
	if p.req.Method == http.MethodPost {
		return "", ""
	}
	return p.pk, p.rk
}

// apply puts one operation's entity back as it was.
func (u undo) apply() {
	if u.table == nil {
		return
	}
	if u.before == nil {
		u.table.DeleteEntity(u.pk, u.rk)
		return
	}
	u.table.Restore(u.before)
}

// copy deep-copies an entity, so a rollback record cannot be changed by the
// operation it is meant to undo. nil stays nil.
func (e *Entity) copy() *Entity {
	if e == nil {
		return nil
	}
	out := *e
	out.Properties = make(map[string]any, len(e.Properties))
	for k, v := range e.Properties {
		out.Properties[k] = v
	}
	out.Types = maps.Clone(e.Types)
	return &out
}

// writeBatchResponse writes the multipart answer.
//
// The envelope is 202 whether or not an operation failed -- Microsoft:
// "the batch response returns status code 202 (Accepted), but the individual
// operation that failed returns status code 400 (Bad Request)" -- and
// azure-data-tables raises on any other status before it looks at the parts
// at all.
//
// On failure the body carries ONE part, the failing one, rather than the
// successes before it: that is what Microsoft's own sample error response
// shows. Its message value begins with the failed operation's index,
// zero-based ("the `message` element begins with the index of the failed
// operation ... Operations are indexed beginning at zero"), while Content-ID
// counts from one, as both samples show.
func writeBatchResponse(w http.ResponseWriter, recs []*httptest.ResponseRecorder, failedAt int) {
	batch := "batchresponse_" + newRequestID()
	changeset := "changesetresponse_" + newRequestID()

	var b strings.Builder
	b.WriteString("--" + batch + "\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=" + changeset + "\r\n\r\n")
	for i, rec := range recs {
		id := i + 1
		if failedAt >= 0 {
			id = failedAt + 1
		}
		b.WriteString("--" + changeset + "\r\n")
		b.WriteString("Content-Type: application/http\r\n")
		b.WriteString("Content-Transfer-Encoding: binary\r\n\r\n")
		b.WriteString(fmt.Sprintf("HTTP/1.1 %d %s\r\n", rec.Code, http.StatusText(rec.Code)))
		b.WriteString(fmt.Sprintf("Content-ID: %d\r\n", id))
		b.WriteString("X-Content-Type-Options: nosniff\r\n")
		b.WriteString("DataServiceVersion: 3.0;\r\n")
		if et := rec.Header().Get("ETag"); et != "" {
			b.WriteString("ETag: " + et + "\r\n")
		}
		if failedAt >= 0 {
			payload := batchErrorJSON(rec, failedAt)
			b.WriteString("Content-Type: application/json;odata=minimalmetadata;streaming=true;charset=utf-8\r\n")
			b.WriteString(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload)))
			b.WriteString(payload)
		} else if body := rec.Body.String(); body != "" && rec.Code != http.StatusNoContent {
			b.WriteString("Content-Type: " + rec.Header().Get("Content-Type") + "\r\n")
			b.WriteString(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))
			b.WriteString(body)
		}
		b.WriteString("\r\n")
	}
	b.WriteString("--" + changeset + "--\r\n")
	b.WriteString("--" + batch + "--\r\n")

	w.Header().Set("Content-Type", "multipart/mixed; boundary="+batch)
	setCommonHeaders(w)
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, b.String())
}

// batchErrorJSON turns one failed operation's response into the OData error
// Microsoft's sample shows, with the operation's index in front of the
// message.
//
// The code and the message come from what entityOp already wrote: the
// `x-ms-error-code` header, and the XML body WriteError produces. Rebuilding
// it rather than having entityOp know about batches keeps one error path for
// both, which is what stops a batch and a single call disagreeing about the
// same refusal.
func batchErrorJSON(rec *httptest.ResponseRecorder, index int) string {
	code := rec.Header().Get("x-ms-error-code")
	message := ""
	var se storageError
	if err := xml.Unmarshal(rec.Body.Bytes(), &se); err == nil {
		if se.Code != "" {
			code = se.Code
		}
		message = se.Message
	}
	if code == "" {
		code = "InvalidInput"
	}
	if message == "" {
		message = http.StatusText(rec.Code)
	}
	doc := map[string]any{"odata.error": map[string]any{
		"code":    code,
		"message": map[string]any{"lang": "en-US", "value": fmt.Sprintf("%d:%s", index, message)},
	}}
	out, err := json.Marshal(doc)
	if err != nil {
		return fmt.Sprintf(`{"odata.error":{"code":%q,"message":{"lang":"en-US","value":"%d:"}}}`, code, index)
	}
	return string(out)
}

// authorizeBatchPart decides one operation of a change set as though it had
// been sent on its own.
//
// Microsoft: "An individual request within the change set is identical to a
// request made when that operation is being called by itself." So a SAS is
// judged per part, with the part's own method, path and letters -- the
// envelope grants nothing (see tableSASOperation). Only a SAS needs this:
// Shared Key and a bearer token are account-wide, so what they may do does
// not change between the envelope and a part.
//
// The part's request carries no query string, so the token is copied across
// from the batch request, which is where it arrived. Synthesising a request
// for authorizeSAS is the pattern copy.go already uses for a copy's source.
func (h *Handler) authorizeBatchPart(outer *http.Request, p batchPart, a *Account) *accessRefusal {
	if !hasSAS(outer) {
		if res, _ := Authenticate(outer, a, ServiceTable); res != AuthBearer {
			return nil
		}
		one := p.req.Clone(p.req.Context())
		one.Header.Set("Authorization", outer.Header.Get("Authorization"))
		return h.authorizeBearer(one, a, ServiceTable)
	}
	one := p.req.Clone(p.req.Context())
	one.URL.RawQuery = outer.URL.RawQuery
	_, ref := h.authorizeSAS(one, a, ServiceTable)
	return ref
}
