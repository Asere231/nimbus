package aws

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// EKS Fargate profiles: pods in the namespaces a profile selects run on its
// own nodes.
//
// In EKS each such pod gets a node to itself, made for it. Here a profile has
// one node, a k3s agent with Fargate's own taint, and every pod of the profile
// runs on it. Which pods those are is decided as EKS decides it: an admission
// webhook looks at each new pod, and gives one that matches the profile's
// label. A pod is looked at once, so one that ran before the profile stays
// where it is until it is made again.
//
// What Fargate cannot run -- privileged containers, host ports, the host's
// network -- is given to a scheduler that does not exist, so it stays Pending,
// as it does there.
//
// docs.aws.amazon.com/eks/latest/userguide/fargate-profile.html, fargate.html,
// and the API's own pages, read 2026-12-23.

const (
	fargateLabel       = "eks.amazonaws.com/fargate-profile"
	computeTypeKey     = "eks.amazonaws.com/compute-type"
	fargateScheduler   = "fargate-scheduler"
	fargatePrefix      = "/_nimbus/eks-fargate/"
	fargateWebhookName = "0500-amazon-eks-fargate-mutation.amazonaws.com"
)

type eksFargateProfile struct {
	FargateProfileName  string            `json:"fargateProfileName"`
	FargateProfileArn   string            `json:"fargateProfileArn"`
	ClusterName         string            `json:"clusterName"`
	CreatedAt           float64           `json:"createdAt"`
	PodExecutionRoleArn string            `json:"podExecutionRoleArn"`
	Subnets             []string          `json:"subnets"`
	Selectors           []fargateSelector `json:"selectors"`
	Status              string            `json:"status"`
	Tags                map[string]string `json:"tags,omitempty"`
	Health              eksHealth         `json:"health"`
}

type fargateSelector struct {
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// matches has the two wildcards EKS has, in namespaces, label names and label
// values: * for any characters and ? for one.
func (sel fargateSelector) matches(namespace string, labels map[string]string) bool {
	if !wildcard(sel.Namespace, namespace) {
		return false
	}
	for key, value := range sel.Labels {
		found := false
		for k, v := range labels {
			found = found || wildcard(key, k) && wildcard(value, v)
		}
		if !found {
			return false
		}
	}
	return true
}

func wildcard(pattern, s string) bool {
	quoted := regexp.QuoteMeta(pattern)
	quoted = strings.ReplaceAll(strings.ReplaceAll(quoted, `\*`, `.*`), `\?`, `.`)
	ok, _ := regexp.MatchString("^"+quoted+"$", s)
	return ok
}

func (p *eksFargateProfile) pool() k3s.Pool {
	return k3s.Pool{Name: "fargate/" + p.FargateProfileName, Nodes: 1, Own: true,
		Labels: map[string]string{computeTypeKey: "fargate", fargateLabel: p.FargateProfileName},
		Taints: []k3s.Taint{{Key: computeTypeKey, Value: "fargate", Effect: "NoSchedule"}}}
}

func (s *Server) eksFargateARN(cluster, name string) string {
	id := stableID("fargate/"+cluster+"/"+name, 32)
	return arn("eks", s.cfg.Region, s.cfg.AccountID, fmt.Sprintf("fargateprofile/%s/%s/%s-%s-%s-%s-%s",
		cluster, name, id[:8], id[8:12], id[12:16], id[16:20], id[20:]))
}

func (s *Server) loadFargateProfile(cluster, name string) (*eksFargateProfile, *apiError) {
	res, err := s.store.Get(s.eksFargateARN(cluster, name))
	if err != nil {
		return nil, notFoundJSON("Fargate Profile", name)
	}
	var p eksFargateProfile
	if err := json.Unmarshal(res.Body, &p); err != nil {
		return nil, &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return &p, nil
}

// fargateProfiles is a cluster's, in the order EKS prefers them: "based on
// alphanumeric sorting by profile name".
func (s *Server) fargateProfiles(cluster string) (out []eksFargateProfile) {
	arn := s.eksClusterARN(cluster)
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeEKSFargate && r.ParentID == arn }) {
		var p eksFargateProfile
		if json.Unmarshal(res.Body, &p) == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b eksFargateProfile) int { return cmp.Compare(a.FargateProfileName, b.FargateProfileName) })
	return out
}

