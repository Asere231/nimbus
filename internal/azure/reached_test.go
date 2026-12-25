package azure

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/run"
)

// A call to a function app's hostname names it nowhere in the path, so the
// record says which app it reached. A call that reached nothing says nothing.
func TestACallToAnAppIsRecordedWithTheAppItReached(t *testing.T) {
	s := newTestServerForFunctions(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer up.Close()
	port, _ := strconv.Atoi(up.URL[strings.LastIndex(up.URL, ":")+1:])
	const id = "/subscriptions/x/sites/fn9"
	s.funcapps.Put(&run.Service{ResourceID: id, Name: "fn9", Container: "nimbus-fnapp-fn9-abc", Port: port})
	call := func(app string) string {
		req := httptest.NewRequest(http.MethodGet, "/api/hello", nil)
		req.Host = app + "." + s.functionsSuffix()
		s.ServeHTTP(httptest.NewRecorder(), req)
		all := s.bus.History()
		return all[len(all)-1].ResourceID
	}
	// Its own code answered 500: it was reached all the same.
	if got := call("fn9"); !strings.EqualFold(got, id) {
		t.Errorf("reached %q", got)
	}
	if got := call("nothere"); got != "" {
		t.Errorf("an app that is not there was reached: %q", got)
	}
}

// A storage account and a vault are hostnames too, and their paths are only
// what is inside them.
func TestADataPlaneCallIsRecordedWithTheResourceItReached(t *testing.T) {
	s := newTestServerForFunctions(t)
	const base = "/subscriptions/11111111-1111-1111-1111-111111111111/resourceGroups/rg/providers/"
	putResource(t, s, "/subscriptions/11111111-1111-1111-1111-111111111111/resourceGroups/rg", `{"location":"eastus"}`)
	putResource(t, s, base+"Microsoft.Storage/storageAccounts/streach", `{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`)
	putResource(t, s, base+"Microsoft.KeyVault/vaults/kvreach", `{"location":"eastus","properties":{"tenantId":"t","sku":{"family":"A","name":"standard"}}}`)
	for host, want := range map[string]string{
		"streach.queue." + s.storageSuffix(): "/storageAccounts/streach", "kvreach." + s.keyVaultSuffix(): "/vaults/kvreach", "nobody.blob." + s.storageSuffix(): "",
	} {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Host = host
		s.ServeHTTP(httptest.NewRecorder(), req)
		all := s.bus.History()
		if got := all[len(all)-1].ResourceID; !strings.HasSuffix(got, want) || (want == "") != (got == "") {
			t.Errorf("%s reached %q", host, got)
		}
	}
}
