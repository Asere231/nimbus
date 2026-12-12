package azure

import (
	"net/http"
)

// The secrets of a container app and of a Container Apps job.
//
// A client writes them as configuration.secrets, a list of {name, value}. A
// read answers the names and never the values; those come from a POST to
// listSecrets, which is how Microsoft's 2025-07-01 spec has it and what both
// clients do: azurerm on every refresh and before every update, az before a
// `secret set`. Measured 2026-12-12 with az 2.90.0 and azurerm 4.81.0, before
// this: the values were in every plain GET, listSecrets answered an empty
// list, so a plan after an apply with a secret was never clean and
// `az containerapp secret set` crashed on its own next line, and a container's
// secretRef left its variable out with nothing said.
//
// The values are on core.Resource.Secrets, which no read answers with.

// hasSecrets reports the types this file is about.
func hasSecrets(typ string) bool { return eq(typ, typeContainerApp) || eq(typ, typeJob) }

func secretList(body map[string]any) (cfg map[string]any, list []any) {
	props, _ := body["properties"].(map[string]any)
	cfg, _ = props["configuration"].(map[string]any)
	list, _ = cfg["secrets"].([]any)
	return cfg, list
}

// takeSecrets moves the values out of body, and answers all the resource has
// now. A secret named without a value keeps the one it had: that is what a
// client holds after a read. One no longer named is gone.
func takeSecrets(body map[string]any, had map[string]string) map[string]string {
	_, list := secretList(body)
	out := map[string]string{}
	for _, raw := range list {
		sec, _ := raw.(map[string]any)
		name := str(sec["name"])
		if v, given := sec["value"].(string); given {
			out[name] = v
		} else if v, ok := had[name]; ok {
			out[name] = v
		}
		delete(sec, "value")
		// azurerm sends both of these empty, and takes a secret that
		// answers with a keyVaultUrl, whatever is in it, for a reference
		// with no value: every plan then puts the value back.
		for _, k := range []string{"keyVaultUrl", "identity"} {
			if str(sec[k]) == "" {
				delete(sec, k)
			}
		}
	}
	return out
}

// checkSecretRefs refuses a container variable that names a secret there is
// not. Refusing is the cautious side, and the code and wording are Nimbus's:
// no Microsoft page was found that gives them.
func checkSecretRefs(template, body map[string]any) *armError {
	known := map[string]bool{}
	_, list := secretList(body)
	for _, raw := range list {
		sec, _ := raw.(map[string]any)
		known[str(sec["name"])] = true
	}
	for _, key := range []string{"initContainers", "containers"} {
		containers, _ := template[key].([]any)
		for _, raw := range containers {
			c, _ := raw.(map[string]any)
			env, _ := c["env"].([]any)
			for _, rawVar := range env {
				v, _ := rawVar.(map[string]any)
				if ref := str(v["secretRef"]); ref != "" && !known[ref] {
					return &armError{400, "ContainerAppSecretRefNotFound",
						"The variable '" + str(v["name"]) + "' of container '" + str(c["name"]) +
							"' refers to the secret '" + ref + "', and there is none of that name (Nimbus's wording)."}
				}
			}
		}
	}
	return nil
}

// secretsAction answers POST .../listSecrets. A Key Vault reference comes back
// as the reference it is: Nimbus does not resolve one.
func (s *Server) secretsAction(w http.ResponseWriter, t target) bool {
	res, err := s.store.Get(t.ID)
	if err != nil || !hasSecrets(res.Type) || !eq(t.Action, "listSecrets") {
		return false
	}
	_, list := secretList(appBody(res))
	value := []any{}
	for _, raw := range list {
		sec, _ := raw.(map[string]any)
		if v, ok := res.Secrets[str(sec["name"])]; ok {
			sec["value"] = v
		}
		value = append(value, sec)
	}
	writeJSON(w, 200, map[string]any{"value": value})
	return true
}

// envFrom reads one container's environment: a list of {name, value} or
// {name, secretRef}. A secret with no value here, a Key Vault reference,
// leaves its variable out.
func envFrom(c map[string]any, secrets map[string]string) map[string]string {
	out := map[string]string{}
	entries, _ := c["env"].([]any)
	for _, raw := range entries {
		e, _ := raw.(map[string]any)
		name, ref := str(e["name"]), str(e["secretRef"])
		if name == "" {
			continue
		}
		if ref == "" {
			out[name] = str(e["value"])
		} else if v, ok := secrets[ref]; ok {
			out[name] = v
		}
	}
	return out
}

// secretsOf is a stored resource's secrets, by name.
func (s *Server) secretsOf(id string) map[string]string {
	res, err := s.store.Get(id)
	if err != nil {
		return nil
	}
	return res.Secrets
}

// hideStoredSecrets takes the values out of bodies saved by a Nimbus from
// before 2026-12-12. Called before anything is served.
func (s *Server) hideStoredSecrets() {
	for _, res := range s.store.List(nil) {
		if res.Cloud != "azure" || !hasSecrets(res.Type) || res.Secrets != nil {
			continue
		}
		body := appBody(res)
		if secrets := takeSecrets(body, nil); len(secrets) > 0 {
			res.Body, res.Secrets = mustJSON(body), secrets
			s.store.Put(res)
		}
	}
}
