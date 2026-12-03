package azure

import (
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// webNameAction answers POST {subscription}/providers/Microsoft.Web/
// checknameavailability, which every azurerm web app and function app
// create sends before its PUT. The provider dereferences nameAvailable --
// and, when it is false, message -- with no nil check, so the generic
// empty-object answer to an unknown action panicked the whole provider
// (linux_web_app_resource.go:363 in azurerm 4.81.0), failing every create
// that was in flight beside it. Measured against the NovaBank IaC.
//
// A site name is GLOBAL in Azure, because it becomes a hostname under
// azurewebsites.net, so a name is taken by a site in any resource group and
// compared without regard to case. Nimbus does not model the other name
// types (slots, hosting environments); a free answer for them is the
// direction a client cannot be hurt by.
func (s *Server) webNameAction(t target, body map[string]any) (any, bool) {
	if !eq(t.Action, "checknameavailability") || !strings.HasPrefix(strings.ToLower(t.Type), "microsoft.web/") {
		return nil, false
	}
	name := str(body["name"])
	// isFqdn names the whole hostname; the site name is its first label.
	if b, _ := body["isFqdn"].(bool); b {
		name, _, _ = strings.Cut(name, ".")
	}
	taken := s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeFunctionApp) && strings.EqualFold(r.Name, name)
	})
	if len(taken) > 0 {
		return map[string]any{
			"nameAvailable": false, "reason": "AlreadyExists",
			"message": "Hostname '" + strings.ToLower(name) + "' already exists. Please select a different name.",
		}, true
	}
	return map[string]any{"nameAvailable": true}, true
}
