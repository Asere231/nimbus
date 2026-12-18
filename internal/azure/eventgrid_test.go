package azure

import (
	"net/url"
	"strings"
	"testing"
)

// azurerm reads an Event Grid topic's properties.endpoint into `endpoint`
// and POSTs listKeys for primary_access_key / secondary_access_key. Spec-only,
// the endpoint was never filled and listKeys was the generic empty answer,
// so the NovaBank function app's EVENTGRID_TOPIC_ENDPOINT setting came out
// as an empty string while the apply reported success. Both are derived
// from the resource id, so a second read cannot disagree with the first.
func TestAnEventGridTopicHasAnEndpointAndKeys(t *testing.T) {
	srv, _ := newTestServer(t)
	rg := sub + "/resourceGroups/rg-eg"
	do(t, srv, "PUT", rg, map[string]any{"location": "eastus"})
	id := rg + "/providers/Microsoft.EventGrid/topics/EGT-Novabank"
	if code, body := do(t, srv, "PUT", id, map[string]any{"location": "eastus", "properties": map[string]any{}}); code >= 300 {
		t.Fatalf("topic create = %d: %v", code, body)
	}
	_, got := do(t, srv, "GET", id, nil)
	endpoint := str(got["properties"].(map[string]any)["endpoint"])
	// Our port, since 2026-12-18: the endpoint is served (eventgrid_topics.go).
	u, _ := url.Parse(srv.URL)
	if want := "https://egt-novabank.eastus-1." + EventGridSuffix + ":" + u.Port() + "/api/events"; endpoint != want {
		t.Errorf("endpoint = %q, want %q", endpoint, want)
	}
	if !strings.HasSuffix(EventGridSuffix, ".nimbus.localhost") {
		t.Errorf("EventGridSuffix %q leaves *.nimbus.localhost", EventGridSuffix)
	}

	code, keys := do(t, srv, "POST", id+"/listKeys", nil)
	if code != 200 || str(keys["key1"]) == "" || str(keys["key2"]) == "" || keys["key1"] == keys["key2"] {
		t.Fatalf("listKeys = %d %v, want two different keys", code, keys)
	}
	if _, again := do(t, srv, "POST", id+"/listKeys", nil); again["key1"] != keys["key1"] {
		t.Error("topic keys changed between reads; azurerm stores them")
	}
}
