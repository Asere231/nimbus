package gcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const knServices = "http://europe-west1-run.nimbus.localhost:4703/apis/serving.knative.dev/v1/namespaces/nimbus-local/services"

func kn(t *testing.T, s *Server, method, url, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
	s.waitForStarts()
	return rec.Code, jsonMap(t, rec.Body.String())
}

// What gcloud run deploy sends (592.0.0), with every setting that has a flag.
const knativeDoc = `{"apiVersion":"serving.knative.dev/v1","kind":"Service",
 "metadata":{"name":"web","namespace":"nimbus-local","labels":{"team":"a"},"annotations":{"run.googleapis.com/ingress":"all","run.googleapis.com/minScale":"1",
  "run.googleapis.com/maxScale":"4","run.googleapis.com/description":"d","run.googleapis.com/custom-audiences":"[\"x\"]","run.googleapis.com/client-name":"gcloud","run.googleapis.com/presets":"p","mine":"m"}},
 "spec":{"template":{"metadata":{"labels":{"client.knative.dev/nonce":"abc","tier":"t"},"annotations":{"autoscaling.knative.dev/maxScale":"3","autoscaling.knative.dev/minScale":"1",
   "run.googleapis.com/cpu-throttling":"false","run.googleapis.com/startup-cpu-boost":"true","run.googleapis.com/sessionAffinity":"true","run.googleapis.com/execution-environment":"gen2",
   "run.googleapis.com/scaling-concurrency-target":"0.7","run.googleapis.com/vpc-access-egress":"private-ranges-only","run.googleapis.com/network-interfaces":"[{\"network\":\"n\"}]",
   "run.googleapis.com/container-dependencies":"{\"m\":[\"c\"]}","run.googleapis.com/client-name":"gcloud"}},
  "spec":{"containerConcurrency":20,"timeoutSeconds":60,"serviceAccountName":"a@nimbus-local.iam.gserviceaccount.com",
   "containers":[{"name":"m","image":"nginx:1","ports":[{"name":"http1","containerPort":8080}],"env":[{"name":"A","value":"1"}],"resources":{"limits":{"cpu":"2","memory":"1Gi"}},
     "volumeMounts":[{"name":"v","mountPath":"/v"}],"livenessProbe":{"httpGet":{"path":"/l"}}},{"name":"c","image":"redis:7"}],
   "volumes":[{"name":"v","emptyDir":{"medium":"Memory","sizeLimit":"64Mi"}}]}},
  "traffic":[{"latestRevision":true,"percent":100,"tag":"now"}]}}`

