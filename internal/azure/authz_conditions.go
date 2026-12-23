package azure

import (
	"time"

	"github.com/Asere231/nimbus/internal/authz"
	"github.com/Asere231/nimbus/internal/azure/abac"
)

// The condition of a role assignment, which narrows what its role grants.
//
// Until 2026-12-19 it was stored, read back and ignored, so a role narrowed to
// one container read them all; until 2026-12-23 a request that needed such an
// assignment was refused. Now it is evaluated (internal/azure/abac).

// conditionMet decides whether an assignment whose role grants an action
// really does. One that does not is not a denial: another assignment may still
// grant, because each stands alone.
func (a *assignmentRule) conditionMet(action string) (bool, error) {
	if a.conditionErr != nil {
		return false, authz.Unsure{Why: "it has a condition that cannot be read: " + a.conditionErr.Error()}
	}
	if a.condition == nil {
		return true, nil
	}
	f := a.facts
	f.Action = action
	if f.Now.IsZero() {
		f.Now = time.Now()
	}
	out := a.condition.Evaluate(f)
	switch {
	case out.Met:
		return true, nil
	case out.Unevaluated:
		return false, authz.Unsure{Why: out.Why}
	}
	return false, authz.Unmet{Why: out.Why}
}

// withFacts tells the rules about the request they are to judge. A request
// nobody describes has no attributes, so only the action and the time can meet
// a condition.
func withFacts(rules []authz.Rule, f abac.Facts) []authz.Rule {
	for _, r := range rules {
		if a, ok := r.(*assignmentRule); ok {
			a.facts = f
		}
	}
	return rules
}
