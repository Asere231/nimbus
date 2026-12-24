package gcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Access control lists, Cloud Storage's older way to share, which a bucket has
// until it turns uniform bucket-level access on
// (docs.cloud.google.com/storage/docs/access-control/lists, read 2026-12-24).
//
// A BUCKET's list is its IAM policy seen another way: "when you add or remove
// a Legacy Bucket role, the ACLs associated with the bucket reflect your
// changes", and the other way round. So nothing about it is stored, and
// nothing here decides it. An OBJECT's list is its own, works beside IAM, and
// is what aclGrants asks when no binding allows a request.

type aclEntry struct{ entity, role string }

var aclRank = map[string]int{"READER": 1, "WRITER": 2, "OWNER": 3}

// legacyBucketRoles pairs a bucket entry's role with its IAM role.
var legacyBucketRoles = map[string]string{
	"READER": "roles/storage.legacyBucketReader", "WRITER": "roles/storage.legacyBucketWriter", "OWNER": "roles/storage.legacyBucketOwner",
}

var (
	teamOwners  = "project-owners-" + DefaultProjectNumber
	teamEditors = "project-editors-" + DefaultProjectNumber
	teamViewers = "project-viewers-" + DefaultProjectNumber
)

var projectPrivate = []aclEntry{{teamOwners, "OWNER"}, {teamEditors, "OWNER"}, {teamViewers, "READER"}}

// predefinedACL is a canned list. The object's owner is added to it when it
// is used, as in every list.
func predefinedACL(name string, bucket bool) ([]aclEntry, *apiError) {
	var base []aclEntry
	if bucket {
		base = []aclEntry{{teamOwners, "OWNER"}}
	}
	switch name {
	case "private":
		return base, nil
	case "projectPrivate":
		return projectPrivate, nil
	case "authenticatedRead":
		return append(base, aclEntry{"allAuthenticatedUsers", "READER"}), nil
	case "publicRead":
		return append(base, aclEntry{"allUsers", "READER"}), nil
	case "publicReadWrite":
		if bucket {
			return append(base, aclEntry{"allUsers", "WRITER"}), nil
		}
	case "bucketOwnerRead":
		if !bucket {
			return []aclEntry{{teamOwners, "READER"}}, nil
		}
	case "bucketOwnerFullControl":
		if !bucket {
			return []aclEntry{{teamOwners, "OWNER"}}, nil
		}
	}
	return nil, badRequest("Invalid argument: %q is not a predefined ACL for this resource", name)
}

// memberOf is the IAM member an entity names, and entityOf the reverse.
func memberOf(entity string) string {
	if isPublicMember(entity) {
		return entity
	}
	kind, name, _ := strings.Cut(entity, "-")
	switch kind {
	case "user":
		if strings.HasSuffix(name, ".gserviceaccount.com") {
			return "serviceAccount:" + name
		}
		return "user:" + name
	case "group", "domain":
		return kind + ":" + name
	case "project":
		team, project, _ := strings.Cut(name, "-")
		if role := map[string]string{"owners": "projectOwner", "editors": "projectEditor", "viewers": "projectViewer"}[team]; role != "" {
			return role + ":" + project
		}
	}
	return ""
}

// memberFor writes the project as its id, which is how the members of the
// policies here name it.
func (s *Server) memberFor(entity string) string {
	return strings.Replace(memberOf(entity), ":"+DefaultProjectNumber, ":"+s.cfg.ProjectID, 1)
}

func (s *Server) entityOf(member string) string {
	if isPublicMember(member) {
		return member
	}
	kind, name, _ := strings.Cut(member, ":")
	switch kind {
	case "user", "serviceAccount":
		return "user-" + name
	case "group", "domain":
		return kind + "-" + name
	case "projectOwner", "projectEditor", "projectViewer":
		if name == s.cfg.ProjectID {
			name = DefaultProjectNumber
		}
		return "project-" + strings.ToLower(strings.TrimPrefix(kind, "project")) + "s-" + name
	}
	return ""
}

func checkEntry(e aclEntry, bucket bool) *apiError {
	if aclRank[e.role] == 0 || e.role == "WRITER" && !bucket {
		return badRequest("Invalid argument: %q is not a role in this ACL", e.role)
	}
	m := memberOf(e.entity)
	if _, name, _ := strings.Cut(m, ":"); m == "" || !isPublicMember(m) && name == "" {
		return badRequest("Invalid argument: %q is not an entity", e.entity)
	}
	return nil
}

