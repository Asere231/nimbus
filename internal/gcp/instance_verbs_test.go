package gcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// setLabels, setTags and setMachineType, the instance verbs that were still
// 404 after setMetadata was built.
//
// Measured with gcloud 592.0.0 against a scratch server on 2026-12-10, each
// command run with --log-http.
//
// `gcloud compute instances add-labels web --labels=env=dev` GETs the
// instance, reads `labelFingerprint` off it, and POSTs
//
//	POST .../zones/us-central1-a/instances/web/setLabels
//	{"labelFingerprint": "oHMWIW6kFvY=", "labels": {"env": "dev"}}
//
// answered 404 `Nimbus does not implement the instance verb "setLabels"
// yet`. Google's setLabels reference (docs.cloud.google.com/compute/docs/
// reference/rest/v1/instances/setLabels, read 2026-12-10) gives the body as
// `labels` plus `labelFingerprint`, the fingerprint being "used to prevent
// conflicts": "Provide the latest fingerprint value when making a request to
// add or change labels."
//
// `add-tags` was WORSE than a 404 and never reached the server at all:
// gcloud crashed client-side with `AttributeError: 'NoneType' object has no
// attribute 'items'`, because it reads `instance.tags.items` off the GET and
// Nimbus's instance body carried NO `tags` object whatsoever. Google's
// Instance resource declares `"tags": {"items": [string], "fingerprint":
// string}`, with the fingerprint "used for optimistic locking": "You must
// always provide an up-to-date fingerprint hash in order to update or change
// tags." So the verb needs the field to exist before it can be called.
//
// `set-machine-type` POSTs
//
//	POST .../zones/us-central1-a/instances/web/setMachineType
//	{"machineType": "http://.../zones/us-central1-a/machineTypes/e2-small"}
//
// -- a full URL and NO fingerprint, the one verb of the three that carries
// none. Google's reference describes it as changing "the machine type for a
// stopped instance", and states no precondition error, so the refusal below
// is Nimbus's.

func labelsOf(t *testing.T, s *Server) (string, map[string]string) {
	t.Helper()
	inst := must(t, s, "GET", zonePath+"/instances/web", "")
	out := map[string]string{}
	raw, _ := inst["labels"].(map[string]any)
	for k, v := range raw {
		out[k] = str(v)
	}
	return str(inst["labelFingerprint"]), out
}

func tagsOf(t *testing.T, s *Server) (string, []string) {
	t.Helper()
	inst := must(t, s, "GET", zonePath+"/instances/web", "")
	tags, ok := inst["tags"].(map[string]any)
	if !ok {
		t.Fatalf("the instance carries no tags object at all, which is what crashed gcloud: %v", inst)
	}
	var items []string
	list, _ := tags["items"].([]any)
	for _, it := range list {
		items = append(items, str(it))
	}
	return str(tags["fingerprint"]), items
}

func jsonBody(doc map[string]any) string {
	raw, _ := json.Marshal(doc)
	return string(raw)
}

// An instance ALWAYS carries tags, with a fingerprint, even with none set.
// gcloud reads `instance.tags.items` before it sends anything, so an absent
// object is not a missing field -- it is a client crash.
func TestAnInstanceAlwaysCarriesTagsAndLabelFingerprints(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)

	// The fixture sends tags and a label, so it cannot show the case that
	// crashed gcloud. A SECOND instance declaring neither is the one that
	// can: an absent tags object is not a missing field, it is a client
	// crash before any request is sent.
	if strings.Contains(bareInstanceBody, `"tags"`) || strings.Contains(bareInstanceBody, `"labels"`) {
		t.Fatalf("bareInstanceBody declares tags or labels, so this test would prove nothing")
	}
	must(t, s, "POST", zonePath+"/instances", bareInstanceBody)
	inst := must(t, s, "GET", zonePath+"/instances/bare", "")

	tags, ok := inst["tags"].(map[string]any)
	if !ok {
		t.Fatalf("an instance created with no tags carries no tags object, which is what crashed gcloud: %v", inst)
	}
	if str(tags["fingerprint"]) == "" {
		t.Errorf("tags.fingerprint is empty; gcloud sends it back on every setTags")
	}
	if items, _ := tags["items"].([]any); len(items) != 0 {
		t.Errorf("a bare instance has tags %v, want an empty list", items)
	}
	if str(inst["labelFingerprint"]) == "" {
		t.Errorf("labelFingerprint is empty on an instance with no labels")
	}

	// And the fixture's own tags and labels are untouched by all this.
	if fp, items := tagsOf(t, s); fp == "" || len(items) != 2 {
		t.Errorf("the fixture instance's tags = %v (fingerprint %q), want the two it was created with", items, fp)
	}
}

