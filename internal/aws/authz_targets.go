package aws

import (
	"net/http"
	"strings"
)

// Which permission every other service's requests need.
//
// The Query services are nearly free: their action is the `Action`
// parameter with the service prefixed, so `Action=DescribeVpcs` in an
// `ec2` credential scope is `ec2:DescribeVpcs` and no table is needed.
// What a table WOULD be needed for is the resource, and for most of these
// calls there is honestly nothing to name: AWS itself requires `"*"` for
// almost every Describe, because a filter-based query has no single
// resource. So the rule here is to name the resource when the request
// names one and `*` when it does not, and to say so rather than invent a
// granularity that does not exist.
//
// The JSON services are different again. DynamoDB and CloudWatch Logs put
// the action in `X-Amz-Target` and the resource in the body; Lambda and EKS
// put both in the path. All four are tabulated below, next to the shape of
// the request rather than next to the handler, because what matters is
// that the two agree.

// --- EC2 ------------------------------------------------------------------

func (s *Server) ec2Target(r *http.Request) (target, bool) {
	p, err := readParams(r)
	if err != nil {
		return target{}, false
	}
	action := p.str("Action")
	if action == "" {
		return target{}, false
	}
	// EC2 resource-level permissions, for the actions that name an
	// EXISTING resource. See ec2Resources.
	primary, others := s.ec2Resources(p, action)
	return target{Action: "ec2:" + action, Resource: primary, Others: others}, true
}

// ec2ARN builds the ARN real AWS names an EC2 resource by.
//
// `arn:aws:ec2:{region}:{account}:{kind}/{id}`. The format has to be
// exactly right: a policy that grants a specific ARN stops matching if
// Nimbus composes a different one, so getting this wrong turns a working
// narrow policy into a refused apply -- which is the one direction
// narrowing CAN hurt a client, and the reason this was left as "*" until
// the shape could be pinned by a test.
func (s *Server) ec2ARN(kind, id string) string {
	return "arn:aws:ec2:" + s.cfg.Region + ":" + s.cfg.AccountID + ":" + kind + "/" + id
}

// ec2IDKinds maps the id prefixes Nimbus issues to the ARN kind AWS uses
// for them. Note `natgateway` and `key-pair`, which are NOT the prefix
// with a hyphen: an ARN kind is its own vocabulary.
var ec2IDKinds = map[string]string{
	"i":      "instance",
	"vpc":    "vpc",
	"subnet": "subnet",
	"sg":     "security-group",
	"rtb":    "route-table",
	"igw":    "internet-gateway",
	"nat":    "natgateway",
	"eni":    "network-interface",
	"vol":    "volume",
}

// ec2KindForID reads the kind off an id's prefix, which is the only thing
// that says what an opaque EC2 id refers to. Used where a request names
// resources of MIXED kinds -- CreateTags takes any id at all.
func ec2KindForID(id string) (string, bool) {
	prefix, _, found := strings.Cut(id, "-")
	if !found {
		return "", false
	}
	kind, ok := ec2IDKinds[prefix]
	return kind, ok
}

