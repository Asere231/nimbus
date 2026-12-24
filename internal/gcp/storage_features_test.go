package gcp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

// --- copies -----------------------------------------------------------------

func TestCopies(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	must(t, s, "POST", "/storage/v1/b", `{"name":"to","storageClass":"NEARLINE"}`)
	const from = "/storage/v1/b/b/o/dir%2Fa"
	first := str(put(t, s, "dir%2Fa", "first")["generation"])
	must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":true}}`)
	put(t, s, "dir%2Fa", "second")
	must(t, s, "PATCH", from+"?predefinedAcl=publicRead", `{"contentType":"text/plain","metadata":{"k":"v"},"temporaryHold":true,"customTime":"2020-01-01T00:00:00Z"}`)

	got := must(t, s, "POST", from+"/rewriteTo/b/to/o/x%2Fy", "")
	doc := mapOf(got["resource"])
	if got["kind"] != "storage#rewriteResponse" || got["done"] != true || got["objectSize"] != "6" || got["totalBytesRewritten"] != "6" || got["rewriteToken"] != nil {
		t.Errorf("the answer: %v", got)
	}
	if doc["name"] != "x/y" || doc["bucket"] != "to" || doc["contentType"] != "text/plain" || mapOf(doc["metadata"])["k"] != "v" || doc["storageClass"] != "NEARLINE" || doc["temporaryHold"] != nil || doc["customTime"] == nil {
		t.Errorf("the copy: %v", doc)
	}
	if list := entries(must(t, s, "GET", "/storage/v1/b/to/o/x%2Fy/acl", "")["items"]); strings.Contains(list, "allUsers") {
		t.Errorf("the source's ACL came along: %s", list)
	}
	doc = must(t, s, "POST", from+"/copyTo/b/b/o/c?destinationPredefinedAcl=publicRead&sourceGeneration="+first, `{"contentType":"a/b"}`)
	if doc["kind"] != "storage#object" || doc["contentType"] != "a/b" || doc["metadata"] != nil || content(t, s, "c") != "first" {
		t.Errorf("described by the request: %v, %q", doc, content(t, s, "c"))
	}
	if list := entries(must(t, s, "GET", "/storage/v1/b/b/o/c/acl", "")["items"]); !strings.Contains(list, "allUsers=READER") {
		t.Errorf("destinationPredefinedAcl: %s", list)
	}
	must(t, s, "PATCH", from, `{"contexts":{"custom":{"team":{"value":"x"}}}}`)
	for query, want := range map[string]bool{"": true, "?dropContextGroups=custom": false} {
		if doc := must(t, s, "POST", from+"/copyTo/b/b/o/ctx"+query, `{"contentType":"a/b"}`); (doc["contexts"] != nil) != want {
			t.Errorf("contexts%s: %v", query, doc["contexts"])
		}
	}
	put(t, s, "p", "12")
	must(t, s, "POST", "/storage/v1/b/b/o/q/compose", `{"sourceObjects":[{"name":"p"},{"name":"p"}]}`)
	if doc := must(t, s, "POST", "/storage/v1/b/b/o/q/copyTo/b/b/o/r", ""); doc["componentCount"] != 2.0 || doc["md5Hash"] != nil {
		t.Errorf("a copy of a composed object: %v", doc)
	}
	// An object onto itself is a new generation of it.
	before := must(t, s, "GET", "/storage/v1/b/b/o/p", "")["generation"]
	must(t, s, "POST", "/storage/v1/b/b/o/p/rewriteTo/b/b/o/p", `{"storageClass":"ARCHIVE"}`)
	if doc := must(t, s, "GET", "/storage/v1/b/b/o/p", ""); doc["storageClass"] != "ARCHIVE" || doc["generation"] == before {
		t.Errorf("onto itself: %v", doc)
	}
	for _, c := range []struct {
		path string
		want int
	}{
		{"/storage/v1/b/b/o/none/copyTo/b/b/o/z", 404}, {"/storage/v1/b/b/o/p/copyTo/b/none/o/z", 404}, {"/storage/v1/b/b/o/p/copyTo/b/b/o/c?ifGenerationMatch=0", 412},
		{"/storage/v1/b/b/o/p/copyTo/b/b/o/z?ifSourceGenerationMatch=1", 412}, {"/storage/v1/b/b/o/p/copyTo/b/b/o/z?ifSourceGenerationMatch=x", 400},
		{"/storage/v1/b/b/o/p/copyTo/b/b/o/z?destinationPredefinedAcl=x", 400}, {"/storage/v1/b/b/o/p/copyTo/b/b/o/", 400},
	} {
		if code, body := gcpAs(t, s, "", "POST", c.path, ""); code != c.want {
			t.Errorf("%s: %d %s", c.path, code, body)
		}
	}
	if code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b/b/o/p/copyTo/b/b/o/z", "{"); code != 400 {
		t.Errorf("a body that cannot be read: %d", code)
	}

	must(t, s, "PATCH", "/storage/v1/b/b/o/c", `{"metadata":{"m":"1"}}`)
	doc = must(t, s, "POST", "/storage/v1/b/b/o/c/moveTo/o/moved%2Fc", "")
	if doc["name"] != "moved/c" || mapOf(doc["metadata"])["m"] != "1" || content(t, s, "moved%2Fc") != "first" || content(t, s, "c") != "404" {
		t.Errorf("moved: %v", doc)
	}
}

