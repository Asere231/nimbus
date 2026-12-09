package aws

import (
	"path"
	"sort"
	"strings"
)

// What an EKS access policy lets a principal do inside the cluster.
//
// Real EKS evaluates access policies in an authorizer of its own, after
// Kubernetes RBAC; Nimbus does the same with an authorization webhook (see
// eks_auth.go), so these rules are evaluated HERE and never written into
// the cluster as Role or ClusterRole objects. A `kubectl get
// clusterrolebindings` on a real EKS cluster shows nothing for an access
// policy either.
//
// The tables are AWS's own, transcribed row for row from "Review access
// policy permissions" in the EKS user guide
// (docs.aws.amazon.com/eks/latest/userguide/access-policy-permissions.html,
// read 2026-12-03). The page says they are "similar to" Kubernetes'
// user-facing cluster roles; they are not identical to them, which is why
// they are transcribed rather than delegated to `view`, `edit` and `admin`.
// Only the policies in this table are evaluated; any other ARN is refused
// by name when it is associated, rather than stored and quietly granting
// nothing. A count in prose here would drift, so there is none -- the
// table is the list.

// k8sRule is one row of a policy table: a PolicyRule in Kubernetes terms.
// An empty string in Groups is the core API group, which the page shows as
// a blank cell.
type k8sRule struct {
	Groups      []string
	Resources   []string
	NonResource []string
	Verbs       []string
}

// eksAccessPolicy is one of the policies Nimbus can evaluate.
type eksAccessPolicy struct {
	Name  string
	Rules []k8sRule
}

const eksPolicyPrefix = "arn:aws:eks::aws:cluster-access-policy/"

var (
	writeVerbs = []string{"create", "delete", "deletecollection", "patch", "update"}
	readVerbs  = []string{"get", "list", "watch"}
)

// Rows shared by Admin, Edit and View, in the page's wording. Each table
// below is still written out in the order the page gives it; these only
// stop the identical rows from being typed three times.
var (
	appsRead = k8sRule{Groups: []string{"apps"}, Verbs: readVerbs, Resources: []string{
		"controllerrevisions", "daemonsets", "daemonsets/status", "deployments", "deployments/scale",
		"deployments/status", "replicasets", "replicasets/scale", "replicasets/status", "statefulsets",
		"statefulsets/scale", "statefulsets/status"}}
	appsWrite = k8sRule{Groups: []string{"apps"}, Verbs: writeVerbs, Resources: []string{
		"daemonsets", "deployments", "deployments/rollback", "deployments/scale", "replicasets",
		"replicasets/scale", "statefulsets", "statefulsets/scale"}}
	hpaRead   = k8sRule{Groups: []string{"autoscaling"}, Verbs: readVerbs, Resources: []string{"horizontalpodautoscalers", "horizontalpodautoscalers/status"}}
	hpaWrite  = k8sRule{Groups: []string{"autoscaling"}, Verbs: writeVerbs, Resources: []string{"horizontalpodautoscalers"}}
	batchRead = k8sRule{Groups: []string{"batch"}, Verbs: readVerbs, Resources: []string{
		"cronjobs", "cronjobs/status", "jobs", "jobs/status"}}
	batchWrite = k8sRule{Groups: []string{"batch"}, Verbs: writeVerbs, Resources: []string{"cronjobs", "jobs"}}
	slicesRead = k8sRule{Groups: []string{"discovery.k8s.io"}, Verbs: readVerbs, Resources: []string{"endpointslices"}}
	extRead    = k8sRule{Groups: []string{"extensions"}, Verbs: readVerbs, Resources: []string{
		"daemonsets", "daemonsets/status", "deployments", "deployments/scale", "deployments/status",
		"ingresses", "ingresses/status", "networkpolicies", "replicasets", "replicasets/scale",
		"replicasets/status", "replicationcontrollers/scale"}}
	extWrite = k8sRule{Groups: []string{"extensions"}, Verbs: writeVerbs, Resources: []string{
		"daemonsets", "deployments", "deployments/rollback", "deployments/scale", "ingresses",
		"networkpolicies", "replicasets", "replicasets/scale", "replicationcontrollers/scale"}}
	netRead  = k8sRule{Groups: []string{"networking.k8s.io"}, Verbs: readVerbs, Resources: []string{"ingresses", "ingresses/status", "networkpolicies"}}
	netWrite = k8sRule{Groups: []string{"networking.k8s.io"}, Verbs: writeVerbs, Resources: []string{"ingresses", "networkpolicies"}}
	pdbRead  = k8sRule{Groups: []string{"policy"}, Verbs: readVerbs, Resources: []string{"poddisruptionbudgets", "poddisruptionbudgets/status"}}
	pdbWrite = k8sRule{Groups: []string{"policy"}, Verbs: writeVerbs, Resources: []string{"poddisruptionbudgets"}}
	coreRead = k8sRule{Groups: []string{""}, Verbs: readVerbs, Resources: []string{
		"configmaps", "endpoints", "persistentvolumeclaims", "persistentvolumeclaims/status", "pods",
		"replicationcontrollers", "replicationcontrollers/scale", "serviceaccounts", "services",
		"services/status"}}
	coreSecretsRead = k8sRule{Groups: []string{""}, Verbs: readVerbs, Resources: []string{
		"pods/attach", "pods/exec", "pods/portforward", "pods/proxy", "secrets", "services/proxy"}}
	coreWrite = k8sRule{Groups: []string{""}, Verbs: writeVerbs, Resources: []string{
		"configmaps", "events", "persistentvolumeclaims", "replicationcontrollers",
		"replicationcontrollers/scale", "secrets", "serviceaccounts", "services", "services/proxy"}}
	podsWrite = k8sRule{Groups: []string{""}, Verbs: writeVerbs, Resources: []string{
		"pods", "pods/attach", "pods/exec", "pods/portforward", "pods/proxy"}}
	impersonateSA  = k8sRule{Groups: []string{""}, Verbs: []string{"impersonate"}, Resources: []string{"serviceaccounts"}}
	coreStatusRead = k8sRule{Groups: []string{""}, Verbs: readVerbs, Resources: []string{
		"bindings", "events", "limitranges", "namespaces/status", "pods/log", "pods/status",
		"replicationcontrollers/status", "resourcequotas", "resourcequotas/status"}}
	namespacesRead = k8sRule{Groups: []string{""}, Verbs: readVerbs, Resources: []string{"namespaces"}}
)

