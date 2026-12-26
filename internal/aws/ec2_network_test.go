package aws

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

// field reads the first element of a name out of a response.
func field(t *testing.T, body []byte, name string) string {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(string(body)))
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if e, ok := tok.(xml.StartElement); ok && e.Name.Local == name {
			var v string
			_ = d.DecodeElement(&v, &e)
			return strings.TrimSpace(v)
		}
	}
}

func attachedGateway(t *testing.T, s *Server, vpcID string) string {
	t.Helper()
	id := field(t, mustEC2(t, s, "Action=CreateInternetGateway"), "internetGatewayId")
	mustEC2(t, s, "Action=AttachInternetGateway&InternetGatewayId="+id+"&VpcId="+vpcID)
	return id
}

func allocate(t *testing.T, s *Server) string {
	t.Helper()
	return field(t, mustEC2(t, s, "Action=AllocateAddress&Domain=vpc"), "allocationId")
}

func subnetIn(t *testing.T, s *Server, vpcID, cidr string) string {
	t.Helper()
	return field(t, mustEC2(t, s, "Action=CreateSubnet&VpcId="+vpcID+"&CidrBlock="+cidr), "subnetId")
}

func refusedEC2(t *testing.T, s *Server, body, code string) {
	t.Helper()
	if status, out := ec2(t, s, body); status != 400 || field(t, out, "Code") != code {
		t.Errorf("%s = %d %s, want 400 %s", body, status, field(t, out, "Code"), code)
	}
}

func address(t *testing.T, s *Server, id string) elasticIP {
	t.Helper()
	e, err := load(s, id, &elasticIP{})
	if err != nil {
		t.Fatal(err)
	}
	return *e
}

// A stand-in for an instance: these are about what names it.
func instanceIn(t *testing.T, s *Server, id, vpcID, subnetID string) {
	t.Helper()
	i := &instance{InstanceID: id, VpcID: vpcID, SubnetID: subnetID, PrivateIP: "10.0.1.9", ReservationID: "r-" + id,
		State: instanceState{Name: stateRunning, Code: stateCode(stateRunning)}}
	if err := s.save(i, typeInstance, id, subnetID); err != nil {
		t.Fatal(err)
	}
}