func TestSetLabelsReplacesTheLabels(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	must(t, s, "POST", zonePath+"/instances/web/setLabels", jsonBody(map[string]any{
		"labelFingerprint": firstReturn(labelsOf(t, s)),
		"labels":           map[string]string{"env": "dev", "team": "a"},
	}))

	fp, got := labelsOf(t, s)
	op := must(t, s, "POST", zonePath+"/instances/web/setLabels", jsonBody(map[string]any{
		"labelFingerprint": fp,
		"labels":           map[string]string{"env": "prod"},
	}))
	if op["status"] != "DONE" || op["operationType"] != "setLabels" {
		t.Errorf("operation = %v, want a DONE setLabels", op)
	}
	if len(got) != 2 || got["env"] != "dev" || got["team"] != "a" {
		t.Errorf("labels after the first setLabels = %v", got)
	}

	// REPLACED, not merged: the label the second request left out is gone.
	fp2, after := labelsOf(t, s)
	if len(after) != 1 || after["env"] != "prod" {
		t.Errorf("labels = %v, want exactly {env: prod}", after)
	}
	if fp2 == "" || fp2 == fp {
		t.Errorf("the label fingerprint did not change: %q then %q", fp, fp2)
	}
	if again, _ := labelsOf(t, s); again != fp2 {
		t.Errorf("the label fingerprint changed between reads: %q then %q", fp2, again)
	}
}

func TestSetTagsReplacesTheTags(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	fp, _ := tagsOf(t, s)

	op := must(t, s, "POST", zonePath+"/instances/web/setTags", jsonBody(map[string]any{
		"fingerprint": fp,
		"items":       []string{"webserver", "ssh"},
	}))
	if op["status"] != "DONE" || op["operationType"] != "setTags" {
		t.Errorf("operation = %v, want a DONE setTags", op)
	}
	fp2, items := tagsOf(t, s)
	if len(items) != 2 || items[0] != "webserver" || items[1] != "ssh" {
		t.Errorf("tags = %v, want [webserver ssh] in the order sent", items)
	}
	if fp2 == "" || fp2 == fp {
		t.Errorf("the tag fingerprint did not change: %q then %q", fp, fp2)
	}

	must(t, s, "POST", zonePath+"/instances/web/setTags", jsonBody(map[string]any{
		"fingerprint": fp2,
		"items":       []string{"ssh"},
	}))
	if _, items := tagsOf(t, s); len(items) != 1 || items[0] != "ssh" {
		t.Errorf("tags = %v, want exactly [ssh]", items)
	}
}

// Both fingerprinted verbs refuse a stale or missing fingerprint, which is
// what Google means by optimistic locking: "You must always provide an
// up-to-date fingerprint hash in order to update or change tags."
func TestSetLabelsAndSetTagsRefuseAStaleOrMissingFingerprint(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)

	staleLabels, _ := labelsOf(t, s)
	staleTags, _ := tagsOf(t, s)
	must(t, s, "POST", zonePath+"/instances/web/setLabels", jsonBody(map[string]any{
		"labelFingerprint": staleLabels, "labels": map[string]string{"env": "dev"}}))
	must(t, s, "POST", zonePath+"/instances/web/setTags", jsonBody(map[string]any{
		"fingerprint": staleTags, "items": []string{"webserver"}}))

	cases := []struct {
		verb, field, stale string
		payload            any
	}{
		{"setLabels", "labelFingerprint", staleLabels, map[string]string{"env": "intruder"}},
		{"setTags", "fingerprint", staleTags, []string{"intruder"}},
	}
	for _, tc := range cases {
		for name, fp := range map[string]string{"stale": tc.stale, "missing": ""} {
			doc := map[string]any{}
			if tc.verb == "setLabels" {
				doc["labels"] = tc.payload
			} else {
				doc["items"] = tc.payload
			}
			if fp != "" {
				doc[tc.field] = fp
			}
			rec, got := call(t, s, "POST", zonePath+"/instances/web/"+tc.verb, jsonBody(doc))
			if rec.Code != 412 {
				t.Errorf("%s with a %s fingerprint: status %d, want 412: %s", tc.verb, name, rec.Code, rec.Body)
				continue
			}
			if !strings.Contains(rec.Body.String(), "conditionNotMet") {
				t.Errorf("%s with a %s fingerprint: reason is not conditionNotMet: %v", tc.verb, name, got)
			}
		}
	}

	// Nothing a refused call asked for was applied.
	if _, labels := labelsOf(t, s); labels["env"] != "dev" {
		t.Errorf("a refused setLabels changed the labels: %v", labels)
	}
	if _, items := tagsOf(t, s); len(items) != 1 || items[0] != "webserver" {
		t.Errorf("a refused setTags changed the tags: %v", items)
	}
}

