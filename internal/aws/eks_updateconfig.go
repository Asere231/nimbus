package aws

import (
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
)

// A cluster's own settings, at its create and in UpdateClusterConfig.
//
// Four of them decide something: the authentication mode, the service address
// range, whether CoreDNS is installed, and deletion protection. The others are
// checked, kept and answered, and change nothing here: the API server listens
// on this machine whatever its endpoint access says, its logs are not exported
// to CloudWatch, and there is no KMS key to encrypt secrets with, no zone to
// shift from and no support to extend. What would make other nodes -- EKS Auto
// Mode, hybrid nodes and Outposts -- is refused.
//
// An update answers InProgress in real EKS. Here it says Successful at once,
// because by the time the call returns the setting has changed, and a pending
// one would send a client polling for something that already happened.

var refusedOfClusters = map[string]string{
	"computeConfig":             "EKS Auto Mode would start instances, and there are none",
	"storageConfig":             "EKS Auto Mode would make EBS volumes, and there are none",
	"zonalShiftConfig":          "there is one zone",
	"remoteNetworkConfig":       "there are no hybrid nodes",
	"outpostConfig":             "there are no Outposts",
	"controlPlaneScalingConfig": "a cluster has one control plane, of one size",
}

type eksClusterSettings struct {
	AccessConfig *struct {
		AuthenticationMode string `json:"authenticationMode"`
	} `json:"accessConfig"`
	Vpc *struct {
		SubnetIds             []string `json:"subnetIds"`
		SecurityGroupIds      []string `json:"securityGroupIds"`
		EndpointPublicAccess  *bool    `json:"endpointPublicAccess"`
		EndpointPrivateAccess *bool    `json:"endpointPrivateAccess"`
		PublicAccessCidrs     []string `json:"publicAccessCidrs"`
	} `json:"resourcesVpcConfig"`
	Logging            *eksLogging       `json:"logging"`
	UpgradePolicy      *eksUpgradePolicy `json:"upgradePolicy"`
	DeletionProtection *bool             `json:"deletionProtection"`
	Network            struct {
		ServiceIpv4Cidr      string `json:"serviceIpv4Cidr"`
		IPFamily             string `json:"ipFamily"`
		ElasticLoadBalancing struct {
			Enabled bool `json:"enabled"`
		} `json:"elasticLoadBalancing"`
	} `json:"kubernetesNetworkConfig"`
}

// apply puts what was sent over a cluster's settings, and says which update
// that is. The authentication mode is not here: see setEKSAuthMode.
func (set eksClusterSettings) apply(c *eksCluster) (*eksUpdate, *apiError) {
	update := newEKSUpdate("")
	if set.Network.ElasticLoadBalancing.Enabled {
		return nil, eksInvalid("Nimbus does not support kubernetesNetworkConfig.elasticLoadBalancing: EKS Auto Mode would make load balancers, and there are none")
	}
	is := func(typ string) {
		if update.Type == "" {
			update.Type = typ
		}
	}
	if v := set.Vpc; v != nil {
		vpc := &c.ResourcesVpcConfig
		if len(v.SubnetIds) > 0 || v.SecurityGroupIds != nil {
			is("VpcConfigUpdate")
			update.param("Subnets", v.SubnetIds)
			update.param("SecurityGroups", v.SecurityGroupIds)
		}
		if len(v.SubnetIds) > 0 {
			vpc.SubnetIds = v.SubnetIds
		}
		if v.SecurityGroupIds != nil {
			vpc.SecurityGroupIds = v.SecurityGroupIds
		}
		if v.EndpointPublicAccess != nil || v.EndpointPrivateAccess != nil || len(v.PublicAccessCidrs) > 0 {
			is("EndpointAccessUpdate")
		}
		if v.EndpointPublicAccess != nil {
			vpc.EndpointPublicAccess = *v.EndpointPublicAccess
			update.param("EndpointPublicAccess", fmt.Sprint(vpc.EndpointPublicAccess))
		}
		if v.EndpointPrivateAccess != nil {
			vpc.EndpointPrivateAccess = *v.EndpointPrivateAccess
			update.param("EndpointPrivateAccess", fmt.Sprint(vpc.EndpointPrivateAccess))
		}
		if !vpc.EndpointPublicAccess && !vpc.EndpointPrivateAccess {
			return nil, eksInvalid("Private and public endpoint access cannot be false")
		}
		for _, cidr := range v.PublicAccessCidrs {
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				return nil, eksInvalid("The following CIDRs are invalid in publicAccessCidrs: [%s]", cidr)
			}
		}
		if len(v.PublicAccessCidrs) > 0 {
			vpc.PublicAccessCidrs = v.PublicAccessCidrs
			update.param("PublicAccessCidrs", v.PublicAccessCidrs)
		}
	}
	if set.Logging != nil {
		is("LoggingUpdate")
		var aerr *apiError
		if c.Logging, aerr = c.Logging.with(*set.Logging); aerr != nil {
			return nil, aerr
		}
		update.param("ClusterLogging", set.Logging)
	}
	if p := set.UpgradePolicy; p != nil {
		is("UpgradePolicyUpdate")
		if p.SupportType != "STANDARD" && p.SupportType != "EXTENDED" {
			return nil, eksInvalid("upgradePolicy.supportType must be STANDARD or EXTENDED")
		}
		c.UpgradePolicy = p
		update.param("UpgradePolicy", p)
	}
	if set.DeletionProtection != nil {
		is("DeletionProtectionUpdate")
		c.DeletionProtection = *set.DeletionProtection
		update.param("DeletionProtection", fmt.Sprint(c.DeletionProtection))
	}
	return update, nil
}