func TestAnElasticIPIsOnOneThingAtATime(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	sn := subnetIn(t, s, vpcID, "10.0.1.0/24")
	instanceIn(t, s, "i-1", vpcID, sn)
	instanceIn(t, s, "i-2", vpcID, sn)
	a, b := allocate(t, s), allocate(t, s)
	if address(t, s, a).PublicIP == address(t, s, b).PublicIP {
		t.Fatal("two addresses are one")
	}
	refusedEC2(t, s, "Action=AssociateAddress&AllocationId="+a+"&InstanceId=i-1", "Gateway.NotAttached")
	attachedGateway(t, s, vpcID)
	refusedEC2(t, s, "Action=AssociateAddress&AllocationId=eipalloc-0&InstanceId=i-1", "InvalidAllocationID.NotFound")
	refusedEC2(t, s, "Action=AssociateAddress&AllocationId="+a+"&InstanceId=i-9", "InvalidInstanceID.NotFound")
	refusedEC2(t, s, "Action=AssociateAddress&AllocationId="+a+"&NetworkInterfaceId=eni-1", "InvalidNetworkInterfaceID.NotFound")
	assoc := field(t, mustEC2(t, s, "Action=AssociateAddress&AllocationId="+a+"&InstanceId=i-1"), "associationId")
	if got := address(t, s, a); got.InstanceID != "i-1" || got.AssociationID != assoc || got.PrivateIP != "10.0.1.9" {
		t.Errorf("the address is %+v", got)
	}
	if ip := field(t, mustEC2(t, s, "Action=DescribeInstances&InstanceId.1=i-1"), "ipAddress"); ip != address(t, s, a).PublicIP {
		t.Errorf("the instance's public address is %q", ip)
	}
	if out := mustEC2(t, s, "Action=DescribeInstances&Filter.1.Name=ip-address&Filter.1.Value.1="+address(t, s, a).PublicIP); field(t, out, "instanceId") != "i-1" {
		t.Error("an instance is not found by its public address")
	}
	refusedEC2(t, s, "Action=ReleaseAddress&AllocationId="+a, "InvalidIPAddress.InUse")
	// Another address on the same instance frees the first, which stays ours.
	mustEC2(t, s, "Action=AssociateAddress&AllocationId="+b+"&InstanceId=i-1")
	if got := address(t, s, a); got.InstanceID != "" || got.AssociationID != "" {
		t.Errorf("the address before it is still %+v", got)
	}
	refusedEC2(t, s, "Action=AssociateAddress&AllowReassociation=false&AllocationId="+b+"&InstanceId=i-2", "Resource.AlreadyAssociated")
	mustEC2(t, s, "Action=AssociateAddress&AllocationId="+b+"&InstanceId=i-2")
	if got := address(t, s, b); got.InstanceID != "i-2" {
		t.Errorf("moved to %q", got.InstanceID)
	}
	refusedEC2(t, s, "Action=DisassociateAddress&AssociationId="+assoc, "InvalidAssociationID.NotFound")
	mustEC2(t, s, "Action=DisassociateAddress&AssociationId="+address(t, s, b).AssociationID)
	mustEC2(t, s, "Action=ReleaseAddress&AllocationId="+b)
	refusedEC2(t, s, "Action=DescribeAddresses&AllocationId.1="+b, "InvalidAllocationID.NotFound")
	// A terminated instance lets go of its address.
	mustEC2(t, s, "Action=AssociateAddress&AllocationId="+a+"&InstanceId=i-1")
	s.retireInstance("i-1")
	if got := address(t, s, a); got.AssociationID != "" {
		t.Errorf("still on the instance that is gone: %+v", got)
	}
}

func TestAnElasticIPNimbusCannotGiveIsRefused(t *testing.T) {
	s := newTestServer(t)
	refusedEC2(t, s, "Action=AllocateAddress&Address=1.2.3.4", "UnsupportedOperation")
	refusedEC2(t, s, "Action=AllocateAddress&PublicIpv4Pool=ipv4pool-ec2-1", "UnsupportedOperation")
	refusedEC2(t, s, "Action=AllocateAddress&Domain=standard", "InvalidParameterValue")
	seen := map[string]bool{}
	for n := range publicAddresses {
		seen[publicAddress(n)] = true
	}
	if len(seen) != publicAddresses || seen["198.51.100.0"] || seen["198.51.100.255"] || seen["203.0.113.0"] || seen["203.0.113.255"] {
		t.Errorf("%d different addresses", len(seen))
	}
}