// ec2ResourceParams names, per action, the parameter that identifies what
// is being acted on and the ARN kind it implies.
//
// Only actions that name an EXISTING resource are here. A CREATE is
// deliberately absent: real AWS evaluates those against the resource about
// to exist (`instance/*`), which Nimbus cannot name usefully, so they stay
// "*" -- too much rather than too little, and stated rather than hidden.
//
// The parameter is read as a LIST first and then as a scalar, because EC2
// spells a single id both ways depending on the action: `TerminateInstances`
// sends `InstanceId.1` while `DescribeInstanceAttribute` sends `InstanceId`.
var ec2ResourceParams = map[string]struct{ param, kind string }{
	// Instance lifecycle -- the actions a narrow policy is usually written
	// for ("may stop only this one").
	"TerminateInstances":                   {"InstanceId", "instance"},
	"StartInstances":                       {"InstanceId", "instance"},
	"StopInstances":                        {"InstanceId", "instance"},
	"RebootInstances":                      {"InstanceId", "instance"},
	"DescribeInstanceAttribute":            {"InstanceId", "instance"},
	"DescribeInstanceCreditSpecifications": {"InstanceId", "instance"},

	// VPC and its parts.
	"DeleteVpc":             {"VpcId", "vpc"},
	"ModifyVpcAttribute":    {"VpcId", "vpc"},
	"DescribeVpcAttribute":  {"VpcId", "vpc"},
	"DeleteSubnet":          {"SubnetId", "subnet"},
	"ModifySubnetAttribute": {"SubnetId", "subnet"},

	// Security groups. The rule changes with the action: deleting one
	// names the group, while authorising a rule also names the group,
	// because the rule is not a resource of its own.
	"DeleteSecurityGroup":           {"GroupId", "security-group"},
	"AuthorizeSecurityGroupIngress": {"GroupId", "security-group"},
	"AuthorizeSecurityGroupEgress":  {"GroupId", "security-group"},
	"RevokeSecurityGroupIngress":    {"GroupId", "security-group"},
	"RevokeSecurityGroupEgress":     {"GroupId", "security-group"},

	// Routing.
	"DeleteRouteTable":       {"RouteTableId", "route-table"},
	"CreateRoute":            {"RouteTableId", "route-table"},
	"DeleteRoute":            {"RouteTableId", "route-table"},
	"AssociateRouteTable":    {"RouteTableId", "route-table"},
	"DisassociateRouteTable": {"AssociationId", "route-table"},

	// Gateways.
	"DeleteInternetGateway": {"InternetGatewayId", "internet-gateway"},
	"AttachInternetGateway": {"InternetGatewayId", "internet-gateway"},
	"DetachInternetGateway": {"InternetGatewayId", "internet-gateway"},
	"DeleteNatGateway":      {"NatGatewayId", "natgateway"},

	// A key pair is named rather than given an id, so its ARN carries the
	// name -- which is what AWS does too.
	"DeleteKeyPair": {"KeyName", "key-pair"},
}

// ec2Resources works out what an EC2 request acts on.
//
// Returns the first resource and any further ones. A request naming
// several requires permission on ALL of them, which is what real AWS
// does: terminating two instances with access to one is refused outright
// rather than half-done.
func (s *Server) ec2Resources(p params, action string) (string, []string) {
	// CreateTags and DeleteTags take ids of ANY kind, so the kind comes
	// from each id's own prefix. This is the one action where a prefix
	// table is the only thing that can say what is being tagged -- and it
	// is worth getting right, because "may tag only its own instances" is
	// a policy people really write.
	if action == "CreateTags" || action == "DeleteTags" {
		return s.ec2ARNsFor(p.list("ResourceId", ""))
	}

	spec, ok := ec2ResourceParams[action]
	if !ok {
		// Every Describe, and every create. AWS itself requires "*" for a
		// filter-based query, because it has no single resource.
		return "*", nil
	}

	ids := p.list(spec.param, "")
	if len(ids) == 0 {
		if one := p.str(spec.param); one != "" {
			ids = []string{one}
		}
	}
	if len(ids) == 0 {
		// Named nothing. Widen rather than refuse: a malformed request is
		// the handler's to explain, and a denial naming an empty resource
		// in its place is a worse answer -- the rule sts:AssumeRole
		// already follows.
		return "*", nil
	}

	arns := make([]string, 0, len(ids))
	for _, id := range ids {
		arns = append(arns, s.ec2ARN(spec.kind, id))
	}
	return arns[0], arns[1:]
}

// ec2ARNsFor turns a list of mixed ids into ARNs, keeping any whose kind
// is unknown as "*".
//
// An id Nimbus does not recognise widens to "*" rather than being guessed
// at: inventing a kind would compose an ARN no policy can match, which
// would refuse a request that should have been allowed.
func (s *Server) ec2ARNsFor(ids []string) (string, []string) {
	if len(ids) == 0 {
		return "*", nil
	}
	arns := make([]string, 0, len(ids))
	for _, id := range ids {
		if kind, ok := ec2KindForID(id); ok {
			arns = append(arns, s.ec2ARN(kind, id))
			continue
		}
		arns = append(arns, "*")
	}
	return arns[0], arns[1:]
}

