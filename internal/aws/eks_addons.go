package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// EKS add-ons: the four whose work a cluster here really does.
//
// CoreDNS and metrics-server are Deployments k3s installs from manifests it
// carries, and an add-on installs, configures and removes those. kube-proxy and
// pod networking are part of the k3s process itself, on every node: there is
// nothing to install or take away, so those two add-ons are a record, with
// nothing that can be configured. Every other add-on would need an image and
// an AWS service this has not got, and is refused by name.
//
// docs.aws.amazon.com/eks/latest/userguide/eks-add-ons.html and
// workloads-add-ons-available-eks.html, read 2026-12-23.

type eksAddonKind struct {
	version string // of what k3s v1.34.12 runs, which is measured from its manifests
	typ     string
	owner   string
	// manifest is where k3s keeps it, and deployment what it is called.
	// Neither for what is part of k3s itself.
	manifest, deployment string
}

const (
	k3sManifests = "/var/lib/rancher/k3s/server/manifests/"
	// deploymentsPath is where both Deployments are.
	deploymentsPath = "/apis/apps/v1/namespaces/kube-system/deployments/"
)

var eksAddons = map[string]eksAddonKind{
	"coredns":        {version: "v1.14.7-eksbuild.1", typ: "networking", owner: "aws", manifest: "coredns.yaml", deployment: "coredns"},
	"kube-proxy":     {version: "v" + k3s.DefaultVersion + "-eksbuild.1", typ: "networking", owner: "aws"},
	"metrics-server": {version: "v0.9.0-eksbuild.1", typ: "observability", owner: "community", manifest: "metrics-server", deployment: "metrics-server"},
	// The number is the real add-on's, whose work k3s's own flannel does.
	"vpc-cni": {version: "v1.20.4-eksbuild.1", typ: "networking", owner: "aws"},
}

type eksAddon struct {
	AddonName             string            `json:"addonName"`
	ClusterName           string            `json:"clusterName"`
	Status                string            `json:"status"`
	AddonVersion          string            `json:"addonVersion"`
	Health                eksHealth         `json:"health"`
	AddonArn              string            `json:"addonArn"`
	CreatedAt             float64           `json:"createdAt"`
	ModifiedAt            float64           `json:"modifiedAt"`
	ServiceAccountRoleArn string            `json:"serviceAccountRoleArn,omitempty"`
	ConfigurationValues   string            `json:"configurationValues,omitempty"`
	Tags                  map[string]string `json:"tags,omitempty"`
	Publisher             string            `json:"publisher"`
	Owner                 string            `json:"owner"`

	// Applied is the configuration the cluster has, which is not the one asked
	// for until the change is made.
	Applied string `json:"nimbusApplied,omitempty"`
	// Preserve is what a delete under way was told about the software.
	Preserve bool        `json:"nimbusPreserve,omitempty"`
	Updates  []eksUpdate `json:"nimbusUpdates,omitempty"`
}

func (a eksAddon) public() eksAddon {
	a.Applied, a.Preserve, a.Updates = "", false, nil
	return a
}

func (s *Server) eksAddonARN(cluster, name string) string {
	id := stableID("addon/"+cluster+"/"+name, 32)
	return arn("eks", s.cfg.Region, s.cfg.AccountID, fmt.Sprintf("addon/%s/%s/%s-%s-%s-%s-%s",
		cluster, name, id[:8], id[8:12], id[12:16], id[16:20], id[20:]))
}

