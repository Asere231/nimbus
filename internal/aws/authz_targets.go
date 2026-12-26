package aws

import (
	"net/http"
	"net/url"
	"sort"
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
	return target{Action: "ec2:" + action, Resource: primary, Others: others, Tagging: s.ec2Tagging(p, action)}, true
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

	"eipalloc": "elastic-ip",
	"acl":      "network-acl",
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
// Only actions that name an EXISTING resource are here. The creates are in
// ec2Creates.
//
// The parameter is read as a LIST first and then as a scalar, because EC2
// spells a single id both ways depending on the action: `TerminateInstances`
// sends `InstanceId.1` while `DescribeInstanceAttribute` sends `InstanceId`.
var ec2ResourceParams = map[string]struct{ param, kind string }{
	// Instance lifecycle -- the actions a narrow policy is usually written
	// for ("may stop only this one").
	"TerminateInstances":        {"InstanceId", "instance"},
	"StartInstances":            {"InstanceId", "instance"},
	"StopInstances":             {"InstanceId", "instance"},
	"RebootInstances":           {"InstanceId", "instance"},
	"DescribeInstanceAttribute": {"InstanceId", "instance"},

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
	"DeleteRouteTable":    {"RouteTableId", "route-table"},
	"CreateRoute":         {"RouteTableId", "route-table"},
	"DeleteRoute":         {"RouteTableId", "route-table"},
	"AssociateRouteTable": {"RouteTableId", "route-table"},
	"ReplaceRoute":        {"RouteTableId", "route-table"},

	// Network ACLs.
	"DeleteNetworkAcl":       {"NetworkAclId", "network-acl"},
	"CreateNetworkAclEntry":  {"NetworkAclId", "network-acl"},
	"ReplaceNetworkAclEntry": {"NetworkAclId", "network-acl"},
	"DeleteNetworkAclEntry":  {"NetworkAclId", "network-acl"},

	// Gateways.
	"DeleteInternetGateway": {"InternetGatewayId", "internet-gateway"},
	"DeleteNatGateway":      {"NatGatewayId", "natgateway"},

	// A key pair is named rather than given an id, so its ARN carries the
	// name -- which is what AWS does too.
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

	if arns := s.ec2Named(p, action); len(arns) > 0 {
		return arns[0], arns[1:]
	}

	spec, ok := ec2ResourceParams[action]
	if !ok {
		// Every Describe. AWS itself requires "*" for a filter-based
		// query, because it has no single resource.
		return "*", nil
	}

	// Both forms count when a request carries both. The handler reads only one
	// of them, and until 2026-12-26 this read the other: `NetworkAclId.1` was
	// what was asked about, and `NetworkAclId` what was deleted.
	ids := p.list(spec.param, "")
	if one := p.str(spec.param); one != "" && !contains(ids, one) {
		ids = append(ids, one)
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

// ec2Named covers the actions that need several kinds of resource at once:
// the creates, and the two that join an internet gateway to a VPC.
//
// Which kinds each needs is AWS's service authorization reference
// (docs.aws.amazon.com/service-authorization, list_amazonec2, read
// 2026-12-12): the starred ones always, an unstarred one when the request
// names it. A resource that does not exist yet is `vpc/*`, which is how AWS
// writes it, so a policy granting `vpc/*` matches and one naming a single VPC
// does not. Until then they were all "*", which only a policy on "*" matches:
// a narrow policy could create nothing.
func (s *Server) ec2Named(p params, action string) []string {
	// one is the resource a parameter names, or every one of its kind.
	one := func(kind, id string) string {
		if id == "" {
			id = "*"
		}
		return s.ec2ARN(kind, id)
	}
	var arns []string
	given := func(kind, id string) {
		if id != "" {
			arns = append(arns, s.ec2ARN(kind, id))
		}
	}
	switch action {
	case "CreateVpc":
		return []string{one("vpc", "")}
	case "CreateSubnet":
		return []string{one("subnet", ""), one("vpc", p.str("VpcId"))}
	case "CreateInternetGateway":
		return []string{one("internet-gateway", "")}
	case "AttachInternetGateway", "DetachInternetGateway":
		return []string{one("internet-gateway", p.str("InternetGatewayId")), one("vpc", p.str("VpcId"))}
	case "CreateRouteTable":
		return []string{one("route-table", ""), one("vpc", p.str("VpcId"))}
	case "DisassociateRouteTable":
		// It names the association, and the permission is on the table.
		for _, rt := range list[routeTable](s, typeRouteTbl) {
			for _, a := range rt.AssociationSet {
				if a.RouteTableAssociationID == p.str("AssociationId") {
					return []string{one("route-table", rt.RouteTableID)}
				}
			}
		}
		return nil
	case "CreateSecurityGroup":
		arns = append(arns, one("security-group", ""))
		given("vpc", p.str("VpcId"))
	case "DeleteKeyPair":
		// Its ARN has the name, and a request may give only the id.
		if k := s.keyPairNamed(p.str("KeyName"), p.str("KeyPairId")); k != nil {
			return []string{one("key-pair", k.KeyName)}
		}
		return []string{one("key-pair", p.str("KeyName"))}
	case "CreateNatGateway":
		arns = append(arns, one("natgateway", ""))
		given("subnet", p.str("SubnetId"))
		given("elastic-ip", p.str("AllocationId"))
	case "AllocateAddress":
		return []string{one("elastic-ip", "")}
	case "ReleaseAddress", "AssociateAddress", "DisassociateAddress":
		// Any of the three names an address by its id, by the address itself
		// or by the association on it.
		id := p.str("AllocationId")
		if e := s.findAddress(p); e != nil {
			id = e.AllocationID
		}
		arns = append(arns, one("elastic-ip", id))
		if action == "AssociateAddress" {
			given("instance", p.str("InstanceId"))
			given("network-interface", p.str("NetworkInterfaceId"))
		}
	case "CreateNetworkAcl":
		return []string{one("network-acl", ""), one("vpc", p.str("VpcId"))}
	case "ReplaceNetworkAclAssociation":
		arns = append(arns, one("network-acl", p.str("NetworkAclId")))
		_, on := s.naclOfAssociation(p.str("AssociationId"))
		arns = append(arns, one("subnet", on))
	case "ImportKeyPair":
		return []string{one("key-pair", p.str("KeyName"))}
	case "RunInstances":
		// An image belongs to whoever published it, so its ARN names no
		// account. The subnet and groups may ride on the interface.
		subnet := p.strOr("SubnetId", p.str("NetworkInterface.1.SubnetId"))
		groups := append(p.list("SecurityGroupId", ""), p.list("NetworkInterface.1.SecurityGroupId", "")...)
		arns = append(arns,
			"arn:aws:ec2:"+s.cfg.Region+"::image/"+p.strOr("ImageId", "*"),
			one("instance", ""), one("network-interface", ""), one("volume", ""), one("subnet", subnet))
		if len(groups) == 0 {
			groups = []string{"*"}
		}
		for _, id := range groups {
			arns = append(arns, one("security-group", id))
		}
		given("key-pair", p.str("KeyName"))
	}
	return arns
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
		if k := s.keyPairNamed("", id); k != nil {
			arns = append(arns, s.ec2ARN("key-pair", k.KeyName))
			continue
		}
		arns = append(arns, "*")
	}
	return arns[0], arns[1:]
}

// --- IAM ------------------------------------------------------------------

// iamResource is the one thing an IAM call needs permission on.
//
// For a call that names two, AWS takes one, and which one matters: attaching
// a policy to a role is a permission on the ROLE, with the policy available
// only as a condition (service reference for iam, read 2026-12-12). Nimbus
// asked about the policy until then, so a caller allowed to attach "any
// policy of mine" could attach an admin policy to itself.
func (s *Server) iamResource(p params, action string) string {
	// Which parameter counts is decided by the ACTION, not by which are
	// present: a request can carry a parameter its action ignores.
	kind, param := "policy", "PolicyName"
	switch {
	case strings.Contains(action, "OpenIDConnectProvider"):
		if issuer, err := normaliseIssuer(p.str("Url")); err == nil && strings.HasPrefix(action, "Create") {
			return s.oidcProviderARN(issuer)
		}
		return p.strOr("OpenIDConnectProviderArn", "*")
	case strings.HasSuffix(action, "InstanceProfile"):
		kind, param = "instance-profile", "InstanceProfileName"
	case strings.Contains(action, "Role"):
		kind, param = "role", "RoleName"
	case strings.Contains(action, "User"):
		kind, param = "user", "UserName"
	case action != "CreatePolicy":
		return p.strOr("PolicyArn", "*")
	}
	name := p.str(param)
	switch {
	case name == "":
		return "*"
	case strings.HasPrefix(action, "Create"):
		return s.iamARN(kind, p.strOr("Path", "/"), name)
	}
	return s.iamEntityARN(kind, name)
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

	return target{Action: "iam:" + action, Resource: s.iamResource(p, action), Tagging: sameTags(iamTagging(p, action))}, true
}

// --- the JSON services, whose action is a header --------------------------

// jsonCall reads a DynamoDB or CloudWatch Logs request: the action is the end
// of `X-Amz-Target: DynamoDB_20120810.PutItem`, and what it is about is in the
// body. An unreadable body is empty here; the handler says what is wrong.
func jsonCall(r *http.Request) (action string, body map[string]any) {
	action = r.Header.Get("X-Amz-Target")
	action = action[strings.LastIndex(action, ".")+1:]
	if readJSON(r, &body) != nil {
		body = nil
	}
	return action, body
}

// dynamoTarget: a table, an index of one, or a stream.
//
// Which, per action, is AWS's service reference for dynamodb (read
// 2026-12-12), and a Query or Scan of an index needs the INDEX, as the
// developer guide's GSI chapter says: "arn:aws:dynamodb:region:account-id:
// table/Books/index/*". Nimbus asked about the table until then, which let a
// caller read every index of a table it was given, and refused one given an
// index alone.
func (s *Server) dynamoTarget(r *http.Request) (target, bool) {
	action, body := jsonCall(r)
	if action == "" {
		return target{}, false
	}
	t := target{Action: "dynamodb:" + action, Resource: "*", Tagging: sameTags(dynamoTagging(action, body))}

	// What counts is decided by the action, as for IAM above.
	if strings.HasPrefix(r.Header.Get("X-Amz-Target"), streamsTargetPrefix) {
		// Streams shares the service prefix and names a STREAM. GetRecords
		// carries only an iterator, which says whose it is.
		if action != "GetRecords" {
			if arn := str(body["StreamArn"]); arn != "" && action != "ListStreams" {
				t.Resource = arn
			}
			return t, true
		}
		if table, _, ok := parseShardIterator(str(body["ShardIterator"])); ok {
			if tbl, aerr := s.loadDynamoTable(map[string]any{"TableName": table}); aerr == nil {
				t.Resource = s.streamARN(tbl)
			}
		}
		return t, true
	}

	switch action {
	case "ListTables":
		return t, true
	case "TagResource", "UntagResource", "ListTagsOfResource":
		if arn := str(body["ResourceArn"]); arn != "" {
			t.Resource = arn
		}
		return t, true
	case "BatchGetItem", "BatchWriteItem":
		tables, _ := body["RequestItems"].(map[string]any)
		names := make([]string, 0, len(tables))
		for name := range tables {
			names = append(names, name)
		}
		sort.Strings(names)
		for i, name := range names {
			if i == 0 {
				t.Resource = s.dynamoTableARN(name)
				continue
			}
			t.Others = append(t.Others, s.dynamoTableARN(name))
		}
		return t, true
	}
	if name := str(body["TableName"]); name != "" {
		t.Resource = s.dynamoTableARN(name)
		if index := str(body["IndexName"]); index != "" && (action == "Query" || action == "Scan") {
			t.Resource += "/index/" + index
		}
	}
	return t, true
}

// logsTarget: a log group, or a stream for the three calls about one.
//
// A group's ARN ends in ":*" in a policy for every call but the three that
// tag by ARN, which take it without (CloudWatch Logs' API_LogGroup page, read
// 2026-12-12). A client may send either form there, so the ending is dropped.
func (s *Server) logsTarget(r *http.Request) (target, bool) {
	action, body := jsonCall(r)
	if action == "" {
		return target{}, false
	}
	t := target{Action: "logs:" + action, Resource: "*", Tagging: sameTags(logsTagging(action, body))}
	group, stream := str(body["logGroupName"]), str(body["logStreamName"])
	switch action {
	case "TagResource", "UntagResource", "ListTagsForResource":
		// A group named outright wins, as it does in resolveLogGroup.
		if arn := str(body["resourceArn"]); group == "" && arn != "" {
			t.Resource = strings.TrimSuffix(arn, ":*")
		} else if group != "" {
			t.Resource = strings.TrimSuffix(s.logGroupARN(group), ":*")
		}
	case "CreateLogStream", "PutLogEvents", "GetLogEvents":
		if group != "" && stream != "" {
			t.Resource = s.logStreamARN(group, stream)
		}
	case "DescribeLogGroups":
	default:
		if group != "" {
			t.Resource = s.logGroupARN(group)
		}
	}
	return t, true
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
		arn := parts[2]
		if decoded, err := url.PathUnescape(arn); err == nil {
			arn = decoded
		}
		switch r.Method {
		case http.MethodGet:
			return target{Action: "lambda:ListTags", Resource: arn}, true
		case http.MethodPost:
			return target{Action: "lambda:TagResource", Resource: arn, Tagging: bodyTags(r, "Tags")}, true
		case http.MethodDelete:
			return target{Action: "lambda:UntagResource", Resource: arn,
				Tagging: sameTags(tagging{Removes: r.URL.Query()["tagKeys"]})}, true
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

	// An event source mapping is its own collection, named by UUID rather
	// than by function. Creating and listing take no resource in AWS; the
	// function is a condition key there, which Nimbus refuses by name.
	if len(parts) >= 2 && parts[1] == "event-source-mappings" {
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
		t := target{Action: "lambda:" + action, Resource: resource}
		if r.Method == http.MethodPost {
			t.Tagging = bodyTags(r, "Tags")
		}
		return t, true
	}

	if len(parts) < 2 || parts[1] != "functions" {
		return target{}, false
	}
	if len(parts) == 2 {
		switch r.Method {
		case http.MethodPost:
			// The function about to exist, whose name is in the body.
			var body map[string]any
			resource := all.Resource
			if readJSON(r, &body) == nil && str(body["FunctionName"]) != "" {
				resource = s.lambdaARN(lambdaName(str(body["FunctionName"])))
			}
			return target{Action: "lambda:CreateFunction", Resource: resource,
				Tagging: sameTags(tagging{Tags: sortedTags(stringMap(body["Tags"]))})}, true
		case http.MethodGet:
			return target{Action: "lambda:ListFunctions", Resource: all.Resource}, true
		}
		return target{}, false
	}

	arn := s.lambdaARN(lambdaName(parts[2]))
	if len(parts) == 5 && parts[3] == "event-invoke-config" && parts[4] == "list" && r.Method == http.MethodGet {
		return target{Action: "lambda:ListFunctionEventInvokeConfigs", Resource: arn}, true
	}
	if len(parts) == 4 && parts[3] == "event-invoke-config" {
		action := map[string]string{
			http.MethodPut: "PutFunctionEventInvokeConfig", http.MethodPost: "UpdateFunctionEventInvokeConfig",
			http.MethodGet: "GetFunctionEventInvokeConfig", http.MethodDelete: "DeleteFunctionEventInvokeConfig",
		}[r.Method]
		if action == "" {
			return target{}, false
		}
		return target{Action: "lambda:" + action, Resource: arn}, true
	}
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
			return target{Action: "eks:CreateAccessEntry", Resource: cluster, Tagging: bodyTags(r, "tags")}, true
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

// eksChildTarget classifies the calls about updates, add-ons and Fargate
// profiles, and a node group's own update.
func (s *Server) eksChildTarget(r *http.Request, parts []string) (target, bool) {
	at := func(n int, method string) bool { return len(parts) == n && r.Method == method }
	cluster, name := parts[1], ""
	if len(parts) > 3 {
		name = parts[3]
	}
	switch parts[2] {
	case "updates":
		// About the node group or the add-on that the query names, if it does.
		switch {
		case at(3, http.MethodGet):
			return target{Action: "eks:ListUpdates", Resource: s.eksUpdated(r, cluster)}, true
		case at(4, http.MethodGet):
			return target{Action: "eks:DescribeUpdate", Resource: s.eksUpdated(r, cluster)}, true
		}
	case "node-groups":
		if at(5, http.MethodPost) && parts[4] == "update-config" {
			return target{Action: "eks:UpdateNodegroupConfig", Resource: s.eksNodegroupARN(cluster, name)}, true
		}
	case "addons", "fargate-profiles":
		noun, list, arn := "Addon", "eks:ListAddons", s.eksAddonARN(cluster, name)
		if parts[2] == "fargate-profiles" {
			noun, list, arn = "FargateProfile", "eks:ListFargateProfiles", s.eksFargateARN(cluster, name)
		}
		switch {
		case at(3, http.MethodPost):
			return target{Action: "eks:Create" + noun, Resource: s.eksClusterARN(cluster), Tagging: bodyTags(r, "tags")}, true
		case at(3, http.MethodGet):
			return target{Action: list, Resource: s.eksClusterARN(cluster)}, true
		case at(4, http.MethodGet):
			return target{Action: "eks:Describe" + noun, Resource: arn}, true
		case at(4, http.MethodDelete):
			return target{Action: "eks:Delete" + noun, Resource: arn}, true
		case at(5, http.MethodPost) && noun == "Addon" && parts[4] == "update":
			return target{Action: "eks:UpdateAddon", Resource: arn}, true
		}
	}
	return target{}, false
}

// eksTarget mirrors serveEKS's switch.
func (s *Server) eksTarget(r *http.Request) (target, bool) {
	// The ESCAPED path, as serveEKS splits it: a principal ARN is one
	// segment with its slashes sent as %2F.
	parts := eksPathParts(r)
	if len(parts) == 1 && parts[0] == "access-policies" && r.Method == http.MethodGet {
		return target{Action: "eks:ListAccessPolicies", Resource: "*"}, true
	}
	if len(parts) == 2 && parts[0] == "tags" {
		switch r.Method {
		case http.MethodGet:
			return target{Action: "eks:ListTagsForResource", Resource: parts[1]}, true
		case http.MethodPost:
			return target{Action: "eks:TagResource", Resource: parts[1], Tagging: bodyTags(r, "tags")}, true
		case http.MethodDelete:
			return target{Action: "eks:UntagResource", Resource: parts[1], Tagging: sameTags(tagging{Removes: r.URL.Query()["tagKeys"]})}, true
		}
	}
	if len(parts) == 2 && parts[0] == "addons" && r.Method == http.MethodGet {
		switch parts[1] {
		case "supported-versions":
			return target{Action: "eks:DescribeAddonVersions", Resource: "*"}, true
		case "configuration-schemas":
			return target{Action: "eks:DescribeAddonConfiguration", Resource: "*"}, true
		}
	}
	if len(parts) == 0 || parts[0] != "clusters" {
		return target{}, false
	}
	if len(parts) >= 3 {
		if t, ok := s.eksChildTarget(r, parts); ok {
			return t, true
		}
	}
	if len(parts) >= 3 && parts[2] == "access-entries" {
		return s.accessEntryTarget(r, parts)
	}

	switch len(parts) {
	case 1:
		switch r.Method {
		case http.MethodPost:
			return target{Action: "eks:CreateCluster", Resource: "*", Tagging: bodyTags(r, "tags")}, true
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
		if parts[2] == "update-config" && r.Method == http.MethodPost {
			return target{Action: "eks:UpdateClusterConfig", Resource: s.eksClusterARN(parts[1])}, true
		}
		if parts[2] == "node-groups" {
			arn := s.eksClusterARN(parts[1])
			switch r.Method {
			case http.MethodPost:
				return target{Action: "eks:CreateNodegroup", Resource: arn, Tagging: bodyTags(r, "tags")}, true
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
