package aws

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
)

// EKS access entries: the API that says who may reach a cluster.
//
// An access entry maps an IAM principal (a role or a user) to a Kubernetes
// username and groups; access POLICIES associated with it say what that
// principal may do in the cluster, at cluster or namespace scope. The
// token webhook reads the entry to say WHO a kubectl caller is, and the
// authorization webhook reads its policies to say what they may do -- see
// eks_auth.go. Shapes are botocore 1.38.34's `eks/2017-11-01` model.
//
// An entry is stored as a resource whose parent is the cluster, so it is
// persisted with --persist and removed with the cluster. Its policy
// associations live in its own body, because they are not things with an
// identity of their own: the provider's association id is just
// cluster#principal#policy.
//
// Entries are honoured only when the cluster's authentication mode says
// so: API or API_AND_CONFIG_MAP. A CONFIG_MAP cluster -- the API default,
// and what the aws provider gets when access_config is left out -- refuses
// the whole API, as real EKS does.

const typeEKSAccessEntry = "AWS::EKS::AccessEntry"

// eksAccessConfig is CreateCluster's accessConfig, stored on the cluster.
// bootstrap is a pointer because unset means true, and the aws provider
// sends an explicit false whenever the block is present without it.
type eksAccessConfig struct {
	AuthenticationMode                      string `json:"authenticationMode,omitempty"`
	BootstrapClusterCreatorAdminPermissions *bool  `json:"bootstrapClusterCreatorAdminPermissions,omitempty"`
}

const (
	authModeAPI       = "API"
	authModeBoth      = "API_AND_CONFIG_MAP"
	authModeConfigMap = "CONFIG_MAP"
)

// mode is the cluster's authentication mode. CONFIG_MAP when nothing was
// said, which is the EKS API's documented default for the API and SDKs.
func (c *eksCluster) mode() string {
	if c.AccessConfig == nil || c.AccessConfig.AuthenticationMode == "" {
		return authModeConfigMap
	}
	return c.AccessConfig.AuthenticationMode
}

// bootstrapsCreator is bootstrapClusterCreatorAdminPermissions, true by
// default.
func (c *eksCluster) bootstrapsCreator() bool {
	return c.AccessConfig == nil || c.AccessConfig.BootstrapClusterCreatorAdminPermissions == nil ||
		*c.AccessConfig.BootstrapClusterCreatorAdminPermissions
}

type eksAccessEntry struct {
	ClusterName      string            `json:"clusterName"`
	PrincipalArn     string            `json:"principalArn"`
	KubernetesGroups []string          `json:"kubernetesGroups"`
	AccessEntryArn   string            `json:"accessEntryArn"`
	CreatedAt        float64           `json:"createdAt"`
	ModifiedAt       float64           `json:"modifiedAt"`
	Tags             map[string]string `json:"tags,omitempty"`
	Username         string            `json:"username"`
	Type             string            `json:"type"`

	// Not part of the AccessEntry shape: stripped by public() before
	// anything is sent.
	Associations []eksAssociation `json:"nimbusAssociations,omitempty"`
}

type eksAssociation struct {
	PolicyArn    string         `json:"policyArn"`
	AccessScope  eksAccessScope `json:"accessScope"`
	AssociatedAt float64        `json:"associatedAt"`
	ModifiedAt   float64        `json:"modifiedAt"`
}

type eksAccessScope struct {
	Type       string   `json:"type"`
	Namespaces []string `json:"namespaces,omitempty"`
}

func (e eksAccessEntry) public() eksAccessEntry {
	e.Associations = nil
	if e.KubernetesGroups == nil {
		e.KubernetesGroups = []string{}
	}
	return e
}

// eksPathParts splits the ESCAPED path. A principal ARN is one path
// segment with its slashes sent as %2F -- `role/viewer` -- and r.URL.Path
// has already decoded those into separators, which would split one ARN
// into two segments.
func eksPathParts(r *http.Request) []string {
	var out []string
	for _, part := range strings.Split(r.URL.EscapedPath(), "/") {
		if part == "" {
			continue
		}
		if p, err := url.PathUnescape(part); err == nil {
			part = p
		}
		out = append(out, part)
	}
	return out
}