func TestANATGatewayHoldsItsAddress(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	sn, e := subnetIn(t, s, vpcID, "10.0.1.0/24"), allocate(t, s)
	create := "Action=CreateNatGateway&SubnetId=" + sn
	refusedEC2(t, s, create, "MissingParameter")
	refusedEC2(t, s, create+"&AllocationId=eipalloc-0", "InvalidAllocationID.NotFound")
	refusedEC2(t, s, create+"&ConnectivityType=private&AllocationId="+e, "InvalidParameterCombination")
	refusedEC2(t, s, create+"&AllocationId="+e+"&SecondaryAllocationId.1=x", "UnsupportedOperation")
	// Without a way out it is made and then reads failed, as on AWS.
	out := mustEC2(t, s, create+"&AllocationId="+e)
	if field(t, out, "state") != "failed" || field(t, out, "failureCode") != "Gateway.NotAttached" || address(t, s, e).AssociationID != "" {
		t.Errorf("in a VPC with no internet gateway: %s", out)
	}
	attachedGateway(t, s, vpcID)
	out = mustEC2(t, s, create+"&AllocationId="+e)
	nat := field(t, out, "natGatewayId")
	if field(t, out, "state") != "available" || field(t, out, "publicIp") != address(t, s, e).PublicIP || address(t, s, e).NatGatewayID != nat {
		t.Fatalf("%s, and its address %+v", out, address(t, s, e))
	}
	if ip := field(t, out, "privateIp"); !strings.HasPrefix(ip, "10.0.1.") {
		t.Errorf("its private address %s is not in its subnet", ip)
	}
	if out := mustEC2(t, s, create+"&AllocationId="+e); field(t, out, "failureCode") != "Resource.AlreadyAssociated" {
		t.Errorf("a second one with the same address: %s", out)
	}
	if out := mustEC2(t, s, create+"&ConnectivityType=private"); field(t, out, "state") != "available" || field(t, out, "publicIp") != "" {
		t.Errorf("a private one: %s", out)
	}
	refusedEC2(t, s, "Action=ReleaseAddress&AllocationId="+e, "InvalidIPAddress.InUse")
	refusedEC2(t, s, "Action=DisassociateAddress&AssociationId="+address(t, s, e).AssociationID, "OperationNotPermitted")
	if out := mustEC2(t, s, "Action=DeleteNatGateway&NatGatewayId="+nat); field(t, out, "natGatewayId") != nat {
		t.Errorf("the delete answers %s", out)
	}
	refusedEC2(t, s, "Action=DeleteNatGateway&NatGatewayId="+nat, "NatGatewayNotFound")
	mustEC2(t, s, "Action=ReleaseAddress&AllocationId="+e)
}

type wireRoute struct {
	Cidr     string `xml:"destinationCidrBlock"`
	V6       string `xml:"destinationIpv6CidrBlock"`
	Gateway  string `xml:"gatewayId"`
	NAT      string `xml:"natGatewayId"`
	Instance string `xml:"instanceId"`
	State    string `xml:"state"`
}

func routesOf(t *testing.T, s *Server, table string) map[string]wireRoute {
	t.Helper()
	var got struct {
		Routes []wireRoute `xml:"routeTableSet>item>routeSet>item"`
	}
	if err := xml.Unmarshal(mustEC2(t, s, "Action=DescribeRouteTables&RouteTableId.1="+table), &got); err != nil {
		t.Fatal(err)
	}
	out := map[string]wireRoute{}
	for _, r := range got.Routes {
		out[r.Cidr+r.V6] = r
	}
	return out
}

