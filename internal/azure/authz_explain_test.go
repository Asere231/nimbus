package azure

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/authz"
)

// The explainer is asked about a resource with no request in hand. What the
// resource settles, it answers as the enforcement does; what only a request
// could settle, it says so and does not guess.
func TestTheExplainerAnswersWhatItCanAboutACondition(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	az := serverOf(t, srv)
	id, host, _, _ := conditionLab(t, srv)
	docs, other := id+"/blobServices/default/containers/docs", id+"/blobServices/default/containers/other"
	const allowed, denied, depends = "allowed", "denied", "depends"
	answer := func(c authz.Check) string {
		switch {
		case c.Allowed:
			return allowed
		case c.Unevaluated:
			return depends
		}
		return denied
	}
	for _, c := range []struct{ condition, resource, want string }{
		{"%container StringEquals 'docs'", docs, allowed},
		{"%container StringEquals 'docs'", other, denied},
		{"%container StringEquals 'docs'", id, depends},
		{"%account StringEquals 'stcond'", id, allowed},
		{"%hns BoolEquals true", docs, denied},
		{"%meta StringEquals 'prod'", other, allowed},
		{"%meta StringEquals 'prod'", docs, denied},
		{"%path StringLike 'logs/*'", docs, depends},
		{"%path StringLike 'logs/*'", docs + "/blobs/logs/a.txt", allowed},
		{"%path StringLike 'logs/*'", docs + "/blobs/hello.txt", denied},
		{"%tag StringEquals 'x'", docs, depends},
		{"(!(%read AND NOT %List)) OR (%container StringEquals 'docs')", docs, allowed},
		{"(!(%read AND NOT %List)) OR (%container StringEquals 'docs')", other, depends},
		{"!(%write)", docs, allowed},
		{"!(%read)", docs, denied},
		{"@Principal[Microsoft.Directory/CustomSecurityAttributes/Id:A_b] StringEquals 'x'", docs, depends},
	} {
		assignIf(t, srv, id, roleBlobReader, c.condition)
		got := az.ExplainOne(appPrincipal, blobsType+"/read", c.resource)
		if answer(got) != c.want {
			t.Errorf("%s at %s: %s (%s), want %s", c.condition, c.resource[len(id):], answer(got), got.Reason, c.want)
		}
		// Whatever it says for sure, a read of a blob there gets.
		if name := map[string]string{docs: "/docs/hello.txt", other: "/other/o.txt", docs + "/blobs/logs/a.txt": "/docs/logs/a.txt",
			docs + "/blobs/hello.txt": "/docs/hello.txt"}[c.resource]; name != "" && c.want != depends {
			if code, _ := blobReq(t, srv, host, "GET", name, storageToken(appPrincipal, nil), ""); (code == 200) != (c.want == allowed) {
				t.Errorf("%s: it said %s and GET %s answered %d", c.condition, c.want, name, code)
			}
		}
	}

	assignIf(t, srv, id, roleBlobReader, "%tag StringEquals 'x'")
	if got := az.ExplainOne(appPrincipal, blobsType+"/read", docs); !strings.HasPrefix(got.Reason, "it depends on the request: ") || strings.Contains(got.Reason, "refused") {
		t.Errorf("reason: %s", got.Reason)
	}
	// The inspector's list goes the same way.
	found := false
	for _, c := range az.ExplainAccess(appPrincipal, id, typeStorageAccount).Checks {
		if c.Action == blobsType+"/read" {
			found = true
			if answer(c) != depends {
				t.Errorf("the inspector: %+v", c)
			}
		}
	}
	if !found {
		t.Error("the inspector does not list reading a blob")
	}
	// And so do a resource's own read, write and delete, which come first.
	assignIf(t, srv, id, roleBlobContrib, "%container StringEquals 'docs'")
	for resource, want := range map[string]string{docs: allowed, other: denied} {
		if c := az.ExplainAccess(appPrincipal, resource, typeStorageContainer).Checks[0]; answer(c) != want {
			t.Errorf("the inspector at %s: %+v, want %s", resource, c, want)
		}
	}
	// A table's operations have no attributes, so no condition on one is met.
	assignIf(t, srv, id, "0a9a7e1f-b9d0-4cc4-a60d-0319b160aaa3", "%account StringEquals 'stcond'")
	if c := az.ExplainOne(appPrincipal, "Microsoft.Storage/storageAccounts/tableServices/tables/entities/read", id); answer(c) != denied {
		t.Errorf("reading a table: %+v", c)
	}
	assignIf(t, srv, id, roleBlobReader, "%queue StringEquals 'q'")
	if c := az.ExplainOne(appPrincipal, blobsType+"/read", id); answer(c) != denied {
		t.Errorf("a queue's name for a blob: %+v", c)
	}
}

func TestTheExplainerOnWhoMayAssignWhat(t *testing.T) {
	srv, _ := newEnforcingTestServer(t, "")
	az := serverOf(t, srv)
	scope := delegate(t, srv, requestRole+" GuidEquals "+roleBlobReader, resourceRole+" GuidEquals "+roleBlobReader)
	at := scope + "/providers/Microsoft.Authorization/roleAssignments/"
	do(t, srv, http.MethodPut, at+"mine", roleBody(roleBlobReader, otherPerson, ""))
	do(t, srv, http.MethodPut, at+"owner", roleBody(roleOwner, otherPerson, ""))
	if got := az.ExplainOne(appPrincipal, typeRoleAssignment+"/write", scope); got.Allowed || !got.Unevaluated {
		t.Errorf("writing one, with no role named: %+v", got)
	}
	if got := az.ExplainOne(appPrincipal, typeRoleAssignment+"/delete", at+"mine"); !got.Allowed {
		t.Errorf("deleting one it may: %+v", got)
	}
	if got := az.ExplainOne(appPrincipal, typeRoleAssignment+"/delete", at+"owner"); got.Allowed || got.Unevaluated {
		t.Errorf("deleting an Owner's: %+v", got)
	}
}
