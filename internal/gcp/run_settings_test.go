package gcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func jsonMap(t *testing.T, doc string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return m
}

func TestATemplateIsCheckedAsCloudRunDoes(t *testing.T) {
	s := newTestServer(t)
	one := func(c string) string { return `{"containers":[{"image":"a"` + c + `}]}` }
	two := func(a, b, rest string) string {
		return `{"containers":[{"name":"m","image":"a","ports":[{"containerPort":80}]` + a + `},{"name":"n","image":"b"` + b + `}]` + rest + `}`
	}
	limits := func(cpu, memory string) string {
		return one(`,"resources":{"limits":{"cpu":"` + cpu + `","memory":"` + memory + `"}}`)
	}
	with := func(rest string) string { return `{"containers":[{"image":"a"}],` + rest + `}` }
	for _, c := range []struct{ doc, says string }{ // says "" is accepted
		{one(``), ""},
		{`{}`, "must name a container image"},
		{`{"containers":[{"image":""}]}`, "must name a container image"},
		{limits("1", "4Gi"), ""}, {limits("1000m", "128Mi"), ""}, {limits("1", "4097Mi"), "memory"}, {limits("1", "127Mi"), "memory"},
		{limits("2", "8Gi"), ""}, {limits("2", "9Gi"), "memory"}, {limits("4", "2Gi"), ""}, {limits("4", "1Gi"), "memory"}, {limits("4", "17Gi"), "memory"},
		{limits("6", "4Gi"), ""}, {limits("6", "3Gi"), "memory"}, {limits("6", "25Gi"), "memory"}, {limits("8", "32Gi"), ""}, {limits("8", "33Gi"), "memory"}, {limits("8", "1Gi"), "memory"},
		{limits("0.08", "512Mi"), ""}, {limits("0.4", "513Mi"), "memory"}, {limits("0.5", "1Gi"), ""}, {limits("0.9", "1025Mi"), "memory"},
		{limits("0.07", "512Mi"), "cpu"}, {limits("1.5", "512Mi"), "cpu"}, {limits("3", "4Gi"), "cpu"}, {limits("16", "32Gi"), "cpu"}, {limits("x", "1Gi"), "cpu"}, {limits("1", "1Zi"), "memory"},
		{one(`,"resources":{"limits":{"nvidia.com/gpu":"1"}}`), "GPU"}, {one(`,"resources":{"limits":{"disk":"1"}}`), "disk"},
		{one(`,"resources":{"limits":{"cpu":"0.5"},"cpuIdle":false}`), "cpuIdle"},
		{`{"containers":[{"image":"a","resources":{"limits":{"cpu":"0.5"}}}],"maxInstanceRequestConcurrency":2}`, "concurrency > 1"},
		{`{"containers":[{"image":"a","resources":{"limits":{"cpu":"0.5"}}}],"executionEnvironment":"EXECUTION_ENVIRONMENT_GEN2"}`, "first generation"},
		{`{"containers":[{"image":"a","resources":{"limits":{"memory":"256Mi"}}}],"executionEnvironment":"EXECUTION_ENVIRONMENT_GEN2"}`, "512 MiB"},
		{with(`"maxInstanceRequestConcurrency":1000`), ""}, {with(`"maxInstanceRequestConcurrency":1001`), "1000"}, {with(`"maxInstanceRequestConcurrency":-1`), "1000"},
		{with(`"timeout":"3600s"`), ""}, {with(`"timeout":"3601s"`), "timeout"}, {with(`"timeout":"0s"`), "timeout"}, {with(`"timeout":"5m"`), "timeout"},
		{with(`"scaling":{"minInstanceCount":8}`), ""}, {with(`"scaling":{"minInstanceCount":9}`), "at most 8"}, {with(`"scaling":{"minInstanceCount":3,"maxInstanceCount":2}`), "more than"},
		{with(`"scaling":{"maxInstanceCount":1.5}`), "whole"}, {with(`"scaling":{"concurrencyUtilization":0.95}`), ""}, {with(`"scaling":{"concurrencyUtilization":0.96}`), "0.95"},
		{with(`"scaling":{"cpuUtilization":0.05}`), "0.1"}, {with(`"scaling":{"cpuUtilization":0,"concurrencyUtilization":0}`), "both"}, {with(`"scaling":{"cpuUtilization":0}`), ""},
		{with(`"nodeSelector":{"accelerator":"nvidia-l4"}`), "GPU"}, {with(`"serviceMesh":{"mesh":"m"}`), "mesh"},
		{with(`"labels":{"run.googleapis.com/a":"b"}`), "namespace"}, {with(`"annotations":{"autoscaling.knative.dev/minScale":"1"}`), "namespace"}, {with(`"labels":{"a":"b"}`), ""},
		{two(``, ``, ``), ""}, {two(``, `,"ports":[{"containerPort":81}]`, ``), "exactly one container"}, {`{"containers":[{"image":"a"},{"image":"b"}]}`, "exactly one container"},
		{strings.Replace(two(``, ``, ``), `"n"`, `"m"`, 1), "two containers"},
		{two(`,"dependsOn":["n"]`, ``, ``), ""}, {two(`,"dependsOn":["n"]`, `,"dependsOn":["m"]`, ``), "circle"}, {two(`,"dependsOn":["x"]`, ``, ``), `"x"`},
		{one(`,"sourceCode":{"a":1}`), "build from source"}, {one(`,"sandboxLauncher":true`), "sandboxes"}, {one(`,"sandboxLauncher":false`), ""},
		{one(`,"ports":[{"containerPort":80},{"containerPort":81}]`), "one port"}, {one(`,"ports":[{"containerPort":70000}]`), "65535"}, {one(`,"ports":[{"name":"h2c","containerPort":80}]`), ""}, {one(`,"ports":[{"name":"tcp","containerPort":80}]`), "h2c"},
		{one(`,"env":[{"name":"A","value":"1"},{"name":"A","value":"2"}]`), "twice"}, {one(`,"env":[{"value":"1"}]`), "needs a name"}, {one(`,"env":[{"name":"PORT","value":"1"}]`), "reserved"}, {one(`,"env":[{"name":"K_SERVICE","value":"1"}]`), "reserved"},
		{one(`,"env":[{"name":"A","valueSource":{"secretKeyRef":{"secret":"s"}}}]`), "Secret Manager"},
		{one(`,"startupProbe":{"tcpSocket":{},"periodSeconds":200,"failureThreshold":3}`), ""}, {one(`,"startupProbe":{"tcpSocket":{},"periodSeconds":201,"failureThreshold":3}`), "at most 600"},
		{one(`,"startupProbe":{}`), "exactly one"}, {one(`,"startupProbe":{"tcpSocket":{},"httpGet":{}}`), "exactly one"},
		{one(`,"livenessProbe":{"tcpSocket":{}}`), "httpGet or grpc"}, {one(`,"livenessProbe":{"httpGet":{},"periodSeconds":3600}`), ""}, {one(`,"livenessProbe":{"httpGet":{},"periodSeconds":3601}`), "3600"},
		{one(`,"readinessProbe":{"grpc":{},"timeoutSeconds":11}`), "timeoutSeconds"}, {one(`,"readinessProbe":{"grpc":{},"timeoutSeconds":10}`), ""}, {one(`,"readinessProbe":{"grpc":{},"initialDelaySeconds":-1}`), "whole"},
		{two(`,"volumeMounts":[{"name":"v","mountPath":"/v"}]`, `,"volumeMounts":[{"name":"v","mountPath":"/v/"}]`, `,"volumes":[{"name":"v","emptyDir":{}}]`), ""},
		{two(`,"volumeMounts":[{"name":"v","mountPath":"/v"}]`, `,"volumeMounts":[{"name":"v","mountPath":"/w"}]`, `,"volumes":[{"name":"v","emptyDir":{}}]`), "shared"},
		{two(``, `,"volumeMounts":[{"name":"v","mountPath":"/w"}]`, `,"volumes":[{"name":"v","emptyDir":{}}]`), ""},
		{two(``, `,"volumeMounts":[{"name":"v","mountPath":"/w"}]`, ``), "does not have"},
		{two(`,"volumeMounts":[{"name":"v","mountPath":"/a"},{"name":"v","mountPath":"/b"}]`, ``, `,"volumes":[{"name":"v","emptyDir":{}}]`), "twice"},
		{two(`,"volumeMounts":[{"name":"v","mountPath":"/a:b"}]`, ``, `,"volumes":[{"name":"v","emptyDir":{}}]`), "absolute"}, {two(`,"volumeMounts":[{"name":"v","mountPath":"/"}]`, ``, `,"volumes":[{"name":"v","emptyDir":{}}]`), "absolute"},
		{with(`"volumes":[{"name":"v","secret":{"secret":"s"}}]`), "Secret Manager"}, {with(`"volumes":[{"name":"v","gcs":{"bucket":"b"}}]`), "FUSE"}, {with(`"volumes":[{"name":"v","nfs":{}}]`), "NFS"}, {with(`"volumes":[{"name":"v","cloudSqlInstance":{}}]`), "Cloud SQL"},
		{with(`"volumes":[{"name":"v"}]`), "emptyDir"}, {with(`"volumes":[{"name":"v","emptyDir":{}},{"name":"v","emptyDir":{}}]`), "of its own"},
	} {
		aerr := s.settleTemplate(jsonMap(t, c.doc))
		switch {
		case c.says == "" && aerr != nil:
			t.Errorf("%s: %s", c.doc, aerr.Message)
		case c.says != "" && (aerr == nil || aerr.Status != 400 || !strings.Contains(aerr.Message, c.says)):
			t.Errorf("%s: %v, want a 400 about %q", c.doc, aerr, c.says)
		}
	}
}

