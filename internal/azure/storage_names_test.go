package azure

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// signedStorage sends one data-plane request, signed with the account's key.
func signedStorage(t *testing.T, srv *httptest.Server, s *Server, account string, svc storage.Service, method, path, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = account + "." + string(svc) + "." + s.storageSuffix()
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", storage.APIVersion)
	sig, err := storage.Sign(s.storage.Store().Account(account).Keys[0], storage.StringToSign(req, account, svc, false))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "SharedKey "+account+":"+sig)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res, string(out)
}

func armNames(t *testing.T, srv *httptest.Server, path string) string {
	t.Helper()
	_, body := do(t, srv, "GET", path, nil)
	out := ""
	for _, v := range toList(body["value"]) {
		out += str(v.(map[string]any)["name"]) + " "
	}
	return out
}

func TestQueuesAndTablesAreOneThingOnBothSides(t *testing.T) {
	srv, s, acct := shareLab(t)
	a := s.storage.Store().Account("stshares")
	for _, k := range []struct{ kind, path string }{
		{kindQueue, acct + "/queueServices/default/queues"}, {kindTable, acct + "/tableServices/default/tables"},
	} {
		there := func(name string) bool {
			if k.kind == kindQueue {
				return a.Queue(name) != nil
			}
			return a.Table(name) != nil
		}
		// ARM to the data plane. The generated client takes 200 and 204 only.
		code, out := do(t, srv, "PUT", k.path+"/arm1", map[string]any{"properties": map[string]any{}})
		if code != 200 || !there("arm1") {
			t.Errorf("%s: ARM create %d %v, on the data plane %v", k.kind, code, out, there("arm1"))
		}
		// And back, as a client does it.
		if k.kind == kindQueue {
			signedStorage(t, srv, s, "stshares", storage.ServiceQueue, "PUT", "/dp1", "", nil)
		} else {
			signedStorage(t, srv, s, "stshares", storage.ServiceTable, "POST", "/Tables", `{"TableName":"dp1"}`, nil)
		}
		if got := armNames(t, srv, k.path); got != "arm1 dp1 " {
			t.Errorf("%s: ARM lists %q", k.kind, got)
		}
		if code, _ := do(t, srv, "GET", k.path+"/dp1", nil); code != 200 {
			t.Errorf("%s: ARM read %d", k.kind, code)
		}
		if k.kind == kindQueue {
			signedStorage(t, srv, s, "stshares", storage.ServiceQueue, "DELETE", "/dp1", "", nil)
		} else {
			signedStorage(t, srv, s, "stshares", storage.ServiceTable, "DELETE", "/Tables('dp1')", "", nil)
		}
		if got := armNames(t, srv, k.path); got != "arm1 " {
			t.Errorf("%s: after a data-plane delete ARM lists %q", k.kind, got)
		}
		if code, _ := do(t, srv, "DELETE", k.path+"/arm1", nil); code != 204 || there("arm1") {
			t.Errorf("%s: ARM delete %d, still there %v", k.kind, code, there("arm1"))
		}
	}
}

func TestAQueuesMetadataIsTheSameOnBothSides(t *testing.T) {
	srv, s, acct := shareLab(t)
	q := acct + "/queueServices/default/queues/"
	do(t, srv, "PUT", q+"a", map[string]any{"properties": map[string]any{"metadata": map[string]any{"k": "v"}}})
	if got := s.storage.Store().Account("stshares").Queue("a").Meta()["k"]; got != "v" {
		t.Errorf("ARM's metadata reached the queue as %q", got)
	}
	signedStorage(t, srv, s, "stshares", storage.ServiceQueue, "PUT", "/dpq", "", map[string]string{"x-ms-meta-k": "w"})
	_, out := do(t, srv, "GET", q+"dpq", nil)
	if meta, _ := out["properties"].(map[string]any)["metadata"].(map[string]any); meta["k"] != "w" {
		t.Errorf("the queue's metadata in ARM: %v", out)
	}
	// Set Queue Metadata reaches it too, and clears it.
	for _, headers := range []map[string]string{{"x-ms-meta-j": "x"}, nil} {
		signedStorage(t, srv, s, "stshares", storage.ServiceQueue, "PUT", "/dpq?comp=metadata", "", headers)
		_, out = do(t, srv, "GET", q+"dpq", nil)
		meta, _ := out["properties"].(map[string]any)["metadata"].(map[string]any)
		if len(meta) != len(headers) || headers != nil && meta["j"] != "x" {
			t.Errorf("after Set Queue Metadata %v ARM has %v", headers, meta)
		}
	}
}

// What an older Nimbus stored on one side only.
func TestOneSidedNamesAreAdopted(t *testing.T) {
	srv, s, acct := shareLab(t)
	a := s.storage.Store().Account("stshares")
	do(t, srv, "PUT", acct+"/queueServices/default/queues/armq", map[string]any{"properties": map[string]any{}})
	do(t, srv, "PUT", acct+"/tableServices/default/tables/armt", map[string]any{"properties": map[string]any{}})
	a.DeleteQueue("armq")
	a.DeleteTable("armt")
	a.CreateQueue("dpq", nil)
	a.CreateTable("dpt")
	s.adoptNames()
	if a.Queue("armq") == nil || a.Table("armt") == nil {
		t.Error("ARM's names did not reach the data plane")
	}
	if q, tb := armNames(t, srv, acct+"/queueServices/default/queues"), armNames(t, srv, acct+"/tableServices/default/tables"); q != "armq dpq " || tb != "armt dpt " {
		t.Errorf("ARM lists %q and %q", q, tb)
	}
}
