package aws

import (
	"net/http"
	"net/netip"
	"strings"
)

// The routes in a route table. A route has no id and no ARN in AWS either: it
// is a line in its table, named by its destination, so it is not a resource of
// its own here, and on the map it is the road from its table to its target.

// routeTargets are the parameters that name where a route goes, and the code
// for one that is not there. Those with no kind Nimbus does not have at all.
var routeTargets = []struct{ param, missing, kind string }{
	{"GatewayId", "InvalidGatewayID.NotFound", typeIGW},
	{"NatGatewayId", "InvalidNatGatewayID.NotFound", typeNAT},
	{"InstanceId", "InvalidInstanceID.NotFound", typeInstance},
	{"NetworkInterfaceId", "InvalidNetworkInterfaceID.NotFound", ""},
	{"VpcPeeringConnectionId", "InvalidVpcPeeringConnectionID.NotFound", ""},
	{"TransitGatewayId", "InvalidTransitGatewayID.NotFound", ""},
	{"EgressOnlyInternetGatewayId", "InvalidGatewayID.NotFound", ""},
	{"VpcEndpointId", "InvalidVpcEndpointId.NotFound", ""},
	{"LocalGatewayId", "InvalidLocalGatewayID.NotFound", ""},
	{"CarrierGatewayId", "InvalidCarrierGatewayID.NotFound", ""},
	{"CoreNetworkArn", "InvalidCoreNetworkArn.NotFound", ""},
}

// readRoute is the route a request describes, with its target checked.
func (s *Server) readRoute(p params, vpcID string) (route, *apiError) {
	r := route{State: "active", Origin: "CreateRoute"}
	var aerr *apiError
	if r.DestinationCidrBlock, r.DestinationIPv6, aerr = routeDestination(p); aerr != nil {
		return r, aerr
	}
	given := 0
	for _, t := range routeTargets {
		id := p.str(t.param)
		if id == "" {
			continue
		}
		given++
		if t.kind == "" {
			return r, errorf(400, t.missing, "%s '%s' does not exist: Nimbus has nothing of that kind.", t.param, id)
		}
		if res, err := s.store.Get(id); err != nil || res.Type != t.kind || t.kind == typeInstance && s.liveInstance(id) == nil {
			return r, errorf(400, t.missing, "The %s '%s' does not exist", t.param, id)
		}
		switch t.kind {
		case typeIGW:
			r.GatewayID = id
		case typeNAT:
			r.NatGatewayID = id
		case typeInstance:
			r.InstanceID, r.InstanceOwnerID = id, s.cfg.AccountID
		}
	}
	if given != 1 {
		return r, errorf(400, "InvalidParameterCombination", "A route has one target; the request names %d", given)
	}
	if s.routeState(vpcID, r) != "active" {
		return r, errorf(400, "InvalidParameterValue", "The route's target %s cannot be used from %s: it is not attached to that network, or it does not work.",
			r.GatewayID+r.NatGatewayID+r.InstanceID, vpcID)
	}
	return r, nil
}

// routeDestination reads the range a route is for, as AWS keeps it: with the
// host bits cleared.
func routeDestination(p params) (v4, v6 string, aerr *apiError) {
	if p.str("DestinationPrefixListId") != "" {
		return "", "", errorf(400, "InvalidPrefixListID.NotFound", "The prefix list '%s' does not exist: Nimbus has none.", p.str("DestinationPrefixListId"))
	}
	v4, v6 = p.str("DestinationCidrBlock"), p.str("DestinationIpv6CidrBlock")
	text := v4 + v6
	if v4 != "" && v6 != "" {
		return "", "", errorf(400, "InvalidParameterCombination", "A route has one destination")
	}
	if text == "" {
		return "", "", missing("DestinationCidrBlock")
	}
	c, err := netip.ParsePrefix(text)
	if err != nil || c.Addr().Is4() != (v4 != "") {
		return "", "", errorf(400, "InvalidParameterValue", "Value (%s) for the destination is invalid. This is not a valid CIDR block.", text)
	}
	if v4 != "" {
		return c.Masked().String(), "", nil
	}
	return "", c.Masked().String(), nil
}