// --- IAM ------------------------------------------------------------------

// iamResourceParams are the parameters that name the entity an IAM call is
// about, and the ARN kind each implies. IAM's resource ARNs are
// `arn:aws:iam::acct:role/name`, which is also the store's id -- see
// iamARN -- so this needs no lookup.
var iamResourceParams = []struct{ param, kind string }{
	{"RoleName", "role"},
	{"UserName", "user"},
	{"InstanceProfileName", "instance-profile"},
}

func (s *Server) iamTarget(r *http.Request) (target, bool) {
	p, err := readParams(r)
	if err != nil {
		return target{}, false
	}
	action := p.str("Action")
	if action == "" {
		return target{}, false
	}

	resource := "*"
	// A PolicyArn is already an ARN; everything else is a name that has
	// to be turned into one.
	if arn := p.str("PolicyArn"); arn != "" {
		resource = arn
	} else {
		for _, candidate := range iamResourceParams {
			if name := p.str(candidate.param); name != "" {
				resource = s.iamARN(candidate.kind, p.strOr("Path", "/"), name)
				break
			}
		}
	}
	return target{Action: "iam:" + action, Resource: resource}, true
}

// --- the JSON services, whose action is a header --------------------------

// jsonTarget covers DynamoDB and CloudWatch Logs: `X-Amz-Target:
// DynamoDB_20120810.PutItem`, the body carrying whatever the call is about.
//
// The two spell their fields differently -- Logs is lowerCamelCase
// (`logGroupName`) where DynamoDB is TitleCase (`TableName`) -- which is
// why the body key is passed in rather than guessed. "It is JSON like the
// other one" is not enough to go on, as logs.go already says.
func (s *Server) jsonTarget(r *http.Request, service, bodyKey string, arn func(string) string) (target, bool) {
	action := r.Header.Get("X-Amz-Target")
	if i := strings.LastIndex(action, "."); i >= 0 {
		action = action[i+1:]
	}
	if action == "" {
		return target{}, false
	}

	resource := "*"
	var body map[string]any
	if readJSON(r, &body) == nil {
		if name := str(body[bodyKey]); name != "" {
			resource = arn(name)
		}
		// Tagging and untagging name the thing by ARN instead.
		if named := str(body["ResourceArn"]); named != "" {
			resource = named
		}
		if named := str(body["resourceArn"]); named != "" {
			resource = named
		}
	}
	return target{Action: service + ":" + action, Resource: resource}, true
}

func (s *Server) dynamoTarget(r *http.Request) (target, bool) {
	// Streams shares the service prefix (`dynamodb:GetRecords`) but names
	// a STREAM, so its resource comes out of StreamArn rather than being
	// built from a table name -- which the body for these calls does not
	// carry. ListStreams may name a table, and a GetRecords names neither:
	// its only argument is an opaque iterator, so there is nothing to
	// narrow to and "*" is the honest answer, which real AWS also requires.
	if strings.HasPrefix(r.Header.Get("X-Amz-Target"), streamsTargetPrefix) {
		return s.jsonTarget(r, "dynamodb", "StreamArn", func(arn string) string { return arn })
	}
	return s.jsonTarget(r, "dynamodb", "TableName", s.dynamoTableARN)
}

func (s *Server) logsTarget(r *http.Request) (target, bool) {
	return s.jsonTarget(r, "logs", "logGroupName", s.logGroupARN)
}

// --- Lambda ---------------------------------------------------------------

