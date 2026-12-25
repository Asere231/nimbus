package gcp

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Where a function answers.
//
// Its own prefix rather than Cloud Run's, for two reasons. A function and a
// service may legitimately share a name, since they are separate collections
// in separate APIs -- and the two are served by separate engine instances, so
// one lookup could not find both anyway.
//
// The address is STABLE and the host port is not: a container restarting
// lands on whatever port is free, and the provider stores `url` in state. A
// URL carrying the host port would be a permanent diff; this is the same
// reason Cloud Run proxies rather than publishing its port directly.

func (s *Server) serveFunctionProxy(w http.ResponseWriter, r *http.Request) string {
	rest := strings.TrimPrefix(r.URL.Path, FunctionProxyPrefix)
	name := rest
	if i := strings.Index(rest, "/"); i >= 0 {
		name = rest[:i]
	}
	if name == "" {
		writeError(w, notFound("the URL must name a function: %s{function}", FunctionProxyPrefix))
		return "function proxy: no function named"
	}

	found := s.store.List(func(r *core.Resource) bool { return r.Type == TypeFunction && r.Name == name && !r.Deleting })
	var body map[string]any
	if len(found) == 0 || json.Unmarshal(found[0].Body, &body) != nil {
		writeError(w, notFound("No Cloud Function named %q exists", name))
		return "function proxy: no such function " + name
	}
	if aerr := s.mayEnter(r, str(mapOf(body["serviceConfig"])["ingressSettings"])); aerr != nil {
		writeError(w, aerr)
		return "function proxy: " + aerr.Message
	}
	if denial, note := s.mayInvoke(r, found[0], FunctionProxyPrefix+name); denial != nil {
		writeError(w, denial)
		return "function proxy: " + note
	}
	if body["state"] == "FAILED" || body[functionDeployedField] != true && s.functions.Get(found[0].ID) == nil {
		// The first deploy has not finished, or has failed.
		writeError(w, errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE",
			"Function %q is not running. It may still be deploying, or its "+
				"container may have exited -- `docker logs` on it will say which.", name))
		return "function proxy: not running " + name
	}
	core.Reached(r, found[0].ID)
	if note := s.answer(w, r, s.functionInstances(found[0], body), FunctionProxyPrefix+name); note != "" {
		return "function proxy: " + note
	}
	return ""
}
