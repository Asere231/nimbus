package gcp

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// Which permission a Google API request needs.
//
// GCP's permission names are `{service}.{collection}.{verb}` --
// `compute.networks.create`, `storage.buckets.get` -- which looks as
// derivable as Azure's and is nearly so. Four things get in the way, all
// measured rather than guessed:
//
//   - **Cloud Storage abbreviates its collections in the URL.** `/b/{b}/o`
//     is buckets and objects, so a classifier reading the segment
//     literally asks about `storage.b.get`, which no role grants. There is
//     no rule to derive that from; it is a table.
//   - **Colon verbs are not path segments.** `topics/{t}:publish` and
//     `nodePools/{p}:setSize` put the verb after a colon, where Compute's
//     lifecycle verbs are trailing segments (`instances/{i}/stop`). Three
//     conventions in one cloud, as docs/ROADMAP.md already notes.
//   - **A NESTED collection may be named after the composite.** A service
//     account's keys live at `serviceAccounts/{email}/keys`, and the real
//     permission is `iam.serviceAccountKeys.create` -- not
//     `iam.keys.create`, which is what the last segment alone gives and
//     which no role grants. Measured against the derived name the moment
//     keys were modelled in Milestone 26: the mismatch is silent, because
//     a role holding the real permission simply never matches.
//   - **A path cannot be read by guessing which segments are plural.**
//     The first attempt did, since nearly every Google collection is --
//     and so is a Cloud Run service NAMED `s`, which made
//     `/v2/projects/p/locations/l/services/s` come out as `run.s.list`.
//
// The structure IS derivable, though: after the service prefix, the
// version and `projects/{id}`, a Google path is scope segments followed by
// strictly alternating collection/name pairs. That is what this walks.
//
// An unmapped shape REFUSES, naming itself, as every other cloud's does: a
// gap in this classifier must not become a permission nobody granted.

// compositeCollections name a nested collection the way GCP's permissions
// do, keyed by "{parent}/{child}". Only where the real name differs from
// the child alone -- a table rather than a rule, because there is no rule:
// `instances/{i}/disks` is `compute.disks.*`, while
// `serviceAccounts/{e}/keys` is `iam.serviceAccountKeys.*`.
var compositeCollections = map[string]string{
	"serviceAccounts/keys": "serviceAccountKeys",
}

// resourceVerbs name the trailing path segments that are VERBS on the
// resource before them rather than a nested collection, keyed by
// "{collection}/{segment}".
//
// Compute puts an instance's lifecycle verbs at the end of the path --
// `instances/{name}/stop` -- where Pub/Sub and GKE use a colon. The
// alternating walk below reads pairs, so a trailing verb became a
// collection with NO name, and the method rule then made it `create`:
// every instance verb asked for `compute.<verb>.create`, a name no role
// grants. Measured live with --enforce-iam on 2026-12-10, a caller
// holding `roles/compute.viewer` was refused `start` with "nothing grants
// compute.start.create on the project". It survived because
// `roles/compute.admin` is `compute.*`, which matches the malformed name
// too, so the one bundled role anybody would use for this passed.
//
// It is a TABLE and not a rule for the same reason compositeCollections
// is: `/instances/{i}/disks` has exactly the same shape and `disks`
// genuinely is a collection, so nothing in the path distinguishes them,
// and guessing which segments are plural is the mistake this file already
// records -- a Cloud Run service named `s` came out as `run.s.list`.
//
// The names are sourced, not derived. Each verb's own REST reference page
// carries an "IAM Permissions" section naming the permission it requires
// (`compute.instances.stop` on
// docs.cloud.google.com/compute/docs/reference/rest/v1/instances/stop,
// `compute.instances.setLabels` on the setLabels page), and all seven
// appear individually in the Compute Admin role block at
// docs.cloud.google.com/iam/docs/roles-permissions/compute. Both read
// 2026-12-10.
var resourceVerbs = map[string]bool{
	"instances/stop":           true,
	"instances/start":          true,
	"instances/reset":          true,
	"instances/setMetadata":    true,
	"instances/setLabels":      true,
	"instances/setTags":        true,
	"instances/setMachineType": true,
}

