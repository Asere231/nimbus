package azure

import (
	"context"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Restart, activate and deactivate a revision: POST
// .../containerApps/{app}/revisions/{rev}/{verb}, which az 2.90.0
// (_clients.py) sends and reads the answer of as JSON. Microsoft's REST
// reference gives 200 for each and no body; the revision is answered here,
// because az's r.json() fails on an empty one.
//
// Nimbus runs one revision per app (see beforeContainerAppPut), so what a
// verb does to the revision it does to the app's replicas: deactivate
// removes them and leaves the app with no active revision, activate starts
// them again, and restart replaces them. An app with no active revision
// answers 404 at its address (Nimbus's choice, wording its own). A write
// to the app is a new revision in Azure, and a new revision is active, so a
// write activates it here.

// nimbusRevisionInactive is top-level, beside nimbusContainer, so it is in
// no properties a client compares.
const revisionInactiveField = "nimbusRevisionInactive"

func revisionVerb(r *http.Request, t target) (string, bool) {
	if r.Method != http.MethodPost || t.Kind != "collection" {
		return "", false
	}
	for _, v := range []string{"restart", "activate", "deactivate"} {
		if eq(t.Type, typeContainerAppRevision+"/"+v) {
			return v, true
		}
	}
	return "", false
}

func revisionInactive(app *core.Resource) bool {
	return strings.Contains(string(app.Body), `"`+revisionInactiveField+`":true`)
}

func (s *Server) revisionVerb(w http.ResponseWriter, t target, verb string) string {
	app, rev, ok := s.containerAppRevision(t.ID)
	if !ok {
		writeError(w, 404, "ResourceNotFound", "The container app revision %q was not found.", t.ID)
		return "container app revision not found"
	}
	wasInactive := revisionInactive(app)
	_ = s.store.Update(app.ID, func(body map[string]any) error {
		if verb == "deactivate" {
			body[revisionInactiveField] = true
		} else {
			delete(body, revisionInactiveField)
		}
		return nil
	})
	// A restart needs no removal of its own: starting the app again replaces
	// each container of the same name.
	if verb == "deactivate" {
		ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
		_ = s.apps.Delete(ctx, app.ID)
		cancel()
	}
	start := verb == "restart" || (verb == "activate" && wasInactive)
	if start && !s.appIsStopped(app.ID) {
		if pt, ok := parseTarget(app.ID); ok {
			s.setProvisioningState(app.ID, stateCreating)
			if res, err := s.store.Get(app.ID); err == nil {
				s.provision(s.hookFor(app.Type), pt, appBody(res), s.ops.start(app.ID))
			}
		}
	}
	s.appEvent(app, "Normal", "Revision"+strings.ToUpper(verb[:1])+verb[1:], sourceController,
		"The revision "+rev+" was asked to "+verb+".")
	res, err := s.store.Get(app.ID)
	if err != nil {
		res = app
	}
	writeJSON(w, 200, s.revisionJSON(res, rev, app.ID+"/revisions/"+rev))
	return "container app revision " + verb
}
