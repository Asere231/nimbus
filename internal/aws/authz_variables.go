package aws

import (
	"fmt"
	"strings"

	"github.com/Asere231/nimbus/internal/authz"
)

// Policy variables: ${aws:username} and the rest.
//
// Read as plain text until 2026-12-19, which does two opposite wrongs. An
// Allow on `home/${aws:username}/*` matched nothing, so it was merely
// useless; a Deny on `${aws:PrincipalAccount}/*` matched nothing either, so
// what it forbids was allowed.
//
// The rules are IAM's "Policy elements: Variables and tags" page, read that
// day:
//
//   - They work in Resource, in NotResource and in STRING comparisons of a
//     condition, and only in a document whose Version is 2012-10-17. Under the
//     older language, or with no Version, `${...}` is the characters it is
//     made of.
//   - The name is any single-valued condition key, so what Nimbus can fill in
//     is exactly the keys it can answer. Any other is refused by name, for the
//     requests its statement is about.
//   - A key the request does not carry leaves the variable with no value. The
//     resource then matches nothing; a string comparison fails, and an
//     inverted one succeeds.
//   - ${aws:PrincipalTag/team, 'shared'} gives a value for that case.
//   - ${*}, ${?} and ${$} are those characters and not wildcards, and neither
//     is a * that arrives inside a value.

// variablesVersion is the policy language that has them.
const variablesVersion = "2012-10-17"

// splitVariable cuts the first ${...} out of a text. found is false when there
// is none.
func splitVariable(text string) (before, name, after string, found bool, err error) {
	i := strings.Index(text, "${")
	if i < 0 {
		return text, "", "", false, nil
	}
	end := strings.IndexByte(text[i:], '}')
	if end < 0 {
		return "", "", "", false, fmt.Errorf("the policy variable in %q is never closed", text)
	}
	return text[:i], text[i+2 : i+end], text[i+end+1:], true, nil
}

// variableKey splits `aws:PrincipalTag/team, 'shared'` into its key and its
// default value.
func variableKey(name string) (key, fallback string, hasDefault bool) {
	key, rest, hasDefault := strings.Cut(name, ",")
	rest = strings.TrimSpace(rest)
	if hasDefault && len(rest) >= 2 && rest[0] == '\'' && rest[len(rest)-1] == '\'' {
		rest = rest[1 : len(rest)-1]
	}
	return strings.TrimSpace(key), rest, hasDefault
}

// checkVariables says why a text cannot be filled in, or nil when it can.
func checkVariables(text string) error {
	for {
		_, name, after, found, err := splitVariable(text)
		if err != nil || !found {
			return err
		}
		if key, _, _ := variableKey(name); name != "*" && name != "?" && name != "$" && !answerableKey(strings.ToLower(key)) {
			return fmt.Errorf("the policy variable ${%s} is not supported by Nimbus (supported: %s)",
				name, strings.Join(answerableKeys(), ", "))
		}
		text = after
	}
}

// expandVariables fills a text in. ok is false when a variable has no value.
//
// With literal set, every * and ? that comes out of a variable is written so
// that a glob takes it for itself; the subject has to go through
// literalWildcards too.
func expandVariables(text string, ctx map[string]string, literal bool) (string, bool) {
	var b strings.Builder
	for {
		before, name, after, found, err := splitVariable(text)
		if err != nil {
			return "", false
		}
		b.WriteString(before)
		if !found {
			return b.String(), true
		}
		value := name
		if name != "*" && name != "?" && name != "$" {
			key, fallback, hasDefault := variableKey(name)
			v, present := lookupKey(ctx, key)
			switch {
			case present:
				value = v
			case hasDefault:
				value = fallback
			default:
				return "", false
			}
		}
		if literal {
			value = literalWildcards(value)
		}
		b.WriteString(value)
		text = after
	}
}

// literalWildcards replaces the two wildcard characters with two control
// characters no ARN or tag may hold.
func literalWildcards(s string) string {
	return strings.NewReplacer("*", "\x01", "?", "\x02").Replace(s)
}

// globWithVariables is authz.Glob for a pattern that may hold variables.
func globWithVariables(pattern, subject string, ctx map[string]string) bool {
	if !strings.Contains(pattern, "${") {
		return authz.Glob(pattern, subject)
	}
	p, ok := expandVariables(pattern, ctx, true)
	return ok && authz.Glob(p, literalWildcards(subject))
}

// compileVariables settles a statement's use of them at compile time. A
// variable Nimbus cannot fill in makes the statement unsupported, and its
// resource is widened so that the refusal reaches every request the statement
// might be about: a NotResource of that kind excludes nothing.
func (st *iamStatement) compileVariables() {
	st.variables = true
	for i, p := range st.resources {
		if err := checkVariables(p); err != nil {
			st.unsupported = err
			st.resources[i] = widen(p)
		}
	}
	var kept []string
	for _, p := range st.notResources {
		if err := checkVariables(p); err != nil {
			st.unsupported = err
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) < len(st.notResources) && len(kept) == 0 {
		st.resources = []string{"*"}
	}
	st.notResources = kept
	for i, c := range st.conditions {
		for _, v := range c.values {
			if !strings.Contains(v, "${") {
				continue
			}
			if !strings.HasPrefix(c.op, "string") && !strings.HasPrefix(c.op, "arn") {
				st.unsupported = fmt.Errorf("a policy variable works in a string comparison, not in %s on %s", c.op, c.key)
			} else if err := checkVariables(v); err != nil {
				st.unsupported = err
			}
			st.conditions[i].variables = true
		}
	}
}

// widen replaces every variable in a pattern with a wildcard.
func widen(text string) string {
	before, _, after, found, err := splitVariable(text)
	switch {
	case err != nil:
		return text[:strings.Index(text, "${")] + "*"
	case !found:
		return text
	}
	return before + "*" + widen(after)
}

// filled is the condition with its variables filled in for one request. A
// value whose variable has none is dropped, since nothing equals it: a
// comparison then has one fewer thing to match, and an inverted one is true
// when none are left.
func (c iamCondition) filled(ctx map[string]string) iamCondition {
	if !c.variables {
		return c
	}
	glob := strings.HasSuffix(c.op, "like")
	var values []string
	for _, v := range c.values {
		if out, ok := expandVariables(v, ctx, glob); ok {
			values = append(values, out)
		}
	}
	c.values, c.escaped = values, glob
	return c
}