// serveAccessEntries answers every access-entry call, or reports false
// when the path is not one.
func (s *Server) serveAccessEntries(w http.ResponseWriter, r *http.Request, parts []string) (*apiError, bool) {
	if len(parts) == 1 && parts[0] == "access-policies" && r.Method == http.MethodGet {
		return s.listAccessPolicies(w), true
	}
	if len(parts) < 3 || parts[0] != "clusters" || parts[2] != "access-entries" {
		return nil, false
	}
	cluster := parts[1]
	switch {
	case len(parts) == 3 && r.Method == http.MethodPost:
		return s.createAccessEntry(w, r, cluster), true
	case len(parts) == 3 && r.Method == http.MethodGet:
		return s.listAccessEntries(w, r, cluster), true
	case len(parts) == 4 && r.Method == http.MethodGet:
		return s.describeAccessEntry(w, cluster, parts[3]), true
	case len(parts) == 4 && r.Method == http.MethodPost:
		return s.updateAccessEntry(w, r, cluster, parts[3]), true
	case len(parts) == 4 && r.Method == http.MethodDelete:
		return s.deleteAccessEntry(w, cluster, parts[3]), true
	case len(parts) == 5 && parts[4] == "access-policies" && r.Method == http.MethodPost:
		return s.associateAccessPolicy(w, r, cluster, parts[3]), true
	case len(parts) == 5 && parts[4] == "access-policies" && r.Method == http.MethodGet:
		return s.listAssociatedAccessPolicies(w, cluster, parts[3]), true
	case len(parts) == 6 && parts[4] == "access-policies" && r.Method == http.MethodDelete:
		return s.disassociateAccessPolicy(w, cluster, parts[3], parts[5]), true
	}
	return nil, false
}

// clusterForEntries loads a cluster and refuses if its mode has no API.
func (s *Server) clusterForEntries(name string) (*eksCluster, *apiError) {
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		return nil, aerr
	}
	if c.mode() == authModeConfigMap {
		return nil, &apiError{Status: 400, Code: "InvalidRequestException", Message: fmt.Sprintf(
			"The cluster %s has authentication mode CONFIG_MAP. Access entries need one of [%s, %s]; "+
				"Nimbus does not change the mode of a running cluster, so create it with accessConfig.authenticationMode set.",
			name, authModeAPI, authModeBoth)}
	}
	return c, nil
}

// findAccessEntry is a cluster's entry for a principal, or nil.
func (s *Server) findAccessEntry(c *eksCluster, principal string) (*core.Resource, *eksAccessEntry) {
	for _, res := range s.store.Children(c.Arn) {
		if res.Type != typeEKSAccessEntry {
			continue
		}
		var e eksAccessEntry
		if json.Unmarshal(res.Body, &e) == nil && e.PrincipalArn == principal {
			return res, &e
		}
	}
	return nil, nil
}

func (s *Server) accessEntries(c *eksCluster) []eksAccessEntry {
	var out []eksAccessEntry
	for _, res := range s.store.Children(c.Arn) {
		if res.Type != typeEKSAccessEntry {
			continue
		}
		var e eksAccessEntry
		if json.Unmarshal(res.Body, &e) == nil {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PrincipalArn < out[j].PrincipalArn })
	return out
}

func entryNotFound(cluster, principal string) *apiError {
	return &apiError{Status: 404, Code: "ResourceNotFoundException",
		Message: "The specified access entry resource " + principal + " could not be found in cluster " + cluster + "."}
}

// principalARNPattern is an IAM role or user in some account: the only
// principals an access entry can name.
var principalARNPattern = regexp.MustCompile(`^arn:aws[a-z-]*:iam::(\d{12}):(role|user)/(.+)$`)

// reservedK8sPrefixes are names an entry may not hand out. Without this an
// entry could simply say `system:masters` and step around every policy.
// The prefixes follow the EKS user guide's reserved list; the exact error
// wording is Nimbus's own.
var reservedK8sPrefixes = []string{"system:", "eks:", "aws:", "amazon:", "iam:"}

func reservedName(v string) string {
	for _, p := range reservedK8sPrefixes {
		if strings.HasPrefix(strings.ToLower(v), p) {
			return p
		}
	}
	return ""
}