// readACL reads a list as a client writes it. An entity named twice has the
// larger of its roles.
func readACL(raw any, bucket bool) ([]aclEntry, *apiError) {
	items, ok := raw.([]any)
	if raw != nil && !ok {
		return nil, badRequest("Invalid argument: an ACL is a list")
	}
	list := []aclEntry{}
	for _, item := range items {
		e := aclEntry{str(mapOf(item)["entity"]), str(mapOf(item)["role"])}
		if aerr := checkEntry(e, bucket); aerr != nil {
			return nil, aerr
		}
		if i := findEntry(list, e.entity); i < 0 {
			list = append(list, e)
		} else if aclRank[e.role] > aclRank[list[i].role] {
			list[i] = e
		}
	}
	if len(list) > 100 {
		return nil, badRequest("An ACL has up to 100 entries")
	}
	return list, nil
}

func findEntry(list []aclEntry, entity string) int {
	for i, e := range list {
		if strings.EqualFold(e.entity, entity) {
			return i
		}
	}
	return -1
}

func storedACL(list []aclEntry) []any {
	out := make([]any, 0, len(list))
	for _, e := range list {
		out = append(out, map[string]any{"entity": e.entity, "role": e.role})
	}
	return out
}

// --- an object's list -------------------------------------------------------

const objectOwner = "nimbusOwner"

// aclFor is the list a new object gets: the one asked for, or the bucket's
// default.
func (b bucketRules) aclFor(asked any) []any {
	if asked != nil {
		list, _ := readACL(asked, false)
		return storedACL(list)
	}
	return b.defaultACL
}

// objectACL is an object's list, its owner's entry included: "the owner of an
// object is always an OWNER". An object with none is from a time when its
// bucket was uniform.
func (b bucketRules) objectACL(meta map[string]any) []aclEntry {
	raw := meta["acl"]
	if raw == nil {
		raw = b.defaultACL
	}
	list, _ := readACL(raw, false)
	owner := orDefaultString(str(meta[objectOwner]), teamOwners)
	if i := findEntry(list, owner); i >= 0 {
		list[i].role = "OWNER"
		return list
	}
	return append(list, aclEntry{owner, "OWNER"})
}

// aclGrants reports whether an object's own list allows a request that no IAM
// binding does.
func (s *Server) aclGrants(caller, permission, resource string, generations ...string) bool {
	needs := map[string]int{"storage.objects.get": 1, "storage.objects.update": 3, "storage.objects.getIamPolicy": 3, "storage.objects.setIamPolicy": 3}[permission]
	bucket, object, _ := strings.Cut(resource, "/")
	if needs == 0 || object == "" {
		return false
	}
	b, doc, aerr := s.rulesOf(bucket)
	if aerr != nil || b.uniform {
		return false
	}
	if len(generations) == 0 {
		generations = []string{""}
	}
	for _, g := range generations {
		_, meta, ok := s.objects.version(bucket, object, strings.TrimPrefix(g, "live"))
		if !ok || !slices.ContainsFunc(b.objectACL(meta), func(e aclEntry) bool {
			m := memberOf(e.entity)
			return aclRank[e.role] >= needs && !(isPublicMember(m) && publicAccessPrevented(doc)) && s.memberMatches(m, caller)
		}) {
			return false
		}
	}
	return true
}

// generationsAttr is which generations of an object a request names, for
// aclGrants. No condition can ask about it.
const generationsAttr = "nimbus.generations"

// generationsNamed is the generations of an object that a request reads or
// changes, each with an ACL of its own. None is the live one.
func generationsNamed(r *http.Request, resource string) string {
	q := r.URL.Query()
	p, ok := objectPathOf(r)
	switch {
	case ok && (p.verb == "copyTo" || p.verb == "rewriteTo"):
		return q.Get("sourceGeneration")
	case ok && p.verb == "compose":
		var body map[string]any
		_ = json.Unmarshal(peekBody(r), &body)
		sources, _ := body["sourceObjects"].([]any)
		var named []string
		for _, raw := range sources {
			if src := mapOf(raw); p.bucket+"/"+str(src["name"]) == resource {
				named = append(named, orDefaultString(asDecimal(src["generation"]), "live"))
			}
		}
		return strings.Join(named, " ")
	}
	return q.Get("generation")
}

// --- a bucket's list --------------------------------------------------------

func (s *Server) bucketACL(policy map[string]any) []aclEntry {
	list := []aclEntry{}
	for _, role := range []string{"OWNER", "WRITER", "READER"} {
		bindings, _ := policy["bindings"].([]any)
		for _, raw := range bindings {
			b := mapOf(raw)
			if str(b["role"]) != legacyBucketRoles[role] || b["condition"] != nil {
				continue
			}
			for _, m := range stringList(b["members"]) {
				if e := s.entityOf(m); e != "" && findEntry(list, e) < 0 {
					list = append(list, aclEntry{e, role})
				}
			}
		}
	}
	return list
}

