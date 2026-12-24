package gcp

import (
	"strings"
	"testing"
)

const nobody = "user:nobody@example.com"

// entries reads a list as entity=role, in its own order.
func entries(list any) string {
	var out []string
	items, _ := list.([]any)
	for _, raw := range items {
		out = append(out, str(mapOf(raw)["entity"])+"="+str(mapOf(raw)["role"]))
	}
	return strings.Join(out, " ")
}

const team = "project-owners-100000000001=OWNER project-editors-100000000001=OWNER project-viewers-100000000001=READER"

func TestAnObjectsACLDecides(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	const obj = "/storage/v1/b/b/o/a%2Fb"
	setProject(t, s, conditional("roles/storage.objectCreator", ""))
	if code, body := gcpAs(t, s, appMember, "POST", up+"a%2Fb", "x"); code != 200 {
		t.Fatalf("uploading: %d %s", code, body)
	}
	reads := func(who string) bool {
		code, _ := gcpAs(t, s, who, "GET", obj+"?alt=media", "")
		return code == 200
	}
	list := func() string { return entries(must(t, s, "GET", obj+"/acl", "")["items"]) }
	if got := list(); got != team+" user-app@nimbus-local.iam.gserviceaccount.com=OWNER" {
		t.Errorf("a new object's list: %s", got)
	}
	// Who made it owns it, whatever its roles are; nobody else reads it.
	if !reads(appMember) || reads(nobody) {
		t.Errorf("the owner reads: %v, another: %v", reads(appMember), reads(nobody))
	}
	if code, body := gcpAs(t, s, appMember, "PATCH", obj, `{"cacheControl":"no-store"}`); code != 200 {
		t.Errorf("the owner changes it: %d %s", code, body)
	}
	if code, body := gcpAs(t, s, appMember, "POST", obj+"/acl", `{"entity":"user-nobody@example.com","role":"READER"}`); code != 200 || !strings.Contains(body, `"email":"nobody@example.com"`) {
		t.Errorf("the owner shares it: %d %s", code, body)
	}
	if !reads(nobody) {
		t.Error("shared, and not readable")
	}
	for _, c := range [][3]string{{"PATCH", obj, `{}`}, {"GET", obj + "/acl", ""}, {"POST", obj + "/acl", `{"entity":"allUsers","role":"READER"}`}, {"DELETE", obj, ""}} {
		if code, _ := gcpAs(t, s, nobody, c[0], c[1], c[2]); code != 403 {
			t.Errorf("a reader: %s %s: %d", c[0], c[1], code)
		}
	}
	one := obj + "/acl/user-nobody@example.com"
	if doc := must(t, s, "GET", one, ""); doc["role"] != "READER" || doc["kind"] != "storage#objectAccessControl" || doc["object"] != "a/b" {
		t.Errorf("one entry: %v", doc)
	}
	must(t, s, "PATCH", one, `{"role":"OWNER"}`)
	if code, _ := gcpAs(t, s, nobody, "PATCH", obj, `{}`); code != 200 {
		t.Errorf("an owner by the list: %d", code)
	}
	must(t, s, "PUT", one, `{"role":"READER"}`)
	must(t, s, "DELETE", one, "")
	if reads(nobody) {
		t.Error("taken off, and still readable")
	}
	if code, _ := gcpAs(t, s, "", "GET", one, ""); code != 404 {
		t.Errorf("reading what was taken off: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "DELETE", one, ""); code != 404 {
		t.Errorf("taking it off twice: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "PATCH", one, `{"role":"READER"}`); code != 404 {
		t.Errorf("changing it: %d", code)
	}
	// The owner's entry cannot be lost.
	must(t, s, "DELETE", obj+"/acl/user-app@nimbus-local.iam.gserviceaccount.com", "")
	if !reads(appMember) {
		t.Error("the owner lost its own object")
	}

	// Whoever holds the basic role on the project, by the team's entries.
	setProject(t, s, `{"role":"roles/viewer","members":["`+nobody+`"]}`)
	if !reads(nobody) {
		t.Error("a project viewer does not read a projectPrivate object")
	}
	must(t, s, "PATCH", obj+"?predefinedAcl=private", `{}`)
	if reads(nobody) || list() != "user-app@nimbus-local.iam.gserviceaccount.com=OWNER" {
		t.Errorf("private: %s", list())
	}
	// Nothing of it in what is not asked for.
	if doc := must(t, s, "GET", obj, ""); doc["acl"] != nil || doc["owner"] != nil || doc[objectOwner] != nil {
		t.Errorf("without projection=full: %v", doc)
	}
	if doc := must(t, s, "GET", obj+"?projection=full", ""); entries(doc["acl"]) != list() || str(mapOf(doc["owner"])["entity"]) != "user-app@nimbus-local.iam.gserviceaccount.com" {
		t.Errorf("projection=full: %v", doc)
	}
	if !s.ExplainOne(appMember, "storage.objects.get", "b/a/b").Allowed || s.ExplainOne(nobody, "storage.objects.get", "b/a/b").Allowed {
		t.Error("the explainer does not agree")
	}
}

func TestPredefinedACLs(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	const own = "project-owners-100000000001=OWNER"
	for name, want := range map[string]string{
		"private": own, "projectPrivate": team, "bucketOwnerRead": own, "bucketOwnerFullControl": own,
		"authenticatedRead": "allAuthenticatedUsers=READER " + own, "publicRead": "allUsers=READER " + own,
	} {
		must(t, s, "POST", up+"o&predefinedAcl="+name, "x")
		if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/o/acl", "")["items"]); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	for name, want := range map[string]string{
		"private": own, "projectPrivate": team, "authenticatedRead": own + " allAuthenticatedUsers=READER",
		"publicRead": own + " allUsers=READER", "publicReadWrite": own + " allUsers=WRITER",
	} {
		must(t, s, "PATCH", "/storage/v1/b/b?predefinedAcl="+name, `{}`)
		if got := entries(must(t, s, "GET", "/storage/v1/b/b/acl", "")["items"]); got != want {
			t.Errorf("a bucket, %s: %s", name, got)
		}
	}
	for _, c := range [][3]string{
		{"POST", up + "z&predefinedAcl=publicReadWrite", "x"}, {"POST", up + "z&predefinedAcl=nonsense", "x"},
		{"PATCH", "/storage/v1/b/b?predefinedAcl=bucketOwnerRead", `{}`}, {"PATCH", "/storage/v1/b/b?predefinedAcl=bucketOwnerFullControl", `{}`},
		{"PATCH", "/storage/v1/b/b?predefinedDefaultObjectAcl=publicReadWrite", `{}`},
		{"POST", "/storage/v1/b/b/o/o/acl", `{"entity":"allUsers","role":"WRITER"}`}, {"POST", "/storage/v1/b/b/o/o/acl", `{"entity":"allUsers"}`},
		{"POST", "/storage/v1/b/b/o/o/acl", `{"entity":"martians-x","role":"READER"}`}, {"POST", "/storage/v1/b/b/o/o/acl", `{"entity":"user-","role":"READER"}`},
		{"POST", "/storage/v1/b/b/o/o/acl", `{`}, {"PATCH", "/storage/v1/b/b/o/o", `{"acl":"x"}`}, {"PATCH", "/storage/v1/b/b/o/o", `{"acl":[{"entity":"allUsers","role":"x"}]}`},
		{"PATCH", "/storage/v1/b/b", `{"defaultObjectAcl":[{"entity":"allUsers","role":"WRITER"}]}`},
	} {
		if code, body := gcpAs(t, s, "", c[0], c[1], c[2]); code != 400 {
			t.Errorf("%s %s %s: %d %s", c[0], c[1], c[2], code, body)
		}
	}
	if code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/b/o/none/acl", ""); code != 404 {
		t.Errorf("an object that is not there: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "GET", "/storage/v1/b/none/acl", ""); code != 404 {
		t.Errorf("a bucket that is not there: %d", code)
	}
}

// A bucket's list and its Legacy Bucket roles are one thing seen twice.
func TestABucketsACLIsItsPolicy(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	put(t, s, "o", "x")
	if got := entries(must(t, s, "GET", "/storage/v1/b/b?projection=full", "")["acl"]); got != "project-editors-100000000001=OWNER project-owners-100000000001=OWNER project-viewers-100000000001=READER" {
		t.Errorf("a new bucket's list: %s", got)
	}
	lists := func() int { code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o", ""); return code }
	if lists() != 403 {
		t.Fatal("anybody lists the bucket")
	}
	doc := must(t, s, "POST", "/storage/v1/b/b/acl", `{"entity":"user-nobody@example.com","role":"READER"}`)
	if doc["kind"] != "storage#bucketAccessControl" || lists() != 200 {
		t.Errorf("a READER lists: %d, %v", lists(), doc)
	}
	policy := must(t, s, "GET", "/storage/v1/b/b/iam", "")
	if !strings.Contains(asJSON(t, policy), `{"members":["projectViewer:nimbus-local","user:nobody@example.com"],"role":"roles/storage.legacyBucketReader"}`) {
		t.Errorf("the policy: %s", asJSON(t, policy))
	}
	if code, _ := gcpAs(t, s, nobody, "POST", up+"n", "x"); code != 403 {
		t.Errorf("a READER writes: %d", code)
	}
	must(t, s, "PUT", "/storage/v1/b/b/acl/user-nobody@example.com", `{"role":"WRITER"}`)
	for _, c := range [][3]string{{"POST", up + "n", "x"}, {"POST", up + "o", "y"}, {"DELETE", "/storage/v1/b/b/o/o", ""}} {
		if code, body := gcpAs(t, s, nobody, c[0], c[1], c[2]); code >= 300 {
			t.Errorf("a WRITER: %s %s: %d %s", c[0], c[1], code, body)
		}
	}
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/acl", ""); code != 403 {
		t.Errorf("a WRITER reads the list: %d", code)
	}
	// And the other way round.
	must(t, s, "PUT", "/storage/v1/b/b/iam", `{"bindings":[{"role":"roles/storage.legacyBucketOwner","members":["group:g@example.com","domain:example.com"]},{"role":"roles/storage.objectViewer","members":["user:x@example.com"]}]}`)
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/acl", "")["items"]); got != "group-g@example.com=OWNER domain-example.com=OWNER" {
		t.Errorf("the list of a policy: %s", got)
	}
	must(t, s, "DELETE", "/storage/v1/b/b/acl/domain-example.com", "")
	if raw := asJSON(t, must(t, s, "GET", "/storage/v1/b/b/iam", "")); strings.Contains(raw, "domain:") || !strings.Contains(raw, "objectViewer") {
		t.Errorf("after taking one off: %s", raw)
	}
	// Changing the list is changing who has access.
	setProject(t, s, `{"role":"roles/storage.legacyBucketWriter","members":["`+nobody+`"]}`, conditional("roles/storage.legacyBucketOwner", ""))
	if code, _ := gcpAs(t, s, nobody, "PATCH", "/storage/v1/b/b?predefinedAcl=publicRead", `{}`); code != 403 {
		t.Errorf("a WRITER makes it public: %d", code)
	}
	if code, body := gcpAs(t, s, appMember, "PATCH", "/storage/v1/b/b", `{"acl":[{"entity":"allUsers","role":"READER"},{"entity":"allUsers","role":"OWNER"}]}`); code != 200 {
		t.Errorf("an OWNER does: %d %s", code, body)
	}
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/acl", "")["items"]); got != "allUsers=OWNER" {
		t.Errorf("one entity twice: %s", got)
	}
}

