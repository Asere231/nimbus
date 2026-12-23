package azure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/azure/storage"
)

const blobsType = "Microsoft.Storage/storageAccounts/blobServices/containers/blobs"

// attribute spellings, short enough to read in a table.
var short = strings.NewReplacer(
	"%container", "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers:name]",
	"%meta", "@Resource[Microsoft.Storage/storageAccounts/blobServices/containers/metadata:Env]",
	"%account", "@Resource[Microsoft.Storage/storageAccounts:name]",
	"%hns", "@Resource[Microsoft.Storage/storageAccounts:isHnsEnabled]",
	"%path", "@Resource["+blobsType+":path]",
	"%current", "@Resource["+blobsType+":isCurrentVersion]",
	"%tag", "@Resource["+blobsType+"/tags:Project<$key_case_sensitive$>]",
	"%newtag", "@Request["+blobsType+"/tags:Project<$key_case_sensitive$>]",
	"%newkeys", "@Request["+blobsType+"/tags&$keys$&]",
	"%prefix", "@Request["+blobsType+":prefix]",
	"%include", "@Request["+blobsType+":include]",
	"%version", "@Request["+blobsType+":versionId]",
	"%snapshot", "@Request["+blobsType+":snapshot]",
	"%queue", "@Resource[Microsoft.Storage/storageAccounts/queueServices/queues:name]",
	"%List", "SubOperationMatches{'Blob.List'}",
	"%WithTags", "SubOperationMatches{'Blob.Write.WithTagHeaders'}",
	"%Tier", "SubOperationMatches{'Blob.Write.Tier'}",
	"%read", "ActionMatches{'"+blobsType+"/read'}",
	"%write", "ActionMatches{'"+blobsType+"/write'}",
	"%add", "ActionMatches{'"+blobsType+"/add/action'}",
	"%delete", "ActionMatches{'"+blobsType+"/delete'}",
	"%setTags", "ActionMatches{'"+blobsType+"/tags/write'}",
)

// assignIf gives appPrincipal a role under a condition, in place of the one
// this test gave it before.
func assignIf(t *testing.T, srv *httptest.Server, scope, role, condition string) (int, map[string]any) {
	t.Helper()
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/cond"
	do(t, srv, http.MethodDelete, at, nil) // a role cannot be changed in place
	return do(t, srv, http.MethodPut, at, map[string]any{
		"properties": map[string]any{
			"roleDefinitionId": "/subscriptions/" + DefaultSubscriptionID + "/providers/Microsoft.Authorization/roleDefinitions/" + role,
			"principalId":      appPrincipal, "condition": short.Replace(condition), "conditionVersion": "2.0"}})
}

// conditionLab is an account with something for each attribute to be about.
func conditionLab(t *testing.T, srv *httptest.Server) (id, host string, versions []string, snapshot string) {
	t.Helper()
	id, host = makeAccount(t, srv, "stcond")
	do(t, srv, http.MethodPut, id+"/blobServices/default", map[string]any{"properties": map[string]any{"isVersioningEnabled": true}})
	a := serverOf(t, srv).storage.Store().Account("stcond")
	other, _ := a.CreateContainer("other", map[string]string{"env": "prod"}, "")
	other.PutBlob(&storage.Blob{Name: "o.txt", Content: []byte("o")})
	docs := a.Container("docs")
	// A container learns the account's settings when a client addresses it.
	blobReq(t, srv, host, "GET", "/docs/hello.txt", storageToken(DefaultObjectID, nil), "")
	for _, project := range []string{"Skagit", "Cascade"} {
		b := docs.PutBlob(&storage.Blob{Name: "logs/a.txt", Content: []byte("a"), Tags: map[string]string{"Project": project}})
		versions = append(versions, b.Version)
	}
	docs.PutBlob(&storage.Blob{Name: "baker.txt", Content: []byte("b"), Tags: map[string]string{"Project": "Baker"}})
	s, ok := docs.TakeSnapshot("logs/a.txt", nil)
	if !ok || versions[0] == "" || versions[0] == versions[1] {
		t.Fatalf("no snapshot or versions: %v %v", ok, versions)
	}
	versions[1] = docs.Blob("logs/a.txt").Version // a snapshot makes one
	return id, host, versions, s.Snapshot
}

