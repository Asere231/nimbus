package aws

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/k3s"
)

// EKS managed node groups: pools of the cluster's nodes (k3s/pools.go), with
// the group's labels and taints on every node of it.
//
// A node is a k3s container and not an instance, so what describes one --
// instance types, AMI type, disk size, capacity type -- is kept and changes
// nothing. A launch template and SSH access would have to act on an instance
// there is not, and are refused.

type eksNodegroup struct {
	NodegroupName string            `json:"nodegroupName"`
	NodegroupArn  string            `json:"nodegroupArn"`
	ClusterName   string            `json:"clusterName"`
	Status        string            `json:"status"`
	CreatedAt     float64           `json:"createdAt"`
	ModifiedAt    float64           `json:"modifiedAt"`
	NodeRole      string            `json:"nodeRole"`
	Subnets       []string          `json:"subnets"`
	InstanceTypes []string          `json:"instanceTypes,omitempty"`
	AmiType       string            `json:"amiType"`
	CapacityType  string            `json:"capacityType"`
	DiskSize      int               `json:"diskSize"`
	ScalingConfig eksScalingConfig  `json:"scalingConfig"`
	Labels        map[string]string `json:"labels,omitempty"`
	Taints        []eksTaint        `json:"taints,omitempty"`
	UpdateConfig  eksUpdateConfig   `json:"updateConfig"`
	Tags          map[string]string `json:"tags,omitempty"`
	Version       string            `json:"version"`
	Health        eksHealth         `json:"health"`

	Updates []eksUpdate `json:"nimbusUpdates,omitempty"`
}

// public is the group as the API returns it.
func (ng eksNodegroup) public() eksNodegroup {
	ng.Updates = nil
	return ng
}

type eksScalingConfig struct {
	MinSize     int `json:"minSize"`
	MaxSize     int `json:"maxSize"`
	DesiredSize int `json:"desiredSize"`
}

// eksTaint has EKS's names for the effects, which are not Kubernetes'.
type eksTaint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

var taintEffects = map[string]string{"NO_SCHEDULE": "NoSchedule", "PREFER_NO_SCHEDULE": "PreferNoSchedule", "NO_EXECUTE": "NoExecute"}

type eksUpdateConfig struct {
	MaxUnavailable           int    `json:"maxUnavailable,omitempty"`
	MaxUnavailablePercentage int    `json:"maxUnavailablePercentage,omitempty"`
	UpdateStrategy           string `json:"updateStrategy,omitempty"`
}

// check says what is wrong with one. It decides nothing here: it is about how
// many nodes a version update replaces at once, and there is one version.
func (c eksUpdateConfig) check() *apiError {
	switch n := c.MaxUnavailable + c.MaxUnavailablePercentage; {
	case c.MaxUnavailable != 0 && c.MaxUnavailablePercentage != 0:
		return eksInvalid("maxUnavailable and maxUnavailablePercentage cannot both be given")
	case n < 1 || n > 100:
		return eksInvalid("maxUnavailable or maxUnavailablePercentage must be between 1 and 100")
	case !slices.Contains([]string{"", "DEFAULT", "MINIMAL"}, c.UpdateStrategy):
		return eksInvalid("updateStrategy must be DEFAULT or MINIMAL")
	}
	return nil
}

// nodegroupScaling is a scalingConfig as sent: what an update leaves out stays.
type nodegroupScaling struct {
	MinSize     *int `json:"minSize"`
	MaxSize     *int `json:"maxSize"`
	DesiredSize *int `json:"desiredSize"`
}