// lambdaTarget mirrors serveLambda's switch. Lambda's paths are versioned
// per OPERATION rather than per service, so the version segment is ignored
// and the shape after it is what matters.
func (s *Server) lambdaTarget(r *http.Request) (target, bool) {
	parts := pathParts(r.URL.Path)
	all := target{Resource: "*"}

	// /{version}/tags/{arn}, with the ARN URL-encoded into ONE segment,
	// colons and all.
	if len(parts) == 3 && parts[1] == "tags" {
		arn := lambdaName(parts[2])
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:ListTags", Resource: parts[2]}, true
		case http.MethodPost:
			return target{Action: "lambda:TagResource", Resource: arn}, true
		case http.MethodDelete:
			return target{Action: "lambda:UntagResource", Resource: arn}, true
		}
		return target{}, false
	}

	// Concurrency, both families. Named against the FUNCTION's ARN,
	// because that is the resource a policy writes about -- there is no
	// separate concurrency resource to grant on.
	if action, ok := concurrencyActionFor(r.Method, parts); ok {
		if action == "" {
			return target{}, false
		}
		return target{Action: action, Resource: s.lambdaARN(lambdaName(parts[2]))}, true
	}

	// Layers: their own collection under a path version of their own.
	// Classified beside the routing it mirrors, as everything here is --
	// a classifier that disagrees with its router authorizes one thing
	// and serves another.
	//
	// Note which ARN each action names, because the two are different
	// resources in a policy: publishing and listing versions name the
	// LAYER, while getting and deleting name one VERSION. A policy
	// granting `lambda:GetLayerVersion` on `...:layer:shared:*` is the
	// ordinary way to write "any version of this layer", and it can only
	// match if the request's resource is the version.
	if len(parts) >= 2 && parts[1] == "layers" {
		if len(parts) == 2 {
			if r.Method != http.MethodGet {
				return target{}, false
			}
			// GetLayerVersionByArn is a GET on the collection with the
			// version ARN in the query. Real AWS authorizes it as
			// GetLayerVersion, not as a listing.
			if a := r.URL.Query().Get("Arn"); a != "" {
				return target{Action: "lambda:GetLayerVersion", Resource: a}, true
			}
			return target{Action: "lambda:ListLayers", Resource: all.Resource}, true
		}
		layer := s.layerARN(parts[2])
		switch {
		case len(parts) == 4 && parts[3] == "versions" && r.Method == http.MethodPost:
			return target{Action: "lambda:PublishLayerVersion", Resource: layer}, true
		case len(parts) == 4 && parts[3] == "versions" && r.Method == http.MethodGet:
			return target{Action: "lambda:ListLayerVersions", Resource: layer}, true
		case len(parts) == 5 && parts[3] == "versions" && r.Method == http.MethodGet:
			return target{Action: "lambda:GetLayerVersion", Resource: layer + ":" + parts[4]}, true
		case len(parts) == 5 && parts[3] == "versions" && r.Method == http.MethodDelete:
			return target{Action: "lambda:DeleteLayerVersion", Resource: layer + ":" + parts[4]}, true
		// The version's policy. Named against the VERSION, which is the
		// resource the policy is about.
		case len(parts) == 6 && parts[5] == "policy" && r.Method == http.MethodPost:
			return target{Action: "lambda:AddLayerVersionPermission",
				Resource: layer + ":" + parts[4]}, true
		case len(parts) == 6 && parts[5] == "policy" && r.Method == http.MethodGet:
			return target{Action: "lambda:GetLayerVersionPolicy",
				Resource: layer + ":" + parts[4]}, true
		case len(parts) == 7 && parts[5] == "policy" && r.Method == http.MethodDelete:
			return target{Action: "lambda:RemoveLayerVersionPermission",
				Resource: layer + ":" + parts[4]}, true
		}
		return target{}, false
	}

	if len(parts) < 2 || parts[1] != "functions" {
		return target{}, false
	}
	if len(parts) == 2 {
		switch r.Method {
		case http.MethodPost:
			return target{Action: "lambda:CreateFunction", Resource: all.Resource}, true
		case http.MethodGet:
			return target{Action: "lambda:ListFunctions", Resource: all.Resource}, true
		}
		return target{}, false
	}

	// An event source mapping is its own collection, named by UUID rather
	// than by function, so it is classified before the function-shaped
	// paths below -- which would otherwise read the UUID as a name.
	if parts[1] == "event-source-mappings" {
		action := map[string]string{
			http.MethodPost: "CreateEventSourceMapping", http.MethodGet: "GetEventSourceMapping",
			http.MethodPut: "UpdateEventSourceMapping", http.MethodDelete: "DeleteEventSourceMapping",
		}[r.Method]
		if action == "" {
			return target{}, false
		}
		if len(parts) == 2 && r.Method == http.MethodGet {
			action = "ListEventSourceMappings"
		}
		resource := all.Resource
		if len(parts) == 3 {
			resource = s.esmARN(parts[2])
		}
		return target{Action: "lambda:" + action, Resource: resource}, true
	}

	arn := s.lambdaARN(lambdaName(parts[2]))
	if len(parts) == 3 {
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:GetFunction", Resource: arn}, true
		case http.MethodDelete:
			return target{Action: "lambda:DeleteFunction", Resource: arn}, true
		}
		return target{}, false
	}

	switch parts[3] {
	case "configuration":
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:GetFunctionConfiguration", Resource: arn}, true
		case http.MethodPut:
			return target{Action: "lambda:UpdateFunctionConfiguration", Resource: arn}, true
		}
	case "code":
		if r.Method == http.MethodPut {
			return target{Action: "lambda:UpdateFunctionCode", Resource: arn}, true
		}
	case "invocations":
		// A qualified invoke's resource is the QUALIFIED ARN, which is
		// what makes "may invoke the prod alias but not $LATEST" a
		// policy a person can write -- the whole reason aliases exist.
		// Real AWS resolves an alias's permissions against the alias's
		// own ARN, not the version behind it.
		if q := lambdaQualifier(parts[2], r); q != "" {
			return target{Action: "lambda:InvokeFunction", Resource: arn + ":" + q}, true
		}
		return target{Action: "lambda:InvokeFunction", Resource: arn}, true
	case "versions":
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:ListVersionsByFunction", Resource: arn}, true
		case http.MethodPost:
			return target{Action: "lambda:PublishVersion", Resource: arn}, true
		}
	case "url":
		// Note the action names: AWS spells them `...FunctionUrlConfig`,
		// with Url rather than URL, and POST creates where PUT updates --
		// two different permissions on one path and method pair.
		switch r.Method {
		case http.MethodPost:
			return target{Action: "lambda:CreateFunctionUrlConfig", Resource: arn}, true
		case http.MethodPut:
			return target{Action: "lambda:UpdateFunctionUrlConfig", Resource: arn}, true
		case http.MethodGet:
			return target{Action: "lambda:GetFunctionUrlConfig", Resource: arn}, true
		case http.MethodDelete:
			return target{Action: "lambda:DeleteFunctionUrlConfig", Resource: arn}, true
		}
	case "urls":
		if r.Method == http.MethodGet {
			return target{Action: "lambda:ListFunctionUrlConfigs", Resource: arn}, true
		}
	case "aliases":
		// An alias's own ARN is the resource for the calls that name one,
		// and the function's for the calls that do not.
		aliasARN := arn
		if len(parts) == 5 {
			aliasARN = arn + ":" + parts[4]
		}
		switch {
		case len(parts) == 4 && r.Method == http.MethodPost:
			return target{Action: "lambda:CreateAlias", Resource: arn}, true
		case len(parts) == 4 && r.Method == http.MethodGet:
			return target{Action: "lambda:ListAliases", Resource: arn}, true
		case len(parts) == 5 && r.Method == http.MethodGet:
			return target{Action: "lambda:GetAlias", Resource: aliasARN}, true
		case len(parts) == 5 && r.Method == http.MethodPut:
			return target{Action: "lambda:UpdateAlias", Resource: aliasARN}, true
		case len(parts) == 5 && r.Method == http.MethodDelete:
			return target{Action: "lambda:DeleteAlias", Resource: aliasARN}, true
		}
	case "policy":
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:GetPolicy", Resource: arn}, true
		case http.MethodPost:
			return target{Action: "lambda:AddPermission", Resource: arn}, true
		case http.MethodDelete:
			return target{Action: "lambda:RemovePermission", Resource: arn}, true
		}
	case "code-signing-config":
		if r.Method == http.MethodGet {
			return target{Action: "lambda:GetFunctionCodeSigningConfig", Resource: arn}, true
		}
	}
	return target{}, false
}

