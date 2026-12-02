package gcp

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// Splitting traffic across revisions.
//
// `traffic` on a service is a list of targets: either
// `{type: "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", percent}` or
// `{type: "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION", revision, percent}`.
// A canary is the two of them together -- 90 to the previous revision,
// 10 to the latest.
//
// Nimbus honours it, which means two things that did not exist before: a
// CONTAINER per revision that has traffic, and a proxy that picks one
// per request by weight. An ignored split is not a missing feature, it
// is a wrong answer about a canary -- every request would go one way
// while the configuration says it is divided. That is the same argument
// Lambda's weighted alias settled, and the mechanism is deliberately the
// same shape: random per request, with the guard against a negative
// weight that looks defensive and is load-bearing.
//
// # What a revision with ZERO percent gets
//
// Nothing. No container, because nothing routes to it -- which is what
// keeps "a redeploy leaves a history" from meaning "every revision you
// ever deployed is running". A revision is still a record, still listed
// and still readable; it simply has no process behind it until traffic
// is pointed at it.

// trafficTarget is one normalised share: a concrete revision and a
// percentage. The `LATEST` type is resolved here, so nothing downstream
// has to know the difference.
type trafficTarget struct {
	Revision string
	Percent  int
	// Tag is Cloud Run's named endpoint for a revision. Recorded so it
	// round-trips; Nimbus serves no per-tag hostname, because that would
	// need DNS the GCP port deliberately does not have.
	Tag string
	// Latest says this target was written as LATEST rather than naming a
	// revision, which is what `trafficStatuses` has to report back.
	Latest bool
}

// trafficTargetsOf normalises a service's `traffic` list.
//
// `latest` is the revision a LATEST target resolves to. A service with
// no `traffic` at all is all-to-latest, which is Cloud Run's default and
// what every single-revision service means.
func trafficTargetsOf(body map[string]any, latest string) ([]trafficTarget, *apiError) {
	raw, ok := body["traffic"].([]any)
	if !ok || len(raw) == 0 {
		return []trafficTarget{{Revision: latest, Percent: 100, Latest: true}}, nil
	}

	var out []trafficTarget
	total := 0
	for i, entry := range raw {
		t, _ := entry.(map[string]any)
		if t == nil {
			return nil, badRequest("traffic[%d] is not an object", i)
		}
		percent := atoiOr(asDecimal(t["percent"]), 0)
		// A NEGATIVE percent is refused rather than skipped or clamped.
		// Adding one moves the running total backwards, so a later
		// target's slice starts below where the previous ended and claims
		// traffic that is not its own -- measured on the Lambda side,
		// where the sign guard only bites with a negative-weight case in
		// the test.
		if percent < 0 {
			return nil, badRequest("traffic[%d] has percent %d; it cannot be negative", i, percent)
		}
		target := trafficTarget{Percent: percent, Tag: str(t["tag"])}
		switch kind := str(t["type"]); {
		case kind == "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST":
			target.Revision = latest
			target.Latest = true
		case kind == "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION" || t["revision"] != nil:
			target.Revision = lastSegment(str(t["revision"]))
			if target.Revision == "" {
				return nil, badRequest("traffic[%d] names no revision", i)
			}
		case kind == "":
			// No type and no revision is LATEST, which is what the
			// provider sends for a service that has never been split.
			target.Revision = latest
			target.Latest = true
		default:
			// An allocation type nobody implemented is REFUSED rather
			// than treated as LATEST. Defaulting it would send every
			// request to the newest revision while the configuration
			// said something else -- the FilterExpression trap with a
			// deployment on it.
			return nil, badRequest(
				"traffic[%d] has type %q; Nimbus implements "+
					"TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST and "+
					"TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION", i, kind)
		}
		total += percent
		out = append(out, target)
	}

	// Real Cloud Run requires the percentages to sum to 100 and refuses
	// anything else. Refused here too, because the alternative is
	// inventing a rule: normalising 50/30 to 62/38 would route traffic in
	// proportions nobody wrote, and dropping the remainder would route
	// some requests nowhere.
	if total != 100 {
		return nil, badRequest("traffic percentages sum to %d; they must sum to 100", total)
	}
	return out, nil
}

// trafficStatusesOf is what the service reports back.
//
// The shape differs from `traffic` in one way that matters: a LATEST
// target is reported WITH the revision it resolved to, so a client can
// see which one is actually serving. Real Cloud Run does the same.
func trafficStatusesOf(targets []trafficTarget) []any {
	out := make([]any, 0, len(targets))
	for _, t := range targets {
		entry := map[string]any{
			"type":     "TRAFFIC_TARGET_ALLOCATION_TYPE_REVISION",
			"percent":  t.Percent,
			"revision": t.Revision,
		}
		if t.Latest {
			entry["type"] = "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST"
		}
		if t.Tag != "" {
			entry["tag"] = t.Tag
		}
		out = append(out, entry)
	}
	return out
}