func (s *Server) loadAddon(cluster, name string) (*eksAddon, *apiError) {
	if _, aerr := s.loadEKSCluster(cluster); aerr != nil {
		return nil, aerr
	}
	res, err := s.store.Get(s.eksAddonARN(cluster, name))
	if err != nil {
		return nil, errorf(404, "ResourceNotFoundException", "No addon: %s found in cluster: %s", name, cluster)
	}
	var a eksAddon
	if err := json.Unmarshal(res.Body, &a); err != nil {
		return nil, &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return &a, nil
}

func (s *Server) serveAddons(w http.ResponseWriter, r *http.Request, parts []string) *apiError {
	cluster := parts[1]
	switch {
	case len(parts) == 3 && r.Method == http.MethodPost:
		return s.createAddon(w, r, cluster)
	case len(parts) == 3 && r.Method == http.MethodGet:
		return s.listEKSChildren(w, cluster, typeEKSAddon, "addons")
	case len(parts) == 4 && r.Method == http.MethodGet:
		return s.describeAddon(w, r, cluster, parts[3])
	case len(parts) == 4 && r.Method == http.MethodDelete:
		return s.deleteAddon(w, r, cluster, parts[3])
	case len(parts) == 5 && parts[4] == "update" && r.Method == http.MethodPost:
		return s.updateAddon(w, r, cluster, parts[3])
	}
	return errorf(404, "ResourceNotFoundException", "Nimbus does not implement %s %s for EKS yet", r.Method, r.URL.Path)
}

func unknownAddon(name string) *apiError {
	return eksInvalid("Addon %s specified is not supported by Nimbus, which has %s", name, strings.Join(sortedKeys(eksAddons), ", "))
}

// eksAddonSettings is what a create and an update have in common.
type eksAddonSettings struct {
	AddonVersion          string  `json:"addonVersion"`
	ServiceAccountRoleArn *string `json:"serviceAccountRoleArn"`
	ResolveConflicts      string  `json:"resolveConflicts"`
	ConfigurationValues   *string `json:"configurationValues"`
}

var refusedOfAddons = map[string]string{
	"podIdentityAssociations": "there is no EKS Pod Identity agent; use an IAM role for a service account",
	"namespaceConfig":         "these add-ons are in kube-system",
}

func (set eksAddonSettings) check(name string) *apiError {
	kind, ok := eksAddons[name]
	switch {
	case !ok:
		return unknownAddon(name)
	case set.AddonVersion != "" && set.AddonVersion != kind.version:
		return eksInvalid("Addon version specified is not supported: %s %s. Nimbus has %s", name, set.AddonVersion, kind.version)
	case !slices.Contains([]string{"", "NONE", "OVERWRITE", "PRESERVE"}, set.ResolveConflicts):
		return eksInvalid("resolveConflicts must be OVERWRITE, NONE or PRESERVE")
	case set.ServiceAccountRoleArn != nil && *set.ServiceAccountRoleArn != "" && !strings.Contains(*set.ServiceAccountRoleArn, ":role/"):
		return eksInvalid("serviceAccountRoleArn must be the ARN of an IAM role")
	}
	if set.ConfigurationValues != nil {
		if _, err := addonPatch(name, *set.ConfigurationValues); err != nil {
			return eksInvalid("ConfigurationValue provided in request is not supported: %v", err)
		}
	}
	return nil
}

func (s *Server) createAddon(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	var req struct {
		AddonName string            `json:"addonName"`
		Tags      map[string]string `json:"tags"`
		eksAddonSettings
	}
	if aerr := readEKS(r, &req, refusedOfAddons); aerr != nil {
		return aerr
	}
	if _, aerr := s.activeEKSCluster(cluster); aerr != nil {
		return aerr
	}
	if aerr := req.check(req.AddonName); aerr != nil {
		return aerr
	}
	if s.store.Exists(s.eksAddonARN(cluster, req.AddonName)) {
		return errorf(409, "ResourceInUseException", "Addon already exists.")
	}
	kind := eksAddons[req.AddonName]
	a := &eksAddon{AddonName: req.AddonName, ClusterName: cluster, Status: "CREATING", AddonVersion: kind.version,
		AddonArn: s.eksAddonARN(cluster, req.AddonName), CreatedAt: epoch(), ModifiedAt: epoch(), Tags: req.Tags,
		Publisher: "eks", Owner: kind.owner}
	req.eksAddonSettings.onto(a)
	if aerr := s.saveEKSChild(cluster, typeEKSAddon, a.AddonArn, a.AddonName, a); aerr != nil {
		return aerr
	}
	s.background(func() { s.provisionAddon(cluster, a.AddonName) })
	writeJSON(w, 200, map[string]any{"addon": a.public()})
	return nil
}

func (set eksAddonSettings) onto(a *eksAddon) {
	if set.ServiceAccountRoleArn != nil {
		a.ServiceAccountRoleArn = *set.ServiceAccountRoleArn
	}
	if set.ConfigurationValues != nil {
		a.ConfigurationValues = *set.ConfigurationValues
	}
}

func (s *Server) updateAddon(w http.ResponseWriter, r *http.Request, cluster, name string) *apiError {
	var req eksAddonSettings
	if aerr := readEKS(r, &req, refusedOfAddons); aerr != nil {
		return aerr
	}
	if _, aerr := s.loadAddon(cluster, name); aerr != nil {
		return aerr
	}
	if aerr := req.check(name); aerr != nil {
		return aerr
	}
	update := newEKSUpdate("AddonUpdate")
	update.param("AddonVersion", req.AddonVersion)
	update.param("ResolveConflicts", req.ResolveConflicts)
	if req.ServiceAccountRoleArn != nil {
		update.param("ServiceAccountRoleArn", *req.ServiceAccountRoleArn)
	}
	if req.ConfigurationValues != nil {
		update.param("ConfigurationValues", *req.ConfigurationValues)
	}
	var aerr *apiError
	if err := updateTyped(s, s.eksAddonARN(cluster, name), func(a *eksAddon) {
		if slices.Contains([]string{"CREATING", "UPDATING", eksDeleting}, a.Status) {
			aerr = errorf(409, "ResourceInUseException", "Addon %s cannot be updated as it is currently in %s state", name, a.Status)
			return
		}
		req.onto(a)
		a.Status, a.ModifiedAt, a.Updates = "UPDATING", epoch(), update.onto(a.Updates)
	}); err != nil {
		return notFoundJSON("addon", name)
	}
	if aerr != nil {
		return aerr
	}
	s.background(func() { s.provisionAddon(cluster, name) })
	writeJSON(w, 200, map[string]any{"update": update})
	return nil
}

func (s *Server) describeAddon(w http.ResponseWriter, r *http.Request, cluster, name string) *apiError {
	a, aerr := s.loadAddon(cluster, name)
	if aerr != nil {
		return aerr
	}
	// Unhealthy is how it was found, and may be over -- unless the cluster
	// refused the configuration: then what is healthy is the one before.
	if cl := s.clusterByName(cluster); a.Status == "DEGRADED" && a.Applied == a.ConfigurationValues && cl != nil && s.addonHealth(r.Context(), cl, eksAddons[name]) == nil {
		s.settleAddon(a.AddonArn, a.Applied, nil)
		if a, aerr = s.loadAddon(cluster, name); aerr != nil {
			return aerr
		}
	}
	writeJSON(w, 200, map[string]any{"addon": a.public()})
	return nil
}

func (s *Server) deleteAddon(w http.ResponseWriter, r *http.Request, cluster, name string) *apiError {
	a, aerr := s.loadAddon(cluster, name)
	if aerr != nil {
		return aerr
	}
	first, keep := a.Status != eksDeleting, r.URL.Query().Get("preserve") == "true"
	a.Status = eksDeleting
	s.setEKSClusterFields(a.AddonArn, map[string]any{"status": eksDeleting, "nimbusPreserve": keep})
	if first {
		s.background(func() { s.finishAddonDelete(cluster, a.AddonArn, name, keep) })
	}
	writeJSON(w, 200, map[string]any{"addon": a.public()})
	return nil
}

func (s *Server) finishAddonDelete(cluster, arn, name string, keep bool) {
	ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
	defer cancel()
	// A cluster that does not answer is on its way out with everything in it.
	if cl := s.clusterByName(cluster); cl != nil && !keep {
		_ = s.removeAddonSoftware(ctx, cl, eksAddons[name])
	}
	_, _ = s.store.Delete(arn)
}

// provisionAddon has the cluster run the add-on as it is asked for, and waits
// for that to be healthy.
func (s *Server) provisionAddon(cluster, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	a, aerr := s.loadAddon(cluster, name)
	if aerr != nil || a.Status == eksDeleting {
		return
	}
	cl := s.clusterByName(cluster)
	if cl == nil {
		s.settleAddon(a.AddonArn, a.Applied, fmt.Errorf("cluster %s is not running", cluster))
		return
	}
	kind := eksAddons[name]
	err := s.installAddon(ctx, cl, kind, name, a.Applied, a.ConfigurationValues)
	if err != nil {
		s.settleAddon(a.AddonArn, a.Applied, err)
		return
	}
	for deadline := time.Now().Add(addonPatience); ; {
		if err = s.addonHealth(ctx, cl, kind); err == nil || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
		case <-s.life.Done():
			return // the next Nimbus finishes it
		case <-time.After(time.Second):
		}
	}
	s.settleAddon(a.AddonArn, a.ConfigurationValues, err)
}