// --- EKS ------------------------------------------------------------------

// accessEntryTarget classifies the access-entry calls. A create or list
// names the CLUSTER; everything else names the entry's own ARN, which
// carries a uuid and so is looked up. An entry that does not exist is
// "*", the strictest request resource -- a narrow policy does not match
// it -- rather than an invented ARN a broad one might.
func (s *Server) accessEntryTarget(r *http.Request, parts []string) (target, bool) {
	cluster := s.eksClusterARN(parts[1])
	if len(parts) == 3 {
		switch r.Method {
		case http.MethodPost:
			return target{Action: "eks:CreateAccessEntry", Resource: cluster}, true
		case http.MethodGet:
			return target{Action: "eks:ListAccessEntries", Resource: cluster}, true
		}
		return target{}, false
	}
	resource := "*"
	if c, aerr := s.loadEKSCluster(parts[1]); aerr == nil {
		if res, _ := s.findAccessEntry(c, parts[3]); res != nil {
			resource = res.ID
		}
	}
	var action string
	switch {
	case len(parts) == 4 && r.Method == http.MethodGet:
		action = "eks:DescribeAccessEntry"
	case len(parts) == 4 && r.Method == http.MethodPost:
		action = "eks:UpdateAccessEntry"
	case len(parts) == 4 && r.Method == http.MethodDelete:
		action = "eks:DeleteAccessEntry"
	case len(parts) == 5 && parts[4] == "access-policies" && r.Method == http.MethodPost:
		action = "eks:AssociateAccessPolicy"
	case len(parts) == 5 && parts[4] == "access-policies" && r.Method == http.MethodGet:
		action = "eks:ListAssociatedAccessPolicies"
	case len(parts) == 6 && parts[4] == "access-policies" && r.Method == http.MethodDelete:
		action = "eks:DisassociateAccessPolicy"
	default:
		return target{}, false
	}
	return target{Action: action, Resource: resource}, true
}

