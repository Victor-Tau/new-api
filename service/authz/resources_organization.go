package authz

const ResourceOrganization = "organization"

var (
	OrganizationRead  = Permission{Resource: ResourceOrganization, Action: ActionRead}
	OrganizationWrite = Permission{Resource: ResourceOrganization, Action: ActionWrite}
)

// No implicit admin baseline. Grant organization access separately from
// managing personal accounts. HTTP operations require a browser session.
func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceOrganization, LabelKey: "Organizations",
		Actions: []ActionDefinition{
			{Action: ActionRead, LabelKey: "View", DescriptionKey: "View organization sites and service status."},
			{Action: ActionWrite, LabelKey: "Edit", DescriptionKey: "Open organizations, appoint administrators, and suspend or resume service."},
		},
	})
}