func TestTheDefaultObjectACL(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, `"defaultObjectAcl":[{"entity":"user-a@example.com","role":"READER"}]`)
	const list = "/storage/v1/b/b/defaultObjectAcl"
	put(t, s, "before", "x")
	must(t, s, "POST", list, `{"entity":"user-c@example.com","role":"OWNER"}`)
	must(t, s, "DELETE", list+"/user-a@example.com", "")
	put(t, s, "after", "x")
	for name, want := range map[string]string{"before": "user-a@example.com=READER", "after": "user-c@example.com=OWNER"} {
		if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/"+name+"/acl", "")["items"]); got != want+" project-owners-100000000001=OWNER" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if doc := must(t, s, "GET", list, ""); entries(doc["items"]) != "user-c@example.com=OWNER" || doc["kind"] != "storage#objectAccessControls" {
		t.Errorf("the default list: %v", doc)
	}
	must(t, s, "DELETE", list+"/user-c@example.com", "")
	put(t, s, "empty", "x")
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/empty/acl", "")["items"]); got != "project-owners-100000000001=OWNER" {
		t.Errorf("an empty default: %s", got)
	}
	must(t, s, "POST", "/storage/v1/b", `{"name":"c"}`)
	must(t, s, "POST", "/storage/v1/b/c/defaultObjectAcl", `{"entity":"allUsers","role":"READER"}`)
	if got := entries(must(t, s, "GET", "/storage/v1/b/c/defaultObjectAcl", "")["items"]); got != team+" allUsers=READER" {
		t.Errorf("adding to the one it began with: %s", got)
	}
}