func (c nodegroupScaling) over(old eksScalingConfig) (eksScalingConfig, *apiError) {
	for _, f := range []struct {
		sent *int
		into *int
	}{{c.MinSize, &old.MinSize}, {c.MaxSize, &old.MaxSize}, {c.DesiredSize, &old.DesiredSize}} {
		if f.sent != nil {
			*f.into = *f.sent
		}
	}
	switch {
	case old.MinSize < 0 || old.DesiredSize < 0:
		return old, eksInvalid("minSize and desiredSize cannot be negative")
	case old.MaxSize < 1:
		return old, eksInvalid("maxSize must be at least 1")
	case old.MinSize > old.DesiredSize:
		return old, eksInvalid("Minimum capacity %d can't be greater than desired size %d", old.MinSize, old.DesiredSize)
	case old.DesiredSize > old.MaxSize:
		return old, eksInvalid("desired capacity %d can't be greater than max size %d", old.DesiredSize, old.MaxSize)
	}
	return old, nil
}

var (
	labelKeyShape   = regexp.MustCompile(`^([a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?/)?[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)
	labelValueShape = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?)?$`)
)

func checkNodeLabels(labels map[string]string, taints []eksTaint) *apiError {
	for k, v := range labels {
		if !labelKeyShape.MatchString(k) || !labelValueShape.MatchString(v) {
			return eksInvalid("%s=%s is not a Kubernetes label", k, v)
		}
		if strings.HasPrefix(k, "eks.amazonaws.com/") {
			return eksInvalid("Label cannot contain reserved prefixes [eks.amazonaws.com/]: %s", k)
		}
	}
	for i, t := range taints {
		if !labelKeyShape.MatchString(t.Key) || !labelValueShape.MatchString(t.Value) || taintEffects[t.Effect] == "" {
			return eksInvalid("%s=%s:%s is not a taint; its effect is one of NO_SCHEDULE, PREFER_NO_SCHEDULE and NO_EXECUTE", t.Key, t.Value, t.Effect)
		}
		if slices.ContainsFunc(taints[:i], t.same) {
			return eksInvalid("the taint %s:%s is given twice", t.Key, t.Effect)
		}
	}
	return nil
}

func (t eksTaint) same(o eksTaint) bool { return t.Key == o.Key && t.Effect == o.Effect }

// pool is the group as the engine's nodes.
func (ng *eksNodegroup) pool() k3s.Pool {
	p := k3s.Pool{Name: "nodegroup/" + ng.NodegroupName, Nodes: ng.ScalingConfig.DesiredSize, Labels: map[string]string{
		"eks.amazonaws.com/nodegroup": ng.NodegroupName, "eks.amazonaws.com/capacityType": ng.CapacityType}}
	for k, v := range ng.Labels {
		p.Labels[k] = v
	}
	for _, t := range ng.Taints {
		p.Taints = append(p.Taints, k3s.Taint{Key: t.Key, Value: t.Value, Effect: taintEffects[t.Effect]})
	}
	return p
}

