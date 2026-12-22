package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

// protected is what a restore policy needs, changed by each case.
func protected(change func(p map[string]any)) map[string]any {
	p := map[string]any{
		"isVersioningEnabled":   true,
		"changeFeed":            map[string]any{"enabled": true},
		"deleteRetentionPolicy": map[string]any{"enabled": true, "days": 7},
		"restorePolicy":         map[string]any{"enabled": true, "days": 6},
	}
	if change != nil {
		change(p)
	}
	return map[string]any{"properties": p}
}

func TestARestorePolicyNeedsItsThreeFeatures(t *testing.T) {
	srv, _, acct := storageAccessServer(t, "")
	id := acct + "/blobServices/default"
	for name, change := range map[string]func(map[string]any){
		"isVersioningEnabled":           func(p map[string]any) { p["isVersioningEnabled"] = false },
		"changeFeed.enabled":            func(p map[string]any) { delete(p, "changeFeed") },
		"deleteRetentionPolicy.enabled": func(p map[string]any) { delete(p, "deleteRetentionPolicy") },
		"deleteRetentionPolicy.days":    func(p map[string]any) { p["restorePolicy"].(map[string]any)["days"] = 7 },
		"from 1":                        func(p map[string]any) { delete(p["restorePolicy"].(map[string]any), "days") },
		"changeFeed.retentionInDays":    func(p map[string]any) { p["changeFeed"].(map[string]any)["retentionInDays"] = 6 },
		"allowPermanentDelete":          func(p map[string]any) { p["deleteRetentionPolicy"].(map[string]any)["allowPermanentDelete"] = true },
	} {
		if code, body := do(t, srv, http.MethodPut, id, protected(change)); code != 400 || !strings.Contains(fmt.Sprint(body), name) {
			t.Errorf("without %s = %d %v, want 400 naming it", name, code, body)
		}
	}

	code, body := do(t, srv, http.MethodPut, id, protected(nil))
	if code != 200 {
		t.Fatalf("with all three = %d %v", code, body)
	}
	enabled := func(body map[string]any) string {
		return fmt.Sprint(body["properties"].(map[string]any)["restorePolicy"].(map[string]any)["lastEnabledTime"])
	}
	first := enabled(body)
	if _, err := time.Parse(time.RFC3339, first); err != nil {
		t.Errorf("lastEnabledTime = %q", first)
	}
	if _, body = do(t, srv, http.MethodPut, id, protected(nil)); enabled(body) != first {
		t.Errorf("writing it again moved lastEnabledTime from %s to %s", first, enabled(body))
	}
	// None of the three can be turned off under it, on either plane.
	if code, _ := do(t, srv, http.MethodPatch, id, map[string]any{"properties": map[string]any{"isVersioningEnabled": false}}); code != 400 {
		t.Errorf("turning versioning off under it = %d, want 400", code)
	}
	az := serverOf(t, srv)
	name := acct[strings.LastIndex(acct, "/")+1:]
	if why := az.setBlobRetention(name, 0, false); why == "" {
		t.Error("the data plane turned soft delete off under it")
	}
	if set := az.storageAccountSettings(name); set.BlobRetention != 7 {
		t.Errorf("the refused write left soft delete at %d days, want 7", set.BlobRetention)
	}
	if why := az.setBlobRetention(name, 30, false); why != "" {
		t.Errorf("more days were refused: %s", why)
	}
}

func TestARestorePolicyIsForAStandardV2Account(t *testing.T) {
	for want, set := range map[bool][]storage.AccountSettings{
		true:  {{}, {Kind: "StorageV2"}},
		false: {{HNS: true}, {Kind: "BlobStorage"}, {Kind: "BlockBlobStorage", Premium: true}, {Kind: "StorageV2", Premium: true}},
	} {
		for _, s := range set {
			if err := restorePolicyAllowed(protected(nil)["properties"].(map[string]any), s); (err == nil) != want {
				t.Errorf("%+v: %v, want allowed = %v", s, err, want)
			}
		}
	}
}