func TestACopyNeedsBothEnds(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, uniform)
	must(t, s, "POST", "/storage/v1/b", `{"name":"to",`+uniform+`}`)
	put(t, s, "a", "x")
	reader, writer := `{"role":"roles/storage.objectViewer","members":["`+appMember+`"]}`, `{"role":"roles/storage.objectCreator","members":["`+appMember+`"]}`
	copied := func() int {
		code, _ := gcpAs(t, s, appMember, "POST", "/storage/v1/b/b/o/a/rewriteTo/b/to/o/a", "")
		return code
	}
	on := func(b, binding string) {
		must(t, s, "PUT", "/storage/v1/b/"+b+"/iam", `{"bindings":[`+binding+`]}`)
	}
	on("b", reader)
	if copied() != 403 {
		t.Error("copied into a bucket it may not write")
	}
	on("to", writer)
	if code := copied(); code != 200 {
		t.Errorf("with both: %d", code)
	}
	if copied() != 403 {
		t.Error("overwrote without storage.objects.delete")
	}
	on("b", writer)
	on("to", strings.Replace(writer, "objectCreator", "objectAdmin", 1))
	if copied() != 403 {
		t.Error("copied what it may not read")
	}
	on("b", strings.Replace(writer, "objectCreator", "objectUser", 1))
	if code, body := gcpAs(t, s, appMember, "POST", "/storage/v1/b/b/o/a/moveTo/o/b", ""); code != 200 {
		t.Errorf("moving: %d %s", code, body)
	}
}

func TestCustomTimeOnlyRises(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	put(t, s, "a", "x")
	for _, c := range []struct {
		value string
		want  int
	}{{`"soon"`, 400}, {`"2020-01-02T00:00:00Z"`, 200}, {`"2020-01-01T00:00:00Z"`, 400}, {`null`, 400}, {`"2020-01-03T00:00:00Z"`, 200}} {
		if code, body := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b/o/a", `{"customTime":`+c.value+`}`); code != c.want {
			t.Errorf("%s: %d %s", c.value, code, body)
		}
	}
	if doc := must(t, s, "PUT", "/storage/v1/b/b/o/a", `{}`); doc["customTime"] != "2020-01-03T00:00:00Z" {
		t.Errorf("after a PUT: %v", doc["customTime"])
	}
}

// --- lifecycle --------------------------------------------------------------

func TestLifecycleConditions(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	version := func(gen, fields string) storedObject {
		var meta map[string]any
		if err := json.Unmarshal([]byte(`{"name":"logs/a.txt","generation":"`+gen+`","size":"100","storageClass":"STANDARD","timeCreated":"2022-01-10T10:00:00Z"`+fields+`}`), &meta); err != nil {
			t.Fatal(err)
		}
		return storedObject{meta: meta}
	}
	const custom = `,"customTime":"2020-05-16T10:00:00Z"`
	const gone = `,"timeDeleted":"2020-07-08T15:00:00Z"`
	for _, c := range []struct {
		when, fields, now string
		want              bool
	}{
		{`{"age":10}`, "", "2022-01-20T10:00:00Z", true}, {`{"age":10}`, "", "2022-01-20T09:59:59Z", false}, {`{"age":10}`, gone, "2022-01-20T10:00:00Z", true},
		{`{"age":0}`, "", "2022-01-10T23:59:59Z", false}, {`{"age":0}`, "", "2022-01-11T00:00:00Z", true},
		{`{"createdBefore":"2022-01-11"}`, "", "2022-02-01T00:00:00Z", true}, {`{"createdBefore":"2022-01-10"}`, "", "2022-02-01T00:00:00Z", false},
		{`{"customTimeBefore":"2020-05-17"}`, custom, "2022-02-01T00:00:00Z", true}, {`{"customTimeBefore":"2020-05-16"}`, custom, "2022-02-01T00:00:00Z", false}, {`{"customTimeBefore":"2030-05-16"}`, "", "2022-02-01T00:00:00Z", false},
		{`{"daysSinceCustomTime":10}`, custom, "2020-05-26T10:00:00Z", true}, {`{"daysSinceCustomTime":10}`, custom, "2020-05-26T09:00:00Z", false}, {`{"daysSinceCustomTime":0}`, "", "2022-02-01T00:00:00Z", false},
		{`{"daysSinceNoncurrentTime":10}`, gone, "2020-07-18T15:00:00Z", true}, {`{"daysSinceNoncurrentTime":10}`, gone, "2020-07-18T14:00:00Z", false}, {`{"daysSinceNoncurrentTime":0}`, "", "2030-01-01T00:00:00Z", false},
		{`{"noncurrentTimeBefore":"2020-07-09"}`, gone, "2022-02-01T00:00:00Z", true}, {`{"noncurrentTimeBefore":"2020-07-08"}`, gone, "2022-02-01T00:00:00Z", false}, {`{"noncurrentTimeBefore":"2030-07-08"}`, "", "2022-02-01T00:00:00Z", false},
		{`{"isLive":true}`, "", "2022-02-01T00:00:00Z", true}, {`{"isLive":true}`, gone, "2022-02-01T00:00:00Z", false}, {`{"isLive":false}`, gone, "2022-02-01T00:00:00Z", true}, {`{"isLive":false}`, "", "2022-02-01T00:00:00Z", false},
		{`{"matchesPrefix":["x","logs/"]}`, "", "2022-02-01T00:00:00Z", true}, {`{"matchesPrefix":["logs/*"]}`, "", "2022-02-01T00:00:00Z", false},
		{`{"matchesSuffix":[".txt"]}`, "", "2022-02-01T00:00:00Z", true}, {`{"matchesSuffix":[".jpg"]}`, "", "2022-02-01T00:00:00Z", false},
		{`{"matchesStorageClass":["STANDARD"]}`, "", "2022-02-01T00:00:00Z", true}, {`{"matchesStorageClass":["ARCHIVE"]}`, "", "2022-02-01T00:00:00Z", false},
		{`{"sizeAboveBytes":99}`, "", "2022-02-01T00:00:00Z", true}, {`{"sizeAboveBytes":100}`, "", "2022-02-01T00:00:00Z", false}, {`{"sizeBelowBytes":"101"}`, "", "2022-02-01T00:00:00Z", true}, {`{"sizeBelowBytes":"100"}`, "", "2022-02-01T00:00:00Z", false},
		// Every condition of a rule.
		{`{"age":1,"matchesSuffix":[".jpg"]}`, "", "2022-02-01T00:00:00Z", false},
	} {
		var when map[string]any
		_ = json.Unmarshal([]byte(c.when), &when)
		o := version("5", c.fields)
		if got := (lifecycleRule{when: when}).matches(o.meta, []storedObject{o}, at(c.now)); got != c.want {
			t.Errorf("%s of %q at %s: %v", c.when, c.fields, c.now, got)
		}
	}
	gens := []storedObject{version("1", gone), version("2", gone+`,"softDeleteTime":"2020-07-08T15:00:00Z"`), version("3", gone), version("4", "")}
	for i, newer := range map[int]int{0: 2, 2: 1, 3: 0} {
		for n := 0; n < 4; n++ {
			rule := lifecycleRule{when: map[string]any{"numNewerVersions": float64(n)}}
			if got := rule.matches(gens[i].meta, gens, time.Now()); got != (newer >= n) {
				t.Errorf("numNewerVersions %d of version %d: %v", n, i, got)
			}
		}
	}
}