// addonPatience is how long an add-on may take to have its replicas.
var addonPatience = 2 * time.Minute

func (s *Server) settleAddon(arn, applied string, failed error) {
	_ = updateTyped(s, arn, func(a *eksAddon) {
		if a.Status == eksDeleting {
			return
		}
		a.Status, a.Health, a.Applied, a.ModifiedAt = "ACTIVE", eksHealth{}, applied, epoch()
		if failed != nil {
			a.Status, a.Health = "DEGRADED", eksIssue("InsufficientNumberOfReplicas", failed.Error(), a.AddonName)
		}
		settleUpdates(a.Updates, "InsufficientNumberOfReplicas", failed)
	})
}

// installAddon applies k3s's own manifest and the configuration over it.
//
// k3s is told to leave the manifest alone first, with the .skip file it looks
// for. It would otherwise put its own back whenever the server restarts, and
// the configuration with it (measured on v1.34.12: a memory limit of 200Mi was
// 170Mi again after a restart).
func (s *Server) installAddon(ctx context.Context, cl *k3s.Cluster, kind eksAddonKind, name, old, now string) error {
	if kind.manifest == "" {
		return nil
	}
	was, _ := addonPatch(name, old)
	want, err := addonPatch(name, now)
	if err != nil {
		return err
	}
	if err := s.skipManifest(ctx, cl, kind); err != nil {
		return err
	}
	// What is no longer configured comes off, and then the manifest puts back
	// what it had there.
	if undo := nullsFor(was, want); len(undo) > 0 {
		if err := s.patchDeployment(ctx, cl, kind, undo); err != nil {
			return err
		}
	}
	if _, err := s.k3s.Docker().Exec(ctx, cl.Container, "kubectl", "apply", "-f", k3sManifests+kind.manifest); err != nil {
		return fmt.Errorf("installing %s: %w", name, err)
	}
	if len(want) > 0 {
		return s.patchDeployment(ctx, cl, kind, want)
	}
	return nil
}