// namedPermission answers the paths whose permission Google NAMES and the
// alternating walk cannot derive: an operation (read or waited on), and a
// bucket's IAM sub-resource. Empty for every other path.
//
// The walk gave `compute.wait.create` on "the project" for
// `.../operations/{op}/wait` -- refused to everybody but a `compute.*`
// holder under --enforce-iam -- and `compute.operations.get` for a plain
// operation read, `storage.iam.list`/`create` for `b/{bucket}/iam` and
// `storage.iam.get` on a resource called "testPermissions" for its test.
// Measured from permissionFor 2026-12-10 and 2026-12-11. The names are
// sourced, not derived, each from its method's REST reference page, read
// 2026-12-11: zoneOperations/wait and /get both require
// `compute.zoneOperations.get`, the region and global pages
// `compute.regionOperations.get` and `compute.globalOperations.get` --
// the SCOPE decides the name, which is why the walk, which skips scope
// segments, could never produce it; buckets/getIamPolicy and setIamPolicy
// require `storage.buckets.getIamPolicy`/`setIamPolicy`, and
// buckets/testIamPermissions says "Permissions are not required", which
// the `.testIamPermissions` exemption in authz.go already honours.
//
// Listing operations is NOT here: its walk gives `compute.operations.list`
// where Google names `compute.zoneOperations.list`, and that was not in
// this change's scope.
func namedPermission(r *http.Request, parts []string) (permission, resource string) {
	n := len(parts)
	api := apiFor(parts)
	// .../{zones|regions}/{x}/operations/{op}[/wait] or .../global/operations/{op}[/wait],
	// and the lists: .../operations itself. The aggregated list requires
	// compute.globalOperations.list (globalOperations/aggregatedList, read
	// 2026-12-11).
	for i := 1; i < n; i++ {
		if parts[i] != "operations" {
			continue
		}
		rest := parts[i+1:]
		if len(rest) == 0 && r.Method == http.MethodGet && api == apiCompute {
			switch {
			case parts[i-1] == "global" || parts[i-1] == "aggregated":
				return "compute.globalOperations.list", "the project"
			case i >= 2 && parts[i-2] == "zones":
				return "compute.zoneOperations.list", "the project"
			case i >= 2 && parts[i-2] == "regions":
				return "compute.regionOperations.list", "the project"
			}
			continue
		}
		if !(len(rest) == 1 && r.Method == http.MethodGet) &&
			!(len(rest) == 2 && rest[1] == "wait" && r.Method == http.MethodPost) {
			continue
		}
		scope := ""
		switch {
		case parts[i-1] == "global":
			scope = "global"
		case i >= 2 && parts[i-2] == "zones":
			scope = "zone"
		case i >= 2 && parts[i-2] == "regions":
			scope = "region"
		}
		if scope == "" || api != apiCompute {
			continue
		}
		return "compute." + scope + "Operations.get", rest[0]
	}
	// .../b/{bucket}/iam and .../b/{bucket}/iam/testPermissions
	for i := 0; i+2 < n && api == apiStorage; i++ {
		if parts[i] != "b" || parts[i+2] != "iam" {
			continue
		}
		bucket, rest := parts[i+1], parts[i+3:]
		switch {
		case len(rest) == 0 && r.Method == http.MethodGet:
			return "storage.buckets.getIamPolicy", bucket
		case len(rest) == 0 && r.Method == http.MethodPut:
			return "storage.buckets.setIamPolicy", bucket
		case len(rest) == 1 && rest[0] == "testPermissions":
			return "storage.buckets.testIamPermissions", bucket
		}
	}
	return "", ""
}

// noPermission marks a request anybody may make.
const noPermission = "(no permission required)"

