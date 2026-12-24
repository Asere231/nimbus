package aws

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// A function's resource policy and its tags.
//
// Both are read straight after a create, and the policy's "there is none"
// answer has to be ResourceNotFoundException: that is the one the provider
// is written to tolerate, exactly as Key Vault's certificate contacts had
// to be 404 ContactsNotFound rather than a refusal.
//
// The tags path is the odd one: /2017-03-31/tags/{arn}, with the ARN
// URL-encoded into a single path segment, colons and all.

// --- permissions and tags -------------------------------------------------

func (s *Server) getFunctionPolicy(w http.ResponseWriter, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	if fn.NimbusPolicy == nil {
		// No policy is ResourceNotFoundException, which the provider is
		// written to tolerate. Anything else fails the refresh.
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "The resource you requested does not exist."}
	}
	// The policy comes back as a JSON STRING inside the response, not as an
	// object -- the same shape IAM uses, one encoding layer deep.
	body, err := json.Marshal(fn.NimbusPolicy)
	if err != nil {
		return &apiError{Status: 500, Code: "ServiceException", Message: err.Error()}
	}
	writeJSON(w, 200, map[string]any{"Policy": string(body), "RevisionId": fn.RevisionId})
	return nil
}

func (s *Server) addFunctionPermission(w http.ResponseWriter, r *http.Request, name string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	var req struct {
		StatementId string `json:"StatementId"`
		Action      string `json:"Action"`
		Principal   string `json:"Principal"`
		SourceArn   string `json:"SourceArn"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
	}
	// The RESOURCE is the qualified ARN when the call names a qualifier,
	// because that is what makes "may invoke the prod alias but not
	// $LATEST" a policy somebody can write -- real AWS evaluates an alias
	// against the alias's own ARN, not the version behind it, and the
	// invoke path already classifies a qualified invoke that way.
	resource := fn.FunctionArn
	if q := lambdaQualifier(name, r); q != "" {
		resource += ":" + q
	}
	statement := map[string]any{
		"Sid": req.StatementId, "Effect": "Allow", "Action": req.Action,
		"Principal": principalElement(req.Principal),
		"Resource":  resource,
	}
	if req.SourceArn != "" {
		statement["Condition"] = map[string]any{
			"ArnLike": map[string]any{"AWS:SourceArn": req.SourceArn},
		}
	}
	// In one step: Terraform sets a function's permission, its limit and its
	// asynchronous settings at one moment.
	if err := updateTyped(s, fn.FunctionArn, func(fn *lambdaFunction) {
		if fn.NimbusPolicy == nil {
			fn.NimbusPolicy = map[string]any{"Version": "2012-10-17", "Id": "default", "Statement": []any{}}
		}
		existing, _ := fn.NimbusPolicy["Statement"].([]any)
		fn.NimbusPolicy["Statement"] = append(existing, statement)
		fn.RevisionId = uuidLike()
	}); err != nil {
		return notFoundJSON("function", name)
	}
	body, _ := json.Marshal(statement)
	writeJSON(w, 201, map[string]any{"Statement": string(body)})
	return nil
}

// principalElement sorts what AddPermission was given into the Principal
// element's two shapes. Everything used to go under "Service", so a
// document naming an IAM role misstated the principal's KIND -- and
// `rawPrincipal` puts a Service principal in the "definite NO against an
// IAM caller" bucket deliberately, so nothing the document said could ever
// match a caller. The policy round-tripped perfectly and decided nothing.
//
// The rule: an ARN or an account id is an AWS principal, and `*` is any
// principal; anything else is a service namespace
// (`events.amazonaws.com`). A service principal never contains a colon and
// is never all digits, which is what makes the three cases separable
// without a list of AWS's services.
//
// Effect stays "Allow" and that is NOT a gap: real AddPermission only ever
// creates Allow statements too. A Deny comes from an authored policy, and
// there is no call here that authors one.
func principalElement(principal string) map[string]any {
	switch {
	case principal == "*":
		return map[string]any{"AWS": "*"}
	case strings.HasPrefix(principal, "arn:"), isAccountID(principal):
		return map[string]any{"AWS": principal}
	default:
		return map[string]any{"Service": principal}
	}
}

// isAccountID reports whether a principal is a bare AWS account id: twelve
// digits and nothing else.
func isAccountID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (s *Server) removeFunctionPermission(w http.ResponseWriter, name, sid string) *apiError {
	fn, aerr := s.loadFunction(name)
	if aerr != nil {
		return aerr
	}
	_ = updateTyped(s, fn.FunctionArn, func(fn *lambdaFunction) {
		existing, _ := fn.NimbusPolicy["Statement"].([]any)
		kept := []any{}
		for _, raw := range existing {
			if st, ok := raw.(map[string]any); ok && str(st["Sid"]) == sid {
				continue
			}
			kept = append(kept, raw)
		}
		if len(kept) == 0 {
			fn.NimbusPolicy = nil
		} else {
			fn.NimbusPolicy["Statement"] = kept
		}
		fn.RevisionId = uuidLike()
	})
	w.WriteHeader(204)
	return nil
}

// lambdaTags is GET/POST/DELETE on /2017-03-31/tags/{arn}, where the ARN is
// URL-ENCODED into one path segment -- colons and all.
func (s *Server) lambdaTags(w http.ResponseWriter, r *http.Request, encodedARN string) *apiError {
	arn := encodedARN
	if decoded, err := url.PathUnescape(encodedARN); err == nil {
		arn = decoded
	}
	var tags map[string]string
	if _, uuid, mapping := strings.Cut(arn, ":event-source-mapping:"); mapping {
		m, aerr := s.loadESM(uuid)
		if aerr != nil {
			return aerr
		}
		arn, tags = s.esmARN(uuid), m.NimbusTags
	} else {
		fn, aerr := s.loadFunction(arn)
		if aerr != nil {
			return aerr
		}
		arn, tags = fn.FunctionArn, fn.NimbusTags
	}
	var change func(tags map[string]any)
	switch r.Method {
	case http.MethodGet:
		if tags == nil {
			tags = map[string]string{}
		}
		writeJSON(w, 200, map[string]any{"Tags": tags})
		return nil
	case http.MethodPost:
		var req struct {
			Tags map[string]string `json:"Tags"`
		}
		if err := readJSON(r, &req); err != nil {
			return &apiError{Status: 400, Code: "InvalidParameterValueException", Message: err.Error()}
		}
		change = func(tags map[string]any) {
			for k, v := range req.Tags {
				tags[k] = v
			}
		}
	case http.MethodDelete:
		change = func(tags map[string]any) {
			for _, key := range r.URL.Query()["tagKeys"] {
				delete(tags, key)
			}
		}
	default:
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "unsupported method on tags: " + r.Method}
	}
	if err := s.store.Update(arn, func(body map[string]any) error {
		stored := objMap(body["nimbusTags"])
		if stored == nil {
			stored = map[string]any{}
		}
		change(stored)
		body["nimbusTags"] = stored
		return nil
	}); err != nil {
		return &apiError{Status: 404, Code: "ResourceNotFoundException", Message: "Resource not found: " + arn}
	}
	w.WriteHeader(204)
	return nil
}
