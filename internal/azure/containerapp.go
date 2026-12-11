package azure

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Container Apps: the first Azure type that runs your code.
//
// Until this, Azure was the only one of the three clouds that could not.
// AWS runs a Lambda in AWS's own base image, GCP runs a Cloud Run service
// in any image the daemon can pull, and Azure ran a Kubernetes cluster and
// a VM and nothing in between.
//
// It cost very little, because both halves already existed:
// `internal/engines/run` pulls an image, publishes a port, waits for it to
// answer and proxies through -- it is behind Cloud Run and knows about no
// cloud -- and `microsoft.app/containerapps` was already in the spec table
// with `ingress.fqdn` declared read-only, so the shape round-tripped and
// only the hook was missing.
//
// Three decisions worth more than the code:
//
//   - **The FQDN carries the environment**, as real Azure's
//     `{app}.{envlabel}.{region}.azurecontainerapps.io` does:
//     `{app}.{envlabel}.{region}.containerapps.nimbus.localhost`. Until
//     2026-12-04 it had ONE label, because a TLS wildcard matches exactly
//     one label and an environment is created while Nimbus runs, so app
//     names had to be unique across environments. The server now mints a
//     wildcard per environment at handshake time (GetCertificate), from
//     the CA it already holds.
//   - **The suffix carries our port**, as `storage` and `keyVaultDns`
//     already do, because 443 needs root to bind.
//   - **Requests are PROXIED rather than sent to the container's port.**
//     A published host port changes every time the container starts, and
//     `fqdn` is a value azurerm puts in state and a person puts in a
//     terminal. Proxying also means every request to an app passes through
//     the activity feed, which is the point of the project -- a request
//     straight to a container port would be invisible. The Cloud Run
//     module makes the same argument at length.

const (
	typeManagedEnvironment = "Microsoft.App/managedEnvironments"
	typeContainerApp       = "Microsoft.App/containerApps"
)

// ContainerAppsSuffix is the DNS suffix container apps answer under. One
// label of app name goes in front of it.
const ContainerAppsSuffix = "containerapps.nimbus.localhost"

// DefaultContainerAppPortBase is the first host port tried for an app,
// above the range Cloud Run uses so the two clouds' containers never race
// for one.
const DefaultContainerAppPortBase = 9500

// containerAppsSuffix is the suffix with our port on it, which is what a
// client actually connects to.
func (s *Server) containerAppsSuffix() string {
	return withPort(ContainerAppsSuffix, s.cfg.PublicURL)
}

func registerContainerAppHooks(s *Server) {
	s.registerHook(typeManagedEnvironment, Hook{
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props := body["properties"].(map[string]any)
			// The domain every app in this environment answers under:
			// {envlabel}.{region}.{suffix}, as real Azure's is
			// {envlabel}.{region}.azurecontainerapps.io. Derived from the
			// id and the location, never generated, because azurerm reads
			// it back and compares -- and a location cannot change, so it
			// cannot move. The certificate for it is minted at handshake
			// time (GetCertificate), because a wildcard covers one label.
			props["defaultDomain"] = withPort(envDomain(t.ID, t.Name, str(body["location"])), s.cfg.PublicURL)
			// A static IP is read back and must not move. Derived from
			// the id, like every other value a client compares.
			props["staticIp"] = "127.0.0.1"
			setDefault(props, "zoneRedundant", false)
			return nil
		},
		// Deleting an environment takes its apps with it, which the
		// store's cascade already does by ID prefix -- an app's ParentID
		// is its resource group, not its environment, so the apps are
		// stopped by their own Deprovision rather than by this.
	})

	s.registerHook(typeContainerApp, Hook{
		Backing:   "real",
		BeforePut: beforeContainerAppPut,
		// The create is long-running for real: it pulls an image. Without
		// this the apply finishes while the pull is still going and a
		// curl against the fqdn finds nothing -- the lesson the VM
		// learned, where `nimbus ssh` right after a successful apply
		// found no container.
		Provision:   provisionContainerApp,
		Deprovision: deprovisionContainerApp,
	})
}

