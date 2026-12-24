package gcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/cel"
	"github.com/Asere231/nimbus/internal/core"
)

// IAM conditions: a binding that grants only while an expression is true.
//
// internal/cel reads and evaluates the expression. This file says what a
// request's attributes are, which is the part that differs per service, and
// which policies may carry a condition at all
// (docs.cloud.google.com/iam/docs/conditions-attribute-reference and
// .../resource-types-with-conditional-roles, read 2026-12-24).

// modifiedGrants is the roles a setIamPolicy request changes. It is what
// limits an administrator to handing out some roles and not others.
const modifiedGrants = "iam.googleapis.com/modifiedGrantsByRole"

// notRecognised marks an API attribute asked of a service that does not know
// it: "then the request fails", where a request it is not about gets the
// condition's own default.
const notRecognised = "\x00not recognised"

// checkExpression refuses an expression nothing could evaluate.
func checkExpression(role, expression string) *apiError {
	e, err := cel.Parse(expression)
	if err != nil {
		return badRequest("The condition of the binding for %s has an invalid expression: %v", role, err)
	}
	if name := e.Unsupported(); name != "" {
		return badRequest("The condition of the binding for %s uses %s, which Nimbus does not evaluate", role, name)
	}
	return nil
}

// meets evaluates a binding's condition. The error says why it grants nothing:
// authz.Unmet when the answer is no, authz.Unsure when there is none.
func meets(expression string, req authz.Request, now time.Time) error {
	e, err := cel.Parse(expression)
	if err != nil {
		return authz.Unsure{Why: "its condition cannot be read: " + err.Error()}
	}
	ok, err := e.Eval(func(name string) (any, bool) {
		if name == "request.time" {
			return now.UTC(), true
		}
		v, ok := req.Context[name]
		switch {
		case !ok:
			return nil, false
		case v == notRecognised:
			return errors.New("this service does not recognise " + name), true
		case name == modifiedGrants:
			return strings.Fields(v), true
		}
		return v, true
	})
	switch {
	case e.Unsupported() != "":
		return authz.Unsure{Why: err.Error() + ": " + expression}
	case err != nil:
		return authz.Unmet{Why: err.Error() + ", which its condition asks about: " + expression}
	case !ok:
		return authz.Unmet{Why: expression}
	}
	return nil
}

// conditionServices have the resource attributes, by their permissions'
// prefix. Pub/Sub, Cloud Run, Cloud Functions and IAM are not on Google's
// list, so a condition about the resource never grants there.
var conditionServices = map[string]string{
	"storage": "storage.googleapis.com", "compute": "compute.googleapis.com",
	"container": "container.googleapis.com", "cloudkms": "cloudkms.googleapis.com",
	"resourcemanager": "cloudresourcemanager.googleapis.com",
}

// conditionTypes names a permission's collection as resource.type spells it.
// named says that the type has a resource.name.
var conditionTypes = map[string]struct {
	kind  string
	named bool
}{
	"storage.buckets": {"Bucket", true}, "storage.objects": {"Object", true},
	"compute.instances": {"Instance", true}, "compute.firewalls": {"Firewall", true}, "compute.images": {"Image", true},
	"compute.networks": {"Network", false}, "compute.subnetworks": {"Subnetwork", false},
	"compute.routes": {"Route", false}, "compute.routers": {"Router", false},
	"container.clusters": {"Cluster", true},
	"cloudkms.keyRings":  {"KeyRing", true}, "cloudkms.cryptoKeys": {"CryptoKey", true}, "cloudkms.cryptoKeyVersions": {"CryptoKeyVersion", true},
	"resourcemanager.projects": {"Project", false},
}