var eksAccessPolicies = map[string]eksAccessPolicy{
	eksPolicyPrefix + "AmazonEKSClusterAdminPolicy": {Name: "AmazonEKSClusterAdminPolicy", Rules: []k8sRule{
		{Groups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}},
		{NonResource: []string{"*"}, Verbs: []string{"*"}},
	}},
	eksPolicyPrefix + "AmazonEKSAdminPolicy": {Name: "AmazonEKSAdminPolicy", Rules: []k8sRule{
		appsWrite, appsRead,
		{Groups: []string{"authorization.k8s.io"}, Verbs: []string{"create"}, Resources: []string{"localsubjectaccessreviews"}},
		hpaWrite, hpaRead, batchWrite, batchRead, slicesRead, extWrite, extRead, netRead, netWrite,
		pdbWrite, pdbRead,
		{Groups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"rolebindings", "roles"},
			Verbs: []string{"create", "delete", "deletecollection", "get", "list", "patch", "update", "watch"}},
		coreRead, coreSecretsRead, coreWrite, podsWrite, impersonateSA, coreStatusRead, namespacesRead,
	}},
	eksPolicyPrefix + "AmazonEKSEditPolicy": {Name: "AmazonEKSEditPolicy", Rules: []k8sRule{
		appsWrite, appsRead, hpaRead, hpaWrite, batchWrite, batchRead, slicesRead, extWrite, extRead,
		netWrite, netRead, pdbWrite, pdbRead, namespacesRead, coreSecretsRead, impersonateSA, podsWrite,
		coreWrite, coreRead, coreStatusRead,
	}},
	eksPolicyPrefix + "AmazonEKSViewPolicy": {Name: "AmazonEKSViewPolicy", Rules: []k8sRule{
		appsRead, hpaRead, batchRead, slicesRead, extRead, netRead, pdbRead, coreRead, coreStatusRead,
		namespacesRead,
	}},

	// Added 2026-12-08 from the same page. Both tables are ONE row, which
	// is what makes them cheap to transcribe and easy to get wrong by
	// assuming they must be longer.
	//
	// AdminView reads EVERYTHING, Kubernetes Secrets included -- the page
	// says so in those words, and that is the whole difference from View,
	// whose table carefully omits secrets. A wildcard here is the page's
	// own `*`, not a Nimbus approximation.
	eksPolicyPrefix + "AmazonEKSAdminViewPolicy": {Name: "AmazonEKSAdminViewPolicy", Rules: []k8sRule{
		{Groups: []string{"*"}, Resources: []string{"*"}, Verbs: readVerbs},
	}},
	// Hybrid is `list` on `nodes` and nothing else: narrower than anything
	// else in this table, and the narrowness is the point -- it exists so
	// EKS can see a hybrid cluster's nodes. The page notes it is
	// "designated for AWS service-linked roles only and cannot be used
	// with customer-managed roles"; Nimbus has no service-linked roles, so
	// that restriction is recorded here rather than enforced, and the
	// policy is listed and associable as the other four are.
	eksPolicyPrefix + "AmazonEKSHybridPolicy": {Name: "AmazonEKSHybridPolicy", Rules: []k8sRule{
		{Groups: []string{"*"}, Resources: []string{"nodes"}, Verbs: []string{"list"}},
	}},

	// NOT here: AmazonEKSClusterInsightsPolicy. The page names it, gives
	// its ARN and describes it in PROSE -- "Node Access", "DaemonSet
	// Access" -- and publishes no permission table for it, so there is
	// nothing to transcribe. Deriving apiGroups and verbs from two bullet
	// points would be a guess dressed as a transcription, and an access
	// policy that grants the wrong set is worse than one that is refused
	// by name, which is what an unknown ARN already gets.
}