func (s *Server) patchDeployment(ctx context.Context, cl *k3s.Cluster, kind eksAddonKind, patch map[string]any) error {
	if err := s.k3s.Call(ctx, cl, "PATCH", deploymentsPath+kind.deployment+"?patch=strategic", patch, nil); err != nil {
		return fmt.Errorf("configuring %s: %w", kind.deployment, err)
	}
	return nil
}

// removeAddonSoftware takes an add-on's Deployment and all that goes with it
// out of the cluster, for good.
func (s *Server) removeAddonSoftware(ctx context.Context, cl *k3s.Cluster, kind eksAddonKind) error {
	if kind.manifest == "" {
		return nil
	}
	if err := s.skipManifest(ctx, cl, kind); err != nil {
		return err
	}
	_, err := s.k3s.Docker().Exec(ctx, cl.Container, "kubectl", "delete", "-f", k3sManifests+kind.manifest, "--ignore-not-found", "--wait=false")
	return err
}

// skipManifest waits for the manifest first: a cluster's API answers a few
// seconds before k3s has written them out. Then it lets a pass k3s may have
// begun over them end, so nothing is applied after this returns.
func (s *Server) skipManifest(ctx context.Context, cl *k3s.Cluster, kind eksAddonKind) error {
	path := k3sManifests + kind.manifest
	_, err := s.k3s.Docker().Exec(ctx, cl.Container, "sh", "-c", "n=0; until [ -e "+path+" ]; do n=$((n+1)); [ $n -lt 60 ] || exit 1; sleep 1; done; "+
		"[ -e "+path+".skip ] && exit 0; touch "+path+".skip; for f in $(find "+path+" -name '*.yaml'); do touch $f.skip; done; sleep 3")
	if err != nil {
		return fmt.Errorf("k3s has no manifest for %s: %w", kind.deployment, err)
	}
	return nil
}

