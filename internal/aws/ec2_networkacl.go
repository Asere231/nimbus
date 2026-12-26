package aws

import (
	"encoding/xml"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Not ec2_nacl.go: Go takes that ending for an operating system and leaves the
// file out.
//
// Network ACLs: recorded, and no packet is filtered, as for a security group.
//
// "Each subnet in your VPC must be associated with a network ACL. If you don't
// explicitly associate a subnet with a network ACL, the subnet is
// automatically associated with the default network ACL" (vpc-network-acls,
// read 2026-12-26). So every VPC has a default one. It is worked out from the
// VPC and stored only once somebody changes or tags it: a VPC in the picture
// has no building that nobody asked for.

type naclAssociation struct {
	ID       string `xml:"networkAclAssociationId" json:"networkAclAssociationId"`
	ACL      string `xml:"networkAclId" json:"networkAclId"`
	SubnetID string `xml:"subnetId" json:"subnetId"`
}

type portRange struct {
	From int `xml:"from" json:"from"`
	To   int `xml:"to" json:"to"`
}

type icmpTypeCode struct {
	Code int `xml:"code" json:"code"`
	Type int `xml:"type" json:"type"`
}

type naclEntry struct {
	RuleNumber    int           `xml:"ruleNumber" json:"ruleNumber"`
	Protocol      string        `xml:"protocol" json:"protocol"`
	RuleAction    string        `xml:"ruleAction" json:"ruleAction"`
	Egress        bool          `xml:"egress" json:"egress"`
	CidrBlock     string        `xml:"cidrBlock,omitempty" json:"cidrBlock,omitempty"`
	Ipv6CidrBlock string        `xml:"ipv6CidrBlock,omitempty" json:"ipv6CidrBlock,omitempty"`
	PortRange     *portRange    `xml:"portRange,omitempty" json:"portRange,omitempty"`
	Icmp          *icmpTypeCode `xml:"icmpTypeCode,omitempty" json:"icmpTypeCode,omitempty"`
}

type networkACL struct {
	NetworkAclID   string            `xml:"networkAclId" json:"networkAclId"`
	VpcID          string            `xml:"vpcId" json:"vpcId"`
	OwnerID        string            `xml:"ownerId" json:"ownerId"`
	IsDefault      bool              `xml:"default" json:"default"`
	EntrySet       []naclEntry       `xml:"entrySet>item" json:"entrySet"`
	AssociationSet []naclAssociation `xml:"associationSet>item" json:"associationSet"`
	TagSet         []tag             `xml:"tagSet>item" json:"tagSet"`
}

func (a *networkACL) id() string      { return a.NetworkAclID }
func (a *networkACL) tags() []tag     { return a.TagSet }
func (a *networkACL) setTags(t []tag) { a.TagSet = t }
func (a *networkACL) field(name string) ([]string, bool) {
	switch name {
	case "network-acl-id":
		return []string{a.NetworkAclID}, true
	case "vpc-id":
		return []string{a.VpcID}, true
	case "owner-id":
		return []string{a.OwnerID}, true
	case "default":
		return []string{boolString(a.IsDefault)}, true
	case "association.subnet-id", "association.association-id", "association.network-acl-id":
		var out []string
		for _, x := range a.AssociationSet {
			out = append(out, map[string]string{"association.subnet-id": x.SubnetID,
				"association.association-id": x.ID, "association.network-acl-id": x.ACL}[name])
		}
		return out, true
	}
	return nil, false
}

// lastRule is the "*" of the console: what no other rule matched is denied.
const lastRule = 32767

func denyRest() []naclEntry {
	return []naclEntry{
		{RuleNumber: lastRule, Protocol: "-1", RuleAction: "deny", Egress: true, CidrBlock: "0.0.0.0/0"},
		{RuleNumber: lastRule, Protocol: "-1", RuleAction: "deny", CidrBlock: "0.0.0.0/0"},
	}
}

func defaultNACLID(vpcID string) string { return "acl-0" + stableID(vpcID+"/default-acl", 16) }

// nacls is every network ACL, each VPC's default among them. A default one is
// on every subnet no other is on.
func (s *Server) nacls() []networkACL {
	all := list[networkACL](s, typeNACL)
	taken, stored := map[string]bool{}, map[string]bool{}
	for _, a := range all {
		stored[a.NetworkAclID] = true
		for _, x := range a.AssociationSet {
			taken[x.SubnetID] = taken[x.SubnetID] || !a.IsDefault
		}
	}
	for _, v := range list[vpc](s, typeVPC) {
		if id := defaultNACLID(v.VpcID); !stored[id] {
			allow := naclEntry{RuleNumber: 100, Protocol: "-1", RuleAction: "allow", CidrBlock: "0.0.0.0/0"}
			out := allow
			out.Egress = true
			all = append(all, networkACL{NetworkAclID: id, VpcID: v.VpcID, OwnerID: s.cfg.AccountID, IsDefault: true,
				EntrySet: append([]naclEntry{out, allow}, denyRest()...)})
		}
	}
	subnets := list[subnet](s, typeSubnet)
	for i := range all {
		if !all[i].IsDefault {
			continue
		}
		all[i].AssociationSet = []naclAssociation{}
		for _, n := range subnets {
			if n.VpcID == all[i].VpcID && !taken[n.SubnetID] {
				all[i].AssociationSet = append(all[i].AssociationSet, naclAssociation{
					ID: "aclassoc-0" + stableID(n.SubnetID+"/default-acl", 16), ACL: all[i].NetworkAclID, SubnetID: n.SubnetID})
			}
		}
	}
	return all
}

func (s *Server) findNACL(id string) *networkACL {
	for _, a := range s.nacls() {
		if a.NetworkAclID == id {
			return &a
		}
	}
	return nil
}

func (s *Server) naclOfAssociation(id string) (*networkACL, string) {
	for _, a := range s.nacls() {
		for _, x := range a.AssociationSet {
			if x.ID == id && id != "" {
				return &a, x.SubnetID
			}
		}
	}
	return nil, ""
}

// keepDefaultNACL stores a default ACL that somebody is about to tag.
func (s *Server) keepDefaultNACL(id string) {
	if strings.HasPrefix(id, "acl-") && !s.store.Exists(id) {
		if a := s.findNACL(id); a != nil {
			_ = s.saveNACL(a)
		}
	}
}

func (s *Server) saveNACL(a *networkACL) *apiError {
	sort.SliceStable(a.EntrySet, func(i, j int) bool {
		x, y := a.EntrySet[i], a.EntrySet[j]
		return x.Egress && !y.Egress || x.Egress == y.Egress && x.RuleNumber < y.RuleNumber
	})
	if err := s.save(a, typeNACL, nameOf(a), a.VpcID); err != nil {
		return errorf(500, "InternalError", "storing the network ACL: %v", err)
	}
	return nil
}

func (s *Server) createNACL(w http.ResponseWriter, p params) *apiError {
	vpcID := p.str("VpcId")
	if _, err := load(s, vpcID, &vpc{}); err != nil {
		return notFound(typeVPC, vpcID)
	}
	a := &networkACL{NetworkAclID: newID("acl"), VpcID: vpcID, OwnerID: s.cfg.AccountID,
		EntrySet: denyRest(), AssociationSet: []naclAssociation{}, TagSet: readTagSpecifications(p, "network-acl")}
	if aerr := s.saveNACL(a); aerr != nil {
		return aerr
	}
	writeXML(w, 200, struct {
		XMLName    xml.Name   `xml:"CreateNetworkAclResponse"`
		Xmlns      string     `xml:"xmlns,attr"`
		RequestID  string     `xml:"requestId"`
		NetworkACL networkACL `xml:"networkAcl"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NetworkACL: *a})
	return nil
}

func (s *Server) describeNACLs(w http.ResponseWriter, p params) *apiError {
	fs, wanted := readFilters(p), p.list("NetworkAclId", "")
	out, have := []networkACL{}, map[string]bool{}
	for _, a := range s.nacls() {
		have[a.NetworkAclID] = true
		if (len(wanted) == 0 || contains(wanted, a.NetworkAclID)) && matches(&a, fs) {
			out = append(out, a)
		}
	}
	for _, id := range wanted {
		if !have[id] {
			return notFound(typeNACL, id)
		}
	}
	writeXML(w, 200, struct {
		XMLName       xml.Name     `xml:"DescribeNetworkAclsResponse"`
		Xmlns         string       `xml:"xmlns,attr"`
		RequestID     string       `xml:"requestId"`
		NetworkAclSet []networkACL `xml:"networkAclSet>item"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NetworkAclSet: out})
	return nil
}

// deleteNACL refuses what AWS does: "You can't delete a network ACL if there
// are subnets associated with it", and "You can't delete the default network
// ACL" (delete-network-acl.html). The page names no code for the second.
func (s *Server) deleteNACL(w http.ResponseWriter, p params) *apiError {
	id := p.str("NetworkAclId")
	a := s.findNACL(id)
	switch {
	case a == nil:
		return notFound(typeNACL, id)
	case a.IsDefault:
		return errorf(400, "InvalidParameterValue", "cannot delete default network ACL %s", id)
	case len(a.AssociationSet) > 0:
		return errorf(400, "DependencyViolation", "network ACL %s has dependencies and cannot be deleted.", id)
	}
	if _, err := s.store.Delete(id); err != nil {
		return notFound(typeNACL, id)
	}
	writeEmpty(w, "DeleteNetworkAclResponse")
	return nil
}

// protocolNumbers are the names a person may write; EC2 answers the number.
var protocolNumbers = map[string]string{"all": "-1", "icmp": "1", "tcp": "6", "udp": "17", "icmpv6": "58"}

func readNACLEntry(p params) (naclEntry, *apiError) {
	e := naclEntry{RuleAction: p.str("RuleAction"), Egress: p.str("Egress") == "true",
		CidrBlock: p.str("CidrBlock"), Ipv6CidrBlock: p.str("Ipv6CidrBlock")}
	n, err := strconv.Atoi(p.str("RuleNumber"))
	if err != nil || n < 1 || n >= lastRule {
		return e, errorf(400, "InvalidParameterValue", "Invalid value '%s' for ruleNumber. Must be between 1 and 32766.", p.str("RuleNumber"))
	}
	e.RuleNumber = n
	if e.RuleAction != "allow" && e.RuleAction != "deny" {
		return e, errorf(400, "InvalidParameterValue", "Invalid value '%s' for ruleAction. Must be allow or deny.", e.RuleAction)
	}
	e.Protocol = p.str("Protocol")
	if number, ok := protocolNumbers[strings.ToLower(e.Protocol)]; ok {
		e.Protocol = number
	}
	if number, err := strconv.Atoi(e.Protocol); err != nil || number < -1 || number > 255 {
		return e, errorf(400, "InvalidParameterValue", "Invalid value '%s' for IP protocol.", p.str("Protocol"))
	}
	if (e.CidrBlock == "") == (e.Ipv6CidrBlock == "") {
		return e, errorf(400, "InvalidParameterCombination", "A rule is for one range: a CidrBlock or an Ipv6CidrBlock")
	}
	if c, err := netip.ParsePrefix(e.CidrBlock + e.Ipv6CidrBlock); err != nil || c.Addr().Is4() != (e.CidrBlock != "") {
		return e, errorf(400, "InvalidParameterValue", "CIDR block %s is malformed", e.CidrBlock+e.Ipv6CidrBlock)
	}
	pair := func(a, b string, low, high int) (x, y int, aerr *apiError) {
		if p.str(a) == "" || p.str(b) == "" {
			return 0, 0, missing(a)
		}
		x, errX := strconv.Atoi(p.str(a))
		y, errY := strconv.Atoi(p.str(b))
		if errX != nil || errY != nil || x < low || y < low || x > high || y > high {
			return 0, 0, errorf(400, "InvalidParameterValue", "Invalid %s '%s' or %s '%s'", a, p.str(a), b, p.str(b))
		}
		return x, y, nil
	}
	var aerr *apiError
	switch e.Protocol {
	case "6", "17":
		e.PortRange = &portRange{}
		if e.PortRange.From, e.PortRange.To, aerr = pair("PortRange.From", "PortRange.To", 0, 65535); aerr == nil && e.PortRange.From > e.PortRange.To {
			aerr = errorf(400, "InvalidParameterValue", "Invalid TCP/UDP port range (%d:%d)", e.PortRange.From, e.PortRange.To)
		}
	case "1", "58":
		e.Icmp = &icmpTypeCode{}
		e.Icmp.Type, e.Icmp.Code, aerr = pair("Icmp.Type", "Icmp.Code", -1, 255)
	}
	return e, aerr
}

// entryAt is where a rule is: its number, and which way it looks.
func (a *networkACL) entryAt(number int, egress bool) int {
	for i, e := range a.EntrySet {
		if e.RuleNumber == number && e.Egress == egress {
			return i
		}
	}
	return -1
}

func (s *Server) putNACLEntry(w http.ResponseWriter, p params, replace bool) *apiError {
	id := p.str("NetworkAclId")
	a := s.findNACL(id)
	if a == nil {
		return notFound(typeNACL, id)
	}
	e, aerr := readNACLEntry(p)
	if aerr != nil {
		return aerr
	}
	at, element := a.entryAt(e.RuleNumber, e.Egress), "CreateNetworkAclEntryResponse"
	switch {
	case replace && at < 0:
		return noNACLEntry(id, p)
	case replace:
		a.EntrySet[at], element = e, "ReplaceNetworkAclEntryResponse"
	case at >= 0:
		return errorf(400, "NetworkAclEntryAlreadyExists", "The network acl entry identified by %d already exists.", e.RuleNumber)
	default:
		a.EntrySet = append(a.EntrySet, e)
	}
	if aerr := s.saveNACL(a); aerr != nil {
		return aerr
	}
	writeEmpty(w, element)
	return nil
}

func noNACLEntry(id string, p params) *apiError {
	return errorf(400, "InvalidNetworkAclEntry.NotFound", "The network ACL %s has no rule %s that way", id, p.str("RuleNumber"))
}

func (s *Server) deleteNACLEntry(w http.ResponseWriter, p params) *apiError {
	id := p.str("NetworkAclId")
	a := s.findNACL(id)
	if a == nil {
		return notFound(typeNACL, id)
	}
	n, err := strconv.Atoi(p.str("RuleNumber"))
	at := a.entryAt(n, p.str("Egress") == "true")
	if err != nil || at < 0 || n == lastRule { // the last cannot be removed
		return noNACLEntry(id, p)
	}
	a.EntrySet = append(a.EntrySet[:at], a.EntrySet[at+1:]...)
	if aerr := s.saveNACL(a); aerr != nil {
		return aerr
	}
	writeEmpty(w, "DeleteNetworkAclEntryResponse")
	return nil
}

// replaceNACLAssociation moves a subnet from the ACL it is on to another,
// which is the only way to change it: a subnet always has one.
func (s *Server) replaceNACLAssociation(w http.ResponseWriter, p params) *apiError {
	from, subnetID := s.naclOfAssociation(p.str("AssociationId"))
	if from == nil {
		return errorf(400, "InvalidAssociationID.NotFound", "The association ID '%s' does not exist", p.str("AssociationId"))
	}
	to := s.findNACL(p.str("NetworkAclId"))
	if to == nil {
		return notFound(typeNACL, p.str("NetworkAclId"))
	}
	if from.VpcID != to.VpcID {
		return errorf(400, "InvalidParameterValue", "network ACL %s and subnet %s belong to different networks", to.NetworkAclID, subnetID)
	}
	newID := newID("aclassoc")
	if from.NetworkAclID != to.NetworkAclID && !from.IsDefault {
		kept := []naclAssociation{}
		for _, x := range from.AssociationSet {
			if x.SubnetID != subnetID {
				kept = append(kept, x)
			}
		}
		from.AssociationSet = kept
		if aerr := s.saveNACL(from); aerr != nil {
			return aerr
		}
	}
	switch at := indexOfSubnet(to.AssociationSet, subnetID); {
	case to.IsDefault: // it is on whatever nothing else is on, by its own id
		newID = "aclassoc-0" + stableID(subnetID+"/default-acl", 16)
	case at >= 0:
		to.AssociationSet[at].ID = newID
	default:
		to.AssociationSet = append(to.AssociationSet, naclAssociation{ID: newID, ACL: to.NetworkAclID, SubnetID: subnetID})
	}
	if !to.IsDefault {
		if aerr := s.saveNACL(to); aerr != nil {
			return aerr
		}
	}
	s.tidyNetwork() // a stored default says which subnets it is left with
	writeXML(w, 200, struct {
		XMLName   xml.Name `xml:"ReplaceNetworkAclAssociationResponse"`
		Xmlns     string   `xml:"xmlns,attr"`
		RequestID string   `xml:"requestId"`
		NewID     string   `xml:"newAssociationId"`
	}{Xmlns: namespaceFor("ec2"), RequestID: requestID(), NewID: newID})
	return nil
}

func indexOfSubnet(set []naclAssociation, subnetID string) int {
	for i, x := range set {
		if x.SubnetID == subnetID {
			return i
		}
	}
	return -1
}
