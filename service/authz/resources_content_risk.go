package authz

const ResourceContentRisk = "content_risk"

func init() {
	admin := []string{BuiltInRoleAdmin}
	RegisterResource(ResourceDefinition{
		Resource: ResourceContentRisk, LabelKey: "Content risk",
		Actions: []ActionDefinition{
			{Action: "list", LabelKey: "View risk records", DefaultRoles: admin},
			{Action: "evidence", LabelKey: "View original evidence"},
			{Action: "action", LabelKey: "Review risk records", DefaultRoles: admin},
			{Action: "policy", LabelKey: "Manage policies and nodes"},
			{Action: "whitelist", LabelKey: "View risk exemptions", DefaultRoles: admin},
			{Action: "edit_whitelist", LabelKey: "Edit risk exemptions"},
			{Action: "cleanup", LabelKey: "Clean risk evidence"},
		},
	})
}