// withBucketACL is a policy whose Legacy Bucket roles are this list's.
func (s *Server) withBucketACL(policy map[string]any, list []aclEntry) map[string]any {
	kept := []any{}
	bindings, _ := policy["bindings"].([]any)
	for _, raw := range bindings {
		b := mapOf(raw)
		if b["condition"] != nil || !strings.HasPrefix(str(b["role"]), "roles/storage.legacyBucket") {
			kept = append(kept, raw)
		}
	}
	for _, role := range []string{"OWNER", "WRITER", "READER"} {
		members := []any{}
		for _, e := range list {
			if e.role == role {
				members = append(members, s.memberFor(e.entity))
			}
		}
		if len(members) > 0 {
			kept = append(kept, map[string]any{"role": legacyBucketRoles[role], "members": members})
		}
	}
	return with(policy, "bindings", kept)
}

// defaultBucketPolicy is what a new bucket grants the project's team
// (docs.cloud.google.com/storage/docs/access-control/iam-roles, read
// 2026-12-24).
func (s *Server) defaultBucketPolicy(uniform bool) map[string]any {
	team := func(kinds ...string) []any {
		out := []any{}
		for _, k := range kinds {
			out = append(out, k+":"+s.cfg.ProjectID)
		}
		return out
	}
	grant := func(role string, members []any) any {
		return map[string]any{"role": "roles/storage." + role, "members": members}
	}
	bindings := []any{grant("legacyBucketOwner", team("projectEditor", "projectOwner")), grant("legacyBucketReader", team("projectViewer"))}
	if uniform {
		bindings = append(bindings, grant("legacyObjectOwner", team("projectEditor", "projectOwner")), grant("legacyObjectReader", team("projectViewer")))
	}
	return map[string]any{"bindings": bindings}
}

// withTeamPolicy gives a bucket made by an older Nimbus, which recorded no
// policy, the one it was meant to have.
func (s *Server) withTeamPolicy(bucket map[string]any) map[string]any {
	if bucket[iamPolicyField] != nil {
		return bucket
	}
	return with(bucket, iamPolicyField, s.defaultBucketPolicy(uniformAccess(bucket)))
}

func uniformAccess(bucket map[string]any) bool {
	return mapOf(mapOf(bucket["iamConfiguration"])["uniformBucketLevelAccess"])["enabled"] == true
}

func noACLs() *apiError {
	return badRequest("Cannot use ACL API to update bucket policy when uniform bucket-level access is enabled. " +
		"Read more at https://cloud.google.com/storage/docs/uniform-bucket-level-access")
}

// --- the endpoints ----------------------------------------------------------

// aclKind says which list a request is about.
type aclKind struct {
	collection string // acl or defaultObjectAcl
	bucket     string
	object     string
	generation string
}

func (k aclKind) ofBucket() bool { return k.collection == "acl" && k.object == "" }

// serveACL is one list's list, get, insert, patch, update and delete.
func (s *Server) serveACL(w http.ResponseWriter, r *http.Request, k aclKind, entity string) *apiError {
	b, doc, aerr := s.rulesOf(k.bucket)
	if aerr != nil {
		return aerr
	}
	if b.uniform {
		return noACLs()
	}
	var list []aclEntry
	read := func() *apiError {
		switch {
		case k.ofBucket():
			list = s.bucketACL(s.readPolicy(bucketPolicyPlace(s.bucketLink(k.bucket))))
		case k.object == "":
			list, _ = readACL(b.defaultACL, false)
		default:
			_, meta, ok := s.objects.version(k.bucket, k.object, k.generation)
			if !ok {
				return noSuchObject(k.bucket, k.object)
			}
			k.generation, list = str(meta["generation"]), b.objectACL(meta)
		}
		return nil
	}
	if aerr := read(); aerr != nil {
		return aerr
	}
	if r.Method == http.MethodGet && entity == "" {
		items := []any{}
		for _, e := range list {
			items = append(items, s.entryDoc(k, e))
		}
		kind := "storage#objectAccessControls"
		if k.ofBucket() {
			kind = "storage#bucketAccessControls"
		}
		writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "items": items})
		return nil
	}

	var body map[string]any
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		if err := readJSON(r, &body); err != nil {
			return badRequest("%v", err)
		}
	}
	entry := aclEntry{orDefaultString(entity, str(body["entity"])), str(body["role"])}
	i := findEntry(list, entry.entity)
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		if r.Method == http.MethodPatch && entry.role == "" && i >= 0 {
			entry.role = list[i].role
		}
		if aerr := checkEntry(entry, k.ofBucket()); aerr != nil {
			return aerr
		}
		if isPublicMember(entry.entity) && publicAccessPrevented(doc) {
			return preconditionFailed("The member bindings allUsers and allAuthenticatedUsers are not allowed since public access prevention is enforced.")
		}
		if r.Method == http.MethodPatch && i < 0 {
			return noEntry(entry.entity)
		}
	case http.MethodGet, http.MethodDelete:
		if i < 0 {
			return noEntry(entry.entity)
		}
	default:
		return notFound("Nimbus does not implement %s on an ACL", r.Method)
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.entryDoc(k, list[i]))
		return nil
	}

	// Changed where it is stored, on the list as it is then: two entries
	// added at once are both kept.
	aerr = s.changeACL(k, b, func(now []aclEntry) []aclEntry {
		i := findEntry(now, entry.entity)
		switch {
		case r.Method == http.MethodDelete && i >= 0:
			return append(append([]aclEntry{}, now[:i]...), now[i+1:]...)
		case r.Method == http.MethodDelete:
			return now
		case i >= 0:
			now[i] = entry
			return now
		}
		return append(now, entry)
	})
	if aerr != nil {
		return aerr
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	writeJSON(w, http.StatusOK, s.entryDoc(k, entry))
	return nil
}