type eksUpgradePolicy struct {
	SupportType string `json:"supportType"`
}

type eksEncryption struct {
	Resources []string `json:"resources"`
	Provider  struct {
		KeyArn string `json:"keyArn"`
	} `json:"provider"`
}

func checkEncryption(all []eksEncryption) *apiError {
	for _, e := range all {
		if len(all) > 1 || !slices.Equal(e.Resources, []string{"secrets"}) || !strings.HasPrefix(e.Provider.KeyArn, "arn:aws:kms:") {
			return eksInvalid("encryptionConfig must have one entry, for [secrets], with a KMS key's ARN")
		}
	}
	return nil
}

// eksLogging is which of the control plane's logs are exported. The API gives
// the types in two lists, those that are and those that are not.
type eksLogging struct {
	ClusterLogging []eksLogSetup `json:"clusterLogging,omitempty"`
}

type eksLogSetup struct {
	Types   []string `json:"types"`
	Enabled bool     `json:"enabled"`
}

var eksLogTypes = []string{"api", "audit", "authenticator", "controllerManager", "scheduler"}

func (l eksLogging) with(change eksLogging) (eksLogging, *apiError) {
	on := map[string]bool{}
	for _, setups := range [][]eksLogSetup{l.ClusterLogging, change.ClusterLogging} {
		for _, setup := range setups {
			for _, typ := range setup.Types {
				if !slices.Contains(eksLogTypes, typ) {
					return l, eksInvalid("%s is not a log type; they are %s", typ, strings.Join(eksLogTypes, ", "))
				}
				on[typ] = setup.Enabled
			}
		}
	}
	var out eksLogging
	for _, enabled := range []bool{true, false} {
		setup := eksLogSetup{Enabled: enabled}
		for _, typ := range eksLogTypes {
			if on[typ] == enabled {
				setup.Types = append(setup.Types, typ)
			}
		}
		if len(setup.Types) > 0 {
			out.ClusterLogging = append(out.ClusterLogging, setup)
		}
	}
	return out, nil
}

// defaultServiceCIDR is k3s's own, answered because it is what is used.
const defaultServiceCIDR = "10.43.0.0/16"

// serviceCIDR checks the range a cluster's services get addresses from, by the
// rules on the API's own page: private, and between /24 and /12.
func serviceCIDR(cidr, family string) (string, *apiError) {
	if family != "" && family != "ipv4" {
		return "", eksInvalid("Nimbus does not support ipFamily %s: a cluster's network here has IPv4 only", family)
	}
	if cidr == "" {
		return defaultServiceCIDR, nil
	}
	ip, block, err := net.ParseCIDR(cidr)
	if err != nil || !ip.Equal(block.IP) || !ip.IsPrivate() || ip.To4() == nil {
		return "", eksInvalid("Invalid service IPv4 CIDR %s: it must be a block within 10.0.0.0/8, 172.16.0.0/12 or 192.168.0.0/16", cidr)
	}
	if ones, _ := block.Mask.Size(); ones < 12 || ones > 24 {
		return "", eksInvalid("Invalid service IPv4 CIDR %s: it must be between /24 and /12", cidr)
	}
	if _, pods, _ := net.ParseCIDR("10.42.0.0/16"); pods.Contains(ip) || block.Contains(pods.IP) {
		return "", eksInvalid("Nimbus gives pods addresses from 10.42.0.0/16, so services cannot have %s", cidr)
	}
	return cidr, nil
}

// networkArgs has k3s use it, with DNS at the block's tenth address, as EKS has.
func (c *eksCluster) networkArgs() []string {
	cidr, _ := c.KubernetesNetworkConfig["serviceIpv4Cidr"].(string)
	ip, _, err := net.ParseCIDR(cidr)
	if err != nil || cidr == defaultServiceCIDR {
		return nil
	}
	dns := ip.To4()
	dns[3] += 10
	return []string{"--service-cidr", cidr, "--cluster-dns", dns.String()}
}

