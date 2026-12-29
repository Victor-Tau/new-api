package authz

const (
	ResourceOrganization  = "organization"
	ActionContractRead    = "contract_read"
	ActionContractPublish = "contract_publish"
)

var (
	OrganizationRead            = Permission{Resource: ResourceOrganization, Action: ActionRead}
	OrganizationWrite           = Permission{Resource: ResourceOrganization, Action: ActionWrite}
	OrganizationContractRead    = Permission{Resource: ResourceOrganization, Action: ActionContractRead}
	OrganizationContractPublish = Permission{Resource: ResourceOrganization, Action: ActionContractPublish}
)

// No implicit admin baseline. Grant organization access separately from
// managing personal accounts. HTTP operations require a browser session.
func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceOrganization, LabelKey: "Organizations",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View", DescriptionKey: "View organization sites and service status."},
			{Action: ActionWrite, LabelKey: "Edit", DescriptionKey: "Open organizations, appoint administrators, and suspend or resume service."},
			{Action: ActionContractRead, LabelKey: "View contracts", DescriptionKey: "View and preview organization contract prices."},
			{Action: ActionContractPublish, LabelKey: "Publish contracts", DescriptionKey: "Publish organization contracts and price changes."},
		},
	})
}