// What each condition lets through and what it stops, by operation. "+" is a
// request it allows and "-" one it refuses.
func TestAConditionDecides(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, versions, snap := conditionLab(t, srv)
	tagsBody := func(kv ...string) string {
		s := "<Tags><TagSet>"
		for i := 0; i < len(kv); i += 2 {
			s += "<Tag><Key>" + kv[i] + "</Key><Value>" + kv[i+1] + "</Value></Tag>"
		}
		return s + "</TagSet></Tags>"
	}
	const (
		list = "GET /docs?restype=container&comp=list"
		get  = "GET /docs/logs/a.txt"
	)
	for _, c := range []struct {
		name, role, condition string
		requests              []string // sign, method, path, then a |header or a body
	}{
		{"a container by name", roleBlobOwner, "(!(%read)) OR (%container StringEquals 'docs')",
			[]string{"+" + get, "+" + list, "-GET /other/o.txt", "-GET /other?restype=container&comp=list", "+PUT /other/new.txt"}},
		{"with no action it narrows them all", roleBlobReader, "%container StringEquals 'other'",
			[]string{"-" + get, "+GET /other/o.txt"}},
		{"a path, and listing left alone", roleBlobReader, "(!(%read AND NOT %List)) OR (%path StringLike 'logs/*')",
			[]string{"+" + get, "-GET /docs/hello.txt", "+" + list}},
		{"a listing by its prefix", roleBlobReader, "(!(%read AND %List)) OR (%prefix StringStartsWith 'logs/')",
			[]string{"+" + list + "&prefix=logs/", "+" + list + "&prefix=logs/a", "-" + list, "-" + list + "&prefix=l", "+GET /docs/hello.txt"}},
		{"a path does not apply to a listing", roleBlobReader, "%path StringNotEquals 'x'", []string{"-" + list, "+" + get}},
		{"a tag on the blob", roleBlobOwner, "(!(%read AND NOT %List)) OR (%tag StringEquals 'Cascade')",
			[]string{"+" + get, "-GET /docs/baker.txt", "-GET /docs/hello.txt", "+" + list, "+HEAD /docs/logs/a.txt",
				"-" + get + "?versionid=" + versions[0], "+" + get + "?snapshot=" + snap}},
		{"a tag a blob lacks is not another value", roleBlobReader, "%tag StringNotEquals 'Cascade'",
			[]string{"-" + get, "+GET /docs/baker.txt", "-GET /docs/hello.txt"}},
		{"tags on an upload", roleBlobOwner, "(!(%write AND %WithTags) AND !(%add AND %WithTags)) OR (%newtag StringEquals 'Cascade')",
			[]string{"+PUT /docs/n1 |Project=Cascade", "-PUT /docs/n2 |Project=Baker", "-PUT /docs/n3 |Other=x", "+PUT /docs/n4"}},
		// A new blob takes write OR add, so a condition on write alone leaves a
		// way in, which is why Microsoft's examples name both.
		{"one of two ways in", roleBlobOwner, "!(%write)", []string{"+PUT /docs/m1", "-PUT /docs/hello.txt"}},
		{"the keys of tags being set", roleBlobOwner,
			"(!(%write AND %WithTags) AND !(%add AND %WithTags) AND !(%setTags)) OR (%newkeys ForAllOfAnyValues:StringEquals {'Project', 'Program'})",
			[]string{"+PUT /docs/hello.txt?comp=tags " + tagsBody("Project", "x", "Program", "y"), "-PUT /docs/hello.txt?comp=tags " + tagsBody("Mode", "x"),
				"-PUT /docs/hello.txt?comp=tags " + tagsBody("Project", "x", "Mode", "y"), "+PUT /docs/hello.txt?comp=tags " + tagsBody(),
				"+PUT /docs/n5 |Program=y", "-PUT /docs/n6 |Mode=y", "+PUT /docs/n7"}},
		{"a container's metadata", roleBlobReader, "%meta StringEquals 'prod'", []string{"+GET /other/o.txt", "-" + get}},
		{"only the current version", roleBlobReader, "(!(%read AND NOT %List)) OR (%current BoolEquals true)",
			[]string{"+" + get, "+" + get + "?versionid=" + versions[1], "-" + get + "?versionid=" + versions[0], "-" + get + "?snapshot=" + snap, "+" + list}},
		{"a version of a listing", roleBlobReader, "%current BoolEquals true", []string{"-" + list, "+" + get}},
		{"one version or the current one", roleBlobReader, "(%version DateTimeEquals '" + versions[0] + "' OR %current BoolEquals true)",
			[]string{"+" + get, "+" + get + "?versionid=" + versions[0], "-" + get + "?snapshot=" + snap}},
		{"snapshots", roleBlobReader, "(!(%read)) OR (Exists %snapshot)", []string{"-" + get, "+" + get + "?snapshot=" + snap}},
		{"what a listing includes", roleBlobReader, "(!(%read AND %List)) OR (%include ForAllOfAllValues:StringNotEquals {'metadata'})",
			[]string{"+" + list, "+" + list + "&include=snapshots", "-" + list + "&include=snapshots,metadata"}},
		{"a tier", roleBlobOwner, "!(%write AND %Tier)",
			[]string{"-PUT /docs/hello.txt?comp=tier |tier=Cool", "+PUT /docs/n8"}},
		{"an account", roleBlobReader, "%account StringEquals 'STCOND' OR %account StringEquals 'x'", []string{"-" + get}},
		{"an account and its kind", roleBlobReader, "%account StringEquals 'stcond' AND %hns BoolEquals false", []string{"+" + get}},
		{"a time that has not come", roleBlobReader, "@Environment[UtcNow] DateTimeLessThan '2020-01-01T00:00:00.0Z'", []string{"-" + get}},
		{"a queue's name says nothing about blobs", roleBlobReader, "%queue StringNotEquals 'x'", []string{"-" + get}},
	} {
		if code, body := assignIf(t, srv, id, c.role, c.condition); code >= 300 {
			t.Fatalf("%s: assigning: %d %v", c.name, code, body)
		}
		for _, line := range c.requests {
			parts := strings.SplitN(line[1:], " ", 3)
			hdr := map[string]string{"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06"}
			if parts[0] == "PUT" {
				hdr["x-ms-blob-type"] = "BlockBlob"
			}
			body := ""
			if len(parts) == 3 {
				switch {
				case strings.HasPrefix(parts[2], "|tier="):
					hdr["x-ms-access-tier"] = parts[2][6:]
				case strings.HasPrefix(parts[2], "|"):
					hdr["x-ms-tags"] = parts[2][1:]
				default:
					body = parts[2]
				}
			}
			code, raw, _ := storageCall(t, srv, host, parts[0], parts[1], hdr, body)
			if allowed := code < 300; allowed != (line[0] == '+') || !allowed && code != 403 {
				t.Errorf("%s: %s answered %d %s", c.name, line, code, raw)
			}
		}
	}
	// The body a condition read is still there for the handler.
	b := serverOf(t, srv).storage.Store().Account("stcond").Container("docs").Blob("hello.txt")
	if len(b.Tags) != 0 {
		t.Errorf("the last allowed Set Blob Tags cleared the tags and they are %v", b.Tags)
	}
}

