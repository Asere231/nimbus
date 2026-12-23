package azure

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// "You can't change the properties and scope of an existing role assignment.
// Reusing the same role assignment name doesn't allow you to replace the
// assigned principal or role." (learn.microsoft.com/azure/role-based-access-
// control/troubleshooting, read 2026-12-23). Were it allowed, writing a Reader
// over an Owner would take the Owner away from under a condition on deleting.
func TestAnAssignmentCannotBecomeAnother(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	scope := delegate(t, srv, requestRole+" GuidEquals "+roleBlobReader, resourceRole+" GuidEquals "+roleBlobReader)
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/owner"
	do(t, srv, http.MethodPut, at, roleBody(roleOwner, otherPerson, ""))
	for name, body := range map[string]map[string]any{
		"another role": roleBody(roleBlobReader, otherPerson, ""), "another principal": roleBody(roleOwner, appPrincipal, ""),
	} {
		code, out := do(t, srv, http.MethodPut, at, body)
		if code != 400 || !strings.Contains(string(mustJSON(out)), "RoleAssignmentUpdateNotPermitted") {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	if code, _ := asPrincipal(t, srv, appPrincipal, http.MethodPut, at, roleBody(roleBlobReader, otherPerson, "")); code != 400 {
		t.Errorf("the delegated administrator: %d", code)
	}
	// The same one again, however it is spelt, and with a condition now.
	same := roleBody(strings.ToUpper(roleOwner), strings.ToUpper(otherPerson), "")
	same["properties"].(map[string]any)["roleDefinitionId"] = "/providers/Microsoft.Authorization/roleDefinitions/" + strings.ToUpper(roleOwner)
	same["properties"].(map[string]any)["condition"] = "@Environment[isPrivateLink] BoolEquals false"
	same["properties"].(map[string]any)["conditionVersion"] = "2.0"
	if code, out := do(t, srv, http.MethodPut, at, same); code != 200 {
		t.Errorf("the same assignment: %d %v", code, out)
	}
}

// A condition sees what the handler will act on, however a request spells it.
func TestAConditionSeesWhatTheHandlerReads(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	dfs := strings.Replace(host, ".blob.", ".dfs.", 1)
	const list = "/docs?restype=container&comp=list"
	for _, c := range []struct {
		condition, host, path string
		want                  int
	}{
		{"%include ForAllOfAllValues:StringNotEquals {'metadata'}", host, list + "&include=snapshots&include=metadata", 403},
		{"%include ForAllOfAllValues:StringNotEquals {'metadata'}", host, list + "&include=snapshots&include=tags", 200},
		{"%prefix StringStartsWith 'logs/'", host, list + "&prefix=/logs/", 403},
		{"%prefix StringNotLike 'logs*'", dfs, "/docs?resource=filesystem&recursive=true&directory=//logs/", 403},
		{"%prefix StringEquals 'logs'", dfs, "/docs?resource=filesystem&recursive=true&directory=/logs/", 200},
	} {
		assignIf(t, srv, id, roleBlobReader, c.condition)
		code, body, _ := storageCall(t, srv, c.host, "GET", c.path, map[string]string{
			"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06"}, "")
		if code != c.want {
			t.Errorf("%s: %s answered %d, want %d %s", c.condition, c.path, code, c.want, body)
		}
	}
}

// x-ms-copy-source-tag-option: COPY reads the source's tags and writes them on
// the copy, so it needs leave for both, "permission to the Get Blob Tags
// operation on the source blob and the Set Blob Tags operation on the
// destination blob" (Copy Blob From URL, read 2026-12-23), and a condition on
// tags being written is about it too.
func TestCopyingTagsNeedsLeaveForTags(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	copyTo := func(name, option string) int {
		code, _, _ := storageCall(t, srv, host, "PUT", "/docs/"+name, map[string]string{
			"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06", "x-ms-requires-sync": "true",
			"x-ms-copy-source": "https://" + host + "/docs/baker.txt", "x-ms-copy-source-tag-option": option}, "")
		return code
	}
	docs := serverOf(t, srv).storage.Store().Account("stcond").Container("docs")
	const always = "@Environment[isPrivateLink] BoolEquals false"
	const noTags = "!(%write AND %WithTags) AND !(%add AND %WithTags)"
	for _, c := range []struct {
		name, role, condition, option string
		want                          int
	}{
		{"an Owner", roleBlobOwner, always, "COPY", 202},
		{"a Contributor holds nothing on tags", roleBlobContrib, always, "COPY", 403},
		{"a Contributor who leaves them", roleBlobContrib, always, "REPLACE", 202},
		{"an Owner who may not write tags", roleBlobOwner, noTags, "COPY", 403},
		{"an Owner who may not read them", roleBlobOwner, "!(ActionMatches{'" + blobsType + "/tags/read'})", "COPY", 403},
		{"an Owner of one kind", roleBlobOwner, "(" + noTags + ") OR (%newtag StringEquals 'Cascade')", "COPY", 403},
		{"an Owner who writes none", roleBlobOwner, noTags, "REPLACE", 202},
	} {
		assignIf(t, srv, id, c.role, c.condition)
		docs.DeleteBlob("copy")
		if code := copyTo("copy", c.option); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
		if b := docs.Blob("copy"); (b != nil) != (c.want < 300) {
			t.Errorf("%s: the copy is there: %v", c.name, b != nil)
		}
	}
}

// An identity's delivery is a request to a queue, so a condition on the queue
// decides it like any other.
func TestADeliveryIsHeldToItsIdentitysCondition(t *testing.T) {
	srv, _ := newTestServerWith(t, func(c *Config) { c.EnforceIAM = true })
	f := newEventGridFixtureOn(t, srv)
	az := testServers[srv]
	id, _, _ := f.putTopic(t, "orders", nil)
	mustPut(t, srv, id, map[string]any{"location": "eastus", "identity": map[string]any{"type": "SystemAssigned"}, "properties": map[string]any{}})
	_, topic := do(t, srv, "GET", id, nil)
	principal := str(topic["identity"].(map[string]any)["principalId"])
	const sender = "c6a89b2d-59bc-44d0-9896-0f6e12d7b80a"
	may := func(role, condition string, actions []string, resource string) string {
		body := roleBody(role, principal, "")
		body["properties"].(map[string]any)["condition"] = short.Replace(condition)
		body["properties"].(map[string]any)["conditionVersion"] = "2.0"
		at := f.acct + "/providers/Microsoft.Authorization/roleAssignments/d"
		do(t, srv, "DELETE", at, nil)
		mustPut(t, srv, at, body)
		return az.identityMay(principal, actions, resource)
	}
	kv, blobs := f.acct+"/queueServices/default/queues/kv", f.acct+"/blobServices/default/containers/dead"
	if why := may(sender, "%queue StringEquals 'kv'", identityActions["queue"], kv); why != "" {
		t.Errorf("its own queue: %s", why)
	}
	if why := may(sender, "%queue StringEquals 'other'", identityActions["queue"], kv); !strings.Contains(why, "is not met") {
		t.Errorf("another queue: %q", why)
	}
	if why := may(roleBlobContrib, "%container StringEquals 'dead' AND !(%WithTags)", blobWriteActions, blobs); why != "" {
		t.Errorf("the dead-letter container: %s", why)
	}
	name := f.acct[strings.LastIndex(f.acct, "/")+1:]
	dead, _ := az.storage.Store().Account(name).CreateContainer("dead", nil, "")
	az.deadLetter(egSubscription{name: "s", id: id, dlIdentity: true, dlPrincipal: principal, dlResource: f.acct, dlAccount: name, dlContainer: "dead"},
		&egPending{Event: []byte(`{"id":"1"}`), EventType: "t"}, "x", time.Now())
	if n := len(dead.Blobs("")); n != 1 {
		t.Errorf("%d dead-lettered, want 1", n)
	}

	// And the delivery asks about the queue it is for.
	may(sender, "%queue StringEquals 'kv'", identityActions["queue"], kv)
	mustPut(t, srv, id+"/eventSubscriptions/s", map[string]any{"properties": map[string]any{"deliveryWithResourceIdentity": map[string]any{
		"identity": map[string]any{"type": "SystemAssigned"}, "destination": queueDest(f.acct, "kv")}}})
	_, keys := do(t, srv, "POST", id+"/listKeys", nil)
	f.publishTo(t, str(topic["properties"].(map[string]any)["endpoint"]), oneGridEvent, map[string]string{"aeg-sas-key": str(keys["key1"])})
	if n := len(f.messages(t, "kv")); n != 1 {
		t.Errorf("%d delivered, want 1", n)
	}
}
