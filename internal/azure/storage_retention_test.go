package azure

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

func TestBlobSoftDeleteIsOneSettingOnBothSides(t *testing.T) {
	srv, s, acct := shareLab(t)
	id := acct + "/blobServices/default"
	set := func(policy map[string]any) (int, map[string]any) {
		return do(t, srv, http.MethodPut, id, map[string]any{"properties": map[string]any{"deleteRetentionPolicy": policy}})
	}
	if code, out := set(map[string]any{"enabled": true, "days": 7, "allowPermanentDelete": true}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if got := s.storageAccountSettings("stshares"); got.BlobRetention != 7 || !got.PermanentDelete {
		t.Errorf("the data plane is told %+v", got)
	}
	const props = "/?restype=service&comp=properties"
	if _, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", props, "", nil); !strings.Contains(body, "<Days>7</Days><AllowPermanentDelete>true") {
		t.Errorf("the data plane reads %s", body)
	}
	off := `<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>3</Days></DeleteRetentionPolicy></StorageServiceProperties>`
	if res, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", props, off, nil); res.StatusCode != 202 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	_, out := do(t, srv, "GET", id, nil)
	if p := out["properties"].(map[string]any)["deleteRetentionPolicy"].(map[string]any); p["days"] != 3.0 || p["enabled"] != true {
		t.Errorf("ARM reads %v", p)
	}
	for _, days := range []any{0, 366, nil} {
		if code, _ := set(map[string]any{"enabled": true, "days": days}); code != 400 {
			t.Errorf("%v days: %d", days, code)
		}
	}
	// Through the real route: delete, then have it back.
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c?restype=container", "", nil)
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/b", "bytes", map[string]string{"x-ms-blob-type": "BlockBlob"})
	signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "DELETE", "/c/b", "", nil)
	if res, _ := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "PUT", "/c/b?comp=undelete", "", nil); res.StatusCode != 200 {
		t.Errorf("undelete: %d", res.StatusCode)
	}
	if _, body := signedStorage(t, srv, s, "stshares", storage.ServiceBlob, "GET", "/c/b", "", nil); body != "bytes" {
		t.Errorf("came back as %q", body)
	}
}

func TestBlobSoftDeleteIsRefusedOnAHierarchicalNamespace(t *testing.T) {
	srv, s, acct := shareLab(t)
	_, body := do(t, srv, "GET", acct, nil)
	body["properties"].(map[string]any)["isHnsEnabled"] = true
	do(t, srv, "PUT", acct, body)
	if code, out := do(t, srv, "PATCH", acct+"/blobServices/default", map[string]any{"properties": map[string]any{
		"deleteRetentionPolicy": map[string]any{"enabled": true, "days": 7}}}); code != 400 {
		t.Errorf("ARM: %d %v", code, out)
	}
	if why := s.setBlobRetention("stshares", 7, false); !strings.Contains(why, "hierarchical") {
		t.Errorf("the data plane: %q", why)
	}
	if why := s.setBlobRetention("stshares", 0, false); why != "" {
		t.Errorf("turning it off: %q", why)
	}
}
