package azure

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func patched(t *testing.T, s *Server, id, body string) map[string]any {
	t.Helper()
	rec := doReq(t, s, http.MethodPatch, id, body)
	if rec.Code != 200 {
		t.Fatalf("PATCH %s = %d %s", body, rec.Code, rec.Body)
	}
	for _, raw := range []string{rec.Body.String(), doReq(t, s, http.MethodGet, id, "").Body.String()} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		if p := nullPaths(doc, ""); len(p) > 0 {
			t.Errorf("after %s it answers with nulls at %v", body, p)
		}
	}
	return resourceBody(t, s, id)
}

func resourceBody(t *testing.T, s *Server, id string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(doReq(t, s, http.MethodGet, id, "").Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// "A field with a value of null instructs the service to delete the field"
// (Microsoft's Azure REST API guidelines, read 2026-12-24). It was stored.
func TestANullInAPatchRemovesTheField(t *testing.T) {
	s, _ := newCodeSiteServer(t)
	id := webRunSite[:strings.Index(webRunSite, "/providers/")] + "/providers/Microsoft.Network/virtualNetworks/v"
	putResource(t, s, id, `{"location":"eastus","tags":{"a":"1","b":"2"},"properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},"flowTimeoutInMinutes":4}}`)
	doc := patched(t, s, id, `{"tags":{"a":null,"never":null},"properties":{"flowTimeoutInMinutes":null}}`)
	tags, _ := doc["tags"].(map[string]any)
	props, _ := doc["properties"].(map[string]any)
	if len(tags) != 1 || tags["b"] != "2" {
		t.Errorf("tags are %v", tags)
	}
	if _, has := props["flowTimeoutInMinutes"]; has || props["addressSpace"] == nil {
		t.Errorf("properties are %v", props)
	}
	// An object that was not there comes in without its nulls.
	if doc = patched(t, s, id, `{"properties":{"dhcpOptions":{"dnsServers":["10.0.0.4"],"x":null}}}`); string(mustJSON(doc["properties"].(map[string]any)["dhcpOptions"])) != `{"dnsServers":["10.0.0.4"]}` {
		t.Errorf("%v", doc["properties"])
	}
	if doc = patched(t, s, id, `{"tags":null}`); doc["tags"] != nil {
		t.Errorf("tags are %v", doc["tags"])
	}
	// "If the field cannot be deleted, then return 400-BadRequest."
	for _, field := range []string{"id", "name", "type", "location", "properties"} {
		rec := doReq(t, s, http.MethodPatch, id, `{"`+field+`":null}`)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), field) {
			t.Errorf("%s: null = %d %s", field, rec.Code, rec.Body)
		}
	}
	if doc = resourceBody(t, s, id); doc["location"] != "eastus" || doc["properties"].(map[string]any)["addressSpace"] == nil {
		t.Errorf("a refused patch changed it: %v", doc)
	}
}

// A site's configuration is the site's, whichever path writes it.
func TestANullInASitesConfigClearsTheField(t *testing.T) {
	s, f := newCodeSiteServer(t)
	id := codeSite(t, s, "nl", "PYTHON|3.11", `,"appCommandLine":"old","alwaysOn":true`)
	before := startsOf(f)
	doc := patched(t, s, id+"/config/web", `{"properties":{"appCommandLine":null}}`)
	s.waitForProvisions()
	props := doc["properties"].(map[string]any)
	if _, has := props["appCommandLine"]; has || props["alwaysOn"] != true || props["linuxFxVersion"] != "PYTHON|3.11" {
		t.Errorf("the configuration is %v", props)
	}
	if cfg := siteProps(t, s, id)["siteConfig"].(map[string]any); cfg["appCommandLine"] != nil {
		t.Errorf("the site keeps %v", cfg["appCommandLine"])
	}
	if opts, _ := runFor(t, f, id); startsOf(f) != before+1 || len(opts.Args) != 0 {
		t.Errorf("run %d times more, with %v", startsOf(f)-before, opts.Args)
	}
	// What an earlier patch wrote is not written again by a later one.
	patched(t, s, id+"/config/web", `{"properties":{"appCommandLine":"first"}}`)
	putResource(t, s, id, `{"location":"eastus","kind":"app,linux","properties":{"siteConfig":{"linuxFxVersion":"PYTHON|3.11","appCommandLine":"second"}}}`)
	doc = patched(t, s, id+"/config/web", `{"properties":{"alwaysOn":false}}`)
	if props = doc["properties"].(map[string]any); props["appCommandLine"] != "second" || props["alwaysOn"] != false {
		t.Errorf("a patch of alwaysOn left %v", props)
	}
	// A patch that makes something stores no null either.
	patched(t, s, id+"/config/logs", `{"properties":{"httpLogs":{"fileSystem":null,"x":1}}}`)
	// The answer to a write is the configuration, as a read gives it.
	var said map[string]any
	_ = json.Unmarshal(doReq(t, s, http.MethodPatch, id+"/config/web", `{"properties":{"http20Enabled":true}}`).Body.Bytes(), &said)
	if props, _ = said["properties"].(map[string]any); props["appCommandLine"] != "second" || props["http20Enabled"] != true {
		t.Errorf("the write answers %v", said)
	}
	s.waitForProvisions()
}
