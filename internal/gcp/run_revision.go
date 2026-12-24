package gcp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/Asere231/nimbus/internal/core"
)

// Revisions: the immutable record of what a service was deployed as.
//
// A revision is a real resource in Cloud Run -- it has its own name, it is
// listed and read, and traffic is split across several of them. Nimbus
// records one per generation so a redeploy leaves a history the graph can
// show, and only those with a share of the traffic have a container behind
// them (run_traffic.go, run_takeover.go).

func (s *Server) putRevision(location, service string, svc map[string]any) *apiError {
	name := lastSegment(str(svc["latestCreatedRevision"]))
	if name == "" {
		return nil
	}
	resourceName := s.revisionName(location, service, name)
	tmpl, _ := svc["template"].(map[string]any)
	body := map[string]any{
		"name":        resourceName,
		"uid":         hexID(32),
		"generation":  svc["generation"],
		"service":     s.serviceName(location, service),
		"createTime":  timestamp(),
		"updateTime":  timestamp(),
		"launchStage": "GA",
		"etag":        etagOf(resourceName),
		"conditions": []any{map[string]any{
			"type": "Ready", "state": "CONDITION_RECONCILING",
			"lastTransitionTime": timestamp(),
		}},
	}
	if k := mapOf(mapOf(svc[knativeField])["template"]); k != nil {
		body[knativeField] = map[string]any{"template": k}
	}
	body["nimbusTemplate"] = templateKey(svc)
	for k, v := range tmpl {
		// The revision IS the template: its containers, scaling and
		// service account are the template's own fields, one level up.
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return internalError(err)
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: resourceName, Type: TypeRunRevision, Name: name,
		ParentID: s.serviceName(location, service), Location: location,
		Backing: "state", Body: raw,
	})
	return nil
}

func (s *Server) listRevisions(w http.ResponseWriter, location, service string) *apiError {
	if _, aerr := s.loadService(location, service); aerr != nil {
		return aerr
	}
	parent := s.serviceName(location, service)
	out := []any{}
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeRunRevision && r.ParentID == parent
	}) {
		var body map[string]any
		if err := json.Unmarshal(res.Body, &body); err == nil {
			out = append(out, dropPrivate(body))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": out})
	return nil
}

func (s *Server) getRevision(w http.ResponseWriter, location, service, name string) *apiError {
	res, err := s.store.Get(s.revisionName(location, service, name))
	if err != nil || res.Type != TypeRunRevision {
		return notFound("Resource 'projects/%s/locations/%s/services/%s/revisions/%s' was not found",
			s.cfg.ProjectID, location, service, name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return internalError(err)
	}
	writeJSON(w, http.StatusOK, dropPrivate(body))
	return nil
}

func (s *Server) deleteRevision(w http.ResponseWriter, location, service, name string) *apiError {
	if aerr := s.removeRevision(location, service, name); aerr != nil {
		return aerr
	}
	writeJSON(w, http.StatusOK, s.newLRO(location, metadataTypeURL, true))
	return nil
}

func (s *Server) removeRevision(location, service, name string) *apiError {
	id := s.revisionName(location, service, name)
	if !s.store.Exists(id) {
		return notFound("Resource 'projects/%s/locations/%s/services/%s/revisions/%s' was not found",
			s.cfg.ProjectID, location, service, name)
	}
	// Google's managing-revisions page (read 2026-12-12): "You cannot delete a
	// revision if: it is able to receive traffic, it is the only revision of
	// the service, it is the latest revision of the service." It gives no
	// status; 400 is NIMBUS'S CHOICE. Deleting one that was serving left its
	// container running, which not even the service's own delete then found.
	// The only revision is always the latest.
	if body, aerr := s.loadService(location, service); aerr == nil {
		latest := lastSegment(str(body["latestCreatedRevision"]))
		asked, _ := trafficTargetsOf(body, latest)
		why := ""
		for _, t := range append(asked, servedTargets(body)...) {
			if t.Revision == name && t.Percent > 0 {
				why = "it is able to receive traffic"
			}
		}
		if name == latest {
			why = "it is the latest revision of the service"
		}
		if why != "" {
			return errorf(http.StatusBadRequest, "failedPrecondition", "FAILED_PRECONDITION",
				"Revision '%s' cannot be deleted: %s.", name, why)
		}
	}
	// "When a revision is deleted, Cloud Run automatically attempts to remove
	// the associated tag from the service's traffic configuration" (the
	// rollouts page, read 2026-12-24).
	_ = s.store.Update(s.serviceName(location, service), func(body map[string]any) error {
		for _, field := range []string{"traffic", "trafficStatuses"} {
			list, _ := body[field].([]any)
			body[field] = slices.DeleteFunc(list, func(t any) bool { return lastSegment(str(mapOf(t)["revision"])) == name })
		}
		return nil
	})
	if _, err := s.store.Delete(id); err != nil {
		return internalError(err)
	}
	// It should have no container, but one a later deploy has overtaken may
	// still be starting, and an older Nimbus left them behind.
	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()
	_ = s.services.Delete(ctx, id)
	return nil
}

// loadRevisionBody returns a stored revision in SERVICE shape.
//
// `putRevision` copies the template's fields up one level, because that
// is what a revision IS in Cloud Run: its containers, scaling and
// service account are the template's own fields with no `template`
// wrapper. But every container helper here -- `firstImage`,
// `containerEnv`, `containerPort`, `serviceSidecars` -- reads
// `body["template"]["containers"]`, so handing them a revision body
// directly finds no containers and yields an empty image.
//
// That failure is quiet in the worst way: `docker run` is asked for an
// image named "" and the error talks about an invalid reference, naming
// nothing about revisions or templates. So the wrapper is put back here,
// in one place, rather than teaching five helpers two shapes.
func (s *Server) loadRevisionBody(location, service, name string) (map[string]any, *apiError) {
	res, err := s.store.Get(s.revisionName(location, service, name))
	if err != nil || res.Type != TypeRunRevision {
		return nil, notFound(
			"Resource 'projects/%s/locations/%s/services/%s/revisions/%s' was not found",
			s.cfg.ProjectID, location, service, name)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return nil, internalError(err)
	}
	return map[string]any{"template": body}, nil
}