// dropNulls removes every null-valued member from v, at any depth, in place.
//
// `az containerapp create` (az 2.90.0) serialises every model field it does
// not set as an explicit JSON null -- `"env": null`, `"command": null`,
// `"scale": null` and a dozen more -- and Nimbus stored and echoed the body
// as sent. az's own output transformer (containerapp/_transformers.py
// transform_sensitive_values) then does `if "env" in container: for env in
// container["env"]`, which is true for a present null, so a create that
// worked exited non-zero with `TypeError: 'NoneType' object is not
// iterable`. Measured 2026-12-11. A null here means "not set", so dropping
// it changes nothing a client set, and the response carries only what was.
// az works against real Azure, so real ARM cannot echo these nulls; what it
// returns instead -- the field absent, or an empty value -- is NOT measured,
// and absent is the choice that invents nothing. The neighbour of "an empty
// object echoed back is not the same as absent" (vm.go). Scoped to the
// container-app hook: no general helper existed, and no other type has been
// measured failing this way.
func dropNulls(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if e == nil {
				delete(x, k)
				continue
			}
			dropNulls(e)
		}
	case []any:
		for _, e := range x {
			dropNulls(e)
		}
	}
}

// beforeContainerAppPut fills everything azurerm reads back.
//
// spec.go fills provisioningState, etags, GUIDs and empty arrays, and
// leaves a read-only STRING alone -- so every one of these would otherwise
// be absent, read as "" in state, and plan forever. All of them are
// derived from the resource id, never generated, because azurerm compares
// them between reads.
func beforeContainerAppPut(s *Server, t target, body, existing map[string]any) *armError {
	dropNulls(body)
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}

	image := containerAppImage(props)
	if image == "" {
		return &armError{400, "InvalidContainerApp",
			"A container app needs properties.template.containers[0].image."}
	}

	// An app with no ingress block is not externally reachable in real
	// Azure and gets no fqdn, so neither the configuration object nor the
	// ingress one is created here. Inventing them would be the thing
	// TestSpecDefaultsDoNotInventNestedObjects exists to catch -- it
	// caught exactly this -- and a client would then see configuration it
	// never wrote and plan it away.
	// An app's environment has two names: managedEnvironmentId, which
	// azurerm sends and the 2025-07-01 spec marks "Deprecated", and
	// environmentId, which `az containerapp create` sends -- and which
	// `az containerapp logs show` parses, failing with `KeyError: 'name'`
	// when it is absent (containerapp/_validators.py,
	// _ping_containerapp_if_need). Each is filled from the other when only
	// one was sent; one the client did send is kept as sent. Returning
	// both is Nimbus's choice: Microsoft's example responses were not
	// checked.
	mirrorEnvironmentID(props)

	domain := s.appDomain(props)
	if cfg, ok := props["configuration"].(map[string]any); ok {
		if ingress, ok := cfg["ingress"].(map[string]any); ok {
			ingress["fqdn"] = t.Name + "." + domain
		}
	}

	// A revision name in Azure is `{app}--{suffix}`, and the suffix moves
	// when the template changes. Nimbus derives it from the id alone, so
	// it is stable: nothing here runs more than one revision, and a
	// changing name would be a diff with nothing behind it.
	revision := t.Name + "--" + k3s.StableHex(strings.ToLower(t.ID)+"/revision", 4)
	props["latestRevisionName"] = revision
	props["latestReadyRevisionName"] = revision
	props["latestRevisionFqdn"] = revision + "." + domain
	props["runningStatus"] = "Running"
	// Keyed by what makes an app unique in ARM -- subscription, group and
	// name -- in the shape real Azure uses
	// (`.../subscriptions/{sub}/resourceGroups/{rg}/containerApps/{name}/eventstream`).
	// It was the name alone, so two apps called "web" in two environments
	// shared one URL. Not the FQDN: an app with no ingress has none and
	// still has an event stream. t carries the casing the app was created
	// with, so an update in other casing does not move it. Served by
	// serveContainerAppStream (containerapp_logs.go).
	props["eventStreamEndpoint"] = s.cfg.PublicURL + "/_nimbus/containerapps/subscriptions/" +
		t.Subscription + "/resourceGroups/" + t.ResourceGroup + "/containerApps/" + t.Name + "/eventstream"
	props["customDomainVerificationId"] = k3s.StableHex(strings.ToLower(t.ID)+"/customdomain", 16)
	props["outboundIpAddresses"] = []any{"127.0.0.1"}
	setDefault(props, "workloadProfileName", "Consumption")
	return nil
}

// mirrorEnvironmentID fills whichever of an app's two environment fields
// is missing from the other.
func mirrorEnvironmentID(props map[string]any) {
	managed, current := str(props["managedEnvironmentId"]), str(props["environmentId"])
	switch {
	case managed == "" && current != "":
		props["managedEnvironmentId"] = current
	case current == "" && managed != "":
		props["environmentId"] = managed
	}
}