// updateEKSClusterConfig handles POST /clusters/{name}/update-config.
func (s *Server) updateEKSClusterConfig(w http.ResponseWriter, r *http.Request, name string) *apiError {
	var req eksClusterSettings
	if aerr := readEKS(r, &req, refusedOfClusters); aerr != nil {
		return aerr
	}
	c, aerr := s.loadEKSCluster(name)
	if aerr != nil {
		return aerr
	}
	mode := ""
	if req.AccessConfig != nil {
		if mode = req.AccessConfig.AuthenticationMode; authModeRank(mode) < 0 {
			return eksInvalid("accessConfig.authenticationMode must be one of API, API_AND_CONFIG_MAP, CONFIG_MAP")
		}
	}
	if req.Network.ServiceIpv4Cidr != "" || req.Network.IPFamily != "" {
		return eksInvalid("A cluster's service address range and IP family are set when it is created and cannot be changed")
	}
	update, aerr := req.apply(c) // a first time, on a copy, to see that it can be
	if aerr != nil {
		return aerr
	}
	if mode != "" {
		if aerr := s.setEKSAuthMode(c.Arn, mode); aerr != nil {
			return aerr
		}
		update.Type = orDefault(update.Type, "AccessConfigUpdate")
		update.param("AuthenticationMode", mode)
	}
	if update.Type == "" {
		return eksInvalid("The type for cluster update was not provided.")
	}
	update.Status = "Successful"
	if err := updateTyped(s, c.Arn, func(c *eksCluster) {
		if _, aerr = req.apply(c); aerr == nil {
			c.Updates = update.onto(c.Updates)
		}
	}); err != nil {
		return notFoundJSON("cluster", name)
	}
	if aerr != nil {
		return aerr
	}
	writeJSON(w, 200, map[string]any{"update": update})
	return nil
}

// authModeRank orders the modes along the one road they may travel:
// CONFIG_MAP -> API_AND_CONFIG_MAP -> API. A move to a rank at or above
// the current one is allowed, which also makes re-applying the same mode
// a clean no-op rather than an error.
//
// AWS states two prohibitions verbatim, and the ordering is derived from
// them rather than invented (grant-k8s-access.html, read 2026-12-09):
// "Once the access entry method is enabled, it cannot be disabled" --
// so nothing may return to CONFIG_MAP -- and "If the ConfigMap method is
// not enabled during cluster creation, it cannot be enabled later" --
// so API may not become API_AND_CONFIG_MAP. What AWS does NOT state in
// words is that API_AND_CONFIG_MAP may move to API; that is this
// ordering's own reading, and it is the end state of the migration AWS
// documents, so it is the forgiving direction of the one thing left open.
//
// Note the docs spell the middle mode `API_AND_CONFIGMAP` on the
// migration page and `API_AND_CONFIG_MAP` in the table on
// grant-k8s-access.html. The API is what counts, and botocore's model
// has `API_AND_CONFIG_MAP`.
func authModeRank(mode string) int {
	switch mode {
	case authModeConfigMap:
		return 0
	case authModeBoth:
		return 1
	case authModeAPI:
		return 2
	}
	return -1
}

// setEKSAuthMode moves a cluster's authentication mode under the store's
// lock.
//
// The one-way CHECK is inside the lock with the write, not above it,
// because "read the current mode, decide, write the new one" is exactly
// the get-then-put this project has a rule about: two updates applied at
// once would each read the old mode and the second to write would restore
// its own, so a cluster could reach API and then be walked back to
// CONFIG_MAP with both calls reporting success.
func (s *Server) setEKSAuthMode(id, want string) *apiError {
	var aerr *apiError
	err := s.store.Update(id, func(body map[string]any) error {
		ac, _ := body["accessConfig"].(map[string]any)
		if ac == nil {
			// A cluster created with no accessConfig is CONFIG_MAP, the
			// EKS API's documented default -- so the block is created
			// here rather than the absence being read as "any mode".
			ac = map[string]any{}
			body["accessConfig"] = ac
		}
		have, _ := ac["authenticationMode"].(string)
		if have == "" {
			have = authModeConfigMap
		}
		if authModeRank(want) < authModeRank(have) {
			// One way only, as in real EKS. Going back would strip the
			// access entries of their effect while the ConfigMap that
			// used to grant access may no longer exist -- locking
			// everyone out of a running cluster. A silent no-op would be
			// worse than the refusal: the configuration would say one
			// mode and the cluster use another.
			aerr = &apiError{Status: 400, Code: "InvalidRequestException",
				Message: "a cluster cannot move from " + have + " back to " + want +
					"; EKS authentication mode changes are one-way " +
					"(CONFIG_MAP -> API_AND_CONFIG_MAP -> API)"}
			return fmt.Errorf("refused")
		}
		ac["authenticationMode"] = want
		return nil
	})
	if aerr != nil {
		return aerr
	}
	if err != nil {
		return &apiError{Status: 500, Code: "ServerException", Message: err.Error()}
	}
	return nil
}