func (s *Server) serveFargateProfiles(w http.ResponseWriter, r *http.Request, parts []string) *apiError {
	cluster := parts[1]
	switch {
	case len(parts) == 3 && r.Method == http.MethodPost:
		return s.createFargateProfile(w, r, cluster)
	case len(parts) == 3 && r.Method == http.MethodGet:
		return s.listEKSChildren(w, cluster, typeEKSFargate, "fargateProfileNames")
	case len(parts) == 4 && r.Method == http.MethodGet:
		p, aerr := s.loadFargateProfile(cluster, parts[3])
		if aerr != nil {
			return aerr
		}
		writeJSON(w, 200, map[string]any{"fargateProfile": p})
		return nil
	case len(parts) == 4 && r.Method == http.MethodDelete:
		return s.deleteFargateProfile(w, cluster, parts[3])
	}
	return errorf(404, "ResourceNotFoundException", "Nimbus does not implement %s %s for EKS yet", r.Method, r.URL.Path)
}

var fargateNameShape = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9_-]{0,99}$`)

func (s *Server) createFargateProfile(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	var req eksFargateProfile
	if aerr := readEKS(r, &req, nil); aerr != nil {
		return aerr
	}
	c, aerr := s.activeEKSCluster(cluster)
	if aerr != nil {
		return aerr
	}
	name := req.FargateProfileName
	switch {
	case !fargateNameShape.MatchString(name):
		return eksInvalid("fargateProfileName %q is not a name of up to 100 letters, digits, hyphens and underscores", name)
	case !strings.HasPrefix(req.PodExecutionRoleArn, "arn:aws:iam::") || !strings.Contains(req.PodExecutionRoleArn, ":role/"):
		return eksInvalid("podExecutionRoleArn must be the ARN of an IAM role")
	case len(req.Selectors) == 0 || len(req.Selectors) > 5:
		return eksInvalid("A Fargate profile must have between 1 and 5 selectors")
	}
	for _, sel := range req.Selectors {
		if sel.Namespace == "" {
			return eksInvalid("Fargate profile selectors must have a namespace")
		}
		if len(sel.Labels) > 5 {
			return eksInvalid("A Fargate profile selector can have at most 5 labels")
		}
	}
	if s.store.Exists(s.eksFargateARN(cluster, name)) {
		return errorf(409, "ResourceInUseException", "Fargate Profile already exists with name: %s", name)
	}
	if other := s.deletingProfile(cluster, ""); other != "" {
		return errorf(409, "ResourceInUseException", "Cannot create Fargate Profile %s because cluster %s currently has Fargate profile %s in status DELETING", name, cluster, other)
	}
	if len(req.Subnets) == 0 {
		req.Subnets = c.ResourcesVpcConfig.SubnetIds
	}
	for _, id := range req.Subnets {
		if s.isPublicSubnet(id) {
			return eksInvalid("Subnet %s provided in Fargate Profile is not a private subnet", id)
		}
	}
	p := &eksFargateProfile{FargateProfileName: name, FargateProfileArn: s.eksFargateARN(cluster, name), ClusterName: cluster,
		CreatedAt: epoch(), PodExecutionRoleArn: req.PodExecutionRoleArn, Subnets: req.Subnets, Selectors: req.Selectors,
		Status: "CREATING", Tags: req.Tags}
	if aerr := s.saveEKSChild(cluster, typeEKSFargate, p.FargateProfileArn, name, p); aerr != nil {
		return aerr
	}
	s.background(func() { s.provisionFargateProfile(cluster, name) })
	writeJSON(w, 200, map[string]any{"fargateProfile": p})
	return nil
}

// activeEKSCluster is a cluster something can be put on.
func (s *Server) activeEKSCluster(name string) (*eksCluster, *apiError) {
	c, aerr := s.loadEKSCluster(name)
	if aerr == nil && c.Status != "ACTIVE" {
		return nil, errorf(400, "InvalidRequestException", "Cluster %s is not in ACTIVE status; it is %s", name, c.Status)
	}
	return c, aerr
}

// deletingProfile is a profile of the cluster on its way out, other than one.
func (s *Server) deletingProfile(cluster, but string) string {
	for _, p := range s.fargateProfiles(cluster) {
		if p.Status == eksDeleting && p.FargateProfileName != but {
			return p.FargateProfileName
		}
	}
	return ""
}

// isPublicSubnet says whether a subnet Nimbus has routes to an internet
// gateway, by its own route table or the network's main one.
func (s *Server) isPublicSubnet(id string) bool {
	res, err := s.store.Get(id)
	if err != nil || res.Type != typeSubnet {
		return false
	}
	var sn subnet
	if json.Unmarshal(res.Body, &sn) != nil {
		return false
	}
	var own, main *routeTable
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typeRouteTbl }) {
		var t routeTable
		if json.Unmarshal(res.Body, &t) != nil || t.VpcID != sn.VpcID {
			continue
		}
		for _, a := range t.AssociationSet {
			if a.SubnetID == id {
				own = &t
			}
			if a.Main {
				main = &t
			}
		}
	}
	if own == nil {
		own = main
	}
	return own != nil && slices.ContainsFunc(own.RouteSet, func(r route) bool { return strings.HasPrefix(r.GatewayID, "igw-") })
}

func (s *Server) provisionFargateProfile(cluster, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	failed := s.registerFargateWebhook(ctx, cluster)
	if failed == nil {
		failed = s.scaleEKSCluster(ctx, cluster)
	}
	_ = updateTyped(s, s.eksFargateARN(cluster, name), func(p *eksFargateProfile) {
		if p.Status == eksDeleting {
			return
		}
		p.Status = "ACTIVE"
		if failed != nil {
			p.Status, p.Health = "CREATE_FAILED", eksIssue("InternalFailure", failed.Error(), name)
		}
	})
}

func (s *Server) deleteFargateProfile(w http.ResponseWriter, cluster, name string) *apiError {
	p, aerr := s.loadFargateProfile(cluster, name)
	if aerr != nil {
		return aerr
	}
	if other := s.deletingProfile(cluster, name); other != "" {
		return errorf(409, "ResourceInUseException", "Cannot delete Fargate Profile %s because cluster %s currently has Fargate profile %s in status DELETING", name, cluster, other)
	}
	first := p.Status != eksDeleting
	p.Status = eksDeleting
	s.setEKSClusterFields(p.FargateProfileArn, map[string]any{"status": eksDeleting})
	if first {
		s.background(func() {
			ctx, cancel := context.WithTimeout(context.Background(), eksDeleteTimeout)
			defer cancel()
			s.finishFargateDelete(ctx, cluster, p.FargateProfileArn)
		})
	}
	writeJSON(w, 200, map[string]any{"fargateProfile": p})
	return nil
}

// finishFargateDelete takes the profile's node away, and its pods with it.
// Whatever makes them again is asked about again: another profile may have
// them, or an ordinary node.
func (s *Server) finishFargateDelete(ctx context.Context, cluster, arn string) {
	if err := s.scaleEKSCluster(ctx, cluster); err != nil {
		log.Printf("nimbus: removing the node of %s: %v", arn, err)
	}
	_, _ = s.store.Delete(arn)
}

// --- the webhook ----------------------------------------------------------

// registerFargateWebhook has the cluster ask about every new pod, those of
// kube-system too: CoreDNS on Fargate is an ordinary arrangement.
func (s *Server) registerFargateWebhook(ctx context.Context, cluster string) error {
	if s.cfg.TLSURL == "" || s.cfg.CAFile == "" {
		return errors.New("a Fargate profile needs Nimbus's TLS listener, which is not running")
	}
	ca, err := os.ReadFile(s.cfg.CAFile)
	if err != nil {
		return fmt.Errorf("reading the CA for the Fargate webhook: %w", err)
	}
	cl := s.clusterByName(cluster)
	if cl == nil {
		return fmt.Errorf("cluster %s is not running", cluster)
	}
	hook := map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "MutatingWebhookConfiguration",
		"metadata": map[string]any{"name": fargateWebhookName},
		"webhooks": []any{map[string]any{
			"name": fargateWebhookName, "admissionReviewVersions": []string{"v1"}, "sideEffects": "None",
			// As the pod identity webhook: Nimbus being away must not stop pods.
			"failurePolicy": "Ignore",
			"clientConfig": map[string]any{
				"url": inDocker(s.cfg.TLSURL) + fargatePrefix + cluster, "caBundle": base64.StdEncoding.EncodeToString(ca)},
			"rules": []any{map[string]any{"operations": []string{"CREATE"}, "apiGroups": []string{""},
				"apiVersions": []string{"v1"}, "resources": []string{"pods"}}},
		}},
	}
	path := "/apis/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations"
	err = s.k3s.Call(ctx, cl, "POST", path, hook, nil)
	var refused *k3s.APIError
	if errors.As(err, &refused) && refused.Status == http.StatusConflict { // another profile's, or an older Nimbus's
		err = s.k3s.Call(ctx, cl, "PATCH", path+"/"+fargateWebhookName, hook, nil)
	}
	if err != nil {
		return fmt.Errorf("registering the Fargate webhook: %w", err)
	}
	return nil
}

// inDocker is an address of this machine as a container names it.
func inDocker(url string) string {
	return strings.NewReplacer("localhost", "host.docker.internal", "127.0.0.1", "host.docker.internal").Replace(url)
}

type fargatePod struct {
	Metadata struct {
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
		Owners      []struct {
			Kind string `json:"kind"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		HostNetwork    bool               `json:"hostNetwork"`
		Tolerations    []any              `json:"tolerations"`
		Affinity       any                `json:"affinity"`
		Spread         []any              `json:"topologySpreadConstraints"`
		Containers     []fargateContainer `json:"containers"`
		InitContainers []fargateContainer `json:"initContainers"`
	} `json:"spec"`
}