// servingRevisions is the set that needs a container, in a stable order.
//
// Deduplicated, because two targets may name one revision -- a LATEST
// target and an explicit one for the same revision is a legal way to
// write "all of it", and starting two containers for it would be
// absurd. Zero-percent targets are left out: nothing routes to them.
func servingRevisions(targets []trafficTarget) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range targets {
		if t.Percent <= 0 || t.Revision == "" || seen[t.Revision] {
			continue
		}
		seen[t.Revision] = true
		out = append(out, t.Revision)
	}
	sort.Strings(out)
	return out
}

// pickRevision chooses which revision serves one request.
//
// RANDOM per request, as Lambda's weighted alias is, rather than
// round-robin: the percentages are a probability distribution, and
// round-robin over 90/10 would make every tenth request the canary
// exactly, which is a different and less honest thing than a 10% chance.
//
// `roll` is the random draw, injected so a test can assert the
// boundaries instead of sampling them. The boundaries are EXACT because
// the weights are whole percentages out of 100 -- no floating point, so
// no case sits on a value like 0.30000000000000004.
func pickRevision(targets []trafficTarget, roll int) string {
	// No zero-share guard here, deliberately. The obvious one -- skip a
	// target with no traffic so it cannot claim the boundary of the one
	// before it -- turns out to change nothing: adding zero does not
	// move `running`, and `roll < running` can only become newly true
	// when it does. Checked exhaustively over every three-way split in
	// steps of ten and all hundred rolls: zero cases differ. An
	// injection removing it broke no test, which here means the code was
	// doing nothing rather than that the test was weak -- the same
	// conclusion the `az` CA-bundle newline reached.
	//
	// The guard that IS load-bearing is in servingRevisions: a
	// zero-percent revision must get no CONTAINER. That one has a test
	// that fails when it goes.
	running := 0
	for _, t := range targets {
		running += t.Percent
		if roll < running {
			return t.Revision
		}
	}
	// Unreachable while the percentages sum to 100, which is enforced
	// when they are read. Falling back to the last served target rather
	// than to nothing, because a request that matched no slice is a bug
	// in the arithmetic and dropping it would hide it.
	for i := len(targets) - 1; i >= 0; i-- {
		if targets[i].Percent > 0 {
			return targets[i].Revision
		}
	}
	return ""
}

// rollFor is the draw for one request: 0..99, matching whole percents.
func rollFor() int { return rand.Intn(100) }

// revisionSummary is for an error message: "90% a-00001-ab, 10% a-00002-cd".
func revisionSummary(targets []trafficTarget) string {
	parts := make([]string, 0, len(targets))
	for _, t := range targets {
		parts = append(parts, fmt.Sprintf("%d%% %s", t.Percent, t.Revision))
	}
	return strings.Join(parts, ", ")
}

// stopEveryRevision stops the container of every revision of a service.
//
// Walks the STORE, not the engine's registry: a revision started by a
// previous process is in the store and not in the registry until a
// reattach adopts it, and a revision that has lost its traffic still has
// a container until something stops it.
//
// The service's own record is stopped by the caller. Stopping a
// revision that has no container is a no-op, so this needs no
// "is it running" question of its own.
func (s *Server) stopEveryRevision(ctx context.Context, location, service string) {
	parent := s.serviceName(location, service)
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Type == TypeRunRevision && r.ParentID == parent
	}) {
		if svc := s.services.Get(res.ID); svc != nil {
			s.services.Stop(ctx, svc)
		}
	}
}

// checkTraffic refuses an illegible split before anything is stored.
//
// `trafficTargetsOf` is the whole check -- percentages that sum to 100,
// no negative share, a recognised allocation type, a named revision --
// so this is only the submit-time placement of it. The placement is the
// point: validating in the provisioning goroutine instead accepted the
// write with a 200 and failed inside the operation, where a client
// waiting on the response it already had learned nothing.
//
// `latest` is the revision a LATEST target will resolve to, which on a
// create does not exist yet, so it is passed rather than looked up.
func (s *Server) checkTraffic(body map[string]any, latest string) *apiError {
	if _, ok := body["traffic"]; !ok {
		return nil
	}
	_, aerr := trafficTargetsOf(body, latest)
	return aerr
}
