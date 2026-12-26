package aws

import (
	"encoding/xml"
	"net/http"
)

// NAT gateways: recorded, and nothing is translated. Whether one can be made
// is AWS's to say, and is said as AWS does. A public one needs an Elastic IP
// address that is free and a VPC with an internet gateway; without the latter
// the create answers and the gateway then reads `failed` with the reason
// (nat-gateway-troubleshooting.html, read 2026-12-26). AWS removes a failed
// one after "about an hour"; Nimbus keeps it until it is deleted.

type natAddress struct {
	AllocationID       string `xml:"allocationId,omitempty" json:"allocationId,omitempty"`
	AssociationID      string `xml:"associationId,omitempty" json:"associationId,omitempty"`
	NetworkInterfaceID string `xml:"networkInterfaceId,omitempty" json:"networkInterfaceId,omitempty"`
	PrivateIP          string `xml:"privateIp,omitempty" json:"privateIp,omitempty"`
	PublicIP           string `xml:"publicIp,omitempty" json:"publicIp,omitempty"`
	IsPrimary          bool   `xml:"isPrimary" json:"isPrimary"`
	Status             string `xml:"status" json:"status"`
}

type natGateway struct {
	NatGatewayID        string       `xml:"natGatewayId" json:"natGatewayId"`
	State               string       `xml:"state" json:"state"`
	FailureCode         string       `xml:"failureCode,omitempty" json:"failureCode,omitempty"`
	FailureMessage      string       `xml:"failureMessage,omitempty" json:"failureMessage,omitempty"`
	SubnetID            string       `xml:"subnetId" json:"subnetId"`
	VpcID               string       `xml:"vpcId" json:"vpcId"`
	ConnectivityType    string       `xml:"connectivityType" json:"connectivityType"`
	CreateTime          string       `xml:"createTime" json:"createTime"`
	NatGatewayAddresses []natAddress `xml:"natGatewayAddressSet>item" json:"natGatewayAddressSet"`
	TagSet              []tag        `xml:"tagSet>item" json:"tagSet"`
}

func (n *natGateway) id() string      { return n.NatGatewayID }
func (n *natGateway) tags() []tag     { return n.TagSet }
func (n *natGateway) setTags(t []tag) { n.TagSet = t }
func (n *natGateway) field(name string) ([]string, bool) {
	switch name {
	case "nat-gateway-id":
		return []string{n.NatGatewayID}, true
	case "subnet-id":
		return []string{n.SubnetID}, true
	case "vpc-id":
		return []string{n.VpcID}, true
	case "state":
		return []string{n.State}, true
	}
	return nil, false
}

func (s *Server) createNAT(w http.ResponseWriter, p params) *apiError {
	subnetID := p.str("SubnetId")
	n, err := load(s, subnetID, &subnet{})
	if err != nil {
		return notFound(typeSubnet, subnetID)
	}
	if aerr := refuseParams(p, map[string]string{
		"SecondaryAllocationId": "a gateway has one address here", "SecondaryPrivateIpAddress": "a gateway has one address here",
		"SecondaryPrivateIpAddressCount": "a gateway has one address here",
	}); aerr != nil {
		return aerr
	}
	kind, alloc := p.strOr("ConnectivityType", "public"), p.str("AllocationId")
	switch {
	case kind != "public" && kind != "private":
		return errorf(400, "InvalidParameterValue", "ConnectivityType must be public or private; got %q", kind)
	case kind == "private" && alloc != "":
		return errorf(400, "InvalidParameterCombination", "A private NAT gateway takes no AllocationId")
	case kind == "public" && alloc == "":
		return missing("AllocationId")
	}
	g := &natGateway{
		NatGatewayID: newID("nat"),
		// "available" straight away: nothing is really started.
		State: "available", SubnetID: subnetID, VpcID: n.VpcID, ConnectivityType: kind, CreateTime: nowRFC3339(),
		TagSet: readTagSpecifications(p, "natgateway"),
	}
	addr := natAddress{NetworkInterfaceID: newID("eni"), IsPrimary: true, Status: "succeeded",
		PrivateIP: p.strOr("PrivateIpAddress", privateIPFor(n.CidrBlock, g.NatGatewayID))}
	var e *elasticIP
	if kind == "public" {
		if e = s.findAddress(p); e == nil {
			return s.noAddress(p)
		}
		addr.AllocationID, addr.PublicIP = alloc, e.PublicIP
		switch {
		case !s.hasGateway(n.VpcID):
			g.FailureCode, g.FailureMessage = "Gateway.NotAttached", "Network "+n.VpcID+" has no Internet gateway attached"
		case e.AssociationID != "":
			g.FailureCode, g.FailureMessage = "Resource.AlreadyAssociated", "Elastic IP address "+alloc+" is already associated"
		}
	}
	switch {
	case g.FailureCode != "":
		g.State, addr.Status = "failed", "failed"
	case e != nil:
		e.AssociationID, e.NatGatewayID = newID("eipassoc"), g.NatGatewayID
		e.NetworkInterfaceID, e.PrivateIP = addr.NetworkInterfaceID, addr.PrivateIP
		addr.AssociationID = e.AssociationID
	}
	g.NatGatewayAddresses = []natAddress{addr}
	if err := s.save(g, typeNAT, nameOf(g), subnetID); err != nil {
		return errorf(500, "InternalError", "storing the nat gateway: %v", err)
	}
	if e != nil && g.State == "available" {
		if aerr := s.saveAddress(e); aerr != nil {
			return aerr
		}
	}
	writeXML(w, 200, struct {
		XMLName    xml.Name   `xml:"CreateNatGatewayResponse"`
		Xmlns      string     `xml:"xmlns,attr"`
		RequestID  string     `xml:"requestId"`
		NatGateway natGateway `xml:"natGateway"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NatGateway: *g})
	return nil
}

func (s *Server) describeNATs(w http.ResponseWriter, p params) *apiError {
	fs := readFilters(p)
	wanted := p.list("NatGatewayId", "")
	out := []natGateway{}
	for _, g := range list[natGateway](s, typeNAT) {
		if len(wanted) > 0 && !contains(wanted, g.NatGatewayID) || !matches(&g, fs) {
			continue
		}
		out = append(out, g)
	}
	if len(wanted) > 0 && len(out) == 0 {
		return notFound(typeNAT, wanted[0])
	}
	writeXML(w, 200, struct {
		XMLName       xml.Name     `xml:"DescribeNatGatewaysResponse"`
		Xmlns         string       `xml:"xmlns,attr"`
		RequestID     string       `xml:"requestId"`
		NatGatewaySet []natGateway `xml:"natGatewaySet>item"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NatGatewaySet: out})
	return nil
}

// deleteNAT removes the gateway at once, where AWS shows it as `deleted` for a
// while. "Deleting a public NAT gateway disassociates its Elastic IP address,
// but does not release the address", and its routes stay, as black holes.
func (s *Server) deleteNAT(w http.ResponseWriter, p params) *apiError {
	id := p.str("NatGatewayId")
	r, err := s.store.Get(id)
	if err != nil || r.Type != typeNAT {
		return notFound(typeNAT, id)
	}
	if _, err := s.store.Delete(id); err != nil {
		return notFound(typeNAT, id)
	}
	s.tidyNetwork()
	writeXML(w, 200, struct {
		XMLName      xml.Name `xml:"DeleteNatGatewayResponse"`
		Xmlns        string   `xml:"xmlns,attr"`
		RequestID    string   `xml:"requestId"`
		NatGatewayID string   `xml:"natGatewayId"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NatGatewayID: id})
	return nil
}
