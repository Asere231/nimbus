package gcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

// The checked table: the permission every request asks for, and which of the
// bundled roles Google gives each permission to. The sources and the day they
// were read are in testdata/iam_checked.json. No test can notice Google
// changing a page; what these notice is Nimbus moving away from what was read.

type checkedGCP struct {
	Read       string
	Divergence struct {
		Why         string
		Permissions map[string][]string // permission -> roles Nimbus also gives it to
	}
	Requests []struct {
		Request  string
		Body     map[string]any
		Resource string
		// Permission is null where Google asks for none.
		Permission *string
		Also       [][2]string // further {permission, resource} pairs
	}
	Permissions []struct {
		Permission string
		Roles      []string // of the bundled ones
	}
}

func readCheckedGCP(t *testing.T) checkedGCP {
	t.Helper()
	raw, err := os.ReadFile("testdata/iam_checked.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc checkedGCP
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Read == "" || len(doc.Requests) == 0 || len(doc.Permissions) == 0 || doc.Divergence.Why == "" {
		t.Fatal("the checked table is empty, undated or diverges with no reason")
	}
	return doc
}

func TestEveryRequestAsksForThePermissionGoogleNames(t *testing.T) {
	doc := readCheckedGCP(t)
	s := newEnforcingServer(t, "")
	known := map[string]bool{}
	for _, p := range doc.Permissions {
		known[p.Permission] = true
	}
	for _, c := range doc.Requests {
		method, path, _ := strings.Cut(c.Request, " ")
		body, _ := json.Marshal(c.Body)
		r := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		parts := pathParts(r.URL.Path)
		permission, resource := permissionFor(r, parts)
		if c.Permission == nil {
			if permission != noPermission && !strings.HasSuffix(permission, ".testIamPermissions") {
				t.Errorf("%s asks for %s, and Google asks for nothing", c.Request, permission)
			}
			continue
		}
		if permission != *c.Permission || resource != c.Resource {
			t.Errorf("%s asks for %s on %q, Google names %s on %q",
				c.Request, permission, resource, *c.Permission, c.Resource)
		}
		if !known[permission] {
			t.Errorf("%s has no row of its own in the table", permission)
		}
		var also [][2]string
		for _, need := range s.alsoNeeds(r, parts) {
			also = append(also, [2]string{need.Action, need.Resource})
		}
		if !reflect.DeepEqual(also, c.Also) {
			t.Errorf("%s also needs %v, Google names %v", c.Request, also, c.Also)
		}
	}
}

func TestEveryRoleHoldsWhatGoogleGivesIt(t *testing.T) {
	doc := readCheckedGCP(t)
	for _, row := range doc.Permissions {
		google := map[string]bool{}
		for _, role := range row.Roles {
			google[role] = true
		}
		diverges := map[string]bool{}
		for _, role := range doc.Divergence.Permissions[row.Permission] {
			diverges[role] = true
		}
		for role := range gcpRoles {
			got, want := roleGrants(role, row.Permission), google[role]
			if diverges[role] {
				if want || !got {
					t.Errorf("%s on %s is declared a divergence and is not one", role, row.Permission)
				}
				continue
			}
			if got != want {
				t.Errorf("%s grants %s: %v, Google says %v", role, row.Permission, got, want)
			}
		}
	}
}

// --- what was wrong, through the front door -------------------------------

func gcpAs(t *testing.T, s *Server, member, method, path, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if member != "" {
		r.Header.Set("Authorization", "Bearer "+member)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

// Storage Object Creator adds objects and never replaces one, by any of the
// ways an object is written.
func TestAnObjectCreatorCannotOverwrite(t *testing.T) {
	s := newEnforcingServer(t, "")
	if code, body := gcpAs(t, s, "", http.MethodPost, "/storage/v1/b", `{"name":"drop"}`); code != 200 {
		t.Fatalf("creating the bucket: %d %s", code, body)
	}
	setBinding(t, s, "roles/storage.objectCreator", appMember)
	const media = "/upload/storage/v1/b/drop/o?uploadType=media&name="
	if code, body := gcpAs(t, s, appMember, http.MethodPost, media+"a", "first"); code != 200 {
		t.Fatalf("adding an object: %d %s", code, body)
	}
	for name, try := range map[string]func() (int, string){
		"media": func() (int, string) { return gcpAs(t, s, appMember, http.MethodPost, media+"a", "second") },
		"resumable": func() (int, string) {
			return gcpAs(t, s, appMember, http.MethodPost, "/upload/storage/v1/b/drop/o?uploadType=resumable", `{"name":"a"}`)
		},
		// The name is only in the body.
		"multipart": func() (int, string) {
			body := "--x\r\nContent-Type: application/json\r\n\r\n{\"name\":\"a\"}\r\n--x\r\nContent-Type: text/plain\r\n\r\nsecond\r\n--x--\r\n"
			r := httptest.NewRequest(http.MethodPost, "/upload/storage/v1/b/drop/o?uploadType=multipart", strings.NewReader(body))
			r.Header.Set("Content-Type", "multipart/related; boundary=x")
			r.Header.Set("Authorization", "Bearer "+appMember)
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, r)
			return rec.Code, rec.Body.String()
		},
	} {
		if code, body := try(); code != 403 || !strings.Contains(body, "storage.objects.delete") {
			t.Errorf("overwriting by %s answered %d %s, want 403 naming storage.objects.delete", name, code, body)
		}
	}
	if _, body := gcpAs(t, s, "", http.MethodGet, "/storage/v1/b/drop/o/a?alt=media", ""); body != "first" {
		t.Errorf("the object now holds %q", body)
	}
	// With delete as well, it replaces.
	setBinding(t, s, "roles/storage.objectAdmin", appMember)
	if code, body := gcpAs(t, s, appMember, http.MethodPost, media+"a", "second"); code != 200 {
		t.Errorf("an object admin could not overwrite: %d %s", code, body)
	}
}

// Composing reads its sources, so it needs to be allowed to.
func TestComposingNeedsToReadTheSources(t *testing.T) {
	s := newEnforcingServer(t, "")
	gcpAs(t, s, "", http.MethodPost, "/storage/v1/b", `{"name":"c"}`)
	gcpAs(t, s, "", http.MethodPost, "/upload/storage/v1/b/c/o?uploadType=media&name=secret", "secret")
	const compose = `{"sourceObjects":[{"name":"secret"}]}`
	setBinding(t, s, "roles/storage.objectCreator", appMember)
	if code, body := gcpAs(t, s, appMember, http.MethodPost, "/storage/v1/b/c/o/copy/compose", compose); code != 403 || !strings.Contains(body, "storage.objects.get") {
		t.Errorf("a creator composed from an object it cannot read: %d %s", code, body)
	}
	setBinding(t, s, "roles/storage.objectAdmin", appMember)
	if code, body := gcpAs(t, s, appMember, http.MethodPost, "/storage/v1/b/c/o/copy/compose", compose); code != 200 {
		t.Errorf("an object admin could not compose: %d %s", code, body)
	}
}

// A subscription needs its topic's leave as well as the project's.
func TestSubscribingNeedsTheTopicToo(t *testing.T) {
	s := newEnforcingServer(t, "")
	gcpAs(t, s, "", http.MethodPut, "/v1/projects/nimbus-local/topics/t", `{}`)
	setBinding(t, s, "roles/pubsub.admin", appMember)
	const sub = "/v1/projects/nimbus-local/subscriptions/s"
	if code, body := gcpAs(t, s, appMember, http.MethodPut, sub, `{"topic":"projects/nimbus-local/topics/t"}`); code != 200 {
		t.Fatalf("an admin could not subscribe: %d %s", code, body)
	}
	if code, body := gcpAs(t, s, appMember, http.MethodPost, sub+":pull", `{"maxMessages":1}`); code != 200 {
		t.Errorf("an admin could not pull: %d %s", code, body)
	}
}

// Listing projects answers what the caller may see, and is never refused.
func TestListingProjectsIsFiltered(t *testing.T) {
	s := newEnforcingServer(t, "")
	if code, body := gcpAs(t, s, appMember, http.MethodGet, "/v1/projects", ""); code != 200 || strings.Contains(body, "nimbus-local") {
		t.Errorf("a member with nothing got %d %s", code, body)
	}
	setBinding(t, s, "roles/compute.viewer", appMember)
	if code, body := gcpAs(t, s, appMember, http.MethodGet, "/v1/projects", ""); code != 200 || !strings.Contains(body, "nimbus-local") {
		t.Errorf("a member who may get the project got %d %s", code, body)
	}
}