func TestARouteGoesSomewhereThatIsThere(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	other := makeVPC(t, s, "10.1.0.0/16", "other")
	sn := subnetIn(t, s, vpcID, "10.0.1.0/24")
	igw, far := attachedGateway(t, s, vpcID), attachedGateway(t, s, other)
	nat := field(t, mustEC2(t, s, "Action=CreateNatGateway&SubnetId="+sn+"&AllocationId="+allocate(t, s)), "natGatewayId")
	instanceIn(t, s, "i-1", vpcID, sn)
	rtb := field(t, mustEC2(t, s, "Action=CreateRouteTable&VpcId="+vpcID), "routeTableId")
	on := "&RouteTableId=" + rtb
	refusedEC2(t, s, "Action=CreateRoute"+on+"&GatewayId="+igw, "MissingParameter")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=nonsense&GatewayId="+igw, "InvalidParameterValue")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0", "InvalidParameterCombination")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&GatewayId="+igw+"&NatGatewayId="+nat, "InvalidParameterCombination")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&NatGatewayId=nat-0", "InvalidNatGatewayID.NotFound")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&NatGatewayId="+igw, "InvalidNatGatewayID.NotFound")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&TransitGatewayId=tgw-1", "InvalidTransitGatewayID.NotFound")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&GatewayId="+far, "InvalidParameterValue")

	mustEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=0.0.0.0/0&NatGatewayId="+nat)
	mustEC2(t, s, "Action=CreateRoute"+on+"&DestinationIpv6CidrBlock="+url.QueryEscape("::/0")+"&GatewayId="+igw)
	mustEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=192.168.9.7/24&InstanceId=i-1")
	refusedEC2(t, s, "Action=CreateRoute"+on+"&DestinationCidrBlock=192.168.9.0/24&InstanceId=i-1", "RouteAlreadyExists")
	got := routesOf(t, s, rtb)
	if len(got) != 4 || got["0.0.0.0/0"].NAT != nat || got["::/0"].Gateway != igw || got["192.168.9.0/24"].Instance != "i-1" {
		t.Fatalf("routes = %+v", got)
	}

	mustEC2(t, s, "Action=ReplaceRoute"+on+"&DestinationCidrBlock=192.168.9.0/24&GatewayId="+igw)
	if r := routesOf(t, s, rtb)["192.168.9.0/24"]; r.Gateway != igw || r.Instance != "" {
		t.Errorf("replaced: %+v", r)
	}
	refusedEC2(t, s, "Action=ReplaceRoute"+on+"&DestinationCidrBlock=1.2.3.0/24&GatewayId="+igw, "InvalidRoute.NotFound")
	refusedEC2(t, s, "Action=DeleteRoute"+on+"&DestinationCidrBlock=10.0.0.0/16", "InvalidParameterValue")

	// What it goes to can go away. The route stays, and says so.
	mustEC2(t, s, "Action=DeleteNatGateway&NatGatewayId="+nat)
	mustEC2(t, s, "Action=DetachInternetGateway&InternetGatewayId="+igw+"&VpcId="+vpcID)
	got = routesOf(t, s, rtb)
	if got["0.0.0.0/0"].State != "blackhole" || got["::/0"].State != "blackhole" || got["10.0.0.0/16"].State != "active" {
		t.Errorf("with their targets gone: %+v", got)
	}
	mustEC2(t, s, "Action=AttachInternetGateway&InternetGatewayId="+igw+"&VpcId="+vpcID)
	if r := routesOf(t, s, rtb)["::/0"]; r.State != "active" {
		t.Errorf("with the gateway back: %+v", r)
	}
	mustEC2(t, s, "Action=DeleteRoute"+on+"&DestinationIpv6CidrBlock="+url.QueryEscape("::/0"))
	if _, still := routesOf(t, s, rtb)["::/0"]; still {
		t.Error("a deleted route is still there")
	}
}

// Terraform sends a table's routes and associations at once, and each reads
// the table, changes it and writes it back.
func TestChangesToOneRouteTableAllStay(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	igw := attachedGateway(t, s, vpcID)
	rtb := field(t, mustEC2(t, s, "Action=CreateRouteTable&VpcId="+vpcID), "routeTableId")
	var wg sync.WaitGroup
	for i := range 40 {
		sn := subnetIn(t, s, vpcID, fmt.Sprintf("10.0.%d.0/24", i))
		wg.Add(2)
		go func() {
			defer wg.Done()
			ec2(t, s, "Action=AssociateRouteTable&RouteTableId="+rtb+"&SubnetId="+sn)
		}()
		go func() {
			defer wg.Done()
			ec2(t, s, fmt.Sprintf("Action=CreateRoute&RouteTableId=%s&DestinationCidrBlock=192.168.%d.0/24&GatewayId=%s", rtb, i, igw))
		}()
	}
	wg.Wait()
	tbl, _ := load(s, rtb, &routeTable{})
	if len(tbl.AssociationSet) != 40 || len(tbl.RouteSet) != 41 {
		t.Errorf("%d of 40 associations and %d of 41 routes", len(tbl.AssociationSet), len(tbl.RouteSet))
	}
}

func aclsWhere(t *testing.T, s *Server, filter, value string) []networkACL {
	t.Helper()
	var got struct {
		ACLs []networkACL `xml:"networkAclSet>item"`
	}
	if err := xml.Unmarshal(mustEC2(t, s, "Action=DescribeNetworkAcls&Filter.1.Name="+filter+"&Filter.1.Value.1="+value), &got); err != nil {
		t.Fatal(err)
	}
	return got.ACLs
}