func TestATemplateGetsCloudRunsDefaults(t *testing.T) {
	s := newTestServer(t)
	tmpl := jsonMap(t, `{"containers":[{"image":"a"}]}`)
	if aerr := s.settleTemplate(tmpl); aerr != nil {
		t.Fatal(aerr.Message)
	}
	want := jsonMap(t, `{"containers":[{"image":"a","resources":{"limits":{"cpu":"1000m","memory":"512Mi"},"cpuIdle":true}}],"maxInstanceRequestConcurrency":80,"timeout":"300s"}`)
	if got := asRead(tmpl); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	two := jsonMap(t, `{"containers":[{"image":"a","ports":[{"containerPort":80}]},{"image":"b"}]}`)
	if aerr := s.settleTemplate(two); aerr != nil || str(containersOf(two)[1]["name"]) != "container-2" {
		t.Errorf("a container without a name: %v %v", aerr, two)
	}
	small := jsonMap(t, `{"containers":[{"image":"a","resources":{"limits":{"cpu":"500m"}}}]}`)
	_ = s.settleTemplate(small)
	if small["maxInstanceRequestConcurrency"] != 1 || mapOf(containersOf(small)[0]["resources"])["cpuIdle"] != nil {
		t.Errorf("with half a CPU: %v", small)
	}
	spec := s.instanceSpec("id", "web", "web-1", asRead(small))
	if spec.CPUs != 0.5 || spec.Memory != 512<<20 || spec.Startup.Kind != "tcp" || spec.Startup.Failures != 1 {
		t.Errorf("%+v", spec)
	}
}

