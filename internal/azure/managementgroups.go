package azure

// Management groups: the scope ABOVE a subscription.
//
// They exist here for one reason: `az deployment mg create` needs a
// group to deploy into, and a deployment at that scope is the whole
// point of the type. A management group is not a resource somebody
// draws an architecture around -- it is a container for subscriptions,
// and Nimbus holds no subscription hierarchy.
//
// So they are deliberately FLAT. Real ARM nests them, with every group
// under a tenant root group and `properties.details.parent` naming its
// parent; Nimbus keeps one level, because a nesting nothing consults
// would be a claim the emulator cannot honour. Stated in the roadmap
// rather than implied by a `parent` field that never decides anything.

const typeManagementGroup = "Microsoft.Management/managementGroups"

// registerManagementGroupHooks adds the hook.
func registerManagementGroupHooks(s *Server) {
	s.registerHook(typeManagementGroup, Hook{
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			s.beforeManagementGroupPut(body, t)
			return nil
		},
		// 200, not the usual 201. `az account management-group create`
		// refuses a 201 outright -- `Operation returned an invalid
		// status 'Created'` -- while quoting a perfectly correct body
		// back, so it reads as a content problem and is a status
		// problem. The FOURTH time this exact confusion has come up
		// here, after storage accounts, `Microsoft.Web`'s creates and
		// the Key Vault certificate create. Measured against az 2.90.0.
		CreateStatus: 200,
	})
}

// beforeManagementGroupPut fills what a client reads back.
//
// A management group's id has NO subscription in it and no `providers`
// segment pointing at itself -- it is
// `/providers/Microsoft.Management/managementGroups/{name}`, which is
// the same kind of exception a resource group's id is: the generic
// builder would be wrong for the one type the scope is named after.
func (s *Server) beforeManagementGroupPut(b map[string]any, t target) {
	props, _ := b["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		b["properties"] = props
	}
	if props["displayName"] == nil || props["displayName"] == "" {
		// Real ARM defaults the display name to the group's id, which is
		// what `az account management-group list` shows in its NAME
		// column -- an empty one reads as a group with no name.
		props["displayName"] = t.Name
	}
	// The TENANT owns every management group, and that is the one piece
	// of hierarchy Nimbus does model, because it is the same for all of
	// them and needs no parent lookup.
	if props["tenantId"] == nil {
		props["tenantId"] = s.cfg.TenantID
	}
	b["name"] = t.Name
	b["id"] = t.ID
	b["type"] = typeManagementGroup
}