// The refusal says which part of the condition was not met, and that a grant
// without a condition beside it still grants.
func TestAConditionThatIsNotMetSaysSo(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	read := func() (int, string) {
		return blobReq(t, srv, host, "GET", "/docs/hello.txt", storageToken(appPrincipal, nil), "")
	}
	for cond, want := range map[string]string{
		"(!(%read)) OR (%container StringEquals 'else')": "is not met: @Resource[Microsoft.Storage/storageAccounts/blobServices/containers:name] StringEquals",
		"%tag StringEquals 'x'":                          "which the blob does not have",
		"%prefix StringEquals 'x'":                       "which read blob does not have",
		"@Principal[Microsoft.Directory/CustomSecurityAttributes/Id:A_b] StringEquals 'x'":                        "cannot be evaluated",
		"@Environment[Microsoft.Network/virtualNetworks/subnets] StringEquals 'x'":                                "cannot be evaluated",
		"@Resource[Microsoft.Storage/storageAccounts/encryptionScopes:name] ForAnyOfAnyValues:StringEquals {'x'}": "cannot be evaluated",
	} {
		assignIf(t, srv, id, roleBlobReader, cond)
		if code, raw := read(); code != 403 || !strings.Contains(raw, want) {
			t.Errorf("%s: %d %s", cond, code, raw)
		}
	}
	// A role's other actions are refused for the role, not for the condition.
	if _, raw := blobReq(t, srv, host, "DELETE", "/docs/hello.txt", storageToken(appPrincipal, nil), ""); strings.Contains(raw, "condition") {
		t.Errorf("a delete no role grants blames the condition: %s", raw)
	}
	// Nor does the control plane have a container to satisfy one with.
	assignIf(t, srv, id, roleOwner, "%container StringEquals 'docs'")
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, id, nil); code != 403 {
		t.Errorf("the control plane granted it: %d %v", code, body)
	}
	assignIf(t, srv, id, roleOwner, "!(%read) OR %container StringEquals 'docs'")
	if code, body := asPrincipal(t, srv, appPrincipal, http.MethodGet, id, nil); code != 200 {
		t.Errorf("a condition about blobs stopped a read of the account: %d %v", code, body)
	}
	assign(t, srv, id, roleBlobReader, appPrincipal)
	if code, raw := read(); code != 200 {
		t.Errorf("an assignment without a condition beside it: %d %s", code, raw)
	}
}