func TestASubnetAlwaysHasOneNetworkACL(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	a, b := subnetIn(t, s, vpcID, "10.0.1.0/24"), subnetIn(t, s, vpcID, "10.0.2.0/24")
	acls := aclsWhere(t, s, "vpc-id", vpcID)
	if len(acls) != 1 || !acls[0].IsDefault || len(acls[0].AssociationSet) != 2 || len(acls[0].EntrySet) != 4 {
		t.Fatalf("a new VPC has %+v", acls)
	}
	def := acls[0].NetworkAclID
	if s.store.Exists(def) {
		t.Error("the default one is a resource before anybody touched it")
	}
	refusedEC2(t, s, "Action=DeleteNetworkAcl&NetworkAclId="+def, "InvalidParameterValue")

	mine := field(t, mustEC2(t, s, "Action=CreateNetworkAcl&VpcId="+vpcID), "networkAclId")
	if got := aclsWhere(t, s, "network-acl-id", mine)[0]; got.IsDefault || len(got.EntrySet) != 2 || got.EntrySet[0].RuleAction != "deny" {
		t.Errorf("a new one is %+v", got)
	}
	on := func(sub string) (acl, assoc string) {
		got := aclsWhere(t, s, "association.subnet-id", sub)
		if len(got) != 1 {
			t.Fatalf("subnet %s is on %d ACLs", sub, len(got))
		}
		return got[0].NetworkAclID, got[0].AssociationSet[indexOfSubnet(got[0].AssociationSet, sub)].ID
	}
	_, assoc := on(a)
	newID := field(t, mustEC2(t, s, "Action=ReplaceNetworkAclAssociation&AssociationId="+assoc+"&NetworkAclId="+mine), "newAssociationId")
	if acl, id := on(a); acl != mine || id != newID {
		t.Errorf("it is on %s by %s, want %s by %s", acl, id, mine, newID)
	}
	if acl, _ := on(b); acl != def {
		t.Errorf("the other one moved to %s", acl)
	}
	refusedEC2(t, s, "Action=ReplaceNetworkAclAssociation&AssociationId="+assoc+"&NetworkAclId="+mine, "InvalidAssociationID.NotFound")
	refusedEC2(t, s, "Action=DeleteNetworkAcl&NetworkAclId="+mine, "DependencyViolation")
	mustEC2(t, s, "Action=ReplaceNetworkAclAssociation&AssociationId="+newID+"&NetworkAclId="+def)
	if acl, _ := on(a); acl != def {
		t.Errorf("back, it is on %s", acl)
	}
	_, assoc = on(a)
	mustEC2(t, s, "Action=ReplaceNetworkAclAssociation&AssociationId="+assoc+"&NetworkAclId="+mine)
	mustEC2(t, s, "Action=DeleteSubnet&SubnetId="+a)
	if got := aclsWhere(t, s, "network-acl-id", mine)[0]; len(got.AssociationSet) != 0 {
		t.Errorf("it is still on a subnet that is gone: %+v", got.AssociationSet)
	}
	mustEC2(t, s, "Action=DeleteNetworkAcl&NetworkAclId="+mine)
	refusedEC2(t, s, "Action=DescribeNetworkAcls&NetworkAclId.1="+mine, "InvalidNetworkAclID.NotFound")
	far := makeVPC(t, s, "10.9.0.0/16", "far")
	_, assoc = on(b)
	refusedEC2(t, s, "Action=ReplaceNetworkAclAssociation&AssociationId="+assoc+"&NetworkAclId="+defaultNACLID(far), "InvalidParameterValue")
}