// containerAppImage is the image of the FIRST container in the template,
// which is the one whose port is published and which the FQDN reaches.
//
// The rest become sidecars -- see containerAppSidecars.
func containerAppImage(props map[string]any) string {
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 {
		return ""
	}
	first, _ := containers[0].(map[string]any)
	return str(first["image"])
}

// containerAppEnv reads the FIRST container's environment, which is the
// one the app's own image gets. A sidecar's is its own, read the same way
// by containerAppSidecars -- they are separate containers with separate
// configuration, and mixing them would hand each the other's variables.
func containerAppEnv(props map[string]any) map[string]string {
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 {
		return map[string]string{}
	}
	first, _ := containers[0].(map[string]any)
	return envFrom(first)
}

// containerAppCommand reads the FIRST container's `command` or `args`.
//
// The engine runs a service as `docker run IMAGE command... args...`, the
// shape Cloud Run's containerCommand feeds it, so the image's ENTRYPOINT
// stays and both replace its CMD. Real Container Apps follow Kubernetes,
// where `command` replaces the entrypoint; the two agree for an image whose
// entrypoint ends in `exec "$@"`, as nginx:alpine's does, and for
// `args` alone. Until 2026-12-05 only sidecars had theirs: the main
// container ran the image's own command whatever the template said.
func containerAppCommand(props map[string]any, field string) []string {
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) == 0 {
		return nil
	}
	first, _ := containers[0].(map[string]any)
	return stringsFrom(first[field])
}

// containerAppPort is what the image listens on inside the container.
// Azure calls it targetPort; the engine defaults to 8080, which is Cloud
// Run's convention and wrong for most Azure examples, so an explicit
// targetPort matters here.
func containerAppPort(props map[string]any) int {
	cfg, _ := props["configuration"].(map[string]any)
	ingress, _ := cfg["ingress"].(map[string]any)
	if ingress == nil {
		return run.DefaultContainerPort
	}
	switch v := ingress["targetPort"].(type) {
	case float64:
		if v > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return run.DefaultContainerPort
}

func provisionContainerApp(s *Server, t target, body map[string]any) error {
	props, _ := body["properties"].(map[string]any)
	image := containerAppImage(props)
	if image == "" {
		return fmt.Errorf("the container app has no image")
	}

	svc := &run.Service{
		ResourceID:    t.ID,
		Name:          t.Name,
		Image:         image,
		Command:       containerAppCommand(props, "command"),
		Args:          containerAppCommand(props, "args"),
		Env:           containerAppEnv(props),
		ContainerPort: containerAppPort(props),
		Sidecars:      containerAppSidecars(props),
		Replicas:      containerAppReplicas(props),
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ClusterTimeout)
	defer cancel()
	if err := s.apps.Start(ctx, svc); err != nil {
		return err
	}
	return nil
}

func deprovisionContainerApp(s *Server, t target) {
	svc := s.apps.Get(t.ID)
	if svc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ClusterTimeout)
	defer cancel()
	s.apps.Stop(ctx, svc)
	s.apps.Forget(t.ID)
}

// --- the data plane --------------------------------------------------------

// parseAppHost recognises an app's own hostname.
//
// Exactly ONE label before the suffix, because that is all a wildcard
// certificate can cover -- and because the plain ARM host must not be
// mistaken for an app, or every ARM call would be shadowed. The same
// shape as storage.ParseHost and keyvault.ParseHost, which run before
// this one.
func parseAppHost(host, suffix string) (name string, ok bool) {
	h := strings.ToLower(stripHostPort(host))
	sfx := strings.ToLower(stripHostPort(suffix))
	if !strings.HasSuffix(h, "."+sfx) {
		return "", false
	}
	name = strings.TrimSuffix(h, "."+sfx)
	if name == "" || strings.Contains(name, ".") {
		return "", false
	}
	return name, true
}

// serveContainerApp proxies a request through to the app's container.
func (s *Server) serveContainerApp(w http.ResponseWriter, r *http.Request, host string) string {
	name := strings.ToLower(stripHostPort(host))
	svc := s.appForHost(host)
	if svc == nil {
		// Two cases, both 404 to a browser: no app has this fqdn, or its
		// container is not running. The message names the host, because
		// with environments in the name a typo in the middle of it is
		// the likelier mistake.
		writeError(w, 404, "ContainerAppNotFound",
			"No running container app answers on %q. Check the app's ingress fqdn, or `docker ps` "+
				"if it was expected to be up.", name)
		return "container app " + name + ": not running"
	}
	if err := s.apps.Proxy(w, r, svc, ""); err != nil {
		return "container app " + name + ": " + err.Error()
	}
	return ""
}