type fargateContainer struct {
	Ports []struct {
		HostPort int `json:"hostPort"`
	} `json:"ports"`
	SecurityContext struct {
		Privileged bool `json:"privileged"`
	} `json:"securityContext"`
}

// unsupported is what about a pod Fargate does not run, or "".
func (p *fargatePod) unsupported() string {
	if p.Spec.HostNetwork {
		return "HostNetwork"
	}
	for _, c := range append(slices.Clone(p.Spec.InitContainers), p.Spec.Containers...) {
		if c.SecurityContext.Privileged {
			return "SecurityContext.Privileged"
		}
		for _, port := range c.Ports {
			if port.HostPort != 0 {
				return "port.HostPort"
			}
		}
	}
	return ""
}

// profileFor is the profile a pod runs with, or "". One that names a profile
// in its labels gets that one, if it matches.
func (s *Server) profileFor(cluster, namespace string, p *fargatePod) string {
	if p.Metadata.Annotations[computeTypeKey] == "ec2" ||
		slices.ContainsFunc(p.Metadata.Owners, func(o struct {
			Kind string `json:"kind"`
		}) bool {
			return o.Kind == "DaemonSet"
		}) {
		return ""
	}
	asked := p.Metadata.Labels[fargateLabel]
	for _, profile := range s.fargateProfiles(cluster) {
		if profile.Status == eksDeleting || asked != "" && asked != profile.FargateProfileName {
			continue
		}
		if slices.ContainsFunc(profile.Selectors, func(sel fargateSelector) bool { return sel.matches(namespace, p.Metadata.Labels) }) {
			return profile.FargateProfileName
		}
	}
	return ""
}