func TestATemplateReachesTheContainers(t *testing.T) {
	s := newTestServer(t)
	tmpl := jsonMap(t, `{"containers":[
		{"name":"m","image":"a","workingDir":"/w","ports":[{"containerPort":80,"name":"h2c"}],"volumeMounts":[{"name":"v","mountPath":"/v"},{"name":"o","mountPath":"/o"}],
		 "startupProbe":{"httpGet":{"path":"up","httpHeaders":[{"name":"X","value":"1"}]},"initialDelaySeconds":2,"timeoutSeconds":3,"periodSeconds":4,"failureThreshold":5},
		 "livenessProbe":{"grpc":{"service":"db"}}},
		{"name":"n","image":"b","volumeMounts":[{"name":"v","mountPath":"/v"},{"name":"p","mountPath":"/p"}]}],
		"volumes":[{"name":"v","emptyDir":{}},{"name":"o","emptyDir":{}},{"name":"p","emptyDir":{}}],
		"sessionAffinity":true,"timeout":"9s","maxInstanceRequestConcurrency":3}`)
	if aerr := s.settleTemplate(tmpl); aerr != nil {
		t.Fatal(aerr.Message)
	}
	spec := s.instanceSpec("id", "web", "web-1", tmpl)
	if spec.WorkDir != "/w" || !reflect.DeepEqual(spec.EmptyDirs, []string{"/o", "/v"}) || spec.Env["K_REVISION"] != "web-1" {
		t.Errorf("%+v", spec)
	}
	if n := spec.Sidecars[0]; !n.SharesVolumes || !reflect.DeepEqual(n.EmptyDirs, []string{"/p"}) || n.CPUs != 1 {
		t.Errorf("%+v", n)
	}
	p := spec.Startup
	if p.Kind != "http" || p.Path != "/up" || p.Headers.Get("X") != "1" || p.Delay != 2*time.Second || p.Timeout != 3*time.Second || p.Period != 4*time.Second || p.Failures != 5 {
		t.Errorf("%+v", p)
	}
	got := revisionSettings(nil, tmpl, 100)
	if got.concurrency != 3 || got.timeout != 9*time.Second || !got.h2 || !got.affinity || got.liveness.Service != "db" || got.liveness.Period != 10*time.Second || got.liveness.Failures != 3 || got.readiness != nil {
		t.Errorf("%+v", got)
	}
}