// stripHostPort drops a ":port" from a host, leaving the name.
func stripHostPort(host string) string {
	if i := strings.LastIndex(host, ":"); i >= 0 && !strings.Contains(host[i:], "]") {
		return host[:i]
	}
	return host
}

// containerAppAction answers the POST actions on a container app.
//
// `listSecrets` is the one that matters, and it is measured rather than
// guessed: azurerm calls it immediately after creating an app, and Nimbus
// answered the generic `{}` with "unimplemented action" in the activity
// feed. The apply did not fail -- the provider tolerates a secretless
// response -- but a red line for something that is working trains people
// to ignore the colour, which is exactly the argument the S3
// sub-resources and Key Vault's certificate contacts already made.
//
// An app with no secrets has an empty `value` list, not a missing one: a
// client iterates it without checking.
func (s *Server) containerAppAction(t target) (any, bool) {
	res, err := s.store.Get(t.ID)
	if err != nil || !eq(res.Type, typeContainerApp) {
		return nil, false
	}
	switch {
	case eq(t.Action, "listSecrets"):
		return map[string]any{"value": []any{}}, true
	case eq(t.Action, "getAuthToken"):
		// `az containerapp logs show` reads properties.token from this
		// and fails with KeyError: 'properties' on the generic {}.
		return s.containerAppAuthToken(res), true
	}
	return nil, false
}

// containerAppSidecars is every container in the template after the first.
//
// Real Container Apps run them as a GROUP sharing one network namespace,
// so they reach each other on localhost -- which is the whole reason to
// write a sidecar. Nimbus ran only the first one and stored the rest, so
// an app with a cache or a log shipper beside it applied cleanly, reported
// Succeeded and behaved as though half its configuration was absent. That
// is worse than an error, because nothing said so.
//
// The first container is excluded rather than marked: it owns the
// namespace and the published port, and the engine treats it differently
// for exactly that reason.
func containerAppSidecars(props map[string]any) []run.Sidecar {
	template, _ := props["template"].(map[string]any)
	containers, _ := template["containers"].([]any)
	if len(containers) < 2 {
		return nil
	}
	var out []run.Sidecar
	for i, raw := range containers[1:] {
		c, _ := raw.(map[string]any)
		image := str(c["image"])
		if image == "" {
			// Skipped rather than started: docker would refuse an empty
			// image with an error naming nothing anyone could act on.
			continue
		}
		name := str(c["name"])
		if name == "" {
			// A container's NAME is optional in the ARM body but not here:
			// the Docker container name is derived from it, so two unnamed
			// sidecars would collide. Positional, which is stable across
			// reads of the same template.
			name = fmt.Sprintf("sidecar-%d", i+1)
		}
		out = append(out, run.Sidecar{
			Name:    name,
			Image:   image,
			Command: stringsFrom(c["command"]),
			Args:    stringsFrom(c["args"]),
			Env:     envFrom(c),
		})
	}
	return out
}