// resourceAttributes are what a condition may ask about one permission on one
// resource. path is the resource's own path from "projects/" on, where the
// caller has one.
func resourceAttributes(permission, resource, path string) map[string]string {
	service, rest, _ := strings.Cut(permission, ".")
	collection, verb, _ := strings.Cut(rest, ".")
	host := conditionServices[service]
	if host == "" {
		return map[string]string{}
	}
	t, known := conditionTypes[service+"."+collection]
	switch {
	case service == "storage" && collection == "objects" && verb == "list":
		// "Since the storage.objects.list permission is granted at the bucket
		// level, you cannot use resource.name to restrict it to some objects."
		t = conditionTypes["storage.buckets"]
	case verb == "list" || service == "storage" && collection == "buckets" && verb == "create" || !known:
		// A list is asked of the parent, and here that is the project.
		return map[string]string{"resource.service": conditionServices["resourcemanager"], "resource.type": TypeProject}
	}
	attrs := map[string]string{"resource.service": host, "resource.type": host + "/" + t.kind}
	switch {
	case !t.named:
	case service == "storage":
		bucket, object, _ := strings.Cut(resource, "/")
		attrs["resource.name"] = "projects/_/buckets/" + bucket
		if object != "" {
			attrs["resource.name"] += "/objects/" + object
		}
	case path != "":
		attrs["resource.name"] = path
	}
	return attrs
}

// requestAttributes adds what only the request knows: the path that is the
// resource's name, the name of what is being made, and the grants changed.
func (s *Server) requestAttributes(r *http.Request, permission, resource string) map[string]string {
	attrs := resourceAttributes(permission, resource, resourcePath(r, permission, resource))
	if strings.HasPrefix(permission, "storage.objects.") {
		attrs[generationsAttr] = generationsNamed(r, resource)
	}
	if setsPolicy(r) && strings.HasSuffix(permission, ".setIamPolicy") {
		attrs[modifiedGrants] = notRecognised
		if place, ok := s.placeOf(permission, resource); ok && recognisesGrants[strings.Split(permission, ".")[0]] {
			attrs[modifiedGrants] = strings.Join(changedRoles(s.readPolicy(place), peekPolicy(r)), " ")
		}
	}
	return attrs
}

func setsPolicy(r *http.Request) bool {
	return strings.HasSuffix(r.URL.Path, ":setIamPolicy") || r.Method != http.MethodGet && strings.HasSuffix(r.URL.Path, "/iam")
}

// recognisesGrants are the services Google lists for modifiedGrantsByRole.
var recognisesGrants = map[string]bool{"storage": true, "iam": true, "resourcemanager": true, "cloudfunctions": true, "cloudkms": true, "compute": true}

// resourcePath is the resource's relative name, which for these services is
// the request's own path up to the resource.
func resourcePath(r *http.Request, permission, resource string) string {
	_, path, ok := strings.Cut(r.URL.Path, "/projects/")
	if !ok || strings.HasPrefix(permission, "storage.") {
		return ""
	}
	if strings.HasPrefix(permission, "cloudkms.") && !strings.HasSuffix(permission, ".create") {
		return resource // which is a path already
	}
	segs := strings.Split("projects/"+path, "/")
	last := len(segs) - 1
	segs[last], _, _ = strings.Cut(segs[last], ":")
	// A zonal cluster is named by its zone, however the client spelled it.
	odd := 1
	if last > 2 && segs[2] == "global" {
		odd = 0
	} else if last > 3 && segs[2] == "locations" && strings.HasPrefix(permission, "container.") && strings.Count(segs[3], "-") == 2 {
		segs[2] = "zones"
	}
	for i := last; i > 1; i-- {
		// The last pair whose name is the resource's: what follows is a verb
		// or something inside it.
		if segs[i] == resource && i%2 == odd {
			return strings.Join(segs[:i+1], "/")
		}
	}
	// Something is being made: its name is in the query or the body.
	if r.Method != http.MethodPost {
		return ""
	}
	name := ""
	for _, id := range []string{"keyRingId", "cryptoKeyId"} {
		if v := r.URL.Query().Get(id); v != "" {
			name = v
		}
	}
	if name == "" {
		var body map[string]any
		_ = json.Unmarshal(peekBody(r), &body)
		if name = str(body["name"]); name == "" {
			name = str(mapOf(body["cluster"])["name"])
		}
	}
	if name == "" {
		return ""
	}
	return strings.Join(segs, "/") + "/" + name
}

// peekBody reads a request's body and puts it back.
func peekBody(r *http.Request) []byte { return peek(r, 16<<20) }

func peek(r *http.Request, limit int64) []byte {
	if r.Body == nil {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, limit))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
	return body
}

func peekPolicy(r *http.Request) map[string]any {
	var req map[string]any
	_ = json.Unmarshal(peekBody(r), &req)
	if wrapped, ok := req["policy"].(map[string]any); ok {
		return wrapped
	}
	return req
}