func validateNames(username string, groups []string) *apiError {
	if p := reservedName(username); p != "" {
		return &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "username " + username + " starts with the reserved prefix " + p}
	}
	for _, g := range groups {
		if p := reservedName(g); p != "" {
			return &apiError{Status: 400, Code: "InvalidParameterException",
				Message: "kubernetesGroups entry " + g + " starts with the reserved prefix " + p}
		}
	}
	return nil
}

// defaultUsername is AWS's documented default: a role becomes the
// assumed-role ARN with its path removed and {{SessionName}} appended, a
// user is its own ARN.
func defaultUsername(principal string) string {
	m := principalARNPattern.FindStringSubmatch(principal)
	if m == nil {
		return principal
	}
	if m[2] == "role" {
		name := m[3]
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		return "arn:aws:sts::" + m[1] + ":assumed-role/" + name + "/{{SessionName}}"
	}
	return principal
}

// accessEntryARN follows IAM's resource shape for an access entry:
// access-entry/{cluster}/{role|user}/{account}/{name}/{uuid}. The uuid is
// derived once, at create, from the cluster, principal and instant, and
// then stored, so a re-created entry is a different resource.
func (s *Server) accessEntryARN(cluster, principal string, created float64) string {
	kind, account, name := "role", s.cfg.AccountID, principal
	if m := principalARNPattern.FindStringSubmatch(principal); m != nil {
		kind, account, name = m[2], m[1], m[3]
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
	}
	h := stableID(fmt.Sprintf("%s|%s|%f", cluster, principal, created), 32)
	uuid := h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
	return arn("eks", s.cfg.Region, s.cfg.AccountID,
		"access-entry/"+cluster+"/"+kind+"/"+account+"/"+name+"/"+uuid)
}