func TestGcloudDeploysThroughKnative(t *testing.T) {
	s, _, _ := runServer(t)
	if code, out := kn(t, s, "POST", knServices+"?dryRun=all", knativeDoc); code != 200 || s.store.Exists("projects/nimbus-local/locations/europe-west1/services/web") {
		t.Errorf("a dry run: %d %v", code, out)
	}
	code, out := kn(t, s, "POST", knServices, knativeDoc)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if ready := mapOf(mapOf(out["status"])["conditions"].([]any)[0]); ready["status"] != "Unknown" || mapOf(out["status"])["observedGeneration"] == mapOf(out["metadata"])["generation"] {
		t.Errorf("a deploy under way reads as over: %v", out["status"])
	}
	// The same service in the Admin API, in the region the host said.
	v2 := must(t, s, "GET", "/v2/projects/nimbus-local/locations/europe-west1/services/web", "")
	tmpl := mapOf(v2["template"])
	for what, got := range map[string][2]any{
		"ingress": {v2["ingress"], ingressAll}, "scaling": {v2["scaling"], jsonMap(t, `{"minInstanceCount":1,"maxInstanceCount":4}`)}, "description": {v2["description"], "d"},
		"audiences": {v2["customAudiences"], []any{"x"}}, "labels": {v2["labels"], jsonMap(t, `{"team":"a"}`)}, "annotations": {v2["annotations"], jsonMap(t, `{"mine":"m"}`)}, "client": {v2["client"], "gcloud"},
		"template scaling": {tmpl["scaling"], jsonMap(t, `{"minInstanceCount":1,"maxInstanceCount":3,"concurrencyUtilization":0.7}`)}, "template labels": {tmpl["labels"], jsonMap(t, `{"tier":"t"}`)},
		"concurrency": {tmpl["maxInstanceRequestConcurrency"], 20.0}, "timeout": {tmpl["timeout"], "60s"}, "account": {tmpl["serviceAccount"], "a@nimbus-local.iam.gserviceaccount.com"},
		"affinity": {tmpl["sessionAffinity"], true}, "environment": {tmpl["executionEnvironment"], "EXECUTION_ENVIRONMENT_GEN2"},
		"vpc":       {tmpl["vpcAccess"], jsonMap(t, `{"egress":"PRIVATE_RANGES_ONLY","networkInterfaces":[{"network":"n"}]}`)},
		"resources": {containersOf(tmpl)[0]["resources"], jsonMap(t, `{"limits":{"cpu":"2","memory":"1Gi"},"cpuIdle":false,"startupCpuBoost":true}`)},
		"depends":   {containersOf(tmpl)[0]["dependsOn"], []any{"c"}}, "volumes": {tmpl["volumes"], jsonMap(t, `{"v":[{"name":"v","emptyDir":{"medium":"MEMORY","sizeLimit":"64Mi"}}]}`)["v"]},
		"annotations of the template": {tmpl["annotations"], nil}, "private": {v2[knativeField], nil},
	} {
		if !reflect.DeepEqual(got[0], got[1]) {
			t.Errorf("%s: %v, want %v", what, got[0], got[1])
		}
	}

	// And back, with nothing lost.
	_, read := kn(t, s, "GET", knServices+"/web", "")
	sent := jsonMap(t, knativeDoc)
	for _, path := range [][]string{{"metadata", "labels"}, {"metadata", "annotations"}, {"spec", "template", "metadata", "labels"}, {"spec", "template", "metadata", "annotations"}, {"spec", "template", "spec"}} {
		a, b := sent, read
		for _, k := range path {
			a, b = mapOf(a[k]), mapOf(b[k])
		}
		for k, v := range a {
			if k == "containers" {
				continue
			}
			if !reflect.DeepEqual(b[k], v) {
				t.Errorf("%v %s: %v, want %v", path, k, b[k], v)
			}
		}
	}
	status := mapOf(read["status"])
	meta := mapOf(read["metadata"])
	traffic := mapOf(status["traffic"].([]any)[0])
	rev := str(status["latestReadyRevisionName"])
	if mapOf(status["conditions"].([]any)[0])["status"] != "True" || status["observedGeneration"] != meta["generation"] || rev == "" || traffic["revisionName"] != rev ||
		traffic["url"] != "http://now---web.run.nimbus.localhost:4703" || mapOf(meta["labels"])["cloud.googleapis.com/location"] != "europe-west1" {
		t.Errorf("read back: %v\n%v", meta, status)
	}
	if spec := mapOf(mapOf(read["spec"])["traffic"].([]any)[0]); spec["revisionName"] != nil || spec["latestRevision"] != true {
		t.Errorf("the traffic asked for: %v", spec)
	}

	// Another region has no such service.
	if code, _ := kn(t, s, "GET", strings.Replace(knServices, "europe-west1", "us-east1", 1)+"/web", ""); code != 404 {
		t.Errorf("another region: %d", code)
	}
	if _, list := kn(t, s, "GET", strings.Replace(knServices, "europe-west1", "us-east1", 1), ""); len(list["items"].([]any)) != 0 {
		t.Errorf("another region lists %v", list["items"])
	}

	// Replaced: a new nonce is a new revision, no change is none, and what is
	// left out is gone.
	replace := func(change func(doc map[string]any)) (int, map[string]any) {
		_, doc := kn(t, s, "GET", knServices+"/web", "")
		change(doc)
		return kn(t, s, "PUT", knServices+"/web", mustJSON(doc))
	}
	if code, out := replace(func(map[string]any) {}); code != 200 || mapOf(out["status"])["latestCreatedRevisionName"] != rev {
		t.Errorf("the same again: %d %v", code, out)
	}
	code, out = replace(func(doc map[string]any) {
		mapOf(mapOf(mapOf(mapOf(doc["spec"])["template"]))["metadata"])["labels"] = map[string]any{"client.knative.dev/nonce": "def"}
		delete(mapOf(mapOf(doc["metadata"])["annotations"]), "run.googleapis.com/maxScale")
	})
	if next := mapOf(out["status"])["latestCreatedRevisionName"]; code != 200 || next == rev || next == nil {
		t.Errorf("a new nonce: %d %v", code, out)
	}
	v2 = must(t, s, "GET", "/v2/projects/nimbus-local/locations/europe-west1/services/web", "")
	if !reflect.DeepEqual(v2["scaling"], jsonMap(t, `{"minInstanceCount":1}`)) || mapOf(v2["template"])["labels"] != nil {
		t.Errorf("what was left out is still there: %v %v", v2["scaling"], mapOf(v2["template"])["labels"])
	}
	if code, out := replace(func(doc map[string]any) { mapOf(doc["metadata"])["resourceVersion"] = "old" }); code != 409 {
		t.Errorf("over a version it has not read: %d %v", code, out)
	}

	revisions := strings.TrimSuffix(knServices, "services") + "revisions"
	_, list := kn(t, s, "GET", revisions+"?labelSelector=serving.knative.dev%2Fservice%3Dweb", "")
	if n := len(list["items"].([]any)); n != 2 {
		t.Errorf("%d revisions", n)
	}
	_, list = kn(t, s, "GET", revisions+"?labelSelector=serving.knative.dev%2Fservice%3Dother", "")
	if n := len(list["items"].([]any)); n != 0 {
		t.Errorf("%d revisions of another service", n)
	}
	_, one := kn(t, s, "GET", revisions+"/"+rev, "")
	if mapOf(mapOf(one["metadata"])["labels"])["client.knative.dev/nonce"] != "abc" || containersOf(mapOf(one["spec"]))[0]["image"] != "nginx:1" {
		t.Errorf("the first revision: %v", one)
	}
	if code, _ := kn(t, s, "DELETE", revisions+"/"+rev, ""); code != 200 {
		t.Errorf("deleting it: %d", code)
	}
	if code, out := kn(t, s, "DELETE", knServices+"/web", ""); code != 200 || out["status"] != "Success" {
		t.Errorf("deleting the service: %d %v", code, out)
	}
	if code, _ := kn(t, s, "DELETE", knServices+"/web", ""); code != 404 {
		t.Errorf("deleting it again: %d", code)
	}
}