// addonHealth is nil when the add-on has the replicas it should.
func (s *Server) addonHealth(ctx context.Context, cl *k3s.Cluster, kind eksAddonKind) error {
	if kind.deployment == "" {
		return nil
	}
	var d struct {
		Metadata struct {
			Generation int `json:"generation"`
		} `json:"metadata"`
		Spec struct {
			Replicas *int `json:"replicas"`
		} `json:"spec"`
		Status struct {
			ObservedGeneration int `json:"observedGeneration"`
			UpdatedReplicas    int `json:"updatedReplicas"`
			AvailableReplicas  int `json:"availableReplicas"`
		} `json:"status"`
	}
	if err := s.k3s.Call(ctx, cl, "GET", deploymentsPath+kind.deployment, nil, &d); err != nil {
		return err
	}
	want := 1
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	if d.Status.ObservedGeneration < d.Metadata.Generation || d.Status.UpdatedReplicas < want || d.Status.AvailableReplicas < want {
		return fmt.Errorf("The add-on is unhealthy because it doesn't have the desired number of replicas: %d of %d", d.Status.AvailableReplicas, want)
	}
	return nil
}

// --- configuration --------------------------------------------------------

// addonFields is where each configuration value goes in the Deployment. The
// names are the real add-ons'.
var addonFields = map[string][]string{
	"replicaCount":              {"spec", "replicas"},
	"podLabels":                 {"spec", "template", "metadata", "labels"},
	"podAnnotations":            {"spec", "template", "metadata", "annotations"},
	"nodeSelector":              {"spec", "template", "spec", "nodeSelector"},
	"tolerations":               {"spec", "template", "spec", "tolerations"},
	"affinity":                  {"spec", "template", "spec", "affinity"},
	"topologySpreadConstraints": {"spec", "template", "spec", "topologySpreadConstraints"},
}

// addonPatch is a configuration as a patch of the add-on's Deployment.
func addonPatch(name, values string) (map[string]any, error) {
	if strings.TrimSpace(values) == "" {
		return nil, nil
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(values), &config); err != nil {
		return nil, fmt.Errorf("Nimbus reads configurationValues as JSON only (%v)", err)
	}
	kind := eksAddons[name]
	if kind.deployment == "" {
		if name == "vpc-cni" { // k3s enforces network policies, always
			if v := config["enableNetworkPolicy"]; v == "true" || v == true {
				delete(config, "enableNetworkPolicy")
			}
		}
		if len(config) > 0 {
			return nil, fmt.Errorf("%s is part of k3s here, and has no %s", name, strings.Join(sortedKeys(config), ", "))
		}
		return nil, nil
	}
	patch := map[string]any{}
	set := func(v any, path ...string) {
		at := patch
		for _, p := range path[:len(path)-1] {
			next, _ := at[p].(map[string]any)
			if next == nil {
				next = map[string]any{}
				at[p] = next
			}
			at = next
		}
		last := path[len(path)-1]
		if into, ok := at[last].(map[string]any); ok {
			if from, ok := v.(map[string]any); ok {
				for k, v := range from {
					into[k] = v
				}
				return
			}
		}
		at[last] = v
	}
	for _, field := range sortedKeys(config) {
		v := config[field]
		switch path := addonFields[field]; {
		case field == "replicaCount" || field == "replicas":
			n, ok := v.(float64)
			if !ok || n < 0 || n != float64(int(n)) {
				return nil, fmt.Errorf("%s must be a whole number", field)
			}
			set(int(n), addonFields["replicaCount"]...)
		case field == "tolerations" || field == "topologySpreadConstraints":
			if _, ok := v.([]any); !ok {
				return nil, fmt.Errorf("%s must be a list", field)
			}
			set(v, path...)
		case field == "computeType":
			text, _ := v.(string)
			if text = strings.ToLower(text); text != "fargate" && text != "ec2" {
				return nil, fmt.Errorf("computeType must be fargate or ec2")
			}
			set(map[string]any{computeTypeKey: text}, addonFields["podAnnotations"]...)
		case field == "resources":
			if _, ok := v.(map[string]any); !ok {
				return nil, fmt.Errorf("resources must be an object")
			}
			set([]any{map[string]any{"name": kind.deployment, "resources": v}}, "spec", "template", "spec", "containers")
		case path != nil:
			m, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s must be an object", field)
			}
			set(m, path...)
		default:
			return nil, fmt.Errorf("Nimbus has no %s in %s", field, name)
		}
	}
	return patch, nil
}