func TestLifecycleActs(t *testing.T) {
	s := newTestServer(t)
	rule := func(action, when string) string {
		return `{"action":` + action + `,"condition":` + when + `}`
	}
	const remove = `{"type":"Delete"}`
	class := func(c string) string { return `{"type":"SetStorageClass","storageClass":"` + c + `"}` }
	rules := func(all ...string) {
		must(t, s, "PATCH", "/storage/v1/b/b", `{"lifecycle":{"rule":[`+strings.Join(all, ",")+`]}}`)
	}
	bucket(t, s, "")
	for _, name := range []string{"tmp%2Fa", "tmp%2Fheld", "keep", "cold", "both"} {
		put(t, s, name, "x")
	}
	must(t, s, "PATCH", "/storage/v1/b/b/o/tmp%2Fheld", `{"temporaryHold":true}`)
	before := must(t, s, "GET", "/storage/v1/b/b/o/cold", "")
	rules(rule(remove, `{"age":3,"matchesPrefix":["tmp/","both"]}`),
		rule(class("COLDLINE"), `{"age":3,"matchesPrefix":["cold","both"]}`), rule(class("NEARLINE"), `{"age":3,"matchesPrefix":["cold"]}`),
		rule(`{"type":"AbortIncompleteMultipartUpload"}`, `{"age":1}`))
	s.sweepLifecycle(time.Now().Add(2 * day))
	if content(t, s, "tmp%2Fa") != "x" {
		t.Fatal("acted before the time")
	}
	s.sweepLifecycle(time.Now().Add(3*day + time.Minute))
	for name, want := range map[string]string{"tmp%2Fa": "404", "tmp%2Fheld": "x", "keep": "x", "both": "404", "cold": "x"} {
		if got := content(t, s, name); got != want {
			t.Errorf("%s is %q", name, got)
		}
	}
	after := must(t, s, "GET", "/storage/v1/b/b/o/cold", "")
	if after["storageClass"] != "COLDLINE" || after["updated"] == before["updated"] || after["generation"] != before["generation"] {
		t.Errorf("the colder class wins: %v", after)
	}
	if n := len(s.objects.generations("b", true)); n != 2 {
		t.Errorf("deleted by a rule and soft-deleted: %d", n)
	}
	// A rule only moves an object down.
	rules(rule(class("STANDARD"), `{"age":0}`), rule(class("NEARLINE"), `{"age":0}`))
	s.sweepLifecycle(time.Now().Add(3 * day))
	if got := must(t, s, "GET", "/storage/v1/b/b/o/cold", "")["storageClass"]; got != "COLDLINE" {
		t.Errorf("moved up to %v", got)
	}
	// Released, it goes at the next sweep.
	must(t, s, "PATCH", "/storage/v1/b/b/o/tmp%2Fheld", `{"temporaryHold":false}`)
	rules(rule(remove, `{"age":3,"matchesPrefix":["tmp/"]}`))
	s.sweepLifecycle(time.Now().Add(4 * day))
	if content(t, s, "tmp%2Fheld") != "404" {
		t.Error("the released object is still there")
	}

	// Versions: deleting the live one archives it, and the rest go.
	must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":true}}`)
	for _, body := range []string{"1", "2", "3", "4"} {
		put(t, s, "v", body)
	}
	versions := func() (n int) {
		for _, m := range s.objects.generations("b", false) {
			if m["name"] == "v" {
				n++
			}
		}
		return n
	}
	rules(rule(remove, `{"numNewerVersions":2,"matchesPrefix":["v"]}`))
	s.sweepLifecycle(time.Now())
	if versions() != 2 || content(t, s, "v") != "4" {
		t.Errorf("%d versions are left, and the live one is %q", versions(), content(t, s, "v"))
	}
	rules(rule(remove, `{"isLive":true,"matchesPrefix":["v"]}`))
	s.sweepLifecycle(time.Now())
	if versions() != 2 || content(t, s, "v") != "404" {
		t.Errorf("deleting the live version: %d left, live %q", versions(), content(t, s, "v"))
	}
	rules()
	if doc := must(t, s, "GET", "/storage/v1/b/b", ""); doc["lifecycle"] != nil {
		t.Errorf("no rules read as %v", doc["lifecycle"])
	}
}