func TestUniformAccessTurnsACLsOff(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	put(t, s, "o", "x")
	must(t, s, "POST", "/storage/v1/b/b/o/o/acl", `{"entity":"user-nobody@example.com","role":"READER"}`)
	const off = `{"iamConfiguration":{"uniformBucketLevelAccess":{"enabled":false}}}`
	must(t, s, "PATCH", "/storage/v1/b/b", `{`+uniform+`}`)
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 403 {
		t.Errorf("an ACL still decides: %d", code)
	}
	for _, c := range [][3]string{
		{"GET", "/storage/v1/b/b/acl", ""}, {"GET", "/storage/v1/b/b/defaultObjectAcl", ""}, {"GET", "/storage/v1/b/b/o/o/acl", ""},
		{"POST", up + "n&predefinedAcl=private", "x"}, {"PATCH", "/storage/v1/b/b/o/o", `{"acl":[]}`}, {"PATCH", "/storage/v1/b/b?predefinedAcl=private", `{}`},
		{"PATCH", "/storage/v1/b/b?predefinedDefaultObjectAcl=private", `{}`}, {"POST", "/storage/v1/b?predefinedAcl=private", `{"name":"u",` + uniform + `}`},
	} {
		if code, body := gcpAs(t, s, "", c[0], c[1], c[2]); code != 400 || !strings.Contains(body, "uniform bucket-level access") {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, body)
		}
	}
	doc := must(t, s, "GET", "/storage/v1/b/b?projection=full", "")
	if doc["acl"] != nil || str(mapOf(mapOf(doc["iamConfiguration"])["uniformBucketLevelAccess"])["lockedTime"]) == "" {
		t.Errorf("the bucket: %v", doc)
	}
	if obj := must(t, s, "GET", "/storage/v1/b/b/o/o?projection=full", ""); obj["acl"] != nil {
		t.Errorf("the object: %v", obj)
	}
	put(t, s, "during", "x")
	must(t, s, "PATCH", "/storage/v1/b/b", off)
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 200 {
		t.Errorf("objects regain their saved ACLs: %d", code)
	}
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/during/acl", "")["items"]); got != team {
		t.Errorf("an object made while it was on: %s", got)
	}
	// The team's roles on a bucket that is uniform from the start.
	must(t, s, "POST", "/storage/v1/b", `{"name":"u",`+uniform+`}`)
	must(t, s, "POST", "/upload/storage/v1/b/u/o?uploadType=media&name=o", "x")
	setProject(t, s, `{"role":"roles/viewer","members":["`+nobody+`"]}`)
	if code, body := gcpAs(t, s, nobody, "GET", "/storage/v1/b/u/o/o", ""); code != 200 {
		t.Errorf("a project viewer reads: %d %s", code, body)
	}
	if code, _ := gcpAs(t, s, nobody, "POST", "/upload/storage/v1/b/u/o?uploadType=media&name=p", "x"); code != 403 {
		t.Errorf("a project viewer writes: %d", code)
	}
}

