package azure

import "net/http"

// vmMetadata is a VM's instance metadata service. Not built yet.
func (s *Server) vmMetadata(id string) http.Handler { return http.NotFoundHandler() }