// sourcedPermission answers the requests whose permission is neither their
// path's name nor an operation's. Each is from the method's own REST page, or
// for Pub/Sub the table at docs.cloud.google.com/pubsub/docs/access-control,
// all read 2026-12-12 and pinned in testdata/iam_checked.json. Empty for every
// other path.
func sourcedPermission(r *http.Request, parts []string) (permission, resource string) {
	parts = versioned(parts)
	n := len(parts)
	last, verb := trimVerb(parts[n-1])
	read := r.Method == http.MethodGet
	orProject := func(name string) string {
		if name == "" {
			return "the project"
		}
		return name
	}

	switch apiFor(parts) {
	case apiCompute:
		switch {
		case !read:
		case n > 3 && parts[n-3] == "images" && parts[n-2] == "family":
			return "compute.images.getFromFamily", last
		case n == 6 && (parts[4] == "zones" || parts[4] == "regions"):
			return "compute." + parts[4] + ".get", last
		}
	case apiKMS:
		if p, ok := kmsPathOf(parts); ok {
			return kmsPermission(r, p)
		}
	case apiStorage:
		if n == 5 && read && (last == "anywhereCaches" || last == "managedFolders") {
			return "storage." + last + ".list", parts[3]
		}
		if n == 5 && last == "storageLayout" && read {
			return "storage.objects.list", parts[3]
		}
		// An upload names its object in the query or in its metadata, and
		// not in the path. What continues one needs nothing: "This session
		// URI acts as an authentication token".
		if n == 6 && parts[0] == "upload" && last == "o" {
			if r.Method != http.MethodPost && r.URL.Query().Get("upload_id") != "" {
				return noPermission, parts[4]
			}
			resource := parts[4]
			if name := uploadName(r); name != "" {
				resource += "/" + name
			}
			return "storage.objects.create", resource
		}
		if partAt(parts, 2) == "projects" && last == "serviceAccount" {
			return "resourcemanager.projects.get", parts[3]
		}
		// The rest of what an ACL needs is in alsoNeeds.
		if list := partAt(parts, 4); n >= 5 && parts[2] == "b" && (list == "acl" || list == "defaultObjectAcl") {
			if read {
				return "storage.buckets.getIamPolicy", parts[3]
			}
			return "storage.buckets.setIamPolicy", parts[3]
		}
		if n >= 5 && parts[2] == "b" && parts[4] == "notificationConfigs" {
			if read {
				return "storage.buckets.get", parts[3]
			}
			return "storage.buckets.update", parts[3]
		}
		if n == 5 && last == "lockRetentionPolicy" {
			return "storage.buckets.update", parts[3]
		}
		// Read from the escaped path, as the handler reads it: the segments
		// here have lost what tells the object "a/restore" from the verb,
		// and an empty segment of the name.
		if p, ok := objectPathOf(r); ok && p.name != "" {
			verb := verbFor(r, true, "")
			switch {
			case p.verb == "compose":
				verb = "create"
			case p.verb == "restore":
				verb = "restore"
			case p.verb == "acl" && read:
				verb = "getIamPolicy"
			case p.verb == "acl":
				verb = "setIamPolicy"
			case p.verb == "copyTo" || p.verb == "rewriteTo" || p.verb == "moveTo":
				verb = "get" // of the source
			case r.Method == http.MethodPut:
				verb = "update"
			}
			return "storage.objects." + verb, p.bucket + "/" + p.name
		}
	case apiGKE:
		// A node pool has no permissions of its own: it is part of its
		// cluster, read and changed as one.
		if partAt(parts, 5) == "clusters" && partAt(parts, 7) == "nodePools" {
			if read {
				return "container.clusters.get", parts[6]
			}
			return "container.clusters.update", parts[6]
		}
	case apiPubSub:
		if n == 5 && parts[3] == "subscriptions" {
			switch verb {
			case "pull", "acknowledge", "modifyAckDeadline":
				return "pubsub.subscriptions.consume", last
			case "modifyPushConfig":
				return "pubsub.subscriptions.update", last
			case "seek":
				return "pubsub.subscriptions.consume", last
			case "detach":
				return "pubsub.topics.detachSubscription", last // of the topic: see authorize
			}
		}
		// The names of a topic's subscriptions or snapshots. Google's table
		// has no row for these two, so the permission is Nimbus's choice.
		if n == 6 && parts[3] == "topics" && read {
			return "pubsub.topics.get", parts[4]
		}
	case apiKnative:
		// /apis/serving.knative.dev/v1/namespaces/{p}/{collection}[/{name}],
		// which is gcloud's spelling of Cloud Run.
		if collection := partAt(parts, 5); collection != "" {
			name := partAt(parts, 6)
			name, verb := trimVerb(name)
			does := verbFor(r, name != "", verb)
			if r.Method == http.MethodPut { // a replace
				does = "update"
			}
			return "run." + collection + "." + does, orProject(name)
		}
	case apiFunctions:
		switch {
		case verb == "generateUploadUrl":
			return "cloudfunctions.functions.sourceCodeSet", "the project"
		case last == "runtimes":
			return noPermission, "the project"
		}
	case apiCloudBuild:
		return "cloudbuild.builds.get", "the project"
	case apiResourceManager:
		// v1's list is a search: it answers the projects the caller may
		// get, so it is filtered (listProjects) and never refused.
		if n == 2 && parts[0] == "v1" && parts[1] == "projects" && read {
			return noPermission, "the project"
		}
	}
	return "", ""
}

// versioned puts back the version a client may have left off its path, as
// apiFor does, so that a segment is always in the same place.
func versioned(parts []string) []string {
	if len(parts) > 0 && parts[0] == "projects" {
		return append([]string{"v1"}, parts...)
	}
	return parts
}