func TestPublicAccessPreventionCoversACLs(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	must(t, s, "POST", up+"o&predefinedAcl=publicRead", "x")
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 200 {
		t.Fatalf("a public object: %d", code)
	}
	must(t, s, "PATCH", "/storage/v1/b/b", `{"iamConfiguration":{"publicAccessPrevention":"enforced"}}`)
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 403 {
		t.Errorf("a public object of such a bucket: %d", code)
	}
	for _, c := range [][3]string{{"POST", "/storage/v1/b/b/o/o/acl", `{"entity":"allUsers","role":"READER"}`}, {"POST", "/storage/v1/b/b/acl", `{"entity":"allAuthenticatedUsers","role":"READER"}`}, {"PATCH", "/storage/v1/b/b?predefinedAcl=publicRead", `{}`}} {
		if code, _ := gcpAs(t, s, "", c[0], c[1], c[2]); code != 412 {
			t.Errorf("%s %s: %d", c[0], c[1], code)
		}
	}
}

// A bucket an older Nimbus made has no policy on record, and the project's
// team had access to it all the same.
func TestABucketFromBeforeHasItsTeamsAccess(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, uniform)
	put(t, s, "o", "x")
	old := func() {
		if err := s.store.Update(s.bucketLink("b"), func(doc map[string]any) error { delete(doc, iamPolicyField); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	old()
	setProject(t, s, `{"role":"roles/viewer","members":["`+nobody+`"]}`)
	if code, body := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 200 {
		t.Errorf("a project viewer: %d %s", code, body)
	}
	policy := must(t, s, "GET", "/storage/v1/b/b/iam", "")
	if !strings.Contains(asJSON(t, policy), "projectViewer:nimbus-local") {
		t.Errorf("its policy: %v", policy)
	}
	if code, _ := gcpAs(t, s, "", "PUT", "/storage/v1/b/b/iam", `{"etag":"`+str(policy["etag"])+`"}`); code != 200 {
		t.Errorf("writing over it with the etag that was read: %d", code)
	}
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 403 {
		t.Errorf("after the grant was taken back: %d", code)
	}
	old()
	must(t, s, "PATCH", "/storage/v1/b/b", `{"labels":{"a":"b"}}`)
	if code, _ := gcpAs(t, s, nobody, "GET", "/storage/v1/b/b/o/o", ""); code != 200 {
		t.Errorf("after an update: %d", code)
	}
}

func TestAnACLInAPatchNeedsTheRightToShare(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	put(t, s, "o", "x")
	setProject(t, s, `{"role":"roles/storage.objectUser","members":["`+nobody+`"]}`)
	const obj = "/storage/v1/b/b/o/o"
	for _, c := range []struct {
		query, body string
		want        int
	}{{"", `{"cacheControl":"no-store"}`, 200}, {"", `{"acl":[]}`, 403}, {"?predefinedAcl=publicRead", ``, 403}} {
		if code, body := gcpAs(t, s, nobody, "PATCH", obj+c.query, c.body); code != c.want {
			t.Errorf("%s %s: %d %s", c.query, c.body, code, body)
		}
	}
	// Restoring an object gives it the bucket's default, unless its own is
	// asked for.
	for query, want := range map[string]bool{"": false, "&copySourceAcl=true": true} {
		gen := str(must(t, s, "POST", up+"r&predefinedAcl=publicRead", "x")["generation"])
		must(t, s, "DELETE", "/storage/v1/b/b/o/r", "")
		must(t, s, "POST", "/storage/v1/b/b/o/r/restore?generation="+gen+query, "")
		if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/r/acl", "")["items"]); strings.Contains(got, "allUsers") != want {
			t.Errorf("restored%s: %s", query, got)
		}
	}
	must(t, s, "POST", up+"m&predefinedAcl=publicRead", "x")
	must(t, s, "POST", "/storage/v1/b/b/o/m/moveTo/o/n", "")
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/n/acl", "")["items"]); !strings.Contains(got, "allUsers") {
		t.Errorf("moved: %s", got)
	}
}

