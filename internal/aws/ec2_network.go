package aws

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// What one part of a VPC says about another. An Elastic IP address names the
// NAT gateway or instance it is on, a network ACL and a route table name
// their subnets, and a route names its target; each has to notice when that
// is gone.

// changesNetwork says whether an action works on such a part, and so holds
// netMu: every one of them reads a document, changes it and writes it back,
// and Terraform sends a route and an association for one table at once.
func changesNetwork(action string) bool {
	return !strings.HasPrefix(action, "Describe") && !strings.HasSuffix(action, "Instances")
}

// tidyNetwork brings what is recorded back in step after something was
// removed, attached or detached. netMu is held.
func (s *Server) tidyNetwork() {
	there := func(id, typ string) bool {
		r, err := s.store.Get(id)
		return err == nil && r.Type == typ
	}
	for _, e := range list[elasticIP](s, typeEIP) {
		on := e.InstanceID != "" && s.liveInstance(e.InstanceID) != nil ||
			e.NatGatewayID != "" && there(e.NatGatewayID, typeNAT)
		if e.AssociationID != "" && !on {
			e.clear()
			_ = s.save(&e, typeEIP, nameOf(&e), s.accountARN())
		}
	}
	stored := map[string]networkACL{}
	for _, a := range list[networkACL](s, typeNACL) {
		stored[a.NetworkAclID] = a
	}
	for _, a := range s.nacls() { // which works out what a default one is on
		was, ok := stored[a.NetworkAclID]
		kept := []naclAssociation{}
		for _, x := range a.AssociationSet {
			if there(x.SubnetID, typeSubnet) {
				kept = append(kept, x)
			}
		}
		if ok && !slices.Equal(kept, was.AssociationSet) {
			a.AssociationSet = kept
			_ = s.saveNACL(&a)
		}
	}
	for _, t := range list[routeTable](s, typeRouteTbl) {
		was, _ := json.Marshal(t)
		kept := []routeAssociation{}
		for _, a := range t.AssociationSet {
			if a.SubnetID == "" || there(a.SubnetID, typeSubnet) {
				kept = append(kept, a)
			}
		}
		t.AssociationSet = kept
		for i := range t.RouteSet {
			t.RouteSet[i].State = s.routeState(t.VpcID, t.RouteSet[i])
		}
		if now, _ := json.Marshal(t); !bytes.Equal(was, now) {
			_ = s.save(&t, typeRouteTbl, nameOf(&t), t.VpcID)
		}
	}
}

// liveInstance is an instance that has not been terminated. One that has is
// still there to be described for a while.
func (s *Server) liveInstance(id string) *instance {
	i, err := load(s, id, &instance{})
	if err != nil || i.InstanceID == "" || i.State.Name == stateTerminated || i.State.Name == stateShuttingDown {
		return nil
	}
	return i
}

// hasGateway says whether a VPC has an internet gateway attached.
func (s *Server) hasGateway(vpcID string) bool {
	for _, g := range list[internetGateway](s, typeIGW) {
		if len(g.AttachmentSet) > 0 && g.AttachmentSet[0].VpcID == vpcID {
			return true
		}
	}
	return false
}

// refuseParams refuses parameters that ask for something Nimbus does not have,
// by name, since doing the rest would look as if all of it had been done.
func refuseParams(p params, why map[string]string) *apiError {
	for key := range p.Values {
		for prefix, reason := range why {
			if (key == prefix || strings.HasPrefix(key, prefix+".")) && p.str(key) != "" {
				return errorf(400, "UnsupportedOperation", "Nimbus does not support %s: %s.", key, reason)
			}
		}
	}
	return nil
}

func missing(name string) *apiError {
	return errorf(400, "MissingParameter", "the request must contain the parameter %s", name)
}

// publicAddress is the n-th address of the two ranges that RFC 5737 keeps for
// documentation. Nothing answers there, on this machine or anywhere.
func publicAddress(n int) string {
	if n < 254 {
		return fmt.Sprintf("198.51.100.%d", n+1)
	}
	return fmt.Sprintf("203.0.113.%d", n-253)
}

const publicAddresses = 508