func TestRestoringBlobRangesThroughARM(t *testing.T) {
	srv, _, acct := storageAccessServer(t, "")
	az := serverOf(t, srv)
	name := acct[strings.LastIndex(acct, "/")+1:]
	restore := func(at string, ranges ...any) (int, map[string]any) {
		return do(t, srv, http.MethodPost, acct+"/restoreBlobRanges", map[string]any{"timeToRestore": at, "blobRanges": ranges})
	}
	all := map[string]any{"startRange": "", "endRange": ""}
	stamp := func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }

	if code, _ := restore(stamp(time.Now()), all); code != 409 {
		t.Errorf("with no policy = %d, want 409", code)
	}
	before := time.Now()
	if code, body := do(t, srv, http.MethodPut, acct+"/blobServices/default", protected(nil)); code != 200 {
		t.Fatalf("PUT = %d %v", code, body)
	}
	c, _ := az.storage.Store().Account(name).CreateContainer("docs", nil, "")
	time.Sleep(2 * time.Millisecond)
	at := time.Now()
	time.Sleep(2 * time.Millisecond)
	c.PutBlob(&storage.Blob{Name: "later", Content: []byte("x")})
	time.Sleep(2 * time.Millisecond)

	eleven := []any{}
	for i := 0; i < 11; i++ {
		eleven = append(eleven, all)
	}
	for what, call := range map[string]func() (int, map[string]any){
		"before the policy": func() (int, map[string]any) { return restore(stamp(before.Add(-time.Second)), all) },
		"the future":        func() (int, map[string]any) { return restore(stamp(time.Now().Add(time.Hour)), all) },
		"no time":           func() (int, map[string]any) { return restore("yesterday", all) },
		"eleven ranges":     func() (int, map[string]any) { return restore(stamp(at), eleven...) },
		"an empty range": func() (int, map[string]any) {
			return restore(stamp(at), map[string]any{"startRange": "b", "endRange": "a"})
		},
	} {
		if code, body := call(); code != 400 {
			t.Errorf("%s = %d %v, want 400", what, code, body)
		}
	}
	if c.Blob("later") == nil {
		t.Fatal("a refused restore changed the account")
	}

	code, body := restore(stamp(at), all)
	if code != 200 || body["status"] != "Complete" || body["restoreId"] == "" {
		t.Fatalf("the restore = %d %v", code, body)
	}
	if c.Blob("later") != nil {
		t.Error("a blob made after the restore point is still there")
	}
	// Only a read that asks shows it, or a client would find a property
	// nobody configured.
	status := func(query string) any {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+acct+"?api-version=2023-05-01"+query, nil)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(res.Body).Decode(&body)
		return body["properties"].(map[string]any)["blobRestoreStatus"]
	}
	if st, _ := status("&$expand=blobRestoreStatus").(map[string]any); st["status"] != "Complete" {
		t.Errorf("blobRestoreStatus = %v", st)
	}
	if st := status(""); st != nil {
		t.Errorf("a plain read shows blobRestoreStatus = %v", st)
	}
}

// Days older than the policy's window are refused even where the policy has
// been on for longer.
func TestARestorePointIsNoOlderThanThePolicysDays(t *testing.T) {
	srv, _, acct := storageAccessServer(t, "")
	az := serverOf(t, srv)
	do(t, srv, http.MethodPut, acct+"/blobServices/default", protected(nil))
	later := time.Now().AddDate(0, 0, 30)
	for days, want := range map[int]int{-5: 200, -7: 400} {
		rec := httptest.NewRecorder()
		tgt, _ := parseTarget(acct)
		tgt.Action = "restoreBlobRanges"
		az.restoreBlobRanges(rec, tgt, map[string]any{"timeToRestore": later.AddDate(0, 0, days).Format(time.RFC3339)}, later)
		if rec.Code != want {
			t.Errorf("%d days back with days = 6: %d %s, want %d", days, rec.Code, rec.Body, want)
		}
	}
}