func (s *Server) createAccessEntry(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	var req struct {
		PrincipalArn     string            `json:"principalArn"`
		KubernetesGroups []string          `json:"kubernetesGroups"`
		Tags             map[string]string `json:"tags"`
		Username         string            `json:"username"`
		Type             string            `json:"type"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterException", Message: err.Error()}
	}
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	e, aerr := s.putAccessEntry(c, req.PrincipalArn, req.Username, req.Type, req.KubernetesGroups, req.Tags)
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{"accessEntry": e.public()})
	return nil
}

// putAccessEntry validates and stores a new entry. Shared with the cluster
// create, which makes the creator's entry the same way a client would.
func (s *Server) putAccessEntry(c *eksCluster, principal, username, typ string, groups []string, tags map[string]string) (*eksAccessEntry, *apiError) {
	if principal == "" {
		return nil, &apiError{Status: 400, Code: "InvalidParameterException", Message: "principalArn is required"}
	}
	if !principalARNPattern.MatchString(principal) && principal != s.accountARN() {
		return nil, &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "principalArn " + principal + " is not the ARN of an IAM role or user"}
	}
	if typ == "" {
		typ = "STANDARD"
	}
	if typ != "STANDARD" {
		return nil, &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "Nimbus models only STANDARD access entries; type " + typ + " is for node and Fargate roles, which it does not run"}
	}
	if username == "" {
		username = defaultUsername(principal)
	}
	if aerr := validateNames(username, groups); aerr != nil {
		return nil, aerr
	}
	if res, _ := s.findAccessEntry(c, principal); res != nil {
		return nil, &apiError{Status: 409, Code: "ResourceInUseException",
			Message: "The specified access entry resource is already in use on this cluster."}
	}
	now := epoch()
	e := &eksAccessEntry{
		ClusterName: c.Name, PrincipalArn: principal, KubernetesGroups: groups,
		AccessEntryArn: s.accessEntryARN(c.Name, principal, now),
		CreatedAt:      now, ModifiedAt: now, Tags: tags, Username: username, Type: typ,
	}
	if aerr := s.saveAccessEntry(c, e); aerr != nil {
		return nil, aerr
	}
	return e, nil
}

func (s *Server) saveAccessEntry(c *eksCluster, e *eksAccessEntry) *apiError {
	body, err := json.Marshal(e)
	if err != nil {
		return &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	name := e.PrincipalArn
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	s.store.Put(&core.Resource{
		Cloud: "aws", ID: e.AccessEntryArn, Type: typeEKSAccessEntry, Name: name,
		ParentID: c.Arn, Location: s.cfg.Region, Body: body,
	})
	return nil
}

// updateEntry changes an entry under the store's lock: two associations
// applied at once by the provider would otherwise each read the entry and
// write back their own copy, and one would be lost.
func (s *Server) updateEntry(id string, fn func(*eksAccessEntry) *apiError) (*eksAccessEntry, *apiError) {
	var out eksAccessEntry
	var aerr *apiError
	err := s.store.Update(id, func(body map[string]any) error {
		raw, _ := json.Marshal(body)
		var e eksAccessEntry
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if aerr = fn(&e); aerr != nil {
			return fmt.Errorf("refused")
		}
		raw, _ = json.Marshal(e)
		for k := range body {
			delete(body, k)
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			return err
		}
		out = e
		return nil
	})
	if aerr != nil {
		return nil, aerr
	}
	if err != nil {
		return nil, &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return &out, nil
}

func (s *Server) listAccessEntries(w http.ResponseWriter, r *http.Request, cluster string) *apiError {
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	filter := r.URL.Query().Get("associatedPolicyArn")
	names := []string{}
	for _, e := range s.accessEntries(c) {
		if filter != "" && !e.hasPolicy(filter) {
			continue
		}
		names = append(names, e.PrincipalArn)
	}
	writeJSON(w, 200, map[string]any{"accessEntries": names})
	return nil
}

func (e *eksAccessEntry) hasPolicy(policy string) bool {
	for _, a := range e.Associations {
		if a.PolicyArn == policy {
			return true
		}
	}
	return false
}

func (s *Server) describeAccessEntry(w http.ResponseWriter, cluster, principal string) *apiError {
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	_, e := s.findAccessEntry(c, principal)
	if e == nil {
		return entryNotFound(cluster, principal)
	}
	writeJSON(w, 200, map[string]any{"accessEntry": e.public()})
	return nil
}

func (s *Server) updateAccessEntry(w http.ResponseWriter, r *http.Request, cluster, principal string) *apiError {
	var req struct {
		KubernetesGroups *[]string `json:"kubernetesGroups"`
		Username         *string   `json:"username"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterException", Message: err.Error()}
	}
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	res, _ := s.findAccessEntry(c, principal)
	if res == nil {
		return entryNotFound(cluster, principal)
	}
	e, aerr := s.updateEntry(res.ID, func(e *eksAccessEntry) *apiError {
		username, groups := e.Username, e.KubernetesGroups
		if req.Username != nil {
			username = *req.Username
			if username == "" {
				username = defaultUsername(e.PrincipalArn)
			}
		}
		if req.KubernetesGroups != nil {
			groups = *req.KubernetesGroups
		}
		if aerr := validateNames(username, groups); aerr != nil {
			return aerr
		}
		e.Username, e.KubernetesGroups = username, groups
		// Only an edit to the entry itself moves its modifiedAt: an
		// association has its own timestamps, and the provider stores
		// modified_at, so a policy change must not look like one.
		e.ModifiedAt = epoch()
		return nil
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{"accessEntry": e.public()})
	return nil
}

func (s *Server) deleteAccessEntry(w http.ResponseWriter, cluster, principal string) *apiError {
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	res, _ := s.findAccessEntry(c, principal)
	if res == nil {
		return entryNotFound(cluster, principal)
	}
	_, _ = s.store.Delete(res.ID)
	writeJSON(w, 200, map[string]any{})
	return nil
}

func (s *Server) associateAccessPolicy(w http.ResponseWriter, r *http.Request, cluster, principal string) *apiError {
	var req struct {
		PolicyArn   string         `json:"policyArn"`
		AccessScope eksAccessScope `json:"accessScope"`
	}
	if err := readJSON(r, &req); err != nil {
		return &apiError{Status: 400, Code: "InvalidParameterException", Message: err.Error()}
	}
	if _, ok := eksAccessPolicies[req.PolicyArn]; !ok {
		return &apiError{Status: 400, Code: "InvalidParameterException", Message: "Nimbus does not evaluate the access policy " +
			req.PolicyArn + "; it evaluates " + strings.Join(eksPolicyARNs(), ", ")}
	}
	switch req.AccessScope.Type {
	case "cluster":
		if len(req.AccessScope.Namespaces) > 0 {
			return &apiError{Status: 400, Code: "InvalidParameterException",
				Message: "an accessScope of type cluster takes no namespaces"}
		}
	case "namespace":
		if len(req.AccessScope.Namespaces) == 0 {
			return &apiError{Status: 400, Code: "InvalidParameterException",
				Message: "an accessScope of type namespace needs at least one namespace"}
		}
	default:
		return &apiError{Status: 400, Code: "InvalidParameterException",
			Message: "accessScope.type must be cluster or namespace, not " + strconvQuote(req.AccessScope.Type)}
	}
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	res, _ := s.findAccessEntry(c, principal)
	if res == nil {
		return entryNotFound(cluster, principal)
	}
	var assoc eksAssociation
	_, aerr = s.updateEntry(res.ID, func(e *eksAccessEntry) *apiError {
		now := epoch()
		assoc = eksAssociation{PolicyArn: req.PolicyArn, AccessScope: req.AccessScope, AssociatedAt: now, ModifiedAt: now}
		// Associating a policy again replaces its scope.
		for i, a := range e.Associations {
			if a.PolicyArn == req.PolicyArn {
				assoc.AssociatedAt = a.AssociatedAt
				e.Associations[i] = assoc
				return nil
			}
		}
		e.Associations = append(e.Associations, assoc)
		return nil
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{
		"clusterName": cluster, "principalArn": principal, "associatedAccessPolicy": assoc,
	})
	return nil
}

func strconvQuote(s string) string { return fmt.Sprintf("%q", s) }

func (s *Server) listAssociatedAccessPolicies(w http.ResponseWriter, cluster, principal string) *apiError {
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	_, e := s.findAccessEntry(c, principal)
	if e == nil {
		return entryNotFound(cluster, principal)
	}
	list := e.Associations
	if list == nil {
		list = []eksAssociation{}
	}
	writeJSON(w, 200, map[string]any{
		"clusterName": cluster, "principalArn": principal, "associatedAccessPolicies": list,
	})
	return nil
}

func (s *Server) disassociateAccessPolicy(w http.ResponseWriter, cluster, principal, policy string) *apiError {
	c, aerr := s.clusterForEntries(cluster)
	if aerr != nil {
		return aerr
	}
	res, _ := s.findAccessEntry(c, principal)
	if res == nil {
		return entryNotFound(cluster, principal)
	}
	_, aerr = s.updateEntry(res.ID, func(e *eksAccessEntry) *apiError {
		for i, a := range e.Associations {
			if a.PolicyArn == policy {
				e.Associations = append(e.Associations[:i], e.Associations[i+1:]...)
				return nil
			}
		}
		return &apiError{Status: 404, Code: "ResourceNotFoundException",
			Message: "The access policy " + policy + " is not associated with " + principal + "."}
	})
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{})
	return nil
}

func (s *Server) listAccessPolicies(w http.ResponseWriter) *apiError {
	list := []map[string]string{}
	for _, arn := range eksPolicyARNs() {
		list = append(list, map[string]string{"name": eksAccessPolicies[arn].Name, "arn": arn})
	}
	writeJSON(w, 200, map[string]any{"accessPolicies": list})
	return nil
}

// bootstrapCreator gives the cluster's creator an administrator entry, in
// the modes where that is an access entry rather than the hidden
// system:masters mapping classic EKS uses.
func (s *Server) bootstrapCreator(c *eksCluster) {
	if c.mode() == authModeConfigMap || !c.bootstrapsCreator() || c.CreatorArn == "" {
		return
	}
	e, aerr := s.putAccessEntry(c, c.CreatorArn, "", "", nil, nil)
	if aerr != nil {
		return
	}
	now := epoch()
	e.Associations = []eksAssociation{{
		PolicyArn: eksPolicyPrefix + "AmazonEKSClusterAdminPolicy", AccessScope: eksAccessScope{Type: "cluster"},
		AssociatedAt: now, ModifiedAt: now,
	}}
	_ = s.saveAccessEntry(c, e)
}
