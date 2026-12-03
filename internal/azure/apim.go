package azure

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// API Management. Modelled, not run: no gateway answers at gatewayUrl.
// What this hook makes true is that azurerm 4.81.0 can create, read,
// refresh and destroy a service, which needs far more than the service
// body -- every piece below was measured failing against the NovaBank IaC:
//
//   - The create PUTs portalsettings/signin and /signup and wants 200.
//   - The READ GETs signin, signup and delegation (delegation it never
//     wrote) and POSTs listSecrets on delegation and on tenant/access. A
//     404 on any of them fails every refresh, so a destroy cannot even
//     begin.
//   - The read dereferences *properties.customProperties unguarded, so a
//     service without it is a provider PANIC, as Redis's hostName was.
//   - The destroy soft-deletes and then PURGES: GET
//     locations/{loc}/deletedservices/{name} must find the service, and
//     the purge must make it go away.

// APIMSuffix is the DNS suffix of a service's URLs. Real Azure's is
// azure-api.net.
const APIMSuffix = "azure-api.nimbus.localhost"

const (
	typeAPIM               = "Microsoft.ApiManagement/service"
	typeAPIMPortalSettings = "Microsoft.ApiManagement/service/portalsettings"
	typeAPIMTenant         = "Microsoft.ApiManagement/service/tenant"
)

func registerAPIMHooks(s *Server) {
	s.registerHook(typeAPIM, Hook{
		BeforePut:   beforeAPIMPut,
		AfterPut:    func(s *Server, t target, body map[string]any) { s.ensureAPIMChildren(t) },
		AfterDelete: afterAPIMDelete,
	})
	// signin/signup CreateOrUpdate expect exactly 200, and that needs no
	// hook of its own: ensureAPIMChildren has already created both by the
	// time azurerm PUTs them, so the PUT is an UPDATE and answers 200. A
	// CreateStatus here was written first and an injection removing it
	// broke nothing, which is the evidence it was doing nothing.
}

func beforeAPIMPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// restore is an instruction, not state: it claims back a soft-deleted
	// service of the same name, after which the record is gone.
	if props["restore"] == true {
		if d := s.deletedAPIM.byName(t.Name); d != nil {
			s.deletedAPIM.remove(d.Location, d.Name)
		}
	}
	delete(props, "restore")

	name := strings.ToLower(t.Name)
	region := strings.ToLower(normalizeLocation(str(body["location"])))
	// Derived, so every read agrees with the first.
	props["gatewayUrl"] = "https://" + name + "." + APIMSuffix
	props["gatewayRegionalUrl"] = "https://" + name + "-" + region + "-01.regional." + APIMSuffix
	props["portalUrl"] = "https://" + name + ".portal." + APIMSuffix
	props["developerPortalUrl"] = "https://" + name + ".developer." + APIMSuffix
	props["managementApiUrl"] = "https://" + name + ".management." + APIMSuffix
	props["scmUrl"] = "https://" + name + ".scm." + APIMSuffix
	if _, ok := props["customProperties"].(map[string]any); !ok {
		props["customProperties"] = map[string]any{}
	}
	return nil
}

// ensureAPIMChildren materialises the portal settings and tenant access
// documents every service has from birth -- nobody creates them, and the
// read 404s without them. Created only when absent, so a re-PUT of the
// service does not reset settings a client wrote.
func (s *Server) ensureAPIMChildren(t target) {
	children := []struct{ suffix, name, typ string }{
		{"/portalsettings/signin", "signin", typeAPIMPortalSettings},
		{"/portalsettings/signup", "signup", typeAPIMPortalSettings},
		{"/portalsettings/delegation", "delegation", typeAPIMPortalSettings},
		{"/tenant/access", "access", typeAPIMTenant},
	}
	for _, c := range children {
		id := t.ID + c.suffix
		if s.store.Exists(id) {
			continue
		}
		props := map[string]any{"enabled": false}
		switch c.name {
		case "signup":
			props["termsOfService"] = map[string]any{"enabled": false, "consentRequired": false, "text": ""}
		case "delegation":
			props["url"] = ""
			props["subscriptions"] = map[string]any{"enabled": false}
			props["userRegistration"] = map[string]any{"enabled": false}
		}
		raw, _ := json.Marshal(map[string]any{
			"id": id, "name": c.name, "type": c.typ, "properties": props,
		})
		s.store.Put(&core.Resource{
			Cloud: "azure", ID: id, Type: c.typ, Name: c.name,
			ParentID: t.ID, Backing: "modelled", Body: raw,
		})
	}
}

// apimAction answers the two listSecrets POSTs the read makes. Keys are
// derived from the service ID, because azurerm stores them and compares.
func (s *Server) apimAction(t target) (any, bool) {
	if !eq(t.Action, "listSecrets") {
		return nil, false
	}
	low := strings.ToLower(t.ID)
	switch {
	case strings.HasSuffix(low, "/portalsettings/delegation"):
		return map[string]any{"validationKey": workspaceKey(t.ID, "apim-delegation")}, true
	case strings.HasSuffix(low, "/tenant/access"):
		return map[string]any{
			"id": "access", "enabled": false,
			"principalId":  "",
			"primaryKey":   workspaceKey(t.ID, "apim-access-primary"),
			"secondaryKey": workspaceKey(t.ID, "apim-access-secondary"),
		}, true
	}
	return nil, false
}

func afterAPIMDelete(s *Server, t target, body map[string]any) {
	s.deletedAPIM.put(&deletedVault{
		Name: t.Name, Location: normalizeLocation(str(body["location"])), VaultID: t.ID,
		Deleted: time.Now().UTC(), Body: mustJSON(body),
	})
}

// isAPIMDeletedServicePath matches
// /subscriptions/{s}/providers/Microsoft.ApiManagement/locations/{loc}/deletedservices/{name}.
func isAPIMDeletedServicePath(t target) bool {
	return strings.HasPrefix(strings.ToLower(t.Type), "microsoft.apimanagement/locations/deletedservices")
}

func (s *Server) handleAPIMDeletedService(w http.ResponseWriter, r *http.Request, t target) string {
	var loc, name string
	seg := splitPath(t.ID)
	for i, sg := range seg {
		if eq(sg, "locations") && i+1 < len(seg) {
			loc = seg[i+1]
		}
		if eq(sg, "deletedservices") && i+1 < len(seg) {
			name = seg[i+1]
		}
	}
	d := s.deletedAPIM.get(normalizeLocation(loc), name)
	if d == nil {
		writeError(w, 404, "ResourceNotFound",
			"The soft-deleted API Management service '%s' in location '%s' was not found.", name, loc)
		return ""
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"id": t.ID, "name": d.Name, "type": "Microsoft.ApiManagement/deletedservices",
			"location": d.Location,
			"properties": map[string]any{
				"serviceId":          d.VaultID,
				"deletionDate":       d.Deleted.Format(time.RFC3339),
				"scheduledPurgeDate": d.Deleted.Add(48 * time.Hour).Format(time.RFC3339),
			},
		})
	case http.MethodDelete:
		s.deletedAPIM.remove(d.Location, d.Name)
		// Long-running, like a vault purge: a 202 pointing at an operation
		// that already says Succeeded ends azurerm's poll on its first try.
		s.markAsync(w, t)
		w.WriteHeader(202)
		return "purged API Management service " + d.Name
	default:
		writeError(w, 405, "MethodNotAllowed", "%s is not supported on a deleted service", r.Method)
	}
	return ""
}