// alsoNeeds is what a request needs besides permissionFor's answer: a second
// resource it acts on, which may be named in its body, or the several
// permissions Google lists for one.
func (s *Server) alsoNeeds(r *http.Request, parts []string) []authz.Request {
	var body map[string]any
	var needs []authz.Request
	need := func(resource string, permissions ...string) {
		for _, p := range permissions {
			needs = append(needs, authz.Request{Action: p, Resource: resource})
		}
	}
	parts = versioned(parts)
	switch apiFor(parts) {
	case apiStorage:
		p, ok := objectPathOf(r)
		name := p.bucket + "/" + p.name
		read := r.Method == http.MethodGet
		switch {
		case partAt(parts, 2) == "b" && (partAt(parts, 4) == "acl" || partAt(parts, 4) == "defaultObjectAcl"):
			need(parts[3], "storage.buckets.get")
			if !read {
				need(parts[3], "storage.buckets.getIamPolicy", "storage.buckets.update")
			}
		case !ok:
		case p.verb == "acl":
			need(name, "storage.objects.get")
			if !read {
				need(name, "storage.objects.getIamPolicy", "storage.objects.update")
			}
		case p.verb == "copyTo" || p.verb == "rewriteTo":
			need(p.destBucket+"/"+p.destName, "storage.objects.create")
		case p.verb == "moveTo":
			need(name, "storage.objects.delete")
			need(p.destBucket+"/"+p.destName, "storage.objects.create")
		case p.verb == "compose": // reads every source
			_ = json.Unmarshal(peekBody(r), &body)
			sources, _ := body["sourceObjects"].([]any)
			for _, raw := range sources {
				if src := mapOf(raw); src != nil {
					need(p.bucket+"/"+str(src["name"]), "storage.objects.get")
				}
			}
		}
	case apiPubSub:
		// A subscription is attached to a topic, which the topic must allow.
		if partAt(parts, 3) == "subscriptions" && len(parts) == 5 && r.Method == http.MethodPut {
			_ = json.Unmarshal(peekBody(r), &body)
			need(lastSegment(str(body["topic"])), "pubsub.topics.attachSubscription")
		}
		if partAt(parts, 3) == "snapshots" && len(parts) == 5 && r.Method == http.MethodPut {
			_ = json.Unmarshal(peekBody(r), &body)
			need(lastSegment(str(body["subscription"])), "pubsub.subscriptions.consume")
		}
	}
	return needs
}

// storageCollections expands Cloud Storage's abbreviated path segments.
var storageCollections = map[string]string{
	"b": "buckets",
	"o": "objects",
}

// permissionFor names the permission a request needs and the resource it
// acts on. An empty permission means "nothing here knows", and the caller
// refuses rather than guessing.
func permissionFor(r *http.Request, parts []string) (permission, resource string) {
	service := apiFor(parts)
	if service == "" {
		return "", ""
	}
	// GKE's permissions are spelled `container.*`, after the product's old
	// name -- not `gke.*`, which is only what the router calls it.
	prefix := service
	if service == apiGKE {
		prefix = "container"
	}

	if perm, res := namedPermission(r, parts); perm != "" {
		return perm, res
	}
	if strings.HasPrefix(partAt(parts, 5), "workloadIdentityPools") {
		return poolPermission(r, parts)
	}
	if account, verb := impersonationOf(parts); verb != "" {
		return impersonationVerbs[verb], account
	}
	if perm, res := sourcedPermission(r, parts); perm != "" {
		return perm, res
	}

	collection, name, verb := shapeOf(r, parts)
	if collection == "" || verb == "" {
		return "", ""
	}
	if name == "" {
		// Never empty: a collection-level call acts on the project, and
		// saying so beats a blank in a refusal a person has to read.
		name = "the project"
	}
	return prefix + "." + collection + "." + verb, name
}