func TestLifecycleThatMeansNothingIsRefused(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	many := make([]string, 1001)
	for i := range many {
		many[i] = fmt.Sprintf(`"p%d"`, i)
	}
	const remove = `"action":{"type":"Delete"}`
	for _, bad := range []string{
		`{` + remove + `}`, `{` + remove + `,"condition":{}}`, `{"action":{"type":"Remove"},"condition":{"age":1}}`, `{"action":{"type":"SetStorageClass"},"condition":{"age":1}}`,
		`{"action":{"type":"SetStorageClass","storageClass":"FAST"},"condition":{"age":1}}`, `{` + remove + `,"condition":{"older":1}}`, `{` + remove + `,"condition":{"age":-1}}`, `{` + remove + `,"condition":{"age":"x"}}`,
		`{` + remove + `,"condition":{"createdBefore":"soon"}}`, `{` + remove + `,"condition":{"isLive":"yes"}}`, `{` + remove + `,"condition":{"matchesPrefix":[]}}`, `{` + remove + `,"condition":{"matchesPrefix":["a","a"]}}`,
		`{` + remove + `,"condition":{"matchesStorageClass":["FAST"]}}`, `{"action":{"type":"AbortIncompleteMultipartUpload"},"condition":{"isLive":true}}`,
		`{` + remove + `,"condition":{"matchesPrefix":[` + strings.Join(many, ",") + `]}}`,
		strings.TrimSuffix(strings.Repeat(`{`+remove+`,"condition":{"age":1}},`, 101), ","),
	} {
		if code, body := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{"lifecycle":{"rule":[`+bad+`]}}`); code != 400 {
			t.Errorf("%.120s: %d %s", bad, code, body)
		}
	}
	if code, _ := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{"lifecycle":{"rule":"x"}}`); code != 400 {
		t.Errorf("a rule that is no list: %d", code)
	}
	if code, _ := gcpAs(t, s, "", "PATCH", "/storage/v1/b/b", `{"autoclass":{"enabled":true},"lifecycle":{"rule":[{"action":{"type":"SetStorageClass","storageClass":"NEARLINE"},"condition":{"age":1}}]}}`); code != 400 {
		t.Errorf("with Autoclass: %d", code)
	}
}

// --- notifications ----------------------------------------------------------

