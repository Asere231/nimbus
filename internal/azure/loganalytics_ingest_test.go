package azure

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newWorkspace creates one and returns its customerId and primary key.
func newWorkspace(t *testing.T, srv *httptest.Server, name string) (customerID, key string) {
	t.Helper()
	rg := sub + "/resourceGroups/rg-law"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	ws := rg + "/providers/Microsoft.OperationalInsights/workspaces/" + name
	code, body := do(t, srv, "PUT", ws, map[string]any{
		"location": "eastus", "properties": map[string]any{},
	})
	if code >= 300 {
		t.Fatalf("creating the workspace: %d %v", code, body)
	}
	props, _ := body["properties"].(map[string]any)
	customerID = str(props["customerId"])

	code, keys := do(t, srv, "POST", ws+"/sharedKeys", nil)
	if code >= 300 {
		t.Fatalf("listing shared keys: %d %v", code, keys)
	}
	key = str(keys["primarySharedKey"])
	if customerID == "" || key == "" {
		t.Fatalf("workspace has no customerId (%q) or key (%q)", customerID, key)
	}
	return customerID, key
}

// postLogs signs and sends a Data Collector request exactly as the real API
// documents it, so the test is the client rather than a paraphrase of one.
func postLogs(t *testing.T, srv *httptest.Server, customerID, key, logType, body string, tamper bool) *httptest.ResponseRecorder {
	t.Helper()
	date := time.Now().UTC().Format(http.TimeFormat)
	// POST\n{content-length}\napplication/json\nx-ms-date:{date}\n/api/logs
	sts := fmt.Sprintf("POST\n%d\napplication/json\nx-ms-date:%s\n/api/logs", len(body), date)
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatalf("the shared key is not base64: %v", err)
	}
	m := hmac.New(sha256.New, raw)
	m.Write([]byte(sts))
	sig := base64.StdEncoding.EncodeToString(m.Sum(nil))
	if tamper {
		// Flip the first character to something it is NOT, rather than to
		// a constant: a literal would be a no-op whenever the signature
		// already began with it, which is a test that sometimes asserts
		// nothing.
		if sig[0] == 'A' {
			sig = "B" + sig[1:]
		} else {
			sig = "A" + sig[1:]
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/logs?api-version=2016-04-01", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Log-Type", logType)
	req.Header.Set("x-ms-date", date)
	req.Header.Set("Authorization", "SharedKey "+customerID+":"+sig)
	rec := httptest.NewRecorder()
	serverOf(t, srv).ServeHTTP(rec, req)
	return rec
}

// The agent ingestion API puts records into a workspace, and they are
// QUERYABLE afterwards.
//
// Until this existed, the only thing that could reach a workspace was a
// container app's console, so a diagnostic setting, the AKS monitoring
// add-on and every script using the documented HTTP Data Collector API all
// recorded nothing -- and a query against them came back empty, which is
// indistinguishable from "nothing has been logged yet". That ambiguity is
// the one this file is careful about everywhere else.
//
// The signature is VERIFIED rather than waved through, for the reason the
// SAS work settled: an emulator can honestly verify what it issued, and
// Nimbus issued this key -- it derives it from the workspace's resource id
// so an agent configuration keeps matching across a restart.
func TestTheAgentIngestionAPIAcceptsAndStoresRecords(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, key := newWorkspace(t, srv, "law-ingest")

	body := `[{"Action":"read","Patient":"p-1","Latency":12.5},` +
		`{"Action":"write","Patient":"p-2","Latency":31}]`
	rec := postLogs(t, srv, customerID, key, "CareLinkAudit", body, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s, want 200", rec.Code, rec.Body)
	}

	// Azure names a custom table `{Log-Type}_CL`, and a query copied from
	// a tutorial spells it that way.
	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"CareLinkAudit_CL | take 10"}`)
	if q.Code != http.StatusOK {
		t.Fatalf("query = %d %s", q.Code, q.Body)
	}
	out := q.Body.String()
	for _, want := range []string{"p-1", "p-2", "read", "write"} {
		if !strings.Contains(out, want) {
			t.Errorf("the ingested record is not in the result (missing %q): %s", want, out)
		}
	}
	// The custom columns are COLUMNS, with Azure's own type suffixes, not
	// one opaque blob -- or nothing could filter on them.
	for _, want := range []string{"Action_s", "Patient_s", "Latency_d"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing custom column %q: %s", want, out)
		}
	}

	// And they are queryable, which is what makes the ingestion worth
	// anything. A table whose rows cannot be filtered is a table nobody
	// can ask a question of.
	q = postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"CareLinkAudit_CL | where Action_s == \"read\" | project Patient_s"}`)
	if q.Code != http.StatusOK {
		t.Fatalf("filtered query = %d %s", q.Code, q.Body)
	}
	out = q.Body.String()
	if !strings.Contains(out, "p-1") {
		t.Errorf("the filter dropped the matching row: %s", out)
	}
	if strings.Contains(out, "p-2") {
		t.Errorf("the filter kept a row it should have excluded: %s", out)
	}
}

// A signature that does not verify is REFUSED, and the refusal says which
// thing failed.
//
// Accepting it would make the shared key decoration rather than a
// credential, and the whole reason to verify here is that Nimbus minted the
// key itself.
func TestIngestionRefusesABadSignature(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, key := newWorkspace(t, srv, "law-badsig")

	rec := postLogs(t, srv, customerID, key, "Thing", `[{"a":"b"}]`, true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a tampered signature = %d %s, want 403", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "signature") {
		t.Errorf("the refusal does not say the signature failed: %s", rec.Body)
	}

	// Nothing was stored: a refused request must not be half-applied.
	q := postRaw(t, srv, "/loganalytics/v1/workspaces/"+customerID+"/query",
		`{"query":"Thing_CL | take 10"}`)
	if strings.Contains(q.Body.String(), `"b"`) {
		t.Errorf("a refused record was stored anyway: %s", q.Body)
	}
}

// Ingesting into a workspace nobody created is a 404, exactly as querying
// one is -- and for the same reason: a typo in a customer id must not read
// as a request that worked.
func TestIngestionIntoAnUnknownWorkspaceIs404(t *testing.T) {
	srv, _ := newAppServer(t)
	rec := postLogs(t, srv, "00000000-0000-0000-0000-00000000dead",
		base64.StdEncoding.EncodeToString([]byte("not a real key at all!!")),
		"Thing", `[{"a":"b"}]`, false)
	if rec.Code != http.StatusNotFound {
		t.Errorf("ingest into an unknown workspace = %d %s, want 404", rec.Code, rec.Body)
	}
}

// A missing Log-Type is refused by name, because the table it would create
// has no name without it.
func TestIngestionRefusesAMissingLogType(t *testing.T) {
	srv, _ := newAppServer(t)
	customerID, key := newWorkspace(t, srv, "law-notype")
	rec := postLogs(t, srv, customerID, key, "", `[{"a":"b"}]`, false)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("ingest with no Log-Type = %d %s, want 400", rec.Code, rec.Body)
	}
}
