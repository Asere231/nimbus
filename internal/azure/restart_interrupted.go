package azure

import (
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Settling, after a --persist restart, what a creation left unfinished.
//
// With --persist, Azure's Shutdown returns before anything else, so a
// Provision goroutine in flight is abandoned where it stands and nothing
// records how far it got. Each type's reattach adopts the containers it
// finds; these two helpers then settle every resource that is still
// Creating, from what was found:
//
//   - a container that is running: Succeeded;
//   - a container that is stopped or restarting: Failed;
//   - no container at all: Failed, with ProvisioningInterrupted.
//
// That is Bryan's rule (2026-12-06, option A), the shape clusters and
// registries already had. A restarting container counts as NOT running:
// Docker reports one as Status "restarting" with Running still true
// (measured on Docker Desktop 4.98.0), so Running alone would call a
// function app crash-looping on its host Succeeded.
//
// Only Creating is touched. A Succeeded VM somebody stopped has a stopped
// container, and that is not a failed creation.

// adopted is one container reattach found for a resource.
type adopted struct {
	id      string
	running bool
	status  string
}

// up reports whether an adopted container is really running.
func (a adopted) up() bool {
	if a.status == "" {
		return a.running
	}
	return a.running && a.status == "running"
}

// settleAdopted moves every adopted resource still Creating to Succeeded
// when its container is up and to Failed when it is not. It must run
// BEFORE failInterrupted, which fails whatever is still Creating after it.
func (s *Server) settleAdopted(found []adopted) {
	for _, a := range found {
		state := "Failed"
		if a.up() {
			state = "Succeeded"
		}
		_ = s.store.Update(a.id, func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil || str(props["provisioningState"]) != "Creating" {
				return errNoChange
			}
			props["provisioningState"] = state
			return nil
		})
	}
}

// failInterrupted fails every resource of one type that a restart found
// still Creating. Call it only AFTER that type's adoption has settled what
// it found, so a resource still Creating is exactly one with no container.
// match, when not nil, narrows the type by body: a plain web app shares the
// function app's ARM type and never had a container to lose.
//
// State and reason go in one Update, as failProvision's do, so no reader
// sees one without the other.
func (s *Server) failInterrupted(typ, noun string, match func(body map[string]any) bool) {
	// The ARM type alone keeps this to Azure's resources: EKS and GKE store
	// their own types in the shared store, and an injection dropping a
	// separate cloud check broke nothing.
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return strings.EqualFold(r.Type, typ)
	}) {
		_ = s.store.Update(r.ID, func(body map[string]any) error {
			props, _ := body["properties"].(map[string]any)
			if props == nil || str(props["provisioningState"]) != "Creating" {
				return errNoChange
			}
			if match != nil && !match(body) {
				return errNoChange
			}
			props["provisioningState"] = "Failed"
			props["error"] = map[string]any{
				"code": "ProvisioningInterrupted",
				"message": "Nimbus restarted before this " + noun + "'s container was created, and a restart does not resume a creation. " +
					"Delete the " + noun + " and create it again (Nimbus's wording).",
			}
			return nil
		})
	}
}
