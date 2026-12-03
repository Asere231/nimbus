package azure

import "strings"

// Traffic Manager. Modelled, not run: Nimbus serves no DNS, so nothing
// resolves the profile's fqdn and nothing is routed. What this makes true
// is that azurerm 4.81.0 can create, read and DESTROY a profile and its
// endpoints: go-azure-sdk trafficmanager/2022-04-01 declares 200 or 204 for
// both deletes, and the generic 202 failed the NovaBank destroy with
// "unexpected status 202 (202 Accepted) received with no body".

// TrafficManagerSuffix is the DNS suffix of a profile's fqdn. Real Azure's
// is trafficmanager.net.
const TrafficManagerSuffix = "trafficmanager.nimbus.localhost"

const typeTrafficManagerProfile = "Microsoft.Network/trafficManagerProfiles"

func registerTrafficManagerHooks(s *Server) {
	s.registerHook(typeTrafficManagerProfile, Hook{
		DeleteStatus: 200,
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props, _ := body["properties"].(map[string]any)
			if props == nil {
				return nil
			}
			// dnsConfig.fqdn is server-owned: {relativeName}.{suffix}, and
			// a DNS name is case-insensitive, so it is lower-cased.
			if dns, ok := props["dnsConfig"].(map[string]any); ok {
				if rel := str(dns["relativeName"]); rel != "" {
					dns["fqdn"] = strings.ToLower(rel) + "." + TrafficManagerSuffix
				}
			}
			return nil
		},
	})
	for _, kind := range []string{"AzureEndpoints", "ExternalEndpoints", "NestedEndpoints"} {
		s.registerHook(typeTrafficManagerProfile+"/"+kind, Hook{DeleteStatus: 200})
	}
}