// routeState is `blackhole` when "the route's target isn't available (for
// example, the specified gateway isn't attached to the VPC, or the specified
// NAT instance has been terminated)" (API_Route, read 2026-12-26).
func (s *Server) routeState(vpcID string, r route) string {
	ok := true
	switch {
	case r.GatewayID == "local":
	case r.GatewayID != "":
		g, err := load(s, r.GatewayID, &internetGateway{})
		ok = err == nil && len(g.AttachmentSet) > 0 && g.AttachmentSet[0].VpcID == vpcID
	case r.NatGatewayID != "":
		n, err := load(s, r.NatGatewayID, &natGateway{})
		ok = err == nil && n.State == "available" && n.VpcID == vpcID
	case r.InstanceID != "":
		i := s.liveInstance(r.InstanceID)
		ok = i != nil && i.VpcID == vpcID
	}
	if ok {
		return "active"
	}
	return "blackhole"
}

func sameDestination(a, b route) bool {
	return a.DestinationCidrBlock == b.DestinationCidrBlock && strings.EqualFold(a.DestinationIPv6, b.DestinationIPv6)
}

// changeRoute finds the table, and the place in it of the route a request
// names, -1 if there is none, and stores the table when change is done.
func (s *Server) changeRoute(w http.ResponseWriter, p params, element string, change func(t *routeTable, at int, dest route) *apiError) *apiError {
	id := p.str("RouteTableId")
	t, err := load(s, id, &routeTable{})
	if err != nil {
		return notFound(typeRouteTbl, id)
	}
	var dest route
	var aerr *apiError
	if dest.DestinationCidrBlock, dest.DestinationIPv6, aerr = routeDestination(p); aerr != nil {
		return aerr
	}
	at := -1
	for i, r := range t.RouteSet {
		if sameDestination(r, dest) {
			at = i
		}
	}
	if aerr := change(t, at, dest); aerr != nil {
		return aerr
	}
	if err := s.save(t, typeRouteTbl, nameOf(t), t.VpcID); err != nil {
		return errorf(500, "InternalError", "storing the route table: %v", err)
	}
	writeEmpty(w, element)
	return nil
}

func (s *Server) createRoute(w http.ResponseWriter, p params) *apiError {
	return s.changeRoute(w, p, "CreateRouteResponse", func(t *routeTable, at int, dest route) *apiError {
		if at >= 0 {
			return errorf(400, "RouteAlreadyExists", "The route identified by %s already exists.", dest.DestinationCidrBlock+dest.DestinationIPv6)
		}
		r, aerr := s.readRoute(p, t.VpcID)
		if aerr == nil {
			t.RouteSet = append(t.RouteSet, r)
		}
		return aerr
	})
}

func (s *Server) replaceRoute(w http.ResponseWriter, p params) *apiError {
	return s.changeRoute(w, p, "ReplaceRouteResponse", func(t *routeTable, at int, dest route) *apiError {
		if at < 0 {
			return errorf(400, "InvalidRoute.NotFound", "There is no route defined for '%s' in the route table.", dest.DestinationCidrBlock+dest.DestinationIPv6)
		}
		if t.RouteSet[at].GatewayID == "local" {
			if p.str("LocalTarget") == "true" {
				return nil // it is that already
			}
			return errorf(400, "UnsupportedOperation", "Nimbus does not redirect the local route of a network.")
		}
		r, aerr := s.readRoute(p, t.VpcID)
		if aerr == nil {
			t.RouteSet[at] = r
		}
		return aerr
	})
}

func (s *Server) deleteRoute(w http.ResponseWriter, p params) *apiError {
	return s.changeRoute(w, p, "DeleteRouteResponse", func(t *routeTable, at int, dest route) *apiError {
		if at < 0 {
			return errorf(400, "InvalidRoute.NotFound", "There is no route defined for '%s' in the route table.", dest.DestinationCidrBlock+dest.DestinationIPv6)
		}
		if t.RouteSet[at].GatewayID == "local" {
			return errorf(400, "InvalidParameterValue", "cannot remove local route %s in route table %s", dest.DestinationCidrBlock, t.RouteTableID)
		}
		t.RouteSet = append(t.RouteSet[:at], t.RouteSet[at+1:]...)
		return nil
	})
}