func (s *Server) loadNodegroup(cluster, name string) (*eksNodegroup, *apiError) {
	res, err := s.store.Get(s.eksNodegroupARN(cluster, name))
	if err != nil || res.Type != typeEKSNodegroup {
		return nil, notFoundJSON("nodegroup", name)
	}
	var ng eksNodegroup
	if err := json.Unmarshal(res.Body, &ng); err != nil {
		return nil, &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return &ng, nil
}

func (s *Server) saveNodegroup(ng *eksNodegroup) *apiError {
	return s.saveEKSChild(ng.ClusterName, typeEKSNodegroup, ng.NodegroupArn, ng.NodegroupName, ng)
}

// saveEKSChild creates something that belongs to a cluster.
func (s *Server) saveEKSChild(cluster, typ, arn, name string, v any) *apiError {
	body, err := json.Marshal(v)
	if err != nil {
		return &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	s.store.Put(&core.Resource{Cloud: "aws", ID: arn, Type: typ, Name: name,
		ParentID: s.eksClusterARN(cluster), Location: s.cfg.Region, Backing: "real", Body: body})
	return nil
}

func (s *Server) createNodegroup(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	c, aerr := s.loadEKSCluster(cluster)
	if aerr != nil {
		return aerr
	}
	if c.Status == "CREATING" || c.Status == eksDeleting {
		return errorf(400, "InvalidRequestException", "Cluster '%s' is not in ACTIVE status", cluster)
	}
	var req struct {
		NodegroupName string            `json:"nodegroupName"`
		NodeRole      string            `json:"nodeRole"`
		Subnets       []string          `json:"subnets"`
		InstanceTypes []string          `json:"instanceTypes"`
		AmiType       string            `json:"amiType"`
		CapacityType  string            `json:"capacityType"`
		DiskSize      int               `json:"diskSize"`
		ScalingConfig *nodegroupScaling `json:"scalingConfig"`
		Labels        map[string]string `json:"labels"`
		Taints        []eksTaint        `json:"taints"`
		UpdateConfig  *eksUpdateConfig  `json:"updateConfig"`
		Tags          map[string]string `json:"tags"`
		Version       string            `json:"version"`
	}
	if aerr := readEKS(r, &req, map[string]string{
		"launchTemplate":   "its nodes are k3s containers, not instances",
		"remoteAccess":     "its nodes are k3s containers, with no SSH server",
		"nodeRepairConfig": "no node monitoring agent runs",
	}); aerr != nil {
		return aerr
	}
	if req.NodegroupName == "" {
		return eksInvalid("nodegroupName is required")
	}
	if s.store.Exists(s.eksNodegroupARN(cluster, req.NodegroupName)) {
		return errorf(409, "ResourceInUseException", "NodeGroup already exists with name %s and cluster name %s", req.NodegroupName, cluster)
	}
	if aerr := checkNodeLabels(req.Labels, req.Taints); aerr != nil {
		return aerr
	}
	capacity := orDefault(req.CapacityType, "ON_DEMAND")
	if !slices.Contains([]string{"ON_DEMAND", "SPOT", "CAPACITY_BLOCK"}, capacity) {
		return eksInvalid("capacityType must be ON_DEMAND, SPOT or CAPACITY_BLOCK")
	}
	scaling := eksScalingConfig{MinSize: 1, MaxSize: 1, DesiredSize: 1}
	if req.ScalingConfig != nil {
		var aerr *apiError
		if scaling, aerr = req.ScalingConfig.over(eksScalingConfig{}); aerr != nil {
			return aerr
		}
	}
	update := eksUpdateConfig{MaxUnavailable: 1}
	if req.UpdateConfig != nil {
		update = *req.UpdateConfig
		if aerr := update.check(); aerr != nil {
			return aerr
		}
	}
	ng := &eksNodegroup{
		NodegroupName: req.NodegroupName,
		NodegroupArn:  s.eksNodegroupARN(cluster, req.NodegroupName),
		ClusterName:   cluster,
		Status:        "CREATING",
		CreatedAt:     epoch(),
		ModifiedAt:    epoch(),
		NodeRole:      req.NodeRole,
		Subnets:       req.Subnets,
		InstanceTypes: req.InstanceTypes,
		AmiType:       orDefault(req.AmiType, "AL2_x86_64"),
		CapacityType:  capacity,
		DiskSize:      orZero(req.DiskSize, 20),
		ScalingConfig: scaling,
		Labels:        req.Labels,
		Taints:        req.Taints,
		UpdateConfig:  update,
		Tags:          req.Tags,
		Version:       orDefault(req.Version, s.k3s.Version()),
	}
	if aerr := s.saveNodegroup(ng); aerr != nil {
		return aerr
	}
	s.background(func() { s.provisionNodegroup(cluster, ng.NodegroupName) })

	writeJSON(w, 200, map[string]any{"nodegroup": ng.public()})
	return nil
}

// updateNodegroupConfig answers POST .../node-groups/{name}/update-config: the
// labels and taints of the nodes there are, and how many there are.
func (s *Server) updateNodegroupConfig(w http.ResponseWriter, r *http.Request, cluster, name string) *apiError {
	var req struct {
		Labels struct {
			Set    map[string]string `json:"addOrUpdateLabels"`
			Remove []string          `json:"removeLabels"`
		} `json:"labels"`
		Taints struct {
			Set    []eksTaint `json:"addOrUpdateTaints"`
			Remove []eksTaint `json:"removeTaints"`
		} `json:"taints"`
		ScalingConfig *nodegroupScaling `json:"scalingConfig"`
		UpdateConfig  *eksUpdateConfig  `json:"updateConfig"`
	}
	if aerr := readEKS(r, &req, map[string]string{"nodeRepairConfig": "no node monitoring agent runs"}); aerr != nil {
		return aerr
	}
	if aerr := checkNodeLabels(req.Labels.Set, req.Taints.Set); aerr != nil {
		return aerr
	}
	for k := range req.Labels.Set {
		if slices.Contains(req.Labels.Remove, k) {
			return eksInvalid("the label %s is both set and removed", k)
		}
	}
	if req.UpdateConfig != nil {
		if aerr := req.UpdateConfig.check(); aerr != nil {
			return aerr
		}
	}
	update := newEKSUpdate("ConfigUpdate")
	update.param("LabelsToAdd", req.Labels.Set)
	update.param("LabelsToRemove", req.Labels.Remove)
	update.param("TaintsToAdd", req.Taints.Set)
	update.param("TaintsToRemove", req.Taints.Remove)
	if c := req.ScalingConfig; c != nil {
		update.param("MinSize", c.MinSize)
		update.param("MaxSize", c.MaxSize)
		update.param("DesiredSize", c.DesiredSize)
	}
	if c := req.UpdateConfig; c != nil {
		update.param("MaxUnavailable", c.MaxUnavailable)
		update.param("MaxUnavailablePercentage", c.MaxUnavailablePercentage)
	}
	if len(update.Params) == 0 {
		return eksInvalid("Nothing to update was given")
	}
	var aerr *apiError
	err := updateTyped(s, s.eksNodegroupARN(cluster, name), func(ng *eksNodegroup) {
		if ng.Status != "ACTIVE" && ng.Status != "DEGRADED" {
			aerr = errorf(409, "ResourceInUseException", "Nodegroup cannot be updated as it is currently not in Active State")
			return
		}
		scaling := ng.ScalingConfig
		if req.ScalingConfig != nil {
			if scaling, aerr = req.ScalingConfig.over(scaling); aerr != nil {
				return
			}
		}
		labels := map[string]string{}
		for k, v := range ng.Labels {
			if !slices.Contains(req.Labels.Remove, k) {
				labels[k] = v
			}
		}
		for k, v := range req.Labels.Set {
			labels[k] = v
		}
		taints := slices.DeleteFunc(slices.Clone(ng.Taints), func(t eksTaint) bool {
			return slices.ContainsFunc(req.Taints.Remove, t.same) || slices.ContainsFunc(req.Taints.Set, t.same)
		})
		ng.ScalingConfig, ng.Labels, ng.Taints = scaling, labels, append(taints, req.Taints.Set...)
		if req.UpdateConfig != nil {
			ng.UpdateConfig = *req.UpdateConfig
		}
		ng.Status, ng.ModifiedAt = "UPDATING", epoch()
		ng.Updates = update.onto(ng.Updates)
	})
	if err != nil {
		return notFoundJSON("node group", name)
	}
	if aerr != nil {
		return aerr
	}
	s.background(func() { s.provisionNodegroup(cluster, name) })
	writeJSON(w, 200, map[string]any{"update": update})
	return nil
}

// provisionNodegroup brings the cluster's nodes to what its groups ask for,
// waits for them to REGISTER, and then reports the group ACTIVE.
//
// Waiting for registration rather than for containers is the lesson AKS
// learned: anyone who runs kubectl straight after `terraform apply` would
// otherwise see fewer nodes than they asked for, or none.
func (s *Server) provisionNodegroup(cluster, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	ng, aerr := s.loadNodegroup(cluster, name)
	if aerr != nil {
		return
	}
	s.settleNodegroup(ng.NodegroupArn, s.scaleEKSCluster(ctx, cluster))
}

// settleNodegroup records how a create or an update ended, unless the group is
// being deleted or already gone. An Update rather than a save of the whole
// group: a save would put back one deleted while its nodes were coming up.
func (s *Server) settleNodegroup(arn string, failed error) {
	_ = updateTyped(s, arn, func(ng *eksNodegroup) {
		if ng.Status == eksDeleting {
			return
		}
		status := "ACTIVE"
		ng.Health = eksHealth{}
		if failed != nil {
			status = map[string]string{"CREATING": "CREATE_FAILED"}[ng.Status]
			status = orDefault(status, "DEGRADED")
			ng.Health = eksIssue("NodeCreationFailure", failed.Error(), ng.NodegroupName)
		}
		ng.Status, ng.ModifiedAt = status, epoch()
		settleUpdates(ng.Updates, "NodeCreationFailure", failed)
	})
}

// scaleEKSCluster brings a cluster to the nodes its groups and its Fargate
// profiles ask for, those being deleted left out. The server node is one of
// them, so a group of one on a new cluster adds nothing.
func (s *Server) scaleEKSCluster(ctx context.Context, cluster string) error {
	arn := s.eksClusterARN(cluster)
	return s.k3s.ScalePools(ctx, arn, func() (pools []k3s.Pool) {
		children := s.store.List(func(r *core.Resource) bool {
			return r.ParentID == arn && (r.Type == typeEKSNodegroup || r.Type == typeEKSFargate)
		})
		slices.SortStableFunc(children, func(a, b *core.Resource) int { return a.CreatedAt.Compare(b.CreatedAt) })
		for _, res := range children {
			if res.Type == typeEKSFargate {
				var p eksFargateProfile
				if json.Unmarshal(res.Body, &p) == nil && p.Status != eksDeleting {
					pools = append(pools, p.pool())
				}
				continue
			}
			var ng eksNodegroup
			if json.Unmarshal(res.Body, &ng) == nil && ng.Status != eksDeleting {
				pools = append(pools, ng.pool())
			}
		}
		return pools
	})
}

func (s *Server) describeNodegroup(w http.ResponseWriter, cluster, name string) *apiError {
	ng, aerr := s.loadNodegroup(cluster, name)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{"nodegroup": ng.public()})
	return nil
}

func (s *Server) listNodegroups(w http.ResponseWriter, cluster string) *apiError {
	return s.listEKSChildren(w, cluster, typeEKSNodegroup, "nodegroups")
}

func (s *Server) listEKSChildren(w http.ResponseWriter, cluster, typ, field string) *apiError {
	c, aerr := s.loadEKSCluster(cluster)
	if aerr != nil {
		return aerr
	}
	names := []string{}
	for _, res := range s.store.List(func(r *core.Resource) bool { return r.Type == typ && r.ParentID == c.Arn }) {
		names = append(names, res.Name)
	}
	slices.Sort(names)
	writeJSON(w, 200, map[string]any{field: names})
	return nil
}

func eksInvalid(format string, args ...any) *apiError {
	return errorf(400, "InvalidParameterException", format, args...)
}

// readEKS decodes a request, refusing by name the settings in refused.
func readEKS(r *http.Request, into any, refused map[string]string) *apiError {
	var raw json.RawMessage
	if err := readJSON(r, &raw); err != nil {
		return eksInvalid("%v", err)
	}
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return eksInvalid("%v", err)
	}
	if aerr := refuseSettings(fields, refused); aerr != nil {
		return eksInvalid("%s", aerr.Message)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return eksInvalid("%v", err)
	}
	return nil
}

// eksHealth is what is wrong with a node group, an add-on or a profile.
type eksHealth struct {
	Issues []eksHealthIssue `json:"issues"`
}

type eksHealthIssue struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	ResourceIDs []string `json:"resourceIds"`
}

func eksIssue(code, message string, ids ...string) eksHealth {
	return eksHealth{Issues: []eksHealthIssue{{Code: code, Message: message, ResourceIDs: ids}}}
}

func (h eksHealth) MarshalJSON() ([]byte, error) {
	if h.Issues == nil {
		return []byte(`{"issues":[]}`), nil
	}
	type plain eksHealth
	return json.Marshal(plain(h))
}