// stringsFrom reads a JSON array of strings, which is how ARM spells a
// container's command and args.
func stringsFrom(v any) []string {
	raw, _ := v.([]any)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// envFrom reads one container's environment. Azure's shape is a list of
// {name, value} rather than a map, like GCE's metadata items.
func envFrom(c map[string]any) map[string]string {
	out := map[string]string{}
	entries, _ := c["env"].([]any)
	for _, raw := range entries {
		e, _ := raw.(map[string]any)
		if name := str(e["name"]); name != "" {
			out[name] = str(e["value"])
		}
	}
	return out
}

// containerAppReplicas is how many copies of the group to run.
//
// Azure's `template.scale` has minReplicas and maxReplicas. The MINIMUM is
// what Nimbus can honour, because it is a promise about what is running
// without reference to traffic; maxReplicas is a ceiling for autoscaling,
// and nothing here measures load to scale against. Treating a maximum as
// a count would start containers nobody asked for.
//
// A number read back from JSON is a float64 and the same number set in Go
// is an int, so both are accepted -- the trap GCP's node count fell into,
// where every test passed and gcloud reported one node for a cluster of
// three.
func containerAppReplicas(props map[string]any) int {
	template, _ := props["template"].(map[string]any)
	scale, _ := template["scale"].(map[string]any)
	if scale == nil {
		return 1
	}
	switch v := scale["minReplicas"].(type) {
	case float64:
		if v >= 1 {
			return int(v)
		}
	case int:
		if v >= 1 {
			return v
		}
	}
	// minReplicas 0 is scale-to-zero, which Nimbus cannot do: there is no
	// request to wake a container up, because the proxy needs something to
	// forward to. One running copy is the nearest honest answer.
	return 1
}

// --- the environment's domain ------------------------------------------------

// envDomain is an environment's default domain without our port:
// {envlabel}.{region}.containerapps.nimbus.localhost.
//
// The label is the environment's name, lower-cased and cut to what a
// hostname allows, then eight hex characters derived from its resource
// id. Real Azure's is a generated word pair and a hash
// (`happyhill-70162bb9`); the name is used instead so a person can tell
// which environment a hostname belongs to, and the hash is what keeps two
// environments of one name in different groups apart.
func envDomain(id, name, location string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.' || r == ' ':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
	}
	label := strings.Trim(b.String(), "-")
	// A DNS label is at most 63 characters, and the hash takes nine.
	if len(label) > 54 {
		label = strings.TrimRight(label[:54], "-")
	}
	hash := k3s.StableHex(strings.ToLower(id)+"/defaultdomain", 4)
	if label == "" {
		label = hash
	} else {
		label += "-" + hash
	}
	region := strings.ToLower(strings.ReplaceAll(location, " ", ""))
	if region == "" {
		region = "local"
	}
	return label + "." + region + "." + ContainerAppsSuffix
}

// appDomain is the domain an app's fqdn is built under: its environment's
// STORED defaultDomain, so the two always agree. An environment written
// before environments had a domain of their own reports the shared suffix
// and its apps keep the one-label shape until it is rewritten; an app
// whose environment cannot be found gets the shared suffix too, rather
// than a domain no environment owns.
func (s *Server) appDomain(props map[string]any) string {
	envID := str(props["managedEnvironmentId"])
	if envID == "" {
		envID = str(props["environmentId"])
	}
	if envID != "" {
		if res, err := s.store.Get(envID); err == nil {
			var env map[string]any
			if json.Unmarshal(res.Body, &env) == nil {
				ep, _ := env["properties"].(map[string]any)
				if d := str(ep["defaultDomain"]); d != "" {
					return d
				}
			}
		}
	}
	return s.containerAppsSuffix()
}

// isContainerAppsHost reports whether host is under the container apps
// suffix at all -- which decides that a request is for an app rather than
// for ARM, before anything asks WHICH app.
func (s *Server) isContainerAppsHost(host string) bool {
	return strings.HasSuffix(strings.ToLower(stripHostPort(host)), "."+ContainerAppsSuffix)
}

// appForHost finds the running app whose STORED fqdn is host, ignoring case
// and port.
//
// Never by name: two environments may each hold an app called web, and a
// name match answers whichever comes first -- measured, every request
// reached the same one. Matching the stored fqdn is also what keeps an app
// written before environments had domains reachable at the one-label name
// it was given, with no migration.
func (s *Server) appForHost(host string) *run.Service {
	want := strings.ToLower(stripHostPort(host))
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeContainerApp) }) {
		if strings.ToLower(hostOnly(containerAppFQDN(res.Body))) == want {
			return s.apps.Get(res.ID)
		}
	}
	return nil
}

// GetCertificate is a tls.Config.GetCertificate callback that mints a
// certificate for a live environment's apps:
// `*.{envlabel}.{region}.containerapps.nimbus.localhost`.
//
// Only for a server name exactly ONE label under a domain some
// environment in the store reports, so a client cannot obtain a
// certificate for a name it chose. Anything else answers nil, which makes
// the TLS stack use the server's own certificate -- the ARM host, the data
// planes, and the shared one-label suffix that older environments still
// report are all covered by that one.
func (s *Server) GetCertificate(m *core.Minter) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		name := strings.ToLower(hello.ServerName)
		_, parent, ok := strings.Cut(name, ".")
		if !ok || !strings.HasSuffix(parent, "."+ContainerAppsSuffix) {
			return nil, nil
		}
		for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeManagedEnvironment) }) {
			var env map[string]any
			if json.Unmarshal(res.Body, &env) != nil {
				continue
			}
			ep, _ := env["properties"].(map[string]any)
			if strings.ToLower(hostOnly(str(ep["defaultDomain"]))) == parent {
				return m.Mint("*." + parent)
			}
		}
		return nil, nil
	}
}