// setMachineType carries NO fingerprint and is the one verb with a state
// precondition: Google's reference describes it as changing the machine type
// "for a stopped instance", so a RUNNING one is refused.
func TestSetMachineTypeNeedsAStoppedInstance(t *testing.T) {
	s, _ := instanceServer(t)
	runInstance(t, s)
	small := base + "/compute/v1/projects/nimbus-local/zones/us-central1-a/machineTypes/e2-small"

	rec, doc := call(t, s, "POST", zonePath+"/instances/web/setMachineType",
		jsonBody(map[string]any{"machineType": small}))
	if rec.Code != 400 {
		t.Fatalf("setMachineType on a RUNNING instance = %d, want 400: %s", rec.Code, rec.Body)
	}
	if !strings.Contains(strings.ToLower(rec.Body.String()), "stop") {
		t.Errorf("the refusal does not say the instance must be stopped: %v", doc)
	}
	inst := must(t, s, "GET", zonePath+"/instances/web", "")
	if !strings.HasSuffix(str(inst["machineType"]), "/e2-micro") {
		t.Errorf("a refused setMachineType changed the machine type: %v", inst["machineType"])
	}

	// Stopped, it applies, and the answer is a DONE operation.
	must(t, s, "POST", zonePath+"/instances/web/stop", "")
	waitForInstanceStatus(t, s, "web", "TERMINATED")
	op := must(t, s, "POST", zonePath+"/instances/web/setMachineType",
		jsonBody(map[string]any{"machineType": small}))
	if op["status"] != "DONE" || op["operationType"] != "setMachineType" {
		t.Errorf("operation = %v, want a DONE setMachineType", op)
	}
	if got := str(must(t, s, "GET", zonePath+"/instances/web", "")["machineType"]); got != small {
		t.Errorf("machineType = %q, want %q echoed back verbatim", got, small)
	}
}

// A verb on an instance that does not exist is a 404 about the INSTANCE, not
// about an unimplemented verb -- the same distinction setMetadata needed.
func TestTheNewVerbsOnAMissingInstanceAre404(t *testing.T) {
	s, _ := instanceServer(t)
	makeInstanceNetwork(t, s)
	for _, verb := range []string{"setLabels", "setTags", "setMachineType"} {
		rec, _ := call(t, s, "POST", zonePath+"/instances/nope/"+verb, jsonBody(map[string]any{}))
		if rec.Code != 404 {
			t.Errorf("%s on a missing instance = %d, want 404: %s", verb, rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "does not implement") {
			t.Errorf("%s reported a missing instance as an unimplemented verb: %s", verb, rec.Body)
		}
	}
}

func firstReturn(fp string, _ map[string]string) string { return fp }

// bareInstanceBody declares no tags and no labels, which is what the google
// provider sends for an instance that has neither -- and the case that
// crashed gcloud, since it reads instance.tags.items off the GET.
const bareInstanceBody = `{
 "disks": [
  {
   "autoDelete": true,
   "boot": true,
   "initializeParams": {"sourceImage": "projects/debian-cloud/global/images/debian-12"},
   "mode": "READ_WRITE"
  }
 ],
 "machineType": "projects/nimbus-local/zones/us-central1-a/machineTypes/e2-micro",
 "name": "bare",
 "networkInterfaces": [
  {"network": "projects/nimbus-local/global/networks/vpc-measure",
   "subnetwork": "projects/nimbus-local/regions/us-central1/subnetworks/subnet-measure"}
 ]
}`
