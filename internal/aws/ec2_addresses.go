package aws

import (
	"encoding/xml"
	"net/http"
)

// Elastic IP addresses. The address is recorded, not routed: nothing on this
// machine answers at it. What is real is the bookkeeping a client depends on:
// an address is on one thing at a time, cannot be released while it is on one,
// and comes free when that thing goes. API_AssociateAddress and the EC2 error
// codes page, read 2026-12-26.

type elasticIP struct {
	PublicIP           string `xml:"publicIp" json:"publicIp"`
	AllocationID       string `xml:"allocationId" json:"allocationId"`
	AssociationID      string `xml:"associationId,omitempty" json:"associationId,omitempty"`
	Domain             string `xml:"domain" json:"domain"`
	InstanceID         string `xml:"instanceId,omitempty" json:"instanceId,omitempty"`
	NetworkInterfaceID string `xml:"networkInterfaceId,omitempty" json:"networkInterfaceId,omitempty"`
	PrivateIP          string `xml:"privateIpAddress,omitempty" json:"privateIpAddress,omitempty"`
	PublicIpv4Pool     string `xml:"publicIpv4Pool" json:"publicIpv4Pool"`
	NetworkBorderGroup string `xml:"networkBorderGroup" json:"networkBorderGroup"`
	TagSet             []tag  `xml:"tagSet>item" json:"tagSet"`

	// NatGatewayID is Nimbus's own: EC2 names only the interface.
	NatGatewayID string `xml:"-" json:"natGatewayId,omitempty"`
}

func (e *elasticIP) id() string      { return e.AllocationID }
func (e *elasticIP) tags() []tag     { return e.TagSet }
func (e *elasticIP) setTags(t []tag) { e.TagSet = t }
func (e *elasticIP) clear() {
	e.AssociationID, e.InstanceID, e.NatGatewayID, e.NetworkInterfaceID, e.PrivateIP = "", "", "", "", ""
}
func (e *elasticIP) field(name string) ([]string, bool) {
	switch name {
	case "allocation-id":
		return []string{e.AllocationID}, true
	case "association-id":
		return []string{e.AssociationID}, true
	case "public-ip":
		return []string{e.PublicIP}, true
	case "instance-id":
		return []string{e.InstanceID}, true
	case "network-interface-id":
		return []string{e.NetworkInterfaceID}, true
	case "private-ip-address":
		return []string{e.PrivateIP}, true
	case "network-border-group":
		return []string{e.NetworkBorderGroup}, true
	}
	return nil, false
}

func (s *Server) saveAddress(e *elasticIP) *apiError {
	if err := s.save(e, typeEIP, nameOf(e), s.accountARN()); err != nil {
		return errorf(500, "InternalError", "storing the address: %v", err)
	}
	return nil
}

// findAddress is the address a request names, by its allocation, by the
// address itself or by the association on it.
func (s *Server) findAddress(p params) *elasticIP {
	alloc, ip, assoc := p.str("AllocationId"), p.str("PublicIp"), p.str("AssociationId")
	for _, e := range list[elasticIP](s, typeEIP) {
		switch {
		case alloc != "" && e.AllocationID == alloc,
			alloc == "" && assoc != "" && e.AssociationID == assoc,
			alloc == "" && assoc == "" && ip != "" && e.PublicIP == ip:
			return &e
		}
	}
	return nil
}

func (s *Server) noAddress(p params) *apiError {
	switch {
	case p.str("AllocationId") != "":
		return errorf(400, "InvalidAllocationID.NotFound", "The allocation ID '%s' does not exist", p.str("AllocationId"))
	case p.str("AssociationId") != "":
		return errorf(400, "InvalidAssociationID.NotFound", "The association ID '%s' does not exist", p.str("AssociationId"))
	case p.str("PublicIp") != "":
		return errorf(400, "InvalidAddress.NotFound", "Address '%s' not found.", p.str("PublicIp"))
	}
	return missing("AllocationId")
}

