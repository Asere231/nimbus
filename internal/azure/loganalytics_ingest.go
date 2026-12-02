package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The HTTP Data Collector API: how anything that is not a container app gets
// a row into a Log Analytics workspace.
//
// For eleven milestones a workspace was a stub, and since Milestone 15 the
// one thing that could reach it was a container app's console. So a
// diagnostic setting, the AKS monitoring add-on and every script using the
// DOCUMENTED ingestion API all recorded nothing, and a query against them
// came back empty -- which is indistinguishable from "nothing has been
// logged yet", the ordinary state of a workspace somebody is looking at for
// the first time. That ambiguity is the one this package is careful about
// everywhere else, and it was the gap underneath all three sources.
//
// # The shape, as the API documents it
//
//	POST /api/logs?api-version=2016-04-01
//	Authorization: SharedKey {customerId}:{signature}
//	Log-Type: CareLinkAudit
//	x-ms-date: Tue, 02 Dec 2026 10:00:00 GMT
//	Content-Type: application/json
//	time-generated-field: EventTime        (optional)
//
//	[{"Action":"read","Patient":"p-1"}]
//
// The signature is HMAC-SHA256 over
//
//	POST\n{content-length}\napplication/json\nx-ms-date:{date}\n/api/logs
//
// keyed with the base64-DECODED shared key, and the result is base64. Note
// what is signed and what is not: the Log-Type is not, nor the api-version,
// nor the body itself -- only its LENGTH. That is the real algorithm and not
// a simplification; a client whose signature covers more would not verify
// against real Azure either.
//
// # Why the signature is verified here when the storage data plane's is not
//
// Because Nimbus ISSUED this key. `workspaceKey` derives it from the
// workspace's resource id precisely so an agent configuration generated from
// it keeps matching across a restart -- so the emulator holds the secret and
// can honestly recompute the signature. That is the rule the SAS work
// settled: an emulator can verify what it issued and nothing else. An AWS
// presigned URL is the counter-example, where the secret belongs to a
// credential Nimbus never minted and only the expiry is enforceable.
//
// # The real host, and the one divergence
//
// Real Azure serves this at `{customerId}.ods.opinsights.azure.com`, a name
// built by the client from the workspace id. Nimbus answers on its own
// Azure listener instead, because a per-workspace hostname would need a
// wildcard SAN for a label that is a GUID and a DNS suffix in the metadata
// document that no client reads for this API -- the agent composes the host
// from a hard-coded suffix. So the path is the same and the host is ours,
// which is the same trade a Lambda function URL makes.

// logIngestPath is where the Data Collector API answers. The real one has no
// prefix either: the workspace is identified by the hostname and by the
// Authorization header, not by the path.
const logIngestPath = "/api/logs"

// customLogSuffix is what Azure appends to a Log-Type to name its table. A
// query copied from a tutorial spells it this way, so it is not tidied.
const customLogSuffix = "_CL"

// serveLogIngest accepts records into a workspace.
func (s *Server) serveLogIngest(w http.ResponseWriter, r *http.Request) string {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "InvalidMethod",
			"The ingestion API takes POST; %s is not that.", r.Method)
		return "log ingest: " + r.Method
	}

	customerID, sig, ok := parseSharedKeyAuth(r.Header.Get("Authorization"))
	if !ok {
		writeError(w, http.StatusUnauthorized, "MissingCredentials",
			"The ingestion API needs an `Authorization: SharedKey {customerId}:{signature}` "+
				"header. The workspace's keys come from its sharedKeys action.")
		return "log ingest: no credentials"
	}

	// Unknown workspace before anything else that could fail, and a 404
	// rather than a 403: a typo in a customer id must not read as a
	// credential problem, which is where people then spend their time.
	// The same distinction the query path already makes.
	armID, known := s.workspaceCustomerIDs()[strings.ToLower(customerID)]
	if !known {
		writeError(w, http.StatusNotFound, "WorkspaceNotFound",
			"No Log Analytics workspace has the customer id %q. Create one, or check the id "+
				"in the workspace's properties.customerId.", customerID)
		return "log ingest: no workspace " + customerID
	}

	logType := strings.TrimSpace(r.Header.Get("Log-Type"))
	if logType == "" {
		writeError(w, http.StatusBadRequest, "MissingLogType",
			"The `Log-Type` header names the table the records go into, and there is no "+
				"table name without it. Azure calls the result {Log-Type}%s.", customLogSuffix)
		return "log ingest: no Log-Type"
	}
	if !validLogType(logType) {
		writeError(w, http.StatusBadRequest, "InvalidLogType",
			"A Log-Type is letters, digits and underscores only; %q is not. Azure builds a "+
				"table name out of it, so anything else has nowhere to go.", logType)
		return "log ingest: bad Log-Type " + logType
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BadRequest", "reading the body: %v", err)
		return "log ingest: unreadable body"
	}

	// Verified BEFORE the body is interpreted, so a request that will be
	// refused is never half-applied.
	if !verifyWorkspaceSignature(armID, r, len(body), sig) {
		writeError(w, http.StatusForbidden, "InvalidAuthenticationInfo",
			"The signature did not match either of the workspace's shared keys. It is "+
				"HMAC-SHA256 over \"POST\\n{content-length}\\napplication/json\\n"+
				"x-ms-date:{date}\\n%s\" keyed with the base64-DECODED key; note that the "+
				"body's LENGTH is signed and its content is not.", logIngestPath)
		return "log ingest: signature did not match"
	}

	records, err := decodeLogRecords(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "InvalidJSON", "%v", err)
		return "log ingest: " + err.Error()
	}

	table := logType + customLogSuffix
	timeField := strings.TrimSpace(r.Header.Get("time-generated-field"))
	now := time.Now().UTC().Format(time.RFC3339)

	lines := make([]logLine, 0, len(records))
	for _, rec := range records {
		fields := map[string]string{}
		ts := now
		for name, raw := range rec {
			// The sender's own timestamp wins when it named one, which is
			// what time-generated-field is for: a batch uploaded late
			// describes when the events happened, not when they arrived.
			if timeField != "" && strings.EqualFold(name, timeField) {
				if v := scalarString(raw); v != "" {
					ts = v
				}
				continue
			}
			fields[customColumnName(name, raw)] = scalarString(raw)
		}
		lines = append(lines, logLine{Time: ts, Table: table, Fields: fields})
	}
	s.logs.append(strings.ToLower(customerID), lines...)

	w.WriteHeader(http.StatusOK)
	return fmt.Sprintf("log ingest: %d record(s) into %s", len(lines), table)
}