// nullsFor is what removes from the Deployment every value in was that is not
// in want.
func nullsFor(was, want map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range was {
		now, still := want[k]
		switch v := v.(type) {
		case map[string]any:
			next, _ := now.(map[string]any)
			if inner := nullsFor(v, next); len(inner) > 0 {
				out[k] = inner
			}
		case []any:
			if k != "containers" {
				if !still {
					out[k] = nil
				}
				continue
			}
			next := map[string]any{}
			if list, _ := now.([]any); len(list) > 0 {
				next, _ = list[0].(map[string]any)
			}
			c := v[0].(map[string]any)
			if inner := nullsFor(c, next); len(inner) > 0 {
				inner["name"] = c["name"]
				out[k] = []any{inner}
			}
		default:
			if !still {
				out[k] = nil
			}
		}
	}
	return out
}

// --- what there is --------------------------------------------------------

var versionShape = regexp.MustCompile(`^1\.\d+$`)

func (s *Server) describeAddonVersions(w http.ResponseWriter, r *http.Request) *apiError {
	q := r.URL.Query()
	version := q.Get("kubernetesVersion")
	if version != "" && !versionShape.MatchString(version) {
		return eksInvalid("kubernetesVersion %s is not a version", version)
	}
	if name := q.Get("addonName"); name != "" && eksAddons[name].version == "" {
		return unknownAddon(name)
	}
	// A cluster here says it runs whatever version it was asked for, and gets
	// the one k3s, so an add-on goes with any of them.
	version = orDefault(version, strings.Join(strings.Split(s.k3s.Version(), ".")[:2], "."))
	in := func(field, value string) bool { return !q.Has(field) || slices.Contains(q[field], value) }
	addons := []map[string]any{}
	for _, name := range sortedKeys(eksAddons) {
		kind := eksAddons[name]
		if !in("addonName", name) || !in("types", kind.typ) || !in("owners", kind.owner) || !in("publishers", "eks") {
			continue
		}
		addons = append(addons, map[string]any{
			"addonName": name, "type": kind.typ, "publisher": "eks", "owner": kind.owner, "defaultNamespace": "kube-system",
			"addonVersions": []any{map[string]any{
				"addonVersion": kind.version, "architecture": []string{"amd64", "arm64"}, "computeTypes": []string{"ec2", "fargate"},
				"requiresConfiguration": false, "requiresIamPermissions": name == "vpc-cni",
				"compatibilities": []any{map[string]any{"clusterVersion": version, "platformVersions": []string{"*"}, "defaultVersion": true}},
			}},
		})
	}
	writeJSON(w, 200, map[string]any{"addons": addons})
	return nil
}

func (s *Server) describeAddonConfiguration(w http.ResponseWriter, r *http.Request) *apiError {
	name, version := r.URL.Query().Get("addonName"), r.URL.Query().Get("addonVersion")
	if aerr := (eksAddonSettings{AddonVersion: version}).check(name); aerr != nil {
		return aerr
	}
	properties := map[string]any{}
	switch {
	case eksAddons[name].deployment != "":
		for field := range addonFields {
			properties[field] = map[string]any{"type": "object"}
		}
		properties["replicaCount"] = map[string]any{"type": "integer"}
		for _, field := range []string{"tolerations", "topologySpreadConstraints"} {
			properties[field] = map[string]any{"type": "array"}
		}
		properties["resources"] = map[string]any{"type": "object"}
		properties["computeType"] = map[string]any{"type": "string", "enum": []string{"ec2", "fargate"}}
	case name == "vpc-cni":
		properties["enableNetworkPolicy"] = map[string]any{"type": "string", "enum": []string{"true"}}
	}
	schema, _ := json.Marshal(map[string]any{"$schema": "http://json-schema.org/draft-06/schema#", "type": "object",
		"additionalProperties": false, "properties": properties})
	writeJSON(w, 200, map[string]any{"addonName": name, "addonVersion": eksAddons[name].version, "configurationSchema": string(schema)})
	return nil
}