func TestTheRulesOfANetworkACL(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	def := defaultNACLID(vpcID)
	rule := func(id, rest string) string {
		return "Action=CreateNetworkAclEntry&NetworkAclId=" + id + "&RuleAction=allow&Egress=false" + rest
	}
	for rest, code := range map[string]string{
		"&RuleNumber=0&Protocol=-1&CidrBlock=10.0.0.0/8":                                            "InvalidParameterValue",
		"&RuleNumber=32767&Protocol=-1&CidrBlock=10.0.0.0/8":                                        "InvalidParameterValue",
		"&RuleNumber=1&Protocol=nope&CidrBlock=10.0.0.0/8":                                          "InvalidParameterValue",
		"&RuleNumber=1&Protocol=-1":                                                                 "InvalidParameterCombination",
		"&RuleNumber=1&Protocol=-1&CidrBlock=10.0.0/8":                                              "InvalidParameterValue",
		"&RuleNumber=1&Protocol=6&CidrBlock=10.0.0.0/8":                                             "MissingParameter",
		"&RuleNumber=1&Protocol=6&CidrBlock=10.0.0.0/8&PortRange.From=9&PortRange.To=8":             "InvalidParameterValue",
		"&RuleNumber=1&Protocol=1&CidrBlock=10.0.0.0/8":                                             "MissingParameter",
		"&RuleNumber=100&Protocol=-1&CidrBlock=10.0.0.0/8":                                          "NetworkAclEntryAlreadyExists",
		"&RuleNumber=1&RuleAction=x&Protocol=-1&CidrBlock=10.0.0.0/8&Ipv6CidrBlock=" + "2001%3A%3A": "InvalidParameterCombination",
	} {
		refusedEC2(t, s, rule(def, rest), code)
	}
	if s.store.Exists(def) {
		t.Error("a refused rule stored the default ACL")
	}
	sn := subnetIn(t, s, vpcID, "10.0.1.0/24")
	mustEC2(t, s, rule(def, "&RuleNumber=50&Protocol=tcp&CidrBlock=10.0.0.0/8&PortRange.From=443&PortRange.To=443"))
	got := aclsWhere(t, s, "default", "true")[0]
	at := got.entryAt(50, false)
	if at < 0 || got.EntrySet[at].Protocol != "6" || got.EntrySet[at].PortRange.From != 443 || len(got.EntrySet) != 5 || got.AssociationSet[0].SubnetID != sn {
		t.Errorf("the default ACL is %+v", got)
	}
	// Stored now, and still on every subnet nothing else is on.
	subnetIn(t, s, vpcID, "10.0.2.0/24")
	var kept networkACL
	r, _ := s.store.Get(def)
	if json.Unmarshal(r.Body, &kept); len(kept.AssociationSet) != 2 {
		t.Errorf("what is stored of it is on %d subnets, want 2", len(kept.AssociationSet))
	}
	replace := "Action=ReplaceNetworkAclEntry&NetworkAclId=" + def + "&RuleAction=deny&Egress=false&Protocol=-1&CidrBlock=0.0.0.0/0&RuleNumber="
	mustEC2(t, s, replace+"50")
	refusedEC2(t, s, replace+"51", "InvalidNetworkAclEntry.NotFound")
	if got = aclsWhere(t, s, "default", "true")[0]; got.EntrySet[got.entryAt(50, false)].RuleAction != "deny" {
		t.Error("the rule was not replaced")
	}
	del := "Action=DeleteNetworkAclEntry&Egress=false&NetworkAclId=" + def + "&RuleNumber="
	mustEC2(t, s, del+"50")
	refusedEC2(t, s, del+"50", "InvalidNetworkAclEntry.NotFound")
	refusedEC2(t, s, del+"32767", "InvalidNetworkAclEntry.NotFound")
}

func TestATagMakesTheDefaultACLAResource(t *testing.T) {
	s := newTestServer(t)
	vpcID := makeVPC(t, s, "10.0.0.0/16", "main")
	id := defaultNACLID(vpcID)
	mustEC2(t, s, "Action=CreateTags&ResourceId.1="+id+"&Tag.1.Key=Name&Tag.1.Value=closed")
	if r, err := s.store.Get(id); err != nil || r.Name != "closed" || r.ParentID != vpcID {
		t.Errorf("%+v %v", r, err)
	}
	if got := aclsWhere(t, s, "tag:Name", "closed"); len(got) != 1 || !got[0].IsDefault {
		t.Errorf("found by its tag: %+v", got)
	}
}