func noEntry(entity string) *apiError {
	return notFound("The specified entity %q has no entry in this ACL.", entity)
}

func (s *Server) changeACL(k aclKind, b bucketRules, change func([]aclEntry) []aclEntry) *apiError {
	if k.object != "" {
		_, aerr := s.objects.change(k.bucket, k.object, k.generation, func(meta map[string]any) (map[string]any, *apiError) {
			next := with(meta, "acl", storedACL(change(b.objectACL(meta))))
			next["updated"] = timestamp()
			next["metageneration"] = bumpString(meta["metageneration"])
			return next, nil
		})
		return aerr
	}
	_, aerr := s.rewriteBucket(k.bucket, func(doc map[string]any) *apiError {
		if !k.ofBucket() {
			list, _ := readACL(doc["defaultObjectAcl"], false)
			if doc["defaultObjectAcl"] == nil {
				list = append(list, projectPrivate...)
			}
			doc["defaultObjectAcl"] = storedACL(change(list))
			return nil
		}
		policy := mapOf(s.withTeamPolicy(doc)[iamPolicyField])
		doc[iamPolicyField] = s.withBucketACL(policy, change(s.bucketACL(policy)))
		return nil
	})
	return aerr
}

// entryDoc is one entry as the API answers it.
func (s *Server) entryDoc(k aclKind, e aclEntry) map[string]any {
	link := s.bucketLink(k.bucket)
	id := k.bucket + "/"
	kind := "storage#objectAccessControl"
	doc := map[string]any{"entity": e.entity, "role": e.role, "bucket": k.bucket}
	switch {
	case k.ofBucket():
		kind = "storage#bucketAccessControl"
	case k.object != "":
		link += "/o/" + url.PathEscape(k.object)
		id += k.object + "/" + k.generation + "/"
		doc["object"], doc["generation"] = k.object, k.generation
	}
	doc["kind"], doc["id"], doc["selfLink"] = kind, id+e.entity, link+"/"+k.collection+"/"+e.entity
	doc["etag"] = etagOf(id + e.entity + e.role)
	what, name, _ := strings.Cut(e.entity, "-")
	switch what {
	case "user", "group":
		doc["email"] = name
	case "domain":
		doc["domain"] = name
	case "project":
		team, number, _ := strings.Cut(name, "-")
		doc["projectTeam"] = map[string]any{"team": team, "projectNumber": number}
	}
	return doc
}

// aclDocs shows a whole list inside a bucket or an object.
func (s *Server) aclDocs(k aclKind, list []aclEntry) []any {
	out := make([]any, 0, len(list))
	for _, e := range list {
		out = append(out, s.entryDoc(k, e))
	}
	return out
}

// askedACL settles what a write says about the list of what it makes: a
// predefined one in the query wins over one in the body. It needs the right
// to change access only when the resource is there already.
func askedACL(r *http.Request, param, field string, body map[string]any, uniform, bucket bool) *apiError {
	name := r.URL.Query().Get(param)
	if name == "" && body[field] == nil {
		return nil
	}
	if uniform {
		return noACLs()
	}
	if name != "" {
		list, aerr := predefinedACL(name, bucket)
		if aerr != nil {
			return aerr
		}
		body[field] = storedACL(list)
		return nil
	}
	list, aerr := readACL(body[field], bucket)
	if aerr != nil {
		return aerr
	}
	body[field] = storedACL(list)
	return nil
}
