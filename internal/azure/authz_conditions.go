package azure

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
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

// --- who may assign what -----------------------------------------------------

// defaultPrincipalType is what an assignment that does not say is about. Azure
// looks the principal up; Nimbus has no directory to look in.
const defaultPrincipalType = "ServicePrincipal"

// armFacts describes an ARM request to a condition. Only writing and deleting
// a role assignment have attributes: @Request is the assignment being written
// and @Resource the one being deleted (learn.microsoft.com/azure/role-based-
// access-control/conditions-authorization-actions-attributes, read 2026-12-23).
func (s *Server) armFacts(r *http.Request, t target) abac.Facts {
	if !eq(t.Type, typeRoleAssignment) {
		return abac.Facts{}
	}
	switch r.Method {
	case http.MethodPut:
		var body map[string]any
		if r.Body != nil {
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
			_ = json.Unmarshal(raw, &body)
		}
		props, _ := body["properties"].(map[string]any)
		return abac.Facts{Attr: assignmentAttrs(abac.Request, props, "the request")}
	case http.MethodDelete:
		var body map[string]any
		if res, err := s.store.Get(t.ID); err == nil {
			_ = json.Unmarshal(res.Body, &body)
		}
		props, _ := body["properties"].(map[string]any)
		return abac.Facts{Attr: assignmentAttrs(abac.Resource, props, "a role assignment that does not exist")}
	}
	return abac.Facts{}
}

var guidAtEnd = regexp.MustCompile(`(^|/)[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// assignmentAttrs answers for a role assignment's three attributes. A value
// that is not what it should be is missing, not compared: in a template it may
// be an expression nobody can work out yet, and "not Owner" would be true of
// it.
func assignmentAttrs(source string, props map[string]any, whose string) func(abac.Attribute) abac.Value {
	return func(a abac.Attribute) abac.Value {
		v := ""
		if a.Source == source && props != nil {
			switch a.Name {
			case abac.RoleDefinitionID:
				v = str(props["roleDefinitionId"])
				if !guidAtEnd.MatchString(v) {
					v = ""
				}
				v = v[strings.LastIndex(v, "/")+1:]
			case abac.PrincipalID:
				if v = str(props["principalId"]); !guidAtEnd.MatchString(v) || strings.Contains(v, "/") {
					v = ""
				}
			case abac.PrincipalType:
				if v = str(props["principalType"]); v == "" {
					v = defaultPrincipalType
				}
				if strings.HasPrefix(v, "[") {
					v = ""
				}
			}
		}
		if v == "" {
			return abac.Value{Missing: a.String() + ", which " + whose + " does not have"}
		}
		return abac.Has(v)
	}
}

// dependsOnRequest is how a reason says that only a request could tell.
const dependsOnRequest = "it depends on the request: "

// partialFacts describes a RESOURCE to a condition, for the explainer, which
// has no request. What the resource's id and the store settle is answered as a
// request to it would be; the rest is unknown and says so.
func (s *Server) partialFacts(action, resource string) abac.Facts {
	f := abac.Facts{Partial: true}
	unknown := func(a abac.Attribute) abac.Value { return abac.Value{Unknown: dependsOnRequest + a.String()} }
	write, del := eq(action, typeRoleAssignment+"/write"), eq(action, typeRoleAssignment+"/delete")
	switch res, err := s.store.Get(resource); {
	case del && err == nil && eq(res.Type, typeRoleAssignment):
		var body map[string]any
		_ = json.Unmarshal(res.Body, &body)
		props, _ := body["properties"].(map[string]any)
		f.Attr = assignmentAttrs(abac.Resource, props, "the assignment")
	case write || del:
		f.Attr = func(a abac.Attribute) abac.Value {
			if strings.HasPrefix(a.Name, typeRoleAssignment+":") && (a.Source == abac.Request) == write {
				return unknown(a)
			}
			return abac.Value{Missing: a.String() + ", which " + action + " does not have"}
		}
	default:
		f.Attr = func(a abac.Attribute) abac.Value {
			if v, known := s.storage.ResourceAttribute(a, action, resource); known {
				return v
			}
			return unknown(a)
		}
	}
	return f
}

// checkUnchanged refuses to turn an assignment into another one. The first
// sentence and the code are Microsoft's ("Troubleshoot Azure RBAC", read
// 2026-12-23), which calls it BadRequest and says a name cannot be reused to
// "replace the assigned principal or role". It matters most to a condition: a
// PUT over an Owner's assignment would remove it without deleting it.
func checkUnchanged(props, existing map[string]any) *armError {
	was, _ := existing["properties"].(map[string]any)
	if was == nil {
		return nil
	}
	leaf := func(v any) string { return str(v)[strings.LastIndex(str(v), "/")+1:] }
	if eq(str(props["principalId"]), str(was["principalId"])) && eq(leaf(props["roleDefinitionId"]), leaf(was["roleDefinitionId"])) {
		return nil
	}
	return &armError{400, "RoleAssignmentUpdateNotPermitted", "Tenant ID, application ID, principal ID, and scope are not allowed to be updated. " +
		"Nor is the role: delete this role assignment and create one with a new name."}
}

// checkCondition refuses an assignment whose condition cannot be read.
//
// Both sentences are Microsoft's, from "Troubleshoot Azure role assignment
// conditions" (read 2026-12-23), which also gives conditionVersion 1.0 as a
// cause of the first. It states no status or error code, so 400
// InvalidRoleAssignmentCondition is Nimbus's, and so is what follows the
// sentence.
func checkCondition(props map[string]any) *armError {
	raw := props["condition"]
	text, isText := raw.(string)
	if raw == nil || isText && strings.TrimSpace(text) == "" {
		return nil
	}
	why := "condition must be a string."
	if isText {
		why = "conditionVersion must be 2.0, which is the only version there is."
		if str(props["conditionVersion"]) == "2.0" {
			_, err := abac.Parse(text)
			if err == nil {
				return nil
			}
			why = err.Error()
			if strings.HasSuffix(why, "is not valid.") {
				return &armError{400, "InvalidRoleAssignmentCondition", why}
			}
		}
	}
	return &armError{400, "InvalidRoleAssignmentCondition", "The given role assignment condition is invalid. " + why}
}