// One stored before Nimbus read them, or by hand, must not grant.
func TestAStoredConditionThatCannotBeReadGrantsNothing(t *testing.T) {
	srv, store := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	assignIf(t, srv, id, roleBlobReader, "%container StringEquals 'docs'")
	at := id + "/providers/Microsoft.Authorization/roleAssignments/cond"
	if err := store.Update(at, func(body map[string]any) error {
		body["properties"].(map[string]any)["condition"] = "%container Resembles 'docs'"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, raw := blobReq(t, srv, host, "GET", "/docs/hello.txt", storageToken(appPrincipal, nil), ""); code != 403 || !strings.Contains(raw, "cannot be read") {
		t.Errorf("%d %s", code, raw)
	}
}

// The source of a copy is judged as itself, not as the blob being written.
func TestAConditionOnACopysSource(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	assignIf(t, srv, id, roleBlobOwner, "(!(%read)) OR (%tag StringEquals 'Cascade')")
	copyFrom := func(src string) (int, string) {
		code, raw, _ := storageCall(t, srv, host, "PUT", "/other/copy.txt", map[string]string{
			"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06",
			"x-ms-copy-source": "https://" + host + src}, "")
		return code, raw
	}
	if code, raw := copyFrom("/docs/logs/a.txt"); code != 202 {
		t.Errorf("a source with the tag: %d %s", code, raw)
	}
	if code, raw := copyFrom("/docs/baker.txt"); code != 403 {
		t.Errorf("a source without it: %d %s", code, raw)
	}
}

func TestAConditionOnAQueue(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host := makeAccount(t, srv, "stcond")
	host = strings.Replace(host, ".blob.", ".queue.", 1)
	for _, q := range []string{"orders", "audit"} {
		if code, body := do(t, srv, http.MethodPut, id+"/queueServices/default/queues/"+q, map[string]any{"properties": map[string]any{}}); code >= 300 {
			t.Fatalf("%d %v", code, body)
		}
	}
	assignIf(t, srv, id, roleQueueContrib, "(!(ActionMatches{'Microsoft.Storage/storageAccounts/queueServices/queues/messages/add/action'}) AND "+
		"!(ActionMatches{'Microsoft.Storage/storageAccounts/queueServices/queues/messages/write'})) OR (%queue StringEquals 'orders' AND %account StringEquals 'stcond')")
	put := func(q string) (int, string) {
		code, raw, _ := storageCall(t, srv, host, "POST", "/"+q+"/messages", map[string]string{"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06"},
			"<QueueMessage><MessageText>aGk=</MessageText></QueueMessage>")
		return code, raw
	}
	if code, raw := put("orders"); code != 201 {
		t.Errorf("orders: %d %s", code, raw)
	}
	if code, raw := put("audit"); code != 403 || !strings.Contains(raw, "queues:name") {
		t.Errorf("audit: %d %s", code, raw)
	}
	if code, raw, _ := storageCall(t, srv, host, "GET", "/audit/messages?peekonly=true", map[string]string{
		"Authorization": storageToken(appPrincipal, nil), "x-ms-version": "2026-04-06"}, ""); code != 200 {
		t.Errorf("a peek the condition says nothing about: %d %s", code, raw)
	}
}

// A user delegation SAS can do no more than its principal, whose role is under
// the condition.
func TestAConditionLimitsAUserDelegationSAS(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	id, host, _, _ := conditionLab(t, srv)
	assign(t, srv, id, roleBlobDelegator, appPrincipal)
	_, _, key := mintAs(t, srv, host, appPrincipal)
	assignIf(t, srv, id, roleBlobReader, "(!(%read)) OR (%path StringLike 'logs/*')")
	sas := udToken(t, key, "stcond", "r")
	if code, raw := blobReq(t, srv, host, "GET", "/docs/logs/a.txt?"+sas, "", ""); code != 200 {
		t.Errorf("inside the path: %d %s", code, raw)
	}
	if code, raw := blobReq(t, srv, host, "GET", "/docs/hello.txt?"+sas, "", ""); code != 403 || !strings.Contains(raw, "is not met") {
		t.Errorf("outside it: %d %s", code, raw)
	}
}

// The Data Lake endpoint names the same things its own way.
func TestAConditionOnTheDataLakeEndpoint(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	az := serverOf(t, srv)
	id, _ := makeAccount(t, srv, "stplain")
	id = strings.Replace(id, "stplain", "stlake", 1)
	if code, body := do(t, srv, http.MethodPut, id, map[string]any{"location": "eastus", "kind": "StorageV2",
		"sku": map[string]any{"name": "Standard_LRS"}, "properties": map[string]any{"isHnsEnabled": true}}); code >= 300 {
		t.Fatalf("%d %v", code, body)
	}
	c, _ := az.storage.Store().Account("stlake").CreateContainer("fs", nil, "")
	c.PutBlob(&storage.Blob{Name: "readonly/a.txt", Content: []byte("a")})
	c.PutBlob(&storage.Blob{Name: "b.txt", Content: []byte("b")})
	dfs := "stlake.dfs." + az.storageSuffix()
	assignIf(t, srv, id, roleBlobReader, "((!(%read AND NOT %List)) OR (%path StringStartsWith 'readonly/')) AND "+
		"((!(%read AND %List)) OR (%prefix StringStartsWith 'readonly' AND %hns BoolEquals true))")
	for path, want := range map[string]int{
		"/fs/readonly/a.txt": 200, "/fs/b.txt": 403,
		"/fs?resource=filesystem&recursive=true&directory=readonly": 200, "/fs?resource=filesystem&recursive=true": 403,
	} {
		if code, raw := blobReq(t, srv, dfs, "GET", path, storageToken(appPrincipal, nil), ""); code != want {
			t.Errorf("%s: %d %s, want %d", path, code, raw, want)
		}
	}
	// "not supported when hierarchical namespace is enabled".
	assignIf(t, srv, id, roleBlobReader, "%include ForAllOfAllValues:StringNotEquals {'metadata'}")
	if code, _ := blobReq(t, srv, "stlake.blob."+az.storageSuffix(), "GET", "/fs?restype=container&comp=list", storageToken(appPrincipal, nil), ""); code != 403 {
		t.Errorf("a listing's include applied to a hierarchical namespace: %d", code)
	}
}
