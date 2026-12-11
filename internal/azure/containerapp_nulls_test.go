package azure

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// azContainerAppCreateBody is the body `az containerapp create -g rgca -n
// web5 --environment env1 --image nginx:alpine --ingress external
// --target-port 80` sends, copied from az 2.90.0's --debug on 2026-12-11
// with only the resource group and environment renamed. az serialises every
// model field it does not set as an explicit null.
const azContainerAppCreateBody = `{"location": "eastus", "identity": {"type": "None", "userAssignedIdentities": null}, "properties": {"environmentId": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/rg/providers/Microsoft.App/managedEnvironments/env", "configuration": {"secrets": null, "activeRevisionsMode": "single", "ingress": {"fqdn": null, "external": true, "targetPort": 80, "transport": "auto", "exposedPort": null, "allowInsecure": false, "traffic": null, "customDomains": null, "ipSecurityRestrictions": null, "stickySessions": null}, "dapr": null, "registries": null}, "template": {"revisionSuffix": null, "containers": [{"image": "nginx:alpine", "name": "web5", "command": null, "args": null, "env": null, "resources": null, "volumeMounts": null}], "initContainers": null, "scale": null, "volumes": null, "serviceBinds": null}, "workloadProfileName": null}, "tags": null}`

// A container app created the way az creates one must not come back with
// the nulls az sent, because az's own output transformer then iterates one.
//
// Measured with az 2.90.0 on 2026-12-11, once provider locations let the
// command reach the create: the app was created (Succeeded, and its FQDN
// answered 200) and az exited non-zero with `TypeError: 'NoneType' object is
// not iterable` from containerapp/_transformers.py transform_sensitive_values,
// which does `if "env" in container: for env in container["env"]` -- true for
// a present null. Nimbus stored the body as sent and echoed `"env": null`.
// az works against real Azure, so real ARM cannot echo those nulls; what
// exactly it returns instead is not measured.
func TestAContainerAppDoesNotEchoTheNullsAzSends(t *testing.T) {
	srv, _ := newAppServer(t)
	mustPut(t, srv, rgPath("rg"), map[string]any{"location": "eastus"})
	mustPut(t, srv, envPath, map[string]any{"location": "eastus"})

	var body map[string]any
	if err := json.Unmarshal([]byte(azContainerAppCreateBody), &body); err != nil {
		t.Fatal(err)
	}
	code, put := do(t, srv, http.MethodPut, appPath("web5"), body)
	if code >= 300 {
		t.Fatalf("creating the app: %d %v", code, put)
	}
	_, got := do(t, srv, http.MethodGet, appPath("web5"), nil)

	for name, doc := range map[string]map[string]any{"PUT response": put, "GET": got} {
		if paths := nullPaths(doc, ""); len(paths) > 0 {
			t.Errorf("the %s echoes nulls az sent, which az's output transformer iterates:\n  %s",
				name, strings.Join(paths, "\n  "))
		}
	}

	// What WAS sent survives: dropping nulls must not drop values.
	props, _ := got["properties"].(map[string]any)
	tmpl, _ := props["template"].(map[string]any)
	cs, _ := tmpl["containers"].([]any)
	if len(cs) != 1 || cs[0].(map[string]any)["image"] != "nginx:alpine" {
		t.Errorf("the container was lost: %v", tmpl)
	}
	ing, _ := props["configuration"].(map[string]any)["ingress"].(map[string]any)
	if ing["external"] != true || ing["targetPort"] != float64(80) {
		t.Errorf("ingress lost its values: %v", ing)
	}
}

// nullPaths lists every path in v whose value is a JSON null.
func nullPaths(v any, at string) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			p := at + "." + k
			if e == nil {
				out = append(out, p)
				continue
			}
			out = append(out, nullPaths(e, p)...)
		}
	case []any:
		for i, e := range x {
			out = append(out, nullPaths(e, at+"["+string(rune('0'+i))+"]")...)
		}
	}
	return out
}