func TestAServiceIsCheckedAndNamed(t *testing.T) {
	s, _, _ := runServer(t)
	post := func(name, top string) (int, string) {
		rec, _ := call(t, s, "POST", runPath+"?serviceId="+name, `{"template":{"containers":[{"image":"nginx:1"}]}`+top+`}`)
		return rec.Code, rec.Body.String()
	}
	for _, c := range []struct{ name, top, says string }{
		{"Web", "", "service name"}, {"1web", "", "service name"}, {"web-", "", "service name"}, {strings.Repeat("a", 50), "", "service name"},
		{"web", `,"ingress":"SOME"`, "ingress"}, {"web", `,"iapEnabled":true`, "Identity-Aware"}, {"web", `,"binaryAuthorization":{"useDefault":true}`, "attests"},
		{"web", `,"labels":{"cloud.googleapis.com/x":"y"}`, "namespace"}, {"web", `,"scaling":{"minInstanceCount":9}`, "at most 8"}, {"web", `,"scaling":{"minInstanceCount":2,"maxInstanceCount":1}`, "more than"},
		{"web", `,"scaling":{"scalingMode":"SOMETIMES"}`, "scalingMode"}, {"web", `,"scaling":{"maxInstanceCount":-1}`, "whole"},
	} {
		if code, body := post(c.name, c.top); code != 400 || !strings.Contains(body, c.says) {
			t.Errorf("%s%s: %d %s", c.name, c.top, code, body)
		}
	}
	rec, _ := call(t, s, "POST", runPath+"?serviceId=web&validateOnly=true", `{"template":{"containers":[{"image":"nginx:1"}]}}`)
	if rec.Code != 200 || s.store.Exists(webID) {
		t.Errorf("only validated: %d, stored %v", rec.Code, s.store.Exists(webID))
	}
	if code, body := post("web", `,"iapEnabled":false,"binaryAuthorization":null,"template":{"revision":"web-first","containers":[{"image":"nginx:1"}]}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	s.waitForStarts()
	if got := lastSegment(storedField(t, s.store, webID, "latestCreatedRevision")); got != "web-first" {
		t.Errorf("the revision is %s", got)
	}
	patch := func(query, body string) (int, string) {
		rec, _ := call(t, s, "PATCH", runPath+"/web"+query, body)
		s.waitForStarts()
		return rec.Code, rec.Body.String()
	}
	if code, body := patch("", `{"template":{"revision":"web-first","containers":[{"image":"nginx:2"}]}}`); code != 409 || !strings.Contains(body, "different configuration") {
		t.Errorf("another under the same name: %d %s", code, body)
	}
	if code, _ := patch("", `{"template":{"revision":"other","containers":[{"image":"nginx:2"}]}}`); code != 400 {
		t.Errorf("a revision not named after its service: %d", code)
	}
	etag := storedField(t, s.store, webID, "etag")
	if code, body := patch("?validateOnly=true", `{"template":{"containers":[{"image":"nginx:2"}]}}`); code != 200 || storedField(t, s.store, webID, "etag") != etag {
		t.Errorf("only validated: %d %s", code, body)
	}
	if code, body := patch("", `{"etag":"`+etag+`","template":{"containers":[{"image":"nginx:2"}]}}`); code != 200 {
		t.Errorf("%d %s", code, body)
	}
	if code, _ := patch("", `{"etag":"`+etag+`","template":{"containers":[{"image":"nginx:1"}]}}`); code != 409 {
		t.Errorf("a write over one it has not read: %d", code)
	}
	if code, _ := patch("", `{"template":{"revision":"web-first","containers":[{"image":"nginx:1"}]}}`); code != 200 || lastSegment(storedField(t, s.store, webID, "latestCreatedRevision")) != "web-first" {
		t.Errorf("back to a revision by its name: %d", code)
	}
	rec, _ = call(t, s, "PATCH", runPath+"/new?allowMissing=true", `{"template":{"containers":[{"image":"nginx:1"}]}}`)
	if rec.Code != 200 || !s.store.Exists(regionUC1+"/services/new") {
		t.Errorf("allowMissing: %d", rec.Code)
	}
	for _, rev := range must(t, s, "GET", runPath+"/web/revisions", "")["revisions"].([]any) {
		for k := range mapOf(rev) {
			if strings.HasPrefix(k, "nimbus") {
				t.Errorf("a revision shows %s", k)
			}
		}
	}
}

func TestDeployingNeedsItsServiceAccountAndKey(t *testing.T) {
	s := newEnforcingServer(t, "")
	email := makeSA(t, s, "runtime")
	setProject(t, s, `{"role":"roles/run.developer","members":["user:dev@x.com"]}`)
	body := func(rest string) string { return `{"template":{"containers":[{"image":"nginx:1"}]` + rest + `}}` }
	if code, out := gcpAs(t, s, "user:dev@x.com", "POST", runPath+"?serviceId=web", body(`,"serviceAccount":"`+email+`"`)); code != 403 || !strings.Contains(out, "actAs") {
		t.Errorf("as an account it may not use: %d %s", code, out)
	}
	if code, out := gcpAs(t, s, "user:dev@x.com", "POST", runPath+"?serviceId=web", body(``)); code != 200 {
		t.Errorf("without one: %d %s", code, out)
	}
	if code, out := gcpAs(t, s, "user:dev@x.com", "PATCH", runPath+"/web", body(`,"encryptionKey":"projects/nimbus-local/locations/us-central1/keyRings/r/cryptoKeys/none"`)); code != 404 {
		t.Errorf("with a key that is not there: %d %s", code, out)
	}
	s.waitForStarts()
}