// eksTarget mirrors serveEKS's switch.
func (s *Server) eksTarget(r *http.Request) (target, bool) {
	// The ESCAPED path, as serveEKS splits it: a principal ARN is one
	// segment with its slashes sent as %2F.
	parts := eksPathParts(r)
	if len(parts) == 1 && parts[0] == "access-policies" && r.Method == http.MethodGet {
		return target{Action: "eks:ListAccessPolicies", Resource: "*"}, true
	}
	if len(parts) == 0 || parts[0] != "clusters" {
		return target{}, false
	}
	if len(parts) >= 3 && parts[2] == "access-entries" {
		return s.accessEntryTarget(r, parts)
	}

	switch len(parts) {
	case 1:
		switch r.Method {
		case http.MethodPost:
			return target{Action: "eks:CreateCluster", Resource: "*"}, true
		case http.MethodGet:
			return target{Action: "eks:ListClusters", Resource: "*"}, true
		}
	case 2:
		arn := s.eksClusterARN(parts[1])
		switch r.Method {
		case http.MethodGet:
			return target{Action: "eks:DescribeCluster", Resource: arn}, true
		case http.MethodDelete:
			return target{Action: "eks:DeleteCluster", Resource: arn}, true
		}
	case 3:
		if parts[2] == "node-groups" {
			arn := s.eksClusterARN(parts[1])
			switch r.Method {
			case http.MethodPost:
				return target{Action: "eks:CreateNodegroup", Resource: arn}, true
			case http.MethodGet:
				return target{Action: "eks:ListNodegroups", Resource: arn}, true
			}
		}
	case 4:
		if parts[2] == "node-groups" {
			arn := s.eksNodegroupARN(parts[1], parts[3])
			switch r.Method {
			case http.MethodGet:
				return target{Action: "eks:DescribeNodegroup", Resource: arn}, true
			case http.MethodDelete:
				return target{Action: "eks:DeleteNodegroup", Resource: arn}, true
			}
		}
	}
	return target{}, false
}