// placeOf finds the policy a setIamPolicy permission is about.
func (s *Server) placeOf(permission, resource string) (policyPlace, bool) {
	collection := permission[:strings.LastIndex(permission, ".")]
	if collection == "resourcemanager.projects" {
		return s.projectPolicyPlace(), true
	}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		if r.Cloud != "gcp" || r.Name != resource {
			return false
		}
		prefix, kind := permissionPartsFor(r.Type)
		return strings.EqualFold(prefix+kind, collection)
	}) {
		return resourcePolicyPlace(res.ID), true
	}
	return policyPlace{}, false
}

// changedRoles are the roles whose members two policies disagree about.
func changedRoles(before, after map[string]any) []string {
	grants := func(policy map[string]any) map[string]bool {
		out := map[string]bool{}
		bindings, _ := policy["bindings"].([]any)
		for _, raw := range bindings {
			b, _ := raw.(map[string]any)
			condition, _ := json.Marshal(b["condition"])
			for _, m := range stringList(b["members"]) {
				out[str(b["role"])+"\x00"+m+"\x00"+string(condition)] = true
			}
		}
		return out
	}
	old, now := grants(before), grants(after)
	roles := map[string]bool{}
	differ := func(a, b map[string]bool) {
		for g := range a {
			if !b[g] {
				role, _, _ := strings.Cut(g, "\x00")
				roles[role] = true
			}
		}
	}
	differ(old, now)
	differ(now, old)
	out := make([]string, 0, len(roles))
	for role := range roles {
		out = append(out, role)
	}
	sort.Strings(out)
	return out
}

// urlAttributes are what a request to a service's own URL carries.
func urlAttributes(r *http.Request, prefix string) map[string]string {
	path := "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, strings.TrimSuffix(prefix, "/")), "/")
	return map[string]string{"request.path": path, "request.host": hostOnly(r.Host)}
}

func hostOnly(host string) string {
	if u, err := url.Parse("//" + host); err == nil {
		return u.Hostname()
	}
	return host
}

// --- which policies may carry one -------------------------------------------

// acceptsConditions says why a policy cannot carry a condition, and is empty
// when it can.
func (s *Server) acceptsConditions(place policyPlace) string {
	res, err := s.store.Get(place.id)
	if err != nil {
		return ""
	}
	switch res.Type {
	case TypeTopic, TypeSubscription, TypeSnapshot, TypeFunction:
		if place.field != runPolicyField {
			return "a policy on this kind of resource does not accept conditions; grant it on the project"
		}
	case TypeBucket:
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		if mapOf(mapOf(body["iamConfiguration"])["uniformBucketLevelAccess"])["enabled"] != true {
			return "a bucket's policy accepts conditions only with uniform bucket-level access enabled"
		}
	}
	return ""
}

func hasConditions(policy map[string]any) bool {
	bindings, _ := policy["bindings"].([]any)
	for _, raw := range bindings {
		if b, _ := raw.(map[string]any); b["condition"] != nil {
			return true
		}
	}
	return false
}

// asVersionOne is a policy with conditions as a caller sees it that did not
// ask for version 3: the condition is gone and the role's name says that
// there is one.
func asVersionOne(policy map[string]any) map[string]any {
	out := cloneMap(policy)
	out["version"] = 1
	bindings, _ := policy["bindings"].([]any)
	list := make([]any, 0, len(bindings))
	for _, raw := range bindings {
		b, _ := raw.(map[string]any)
		if b["condition"] != nil {
			condition, _ := json.Marshal(b["condition"])
			b = with(b, "role", str(b["role"])+withCondition+shortHash(condition))
			delete(b, "condition")
		}
		list = append(list, b)
	}
	out["bindings"] = list
	return out
}

const withCondition = "_withcond_"

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:10])
}

// requestedVersion is the policy version a caller asked for, in whichever
// place its API puts it.
func requestedVersion(r *http.Request) int64 {
	q := r.URL.Query()
	for _, name := range []string{"options.requestedPolicyVersion", "optionsRequestedPolicyVersion"} {
		if v := q.Get(name); v != "" {
			return atoi64(v)
		}
	}
	var body map[string]any
	_ = json.Unmarshal(peekBody(r), &body)
	return decimalOf(mapOf(body["options"])["requestedPolicyVersion"])
}
