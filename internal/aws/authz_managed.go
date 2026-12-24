package aws

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// AWS's own managed policies.
//
// A role in a real configuration is usually granted through one of these
// rather than through a document somebody wrote, so with none of them a
// first enforced apply would fail on scaffolding rather than on the policy
// under test. Copying all of them is not an option either: there are
// hundreds, several are thousands of lines, and a partial transcription
// that silently grants too much is worse than no transcription at all.
//
// So the selection rule is stated: a policy is bundled if configurations
// commonly attach it and its real document is short enough for a person to
// read. ReadOnlyAccess (3,327 actions on 2026-12-24), SecurityAudit,
// ViewOnlyAccess and CloudWatchFullAccessV2 are not. What is absent REFUSES,
// naming itself -- never "grants nothing" (which looks like a policy that does
// not cover the action) and never "grants everything".
//
// managed_policies.json is each document as AWS's reference guide prints it,
// with its version and dates. It is not fetched, so it can drift as AWS revises
// a version. What was read, and when, is in testdata/iam_checked.json.

//go:embed managed_policies.json
var managedPoliciesJSON []byte

type managedPolicy struct {
	ARN      string          `json:"arn"`
	Version  string          `json:"version"`
	Created  string          `json:"created"`
	Edited   string          `json:"edited"`
	Document json.RawMessage `json:"document"`
}

var awsManagedPolicies = func() map[string]managedPolicy {
	var list []managedPolicy
	if err := json.Unmarshal(managedPoliciesJSON, &list); err != nil {
		panic("managed_policies.json: " + err.Error())
	}
	out := map[string]managedPolicy{}
	for _, p := range list {
		out[p.ARN] = p
	}
	return out
}()

// managedPolicyDocument finds a bundled document.
//
// The lookup tolerates the path a client attached it with: the same policy
// is written both `.../AWSLambdaBasicExecutionRole` and
// `.../service-role/AWSLambdaBasicExecutionRole`, and a configuration that
// uses the shorter spelling means the same policy.
func managedPolicyDocument(arn string) (string, error) {
	p, err := managedPolicyByARN(arn)
	return string(p.Document), err
}

func managedPolicyByARN(arn string) (managedPolicy, error) {
	if p, ok := awsManagedPolicies[arn]; ok {
		return p, nil
	}
	name := arn[strings.LastIndex(arn, "/")+1:]
	for known, p := range awsManagedPolicies {
		if known[strings.LastIndex(known, "/")+1:] == name {
			return p, nil
		}
	}
	return managedPolicy{}, fmt.Errorf("Nimbus does not bundle the AWS managed policy %s, "+
		"so it cannot tell what it grants; attach a policy of your own instead "+
		"(bundled: %s)", arn, strings.Join(bundledPolicyNames(), ", "))
}

// managedPolicyRules compiles one managed policy. An unknown one still
// produces a rule -- one that refuses and explains itself -- so that
// evaluation answers AccessDenied with a reason rather than failing as a
// server error.
func managedPolicyRules(arn string) ([]authz.Rule, error) {
	doc, err := managedPolicyDocument(arn)
	if err != nil {
		return []authz.Rule{&brokenRule{source: "managed policy " + arn, err: err}}, err
	}
	return compileDocument("managed policy "+arn, doc, identityPolicy, "")
}

func bundledPolicyNames() []string {
	out := make([]string, 0, len(awsManagedPolicies))
	for arn := range awsManagedPolicies {
		out = append(out, arn[strings.LastIndex(arn, "/")+1:])
	}
	sort.Strings(out)
	return out
}