func (s *Server) allocateAddress(w http.ResponseWriter, p params) *apiError {
	if aerr := refuseParams(p, map[string]string{
		"Address":               "it hands out its own addresses, and has none to recover",
		"CustomerOwnedIpv4Pool": "it has no Outposts", "IpamPoolId": "it has no address manager",
	}); aerr != nil {
		return aerr
	}
	if pool := p.strOr("PublicIpv4Pool", "amazon"); pool != "amazon" {
		return errorf(400, "UnsupportedOperation", "Nimbus has no address pool %q, only Amazon's.", pool)
	}
	if d := p.strOr("Domain", "vpc"); d != "vpc" {
		return errorf(400, "InvalidParameterValue", "Domain must be vpc: EC2-Classic is retired, and %q was for it.", d)
	}
	used := map[string]bool{}
	for _, e := range list[elasticIP](s, typeEIP) {
		used[e.PublicIP] = true
	}
	ip := ""
	for n := 0; n < publicAddresses && ip == ""; n++ {
		if a := publicAddress(n); !used[a] {
			ip = a
		}
	}
	if ip == "" {
		return errorf(400, "AddressLimitExceeded", "The maximum number of addresses has been reached: Nimbus has %d.", publicAddresses)
	}
	e := &elasticIP{PublicIP: ip, AllocationID: newID("eipalloc"), Domain: "vpc", PublicIpv4Pool: "amazon",
		NetworkBorderGroup: s.cfg.Region, TagSet: readTagSpecifications(p, "elastic-ip")}
	if aerr := s.saveAddress(e); aerr != nil {
		return aerr
	}
	writeXML(w, 200, struct {
		XMLName            xml.Name `xml:"AllocateAddressResponse"`
		Xmlns              string   `xml:"xmlns,attr"`
		RequestID          string   `xml:"requestId"`
		PublicIP           string   `xml:"publicIp"`
		AllocationID       string   `xml:"allocationId"`
		Domain             string   `xml:"domain"`
		PublicIpv4Pool     string   `xml:"publicIpv4Pool"`
		NetworkBorderGroup string   `xml:"networkBorderGroup"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), PublicIP: e.PublicIP, AllocationID: e.AllocationID,
		Domain: e.Domain, PublicIpv4Pool: e.PublicIpv4Pool, NetworkBorderGroup: e.NetworkBorderGroup})
	return nil
}

func (s *Server) describeAddresses(w http.ResponseWriter, p params) *apiError {
	fs, ids, ips := readFilters(p), p.list("AllocationId", ""), p.list("PublicIp", "")
	out, have := []elasticIP{}, map[string]bool{}
	for _, e := range list[elasticIP](s, typeEIP) {
		have[e.AllocationID], have[e.PublicIP] = true, true
		if len(ids) > 0 && !contains(ids, e.AllocationID) || len(ips) > 0 && !contains(ips, e.PublicIP) || !matches(&e, fs) {
			continue
		}
		out = append(out, e)
	}
	for _, id := range ids {
		if !have[id] {
			return errorf(400, "InvalidAllocationID.NotFound", "The allocation ID '%s' does not exist", id)
		}
	}
	for _, ip := range ips {
		if !have[ip] {
			return errorf(400, "InvalidAddress.NotFound", "Address '%s' not found.", ip)
		}
	}
	writeXML(w, 200, struct {
		XMLName   xml.Name    `xml:"DescribeAddressesResponse"`
		Xmlns     string      `xml:"xmlns,attr"`
		RequestID string      `xml:"requestId"`
		Addresses []elasticIP `xml:"addressesSet>item"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), Addresses: out})
	return nil
}

// describeAddressesAttribute is asked for the reverse DNS name of an address,
// which the aws provider reads after every create. None can be set here.
func (s *Server) describeAddressesAttribute(w http.ResponseWriter, _ params) *apiError {
	writeXML(w, 200, struct {
		XMLName   xml.Name   `xml:"DescribeAddressesAttributeResponse"`
		Xmlns     string     `xml:"xmlns,attr"`
		RequestID string     `xml:"requestId"`
		Addresses []struct{} `xml:"addressSet>item"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID()})
	return nil
}

func (s *Server) associateAddress(w http.ResponseWriter, p params) *apiError {
	e := s.findAddress(p)
	if e == nil {
		return s.noAddress(p)
	}
	if eni := p.str("NetworkInterfaceId"); eni != "" {
		return errorf(400, "InvalidNetworkInterfaceID.NotFound", "The networkInterface ID '%s' does not exist: Nimbus has no network interfaces of their own, so name the instance.", eni)
	}
	id := p.str("InstanceId")
	if id == "" {
		return missing("InstanceId")
	}
	i := s.liveInstance(id)
	if i == nil {
		return notFound(typeInstance, id)
	}
	if !s.hasGateway(i.VpcID) {
		return errorf(400, "Gateway.NotAttached", "Network %s is not attached to any internet gateway", i.VpcID)
	}
	if e.NatGatewayID != "" || e.InstanceID != "" && e.InstanceID != id && p.str("AllowReassociation") == "false" {
		return errorf(400, "Resource.AlreadyAssociated", "resource %s is already associated with associate-id %s", e.AllocationID, e.AssociationID)
	}
	// "the existing address is disassociated from the instance, but remains
	// allocated to your account"
	for _, other := range list[elasticIP](s, typeEIP) {
		if other.InstanceID == id && other.AllocationID != e.AllocationID {
			other.clear()
			if aerr := s.saveAddress(&other); aerr != nil {
				return aerr
			}
		}
	}
	if e.InstanceID != id {
		e.clear()
		e.AssociationID, e.InstanceID, e.PrivateIP = newID("eipassoc"), id, i.PrivateIP
		if aerr := s.saveAddress(e); aerr != nil {
			return aerr
		}
	}
	writeXML(w, 200, struct {
		XMLName       xml.Name `xml:"AssociateAddressResponse"`
		Xmlns         string   `xml:"xmlns,attr"`
		RequestID     string   `xml:"requestId"`
		Return        bool     `xml:"return"`
		AssociationID string   `xml:"associationId"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), Return: true, AssociationID: e.AssociationID})
	return nil
}

func (s *Server) disassociateAddress(w http.ResponseWriter, p params) *apiError {
	e := s.findAddress(p)
	if e == nil {
		return s.noAddress(p)
	}
	if e.NatGatewayID != "" {
		// Nimbus's choice of code: the pages read do not name it.
		return errorf(400, "OperationNotPermitted", "The address %s belongs to the NAT gateway %s. Delete that to free it.", e.PublicIP, e.NatGatewayID)
	}
	if e.AssociationID == "" {
		return errorf(400, "InvalidAssociationID.NotFound", "The address %s is not associated with anything", e.PublicIP)
	}
	e.clear()
	if aerr := s.saveAddress(e); aerr != nil {
		return aerr
	}
	writeEmpty(w, "DisassociateAddressResponse")
	return nil
}

func (s *Server) releaseAddress(w http.ResponseWriter, p params) *apiError {
	e := s.findAddress(p)
	if e == nil {
		return s.noAddress(p)
	}
	if e.AssociationID != "" {
		return errorf(400, "InvalidIPAddress.InUse", "Address %s is in use.", e.PublicIP)
	}
	if _, err := s.store.Delete(e.AllocationID); err != nil {
		return s.noAddress(p)
	}
	writeEmpty(w, "ReleaseAddressResponse")
	return nil
}