func TestNotifications(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	const project = "/v1/projects/nimbus-local"
	const topic = `"topic":"//pubsub.googleapis.com/projects/nimbus-local/topics/`
	const configs = "/storage/v1/b/b/notificationConfigs"
	for _, name := range []string{"all", "some"} {
		must(t, s, "PUT", project+"/topics/"+name, `{}`)
		must(t, s, "PUT", project+"/subscriptions/"+name, `{"topic":"projects/nimbus-local/topics/`+name+`"}`)
	}
	made := must(t, s, "POST", configs, `{`+topic+`all","payload_format":"JSON_API_V1","custom_attributes":{"mine":"1","bucketId":"no"}}`)
	must(t, s, "POST", configs, `{`+topic+`some","payload_format":"NONE","event_types":["OBJECT_DELETE"],"object_name_prefix":"logs/"}`)
	if made["kind"] != "storage#notification" || made["id"] != "1" || !strings.HasSuffix(str(made["selfLink"]), configs+"/1") {
		t.Errorf("made: %v", made)
	}
	type event struct {
		attrs map[string]any
		data  string
	}
	pull := func(sub string) []event {
		var out []event
		got, _ := must(t, s, "POST", project+"/subscriptions/"+sub+":pull", `{"maxMessages":100}`)["receivedMessages"].([]any)
		var ids []string
		for _, raw := range got {
			m := mapOf(mapOf(raw)["message"])
			data, _ := base64.StdEncoding.DecodeString(str(m["data"]))
			out = append(out, event{mapOf(m["attributes"]), string(data)})
			ids = append(ids, `"`+str(mapOf(raw)["ackId"])+`"`)
		}
		if len(ids) > 0 {
			must(t, s, "POST", project+"/subscriptions/"+sub+":acknowledge", `{"ackIds":[`+strings.Join(ids, ",")+`]}`)
		}
		return out
	}
	kinds := func(events []event) string {
		var out []string
		for _, e := range events {
			out = append(out, strings.TrimPrefix(str(e.attrs["eventType"]), "OBJECT_"))
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	one := str(put(t, s, "logs%2Fa", "x")["generation"])
	got := pull("all")
	if kinds(got) != "FINALIZE" || got[0].attrs["objectId"] != "logs/a" || got[0].attrs["bucketId"] != "b" || got[0].attrs["objectGeneration"] != one || got[0].attrs["mine"] != "1" ||
		got[0].attrs["notificationConfig"] != "projects/_/buckets/b/notificationConfigs/1" || got[0].attrs["payloadFormat"] != "JSON_API_V1" || got[0].attrs["overwroteGeneration"] != nil {
		t.Fatalf("an upload: %v", got)
	}
	var doc map[string]any
	if json.Unmarshal([]byte(got[0].data), &doc) != nil || doc["name"] != "logs/a" || doc["acl"] != nil || doc[objectOwner] != nil {
		t.Errorf("the payload: %s", got[0].data)
	}
	two := str(put(t, s, "logs%2Fa", "y")["generation"])
	for _, e := range pull("all") {
		switch e.attrs["eventType"] {
		case eventFinalize:
			if e.attrs["overwroteGeneration"] != one {
				t.Errorf("replaced: %v", e.attrs)
			}
		case eventDelete:
			if e.attrs["overwrittenByGeneration"] != two || e.attrs["objectGeneration"] != one || !strings.Contains(e.data, "timeDeleted") {
				t.Errorf("replaced: %v %s", e.attrs, e.data)
			}
		default:
			t.Errorf("replaced: %v", e.attrs)
		}
	}
	if got := pull("some"); len(got) != 1 || got[0].data != "" || got[0].attrs["payloadFormat"] != "NONE" {
		t.Errorf("the other rule: %v", got)
	}
	for _, c := range []struct {
		do   func()
		want string
	}{
		{func() { must(t, s, "PATCH", "/storage/v1/b/b/o/logs%2Fa", `{"contentType":"a/b"}`) }, "METADATA_UPDATE"},
		{func() { must(t, s, "POST", "/storage/v1/b/b/o/c/compose", `{"sourceObjects":[{"name":"logs/a"}]}`) }, "FINALIZE"},
		{func() { must(t, s, "POST", "/storage/v1/b/b/o/c/rewriteTo/b/b/o/d", "") }, "FINALIZE"},
		{func() { must(t, s, "DELETE", "/storage/v1/b/b/o/d", "") }, "DELETE"},
		{func() { must(t, s, "POST", "/storage/v1/b/b/o/logs%2Fa/restore?generation="+one, "") }, "DELETE FINALIZE"},
		{func() { gcpAs(t, s, "", "POST", up+"c&ifGenerationMatch=0", "x") }, ""},
		{func() { gcpAs(t, s, "", "DELETE", "/storage/v1/b/b/o/none", "") }, ""},
		{func() { must(t, s, "PATCH", "/storage/v1/b/b", `{"versioning":{"enabled":true}}`) }, ""},
		{func() { put(t, s, "c", "2") }, "ARCHIVE FINALIZE"},
		{func() { must(t, s, "DELETE", "/storage/v1/b/b/o/c", "") }, "ARCHIVE"},
		{func() {
			must(t, s, "DELETE", "/storage/v1/b/b/o/c?generation="+str(s.objects.generations("b", false)[0]["generation"]), "")
		}, "DELETE"},
		{func() {
			must(t, s, "PATCH", "/storage/v1/b/b", `{"lifecycle":{"rule":[{"action":{"type":"Delete"},"condition":{"matchesPrefix":["c"]}}]}}`)
			s.sweepLifecycle(time.Now())
		}, "DELETE"},
	} {
		c.do()
		if got := kinds(pull("all")); got != c.want {
			t.Errorf("want %q, got %q", c.want, got)
		}
	}
	if got := kinds(pull("some")); got != "DELETE" {
		t.Errorf("the other rule, afterwards: %q", got)
	}

	for _, bad := range []string{
		`{"payload_format":"NONE"}`, `{"topic":"nimbus-local/topics/all","payload_format":"NONE"}`, `{"topic":"//pubsub.googleapis.com/projects/other/topics/all","payload_format":"NONE"}`,
		`{` + topic + `all"}`, `{` + topic + `all","payload_format":"XML"}`, `{` + topic + `all","payload_format":"NONE","event_types":["OBJECT_READ"]}`, `{`,
		`{` + topic + `all","payload_format":"NONE","custom_attributes":{"1":"","2":"","3":"","4":"","5":"","6":"","7":"","8":"","9":"","10":"","11":""}}`,
	} {
		if code, body := gcpAs(t, s, "", "POST", configs, bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	if code, _ := gcpAs(t, s, "", "POST", configs, `{`+topic+`none","payload_format":"NONE"}`); code != 404 {
		t.Errorf("a topic that is not there: %d", code)
	}
	if doc := must(t, s, "GET", configs, ""); len(doc["items"].([]any)) != 2 {
		t.Errorf("the list: %v", doc)
	}
	if doc := must(t, s, "GET", configs+"/2", ""); doc["object_name_prefix"] != "logs/" {
		t.Errorf("one of them: %v", doc)
	}
	must(t, s, "DELETE", configs+"/1", "")
	must(t, s, "GET", configs+"/2", "")
	for _, method := range []string{"GET", "DELETE"} {
		if code, _ := gcpAs(t, s, "", method, configs+"/1", ""); code != 404 {
			t.Errorf("%s after deleting it: %d", method, code)
		}
	}
	if doc := must(t, s, "POST", configs, `{`+topic+`all","payload_format":"NONE","event_types":["OBJECT_FINALIZE"]}`); doc["id"] != "3" {
		t.Errorf("a number is not used again: %v", doc["id"])
	}
	for i := 0; i < 9; i++ {
		must(t, s, "POST", configs, `{`+topic+`all","payload_format":"NONE","event_types":["OBJECT_FINALIZE"]}`)
	}
	if code, _ := gcpAs(t, s, "", "POST", configs, `{`+topic+`all","payload_format":"NONE"}`); code != 400 {
		t.Errorf("an eleventh for one event: %d", code)
	}
	if doc := must(t, s, "GET", "/storage/v1/b/b", ""); doc[notificationsField] != nil {
		t.Error("the bucket shows its rules")
	}
}

func TestANotificationNeedsTheTopicsConsent(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	const project = "/v1/projects/nimbus-local"
	must(t, s, "PUT", project+"/topics/t", `{}`)
	must(t, s, "PUT", project+"/subscriptions/s", `{"topic":"projects/nimbus-local/topics/t"}`)
	agent := str(must(t, s, "GET", "/storage/v1/projects/nimbus-local/serviceAccount", "")["email_address"])
	add := func() int {
		code, _ := gcpAs(t, s, "", "POST", "/storage/v1/b/b/notificationConfigs", `{"topic":"//pubsub.googleapis.com/projects/nimbus-local/topics/t","payload_format":"NONE"}`)
		return code
	}
	if code := add(); code != 403 {
		t.Errorf("without it: %d", code)
	}
	must(t, s, "POST", project+"/topics/t:setIamPolicy", `{"policy":{"bindings":[{"role":"roles/pubsub.publisher","members":["serviceAccount:`+agent+`"]}]}}`)
	if code := add(); code != 200 {
		t.Errorf("with it: %d", code)
	}
	pulled := func() int {
		got, _ := must(t, s, "POST", project+"/subscriptions/s:pull", `{"maxMessages":10}`)["receivedMessages"].([]any)
		return len(got)
	}
	put(t, s, "a", "x")
	if n := pulled(); n != 1 {
		t.Errorf("published %d", n)
	}
	must(t, s, "POST", project+"/topics/t:setIamPolicy", `{"policy":{}}`)
	put(t, s, "c", "x")
	if n := pulled(); n != 0 {
		t.Errorf("after it was taken back: %d", n)
	}
}

// --- the XML API ------------------------------------------------------------

// web is a request to an object's own address, as a browser makes it.
func web(t *testing.T, s *Server, method, target, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	return rec
}

func TestAPublicObjectsAddress(t *testing.T) {
	s := newEnforcingServer(t, "")
	bucket(t, s, "")
	put(t, s, "private", "x")
	must(t, s, "POST", up+"dir%2Fpublic&predefinedAcl=publicRead", "hello")
	if rec := web(t, s, "GET", "/b/dir/public", ""); rec.Code != 200 || rec.Body.String() != "hello" {
		t.Errorf("a public object: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "GET", "/b/dir/public", "", "Range", "bytes=1-2"); rec.Code != 206 || rec.Body.String() != "el" {
		t.Errorf("a range of it: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "GET", "/b/dir/public?response-content-disposition=attachment&response-content-type=a/b&v=1", ""); rec.Header().Get("Content-Disposition") != "attachment" || rec.Header().Get("Content-Type") != "a/b" {
		t.Errorf("the headers asked for: %v", rec.Header())
	}
	for _, c := range []struct {
		method, path, code string
		status             int
	}{
		{"GET", "/b/private", "AccessDenied", 403}, {"PUT", "/b/new", "AccessDenied", 403}, {"DELETE", "/b/dir/public", "AccessDenied", 403}, {"GET", "/b/none", "AccessDenied", 403},
		{"GET", "/b/dir/public?acl", "NotImplemented", 400}, {"GET", "/b/", "NotImplemented", 400}, {"PATCH", "/b/dir/public", "MethodNotAllowed", 405},
	} {
		rec := web(t, s, c.method, c.path, "")
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), "<Code>"+c.code+"</Code>") {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if rec := web(t, s, "HEAD", "/b/private", ""); rec.Code != 403 || rec.Body.Len() != 0 {
		t.Errorf("a HEAD refused: %d %q", rec.Code, rec.Body)
	}
	if rec := web(t, s, "GET", "/nobucket/x", ""); !strings.Contains(rec.Body.String(), "{") {
		t.Errorf("no bucket, so no XML API: %s", rec.Body)
	}
	// With a token it is whoever the token says.
	setProject(t, s, `{"role":"roles/storage.objectAdmin","members":["`+appMember+`"]}`)
	auth := "Bearer " + appMember
	rec := web(t, s, "PUT", "/b/new%2Fone", "data", "Authorization", auth, "Content-Type", "text/plain", "x-goog-meta-k", "v", "Cache-Control", "no-store",
		"x-goog-storage-class", "NEARLINE", "x-goog-acl", "public-read", "x-goog-custom-time", "2020-01-01T00:00:00Z", "Content-MD5", "jXd/OF09/siBXSD3SWAm3A==")
	if rec.Code != 200 || rec.Header().Get("X-Goog-Generation") == "" || !strings.HasPrefix(rec.Header().Get("ETag"), `"`) {
		t.Fatalf("a PUT: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
	doc := must(t, s, "GET", "/storage/v1/b/b/o/new%2Fone?projection=full", "")
	if doc["contentType"] != "text/plain" || mapOf(doc["metadata"])["k"] != "v" || doc["cacheControl"] != "no-store" || doc["storageClass"] != "NEARLINE" || doc["customTime"] == nil || !strings.Contains(entries(doc["acl"]), "allUsers=READER") {
		t.Errorf("what it made: %v", doc)
	}
	gen := str(doc["generation"])
	for _, c := range []struct {
		status  int
		headers []string
	}{
		{412, []string{"x-goog-if-generation-match", "0"}}, {412, []string{"x-goog-if-generation-match", gen, "x-goog-if-metageneration-match", "9"}}, {400, []string{"x-goog-if-generation-match", "x"}},
		{400, []string{"Content-MD5", "AAAA"}}, {400, []string{"x-goog-hash", "crc32c=AAAA"}}, {400, []string{"x-goog-acl", "everybody"}}, {400, []string{"x-goog-content-length-range", "5,10"}}, {400, []string{"x-goog-content-length-range", "0,3"}},
		{400, []string{"x-goog-content-length-range", "x"}}, {400, []string{"x-goog-copy-source", "b/private"}}, {400, []string{"x-goog-object-lock-mode", "GOVERNANCE", "x-goog-object-lock-retain-until-date", "2120-01-01T00:00:00Z"}},
		{200, []string{"x-goog-content-length-range", "0,4"}},
	} {
		if rec := web(t, s, "PUT", "/b/new%2Fone", "data", append(c.headers, "Authorization", auth)...); rec.Code != c.status {
			t.Errorf("%v: %d %s", c.headers, rec.Code, rec.Body)
		}
	}
	if rec := web(t, s, "PUT", "/b/new%2Fone?tagging", "x", "Authorization", auth); rec.Code != 400 {
		t.Errorf("a PUT of something else: %d", rec.Code)
	}
	if rec := web(t, s, "PUT", "/b/new%2Fone?partnumber=1", "x", "Authorization", auth); rec.Code != 400 {
		t.Errorf("a PUT with a parameter nobody knows: %d", rec.Code)
	}
	if rec := web(t, s, "DELETE", "/b/new%2Fone", "", "Authorization", auth); rec.Code != 204 {
		t.Errorf("a DELETE: %d", rec.Code)
	}
	if rec := web(t, s, "DELETE", "/b/new%2Fone", "", "Authorization", auth); rec.Code != 404 || !strings.Contains(rec.Body.String(), "NoSuchKey") {
		t.Errorf("a second one: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "POST", "/b/form", "", "Authorization", auth); rec.Code != 400 {
		t.Errorf("a form upload: %d", rec.Code)
	}
	if rec := web(t, s, "POST", "/b/r", "", "Authorization", auth, "x-goog-resumable", "start", "Content-Type", "a/b"); rec.Code != 201 {
		t.Errorf("beginning a resumable upload: %d", rec.Code)
	} else if at := strings.TrimPrefix(rec.Header().Get("Location"), "http://example.com"); !strings.HasPrefix(at, "/b/r?upload_id=") {
		t.Errorf("its address: %s", at)
	} else if rec := web(t, s, "PUT", at, "bytes"); rec.Code != 200 || rec.Body.Len() != 0 || rec.Header().Get("X-Goog-Generation") == "" || content(t, s, "r") != "bytes" {
		t.Errorf("sending it: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "POST", "/b/r", "", "Authorization", auth, "x-goog-resumable", "start", "x-goog-if-generation-match", "0"); rec.Code != 412 {
		t.Errorf("beginning one that must only create: %d", rec.Code)
	}
	etag := web(t, s, "GET", "/b/dir/public", "").Header().Get("ETag")
	if rec := web(t, s, "GET", "/b/dir/public", "", "If-None-Match", etag); rec.Code != 304 || rec.Body.Len() != 0 {
		t.Errorf("not changed: %d", rec.Code)
	}
}

// signV2 signs the older way.
func signV2(t *testing.T, kf keyFile, method, contentType, extension, path string, expires time.Time) string {
	t.Helper()
	block, _ := pem.Decode([]byte(kf.PrivateKey))
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	at := fmt.Sprint(expires.Unix())
	sum := sha256.Sum256([]byte(strings.Join([]string{method, "", contentType, at, extension + path}, "\n")))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return path + "?" + url.Values{"GoogleAccessId": {kf.ClientEmail}, "Expires": {at}, "Signature": {base64.StdEncoding.EncodeToString(sig)}}.Encode()
}

func TestSignedWrites(t *testing.T) {
	s := newEnforcingServerWithKey(t)
	bucket(t, s, "")
	put(t, s, "old", "x")
	kf := makeKey(t, s, "signer")
	host := "host:b.storage.googleapis.com"
	sign := func(object, method string, hdrs ...string) string {
		return "/b/" + object + "?" + signGOOG4WithHeaders(t, kf, "b", object, method, time.Now(), 600, nil, append(hdrs, host)).Encode()
	}
	// The signer must hold the permission itself.
	if rec := web(t, s, "PUT", sign("n", "PUT"), "x"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "storage.objects.create") {
		t.Errorf("a signer with no role: %d %s", rec.Code, rec.Body)
	}
	setProject(t, s, `{"role":"roles/storage.objectCreator","members":["serviceAccount:`+kf.ClientEmail+`"]}`)
	if rec := web(t, s, "PUT", sign("n", "PUT"), "made"); rec.Code != 200 || content(t, s, "n") != "made" {
		t.Errorf("a signed PUT: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "PUT", sign("old", "PUT"), "y"); rec.Code != 403 || content(t, s, "old") != "x" {
		t.Errorf("replacing without storage.objects.delete: %d", rec.Code)
	}
	if got := entries(must(t, s, "GET", "/storage/v1/b/b/o/n/acl", "")["items"]); !strings.Contains(got, "user-"+kf.ClientEmail+"=OWNER") {
		t.Errorf("the signer owns what the URL made: %s", got)
	}
	setProject(t, s, `{"role":"roles/storage.objectAdmin","members":["serviceAccount:`+kf.ClientEmail+`"]}`)
	// A URL for one method is not one for another.
	for _, method := range []string{"GET", "DELETE", "PUT", "HEAD"} {
		for _, used := range []string{"GET", "DELETE", "PUT"} {
			if used == method {
				continue
			}
			if rec := web(t, s, used, sign("old", method), "z"); rec.Code != 403 {
				t.Errorf("signed for %s and used for %s: %d", method, used, rec.Code)
			}
		}
	}
	if content(t, s, "old") != "x" {
		t.Error("one of them wrote")
	}
	// A header that is not signed could change what the URL may do.
	if rec := web(t, s, "PUT", sign("p", "PUT"), "z", "x-goog-acl", "public-read"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "x-goog-acl") {
		t.Errorf("an x-goog- header nobody signed: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "PUT", sign("p", "PUT", "x-goog-acl:public-read"), "z", "x-goog-acl", "public-read"); rec.Code != 200 {
		t.Errorf("one that is: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "PUT", sign("p", "PUT", "x-goog-acl:public-read"), "z", "x-goog-acl", "private"); rec.Code != 403 {
		t.Errorf("with another value: %d", rec.Code)
	}
	if rec := web(t, s, "POST", sign("r", "POST", "x-goog-resumable:start"), "", "x-goog-resumable", "start"); rec.Code != 201 {
		t.Errorf("a signed resumable upload: %d %s", rec.Code, rec.Body)
	} else if rec := web(t, s, "PUT", strings.TrimPrefix(rec.Header().Get("Location"), "http://example.com"), "abc"); rec.Code != 200 || content(t, s, "r") != "abc" {
		t.Errorf("its bytes: %d", rec.Code)
	}
	if rec := web(t, s, "DELETE", sign("old", "DELETE"), ""); rec.Code != 204 || content(t, s, "old") != "404" {
		t.Errorf("a signed DELETE: %d", rec.Code)
	}

	// A signed hash of the body is part of what was signed.
	const hash = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if rec := web(t, s, "PUT", sign("h", "PUT"), "abc", "x-goog-content-sha256", hash); rec.Code != 403 {
		t.Errorf("a body hash nobody signed: %d", rec.Code)
	}
	if rec := web(t, s, "GET", strings.Replace(sign("n", "GET"), "/b/", "/nobucket/", 1), ""); rec.Code != 403 {
		t.Errorf("a URL that does not verify, for no bucket: %d", rec.Code)
	}

	// The older signature.
	soon := time.Now().Add(time.Minute)
	if rec := web(t, s, "GET", signV2(t, kf, "GET", "", "", "/b/n", soon), ""); rec.Code != 200 || rec.Body.String() != "made" {
		t.Errorf("a V2 URL: %d %s", rec.Code, rec.Body)
	}
	if rec := web(t, s, "PUT", signV2(t, kf, "PUT", "text/plain", "x-goog-meta-a:1\n", "/b/v2", soon), "v2", "Content-Type", "text/plain", "x-goog-meta-a", "1"); rec.Code != 200 {
		t.Errorf("a V2 PUT: %d %s", rec.Code, rec.Body)
	}
	for name, at := range map[string]string{
		"another method": signV2(t, kf, "PUT", "", "", "/b/n", soon), "too late": signV2(t, kf, "GET", "", "", "/b/n", time.Now().Add(-time.Minute)),
		"another object": strings.Replace(signV2(t, kf, "GET", "", "", "/b/n", soon), "/b/n", "/b/v2", 1),
		"no time":        "/b/n?GoogleAccessId=" + url.QueryEscape(kf.ClientEmail) + "&Expires=x&Signature=AAAA", "no signature at all": "/b/n?GoogleAccessId=" + url.QueryEscape(kf.ClientEmail) + "&Expires=99999999999&Signature=%21",
		"no such account": "/b/n?GoogleAccessId=x@example.com&Expires=99999999999&Signature=AAAA",
	} {
		if rec := web(t, s, "GET", at, ""); rec.Code != 403 {
			t.Errorf("a V2 URL with %s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// A client library signs for the host it was given and the bucket in the path.
func TestAURLSignedForAnotherAddress(t *testing.T) {
	s, kf := signedServer(t)
	for _, host := range []string{"storage.googleapis.com", "localhost:4703"} {
		q := signGOOG4WithHeaders(t, kf, "demo", "demo/hello.txt", "GET", time.Now(), 600, nil, []string{"host:" + host})
		r := httptest.NewRequest("GET", "/demo/hello.txt?"+q.Encode(), nil)
		r.Host = "localhost:4703"
		rec := httptest.NewRecorder()
		if s.ServeHTTP(rec, r); rec.Code != 200 {
			t.Errorf("signed for %s: %d %s", host, rec.Code, rec.Body)
		}
	}
	q := signGOOG4WithHeaders(t, kf, "demo", "demo/hello.txt", "GET", time.Now(), 600, nil, []string{"host:evil.example.com"})
	if rec := web(t, s, "GET", "/demo/hello.txt?"+q.Encode(), ""); rec.Code != 403 {
		t.Errorf("signed for another host: %d", rec.Code)
	}
}

func TestCORS(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, `"cors":[{"origin":["https://a.example"],"method":["GET","PUT"],"responseHeader":["Content-Type","X-Mine"],"maxAgeSeconds":60},{"origin":["*"],"method":["HEAD"]}]`)
	put(t, s, "o", "x")
	allow := func(rec *httptest.ResponseRecorder) string { return rec.Header().Get("Access-Control-Allow-Origin") }
	// The JSON API allows everybody, whatever the bucket says.
	rec := web(t, s, "OPTIONS", up+"o", "", "Origin", "https://z.example", "Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "x-a, x-b")
	if h := rec.Header(); rec.Code != 200 || allow(rec) != "https://z.example" || h.Get("Access-Control-Allow-Headers") != "x-a, x-b" || !strings.Contains(h.Get("Access-Control-Allow-Methods"), "PATCH") || h.Get("Access-Control-Max-Age") != "3600" {
		t.Errorf("a JSON preflight: %d %v", rec.Code, rec.Header())
	}
	if rec := web(t, s, "GET", "/storage/v1/b/b/o/o", "", "Origin", "https://z.example"); rec.Code != 200 || allow(rec) != "https://z.example" {
		t.Errorf("a JSON GET: %d %v", rec.Code, rec.Header())
	}
	if rec := web(t, s, "GET", "/storage/v1/b/b/o/o", ""); allow(rec) != "" {
		t.Error("CORS headers on a request that is not one")
	}
	// The XML API follows the bucket.
	for _, c := range []struct{ origin, method, headers, want string }{
		{"https://a.example", "PUT", "x-mine", "https://a.example"}, {"https://a.example", "PUT", "x-other", ""}, {"https://a.example", "DELETE", "", ""},
		{"https://z.example", "GET", "", ""}, {"https://z.example", "HEAD", "", "https://z.example"}, {"", "GET", "", ""},
	} {
		rec := web(t, s, "OPTIONS", "/b/o", "", "Origin", c.origin, "Access-Control-Request-Method", c.method, "Access-Control-Request-Headers", c.headers)
		if rec.Code != 200 || allow(rec) != c.want {
			t.Errorf("a preflight of %+v: %d %v", c, rec.Code, rec.Header())
		}
		if c.want == "https://a.example" && (rec.Header().Get("Access-Control-Max-Age") != "60" || rec.Header().Get("Access-Control-Allow-Methods") != "GET, PUT" || rec.Header().Get("Access-Control-Allow-Headers") != "Content-Type, X-Mine") {
			t.Errorf("its headers: %v", rec.Header())
		}
	}
	if rec := web(t, s, "GET", "/b/o", "", "Origin", "https://a.example"); rec.Body.String() != "x" || allow(rec) != "https://a.example" || rec.Header().Get("Access-Control-Expose-Headers") != "Content-Type, X-Mine" {
		t.Errorf("a GET: %v", rec.Header())
	}
	if rec := web(t, s, "GET", "/b/o", "", "Origin", "https://z.example"); rec.Code != http.StatusOK || allow(rec) != "" {
		t.Errorf("a GET from elsewhere: %d %v", rec.Code, rec.Header())
	}
}

func TestANotificationsTopicMayBeItsPlainName(t *testing.T) {
	s := newTestServer(t)
	bucket(t, s, "")
	must(t, s, "PUT", "/v1/projects/nimbus-local/topics/t", "{}")
	const name = "projects/nimbus-local/topics/t"
	for _, sent := range []string{name, "//pubsub.googleapis.com/" + name} {
		made := must(t, s, "POST", "/storage/v1/b/b/notificationConfigs", `{"topic":"`+sent+`","payload_format":"NONE"}`)
		if made["topic"] != "//pubsub.googleapis.com/"+name {
			t.Errorf("%s: %v", sent, made)
		}
	}
	put(t, s, "o", "x")
	if n := s.messages.depth(name); n != 0 {
		t.Errorf("a topic that keeps nothing holds %d", n)
	}
}
