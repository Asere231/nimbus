package azure

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

func TestTurningOnTheChangeFeedIsJudgedByTheAccount(t *testing.T) {
	srv, _, acct := storageAccessServer(t, "")
	rg := acct[:strings.Index(acct, "/providers/")]
	put := func(id string, feed map[string]any) (int, string) {
		code, body := do(t, srv, http.MethodPut, id+"/blobServices/default", map[string]any{"properties": map[string]any{"changeFeed": feed}})
		return code, fmt.Sprint(body)
	}
	if code, body := put(acct, map[string]any{"enabled": true, "retentionInDays": 7}); code != 200 {
		t.Fatalf("enabling it on an ordinary account = %d %s", code, body)
	}
	name := acct[strings.LastIndex(acct, "/")+1:]
	az := serverOf(t, srv)
	if az.storage.Store().Account(name).Container(storage.ChangeFeedContainer) == nil {
		t.Error("enabling it made no feed")
	}
	if set := az.storageAccountSettings(name); !set.ChangeFeed || set.ChangeFeedRetention != 7 {
		t.Errorf("the data plane is told %+v", set)
	}
	for _, days := range []any{0, 146001} {
		if code, body := put(acct, map[string]any{"enabled": true, "retentionInDays": days}); code != 400 || !strings.Contains(body, "retentionInDays") {
			t.Errorf("retentionInDays %v = %d %s, want 400 naming it", days, code, body)
		}
	}
	for name, body := range map[string]map[string]any{
		"stfeedhns": {"kind": "StorageV2", "sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{"isHnsEnabled": true}},
		"stfeedv1":  {"kind": "Storage", "sku": map[string]any{"name": "Standard_LRS"}},
		"stfeedpag": {"kind": "StorageV2", "sku": map[string]any{"name": "Premium_LRS"}},
	} {
		id := rg + "/providers/Microsoft.Storage/storageAccounts/" + name
		body["location"] = "eastus"
		if code, res := do(t, srv, http.MethodPut, id, body); code >= 300 {
			t.Fatalf("create %s = %d %v", name, code, res)
		}
		if code, res := put(id, map[string]any{"enabled": true}); code != 409 {
			t.Errorf("enabling it on %s = %d %s, want 409", name, code, res)
		}
		if code, res := put(id, map[string]any{"enabled": false}); code != 200 {
			t.Errorf("sending it OFF on %s = %d %s, want 200", name, code, res)
		}
	}
}

// Graph is not ARM, so no role assignment decides it: a principal with no
// roles may still ask who it is.
func TestGraphNeedsNoRoleAssignment(t *testing.T) {
	srv, _ := newTestServer(t)
	az := serverOf(t, srv)
	az.cfg.EnforceIAM = true
	code, doc := graphGet(t, srv, GraphPrefix+"v1.0/servicePrincipals"+spnFilter("nobody"), az.cfg.PublicURL+"/graph/")
	if code != 200 {
		t.Errorf("= %d %v", code, doc)
	}
}

// The sweep runs on a ticker with no seam to drive it, so its call is read
// from the source, as the other sweeps' are.
func TestTheChangeFeedSweepIsCalled(t *testing.T) {
	src, err := os.ReadFile("keyvault.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "s.storage.SweepChangeFeeds(now)") {
		t.Error("nothing finalizes or expires a change feed")
	}
}