// Both ways of naming one thing are asked about. The handler reads one of
// them, and a policy for the other let it through.
func TestAResourceNamedTwiceIsAskedAboutTwice(t *testing.T) {
	s := newTestServer(t)
	for _, c := range []string{"DeleteNetworkAcl&NetworkAclId", "ReplaceRoute&RouteTableId", "DeleteVpc&VpcId", "TerminateInstances&InstanceId"} {
		p, _ := url.ParseQuery("Action=" + c + ".1=mine&" + strings.SplitN(c, "&", 2)[1] + "=theirs")
		first, rest := s.ec2Resources(params{Values: p}, p.Get("Action"))
		if all := strings.Join(append(rest, first), " "); !strings.Contains(all, "/mine") || !strings.Contains(all, "/theirs") {
			t.Errorf("%s asks about %s", c, all)
		}
	}
}

func TestTheDefaultACLHasNoTagsUntilItIsGivenSome(t *testing.T) {
	s := newTestServer(t)
	id := defaultNACLID(makeVPC(t, s, "10.0.0.0/16", "main"))
	if tags, there := s.resourceTags(s.ec2ARN("network-acl", id)); !there || len(tags) != 0 {
		t.Errorf("tags %v, there %v: the request's own tags would be taken for it", tags, there)
	}
}

// A key pair is named by its name or by its id, and the handler takes either.
func TestAKeyPairIsAskedAboutByWhatIsDeleted(t *testing.T) {
	s := newTestServer(t)
	theirs := &keyPair{KeyPairID: "key-theirs", KeyName: "theirs"}
	if err := s.save(theirs, typeKeyPair, "theirs", s.accountARN()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ query, want string }{
		{"Action=DeleteKeyPair&KeyName=mine&KeyPairId=key-theirs", "key-pair/mine"},
		{"Action=DeleteKeyPair&KeyPairId=key-theirs", "key-pair/theirs"},
		{"Action=CreateTags&ResourceId.1=key-theirs&Tag.1.Key=team&Tag.1.Value=a", "key-pair/theirs"},
	} {
		p, _ := url.ParseQuery(c.query)
		if got, _ := s.ec2Resources(params{Values: p}, p.Get("Action")); !strings.HasSuffix(got, c.want) {
			t.Errorf("%s asks about %s", c.query, got)
		}
	}
}

func TestAKeyPairsNameDoesNotFallBackOnTheID(t *testing.T) {
	s := newTestServer(t)
	if err := s.save(&keyPair{KeyPairID: "key-theirs", KeyName: "theirs"}, typeKeyPair, "theirs", s.accountARN()); err != nil {
		t.Fatal(err)
	}
	mustEC2(t, s, "Action=DeleteKeyPair&KeyName=mine&KeyPairId=key-theirs")
	if keyPairByName(s, "theirs") == nil {
		t.Error("a request that named another pair deleted this one")
	}
}

func TestTagsAreForEC2ResourcesByTheirOwnID(t *testing.T) {
	s := newTestServer(t)
	vpc := makeVPC(t, s, "10.0.0.0/16", "main")
	s.store.Put(&core.Resource{Cloud: "aws", ID: "arn:aws:s3:::logs", Type: "AWS::S3::Bucket", Name: "logs", Body: []byte(`{}`)})
	for _, id := range []string{"arn:aws:s3:::logs", strings.ToUpper(vpc)} {
		if status, _ := ec2(t, s, "Action=CreateTags&Tag.1.Key=a&Tag.1.Value=b&ResourceId.1="+id); status != 400 {
			t.Errorf("tagging %s: %d", id, status)
		}
	}
	for _, id := range []string{strings.ToUpper(vpc), vpc + "/", strings.ToUpper(vpc) + strings.Repeat("/", 80)} {
		refusedEC2(t, s, "Action=DeleteVpc&VpcId="+id, "InvalidParameterValue")
	}
}