// eksPolicyARNs is the policies Nimbus evaluates, sorted, for listing and
// for naming in a refusal.
func eksPolicyARNs() []string {
	out := make([]string, 0, len(eksAccessPolicies))
	for arn := range eksAccessPolicies {
		out = append(out, arn)
	}
	sort.Strings(out)
	return out
}

// sarAttributes is what a SubjectAccessReview asks about.
type sarAttributes struct {
	Namespace   string `json:"namespace"`
	Verb        string `json:"verb"`
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Subresource string `json:"subresource"`
	Name        string `json:"name"`
}

type sarNonResource struct {
	Path string `json:"path"`
	Verb string `json:"verb"`
}

// grants reports whether a rule covers a request. Resource rules never
// match a non-resource request and the other way round, as in RBAC.
func (rule k8sRule) grants(res *sarAttributes, nonRes *sarNonResource) bool {
	if nonRes != nil {
		if len(rule.NonResource) == 0 || !matchesAny(rule.Verbs, nonRes.Verb) {
			return false
		}
		for _, p := range rule.NonResource {
			// RBAC's own rule: `*` alone, or a trailing `*` as a prefix.
			if p == "*" || p == nonRes.Path ||
				(strings.HasSuffix(p, "*") && strings.HasPrefix(nonRes.Path, strings.TrimSuffix(p, "*"))) {
				return true
			}
		}
		return false
	}
	if res == nil || len(rule.Resources) == 0 || !matchesAny(rule.Verbs, res.Verb) ||
		!matchesAny(rule.Groups, res.Group) {
		return false
	}
	// A subresource is named `resource/subresource`, and a rule naming only
	// the resource does NOT cover it: `pods` is not `pods/exec`.
	want := res.Resource
	if res.Subresource != "" {
		want += "/" + res.Subresource
	}
	return matchesAny(rule.Resources, want)
}

func matchesAny(list []string, v string) bool {
	for _, x := range list {
		if x == "*" || x == v {
			return true
		}
	}
	return false
}

// inScope reports whether an association's scope covers a request. A
// namespace scope covers only requests INSIDE one of its namespaces, so a
// cluster-wide list (`kubectl get pods -A`) and every non-resource URL fall
// outside it. A pattern may carry `*`, which AWS documents ("dev-*").
func (a eksAssociation) inScope(res *sarAttributes) bool {
	if a.AccessScope.Type == "cluster" {
		return true
	}
	if res == nil || res.Namespace == "" {
		return false
	}
	for _, pattern := range a.AccessScope.Namespaces {
		// path.Match's `*` stops at `/`, which a namespace name cannot
		// contain, so it is exactly the glob wanted here.
		if ok, err := path.Match(pattern, res.Namespace); err == nil && ok {
			return true
		}
	}
	return false
}

// decide is the authorization: allowed if any association's policy has a
// rule covering the request within that association's scope. The reason
// names what decided, or what was looked at, because a 403 from kubectl
// says only "forbidden" and the activity feed is where the why can be read.
func (e *eksAccessEntry) decide(res *sarAttributes, nonRes *sarNonResource) (bool, string) {
	if len(e.Associations) == 0 {
		return false, "access entry " + e.PrincipalArn + " has no access policy associated"
	}
	var looked []string
	for _, a := range e.Associations {
		policy, ok := eksAccessPolicies[a.PolicyArn]
		if !ok {
			continue
		}
		looked = append(looked, policy.Name+" ("+a.scopeText()+")")
		if !a.inScope(res) {
			continue
		}
		for _, rule := range policy.Rules {
			if rule.grants(res, nonRes) {
				return true, policy.Name + " (" + a.scopeText() + ") allows it"
			}
		}
	}
	return false, "no access policy of " + e.PrincipalArn + " allows it: " + strings.Join(looked, ", ")
}

func (a eksAssociation) scopeText() string {
	if a.AccessScope.Type == "cluster" {
		return "cluster"
	}
	return "namespaces " + strings.Join(a.AccessScope.Namespaces, ",")
}