func TestKnativeSaysWhyADeployFailed(t *testing.T) {
	s, f, _ := runServer(t)
	f.FailRun = http.ErrServerClosed
	_, _ = kn(t, s, "POST", knServices, knativeDoc)
	_, out := kn(t, s, "GET", knServices+"/web", "")
	status := mapOf(out["status"])
	ready := mapOf(status["conditions"].([]any)[0])
	if ready["status"] != "False" || str(ready["message"]) == "" || status["observedGeneration"] != mapOf(out["metadata"])["generation"] {
		t.Errorf("%v", status)
	}
}

func TestKnativeRefusesWhatItCannotServe(t *testing.T) {
	s, _, _ := runServer(t)
	for _, c := range []struct{ from, to, says string }{
		{`"kind":"Service"`, `"kind":"Route"`, "serving.knative.dev/v1"}, {`"namespace":"nimbus-local"`, `"namespace":"other"`, "project"}, {`ingress":"all"`, `ingress":"some"`, "ingress"},
		{`/minScale":"1"`, `/minScale":"x"`, "whole number"}, {`run.googleapis.com/presets`, `run.googleapis.com/iap-enabled":"true","a`, "Identity-Aware"},
		{`run.googleapis.com/presets`, `run.googleapis.com/binary-authorization":"default","a`, "attests"}, {`"run.googleapis.com/sessionAffinity"`, `"run.googleapis.com/cloudsql-instances":"a:b:c","b"`, "Cloud SQL"},
		{`"run.googleapis.com/sessionAffinity"`, `"run.googleapis.com/secrets":"a:b","b"`, "Secret Manager"}, {`execution-environment":"gen2"`, `execution-environment":"gen3"`, "gen3"},
		{`"emptyDir":{"medium":"Memory","sizeLimit":"64Mi"}`, `"csi":{"driver":"gcsfuse.run.googleapis.com"}`, "FUSE"}, {`"value":"1"`, `"valueFrom":{"secretKeyRef":{"name":"s","key":"1"}}`, "Secret Manager"},
		{`"containerConcurrency":20`, `"nodeSelector":{"run.googleapis.com/accelerator":"nvidia-l4"}`, "GPU"}, {`{\"m\":[\"c\"]}`, `[]`, "JSON map"}, {`[\"x\"]`, `x`, "JSON list"},
	} {
		doc := strings.Replace(knativeDoc, c.from, c.to, 1)
		if doc == knativeDoc {
			t.Fatalf("%s is not in the document", c.from)
		}
		code, out := kn(t, s, "POST", knServices, doc)
		if code != 400 || !strings.Contains(mustJSON(out), c.says) {
			t.Errorf("%s: %d %v, want a 400 about %s", c.to, code, out, c.says)
		}
	}
	if code, _ := kn(t, s, "PUT", knServices+"/other", knativeDoc); code != 400 {
		t.Errorf("two names: %d", code)
	}
	if code, _ := kn(t, s, "PUT", knServices+"/web", knativeDoc); code != 404 {
		t.Errorf("replacing nothing: %d", code)
	}
	if code, _ := kn(t, s, "PATCH", knServices+"/web", knativeDoc); code != 405 {
		t.Errorf("a PATCH: %d", code)
	}
}