func fargatePatch(p *fargatePod, profile string) []jsonPatchOp {
	escape := func(key string) string { return strings.ReplaceAll(key, "/", "~1") }
	var ops []jsonPatchOp
	if p.Metadata.Labels == nil {
		ops = append(ops, jsonPatchOp{Op: "add", Path: "/metadata/labels", Value: map[string]string{}})
	}
	ops = append(ops, jsonPatchOp{Op: "add", Path: "/metadata/labels/" + escape(fargateLabel), Value: profile},
		// In place of its own: "Kubernetes affinity/anti-affinity rules do not
		// apply", and neither do spread constraints.
		jsonPatchOp{Op: "add", Path: "/spec/nodeSelector", Value: map[string]string{fargateLabel: profile}})
	if p.Spec.Affinity != nil {
		ops = append(ops, jsonPatchOp{Op: "remove", Path: "/spec/affinity"})
	}
	if p.Spec.Spread != nil {
		ops = append(ops, jsonPatchOp{Op: "remove", Path: "/spec/topologySpreadConstraints"})
	}
	ops = append(ops, jsonPatchOp{Op: "add", Path: "/spec/tolerations", Value: append(slices.Clone(p.Spec.Tolerations),
		map[string]string{"key": computeTypeKey, "operator": "Equal", "value": "fargate", "effect": "NoSchedule"})})
	if p.unsupported() != "" {
		ops = append(ops, jsonPatchOp{Op: "add", Path: "/spec/schedulerName", Value: fargateScheduler})
	}
	return ops
}

// serveFargate answers the webhook. Whatever it cannot read is allowed as it
// is, for the pod identity webhook's reason.
func (s *Server) serveFargate(w http.ResponseWriter, r *http.Request) string {
	cluster := strings.TrimPrefix(r.URL.Path, fargatePrefix)
	var rev admissionReview
	if err := readJSON(r, &rev); err != nil || rev.Request == nil {
		writeJSON(w, 400, map[string]string{"message": "not an AdmissionReview"})
		return "Fargate: bad request"
	}
	res := &admissionResponse{UID: rev.Request.UID, Allowed: true}
	note := ""
	var p fargatePod
	if json.NewDecoder(bytes.NewReader(rev.Request.Object)).Decode(&p) == nil {
		if profile := s.profileFor(cluster, rev.Request.Namespace, &p); profile != "" {
			res.PatchType = "JSONPatch"
			res.Patch, _ = json.Marshal(fargatePatch(&p, profile))
			note = fmt.Sprintf("Fargate: a pod in %s runs with profile %s", rev.Request.Namespace, profile)
			if why := p.unsupported(); why != "" {
				note = fmt.Sprintf("Fargate: a pod in %s stays Pending. Pod not supported on Fargate: fields not supported: %s", rev.Request.Namespace, why)
			}
		}
	}
	writeJSON(w, 200, admissionReview{APIVersion: orDefault(rev.APIVersion, "admission.k8s.io/v1"),
		Kind: orDefault(rev.Kind, "AdmissionReview"), Response: res})
	return note
}
