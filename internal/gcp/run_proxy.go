package gcp

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// The address a Cloud Run service answers on.
//
// Real Cloud Run gives a service a stable https URL that does not change
// when it is redeployed. A container's published host port is the opposite
// of that: it changes every time the container starts. So `uri` points at
// Nimbus, which proxies through to whichever port the container currently
// has.
//
// That is the same reasoning as the AKS kubeconfig, the stable etag and
// `Content-MD5`, generalised once more: anything a client stores and
// re-reads has to be derived, not generated. Terraform puts `uri` in
// state; a Pub/Sub push subscription puts it in a resource; a person puts
// it in a terminal. None of them should break because the service was
// redeployed.
//
// It also means every invocation passes through the activity feed, which
// is the whole point of this project -- a request to a bare container port
// would be invisible, and the chain "publish -> push -> service answered"
// is exactly what a visualizer can show and a log cannot.
//
// The ACR precedent is worth naming as the road not taken: a registry's
// loginServer IS `localhost:<port>`, because Docker has to reach it and a
// proxy in front of the registry protocol would have bought nothing. Here
// it buys stability and the feed.

// RunProxyPrefix is where services answer. Prefixed so it can never
// collide with a Google API path.
const RunProxyPrefix = "/_nimbus/run/"

// serviceURI is a service's stable address.
func (s *Server) serviceURI(name string) string {
	return s.base() + RunProxyPrefix + name
}

// runHosts is where a service answers under a name of its own, and where a
// tagged revision does: {tag}---{service}.run.nimbus.localhost. Cloud Run's
// are {tag}---{service}-{hash}.a.run.app. The names resolve to this machine
// with nothing installed, as the storage ones do.
const runHosts = ".run.nimbus.localhost"

// tagURI is where a tagged revision answers.
func (s *Server) tagURI(tag, name string) string {
	port := ""
	if u, err := url.Parse(s.base()); err == nil && u.Port() != "" {
		port = ":" + u.Port()
	}
	return "http://" + tag + "---" + name + runHosts + port
}

func hostOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	return strings.ToLower(host)
}

// serveRunHost answers a request to one of those names.
func (s *Server) serveRunHost(w http.ResponseWriter, r *http.Request) string {
	tag, name, tagged := strings.Cut(strings.TrimSuffix(hostOf(r), runHosts), "---")
	if !tagged {
		tag, name = "", tag
	}
	return s.serveRunService(w, r, name, tag, "")
}

func (s *Server) serveRunProxy(w http.ResponseWriter, r *http.Request) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, RunProxyPrefix), "/")
	if name == "" {
		writeError(w, notFound("the URL must name a service: %s{service}", RunProxyPrefix))
		return "run proxy: no service named"
	}
	return s.serveRunService(w, r, name, "", RunProxyPrefix+name)
}

// serveRunService answers a request to a service, or to the revision behind
// one of its tags. prefix is what the URL has before the service's own path.
func (s *Server) serveRunService(w http.ResponseWriter, r *http.Request, name, tag, prefix string) string {
	refuse := func(aerr *apiError) string {
		writeError(w, aerr)
		return "run proxy: " + aerr.Message
	}
	found := s.store.List(func(r *core.Resource) bool { return r.Type == TypeRunService && r.Name == name && !r.Deleting })
	var body map[string]any
	if len(found) == 0 || json.Unmarshal(found[0].Body, &body) != nil {
		return refuse(notFound("No Cloud Run service named %q exists", name))
	}
	res := found[0]
	if aerr := s.mayEnter(r, str(body["ingress"])); aerr != nil {
		return refuse(aerr)
	}
	if body["defaultUriDisabled"] == true {
		return refuse(notFound("The default URL of the service %q is disabled", name))
	}
	if denial, note := s.mayInvoke(r, res, prefix); denial != nil {
		writeError(w, denial)
		return "run proxy: " + note
	}
	targets := servedTargets(body)
	revision := ""
	if tag != "" {
		for _, t := range targets {
			if t.Tag == tag {
				revision = t.Revision
			}
		}
		if revision == "" {
			return refuse(notFound("The service %q has no revision tagged %q", name, tag))
		}
	} else {
		revision = pickRevision(targets, rollFor())
		if revision == "" {
			return refuse(errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE",
				"The service %q exists and is not running: none of its revisions is ready", name))
		}
	}
	g := s.revisionInstances(res, body, revision)
	if g == nil {
		return refuse(errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE",
			"The service %q routes to revision %q, which is gone (%s)", name, revision, revisionSummary(targets)))
	}
	if g.max == 0 {
		return refuse(errorf(http.StatusServiceUnavailable, "backendError", "UNAVAILABLE", "Service disabled"))
	}
	core.Reached(r, res.ID)
	if note := s.answer(w, r, g, prefix); note != "" {
		return "run proxy: " + note
	}
	return ""
}
