package azure

import "strings"

// PostgreSQL flexible servers. Modelled, not run: nothing listens at the
// fqdn, so a client can be configured against one and cannot connect.
// That is a stated limit (no database engine), not an oversight -- what
// this hook makes true is that Terraform can create, read, update and
// destroy one exactly as azurerm expects.

// PostgresSuffix is the DNS suffix of a flexible server's
// fullyQualifiedDomainName. Real Azure's is postgres.database.azure.com;
// this one stays on *.nimbus.localhost like every other suffix here.
const PostgresSuffix = "postgres.database.nimbus.localhost"

const typePostgresFlexibleServer = "Microsoft.DBforPostgreSQL/flexibleServers"

func registerPostgresHooks(s *Server) {
	s.registerHook(typePostgresFlexibleServer, Hook{
		// go-azure-sdk postgresql/2025-08-01: CreateOrUpdate and Update
		// each expect exactly 202. Delete expects 202 or 204, which the
		// default already is.
		CreateStatus: 202,
		UpdateStatus: 202,
		BeforePut:    beforePostgresPut,
	})
}

func beforePostgresPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// Write-only in real Azure: accepted, never returned. Storing it
	// would echo it in every read, the activity feed and state.json.
	delete(props, "administratorLoginPassword")
	// Derived from the name, so every read agrees with the first one.
	// Server names are lower-case in Azure, and a host name is
	// case-insensitive anyway.
	props["fullyQualifiedDomainName"] = strings.ToLower(t.Name) + "." + PostgresSuffix
	return nil
}