func TestLabelSelectors(t *testing.T) {
	labels := map[string]string{"a": "1", "b": "2"}
	for selector, want := range map[string]bool{"": true, "a=1": true, "a==1": true, "a=1,b=2": true, "a=1,b=3": false, "a!=1": false, "c!=1": true, "a": true, "c": false, "!c": true, "!a": false} {
		if labelsMatch(labels, selector) != want {
			t.Errorf("%q: %v", selector, !want)
		}
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// Measured with gcloud 592.0.0: run deploy asks this before the service is
// there, unless it is told who may call it.
func TestPermissionsOnAServiceThatIsNotThereYet(t *testing.T) {
	s := newEnforcingServer(t, "")
	setProject(t, s, `{"role":"roles/run.admin","members":["user:admin@x.com"]}`)
	const ask = `{"permissions":["run.services.setIamPolicy"]}`
	path := "/v1/projects/nimbus-local/locations/us-central1/services/none:"
	for who, want := range map[string]bool{"user:admin@x.com": true, "user:other@x.com": false} {
		if code, body := gcpAs(t, s, who, "POST", path+"testIamPermissions", ask); code != 200 || strings.Contains(body, "setIamPolicy") != want {
			t.Errorf("%s: %d %s", who, code, body)
		}
	}
	if code, _ := gcpAs(t, s, "user:admin@x.com", "GET", path+"getIamPolicy", ""); code != 404 {
		t.Errorf("the policy of nothing: %d", code)
	}
}

// What gcloud reads back is what it wrote, also what no field takes, and
// nothing it did not.
func TestKnativeGivesBackWhatItWasGiven(t *testing.T) {
	s, _, _ := runServer(t)
	doc := `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"web","annotations":{"run.googleapis.com/launch-stage":"BETA"}},
	 "spec":{"template":{"metadata":{"name":"web-one","annotations":{"run.googleapis.com/novel":"n","mine":"m"}},"spec":{"containers":[{"image":"nginx:1","ports":[{"containerPort":8080}]}],"volumes":[{"name":"v","emptyDir":null}]}}}}`
	if code, out := kn(t, s, "POST", knServices, strings.Replace(doc, `"emptyDir":null`, `"emptyDir":{}`, 1)); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	_, out := kn(t, s, "GET", knServices+"/web", "")
	if got := mapOf(mapOf(out["metadata"])["annotations"])["run.googleapis.com/launch-stage"]; got != "BETA" {
		t.Errorf("launch stage %v", got)
	}
	tmpl := mapOf(mapOf(mapOf(out["spec"])["template"])["metadata"])
	if notes := mapOf(tmpl["annotations"]); tmpl["name"] != "web-one" || notes["run.googleapis.com/novel"] != "n" || notes["mine"] != "m" {
		t.Errorf("%v", tmpl)
	}
	traffic := mapOf(mapOf(out["spec"])["traffic"].([]any)[0])
	served := mapOf(mapOf(out["status"])["traffic"].([]any)[0])
	if _, named := traffic["revisionName"]; named || served["revisionName"] != "web-one" {
		t.Errorf("traffic %v, served %v", traffic, served)
	}
	_, rev := kn(t, s, "GET", strings.Replace(knServices, "services", "revisions", 1)+"/web-one", "")
	for _, item := range mapOf(rev["status"])["conditions"].([]any) {
		if c := mapOf(item); c["type"] == "Active" && c["status"] != "True" {
			t.Errorf("a running revision: %v", c)
		} else if _, has := c["message"]; has {
			t.Errorf("a message about nothing: %v", c)
		}
	}
	for _, bad := range []string{`{"metadata":{"annotations":{"autoscaling.knative.dev/minScale":"-1"}},"spec":{"containers":[{"image":"a"}]}}`} {
		if _, _, aerr := templateFromKnative(jsonMap(t, bad)); aerr == nil || !strings.Contains(aerr.Message, "minScale") {
			t.Errorf("%s: %v", bad, aerr)
		}
	}
}

// A write that is refused changes nothing.
func TestARefusedChangeLeavesTheServiceAsItWas(t *testing.T) {
	s, _, _ := runServer(t)
	makeRun(t, s, "nginx:1", "", `"description":"one"`)
	before := must(t, s, "GET", runPath+"/web", "")
	if code, out := kn(t, s, "PATCH", base+runPath+"/web", `{"description":"two","ingress":"SOME"}`); code != 400 {
		t.Errorf("%d %v", code, out)
	}
	if after := must(t, s, "GET", runPath+"/web", ""); !reflect.DeepEqual(before, after) {
		t.Errorf("before %v\nafter  %v", before, after)
	}
}
