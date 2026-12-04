package ui

import (
	"encoding/json"
	"sort"
	"strings"
)

// How a pending change's references are resolved to other pending
// changes, root module and module calls alike. Split from plan.go, which
// reduces the rest of the plan.

// tfModule is one module's configuration: the root, or the module a
// module_calls entry calls. Measured against Terraform 1.16.4:
//
//   - Inside a module, a resource's own address AND its references are
//     RELATIVE to the module and carry no instance keys -- `aws_subnet.a`
//     referring to `aws_vpc.main.id` -- while the change is addressed
//     absolutely, `module.app["a"].aws_subnet.s`. So a reference means
//     nothing until it is qualified by the module INSTANCE the change
//     belongs to.
//   - A `var.X` is set by the CALLER, in module_calls.<name>.expressions.X,
//     written relative to the calling module.
//   - A `module.N.out` (or `module.N[k].out`, keys included) is a module
//     output, in module.outputs.<out>.expression, written relative to
//     that module.
//
// Nothing here is guessed: every hop reads a field Terraform sent, and the
// address finally produced is kept only if it is a pending change.
type tfModule struct {
	Resources []struct {
		Address     string                     `json:"address"`
		Expressions map[string]json.RawMessage `json:"expressions"`
	} `json:"resources"`
	ModuleCalls map[string]struct {
		Expressions map[string]json.RawMessage `json:"expressions"`
		Module      tfModule                   `json:"module"`
	} `json:"module_calls"`
	Outputs map[string]struct {
		Expression json.RawMessage `json:"expression"`
	} `json:"outputs"`
}

// indexModules maps every module's KEYLESS configuration path
// (`module.net.module.sub`) to its configuration.
func indexModules(m *tfModule, path string, out map[string]*tfModule) {
	out[path] = m
	for name := range m.ModuleCalls {
		call := m.ModuleCalls[name]
		indexModules(&call.Module, qualify(path, "module."+name), out)
	}
}

// maxReferenceHops bounds how far a reference is followed through vars and
// outputs. Terraform itself refuses a cycle, so this is only a guard.
const maxReferenceHops = 16

// referencesOf is what one pending change points at, as pending addresses.
//
// Terraform lists both `aws_vpc.main.id` and `aws_vpc.main` for one
// reference, so an address is taken by matching against the changes that
// exist rather than by parsing: trimming ".id" would be a guess about
// attribute names, and a resource called `aws_vpc.id` would break it.
func referencesOf(address, instance string, modules map[string]*tfModule, pending map[string]bool) []string {
	mod := modules[stripKeys(instance)]
	if mod == nil {
		return nil
	}
	local := address
	if instance != "" {
		local = strings.TrimPrefix(address, instance+".")
	}
	// A counted or for_each resource is `aws_subnet.many[0]` as a change
	// and `aws_subnet.many` in the configuration.
	local = stripKeys(local)

	seen := map[string]bool{}
	var list []string
	for _, res := range mod.Resources {
		if res.Address != local {
			continue
		}
		for _, raw := range res.Expressions {
			resolveReferences(instance, expressionReferences(raw), modules, 0, func(candidate string) {
				if !pending[candidate] || seen[candidate] || candidate == address {
					return
				}
				seen[candidate] = true
				list = append(list, candidate)
			})
		}
	}
	sort.Strings(list)
	return list
}

// expressionReferences reads `{"references": [...]}`. An expression may be
// a nested block (an array or an object of further expressions) rather
// than one with references; those simply do not decode, which is not an
// error.
func expressionReferences(raw json.RawMessage) []string {
	var expr struct {
		References []string `json:"references"`
	}
	if json.Unmarshal(raw, &expr) != nil {
		return nil
	}
	return expr.References
}

// resolveReferences turns references written inside the module INSTANCE
// into absolute addresses, following vars to the caller and module outputs
// into the module, and hands each candidate to emit.
func resolveReferences(instance string, refs []string, modules map[string]*tfModule, hops int, emit func(string)) {
	if hops > maxReferenceHops {
		return
	}
	for _, ref := range refs {
		switch {
		case strings.HasPrefix(ref, "var."):
			// Set by the caller, so resolved in the caller.
			if instance == "" {
				continue // a root variable comes from outside the plan
			}
			parent, call := splitLastModule(instance)
			caller := modules[stripKeys(parent)]
			if caller == nil {
				continue
			}
			def, ok := caller.ModuleCalls[call]
			if !ok {
				continue
			}
			name := firstSegment(strings.TrimPrefix(ref, "var."))
			resolveReferences(parent, expressionReferences(def.Expressions[name]), modules, hops+1, emit)

		case strings.HasPrefix(ref, "module."):
			// module.N.out or module.N[k].out: an output of that instance.
			// A bare module.N names no output and is dropped.
			step, rest := moduleStep(ref)
			if !strings.HasPrefix(rest, ".") {
				continue
			}
			child := qualify(instance, step)
			mod := modules[stripKeys(child)]
			if mod == nil {
				continue
			}
			out, ok := mod.Outputs[firstSegment(rest[1:])]
			if !ok {
				continue
			}
			resolveReferences(child, expressionReferences(out.Expression), modules, hops+1, emit)

		default:
			// A resource in this same module instance. each.*, count.*,
			// local.*, data.*, path.* and self land here too and need no
			// case of their own: the plan carries nothing to follow for
			// them, and qualified they can never equal a pending change
			// (a data source's read is not one), so the caller's pending
			// filter drops them. An explicit case for them was written
			// first and an injection removing it broke no test, because
			// it did nothing.
			emit(qualify(instance, ref))
		}
	}
}

func qualify(instance, ref string) string {
	if instance == "" {
		return ref
	}
	return instance + "." + ref
}

// firstSegment is a name up to the next `.` or `[`.
func firstSegment(s string) string {
	if i := strings.IndexAny(s, ".["); i >= 0 {
		return s[:i]
	}
	return s
}

// moduleStep splits `module.N[k].rest` into `module.N[k]` and `.rest`,
// honouring a quoted key that contains a dot or a bracket.
func moduleStep(s string) (string, string) {
	i := len("module.")
	for i < len(s) && s[i] != '.' && s[i] != '[' {
		i++
	}
	if i < len(s) && s[i] == '[' {
		i = skipKey(s, i)
	}
	return s[:i], s[i:]
}

// splitLastModule splits a module instance into its parent instance and
// the name of the last call: `module.net.module.sub` is `module.net` and
// `sub`; `module.app["a"]` is the root and `app`.
func splitLastModule(instance string) (string, string) {
	var steps []string
	for rest := instance; rest != ""; {
		step, after := moduleStep(rest)
		steps = append(steps, step)
		rest = strings.TrimPrefix(after, ".")
	}
	if len(steps) == 0 {
		return "", ""
	}
	last := strings.TrimPrefix(steps[len(steps)-1], "module.")
	return strings.Join(steps[:len(steps)-1], "."), firstSegment(last)
}

// skipKey returns the index just past the `[...]` that starts at i, with a
// quoted key read as a string (escapes included) rather than scanned for
// `]`.
func skipKey(s string, i int) int {
	inQuote := false
	for i++; i < len(s); i++ {
		switch c := s[i]; {
		case inQuote && c == '\\':
			i++
		case c == '"':
			inQuote = !inQuote
		case !inQuote && c == ']':
			return i + 1
		}
	}
	return len(s)
}

// stripKeys removes every instance key: `module.app["a"].aws_subnet.s[0]`
// becomes `module.app.aws_subnet.s`, which is how the configuration names it.
func stripKeys(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '[' {
			i = skipKey(s, i)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