// shapeOf reduces a path to the collection it addresses, the resource name
// within it (empty for a collection-level call) and the verb.
func shapeOf(r *http.Request, parts []string) (collection, name, verb string) {
	// A colon verb belongs to the LAST segment: topics/{t}:publish.
	trimmed := make([]string, len(parts))
	copy(trimmed, parts)
	colonVerb := ""
	if n := len(trimmed); n > 0 {
		if i := strings.LastIndex(trimmed[n-1], ":"); i >= 0 {
			colonVerb = trimmed[n-1][i+1:]
			trimmed[n-1] = trimmed[n-1][:i]
			if trimmed[n-1] == "" {
				trimmed = trimmed[:n-1]
			}
		}
	}

	i := 0
	// The service prefix and the version, either of which may be absent:
	// the version belongs to the endpoint for some services and to the
	// client for others, as router.go explains at length.
	for i < len(trimmed) && isPrefixSegment(trimmed[i]) {
		i++
	}

	// projects/{id}. A path addressing the project ITSELF stops here.
	project := ""
	if i+1 < len(trimmed) && trimmed[i] == "projects" {
		project = trimmed[i+1]
		i += 2
	}

	// Scope segments, which look exactly like collections and are not.
	for i < len(trimmed) {
		switch trimmed[i] {
		case "global", "aggregated":
			i++
			continue
		case "regions", "zones", "locations":
			if i+1 < len(trimmed) {
				i += 2
				continue
			}
		}
		break
	}

	if i >= len(trimmed) {
		if project == "" {
			return "", "", ""
		}
		return "projects", project, verbFor(r, true, colonVerb)
	}

	// What is left alternates collection, name, collection, name...
	rest := trimmed[i:]

	// ...unless the last segment is a VERB on the resource before it, in
	// which case it is not part of the alternation at all. Taken off
	// first, so the walk below stays one rule: without this the verb
	// becomes a nameless collection and the resource becomes "the
	// project", which is wrong twice -- a binding scoped to one instance
	// could never match, and a refusal named the wrong thing.
	pathVerb := ""
	if n := len(rest); n >= 3 && n%2 == 1 && resourceVerbs[rest[n-3]+"/"+rest[n-1]] {
		pathVerb = rest[n-1]
		rest = rest[:n-1]
	}
	if colonVerb == "" {
		colonVerb = pathVerb
	}
	// Whether a resource was NAMED, tracked apart from the name itself:
	// an object's name is composed with its bucket's below, and the
	// composed value is non-empty even for a collection-level call. The
	// verb depends on the former -- GET /b/demo/o is a LIST.
	container, named := "", false
	parent := ""
	for j := 0; j < len(rest); j += 2 {
		container = name
		parent = collection
		collection = rest[j]
		name = ""
		named = j+1 < len(rest)
		if named {
			name = rest[j+1]
		}
		if expanded, ok := storageCollections[collection]; ok {
			collection = expanded
		}
		// An object name is a flat key that MAY CONTAIN SLASHES --
		// `img/logo.svg` is one object -- so this leaf takes the whole
		// remainder rather than one segment, and stops: otherwise the
		// alternation reads the rest of the key as more collections.
		// Only `objects` stops, not every abbreviated segment: `b` is
		// followed by the bucket AND then by `o`, so breaking there made
		// every object call ask about `storage.buckets.*`.
		if collection == "objects" {
			if j+1 < len(rest) {
				name = strings.Join(rest[j+1:], "/")
			}
			// An object is named WITH ITS BUCKET, which is the one
			// place a resource's container is part of its identity
			// here. Two reasons, and both are load-bearing: a bucket's
			// own IAM binding has to reach its objects, which is what
			// everybody means by granting access to a bucket; and a
			// refusal reading "denied on today.txt" names an object in
			// no particular bucket, which tells nobody anything.
			if container != "" && name != "" {
				name = container + "/" + name
			} else if container != "" {
				name = container
			}
			break
		}
	}
	// A nested collection whose permission is named after the composite.
	// Applied after the walk rather than inside it, so the alternation
	// stays one rule and the exceptions stay one table.
	if composite, ok := compositeCollections[parent+"/"+collection]; ok {
		collection = composite
	}
	verb = verbFor(r, named, colonVerb)
	// A PUT to a resource replaces it, which is an update -- but for Pub/Sub,
	// where a topic is created with a PUT on its own URL.
	if r.Method == http.MethodPut && colonVerb == "" && named && apiFor(parts) != apiPubSub {
		verb = "update"
	}
	return collection, name, verb
}

// isPrefixSegment reports a leading service or version segment, which
// carries no permission meaning.
func isPrefixSegment(seg string) bool {
	switch seg {
	case "compute", "storage", "upload", "iam", "v1", "v1beta1", "v2", "v3":
		return true
	}
	return false
}

// verbFor maps the method to a permission verb.
//
// A colon verb wins when there is one, because it says exactly what is
// being asked. Otherwise POST means `create` against a collection and
// `update` against a resource -- GCP uses POST for both. A Pub/Sub topic
// is created with PUT on its own URL, which is one of this cloud's three
// conventions for "create".
func verbFor(r *http.Request, named bool, colonVerb string) string {
	if colonVerb != "" {
		return colonVerb
	}
	switch r.Method {
	case http.MethodGet:
		if named {
			return "get"
		}
		return "list"
	case http.MethodPost:
		if named {
			return "update"
		}
		return "create"
	case http.MethodPut:
		return "create"
	case http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	}
	return ""
}
