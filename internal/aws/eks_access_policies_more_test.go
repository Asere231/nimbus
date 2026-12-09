package aws

import (
	"net/http"
	"testing"
)

// Two more of AWS's published access policies.
//
// Transcribed from "Review access policy permissions"
// (docs.aws.amazon.com/eks/latest/userguide/access-policy-permissions.html,
// read 2026-12-08) -- note that the ARNs and names are on
// access-policies.html but the TABLES are only on that second page, which
// is where the first four came from too.
//
// AmazonEKSClusterInsightsPolicy is deliberately NOT here. The page names
// it and describes it in prose ("Node Access", "DaemonSet Access") and
// publishes NO permission table for it, so there is nothing to
// transcribe -- and inventing apiGroups and verbs from two bullet points
// is exactly the guess this project refuses. It stays refused by name
// when it is associated, which is the honest answer, and the ROADMAP
// records why.
//
// There is also no Hybrid FAMILY: AmazonEKSHybridPolicy is the only
// policy on the page whose name contains "Hybrid".

func TestTheAdminViewPolicyReadsEverythingIncludingSecrets(t *testing.T) {
	p, ok := eksAccessPolicies[eksPolicyPrefix+"AmazonEKSAdminViewPolicy"]
	if !ok {
		t.Fatal("AmazonEKSAdminViewPolicy is not in the table")
	}
	// The page's table is ONE row: apiGroups *, resources *, verbs get,
	// list, watch. So it reads everything -- the page says so explicitly,
	// Kubernetes Secrets included, which is what separates it from View.
	for _, c := range []struct {
		verb, res string
		want      bool
	}{
		{"get", "secrets", true},
		{"list", "secrets", true},
		{"watch", "pods", true},
		{"get", "anything-at-all", true},
		{"create", "pods", false},
		{"delete", "secrets", false},
		{"patch", "deployments", false},
	} {
		got := grantedBy(p, sarAttributes{Verb: c.verb, Resource: c.res, Namespace: "demo"})
		if got != c.want {
			t.Errorf("AdminView %s %s = %v, want %v", c.verb, c.res, got, c.want)
		}
	}
	// View must NOT read secrets, or the two policies would be the same
	// and the one AWS published for this purpose would be pointless.
	view := eksAccessPolicies[eksPolicyPrefix+"AmazonEKSViewPolicy"]
	if grantedBy(view, sarAttributes{Verb: "get", Resource: "secrets", Namespace: "demo"}) {
		t.Error("AmazonEKSViewPolicy reads secrets; AdminView is the one that may")
	}
}

func TestTheHybridPolicyListsNodesAndNothingElse(t *testing.T) {
	p, ok := eksAccessPolicies[eksPolicyPrefix+"AmazonEKSHybridPolicy"]
	if !ok {
		t.Fatal("AmazonEKSHybridPolicy is not in the table")
	}
	// The page's table is ONE row: apiGroups *, resources nodes, verbs
	// list. A single verb on a single resource -- narrower than anything
	// else in the table, and the narrowness is the point.
	if !grantedBy(p, sarAttributes{Verb: "list", Resource: "nodes"}) {
		t.Error("the hybrid policy cannot list nodes, which is all it is for")
	}
	for _, c := range []struct{ verb, res string }{
		{"get", "nodes"}, {"watch", "nodes"}, {"list", "pods"}, {"create", "nodes"},
	} {
		if grantedBy(p, sarAttributes{Verb: c.verb, Resource: c.res}) {
			t.Errorf("the hybrid policy allows %s %s; the table gives it list on nodes only",
				c.verb, c.res)
		}
	}
}

// Both are LISTED, which is what makes them associable at all: the
// listing is how a client discovers the ARNs, and an ARN not in the table
// is refused when it is associated.
func TestTheNewPoliciesAreListed(t *testing.T) {
	rec, doc := restJSON(t, newEKSTestServer(t), http.MethodGet, "/access-policies", "")
	if rec.Code != 200 {
		t.Fatalf("list-access-policies: %d %s", rec.Code, rec.Body)
	}
	list, _ := doc["accessPolicies"].([]any)
	seen := map[string]bool{}
	for _, e := range list {
		m, _ := e.(map[string]any)
		seen[str(m["name"])] = true
	}
	for _, name := range []string{"AmazonEKSAdminViewPolicy", "AmazonEKSHybridPolicy"} {
		if !seen[name] {
			t.Errorf("%s is not listed; the listing has %v", name, seen)
		}
	}
	// And the one with no published table is not offered.
	if seen["AmazonEKSClusterInsightsPolicy"] {
		t.Error("AmazonEKSClusterInsightsPolicy is listed, but AWS publishes no " +
			"permission table for it, so Nimbus cannot say what it grants")
	}
}

// grantedBy asks the real rule matcher whether a policy covers a request,
// so these tests exercise the same function the webhook does rather than a
// stand-in of their own.
func grantedBy(p eksAccessPolicy, res sarAttributes) bool {
	for _, rule := range p.Rules {
		if rule.grants(&res, nil) {
			return true
		}
	}
	return false
}