// parseSharedKeyAuth reads `SharedKey {customerId}:{signature}`.
//
// Split from the END, because a signature is base64 and base64 contains no
// colon while a workspace id is a GUID that contains none either -- so
// either end works today, and doing it from the right is the habit that
// survives an id that one day does.
func parseSharedKeyAuth(header string) (customerID, sig string, ok bool) {
	rest, found := cutPrefixFold(strings.TrimSpace(header), "SharedKey ")
	if !found {
		return "", "", false
	}
	i := strings.LastIndex(rest, ":")
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}
	return strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[i+1:]), true
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// verifyWorkspaceSignature recomputes the signature with both of the
// workspace's keys.
//
// Both, because `listSharedKeys` really issues two and a client legitimately
// uses either -- the same reason the storage Shared Key path tries both
// account keys. Compared with hmac.Equal rather than ==, since this is a
// signature comparison however local the server is.
func verifyWorkspaceSignature(armID string, r *http.Request, contentLength int, sig string) bool {
	// The date comes from the request because it is part of what was
	// signed. Nimbus deliberately does not check it for skew: a local
	// emulator refusing a request over a clock difference could only ever
	// be reporting its own clock, which is the argument the SigV4 work
	// already made about never verifying an AWS signature's freshness.
	date := r.Header.Get("x-ms-date")
	if date == "" {
		date = r.Header.Get("Date")
	}
	sts := fmt.Sprintf("POST\n%d\napplication/json\nx-ms-date:%s\n%s",
		contentLength, date, logIngestPath)
	want, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	for _, which := range []string{"primary", "secondary"} {
		raw, err := base64.StdEncoding.DecodeString(workspaceKey(armID, which))
		if err != nil {
			continue
		}
		m := hmac.New(sha256.New, raw)
		m.Write([]byte(sts))
		if hmac.Equal(m.Sum(nil), want) {
			return true
		}
	}
	return false
}

// decodeLogRecords reads the body as an array of objects, or as one object.
//
// One object is accepted because the API does, and a client sending a single
// record is the common case for a script. UseNumber keeps a number as the
// text it arrived as: parsing 1000000 into a float64 and printing it back is
// how `1e+06` appears where somebody wrote a round number, which the
// DynamoDB work measured and this package has no reason to repeat.
func decodeLogRecords(body []byte) ([]map[string]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, fmt.Errorf("the request has no records; the body is a JSON array of objects")
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	if strings.HasPrefix(trimmed, "[") {
		var recs []map[string]json.RawMessage
		if err := dec.Decode(&recs); err != nil {
			return nil, fmt.Errorf("reading the records: %v", err)
		}
		if len(recs) == 0 {
			return nil, fmt.Errorf("the request has no records; the array is empty")
		}
		return recs, nil
	}
	var one map[string]json.RawMessage
	if err := dec.Decode(&one); err != nil {
		return nil, fmt.Errorf("reading the record: %v", err)
	}
	return []map[string]json.RawMessage{one}, nil
}

// customColumnName applies Log Analytics' type suffix.
//
// The service appends `_s`, `_d`, `_b` or `_t` when it creates a custom
// column, so the type is visible in the name -- which is why a tutorial
// query says `Action_s` for a field somebody sent as `Action`. A name that
// ALREADY carries a recognised suffix is left alone, because a sender who
// spelled it out meant it and `Action_s_s` would match nothing anybody
// queries.
func customColumnName(name string, raw json.RawMessage) string {
	switch {
	case strings.HasSuffix(name, "_s"), strings.HasSuffix(name, "_d"),
		strings.HasSuffix(name, "_b"), strings.HasSuffix(name, "_t"):
		return name
	}
	return name + jsonTypeSuffix(raw)
}

func jsonTypeSuffix(raw json.RawMessage) string {
	t := strings.TrimSpace(string(raw))
	switch {
	case t == "true" || t == "false":
		return "_b"
	case t != "" && (t[0] == '-' || (t[0] >= '0' && t[0] <= '9')):
		return "_d"
	}
	return "_s"
}

// scalarString is the value a query compares.
//
// A string loses its quotes; everything else keeps the text it arrived as. A
// nested object or array is kept as its JSON, which is more than real Log
// Analytics does -- it flattens them into separate columns -- and is the
// direction that loses nothing: the value is still there to be read, where
// dropping it would be a field the sender wrote and nobody can find.
func scalarString(raw json.RawMessage) string {
	t := strings.TrimSpace(string(raw))
	if t == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return t
}

// validLogType refuses anything that could not be a table name. Azure's own
// rule is letters, digits and underscores.
func validLogType(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return true
}