// Each generation of an object has an ACL of its own, and a request that names
// one is judged by that one's.
func TestAnOldGenerationsOwnACLDecides(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, `"versioning":{"enabled":true}`)
	generation := func(name, acl string) string {
		return str(must(t, s, "POST", up+name+acl, "x")["generation"])
	}
	const public = "&predefinedAcl=publicRead"
	secret := generation("o", "")
	open := generation("o", public)
	was := generation("p", public)
	generation("p", "")
	if got := must(t, s, "POST", "/storage/v1/b/b/o/m/moveTo/o/n?sourceGeneration="+generation("m", ""), ""); got["size"] != "1" {
		t.Errorf("moved: %v", got)
	}
	generation("k", "")
	old := generation("k", public)
	generation("k", public)
	must(t, s, "POST", "/storage/v1/b/b/o/k/moveTo/o/k2?sourceGeneration="+old, "")
	setProject(t, s, `{"role":"roles/storage.objectCreator","members":["`+appMember+`"]}`)
	const o = "/storage/v1/b/b/o/"
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", o + "o?alt=media", "", 200}, {"GET", o + "o?alt=media&generation=" + open, "", 200},
		{"GET", o + "o?alt=media&generation=" + secret, "", 403}, {"GET", "/b/o?generation=" + secret, "", 403},
		{"GET", o + "p?alt=media", "", 403}, {"GET", o + "p?alt=media&generation=" + was, "", 200}, {"GET", "/b/p?generation=" + was, "", 200},
		{"POST", o + "o/copyTo/b/b/o/c1?sourceGeneration=" + secret, "{}", 403}, {"POST", o + "p/copyTo/b/b/o/c2?sourceGeneration=" + was, "{}", 200},
		{"POST", o + "o/rewriteTo/b/b/o/c3?sourceGeneration=" + secret, "{}", 403},
		{"POST", o + "c4/compose", `{"sourceObjects":[{"name":"o","generation":"` + secret + `"}]}`, 403},
		{"POST", o + "c5/compose", `{"sourceObjects":[{"name":"o"},{"name":"o","generation":"` + secret + `"}]}`, 403},
		{"POST", o + "c6/compose", `{"sourceObjects":[{"name":"p","generation":"` + was + `"},{"name":"p"}]}`, 403},
		{"POST", o + "c7/compose", `{"sourceObjects":[{"name":"o"},{"name":"p","generation":"` + was + `"}]}`, 200},
		{"POST", o + "c8/compose", `{"sourceObjects":[{"name":"o","generation":` + secret + `}]}`, 403},
	} {
		if code, body := gcpAs(t, s, appMember, c.method, c.path, c.body); code != c.status {
			t.Errorf("%s %s %s: %d, want %d: %s", c.method, c.path, c.body, code, c.status, body)
		}
	}
}
